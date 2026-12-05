package chat

import (
	"kong/internal/ui/kit"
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
	items := sv.projectAnsweredUserInputs(ProjectResourceDiagnosticAnswers(sv.ProjectArtideckReviews(), diagnosis))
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
				ID:        entry.Id,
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
	if sum.TraceDurMs <= 0 && !sum.AnyTraceRunning && len(seg.TraceItems) > 0 && seg.TurnID != "" && sv != nil {
		// A steered turn spans several trace segments; its total duration can
		// never stand in for one segment's working time.
		if !seg.IsPostAnswerTail && !agentTurnHasMidTurnSteer(sv, seg.TurnID) {
			sum.TraceDurMs = sv.Disclosures.TurnDurationMs[seg.TurnID]
		}
	}
	sum.Show = sum.AnyTraceRunning || sum.HasExpandableSteps || sum.TraceDurMs > 0
	return sum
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
	var groups []AgentTimelineGroup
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
			if strings.TrimSpace(it.ThoughtSummary) == "" && strings.TrimSpace(it.ThoughtText) == "" {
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
		case agentproto.TurnItemKindExtensionArtifact, agentproto.TurnItemKindExtensionEvent, agentproto.TurnItemKindSessionProposal:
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

func AgentResolveGroupExpanded(gs *AgentTimelineGroupState, forceOpen bool) bool {
	if gs != nil && gs.Override != 0 {
		return gs.Override > 0
	}
	return forceOpen
}

func agentThoughtGroupBody(items []*AgentRenderItem) string {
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
type artideckMessageLinks = agentchat.ArtideckMessageLinks

func AgentItemLegacyReviewCards(item *AgentRenderItem) []*AgentRenderItem {
	if item.Kind != "assistant" || !item.Completed || !strings.Contains(item.Text, ":273") {
		return nil
	}
	if item.ReviewLinks != nil && item.ReviewLinks.Text == item.Text {
		return item.ReviewLinks.Cards
	}
	links := &artideckMessageLinks{Text: item.Text}
	item.ReviewLinks = links
	for _, card := range kit.ExtractLegacyReviewCards(item.Text) {
		c := card
		links.Cards = append(links.Cards, &AgentRenderItem{
			ID: "artitem-" + c.ID, Kind: agentproto.TurnItemKindExtensionArtifact,
			TurnID: item.TurnID, Completed: true, Status: "completed",
			CompletedAtMs: item.CompletedAtMs,
			ArtifactCard:  &c,
		})
	}
	return links.Cards
}

func (sv *SessionView) ArtideckReviewItem(kind, slug string) *AgentRenderItem {
	return sv.ArtideckReviewItems[kind+"/"+slug]
}

// Older transcripts can contain both a Hub URL and a named CLI card. A
// later receipt may be the first record that relates those two identifiers.
func artideckReviewAliases(items []*AgentRenderItem) map[string]string {
	var aliases map[string]string
	for _, item := range items {
		if item == nil {
			continue
		}
		card := item.ArtifactCard
		if card == nil && item.ExtensionEvent != nil {
			card = item.ExtensionEvent.Artifact
		}
		if card == nil || card.OpaqueID == "" || !kit.IsInlineArtideckArtifact(card) {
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
func (sv *SessionView) ProjectArtideckReviews() []*AgentRenderItem {
	sv.LatestArtideckReview = nil
	clear(sv.ArtideckReviewItems)
	var out []*AgentRenderItem
	type candidate struct {
		slot *AgentRenderItem
		at   int64
		row  int
	}
	var candidates []candidate
	lastUserRow := -1
	var lastUserAtMs int64
	var aliases map[string]string
	find := func(card *agentproto.ArtifactCardMeta) *AgentRenderItem {
		path := card.Kind + "/" + card.Slug
		if canonical := aliases[path]; canonical != "" {
			path = canonical
		}
		return sv.ArtideckReviewItems[path]
	}
	index := func(slot *AgentRenderItem, card *agentproto.ArtifactCardMeta) {
		path := card.Kind + "/" + card.Slug
		sv.ArtideckReviewItems[path] = slot
		if canonical := aliases[path]; canonical != "" {
			sv.ArtideckReviewItems[canonical] = slot
		}
		if card.OpaqueID != "" {
			sv.ArtideckReviewItems[card.Kind+"/"+card.OpaqueID] = slot
		}
	}
	add := func(item *AgentRenderItem, legacy bool, row int) {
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
	for i, it := range sv.Items {
		if it == nil {
			if out != nil {
				out = append(out, it)
			}
			continue
		}
		if it.Kind == "user" {
			lastUserRow, lastUserAtMs = i, max(it.SentAtMs, it.StartedAtMs)
		}
		legacy := AgentItemLegacyReviewCards(it)
		structured := it.Kind == agentproto.TurnItemKindExtensionArtifact && kit.IsInlineArtideckArtifact(it.ArtifactCard)
		suppressedComment := it.ExtensionEvent != nil &&
			(agentproto.IsArtideckPluginID(it.ExtensionEvent.PluginID) || strings.TrimSpace(it.ExtensionEvent.PluginID) == "") &&
			it.ExtensionEvent.EventType == "ryugi-comments"
		if out == nil {
			if !structured && len(legacy) == 0 && !suppressedComment {
				continue
			}
			out = make([]*AgentRenderItem, i, len(sv.Items)+len(legacy))
			copy(out, sv.Items[:i])
			aliases = artideckReviewAliases(sv.Items)
			if sv.ArtideckReviewItems == nil {
				sv.ArtideckReviewItems = make(map[string]*AgentRenderItem)
			}
		}
		if suppressedComment {
			continue
		}
		if structured {
			add(it, false, i)
			continue
		}
		if ev := it.ExtensionEvent; ev != nil && kit.IsInlineArtideckArtifact(ev.Artifact) {
			if slot := find(ev.Artifact); slot != nil {
				if updated, handled := kit.MergeArtideckReviewEvent(slot.ArtifactCard, ev); handled {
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
				sv.LatestArtideckReview, latestAtMs = c.slot, c.at
			}
		}
	}
	if out == nil {
		return sv.Items
	}
	return out
}
