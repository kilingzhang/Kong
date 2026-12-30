//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	sessionWakeRetryDelays  = []time.Duration{250 * time.Millisecond, 1 * time.Second}
	sessionWakeRestartGrace = 15 * time.Second
)

type sessionWakeTarget struct {
	parentSessionID string
	device          string // the parent's computer, empty for this one
	childTitle      string
}

// registerSessionWakeOnDone has the parent hear how the child's work ends.
// device is the parent's computer, empty for this one.
func (s *Service) registerSessionWakeOnDone(childSessionID, device, parentSessionID, childTitle string) {
	cid := strings.TrimSpace(childSessionID)
	pid := strings.TrimSpace(parentSessionID)
	if cid == "" || pid == "" || cid == pid {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	if ps.wakeByChild == nil {
		ps.wakeByChild = make(map[string]sessionWakeTarget)
	}
	ps.wakeByChild[cid] = sessionWakeTarget{
		parentSessionID: pid,
		device:          device,
		childTitle:      strings.TrimSpace(childTitle),
	}
	delete(ps.wakeInFlight, cid)
	for qID, b := range ps.queuedWakeByTurnID {
		if b.childSessionID == cid {
			delete(ps.queuedWakeByTurnID, qID)
		}
	}
	ps.mu.Unlock()
	if s.store != nil {
		if _, snap, changed, err := s.store.UpdateSessionAny(cid, false, func(st *agentproto.Session) bool {
			mod := false
			if st.Lineage.WakeParentSessionID != pid || st.Lineage.SpawnedByDevice != device {
				st.Lineage.WakeParentSessionID, st.Lineage.SpawnedByDevice = pid, device
				mod = true
			}
			if strings.TrimSpace(st.Lineage.SpawnedBySessionID) == "" {
				st.Lineage.SpawnedBySessionID = pid
				mod = true
			}
			return mod
		}); err == nil && changed {
			s.notifyIndexChanged(snap)
		}
	}
}

func (s *Service) clearSessionWakeWatcher(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	delete(ps.wakeByChild, sid)
	delete(ps.wakeInFlight, sid)
	for childID, target := range ps.wakeByChild {
		if target.parentSessionID == sid {
			delete(ps.wakeByChild, childID)
			delete(ps.wakeInFlight, childID)
		}
	}
	for qID, b := range ps.queuedWakeByTurnID {
		if b.childSessionID == sid || b.parentSessionID == sid {
			delete(ps.queuedWakeByTurnID, qID)
		}
	}
	ps.mu.Unlock()
	if s.store != nil {
		var latestSnap agentproto.IndexSnapshot
		anyChanged := false
		if _, snap, changed, err := s.store.UpdateSessionAny(sid, false, func(st *agentproto.Session) bool {
			p := strings.TrimSpace(st.Lineage.WakeParentSessionID)
			if p == "" {
				return false
			}
			if strings.TrimSpace(st.Lineage.SpawnedBySessionID) == "" && p != st.ID {
				st.Lineage.SpawnedBySessionID = p
			}
			st.Lineage.WakeParentSessionID = ""
			return true
		}); err == nil && changed {
			latestSnap = snap
			anyChanged = true
		}
		snap := s.store.Snapshot()
		for _, sess := range snap.Sessions {
			if strings.TrimSpace(sess.Lineage.WakeParentSessionID) == sid {
				if _, uSnap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
					p := strings.TrimSpace(st.Lineage.WakeParentSessionID)
					if p != sid {
						return false
					}
					if strings.TrimSpace(st.Lineage.SpawnedBySessionID) == "" && p != st.ID {
						st.Lineage.SpawnedBySessionID = p
					}
					st.Lineage.WakeParentSessionID = ""
					return true
				}); err == nil && changed {
					latestSnap = uSnap
					anyChanged = true
				}
			}
		}
		if anyChanged {
			s.notifyIndexChanged(latestSnap)
		}
	}
}

func (s *Service) consumeSessionWakeWatcher(childSessionID, expectedParentID string) {
	cid := strings.TrimSpace(childSessionID)
	wantParent := strings.TrimSpace(expectedParentID)
	if cid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	delete(ps.wakeByChild, cid)
	delete(ps.wakeInFlight, cid)
	for qID, b := range ps.queuedWakeByTurnID {
		if b.childSessionID == cid {
			delete(ps.queuedWakeByTurnID, qID)
		}
	}
	ps.mu.Unlock()
	if s.store != nil {
		if _, snap, changed, err := s.store.UpdateSessionAny(cid, false, func(st *agentproto.Session) bool {
			p := strings.TrimSpace(st.Lineage.WakeParentSessionID)
			if p == "" || (wantParent != "" && p != wantParent) {
				return false
			}
			if strings.TrimSpace(st.Lineage.SpawnedBySessionID) == "" && p != st.ID {
				st.Lineage.SpawnedBySessionID = p
			}
			st.Lineage.WakeParentSessionID = ""
			return true
		}); err == nil && changed {
			s.notifyIndexChanged(snap)
		}
	}
}

// holdEnding counts a session as at work while its end is on the way to the
// chat that waits for it, and returns what ends that. Between the end of its
// turn and the start of the turn it wakes nothing else shows that work goes
// on, and a stop of an idle server fell into that gap: the answer of a bot's
// helper never reached its chat
// (docs/incidents/2026-12-26-an-update-cut-off-a-helpers-answer.md).
func (s *Service) holdEnding(sessionID string) (release func()) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return func() {}
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	if ps.ending == nil {
		ps.ending = make(map[string]int)
	}
	ps.ending[id]++
	ps.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			ps.mu.Lock()
			if ps.ending[id]--; ps.ending[id] <= 0 {
				delete(ps.ending, id)
			}
			ps.mu.Unlock()
		})
	}
}

// endingSessionIDs adds the sessions whose end is on its way to seen.
func (s *Service) endingSessionIDs(seen map[string]struct{}) map[string]struct{} {
	ps := s.proposalStore()
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if len(ps.ending) == 0 {
		return seen
	}
	if seen == nil {
		seen = make(map[string]struct{}, len(ps.ending))
	}
	for id := range ps.ending {
		seen[id] = struct{}{}
	}
	return seen
}

func (s *Service) releaseSessionWakeInFlight(childSessionID string) {
	cid := strings.TrimSpace(childSessionID)
	if cid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	delete(ps.wakeInFlight, cid)
	ps.mu.Unlock()
}

func (s *Service) bindQueuedSessionWake(queueTurnID, childSessionID, parentSessionID string) {
	qid := strings.TrimSpace(queueTurnID)
	cid := strings.TrimSpace(childSessionID)
	pid := strings.TrimSpace(parentSessionID)
	if qid == "" || cid == "" || pid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	if ps.queuedWakeByTurnID == nil {
		ps.queuedWakeByTurnID = make(map[string]wakeQueueBinding)
	}
	if ps.wakeInFlight == nil {
		ps.wakeInFlight = make(map[string]bool)
	}
	ps.queuedWakeByTurnID[qid] = wakeQueueBinding{
		childSessionID:  cid,
		parentSessionID: pid,
	}
	ps.wakeInFlight[cid] = true
	ps.mu.Unlock()
}

func (s *Service) onQueuedSessionWakeDispatched(queueTurnID string) {
	qid := strings.TrimSpace(queueTurnID)
	if qid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	b, ok := ps.queuedWakeByTurnID[qid]
	if ok {
		delete(ps.queuedWakeByTurnID, qid)
	}
	ps.mu.Unlock()
	if !ok {
		return
	}
	s.consumeSessionWakeWatcher(b.childSessionID, b.parentSessionID)
	s.diagEvent("agent", "session_wake.delivered", map[string]any{
		"child_session_id":  b.childSessionID,
		"parent_session_id": b.parentSessionID,
		"mode":              "queued_dispatched",
	})
}

func (s *Service) unbindQueuedSessionWake(queueTurnID string) {
	qid := strings.TrimSpace(queueTurnID)
	if qid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	delete(ps.queuedWakeByTurnID, qid)
	ps.mu.Unlock()
}

func (s *Service) onQueuedSessionWakeDiscarded(queueTurnID string) {
	qid := strings.TrimSpace(queueTurnID)
	if qid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	b, ok := ps.queuedWakeByTurnID[qid]
	if ok {
		delete(ps.queuedWakeByTurnID, qid)
	}
	ps.mu.Unlock()
	if !ok {
		return
	}
	s.consumeSessionWakeWatcher(b.childSessionID, b.parentSessionID)
}

func (s *Service) hasPendingWakeChildren(parentSessionID string) bool {
	pid := strings.TrimSpace(parentSessionID)
	if s == nil || s.store == nil || pid == "" {
		return false
	}
	snap := s.store.Snapshot()
	for _, sess := range snap.Sessions {
		if sess.ArchivedAt == nil && sess.Lineage.SpawnedByDevice == "" && strings.TrimSpace(sess.Lineage.WakeParentSessionID) == pid {
			return true
		}
	}
	here := s.thisComputer()
	return len(sessionsElsewhere(s.otherComputers(), nil, func(_ SessionComputer, sess agentproto.Session) bool {
		return sess.ArchivedAt == nil && sess.Lineage.SpawnedByDevice == here && sess.Lineage.WakeParentSessionID == pid
	})) > 0
}

func (s *Service) wakeSummaryFallback(child agentproto.Session, normStatus string) string {
	if normStatus == "failed" {
		if errText := strings.TrimSpace(child.LastError); errText != "" {
			return errText
		}
	}
	if s != nil && s.store != nil {
		_, proj, _ := s.store.FindSessionAny(child.ID)
		if snap, ok, err := s.loadPersistedHistory(context.Background(), child, proj, HistoryLoadOptions{AllowSpawn: false}); err == nil && ok {
			for i := len(snap.Turns) - 1; i >= 0; i-- {
				items := snap.Turns[i].Items
				for j := len(items) - 1; j >= 0; j-- {
					if items[j].Kind == "assistant" {
						if txt := strings.TrimSpace(items[j].Text); txt != "" {
							return txt
						}
					}
				}
			}
		}
	}
	return strings.TrimSpace(child.LastError)
}

func (s *Service) sessionHasPersistedTurns(child agentproto.Session) bool {
	if s == nil || s.store == nil {
		return false
	}
	_, proj, _ := s.store.FindSessionAny(child.ID)
	snap, ok, err := s.loadPersistedHistory(context.Background(), child, proj, HistoryLoadOptions{AllowSpawn: false})
	return err == nil && ok && len(snap.Turns) > 0
}

func (s *Service) hasActiveWorktreeLaunch(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.wt.worktreeLaunchMu.Lock()
	active := s.wt.worktreeLaunches[sessionID] != nil
	s.wt.worktreeLaunchMu.Unlock()
	return active
}

func normalizeWakeStatus(status string) string {
	switch s := strings.ToLower(strings.TrimSpace(status)); s {
	case "":
		return "completed"
	case "error":
		return "failed"
	case "cancelled":
		return "interrupted"
	default:
		return s
	}
}

func (s *Service) claimSessionWakeTarget(cid string) (sessionWakeTarget, bool) {
	ps := s.proposalStore()
	ps.mu.Lock()
	if ps.wakeInFlight[cid] {
		ps.mu.Unlock()
		return sessionWakeTarget{}, false
	}
	target, hasMem := ps.wakeByChild[cid]
	if hasMem {
		if target.parentSessionID == "" || target.parentSessionID == cid {
			ps.mu.Unlock()
			return sessionWakeTarget{}, false
		}
		if ps.wakeInFlight == nil {
			ps.wakeInFlight = make(map[string]bool)
		}
		ps.wakeInFlight[cid] = true
		ps.mu.Unlock()
		return target, true
	}
	ps.mu.Unlock()

	if s.store == nil {
		return sessionWakeTarget{}, false
	}
	child, _, found := s.store.FindSessionAny(cid)
	persistedParentID := strings.TrimSpace(child.Lineage.WakeParentSessionID)
	if !found || persistedParentID == "" || persistedParentID == cid {
		return sessionWakeTarget{}, false
	}
	ps.mu.Lock()
	if ps.wakeInFlight[cid] {
		ps.mu.Unlock()
		return sessionWakeTarget{}, false
	}
	if memTarget, ok := ps.wakeByChild[cid]; ok && memTarget.parentSessionID != "" && memTarget.parentSessionID != cid {
		target = memTarget
	} else {
		target = sessionWakeTarget{
			parentSessionID: persistedParentID,
			device:          child.Lineage.SpawnedByDevice,
			childTitle:      strings.TrimSpace(child.Title),
		}
	}
	if ps.wakeInFlight == nil {
		ps.wakeInFlight = make(map[string]bool)
	}
	ps.wakeInFlight[cid] = true
	ps.mu.Unlock()
	return target, true
}

func (s *Service) deliverSessionWakeWithRetry(ctx context.Context, cid, parentID, wakePrompt string) {
	for attempt := 0; attempt <= len(sessionWakeRetryDelays); attempt++ {
		if s.closed.Load() || ctx.Err() != nil {
			s.releaseSessionWakeInFlight(cid)
			return
		}
		dispatched, evID, _, _, err := s.deliverSystemEventTurn(
			ctx,
			parentID,
			wakePrompt,
			agentproto.TurnOptions{Translation: agentproto.TranslationSkip},
			false,
			func(eventID string) {
				s.bindQueuedSessionWake(eventID, cid, parentID)
			},
		)
		if err == nil {
			if dispatched || strings.TrimSpace(evID) == "" {
				s.consumeSessionWakeWatcher(cid, parentID)
				s.diagEvent("agent", "session_wake.delivered", map[string]any{
					"child_session_id":  cid,
					"parent_session_id": parentID,
					"mode":              "direct",
				})
				return
			}
			s.diagEvent("agent", "session_wake.queued", map[string]any{
				"child_session_id":  cid,
				"parent_session_id": parentID,
				"system_event_id":   evID,
			})
			return
		}
		if errors.Is(err, ErrSessionNotFound) {
			s.consumeSessionWakeWatcher(cid, parentID)
			return
		}
		s.diagEvent("agent", "session_wake.enqueue_failed", map[string]any{
			"child_session_id":  cid,
			"parent_session_id": parentID,
			"attempt":           attempt + 1,
			"error":             err.Error(),
		})
		if attempt < len(sessionWakeRetryDelays) {
			timer := time.NewTimer(sessionWakeRetryDelays[attempt])
			select {
			case <-ctx.Done():
				timer.Stop()
				s.releaseSessionWakeInFlight(cid)
				return
			case <-timer.C:
			}
		}
	}
	s.releaseSessionWakeInFlight(cid)
}

// maxWakeSummaryRunes is how much of the last message a chat is woken with.
const maxWakeSummaryRunes = 800

// triggerSessionWakeOnDone claims any one-shot wake_when_done watcher registered for childSessionID
// and enqueues a concise completion notification turn onto the parent session before clearing the persisted watcher.
func (s *Service) triggerSessionWakeOnDone(childSessionID, status, summaryText string) {
	cid := strings.TrimSpace(childSessionID)
	if cid == "" || s.closed.Load() {
		return
	}
	defer s.holdEnding(cid)()
	normStatus := normalizeWakeStatus(status)
	lost := normStatus == workLost
	if lost {
		normStatus = "interrupted"
	}
	s.deliverAskAnswers(cid) // the turn that asked has ended
	s.sendBotPosts(cid)
	if normStatus == "completed" && (s.hasActiveOrStartingTurn(cid) || s.hasHeldTurnCompletion(cid) || s.hasBackgroundWorkForSession(cid, time.Now()) || s.botWorkWaits(cid)) {
		return
	}
	s.noteAskSessionIdle(cid, normStatus, summaryText)
	target, claimed := s.claimSessionWakeTarget(cid)
	if !claimed {
		return
	}
	if s.store == nil {
		s.releaseSessionWakeInFlight(cid)
		return
	}
	if target.device == "" && !s.canWake(target.parentSessionID) {
		s.consumeSessionWakeWatcher(cid, target.parentSessionID)
		return
	}

	title := target.childTitle
	summary := strings.TrimSpace(summaryText)
	limit := maxWakeSummaryRunes
	if child, _, found := s.store.FindSessionAny(cid); found {
		if child.IsBotWork() {
			limit = maxBotReportRunes // its last message may go to the user as it is
		}
		if title == "" || summary == "" {
			if title == "" {
				title = strings.TrimSpace(child.Title)
			}
			if summary == "" {
				summary = s.wakeSummaryFallback(child, normStatus)
			}
		}
	}
	ended := agentproto.WorkEnded{
		Home:      target.parentSessionID,
		SessionID: cid,
		Title:     firstNonEmptyString(title, cid),
		Status:    normStatus,
		Summary:   truncateRunes(summary, limit),
		Lost:      lost,
	}
	if target.device == "" {
		s.wakeWithEndedWork(ended)
		return
	}
	if err := s.sendPeerNote(target.device, agentproto.PeerNoteWorkEnded, ended); err != nil {
		s.diagEvent("agent", "session_wake.not_sent", map[string]any{"child_session_id": cid, "error": err.Error()})
		s.releaseSessionWakeInFlight(cid)
		return
	}
	s.consumeSessionWakeWatcher(cid, target.parentSessionID)
}

// canWake reports whether a chat here can still be told something.
func (s *Service) canWake(sessionID string) bool {
	sess, _, ok := s.store.FindSession(sessionID)
	return ok && sess.ArchivedAt == nil && sess.Status != "archived"
}

// applyWorkEnded tells a chat here how work it started on another computer
// ended.
func (s *Service) applyWorkEnded(_ context.Context, _ string, ended agentproto.WorkEnded) error {
	if s.canWake(ended.Home) {
		s.wakeWithEndedWork(ended)
	}
	return nil
}

func (s *Service) wakeWithEndedWork(ended agentproto.WorkEnded) {
	release := s.holdEnding(ended.SessionID)
	if b, ok := s.botWithChat(ended.Home); ok {
		defer release()
		// First, because the user may answer the report at once, and the job
		// then registers again.
		s.consumeSessionWakeWatcher(ended.SessionID, ended.Home)
		s.reportBotJob(b, ended)
		return
	}
	ended.Summary = truncateRunes(ended.Summary, maxWakeSummaryRunes)
	var b strings.Builder
	if ended.Summary != "" {
		b.WriteString(ended.Summary)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "Use session_read(session_id=%q) if you need the full transcript.", ended.SessionID)
	wakePrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionWake,
		Status:          ended.Status,
		Title:           ended.Title,
		SourceSessionID: ended.SessionID,
		Detail:          ended.Status,
		Body:            b.String(),
	})

	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		defer release()
		ctx := s.sched.schedCtx
		if ctx == nil {
			ctx = context.Background()
		}
		if ctx.Err() != nil {
			s.releaseSessionWakeInFlight(ended.SessionID)
			return
		}
		s.deliverSessionWakeWithRetry(ctx, ended.SessionID, ended.Home, wakePrompt)
	}()
}

// ReconcilePendingSessionWakes inspects persisted wake_when_done watchers after server startup and
// delivers notifications for children that already settled or remained interrupted past the restart grace window.
func (s *Service) ReconcilePendingSessionWakes() {
	if s == nil || s.store == nil || s.closed.Load() {
		return
	}
	if s.sessionServices != nil {
		for _, svc := range s.sessionServices.EndedWhileAway() {
			s.noteScriptEnded(svc)
		}
	}
	snap := s.store.Snapshot()
	ps := s.proposalStore()
	now := time.Now()
	for _, sess := range snap.Sessions {
		if sess.ArchivedAt != nil {
			continue
		}
		pid := strings.TrimSpace(sess.Lineage.WakeParentSessionID)
		if pid == "" || pid == sess.ID {
			continue
		}
		if sess.Lineage.SpawnedByDevice == "" && !s.canWake(pid) {
			s.consumeSessionWakeWatcher(sess.ID, pid)
			continue
		}
		ps.mu.Lock()
		if ps.wakeByChild == nil {
			ps.wakeByChild = make(map[string]sessionWakeTarget)
		}
		if _, hasMem := ps.wakeByChild[sess.ID]; !hasMem {
			ps.wakeByChild[sess.ID] = sessionWakeTarget{
				parentSessionID: pid,
				device:          sess.Lineage.SpawnedByDevice,
				childTitle:      strings.TrimSpace(sess.Title),
			}
		}
		ps.mu.Unlock()

		if sess.Status == "running" || s.hasActiveOrStartingTurn(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, now) {
			continue
		}
		switch sess.Status {
		case "error":
			s.triggerSessionWakeOnDone(sess.ID, "failed", strings.TrimSpace(sess.LastError))
		case "idle":
			switch {
			case sess.MessageCount > 0 || strings.TrimSpace(sess.LastUnreadKey) != "" || s.sessionHasPersistedTurns(sess):
				s.triggerSessionWakeOnDone(sess.ID, "completed", "")
			case strings.TrimSpace(sess.LastError) != "":
				s.triggerSessionWakeOnDone(sess.ID, "failed", strings.TrimSpace(sess.LastError))
			case !s.hasActiveWorktreeLaunch(sess.ID):
				s.triggerSessionWakeOnDone(sess.ID, workLost, "Child session did not start before the server restarted.")
			}
		case "interrupted":
			if !sess.InterruptedByRestart {
				s.triggerSessionWakeOnDone(sess.ID, "interrupted", strings.TrimSpace(sess.LastError))
				continue
			}
			s.scheduleRestartInterruptedWake(sess.ID, pid)
		}
	}
	s.reconcileAsks()
}

func (s *Service) scheduleRestartInterruptedWake(childID, parentID string) {
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		ctx := s.sched.schedCtx
		if ctx == nil {
			ctx = context.Background()
		}
		timer := time.NewTimer(sessionWakeRestartGrace)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if s.closed.Load() || ctx.Err() != nil {
			return
		}
		latest, _, ok := s.store.FindSession(childID)
		if !ok || latest.ArchivedAt != nil || latest.Status != "interrupted" || !latest.InterruptedByRestart {
			return
		}
		if s.hasActiveOrStartingTurn(childID) || s.hasQueuedTurns(childID) || s.hasBackgroundWorkForSession(childID, time.Now()) {
			return
		}
		if strings.TrimSpace(latest.Lineage.WakeParentSessionID) != parentID {
			return
		}
		s.triggerSessionWakeOnDone(childID, workLost, "Child session was interrupted by a server restart and was not automatically resumed.")
	}()
}

func truncateRunes(text string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	runes := []rune(text)
	return string(runes[:maxRunes]) + "..."
}

// ClearSessionContext clears the model's context: the next turn opens a new
// provider thread, and no turn from before now is handed to a model again, not
// even on a later engine switch. Persisted history and metadata stay, and a bot
// chat keeps its threads as earlier threads, so its timeline still shows the
// old conversation.
func (s *Service) ClearSessionContext(_ context.Context, sessionID string) (agentproto.Session, error) {
	return s.dropProviderThreads(sessionID, true)
}

// dropProviderThreads ends sessionID's provider threads and transient runtime
// state so its next turn opens a new thread. Unless forget is set, that turn
// is handed the conversation so far.
func (s *Service) dropProviderThreads(sessionID string, forget bool) (agentproto.Session, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return agentproto.Session{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sid)
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	if s.hasActiveOrStartingTurn(sid) || s.hasBackgroundWorkForSession(sid, time.Now()) {
		return sess, errors.New("cannot clear context while the session has an active turn or running background work")
	}
	if providerSessionOwnsService(s.activeProviderSession(sid)) {
		return sess, errors.New("cannot clear context while the session is running a service")
	}
	managed, atRest := s.takeProviderAtRest(sid)
	if !atRest {
		return sess, errors.New("cannot clear context while the session has an active turn or running background work")
	}
	s.closeTakenProvider(managed)
	updated, snap, err := s.store.UpdateSession(sid, func(st *agentproto.Session) {
		if st.IsBotChat() {
			for _, pt := range st.ProviderThreads {
				if strings.TrimSpace(pt.NativeThreadID) != "" {
					st.EarlierThreads = append(st.EarlierThreads, pt)
				}
			}
		}
		st.ActiveThreadRef = ""
		st.ProviderThreads = []agentproto.ProviderThreadBinding{}
		if forget {
			st.ContextClearedAtMs = time.Now().UnixMilli()
			st.PendingHandoff = nil
		}
	})
	if err != nil {
		return agentproto.Session{}, err
	}
	s.ClearSessionRuntimeMeta(sid)
	s.ClearSessionTurnDiff(sid)
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return updated, nil
}

// ExportSessionTranscript builds a complete Markdown or JSON transcript for targetID from persisted turns.
func (s *Service) ExportSessionTranscript(ctx context.Context, targetID, format string) (json.RawMessage, error) {
	target, proj, ok := s.store.FindSessionAny(targetID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	fmtMode := strings.ToLower(strings.TrimSpace(format))
	if fmtMode == "" {
		fmtMode = "markdown"
	}
	if fmtMode != "markdown" && fmtMode != "json" {
		return nil, fmt.Errorf("unsupported export format %q (expected markdown or json)", fmtMode)
	}
	turns, err := s.loadTurnsForThreadRead(ctx, target)
	if err != nil {
		return nil, err
	}
	messages := HistoricalMessagesFromTurns(target.ID, turns)
	usage := s.TokenUsageForSession(target.ID)

	if fmtMode == "json" {
		selection := target.EffectiveUserSelection()
		return json.Marshal(map[string]any{
			"session_id":    target.ID,
			"project_id":    target.ProjectID,
			"project_root":  proj.OwnRoot(),
			"title":         target.Title,
			"status":        target.Status,
			"engine":        agentproto.EngineForProfile(selection),
			"model":         selection.Model,
			"runtime_mode":  agentproto.NormalizeRuntimeMode(target.RuntimeMode),
			"format":        "json",
			"turn_count":    len(turns),
			"message_count": len(messages),
			"token_usage":   usage,
			"messages":      messages,
		})
	}

	var b strings.Builder
	title := strings.TrimSpace(target.Title)
	if title == "" {
		title = target.ID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- Session ID: `%s`\n", target.ID)
	if root := proj.OwnRoot(); root != "" {
		fmt.Fprintf(&b, "- Project: `%s`\n", root)
	}
	selection := target.EffectiveUserSelection()
	fmt.Fprintf(&b, "- Engine: `%s`", agentproto.EngineForProfile(selection))
	if selection.Model != "" {
		fmt.Fprintf(&b, " | Model: `%s`", selection.Model)
	}
	fmt.Fprintf(&b, " | Mode: `%s`\n", agentproto.NormalizeRuntimeMode(target.RuntimeMode))
	if usage != nil && usage.TotalTokens > 0 {
		fmt.Fprintf(&b, "- Tokens: %d total (%d input, %d output)\n", usage.TotalTokens, usage.InputTokens, usage.OutputTokens)
	}
	b.WriteString("\n---\n\n")
	for _, msg := range messages {
		roleLabel := "Assistant"
		if strings.EqualFold(msg.Role, "user") {
			roleLabel = "User"
		}
		fmt.Fprintf(&b, "## %s\n\n", roleLabel)
		if text := strings.TrimSpace(msg.Text); text != "" {
			b.WriteString(text)
			b.WriteString("\n\n")
		}
	}

	return json.Marshal(map[string]any{
		"session_id":    target.ID,
		"title":         target.Title,
		"format":        "markdown",
		"turn_count":    len(turns),
		"message_count": len(messages),
		"transcript":    b.String(),
	})
}

// sessionsLinkedFamily returns all session IDs connected to anchorID through parent or fork edges.
func sessionsLinkedFamily(sessions []agentproto.Session, anchorID string) map[string]bool {
	anchor := strings.TrimSpace(anchorID)
	if anchor == "" {
		return nil
	}
	adj := make(map[string][]string, len(sessions))
	addEdge := func(a, b string) {
		a = strings.TrimSpace(a)
		b = strings.TrimSpace(b)
		if a == "" || b == "" || a == b {
			return
		}
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}
	for _, sess := range sessions {
		addEdge(sess.ID, sess.Lineage.ParentSessionID)
		addEdge(sess.ID, sess.Lineage.ForkedFromID)
		addEdge(sess.ID, sess.Lineage.SpawnedBySessionID)
		addEdge(sess.ID, sess.Lineage.WakeParentSessionID)
	}
	visited := map[string]bool{anchor: true}
	queue := []string{anchor}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return visited
}

func (s *Service) launchForkedSessionInWorktree(
	_ context.Context,
	forked agentproto.Session,
	branchName, sourceBranch, initialPrompt string,
	turnOpts agentproto.TurnOptions,
) (agentproto.Session, error) {
	_, proj, ok := s.store.FindSession(forked.ID)
	if !ok {
		return forked, ErrProjectNotFound
	}
	snap := s.Index()
	if strings.TrimSpace(forked.WorktreePath) != "" || strings.TrimSpace(forked.WorktreeLeaseID) != "" {
		empty := ""
		var err error
		forked, snap, err = s.UpdateSessionWorkspace(forked.ID, agentproto.SessionWorkspacePatch{
			WorktreePath:    &empty,
			WorktreeLeaseID: &empty,
		})
		if err != nil {
			return forked, err
		}
	}
	launched, _, err := s.beginAsyncWorktreeSetup(forked, snap, s.workspaceOf(forked, proj), proj.RootPath, agentproto.WorkspaceStrategy{
		Type:    agentproto.WorkspaceStrategyWorktree,
		BaseRef: strings.TrimSpace(sourceBranch),
		Branch:  strings.TrimSpace(branchName),
	}, initialPrompt, turnOpts)
	return launched, err
}
