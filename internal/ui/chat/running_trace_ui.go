package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func agentIsMarkdownTableSeparatorLine(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	inner := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
	cells := strings.Split(inner, "|")
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		s := strings.TrimSpace(cell)
		if s == "" {
			return false
		}
		dashes := 0
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '-':
				dashes++
			case ':':
			default:
				return false
			}
		}
		if dashes == 0 {
			return false
		}
	}
	return true
}

func agentIsMarkdownListLine(line string) bool {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:]) != ""
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits >= 1 && digits <= 9 && digits+1 < len(line) && (line[digits] == '.' || line[digits] == ')') && (line[digits+1] == ' ' || line[digits+1] == '\t') {
		return strings.TrimSpace(line[digits+2:]) != ""
	}
	return false
}

// codexIsRichCommentary classifies whether an intermediate commentary update is
// a standalone structured report (Markdown table, headed section, multi-item or
// multi-paragraph report, or long prose) that should remain visible inline even
// after newer short progress notes arrive in Minimal Streaming Mode.
func AgentIsRichCommentary(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	charLen := utf8.RuneCountInString(trimmed)
	weightedLen := 0
	for _, r := range trimmed {
		if r >= 0x2E80 {
			weightedLen += 2
		} else {
			weightedLen++
		}
	}
	if charLen >= 900 || weightedLen >= 900 {
		return true
	}
	lines := strings.Split(trimmed, "\n")
	inFence := false
	hasFence := false
	hasHeading := false
	hasPipeRow := false
	hasTableSep := false
	listItems := 0
	paragraphs := 0
	inParagraph := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			hasFence = true
			if !inParagraph {
				paragraphs++
				inParagraph = true
			}
			continue
		}
		if inFence {
			continue
		}
		if line == "" {
			inParagraph = false
			continue
		}
		if !inParagraph {
			paragraphs++
			inParagraph = true
		}
		if agentIsMarkdownHeadingLine(line) {
			hasHeading = true
		}
		if strings.Count(line, "|") >= 2 {
			if agentIsMarkdownTableSeparatorLine(line) {
				hasTableSep = true
			} else {
				hasPipeRow = true
			}
		}
		if agentIsMarkdownListLine(line) {
			listItems++
		}
	}
	if hasPipeRow && hasTableSep {
		return true
	}
	if hasHeading && (charLen >= 300 || weightedLen >= 300) {
		return true
	}
	if charLen >= 450 || weightedLen >= 450 {
		if hasFence || listItems >= 3 || paragraphs >= 2 {
			return true
		}
	}
	return false
}

func agentMinimalTurnElapsedMs(c *ui.Context, args agentMinimalTraceArgs) int64 {
	gs, sv, sessTurnStartMs, traceKey, seg, sum, tick :=
		args.gs, args.Sv, args.sessTurnStart, args.TraceKey, args.Seg, args.Sum, args.tick
	if gs.activeItemID != traceKey || gs.started.IsZero() {
		start := c.Now()
		foundStart := false
		if seg.UserItem != nil && seg.UserItem.SentAtMs > 0 {
			start = time.UnixMilli(seg.UserItem.SentAtMs)
			foundStart = true
		}
		if !foundStart && sv != nil && seg.TurnID != "" && sv.Disclosures.TurnStartedAtMs != nil {
			if ts := sv.Disclosures.TurnStartedAtMs[seg.TurnID]; ts > 0 {
				start = time.UnixMilli(ts)
				foundStart = true
			}
		}
		if !foundStart {
			for _, it := range seg.TraceItems {
				if it == nil {
					continue
				}
				ts := it.StartedAtMs
				if ts <= 0 {
					ts = it.SentAtMs
				}
				if ts > 0 {
					start = time.UnixMilli(ts)
					foundStart = true
					break
				}
			}
		}
		if !foundStart && sessTurnStartMs > 0 {
			start = time.UnixMilli(sessTurnStartMs)
		}
		gs.activeItemID = traceKey
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if sum.TraceDurMs > elapsedMs {
		elapsedMs = sum.TraceDurMs
	}
	if tick && !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func (a *Controller) renderAgentQuietThoughtMarkdown(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, body string, streaming bool,
) {
	if body == "" || mdOpts == nil {
		return
	}
	origTheme := mdOpts.Theme
	origReveal := mdOpts.Reveal
	if origTheme != nil {
		quiet := *origTheme
		quiet.FontSize = max(11.5, a.Host.ScaledDocFont(12.0))
		quiet.LineHeight = max(1.38, a.Host.ProseLineHeight()-0.14)
		quiet.Text = tc.Tones.Secondary.Mix(tc.Tones.Tertiary, 0.55)
		quiet.Strong = tc.Tones.Secondary
		quiet.Code = tc.Tones.Secondary.Mix(tc.Tones.Tertiary, 0.25)
		quiet.BlockSpacing = 0.34
		quiet.ItemSpacing = 0.16
		mdOpts.Theme = &quiet
	}
	if streaming {
		mdOpts.Reveal = agentStreamReveal
		if a.Host.AgentMotionDisabled(c) {
			mdOpts.Reveal = agentInstantReveal
		}
	}
	thMd := workbench.RenderMarkdown(c, body, mdOpts, streaming)
	if streaming {
		if tc.Pv != nil && !NoteChatStreamReveal(tc.Pv, thMd) {
			tc.Pv.Creating.streamingActive = true
		}
	} else {
		NoteChatStreamReveal(tc.Pv, thMd)
	}
	mdOpts.Reveal = origReveal
	mdOpts.Theme = origTheme
}

func (a *Controller) renderAgentMinimalLiveThought(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, lt agentLiveThoughtSpan,
) bool {
	stateKey := tc.TraceKey + ":think:" + lt.key
	gs := tc.Sv.TimelineGroupState(stateKey)
	if gs.Override < 0 {
		return false
	}
	body := agentThoughtGroupBody(lt.items)
	truncItem := agentAnyItemDetailTruncated(lt.items)
	if body == "" && truncItem == nil {
		return false
	}
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[tc.BlockID]; blk != nil {
		sessID = blk.SessionID
	}
	if truncItem != nil && sessID != "" {
		for _, it := range lt.items {
			if it != nil && it.DetailMeta.DetailTruncated && !it.DetailMeta.DetailLoading && !it.DetailMeta.DetailError {
				a.agentPullItemDetailDeferred(sessID, it.TurnID, it.ID)
			}
		}
	}
	a.renderAgentTimelineBody(c, tc, agentTimelineBodySpec{
		stateKey: stateKey, prog: 1, Expanded: true,
		maxHeight: agentLiveThoughtMaxHeight, follow: lt.running,
	}, func() {
		a.renderAgentQuietThoughtMarkdown(c, tc, mdOpts, body, lt.running)
		if truncItem != nil {
			a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{
				T: tc.T, P: tc.P, Tones: tc.Tones, Tx: tc.Tx,
				SessionID: sessID, Sv: tc.Sv, Item: truncItem, Key: "thought-pull-" + stateKey,
			})
		}
	})
	return true
}

func (a *Controller) renderAgentMinimalWorkingRow(
	c *ui.Context, blockID, traceKey string, t *ui.Theme, p kit.Palette, tx locales.Messages,
) {
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	workCol := kit.AgentTraceLabelColor(t.Dark, p, false)
	ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
		MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
		RenderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
		labelmotion.RenderMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
			kit.AgentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
	})
}

func (a *Controller) renderAgentMinimalRunningTrace(c *ui.Context, args agentMinimalTraceArgs) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, seg, groups :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.TraceKey, args.Seg, args.Groups
	mdOpts := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{T: t, P: p, Tones: tones, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})

	lastTextIdx := -1
	for i, g := range groups {
		if g.Kind == AgentTimelineText && len(g.Items) > 0 && strings.TrimSpace(g.Items[0].Text) != "" {
			lastTextIdx = i
		}
	}
	var foldedTextGroups, inlineTextGroups, timelineGroups, leadingSchedulerEvents, trailingSchedulerEvents []AgentTimelineGroup
	seenNonScheduler := false
	for i, g := range groups {
		if g.Kind == AgentTimelineSchedulerEvent || g.Kind == agentTimelineAnsweredInput {
			if !seenNonScheduler {
				leadingSchedulerEvents = append(leadingSchedulerEvents, g)
			} else {
				trailingSchedulerEvents = append(trailingSchedulerEvents, g)
			}
			continue
		}
		if g.Kind == agentTimelineSubagents {
			seenNonScheduler = true
			timelineGroups = append(timelineGroups, g)
			continue
		}
		if g.Kind == AgentTimelineText {
			if len(g.Items) == 0 || strings.TrimSpace(g.Items[0].Text) == "" {
				continue
			}
			seenNonScheduler = true
			if i == lastTextIdx || AgentIsRichCommentary(g.Items[0].Text) {
				inlineTextGroups = append(inlineTextGroups, g)
			} else {
				foldedTextGroups = append(foldedTextGroups, g)
			}
			continue
		}
		if g.Kind == AgentTimelineTools && len(g.Items) == 1 && g.Items[0] != nil && g.Items[0].Kind == "plan" {
			seenNonScheduler = true
			inlineTextGroups = append(inlineTextGroups, g)
			continue
		}
		seenNonScheduler = true
		timelineGroups = append(timelineGroups, g)
	}

	var allWorkItems []*AgentRenderItem
	for _, g := range timelineGroups {
		if g.Kind == agentTimelineSubagents {
			continue
		}
		allWorkItems = append(allWorkItems, g.Items...)
	}

	tcLive := AgentTimelineTraceCtx{
		T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
		BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey,
		AutoOpenThoughtKey: args.liveThought.key,
	}
	for _, sg := range leadingSchedulerEvents {
		a.RenderAgentTimelineGroup(c, tcLive, sg, false, false, 0)
	}

	var activeTool *AgentRenderItem
	var hasActiveCompaction bool
	for i := len(allWorkItems) - 1; i >= 0; i-- {
		it := allWorkItems[i]
		if it == nil || it.Kind == "thought" || (it.Kind == "plan" && it.Source != "proposed") || agentchat.ItemBackgroundRunning(it) {
			continue
		}
		if !it.Completed || it.Status == "running" {
			if it.Kind == "compaction" {
				hasActiveCompaction = true
			} else if activeTool == nil {
				activeTool = it
			}
		}
	}
	var sessTurnStartMs int64
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok && sess.HasActiveWork() && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			sessTurnStartMs = *sess.TurnStartedAt
		}
	}
	elapsedArgs := args
	elapsedArgs.gs = sv.TimelineGroupState(traceKey + ":turn-clock")
	elapsedArgs.sessTurnStart = sessTurnStartMs
	elapsedArgs.tick = len(foldedTextGroups) > 0 || activeTool != nil || hasActiveCompaction || args.liveThought.running
	elapsedMs := agentMinimalTurnElapsedMs(c, elapsedArgs)
	if elapsedMs > 0 {
		if sv.Disclosures.TraceLiveElapsedMs == nil {
			sv.Disclosures.TraceLiveElapsedMs = make(map[string]int64)
		}
		if elapsedMs > sv.Disclosures.TraceLiveElapsedMs[traceKey] {
			sv.Disclosures.TraceLiveElapsedMs[traceKey] = elapsedMs
		}
		if seg.TurnID != "" {
			turnKey := "turn:" + seg.TurnID
			if elapsedMs > sv.Disclosures.TraceLiveElapsedMs[turnKey] {
				sv.Disclosures.TraceLiveElapsedMs[turnKey] = elapsedMs
			}
		}
	}

	if len(foldedTextGroups) > 0 {
		a.renderAgentMinimalUpdatesGroup(c, args, foldedTextGroups, elapsedMs)
	}
	for _, ig := range inlineTextGroups {
		a.RenderAgentTimelineGroup(c, tcLive, ig, false, false, 0)
	}
	for _, sg := range trailingSchedulerEvents {
		a.RenderAgentTimelineGroup(c, tcLive, sg, false, false, 0)
	}

	if len(args.liveThought.items) > 0 && a.renderAgentMinimalLiveThought(c, tcLive, mdOpts, args.liveThought) {
		args.previewedThoughtKey = args.liveThought.key
	}
	a.renderAgentMinimalWorkTimeline(c, args, mdOpts, timelineGroups, elapsedMs, args.liveThought)
}

// renderAgentMinimalWorkTimeline keeps subagent groups at their chronological
// position instead of stacking them after the whole turn. Consecutive
// non-subagent groups form one compact work phase; each subagent group renders
// between the phases it actually followed.
func (a *Controller) renderAgentMinimalWorkTimeline(
	c *ui.Context,
	args agentMinimalTraceArgs,
	mdOpts *markdown.Options,
	timelineGroups []AgentTimelineGroup,
	elapsedMs int64,
	liveThought agentLiveThoughtSpan,
) {
	hasWork := false
	for _, g := range timelineGroups {
		if g.Kind != agentTimelineSubagents {
			hasWork = true
			break
		}
	}
	if !hasWork {
		a.renderAgentMinimalWorkGroup(c, args, agentMinimalWorkRenderArgs{
			stateKey: agentMinimalWorkPhaseKey(args.TraceKey, 0),
			live:     true, mdOpts: mdOpts,
		})
	}
	phaseIndex := 0
	for i := 0; i < len(timelineGroups); {
		g := timelineGroups[i]
		if g.Kind == agentTimelineSubagents {
			a.Host.Companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{
				Theme: args.T, Palette: args.P, Tones: kit.AgentTones(args.Tones), Tx: args.Tx,
				BlockID: args.BlockID, SessionView: args.Sv, TraceKey: args.TraceKey,
				GroupKey: g.Key, Items: ToCompanionRenderItems(g.Items),
			})
			i++
			continue
		}
		j := i
		var phaseGroups []AgentTimelineGroup
		for j < len(timelineGroups) && timelineGroups[j].Kind != agentTimelineSubagents {
			phaseGroups = append(phaseGroups, timelineGroups[j])
			j++
		}
		phaseItems := agentTimelineGroupItems(phaseGroups)
		phaseLiveThought := agentLiveThoughtSpan{}
		if j == len(timelineGroups) {
			phaseLiveThought = liveThought
		}
		a.renderAgentMinimalWorkGroup(c, args, agentMinimalWorkRenderArgs{
			stateKey:     agentMinimalWorkPhaseKey(args.TraceKey, phaseIndex),
			live:         j == len(timelineGroups),
			allWorkItems: phaseItems, liveThought: phaseLiveThought,
			activeTool: agentLatestActiveWorkItem(phaseItems), mdOpts: mdOpts, elapsedMs: elapsedMs,
		})
		phaseIndex++
		i = j
	}
}

func agentTimelineGroupItems(groups []AgentTimelineGroup) []*AgentRenderItem {
	var items []*AgentRenderItem
	for _, g := range groups {
		items = append(items, g.Items...)
	}
	return items
}

func agentMinimalWorkPhaseKey(traceKey string, index int) string {
	if index == 0 {
		return traceKey + ":ephemeral"
	}
	return traceKey + ":ephemeral:" + strconv.Itoa(index)
}

// agentLatestActiveWorkItem mirrors the live-row selection in the work group:
// the last unfinished non-compaction item, skipping thoughts and the
// background-running items that render as their own rows.
func agentLatestActiveWorkItem(items []*AgentRenderItem) *AgentRenderItem {
	var activeTool *AgentRenderItem
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil || it.Kind == "thought" || (it.Kind == "plan" && it.Source != "proposed") || agentchat.ItemBackgroundRunning(it) {
			continue
		}
		if !it.Completed || it.Status == "running" {
			if it.Kind != "compaction" && activeTool == nil {
				activeTool = it
			}
		}
	}
	return activeTool
}

func (a *Controller) renderAgentMinimalUpdatesGroup(
	c *ui.Context, args agentMinimalTraceArgs, foldedTextGroups []AgentTimelineGroup, elapsedMs int64,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.TraceKey
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	updatesKey := traceKey + ":updates"
	updatesGs := sv.TimelineGroupState(updatesKey)
	updatesExpanded := AgentResolveGroupExpanded(updatesGs, false)
	updatesLabel := tx.AgentWorkedForUpdates(FormatAgentWorkDuration(max(int64(1000), elapsedMs)), len(foldedTextGroups))
	ui.Column(c.Key("timeline-group-" + updatesKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var updatesProg float32
		ui.Row(c.Key("timeline-row-wrap-" + updatesKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+updatesKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(updatesLabel)
			TrackAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row)
			updatesProg = a.Host.AgentProgress(row, "timeline-expand-"+updatesKey, updatesExpanded, c)
			if pv != nil && ((updatesExpanded && updatesProg < 0.999) || (!updatesExpanded && updatesProg > 0.005)) {
				pv.ScrollAnchor.DisclosureAnimating = true
			}
			if row.Pressed() {
				row.Background(p.Pressed)
			} else if kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
			row.Children(func() {
				activeRow := kit.TouchHover(c, row) || row.Pressed()
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				chevCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				labelmotion.RenderMorphLabel(c, "work-label-"+updatesKey, updatesLabel, traceFont, color,
					labelmotion.Style{DisableMotion: disableMotion}).Shrink(1)
				kit.RenderAgentTraceChevron(c, updatesProg*90, chevCol)
			})
			row.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				ArmAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row, disableMotion)
				next := !updatesExpanded
				if pv != nil && pv.Scroll.MaxY > 2 {
					pv.Creating.PinnedBottom = false
				}
				if next {
					updatesGs.Override = 1
					sv.Disclosures.DisclosureExpandSeq++
				} else {
					updatesGs.Override = -1
					if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				}
			})
		})
		if updatesExpanded || updatesProg > 0.005 {
			tcUpd := AgentTimelineTraceCtx{T: t, P: p, Tones: tones, Tx: tx, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey}
			a.renderAgentTimelineBody(c, tcUpd, agentTimelineBodySpec{stateKey: updatesKey, prog: updatesProg, Expanded: updatesExpanded}, func() {
				for _, fg := range foldedTextGroups {
					a.RenderAgentTimelineGroup(c, tcUpd, fg, false, false, 0)
				}
			})
		}
	})
}

func (a *Controller) renderAgentMinimalWorkGroup(
	c *ui.Context, args agentMinimalTraceArgs, wk agentMinimalWorkRenderArgs,
) (bool, float32) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.TraceKey
	allWorkItems, liveThought, activeTool, mdOpts, elapsedMs :=
		wk.allWorkItems, wk.liveThought, wk.activeTool, wk.mdOpts, wk.elapsedMs
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	ephemeralKey := wk.stateKey
	if ephemeralKey == "" {
		ephemeralKey = traceKey + ":ephemeral"
	}
	ephGs := sv.TimelineGroupState(ephemeralKey)
	workStats := inspectAgentWorkGroup(allWorkItems)
	canExpand := workStats.toolCount > 0 || workStats.thoughtSpans > 1 || workStats.compactionCount > 0
	if agentRevealPendingTargets(pv, allWorkItems) {
		ephGs.Override = 1
	}
	ephExpanded := canExpand && AgentResolveGroupExpanded(ephGs, false)

	ephLabel := tx.AgentWorkingLive()
	ephShimmer := true
	showLiveTimer := false
	showPostWorkWorking := false
	switch {
	case activeTool != nil:
		if current := AgentToolStepLabel(tx, projectRoot, activeTool); strings.TrimSpace(current) != "" {
			ephLabel = current
		}
		showLiveTimer = true
	case workStats.activeCompaction != nil:
		ephLabel = formatAgentCompactionNoticeText(tx, workStats.activeCompaction)
		showLiveTimer = true
	case liveThought.running:
		rawMs := AgentLiveThinkingRawElapsedMs(c, ephGs, liveThought.activeID, liveThought.items)
		if rawMs < 1000 {
			ephLabel = tx.AgentThinkingBare()
		} else {
			ephLabel = tx.AgentThinkingFor(FormatAgentWorkDuration(rawMs))
		}
		ephShimmer = !ephExpanded
		showPostWorkWorking = ephExpanded
	case workStats.toolCount > 0:
		ephLabel = AgentToolGroupSummary(tx, projectRoot, allWorkItems)
		ephShimmer = wk.live && !ephExpanded
		showPostWorkWorking = wk.live && ephExpanded
	default:
		ephLabel = AgentToolGroupSummary(tx, projectRoot, allWorkItems)
		if !wk.live && workStats.toolCount == 0 && workStats.compactionCount == 0 && workStats.thoughtSpans > 0 {
			ephLabel = tx.AgentThinkingBare()
		}
		ephShimmer = wk.live && !ephExpanded
		showPostWorkWorking = wk.live && ephExpanded
	}

	stepsSuffix := ""
	if workStats.toolCount >= 2 {
		stepsSuffix = tx.AgentTraceSteps(workStats.toolCount)
	}
	compactionSuffix := ""
	if workStats.compactionCount > 0 && workStats.activeCompaction == nil {
		compactionSuffix = tx.AgentTraceCompactions(workStats.compactionCount)
	}
	accessLabel := ephLabel
	if stepsSuffix != "" {
		accessLabel = ephLabel + " " + stepsSuffix
	}
	if compactionSuffix != "" {
		accessLabel = accessLabel + " " + compactionSuffix
	}
	var ephProg float32
	ui.Column(c.Key("timeline-group-" + ephemeralKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		ui.Row(c.Key("timeline-row-wrap-" + ephemeralKey)).FillWidth().MinWidth(0).Children(func() {
			ephRow := ui.ButtonBase(c.Key("timeline-row-"+ephemeralKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(accessLabel)
			TrackAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow)
			ephProg = a.Host.AgentProgress(ephRow, "timeline-expand-"+ephemeralKey, ephExpanded, c)
			if pv != nil && ((ephExpanded && ephProg < 0.999) || (!ephExpanded && ephProg > 0.005)) {
				pv.ScrollAnchor.DisclosureAnimating = true
			}
			if canExpand {
				if ephRow.Pressed() {
					ephRow.Background(p.Pressed)
				} else if ephRow.Hovered() {
					ephRow.Background(p.Hover)
				}
			}
			ephRow.Children(func() {
				activeRow := canExpand && (ephRow.Hovered() || ephRow.Pressed())
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				if ephShimmer {
					RenderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				}
				labelmotion.RenderMorphLabel(c, "work-label-"+ephemeralKey, ephLabel, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, ephShimmer, disableMotion)).Shrink(1)
				if stepsSuffix != "" {
					ui.Text(c, stepsSuffix).FontSize(traceFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if compactionSuffix != "" {
					ui.Text(c, compactionSuffix).FontSize(traceFont).TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if showLiveTimer && elapsedMs >= 1000 {
					ui.Text(c, FormatAgentWorkDuration(elapsedMs)).FontSize(traceFont).
						TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
				}
				if !ephExpanded && workStats.hasFailed {
					failBadge := tx.AgentToolFailed()
					if workStats.failedCount == 1 && workStats.failedExitCode != nil {
						failBadge = tx.AgentToolExitCode(strconv.Itoa(int(*workStats.failedExitCode)))
					}
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
						ui.Text(c, failBadge).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
					})
				}
				if canExpand {
					kit.RenderAgentTraceChevron(c, ephProg*90, metaCol)
				}
			})
			if canExpand {
				ephRow.OnClick(func() {
					ArmAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow, disableMotion)
					next := !ephExpanded
					if pv != nil && pv.Scroll.MaxY > 2 {
						pv.Creating.PinnedBottom = false
					}
					if next {
						ephGs.Override = 1
						sv.Disclosures.DisclosureExpandSeq++
					} else {
						ephGs.Override = -1
						if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
							pv.ScrollAnchor.HoldScrollFrames = 2
						}
					}
				})
			}
		})
		if canExpand && (ephExpanded || ephProg > 0.005) {
			tcEph := AgentTimelineTraceCtx{
				T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
				BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey,
				previewedThoughtKey: args.previewedThoughtKey,
			}
			a.renderAgentTimelineBody(c, tcEph, agentTimelineBodySpec{stateKey: ephemeralKey, prog: ephProg, Expanded: ephExpanded}, func() {
				a.renderAgentWorkItemsChronological(c, tcEph, mdOpts, allWorkItems, false, 0)
			})
		}
		if !ephExpanded && ephProg <= 0.005 {
			if bg := agentBackgroundRunningItems(allWorkItems); len(bg) > 0 {
				a.renderAgentBackgroundRunningSection(c, AgentTimelineTraceCtx{
					T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
					BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, TraceKey: traceKey,
				}, mdOpts, bg, ephemeralKey+":bg")
			}
		}
		if showPostWorkWorking {
			a.renderAgentMinimalWorkingRow(c, blockID, traceKey, t, p, tx)
		}
	})
	return ephExpanded, ephProg
}

func (a *Controller) renderAgentTimelineGroups(c *ui.Context, tc AgentTimelineTraceCtx, groups []AgentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	for i, g := range groups {
		gp := float32(0)
		if i == 0 {
			gp = glintProg
		}
		a.RenderAgentTimelineGroup(c, tc, g, forceOpen, flattenTools, gp)
	}
}

type agentWorkGroupStats struct {
	toolCount          int
	compactionCount    int
	thoughtSpans       int
	hasFailed          bool
	failedExitCode     *int32
	failedCount        int
	activeTool         *AgentRenderItem
	activeCompaction   *AgentRenderItem
	lastTool           *AgentRenderItem
	runningTailThought *AgentRenderItem
}

func inspectAgentWorkGroup(items []*AgentRenderItem) agentWorkGroupStats {
	var st agentWorkGroupStats
	inThought := false
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Kind == "thought" {
			if !inThought && agentThoughtHasRenderableContent(it) {
				st.thoughtSpans++
				inThought = true
			}
			continue
		}
		if it.Kind == "compaction" {
			inThought = false
			st.compactionCount++
			if !it.Completed || it.Status == "running" {
				st.activeCompaction = it
			}
			continue
		}
		inThought = false
		st.toolCount++
		st.lastTool = it
		if !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") {
			st.activeTool = it
		}
		if it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0) {
			st.hasFailed = true
			st.failedCount++
			if it.ExitCode != nil && *it.ExitCode != 0 {
				st.failedExitCode = it.ExitCode
			}
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil {
			continue
		}
		if it.Kind == "thought" && (!it.Completed || it.Status == "running") {
			st.runningTailThought = it
		}
		break
	}
	return st
}

func AgentLiveThinkingRawElapsedMs(c *ui.Context, gs *AgentTimelineGroupState, activeID string, items []*AgentRenderItem) int64 {
	if gs.activeItemID != activeID || gs.started.IsZero() {
		start := c.Now()
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] == nil {
				continue
			}
			ts := items[i].StartedAtMs
			if ts <= 0 {
				ts = items[i].SentAtMs
			}
			if ts > 0 {
				start = time.UnixMilli(ts)
				break
			}
		}
		gs.activeItemID = activeID
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}

func AgentLiveGroupElapsedMs(c *ui.Context, gs *AgentTimelineGroupState, groupID string, items []*AgentRenderItem) int64 {
	if gs.activeItemID != groupID || gs.started.IsZero() {
		start := c.Now()
		var sumMs int64
		for _, it := range items {
			if it == nil {
				continue
			}
			if it.DurationMs > 0 {
				sumMs += it.DurationMs
			}
			ts := it.StartedAtMs
			if ts <= 0 {
				ts = it.SentAtMs
			}
			if ts > 0 {
				t := time.UnixMilli(ts)
				if t.Before(start) {
					start = t
				}
			}
		}
		if sumMs > 0 && c.Now().Sub(start).Milliseconds() < sumMs {
			start = c.Now().Add(-time.Duration(sumMs) * time.Millisecond)
		}
		gs.activeItemID = groupID
		gs.started = start
	}
	elapsedMs := c.Now().Sub(gs.started).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	var sumMs int64
	for _, it := range items {
		if it != nil && it.DurationMs > 0 {
			sumMs += it.DurationMs
		}
	}
	if sumMs > elapsedMs {
		elapsedMs = sumMs
	}
	if !c.WindowHidden() {
		now := c.Now()
		if gs.nextTick.IsZero() || !now.Before(gs.nextTick) {
			gs.nextTick = now.Add(time.Second)
			c.After(time.Second)
		}
	}
	return elapsedMs
}
