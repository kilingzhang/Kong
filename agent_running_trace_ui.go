package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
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
func agentIsRichCommentary(text string) bool {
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
		args.gs, args.sv, args.sessTurnStart, args.traceKey, args.seg, args.sum, args.tick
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

func (a *app) renderAgentMinimalRunningTrace(c *ui.Context, args agentMinimalTraceArgs) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, seg, groups :=
		args.t, args.p, args.tones, args.tx, args.pv, args.blockID, args.sv, args.projectRoot, args.traceKey, args.seg, args.groups
	mdOpts := a.agentTraceMarkdownOptions(c, agentMarkdownOptsArgs{t: t, p: p, tones: tones, pv: pv, blockID: blockID, projectRoot: projectRoot, tx: tx})

	lastTextIdx := -1
	for i, g := range groups {
		if g.Kind == agentTimelineText && len(g.Items) > 0 && strings.TrimSpace(g.Items[0].Text) != "" {
			lastTextIdx = i
		}
	}
	var foldedTextGroups, inlineTextGroups, liveSubagentGroups, leadingSchedulerEvents, trailingSchedulerEvents []agentTimelineGroup
	var allWorkItems []*agentRenderItem
	seenNonScheduler := false
	for i, g := range groups {
		if g.Kind == agentTimelineSchedulerEvent || g.Kind == agentTimelineAnsweredInput {
			if !seenNonScheduler {
				leadingSchedulerEvents = append(leadingSchedulerEvents, g)
			} else {
				trailingSchedulerEvents = append(trailingSchedulerEvents, g)
			}
			continue
		}
		if g.Kind == agentTimelineSubagents {
			seenNonScheduler = true
			liveSubagentGroups = append(liveSubagentGroups, g)
			continue
		}
		if g.Kind == agentTimelineText {
			if len(g.Items) == 0 || strings.TrimSpace(g.Items[0].Text) == "" {
				continue
			}
			seenNonScheduler = true
			if i == lastTextIdx || agentIsRichCommentary(g.Items[0].Text) {
				inlineTextGroups = append(inlineTextGroups, g)
			} else {
				foldedTextGroups = append(foldedTextGroups, g)
			}
			continue
		}
		if g.Kind == agentTimelineTools && len(g.Items) == 1 && g.Items[0] != nil && g.Items[0].Kind == "plan" {
			seenNonScheduler = true
			inlineTextGroups = append(inlineTextGroups, g)
			continue
		}
		seenNonScheduler = true
		allWorkItems = append(allWorkItems, g.Items...)
	}

	tcLive := agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}
	for _, sg := range leadingSchedulerEvents {
		a.renderAgentTimelineGroup(c, tcLive, sg, false, false, 0)
	}

	var activeTool *agentRenderItem
	for i := len(allWorkItems) - 1; i >= 0; i-- {
		it := allWorkItems[i]
		if it != nil && it.Kind != "thought" && !(it.Kind == "plan" && it.Source != "proposed") && (!it.Completed || it.Status == "running") && !agentItemBackgroundRunning(it) {
			activeTool = it
			break
		}
	}
	var liveThoughtItems []*agentRenderItem
	if activeTool == nil && len(groups) > 0 {
		lastG := groups[len(groups)-1]
		if lastG.Running {
			switch lastG.Kind {
			case agentTimelineThinking:
				liveThoughtItems = lastG.Items
			case agentTimelineTools:
				lastSt := inspectAgentWorkGroup(lastG.Items)
				if lastSt.activeTool == nil && lastSt.runningTailThought != nil {
					liveThoughtItems = []*agentRenderItem{lastSt.runningTailThought}
				}
			}
		}
	}
	var sessTurnStartMs int64
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.HasActiveWork() && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			sessTurnStartMs = *sess.TurnStartedAt
		}
	}
	elapsedArgs := args
	elapsedArgs.gs = sv.timelineGroupState(traceKey + ":turn-clock")
	elapsedArgs.sessTurnStart = sessTurnStartMs
	elapsedArgs.tick = len(foldedTextGroups) > 0 || activeTool != nil || len(liveThoughtItems) > 0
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
		a.renderAgentTimelineGroup(c, tcLive, ig, false, false, 0)
	}
	for _, sg := range trailingSchedulerEvents {
		a.renderAgentTimelineGroup(c, tcLive, sg, false, false, 0)
	}

	ephExpanded, ephProg := a.renderAgentMinimalWorkGroup(c, args, agentMinimalWorkRenderArgs{
		allWorkItems: allWorkItems, liveThoughtItems: liveThoughtItems,
		activeTool: activeTool, mdOpts: mdOpts, elapsedMs: elapsedMs,
	})
	if !ephExpanded && ephProg <= 0.005 {
		if bg := agentBackgroundRunningItems(seg.TraceItems); len(bg) > 0 {
			for _, it := range bg {
				a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: it, showStepTimer: true})
			}
		}
	}
	for _, sg := range liveSubagentGroups {
		a.companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, SessionView: sv, TraceKey: traceKey,
			GroupKey: sg.Key, Items: toCompanionRenderItems(sg.Items),
		})
	}
}

func (a *app) renderAgentMinimalUpdatesGroup(
	c *ui.Context, args agentMinimalTraceArgs, foldedTextGroups []agentTimelineGroup, elapsedMs int64,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.t, args.p, args.tones, args.tx, args.pv, args.blockID, args.sv, args.projectRoot, args.traceKey
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	updatesKey := traceKey + ":updates"
	updatesGs := sv.timelineGroupState(updatesKey)
	updatesExpanded := agentResolveGroupExpanded(updatesGs, false)
	updatesLabel := tx.AgentWorkedForUpdates(formatAgentWorkDuration(max(int64(1000), elapsedMs)), len(foldedTextGroups))
	ui.Column(c.Key("timeline-group-" + updatesKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var updatesProg float32
		ui.Row(c.Key("timeline-row-wrap-" + updatesKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+updatesKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(updatesLabel)
			trackAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row)
			updatesProg = a.agentProgress(row, "timeline-expand-"+updatesKey, updatesExpanded, c)
			if pv != nil && ((updatesExpanded && updatesProg < 0.999) || (!updatesExpanded && updatesProg > 0.005)) {
				pv.scrollAnchor.disclosureAnimating = true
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
				a.wsCtrl().TouchHapticSelection(c)
				armAgentDisclosureAnchor(pv, "timeline-row:"+updatesKey, row, disableMotion)
				next := !updatesExpanded
				if pv != nil && pv.scroll.MaxY > 2 {
					pv.creating.pinnedBottom = false
				}
				if next {
					updatesGs.override = 1
					sv.Disclosures.DisclosureExpandSeq++
				} else {
					updatesGs.override = -1
					if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
						pv.scrollAnchor.holdScrollFrames = 2
					}
				}
			})
		})
		if updatesExpanded || updatesProg > 0.005 {
			tcUpd := agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}
			a.renderAgentTimelineBody(c, tcUpd, agentTimelineBodySpec{stateKey: updatesKey, prog: updatesProg, expanded: updatesExpanded}, func() {
				for _, fg := range foldedTextGroups {
					a.renderAgentTimelineGroup(c, tcUpd, fg, false, false, 0)
				}
			})
		}
	})
}

func (a *app) renderAgentMinimalWorkGroup(
	c *ui.Context, args agentMinimalTraceArgs, wk agentMinimalWorkRenderArgs,
) (bool, float32) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey :=
		args.t, args.p, args.tones, args.tx, args.pv, args.blockID, args.sv, args.projectRoot, args.traceKey
	allWorkItems, liveThoughtItems, activeTool, mdOpts, elapsedMs :=
		wk.allWorkItems, wk.liveThoughtItems, wk.activeTool, wk.mdOpts, wk.elapsedMs
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	ephemeralKey := traceKey + ":ephemeral"
	ephGs := sv.timelineGroupState(ephemeralKey)
	anyChildExpanded := false
	for _, it := range allWorkItems {
		if it != nil && sv.isToolExpanded(it) {
			anyChildExpanded = true
			break
		}
	}
	hasWorkItems := len(allWorkItems) > 0
	ephExpanded := hasWorkItems && agentResolveGroupExpanded(ephGs, anyChildExpanded)
	workStats := inspectAgentWorkGroup(allWorkItems)

	ephLabel := tx.AgentWorkingLive()
	ephShimmer := true
	showLiveTimer := false
	showPostWorkWorking := false
	showingLiveThought := false
	switch {
	case activeTool != nil:
		if current := agentToolStepLabel(tx, projectRoot, activeTool); strings.TrimSpace(current) != "" {
			ephLabel = current
		}
		showLiveTimer = true
	case len(liveThoughtItems) > 0:
		activeID := agentchat.ItemKey(liveThoughtItems[len(liveThoughtItems)-1])
		thinkRawMs := agentLiveThinkingRawElapsedMs(c, ephGs, activeID, liveThoughtItems)
		if thinkRawMs < 1000 && workStats.toolCount > 0 {
			if thinkRawMs > 0 && !c.WindowHidden() {
				c.After(time.Duration(1000-thinkRawMs) * time.Millisecond)
			}
			ephLabel = agentToolGroupSummary(tx, projectRoot, allWorkItems)
			ephShimmer = !ephExpanded
			showPostWorkWorking = ephExpanded
		} else {
			showingLiveThought = true
			if thinkRawMs < 1000 {
				ephLabel = tx.AgentThinkingBare()
			} else {
				ephLabel = tx.AgentThinkingFor(formatAgentWorkDuration(thinkRawMs))
			}
		}
	case workStats.toolCount > 0:
		ephLabel = agentToolGroupSummary(tx, projectRoot, allWorkItems)
		ephShimmer = !ephExpanded
		showPostWorkWorking = ephExpanded
	}

	stepsSuffix := ""
	if workStats.toolCount >= 2 {
		stepsSuffix = tx.AgentTraceSteps(workStats.toolCount)
	}
	accessLabel := ephLabel
	if stepsSuffix != "" {
		accessLabel = ephLabel + " " + stepsSuffix
	}
	var ephProg float32
	ui.Column(c.Key("timeline-group-" + ephemeralKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		ui.Row(c.Key("timeline-row-wrap-" + ephemeralKey)).FillWidth().MinWidth(0).Children(func() {
			ephRow := ui.ButtonBase(c.Key("timeline-row-"+ephemeralKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(accessLabel)
			trackAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow)
			ephProg = a.agentProgress(ephRow, "timeline-expand-"+ephemeralKey, ephExpanded, c)
			if pv != nil && ((ephExpanded && ephProg < 0.999) || (!ephExpanded && ephProg > 0.005)) {
				pv.scrollAnchor.disclosureAnimating = true
			}
			if hasWorkItems {
				if ephRow.Pressed() {
					ephRow.Background(p.Pressed)
				} else if ephRow.Hovered() {
					ephRow.Background(p.Hover)
				}
			}
			ephRow.Children(func() {
				activeRow := hasWorkItems && (ephRow.Hovered() || ephRow.Pressed())
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				if ephShimmer {
					renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				}
				labelmotion.RenderMorphLabel(c, "work-label-"+ephemeralKey, ephLabel, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, ephShimmer, disableMotion)).Shrink(1)
				if showLiveTimer && elapsedMs >= 1000 {
					ui.Text(c, formatAgentWorkDuration(elapsedMs)).FontSize(traceFont).
						TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
				}
				if !ephExpanded && workStats.hasFailed && !showingLiveThought {
					failBadge := tx.AgentToolFailed()
					if workStats.failedCount == 1 && workStats.failedExitCode != nil {
						failBadge = tx.AgentToolExitCode(strconv.Itoa(int(*workStats.failedExitCode)))
					}
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
						ui.Text(c, failBadge).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
					})
				}
				if hasWorkItems {
					kit.RenderAgentTraceChevron(c, ephProg*90, metaCol)
				}
			})
			if hasWorkItems {
				ephRow.OnClick(func() {
					armAgentDisclosureAnchor(pv, "timeline-row:"+ephemeralKey, ephRow, disableMotion)
					next := !ephExpanded
					if pv != nil && pv.scroll.MaxY > 2 {
						pv.creating.pinnedBottom = false
					}
					if next {
						ephGs.override = 1
						sv.Disclosures.DisclosureExpandSeq++
					} else {
						ephGs.override = -1
						if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
							pv.scrollAnchor.holdScrollFrames = 2
						}
					}
				})
			}
		})
		if hasWorkItems && (ephExpanded || ephProg > 0.005) {
			tcEph := agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}
			a.renderAgentTimelineBody(c, tcEph, agentTimelineBodySpec{stateKey: ephemeralKey, prog: ephProg, expanded: ephExpanded}, func() {
				a.renderAgentWorkItemsChronological(c, tcEph, mdOpts, allWorkItems, false, 0)
			})
		}
		if showPostWorkWorking {
			workCol := kit.AgentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				labelmotion.RenderMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
					kit.AgentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
			})
		}
	})
	return ephExpanded, ephProg
}

func (a *app) renderAgentTimelineGroups(c *ui.Context, tc agentTimelineTraceCtx, groups []agentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	for i, g := range groups {
		gp := float32(0)
		if i == 0 {
			gp = glintProg
		}
		a.renderAgentTimelineGroup(c, tc, g, forceOpen, flattenTools, gp)
	}
}

type agentWorkGroupStats struct {
	toolCount          int
	hasFailed          bool
	failedExitCode     *int32
	failedCount        int
	activeTool         *agentRenderItem
	lastTool           *agentRenderItem
	runningTailThought *agentRenderItem
}

func inspectAgentWorkGroup(items []*agentRenderItem) agentWorkGroupStats {
	var st agentWorkGroupStats
	for _, it := range items {
		if it == nil || it.Kind == "thought" {
			continue
		}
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

func agentLiveThinkingRawElapsedMs(c *ui.Context, gs *agentTimelineGroupState, activeID string, items []*agentRenderItem) int64 {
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

func agentLiveGroupElapsedMs(c *ui.Context, gs *agentTimelineGroupState, groupID string, items []*agentRenderItem) int64 {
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
