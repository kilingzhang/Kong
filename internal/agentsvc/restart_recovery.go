//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strings"
)

const MaxRestartContinuationChain = 3

type liveRestartSnapshot struct {
	activeTurnID string
	bgTasks      []agentproto.PersistedBackgroundTask
}

func (s *Service) snapshotLiveRestartBySession() map[string]liveRestartSnapshot {
	if s == nil {
		return nil
	}
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	if len(s.streams.streamBySession) == 0 {
		return nil
	}
	out := make(map[string]liveRestartSnapshot, len(s.streams.streamBySession))
	for sid, st := range s.streams.streamBySession {
		if st == nil || sid == "" {
			continue
		}
		var entry liveRestartSnapshot
		entry.activeTurnID = st.activeTurnID
		for _, k := range st.liveOrder {
			li := st.liveItems[k]
			if li == nil {
				continue
			}
			it := li.item
			isRunning := it.Status == "" || it.Status == "running" || it.Status == "inProgress"
			if !isRunning {
				continue
			}
			if it.Kind == "command" || it.Kind == "mcp_tool" || it.Kind == "subagent" {
				entry.bgTasks = append(entry.bgTasks, agentproto.PersistedBackgroundTask{
					ID:          it.ID,
					Kind:        it.Kind,
					Label:       firstNonEmptyString(strings.TrimSpace(it.ToolName), strings.TrimSpace(it.Text)),
					Command:     agentproto.TruncateWireUTF8Bytes(strings.TrimSpace(it.Command), 240),
					TurnID:      li.turnID,
					Awaited:     true,
					StartedAtMs: it.StartedAtMs,
				})
			}
		}
		if entry.activeTurnID != "" || len(entry.bgTasks) > 0 {
			out[sid] = entry
		}
	}
	return out
}

// PrepareForShutdown persists active turn and awaited background task state across
// sessions and settles unfinished local-history live turns before kongd closes modules.
func (s *Service) PrepareForShutdown(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	_ = ctx
	nowMs := s.currentTime().UnixMilli()
	bgStates := s.backgroundTaskStatesBySession()
	liveBySess := s.snapshotLiveRestartBySession()
	snap := s.store.Snapshot()

	for _, sess := range snap.Sessions {
		if sess.ArchivedAt != nil {
			continue
		}
		bgSt := bgStates[sess.ID]
		liveInfo := liveBySess[sess.ID]
		isActive := sess.Status == "running" || s.activeTurn(sess.ID) != "" || liveInfo.activeTurnID != ""
		hasBg := bgSt.Count > 0 || bgSt.WakeupPending || len(bgSt.ItemIDs) > 0 || len(liveInfo.bgTasks) > 0
		if !isActive && !hasBg {
			continue
		}

		awaited := mergePersistedBackgroundTasks(bgSt, liveInfo.bgTasks, nowMs)
		note := buildShutdownRestartNote(isActive, awaited, "Server shut down")
		targetTurnID := firstNonEmptyString(s.activeTurn(sess.ID), liveInfo.activeTurnID)
		s.appendLocalHistoryShutdownNotice(sess, targetTurnID, "Server shut down", nowMs)

		_, _, _, _ = s.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
			if st.ArchivedAt != nil {
				return false
			}
			rec := st.RestartRecovery
			if rec == nil {
				rec = &agentproto.RestartRecoveryState{}
			} else {
				rec = agentproto.CloneRestartRecoveryState(rec)
			}
			rec.ActiveAtShutdown = isActive
			rec.AwaitedBackgroundTasks = awaited
			rec.PendingRestartNote = note
			rec.LastRestartAtMs = nowMs
			st.RestartRecovery = rec
			return true
		})
	}
}

func mergePersistedBackgroundTasks(bgSt SessionBackgroundSnapshot, liveTasks []agentproto.PersistedBackgroundTask, nowMs int64) []agentproto.PersistedBackgroundTask {
	seen := make(map[string]bool, len(bgSt.ItemIDs)+len(liveTasks))
	var out []agentproto.PersistedBackgroundTask
	for _, t := range liveTasks {
		if t.ID != "" {
			seen[t.ID] = true
		}
		t.Awaited = true
		if t.StartedAtMs <= 0 {
			t.StartedAtMs = nowMs
		}
		out = append(out, t)
	}
	for _, id := range bgSt.ItemIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, agentproto.PersistedBackgroundTask{
			ID:          id,
			Kind:        "background",
			Awaited:     true,
			StartedAtMs: nowMs,
		})
	}
	return out
}

func buildShutdownRestartNote(wasActive bool, awaited []agentproto.PersistedBackgroundTask, header string) string {
	var parts []string
	if header == "" {
		header = "Server restarted"
	}
	if wasActive {
		parts = append(parts, fmt.Sprintf("%s while an assistant turn was still in progress.", header))
	} else {
		parts = append(parts, fmt.Sprintf("%s.", header))
	}
	if len(awaited) > 0 {
		var labels []string
		for _, t := range awaited {
			lbl := firstNonEmptyString(t.Command, t.Label, t.ID)
			if lbl != "" {
				labels = append(labels, lbl)
			}
			if len(labels) >= 4 {
				break
			}
		}
		if len(labels) > 0 {
			parts = append(parts, fmt.Sprintf("Interrupted awaited background tasks (%d): %s.", len(awaited), strings.Join(labels, ", ")))
		} else {
			parts = append(parts, fmt.Sprintf("Interrupted %d awaited background task(s).", len(awaited)))
		}
	}
	return strings.Join(parts, " ")
}

func (s *Service) appendLocalHistoryShutdownNotice(sess agentproto.Session, activeTurnID, noticeText string, nowMs int64) {
	ns, ok := s.localHistoryNamespaceForSession(sess)
	if !ok {
		return
	}
	doc := s.loadLocalHistory(ns, sess.ID)
	noticeID := fmt.Sprintf("restart-notice-%d", nowMs)
	noticeItem := agentproto.TurnItem{
		ID:            noticeID,
		Kind:          agentproto.TurnItemKindNotification,
		Source:        agentproto.TurnItemSourceSchedulerRelay,
		Text:          noticeText,
		Status:        "completed",
		StartedAtMs:   nowMs,
		CompletedAtMs: nowMs,
	}
	modified := false
	if len(doc.Turns) > 0 {
		last := &doc.Turns[len(doc.Turns)-1]
		if activeTurnID != "" && last.TurnID == activeTurnID || last.Status == "running" {
			last.Status = "interrupted"
			last.CompletedAtMs = nowMs
			settleRunningTurnItems(last, nowMs)
			last.Items = append(last.Items, noticeItem)
			modified = true
		}
	}
	if !modified && activeTurnID != "" {
		var items []agentproto.TurnItem
		if turns, _ := s.overlayLiveStreamOnHydrate(sess.ID, activeTurnID, nil); len(turns) > 0 {
			items = slices.Clone(turns[len(turns)-1].Items)
		}
		tmp := agentproto.HydrateTurn{
			TurnID:        activeTurnID,
			Status:        "interrupted",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
			Items:         items,
		}
		settleRunningTurnItems(&tmp, nowMs)
		tmp.Items = append(tmp.Items, noticeItem)
		doc.Turns = upsertPersistedTurn(slices.Clone(doc.Turns), tmp)
		modified = true
	}
	if modified {
		s.saveLocalHistory(ns, sess.ID, doc)
	}
}

func settleRunningTurnItems(turn *agentproto.HydrateTurn, nowMs int64) {
	if turn == nil {
		return
	}
	for i := range turn.Items {
		st := turn.Items[i].Status
		if st == "" || st == "running" || st == "inProgress" {
			turn.Items[i].Status = "interrupted"
			if turn.Items[i].CompletedAtMs <= 0 {
				turn.Items[i].CompletedAtMs = nowMs
			}
		}
	}
}

func (s *Service) settleRecoveredLocalTurns(recovered []agentproto.Session) {
	if s == nil || len(recovered) == 0 {
		return
	}
	nowMs := s.currentTime().UnixMilli()
	for _, sess := range recovered {
		ns, ok := s.localHistoryNamespaceForSession(sess)
		if !ok {
			continue
		}
		doc := s.loadLocalHistory(ns, sess.ID)
		if len(doc.Turns) == 0 {
			continue
		}
		last := &doc.Turns[len(doc.Turns)-1]
		hasRunning := last.Status == "running"
		for _, it := range last.Items {
			if it.Status == "" || it.Status == "running" || it.Status == "inProgress" {
				hasRunning = true
				break
			}
		}
		if !hasRunning {
			continue
		}
		last.Status = "interrupted"
		last.CompletedAtMs = nowMs
		settleRunningTurnItems(last, nowMs)
		last.Items = append(last.Items, agentproto.TurnItem{
			ID:            fmt.Sprintf("restart-notice-%d", nowMs),
			Kind:          agentproto.TurnItemKindNotification,
			Source:        agentproto.TurnItemSourceSchedulerRelay,
			Text:          "Server restarted",
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
		})
		s.saveLocalHistory(ns, sess.ID, doc)
	}
}

// ResumeRestartedSessions automatically continues eligible sessions interrupted by a daemon restart.
func (s *Service) ResumeRestartedSessions(ctx context.Context) int {
	if s == nil || s.store == nil {
		return 0
	}
	if ctx == nil {
		ctx = s.SchedulerContext()
	}
	snap := s.store.Snapshot()
	candidates := make([]agentproto.Session, 0)
	for _, sess := range snap.Sessions {
		if !sessionEligibleForServerRestartContinue(sess) {
			continue
		}
		if s.hasQueuedTurns(sess.ID) || s.hasPendingRequests(sess.ID) {
			continue
		}
		candidates = append(candidates, sess)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].UpdatedAt < candidates[j].UpdatedAt
	})
	dispatched := 0
	for _, sess := range candidates {
		s.consumeRestartInterruption(sess.ID)
		note := s.takePendingRestartNote(sess.ID)
		var appendCtx []string
		if note != "" {
			appendCtx = []string{note}
		}
		opts := agentproto.TurnOptions{
			RuntimeMode:     sess.RuntimeMode,
			AppendContext:   appendCtx,
			IsSchedulerTurn: true,
		}
		if _, _, err := s.executeScheduledOrDirectTurn(ctx, sess.ID, "Continue", opts); err == nil {
			dispatched++
		}
	}
	return dispatched
}

func sessionEligibleForServerRestartContinue(sess agentproto.Session) bool {
	if sess.ArchivedAt != nil || sess.IsHiddenChild() || sess.IsCreation() || sess.ResourcePaused() {
		return false
	}
	if sess.Status != "interrupted" || !sess.InterruptedByRestart || sess.AwaitingInput || sess.SettledAt != nil {
		return false
	}
	if rec := sess.RestartRecovery; rec != nil {
		if rec.SettledOverride == "settled" || rec.ContinuationChain > MaxRestartContinuationChain {
			return false
		}
	}
	return true
}

func (s *Service) hasPendingRequests(sessionID string) bool {
	return len(s.PendingRequests(sessionID)) > 0
}

func (s *Service) resetRestartContinuationOnManualTurn(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.RestartRecovery == nil {
		return
	}
	if sess.RestartRecovery.ContinuationChain == 0 && sess.RestartRecovery.SettledOverride == "" {
		return
	}
	_, _, _, _ = s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
		if st.RestartRecovery == nil {
			return false
		}
		st.RestartRecovery.ContinuationChain = 0
		st.RestartRecovery.SettledOverride = ""
		return true
	})
}

func (s *Service) takePendingRestartNote(sessionID string) string {
	if s == nil || sessionID == "" {
		return ""
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.RestartRecovery == nil || strings.TrimSpace(sess.RestartRecovery.PendingRestartNote) == "" {
		return ""
	}
	note := strings.TrimSpace(sess.RestartRecovery.PendingRestartNote)
	_, _, _, _ = s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
		if st.RestartRecovery == nil || st.RestartRecovery.PendingRestartNote == "" {
			return false
		}
		st.RestartRecovery.PendingRestartNote = ""
		return true
	})
	return note
}

// ForceStopSession immediately aborts active and queued work and closes the live provider session.
func (s *Service) ForceStopSession(ctx context.Context, sessionID string) error {
	if s == nil {
		return ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	s.cancelUsageLimitRecovery(sessionID)
	s.clearSessionQueue(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")

	turnID := s.activeTurn(sessionID)
	s.clearActiveTurn(sessionID)
	s.clearHeldTurnCompletion(sessionID)
	s.clearDeferredBackgroundUnread(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.clearTurnSlotState(sessionID)
	s.stallMonitor.untrack(sessionID)

	_, _ = s.interruptLiveProviderSession(ctx, sessionID)
	s.closeLiveProviderSession(sessionID)
	tr := s.takeTurnTracking(sessionID)

	nowMs := s.currentTime().UnixMilli()
	updated, snap, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.Status = "interrupted"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = nil
		st.ClearErrorState()
		if st.RestartRecovery != nil {
			st.RestartRecovery.ActiveAtShutdown = false
			st.RestartRecovery.AwaitedBackgroundTasks = nil
		}
	})
	if uErr != nil {
		return uErr
	}
	if turnID != "" {
		s.pruneLiveStreamTurnItems(sessionID, turnID, "interrupted", false, nil, nil)
		ev := agentproto.SessionEvent{
			Type:          "turn_completed",
			SessionID:     sessionID,
			ThreadID:      sess.ActiveNativeThreadID(),
			TurnID:        turnID,
			Status:        "interrupted",
			CompletedAtMs: nowMs,
		}
		s.persistProviderTurnSnapshot(sessionID, updated, ev, tr)
		s.emitEvent(ev)
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return nil
}
