package main

import (
	"github.com/egoist/mygo/ui"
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

func renderAgentTimelineLoader(c *ui.Context, sessionID string, traceFont float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return renderSessionLoadingSprite(c, sessionID, agentTimelineLoaderSize(traceFont), dark, p, disableMotion).
		Margin(0, 3, 0, 0)
}

// renderCodexTurnTrace renders one turn's trace as compact single-line rows
// while running (avoiding auto-expand/collapse height swings), then settles
// smoothly into a "Worked for" summary once the final answer begins.
func (a *app) renderAgentTurnTrace(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, pv *agentPaneView, blockID string, sessionID string, sv *agentSessionView, projectRoot, traceKey string, seg agentTurnSegment, sum agentTurnTraceSummary) {
	groups := sv.cachedTimelineGroupsFor(traceKey, seg)
	running := sum.anyTraceRunning
	forceGroupsOpen := sv.disclosures.expandedThoughts[traceKey]
	workedExpanded := sv.disclosures.workedFor[traceKey] || forceGroupsOpen
	traceFont := a.scaledDocFont(13.5)
	a.recordAgentTraceRenderDiag(sessionID, sv, traceKey, seg, groups, workedExpanded, running, sum)
	if len(groups) == 0 {
		if running {
			if sv.disclosures.traceWasRunning == nil {
				sv.disclosures.traceWasRunning = make(map[string]bool)
			}
			sv.disclosures.traceWasRunning[traceKey] = true
			disableMotion := a.agentMotionDisabled(c)
			liveCol := agentTraceLabelColor(t.Dark, p, false)
			ui.Row(c.Key("trace-live-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
				MinHeight(workspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
				renderAgentTimelineLoader(c, firstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
				renderAgentMorphLabel(c, "trace-live-label-"+traceKey, tx.AgentWorkingLive(), traceFont, liveCol,
					agentShimmerStyle(t.Dark, p, liveCol, true, disableMotion)).Shrink(1)
			})
		}
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	glintProg := float32(0)
	if running {
		if sv.disclosures.traceWasRunning == nil {
			sv.disclosures.traceWasRunning = make(map[string]bool)
		}
		sv.disclosures.traceWasRunning[traceKey] = true
		if sv.disclosures.traceCompletedAt != nil {
			delete(sv.disclosures.traceCompletedAt, traceKey)
		}
	} else {
		if sv.disclosures.traceWasRunning[traceKey] {
			sv.disclosures.traceWasRunning[traceKey] = false
			// Preserve the user's manual expand choice across the live -> settled
			// transition so finishing a turn never slams shut a trace being read.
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
	}
	col := ui.Column(c.Key("turn-trace-" + traceKey)).Gap(5).MinWidth(0)

	if running {
		if a.prefs.Developer.MinimalStream && !forceGroupsOpen {
			col.Jump("worked-open-"+traceKey, 0)
			col.Children(func() {
				a.renderAgentMinimalRunningTrace(c, t, p, tones, tx, pv, blockID, sv, projectRoot, traceKey, seg, sum, groups)
			})
			return
		}
		// Prime worked-open at 1 while live trace rows are visible so settling
		// into "Worked for" glides cleanly instead of imploding in 1 frame.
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
			a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, groups, forceGroupsOpen, false, 0)
			if !anyGroupRunning && anyGroupExpanded {
				workCol := agentTraceLabelColor(t.Dark, p, false)
				ui.Row(c.Key("trace-post-work-"+traceKey)).MinWidth(0).MaxWidthPercent(100).
					MinHeight(workspaceControlSize(c, 26)).Padding(3, 0, 3, 0).Gap(4).AlignItems(ui.Center).Children(func() {
					renderAgentTimelineLoader(c, firstNonEmptyString(sessionID, a.agentBlockSessionID(blockID)), traceFont, t.Dark, p, disableMotion)
					renderAgentMorphLabel(c, "trace-post-work-label-"+traceKey, tx.AgentWorkingLive(), traceFont, workCol,
						agentShimmerStyle(t.Dark, p, workCol, true, disableMotion)).Shrink(1)
				})
			}
		})
		return
	}

	// A single thinking block is already the right disclosure level; it does
	// not need a "Worked for" wrapper above it.
	if len(groups) == 1 && groups[0].kind == agentTimelineThinking {
		if groups[0].durationMs <= 0 {
			groups[0].durationMs = sum.traceDurMs
		}
		col.Children(func() {
			a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	// Commentary is normal prose, not a disclosure; never hide it behind a
	// "Worked for" row.
	onlyText := true
	for _, g := range groups {
		if g.kind != agentTimelineText {
			onlyText = false
			break
		}
	}
	if onlyText {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	// Scheduler events (phase handoffs, soft-gate escalations, hot promotions,
	// failover switches, budget updates) must stay strictly interleaved in
	// chronological order with thoughts, tools, and messages.
	hasSchedulerEvent := false
	for _, g := range groups {
		if g.kind == agentTimelineSchedulerEvent {
			hasSchedulerEvent = true
			break
		}
	}
	if hasSchedulerEvent {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, groups, forceGroupsOpen, false, glintProg)
		})
		return
	}
	// A lone tool with no thinking or commentary is its own row, exactly like
	// the source timeline: no extra group header.
	if len(groups) == 1 && groups[0].kind == agentTimelineTools && len(groups[0].items) == 1 && !workedExpanded {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, groups, false, false, glintProg)
		})
		return
	}
	onlySubagents := true
	for _, g := range groups {
		if g.kind != agentTimelineSubagents {
			onlySubagents = false
			break
		}
	}
	if onlySubagents {
		col.Children(func() {
			a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, groups, false, false, glintProg)
		})
		return
	}

	workedGroups := groups
	var standaloneSubagents []agentTimelineGroup
	var nonSubagent []agentTimelineGroup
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

	var standaloneRichGroups []agentTimelineGroup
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
	bodyProg := a.agentProgress(col, "worked-open-"+traceKey, workedExpanded, c)
	if pv != nil && ((workedExpanded && bodyProg < 0.999) || (!workedExpanded && bodyProg > 0.005)) {
		pv.scrollAnchor.disclosureAnimating = true
	}
	col.Children(func() {
		ui.Column(c.Key("worked-disclosure-" + traceKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
			accessLabel := agentTraceSummaryLabel(tx, seg.traceItems)
			if accessLabel == "" {
				accessLabel = label
			}
			ui.Row(c.Key("worked-for-wrap-" + traceKey)).FillWidth().MinWidth(0).Children(func() {
				row := ui.ButtonBase(c.Key("worked-for-"+traceKey)).MaxWidthPercent(100).MinHeight(workspaceControlSize(c, 26)).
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
					labelCol := agentTraceLabelColor(t.Dark, p, activeRow)
					chevCol := agentTraceMetaColor(t.Dark, p, activeRow)
					renderAgentMorphLabel(c, "worked-label-"+traceKey, label, traceFont, labelCol,
						agentLabelStyle{DisableMotion: disableMotion}).Shrink(1)
					renderAgentTraceChevron(c, bodyProg*90, chevCol)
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
						a.renderAgentTimelineGroups(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, workedGroups, forceGroupsOpen, true, 0)
					})
				})
				if bodyProg < 0.999 {
					clip.ClipY().Height(max(0, bodyProg) * inner.LayoutBounds().H).IgnoreInput(!workedExpanded)
				}
			}
		})

		// Background commands and standalone deliverable items (generated images,
		// review exit summaries, user /! shell commands, and proposed plans in
		// plan-only turns) stay visible under the collapsed summary instead of
		// vanishing inside the disclosure.
		if !workedExpanded && bodyProg <= 0.005 {
			bg := agentBackgroundRunningItems(seg.traceItems)
			deliv := agentCollapsedDeliverableItems(sv, seg)
			if len(bg) > 0 || len(deliv) > 0 {
				mdOpts := a.agentTraceMarkdownOptions(c, t, p, tones, pv, blockID, projectRoot, tx)
				for _, it := range bg {
					a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, it, 0, true)
				}
				for _, it := range deliv {
					a.renderAgentTraceToolStep(c, t, p, tones, tx, mdOpts, pv, blockID, sv, projectRoot, it, 0, true)
				}
			}
		}

		for _, sg := range standaloneSubagents {
			a.renderAgentTimelineGroup(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, sg, false, false, 0)
		}
		for _, rg := range standaloneRichGroups {
			a.renderAgentTimelineGroup(c, agentTimelineTraceCtx{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, traceKey: traceKey}, rg, false, false, 0)
		}
	})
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
