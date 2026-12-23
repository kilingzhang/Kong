//go:build !ios && !android

package codex

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func (d *Driver) attachNotificationListeners(client *protocol.Client, acceptLegacy bool) []func() {
	out := make([]func(), 0, 28)
	out = append(out, d.attachThreadLifecycleListeners(client)...)
	out = append(out, d.attachReviewListeners(client)...)
	out = append(out, d.attachHookAndNoticeListeners(client)...)
	if acceptLegacy {
		out = append(out, d.attachLegacyListeners(client)...)
	}
	return out
}

func (d *Driver) attachThreadLifecycleListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddThreadRevertedListener(func(n protocol.ThreadRevertedNotification) {
			d.clearTurnDiff(n.ThreadID)
			if d.svc != nil {
				d.svc.HandleUpstreamThreadReverted(n.ThreadID)
				return
			}
			if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
				openSess.emitSessionEvent(agentproto.SessionEvent{
					Type:     "thread_reverted",
					ThreadID: n.ThreadID,
				})
			}
		}),
		client.AddThreadDeletedListener(func(n protocol.ThreadDeletedNotification) {
			d.unmarkThreadLoaded(n.ThreadID)
			d.clearTurnDiff(n.ThreadID)
			if d.svc != nil {
				d.svc.HandleUpstreamThreadDeleted(n.ThreadID)
			}
		}),
		client.AddThreadArchivedListener(func(n protocol.ThreadArchivedNotification) {
			if d.svc != nil {
				d.svc.HandleUpstreamThreadArchived(n.ThreadID)
			}
		}),
		client.AddThreadUnarchivedListener(func(n protocol.ThreadUnarchivedNotification) {
			if d.svc != nil {
				d.svc.HandleUpstreamThreadUnarchived(n.ThreadID)
			}
		}),
		client.AddThreadClosedListener(func(n protocol.ThreadClosedNotification) {
			d.unmarkThreadLoaded(n.ThreadID)
			d.clearTurnDiff(n.ThreadID)
			d.signalThreadClosed(n.ThreadID)
		}),
		client.AddThreadStatusChangedListener(func(n protocol.ThreadStatusChangedNotification) {
			if d.svc != nil {
				d.svc.HandleUpstreamThreadStatusChanged(n.ThreadID, threadStatusToSessionStatus(n.Status.Value))
			}
		}),
		client.AddThreadGoalUpdatedListener(func(n protocol.ThreadGoalUpdatedNotification) {
			if d.svc == nil || d.svc.HasRegisteredSlashHandlers() {
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			g := n.Goal
			d.svc.ApplyGoalUpdate(sess.ID, n.ThreadID, convertProtocolGoal(&g), true)
		}),
		client.AddThreadGoalClearedListener(func(n protocol.ThreadGoalClearedNotification) {
			if d.svc == nil || d.svc.HasRegisteredSlashHandlers() {
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			d.svc.ApplyGoalUpdate(sess.ID, n.ThreadID, nil, true)
		}),
		client.AddThreadReadStateChangedListener(func(n protocol.ThreadReadStateChangedNotification) {
			if d.svc != nil {
				d.svc.HandleUpstreamThreadReadStateChanged(n.ThreadID, threadUnreadPositionKey(n.ReadState.FirstUnread))
			}
		}),
		client.AddThreadNameUpdatedListener(func(n protocol.ThreadNameUpdatedNotification) {
			if n.ThreadName == nil || strings.TrimSpace(*n.ThreadName) == "" {
				return
			}
			newTitle := agentsvc.UpstreamSessionTitle(*n.ThreadName)
			if d.svc != nil {
				d.svc.HandleUpstreamThreadNameUpdated(n.ThreadID, newTitle)
				return
			}
			if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
				openSess.emitSessionEvent(agentproto.SessionEvent{
					Type:     "thread_name_updated",
					ThreadID: n.ThreadID,
					Title:    newTitle,
				})
			}
		}),
	}
}

func (d *Driver) attachReviewListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddWarningListener(func(n protocol.WarningNotification) {
			if n.ThreadID == nil || strings.TrimSpace(*n.ThreadID) == "" || d.svc == nil {
				return
			}
			if d.noteFullHistoryDeprecation(n.Message, *n.ThreadID) {
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(*n.ThreadID)
			if !ok || !d.svc.AppendSessionWarning(sess.ID, n.Message) {
				return
			}
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type: "warning", SessionID: sess.ID, ThreadID: *n.ThreadID, Text: n.Message,
			})
		}),
		client.AddGuardianWarningListener(func(n protocol.GuardianWarningNotification) {
			if d.svc == nil {
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
			if !ok || !d.svc.AppendSessionWarning(sess.ID, n.Message) {
				return
			}
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type: "guardian_warning", SessionID: sess.ID, ThreadID: n.ThreadID, Text: n.Message,
			})
		}),
		client.AddStrictReviewRequiredListener(func(n protocol.StrictReviewRequiredNotification) {
			if d.svc == nil {
				return
			}
			if sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID); ok {
				d.svc.EmitSessionEvent(agentproto.SessionEvent{
					Type: "strict_review_required", SessionID: sess.ID, ThreadID: n.ThreadID, TurnID: n.TurnID,
				})
			}
		}),
		client.AddItemGuardianApprovalReviewStartedListener(func(n protocol.ItemGuardianApprovalReviewStartedNotification) {
			if d.svc == nil {
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			rawAction, _ := json.Marshal(n.Action)
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "guardian_review",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    derefStr(n.TargetItemID),
				Status:    string(n.Review.Status),
				Text:      derefStr(n.Review.Rationale),
				RawEvent:  rawAction,
			})
		}),
		client.AddItemGuardianApprovalReviewCompletedListener(func(n protocol.ItemGuardianApprovalReviewCompletedNotification) {
			if d.svc == nil {
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			rationale := derefStr(n.Review.Rationale)
			if strings.EqualFold(string(n.Review.Status), "denied") && rationale != "" {
				d.turnTrack.recordDeniedRationale(n.ThreadID, derefStr(n.TargetItemID), rationale)
				if d.svc.AppendSessionWarning(sess.ID, rationale) {
					rawAction, _ := json.Marshal(n.Action)
					d.svc.EmitSessionEvent(agentproto.SessionEvent{
						Type:      "guardian_warning",
						SessionID: sess.ID,
						ThreadID:  n.ThreadID,
						TurnID:    n.TurnID,
						ItemID:    derefStr(n.TargetItemID),
						Status:    string(n.Review.Status),
						Text:      rationale,
						RawEvent:  rawAction,
					})
					return
				}
			}
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "guardian_review",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    derefStr(n.TargetItemID),
				Status:    string(n.Review.Status),
				Text:      rationale,
			})
		}),
		client.AddModelReroutedListener(func(n protocol.ModelReroutedNotification) {
			summary := fmt.Sprintf("%s → %s (%s)", n.FromModel, n.ToModel, string(n.Reason))
			if d.svc == nil {
				if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
					openSess.emitSessionEvent(agentproto.SessionEvent{
						Type: "model_rerouted", ThreadID: n.ThreadID, TurnID: n.TurnID, Text: summary,
					})
				}
				return
			}
			sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			if !d.svc.SetSessionModelReroute(sess.ID, summary) {
				return
			}
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type: "model_rerouted", SessionID: sess.ID, ThreadID: n.ThreadID, TurnID: n.TurnID, Text: summary,
			})
		}),
		client.AddThreadPredictionUpdatedListener(func(n protocol.ThreadPredictionUpdatedNotification) {
			if d.svc == nil || n.ThreadID == "" || n.SourceTurnID == "" || n.Result.Value == nil {
				return
			}
			res, ok := n.Result.Value.(*protocol.CompletedThreadPredictionResult)
			if !ok || res == nil || res.Text == nil {
				return
			}
			d.svc.ApplyServerPredictionText(n.ThreadID, n.SourceTurnID, *res.Text)
		}),
	}
}

func (d *Driver) attachHookAndNoticeListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddTerminalInteractionListener(func(n protocol.TerminalInteractionNotification) {
			stdinLine := n.Stdin
			if strings.TrimSpace(stdinLine) == "" {
				return
			}
			if !strings.HasSuffix(stdinLine, "\n") {
				stdinLine += "\n"
			}
			if d.svc == nil {
				if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
					openSess.emitSessionEvent(agentproto.SessionEvent{
						Type:     "command_output_delta",
						ThreadID: n.ThreadID,
						TurnID:   n.TurnID,
						ItemID:   n.ItemID,
						Delta:    "stdin> " + stdinLine,
					})
				}
				return
			}
			sess, _, ok := d.svc.ResolveSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			turnID := d.svc.ResolveTurnIDForThread(sess, n.ThreadID, n.TurnID)
			d.emitForResolvedSession(sess.ID, sess.ActiveNativeThreadID(), agentproto.SessionEvent{
				Type:     "command_output_delta",
				ThreadID: sess.ActiveNativeThreadID(),
				TurnID:   turnID,
				ItemID:   n.ItemID,
				Delta:    "stdin> " + stdinLine,
			})
		}),
		client.AddHookStartedListener(func(n protocol.HookStartedNotification) {
			d.emitHookRunEvent(n.ThreadID, n.TurnID, n.Run, false)
		}),
		client.AddHookCompletedListener(func(n protocol.HookCompletedNotification) {
			d.emitHookRunEvent(n.ThreadID, n.TurnID, n.Run, true)
		}),
		client.AddConfigWarningListener(func(n protocol.ConfigWarningNotification) {
			if d.svc == nil {
				return
			}
			if msg := formatWarningNotice(n.Summary, n.Details); msg != "" {
				d.svc.BroadcastGlobalWarning("warning", msg)
			}
		}),
		client.AddDeprecationNoticeListener(func(n protocol.DeprecationNoticeNotification) {
			if d.svc == nil {
				return
			}
			if msg := formatWarningNotice(n.Summary, n.Details); msg != "" && !d.noteFullHistoryDeprecation(msg, "") {
				d.svc.BroadcastGlobalWarning("warning", msg)
			}
		}),
		d.attachMcpStartupStatusListener(client),
	}
}

func (d *Driver) attachMcpStartupStatusListener(client *protocol.Client) func() {
	return client.AddMcpServerStatusUpdatedListener(func(n protocol.McpServerStatusUpdatedNotification) {
		if d.svc == nil || n.ThreadID == nil || strings.TrimSpace(*n.ThreadID) == "" {
			return
		}
		tid := strings.TrimSpace(*n.ThreadID)
		sess, _, ok := d.svc.FindSessionByThreadID(tid)
		if !ok {
			return
		}
		turnOpen := d.svc.ActiveTurnForSession(sess.ID) != ""
		startingNames, changed := d.turnTrack.updateStartingMcpServer(tid, n.Name, n.Status == protocol.McpServerStartupStateStarting && !turnOpen)
		if len(startingNames) > 0 || changed {
			phase := ""
			detail := ""
			if len(startingNames) > 0 {
				phase = "mcp"
				detail = strings.Join(startingNames, ", ")
			}
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "startup_phase",
				SessionID: sess.ID,
				ThreadID:  tid,
				Phase:     phase,
				Text:      detail,
			})
		}
		switch n.Status {
		case protocol.McpServerStartupStateReady:
			d.turnTrack.clearMcpFailureShown(tid, n.Name)
		case protocol.McpServerStartupStateFailed:
			msg := strings.TrimSpace(derefStr(n.Error))
			if msg == "" {
				msg = fmt.Sprintf("MCP server %s failed to start.", strings.TrimSpace(n.Name))
			}
			if d.turnTrack.markMcpFailureShown(tid, n.Name, msg) && d.svc.AppendSessionWarning(sess.ID, msg) {
				d.svc.EmitSessionEvent(agentproto.SessionEvent{
					Type:      "warning",
					SessionID: sess.ID,
					ThreadID:  tid,
					Text:      msg,
				})
			}
		}
	})
}

func (d *Driver) attachLegacyListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddFileChangeOutputDeltaListener(func(n protocol.FileChangeOutputDeltaNotification) {
			if d.svc == nil {
				if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
					openSess.emitSessionEvent(agentproto.SessionEvent{
						Type: "file_change_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
					})
				}
				return
			}
			if sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID); ok {
				d.emitForResolvedSession(sess.ID, n.ThreadID, agentproto.SessionEvent{
					Type: "file_change_delta", ThreadID: n.ThreadID, TurnID: n.TurnID, ItemID: n.ItemID, Delta: n.Delta,
				})
			}
		}),
		client.AddContextCompactedListener(func(n protocol.ContextCompactedNotification) {
			if d.svc == nil {
				if openSess, isSub := d.resolveSessionByThreadID(n.ThreadID); openSess != nil && !isSub {
					openSess.emitSessionEvent(agentproto.SessionEvent{
						Type: "compacted", ThreadID: n.ThreadID, TurnID: n.TurnID, Status: "completed",
					})
				}
				return
			}
			if sess, _, ok := d.svc.FindSessionByThreadID(n.ThreadID); ok {
				d.svc.EmitSessionEvent(agentproto.SessionEvent{
					Type: "compacted", SessionID: sess.ID, ThreadID: n.ThreadID, TurnID: n.TurnID, Status: "completed",
				})
			}
		}),
	}
}

// noteFullHistoryDeprecation records Codex's full-history deprecation notice in
// the diagnostics and reports whether msg was one. It is a message to Kong's
// developers about how Kong reads history, so the user never sees it.
func (d *Driver) noteFullHistoryDeprecation(msg, threadID string) bool {
	if !strings.Contains(msg, "Full-history hydration is deprecated") {
		return false
	}
	d.svc.DiagEvent("agent", "codex.full_history_deprecated", map[string]any{"thread_id": threadID, "message": msg})
	return true
}

func formatWarningNotice(summary string, details *string) string {
	msg := strings.TrimSpace(summary)
	if d := strings.TrimSpace(derefStr(details)); d != "" {
		if msg != "" {
			return msg + ": " + d
		}
		return d
	}
	return msg
}

func hookRunStatusToItemStatus(st protocol.HookRunStatus) string {
	switch strings.ToLower(strings.TrimSpace(string(st))) {
	case "failed", "error", "blocked":
		return "failed"
	case "stopped":
		return "interrupted"
	case "running":
		return "running"
	default:
		return "completed"
	}
}

func hookRunToTurnItem(run protocol.HookRunSummary, completed bool) (agentproto.TurnItem, bool) {
	itemID := "hook-" + strings.TrimSpace(run.ID)
	if itemID == "hook-" {
		return agentproto.TurnItem{}, false
	}
	source := ""
	if run.Source != nil {
		source = strings.TrimSpace(string(*run.Source))
	}
	status := "running"
	var out string
	var durMs int64
	if completed {
		status = hookRunStatusToItemStatus(run.Status)
		if run.DurationMs != nil && *run.DurationMs > 0 {
			durMs = *run.DurationMs
		}
		outLines := make([]string, 0, len(run.Entries))
		for _, entry := range run.Entries {
			if txt := strings.TrimSpace(entry.Text); txt != "" {
				outLines = append(outLines, txt)
			}
		}
		out = agentsvc.TruncateHeadTailUTF8Bytes(strings.Join(outLines, "\n"), maxItemOutputBytes)
	}
	return agentproto.TurnItem{
		ID:         itemID,
		Kind:       "hook",
		Source:     source,
		ToolName:   string(run.EventName),
		Query:      run.SourcePath,
		Text:       strings.TrimSpace(derefStr(run.StatusMessage)),
		Output:     out,
		DurationMs: durMs,
		Status:     status,
	}, true
}

func (d *Driver) emitHookRunEvent(threadID string, turnIDPtr *string, run protocol.HookRunSummary, completed bool) {
	if d.svc == nil {
		return
	}
	sess, _, ok := d.svc.ResolveSessionByThreadID(threadID)
	if !ok {
		return
	}
	turnID := d.svc.ResolveTurnIDForThread(sess, threadID, derefStr(turnIDPtr))
	ti, ok := hookRunToTurnItem(run, completed)
	if !ok {
		return
	}
	if ti.Source == string(protocol.HookSourceSessionFlags) && d.svc.BorrowedProjectOf(sess.ID, agentproto.EngineCodex) != nil {
		// Codex got the hook from Kong, which got it from the project.
		ti.Source, ti.Query = string(protocol.HookSourceProject), ""
	}
	evType := "item_started"
	if completed {
		evType = "item_completed"
	}
	tiCopy := ti
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:       evType,
		SessionID:  sess.ID,
		ThreadID:   sess.ActiveNativeThreadID(),
		TurnID:     turnID,
		ItemID:     ti.ID,
		Status:     ti.Kind,
		Text:       ti.Text,
		DurationMs: ti.DurationMs,
		Item:       &tiCopy,
	})
}

func threadUnreadPositionKey(pos protocol.OptionalNullable[protocol.ThreadUnreadPositionWrapper]) string {
	if !pos.Present || pos.Value == nil {
		return ""
	}
	switch v := pos.Value.Value.(type) {
	case protocol.ThreadStartThreadUnreadPosition, *protocol.ThreadStartThreadUnreadPosition:
		return "threadStart"
	case protocol.TurnThreadUnreadPosition:
		if v.TurnID != "" {
			return "turn:" + v.TurnID
		}
		return "turn"
	case *protocol.TurnThreadUnreadPosition:
		if v != nil && v.TurnID != "" {
			return "turn:" + v.TurnID
		}
		return "turn"
	default:
		return "unread"
	}
}
