package main

import (
	"cmp"
	"kong/internal/agentproto"
	approvalsui "kong/internal/ui/chat/approvals"
	toolcards "kong/internal/ui/chat/toolcards"
	extensionsui "kong/internal/ui/extensions"
	"kong/locales"
	"slices"
	"strings"
)

func (sv *agentSessionView) cachedDisplayTurnsFor(activeTurnID string, resource *agentproto.ResourceProtection) [][]agentTurnSegment {
	if sv == nil {
		return nil
	}
	diagnosis := currentAgentResourceDiagnosis(resource)
	first, last := agentItemsBoundary(sv.items)
	answeredLen := len(sv.disclosures.answeredUserInputs)
	if sv.turnCache.cachedTurnsSeq == sv.contentSeq &&
		sv.turnCache.cachedTurnsLen == len(sv.items) &&
		sv.turnCache.cachedTurnsFirst == first &&
		sv.turnCache.cachedTurnsLast == last &&
		sv.turnCache.cachedTurnsActiveID == activeTurnID &&
		sv.turnCache.cachedTurnsAnsweredLen == answeredLen &&
		sv.turnCache.cachedResourceDiagnosis == diagnosis &&
		sv.turnCache.cachedDisplayTurns != nil {
		return sv.turnCache.cachedDisplayTurns
	}
	items := sv.projectAnsweredUserInputs(projectResourceDiagnosticAnswers(sv.projectArtideckReviews(), diagnosis))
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
	sv.turnCache.cachedTurnsAnsweredLen = answeredLen
	sv.turnCache.cachedResourceDiagnosis = diagnosis
	sv.turnCache.cachedDisplayTurns = turns
	sv.turnCache.cachedTurnLabels = labels
	return turns
}

func (sv *agentSessionView) projectAnsweredUserInputs(items []*agentRenderItem) []*agentRenderItem {
	if sv == nil || len(sv.disclosures.answeredUserInputs) == 0 || len(items) == 0 {
		return items
	}
	existingIDs := make(map[string]bool)
	presentTurnIDs := make(map[string]bool)
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.TurnID != "" {
			presentTurnIDs[it.TurnID] = true
		}
		if it.Kind == agentproto.TurnItemKindAnsweredInput {
			markAnsweredInputItemSeen(existingIDs, it)
		}
	}
	type pendingRec struct {
		id  string
		rec agentAnsweredUserInput
	}
	var missing []pendingRec
	for id, rec := range sv.disclosures.answeredUserInputs {
		if existingIDs[id] || rec.TurnID == "" || !presentTurnIDs[rec.TurnID] || len(rec.Questions) == 0 {
			continue
		}
		missing = append(missing, pendingRec{id: id, rec: rec})
	}
	if len(missing) == 0 {
		return items
	}
	slices.SortStableFunc(missing, func(a, b pendingRec) int {
		if !a.rec.At.Equal(b.rec.At) {
			if a.rec.At.Before(b.rec.At) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.id, b.id)
	})

	out := slices.Clone(items)
	for _, entry := range missing {
		rec := entry.rec
		qsCopy, masked := approvalsui.MaskAnsweredUserInput(rec.Questions, rec.Answers)
		var atMs int64
		if !rec.At.IsZero() {
			atMs = rec.At.UnixMilli()
		}
		synth := &agentRenderItem{
			ID:            agentproto.AnsweredInputTurnItemID(entry.id),
			TurnID:        rec.TurnID,
			Kind:          agentproto.TurnItemKindAnsweredInput,
			Status:        "completed",
			StartedAtMs:   atMs,
			CompletedAtMs: atMs,
			Completed:     true,
			AnsweredInput: &agentproto.AnsweredInputRecord{
				ID:        entry.id,
				TurnID:    rec.TurnID,
				ItemID:    rec.ItemID,
				AtMs:      atMs,
				Questions: qsCopy,
				Answers:   masked,
			},
		}
		out = insertProjectedAnsweredInputItem(out, synth, rec)
	}
	return out
}

func insertProjectedAnsweredInputItem(items []*agentRenderItem, synth *agentRenderItem, rec agentAnsweredUserInput) []*agentRenderItem {
	start, end := -1, -1
	for i, it := range items {
		if it != nil && it.TurnID == rec.TurnID {
			if start < 0 {
				start = i
			}
			end = i + 1
		}
	}
	if start < 0 {
		return append(items, synth)
	}
	insertFloor := start
	for insertFloor < end && items[insertFloor] != nil && items[insertFloor].Kind == "user" {
		insertFloor++
	}
	insIdx := -1
	if rec.ItemID != "" {
		for i := start; i < end; i++ {
			if items[i] != nil && items[i].ID == rec.ItemID {
				insIdx = max(insertFloor, i+1)
				break
			}
		}
	}
	if insIdx < 0 && !rec.At.IsZero() {
		if atMs := rec.At.UnixMilli(); atMs > 0 {
			for i := insertFloor; i < end; i++ {
				it := items[i]
				if it == nil {
					continue
				}
				itemTS := it.CompletedAtMs
				if itemTS <= 0 {
					itemTS = it.StartedAtMs
				}
				if itemTS > 0 && itemTS > atMs {
					insIdx = i
					break
				}
			}
		}
	}
	if insIdx < 0 {
		insIdx = end
		for i := insertFloor; i < end; i++ {
			it := items[i]
			if it != nil && it.Kind == "assistant" && it.Phase != "commentary" {
				insIdx = i
				break
			}
		}
	}
	return slices.Insert(items, insIdx, synth)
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
						if it != nil && it.Kind != "thought" && !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") {
							stillRunning = true
							break
						}
					}
					groups[i].running = stillRunning
				case agentTimelineSubagents:
					stillRunning := false
					for _, it := range groups[i].items {
						if it != nil && (agentproto.IsSubagentActiveStatus(it.Status) || !it.Completed) {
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
			!(it.Kind == "plan" && it.Source != "proposed") &&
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

func agentSubTurnHasFinalAnswer(sv *agentSessionView, turnID string, planItem *agentRenderItem) bool {
	if sv == nil || planItem == nil {
		return false
	}
	planIdx := -1
	for i, it := range sv.items {
		if it == planItem {
			planIdx = i
			break
		}
		if planIdx < 0 && planItem.ID != "" && it != nil && it.ID == planItem.ID {
			planIdx = i
		}
	}
	if planIdx < 0 {
		return false
	}
	isFinalAssistant := func(it *agentRenderItem) bool {
		return (turnID == "" || it.TurnID == turnID) &&
			it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != ""
	}
	for i := planIdx - 1; i >= 0; i-- {
		it := sv.items[i]
		if it == nil {
			continue
		}
		if it.Kind == "user" || (turnID != "" && it.TurnID != "" && it.TurnID != turnID) {
			break
		}
		if isFinalAssistant(it) {
			return true
		}
	}
	for i := planIdx + 1; i < len(sv.items); i++ {
		it := sv.items[i]
		if it == nil {
			continue
		}
		if it.Kind == "user" || (turnID != "" && it.TurnID != "" && it.TurnID != turnID) {
			break
		}
		if isFinalAssistant(it) {
			return true
		}
	}
	return false
}

func agentGroupCollapsedDeliverableItems(items []*agentRenderItem) []*agentRenderItem {
	var out []*agentRenderItem
	for _, it := range items {
		if it == nil || agentItemBackgroundRunning(it) {
			continue
		}
		if !it.Completed || it.Status == "running" {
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
		}
	}
	return out
}

// codexCollapsedDeliverableItems returns completed deliverable steps that must
// remain directly visible beneath a collapsed "Worked for" summary instead of
// disappearing into the trace disclosure.
func agentCollapsedDeliverableItems(sv *agentSessionView, seg agentTurnSegment) []*agentRenderItem {
	var out []*agentRenderItem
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
			if seg.answerItem == nil && !seg.isPostAnswerTail && it.Source == "proposed" &&
				strings.TrimSpace(it.Text) != "" && !agentSubTurnHasFinalAnswer(sv, seg.turnID, it) {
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
	var coveredAskItemIDs map[string]bool
	for _, it := range items {
		if it == nil || it.Kind != agentproto.TurnItemKindAnsweredInput || it.AnsweredInput == nil {
			continue
		}
		if coveredAskItemIDs == nil {
			coveredAskItemIDs = make(map[string]bool, 4)
		}
		if it.AnsweredInput.ItemID != "" {
			coveredAskItemIDs[it.AnsweredInput.ItemID] = true
		}
		if it.AnsweredInput.ID != "" {
			coveredAskItemIDs[it.AnsweredInput.ID] = true
		}
	}
	var groups []agentTimelineGroup
	var span []*agentRenderItem
	var subagentSpan []*agentRenderItem
	flushSubagents := func() {
		if len(subagentSpan) == 0 {
			return
		}
		groups = append(groups, buildTimelineSubagentGroup(subagentSpan))
		subagentSpan = subagentSpan[:0]
	}
	flushSpan := func() {
		if len(span) == 0 {
			return
		}
		groups = append(groups, buildTimelineWorkGroup(span))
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
			if toolcards.IsSuppressedGoalTimelineEvent(toToolCardItem(it)) {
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
		case agentproto.TurnItemKindExtensionArtifact, agentproto.TurnItemKindExtensionEvent:
			flushSpan()
			flushSubagents()
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineSchedulerEvent,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    false,
				durationMs: it.DurationMs,
			})
		case agentproto.TurnItemKindAnsweredInput:
			if it.AnsweredInput == nil || len(it.AnsweredInput.Questions) == 0 {
				continue
			}
			flushSpan()
			flushSubagents()
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineAnsweredInput,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    false,
				durationMs: it.DurationMs,
			})
		case "plan":
			if strings.TrimSpace(it.Text) == "" && !it.detailMeta.DetailTruncated {
				continue
			}
			flushSpan()
			flushSubagents()
			planRunning := it.Source == "proposed" && (!it.Completed || it.Status == "running")
			groups = append(groups, agentTimelineGroup{
				kind:       agentTimelineTools,
				key:        agentItemKey(it),
				items:      []*agentRenderItem{it},
				running:    planRunning,
				durationMs: it.DurationMs,
			})
		case "user_input", "userInput":
			// The answered question card is the canonical representation; the
			// raw tool item may contain a secret answer and must never render.
			continue
		default:
			if it.Kind == "mcp_tool" && strings.EqualFold(strings.TrimSpace(it.ToolName), "AskUserQuestion") &&
				it.ID != "" && coveredAskItemIDs[it.ID] {
				continue
			}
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
	settleSupersededThinkingGroups(groups)
	return groups
}

func buildTimelineSubagentGroup(subagentSpan []*agentRenderItem) agentTimelineGroup {
	batch := make([]*agentRenderItem, len(subagentSpan))
	copy(batch, subagentSpan)
	running := false
	var minStart, maxEnd, maxDur int64
	for _, it := range batch {
		if agentproto.IsSubagentActiveStatus(it.Status) || !it.Completed {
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
	return agentTimelineGroup{
		kind:       agentTimelineSubagents,
		key:        agentItemKey(batch[0]),
		items:      batch,
		running:    running,
		durationMs: durMs,
	}
}

func buildTimelineWorkGroup(span []*agentRenderItem) agentTimelineGroup {
	toolCount := 0
	running := false
	var durationMs int64
	for _, it := range span {
		if it.Kind != "thought" {
			toolCount++
		}
		if !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") {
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
	return agentTimelineGroup{
		kind:       kind,
		key:        agentItemKey(batch[0]),
		items:      batch,
		running:    running,
		durationMs: durationMs,
	}
}

func settleSupersededThinkingGroups(groups []agentTimelineGroup) {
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
			if it.Kind == "thought" || (it.Kind == "plan" && it.Source != "proposed") {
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

// Keep legacy links as display data. The provider's transcript is also used for
// copying, rewinding and exporting, and must retain the original message.
type artideckMessageLinks struct {
	text  string
	cards []*agentRenderItem
}

func (item *agentRenderItem) legacyReviewCards() []*agentRenderItem {
	if item.Kind != "assistant" || !item.Completed || !strings.Contains(item.Text, ":273") {
		return nil
	}
	if item.reviewLinks != nil && item.reviewLinks.text == item.Text {
		return item.reviewLinks.cards
	}
	links := &artideckMessageLinks{text: item.Text}
	item.reviewLinks = links
	for _, card := range extensionsui.ExtractLegacyReviewCards(item.Text) {
		c := card
		links.cards = append(links.cards, &agentRenderItem{
			ID: "artitem-" + c.ID, Kind: agentproto.TurnItemKindExtensionArtifact,
			TurnID: item.TurnID, Completed: true, Status: "completed",
			CompletedAtMs: item.CompletedAtMs,
			ArtifactCard:  &c,
		})
	}
	return links.cards
}

func (sv *agentSessionView) artideckReviewItem(kind, slug string) *agentRenderItem {
	return sv.artideckReviewItems[kind+"/"+slug]
}

// Older transcripts can contain both a Hub URL and a named CLI card. A
// later receipt may be the first record that relates those two identifiers.
func artideckReviewAliases(items []*agentRenderItem) map[string]string {
	var aliases map[string]string
	for _, item := range items {
		if item == nil {
			continue
		}
		card := item.ArtifactCard
		if card == nil && item.ExtensionEvent != nil {
			card = item.ExtensionEvent.Artifact
		}
		if card == nil || card.OpaqueID == "" || !extensionsui.IsInlineArtideckArtifact(card) {
			continue
		}
		if aliases == nil {
			aliases = make(map[string]string)
		}
		aliases[card.Kind+"/"+card.OpaqueID] = card.Kind + "/" + card.Slug
	}
	return aliases
}

// Build once with the display-turn cache. One slot per artifact preserves its
// first chronological position even when a later turn announces an update.
func (sv *agentSessionView) projectArtideckReviews() []*agentRenderItem {
	sv.latestArtideckReview = nil
	clear(sv.artideckReviewItems)
	var out []*agentRenderItem
	type candidate struct {
		slot *agentRenderItem
		at   int64
		row  int
	}
	var candidates []candidate
	lastUserRow := -1
	var lastUserAtMs int64
	var aliases map[string]string
	find := func(card *agentproto.ArtifactCardMeta) *agentRenderItem {
		path := card.Kind + "/" + card.Slug
		if canonical := aliases[path]; canonical != "" {
			path = canonical
		}
		return sv.artideckReviewItems[path]
	}
	index := func(slot *agentRenderItem, card *agentproto.ArtifactCardMeta) {
		path := card.Kind + "/" + card.Slug
		sv.artideckReviewItems[path] = slot
		if canonical := aliases[path]; canonical != "" {
			sv.artideckReviewItems[canonical] = slot
		}
		if card.OpaqueID != "" {
			sv.artideckReviewItems[card.Kind+"/"+card.OpaqueID] = slot
		}
	}
	add := func(item *agentRenderItem, legacy bool, row int) {
		card := item.ArtifactCard
		slot := find(card)
		if slot == nil {
			projected := *item
			slot = &projected
			out = append(out, slot)
		} else if !legacy {
			slot.ArtifactCard = card
			slot.Text, slot.Status = item.Text, item.Status
		}
		index(slot, card)
		at := max(card.UpdatedAtMs, card.CreatedAtMs, item.CompletedAtMs)
		candidates = append(candidates, candidate{slot, at, row})
	}
	for i, it := range sv.items {
		if it == nil {
			if out != nil {
				out = append(out, it)
			}
			continue
		}
		if it.Kind == "user" {
			lastUserRow, lastUserAtMs = i, max(it.SentAtMs, it.StartedAtMs)
		}
		legacy := it.legacyReviewCards()
		structured := it.Kind == agentproto.TurnItemKindExtensionArtifact && extensionsui.IsInlineArtideckArtifact(it.ArtifactCard)
		suppressedComment := it.ExtensionEvent != nil &&
			(agentproto.IsArtideckPluginID(it.ExtensionEvent.PluginID) || strings.TrimSpace(it.ExtensionEvent.PluginID) == "") &&
			it.ExtensionEvent.EventType == "ryugi-comments"
		if out == nil {
			if !structured && len(legacy) == 0 && !suppressedComment {
				continue
			}
			out = make([]*agentRenderItem, i, len(sv.items)+len(legacy))
			copy(out, sv.items[:i])
			aliases = artideckReviewAliases(sv.items)
			if sv.artideckReviewItems == nil {
				sv.artideckReviewItems = make(map[string]*agentRenderItem)
			}
		}
		if suppressedComment {
			continue
		}
		if structured {
			add(it, false, i)
			continue
		}
		if ev := it.ExtensionEvent; ev != nil && extensionsui.IsInlineArtideckArtifact(ev.Artifact) {
			if slot := find(ev.Artifact); slot != nil {
				if updated, handled := extensionsui.MergeArtideckReviewEvent(slot.ArtifactCard, ev); handled {
					if updated != nil {
						slot.ArtifactCard = updated
					}
					index(slot, ev.Artifact)
					if ev.Withdrawal != nil && slot.ArtifactCard.Feedback == nil && slot.ArtifactCard.UpdatedAtMs == ev.Artifact.UpdatedAtMs {
						candidates = append(candidates, candidate{slot, ev.Artifact.UpdatedAtMs, i})
					}
					continue
				}
			}
		}
		out = append(out, it)
		for _, card := range legacy {
			add(card, true, i)
		}
	}
	var latestAtMs int64
	for _, c := range candidates {
		if c.row < lastUserRow && (lastUserAtMs == 0 || c.at <= lastUserAtMs) {
			continue
		}
		switch c.slot.ArtifactCard.Status {
		case "", "ready", "review_requested", "commented":
			if c.at == 0 || c.at >= latestAtMs {
				sv.latestArtideckReview, latestAtMs = c.slot, c.at
			}
		}
	}
	if out == nil {
		return sv.items
	}
	return out
}
