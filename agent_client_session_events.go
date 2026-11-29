package main

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"strings"
	"time"
)

func (a *app) applyAgentSessionEvent(ev agentproto.SessionEvent) {
	if ev.SessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(ev.SessionID)
	if ev.Seq > 0 {
		if ev.Seq <= sv.lastSeq {
			return
		}
		sv.lastSeq = ev.Seq
		sv.hydration.diskCacheOnly = false
	}
	sv.cacheDirty = true
	evStepKind := ev.Status
	if (evStepKind == "" || evStepKind == "completed" || evStepKind == "running") && ev.Item != nil && ev.Item.Kind != "" {
		evStepKind = ev.Item.Kind
	}
	if agentModelStepKind(evStepKind) && (ev.Type == "item_started" || ev.Type == "item_completed") {
		a.recordAgentRunningToolsDiag(sv, ev)
		markAgentBackgroundRunningTools(sv, ev.TurnID)
	} else if ev.Type == "turn_plan_updated" || ev.Type == "agent_delta" || ev.Type == "reasoning_text_delta" || ev.Type == "reasoning_summary_delta" {
		markAgentBackgroundRunningTools(sv, ev.TurnID)
	}
	if a.applyAgentImmediateControlEvent(sv, ev) {
		return
	}
	if ev.Type != "error" && ev.Type != "thread_name_updated" {
		clearAgentSessionRetry(sv)
	}
	itemKind := a.normalizeAgentEventUserItem(sv, &ev)

	switch ev.Type {
	case "turn_started":
		a.applyAgentTurnStartedEvent(sv, ev)
	case "item_started":
		a.applyAgentItemStartedEvent(sv, ev, itemKind)
	case "item_completed":
		a.applyAgentItemCompletedEvent(sv, ev, itemKind)
	case "turn_completed":
		a.applyAgentTurnCompletedEvent(sv, ev)
	case "thread_name_updated":
		if ev.Title != "" {
			a.mutateAgentIndexSession(ev.SessionID, func(s *agentproto.Session) bool {
				if s.Title == ev.Title {
					return false
				}
				s.Title = ev.Title
				return true
			})
		}
	case "error":
		a.applyAgentErrorEvent(sv, ev)
	default:
		a.applyAgentStreamDeltaEvent(sv, ev)
	}
	a.wireInspector().MaybeScheduleRefresh(ev.SessionID, ev.Type)
}

// applyAgentReplayedEvents applies historical session events (from
// agent_session_events_batch or inline attach replay) without mutating the
// authoritative sidebar index or firing live turn notifications.
func (a *app) applyAgentReplayedEvents(events []agentproto.SessionEvent) (replayedAny, needRedraw bool) {
	if len(events) == 0 {
		return false, false
	}
	a.agent.replayingEvents++
	defer func() {
		a.agent.replayingEvents--
	}()
	for _, sev := range events {
		a.applyAgentSessionEvent(sev)
		replayedAny = true
		if a.agentSessionEventRequiresRedraw(sev) {
			needRedraw = true
		}
	}
	return replayedAny, needRedraw
}

func (a *app) applyAgentImmediateControlEvent(sv *agentSessionView, ev agentproto.SessionEvent) bool {
	switch ev.Type {
	case "queue_updated", "queued_turn_dispatched", "queued_turn_failed":
		a.applyAgentQueueSessionEvent(sv, ev)
		return true
	case "request_opened":
		a.applyAgentRequestOpened(sv, ev)
		a.mobileRuntime().SyncLiveActivity()
		return true
	case "request_resolved":
		a.applyAgentRequestResolved(sv, ev)
		a.mobileRuntime().SyncLiveActivity()
		return true
	case "token_usage_updated":
		a.applyAgentTokenUsageUpdated(sv, ev)
		return true
	case "compacted":
		a.applyAgentCompacted(sv, ev)
		return true
	case "turn_diff_updated":
		sv.turnDiff = ev.Text
		a.explorer().SyncTurnDiffPreviewPanes(ev.SessionID, ev.Text)
		return true
	case "thread_reverted":
		sv.turnDiff = ""
		a.explorer().SyncTurnDiffPreviewPanes(ev.SessionID, "")
		sv.promptSuggestion = nil
		if sv.rewindInFlight > 0 {
			return true
		}
		a.agentRehydrateSessionWithReset(ev.SessionID, true)
		return true
	case "session_history_refreshed":
		sv.promptSuggestion = nil
		if !sv.hydration.hydrated && !a.isSessionBoundInWorkspace(ev.SessionID) {
			return true
		}
		a.agentRehydrateSessionWithReset(ev.SessionID, true)
		return true
	case "thread_goal_updated":
		sv.goal = cloneThreadGoal(ev.Goal)
		return true
	case "thread_goal_cleared":
		sv.goal = nil
		return true
	case "scheduler_event":
		a.applyAgentSchedulerEvent(sv, ev)
		return true
	case agentproto.SessionEventArtifactNotified, agentproto.SessionEventExtensionEvent:
		a.applyAgentExtensionTimelineEvent(sv, ev)
		return true
	case agentproto.SessionEventExtensionOverlay:
		a.applyAgentExtensionOverlayEvent(sv, ev)
		return true
	case "swarm_board_delta":
		if ev.SwarmDelta != nil {
			a.applyAgentSwarmBoardDelta(ev.SessionID, *ev.SwarmDelta)
		}
		return true
	case "warning_dismissed":
		key := strings.TrimSpace(ev.WarningKey)
		if key == "" {
			key = agentproto.SessionWarningKey(ev.Text)
		}
		if key == "" {
			return true
		}
		kept := make([]string, 0, len(sv.warnings))
		for _, existing := range sv.warnings {
			if agentproto.SessionWarningKey(existing) != key {
				kept = append(kept, existing)
			}
		}
		sv.warnings = kept
		return true
	case "mcp_auth_required":
		a.recordClaudeMCPAuthRequired(ev.SessionID, ev.Text)
		return true
	case "warning", "guardian_warning":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			key := agentproto.SessionWarningKey(msg)
			dup := false
			for _, existing := range sv.warnings {
				if agentproto.SessionWarningKey(existing) == key {
					dup = true
					break
				}
			}
			if !dup {
				sv.warnings = append(sv.warnings, msg)
			}
		}
		return true
	case "model_rerouted":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			sv.modelReroute = msg
		}
		return true
	case "prompt_suggestion":
		if a.promptSuggestionsEnabledForSession(ev.SessionID) {
			txt := strings.TrimSpace(ev.Text)
			tid := strings.TrimSpace(ev.TurnID)
			sess, hasSess := a.agentFindSession(ev.SessionID)
			if txt != "" && tid != "" && sv.activeTurnID == "" && sv.status != "running" && !(hasSess && sess.HasActiveWork()) && !sv.interrupted && sv.status != "error" && (sv.latestTurnID == "" || sv.latestTurnID == tid) {
				sv.promptSuggestion = &agentproto.PromptSuggestion{TurnID: tid, Text: txt}
				if sv.latestTurnID == "" {
					sv.latestTurnID = tid
				}
			}
		}
		return true
	case "guardian_review":
		return true
	case "thread_name_updated":
		return false
	default:
		sv.contentSeq++
		return false
	}

}

func (a *app) normalizeAgentEventUserItem(sv *agentSessionView, ev *agentproto.SessionEvent) string {
	if ev.Type != "item_started" && ev.Type != "item_completed" {
		return ""
	}
	itemKind := agentResolveEventItemKind(sv, *ev)
	if itemKind != "user" {
		return itemKind
	}
	sess, _ := a.agentFindSession(ev.SessionID)
	text := ev.Text
	if text == "" && ev.Item != nil {
		text = ev.Item.Text
	}
	ev.Text = agentUserMessageText(text, sess)
	if ev.Item != nil && ev.Item.Text != "" {
		itemText := ev.Text
		if ev.Item.Text != text {
			itemText = agentUserMessageText(ev.Item.Text, sess)
		}
		if itemText != ev.Item.Text {
			item := *ev.Item
			item.Text = itemText
			ev.Item = &item
		}
	}
	return itemKind
}

func (a *app) findOrCreateAgentRenderItem(sv *agentSessionView, itemID, turnID, kind string) *agentRenderItem {
	if itemID != "" {
		if existing := sv.lookupRenderItem(turnID, itemID); existing != nil {
			if turnID != "" && existing.TurnID == "" {
				existing.TurnID = turnID
				sv.indexRenderItem(existing)
			}
			applyPendingItemApproval(sv, existing)
			return existing
		}
	}
	if kind == "compaction" && len(sv.items) > 0 {
		if last := sv.items[len(sv.items)-1]; last != nil && last.Kind == "compaction" && (last.TurnID == turnID || last.TurnID == "" || turnID == "") {
			if itemID != "" && last.ID != itemID {
				sv.unindexRenderItemID(last.TurnID, last.ID)
				last.ID = itemID
			}
			if turnID != "" && last.TurnID == "" {
				last.TurnID = turnID
			}
			sv.indexRenderItem(last)
			return last
		}
	}
	nowMs := time.Now().UnixMilli()
	ri := &agentRenderItem{
		ID:     itemID,
		TurnID: turnID,
		Kind:   kind,
		Status: "running",
	}
	if kind == "user" {
		ri.SentAtMs = nowMs
	} else {
		ri.StartedAtMs = nowMs
	}
	if ri.ID == "" {
		a.agent.localOptimistic++
		ri.ID = fmt.Sprintf("evt-item-%d", a.agent.localOptimistic)
	}
	applyPendingItemApproval(sv, ri)
	sv.items = append(sv.items, ri)
	sv.indexRenderItem(ri)
	return ri
}

func (a *app) applyAgentTurnStartedEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	sv.activeTurnID = ev.TurnID
	if ev.TurnID != "" {
		sv.latestTurnID = ev.TurnID
		if sv.disclosures.turnStartedAtMs == nil {
			sv.disclosures.turnStartedAtMs = make(map[string]int64)
		}
		if sv.disclosures.turnStartedAtMs[ev.TurnID] <= 0 {
			sv.disclosures.turnStartedAtMs[ev.TurnID] = time.Now().UnixMilli()
		}
	}
	sv.promptSuggestion = nil
	sv.clearTurnError()
	sv.interrupted = false
	shouldNotifyWorking := a.agent.replayingEvents == 0 && !sv.workingNotified
	sv.status = "running"
	if a.agent.replayingEvents == 0 {
		a.setAgentSessionStatus(ev.SessionID, "running", "")
	}
	if shouldNotifyWorking && a.shell().NotifyAgentTurnStarted(ev.SessionID, a.msg().NotifStatusWorking()) {
		sv.workingNotified = true
	}
	for _, it := range sv.items {
		if it.optimistic && it.TurnID == "" && it.Phase != "steer" {
			it.TurnID = ev.TurnID
			sv.indexRenderItem(it)
			break
		}
	}
	// A new turn proves any earlier turn is over. Items from that turn
	// that never received item_completed (server restart mid-turn) must
	// not keep spinning behind the new turn.
	for _, it := range sv.items {
		if it == nil || it.Completed || it.TurnID == "" || ev.TurnID == "" || it.TurnID == ev.TurnID {
			continue
		}
		// A background command or active subagent outlives its origin turn;
		// starting a wakeup continuation or follow-up turn must not mark it interrupted.
		if agentItemBackgroundRunning(it) {
			continue
		}
		it.Completed = true
		if it.Status == "" || it.Status == "running" {
			it.Status = "interrupted"
		}
	}

}

func (a *app) applyAgentItemStartedEvent(sv *agentSessionView, ev agentproto.SessionEvent, itemKind string) {
	kind := itemKind
	if kind == "user" {
		if !a.applyAgentUserEventItem(sv, ev) {
			ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "user")
			if ev.Phase != "" {
				ri.Phase = ev.Phase
			}
			if ev.Text != "" {
				ri.Text = ev.Text
			}
			copyTurnItemMeta(ri, ev.Item)
			if ri.SentAtMs <= 0 {
				if sess, ok := a.agentFindSession(ev.SessionID); ok && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 && (ev.TurnID == "" || sv.activeTurnID == "" || ev.TurnID == sv.activeTurnID) {
					ri.SentAtMs = *sess.TurnStartedAt
				} else {
					ri.SentAtMs = time.Now().UnixMilli()
				}
			}
			ri.Status = "completed"
			ri.Completed = true
		}
		return
	}
	ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, kind)
	ri.Kind = kind
	if ev.Phase != "" {
		ri.Phase = ev.Phase
	}
	if agentShouldPreferIncomingText(ri.Text, ev.Text) {
		ri.Text = ev.Text
	}
	copyTurnItemMeta(ri, ev.Item)
	wasCompleted := ri.Completed
	if ri.Kind == "subagent" && ev.Item != nil && ev.Item.Status != "" {
		ri.Status = ev.Item.Status
		ri.Completed = agentproto.IsSubagentSettledStatus(ri.Status)
	} else if ri.Kind == agentproto.TurnItemKindNotification {
		if ev.Item != nil && ev.Item.Status != "" && ev.Item.Status != "running" {
			ri.Status = ev.Item.Status
		} else {
			ri.Status = agentproto.SubagentStatusCompleted
		}
		ri.Completed = true
		if ri.StartedAtMs <= 0 {
			ri.StartedAtMs = time.Now().UnixMilli()
		}
	} else {
		ri.Status = "running"
		ri.Completed = false
	}
	if ri.Kind == "compaction" {
		sv.compacting = false
		noteAgentClientCompactionStarted(sv, ri)
	}
	if wasCompleted && ri.Kind != "subagent" && ri.Kind != agentproto.TurnItemKindNotification {
		// Item events arriving out of order would leave a row spinning with
		// no further completion coming, so record the inversion itself.
		a.recordAgentItemRestartedDiag(sv, ev, ri)
	}

}

func (a *app) applyAgentStreamDeltaEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	switch ev.Type {
	case "subagent_updated":
		targetID := ev.ItemID
		if ev.Item != nil && ev.Item.ID != "" {
			targetID = ev.Item.ID
		}
		ri := a.findOrCreateAgentRenderItem(sv, targetID, ev.TurnID, "subagent")
		ri.Kind = "subagent"
		if ev.Item != nil && ev.Item.Text != "" {
			ri.Text = ev.Item.Text
		} else if ev.Text != "" {
			ri.Text = ev.Text
		}
		copyTurnItemMeta(ri, ev.Item)
		nextStatus := firstNonEmptyString(ev.Status, ri.Status)
		if ev.Item != nil && ev.Item.Status != "" {
			nextStatus = ev.Item.Status
		}
		if nextStatus != "" {
			ri.Status = nextStatus
		}
		ri.Completed = agentproto.IsSubagentSettledStatus(ri.Status)

	case "reasoning_summary_part":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "thought")
		if ev.SummaryIndex > 0 && ri.ThoughtSummary != "" && !strings.HasSuffix(ri.ThoughtSummary, "\n\n") {
			ri.ThoughtSummary += "\n\n"
		}

	case "reasoning_summary_delta":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "thought")
		ri.ThoughtSummary += ev.Delta

	case "reasoning_text_delta":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "thought")
		ri.ThoughtText += ev.Delta

	case "agent_delta":
		kind := "assistant"
		if ev.Status == "commentary" {
			kind = "commentary"
		}
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, kind)
		if ev.Status == "commentary" {
			ri.Kind = "commentary"
		}
		if ev.Phase != "" {
			ri.Phase = ev.Phase
		}
		ri.Text += ev.Delta

	case "command_output_delta":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "command")
		ri.Output = appendBoundedOutput(ri.Output, ev.Delta)

	case "file_change_delta":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "file_change")
		ri.Output = appendBoundedOutput(ri.Output, ev.Delta)

	case "file_change_updated":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "file_change")
		copyTurnItemMeta(ri, ev.Item)
		a.explorer().SyncFilePreviewAfterFileChange(ev.SessionID, ri.Changes, false)

	case "plan_delta":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "plan")
		if ri.Source == "" {
			ri.Source = "proposed"
		}
		ri.Text += ev.Delta

	case "turn_plan_updated":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "plan")
		if ri.Source == "" {
			ri.Source = "checklist"
		}
		copyTurnItemMeta(ri, ev.Item)
		if ev.Text != "" {
			ri.Text = ev.Text
		}
		planStatus := ""
		if ev.Item != nil && ev.Item.Status != "" {
			planStatus = ev.Item.Status
		} else if ev.Status != "" {
			planStatus = ev.Status
		}
		if ri.Source == "proposed" && (planStatus == "running" || planStatus == "inProgress" || planStatus == "pending") {
			ri.Completed = false
			ri.Status = "running"
		} else {
			ri.Completed = true
			ri.Status = "completed"
		}

	case "mcp_progress":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "mcp_tool")
		if ev.Text != "" {
			ri.Text = ev.Text
		}

	}
}

func (a *app) applyAgentItemCompletedEvent(sv *agentSessionView, ev agentproto.SessionEvent, itemKind string) {
	kind := itemKind
	if kind == "user" {
		applied := a.applyAgentUserEventItem(sv, ev)
		if ev.Phase == "steer" {
			a.recordAgentSteerDiag(sv, ev)
		}
		if applied {
			return
		}
	}
	ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, kind)
	ri.Kind = kind
	thoughtWasRunning := ri.Kind == "thought" && (!ri.Completed || ri.Status == "running")
	a.recordAgentToolSettledDiag(sv, ev, ri)
	if ev.Phase != "" {
		ri.Phase = ev.Phase
	}
	ri.Completed = true
	ri.Background = false
	if ev.DurationMs > 0 {
		ri.DurationMs = ev.DurationMs
	}
	if agentShouldPreferIncomingText(ri.ThoughtSummary, ev.ThoughtSummary) {
		ri.ThoughtSummary = ev.ThoughtSummary
	}
	if agentShouldPreferIncomingText(ri.ThoughtText, ev.ThoughtText) {
		ri.ThoughtText = ev.ThoughtText
	}
	if agentShouldPreferIncomingText(ri.Text, ev.Text) {
		ri.Text = ev.Text
	}
	if ev.Item != nil {
		copyTurnItemMeta(ri, ev.Item)
		if ev.Item.Status != "" && ev.Item.Status != "running" {
			ri.Status = ev.Item.Status
		} else {
			ri.Status = "completed"
		}
	} else if ri.Kind != agentproto.TurnItemKindNotification || ri.Status == "" || ri.Status == "running" {
		ri.Status = "completed"
	}
	if ri.Kind == "compaction" {
		sv.compacting = false
		noteAgentClientCompactionCompleted(sv, ri)
	}
	if ri.Kind == "file_change" {
		a.explorer().SyncFilePreviewAfterFileChange(ev.SessionID, ri.Changes, true)
		if a.isSessionDisplayedInAnyPane(ev.SessionID) {
			ownerSID, _ := splitServerEntityID(ev.SessionID)
			a.invalidateImageThumbFreshnessForPaths(ownerSID, ri.Changes)
		}
	}
	if ri.Kind == "assistant" {
		a.recordAgentAnswerItemDiag(sv, ev, ri)
	}
	if ri.Kind == "assistant" || ri.Kind == "commentary" {
		a.observeCompletedTurnItemForTranslation(ev.SessionID, "", sv, ri)
	}
	if ri.Kind == "thought" {
		a.recordAgentThoughtCompletedDiag(sv, ev, ri, thoughtWasRunning)
	} else if a.isSessionDisplayedInAnyPane(ev.SessionID) {
		ownerSID, _ := splitServerEntityID(ev.SessionID)
		a.invalidateImageThumbFreshnessForServer(ownerSID)
	}
	a.settleOvertakenAgentThoughts(sv, ev)

}

func (a *app) applyAgentTurnCompletedEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	if a.isSessionDisplayedInAnyPane(ev.SessionID) {
		ownerSID, _ := splitServerEntityID(ev.SessionID)
		a.invalidateImageThumbFreshnessForServer(ownerSID)
	}
	a.recordAgentTurnEndLeftoversDiag(sv, ev)
	if ev.Status == "completed" {
		if sess, ok := a.agentFindSession(ev.SessionID); ok && sess.IsSideChat() {
			sv.sideChatCompletedTurnID = ev.TurnID
		}
	}
	sv.compacting = false
	if ev.TurnID != "" && ev.DurationMs > 0 {
		sv.disclosures.turnDurationMs[ev.TurnID] = ev.DurationMs
	}
	if ev.TurnID != "" {
		completedAtMs := ev.CompletedAtMs
		if completedAtMs <= 0 {
			completedAtMs = time.Now().UnixMilli()
		}
		sv.disclosures.turnCompletedAtMs[ev.TurnID] = completedAtMs
		sv.latestTurnID = ev.TurnID
	}
	if ev.TurnID == "" || sv.activeTurnID == ev.TurnID {
		sv.activeTurnID = ""
	}
	sv.interrupted = false
	nextSessStatus := "idle"
	switch ev.Status {
	case "interrupted":
		sv.interrupted = !ev.WillContinue
		nextSessStatus = "interrupted"
	case "failed":
		nextSessStatus = "error"
	}
	if ev.Status != "completed" {
		sv.promptSuggestion = nil
	}
	lastErr := ev.Error
	if ev.Error != "" {
		sv.setTurnError(ev.Error, ev.ResetAt, ev.VerificationURL)
		a.shell().RecordDiag("session", "turn_error", map[string]any{
			"session_id": ev.SessionID,
			"turn_id":    ev.TurnID,
			"status":     ev.Status,
			"error":      ev.Error,
			"reset_at":   ev.ResetAt,
		})
	} else if ev.Status != "failed" {
		sv.clearTurnError()
	} else {
		lastErr = sv.turnError
	}
	if a.agent.replayingEvents == 0 && (ev.BackgroundTaskCount > 0 || ev.BackgroundWakeupPending || !ev.WillContinue) {
		a.setAgentSessionBackgroundState(ev.SessionID, ev.BackgroundTaskCount, ev.BackgroundWakeupPending)
	}
	a.scheduleClientCacheSaveSession(ev.SessionID)
	if ev.WillContinue || (nextSessStatus == "idle" && (ev.BackgroundTaskCount > 0 || ev.BackgroundWakeupPending)) {
		sv.status = "running"
		if a.agent.replayingEvents == 0 {
			a.setAgentSessionStatus(ev.SessionID, "running", "")
		}
	} else {
		sv.status = nextSessStatus
		if a.agent.replayingEvents == 0 {
			a.setAgentSessionStatus(ev.SessionID, nextSessStatus, lastErr)
		}
	}
	a.reconcileAgentTurnCompletedItems(sv, ev)
	var lastTurnAssistant *agentRenderItem
	for _, it := range sv.items {
		if ev.TurnID == "" || it.TurnID == "" || it.TurnID == ev.TurnID {
			// A background command outlives a normally completed turn; keep
			// it running until the engine reports the process exit. An
			// interrupted or failed turn settles its leftovers instead.
			if ev.Status == "completed" && agentItemBackgroundRunning(it) {
				continue
			}
			if !it.Completed {
				it.Completed = true
				if it.Status == "" || it.Status == "running" {
					if ev.Status == "interrupted" {
						it.Status = "interrupted"
					} else if ev.Status == "failed" && it.Kind == "compaction" {
						it.Status = "failed"
					} else {
						it.Status = "completed"
					}
				}
				if it.Kind == "compaction" {
					noteAgentClientCompactionCompleted(sv, it)
				}
			}
			if it.Kind == "assistant" && it.Phase != "commentary" {
				lastTurnAssistant = it
			}
		}
	}
	if ev.Status == "interrupted" && lastTurnAssistant != nil {
		lastTurnAssistant.Status = "interrupted"
		lastTurnAssistant.Completed = true
	}
	if ev.TurnID != "" {
		if sv.turnStatus == nil {
			sv.turnStatus = make(map[string]string)
		}
		if ev.Status != "" {
			sv.turnStatus[ev.TurnID] = ev.Status
		} else {
			sv.turnStatus[ev.TurnID] = "completed"
		}
	}
	a.recordAgentTurnCompletedDiag(sv, ev)
	if a.agent.replayingEvents == 0 {
		a.refreshGitStateAfterTurn(ev.SessionID)
	}

}

func (sv *agentSessionView) isTurnSettled(turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.disclosures.turnCompletedAtMs != nil && sv.disclosures.turnCompletedAtMs[turnID] > 0 {
		return true
	}
	if sv.turnStatus != nil {
		switch sv.turnStatus[turnID] {
		case "completed", "interrupted", "failed":
			return true
		}
	}
	return false
}

func (a *app) applyAgentErrorEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	if ev.Error != "" {
		attempt, maxAttempts, _, isReconnect := agentchat.ParseReconnectProgress(ev.Error)
		if ev.RetryAttempt > 0 {
			attempt = ev.RetryAttempt
		}
		if ev.RetryMaxAttempts > 0 {
			maxAttempts = ev.RetryMaxAttempts
		}
		if ev.WillRetry || (isReconnect && (sv.status == "running" || sv.activeTurnID != "")) {
			sv.hydration.retryNotice = ev.Error
			sv.hydration.retryAttempt = attempt
			sv.hydration.retryMax = maxAttempts
			sv.hydration.retryDelayMs = ev.RetryDelayMs
			a.shell().RecordDiag("session", "reconnecting", map[string]any{
				"session_id": ev.SessionID,
				"turn_id":    ev.TurnID,
				"attempt":    attempt,
				"max":        maxAttempts,
				"delay_ms":   ev.RetryDelayMs,
				"will_retry": ev.WillRetry,
				"detail":     ev.Error,
			})
		} else {
			clearAgentSessionRetry(sv)
			if sv.activeTurnID == "" {
				sv.compacting = false
			}
			sv.setTurnError(ev.Error, ev.ResetAt, ev.VerificationURL)
			a.shell().RecordDiag("session", "error", map[string]any{
				"session_id": ev.SessionID,
				"turn_id":    ev.TurnID,
				"error":      ev.Error,
				"reset_at":   ev.ResetAt,
			})
		}
	}
}
