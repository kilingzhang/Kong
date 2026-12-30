//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"

	"kong/internal/redact"
)

// DispatchDriverSessionEvent routes an out-of-session provider event through the host event pipeline.
func (s *Service) DispatchDriverSessionEvent(sessionID string, ev agentproto.SessionEvent) {
	if s == nil {
		return
	}
	s.recordResourceSessionEvent(agentproto.EngineCodex, ev)
	s.handleDriverSessionEvent(sessionID, ev)
}

// ObserveDriverStep routes a provider step notification into the host HookChain and handoff summary tracker.
func (s *Service) ObserveDriverStep(sessionID string, step StepEvent) {
	if s == nil {
		return
	}
	s.observeStep(context.Background(), sessionID, step)
}

// OnCodexDaemonExited cleans up runtime state and settles active sessions when the shared app-server exits unexpectedly.
func (s *Service) OnCodexDaemonExited(errMsg, stderrTail string, cleanExit bool) {
	if s == nil || s.Closed() {
		return
	}
	s.clearCachedCodexModels()
	s.resetThreadToolConfigs()
	s.clearAllSharedMCPAttachments()
	s.invalidateSkillsCache()

	if strings.TrimSpace(errMsg) == "" {
		errMsg = "codex app-server exited"
	}
	excerpt := FormatStderrExcerpt(stderrTail, defaultStderrExcerptMaxRunes)
	if excerpt != "" && !strings.Contains(errMsg, excerpt) {
		errMsg = errMsg + " (" + excerpt + ")"
	}
	exitFields := map[string]any{
		"was_current": true,
		"clean":       cleanExit,
		"error":       redact.Line(errMsg),
	}
	if excerpt != "" {
		exitFields["stderr_excerpt"] = redact.Line(excerpt)
	}
	if tail := strings.TrimSpace(stderrTail); tail != "" {
		exitFields["stderr_tail"] = redact.Line(truncateUTF8Bytes(tail, 4096))
	}
	s.diagEvent("agent", "appserver.exit", exitFields)

	targetIDs := s.codexWorkSessionIDs(time.Now())
	targetSet := make(map[string]struct{}, len(targetIDs))
	for _, id := range targetIDs {
		targetSet[id] = struct{}{}
	}
	s.cancelPendingRequestsForSessionSet(targetSet, "cancelled")

	snap, failed := s.store.FailSessions(targetIDs, errMsg)
	turnIDs := make(map[string]string, len(failed))
	for _, sess := range failed {
		turnID := s.activeTurn(sess.ID)
		turnIDs[sess.ID] = turnID
		threadID := sess.ActiveNativeThreadID()
		if turnID != "" && s.batcher != nil {
			s.batcher.FlushTurn(sess.ID, turnID)
		}
		s.settleAbortedCompactionItems(sess.ID, threadID, turnID, "failed")
		s.settleOpenLiveItemsForSession(sess.ID, threadID, turnID, "failed")
		_ = s.clearActiveTurn(sess.ID)
		// No turn reports its end now. With its slot still taken the chat would
		// count as busy, and all that comes for it would wait for good.
		s.takeTurnTracking(sess.ID)
		s.releaseTurnSlot(sess.ID)
		s.emitEvent(agentproto.SessionEvent{
			Type:      "error",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Error:     errMsg,
		})
		s.emitEvent(agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Status:    "failed",
			Error:     errMsg,
		})
		s.resetRuntimeMapsForSession(sess.ID)
	}
	if len(failed) > 0 {
		s.notifyIndexChanged(snap)
	}
	for _, sess := range failed {
		if r := sess.ResourceProtection; r != nil && r.Engine == agentproto.EngineCodex && r.Phase == agentproto.ResourceProtectionDiagnosing {
			_ = s.failResourceProtection(r, "diagnosis_connection_closed", nil)
		}
		s.endJoinedNotices(sess.ID, turnIDs[sess.ID], "failed")
		if s.queueGoesOn(sess, "failed") {
			s.goOnAtRest(sess.ID)
			continue
		}
		s.triggerSessionWakeOnDone(sess.ID, "failed", errMsg)
	}
}

// codexWorkSessionIDs returns non-archived codex sessions that would lose work when the
// shared codex app-server exits: running or starting turns, queued requests, and sessions
// finishing background tasks or waiting on a post-task wakeup. Other engines stay untouched.
func (s *Service) codexWorkSessionIDs(now time.Time) []string {
	if s == nil || s.store == nil {
		return nil
	}
	active := s.activeSessionIDs(now)
	snap := s.store.Snapshot()
	ids := make([]string, 0, 4)
	for _, sess := range snap.Sessions {
		if sess.ArchivedAt != nil || sess.ActiveEngine() != agentproto.EngineCodex {
			continue
		}
		if sess.Status == "running" || s.isTurnActive(sess.ID) || s.WaitsOnUser(sess.ID) {
			ids = append(ids, sess.ID)
			continue
		}
		if _, ok := active[sess.ID]; ok {
			ids = append(ids, sess.ID)
		}
	}
	return ids
}

// SteeredTurnMarkerInput configures local steer marker registration for server echo suppression.
type SteeredTurnMarkerInput struct {
	SessionID   string
	TurnID      string
	ClientID    string
	Prompt      string
	Attachments []string
	Media       []agentproto.MediaInput
	Skills      []agentproto.SkillInput
	Mentions    []agentproto.MentionInput
}

// RecordSteeredTurnMarker tracks a local steer submission for server echo suppression and hydrate recovery.
func (s *Service) RecordSteeredTurnMarker(in SteeredTurnMarkerInput) {
	if s == nil || in.SessionID == "" {
		return
	}
	s.recordSteeredTurnItem(in.SessionID, steeredTurnMarker{
		turnID:      in.TurnID,
		clientID:    in.ClientID,
		prompt:      in.Prompt,
		attachments: append([]string(nil), in.Attachments...),
		media:       append([]agentproto.MediaInput(nil), in.Media...),
		skills:      append([]agentproto.SkillInput(nil), in.Skills...),
		mentions:    append([]agentproto.MentionInput(nil), in.Mentions...),
	})
}

// UpdateSteeredTurnMarkerTurnID associates clientID with its server-assigned turnID.
func (s *Service) UpdateSteeredTurnMarkerTurnID(sessionID, clientID, turnID string) {
	if s == nil {
		return
	}
	s.updateSteeredTurnItemTurnID(sessionID, clientID, turnID)
}

// RemoveSteeredTurnMarker clears a failed steer marker after steer rejection.
func (s *Service) RemoveSteeredTurnMarker(sessionID, clientID string) {
	if s == nil {
		return
	}
	s.removeSteeredTurnItem(sessionID, clientID)
}

// HasTrackedTurnStart reports whether sessionID has an active host-dispatched turn matching turnID.
func (s *Service) HasTrackedTurnStart(sessionID, turnID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	tid := strings.TrimSpace(turnID)
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sessionID]
	ok := tr != nil && !tr.isSubagentWake && (tid == "" || tr.turnID == "" || tr.turnID == tid)
	s.sched.schedMu.Unlock()
	return ok
}

// BindTrackedTurnUserItemID copies local attachment/media/skill/mention metadata onto the server user item ID for hydrate fidelity.
func (s *Service) BindTrackedTurnUserItemID(sessionID, turnID, serverItemID string) {
	if s == nil || sessionID == "" || serverItemID == "" {
		return
	}
	tid := strings.TrimSpace(turnID)
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sessionID]
	var (
		attachments []string
		media       []agentproto.MediaInput
		skills      []agentproto.SkillInput
		mentions    []agentproto.MentionInput
	)
	if tr != nil && (tid == "" || tr.turnID == "" || tr.turnID == tid) {
		attachments = append([]string(nil), tr.attachments...)
		media = append([]agentproto.MediaInput(nil), tr.media...)
		skills = append([]agentproto.SkillInput(nil), tr.skills...)
		mentions = append([]agentproto.MentionInput(nil), tr.mentions...)
	}
	s.sched.schedMu.Unlock()
	if len(attachments) == 0 && len(media) == 0 && len(skills) == 0 && len(mentions) == 0 {
		return
	}
	s.streams.itemMetaMu.Lock()
	if s.streams.itemMetaBySess == nil {
		s.streams.itemMetaBySess = make(map[string]map[string]trackedItemMeta)
	}
	byItem := s.streams.itemMetaBySess[sessionID]
	if byItem == nil {
		byItem = make(map[string]trackedItemMeta)
		s.streams.itemMetaBySess[sessionID] = byItem
	}
	meta := byItem[serverItemID]
	if len(meta.attachments) == 0 && len(attachments) > 0 {
		meta.attachments = attachments
	}
	if len(meta.media) == 0 && len(media) > 0 {
		meta.media = media
	}
	if len(meta.skills) == 0 && len(skills) > 0 {
		meta.skills = skills
	}
	if len(meta.mentions) == 0 && len(mentions) > 0 {
		meta.mentions = mentions
	}
	byItem[serverItemID] = meta
	s.streams.itemMetaMu.Unlock()
}

// FormatDaemonExitError formats an unexpected codex app-server exit error string.
func FormatDaemonExitError(waitErr error) string {
	if waitErr == nil {
		return "codex app-server exited"
	}
	return fmt.Sprintf("codex app-server exited: %v", waitErr)
}

// FindSessionByID looks up an active session and its project by session ID.
func (s *Service) FindSessionByID(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.store.FindSession(sessionID)
}

// FindSessionByIDAny looks up an active or archived session and its project by session ID.
func (s *Service) FindSessionByIDAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.store.FindSessionAny(sessionID)
}

// OverlayLiveStreamOnHydrate overlays live stream deltas onto hydrated turns using current stream sequence state.
func (s *Service) OverlayLiveStreamOnHydrate(sessionID, activeTurnID string, turns []agentproto.HydrateTurn) ([]agentproto.HydrateTurn, string) {
	if s == nil {
		return turns, activeTurnID
	}
	return s.overlayLiveStreamOnHydrate(sessionID, activeTurnID, turns)
}

// FlushItem synchronously drains pending deltas for itemID on turnID.
func (s *Service) FlushItem(sessionID, turnID, itemID string) {
	if s != nil && s.batcher != nil && itemID != "" {
		s.batcher.FlushItem(sessionID, turnID, itemID)
	}
}

// FlushTurn synchronously drains pending deltas for turnID.
func (s *Service) FlushTurn(sessionID, turnID string) {
	if s != nil && s.batcher != nil && turnID != "" {
		s.batcher.FlushTurn(sessionID, turnID)
	}
}

// RecordSideChatOwnTurn appends turnID to a sidechat session's OwnTurnIDs if missing.
func (s *Service) RecordSideChatOwnTurn(sessionID, turnID string) {
	if s == nil || s.store == nil || sessionID == "" || strings.TrimSpace(turnID) == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.IsSideChat() {
		return
	}
	if sess.SideChat != nil && slices.Contains(sess.SideChat.OwnTurnIDs, turnID) {
		return
	}
	if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		sc := st.EnsureSideChatState()
		if !slices.Contains(sc.OwnTurnIDs, turnID) {
			sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
		}
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// ClearSharedMCPAttachment drops cached dynamic MCP attachment metadata for sessionID.
func (s *Service) ClearSharedMCPAttachment(sessionID string) {
	if s == nil {
		return
	}
	s.clearSharedMCPAttachment(sessionID)
}

// MarkSessionTitleAuto marks titleAuto on sessionID when a derived preview title matches.
func (s *Service) MarkSessionTitleAuto(sessionID string) {
	if s == nil || s.store == nil || sessionID == "" {
		return
	}
	if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.TitleAuto = true
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// NoteReasoningContentChunk tracks reasoning content chunk transitions and returns paragraph separators.
func (s *Service) NoteReasoningContentChunk(sessionID, turnID, itemID string, idx int64) string {
	if s == nil {
		return ""
	}
	return s.noteReasoningContentChunk(sessionID, turnID, itemID, idx)
}

// ActiveOrRequestInterrupt returns the active turnID or marks a starting turn for immediate interrupt.
func (s *Service) ActiveOrRequestInterrupt(sessionID string) (turnID string, queued bool) {
	if s == nil {
		return "", false
	}
	return s.activeOrRequestInterrupt(sessionID)
}

// InterruptSubagentDescendants interrupts any active descendant subagent sessions of sessionID.
func (s *Service) InterruptSubagentDescendants(ctx context.Context, sessionID string) {
	if s == nil || s.store == nil || sessionID == "" {
		return
	}
	for _, descID := range s.store.DescendantSessionIDs(sessionID) {
		if desc, _, found := s.store.FindSession(descID); found && desc.ProviderSubagent != nil && agentproto.IsSubagentActiveStatus(desc.ProviderSubagent.Status) {
			_ = s.interruptSubagentChild(ctx, desc)
		}
	}
}

// ActiveProviderSubagentDescendants returns active descendant subagent sessions of sessionID.
func (s *Service) ActiveProviderSubagentDescendants(sessionID string) []agentproto.Session {
	if s == nil || s.store == nil || sessionID == "" {
		return nil
	}
	var out []agentproto.Session
	for _, descID := range s.store.DescendantSessionIDs(sessionID) {
		if desc, _, found := s.store.FindSession(descID); found && desc.IsProviderNativeSubagent() && desc.ProviderSubagent != nil && agentproto.IsSubagentActiveStatus(desc.ProviderSubagent.Status) {
			out = append(out, desc)
		}
	}
	return out
}

// HandleUpstreamTurnStarted applies upstream Codex turn/started state and returns whether the host owns a non-subagent session and queued an interrupt.
func (s *Service) HandleUpstreamTurnStarted(threadID, turnID string) (sessionID string, isSubagent bool, wantInterrupt bool, found bool) {
	if s == nil || s.store == nil {
		return "", false, false, false
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok {
		s.registerPendingChildTurn(threadID, turnID)
		return "", false, false, false
	}
	if sess.IsSubagent() {
		s.recordResourceSessionEvent(agentproto.EngineCodex, agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: sess.ID,
			TurnID:    turnID,
		})
		s.handleChildTurnStarted(sess, threadID, turnID)
		return sess.ID, true, false, true
	}
	s.clearInterruptedThreadMarker(threadID)
	if s.hasActiveOrStartingTurn(sess.ID) {
		wantInterrupt = s.onNotificationTurnStarted(sess.ID, turnID)
	} else if s.consumeAbortedStartInterrupt(sess.ID) {
		wantInterrupt = true
	}
	var existingOwnTurns []string
	if sess.SideChat != nil {
		existingOwnTurns = sess.SideChat.OwnTurnIDs
	}
	recordOwnTurn := sess.IsSideChat() && turnID != "" && !slices.Contains(existingOwnTurns, turnID)
	keepUnread := botTurnKeepsUnread(sess, s.TurnOrigin(sess.ID))
	if recordOwnTurn || sess.Status != "running" || (sess.HasUnread && !keepUnread) || sess.LastError != "" || sess.TurnStartedAt == nil || sess.SettledAt != nil {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
			if recordOwnTurn {
				sc := st.EnsureSideChatState()
				if !slices.Contains(sc.OwnTurnIDs, turnID) {
					sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
				}
			}
			st.Status = "running"
			st.InterruptedByRestart = false
			st.AwaitingInput = false
			if !keepUnread {
				st.ClearUnread()
			}
			if st.TurnStartedAt == nil {
				v := time.Now().UnixMilli()
				if cycleStart := s.currentTurnCycleStartedAt(sess.ID); cycleStart > 0 {
					v = cycleStart
				}
				st.TurnStartedAt = &v
			}
			st.SettledAt = nil
			st.ClearErrorState()
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	return sess.ID, false, wantInterrupt, true
}

// HandleUpstreamThreadReverted clears runtime metadata and emits thread_reverted for threadID.
func (s *Service) HandleUpstreamThreadReverted(threadID string) {
	if s == nil || s.store == nil {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok || s.isRollingBack(sess.ID) { // Kong's own rollback reports itself
		return
	}
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)
	s.invalidatePromptSuggestion(sess.ID)
	s.resetSessionLiveStreamBuffers(sess.ID)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  threadID,
	})
}

// HandleUpstreamThreadDeleted deletes a session when its upstream Codex thread is deleted externally.
func (s *Service) HandleUpstreamThreadDeleted(threadID string) {
	if s == nil || s.store == nil {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadIDAny(threadID)
	if !ok {
		return
	}
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionExtraRuntime(sess.ID)
	s.clearSessionStreamState(sess.ID)
	s.cleanupSessionMediaDir(sess.ID)
	s.DeleteSessionServices(context.Background(), sess.ID)
	if _, snap, err := s.store.DeleteSession(sess.ID); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// HandleUpstreamThreadArchived archives a session when its upstream Codex thread is archived externally.
func (s *Service) HandleUpstreamThreadArchived(threadID string) {
	if s == nil || s.store == nil {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok {
		return
	}
	// Reuse the explicit archive path so upstream archive and local archive
	// leave identical runtime state: services stopped, provider closed, turns
	// and queues cleared, media removed, and goals paused.
	_, _ = s.ArchiveSession(context.Background(), sess.ID)
}

// HandleUpstreamThreadUnarchived restores an archived session when unarchived externally.
func (s *Service) HandleUpstreamThreadUnarchived(threadID string) {
	if s == nil || s.store == nil {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadIDAny(threadID)
	if !ok || sess.ArchivedAt == nil {
		return
	}
	if _, snap, err := s.store.UnarchiveSession(sess.ID); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// HandleUpstreamThreadStatusChanged mirrors upstream thread status transitions onto Store.
func (s *Service) HandleUpstreamThreadStatusChanged(threadID, nextStatus string) {
	if s == nil || s.store == nil {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok || sess.Status == nextStatus {
		return
	}
	if _, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = nextStatus
		if nextStatus != "running" {
			st.TurnStartedAt = nil
		}
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

// HandleUpstreamThreadNameUpdated syncs an upstream thread title rename onto a subagent or parent session.
func (s *Service) HandleUpstreamThreadNameUpdated(threadID, newTitle string) {
	newTitle = UpstreamSessionTitle(newTitle)
	if s == nil || s.store == nil || newTitle == "" {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok {
		return
	}
	if sess.IsSubagent() {
		s.updateSubagentTitleAndEmit(sess, newTitle)
		return
	}
	if _, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Title = newTitle
		st.TitleAuto = false
		st.TitlePending = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_name_updated",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Title:     newTitle,
	})
}

// HandleUpstreamThreadReadStateChanged syncs an upstream unread marker onto Store.
func (s *Service) HandleUpstreamThreadReadStateChanged(threadID, unreadKey string) {
	if s == nil || s.store == nil {
		return
	}
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok {
		return
	}
	if _, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		prevUnread := st.HasUnread
		prevLast := st.LastUnreadKey
		prevAcked := st.AckedUnreadKey
		nowMs := time.Now().UnixMilli()
		if unreadKey == "" {
			if prevUnread {
				st.LastReadAt = &nowMs
			}
			st.HasUnread = false
			st.LastUnreadKey = ""
			st.AckedUnreadKey = ""
		} else {
			st.LastUnreadKey = unreadKey
			if st.Status == "running" || st.Status == "interrupted" || s.hasBackgroundWorkForSession(sess.ID, time.Now()) || unreadKey == st.AckedUnreadKey {
				if prevUnread {
					st.LastReadAt = &nowMs
				}
				st.HasUnread = false
			} else {
				st.HasUnread = true
			}
		}
		return st.HasUnread != prevUnread || st.LastUnreadKey != prevLast || st.AckedUnreadKey != prevAcked
	}); err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}

// LatestSideChatCompletedTurn returns the newest completed turn index for a sidechat timeline.
func LatestSideChatCompletedTurn(turns []agentproto.HydrateTurn) int {
	return latestSideChatCompletedTurn(turns)
}

// CloneGoalState returns a defensive copy of g.
func CloneGoalState(g *agentproto.GoalState) *agentproto.GoalState {
	return agentproto.CloneGoal(g)
}

// RetainInjectedContextItems caches raw Responses API items locally so interrupted pre-turn restores survive restart.
func (s *Service) RetainInjectedContextItems(sessionID string, items []json.RawMessage) {
	s.retainInjectedContextItems(sessionID, items)
}

// HasRegisteredSlashHandlers reports whether any slash-command hook handlers are registered.
func (s *Service) HasRegisteredSlashHandlers() bool {
	return s.hasRegisteredSlashHandlers()
}

// RunInlineReviewStart transitions sessionID into an inline review turn around doStart.
func (s *Service) RunInlineReviewStart(sessionID, threadID, resolvedModel, resolvedEffort string, doStart func() (string, error)) (agentproto.Session, string, error) {
	if s == nil {
		return agentproto.Session{}, "", errors.New("agent service closed")
	}
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sessionID, false, nowMs)
	s.clearHeldTurnCompletion(sessionID)
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.TurnStartPending = true
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.ClearErrorState()
		if resolvedModel != "" && st.UserSelection.Model == "" {
			st.UserSelection.Model = resolvedModel
		}
		if resolvedEffort != "" && st.UserSelection.Effort == "" {
			st.UserSelection.Effort = resolvedEffort
		}
	})
	if err != nil {
		return agentproto.Session{}, "", err
	}
	s.notifyIndexChanged(snap)

	pending := s.beginTurnStart(sessionID)
	turnID, startErr := doStart()
	if startErr != nil {
		s.abortTurnStart(sessionID, pending)
		s.clearTurnCycleStartedAt(sessionID)
		errClass := ClassifyErrorClass(startErr.Error())
		failed, failSnap, _ := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			st.Status = "error"
			st.TurnStartPending = false
			st.TurnStartedAt = nil
			st.LastError = startErr.Error()
			st.LastErrorClass = errClass
			st.LastErrorResetAt = ""
			st.LastErrorActionURL = ""
		})
		s.notifyIndexChanged(failSnap)
		return failed, "", startErr
	}
	_ = s.finishTurnStart(sessionID, pending, turnID)
	if accepted, acceptedSnap, aErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.TurnStartPending = false
	}); aErr == nil {
		updated = accepted
		s.notifyIndexChanged(acceptedSnap)
	}
	return updated, turnID, nil
}
