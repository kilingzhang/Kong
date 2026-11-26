//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func (s *Service) ensureSessionLoadedProc(ctx context.Context, proc *appserver.Process, sess Session, proj Project) error {
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return errors.New("session has no underlying codex thread")
	}
	if s.isThreadLoaded(threadID) {
		return nil
	}
	effRuntime := NormalizeRuntimeMode(sess.RuntimeMode)
	sandbox, _, approval := protocolSandboxConfig(effRuntime)
	var devInstr *string
	if sess.IsCreation() {
		instr := BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))
		devInstr = &instr
	}
	resumeParams := protocol.ThreadResumeParams{
		ThreadID:              threadID,
		Cwd:                   protocol.Ptr(proj.RootPath),
		DeveloperInstructions: devInstr,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if s.ProtocolProfile().UsePaginatedHydration {
		resumeParams.ExcludeTurns = protocol.Ptr(true)
	}
	if sess.UserSelection.Model != "" {
		resumeParams.Model = protocol.Ptr(sess.UserSelection.Model)
	}
	if cfg := codexResumeEffortConfig(sess.UserSelection.Effort); len(cfg) > 0 {
		resumeParams.Config = cfg
	}
	resp, err := proc.Client.Thread.Resume(ctx, resumeParams)
	if err != nil {
		return err
	}
	s.markThreadLoaded(resp.Thread.ID)
	return nil
}

// ForkSession forks an existing session's Codex thread into a new session linked via Lineage.ForkedFromID.
func forkPlaceholderTitle(base string) string {
	base = strings.TrimSpace(base)
	switch {
	case base == "":
		return "Fork"
	case strings.HasSuffix(base, " (Fork)"):
		return base
	default:
		return deriveSessionTitle(base + " (Fork)")
	}
}

func (s *Service) ForkSession(ctx context.Context, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	sess, proj, ok := s.store.FindSessionAny(strings.TrimSpace(opts.SessionID))
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return Session{}, IndexSnapshot{}, fmt.Errorf("project directory unavailable: %w", err)
	}
	if s.usesSharedAntigravityRuntime(sess) {
		return s.forkAntigravitySession(ctx, sess, proj, opts)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.forkClaudeSession(ctx, sess, proj, opts)
	}
	if s.isGenericACPSession(sess) {
		return s.forkACPSession(ctx, sess, proj, opts)
	}

	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
	sandboxMode, _, approval := protocolSandboxConfig(effRuntime)

	newThreadID := ""
	upstreamTitle := ""
	srcThreadID := sess.NativeThreadIDForEngine(EngineCodex)
	if srcThreadID != "" {
		proc, _, err := s.ensureProcess(ctx)
		if err != nil {
			return Session{}, IndexSnapshot{}, err
		}
		rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
		defer cancel()

		_ = s.ensureSessionLoadedProc(rpcCtx, proc, sess, proj)
		params := protocol.ThreadForkParams{
			ThreadID:       srcThreadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandboxMode,
		}
		if effModel != "" {
			params.Model = protocol.Ptr(effModel)
		}
		// The new Kong session is allocated after the native fork returns.
		// Its first turn attaches its own marker, never the source marker.
		if shellEnv := s.sessionToolEnvironment(sess.ID); len(shellEnv) > 0 {
			if cfg := buildCodexThreadConfigWithShellEnv("", "", "", shellEnv); len(cfg) > 0 {
				params.Config = cfg
			}
		}
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			params.LastTurnID = protocol.Ptr(lastTurn)
		}
		if opts.ExcludeTurns {
			params.ExcludeTurns = protocol.Ptr(true)
		}
		if sess.IsCreation() {
			instr := BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))
			params.DeveloperInstructions = &instr
		}
		resp, err := proc.Client.Thread.Fork(rpcCtx, params)
		if err != nil {
			return Session{}, IndexSnapshot{}, err
		}
		newThreadID = resp.Thread.ID
		s.markThreadLoaded(newThreadID)
		if effModel == "" && resp.Model != "" {
			effModel = resp.Model
		}
		if effEffort == "" && resp.ReasoningEffort != nil {
			effEffort = string(*resp.ReasoningEffort)
		}
		if resp.Thread.Name != nil {
			upstreamTitle = strings.TrimSpace(*resp.Thread.Name)
		}
	}

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		base := strings.TrimSpace(upstreamTitle)
		if base == "" {
			base = strings.TrimSpace(sess.Title)
		}
		title = forkPlaceholderTitle(base)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	// A placeholder fork title stays local until it is generated; naming the
	// upstream thread here would mark it as a real title and block generation.
	if newThreadID != "" && title != "" && title != upstreamTitle && !titleAuto {
		if proc, _, ok := s.currentProc(); ok {
			nameCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.SetName(nameCtx, protocol.ThreadSetNameParams{
				ThreadID: newThreadID,
				Name:     title,
			})
			cancel()
		}
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) resolveBeforeTurnIDForRollbackV2(ctx context.Context, proc *appserver.Process, threadID string, numTurns uint32) (string, int, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	dirDesc := protocol.SortDirectionDesc
	viewSummary := protocol.TurnItemsViewSummary
	limit := uint32(50)
	if needed := numTurns + 5; needed > limit {
		limit = needed
	}

	var descTurns []protocol.Turn
	var cursor *string
	for page := 0; page < 20; page++ {
		params := protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &viewSummary,
			Limit:         &limit,
			SortDirection: &dirDesc,
		}
		resp, err := proc.Client.Thread.TurnsList(ctx, params)
		if err != nil {
			if page == 0 {
				if isNoRolloutError(err) {
					return "", 0, nil
				}
				// Ephemeral threads and legacy-persisted threads do not support thread/turns/list in v2;
				// inspect metadata first before deciding whether thread/read(includeTurns: true) applies.
				if metaResp, mErr := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
					ThreadID: threadID,
				}); mErr == nil && (metaResp.Thread.Ephemeral || metaResp.Thread.HistoryMode == protocol.ThreadHistoryModeLegacy) {
					fullResp, rErr := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
						ThreadID:     threadID,
						IncludeTurns: protocol.Ptr(true),
					})
					if rErr != nil {
						if isNoRolloutError(rErr) {
							return "", 0, nil
						}
						return "", -1, rErr
					}
					n := len(fullResp.Thread.Turns)
					if n == 0 {
						return "", 0, nil
					}
					idx := n - int(numTurns)
					if idx < 0 {
						idx = 0
					}
					return strings.TrimSpace(fullResp.Thread.Turns[idx].ID), n, nil
				}
				return "", -1, err
			}
			break
		}
		descTurns = append(descTurns, resp.Data...)
		if uint32(len(descTurns)) >= numTurns || resp.NextCursor == nil || strings.TrimSpace(*resp.NextCursor) == "" {
			break
		}
		cursor = resp.NextCursor
	}
	if len(descTurns) == 0 {
		return "", 0, nil
	}
	idx := int(numTurns) - 1
	if idx >= len(descTurns) {
		idx = len(descTurns) - 1
	}
	return strings.TrimSpace(descTurns[idx].ID), len(descTurns), nil
}

// RollbackSession rolls back a thread by numTurns turns using v2 thread/revert
// (or legacy thread/rollback when explicitly connected to a < 0.115.0 server)
// and returns the rehydrated session snapshot.
func (s *Service) RollbackSession(ctx context.Context, sessionID string, numTurns uint32) (HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.rollbackMultiEngineSession(ctx, sess, proj, numTurns)
	}
	if s.usesSharedAntigravityRuntime(sess) {
		return s.rollbackAntigravitySession(ctx, sess, numTurns)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.rollbackClaudeSession(ctx, sess, numTurns)
	}
	if s.isGenericACPSession(sess) {
		return s.rollbackACPSession(ctx, sess, numTurns)
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return HydrateResult{}, errors.New("session has no thread history to roll back")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()
	if err := s.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return HydrateResult{}, err
	}

	profile := s.ProtocolProfile()
	if !profile.UseThreadRevert {
		resp, err := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
			ThreadID: threadID,
			NumTurns: numTurns,
		})
		if err != nil {
			return HydrateResult{}, err
		}
		s.markThreadLoaded(resp.Thread.ID)
		return s.finishSessionRewind(ctx, sess, resp.Thread)
	}

	beforeTurnID, totalTurns, lookupErr := s.resolveBeforeTurnIDForRollbackV2(rpcCtx, proc, threadID, numTurns)
	if lookupErr != nil {
		return HydrateResult{}, lookupErr
	}
	if totalTurns == 0 {
		return s.HydrateSession(ctx, sess.ID)
	}
	if beforeTurnID == "" {
		return HydrateResult{}, errors.New("unable to resolve turn id for thread/revert")
	}
	revResp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: beforeTurnID,
	})
	if err != nil {
		return HydrateResult{}, err
	}
	s.markThreadLoaded(revResp.Thread.ID)
	return s.finishSessionRewind(ctx, sess, revResp.Thread)
}

// RevertSession reverts thread history before beforeTurnID and returns the rehydrated snapshot.
func (s *Service) RevertSession(ctx context.Context, sessionID, beforeTurnID string) (HydrateResult, error) {
	cleanTurn := strings.TrimSpace(beforeTurnID)
	if cleanTurn == "" {
		return HydrateResult{}, errors.New("before_turn_id is required")
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.revertMultiEngineSession(ctx, sess, proj, cleanTurn)
	}
	if s.usesSharedAntigravityRuntime(sess) {
		return s.revertAntigravitySession(ctx, sess, cleanTurn)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.revertClaudeSession(ctx, sess, cleanTurn)
	}
	if s.isGenericACPSession(sess) {
		return s.revertACPSession(ctx, sess, cleanTurn)
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return HydrateResult{}, errors.New("session has no thread history to revert")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()
	if err := s.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return HydrateResult{}, err
	}

	profile := s.ProtocolProfile()
	if !profile.UseThreadRevert {
		numTurns := uint32(1)
		if readResp, rErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
			ThreadID:     threadID,
			IncludeTurns: protocol.Ptr(true),
		}); rErr == nil {
			for i, trn := range readResp.Thread.Turns {
				if trn.ID == cleanTurn {
					numTurns = uint32(len(readResp.Thread.Turns) - i)
					break
				}
			}
		}
		rbResp, rbErr := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
			ThreadID: threadID,
			NumTurns: numTurns,
		})
		if rbErr != nil {
			return HydrateResult{}, rbErr
		}
		s.markThreadLoaded(rbResp.Thread.ID)
		return s.finishSessionRewind(ctx, sess, rbResp.Thread)
	}

	resp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: cleanTurn,
	})
	if err != nil {
		return HydrateResult{}, err
	}
	s.markThreadLoaded(resp.Thread.ID)
	return s.finishSessionRewind(ctx, sess, resp.Thread)
}

func (s *Service) finishSessionRewind(ctx context.Context, sess Session, th protocol.Thread) (HydrateResult, error) {
	s.firstMessages.invalidate(sess.ID)
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)
	s.invalidatePromptSuggestion(sess.ID)

	nextStatus := threadStatusToSessionStatus(th.Status.Value)
	if _, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		st.Status = nextStatus
		st.TurnStartedAt = nil
		st.LastError = ""
		return true
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return s.HydrateSession(ctx, sess.ID)
}

// UnarchiveSession restores an archived session both locally and upstream.
func (s *Service) UnarchiveSession(ctx context.Context, sessionID string) (Session, IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, _, err := s.UnarchiveSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return Session{}, IndexSnapshot{}, err
		}
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	restored, snap, err := s.store.UnarchiveSession(sessionID)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if tid := sess.ActiveNativeThreadID(); tid != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, ok := s.currentProc(); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if _, uErr := proc.Client.Thread.Unarchive(rpcCtx, protocol.ThreadUnarchiveParams{ThreadID: tid}); uErr == nil {
				s.markThreadLoaded(tid)
			}
			cancel()
		}
	}
	s.notifyIndexChanged(snap)
	return restored, s.withPendingCounts(snap), nil
}

// DeleteSession permanently deletes a session locally and invokes Thread.Delete upstream.
func (s *Service) DeleteSession(ctx context.Context, sessionID string) (IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, err := s.DeleteSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return IndexSnapshot{}, err
		}
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return IndexSnapshot{}, ErrSessionNotFound
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
	s.resetSchedulerLoopCount(sessionID)
	if gw := s.Gateway(); gw != nil {
		gw.RevokeSession(sessionID)
	}
	if hc := s.HookChain(); hc != nil {
		hc.ResetSessionWatermarks(sessionID)
	}
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionTurnDiff(sessionID)
	s.clearSessionWarnings(sessionID)
	s.clearSessionStreamState(sessionID)
	s.deletePersistedSchedulerEvents(sessionID)
	s.cleanupSessionMediaDir(sessionID)

	_, snap, err := s.store.DeleteSession(sessionID)
	if err != nil {
		return IndexSnapshot{}, err
	}
	if strings.TrimSpace(sess.WorktreePath) != "" && !sess.IsHiddenChild() {
		NewWorktreeCleanupService(s).OnSessionDeleted(ctx, sess)
	}
	if s.resourceMarkers != nil {
		s.resourceMarkers.ForgetSession(sessionID)
	}
	s.firstMessages.invalidate(sessionID)
	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}
	deletedACP := false
	for _, eng := range engines {
		switch {
		case eng == EngineAntigravity:
			s.deleteAntigravitySessionHistory(sess)
		case eng == EngineClaude:
			s.deleteClaudeSessionHistory(sess)
		case isNonAntigravityACPEngine(eng):
			if !deletedACP {
				deletedACP = true
				s.deleteACPSessionHistory(sess)
			}
		case eng == EngineCodex:
			for _, pt := range sess.ProviderThreads {
				if !strings.EqualFold(strings.TrimSpace(pt.Driver), DriverCodex) {
					continue
				}
				tid := strings.TrimSpace(pt.NativeThreadID)
				if tid == "" {
					continue
				}
				s.unmarkThreadLoaded(tid)
				if proc, _, ok := s.currentProc(); ok {
					rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
					_, _ = proc.Client.Thread.Delete(rpcCtx, protocol.ThreadDeleteParams{ThreadID: tid})
					cancel()
				}
			}
		}
	}
	s.DeleteScheduledTasksForSession(sessionID)
	s.rescheduleAutoArchive()
	s.notifyIndexChanged(snap)
	return s.withPendingCounts(snap), nil
}

// SetSessionSelection persists the user's chosen model, reasoning effort, and service tier
// on an existing session (matching T3 Code's thread.model-selection.set).
// Changing the engine itself is persisted immediately only when the session has not started yet
// (no messages and no native provider thread); on started sessions, cross-engine switching is
// deferred to the next turn so the live session and any open requests remain undisturbed.
func (s *Service) SetSessionSelection(sessionID, engine, model, effort, serviceTier string) (Session, IndexSnapshot, error) {
	return s.SetSessionSelectionFull(sessionID, SessionSelectionUpdate{
		Engine:      engine,
		Model:       model,
		Effort:      effort,
		ServiceTier: serviceTier,
	})
}

// SetSessionSelectionFull persists extended execution selection fields (including Claude
// context window, always-thinking, ultracode, and provider instance ID) on a session.
func (s *Service) SetSessionSelectionFull(sessionID string, upd SessionSelectionUpdate) (Session, IndexSnapshot, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	var rejectErr error
	sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
		if st.IsProviderNativeSubagent() {
			rejectErr = errors.New("provider-native subagents run on their own")
			return false
		}
		curEngine := st.EffectiveEngine()
		wantEngine := curEngine
		if strings.TrimSpace(upd.Engine) != "" {
			wantEngine = NormalizeEngine(upd.Engine)
		}
		if wantEngine != curEngine {
			if st.HasActiveWork() || st.MessageCount > 0 || len(st.ProviderThreads) > 0 {
				rejectErr = errors.New("cross-engine switch on a started session applies on the next sent message")
				return false
			}
			drv, inst := DriverAndInstanceForEngine(wantEngine)
			st.UserSelection.Driver = drv
			st.UserSelection.ProviderInstanceID = inst
			st.UserSelection.ContextWindow = ""
			st.UserSelection.AlwaysThinking = nil
			st.UserSelection.Ultracode = false
		}
		nextInst := strings.TrimSpace(upd.ProviderInstanceID)
		nextModel := strings.TrimSpace(upd.Model)
		nextEffort := strings.TrimSpace(upd.Effort)
		nextTier := strings.TrimSpace(upd.ServiceTier)
		nextCtxWin := strings.TrimSpace(upd.ContextWindow)

		sameBoolPtr := func(a, b *bool) bool {
			if a == nil && b == nil {
				return true
			}
			if a == nil || b == nil {
				return false
			}
			return *a == *b
		}
		changedAny := wantEngine != curEngine
		if nextInst != "" && st.UserSelection.ProviderInstanceID != nextInst {
			st.UserSelection.ProviderInstanceID = nextInst
			changedAny = true
		}
		if st.UserSelection.Model != nextModel {
			st.UserSelection.Model = nextModel
			changedAny = true
		}
		if st.UserSelection.Effort != nextEffort {
			st.UserSelection.Effort = nextEffort
			changedAny = true
		}
		if (nextTier != "" || wantEngine != curEngine) && st.UserSelection.ServiceTier != nextTier {
			st.UserSelection.ServiceTier = nextTier
			changedAny = true
		}
		if nextCtxWin != "" && st.UserSelection.ContextWindow != nextCtxWin {
			st.UserSelection.ContextWindow = nextCtxWin
			changedAny = true
		}
		if upd.AlwaysThinking != nil && !sameBoolPtr(st.UserSelection.AlwaysThinking, upd.AlwaysThinking) {
			v := *upd.AlwaysThinking
			st.UserSelection.AlwaysThinking = &v
			changedAny = true
		}
		if upd.Ultracode != nil && st.UserSelection.Ultracode != *upd.Ultracode {
			st.UserSelection.Ultracode = *upd.Ultracode
			changedAny = true
		}
		return changedAny
	})
	if rejectErr != nil {
		return Session{}, IndexSnapshot{}, rejectErr
	}
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return sess, s.withPendingCounts(snap), nil
}

// MarkSessionRead clears unread status on a session when viewed.
func (s *Service) MarkSessionRead(sessionID string) (Session, IndexSnapshot, error) {
	sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
		nextAcked := st.AckedUnreadKey
		if st.LastUnreadKey != "" {
			nextAcked = st.LastUnreadKey
		}
		if !st.HasUnread && nextAcked == st.AckedUnreadKey {
			return false
		}
		st.HasUnread = false
		st.AckedUnreadKey = nextAcked
		return true
	})
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return sess, s.withPendingCounts(snap), nil
}

func existingNativeThreadSet(snap IndexSnapshot, engine string) map[string]bool {
	normEngine := NormalizeEngine(engine)
	existing := make(map[string]bool)
	record := func(sessions []Session) {
		for _, sess := range sessions {
			if sess.EffectiveEngine() != normEngine {
				continue
			}
			for _, pt := range sess.ProviderThreads {
				if tid := strings.TrimSpace(pt.NativeThreadID); tid != "" {
					existing[tid] = true
				}
			}
			if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
				existing[tid] = true
			}
		}
	}
	record(snap.Sessions)
	record(snap.ArchivedSessions)
	return existing
}

func threadIDFilterSet(threadIDs []string) (map[string]bool, bool) {
	if threadIDs == nil {
		return nil, false
	}
	out := make(map[string]bool, len(threadIDs))
	for _, raw := range threadIDs {
		if tid := strings.TrimSpace(raw); tid != "" {
			out[tid] = true
		}
	}
	return out, true
}

func sortExternalThreadCandidates(candidates []ExternalThreadCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].UpdatedAtMs != candidates[j].UpdatedAtMs {
			return candidates[i].UpdatedAtMs > candidates[j].UpdatedAtMs
		}
		if candidates[i].CreatedAtMs != candidates[j].CreatedAtMs {
			return candidates[i].CreatedAtMs > candidates[j].CreatedAtMs
		}
		return candidates[i].ThreadID < candidates[j].ThreadID
	})
}

func externalTargetProjectsByPath(snap IndexSnapshot, projectID string) (map[string]Project, []Project, error) {
	projByPath := make(map[string]Project, len(snap.Projects))
	var targetProjects []Project
	for _, p := range snap.Projects {
		if projectID != "" && p.ID != projectID {
			continue
		}
		clean := filepath.Clean(p.RootPath)
		projByPath[clean] = p
		if eval, eErr := filepath.EvalSymlinks(clean); eErr == nil {
			projByPath[filepath.Clean(eval)] = p
		}
		targetProjects = append(targetProjects, p)
	}
	if projectID != "" && len(targetProjects) == 0 {
		return nil, nil, ErrProjectNotFound
	}
	return projByPath, targetProjects, nil
}

// ListExternalThreads lists upstream Codex threads matching tracked project workspaces without importing them.
func (s *Service) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]ExternalThreadCandidate, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	snap := s.store.Snapshot()
	projByPath, targetProjects, err := externalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return nil, err
	}
	existing := existingNativeThreadSet(snap, EngineCodex)
	seen := make(map[string]int)
	var out []ExternalThreadCandidate

	fetchScope := func(cwd *string, archived bool) error {
		var cursor *string
		for page := 0; page < 20; page++ {
			params := protocol.ThreadListParams{
				Cursor:   cursor,
				Limit:    protocol.Ptr(uint32(50)),
				Archived: protocol.Ptr(archived),
			}
			if cwd != nil {
				params.Cwd = cwd
			}
			resp, err := proc.Client.Thread.List(rpcCtx, params)
			if err != nil {
				return err
			}
			for _, th := range resp.Data {
				if extractParentThreadFromThread(th) != "" || isSubagentThreadSource(th) {
					continue
				}
				cleanCwd := filepath.Clean(th.Cwd)
				if eval, eErr := filepath.EvalSymlinks(cleanCwd); eErr == nil {
					cleanCwd = filepath.Clean(eval)
				}
				if _, matched := projByPath[cleanCwd]; !matched {
					continue
				}
				tid := strings.TrimSpace(th.ID)
				if tid == "" {
					continue
				}
				name := strings.TrimSpace(derefString(th.Name))
				cand := ExternalThreadCandidate{
					ThreadID:        tid,
					Title:           firstNonEmptyString(name, th.Preview),
					Preview:         strings.TrimSpace(th.Preview),
					Model:           strings.TrimSpace(derefString(th.Model)),
					CreatedAtMs:     unixSecOrMsToMs(th.CreatedAt),
					UpdatedAtMs:     unixSecOrMsToMs(th.UpdatedAt),
					Archived:        archived,
					AlreadyImported: existing[tid],
				}
				if idx, dup := seen[tid]; dup {
					if out[idx].Archived && !cand.Archived {
						out[idx] = cand
					}
					continue
				}
				seen[tid] = len(out)
				out = append(out, cand)
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
		return nil
	}

	if projectID != "" {
		cwd := targetProjects[0].RootPath
		if err := fetchScope(&cwd, false); err != nil {
			return nil, err
		}
		if includeArchived {
			if err := fetchScope(&cwd, true); err != nil {
				return nil, err
			}
		}
	} else {
		if err := fetchScope(nil, false); err != nil {
			return nil, err
		}
		if includeArchived {
			if err := fetchScope(nil, true); err != nil {
				return nil, err
			}
		}
	}

	sortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalThreads fetches upstream Codex threads and imports any matching tracked project workspaces.
func (s *Service) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool) (int, IndexSnapshot, error) {
	return s.SyncExternalThreadsSelected(ctx, projectID, includeArchived, nil)
}

// SyncExternalThreadsSelected imports upstream Codex threads matching tracked project workspaces,
// optionally restricted to threadIDs when threadIDs is non-nil.
func (s *Service) SyncExternalThreadsSelected(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, IndexSnapshot, error) {
	snap := s.store.Snapshot()
	projByPath, targetProjects, err := externalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return 0, IndexSnapshot{}, err
	}
	filterSet, filtered := threadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		return 0, s.Index(), nil
	}

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return 0, IndexSnapshot{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	imported := 0
	fetchScope := func(cwd *string, archived bool) error {
		var cursor *string
		for page := 0; page < 20; page++ {
			params := protocol.ThreadListParams{
				Cursor:   cursor,
				Limit:    protocol.Ptr(uint32(50)),
				Archived: protocol.Ptr(archived),
			}
			if cwd != nil {
				params.Cwd = cwd
			}
			resp, err := proc.Client.Thread.List(rpcCtx, params)
			if err != nil {
				return err
			}
			var parents []protocol.Thread
			var subagents []protocol.Thread
			for _, th := range resp.Data {
				if extractParentThreadFromThread(th) != "" || isSubagentThreadSource(th) {
					subagents = append(subagents, th)
				} else {
					parents = append(parents, th)
				}
			}
			for _, th := range parents {
				if filtered && !filterSet[strings.TrimSpace(th.ID)] {
					continue
				}
				cleanCwd := filepath.Clean(th.Cwd)
				if eval, eErr := filepath.EvalSymlinks(cleanCwd); eErr == nil {
					cleanCwd = filepath.Clean(eval)
				}
				proj, matched := projByPath[cleanCwd]
				if !matched {
					continue
				}
				name := strings.TrimSpace(derefString(th.Name))
				rec := ThreadImportRecord{
					ThreadID:    th.ID,
					Title:       firstNonEmptyString(name, th.Preview),
					TitleAuto:   name == "",
					Model:       derefString(th.Model),
					CreatedAtMs: unixSecOrMsToMs(th.CreatedAt),
					UpdatedAtMs: unixSecOrMsToMs(th.UpdatedAt),
					Archived:    archived,
					Status:      threadStatusToSessionStatus(th.Status.Value),
				}
				if th.ForkedFromID != nil {
					rec.ForkedFromID = *th.ForkedFromID
				}
				if th.ReasoningEffort != nil {
					rec.ReasoningEffort = string(*th.ReasoningEffort)
				}
				if _, changed, iErr := s.store.ImportExternalThread(proj.ID, rec); iErr == nil && changed {
					imported++
				}
			}
			for _, th := range subagents {
				parentThreadID := extractParentThreadFromThread(th)
				if parentThreadID == "" {
					continue
				}
				if filtered && !filterSet[parentThreadID] {
					continue
				}
				parentSess, _, ok := s.store.FindSessionByThreadIDAny(parentThreadID)
				if !ok {
					// Never import orphan subagent threads as top-level sidebar sessions.
					continue
				}
				s.registerChildThread(parentThreadID, th.ID)
				if archived {
					continue
				}
				agentPath, role, nickname := extractSubagentMetaFromThread(th)
				name := strings.TrimSpace(derefString(th.Name))
				title := firstNonEmptyString(name, FormatSubagentDisplayTitle(agentPath, firstNonEmptyString(role, nickname), th.Preview, th.ID))
				status := subagentStatusFromThreadStatus(th.Status.Value)
				opts := UpsertSubagentSessionOptions{
					ParentSessionID: parentSess.ID,
					ParentThreadID:  parentThreadID,
					ThreadID:        th.ID,
					SubagentID:      "codex:" + th.ID,
					AgentPath:       agentPath,
					Role:            firstNonEmptyString(role, nickname),
					Title:           title,
					Origin:          SubagentOriginProviderNative,
					Status:          status,
					Model:           derefString(th.Model),
					StartedAtMs:     unixSecOrMsToMs(th.CreatedAt),
				}
				if th.ReasoningEffort != nil {
					opts.ReasoningEffort = string(*th.ReasoningEffort)
				}
				if IsSubagentSettledStatus(status) {
					opts.CompletedAtMs = unixSecOrMsToMs(th.UpdatedAt)
				}
				if _, _, changed, uErr := s.store.UpsertSubagentSession(opts); uErr == nil && changed {
					imported++
				}
			}
			if resp.NextCursor == nil || *resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
		return nil
	}

	if projectID != "" {
		cwd := targetProjects[0].RootPath
		if err := fetchScope(&cwd, false); err != nil {
			return imported, s.Index(), err
		}
		if includeArchived {
			if err := fetchScope(&cwd, true); err != nil {
				return imported, s.Index(), err
			}
		}
	} else {
		if err := fetchScope(nil, false); err != nil {
			return imported, s.Index(), err
		}
		if includeArchived {
			if err := fetchScope(nil, true); err != nil {
				return imported, s.Index(), err
			}
		}
	}

	latest := s.Index()
	if imported > 0 {
		s.notifyIndexChanged(latest)
	}
	return imported, latest, nil
}

// ListThreads calls protocol Thread.List directly.
func (s *Service) ListThreads(ctx context.Context, params protocol.ThreadListParams) (protocol.ThreadListResponse, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return proc.Client.Thread.List(rpcCtx, params)
}

// ListThreadsJSON calls protocol Thread.ListJSON directly with full filter semantics.
func (s *Service) ListThreadsJSON(ctx context.Context, params protocol.ThreadListParamsJSON) (protocol.ThreadListResponse, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return proc.Client.Thread.ListJSON(rpcCtx, params)
}

// ListThreadsRaw decodes raw JSON filters into ThreadListParamsJSON and queries Thread.ListJSON.
func (s *Service) ListThreadsRaw(ctx context.Context, payload json.RawMessage) (protocol.ThreadListResponse, error) {
	var params protocol.ThreadListParamsJSON
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &params); err != nil {
			return protocol.ThreadListResponse{}, err
		}
	}
	return s.ListThreadsJSON(ctx, params)
}

// ListLoadedThreads lists currently loaded thread IDs in the Codex runtime.
func (s *Service) ListLoadedThreads(ctx context.Context, cursor string, limit uint32) (protocol.ThreadLoadedListResponse, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadLoadedListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	params := protocol.ThreadLoadedListParams{}
	if strings.TrimSpace(cursor) != "" {
		params.Cursor = protocol.Ptr(strings.TrimSpace(cursor))
	}
	if limit > 0 {
		params.Limit = protocol.Ptr(limit)
	}
	return proc.Client.Thread.LoadedList(rpcCtx, params)
}

// ListThreadTurns calls protocol Thread.TurnsList for a session's thread.
func (s *Service) ListThreadTurns(ctx context.Context, sessionID, cursor string, limit uint32, asc bool) (protocol.ThreadTurnsListResponse, error) {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return protocol.ThreadTurnsListResponse{}, ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return protocol.ThreadTurnsListResponse{}, nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadTurnsListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	dir := protocol.SortDirectionDesc
	if asc {
		dir = protocol.SortDirectionAsc
	}
	view := protocol.TurnItemsViewFull
	if s.ProtocolProfile().UsePaginatedHydration {
		view = protocol.TurnItemsViewSummary
	}
	params := protocol.ThreadTurnsListParams{
		ThreadID:      threadID,
		SortDirection: &dir,
		ItemsView:     &view,
	}
	if strings.TrimSpace(cursor) != "" {
		params.Cursor = protocol.Ptr(strings.TrimSpace(cursor))
	}
	if limit > 0 {
		params.Limit = protocol.Ptr(limit)
	}
	return proc.Client.Thread.TurnsList(rpcCtx, params)
}

// ListThreadItems calls protocol Thread.ItemsList for a session's thread.
func (s *Service) ListThreadItems(ctx context.Context, sessionID, turnID, cursor string, limit uint32) (protocol.ThreadItemsListResponse, error) {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return protocol.ThreadItemsListResponse{}, ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return protocol.ThreadItemsListResponse{}, nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return protocol.ThreadItemsListResponse{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	params := protocol.ThreadItemsListParams{
		ThreadID: threadID,
	}
	if strings.TrimSpace(turnID) != "" {
		params.TurnID = protocol.Ptr(strings.TrimSpace(turnID))
	}
	if strings.TrimSpace(cursor) != "" {
		params.Cursor = protocol.Ptr(strings.TrimSpace(cursor))
	}
	if limit > 0 {
		params.Limit = protocol.Ptr(limit)
	}
	return proc.Client.Thread.ItemsList(rpcCtx, params)
}

// GetThreadGoal reads and persists the current GoalState for sessionID.
func (s *Service) GetThreadGoal(ctx context.Context, sessionID string) (*GoalState, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || sess.EffectiveEngine() != EngineCodex || s.hasRegisteredSlashHandlers() {
		return cloneGoal(sess.Schedulers.Goal), nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := proc.Client.Thread.GoalGet(rpcCtx, protocol.ThreadGoalGetParams{ThreadID: threadID})
	if err != nil {
		return nil, err
	}
	goal := convertProtocolGoal(resp.Goal)
	s.applyGoalUpdate(sess.ID, threadID, goal, false)
	return cloneGoal(goal), nil
}

// SetThreadGoal creates or updates a session's GoalState (and syncs Thread.GoalSet on Codex).
func (s *Service) SetThreadGoal(ctx context.Context, opts ThreadGoalSetOptions) (*GoalState, error) {
	return s.setThreadGoal(ctx, opts, true)
}

func (s *Service) setThreadGoal(ctx context.Context, opts ThreadGoalSetOptions, emit bool) (*GoalState, error) {
	sess, proj, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if sess.EffectiveEngine() != EngineCodex || s.hasRegisteredSlashHandlers() {
		nowMs := time.Now().UnixMilli()
		next := sess.Schedulers.Goal.Clone()
		if next == nil {
			next = &GoalState{CreatedAt: nowMs}
		}
		if obj := strings.TrimSpace(opts.Objective); obj != "" {
			next.Objective = obj
		}
		if st := strings.TrimSpace(opts.Status); st != "" {
			next.Status = st
		} else if next.Status == "" {
			next.Status = "active"
		}
		if opts.MaxTurns > 0 {
			next.MaxTurns = opts.MaxTurns
		}
		if opts.DeadlineUnix > 0 {
			next.DeadlineUnix = opts.DeadlineUnix
		}
		if opts.ClearBudget {
			next.MaxTokens = 0
		} else if opts.TokenBudget != nil {
			next.MaxTokens = *opts.TokenBudget
		}
		next.UpdatedAt = nowMs
		s.applyGoalUpdate(sess.ID, sess.ActiveNativeThreadID(), next, emit)
		return cloneGoal(next), nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return nil, err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		_, _, _, _ = s.store.UpdateSessionAny(sess.ID, false, func(st *Session) bool {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
			return true
		})
	}
	origin := protocol.ThreadGoalMutationOriginUser
	params := protocol.ThreadGoalSetParams{
		ThreadID: threadID,
		Origin:   &origin,
	}
	if obj := strings.TrimSpace(opts.Objective); obj != "" {
		params.Objective = protocol.Ptr(obj)
	}
	if st := strings.TrimSpace(opts.Status); st != "" {
		gs := protocol.ThreadGoalStatus(st)
		params.Status = &gs
	}
	if opts.ClearBudget {
		params.TokenBudget = protocol.OptionalNullable[int64]{Present: true, Value: nil}
	} else if opts.TokenBudget != nil {
		v := *opts.TokenBudget
		params.TokenBudget = protocol.OptionalNullable[int64]{Present: true, Value: &v}
	}
	resp, err := proc.Client.Thread.GoalSet(rpcCtx, params)
	if err != nil {
		return nil, err
	}
	goal := convertProtocolGoal(&resp.Goal)
	if goal != nil {
		if opts.MaxTurns > 0 {
			goal.MaxTurns = opts.MaxTurns
		}
		if opts.DeadlineUnix > 0 {
			goal.DeadlineUnix = opts.DeadlineUnix
		}
	}
	s.applyGoalUpdate(sess.ID, threadID, goal, emit)
	return cloneGoal(goal), nil
}

// ClearThreadGoal clears the active goal for sessionID.
func (s *Service) ClearThreadGoal(ctx context.Context, sessionID string) error {
	return s.clearThreadGoal(ctx, sessionID, true)
}

func (s *Service) clearThreadGoal(ctx context.Context, sessionID string, emit bool) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || sess.EffectiveEngine() != EngineCodex || s.hasRegisteredSlashHandlers() {
		s.applyGoalUpdate(sess.ID, threadID, nil, emit)
		return nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	origin := protocol.ThreadGoalMutationOriginUser
	if _, err := proc.Client.Thread.GoalClear(rpcCtx, protocol.ThreadGoalClearParams{
		ThreadID: threadID,
		Origin:   &origin,
	}); err != nil {
		return err
	}
	s.applyGoalUpdate(sess.ID, threadID, nil, emit)
	return nil
}

// AddThreadAttachment registers an attachment identity on a session's thread.
func (s *Service) AddThreadAttachment(ctx context.Context, sessionID, attType, identityKey string, payload json.RawMessage) (ThreadAttachmentMeta, string, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ThreadAttachmentMeta{}, "", ErrSessionNotFound
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return ThreadAttachmentMeta{}, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return ThreadAttachmentMeta{}, "", err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	resp, err := proc.Client.Thread.AttachmentAdd(rpcCtx, protocol.ThreadAttachmentAddParams{
		ThreadID:       threadID,
		AttachmentType: attType,
		IdentityKey:    identityKey,
		Payload:        payload,
	})
	if err != nil {
		return ThreadAttachmentMeta{}, "", err
	}
	return ThreadAttachmentMeta{
		ID:             resp.Attachment.ID,
		AttachmentType: resp.Attachment.AttachmentType,
		IdentityKey:    resp.Attachment.IdentityKey,
		CreatedAt:      resp.Attachment.CreatedAt,
		Payload:        resp.Attachment.Payload,
	}, string(resp.Outcome), nil
}

// ListThreadAttachments lists attachments stored on a session's thread.
func (s *Service) ListThreadAttachments(ctx context.Context, sessionID, cursor string, limit uint32) ([]ThreadAttachmentMeta, string, error) {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return nil, "", ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return nil, "", nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	params := protocol.ThreadAttachmentListParams{ThreadID: threadID}
	if strings.TrimSpace(cursor) != "" {
		params.Cursor = protocol.Ptr(strings.TrimSpace(cursor))
	}
	if limit > 0 {
		params.Limit = protocol.Ptr(limit)
	}
	resp, err := proc.Client.Thread.AttachmentList(rpcCtx, params)
	if err != nil {
		return nil, "", err
	}
	out := make([]ThreadAttachmentMeta, 0, len(resp.Data))
	for _, att := range resp.Data {
		out = append(out, ThreadAttachmentMeta{
			ID:             att.ID,
			AttachmentType: att.AttachmentType,
			IdentityKey:    att.IdentityKey,
			CreatedAt:      att.CreatedAt,
			Payload:        att.Payload,
		})
	}
	return out, derefString(resp.NextCursor), nil
}

// RemoveThreadAttachment removes an attachment identity from a session's thread.
func (s *Service) RemoveThreadAttachment(ctx context.Context, sessionID, attType, identityKey string) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = proc.Client.Thread.AttachmentRemove(rpcCtx, protocol.ThreadAttachmentRemoveParams{
		ThreadID:       threadID,
		AttachmentType: attType,
		IdentityKey:    identityKey,
	})
	return err
}

// ListThreadAttachmentOwners returns threads owning the specified attachment identity.
func (s *Service) ListThreadAttachmentOwners(ctx context.Context, attType, identityKey, cursor string, limit uint32, archived *bool) ([]ThreadAttachmentOwnerMeta, string, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return nil, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	params := protocol.ThreadAttachmentOwnerListParams{
		AttachmentType: attType,
		IdentityKey:    identityKey,
		Archived:       archived,
	}
	if strings.TrimSpace(cursor) != "" {
		params.Cursor = protocol.Ptr(strings.TrimSpace(cursor))
	}
	if limit > 0 {
		params.Limit = protocol.Ptr(limit)
	}
	resp, err := proc.Client.Thread.AttachmentOwnerList(rpcCtx, params)
	if err != nil {
		return nil, "", err
	}
	out := make([]ThreadAttachmentOwnerMeta, 0, len(resp.Data))
	for _, o := range resp.Data {
		out = append(out, ThreadAttachmentOwnerMeta{ThreadID: o.ThreadID, Archived: o.Archived})
	}
	return out, derefString(resp.NextCursor), nil
}

// UpdateThreadMetadata patches stored Git metadata on a session's thread.
func (s *Service) UpdateThreadMetadata(ctx context.Context, patch ThreadMetadataPatch) error {
	sess, _, ok := s.store.FindSession(patch.SessionID)
	if !ok {
		return ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return errors.New("session has no underlying codex thread")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	gitPatch := &protocol.ThreadMetadataGitInfoUpdateParams{}
	if patch.ClearBranch {
		gitPatch.Branch = protocol.OptionalNullable[string]{Present: true, Value: nil}
	} else if patch.Branch != nil {
		v := *patch.Branch
		gitPatch.Branch = protocol.OptionalNullable[string]{Present: true, Value: &v}
	}
	if patch.ClearOriginURL {
		gitPatch.OriginURL = protocol.OptionalNullable[string]{Present: true, Value: nil}
	} else if patch.OriginURL != nil {
		v := *patch.OriginURL
		gitPatch.OriginURL = protocol.OptionalNullable[string]{Present: true, Value: &v}
	}
	if patch.ClearSHA {
		gitPatch.SHA = protocol.OptionalNullable[string]{Present: true, Value: nil}
	} else if patch.SHA != nil {
		v := *patch.SHA
		gitPatch.SHA = protocol.OptionalNullable[string]{Present: true, Value: &v}
	}
	_, err = proc.Client.Thread.MetadataUpdate(rpcCtx, protocol.ThreadMetadataUpdateParams{
		ThreadID: threadID,
		GitInfo:  gitPatch,
	})
	return err
}

// RunThreadShellCommand invokes Thread.ShellCommand within the session thread's context.
func (s *Service) RunThreadShellCommand(ctx context.Context, sessionID, command string, timeoutMs *int64) error {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	_, err = proc.Client.Thread.ShellCommand(rpcCtx, protocol.ThreadShellCommandParams{
		ThreadID:  threadID,
		Command:   command,
		TimeoutMs: timeoutMs,
	})
	return err
}

// ApproveGuardianAction forwards a user approval override for a guardian-denied action.
func (s *Service) ApproveGuardianAction(ctx context.Context, sessionID string, event json.RawMessage) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return errors.New("session has no underlying codex thread")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = proc.Client.Thread.ApproveGuardianDeniedAction(rpcCtx, protocol.ThreadApproveGuardianDeniedActionParams{
		ThreadID: threadID,
		Event:    event,
	})
	return err
}

// InjectThreadItems appends raw Responses API items to a session thread's history.
func (s *Service) InjectThreadItems(ctx context.Context, sessionID string, items []json.RawMessage) error {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, NormalizeRuntimeMode(sess.RuntimeMode))
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	_, err = proc.Client.Thread.InjectItems(rpcCtx, protocol.ThreadInjectItemsParams{
		ThreadID: threadID,
		Items:    items,
	})
	if err != nil {
		return err
	}
	s.retainInjectedContextItems(sess.ID, items)
	return nil
}

// UnsubscribeSessionThread unsubscribes from a loaded thread and clears loaded state.
func (s *Service) UnsubscribeSessionThread(ctx context.Context, sessionID string) (string, error) {
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return "", ErrSessionNotFound
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return string(protocol.ThreadUnsubscribeStatusNotLoaded), nil
	}
	proc, _, ok := s.currentProc()
	if !ok {
		s.unmarkThreadLoaded(threadID)
		return string(protocol.ThreadUnsubscribeStatusNotLoaded), nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := proc.Client.Thread.Unsubscribe(rpcCtx, protocol.ThreadUnsubscribeParams{
		ThreadID: threadID,
	})
	s.unmarkThreadLoaded(threadID)
	if err != nil {
		return "", err
	}
	return string(resp.Status), nil
}

// StartReview launches a native Codex inline code review turn on sessionID.
func (s *Service) StartReview(ctx context.Context, opts ReviewStartOptions) (Session, string, error) {
	sess, proj, ok := s.store.FindSession(opts.SessionID)
	if !ok {
		return Session{}, "", ErrSessionNotFound
	}
	if sess.EffectiveEngine() != EngineCodex {
		return Session{}, "", errors.New("inline code review is only supported on Codex sessions")
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return Session{}, "", fmt.Errorf("project directory unavailable: %w", err)
	}
	target, err := buildReviewTarget(opts)
	if err != nil {
		return Session{}, "", err
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return Session{}, "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()

	effRuntime := NormalizeRuntimeMode(sess.RuntimeMode)
	threadID, resolvedModel, resolvedEffort, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, effRuntime)
	if err != nil {
		return Session{}, "", err
	}
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sess.ID, false, nowMs)
	s.clearHeldTurnCompletion(sess.ID)
	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		if resolvedModel != "" && st.UserSelection.Model == "" {
			st.UserSelection.Model = resolvedModel
		}
		if resolvedEffort != "" && st.UserSelection.Effort == "" {
			st.UserSelection.Effort = resolvedEffort
		}
	})
	if err != nil {
		return Session{}, "", err
	}
	s.notifyIndexChanged(snap)

	pending := s.beginTurnStart(sess.ID)
	resp, err := proc.Client.Review.Start(rpcCtx, protocol.ReviewStartParams{
		ThreadID: threadID,
		Target:   target,
		Delivery: protocol.Ptr(protocol.ReviewDeliveryInline),
	})
	if err != nil {
		s.abortTurnStart(sess.ID, pending)
		s.clearTurnCycleStartedAt(sess.ID)
		failed, failSnap, _ := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.Status = "error"
			st.TurnStartedAt = nil
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(failSnap)
		return failed, "", err
	}
	_ = s.finishTurnStart(sess.ID, pending, resp.Turn.ID)
	return updated, resp.Turn.ID, nil
}

func buildReviewTarget(opts ReviewStartOptions) (protocol.ReviewTargetWrapper, error) {
	kind := strings.TrimSpace(opts.TargetKind)
	switch kind {
	case "", "uncommittedChanges":
		return protocol.ReviewTargetWrapper{Value: &protocol.UncommittedChangesReviewTarget{}}, nil
	case "baseBranch":
		br := strings.TrimSpace(opts.Branch)
		if br == "" {
			return protocol.ReviewTargetWrapper{}, errors.New("branch is required for baseBranch review target")
		}
		return protocol.ReviewTargetWrapper{Value: &protocol.BaseBranchReviewTarget{Branch: br}}, nil
	case "commit":
		sha := strings.TrimSpace(opts.CommitSHA)
		if sha == "" {
			return protocol.ReviewTargetWrapper{}, errors.New("commit_sha is required for commit review target")
		}
		var titlePtr *string
		if t := strings.TrimSpace(opts.CommitTitle); t != "" {
			titlePtr = &t
		}
		return protocol.ReviewTargetWrapper{Value: &protocol.CommitReviewTarget{SHA: sha, Title: titlePtr}}, nil
	case "custom":
		instr := strings.TrimSpace(opts.Instructions)
		if instr == "" {
			return protocol.ReviewTargetWrapper{}, errors.New("instructions are required for custom review target")
		}
		return protocol.ReviewTargetWrapper{Value: &protocol.CustomReviewTarget{Instructions: instr}}, nil
	default:
		return protocol.ReviewTargetWrapper{}, fmt.Errorf("unsupported review target %q", opts.TargetKind)
	}
}

func (s *Service) applyGoalUpdate(sessionID, threadID string, goal *GoalState, emit bool) {
	if _, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
		if goalsEqual(st.Schedulers.Goal, goal) {
			return false
		}
		st.Schedulers.Goal = cloneGoal(goal)
		return true
	}); err == nil && changed {
		s.notifyIndexChanged(snap)
	}
	if !emit {
		return
	}
	if goal == nil {
		s.emitEvent(SessionEvent{
			Type:      "thread_goal_cleared",
			SessionID: sessionID,
			ThreadID:  threadID,
		})
		return
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_goal_updated",
		SessionID: sessionID,
		ThreadID:  threadID,
		Goal:      cloneGoal(goal),
	})
}

func (s *Service) emitStoredGoalUpdate(sessionID string) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	s.applyGoalUpdate(sess.ID, sess.ActiveNativeThreadID(), cloneGoal(sess.Schedulers.Goal), true)
}

func goalsEqual(a, b *GoalState) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func convertProtocolGoal(g *protocol.ThreadGoal) *GoalState {
	if g == nil {
		return nil
	}
	var maxTokens int64
	if g.TokenBudget != nil && *g.TokenBudget > 0 {
		maxTokens = *g.TokenBudget
	}
	return &GoalState{
		Objective:       g.Objective,
		Status:          string(g.Status),
		MaxTokens:       maxTokens,
		UsedTokens:      g.TokensUsed,
		TimeUsedSeconds: g.TimeUsedSeconds,
		CreatedAt:       unixSecOrMsToMs(g.CreatedAt),
		UpdatedAt:       unixSecOrMsToMs(g.UpdatedAt),
	}
}

func threadStatusToSessionStatus(status protocol.ThreadStatus) string {
	switch status.(type) {
	case protocol.ThreadStatusActive, *protocol.ThreadStatusActive:
		return "running"
	case protocol.ThreadStatusSystemError, *protocol.ThreadStatusSystemError:
		return "error"
	default:
		return "idle"
	}
}

func unixSecOrMsToMs(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	if ts < 1_000_000_000_000 {
		return ts * 1000
	}
	return ts
}
