//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/filehistory"
)

// One rollback path serves every agent and every mix of agents in a chat:
//
//  1. stop what is running
//  2. take each agent back to its own last kept message: with its own rewind,
//     else on a branch, else in a new conversation with a summary
//  3. switch the chat
//
// Without a native rewind, nothing the chat uses changes before step 3, a crash
// puts the old state back at the next start, and the rollback can be undone. A
// native rewind is final, so a crash after it finishes the rollback instead.
// See docs/specs/rollback.md.

var (
	errRollbackTurnNotFound = errors.New("this message is no longer in the chat")
	errRollbackBusy         = errors.New("this chat is still working. Stop it and try again")
	errRollbackPastNewChat  = errors.New("messages from before New chat cannot be rolled back")
	errRollbackImpossible   = errors.New("the agent could not go back to this message, so the chat stays as it is")
	errRollbackNothingToDo  = errors.New("there is no rollback to undo")
)

const (
	rollbackNamespace   = "rollback"
	rollbackStopTimeout = 10 * time.Second
)

// SessionHistoryCutter rewinds by editing the history record its next turn
// starts from, for an agent that continues its own thread from any message.
// exact is false when the agent's saved conversation cannot prove the point.
type SessionHistoryCutter interface {
	CutHistory(sess agentproto.Session, hist PersistedSessionHistory, keep int) (cut PersistedSessionHistory, exact bool)
}

// RollbackStopDriver stops work a chat left running outside its turn, such as
// subagents and background terminals.
type RollbackStopDriver interface {
	StopForRollback(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error
}

// ThreadRetirer puts away a native thread the chat no longer uses. The thread
// must stay readable: a branch may be stored as a reference to it.
type ThreadRetirer interface {
	RetireThread(ctx context.Context, threadID string)
}

// rollbackState is the part of a session a rollback changes.
type rollbackState struct {
	ProviderThreads  []agentproto.ProviderThreadBinding `json:"provider_threads,omitempty"`
	ActiveThreadRef  string                             `json:"active_thread_ref,omitempty"`
	RetiredThreads   []agentproto.ProviderThreadBinding `json:"retired_threads,omitempty"`
	UserSelection    agentproto.ExecutionProfile        `json:"user_selection"`
	PendingSelection *agentproto.ExecutionProfile       `json:"pending_selection,omitempty"`
	PendingHandoff   *agentproto.PendingHandoffState    `json:"pending_handoff,omitempty"`
	SideChat         *agentproto.SideChatState          `json:"side_chat,omitempty"`
	MessageCount     int                                `json:"message_count,omitempty"`
	TitleOutdated    bool                               `json:"title_outdated,omitempty"`
}

func rollbackStateOf(sess agentproto.Session) rollbackState {
	cp := agentproto.CloneSession(sess)
	return rollbackState{
		ProviderThreads: cp.ProviderThreads, ActiveThreadRef: cp.ActiveThreadRef, RetiredThreads: cp.RetiredThreads,
		UserSelection: cp.UserSelection, PendingSelection: cp.PendingSelection, PendingHandoff: cp.PendingHandoff,
		SideChat: cp.SideChat, MessageCount: cp.MessageCount, TitleOutdated: cp.TitleOutdated,
	}
}

// rollbackRecord is everything undo and crash recovery need.
type rollbackRecord struct {
	ID        string                             `json:"id"`
	Before    rollbackState                      `json:"before"`
	Histories map[string]PersistedSessionHistory `json:"histories,omitempty"`
	Events    []persistedSchedulerEvent          `json:"events,omitempty"`
	Finish    *rollbackFinish                    `json:"finish,omitempty"`
}

// rollbackFinish completes a rollback that stopped around a native rewind. It
// is not known then whether an agent still has the removed messages, so each
// one that was being rewound starts again from a summary. One with the only
// copy stays on its thread, which the chat shows as it is.
type rollbackFinish struct {
	Summary    bool                               `json:"summary,omitempty"` // an agent starts over from a summary
	After      rollbackState                      `json:"after"`
	Histories  map[string]PersistedSessionHistory `json:"histories,omitempty"`
	DroppedIDs map[string]bool                    `json:"dropped_ids,omitempty"`
	CutTsMs    int64                              `json:"cut_ts_ms,omitempty"`
}

// agentCut is what a rollback does to one agent of a chat.
type agentCut struct {
	engine    string
	namespace string // its history record here; empty when the agent keeps the only copy
	oldThread string
	newThread string // empty when the next message opens a new conversation
	native    bool   // the agent rewinds oldThread itself
	kept      []agentproto.HydrateTurn
	dropped   []agentproto.HydrateTurn
}

func (c agentCut) touched() bool { return len(c.dropped) > 0 }

// onlyCopy means the chat shows the agent's own thread. The thread can then
// never disagree with the chat, and leaving it would hide the kept messages.
func (c agentCut) onlyCopy() bool { return c.namespace == "" && len(c.kept) > 0 }
func (c agentCut) lost() bool     { return c.touched() && c.newThread == "" }

type rollbackPlan struct {
	kept, dropped []agentproto.HydrateTurn
	droppedIDs    map[string]bool
	cutTsMs       int64
	cuts          []agentCut
	histories     map[string]PersistedSessionHistory // as they are now
	files         agentproto.SessionRollback         // only its Files and FilesID
}

func (p *rollbackPlan) droppedTurns() []string {
	ids := make([]string, len(p.dropped))
	for i, t := range p.dropped {
		ids[i] = strings.TrimSpace(t.TurnID)
	}
	return ids
}

func startedByUser(t agentproto.HydrateTurn) bool {
	return slices.ContainsFunc(t.Items, func(it agentproto.TurnItem) bool { return it.Kind == "user" && it.Phase != "steer" })
}

// CountUserTurns counts the turns a message started. An agent can also start
// one by itself, for example when a background task ends.
func CountUserTurns(turns []agentproto.HydrateTurn) int {
	n := 0
	for _, t := range turns {
		if startedByUser(t) {
			n++
		}
	}
	return n
}

// messagesIn counts messages, or turns when none of them holds a message.
func messagesIn(turns []agentproto.HydrateTurn) int {
	if n := CountUserTurns(turns); n > 0 {
		return n
	}
	return len(turns)
}

// dropMessages removes the last n messages with the turns that followed them.
func dropMessages(n int) func([]agentproto.HydrateTurn) (int, error) {
	return func(turns []agentproto.HydrateTurn) (int, error) {
		if CountUserTurns(turns) == 0 {
			return max(0, len(turns)-n), nil
		}
		left := n
		for i, t := range slices.Backward(turns) {
			if startedByUser(t) {
				if left--; left == 0 {
					return i, nil
				}
			}
		}
		return 0, nil
	}
}

// RollbackSession removes the last numTurns messages of a chat.
func (s *Service) RollbackSession(ctx context.Context, sessionID string, numTurns uint32) (agentproto.HydrateResult, error) {
	return s.rollback(ctx, sessionID, dropMessages(int(max(1, numTurns))), "")
}

// RevertSession removes the message beforeTurnID and everything after it.
// files is the token of a preview whose files go back as well, or empty.
func (s *Service) RevertSession(ctx context.Context, sessionID, beforeTurnID, files string) (agentproto.HydrateResult, error) {
	id := strings.TrimSpace(beforeTurnID)
	if id == "" {
		return agentproto.HydrateResult{}, errors.New("before_turn_id is required")
	}
	return s.rollback(ctx, sessionID, keepBefore(id), files)
}

func keepBefore(turnID string) func([]agentproto.HydrateTurn) (int, error) {
	return func(turns []agentproto.HydrateTurn) (int, error) {
		i := slices.IndexFunc(turns, func(t agentproto.HydrateTurn) bool { return strings.TrimSpace(t.TurnID) == turnID })
		if i < 0 {
			return 0, errRollbackTurnNotFound
		}
		return i, nil
	}
}

func (s *Service) rollback(ctx context.Context, sessionID string, keep func([]agentproto.HydrateTurn) (int, error), files string) (agentproto.HydrateResult, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	if !s.beginRollback(sess.ID) {
		return agentproto.HydrateResult{}, errRollbackBusy
	}
	defer s.endRollback(sess.ID)
	plan, err := s.planRollback(ctx, sess, proj, keep)
	if err != nil {
		return agentproto.HydrateResult{}, err // a wrong target must not stop the chat's work
	}
	if len(plan.dropped) == 0 {
		if sess.MessageCount > 0 { // the history could not be read
			return agentproto.HydrateResult{}, errRollbackTurnNotFound
		}
		return s.hydrateSessionFresh(ctx, sess.ID)
	}
	// Stopping can change how many messages there are, never which one was meant.
	if id := strings.TrimSpace(plan.dropped[0].TurnID); id != "" {
		keep = keepBefore(id)
	}
	if err := s.stopForRollback(ctx, sess, proj); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if len(plan.kept) == 0 {
		s.titleStartsOver(sess.ID)
	}
	// What was stopped has saved its last turn by now.
	if sess, proj, ok = s.store.FindSession(sessionID); !ok {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	if plan, err = s.planRollback(ctx, sess, proj, keep); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if len(plan.dropped) == 0 {
		return s.hydrateSessionFresh(ctx, sess.ID)
	}
	cutHistories := s.branchForPlan(ctx, sess, plan)
	if err := ctx.Err(); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if files != "" {
		// Files go first: they can be put back, a rewound agent cannot.
		if plan.files, err = s.filesOf(sess.ID).restore(ctx, plan.droppedTurns(), files); err != nil {
			return agentproto.HydrateResult{}, err
		}
	}
	err = s.rollbackMessages(ctx, sess, plan, cutHistories)
	if plan.files.FilesID != "" {
		err = errors.Join(err, s.filesOf(sess.ID).settle(ctx))
	}
	if err != nil {
		return agentproto.HydrateResult{}, err
	}
	return s.hydrateSessionFresh(ctx, sess.ID)
}

func (s *Service) rollbackMessages(ctx context.Context, sess agentproto.Session, plan *rollbackPlan, histories map[string]PersistedSessionHistory) error {
	if slices.ContainsFunc(plan.cuts, func(c agentCut) bool { return c.native }) {
		ctx = context.WithoutCancel(ctx) // from here on it has to be finished
		if err := s.rewindPlan(ctx, sess, plan, histories); err != nil {
			return err
		}
	}
	return s.commitRollback(ctx, sess, plan, histories)
}

func (s *Service) beginRollback(sessionID string) bool {
	_, busy := s.turnRT.rollingBack.LoadOrStore(sessionID, struct{}{})
	return !busy
}

func (s *Service) endRollback(sessionID string) { s.turnRT.rollingBack.Delete(sessionID) }

func (s *Service) isRollingBack(sessionID string) bool {
	_, busy := s.turnRT.rollingBack.Load(sessionID)
	return busy
}

// stopForRollback ends the running reply and everything it left running, so
// nothing of a removed turn keeps working.
func (s *Service) stopForRollback(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	ctx, cancel := context.WithTimeout(ctx, rollbackStopTimeout)
	defer cancel()
	if s.isTurnActive(sess.ID) {
		if err := s.InterruptTurnKeepGoal(ctx, sess.ID); err != nil {
			return err
		}
		for s.isTurnActive(sess.ID) {
			select {
			case <-ctx.Done():
				return errRollbackBusy
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	for _, eng := range sess.DistinctProviderEngines() {
		drv, ok := s.DriverForEngine(eng)
		if !ok {
			continue
		}
		if st, ok := drv.(RollbackStopDriver); ok {
			if err := st.StopForRollback(ctx, sess, proj); err != nil {
				return err
			}
		}
	}
	s.resetSessionRuntimeForRollback(sess.ID)
	return nil
}

func (s *Service) resetSessionRuntimeForRollback(sessionID string) {
	s.closeLiveProviderSession(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionTurnDiff(sessionID)
	s.invalidatePromptSuggestion(sessionID)
	s.clearLastTurnUserPrompt(sessionID)
	s.resetSessionLiveStreamBuffers(sessionID)
}

// planRollback works out what goes and stays without changing anything.
func (s *Service) planRollback(ctx context.Context, sess agentproto.Session, proj agentproto.Project, keep func([]agentproto.HydrateTurn) (int, error)) (*rollbackPlan, error) {
	buckets, _, _, err := s.loadMultiEngineTurnBuckets(ctx, sess, proj, wholeHistory)
	if err != nil {
		return nil, err
	}
	// Most agents' histories get a turn when it ends, so add the running one.
	all, liveID := s.overlayLiveStreamOnHydrate(sess.ID, "", mergeChronologicalMultiEngineTurns(buckets))
	live := slices.IndexFunc(all, func(t agentproto.HydrateTurn) bool { return liveID != "" && t.TurnID == liveID })
	plan := &rollbackPlan{kept: all, droppedIDs: map[string]bool{}, histories: map[string]PersistedSessionHistory{}}
	n, err := keep(all)
	if err != nil || n >= len(all) {
		return plan, err
	}
	plan.kept, plan.dropped = all[:n], all[n:]
	plan.cutTsMs = turnChronologicalTimestampMs(plan.dropped[0], 0)
	if len(sess.EarlierThreads) > 0 && plan.cutTsMs > 0 && plan.cutTsMs < sess.ContextClearedAtMs {
		return nil, errRollbackPastNewChat
	}
	for _, t := range plan.dropped {
		if id := strings.TrimSpace(t.TurnID); id != "" {
			plan.droppedIDs[id] = true
		}
	}

	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}
	for _, eng := range engines {
		namespace, _ := localHistoryNamespaceForEngine(eng)
		cut := agentCut{engine: eng, namespace: namespace, oldThread: sess.NativeThreadIDForEngine(eng)}
		var turns []agentproto.HydrateTurn
		if cut.namespace == "" {
			for _, b := range buckets {
				if agentproto.NormalizeEngine(b.engine) == eng {
					turns = append(turns, b.turns...)
				}
			}
		} else {
			hist, loaded := plan.histories[cut.namespace]
			if !loaded {
				hist = s.loadLocalHistory(cut.namespace, sess.ID)
				plan.histories[cut.namespace] = hist
			}
			turns = agentTurnsInHistory(sess, engines, cut, hist.Turns)
			if live >= 0 && eng == agentproto.NormalizeEngine(sess.EffectiveEngine()) &&
				!slices.ContainsFunc(turns, func(t agentproto.HydrateTurn) bool { return t.TurnID == liveID }) {
				turns = append(slices.Clone(turns), all[live])
			}
		}
		if cut.namespace == "" {
			turns = anchorByTurnID(turns, cut.oldThread)
		}
		cut.kept, cut.dropped = plan.split(turns)
		plan.cuts = append(plan.cuts, cut)
	}
	return plan, nil
}

// agentTurnsInHistory returns one agent's turns from a history that several ACP
// agents may share. An anchor names the thread a turn ran on; without anchors
// the agents cannot be told apart and each is treated as owning all of them.
func agentTurnsInHistory(sess agentproto.Session, engines []string, cut agentCut, turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	shared := 0
	for _, eng := range engines {
		if isNonAntigravityACPEngine(eng) {
			shared++
		}
	}
	if cut.namespace != LocalHistoryNamespaceACP || shared < 2 {
		return turns
	}
	others := map[string]bool{}
	for _, pt := range sess.ProviderThreads {
		if pt.NativeThreadID != "" && pt.NativeThreadID != cut.oldThread {
			others[pt.NativeThreadID] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(turns), func(t agentproto.HydrateTurn) bool {
		return t.Anchor != nil && others[t.Anchor.ThreadID]
	})
}

func (p *rollbackPlan) drops(t agentproto.HydrateTurn) bool {
	return p.droppedIDs[strings.TrimSpace(t.TurnID)] || (p.cutTsMs > 0 && turnChronologicalTimestampMs(t, 0) >= p.cutTsMs)
}

func (p *rollbackPlan) split(turns []agentproto.HydrateTurn) (kept, dropped []agentproto.HydrateTurn) {
	for _, t := range turns {
		if p.drops(t) {
			dropped = append(dropped, t)
		} else {
			kept = append(kept, t)
		}
	}
	return kept, dropped
}

// branchForPlan makes the threads the chat continues on and returns the
// shortened histories. An agent that cannot branch exactly there gets a new
// conversation with a summary, never a nearby position.
func (s *Service) branchForPlan(ctx context.Context, sess agentproto.Session, plan *rollbackPlan) map[string]PersistedSessionHistory {
	out := map[string]PersistedSessionHistory{}
	for ns, hist := range plan.histories {
		kept, dropped := plan.split(hist.Turns)
		if len(dropped) == 0 {
			continue
		}
		cut := clonePersistedSessionHistory(hist)
		cut.Turns, cut.ThreadID, cut.TurnDiff = slices.Clone(kept), "", ""
		if len(kept) == 0 {
			cut.TokenUsage = nil
		}
		out[ns] = cut
	}
	for i := range plan.cuts {
		cut := &plan.cuts[i]
		if !cut.touched() {
			cut.newThread = cut.oldThread
			continue
		}
		drv, ok := s.DriverForEngine(cut.engine)
		if !ok {
			continue
		}
		if hc, ok := drv.(SessionHistoryCutter); ok {
			hist, exact := hc.CutHistory(sess, plan.histories[cut.namespace], len(cut.kept))
			out[cut.namespace] = hist
			if exact {
				cut.newThread = cut.oldThread
			}
			continue
		}
		if cut.native = s.canRewind(*cut); cut.native {
			continue
		}
		s.branchCut(ctx, sess, cut, out)
	}
	return out
}

func (s *Service) branchCut(ctx context.Context, sess agentproto.Session, cut *agentCut, histories map[string]PersistedSessionHistory) {
	cut.continueOn(s.branchForRewind(ctx, sess, cut.engine, cut.oldThread, cut.kept, cut.dropped), histories)
}

func (c *agentCut) continueOn(threadID string, histories map[string]PersistedSessionHistory) {
	c.newThread = threadID
	if hist, ok := histories[c.namespace]; ok && threadID != "" {
		MoveTurnAnchors(hist.Turns, c.oldThread, threadID)
		hist.ThreadID = threadID
		histories[c.namespace] = hist
	}
}

// rewindPlan has the agents rewind their own threads. An agent whose rewind
// fails continues on a branch or from a summary.
func (s *Service) rewindPlan(ctx context.Context, sess agentproto.Session, plan *rollbackPlan, histories map[string]PersistedSessionHistory) error {
	// Agents with the only copy go first: if one fails, nothing has changed yet.
	slices.SortStableFunc(plan.cuts, func(a, b agentCut) int {
		switch {
		case a.onlyCopy() == b.onlyCopy():
			return 0
		case a.onlyCopy():
			return -1
		}
		return 1
	})
	for i := range plan.cuts {
		if cut := &plan.cuts[i]; cut.native && cut.onlyCopy() {
			cut.newThread = cut.oldThread
		}
	}
	finish := &rollbackFinish{Summary: slices.ContainsFunc(plan.cuts, agentCut.lost), After: s.rolledBackState(ctx, sess, plan, histories), Histories: map[string]PersistedSessionHistory{},
		DroppedIDs: plan.droppedIDs, CutTsMs: plan.cutTsMs}
	for ns, hist := range histories {
		finish.Histories[ns] = clonePersistedSessionHistory(hist)
	}
	rec := rollbackRecord{ID: newID("rollback"), Finish: finish}
	if err := s.saveRollbackRecord(sess.ID, rec); err != nil {
		return err
	}
	if err := s.markRollback(sess.ID, agentproto.SessionRollback{ID: rec.ID, Messages: messagesIn(plan.dropped), Files: plan.files.Files, FilesID: plan.files.FilesID, AtMs: s.currentTime().UnixMilli(), Unfinished: true}); err != nil {
		return err
	}
	for i := range plan.cuts {
		cut := &plan.cuts[i]
		if !cut.native {
			continue
		}
		if s.rewindNative(ctx, sess, *cut) {
			cut.continueOn(cut.oldThread, histories)
			continue
		}
		if s.branchCut(ctx, sess, cut, histories); cut.lost() && cut.onlyCopy() {
			err := errRollbackImpossible
			_, _, _, clearErr := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
				st.Rollback = nil
				return true
			})
			if clearErr == nil {
				s.deleteRollbackRecord(sess.ID)
			}
			return errors.Join(err, clearErr)
		}
	}
	return nil
}

func (s *Service) markRollback(sessionID string, mark agentproto.SessionRollback) error {
	_, _, _, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		st.Rollback = &mark
		return true
	})
	return err
}

// finishRollbackRecord completes a rollback that can no longer be put back.
func (s *Service) finishRollbackRecord(sess agentproto.Session, rec rollbackRecord) error {
	for ns, hist := range rec.Finish.Histories {
		s.saveLocalHistory(ns, sess.ID, hist)
	}
	s.prunePersistedSchedulerEvents(sess.ID, rec.Finish.DroppedIDs, rec.Finish.CutTsMs)
	_, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
		if st.Rollback != nil {
			mark := *st.Rollback
			mark.Unfinished, mark.Final, mark.Summary = false, true, rec.Finish.Summary
			if st.Rollback = &mark; !mark.Summary && mark.FilesID == "" {
				st.Rollback = nil
			}
		}
		rec.Finish.After.apply(st)
		return true
	})
	if err != nil {
		return err
	}
	s.deleteRollbackRecord(sess.ID)
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return nil
}

func (s *Service) commitRollback(ctx context.Context, sess agentproto.Session, plan *rollbackPlan, histories map[string]PersistedSessionHistory) error {
	next := s.rolledBackState(ctx, sess, plan, histories)
	rec := rollbackRecord{ID: newID("rollback"), Before: rollbackStateOf(sess), Histories: plan.histories, Events: s.loadPersistedSchedulerEvents(sess.ID)}
	mark := agentproto.SessionRollback{ID: rec.ID, Messages: messagesIn(plan.dropped), Files: plan.files.Files, FilesID: plan.files.FilesID, AtMs: s.currentTime().UnixMilli()}
	for _, cut := range plan.cuts {
		mark.Summary = mark.Summary || (cut.lost() && len(plan.kept) > 0 && !next.continuesPending(cut, histories))
	}
	final := slices.ContainsFunc(plan.cuts, func(c agentCut) bool { return c.native })
	mark.Final = final
	if final {
		// rewindPlan stored what a restart needs; there is nothing to undo.
		if saved, ok := s.loadRollbackRecord(sess.ID); ok {
			rec = saved
		}
	} else {
		if err := s.saveRollbackRecord(sess.ID, rec); err != nil {
			return err
		}
		// Until the last step below, a restart restores the record.
		unfinished := mark
		unfinished.Unfinished = true
		if err := s.markRollback(sess.ID, unfinished); err != nil {
			return err
		}
	}
	for ns, hist := range histories {
		s.saveLocalHistory(ns, sess.ID, hist)
	}
	s.prunePersistedSchedulerEvents(sess.ID, plan.droppedIDs, plan.cutTsMs)
	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
		next.apply(st)
		syncSideChatAfterRewind(st, plan.kept, false)
		if st.Rollback = &mark; final && !mark.Summary && mark.FilesID == "" {
			st.Rollback = nil
		}
		return true
	})
	if err != nil {
		if rec.Finish != nil {
			return errors.Join(err, s.finishRollbackRecord(sess, rec))
		}
		return errors.Join(err, s.restoreRollbackRecord(sess.ID, rec))
	}
	if final {
		s.deleteRollbackRecord(sess.ID)
		s.retireThreads(next.RetiredThreads[len(sess.RetiredThreads):])
	}
	for _, cut := range plan.cuts {
		if !cut.touched() || cut.oldThread == "" {
			continue
		}
		if drv, ok := s.DriverForEngine(cut.engine); ok && drv != nil {
			if hk, ok := drv.(DriverHistoryHook); ok {
				hk.OnThreadRewound(cut.oldThread)
			}
		}
	}
	s.syncSelectionMutation(sess.ID, sess, updated)
	s.notifyIndexChanged(s.withPendingCounts(snap))
	s.emitEvent(agentproto.SessionEvent{Type: "thread_reverted", SessionID: sess.ID, ThreadID: sess.ActiveNativeThreadID()})
	return nil
}

// continuesPending reports whether an agent without a thread still starts from
// a branch point of its own, which its next message creates.
func (st rollbackState) continuesPending(cut agentCut, histories map[string]PersistedSessionHistory) bool {
	pending := histories[cut.namespace].PendingNativeFork
	return pending != nil && pending.ResumeAt != ""
}

func (st rollbackState) apply(sess *agentproto.Session) {
	cp := agentproto.CloneSession(agentproto.Session{
		ProviderThreads: st.ProviderThreads, RetiredThreads: st.RetiredThreads, UserSelection: st.UserSelection,
		PendingSelection: st.PendingSelection, PendingHandoff: st.PendingHandoff, SideChat: st.SideChat,
	})
	sess.ProviderThreads, sess.ActiveThreadRef, sess.RetiredThreads = cp.ProviderThreads, st.ActiveThreadRef, cp.RetiredThreads
	if sess.ProviderThreads == nil {
		sess.ProviderThreads = []agentproto.ProviderThreadBinding{}
	}
	sess.UserSelection, sess.PendingSelection, sess.PendingHandoff = cp.UserSelection, cp.PendingSelection, cp.PendingHandoff
	sess.SideChat, sess.MessageCount = cp.SideChat, st.MessageCount
	sess.TitleOutdated = st.TitleOutdated && (sess.TitleAuto || sess.TitleWritten) // a typed name stays
	sess.Status = "idle"
	sess.AwaitingInput = false
	sess.TurnStartedAt = nil
	sess.ClearErrorState()
	sess.UsageLimitRecovery = nil
}

func bindingEngine(pt agentproto.ProviderThreadBinding) string {
	return agentproto.EngineForProfile(agentproto.ExecutionProfile{Driver: pt.Driver, ProviderInstanceID: pt.ProviderInstanceID})
}

// rolledBackState is the session after the rollback: each agent on its branch,
// and whatever the next message must carry because an agent does not know it.
func (s *Service) rolledBackState(ctx context.Context, sess agentproto.Session, plan *rollbackPlan, histories map[string]PersistedSessionHistory) rollbackState {
	next := rollbackStateOf(sess)
	next.MessageCount = messagesIn(plan.kept)
	next.PendingHandoff = nil
	next.TitleOutdated = len(plan.kept) == 0

	cuts := make(map[string]agentCut, len(plan.cuts))
	engineOf := map[string]string{}
	for _, cut := range plan.cuts {
		cuts[cut.engine] = cut
		for _, t := range cut.kept {
			engineOf[strings.TrimSpace(t.TurnID)] = cut.engine
		}
	}
	threads := make([]agentproto.ProviderThreadBinding, 0, len(next.ProviderThreads))
	for _, pt := range next.ProviderThreads {
		cut, ok := cuts[agentproto.NormalizeEngine(bindingEngine(pt))]
		if !ok || !cut.touched() || pt.NativeThreadID != cut.oldThread {
			threads = append(threads, pt)
			continue
		}
		if cut.oldThread != "" && cut.newThread != cut.oldThread {
			next.RetiredThreads = append(next.RetiredThreads, pt)
		}
		pt.NativeThreadID = cut.newThread
		if cut.newThread != "" || len(cut.kept) > 0 {
			// An agent without a thread keeps its place while it still has messages here.
			threads = append(threads, pt)
		}
	}
	next.ProviderThreads = threads
	bound := func(pt agentproto.ProviderThreadBinding) bool { return pt.NativeThreadID != "" }
	if !slices.ContainsFunc(threads, func(pt agentproto.ProviderThreadBinding) bool { return bound(pt) && pt.Ref == next.ActiveThreadRef }) {
		next.ActiveThreadRef = ""
		for _, pt := range slices.Backward(threads) {
			if bound(pt) {
				next.ActiveThreadRef = pt.Ref
				break
			}
		}
	}

	lastEngine := ""
	for _, t := range slices.Backward(plan.kept) {
		if lastEngine = engineOf[strings.TrimSpace(t.TurnID)]; lastEngine != "" {
			break
		}
	}
	active := sess.EffectiveEngine()
	if lastEngine != "" && len(cuts[active].kept) == 0 {
		active = lastEngine
	}
	target := sess.EffectiveUserSelectionEngine()
	if active != sess.EffectiveEngine() {
		latest := sess.EffectiveUserSelection()
		if agentproto.EngineForProfile(latest) != active {
			desired := latest.Clone()
			next.PendingSelection = &desired
		}
		if agentproto.EngineForProfile(latest) != active || next.PendingSelection != nil {
			drv, inst := agentproto.DriverAndInstanceForEngine(active)
			sel := &next.UserSelection
			sel.Driver, sel.ProviderInstanceID = drv, inst
			sel.Model, sel.Effort, sel.ServiceTier, sel.ContextWindow = "", "", "", ""
			sel.AlwaysThinking, sel.Ultracode = nil, false
		}
	}

	lostCut, lost := cuts[active], cuts[active].lost()
	if !lost && cuts[target].lost() {
		lostCut, lost = cuts[target], true
	}
	if !lost {
		// The handoff that told this agent about the others' turns may have been in
		// a removed turn. The next message carries every kept turn it has not seen.
		if lastEngine != "" && lastEngine != active && active == target {
			next.PendingHandoff = &agentproto.PendingHandoffState{
				FromEngine: lastEngine, ToEngine: active, ReturningToExisting: true,
				Strategy: "delta_since_target_last_seen", CreatedAtMs: s.currentTime().UnixMilli(),
			}
		}
		if !sess.IsSideChat() && next.SideChat != nil {
			next.SideChat.ContextFraming, next.SideChat.ContextDigest, next.SideChat.ContextDelivered = "", "", false
		}
		return next
	}

	if next.SideChat == nil {
		next.SideChat = &agentproto.SideChatState{}
	}
	sc := next.SideChat
	digest := ""
	if len(plan.kept) > 0 && !next.continuesPending(lostCut, histories) {
		digest = BuildPortableHistoryHandoff("rewind_history", sess.ID, plan.kept, HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
		})
	}
	// A side chat that continued its parent's thread branches from the parent again.
	if sess.IsSideChat() && sc.ForkedFromParent {
		sc.ForkPending = len(plan.kept) == 0
		sc.ForkedFromParent = false
		if digest != "" {
			if _, parent := s.buildSideChatContext(ctx, sess); strings.TrimSpace(parent) != "" {
				digest = parent + "\n\n" + digest
			}
		}
	}
	sc.ContextFraming, sc.ContextDigest, sc.ContextDelivered = "", "", false
	if strings.TrimSpace(digest) != "" {
		sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
		sc.ContextDigest = digest
	}
	return next
}

// UndoRollback puts back what the last rollback removed: the messages if the
// agent still has them, and the files. It works until the next message is sent.
func (s *Service) UndoRollback(ctx context.Context, sessionID string) (agentproto.HydrateResult, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	if !s.beginRollback(sess.ID) {
		return agentproto.HydrateResult{}, errRollbackBusy
	}
	defer s.endRollback(sess.ID)
	if sess.Rollback == nil {
		return agentproto.HydrateResult{}, errRollbackNothingToDo
	}
	if s.isTurnActive(sess.ID) {
		return agentproto.HydrateResult{}, errRollbackBusy
	}
	rec, ok := s.loadRollbackRecord(sess.ID)
	messages := !sess.Rollback.Final && ok && rec.ID == sess.Rollback.ID
	files := sess.Rollback.FilesID != ""
	if !messages && (!files || !sess.Rollback.Final) {
		return agentproto.HydrateResult{}, errRollbackNothingToDo
	}
	if files {
		// Nothing changes yet, so a file in the way stops the whole undo.
		err := s.filesOf(sess.ID).planUndo(ctx, sess.Rollback.FilesID)
		if errors.Is(err, errRollbackNothingToDo) {
			err = errors.Join(err, s.clearFilesMark(sess.ID)) // only the messages can come back now
		}
		if err != nil {
			return agentproto.HydrateResult{}, err
		}
	}
	ctx = context.WithoutCancel(ctx)
	s.resetSessionRuntimeForRollback(sess.ID)
	unfinished := func(on bool) error {
		_, _, _, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			mark := *st.Rollback
			mark.Unfinished = on
			st.Rollback = &mark
			return true
		})
		return err
	}
	if messages { // a restart halfway finishes the undo
		if err := unfinished(true); err != nil {
			return agentproto.HydrateResult{}, err
		}
	}
	if files {
		if err := s.filesOf(sess.ID).undo(ctx); err != nil {
			if messages {
				err = errors.Join(err, unfinished(false))
			}
			return agentproto.HydrateResult{}, err
		}
	}
	if messages {
		if err := s.restoreRollbackRecord(sess.ID, rec); err != nil {
			return agentproto.HydrateResult{}, err
		}
		s.emitEvent(agentproto.SessionEvent{Type: "thread_reverted", SessionID: sess.ID, ThreadID: sess.ActiveNativeThreadID()})
	} else if err := s.clearFilesMark(sess.ID); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if files {
		if err := s.filesOf(sess.ID).settle(ctx); err != nil {
			return agentproto.HydrateResult{}, err
		}
	}
	return s.hydrateSessionFresh(ctx, sess.ID)
}

func (s *Service) restoreRollbackRecord(sessionID string, rec rollbackRecord) error {
	for ns, hist := range rec.Histories {
		s.saveLocalHistory(ns, sessionID, hist)
	}
	s.replacePersistedSchedulerEvents(sessionID, rec.Events)
	var retired []agentproto.ProviderThreadBinding
	_, snap, _, err := s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
		before := rec.Before
		// The branches are no longer used, but they still exist at the agents.
		for _, pt := range st.ProviderThreads {
			if pt.NativeThreadID != "" && !slices.ContainsFunc(before.ProviderThreads, func(b agentproto.ProviderThreadBinding) bool {
				return b.NativeThreadID == pt.NativeThreadID
			}) {
				retired = append(retired, pt)
			}
		}
		before.RetiredThreads = append(slices.Clone(before.RetiredThreads), retired...)
		before.apply(st)
		st.Rollback = nil
		return true
	})
	if err != nil {
		return err
	}
	s.deleteRollbackRecord(sessionID)
	s.notifyIndexChanged(s.withPendingCounts(snap))
	s.retireThreads(retired)
	return nil
}

// SettleRollback is settleRollback for drivers that record their own turns.
func (s *Service) SettleRollback(sess agentproto.Session) { s.settleRollback(sess) }

// settleRollback ends the chance to undo once the next message was sent.
func (s *Service) settleRollback(sess agentproto.Session) {
	s.withFileRecords(sess.ID, func(_ context.Context, _ *filehistory.Worktree, j *filehistory.Journal, _ agentproto.Session, _ bool) error {
		j.KeepOnly(sess.ID, "")
		return nil
	})
	rec, ok := s.loadRollbackRecord(sess.ID)
	if !ok {
		return
	}
	s.deleteRollbackRecord(sess.ID)
	replaced := slices.DeleteFunc(slices.Clone(sess.RetiredThreads), func(pt agentproto.ProviderThreadBinding) bool {
		return slices.ContainsFunc(rec.Before.RetiredThreads, func(b agentproto.ProviderThreadBinding) bool { return b.NativeThreadID == pt.NativeThreadID })
	})
	s.retireThreads(replaced)
}

func (s *Service) retireThreads(threads []agentproto.ProviderThreadBinding) {
	for _, pt := range threads {
		drv, ok := s.DriverForEngine(bindingEngine(pt))
		if !ok || drv == nil {
			continue
		}
		if rt, ok := drv.(ThreadRetirer); ok {
			go rt.RetireThread(s.serviceRunCtx(), pt.NativeThreadID)
		}
	}
}

// recoverRollbacks puts back chats whose rollback a crash cut short, or
// finishes the rollback when an agent may already have rewound.
func (s *Service) recoverRollbacks() {
	snap := s.store.Snapshot()
	for _, sess := range slices.Concat(snap.Sessions, snap.ArchivedSessions) {
		if sess.Rollback == nil || !sess.Rollback.Unfinished {
			continue
		}
		if rec, ok := s.loadRollbackRecord(sess.ID); ok && rec.ID == sess.Rollback.ID {
			redo := func() error { return s.restoreRollbackRecord(sess.ID, rec) }
			if rec.Finish != nil {
				redo = func() error { return s.finishRollbackRecord(sess, rec) }
			}
			if err := redo(); err != nil {
				s.diagOperationFailure("session.rollback_recovery", "restore", sess, err)
			}
			continue
		}
		_, _, _, _ = s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.Rollback = nil
			return true
		})
	}
}
