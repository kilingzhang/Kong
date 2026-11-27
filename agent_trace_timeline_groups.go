package main

import (
	"kong/internal/agentsvc"
	"kong/locales"
	"strings"
)

func (sv *agentSessionView) cachedDisplayTurnsFor(activeTurnID string, resource *agentsvc.ResourceProtection) [][]agentTurnSegment {
	if sv == nil {
		return nil
	}
	diagnosis := currentAgentResourceDiagnosis(resource)
	first, last := agentItemsBoundary(sv.items)
	if sv.turnCache.cachedTurnsSeq == sv.contentSeq &&
		sv.turnCache.cachedTurnsLen == len(sv.items) &&
		sv.turnCache.cachedTurnsFirst == first &&
		sv.turnCache.cachedTurnsLast == last &&
		sv.turnCache.cachedTurnsActiveID == activeTurnID &&
		sv.turnCache.cachedResourceDiagnosis == diagnosis &&
		sv.turnCache.cachedDisplayTurns != nil {
		return sv.turnCache.cachedDisplayTurns
	}
	items := projectResourceDiagnosticAnswers(sv.projectArtideckReviews(), diagnosis)
	turns := groupAgentDisplayTurns(groupAgentTurnSegments(items, activeTurnID))
	labels := make([]string, len(turns))
	for i, turn := range turns {
		labels[i] = agentDisplayTurnPreviewLabel(turn)
	}
	sv.turnCache.cachedTurnsSeq = sv.contentSeq
	sv.turnCache.cachedTurnsLen = len(sv.items)
	sv.turnCache.cachedTurnsFirst = first
	sv.turnCache.cachedTurnsLast = last
	sv.turnCache.cachedTurnsActiveID = activeTurnID
	sv.turnCache.cachedResourceDiagnosis = diagnosis
	sv.turnCache.cachedDisplayTurns = turns
	sv.turnCache.cachedTurnLabels = labels
	return turns
}

func (sv *agentSessionView) ensureTraceCache(activeTurnID string) {
	if sv == nil {
		return
	}
	first, last := agentItemsBoundary(sv.items)
	if sv.turnCache.cachedTraceSeq == sv.contentSeq &&
		sv.turnCache.cachedTraceLen == len(sv.items) &&
		sv.turnCache.cachedTraceFirst == first &&
		sv.turnCache.cachedTraceLast == last &&
		sv.turnCache.cachedTraceActiveID == activeTurnID &&
		sv.turnCache.cachedTraceStatus == sv.status &&
		sv.turnCache.cachedTraceSummary != nil {
		return
	}
	sv.turnCache.cachedTraceSeq = sv.contentSeq
	sv.turnCache.cachedTraceLen = len(sv.items)
	sv.turnCache.cachedTraceFirst = first
	sv.turnCache.cachedTraceLast = last
	sv.turnCache.cachedTraceActiveID = activeTurnID
	sv.turnCache.cachedTraceStatus = sv.status
	if sv.turnCache.cachedTraceSummary == nil {
		sv.turnCache.cachedTraceSummary = make(map[string]agentTurnTraceSummary, 32)
		sv.turnCache.cachedTraceGroups = make(map[string][]agentTimelineGroup, 32)
	} else {
		clear(sv.turnCache.cachedTraceSummary)
		clear(sv.turnCache.cachedTraceGroups)
	}
}

func (sv *agentSessionView) cachedTraceSummaryFor(traceKey string, seg agentTurnSegment, activeTurnID string) agentTurnTraceSummary {
	if sv == nil || seg.isActive {
		return analyzeAgentTurnTrace(sv, seg)
	}
	sv.ensureTraceCache(activeTurnID)
	if sum, ok := sv.turnCache.cachedTraceSummary[traceKey]; ok {
		return sum
	}
	sum := analyzeAgentTurnTrace(sv, seg)
	if !sum.anyTraceRunning {
		sv.turnCache.cachedTraceSummary[traceKey] = sum
	}
	return sum
}

func (sv *agentSessionView) cachedTimelineGroupsFor(traceKey string, seg agentTurnSegment) []agentTimelineGroup {
	normalize := func(groups []agentTimelineGroup) []agentTimelineGroup {
		if agentSegmentAnswerReady(seg.answerItem) {
			for i := range groups {
				switch groups[i].kind {
				case agentTimelineThinking:
					groups[i].running = false
				case agentTimelineTools:
					stillRunning := false
					for _, it := range groups[i].items {
						if it != nil && it.Kind != "thought" && (!it.Completed || it.Status == "running") {
							stillRunning = true
							break
						}
					}
					groups[i].running = stillRunning
				case agentTimelineSubagents:
					stillRunning := false
					for _, it := range groups[i].items {
						if it != nil && (agentsvc.IsSubagentActiveStatus(it.Status) || !it.Completed) {
							stillRunning = true
							break
						}
					}
					groups[i].running = stillRunning
				}
			}
		}
		return groups
	}
	if sv == nil || seg.isActive {
		return normalize(buildAgentTimelineGroups(seg.traceItems))
	}
	if sv.turnCache.cachedTraceSeq == sv.contentSeq && sv.turnCache.cachedTraceLen == len(sv.items) && sv.turnCache.cachedTraceGroups != nil {
		if cached, ok := sv.turnCache.cachedTraceGroups[traceKey]; ok {
			return cached
		}
	}
	groups := normalize(buildAgentTimelineGroups(seg.traceItems))
	settled := agentSegmentAnswerReady(seg.answerItem)
	if !settled {
		settled = true
		for _, g := range groups {
			if g.running {
				settled = false
				break
			}
		}
	}
	if settled && sv.turnCache.cachedTraceSeq == sv.contentSeq && sv.turnCache.cachedTraceGroups != nil {
		sv.turnCache.cachedTraceGroups[traceKey] = groups
	}
	return groups
}

func analyzeAgentTurnTrace(sv *agentSessionView, seg agentTurnSegment) agentTurnTraceSummary {
	answerReady := agentSegmentAnswerReady(seg.answerItem)
	sum := agentTurnTraceSummary{
		anyTraceRunning: seg.isActive && !answerReady,
	}
	for _, it := range seg.traceItems {
		// Background commands keep running after their turn; they must not keep
		// the whole trace in its live layout once the turn has settled.
		itemRunning := (!it.Completed || it.Status == "running") &&
			!(answerReady && it.Kind == "thought") &&
			!agentItemBackgroundRunning(it)
		if itemRunning {
			sum.anyTraceRunning = true
		}
		if it.DurationMs > 0 {
			sum.traceDurMs += it.DurationMs
		}
		if agentIsToolTraceItem(it) {
			sum.toolCount++
		}
		for _, act := range it.Actions {
			if act.Kind == "read" {
				sum.readCount++
			}
		}
		if it.Kind == "file_change" {
			sum.editCount += len(it.Changes)
		}
		if agentTraceItemHasBody(it) {
			sum.hasExpandableSteps = true
		}
	}
	if sum.traceDurMs <= 0 && !sum.anyTraceRunning && len(seg.traceItems) > 0 && seg.turnID != "" && sv != nil {
		// A steered turn spans several trace segments; its total duration can
		// never stand in for one segment's working time.
		if !seg.isPostAnswerTail && !agentTurnHasMidTurnSteer(sv, seg.turnID) {
			sum.traceDurMs = sv.disclosures.turnDurationMs[seg.turnID]
		}
	}
	sum.show = sum.anyTraceRunning || sum.hasExpandableSteps || sum.traceDurMs > 0
	return sum
}

// codexBackgroundRunningItems lists commands still running after their tool
// step. A settled trace shows them below its summary so they stay visible
// without expanding the whole disclosure.
func agentBackgroundRunningItems(items []*agentRenderItem) []*agentRenderItem {
	var out []*agentRenderItem
	for _, it := range items {
		if it != nil && it.Kind != "subagent" && agentItemBackgroundRunning(it) {
			out = append(out, it)
		}
	}
	return out
}

func agentTurnHasFinalAnswer(sv *agentSessionView, turnID string) bool {
	if sv == nil || turnID == "" {
		return false
	}
	if sv.useMetaCache() {
		sv.ensureTurnMetaCache()
		return sv.turnCache.turnHasFinalCache[turnID]
	}
	for _, it := range sv.items {
		if it != nil && it.TurnID == turnID && it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != "" {
			return true
		}
	}
	return false
}

// codexCollapsedDeliverableItems returns completed deliverable steps that must
// remain directly visible beneath a collapsed "Worked for" summary instead of
// disappearing into the trace disclosure.
func agentCollapsedDeliverableItems(sv *agentSessionView, seg agentTurnSegment) []*agentRenderItem {
	var out []*agentRenderItem
	allowProposedPlan := seg.answerItem == nil && !agentTurnHasFinalAnswer(sv, seg.turnID)
	for _, it := range seg.traceItems {
		if it == nil || agentItemBackgroundRunning(it) {
			continue
		}
		running := !it.Completed || it.Status == "running"
		if running {
			continue
		}
		switch it.Kind {
		case "image_gen":
			if len(it.Media) > 0 || strings.TrimSpace(it.Output) != "" {
				out = append(out, it)
			}
		case "review_exited":
			if agentTraceItemHasBody(it) {
				out = append(out, it)
			}
		case "command":
			if it.Source == "user_shell" || it.Source == "userShell" {
				out = append(out, it)
			}
		case "plan":
			if allowProposedPlan && it.Source == "proposed" && strings.TrimSpace(it.Text) != "" {
				out = append(out, it)
			}
		}
	}
	return out
}

func agentTraceSummaryLabel(tx locales.Messages, items []*agentRenderItem) string {
	readCount, editCount, toolCount := 0, 0, 0
	for _, it := range items {
		if it == nil {
			continue
		}
		if agentIsToolTraceItem(it) {
			toolCount++
		}
		for _, act := range it.Actions {
			if act.Kind == "read" {
				readCount++
			}
		}
		if it.Kind == "file_change" {
			if n := len(it.Changes); n > 0 {
				editCount += n
			} else {
				editCount++
			}
		}
	}
	summary := ""
	switch {
	case readCount > 0 && editCount > 0:
		summary = tx.AgentTraceReadEdited(readCount, editCount)
	case readCount > 0:
		summary = tx.AgentTraceReadOnly(readCount)
	case editCount > 0:
		summary = tx.AgentTraceEditedOnly(editCount)
	}
	if toolCount > 0 {
		if summary != "" {
			summary += " "
		}
		summary += tx.AgentTraceSteps(toolCount)
	}
	return strings.TrimSpace(summary)
}

// buildCodexTimelineGroups groups contiguous thought and tool items between
// commentary/assistant prose into a single collapsible work block (emitting a
// thinking block when no tools occurred in that span), so short intermediate
// thoughts never split a multi-step tool phase into noisy alternating rows.
func buildAgentTimelineGroups(items []*agentRenderItem) []agentTimelineGroup {
	var groups []agentTimelineGroup
	var span []*agentRenderItem
	var subagentSpan []*agentRenderItem
	flushSubagents := func() {
		if len(subagentSpan) == 0 {
			return
		}
		batch := make([]*agentRenderItem, len(subagentSpan))
		copy(batch, subagentSpan)
		running := false
		var minStart, maxEnd, maxDur int64
		for _, it := range batch {
			if agentsvc.IsSubagentActiveStatus(it.Status) || !it.Completed {
				running = true
			}
			if it.StartedAtMs > 0 && (minStart == 0 || it.StartedAtMs < minStart) {
				minStart = it.StartedAtMs
			}
			if it.CompletedAtMs > maxEnd {
				maxEnd = it.CompletedAtMs
			}
			if it.DurationMs > maxDur {
				maxDur = it.DurationMs
			}
		}
		durMs := maxDur
		if minStart > 0 && maxEnd > minStart {
			durMs = maxEnd - minStart
		}
		groups = append(groups, agentTimelineGroup{
			kind:       agentTimelineSubagents,
			key:        agentItemKey(batch[0]),
			items:      batch,
			running:    running,
			durationMs: durMs,
		})
		subagentSpan = subagentSpan[:0]
	}
	flushSpan := func() {
		if len(span) == 0 {
			return
		}
		toolCount := 0
		running := false
		var durationMs int64
		for _, it := range span {
			if it.Kind != "thought" {
				toolCount++
			}
			if !it.Completed || it.Status == "running" {
				running = true
			}
			if it.DurationMs > 0 {
				durationMs += it.DurationMs
			}
		}
		kind := agentTimelineThinking
		if toolCount > 0 {
			kind = agentTimelineTools
		}
		batch := make([]*agentRenderItem, len(span))
		copy(batch, span)
		groups = append(groups, agentTimelineGroup{
			kind:       kind,
			key:        agentItemKey(batch[0]),
			items:      batch,
			running:    running,
			durationMs: durationMs,
		})
		span = span[:0]
	}
	appendText := func(it *agentRenderItem) {
		flushSpan()
		flushSubagents()
		groups = append(groups, agentTimelineGroup{
			kind:       agentTimelineText,
			key:        agentItemKey(it),
			items:      []*agentRenderItem{it},
			running:    !it.Completed || it.Status == "running",
			durationMs: it.DurationMs,
		})
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Kind {
		case "thought":
			if strings.TrimSpace(it.ThoughtSummary) == "" && strings.TrimSpace(it.ThoughtText) == "" {
				continue
			}
			flushSubagents()
			span = append(span, it)
		case "commentary", "assistant":
			if strings.TrimSpace(it.Text) == "" {
				continue
			}
			appendText(it)
		case "subagent":
			flushSpan()
			subagentSpan = append(subagentSpan, it)
		case "scheduler_event":
			if isSuppressedGoalTimelineEvent(it) {
				continue
			}
			flushSpan()
			flushSubagents()
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineSchedulerEvent,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    false,
				durationMs: it.DurationMs,
			})
		case agentsvc.TurnItemKindExtensionArtifact, agentsvc.TurnItemKindExtensionEvent:
			flushSpan()
			flushSubagents()
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineSchedulerEvent,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    false,
				durationMs: it.DurationMs,
			})
		case "user_input", "userInput":
			// The answered question card is the canonical representation; the
			// raw tool item may contain a secret answer and must never render.
			continue
		default:
			if agentIsToolTraceItem(it) {
				flushSubagents()
				span = append(span, it)
			} else if strings.TrimSpace(it.Text) != "" {
				appendText(it)
			}
		}
	}
	flushSpan()
	flushSubagents()
	// Thinking can only be live at the head of the turn, and only a later step
	// that has itself finished proves the model moved past it. At that point a
	// still-running thought means its item_completed notification was lost, so
	// the row must not keep spinning mid-timeline. A tool that is still running
	// inside such a group keeps its own live state.
	completedLater := func(from int) bool {
		for j := from + 1; j < len(groups); j++ {
			done := true
			for _, it := range groups[j].items {
				if !it.Completed || it.Status == "running" {
					done = false
					break
				}
			}
			if done {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(groups)-1; i++ {
		if !groups[i].running || !completedLater(i) {
			continue
		}
		liveTool := false
		for _, it := range groups[i].items {
			if it.Kind == "thought" {
				continue
			}
			if !it.Completed || it.Status == "running" {
				liveTool = true
				break
			}
		}
		if !liveTool {
			groups[i].running = false
		}
	}
	return groups
}

func (sv *agentSessionView) timelineGroupState(key string) *agentTimelineGroupState {
	if sv.disclosures.timelineGroups == nil {
		sv.disclosures.timelineGroups = make(map[string]*agentTimelineGroupState)
	}
	gs := sv.disclosures.timelineGroups[key]
	if gs == nil {
		gs = &agentTimelineGroupState{}
		sv.disclosures.timelineGroups[key] = gs
	}
	return gs
}

func agentResolveGroupExpanded(gs *agentTimelineGroupState, forceOpen bool) bool {
	if gs != nil && gs.override != 0 {
		return gs.override > 0
	}
	return forceOpen
}

func agentThoughtGroupBody(items []*agentRenderItem) string {
	var b strings.Builder
	for _, it := range items {
		if it == nil {
			continue
		}
		sum := strings.TrimSpace(it.ThoughtSummary)
		txt := strings.TrimSpace(it.ThoughtText)
		body := txt
		if body == "" {
			body = sum
		} else if sum != "" && sum != txt && !strings.Contains(txt, sum) {
			body = sum + "\n\n" + txt
		}
		if body == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(body)
	}
	return b.String()
}
