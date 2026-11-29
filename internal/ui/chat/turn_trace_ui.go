package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
)

func AgentToolGroupCounts(items []*AgentRenderItem) (reads, commands, edits int) {
	seenRead := make(map[string]bool)
	seenEdit := make(map[string]bool)
	for _, it := range items {
		if it == nil || it.Kind == "thought" || !agentIsToolTraceItem(it) {
			continue
		}
		switch it.Kind {
		case "command":
			readLike := false
			for _, act := range it.Actions {
				switch act.Kind {
				case "read":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["r:"+p] {
							seenRead["r:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "list_files":
					readLike = true
					if p := strings.TrimSpace(act.Path); p != "" {
						if !seenRead["d:"+p] {
							seenRead["d:"+p] = true
							reads++
						}
					} else {
						reads++
					}
				case "search":
					readLike = true
					reads++
				}
			}
			if !readLike {
				commands++
			}
		case "file_change":
			if len(it.Changes) > 0 {
				for _, ch := range it.Changes {
					p := strings.TrimSpace(ch.Path)
					if p == "" {
						p = strings.TrimSpace(ch.MovePath)
					}
					if p != "" {
						if !seenEdit[p] {
							seenEdit[p] = true
							edits++
						}
					} else {
						edits++
					}
				}
			} else {
				edits++
			}
		case "image_view":
			if q := strings.TrimSpace(it.Query); q != "" {
				if !seenRead["i:"+q] {
					seenRead["i:"+q] = true
					reads++
				}
			} else {
				reads++
			}
		case "plan":
		default:
			reads++
		}
	}
	return reads, commands, edits
}

func AgentToolGroupSummary(tx locales.Messages, projectRoot string, items []*AgentRenderItem) string {
	reads, commands, edits := AgentToolGroupCounts(items)
	var parts []string
	if reads > 0 {
		parts = append(parts, tx.AgentGroupExplored(reads))
	}
	if commands > 0 {
		parts = append(parts, tx.AgentGroupRan(commands))
	}
	if edits > 0 {
		parts = append(parts, tx.AgentGroupEdited(edits))
	}
	if len(parts) == 0 {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i] != nil && items[i].Kind != "thought" {
				return AgentToolStepLabel(tx, projectRoot, items[i])
			}
		}
		return tx.AgentThinkingLive()
	}
	return agentUpperFirst(strings.Join(parts, ", "))
}

func agentUpperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}

func AgentTraceStatusGutter(c *ui.Context) ui.Element {
	// The row's 6pt left padding leaves 3pt between this slot and the label.
	return ui.Box(c.Key("trace-status")).Absolute().Left(-9).Top(0).Bottom(0).
		Width(12).Center().IgnoreInput(true).AccessHidden(true)
}

func (a *Controller) agentBlockSessionID(blockID string) string {
	if a == nil || blockID == "" {
		return ""
	}
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		return blk.SessionID
	}
	return ""
}

func agentTimelineLoaderSize(traceFont float32) float32 {
	if traceFont <= 14.5 {
		return 15.5
	}
	return max(float32(15.5), float32(math.Round(float64(traceFont*1.12)*2)/2))
}

func RenderAgentTimelineLoader(c *ui.Context, sessionID string, traceFont float32, dark bool, p kit.Palette, disableMotion bool) ui.Element {
	return kit.RenderSessionLoadingSprite(c, sessionID, agentTimelineLoaderSize(traceFont), dark, p, disableMotion).
		Margin(0, 3, 0, 0)
}

func syncSettledTurnTraceState(
	c *ui.Context,
	sv *SessionView,
	traceKey string,
	seg AgentTurnSegment,
	groups []AgentTimelineGroup,
	disableMotion bool,
) (workedExpanded bool, glintProg float32) {
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	workedExpanded = sv.Disclosures.WorkedFor[traceKey] || forceGroupsOpen
	if sv.Disclosures.TraceWasRunning[traceKey] {
		sv.Disclosures.TraceWasRunning[traceKey] = false
		if !sv.Disclosures.TraceAutoInherited[traceKey] && !sv.Disclosures.WorkedFor[traceKey] {
			userExpandedLive := false
			if sv.TimelineGroups != nil {
				if eph := sv.TimelineGroups[traceKey+":ephemeral"]; eph != nil && eph.Override > 0 {
					userExpandedLive = true
				}
				if !userExpandedLive {
					for _, g := range groups {
						if gs := sv.TimelineGroups[traceKey+":think:"+g.Key]; gs != nil && gs.Override > 0 {
							userExpandedLive = true
							break
						}
					}
				}
			}
			if !userExpandedLive {
				for _, it := range seg.TraceItems {
					if it != nil && sv.isToolExpanded(it) {
						userExpandedLive = true
						break
					}
				}
			}
			if userExpandedLive {
				if sv.Disclosures.WorkedFor == nil {
					sv.Disclosures.WorkedFor = make(map[string]bool)
				}
				if sv.Disclosures.TraceAutoInherited == nil {
					sv.Disclosures.TraceAutoInherited = make(map[string]bool)
				}
				sv.Disclosures.WorkedFor[traceKey] = true
				sv.Disclosures.TraceAutoInherited[traceKey] = true
				workedExpanded = true
			}
		}
		if !disableMotion {
			if sv.Disclosures.TraceCompletedAt == nil {
				sv.Disclosures.TraceCompletedAt = make(map[string]time.Time)
			}
			sv.Disclosures.TraceCompletedAt[traceKey] = c.Now()
		}
	}
	if !disableMotion {
		if doneAt, ok := sv.Disclosures.TraceCompletedAt[traceKey]; ok {
			elapsed := c.Now().Sub(doneAt)
			if elapsed >= 0 && elapsed < 240*time.Millisecond {
				glintProg = 1 - float32(elapsed)/float32(240*time.Millisecond)
				c.AnimationFrame()
			} else {
				delete(sv.Disclosures.TraceCompletedAt, traceKey)
			}
		}
	} else if sv.Disclosures.TraceCompletedAt != nil {
		delete(sv.Disclosures.TraceCompletedAt, traceKey)
	}
	return workedExpanded, glintProg
}

func (a *Controller) renderRunningTurnTrace(
	c *ui.Context,
	tc AgentTimelineTraceCtx,
	sessionID string,
	seg AgentTurnSegment,
	sum AgentTurnTraceSummary,
	groups []AgentTimelineGroup,
) {
	sv, traceKey, t, p, tx, pv, blockID := tc.Sv, tc.TraceKey, tc.T, tc.P, tc.Tx, tc.Pv, tc.BlockID
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	if len(groups) == 0 {
		if sv.Disclosures.TraceWasRunning == nil {
			sv.Disclosures.TraceWasRunning = make(map[string]bool)
		}
		sv.Disclosures.TraceWasRunning[traceKey] = true
		liveCol := kit.AgentTraceLabelColor(t.Dark, p, false)
		ui.Row(c.Key("trace-live-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
			MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
			RenderAgentTimelineLoader(c, kit.FirstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
			labelmotion.RenderMorphLabel(c, "trace-live-label-"+traceKey, tx.AgentWorkingLive(), traceFont, liveCol,
				kit.AgentShimmerStyle(t.Dark, p, liveCol, true, disableMotion)).Shrink(1)
		})
		return
	}
	if sv.Disclosures.TraceWasRunning == nil {
		sv.Disclosures.TraceWasRunning = make(map[string]bool)
	}
	sv.Disclosures.TraceWasRunning[traceKey] = true
	if sv.Disclosures.TraceCompletedAt != nil {
		delete(sv.Disclosures.TraceCompletedAt, traceKey)
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	if a.prefs.Developer.MinimalStream && !forceGroupsOpen {
		col.Jump("worked-open-"+traceKey, 0)
		col.Children(func() {
			a.renderAgentMinimalRunningTrace(c, agentMinimalTraceArgs{
				T: t, P: p, Tones: tc.Tones, Tx: tx, Pv: pv,
				BlockID: blockID, Sv: sv, ProjectRoot: tc.ProjectRoot,
				TraceKey: traceKey, Seg: seg, Sum: sum, Groups: groups,
			})
		})
		return
	}
	col.Jump("worked-open-"+traceKey, 1)
	anyGroupRunning := false
	anyGroupExpanded := forceGroupsOpen
	for _, g := range groups {
		if g.Running {
			anyGroupRunning = true
		}
		if !anyGroupExpanded && sv.TimelineGroups != nil {
			if gs := sv.TimelineGroups[traceKey+":think:"+g.Key]; gs != nil && gs.Override > 0 {
				anyGroupExpanded = true
			}
		}
		if !anyGroupExpanded {
			for _, it := range g.Items {
				if it != nil && sv.isToolExpanded(it) {
					anyGroupExpanded = true
					break
				}
			}
		}
	}
	col.Children(func() {
		a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, 0)
		showPostWork := !anyGroupRunning && (anyGroupExpanded || (len(groups) > 0 && groups[len(groups)-1].Kind == agentTimelineAnsweredInput))
		if showPostWork {
			workCol := kit.AgentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				RenderAgentTimelineLoader(c, kit.FirstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				labelmotion.RenderMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
					kit.AgentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
			})
		}
	})
}

func (a *Controller) renderWorkedForDisclosure(
	c *ui.Context,
	tc AgentTimelineTraceCtx,
	seg AgentTurnSegment,
	sum AgentTurnTraceSummary,
	groups []AgentTimelineGroup,
	workedExpanded bool,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey := tc.T, tc.P, tc.Tones, tc.Tx, tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot, tc.TraceKey
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	workedGroups := groups
	var standaloneSubagents, nonSubagent, standaloneRichGroups []AgentTimelineGroup
	for _, g := range workedGroups {
		if g.Kind == agentTimelineSubagents {
			standaloneSubagents = append(standaloneSubagents, g)
		} else {
			nonSubagent = append(nonSubagent, g)
		}
	}
	if len(standaloneSubagents) > 0 && len(nonSubagent) > 0 {
		workedGroups = nonSubagent
	} else {
		standaloneSubagents = nil
	}
	if a.prefs.Developer.MinimalStream {
		var nonRich []AgentTimelineGroup
		for _, g := range workedGroups {
			if g.Kind == AgentTimelineText && len(g.Items) > 0 && AgentIsRichCommentary(g.Items[0].Text) {
				standaloneRichGroups = append(standaloneRichGroups, g)
			} else {
				nonRich = append(nonRich, g)
			}
		}
		if len(standaloneRichGroups) > 0 && len(nonRich) > 0 {
			workedGroups = nonRich
		} else {
			standaloneRichGroups = nil
		}
	}

	duration := sum.TraceDurMs
	if duration <= 0 {
		for _, g := range groups {
			duration += g.DurationMs
		}
	}
	if liveMs := sv.Disclosures.TraceLiveElapsedMs[traceKey]; liveMs > duration {
		duration = liveMs
	}
	answerStreaming := seg.AnswerItem != nil && (!seg.AnswerItem.Completed || seg.AnswerItem.Status == "running")
	label := AgentToolGroupSummary(tx, projectRoot, seg.TraceItems)
	if !answerStreaming && duration > 0 {
		label = tx.AgentWorkedFor(FormatAgentWorkDuration(duration))
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)
	bodyProg := a.Host.AgentProgress(col, "worked-open-"+traceKey, workedExpanded, c)
	if pv != nil && ((workedExpanded && bodyProg < 0.999) || (!workedExpanded && bodyProg > 0.005)) {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
	col.Children(func() {
		ui.Column(c.Key("worked-disclosure-" + traceKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			accessLabel := kit.FirstNonEmptyString(agentTraceSummaryLabel(tx, seg.TraceItems), label)
			ui.Row(c.Key("worked-for-wrap-" + traceKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("worked-for-"+traceKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
					Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
					MinWidth(0).Shrink(1).Label(accessLabel)
				TrackAgentDisclosureAnchor(pv, "worked:"+traceKey, row)
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					activeRow := row.Hovered() || row.Pressed()
					labelCol := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
					chevCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
					labelmotion.RenderMorphLabel(c, "worked-label-"+traceKey, label, traceFont, labelCol,
						labelmotion.Style{DisableMotion: disableMotion}).Shrink(1)
					kit.RenderAgentTraceChevron(c, bodyProg*90, chevCol)
				})
				row.OnClick(func() {
					next := !workedExpanded
					ArmAgentDisclosureAnchor(pv, "worked:"+traceKey, row, disableMotion)
					if pv != nil && pv.Scroll.MaxY > 2 {
						pv.Creating.PinnedBottom = false
					}
					if sv.Disclosures.WorkedFor == nil {
						sv.Disclosures.WorkedFor = make(map[string]bool)
					}
					sv.Disclosures.WorkedFor[traceKey] = next
					if next {
						sv.Disclosures.DisclosureExpandSeq++
					} else if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				})
			})
			if workedExpanded || bodyProg > 0.005 {
				clip := ui.Column(c.Key("worked-clip-" + traceKey)).FillWidth().MinWidth(0).Shrink(0)
				var inner ui.Element
				clip.Children(func() {
					inner = ui.Column(c.Key("worked-body-"+traceKey)).FillWidth().MinWidth(0).Shrink(0).
						Padding(3, 0, 4, 16).Gap(2)
					inner.Translate(0, (1-bodyProg)*-4)
					inner.Opacity(max(0, min(1, bodyProg)))
					inner.Children(func() {
						a.renderAgentTimelineGroups(c, tc, workedGroups, forceGroupsOpen, true, 0)
					})
				})
				if bodyProg < 0.999 {
					clip.ClipY().Height(max(0, bodyProg) * inner.LayoutBounds().H).IgnoreInput(!workedExpanded)
				}
			}
		})
		if !workedExpanded && bodyProg <= 0.005 {
			bg := agentBackgroundRunningItems(seg.TraceItems)
			deliv := agentCollapsedDeliverableItems(sv, seg)
			if len(bg) > 0 || len(deliv) > 0 {
				mdOpts := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{T: t, P: p, Tones: tones, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})
				for _, it := range bg {
					a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, Item: it, showStepTimer: true})
				}
				for _, it := range deliv {
					a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, Item: it, showStepTimer: true})
				}
			}
		}
		for _, sg := range standaloneSubagents {
			a.RenderAgentTimelineGroup(c, tc, sg, false, false, 0)
		}
		for _, rg := range standaloneRichGroups {
			a.RenderAgentTimelineGroup(c, tc, rg, false, false, 0)
		}
	})
}

// renderCodexTurnTrace renders one turn's trace as compact single-line rows
// while running (avoiding auto-expand/collapse height swings), then settles
// smoothly into a "Worked for" summary once the final answer begins.
func (a *Controller) RenderAgentTurnTrace(c *ui.Context, tc AgentTimelineTraceCtx, sessionID string, seg AgentTurnSegment, sum AgentTurnTraceSummary) {
	sv, traceKey := tc.Sv, tc.TraceKey
	groups := sv.cachedTimelineGroupsFor(traceKey, seg)
	running := sum.AnyTraceRunning
	forceGroupsOpen := sv.Disclosures.ExpandedThoughts[traceKey]
	a.RecordAgentTraceRenderDiag(AgentTraceDiagArgs{
		SessionID: sessionID, Sv: sv, TraceKey: traceKey, Seg: seg, Groups: groups,
		WorkedExpanded: sv.Disclosures.WorkedFor[traceKey] || forceGroupsOpen, Running: running, Sum: sum,
	})
	if running {
		a.renderRunningTurnTrace(c, tc, sessionID, seg, sum, groups)
		return
	}
	if len(groups) == 0 {
		return
	}
	workedExpanded, glintProg := syncSettledTurnTraceState(c, sv, traceKey, seg, groups, a.Host.AgentMotionDisabled(c))

	if len(groups) == 1 && groups[0].Kind == AgentTimelineThinking {
		if groups[0].DurationMs <= 0 {
			groups[0].DurationMs = sum.TraceDurMs
		}
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	onlyText := true
	onlySubagents := true
	hasSchedulerEvent := false
	hasAnsweredInput := false
	for _, g := range groups {
		if g.Kind != AgentTimelineText {
			onlyText = false
		}
		if g.Kind != agentTimelineSubagents {
			onlySubagents = false
		}
		if g.Kind == AgentTimelineSchedulerEvent {
			hasSchedulerEvent = true
		}
		if g.Kind == agentTimelineAnsweredInput {
			hasAnsweredInput = true
		}
	}
	if onlyText || hasSchedulerEvent || hasAnsweredInput {
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	if (len(groups) == 1 && groups[0].Kind == AgentTimelineTools && len(groups[0].Items) == 1 && !workedExpanded) || onlySubagents {
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderAgentTimelineGroups(c, tc, groups, false, false, glintProg)
		})
		return
	}
	a.renderWorkedForDisclosure(c, tc, seg, sum, groups, workedExpanded)
}

func agentIsMarkdownHeadingLine(line string) bool {
	hashes := 0
	for hashes < len(line) && line[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 || hashes >= len(line) {
		return false
	}
	if line[hashes] != ' ' && line[hashes] != '\t' {
		return false
	}
	return strings.TrimSpace(line[hashes:]) != ""
}
