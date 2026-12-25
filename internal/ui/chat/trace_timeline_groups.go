package chat

import (
	"cmp"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	approvalsui "kong/internal/ui/chat/approvals"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/locales"
	"slices"
	"strings"
)

func (sv *SessionView) CachedDisplayTurnsFor(activeTurnID string, resource *agentproto.ResourceProtection) [][]AgentTurnSegment {
	if sv == nil {
		return nil
	}
	diagnosis := currentAgentResourceDiagnosis(resource)
	first, last := agentItemsBoundary(sv.Items)
	answeredLen := len(sv.Disclosures.AnsweredUserInputs)
	if sv.TurnCache.CachedTurnsSeq == sv.ContentSeq &&
		sv.TurnCache.CachedTurnsLen == len(sv.Items) &&
		sv.TurnCache.CachedTurnsFirst == first &&
		sv.TurnCache.CachedTurnsLast == last &&
		sv.TurnCache.CachedTurnsActiveID == activeTurnID &&
		sv.TurnCache.CachedTurnsAnsweredLen == answeredLen &&
		sv.TurnCache.CachedResourceDiagnosis == diagnosis &&
		sv.TurnCache.CachedDisplayTurns != nil {
		return sv.TurnCache.CachedDisplayTurns
	}
	items := filterProviderRetryNotices(ProjectResourceDiagnosticAnswers(sv.Items, diagnosis))
	items = sv.projectAnsweredUserInputs(items)
	items = projectBotTurns(items, activeTurnID)
	turns := GroupAgentDisplayTurns(GroupAgentTurnSegments(items, activeTurnID))
	labels := make([]string, len(turns))
	for i, turn := range turns {
		labels[i] = AgentDisplayTurnPreviewLabel(turn)
	}
	sv.TurnCache.CachedTurnsSeq = sv.ContentSeq
	sv.TurnCache.CachedTurnsLen = len(sv.Items)
	sv.TurnCache.CachedTurnsFirst = first
	sv.TurnCache.CachedTurnsLast = last
	sv.TurnCache.CachedTurnsActiveID = activeTurnID
	sv.TurnCache.CachedTurnsAnsweredLen = answeredLen
	sv.TurnCache.CachedResourceDiagnosis = diagnosis
	sv.TurnCache.CachedDisplayTurns = turns
	sv.TurnCache.CachedTurnLabels = labels
	return turns
}

func filterProviderRetryNotices(items []*AgentRenderItem) []*AgentRenderItem {
	if len(items) == 0 {
		return items
	}
	out := make([]*AgentRenderItem, 0, len(items))
	for _, it := range items {
		if it != nil && it.Kind == agentproto.TurnItemKindNotification && it.Source == agentproto.TurnItemSourceProviderRetry {
			continue
		}
		out = append(out, it)
	}
	return out
}

func (sv *SessionView) projectAnsweredUserInputs(items []*AgentRenderItem) []*AgentRenderItem {
	if sv == nil || len(sv.Disclosures.AnsweredUserInputs) == 0 || len(items) == 0 {
		return items
	}
	existingIDs := make(map[string]bool)
	presentTurnIDs := make(map[string]bool)
	itemTurnByID := make(map[string]string)
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.TurnID != "" {
			presentTurnIDs[it.TurnID] = true
			if it.ID != "" {
				itemTurnByID[it.ID] = it.TurnID
			}
		}
		if it.Kind == agentproto.TurnItemKindAnsweredInput {
			markAnsweredInputItemSeen(existingIDs, it)
		}
	}
	type pendingRec struct {
		Id  string
		rec AgentAnsweredUserInput
	}
	var missing []pendingRec
	for id, rec := range sv.Disclosures.AnsweredUserInputs {
		if existingIDs[id] || len(rec.Questions) == 0 {
			continue
		}
		if rec.TurnID == "" && rec.ItemID != "" {
			rec.TurnID = itemTurnByID[rec.ItemID]
		}
		if rec.TurnID == "" || !presentTurnIDs[rec.TurnID] {
			continue
		}
		missing = append(missing, pendingRec{Id: id, rec: rec})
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
		return cmp.Compare(a.Id, b.Id)
	})

	out := slices.Clone(items)
	for _, entry := range missing {
		rec := entry.rec
		qsCopy, masked := approvalsui.MaskAnsweredUserInput(rec.Questions, rec.Answers)
		var atMs int64
		if !rec.At.IsZero() {
			atMs = rec.At.UnixMilli()
		}
		synth := &AgentRenderItem{
			ID:            agentproto.AnsweredInputTurnItemID(entry.Id),
			TurnID:        rec.TurnID,
			Kind:          agentproto.TurnItemKindAnsweredInput,
			Status:        "completed",
			StartedAtMs:   atMs,
			CompletedAtMs: atMs,
			Completed:     true,
			AnsweredInput: &agentproto.AnsweredInputRecord{
				ID:                entry.Id,
				TurnID:            rec.TurnID,
				ItemID:            rec.ItemID,
				AtMs:              atMs,
				Questions:         qsCopy,
				Answers:           masked,
				ExtensionOverlays: agentproto.CloneOverlayMap(rec.ExtensionOverlays),
			},
			ExtensionOverlays: agentproto.CloneOverlayMap(rec.ExtensionOverlays),
		}
		out = insertProjectedAnsweredInputItem(out, synth, rec)
	}
	return out
}

func insertProjectedAnsweredInputItem(items []*AgentRenderItem, synth *AgentRenderItem, rec AgentAnsweredUserInput) []*AgentRenderItem {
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

func (sv *SessionView) ensureTraceCache(activeTurnID string) {
	if sv == nil {
		return
	}
	first, last := agentItemsBoundary(sv.Items)
	if sv.TurnCache.CachedTraceSeq == sv.ContentSeq &&
		sv.TurnCache.CachedTraceLen == len(sv.Items) &&
		sv.TurnCache.CachedTraceFirst == first &&
		sv.TurnCache.CachedTraceLast == last &&
		sv.TurnCache.CachedTraceActiveID == activeTurnID &&
		sv.TurnCache.CachedTraceStatus == sv.Status &&
		sv.TurnCache.CachedTraceSummary != nil {
		return
	}
	sv.TurnCache.CachedTraceSeq = sv.ContentSeq
	sv.TurnCache.CachedTraceLen = len(sv.Items)
	sv.TurnCache.CachedTraceFirst = first
	sv.TurnCache.CachedTraceLast = last
	sv.TurnCache.CachedTraceActiveID = activeTurnID
	sv.TurnCache.CachedTraceStatus = sv.Status
	if sv.TurnCache.CachedTraceSummary == nil {
		sv.TurnCache.CachedTraceSummary = make(map[string]AgentTurnTraceSummary, 32)
		sv.TurnCache.CachedTraceGroups = make(map[string][]AgentTimelineGroup, 32)
	} else {
		clear(sv.TurnCache.CachedTraceSummary)
		clear(sv.TurnCache.CachedTraceGroups)
	}
}

func (sv *SessionView) cachedTraceSummaryFor(traceKey string, seg AgentTurnSegment, activeTurnID string) AgentTurnTraceSummary {
	if sv == nil || seg.IsActive {
		return AnalyzeAgentTurnTrace(sv, seg)
	}
	sv.ensureTraceCache(activeTurnID)
	if sum, ok := sv.TurnCache.CachedTraceSummary[traceKey]; ok {
		return sum
	}
	sum := AnalyzeAgentTurnTrace(sv, seg)
	if !sum.AnyTraceRunning {
		sv.TurnCache.CachedTraceSummary[traceKey] = sum
	}
	return sum
}

func (sv *SessionView) cachedTimelineGroupsFor(traceKey string, seg AgentTurnSegment) []AgentTimelineGroup {
	normalize := func(groups []AgentTimelineGroup) []AgentTimelineGroup {
		if agentSegmentAnswerReady(seg.AnswerItem) {
			for i := range groups {
				switch groups[i].Kind {
				case AgentTimelineThinking:
					groups[i].Running = false
				case AgentTimelineTools:
					stillRunning := false
					for _, it := range groups[i].Items {
						if it != nil && it.Kind != "thought" && !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") {
							stillRunning = true
							break
						}
					}
					groups[i].Running = stillRunning
				case agentTimelineSubagents:
					stillRunning := false
					for _, it := range groups[i].Items {
						if it != nil && (agentproto.IsSubagentActiveStatus(it.Status) || !it.Completed) {
							stillRunning = true
							break
						}
					}
					groups[i].Running = stillRunning
				}
			}
		}
		return groups
	}
	if sv == nil || seg.IsActive {
		return normalize(BuildAgentTimelineGroups(seg.TraceItems))
	}
	if sv.TurnCache.CachedTraceSeq == sv.ContentSeq && sv.TurnCache.CachedTraceLen == len(sv.Items) && sv.TurnCache.CachedTraceGroups != nil {
		if cached, ok := sv.TurnCache.CachedTraceGroups[traceKey]; ok {
			return cached
		}
	}
	groups := normalize(BuildAgentTimelineGroups(seg.TraceItems))
	settled := agentSegmentAnswerReady(seg.AnswerItem)
	if !settled {
		settled = true
		for _, g := range groups {
			if g.Running {
				settled = false
				break
			}
		}
	}
	if settled && sv.TurnCache.CachedTraceSeq == sv.ContentSeq && sv.TurnCache.CachedTraceGroups != nil {
		sv.TurnCache.CachedTraceGroups[traceKey] = groups
	}
	return groups
}

func AnalyzeAgentTurnTrace(sv *SessionView, seg AgentTurnSegment) AgentTurnTraceSummary {
	answerReady := agentSegmentAnswerReady(seg.AnswerItem)
	sum := AgentTurnTraceSummary{
		AnyTraceRunning: seg.IsActive && !answerReady,
	}
	for _, it := range seg.TraceItems {
		// Background commands keep running after their turn; they must not keep
		// the whole trace in its live layout once the turn has settled.
		itemRunning := (!it.Completed || it.Status == "running") &&
			!(it.Kind == "plan" && it.Source != "proposed") &&
			!(answerReady && it.Kind == "thought") &&
			!agentchat.ItemBackgroundRunning(it)
		if itemRunning {
			sum.AnyTraceRunning = true
		}
		if it.DurationMs > 0 {
			sum.TraceDurMs += it.DurationMs
		}
		if agentIsToolTraceItem(it) {
			sum.ToolCount++
		}
		if it.Kind == "compaction" {
			sum.CompactionCount++
		}
		if it.Kind == "hook" && agentHookWorthShowing(it) {
			sum.FailedHookCount++
		}
		for _, act := range it.Actions {
			if act.Kind == "read" {
				sum.ReadCount++
			}
		}
		if it.Kind == "file_change" {
			sum.EditCount += len(it.Changes)
		}
		if agentTraceItemHasBody(it) {
			sum.HasExpandableSteps = true
		}
	}
	if !sum.AnyTraceRunning && len(seg.TraceItems) > 0 && seg.TurnID != "" && sv != nil {
		sum.TraceDurMs = agentSettledTraceMs(sv, seg, sum.TraceDurMs)
	}
	sum.Show = sum.AnyTraceRunning || sum.HasExpandableSteps || sum.TraceDurMs > 0
	return sum
}

// agentSettledTraceMs is how long a settled stretch of work took, by the
// wall clock as T3 Code counts it (MessagesTimeline.logic.ts): the turn's
// first work shows the whole turn's time, steers included, and work after a
// steer or an answer runs from that point to its last step or answer
// (agentTurnRestartMs). Adding up step durations would leave out the model's
// thinking between steps, so it is only the fallback when the items carry no
// times.
func agentSettledTraceMs(sv *SessionView, seg AgentTurnSegment, stepSumMs int64) int64 {
	var startMs, endMs int64
	for _, it := range seg.TraceItems {
		if it == nil {
			continue
		}
		ts := it.StartedAtMs
		if ts <= 0 {
			ts = it.SentAtMs
		}
		if ts > 0 && (startMs == 0 || ts < startMs) {
			startMs = ts
		}
		endMs = max(endMs, it.CompletedAtMs)
	}
	if seg.AnswerItem != nil {
		endMs = max(endMs, seg.AnswerItem.CompletedAtMs)
	}
	if startMs > 0 {
		if restart := agentTurnRestartBeforeMs(sv, seg.TurnID, startMs); restart > 0 {
			if endMs > restart {
				return endMs - restart
			}
			return stepSumMs
		}
		if !seg.IsPostAnswerTail {
			if ms := AgentSingleTurnWorkedMs(sv, seg.TurnID); ms > 0 {
				return ms
			}
		}
		if endMs > startMs {
			return endMs - startMs
		}
		return stepSumMs
	}
	// Without times only the turn's first work can be placed: it shows the
	// whole turn, as with times.
	first := seg.AnswerItem
	if len(seg.TraceItems) > 0 {
		first = seg.TraceItems[0]
	}
	if !seg.IsPostAnswerTail && !agentTurnProducedBefore(sv, seg.TurnID, first) {
		if ms := AgentSingleTurnWorkedMs(sv, seg.TurnID); ms > 0 {
			return ms
		}
	}
	return stepSumMs
}

// codexBackgroundRunningItems lists commands still running after their tool
// step. A settled trace shows them below its summary so they stay visible
// without expanding the whole disclosure.
func agentBackgroundRunningItems(items []*AgentRenderItem) []*AgentRenderItem {
	var out []*AgentRenderItem
	for _, it := range items {
		if it != nil && it.Kind != "subagent" && agentchat.ItemBackgroundRunning(it) {
			out = append(out, it)
		}
	}
	return out
}

func agentSubTurnHasFinalAnswer(sv *SessionView, turnID string, planItem *AgentRenderItem) bool {
	if sv == nil || planItem == nil {
		return false
	}
	planIdx := -1
	for i, it := range sv.Items {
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
	isFinalAssistant := func(it *AgentRenderItem) bool {
		return (turnID == "" || it.TurnID == turnID) &&
			it.Kind == "assistant" && it.Phase != "commentary" && strings.TrimSpace(it.Text) != ""
	}
	for i := planIdx - 1; i >= 0; i-- {
		it := sv.Items[i]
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
	for i := planIdx + 1; i < len(sv.Items); i++ {
		it := sv.Items[i]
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

func agentGroupCollapsedDeliverableItems(items []*AgentRenderItem) []*AgentRenderItem {
	var out []*AgentRenderItem
	for _, it := range items {
		if it == nil || agentchat.ItemBackgroundRunning(it) {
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
		case "mcp_tool":
			if _, ok := agentVisualToolRef(it); ok {
				out = append(out, it)
			} else if agentMcpAppItem(it) != nil {
				out = append(out, it)
			}
		}
	}
	return out
}

// codexCollapsedDeliverableItems returns completed deliverable steps that must
// remain directly visible beneath a collapsed "Worked for" summary instead of
// disappearing into the trace disclosure.
func agentCollapsedDeliverableItems(sv *SessionView, seg AgentTurnSegment) []*AgentRenderItem {
	var out []*AgentRenderItem
	for _, it := range seg.TraceItems {
		if it == nil || agentchat.ItemBackgroundRunning(it) {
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
		case "mcp_tool":
			if _, ok := agentVisualToolRef(it); ok {
				out = append(out, it)
			} else if agentMcpAppItem(it) != nil {
				out = append(out, it)
			}
		case "plan":
			if seg.AnswerItem == nil && !seg.IsPostAnswerTail && it.Source == "proposed" &&
				strings.TrimSpace(it.Text) != "" && !agentSubTurnHasFinalAnswer(sv, seg.TurnID, it) {
				out = append(out, it)
			}
		}
	}
	return out
}

func agentTraceSummaryLabel(tx locales.Messages, items []*AgentRenderItem) string {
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
func BuildAgentTimelineGroups(items []*AgentRenderItem) []AgentTimelineGroup {
	var coveredAskItemIDs map[string]bool
	texts := 0
	for _, it := range items {
		if it != nil && (it.Kind == "commentary" || it.Kind == "assistant") {
			texts++
		}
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
	if len(items) == 0 {
		return nil
	}
	groups := make([]AgentTimelineGroup, 0, 2*texts+1) // each text, and the work around it
	var span []*AgentRenderItem
	var subagentSpan []*AgentRenderItem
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
	appendText := func(it *AgentRenderItem) {
		flushSpan()
		flushSubagents()
		groups = append(groups, AgentTimelineGroup{
			Kind:       AgentTimelineText,
			Key:        agentchat.ItemKey(it),
			Items:      []*AgentRenderItem{it},
			Running:    !it.Completed || it.Status == "running",
			DurationMs: it.DurationMs,
		})
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Kind {
		case "thought":
			if !agentThoughtHasRenderableContent(it) {
				continue
			}
			flushSubagents()
			span = append(span, it)
		case "compaction":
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
			if toolcards.IsSuppressedGoalTimelineEvent(ToToolCardItem(it)) {
				continue
			}
			flushSpan()
			flushSubagents()
			groups = append(groups, AgentTimelineGroup{
				Kind:       AgentTimelineSchedulerEvent,
				Key:        agentchat.ItemKey(it),
				Items:      []*AgentRenderItem{it},
				Running:    false,
				DurationMs: it.DurationMs,
			})
		case agentproto.TurnItemKindSessionProposal:
			flushSpan()
			flushSubagents()
			groups = append(groups, AgentTimelineGroup{
				Kind:       AgentTimelineSchedulerEvent,
				Key:        agentchat.ItemKey(it),
				Items:      []*AgentRenderItem{it},
				Running:    false,
				DurationMs: it.DurationMs,
			})
		case agentproto.TurnItemKindAnsweredInput:
			if it.AnsweredInput == nil || len(it.AnsweredInput.Questions) == 0 {
				continue
			}
			flushSpan()
			flushSubagents()
			groups = append(groups, AgentTimelineGroup{
				Kind:       agentTimelineAnsweredInput,
				Key:        agentchat.ItemKey(it),
				Items:      []*AgentRenderItem{it},
				Running:    false,
				DurationMs: it.DurationMs,
			})
		case "plan":
			if strings.TrimSpace(it.Text) == "" && !it.DetailMeta.DetailTruncated {
				continue
			}
			flushSpan()
			flushSubagents()
			planRunning := it.Source == "proposed" && (!it.Completed || it.Status == "running")
			groups = append(groups, AgentTimelineGroup{
				Kind:       AgentTimelineTools,
				Key:        agentchat.ItemKey(it),
				Items:      []*AgentRenderItem{it},
				Running:    planRunning,
				DurationMs: it.DurationMs,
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

func buildTimelineSubagentGroup(subagentSpan []*AgentRenderItem) AgentTimelineGroup {
	batch := make([]*AgentRenderItem, len(subagentSpan))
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
	return AgentTimelineGroup{
		Kind:       agentTimelineSubagents,
		Key:        agentchat.ItemKey(batch[0]),
		Items:      batch,
		Running:    running,
		DurationMs: durMs,
	}
}

func buildTimelineWorkGroup(span []*AgentRenderItem) AgentTimelineGroup {
	toolCount := 0
	hasCompaction := false
	running := false
	var durationMs int64
	for _, it := range span {
		if it.Kind == "compaction" {
			hasCompaction = true
		} else if it.Kind != "thought" {
			toolCount++
		}
		if !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") {
			running = true
		}
		if it.DurationMs > 0 {
			durationMs += it.DurationMs
		}
	}
	kind := AgentTimelineThinking
	if toolCount > 0 || hasCompaction {
		kind = AgentTimelineTools
	}
	batch := make([]*AgentRenderItem, len(span))
	copy(batch, span)
	return AgentTimelineGroup{
		Kind:       kind,
		Key:        agentchat.ItemKey(batch[0]),
		Items:      batch,
		Running:    running,
		DurationMs: durationMs,
	}
}

func settleSupersededThinkingGroups(groups []AgentTimelineGroup) {
	// Thinking can only be live at the head of the turn, and only a later step
	// that has itself finished proves the model moved past it. At that point a
	// still-running thought means its item_completed notification was lost, so
	// the row must not keep spinning mid-timeline. A tool that is still running
	// inside such a group keeps its own live state.
	completedLater := func(from int) bool {
		for j := from + 1; j < len(groups); j++ {
			done := true
			for _, it := range groups[j].Items {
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
		if !groups[i].Running || !completedLater(i) {
			continue
		}
		liveTool := false
		for _, it := range groups[i].Items {
			if it.Kind == "thought" || (it.Kind == "plan" && it.Source != "proposed") {
				continue
			}
			if !it.Completed || it.Status == "running" {
				liveTool = true
				break
			}
		}
		if !liveTool {
			groups[i].Running = false
		}
	}
}

func (sv *SessionView) TimelineGroupState(key string) *AgentTimelineGroupState {
	if sv.TimelineGroups == nil {
		sv.TimelineGroups = make(map[string]*AgentTimelineGroupState)
	}
	gs := sv.TimelineGroups[key]
	if gs == nil {
		gs = &AgentTimelineGroupState{}
		sv.TimelineGroups[key] = gs
	}
	return gs
}

// trackThoughtItems records which thought items the group currently renders.
// Citation targets are message IDs, while a live thought span is keyed by its
// first item, so the group cannot be found from the target ID alone.
func (gs *AgentTimelineGroupState) trackThoughtItems(items []*AgentRenderItem) {
	if gs == nil {
		return
	}
	if gs.thoughtItemIDs == nil {
		gs.thoughtItemIDs = make(map[string]struct{}, len(items)*2)
	} else {
		clear(gs.thoughtItemIDs)
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		if key := agentchat.ItemKey(it); key != "" {
			gs.thoughtItemIDs[key] = struct{}{}
		}
		if it.ID != "" {
			gs.thoughtItemIDs[it.ID] = struct{}{}
		}
	}
}

// timelineGroupForCitation finds the thought disclosure that owns itemID and
// can scroll internally. A collapsed group has no rendered viewport, so the
// caller only uses a bound ScrollRef.
func (sv *SessionView) timelineGroupForCitation(itemID string) *AgentTimelineGroupState {
	if sv == nil || itemID == "" {
		return nil
	}
	for _, gs := range sv.TimelineGroups {
		if gs == nil || gs.Scroll == nil {
			continue
		}
		if _, ok := gs.thoughtItemIDs[itemID]; ok {
			return gs
		}
	}
	return nil
}

func AgentResolveGroupExpanded(gs *AgentTimelineGroupState, forceOpen bool) bool {
	if gs != nil && gs.Override != 0 {
		return gs.Override > 0
	}
	return forceOpen
}

func agentThoughtItemBody(it *AgentRenderItem) string {
	if it == nil {
		return ""
	}
	sum := strings.TrimSpace(it.ThoughtSummary)
	txt := strings.TrimSpace(it.ThoughtText)
	body := txt
	if body == "" {
		body = sum
	} else if sum != "" && sum != txt && !strings.Contains(txt, sum) {
		body = sum + "\n\n" + txt
	}
	return body
}

func agentThoughtGroupBody(items []*AgentRenderItem) string {
	var b strings.Builder
	for _, it := range items {
		body := agentThoughtItemBody(it)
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

// agentThoughtPendingCitation reports whether a citation is waiting to reveal
// a thought in this group. A collapsed group does not render its body, so the
// group has to open before the citation can find its quoted range.
func agentThoughtPendingCitation(pv *PaneView, items []*AgentRenderItem) bool {
	target := agentCitationPendingTarget(pv)
	if target == "" {
		return false
	}
	for _, it := range items {
		if it != nil && (it.ID == target || agentchat.ItemKey(it) == target) {
			return true
		}
	}
	return false
}

// agentExpandThoughtForCitation opens a collapsed thought before its caller
// decides whether to render the body. A pending citation can only measure and
// reveal a quote once the thought body has laid out, and the user's collapse
// must not hide the source they just asked to jump to.
func agentExpandThoughtForCitation(sv *SessionView, pv *PaneView, gs *AgentTimelineGroupState, items []*AgentRenderItem) {
	if gs == nil || !agentThoughtPendingCitation(pv, items) || gs.Override > 0 {
		return
	}
	gs.Override = 1
	if sv != nil {
		sv.Disclosures.DisclosureExpandSeq++
	}
	if pv != nil {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
}
