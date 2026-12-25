package chat

import (
	"fmt"
	"hash/fnv"
	"kong/internal/client/agentchat"
	"strings"
	"time"

	"kong/internal/agentproto"
)

func (a *Controller) AgentDiagEnabled() bool {
	return a != nil && a.Host != nil && a.Host.DiagEnabled()
}

func DiagAgentItemKinds(items []*AgentRenderItem) map[string]int {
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

func DiagAgentTurnIDs(items []*AgentRenderItem) []string {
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

func DiagAgentTurnStats(items []*AgentRenderItem, turnID string) (count int, kinds map[string]int, hasAnswer bool, answerLen int, emptyAnswers int, lastKind, lastStatus string) {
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

func diagAgentViewFields(sv *SessionView) map[string]any {
	fields := map[string]any{
		"status":      sv.Status,
		"items":       len(sv.Items),
		"item_kinds":  DiagAgentItemKinds(sv.Items),
		"turn_count":  len(DiagAgentTurnIDs(sv.Items)),
		"hydrated":    sv.Hydration.Hydrated,
		"truncated":   sv.Truncated,
		"interrupted": sv.Interrupted,
		"active_turn": sv.ActiveTurnID,
		"latest_turn": sv.LatestTurnID,
	}
	answers, emptyAnswers := 0, 0
	for _, it := range sv.Items {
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
	if n := len(sv.Items); n > 0 && sv.Items[n-1] != nil {
		fields["last_kind"] = sv.Items[n-1].Kind
		fields["last_status"] = sv.Items[n-1].Status
	}
	return fields
}

func (a *Controller) recordAgentHydrateDiag(res agentproto.HydrateResult, sv *SessionView, beforeItems int, preservedLocal bool) {
	if !a.AgentDiagEnabled() || sv == nil {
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
	shrink := beforeItems > 0 && len(sv.Items) < beforeItems
	fields["shrink"] = shrink
	a.Host.RecordDiag("session", "view_hydrated", fields)
	if shrink {
		a.Host.RecordDiag("session", "view_shrank", fields)
	}
}

func (a *Controller) recordAgentTurnCompletedDiag(sv *SessionView, ev agentproto.SessionEvent) {
	if !a.AgentDiagEnabled() || sv == nil {
		return
	}
	count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, lastStatus := DiagAgentTurnStats(sv.Items, ev.TurnID)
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
	a.Host.RecordDiag("session", "turn_completed", fields)
	if ev.Status == "completed" && count > 0 && !hasAnswer {
		a.Host.RecordDiag("session", "turn_answer_missing", fields)
	}
}

func (a *Controller) recordAgentAnswerItemDiag(sv *SessionView, ev agentproto.SessionEvent, ri *AgentRenderItem) {
	if !a.AgentDiagEnabled() || sv == nil || ri == nil {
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
		"view_items": len(sv.Items),
	}
	a.Host.RecordDiag("session", "answer_item", fields)
}

func diagAgentGroupKindName(kind AgentTimelineGroupKind) string {
	switch kind {
	case AgentTimelineThinking:
		return "thinking"
	case AgentTimelineTools:
		return "tools"
	case AgentTimelineText:
		return "text"
	default:
		return "other"
	}
}

type AgentTraceDiagArgs struct {
	SessionID      string
	Sv             *SessionView
	TraceKey       string
	Seg            AgentTurnSegment
	Groups         []AgentTimelineGroup
	WorkedExpanded bool
	Running        bool
	Sum            AgentTurnTraceSummary
}

// noteRenderDiag reports whether what is drawn under key is not what was last
// noted there: a view is built many times a second, its log lines are not.
func (sv *SessionView) noteRenderDiag(key, sig string) bool {
	if sv.Diag.TraceSig[key] == sig {
		return false
	}
	if sv.Diag.TraceSig == nil {
		sv.Diag.TraceSig = make(map[string]string)
	}
	sv.Diag.TraceSig[key] = sig
	return true
}

func (a *Controller) RecordAgentTraceRenderDiag(args AgentTraceDiagArgs) {
	sessionID, sv, traceKey, seg, groups, workedExpanded, running, sum :=
		args.SessionID, args.Sv, args.TraceKey, args.Seg, args.Groups, args.WorkedExpanded, args.Running, args.Sum
	if !a.AgentDiagEnabled() || sv == nil {
		return
	}
	kinds := fnv.New64a() // a long turn has thousands of groups, and this runs for each frame
	for _, g := range groups {
		_, _ = kinds.Write([]byte{byte(g.Kind)})
	}
	answerLen := -1
	answerStatus := ""
	if seg.AnswerItem != nil {
		answerLen = len(strings.TrimSpace(seg.AnswerItem.Text))
		answerStatus = seg.AnswerItem.Status
	}
	// Not the answer's length: it grows with every piece of streamed text, and
	// each would write a line to disk.
	sig := fmt.Sprintf("%t|%d|%d|%x|%t|%t|%s", running, len(seg.TraceItems), len(groups), kinds.Sum64(), answerLen > 0, workedExpanded, answerStatus)
	if !sv.noteRenderDiag(traceKey, sig) {
		return
	}
	groupKinds := make([]string, 0, len(groups))
	for _, g := range groups {
		groupKinds = append(groupKinds, diagAgentGroupKindName(g.Kind))
	}
	fields := map[string]any{
		"session_id":      sessionID,
		"trace_key":       traceKey,
		"turn_id":         seg.TurnID,
		"running":         running,
		"trace_items":     len(seg.TraceItems),
		"groups":          len(groups),
		"group_kinds":     groupKinds,
		"answer":          seg.AnswerItem != nil,
		"worked_expanded": workedExpanded,
		"show_trace":      sum.Show,
		"has_expandable":  sum.HasExpandableSteps,
		"trace_duration":  sum.TraceDurMs,
		"view_items":      len(sv.Items),
	}
	if seg.AnswerItem != nil {
		fields["answer_len"] = answerLen
		fields["answer_status"] = answerStatus
	}
	a.Host.RecordDiag("render", "turn_trace", fields)
}

func (a *Controller) recordAgentTurnSkippedDiag(sessionID string, sv *SessionView, seg AgentTurnSegment, segIdx int) {
	if !a.AgentDiagEnabled() || sv == nil {
		return
	}
	kinds := DiagAgentItemKinds(seg.TraceItems)
	// Drawn again with every frame until its first step shows.
	if !sv.noteRenderDiag(fmt.Sprintf("skipped:%s:%d", seg.TurnID, segIdx), fmt.Sprintf("%v|%s", kinds, sv.Status)) {
		return
	}
	fields := map[string]any{
		"session_id":  sessionID,
		"segment":     segIdx,
		"turn_id":     seg.TurnID,
		"trace_items": len(seg.TraceItems),
		"item_kinds":  kinds,
		"view_items":  len(sv.Items),
		"status":      sv.Status,
	}
	a.Host.RecordDiag("render", "turn_skipped", fields)
}

func diagAgentRunningToolKind(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "image_view",
		"collab", "compaction", "image_gen", "sleep", "hook_prompt", "hook":
		return true
	}
	return false
}

func diagAgentRunningToolEntries(sv *SessionView, now time.Time) []map[string]any {
	if sv == nil {
		return nil
	}
	var out []map[string]any
	for _, it := range sv.Items {
		if it == nil || it.Completed || !diagAgentRunningToolKind(it.Kind) {
			continue
		}
		entry := map[string]any{
			"id":          it.ID,
			"kind":        it.Kind,
			"status":      it.Status,
			"command_len": len(it.Command),
		}
		if at, ok := sv.Diag.StaleTools[it.ID]; ok {
			entry["reported_ms"] = now.Sub(at).Milliseconds()
		}
		out = append(out, entry)
	}
	return out
}

func (a *Controller) recordAgentRunningToolsDiag(sv *SessionView, ev agentproto.SessionEvent) {
	if !a.AgentDiagEnabled() || sv == nil {
		return
	}
	now := time.Now()
	entries := diagAgentRunningToolEntries(sv, now)
	if len(entries) == 0 {
		return
	}
	if sv.Diag.StaleTools == nil {
		sv.Diag.StaleTools = make(map[string]time.Time)
	}
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		if id == "" {
			continue
		}
		if _, ok := sv.Diag.StaleTools[id]; ok {
			continue
		}
		sv.Diag.StaleTools[id] = now
		entry["first_report"] = true
	}
	a.Host.RecordDiag("session", "tools_running_on_model_step", map[string]any{
		"session_id":    ev.SessionID,
		"thread_id":     ev.ThreadID,
		"turn_id":       ev.TurnID,
		"step_kind":     ev.Status,
		"step_item_id":  ev.ItemID,
		"running_count": len(entries),
		"tools":         entries,
		"view_items":    len(sv.Items),
	})
}

func diagAgentRunningToolCount(sv *SessionView) int {
	if sv == nil {
		return 0
	}
	n := 0
	for _, it := range sv.Items {
		if it != nil && !it.Completed && diagAgentRunningToolKind(it.Kind) {
			n++
		}
	}
	return n
}

func (a *Controller) recordAgentThoughtCompletedDiag(sv *SessionView, ev agentproto.SessionEvent, ri *AgentRenderItem, wasRunning bool) {
	if !a.AgentDiagEnabled() || ri == nil {
		return
	}
	a.Host.RecordDiag("session", "thought_completed", map[string]any{
		"session_id":  ev.SessionID,
		"thread_id":   ev.ThreadID,
		"turn_id":     ev.TurnID,
		"item_id":     ri.ID,
		"was_running": wasRunning,
		"duration_ms": ri.DurationMs,
		"text_len":    len(ri.ThoughtText) + len(ri.ThoughtSummary),
		"view_items":  len(sv.Items),
	})
}

func (a *Controller) recordAgentItemRestartedDiag(sv *SessionView, ev agentproto.SessionEvent, ri *AgentRenderItem) {
	if !a.AgentDiagEnabled() || ri == nil {
		return
	}
	a.Host.RecordDiag("session", "item_restarted_after_complete", map[string]any{
		"session_id": ev.SessionID,
		"thread_id":  ev.ThreadID,
		"turn_id":    ev.TurnID,
		"item_id":    ri.ID,
		"kind":       ri.Kind,
		"view_items": len(sv.Items),
	})
}

func (a *Controller) recordAgentOvertakenThoughtsDiag(sessionID, threadID string, settled []agentchat.StaleThought, viewItems int) {
	if !a.AgentDiagEnabled() || len(settled) == 0 {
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
	a.Host.RecordDiag("session", "overtaken_thought_settled", map[string]any{
		"session_id": sessionID,
		"thread_id":  threadID,
		"count":      len(settled),
		"thoughts":   thoughts,
		"view_items": viewItems,
	})
}

func (a *Controller) recordAgentSteerDiag(sv *SessionView, ev agentproto.SessionEvent) {
	if !a.AgentDiagEnabled() || sv == nil {
		return
	}
	a.Host.RecordDiag("session", "steer_applied", map[string]any{
		"session_id":    ev.SessionID,
		"thread_id":     ev.ThreadID,
		"turn_id":       ev.TurnID,
		"item_id":       ev.ItemID,
		"running_tools": diagAgentRunningToolCount(sv),
		"view_items":    len(sv.Items),
	})
}

func (a *Controller) recordAgentToolSettledDiag(sv *SessionView, ev agentproto.SessionEvent, ri *AgentRenderItem) {
	if !a.AgentDiagEnabled() || sv == nil || ri == nil || len(sv.Diag.StaleTools) == 0 {
		return
	}
	at, ok := sv.Diag.StaleTools[ri.ID]
	if !ok {
		return
	}
	delete(sv.Diag.StaleTools, ri.ID)
	a.Host.RecordDiag("session", "tool_completed_after_model_step", map[string]any{
		"session_id":      ev.SessionID,
		"thread_id":       ev.ThreadID,
		"turn_id":         ev.TurnID,
		"item_id":         ri.ID,
		"kind":            ri.Kind,
		"previous_status": ri.Status,
		"reported_ms":     time.Since(at).Milliseconds(),
		"view_items":      len(sv.Items),
	})
}

func (a *Controller) recordAgentTurnEndLeftoversDiag(sv *SessionView, ev agentproto.SessionEvent) {
	if !a.AgentDiagEnabled() || sv == nil || len(sv.Diag.StaleTools) == 0 {
		return
	}
	now := time.Now()
	entries := make([]map[string]any, 0, len(sv.Diag.StaleTools))
	for id, at := range sv.Diag.StaleTools {
		entry := map[string]any{
			"id":          id,
			"reported_ms": now.Sub(at).Milliseconds(),
		}
		if it := sv.ItemByID[id]; it != nil {
			entry["kind"] = it.Kind
			entry["command_len"] = len(it.Command)
			entry["background"] = agentchat.ItemBackgroundRunning(it)
		}
		entries = append(entries, entry)
	}
	for id := range sv.Diag.StaleTools {
		it := sv.ItemByID[id]
		if ev.Status != "completed" || it == nil || !agentchat.ItemBackgroundRunning(it) {
			delete(sv.Diag.StaleTools, id)
		}
	}
	a.Host.RecordDiag("session", "tools_unsettled_at_turn_end", map[string]any{
		"session_id":  ev.SessionID,
		"thread_id":   ev.ThreadID,
		"turn_id":     ev.TurnID,
		"turn_status": ev.Status,
		"leftovers":   entries,
		"view_items":  len(sv.Items),
	})
}

func (a *Controller) recordAgentOlderTurnsDiag(sessionID, beforeTurnID string, elapsed time.Duration, res agentproto.OlderTurnsResult, prefetched bool, err error) {
	if !a.AgentDiagEnabled() {
		return
	}
	items := 0
	for i := range res.Turns {
		items += len(res.Turns[i].Items)
	}
	fields := map[string]any{
		"session_id":     sessionID,
		"before_turn_id": beforeTurnID,
		"elapsed_ms":     elapsed.Milliseconds(),
		"turns":          len(res.Turns),
		"items":          items,
		"has_more":       res.HasMore,
		"prefetched":     prefetched,
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	a.Host.RecordDiag("session", "older_turns", fields)
}

func (a *Controller) recordAgentPullDiag(op, sessionID, turnID, itemID string, size int, elapsed time.Duration, err error) {
	if !a.AgentDiagEnabled() {
		return
	}
	fields := map[string]any{
		"op":         op,
		"session_id": sessionID,
		"turn_id":    turnID,
		"size":       size,
		"elapsed_ms": elapsed.Milliseconds(),
	}
	if itemID != "" {
		fields["item_id"] = itemID
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	a.Host.RecordDiag("session", op, fields)
}
