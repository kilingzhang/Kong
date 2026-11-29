package main

import (
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// Codex view diagnostics.
//
// Field reports about sessions that render as an empty pane need to distinguish
// three very different causes: the backend never produced a final answer, the
// client never received it, or hydration replaced a richer in-memory view with
// a sparse backend view. These helpers record ids, kinds, counts, and statuses
// only; they never write message text, command output, or file contents.

// codexDiagEnabled reports whether Codex view diagnostics are being collected.
// Helpers below return immediately when logging is off so rendering and event
// handling keep their zero-overhead steady state.
func (a *app) agentDiagEnabled() bool {
	return a != nil && a.diag.enabled.Load()
}

// diagCodexItemKinds counts render items by kind.
func diagAgentItemKinds(items []*agentRenderItem) map[string]int {
	kinds := make(map[string]int, 8)
	for _, it := range items {
		if it == nil {
			continue
		}
		kind := it.Kind
		if kind == "" {
			kind = "unknown"
		}
		kinds[kind]++
	}
	return kinds
}

// diagCodexTurnIDs returns the turn ids in first-appearance order.
func diagAgentTurnIDs(items []*agentRenderItem) []string {
	var ids []string
	seen := make(map[string]bool)
	for _, it := range items {
		if it == nil || it.TurnID == "" || seen[it.TurnID] {
			continue
		}
		seen[it.TurnID] = true
		ids = append(ids, it.TurnID)
	}
	return ids
}

// diagCodexTurnStats summarizes one turn: item count and kinds, whether a final
// assistant answer exists, how long that answer is, and the last item's state.
func diagAgentTurnStats(items []*agentRenderItem, turnID string) (count int, kinds map[string]int, hasAnswer bool, answerLen int, emptyAnswers int, lastKind, lastStatus string) {
	kinds = make(map[string]int, 8)
	answerLen = -1
	for _, it := range items {
		if it == nil {
			continue
		}
		if turnID != "" && it.TurnID != "" && it.TurnID != turnID {
			continue
		}
		count++
		kind := it.Kind
		if kind == "" {
			kind = "unknown"
		}
		kinds[kind]++
		lastKind = kind
		lastStatus = it.Status
		if kind == "assistant" && it.Phase != "commentary" {
			hasAnswer = true
			n := len(strings.TrimSpace(it.Text))
			answerLen = n
			if n == 0 {
				emptyAnswers++
			}
		}
	}
	return count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, lastStatus
}

// diagCodexViewFields captures the common state of a session view.
func diagAgentViewFields(sv *agentSessionView) map[string]any {
	fields := map[string]any{
		"status":      sv.status,
		"items":       len(sv.items),
		"item_kinds":  diagAgentItemKinds(sv.items),
		"turn_count":  len(diagAgentTurnIDs(sv.items)),
		"hydrated":    sv.hydration.hydrated,
		"truncated":   sv.truncated,
		"interrupted": sv.interrupted,
		"active_turn": sv.activeTurnID,
		"latest_turn": sv.latestTurnID,
	}
	answers, emptyAnswers := 0, 0
	for _, it := range sv.items {
		if it == nil || it.Kind != "assistant" || it.Phase == "commentary" {
			continue
		}
		answers++
		if strings.TrimSpace(it.Text) == "" {
			emptyAnswers++
		}
	}
	fields["answers"] = answers
	fields["empty_answers"] = emptyAnswers
	if n := len(sv.items); n > 0 && sv.items[n-1] != nil {
		fields["last_kind"] = sv.items[n-1].Kind
		fields["last_status"] = sv.items[n-1].Status
	}
	return fields
}

// recordCodexHydrateDiag records what hydration returned and whether it shrank
// the view. beforeItems is the item count captured before the result applied.
func (a *app) recordAgentHydrateDiag(res agentproto.HydrateResult, sv *agentSessionView, beforeItems int, preservedLocal bool) {
	if !a.agentDiagEnabled() {
		return
	}
	if sv == nil {
		return
	}
	fields := diagAgentViewFields(sv)
	fields["session_id"] = res.Session.ID
	fields["thread_id"] = res.Session.ActiveNativeThreadID()
	fields["before_items"] = beforeItems
	fields["preserved_local"] = preservedLocal
	fields["backend_turns"] = len(res.Turns)
	backendKinds := make(map[string]int, 8)
	backendItems := 0
	for i := range res.Turns {
		for _, it := range res.Turns[i].Items {
			kind := it.Kind
			if kind == "" {
				kind = "unknown"
			}
			backendKinds[kind]++
			backendItems++
		}
	}
	fields["backend_items"] = backendItems
	fields["backend_item_kinds"] = backendKinds
	shrink := beforeItems > 0 && len(sv.items) < beforeItems
	fields["shrink"] = shrink
	a.recordDiag("session", "view_hydrated", fields)
	if shrink {
		a.recordDiag("session", "view_shrank", fields)
	}
}

// recordCodexTurnCompletedDiag records what the client held for a turn when the
// turn finished. A completed turn with items but no answer item is the exact
// signature of the "Worked for Ns but nothing rendered" report.
func (a *app) recordAgentTurnCompletedDiag(sv *agentSessionView, ev agentproto.SessionEvent) {
	if !a.agentDiagEnabled() {
		return
	}
	if sv == nil {
		return
	}
	count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, lastStatus := diagAgentTurnStats(sv.items, ev.TurnID)
	fields := diagAgentViewFields(sv)
	fields["session_id"] = ev.SessionID
	fields["thread_id"] = ev.ThreadID
	fields["turn_id"] = ev.TurnID
	fields["turn_status"] = ev.Status
	fields["turn_duration_ms"] = ev.DurationMs
	fields["turn_items"] = count
	fields["turn_item_kinds"] = kinds
	fields["turn_has_answer"] = hasAnswer
	fields["turn_empty_answers"] = emptyAnswers
	fields["turn_last_kind"] = lastKind
	fields["turn_last_status"] = lastStatus
	if hasAnswer {
		fields["turn_answer_len"] = answerLen
	}
	if errText := strings.TrimSpace(ev.Error); errText != "" {
		fields["turn_error_length"] = len(errText)
	}
	a.recordDiag("session", "turn_completed", fields)
	if ev.Status == "completed" && count > 0 && !hasAnswer {
		a.recordDiag("session", "turn_answer_missing", fields)
	}
}

// recordCodexAnswerItemDiag records each final assistant item the client commits.
func (a *app) recordAgentAnswerItemDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem) {
	if !a.agentDiagEnabled() {
		return
	}
	if sv == nil || ri == nil {
		return
	}
	fields := map[string]any{
		"session_id": ev.SessionID,
		"thread_id":  ev.ThreadID,
		"turn_id":    ev.TurnID,
		"item_id":    ri.ID,
		"phase":      ri.Phase,
		"status":     ri.Status,
		"text_len":   len(strings.TrimSpace(ri.Text)),
		"view_items": len(sv.items),
	}
	a.recordDiag("session", "answer_item", fields)
}

func diagAgentGroupKindName(kind agentTimelineGroupKind) string {
	switch kind {
	case agentTimelineThinking:
		return "thinking"
	case agentTimelineTools:
		return "tools"
	case agentTimelineText:
		return "text"
	default:
		return "other"
	}
}

type agentTraceDiagArgs struct {
	sessionID      string
	sv             *agentSessionView
	traceKey       string
	seg            agentTurnSegment
	groups         []agentTimelineGroup
	workedExpanded bool
	running        bool
	sum            agentTurnTraceSummary
}

// recordCodexTraceRenderDiag records the render decision for one turn trace.
// It only writes when the decision signature changes, never per frame.
func (a *app) recordAgentTraceRenderDiag(args agentTraceDiagArgs) {
	sessionID, sv, traceKey, seg, groups, workedExpanded, running, sum :=
		args.sessionID, args.sv, args.traceKey, args.seg, args.groups, args.workedExpanded, args.running, args.sum
	if !a.agentDiagEnabled() {
		return
	}
	if sv == nil {
		return
	}
	groupKinds := make([]string, 0, len(groups))
	for _, g := range groups {
		groupKinds = append(groupKinds, diagAgentGroupKindName(g.kind))
	}
	answerLen := -1
	answerStatus := ""
	if seg.answerItem != nil {
		answerLen = len(strings.TrimSpace(seg.answerItem.Text))
		answerStatus = seg.answerItem.Status
	}
	sig := fmt.Sprintf("%t|%d|%d|%s|%t|%t|%d", running, len(seg.traceItems), len(groups), strings.Join(groupKinds, ","), seg.answerItem != nil, workedExpanded, answerLen)
	if sv.diagTraceSig == nil {
		sv.diagTraceSig = make(map[string]string)
	}
	if sv.diagTraceSig[traceKey] == sig {
		return
	}
	sv.diagTraceSig[traceKey] = sig
	fields := map[string]any{
		"session_id":      sessionID,
		"trace_key":       traceKey,
		"turn_id":         seg.turnID,
		"running":         running,
		"trace_items":     len(seg.traceItems),
		"groups":          len(groups),
		"group_kinds":     groupKinds,
		"answer":          seg.answerItem != nil,
		"worked_expanded": workedExpanded,
		"show_trace":      sum.show,
		"has_expandable":  sum.hasExpandableSteps,
		"trace_duration":  sum.traceDurMs,
		"view_items":      len(sv.items),
	}
	if seg.answerItem != nil {
		fields["answer_len"] = answerLen
		fields["answer_status"] = answerStatus
	}
	a.recordDiag("render", "turn_trace", fields)
}

// recordCodexTurnSkippedDiag records a turn segment the renderer dropped
// entirely because it had no visible trace and no answer item.
func (a *app) recordAgentTurnSkippedDiag(sessionID string, sv *agentSessionView, seg agentTurnSegment, segIdx int) {
	if !a.agentDiagEnabled() {
		return
	}
	if sv == nil {
		return
	}
	kinds := diagAgentItemKinds(seg.traceItems)
	fields := map[string]any{
		"session_id":  sessionID,
		"segment":     segIdx,
		"turn_id":     seg.turnID,
		"trace_items": len(seg.traceItems),
		"item_kinds":  kinds,
		"view_items":  len(sv.items),
		"status":      sv.status,
	}
	a.recordDiag("render", "turn_skipped", fields)
}

// diagCodexRunningToolKind reports tool items that can stay in running state
// across a model step.
func diagAgentRunningToolKind(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "image_view",
		"collab", "compaction", "image_gen", "sleep", "hook_prompt":
		return true
	}
	return false
}

// diagCodexRunningToolEntries summarizes running tool rows without copying
// commands or outputs into the diagnostics log.
func diagAgentRunningToolEntries(sv *agentSessionView, now time.Time) []map[string]any {
	if sv == nil {
		return nil
	}
	var out []map[string]any
	for _, it := range sv.items {
		if it == nil || it.Completed || !diagAgentRunningToolKind(it.Kind) {
			continue
		}
		entry := map[string]any{
			"id":          it.ID,
			"kind":        it.Kind,
			"status":      it.Status,
			"command_len": len(it.Command),
		}
		if at, ok := sv.diagStaleTools[it.ID]; ok {
			entry["reported_ms"] = now.Sub(at).Milliseconds()
		}
		out = append(out, entry)
	}
	return out
}

// recordCodexRunningToolsDiag records tool rows still running when the model
// starts a new step. Comparing these entries with the completion entry (or the
// turn-end leftovers entry) later tells background sessions apart from lost
// completion events.
func (a *app) recordAgentRunningToolsDiag(sv *agentSessionView, ev agentproto.SessionEvent) {
	if !a.agentDiagEnabled() || sv == nil {
		return
	}
	now := time.Now()
	entries := diagAgentRunningToolEntries(sv, now)
	if len(entries) == 0 {
		return
	}
	if sv.diagStaleTools == nil {
		sv.diagStaleTools = make(map[string]time.Time)
	}
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		if id == "" {
			continue
		}
		if _, ok := sv.diagStaleTools[id]; ok {
			continue
		}
		sv.diagStaleTools[id] = now
		entry["first_report"] = true
	}
	a.recordDiag("session", "tools_running_on_model_step", map[string]any{
		"session_id":    ev.SessionID,
		"thread_id":     ev.ThreadID,
		"turn_id":       ev.TurnID,
		"step_kind":     ev.Status,
		"step_item_id":  ev.ItemID,
		"running_count": len(entries),
		"tools":         entries,
		"view_items":    len(sv.items),
	})
}

// diagCodexRunningToolCount counts tool rows currently in running state.
func diagAgentRunningToolCount(sv *agentSessionView) int {
	if sv == nil {
		return 0
	}
	n := 0
	for _, it := range sv.items {
		if it != nil && !it.Completed && diagAgentRunningToolKind(it.Kind) {
			n++
		}
	}
	return n
}

// recordCodexThoughtCompletedDiag records one thought completion that reached
// the client and whether its row was still running at that moment. Pairing this
// with the server's item.completed log shows exactly where a completion is lost.
func (a *app) recordAgentThoughtCompletedDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem, wasRunning bool) {
	if !a.agentDiagEnabled() || ri == nil {
		return
	}
	a.recordDiag("session", "thought_completed", map[string]any{
		"session_id":  ev.SessionID,
		"thread_id":   ev.ThreadID,
		"turn_id":     ev.TurnID,
		"item_id":     ri.ID,
		"was_running": wasRunning,
		"duration_ms": ri.DurationMs,
		"text_len":    len(ri.ThoughtText) + len(ri.ThoughtSummary),
		"view_items":  len(sv.items),
	})
}

// recordCodexItemRestartedDiag records an item/started that arrived for an
// already completed item. That inversion leaves the row running with no later
// completion coming, so the record points at notification reordering.
func (a *app) recordAgentItemRestartedDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem) {
	if !a.agentDiagEnabled() || ri == nil {
		return
	}
	a.recordDiag("session", "item_restarted_after_complete", map[string]any{
		"session_id": ev.SessionID,
		"thread_id":  ev.ThreadID,
		"turn_id":    ev.TurnID,
		"item_id":    ri.ID,
		"kind":       ri.Kind,
		"view_items": len(sv.items),
	})
}

// recordCodexOvertakenThoughtsDiag records thinking items that a later item
// overtook while they still reported running. Finding these entries in a bundle
// means the engine or the event stream lost an item_completed notification.
func (a *app) recordAgentOvertakenThoughtsDiag(sessionID, threadID string, settled []agentStaleThought, viewItems int) {
	if !a.agentDiagEnabled() || len(settled) == 0 {
		return
	}
	const maxReported = 8
	thoughts := make([]map[string]any, 0, len(settled))
	for i, s := range settled {
		if i == maxReported {
			break
		}
		thoughts = append(thoughts, map[string]any{
			"item_id":     s.ItemID,
			"turn_id":     s.TurnID,
			"next_kind":   s.NextKind,
			"duration_ms": s.DurationMs,
		})
	}
	a.recordDiag("session", "overtaken_thought_settled", map[string]any{
		"session_id": sessionID,
		"thread_id":  threadID,
		"count":      len(settled),
		"thoughts":   thoughts,
		"view_items": viewItems,
	})
}

// recordCodexSteerDiag records one mid-turn guidance message and how many tool
// rows were still running when it arrived. The next model step entry shows
// whether those rows stay running as background sessions.
func (a *app) recordAgentSteerDiag(sv *agentSessionView, ev agentproto.SessionEvent) {
	if !a.agentDiagEnabled() || sv == nil {
		return
	}
	a.recordDiag("session", "steer_applied", map[string]any{
		"session_id":    ev.SessionID,
		"thread_id":     ev.ThreadID,
		"turn_id":       ev.TurnID,
		"item_id":       ev.ItemID,
		"running_tools": diagAgentRunningToolCount(sv),
		"view_items":    len(sv.items),
	})
}

// recordCodexToolSettledDiag records a row previously reported as running when
// its completion finally arrives. reported_ms is the wall time between the two
// log entries; a small value means the completion was merely delayed, a large
// one means the command ran on in the background.
func (a *app) recordAgentToolSettledDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem) {
	if !a.agentDiagEnabled() || sv == nil || ri == nil || len(sv.diagStaleTools) == 0 {
		return
	}
	at, ok := sv.diagStaleTools[ri.ID]
	if !ok {
		return
	}
	delete(sv.diagStaleTools, ri.ID)
	a.recordDiag("session", "tool_completed_after_model_step", map[string]any{
		"session_id":      ev.SessionID,
		"thread_id":       ev.ThreadID,
		"turn_id":         ev.TurnID,
		"item_id":         ri.ID,
		"kind":            ri.Kind,
		"previous_status": ri.Status,
		"reported_ms":     time.Since(at).Milliseconds(),
		"view_items":      len(sv.items),
	})
}

// recordCodexTurnEndLeftoversDiag records reported rows that still lacked a
// completion when the turn ended, then clears the tracking map.
func (a *app) recordAgentTurnEndLeftoversDiag(sv *agentSessionView, ev agentproto.SessionEvent) {
	if !a.agentDiagEnabled() || sv == nil || len(sv.diagStaleTools) == 0 {
		return
	}
	now := time.Now()
	entries := make([]map[string]any, 0, len(sv.diagStaleTools))
	for id, at := range sv.diagStaleTools {
		entry := map[string]any{
			"id":          id,
			"reported_ms": now.Sub(at).Milliseconds(),
		}
		if it := sv.itemByID[id]; it != nil {
			entry["kind"] = it.Kind
			entry["command_len"] = len(it.Command)
			entry["background"] = agentItemBackgroundRunning(it)
		}
		entries = append(entries, entry)
	}
	// Keep tracking background commands of a normally completed turn: their
	// completion arrives after the turn and should still be logged. Everything
	// else is about to settle.
	for id := range sv.diagStaleTools {
		it := sv.itemByID[id]
		if ev.Status != "completed" || it == nil || !agentItemBackgroundRunning(it) {
			delete(sv.diagStaleTools, id)
		}
	}
	a.recordDiag("session", "tools_unsettled_at_turn_end", map[string]any{
		"session_id":  ev.SessionID,
		"thread_id":   ev.ThreadID,
		"turn_id":     ev.TurnID,
		"turn_status": ev.Status,
		"leftovers":   entries,
		"view_items":  len(sv.items),
	})
}
