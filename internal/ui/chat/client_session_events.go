package chat

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"slices"
	"strings"
	"time"
)

func (a *Controller) sessionUsesModelStepBackgroundPromotion(sessionID string) bool {
	sess, ok := a.AgentFindSession(sessionID)
	if !ok {
		return true
	}
	return agentchat.SessionUsesModelStepBackgroundPromotion(sess)
}

func (a *Controller) ApplyAgentSessionEvent(ev agentproto.SessionEvent) {
	if ev.SessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(ev.SessionID)
	if ev.Seq > 0 {
		if ev.Seq <= sv.LastSeq {
			return
		}
		if a.handleAgentSessionSeqGap(sv, ev) {
			return
		}
		sv.LastSeq = ev.Seq
		sv.Hydration.DiskCacheOnly = false
	}
	sv.CacheDirty = true
	evStepKind := ev.Status
	if (evStepKind == "" || evStepKind == "completed" || evStepKind == "running") && ev.Item != nil && ev.Item.Kind != "" {
		evStepKind = ev.Item.Kind
	}
	if ev.Item != nil && agentproto.IsRestrictedAnswer(*ev.Item) {
		// Moderation replaces the content, but the answer still ends a model step.
		evStepKind = "assistant"
	}
	promoteOnModelStep := a.sessionUsesModelStepBackgroundPromotion(ev.SessionID)
	if agentchat.IsModelStepKind(evStepKind) && (ev.Type == "item_started" || ev.Type == "item_completed") {
		a.recordAgentRunningToolsDiag(sv, ev)
		if promoteOnModelStep {
			agentchat.MarkBackgroundRunningTools(sv.core(), ev.TurnID)
		}
	} else if promoteOnModelStep && (ev.Type == "turn_plan_updated" || ev.Type == "agent_delta" || ev.Type == "reasoning_text_delta" || ev.Type == "reasoning_summary_delta") {
		agentchat.MarkBackgroundRunningTools(sv.core(), ev.TurnID)
	}
	if a.applyAgentImmediateControlEvent(sv, ev) {
		return
	}
	if ev.Type != "error" && ev.Type != "thread_name_updated" {
		agentchat.ClearSessionRetry(sv.core())
	}
	itemKind := a.normalizeAgentEventUserItem(sv, &ev)

	switch ev.Type {
	case "turn_started":
		sv.Startup = agentchat.SessionStartupState{}
		a.applyAgentTurnStartedEvent(sv, ev)
	case "item_started":
		sv.Startup = agentchat.SessionStartupState{}
		a.applyAgentItemStartedEvent(sv, ev, itemKind)
	case "item_completed":
		a.applyAgentItemCompletedEvent(sv, ev, itemKind)
	case "turn_completed":
		sv.Startup = agentchat.SessionStartupState{}
		a.applyAgentTurnCompletedEvent(sv, ev)
	case "thread_name_updated":
		// Replayed history and older remote daemons can still carry a title
		// with prompt wire text.
		if title := strings.TrimSpace(citation.PromptDisplayText(ev.Title)); title != "" {
			a.mutateAgentIndexSession(ev.SessionID, func(s *agentproto.Session) bool {
				if s.Title == title {
					return false
				}
				s.Title = title
				return true
			})
		}
	case "error":
		a.applyAgentErrorEvent(sv, ev)
	default:
		a.applyAgentStreamDeltaEvent(sv, ev)
	}
	a.Host.WireInspector().MaybeScheduleRefresh(ev.SessionID, ev.Type)
}

// applyAgentReplayedEvents applies historical session events (from
// agent_session_events_batch or inline attach replay) without mutating the
// authoritative sidebar index or firing live turn notifications.
func (a *Controller) ApplyAgentReplayedEvents(events []agentproto.SessionEvent) (replayedAny, needRedraw bool) {
	if len(events) == 0 {
		return false, false
	}
	a.State.ReplayingEvents++
	defer func() {
		a.State.ReplayingEvents--
	}()
	for _, sev := range events {
		a.ApplyAgentSessionEvent(sev)
		replayedAny = true
		if a.AgentSessionEventRequiresRedraw(sev) {
			needRedraw = true
		}
	}
	return replayedAny, needRedraw
}

func (a *Controller) applyAgentImmediateControlEvent(sv *SessionView, ev agentproto.SessionEvent) bool {
	switch ev.Type {
	case "queue_updated", "queued_turn_dispatched", "queued_turn_failed", "system_events_updated":
		a.applyAgentQueueSessionEvent(sv, ev)
		return true
	case "request_opened":
		a.applyAgentRequestOpened(sv, ev)
		a.Host.MobileRuntime().SyncLiveActivity()
		return true
	case "request_resolved":
		a.applyAgentRequestResolved(sv, ev)
		a.Host.MobileRuntime().SyncLiveActivity()
		return true
	case "token_usage_updated":
		a.applyAgentTokenUsageUpdated(sv, ev)
		return true
	case "compacted":
		a.applyAgentCompacted(sv, ev)
		return true
	case "turn_diff_updated":
		sv.TurnDiff = ev.Text
		a.Host.SyncTurnDiffPreviewPanes(ev.SessionID, ev.Text)
		return true
	case "thread_reverted":
		sv.TurnDiff = ""
		a.Host.SyncTurnDiffPreviewPanes(ev.SessionID, "")
		sv.PromptSuggestion = nil
		if sv.RewindInFlight > 0 {
			return true
		}
		a.AgentRehydrateSessionWithReset(ev.SessionID, true)
		return true
	case "session_history_refreshed":
		sv.PromptSuggestion = nil
		if !sv.Hydration.Hydrated && !a.Host.Companion().IsSessionBoundInWorkspace(ev.SessionID) {
			return true
		}
		a.AgentRehydrateSessionWithReset(ev.SessionID, true)
		return true
	case "stream_resync_required":
		now := time.Now()
		if a.lastResyncAt == nil {
			a.lastResyncAt = make(map[string]time.Time)
		}
		if prev := a.lastResyncAt[ev.SessionID]; !prev.IsZero() && now.Sub(prev) < 500*time.Millisecond {
			return true
		}
		a.lastResyncAt[ev.SessionID] = now
		a.AgentRehydrateSessionWithReset(ev.SessionID, false)
		return true
	case "thread_goal_updated":
		sv.Goal = agentchat.CloneThreadGoal(ev.Goal)
		return true
	case "thread_goal_cleared":
		sv.Goal = nil
		return true
	case "scheduler_event":
		a.ApplyAgentSchedulerEvent(sv, ev)
		// No end of a turn saves what comes between two turns.
		a.gwMgr.ScheduleClientCacheSaveSession(ev.SessionID)
		return true
	case agentproto.SessionEventSessionProposal:
		applySessionProposalEvent(sv, ev)
		return true
	case agentproto.SessionEventExtensionOverlay:
		a.Host.Translation().ApplyExtensionOverlayEvent(NewSessionOverlayTarget(sv, ev.SessionID), ev)
		return true
	case "swarm_board_delta":
		if ev.SwarmDelta != nil {
			a.ApplyAgentSwarmBoardDelta(ev.SessionID, *ev.SwarmDelta)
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
		kept := make([]string, 0, len(sv.Warnings))
		for _, existing := range sv.Warnings {
			if agentproto.SessionWarningKey(existing) != key {
				kept = append(kept, existing)
			}
		}
		sv.Warnings = kept
		return true
	case "mcp_auth_required":
		a.RecordClaudeMCPAuthRequired(ev.SessionID, ev.Text)
		return true
	case "warning", "guardian_warning":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			key := agentproto.SessionWarningKey(msg)
			dup := false
			for _, existing := range sv.Warnings {
				if agentproto.SessionWarningKey(existing) == key {
					dup = true
					break
				}
			}
			if !dup {
				sv.Warnings = append(sv.Warnings, msg)
			}
		}
		return true
	case "model_rerouted":
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			sv.ModelReroute = msg
		}
		return true
	case "startup_phase":
		sv.Startup.Phase = strings.TrimSpace(ev.Phase)
		sv.Startup.Detail = strings.TrimSpace(ev.Text)
		return true
	case "prompt_suggestion":
		if a.gwMgr.PromptSuggestionsEnabledForSession(ev.SessionID) {
			txt := strings.TrimSpace(ev.Text)
			tid := strings.TrimSpace(ev.TurnID)
			sess, hasSess := a.AgentFindSession(ev.SessionID)
			if txt != "" && tid != "" && sv.ActiveTurnID == "" && sv.Status != "running" && !(hasSess && sess.HasActiveWork()) && !sv.Interrupted && sv.Status != "error" && (sv.LatestTurnID == "" || sv.LatestTurnID == tid) {
				sv.PromptSuggestion = &agentproto.PromptSuggestion{TurnID: tid, Text: txt}
				if sv.LatestTurnID == "" {
					sv.LatestTurnID = tid
				}
			}
		}
		return true
	case "guardian_review":
		return true
	case "thread_name_updated":
		return false
	default:
		sv.ContentSeq++
		return false
	}

}

func (a *Controller) normalizeAgentEventUserItem(sv *SessionView, ev *agentproto.SessionEvent) string {
	if ev.Type != "item_started" && ev.Type != "item_completed" {
		return ""
	}
	itemKind := agentResolveEventItemKind(sv, *ev)
	if itemKind != "user" {
		return itemKind
	}
	sess, _ := a.AgentFindSession(ev.SessionID)
	text := ev.Text
	if text == "" && ev.Item != nil {
		text = ev.Item.Text
	}
	ev.Text = AgentUserMessageText(text, sess)
	if ev.Item != nil && ev.Item.Text != "" {
		itemText := ev.Text
		if ev.Item.Text != text {
			itemText = AgentUserMessageText(ev.Item.Text, sess)
		}
		if itemText != ev.Item.Text {
			item := *ev.Item
			item.Text = itemText
			ev.Item = &item
		}
	}
	return itemKind
}

func (a *Controller) findOrCreateAgentRenderItem(sv *SessionView, itemID, turnID, kind string) *AgentRenderItem {
	if itemID != "" {
		if existing := sv.LookupRenderItem(turnID, itemID); existing != nil {
			if turnID != "" && existing.TurnID == "" {
				existing.TurnID = turnID
				sv.IndexRenderItem(existing)
			}
			agentchat.ApplyPendingItemApproval(sv.core(), existing)
			return existing
		}
	}
	if kind == "compaction" && len(sv.Items) > 0 {
		if last := sv.Items[len(sv.Items)-1]; last != nil && last.Kind == "compaction" && (last.TurnID == turnID || last.TurnID == "" || turnID == "") {
			if itemID != "" && last.ID != itemID {
				sv.UnindexRenderItemID(last.TurnID, last.ID)
				last.ID = itemID
			}
			if turnID != "" && last.TurnID == "" {
				last.TurnID = turnID
			}
			sv.IndexRenderItem(last)
			return last
		}
	}
	nowMs := time.Now().UnixMilli()
	ri := &AgentRenderItem{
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
		a.State.LocalOptimistic++
		ri.ID = fmt.Sprintf("evt-item-%d", a.State.LocalOptimistic)
	}
	agentchat.ApplyPendingItemApproval(sv.core(), ri)
	sv.Items = append(sv.Items, ri)
	sv.IndexRenderItem(ri)
	return ri
}

func (a *Controller) applyAgentTurnStartedEvent(sv *SessionView, ev agentproto.SessionEvent) {
	sv.ActiveTurnID = ev.TurnID
	if ev.TurnID != "" {
		sv.LatestTurnID = ev.TurnID
		if sv.Disclosures.TurnStartedAtMs == nil {
			sv.Disclosures.TurnStartedAtMs = make(map[string]int64)
		}
		if sv.Disclosures.TurnStartedAtMs[ev.TurnID] <= 0 {
			sv.Disclosures.TurnStartedAtMs[ev.TurnID] = time.Now().UnixMilli()
		}
	}
	sv.PromptSuggestion = nil
	sv.ClearTurnError()
	sv.Interrupted = false
	shouldNotifyWorking := a.State.ReplayingEvents == 0 && !sv.WorkingNotified
	sv.Status = "running"
	if a.State.ReplayingEvents == 0 {
		a.SetAgentSessionStatus(ev.SessionID, "running", "")
	}
	if shouldNotifyWorking && a.Host.NotifyAgentTurnStarted(ev.SessionID, a.Host.Msg().NotifStatusWorking()) {
		sv.WorkingNotified = true
	}
	for _, it := range sv.Items {
		if it.Optimistic && it.TurnID == "" && it.Phase != "steer" {
			it.TurnID = ev.TurnID
			sv.IndexRenderItem(it)
			break
		}
	}
	// A new turn proves any earlier turn is over. Items from that turn
	// that never received item_completed (server restart mid-turn) must
	// not keep spinning behind the new turn.
	for _, it := range sv.Items {
		if it == nil || it.Completed || it.TurnID == "" || ev.TurnID == "" || it.TurnID == ev.TurnID {
			continue
		}
		// A background command or active subagent outlives its origin turn;
		// starting a wakeup continuation or follow-up turn must not mark it interrupted.
		if agentchat.ItemBackgroundRunning(it) {
			continue
		}
		it.Completed = true
		if it.Status == "" || it.Status == "running" {
			it.Status = "interrupted"
		}
		sv.UpdatePendingBackgroundCommand(it)
		if sv.streamedReply.item == it {
			sv.streamedReply.release()
		}
	}

}

func (a *Controller) applyAgentItemStartedEvent(sv *SessionView, ev agentproto.SessionEvent, itemKind string) {
	if ev.Item != nil && agentproto.IsProviderRetryNotice(*ev.Item) {
		return
	}
	kind := itemKind
	if kind == "user" {
		if !a.ApplyAgentUserEventItem(sv, ev) {
			ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "user")
			if ev.Phase != "" {
				ri.Phase = ev.Phase
			}
			if ev.Text != "" {
				ri.Text = ev.Text
			}
			copyTurnItemMeta(ri, ev.Item)
			if ri.SentAtMs <= 0 {
				if sess, ok := a.AgentFindSession(ev.SessionID); ok && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 && (ev.TurnID == "" || sv.ActiveTurnID == "" || ev.TurnID == sv.ActiveTurnID) {
					ri.SentAtMs = *sess.TurnStartedAt
				} else {
					ri.SentAtMs = time.Now().UnixMilli()
				}
			}
			ri.Status = "completed"
			ri.Completed = true
			sv.UpdatePendingBackgroundCommand(ri)
		}
		return
	}
	ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, kind)
	ri.Kind = kind
	if ev.Phase != "" {
		ri.Phase = ev.Phase
	}
	if agentchat.ShouldPreferIncomingText(ri.Text, ev.Text) {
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
		pruneOptimisticSystemEventUserItem(sv, ri)
	} else {
		ri.Status = "running"
		ri.Completed = false
	}
	sv.UpdatePendingBackgroundCommand(ri)
	if ri.Kind == "compaction" {
		sv.Compacting = false
		noteAgentClientCompactionStarted(sv, ri)
	}
	if wasCompleted && ri.Kind != "subagent" && ri.Kind != agentproto.TurnItemKindNotification {
		// Item events arriving out of order would leave a row spinning with
		// no further completion coming, so record the inversion itself.
		a.recordAgentItemRestartedDiag(sv, ev, ri)
	}

}

func (a *Controller) applyAgentStreamDeltaEvent(sv *SessionView, ev agentproto.SessionEvent) {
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
		nextStatus := kit.FirstNonEmptyString(ev.Status, ri.Status)
		if ev.Item != nil && ev.Item.Status != "" {
			nextStatus = ev.Item.Status
		}
		if nextStatus != "" {
			ri.Status = nextStatus
		}
		ri.Completed = agentproto.IsSubagentSettledStatus(ri.Status)
		sv.UpdatePendingBackgroundCommand(ri)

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
		if agentchat.IsRestrictedAnswerItem(ri) {
			// Safety moderation replaced this answer; a late delta must not revive its text.
			return
		}
		if ev.Status == "commentary" && ri.Kind != kind {
			ri.Kind = kind
			sv.UpdatePendingBackgroundCommand(ri)
		}
		if ev.Phase != "" {
			ri.Phase = ev.Phase
		}
		sv.streamedReply.append(ri, ev.Delta)

	case "command_output_delta":
		if ev.ItemID == "" {
			return
		}
		ri := sv.LookupRenderItem(ev.TurnID, ev.ItemID)
		if ri == nil {
			return
		}
		if ev.TurnID != "" && ri.TurnID == "" {
			ri.TurnID = ev.TurnID
			sv.IndexRenderItem(ri)
		}
		ri.Output = appendCommandOutputDelta(ri.Output, ev.Delta)

	case "file_change_delta":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "file_change")
		ri.Output = appendBoundedOutput(ri.Output, ev.Delta)

	case "file_change_updated":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "file_change")
		copyTurnItemMeta(ri, ev.Item)
		a.Host.SyncFilePreviewAfterFileChange(ev.SessionID, ri.Changes, false)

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
		if planStatus == "running" || planStatus == "inProgress" || planStatus == "pending" {
			ri.Completed = false
			ri.Status = "running"
		} else {
			ri.Completed = true
			if planStatus != "" {
				ri.Status = planStatus
			} else {
				ri.Status = "completed"
			}
		}
		sv.UpdatePendingBackgroundCommand(ri)

	case "mcp_progress":
		ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, "mcp_tool")
		if ev.Text != "" {
			ri.Text = ev.Text
		}

	}
}

func (a *Controller) applyAgentItemCompletedEvent(sv *SessionView, ev agentproto.SessionEvent, itemKind string) {
	if ev.Item != nil && agentproto.IsProviderRetryNotice(*ev.Item) {
		return
	}
	kind := itemKind
	if kind == "user" {
		applied := a.ApplyAgentUserEventItem(sv, ev)
		if ev.Phase == "steer" {
			a.recordAgentSteerDiag(sv, ev)
		}
		if applied {
			return
		}
	}
	if ev.Item != nil && agentproto.IsRestrictedAnswer(*ev.Item) {
		a.applyAgentRestrictedAnswerCompleted(sv, ev, kind)
		return
	}
	ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, kind)
	if sv.streamedReply.item == ri {
		sv.streamedReply.release()
	}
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
	if agentchat.ShouldPreferIncomingText(ri.ThoughtSummary, ev.ThoughtSummary) {
		ri.ThoughtSummary = ev.ThoughtSummary
	}
	if agentchat.ShouldPreferIncomingText(ri.ThoughtText, ev.ThoughtText) {
		ri.ThoughtText = ev.ThoughtText
	}
	if agentchat.ShouldPreferIncomingText(ri.Text, ev.Text) {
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
	if ri.Kind == agentproto.TurnItemKindNotification {
		pruneOptimisticSystemEventUserItem(sv, ri)
	}
	sv.UpdatePendingBackgroundCommand(ri)
	if ri.Kind == "compaction" {
		sv.Compacting = false
		noteAgentClientCompactionCompleted(sv, ri)
	}
	if ri.Kind == "file_change" {
		a.Host.SyncFilePreviewAfterFileChange(ev.SessionID, ri.Changes, true)
		if a.isSessionDisplayedInAnyPane(ev.SessionID) {
			ownerSID, _ := kit.SplitServerEntityID(ev.SessionID)
			a.Host.ToolCards().InvalidateThumbFreshnessForPaths(ownerSID, ri.Changes)
		}
	}
	if a.State.ReplayingEvents == 0 && (sv.ActiveTurnID == "" || sv.Status != "running") && (ri.Kind == "file_change" || ri.Kind == "command") {
		now := time.Now()
		if a.lastLateGitRefreshAt == nil {
			a.lastLateGitRefreshAt = make(map[string]time.Time)
		}
		if prev := a.lastLateGitRefreshAt[ev.SessionID]; prev.IsZero() || now.Sub(prev) >= 500*time.Millisecond {
			a.lastLateGitRefreshAt[ev.SessionID] = now
			a.refreshGitStateAfterTurn(ev.SessionID)
		}
	}
	if ri.Kind == "assistant" {
		a.recordAgentAnswerItemDiag(sv, ev, ri)
	}
	if ri.Kind == "thought" {
		a.recordAgentThoughtCompletedDiag(sv, ev, ri, thoughtWasRunning)
	} else if a.isSessionDisplayedInAnyPane(ev.SessionID) {
		ownerSID, _ := kit.SplitServerEntityID(ev.SessionID)
		a.Host.ToolCards().InvalidateThumbFreshnessForServer(ownerSID)
	}
	a.settleOvertakenAgentThoughts(sv, ev)

}

// applyAgentRestrictedAnswerCompleted replaces an answer that provider safety moderation
// restricted with its notification. It is the only completed handler that runs for such an
// item: the generic merge would copy the raw answer text back out of the event.
func (a *Controller) applyAgentRestrictedAnswerCompleted(sv *SessionView, ev agentproto.SessionEvent, itemKind string) {
	ri := a.findOrCreateAgentRenderItem(sv, ev.ItemID, ev.TurnID, itemKind)
	if sv.streamedReply.item == ri {
		sv.streamedReply.release()
	}
	agentchat.RestrictAnswerItem(ri, *ev.Item)
	sv.UpdatePendingBackgroundCommand(ri)
	a.settleOvertakenAgentThoughts(sv, ev)
}

func (a *Controller) applyAgentTurnCompletedEvent(sv *SessionView, ev agentproto.SessionEvent) {
	if it := sv.streamedReply.item; it != nil && (ev.TurnID == "" || it.TurnID == "" || it.TurnID == ev.TurnID) {
		sv.streamedReply.release()
	}
	if a.isSessionDisplayedInAnyPane(ev.SessionID) {
		ownerSID, _ := kit.SplitServerEntityID(ev.SessionID)
		a.Host.ToolCards().InvalidateThumbFreshnessForServer(ownerSID)
	}
	a.recordAgentTurnEndLeftoversDiag(sv, ev)
	if ev.Status == "completed" {
		if sess, ok := a.AgentFindSession(ev.SessionID); ok && sess.IsSideChat() {
			sv.SideChatCompletedTurnID = ev.TurnID
		}
	}
	sv.Compacting = false
	if ev.TurnID != "" && ev.DurationMs > 0 {
		if sv.Disclosures.TurnDurationMs == nil {
			sv.Disclosures.TurnDurationMs = make(map[string]int64)
		}
		sv.Disclosures.TurnDurationMs[ev.TurnID] = ev.DurationMs
	}
	if ev.TurnID != "" {
		if sv.Disclosures.TurnCompletedAtMs == nil {
			sv.Disclosures.TurnCompletedAtMs = make(map[string]int64)
		}
		completedAtMs := ev.CompletedAtMs
		if completedAtMs <= 0 {
			completedAtMs = time.Now().UnixMilli()
		}
		sv.Disclosures.TurnCompletedAtMs[ev.TurnID] = completedAtMs
		sv.LatestTurnID = ev.TurnID
	}
	if ev.TurnID == "" || sv.ActiveTurnID == ev.TurnID {
		sv.ActiveTurnID = ""
	}
	sv.Interrupted = false
	nextSessStatus := "idle"
	switch ev.Status {
	case "interrupted":
		sv.Interrupted = !ev.WillContinue
		nextSessStatus = "interrupted"
	case "failed":
		nextSessStatus = "error"
	}
	if ev.Status != "completed" {
		sv.PromptSuggestion = nil
	}
	lastErr := ev.Error
	if isStaleSettledReconnectError(ev.Status, lastErr) {
		lastErr = ""
	}
	if lastErr != "" {
		sv.SetTurnError(lastErr, ev.ResetAt, ev.VerificationURL)
		a.Host.RecordDiag("session", "turn_error", map[string]any{
			"session_id": ev.SessionID,
			"turn_id":    ev.TurnID,
			"status":     ev.Status,
			"error":      lastErr,
			"reset_at":   ev.ResetAt,
		})
	} else if ev.Status != "failed" {
		sv.ClearTurnError()
	} else {
		lastErr = sv.TurnError
	}
	if a.State.ReplayingEvents == 0 && (ev.BackgroundTaskCount > 0 || ev.BackgroundWakeupPending || !ev.WillContinue) {
		a.setAgentSessionBackgroundState(ev.SessionID, ev.BackgroundTaskCount, ev.BackgroundWakeupPending)
	}
	a.gwMgr.ScheduleClientCacheSaveSession(ev.SessionID)
	if ev.WillContinue || (nextSessStatus == "idle" && (ev.BackgroundTaskCount > 0 || ev.BackgroundWakeupPending)) {
		sv.Status = "running"
		if a.State.ReplayingEvents == 0 {
			a.SetAgentSessionStatus(ev.SessionID, "running", "")
		}
	} else {
		sv.Status = nextSessStatus
		if a.State.ReplayingEvents == 0 {
			a.SetAgentSessionStatus(ev.SessionID, nextSessStatus, lastErr)
		}
	}
	a.reconcileAgentTurnCompletedItems(sv, ev)
	pruneTurnCompletedDiscardedItems(sv, ev)
	var lastTurnAssistant *AgentRenderItem
	for _, it := range sv.Items {
		if ev.TurnID == "" || it.TurnID == "" || it.TurnID == ev.TurnID {
			// A background command outlives a normally completed turn; keep
			// it running until the engine reports the process exit. An
			// interrupted or failed turn settles its leftovers instead.
			if ev.Status == "completed" && agentchat.ItemBackgroundRunning(it) {
				continue
			}
			if !it.Completed {
				it.Completed = true
				if it.Status == "" || it.Status == "running" {
					if ev.Status == "interrupted" {
						it.Status = "interrupted"
					} else if ev.Status == "failed" && (it.Kind == "compaction" || it.Kind == "plan" || it.Kind == "assistant" || it.Kind == "thought") {
						it.Status = "failed"
					} else {
						it.Status = "completed"
					}
				}
				sv.UpdatePendingBackgroundCommand(it)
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
		if sv.TurnStatus == nil {
			sv.TurnStatus = make(map[string]string)
		}
		if ev.Status != "" {
			sv.TurnStatus[ev.TurnID] = ev.Status
		} else {
			sv.TurnStatus[ev.TurnID] = "completed"
		}
	}
	a.recordAgentTurnCompletedDiag(sv, ev)
	if a.State.ReplayingEvents == 0 {
		a.refreshGitStateAfterTurn(ev.SessionID)
	}
	a.pruneHistoryAfterSessionWork(ev.SessionID)
}

func pruneTurnCompletedDiscardedItems(sv *SessionView, ev agentproto.SessionEvent) {
	if sv == nil || len(sv.Items) == 0 {
		return
	}
	if !ev.PromptDropped && len(ev.DiscardSteerIDs) == 0 && len(ev.DiscardItemIDs) == 0 {
		return
	}
	discard := make(map[string]bool, len(ev.DiscardSteerIDs)+len(ev.DiscardItemIDs))
	for _, id := range ev.DiscardSteerIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			discard[clean] = true
		}
	}
	for _, id := range ev.DiscardItemIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			discard[clean] = true
		}
	}
	kept := make([]*AgentRenderItem, 0, len(sv.Items))
	removedAny := false
	for _, it := range sv.Items {
		if it == nil {
			continue
		}
		dropDiscarded := it.ID != "" && discard[it.ID]
		dropPrompt := ev.PromptDropped && ev.TurnID != "" && it.TurnID == ev.TurnID && it.Kind == "user" && it.Phase != "steer"
		if dropDiscarded || dropPrompt {
			sv.UnindexRenderItemID(it.TurnID, it.ID)
			removedAny = true
			continue
		}
		kept = append(kept, it)
	}
	if removedAny {
		sv.Items = kept
		sv.ContentSeq++
	}
}

func pruneOptimisticSystemEventUserItem(sv *SessionView, notif *AgentRenderItem) {
	if sv == nil || notif == nil || notif.Kind != agentproto.TurnItemKindNotification || len(sv.Items) == 0 {
		return
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || !it.Optimistic || it.Kind != "user" {
			continue
		}
		parsed, ok := agentproto.ParseSystemEventPrompt(it.Text)
		if !ok {
			continue
		}
		parsedTitle := kit.FirstNonEmptyString(strings.TrimSpace(parsed.Title), strings.TrimSpace(parsed.Detail))
		if parsed.Kind != notif.Source &&
			(strings.TrimSpace(parsed.SourceSessionID) == "" || strings.TrimSpace(parsed.SourceSessionID) != strings.TrimSpace(notif.Query)) &&
			(parsedTitle == "" || parsedTitle != strings.TrimSpace(notif.Text)) {
			continue
		}
		sv.UnindexRenderItemID(it.TurnID, it.ID)
		sv.Items = slices.Delete(sv.Items, i, i+1)
	}
}

func (sv *SessionView) isTurnSettled(turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.Disclosures.TurnCompletedAtMs != nil && sv.Disclosures.TurnCompletedAtMs[turnID] > 0 {
		return true
	}
	if sv.TurnStatus != nil {
		switch sv.TurnStatus[turnID] {
		case "completed", "interrupted", "failed":
			return true
		}
	}
	return false
}

func (a *Controller) applyAgentErrorEvent(sv *SessionView, ev agentproto.SessionEvent) {
	if ev.Error != "" {
		attempt, maxAttempts, _, isReconnect := agentchat.ParseReconnectProgress(ev.Error)
		if ev.RetryAttempt > 0 {
			attempt = ev.RetryAttempt
		}
		if ev.RetryMaxAttempts > 0 {
			maxAttempts = ev.RetryMaxAttempts
		}
		if ev.WillRetry || (isReconnect && (sv.Status == "running" || sv.ActiveTurnID != "")) {
			sv.Hydration.RetryNotice = ev.Error
			sv.Hydration.RetryAttempt = attempt
			sv.Hydration.RetryMax = maxAttempts
			sv.Hydration.RetryDelayMs = ev.RetryDelayMs
			a.Host.RecordDiag("session", "reconnecting", map[string]any{
				"session_id": ev.SessionID,
				"turn_id":    ev.TurnID,
				"attempt":    attempt,
				"max":        maxAttempts,
				"delay_ms":   ev.RetryDelayMs,
				"will_retry": ev.WillRetry,
				"detail":     ev.Error,
			})
		} else {
			agentchat.ClearSessionRetry(sv.core())
			if sv.ActiveTurnID == "" {
				sv.Compacting = false
			}
			sv.SetTurnError(ev.Error, ev.ResetAt, ev.VerificationURL)
			a.Host.RecordDiag("session", "error", map[string]any{
				"session_id": ev.SessionID,
				"turn_id":    ev.TurnID,
				"error":      ev.Error,
				"reset_at":   ev.ResetAt,
			})
		}
	}
}

func appendCommandOutputDelta(cur, delta string) string {
	if agentproto.NeedsTerminalScreenState(cur) || agentproto.NeedsTerminalScreenState(delta) {
		var st agentproto.TerminalOutputScreenState
		st.Write(cur)
		st.Write(delta)
		return appendBoundedOutput("", st.String())
	}
	return appendBoundedOutput(cur, delta)
}
