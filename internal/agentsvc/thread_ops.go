//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"os"
	"strings"
	"time"
)

// ForkPlaceholderTitle formats a provisional title for a newly forked session.
func ForkPlaceholderTitle(base string) string {
	base = strings.TrimSpace(citation.PromptDisplayText(base))
	switch {
	case base == "":
		return "Fork"
	case strings.HasSuffix(base, " (Fork)"):
		return base
	default:
		return deriveSessionTitle(base + " (Fork)")
	}
}

// ForkSession forks an existing session into a new session linked via Lineage.ForkedFromID.
func (s *Service) ForkSession(ctx context.Context, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, proj, ok := s.store.FindSessionAny(strings.TrimSpace(opts.SessionID))
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if err := s.CheckCreationPolicy(sess, proj); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, fmt.Errorf("project directory unavailable: %w", err)
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if fd, ok := drv.(SessionForkDriver); ok {
			forked, snap, err := fd.ForkSession(ctx, sess, proj, opts)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return forked, snap, err
			}
		}
	}
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		return s.ForkLocalHistorySession(ctx, sess, proj, ns, opts, s.NativeDriverForkFn(sess, proj, ns == LocalHistoryNamespaceACP, agentproto.DriverACP))
	}
	if sess.ActiveNativeThreadID() == "" {
		effModel := strings.TrimSpace(opts.Model)
		if effModel == "" {
			effModel = sess.UserSelection.Model
		}
		effEffort := strings.TrimSpace(opts.ReasoningEffort)
		if effEffort == "" {
			effEffort = sess.UserSelection.Effort
		}
		effRuntime := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
		title := strings.TrimSpace(opts.Title)
		titleAuto := title == ""
		if titleAuto {
			title = ForkPlaceholderTitle(sess.Title)
		}
		forked, snap, err := s.store.CreateForkedSession(sess, "", title, effModel, effEffort, effRuntime, titleAuto)
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		s.notifyIndexChanged(snap)
		return forked, s.withPendingCounts(snap), nil
	}
	return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrUnsupportedCapability
}

// RollbackSession rolls back a thread by numTurns turns and returns the rehydrated session snapshot.
func (s *Service) RollbackSession(ctx context.Context, sessionID string, numTurns uint32) (agentproto.HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	var (
		res agentproto.HydrateResult
		err error
	)
	if len(sess.DistinctProviderEngines()) > 1 {
		res, err = s.rollbackMultiEngineSession(ctx, sess, proj, numTurns)
	} else if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if rb, ok := drv.(SessionRollbackDriver); ok {
			res, err = rb.RollbackSession(ctx, sess, proj, numTurns)
		} else if sess.EffectiveEngine() == agentproto.EngineFake {
			res, err = s.RollbackLocalHistorySession(ctx, sess, LocalHistoryNamespaceFake, numTurns)
		} else if s.isGenericACPSession(sess) {
			res, err = s.RollbackLocalHistorySession(ctx, sess, LocalHistoryNamespaceACP, numTurns)
		} else {
			return agentproto.HydrateResult{}, ErrUnsupportedCapability
		}
	} else if sess.EffectiveEngine() == agentproto.EngineFake {
		res, err = s.RollbackLocalHistorySession(ctx, sess, LocalHistoryNamespaceFake, numTurns)
	} else if s.isGenericACPSession(sess) {
		res, err = s.RollbackLocalHistorySession(ctx, sess, LocalHistoryNamespaceACP, numTurns)
	} else {
		return agentproto.HydrateResult{}, ErrUnsupportedCapability
	}
	if err == nil {
		s.DecorateHydrateResultAttribution(&res)
	}
	return res, err
}

// RevertSession reverts thread history before beforeTurnID and returns the rehydrated snapshot.
func (s *Service) RevertSession(ctx context.Context, sessionID, beforeTurnID string) (agentproto.HydrateResult, error) {
	cleanTurn := strings.TrimSpace(beforeTurnID)
	if cleanTurn == "" {
		return agentproto.HydrateResult{}, errors.New("before_turn_id is required")
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	var (
		res agentproto.HydrateResult
		err error
	)
	if len(sess.DistinctProviderEngines()) > 1 {
		res, err = s.revertMultiEngineSession(ctx, sess, proj, cleanTurn)
	} else if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if rb, ok := drv.(SessionRollbackDriver); ok {
			res, err = rb.RevertSession(ctx, sess, proj, cleanTurn)
		} else if sess.EffectiveEngine() == agentproto.EngineFake {
			res, err = s.RevertLocalHistorySession(ctx, sess, LocalHistoryNamespaceFake, "Fake Agent", cleanTurn)
		} else if s.isGenericACPSession(sess) {
			res, err = s.RevertLocalHistorySession(ctx, sess, LocalHistoryNamespaceACP, "ACP", cleanTurn)
		} else {
			return agentproto.HydrateResult{}, ErrUnsupportedCapability
		}
	} else if sess.EffectiveEngine() == agentproto.EngineFake {
		res, err = s.RevertLocalHistorySession(ctx, sess, LocalHistoryNamespaceFake, "Fake Agent", cleanTurn)
	} else if s.isGenericACPSession(sess) {
		res, err = s.RevertLocalHistorySession(ctx, sess, LocalHistoryNamespaceACP, "ACP", cleanTurn)
	} else {
		return agentproto.HydrateResult{}, ErrUnsupportedCapability
	}
	if err == nil {
		s.DecorateHydrateResultAttribution(&res)
	}
	return res, err
}

// FinishSessionRewind resets local runtime state after an upstream rewind and rehydrates the session.
func (s *Service) FinishSessionRewind(ctx context.Context, sess agentproto.Session, nextStatus string) (agentproto.HydrateResult, error) {
	s.ResetSessionRuntimeForRewind(sess.ID)

	if nextStatus == "" {
		nextStatus = "idle"
	}
	if _, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
		st.Status = nextStatus
		st.AwaitingInput = false
		st.TurnStartedAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
		st.PendingHandoff = nil
		return true
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	res, err := s.hydrateSessionFresh(ctx, sess.ID)
	if err != nil {
		return res, err
	}
	s.prunePersistedSchedulerEventsAgainstHydrate(sess.ID, &res)
	hasEarlier := res.Truncated || (res.HasEarlierTurns != nil && *res.HasEarlierTurns)
	if updated, snap, changed, uErr := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		prevMsgCount := st.MessageCount
		prevThreadCount := len(st.ProviderThreads)
		prevActiveRef := st.ActiveThreadRef
		prevCompleted := ""
		prevOwnLen := 0
		if st.SideChat != nil {
			prevCompleted = st.SideChat.CompletedTurnID
			prevOwnLen = len(st.SideChat.OwnTurnIDs)
		}
		if !hasEarlier {
			st.MessageCount = len(res.Turns)
			if st.MessageCount == 0 {
				// A fully rewound thread keeps no conversation. Drop stale native thread
				// bindings so the next turn opens a fresh agent thread instead of resuming
				// an empty one and reporting a phantom context handoff.
				st.ProviderThreads = nil
				st.ActiveThreadRef = ""
			}
		}
		syncSideChatAfterRewind(st, res.Turns, hasEarlier)
		nextCompleted := ""
		nextOwnLen := 0
		if st.SideChat != nil {
			nextCompleted = st.SideChat.CompletedTurnID
			nextOwnLen = len(st.SideChat.OwnTurnIDs)
		}
		return st.MessageCount != prevMsgCount ||
			nextCompleted != prevCompleted ||
			nextOwnLen != prevOwnLen ||
			len(st.ProviderThreads) != prevThreadCount ||
			st.ActiveThreadRef != prevActiveRef
	}); uErr == nil && changed {
		updated.PendingCount = res.Session.PendingCount
		s.applySessionBackgroundState(&updated, s.backgroundTaskStateForSession(sess.ID))
		res.Session = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	return res, nil
}

// UnarchiveSession restores an archived session both locally and upstream.
func (s *Service) UnarchiveSession(ctx context.Context, sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, _, err := s.UnarchiveSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
	}
	if _, _, ok := s.store.FindSessionAny(sessionID); !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	restored, snap, err := s.store.UnarchiveSession(sessionID)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if drv, ok := s.DriverForProfile(restored.UserSelection); ok && drv != nil {
		if obs, ok := drv.(SessionLifecycleObserver); ok {
			obs.OnSessionUnarchived(ctx, restored)
		}
	}
	s.notifyIndexChanged(snap)
	return restored, s.withPendingCounts(snap), nil
}

// ArchiveSessions archives sessionIDs in order, requiring the primary (first) ID
// to succeed and skipping missing secondary IDs.
func (s *Service) ArchiveSessions(ctx context.Context, sessionIDs []string) ([]string, agentproto.IndexSnapshot, error) {
	uniqueIDs := dedupeNonEmptyIDs(sessionIDs)
	if len(uniqueIDs) == 0 {
		return nil, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	var archivedIDs []string
	var snap agentproto.IndexSnapshot
	for i, id := range uniqueIDs {
		curSnap, err := s.ArchiveSession(ctx, id)
		if err != nil {
			if i > 0 && errors.Is(err, ErrSessionNotFound) {
				continue
			}
			return nil, agentproto.IndexSnapshot{}, err
		}
		archivedIDs = append(archivedIDs, id)
		snap = curSnap
	}
	return archivedIDs, snap, nil
}

// UnarchiveSessions unarchives sessionIDs in order, requiring the primary (first) ID
// to succeed and skipping missing secondary IDs.
func (s *Service) UnarchiveSessions(ctx context.Context, sessionIDs []string) ([]agentproto.Session, agentproto.IndexSnapshot, error) {
	uniqueIDs := dedupeNonEmptyIDs(sessionIDs)
	if len(uniqueIDs) == 0 {
		return nil, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	var restored []agentproto.Session
	var snap agentproto.IndexSnapshot
	for i, id := range uniqueIDs {
		sess, curSnap, err := s.UnarchiveSession(ctx, id)
		if err != nil {
			if i > 0 && errors.Is(err, ErrSessionNotFound) {
				continue
			}
			return nil, agentproto.IndexSnapshot{}, err
		}
		restored = append(restored, sess)
		snap = curSnap
	}
	return restored, snap, nil
}

// DeleteSession permanently deletes a session locally and invokes Thread.Delete upstream.
func (s *Service) DeleteSession(ctx context.Context, sessionID string) (agentproto.IndexSnapshot, error) {
	return s.DeleteSessionWithOptions(ctx, sessionID, false)
}

// DeleteSessionWithOptions permanently deletes a session locally, optionally forcing removal of
// unshared dirty worktrees before invoking Thread.Delete upstream.
func (s *Service) DeleteSessionWithOptions(ctx context.Context, sessionID string, forceWorktreeCleanup bool) (agentproto.IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, err := s.DeleteSessionWithOptions(ctx, childID, forceWorktreeCleanup); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return agentproto.IndexSnapshot{}, err
		}
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	s.cancelUsageLimitRecovery(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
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
	s.clearSessionWakeWatcher(sessionID)
	s.deletePersistedSchedulerEvents(sessionID)
	s.cleanupSessionMediaDir(sessionID)
	s.DeleteSessionServices(ctx, sessionID)

	_, snap, err := s.store.DeleteSession(sessionID)
	if err != nil {
		return agentproto.IndexSnapshot{}, err
	}
	if strings.TrimSpace(sess.WorktreePath) != "" && !sess.IsHiddenChild() {
		NewWorktreeCleanupService(s).OnSessionDeletedWithOptions(ctx, sess, forceWorktreeCleanup)
	}
	if s.resourceMarkers != nil {
		s.resourceMarkers.ForgetSession(sessionID)
	}
	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}
	deletedACP := false
	for _, eng := range engines {
		switch {
		case eng == agentproto.EngineAntigravity:
			s.deleteLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
		case eng == agentproto.EngineClaude:
			s.deleteLocalHistory(LocalHistoryNamespaceClaude, sess.ID)
		case isNonAntigravityACPEngine(eng):
			if !deletedACP {
				deletedACP = true
				s.deleteLocalHistory(LocalHistoryNamespaceACP, sess.ID)
			}
		}
		if drv, ok := s.DriverForEngine(eng); ok && drv != nil {
			if obs, ok := drv.(SessionLifecycleObserver); ok {
				obs.OnSessionDeleted(ctx, sess)
			}
		}
	}
	s.cleanupAttachedWorkspaceSession(sessionID)
	s.DeleteScheduledTasksForSession(sessionID)
	if s.callbacks.onSessionArchived != nil {
		s.callbacks.onSessionArchived(sessionID)
	}
	s.rescheduleAutoArchive()
	s.notifyIndexChanged(snap)
	return s.withPendingCounts(snap), nil
}

// SetSessionSelection persists the user's chosen model, reasoning effort, and service tier
// on an existing session (matching T3 Code's thread.model-selection.set).
// Changing the engine itself is persisted immediately only when the session has not started yet
// (no messages and no native provider thread); on started sessions, cross-engine switching is
// deferred to the next turn so the live session and any open requests remain undisturbed.
func (s *Service) SetSessionSelection(sessionID, engine, model, effort, serviceTier string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.SetSessionSelectionFull(sessionID, agentproto.SessionSelectionUpdate{
		Engine:      engine,
		Model:       model,
		Effort:      effort,
		ServiceTier: serviceTier,
	})
}

// SetSessionSelectionFull persists extended execution selection fields (including Claude
// context window, always-thinking, ultracode, provider instance ID, and runtime mode) on a session.
// A cross-engine pick on a started session is staged as PendingSelection so the live
// provider session is not switched underneath the user; the next turn applies and
// clears it, including backend continuations. A scheduled run with its own profile
// leaves the pending selection in place.
func (s *Service) SetSessionSelectionFull(sessionID string, upd agentproto.SessionSelectionUpdate) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	var rejectErr error
	sameEngine := true
	sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.IsProviderNativeSubagent() {
			rejectErr = errors.New("provider-native subagents run on their own")
			return false
		}
		curEngine := st.EffectiveEngine()
		wantEngine := curEngine
		if strings.TrimSpace(upd.Engine) != "" {
			wantEngine = agentproto.NormalizeEngine(upd.Engine)
		}
		sameEngine = wantEngine == curEngine
		target := &st.UserSelection
		changedAny := false
		if wantEngine != curEngine {
			drv, inst := agentproto.DriverAndInstanceForEngine(wantEngine)
			if st.HasActiveWork() || st.MessageCount > 0 || len(st.ProviderThreads) > 0 {
				desired := st.UserSelection.Clone()
				desired.Driver = drv
				desired.ProviderInstanceID = inst
				desired.Model = ""
				desired.Effort = ""
				desired.ServiceTier = ""
				desired.ContextWindow = ""
				desired.AlwaysThinking = nil
				desired.Ultracode = false
				st.PendingSelection = &desired
				target = st.PendingSelection
			} else {
				st.UserSelection.Driver = drv
				st.UserSelection.ProviderInstanceID = inst
				st.UserSelection.ContextWindow = ""
				st.UserSelection.AlwaysThinking = nil
				st.UserSelection.Ultracode = false
				st.PendingSelection = nil
			}
			changedAny = true
		} else if st.PendingSelection != nil {
			if strings.TrimSpace(upd.Engine) != "" {
				st.PendingSelection = nil
				changedAny = true
			} else {
				target = st.PendingSelection
			}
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
		if nextInst != "" && target.ProviderInstanceID != nextInst {
			target.ProviderInstanceID = nextInst
			changedAny = true
		}
		if target.Model != nextModel {
			target.Model = nextModel
			changedAny = true
		}
		if target.Effort != nextEffort {
			target.Effort = nextEffort
			changedAny = true
		}
		if (nextTier != "" || wantEngine != curEngine) && target.ServiceTier != nextTier {
			target.ServiceTier = nextTier
			changedAny = true
		}
		if nextCtxWin != "" && target.ContextWindow != nextCtxWin {
			target.ContextWindow = nextCtxWin
			changedAny = true
		}
		if upd.AlwaysThinking != nil && !sameBoolPtr(target.AlwaysThinking, upd.AlwaysThinking) {
			v := *upd.AlwaysThinking
			target.AlwaysThinking = &v
			changedAny = true
		}
		if upd.Ultracode != nil && target.Ultracode != *upd.Ultracode {
			target.Ultracode = *upd.Ultracode
			changedAny = true
		}
		if nextRuntime := strings.TrimSpace(upd.RuntimeMode); nextRuntime != "" {
			nextRuntime = agentproto.NormalizeRuntimeMode(nextRuntime)
			if st.RuntimeMode != nextRuntime {
				st.RuntimeMode = nextRuntime
				changedAny = true
			}
		}
		return changedAny
	})
	if rejectErr != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, rejectErr
	}
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if changed {
		if sess.PendingSelection != nil {
			s.retargetQueuedTurnSelection(sessionID, *sess.PendingSelection, sess.RuntimeMode)
		} else {
			s.retargetQueuedTurnSelection(sessionID, sess.UserSelection, sess.RuntimeMode)
		}
		if sameEngine && agentproto.EngineForProfile(sess.EffectiveUserSelection()) == sess.EffectiveEngine() {
			if livePS := s.activeProviderSession(sessionID); livePS != nil && livePS.Alive() {
				if q, ok := livePS.(pendingSelectionQueueSession); ok && s.isSessionBusyForQueue(sessionID, sess) {
					q.QueuePendingSelection(sess.EffectiveUserSelection())
				}
			}
		}
		s.notifyIndexChanged(snap)
	}
	return sess, s.withPendingCounts(snap), nil
}

// SetSessionUnread marks or clears an active session's unread state.
// Marking a settled session unread clears SettledAt while preserving UpdatedAt.
func (s *Service) SetSessionUnread(sessionID string, unread bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if !unread {
		sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
			return st.ClearUnread()
		})
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		if changed {
			s.notifyIndexChanged(snap)
		}
		return sess, s.withPendingCounts(snap), nil
	}

	var rejectErr error
	reopened := false
	sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.ArchivedAt != nil {
			rejectErr = ErrSessionNotFound
			return false
		}
		if st.HasActiveWork() || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
			return false
		}
		changedAny := false
		if !st.HasUnread {
			st.HasUnread = true
			changedAny = true
		}
		if st.LastUnreadKey != "" && st.AckedUnreadKey == st.LastUnreadKey {
			st.AckedUnreadKey = ""
			changedAny = true
		}
		if st.SettledAt != nil {
			st.SettledAt = nil
			reopened = true
			changedAny = true
		}
		return changedAny
	})
	if rejectErr != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, rejectErr
	}
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if reopened {
		s.rescheduleAutoArchive()
		if sess.ScheduledTaskID != "" {
			s.rescheduleScheduledTasks()
		}
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return sess, s.withPendingCounts(snap), nil
}

// MarkSessionRead clears unread status on a session when viewed.
func (s *Service) MarkSessionRead(sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.SetSessionUnread(sessionID, false)
}

// ClearSessionsUnread clears unread state across sessionIDs atomically and broadcasts once if changed.
func (s *Service) ClearSessionsUnread(sessionIDs []string) ([]agentproto.Session, agentproto.IndexSnapshot, error) {
	sessions, snap, changed, err := s.store.clearSessionsUnread(sessionIDs)
	if err != nil {
		return nil, agentproto.IndexSnapshot{}, err
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return sessions, s.withPendingCounts(snap), nil
}

func existingNativeThreadSet(snap agentproto.IndexSnapshot, engine string) map[string]bool {
	normEngine := agentproto.NormalizeEngine(engine)
	existing := make(map[string]bool)
	record := func(sessions []agentproto.Session) {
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
