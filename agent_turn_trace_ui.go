package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
)

func agentToolGroupCounts(items []*agentRenderItem) (reads, commands, edits int) {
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

func agentToolGroupSummary(tx locales.Messages, projectRoot string, items []*agentRenderItem) string {
	reads, commands, edits := agentToolGroupCounts(items)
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
				return agentToolStepLabel(tx, projectRoot, items[i])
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

func agentTraceStatusGutter(c *ui.Context) ui.Element {
	// The row's 6pt left padding leaves 3pt between this slot and the label.
	return ui.Box(c.Key("trace-status")).Absolute().Left(-9).Top(0).Bottom(0).
		Width(12).Center().IgnoreInput(true).AccessHidden(true)
}

func (a *app) agentBlockSessionID(blockID string) string {
	if a == nil || blockID == "" {
		return ""
	}
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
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

func renderAgentTimelineLoader(c *ui.Context, sessionID string, traceFont float32, dark bool, p kit.Palette, disableMotion bool) ui.Element {
	return kit.RenderSessionLoadingSprite(c, sessionID, agentTimelineLoaderSize(traceFont), dark, p, disableMotion).
		Margin(0, 3, 0, 0)
}

func syncSettledTurnTraceState(
	c *ui.Context,
	sv *agentSessionView,
	traceKey string,
	seg agentTurnSegment,
	groups []agentTimelineGroup,
	disableMotion bool,
) (workedExpanded bool, glintProg float32) {
	forceGroupsOpen := sv.disclosures.expandedThoughts[traceKey]
	workedExpanded = sv.disclosures.workedFor[traceKey] || forceGroupsOpen
	if sv.disclosures.traceWasRunning[traceKey] {
		sv.disclosures.traceWasRunning[traceKey] = false
		if !sv.disclosures.traceAutoInherited[traceKey] && !sv.disclosures.workedFor[traceKey] {
			userExpandedLive := false
			if sv.disclosures.timelineGroups != nil {
				if eph := sv.disclosures.timelineGroups[traceKey+":ephemeral"]; eph != nil && eph.override > 0 {
					userExpandedLive = true
				}
				if !userExpandedLive {
					for _, g := range groups {
						if gs := sv.disclosures.timelineGroups[traceKey+":think:"+g.key]; gs != nil && gs.override > 0 {
							userExpandedLive = true
							break
						}
					}
				}
			}
			if !userExpandedLive {
				for _, it := range seg.traceItems {
					if it != nil && sv.isToolExpanded(it) {
						userExpandedLive = true
						break
					}
				}
			}
			if userExpandedLive {
				if sv.disclosures.workedFor == nil {
					sv.disclosures.workedFor = make(map[string]bool)
				}
				if sv.disclosures.traceAutoInherited == nil {
					sv.disclosures.traceAutoInherited = make(map[string]bool)
				}
				sv.disclosures.workedFor[traceKey] = true
				sv.disclosures.traceAutoInherited[traceKey] = true
				workedExpanded = true
			}
		}
		if !disableMotion {
			if sv.disclosures.traceCompletedAt == nil {
				sv.disclosures.traceCompletedAt = make(map[string]time.Time)
			}
			sv.disclosures.traceCompletedAt[traceKey] = c.Now()
		}
	}
	if !disableMotion {
		if doneAt, ok := sv.disclosures.traceCompletedAt[traceKey]; ok {
			elapsed := c.Now().Sub(doneAt)
			if elapsed >= 0 && elapsed < 240*time.Millisecond {
				glintProg = 1 - float32(elapsed)/float32(240*time.Millisecond)
				c.AnimationFrame()
			} else {
				delete(sv.disclosures.traceCompletedAt, traceKey)
			}
		}
	} else if sv.disclosures.traceCompletedAt != nil {
		delete(sv.disclosures.traceCompletedAt, traceKey)
	}
	return workedExpanded, glintProg
}

func (a *app) renderRunningTurnTrace(
	c *ui.Context,
	tc agentTimelineTraceCtx,
	sessionID string,
	seg agentTurnSegment,
	sum agentTurnTraceSummary,
	groups []agentTimelineGroup,
) {
	sv, traceKey, t, p, tx, pv, blockID := tc.sv, tc.traceKey, tc.t, tc.p, tc.tx, tc.pv, tc.blockID
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	if len(groups) == 0 {
		if sv.disclosures.traceWasRunning == nil {
			sv.disclosures.traceWasRunning = make(map[string]bool)
		}
		sv.disclosures.traceWasRunning[traceKey] = true
		liveCol := kit.AgentTraceLabelColor(t.Dark, p, false)
		ui.Row(c.Key("trace-live-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
			MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
			renderAgentTimelineLoader(c, firstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
			labelmotion.RenderMorphLabel(c, "trace-live-label-"+traceKey, tx.AgentWorkingLive(), traceFont, liveCol,
				kit.AgentShimmerStyle(t.Dark, p, liveCol, true, disableMotion)).Shrink(1)
		})
		return
	}
	if sv.disclosures.traceWasRunning == nil {
		sv.disclosures.traceWasRunning = make(map[string]bool)
	}
	sv.disclosures.traceWasRunning[traceKey] = true
	if sv.disclosures.traceCompletedAt != nil {
		delete(sv.disclosures.traceCompletedAt, traceKey)
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)
	forceGroupsOpen := sv.disclosures.expandedThoughts[traceKey]
	if a.prefs.Developer.MinimalStream && !forceGroupsOpen {
		col.Jump("worked-open-"+traceKey, 0)
		col.Children(func() {
			a.renderAgentMinimalRunningTrace(c, agentMinimalTraceArgs{
				t: t, p: p, tones: tc.tones, tx: tx, pv: pv,
				blockID: blockID, sv: sv, projectRoot: tc.projectRoot,
				traceKey: traceKey, seg: seg, sum: sum, groups: groups,
			})
		})
		return
	}
	col.Jump("worked-open-"+traceKey, 1)
	anyGroupRunning := false
	anyGroupExpanded := forceGroupsOpen
	for _, g := range groups {
		if g.running {
			anyGroupRunning = true
		}
		if !anyGroupExpanded && sv.disclosures.timelineGroups != nil {
			if gs := sv.disclosures.timelineGroups[traceKey+":think:"+g.key]; gs != nil && gs.override > 0 {
				anyGroupExpanded = true
			}
		}
		if !anyGroupExpanded {
			for _, it := range g.items {
				if it != nil && sv.isToolExpanded(it) {
					anyGroupExpanded = true
					break
				}
			}
		}
	}
	col.Children(func() {
		a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, 0)
		showPostWork := !anyGroupRunning && (anyGroupExpanded || (len(groups) > 0 && groups[len(groups)-1].kind == agentTimelineAnsweredInput))
		if showPostWork {
			workCol := kit.AgentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				renderAgentTimelineLoader(c, firstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				labelmotion.RenderMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
					kit.AgentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
			})
		}
	})
}

func (a *app) renderWorkedForDisclosure(
	c *ui.Context,
	tc agentTimelineTraceCtx,
	seg agentTurnSegment,
	sum agentTurnTraceSummary,
	groups []agentTimelineGroup,
	workedExpanded bool,
) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey := tc.t, tc.p, tc.tones, tc.tx, tc.pv, tc.blockID, tc.sv, tc.projectRoot, tc.traceKey
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	forceGroupsOpen := sv.disclosures.expandedThoughts[traceKey]
	workedGroups := groups
	var standaloneSubagents, nonSubagent, standaloneRichGroups []agentTimelineGroup
	for _, g := range workedGroups {
		if g.kind == agentTimelineSubagents {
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
		var nonRich []agentTimelineGroup
		for _, g := range workedGroups {
			if g.kind == agentTimelineText && len(g.items) > 0 && agentIsRichCommentary(g.items[0].Text) {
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

	duration := sum.traceDurMs
	if duration <= 0 {
		for _, g := range groups {
			duration += g.durationMs
		}
	}
	if liveMs := sv.disclosures.traceLiveElapsedMs[traceKey]; liveMs > duration {
		duration = liveMs
	}
	answerStreaming := seg.answerItem != nil && (!seg.answerItem.Completed || seg.answerItem.Status == "running")
	label := agentToolGroupSummary(tx, projectRoot, seg.traceItems)
	if !answerStreaming && duration > 0 {
		label = tx.AgentWorkedFor(formatAgentWorkDuration(duration))
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)
	bodyProg := a.agentProgress(col, "worked-open-"+traceKey, workedExpanded, c)
	if pv != nil && ((workedExpanded && bodyProg < 0.999) || (!workedExpanded && bodyProg > 0.005)) {
		pv.scrollAnchor.disclosureAnimating = true
	}
	col.Children(func() {
		ui.Column(c.Key("worked-disclosure-" + traceKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			accessLabel := firstNonEmptyString(agentTraceSummaryLabel(tx, seg.traceItems), label)
			ui.Row(c.Key("worked-for-wrap-" + traceKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("worked-for-"+traceKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
					Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
					MinWidth(0).Shrink(1).Label(accessLabel)
				trackAgentDisclosureAnchor(pv, "worked:"+traceKey, row)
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
					armAgentDisclosureAnchor(pv, "worked:"+traceKey, row, disableMotion)
					if pv != nil && pv.scroll.MaxY > 2 {
						pv.creating.pinnedBottom = false
					}
					if sv.disclosures.workedFor == nil {
						sv.disclosures.workedFor = make(map[string]bool)
					}
					sv.disclosures.workedFor[traceKey] = next
					if next {
						sv.disclosures.disclosureExpandSeq++
					} else if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
						pv.scrollAnchor.holdScrollFrames = 2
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
			bg := agentBackgroundRunningItems(seg.traceItems)
			deliv := agentCollapsedDeliverableItems(sv, seg)
			if len(bg) > 0 || len(deliv) > 0 {
				mdOpts := a.agentTraceMarkdownOptions(c, agentMarkdownOptsArgs{t: t, p: p, tones: tones, pv: pv, blockID: blockID, projectRoot: projectRoot, tx: tx})
				for _, it := range bg {
					a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: it, showStepTimer: true})
				}
				for _, it := range deliv {
					a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: it, showStepTimer: true})
				}
			}
		}
		for _, sg := range standaloneSubagents {
			a.renderAgentTimelineGroup(c, tc, sg, false, false, 0)
		}
		for _, rg := range standaloneRichGroups {
			a.renderAgentTimelineGroup(c, tc, rg, false, false, 0)
		}
	})
}

// renderCodexTurnTrace renders one turn's trace as compact single-line rows
// while running (avoiding auto-expand/collapse height swings), then settles
// smoothly into a "Worked for" summary once the final answer begins.
func (a *app) renderAgentTurnTrace(c *ui.Context, tc agentTimelineTraceCtx, sessionID string, seg agentTurnSegment, sum agentTurnTraceSummary) {
	sv, traceKey := tc.sv, tc.traceKey
	groups := sv.cachedTimelineGroupsFor(traceKey, seg)
	running := sum.anyTraceRunning
	forceGroupsOpen := sv.disclosures.expandedThoughts[traceKey]
	a.recordAgentTraceRenderDiag(agentTraceDiagArgs{
		sessionID: sessionID, sv: sv, traceKey: traceKey, seg: seg, groups: groups,
		workedExpanded: sv.disclosures.workedFor[traceKey] || forceGroupsOpen, running: running, sum: sum,
	})
	if running {
		a.renderRunningTurnTrace(c, tc, sessionID, seg, sum, groups)
		return
	}
	if len(groups) == 0 {
		return
	}
	workedExpanded, glintProg := syncSettledTurnTraceState(c, sv, traceKey, seg, groups, a.agentMotionDisabled(c))

	if len(groups) == 1 && groups[0].kind == agentTimelineThinking {
		if groups[0].durationMs <= 0 {
			groups[0].durationMs = sum.traceDurMs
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
		if g.kind != agentTimelineText {
			onlyText = false
		}
		if g.kind != agentTimelineSubagents {
			onlySubagents = false
		}
		if g.kind == agentTimelineSchedulerEvent {
			hasSchedulerEvent = true
		}
		if g.kind == agentTimelineAnsweredInput {
			hasAnsweredInput = true
		}
	}
	if onlyText || hasSchedulerEvent || hasAnsweredInput {
		ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0).Children(func() {
			a.renderAgentTimelineGroups(c, tc, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	if (len(groups) == 1 && groups[0].kind == agentTimelineTools && len(groups[0].items) == 1 && !workedExpanded) || onlySubagents {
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
