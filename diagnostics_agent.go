package main

import (
	"kong/internal/ui/kit"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	shellui "kong/internal/ui/shell"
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
	return a != nil && a.shell().DiagEnabled()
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
		"status":      sv.Status,
		"items":       len(sv.Items),
		"item_kinds":  diagAgentItemKinds(sv.Items),
		"turn_count":  len(diagAgentTurnIDs(sv.Items)),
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
	shrink := beforeItems > 0 && len(sv.Items) < beforeItems
	fields["shrink"] = shrink
	a.shell().RecordDiag("session", "view_hydrated", fields)
	if shrink {
		a.shell().RecordDiag("session", "view_shrank", fields)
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
	count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, lastStatus := diagAgentTurnStats(sv.Items, ev.TurnID)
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
	a.shell().RecordDiag("session", "turn_completed", fields)
	if ev.Status == "completed" && count > 0 && !hasAnswer {
		a.shell().RecordDiag("session", "turn_answer_missing", fields)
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
		"view_items": len(sv.Items),
	}
	a.shell().RecordDiag("session", "answer_item", fields)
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
		groupKinds = append(groupKinds, diagAgentGroupKindName(g.Kind))
	}
	answerLen := -1
	answerStatus := ""
	if seg.AnswerItem != nil {
		answerLen = len(strings.TrimSpace(seg.AnswerItem.Text))
		answerStatus = seg.AnswerItem.Status
	}
	sig := fmt.Sprintf("%t|%d|%d|%s|%t|%t|%d", running, len(seg.TraceItems), len(groups), strings.Join(groupKinds, ","), seg.AnswerItem != nil, workedExpanded, answerLen)
	if sv.DiagTraceSig == nil {
		sv.DiagTraceSig = make(map[string]string)
	}
	if sv.DiagTraceSig[traceKey] == sig {
		return
	}
	sv.DiagTraceSig[traceKey] = sig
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
	a.shell().RecordDiag("render", "turn_trace", fields)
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
	kinds := diagAgentItemKinds(seg.TraceItems)
	fields := map[string]any{
		"session_id":  sessionID,
		"segment":     segIdx,
		"turn_id":     seg.TurnID,
		"trace_items": len(seg.TraceItems),
		"item_kinds":  kinds,
		"view_items":  len(sv.Items),
		"status":      sv.Status,
	}
	a.shell().RecordDiag("render", "turn_skipped", fields)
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
		if at, ok := sv.DiagStaleTools[it.ID]; ok {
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
	if sv.DiagStaleTools == nil {
		sv.DiagStaleTools = make(map[string]time.Time)
	}
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		if id == "" {
			continue
		}
		if _, ok := sv.DiagStaleTools[id]; ok {
			continue
		}
		sv.DiagStaleTools[id] = now
		entry["first_report"] = true
	}
	a.shell().RecordDiag("session", "tools_running_on_model_step", map[string]any{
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

// diagCodexRunningToolCount counts tool rows currently in running state.
func diagAgentRunningToolCount(sv *agentSessionView) int {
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

// recordCodexThoughtCompletedDiag records one thought completion that reached
// the client and whether its row was still running at that moment. Pairing this
// with the server's item.completed log shows exactly where a completion is lost.
func (a *app) recordAgentThoughtCompletedDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem, wasRunning bool) {
	if !a.agentDiagEnabled() || ri == nil {
		return
	}
	a.shell().RecordDiag("session", "thought_completed", map[string]any{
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

// recordCodexItemRestartedDiag records an item/started that arrived for an
// already completed item. That inversion leaves the row running with no later
// completion coming, so the record points at notification reordering.
func (a *app) recordAgentItemRestartedDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem) {
	if !a.agentDiagEnabled() || ri == nil {
		return
	}
	a.shell().RecordDiag("session", "item_restarted_after_complete", map[string]any{
		"session_id": ev.SessionID,
		"thread_id":  ev.ThreadID,
		"turn_id":    ev.TurnID,
		"item_id":    ri.ID,
		"kind":       ri.Kind,
		"view_items": len(sv.Items),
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
	a.shell().RecordDiag("session", "overtaken_thought_settled", map[string]any{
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
	a.shell().RecordDiag("session", "steer_applied", map[string]any{
		"session_id":    ev.SessionID,
		"thread_id":     ev.ThreadID,
		"turn_id":       ev.TurnID,
		"item_id":       ev.ItemID,
		"running_tools": diagAgentRunningToolCount(sv),
		"view_items":    len(sv.Items),
	})
}

// recordCodexToolSettledDiag records a row previously reported as running when
// its completion finally arrives. reported_ms is the wall time between the two
// log entries; a small value means the completion was merely delayed, a large
// one means the command ran on in the background.
func (a *app) recordAgentToolSettledDiag(sv *agentSessionView, ev agentproto.SessionEvent, ri *agentRenderItem) {
	if !a.agentDiagEnabled() || sv == nil || ri == nil || len(sv.DiagStaleTools) == 0 {
		return
	}
	at, ok := sv.DiagStaleTools[ri.ID]
	if !ok {
		return
	}
	delete(sv.DiagStaleTools, ri.ID)
	a.shell().RecordDiag("session", "tool_completed_after_model_step", map[string]any{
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

// recordCodexTurnEndLeftoversDiag records reported rows that still lacked a
// completion when the turn ended, then clears the tracking map.
func (a *app) recordAgentTurnEndLeftoversDiag(sv *agentSessionView, ev agentproto.SessionEvent) {
	if !a.agentDiagEnabled() || sv == nil || len(sv.DiagStaleTools) == 0 {
		return
	}
	now := time.Now()
	entries := make([]map[string]any, 0, len(sv.DiagStaleTools))
	for id, at := range sv.DiagStaleTools {
		entry := map[string]any{
			"id":          id,
			"reported_ms": now.Sub(at).Milliseconds(),
		}
		if it := sv.ItemByID[id]; it != nil {
			entry["kind"] = it.Kind
			entry["command_len"] = len(it.Command)
			entry["background"] = agentItemBackgroundRunning(it)
		}
		entries = append(entries, entry)
	}
	// Keep tracking background commands of a normally completed turn: their
	// completion arrives after the turn and should still be logged. Everything
	// else is about to settle.
	for id := range sv.DiagStaleTools {
		it := sv.ItemByID[id]
		if ev.Status != "completed" || it == nil || !agentItemBackgroundRunning(it) {
			delete(sv.DiagStaleTools, id)
		}
	}
	a.shell().RecordDiag("session", "tools_unsettled_at_turn_end", map[string]any{
		"session_id":  ev.SessionID,
		"thread_id":   ev.ThreadID,
		"turn_id":     ev.TurnID,
		"turn_status": ev.Status,
		"leftovers":   entries,
		"view_items":  len(sv.Items),
	})
}

// agentSessionCopyID returns the canonical Session ID copied from session context menus.
// When an upstream native thread ID is assigned, it matches `codex resume <id>`;
// before the first turn starts, it falls back to Kong's local session ID.
func agentSessionCopyID(sess agentproto.Session) string {
	if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
		return tid
	}
	return strings.TrimSpace(sess.ID)
}

func (a *app) captureDiagWindowsSummary() ([]shellui.DiagnosticWindowSummary, map[string]*agentPaneView) {
	paneBySession := make(map[string]*agentPaneView)
	var winSummaries []shellui.DiagnosticWindowSummary
	wl := a.layout
	if wl == nil {
		return winSummaries, paneBySession
	}
	for _, w := range wl.Windows {
		ws := shellui.DiagnosticWindowSummary{
			ID:             w.ID,
			Active:         w.ID == wl.ActiveWindowID,
			FocusedBlockID: w.FocusedBlockID,
			ZoomedBlockID:  w.ZoomedBlockID,
		}
		for _, l := range w.Layers {
			ls := shellui.DiagnosticLayerSummary{
				ID:        l.ID,
				Kind:      l.Kind,
				Minimized: l.Minimized,
				Bounds:    l.Bounds,
			}
			var leafIDs []string
			kit.CollectLeafBlockIDs(l.Layout, &leafIDs)
			for _, bid := range leafIDs {
				blk := wl.Blocks[bid]
				if blk == nil {
					continue
				}
				var threadID string
				if blk.SessionID != "" {
					if sess, ok := a.agentFindSession(blk.SessionID); ok {
						threadID = sess.ActiveNativeThreadID()
					}
				}
				ps := shellui.DiagnosticPaneSummary{
					BlockID:        blk.ID,
					Kind:           blk.Kind,
					SessionID:      blk.SessionID,
					ThreadID:       threadID,
					AgentSessionID: blk.AgentSessionID,
					ProjectID:      blk.ProjectID,
					HasFilePreview: blk.FilePath != "",
					TerminalID:     blk.TerminalID,
					Width:          blk.LastBounds.W,
					Height:         blk.LastBounds.H,
				}
				if pv := a.agent.panes[blk.ID]; pv != nil {
					ps.ScrollY = pv.scroll.Y
					ps.ScrollMaxY = pv.scroll.MaxY
					ps.Scrolling = pv.scroll.Scrolling()
					ps.PinnedBottom = pv.creating.pinnedBottom
					if blk.SessionID != "" {
						paneBySession[blk.SessionID] = pv
					}
				}
				ls.Panes = append(ls.Panes, ps)
			}
			ws.Layers = append(ws.Layers, ls)
		}
		winSummaries = append(winSummaries, ws)
	}
	return winSummaries, paneBySession
}

func (a *app) appendDiagSessionSummary(list *[]shellui.DiagnosticSessionSummary, s agentproto.Session, archived bool, home string, projRoots []shellui.ProjectRedaction) {
	sum := shellui.DiagnosticSessionSummary{
		SessionID:       s.ID,
		ThreadID:        s.ActiveNativeThreadID(),
		CopyID:          agentSessionCopyID(s),
		ProjectID:       s.ProjectID,
		Engine:          s.EffectiveEngine(),
		Role:            s.Lineage.Role,
		Model:           s.UserSelection.Model,
		ReasoningEffort: s.UserSelection.Effort,
		SandboxMode:     s.RuntimeMode,
		Status:          s.Status,
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       s.UpdatedAt,
		Pinned:          s.PinnedAt != nil,
		Settled:         s.SettledAt != nil,
		Archived:        archived || s.ArchivedAt != nil,
		LastError:       shellui.RedactDiagnosticPaths(s.LastError, home, projRoots),
	}
	if sv := a.agent.sessions[s.ID]; sv != nil {
		sum.Hydrated = sv.Hydration.Hydrated
		sum.Truncated = sv.Truncated
		sum.Interrupted = sv.Interrupted
		sum.ItemCount = len(sv.Items)
		sum.PendingRequests = len(sv.PendingRequests)
		sum.WarningCount = len(sv.Warnings)
		if sum.LastError == "" && sv.TurnError != "" {
			sum.LastError = shellui.RedactDiagnosticPaths(sv.TurnError, home, projRoots)
		}
		if sv.Hydration.RetryNotice != "" {
			sum.RetryNotice = shellui.RedactDiagnosticPaths(sv.Hydration.RetryNotice, home, projRoots)
		}
		if len(sv.Items) > 0 {
			sum.ItemKindCounts = diagAgentItemKinds(sv.Items)
			if last := sv.Items[len(sv.Items)-1]; last != nil {
				sum.LastItemKind = last.Kind
				sum.LastItemStatus = last.Status
			}
			sum.ActiveTurnID = sv.ActiveTurnID
			sum.LatestTurnID = sv.LatestTurnID
			turnIDs := diagAgentTurnIDs(sv.Items)
			sum.TurnCount = len(turnIDs)
			for _, it := range sv.Items {
				if it == nil || it.Kind != "assistant" || it.Phase == "commentary" {
					continue
				}
				sum.AnswerCount++
				if strings.TrimSpace(it.Text) == "" {
					sum.EmptyAnswer++
				}
			}
			tailStart := max(0, len(sv.Items)-12)
			tail := make([]string, 0, len(sv.Items)-tailStart)
			for _, it := range sv.Items[tailStart:] {
				if it != nil {
					tail = append(tail, fmt.Sprintf("%s/%s", it.Kind, it.Status))
				}
			}
			sum.ItemTail = strings.Join(tail, " ")
			if len(turnIDs) > 8 {
				turnIDs = turnIDs[len(turnIDs)-8:]
			}
			for _, id := range turnIDs {
				count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, _ := diagAgentTurnStats(sv.Items, id)
				ts := shellui.DiagnosticTurnSummary{
					TurnID:         id,
					Items:          count,
					ItemKindCounts: kinds,
					HasAnswer:      hasAnswer,
					EmptyAnswers:   emptyAnswers,
					LastItemKind:   lastKind,
					DurationMs:     sv.Disclosures.TurnDurationMs[id],
				}
				if hasAnswer {
					ts.AnswerLen = answerLen
				}
				sum.Turns = append(sum.Turns, ts)
			}
		}
	}
	*list = append(*list, sum)
}

func (a *app) captureDiagnosticSnapshot() shellui.DiagnosticAppSnapshot {
	home, _ := os.UserHomeDir()
	cfg, _ := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.Cfg.StateDir})
	stateDir := cfg.StateDir
	if stateDir == "" {
		stateDir = a.shell().DiagnosticsStateDir()
	}
	slot := a.subsystems.launchOpts.Slot
	if slot == "" {
		slot = "factory"
	}
	matName := "glass"
	if a.material == 1 {
		matName = "classic"
	}

	var projRoots []shellui.ProjectRedaction
	for _, p := range a.agent.index.Projects {
		if rp := strings.TrimSpace(p.RootPath); rp != "" {
			projRoots = append(projRoots, shellui.ProjectRedaction{ID: p.ID, RootPath: filepath.Clean(rp)})
		}
	}
	slices.SortFunc(projRoots, func(a, b shellui.ProjectRedaction) int {
		return len(b.RootPath) - len(a.RootPath)
	})

	prefsCopy := a.prefs
	prefsCopy.Terminal.CustomShell = shellui.RedactDiagnosticPaths(prefsCopy.Terminal.CustomShell, home, projRoots)
	prefsCopy.Integrations.CodexBinaryPath = shellui.RedactDiagnosticPaths(prefsCopy.Integrations.CodexBinaryPath, home, projRoots)
	prefsCopy.Server.ClientLabel = shellui.RedactDiagnosticPaths(prefsCopy.Server.ClientLabel, home, projRoots)
	if prefsCopy.Composer.LastProjectID != "" {
		prefsCopy.Composer.LastProjectID = shellui.RedactUserPaths(prefsCopy.Composer.LastProjectID, home)
	}
	if len(prefsCopy.Composer.Projects) > 0 {
		cleanMap := make(map[string]prefs.ComposerProjectSelection, len(prefsCopy.Composer.Projects))
		for k, v := range prefsCopy.Composer.Projects {
			cleanMap[shellui.RedactUserPaths(k, home)] = v
		}
		prefsCopy.Composer.Projects = cleanMap
	}
	if len(prefsCopy.Themes.Custom) > 0 {
		prefsCopy.Themes.Custom = slices.Clone(prefsCopy.Themes.Custom)
	}

	winSummaries, _ := a.captureDiagWindowsSummary()
	var sessSummaries []shellui.DiagnosticSessionSummary
	for _, s := range a.agent.index.Sessions {
		a.appendDiagSessionSummary(&sessSummaries, s, false, home, projRoots)
	}
	for _, s := range a.agent.index.ArchivedSessions {
		a.appendDiagSessionSummary(&sessSummaries, s, true, home, projRoots)
	}

	crashDir := a.shell().Diag.CrashDir
	if crashDir == "" && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}

	return shellui.DiagnosticAppSnapshot{
		CapturedAt:    time.Now().UTC(),
		AppVersion:    a.shell().AppVersion(),
		CoreBuildID:   CoreBuildID,
		Slot:          slot,
		Fallback:      a.subsystems.launchOpts.BootFallbackReason,
		UpgradedFrom:  a.subsystems.launchOpts.UpgradedFromSlot,
		StateDir:      stateDir,
		ServerLogPath: cfg.LogPath(),
		CrashDir:      crashDir,
		ProjectRoots:  projRoots,
		Prefs:         prefsCopy,
		Appearance: map[string]any{
			"material":         matName,
			"scheme":           a.prefs.Interface.Scheme,
			"applied_vibrancy": string(a.winLifecycle.appliedVibrancy),
			"tint":             a.prefs.Interface.Tint,
			"glass_panes":      a.prefs.Interface.GlassPanes,
			"light_theme_id":   a.prefs.Themes.LightID,
			"dark_theme_id":    a.prefs.Themes.DarkID,
			"density":          a.density,
			"motion":           a.motion,
			"ui_scale":         a.prefs.Interface.UIScale,
			"font_family":      a.prefs.Interface.FontFamily,
			"mono_font_family": a.prefs.Interface.MonoFontFamily,
			"font_size":        a.prefs.Interface.FontSize,
			"line_height":      a.prefs.Interface.LineHeight,
			"content_width":    a.prefs.Interface.ContentMaxWidth,
			"sidebar_width":    a.sidebarWidth,
			"collapsed":        a.collapsed,
			"fullscreen":       a.winLifecycle.fullScreen,
			"minimized":        a.winLifecycle.windowMinimized,
		},
		Server: map[string]any{
			"connected":    a.server.Connected,
			"connecting":   a.server.Connecting,
			"running":      a.server.Status.Running,
			"version":      a.server.Status.Version,
			"api_revision": a.server.Status.APIRevision,
			"pid":          a.server.Status.PID,
			"adopted":      a.server.ConnLife.Adopted,
			"resumed":      a.server.ConnLife.Resumed,
			"endpoint":     shellui.RedactUserPaths(cfg.Endpoint, home),
			"last_error":   shellui.RedactUserPaths(a.server.LastErr, home),
		},
		Workspace: winSummaries,
		Sessions:  sessSummaries,
	}
}
