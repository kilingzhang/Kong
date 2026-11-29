package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	translationui "kong/internal/ui/chat/translation"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
	"time"
)

func agentAnyItemDetailTruncated(items []*agentRenderItem) *agentRenderItem {
	for _, it := range items {
		if it != nil && it.DetailMeta.DetailTruncated {
			return it
		}
	}
	return nil
}

type agentTimelineTraceCtx struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	tx          locales.Messages
	pv          *agentPaneView
	blockID     string
	sv          *agentSessionView
	projectRoot string
	traceKey    string
}

type agentThoughtDisclosureSpec struct {
	stateKey   string
	items      []*agentRenderItem
	durationMs int64
	glintProg  float32
	running    bool
	forceOpen  bool
}

type agentTimelineBodySpec struct {
	stateKey  string
	prog      float32
	maxHeight float32
	expanded  bool
	follow    bool
}

func (a *app) renderAgentThoughtDisclosure(
	c *ui.Context, tc agentTimelineTraceCtx, mdOpts *markdown.Options, spec agentThoughtDisclosureSpec,
) {
	t, p, tones, tx := tc.t, tc.p, tc.tones, tc.tx
	pv, blockID, sv, projectRoot := tc.pv, tc.blockID, tc.sv, tc.projectRoot
	stateKey, items, running, durationMs, forceOpen, glintProg := spec.stateKey, spec.items, spec.running, spec.durationMs, spec.forceOpen, spec.glintProg
	_ = projectRoot
	_ = glintProg
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	body := agentThoughtGroupBody(items)
	truncItem := agentAnyItemDetailTruncated(items)
	hasBody := body != "" || truncItem != nil
	gs := sv.timelineGroupState(stateKey)
	expanded := agentResolveGroupExpanded(gs, forceOpen) && hasBody
	sessID := ""
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	if expanded && truncItem != nil && sessID != "" {
		for _, it := range items {
			if it != nil && it.DetailMeta.DetailTruncated && !it.DetailMeta.DetailLoading && !it.DetailMeta.DetailError {
				a.agentPullItemDetailDeferred(sessID, it.TurnID, it.ID)
			}
		}
	}
	label := tx.AgentThoughtDone()
	if running {
		activeID := ""
		if len(items) > 0 && items[len(items)-1] != nil {
			activeID = agentchat.ItemKey(items[len(items)-1])
		}
		rawMs := agentLiveThinkingRawElapsedMs(c, gs, activeID, items)
		if rawMs < 1000 {
			label = tx.AgentThinkingBare()
		} else {
			label = tx.AgentThinkingFor(formatAgentWorkDuration(rawMs))
		}
	} else if durationMs > 0 {
		label = tx.AgentThoughtFor(formatAgentWorkDuration(durationMs))
	}
	ui.Column(c.Key("timeline-group-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var rowProg float32
		ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(label)
			trackAgentDisclosureAnchor(pv, "thought:"+stateKey, row)
			rowProg = a.agentProgress(row, "timeline-expand-"+stateKey, expanded, c)
			if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
				pv.scrollAnchor.disclosureAnimating = true
			}
			if hasBody {
				if row.Pressed() {
					row.Background(p.Pressed)
				} else if kit.TouchHover(c, row) {
					row.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
			}
			row.Children(func() {
				activeRow := hasBody && (kit.TouchHover(c, row) || row.Pressed())
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				chevCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				if running {
					renderAgentTimelineLoader(c, sessID, traceFont, t.Dark, p, disableMotion)
				}
				labelmotion.RenderMorphLabel(c, "work-label-"+stateKey, label, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, running, disableMotion)).Shrink(1)
				if hasBody {
					kit.RenderAgentTraceChevron(c, rowProg*90, chevCol)
				}
			})
			if hasBody {
				row.OnClick(func() {
					a.wsCtrl().TouchHapticSelection(c)
					next := !expanded
					armAgentDisclosureAnchor(pv, "thought:"+stateKey, row, disableMotion)
					if next {
						gs.override = 1
						sv.Disclosures.DisclosureExpandSeq++
						if truncItem != nil && sessID != "" {
							for _, it := range items {
								if it != nil && it.DetailMeta.DetailTruncated {
									it.DetailMeta.DetailError = false
									a.agentPullItemDetail(sessID, it.TurnID, it.ID)
								}
							}
						}
					} else {
						gs.override = -1
						if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
							pv.scrollAnchor.holdScrollFrames = 2
						}
					}
				})
			}
		})
		if hasBody && (expanded || rowProg > 0.005) {
			a.renderAgentTimelineBody(c, tc, agentTimelineBodySpec{stateKey: stateKey, prog: rowProg, expanded: expanded, maxHeight: 200, follow: running}, func() {
				if body != "" {
					if running {
						reveal := mdOpts.Reveal
						mdOpts.Reveal = agentStreamReveal
						if disableMotion {
							mdOpts.Reveal = agentInstantReveal
						}
						thMd := workbench.RenderMarkdown(c, body, mdOpts, true)
						if pv != nil && !noteChatStreamReveal(pv, thMd) {
							pv.creating.streamingActive = true
						}
						mdOpts.Reveal = reveal
					} else {
						thMd := workbench.RenderMarkdown(c, body, mdOpts, false)
						noteChatStreamReveal(pv, thMd)
					}
				}
				if truncItem != nil {
					a.renderAgentItemPullStatus(c, agentItemPullStatusArgs{t: t, p: p, tones: tones, tx: tx, sessionID: sessID, sv: sv, item: truncItem, key: "thought-pull-" + stateKey})
				}
			})
		}
	})
}

func (a *app) renderAgentWorkItemsChronological(
	c *ui.Context, tc agentTimelineTraceCtx, mdOpts *markdown.Options,
	items []*agentRenderItem, forceOpen bool, firstGlintProg float32,
) {
	t, p, tones, tx := tc.t, tc.p, tc.tones, tc.tx
	pv, blockID, sv, projectRoot, traceKey := tc.pv, tc.blockID, tc.sv, tc.projectRoot, tc.traceKey
	renderedFirst := false
	for i := 0; i < len(items); {
		it := items[i]
		if it == nil {
			i++
			continue
		}
		gp := float32(0)
		if !renderedFirst {
			gp = firstGlintProg
			renderedFirst = true
		}
		if it.Kind == "thought" {
			j := i + 1
			var sub []*agentRenderItem
			subRunning := false
			var subDur int64
			for k := i; k < len(items) && items[k] != nil && items[k].Kind == "thought"; k++ {
				j = k + 1
				sub = append(sub, items[k])
				if !items[k].Completed || items[k].Status == "running" {
					subRunning = true
				}
				if items[k].DurationMs > 0 {
					subDur += items[k].DurationMs
				}
			}
			if subRunning {
				for m := j; m < len(items); m++ {
					if items[m] != nil && items[m].Completed && items[m].Status != "running" {
						subRunning = false
						break
					}
				}
			}
			a.renderAgentThoughtDisclosure(c, tc, mdOpts, agentThoughtDisclosureSpec{stateKey: traceKey + ":subthink:" + agentchat.ItemKey(it), items: sub, running: subRunning, durationMs: subDur, forceOpen: forceOpen, glintProg: gp})
			i = j
			continue
		}
		a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: it, glintProg: gp})
		i++
	}
}

func (a *app) renderAgentTimelineGroup(c *ui.Context, tc agentTimelineTraceCtx, g agentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	t, p, tones, tx := tc.t, tc.p, tc.tones, tc.tx
	pv, blockID, sv, projectRoot, traceKey := tc.pv, tc.blockID, tc.sv, tc.projectRoot, tc.traceKey
	mdOpts := a.agentTraceMarkdownOptions(c, agentMarkdownOptsArgs{t: t, p: p, tones: tones, pv: pv, blockID: blockID, projectRoot: projectRoot, tx: tx})
	switch g.Kind {
	case agentTimelineText:
		var first *agentRenderItem
		body := ""
		if len(g.Items) > 0 && g.Items[0] != nil {
			first = g.Items[0]
			body = strings.TrimSpace(a.translation().AssistantDisplayTextForRender(translationItemSnapshot(first)))
		}
		if body == "" && (first == nil || !first.DetailMeta.DetailTruncated) {
			return
		}
		sessID := ""
		engine := ""
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
			engine = a.effectivePaneEngine(blk, pv)
		}
		commCol := ui.Column(c.Key("timeline-text-"+g.Key)).FillWidth().MinWidth(0).Padding(3, 6, 3, 2).Gap(4)
		commHovered := commCol.Hovered() || kit.UsesTouchControls(c)
		disableMotion := a.agentMotionDisabled(c)
		commCol.Children(func() {
			if body != "" {
				snap := translationItemSnapshot(first)
				if _, _, isBilingual := a.translation().BilingualOverlayText(snap); isBilingual {
					var paneTr *translationui.PaneState
					if pv != nil {
						paneTr = &pv.transUI
					}
					a.translation().RenderBilingualMarkdown(c, translationui.BilingualOpts{
						T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
						CardBg: tones.CardBg, CardBorder: tones.CardBorder, BlockID: blockID,
						Pane: paneTr, KeyPrefix: "comm-bi-" + g.Key, Item: snap,
						RenderText: body, MdOpts: mdOpts, Trace: true,
					})
				} else {
					workbench.RenderMarkdown(c, body, mdOpts, false)
				}
			}
			if first != nil && first.DetailMeta.DetailTruncated {
				a.renderAgentItemPullStatus(c, agentItemPullStatusArgs{t: t, p: p, tones: tones, tx: tx, sessionID: sessID, sv: sv, item: first, key: "commentary-pull-" + g.Key})
			}
			if first != nil {
				snap := translationItemSnapshot(first)
				var paneTr *translationui.PaneState
				if pv != nil {
					paneTr = &pv.transUI
				}
				a.translation().RenderAssistantOverlay(c, translationui.AssistantOverlayOpts{
					T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
					CardBg: tones.CardBg, CardBorder: tones.CardBorder, Tx: tx,
					Pane: paneTr, SessionID: sessID, EffEngine: engine, Item: snap, DisableMotion: disableMotion,
				})
				if commHovered {
					a.translation().RenderHoverActionButton(c, translationui.HoverBtnOpts{
						P: p, Secondary: tones.Secondary, Tx: tx, SessionID: sessID, Engine: engine, Item: snap, DisableMotion: disableMotion,
					})
				}
			}
		})
		return
	case agentTimelineThinking:
		a.renderAgentThoughtDisclosure(c, tc, mdOpts, agentThoughtDisclosureSpec{stateKey: traceKey + ":think:" + g.Key, items: g.Items, running: g.Running, durationMs: g.DurationMs, forceOpen: forceOpen, glintProg: glintProg})
		return
	case agentTimelineSubagents:
		a.companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, SessionView: sv, TraceKey: traceKey,
			GroupKey: g.Key, Items: toCompanionRenderItems(g.Items), ForceOpen: forceOpen,
		})
		return
	case agentTimelineSchedulerEvent:
		if len(g.Items) > 0 && g.Items[0] != nil {
			switch g.Items[0].Kind {
			case agentproto.TurnItemKindExtensionArtifact:
				a.subsystems.extUI.RenderArtifactCard(c, extensionsui.ArtifactCardRenderOpts{
					Theme: t, Palette: p, CardBorder: tones.CardBorder, Secondary: tones.Secondary,
					Tx: tx, BlockID: blockID, ItemKey: agentchat.ItemKey(g.Items[0]),
					Card: g.Items[0].ArtifactCard, AutoOpen: g.Items[0] == sv.LatestArtideckReview,
					StatusLabel: extensionsui.ArtideckReviewStatus(g.Items[0].ArtifactCard, tx),
				})
			case agentproto.TurnItemKindExtensionEvent:
				a.subsystems.extUI.RenderEventCard(c, extensionsui.EventCardRenderOpts{
					Palette: p, CardBorder: tones.CardBorder, Secondary: tones.Secondary,
					Tx: tx, BlockID: blockID, ItemKey: agentchat.ItemKey(g.Items[0]), Event: g.Items[0].ExtensionEvent,
				})
			default:
				a.toolCards().RenderSchedulerEventCard(c, toolcards.SchedulerEventCardArgs{
					T: t, P: p, Tones: tones, Tx: tx,
					Session: &toolCardSession{a: a, sv: sv, item: g.Items[0]},
					BlockID: blockID, Item: toToolCardItem(g.Items[0]),
				})
			}
		}
		return
	case agentTimelineAnsweredInput:
		if len(g.Items) > 0 && g.Items[0] != nil && g.Items[0].AnsweredInput != nil {
			rec := g.Items[0].AnsweredInput
			cardID := kit.FirstNonEmptyString(rec.ID, strings.TrimPrefix(g.Items[0].ID, "answered-input:"), g.Key)
			var at time.Time
			if rec.AtMs > 0 {
				at = time.UnixMilli(rec.AtMs)
			}
			a.approvals().RenderAnsweredInputCard(c, p, tones, tx, cardID, agentAnsweredUserInput{
				Questions: rec.Questions,
				Answers:   rec.Answers,
				At:        at,
				TurnID:    kit.FirstNonEmptyString(rec.TurnID, g.Items[0].TurnID),
				ItemID:    rec.ItemID,
			})
		}
		return
	case agentTimelineTools:
		if len(g.Items) == 1 {
			a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: g.Items[0], glintProg: glintProg, showStepTimer: true})
			return
		}
		a.renderAgentTimelineToolsGroup(c, tc, mdOpts, g, forceOpen, flattenTools, glintProg)
		return
	}
}

func (a *app) renderAgentTimelineToolsGroup(c *ui.Context, tc agentTimelineTraceCtx, mdOpts *markdown.Options, g agentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	t, p, tx := tc.t, tc.p, tc.tx
	pv, blockID, sv, projectRoot, traceKey := tc.pv, tc.blockID, tc.sv, tc.projectRoot, tc.traceKey
	disableMotion := a.agentMotionDisabled(c)
	traceFont := a.scaledDocFont(13.5)
	st := inspectAgentWorkGroup(g.Items)
	if (flattenTools || st.toolCount == 1) && !g.Running {
		a.renderAgentWorkItemsChronological(c, tc, mdOpts, g.Items, forceOpen, glintProg)
		return
	}
	anyChildExpanded := false
	for _, it := range g.Items {
		if it != nil && sv.isToolExpanded(it) {
			anyChildExpanded = true
			break
		}
	}
	stateKey := traceKey + ":think:" + g.Key
	gs := sv.timelineGroupState(stateKey)
	expanded := agentResolveGroupExpanded(gs, forceOpen || anyChildExpanded)
	label := agentToolGroupSummary(tx, projectRoot, g.Items)
	groupShimmer := false
	showingLiveThought := false
	var groupLiveMs int64
	if g.Running {
		switch {
		case st.activeTool != nil:
			if current := agentToolStepLabel(tx, projectRoot, st.activeTool); strings.TrimSpace(current) != "" {
				label = current
			}
			groupShimmer = true
			groupLiveMs = agentLiveGroupElapsedMs(c, gs, stateKey, g.Items)
			if groupLiveMs > 0 {
				if sv.Disclosures.TraceLiveElapsedMs == nil {
					sv.Disclosures.TraceLiveElapsedMs = make(map[string]int64)
				}
				if groupLiveMs > sv.Disclosures.TraceLiveElapsedMs[traceKey] {
					sv.Disclosures.TraceLiveElapsedMs[traceKey] = groupLiveMs
				}
			}
		case st.runningTailThought != nil:
			rawMs := agentLiveThinkingRawElapsedMs(c, gs, agentchat.ItemKey(st.runningTailThought), []*agentRenderItem{st.runningTailThought})
			if rawMs < 1000 && st.toolCount > 0 {
				if rawMs > 0 && !c.WindowHidden() {
					c.After(time.Duration(1000-rawMs) * time.Millisecond)
				}
			} else {
				showingLiveThought = true
				if rawMs < 1000 {
					label = tx.AgentThinkingBare()
				} else {
					label = tx.AgentThinkingFor(formatAgentWorkDuration(rawMs))
				}
			}
			groupShimmer = true
		}
	}
	stepsSuffix := ""
	if st.toolCount >= 2 {
		stepsSuffix = tx.AgentTraceSteps(st.toolCount)
	}
	accessLabel := label
	if stepsSuffix != "" {
		accessLabel = label + " " + stepsSuffix
	}
	ui.Column(c.Key("timeline-group-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var rowProg float32
		ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(accessLabel)
			trackAgentDisclosureAnchor(pv, "group:"+stateKey, row)
			rowProg = a.agentProgress(row, "timeline-expand-"+stateKey, expanded, c)
			if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
				pv.scrollAnchor.disclosureAnimating = true
			}
			if row.Pressed() {
				row.Background(p.Pressed)
			} else if kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
			row.Children(func() {
				if !expanded && st.hasFailed && !showingLiveThought {
					agentTraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(p.Danger)
					})
				}
				activeRow := kit.TouchHover(c, row) || row.Pressed()
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				if groupShimmer && !expanded {
					renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				}
				labelmotion.RenderMorphLabel(c, "work-label-"+stateKey, label, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, groupShimmer, disableMotion)).Shrink(1)
				if groupLiveMs >= 1000 {
					ui.Text(c, formatAgentWorkDuration(groupLiveMs)).FontSize(traceFont).
						TextColor(metaCol).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
				}
				if !expanded && st.hasFailed && !showingLiveThought {
					failBadge := tx.AgentToolFailed()
					if st.failedCount == 1 && st.failedExitCode != nil {
						failBadge = tx.AgentToolExitCode(strconv.Itoa(int(*st.failedExitCode)))
					}
					ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
						ui.Text(c, failBadge).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
					})
				}
				kit.RenderAgentTraceChevron(c, rowProg*90, metaCol)
			})
			row.OnClick(func() {
				a.wsCtrl().TouchHapticSelection(c)
				next := !expanded
				armAgentDisclosureAnchor(pv, "group:"+stateKey, row, disableMotion)
				if pv != nil && pv.scroll.MaxY > 2 {
					pv.creating.pinnedBottom = false
				}
				if next {
					gs.override = 1
					sv.Disclosures.DisclosureExpandSeq++
				} else {
					gs.override = -1
					if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
						pv.scrollAnchor.holdScrollFrames = 2
					}
				}
			})
		})
		if expanded || rowProg > 0.005 {
			a.renderAgentTimelineBody(c, tc, agentTimelineBodySpec{stateKey: stateKey, prog: rowProg, expanded: expanded}, func() {
				a.renderAgentWorkItemsChronological(c, tc, mdOpts, g.Items, forceOpen, 0)
			})
		} else if !expanded && rowProg <= 0.005 {
			bg := agentBackgroundRunningItems(g.Items)
			deliv := agentGroupCollapsedDeliverableItems(g.Items)
			if len(bg) > 0 || len(deliv) > 0 {
				for _, it := range bg {
					a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tc.tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: it, showStepTimer: true})
				}
				for _, it := range deliv {
					a.renderAgentTraceToolStep(c, agentTraceToolStepArgs{t: t, p: p, tones: tc.tones, tx: tx, traceMdOpts: mdOpts, pv: pv, blockID: blockID, sv: sv, projectRoot: projectRoot, item: it, showStepTimer: true})
				}
			}
		}
	})
}

func (a *app) renderAgentTimelineBody(c *ui.Context, tc agentTimelineTraceCtx, spec agentTimelineBodySpec, body func()) {
	t, p, tones, tx := tc.t, tc.p, tc.tones, tc.tx
	pv, blockID, sv, projectRoot := tc.pv, tc.blockID, tc.sv, tc.projectRoot
	stateKey, prog, expanded, maxHeight, follow := spec.stateKey, spec.prog, spec.expanded, spec.maxHeight, spec.follow
	_, _, _, _, _, _ = t, p, tx, pv, blockID, projectRoot
	_ = expanded
	clip := ui.Column(c.Key("timeline-clip-" + stateKey)).FillWidth().MinWidth(0).Shrink(0)
	var inner ui.Element
	clip.Children(func() {
		inner = ui.Column(c.Key("timeline-body-"+stateKey)).FillWidth().MinWidth(0).Shrink(0).
			Padding(3, 0, 4, 16).Gap(1)
		inner.Translate(0, (1-prog)*-4)
		inner.Opacity(max(0, min(1, prog)))
		inner.Children(func() {
			if maxHeight <= 0 {
				ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(body)
				return
			}
			gs := sv.timelineGroupState(stateKey)
			if gs.scroll == nil {
				gs.scroll = &ui.ScrollState{}
			}
			if !gs.followPrimed {
				gs.followPrimed = true
				gs.pinnedBottom = follow
			}
			if follow {
				if !gs.scroll.Scrolling() && gs.scroll.MaxY > 0 {
					distFromBottom := gs.scroll.MaxY - gs.scroll.Y
					if gs.pinnedBottom && distFromBottom > 1 {
						gs.pinnedBottom = false
					} else if !gs.pinnedBottom && distFromBottom <= 1 {
						gs.pinnedBottom = true
					}
				}
				if gs.pinnedBottom && !gs.scroll.Scrolling() {
					gs.scroll.Y = gs.scroll.MaxY
				}
			}
			sc := ui.Scroll(c.Key("timeline-scroll-"+stateKey)).FillWidth().MinWidth(0).
				MaxHeight(maxHeight).TrackScroll(gs.scroll).
				ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(tones))
			sc.Draw(func(_ *ui.Painter, _ ui.Rect) {
				if follow && gs.pinnedBottom && !gs.scroll.Scrolling() && gs.scroll.MaxY > gs.scroll.Y+0.5 {
					gs.scroll.Y = gs.scroll.MaxY
					c.Invalidate()
				}
			})
			sc.Children(func() {
				ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(body)
			})
		})
	})
	if prog < 0.999 {
		clip.ClipY().Height(max(0, prog) * inner.LayoutBounds().H).IgnoreInput(!expanded)
	}
}

func agentToolStepHasDetail(item *agentRenderItem) bool {
	if item == nil {
		return false
	}
	if item.DetailMeta.HasDetail || item.DetailMeta.DetailTruncated {
		return true
	}
	if strings.TrimSpace(item.ApprovalOutcome) != "" {
		return true
	}
	switch item.Kind {
	case "command":
		if strings.TrimSpace(item.Output) != "" {
			return true
		}
		return strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command)) != ""
	case "file_change":
		if len(item.Changes) > 1 {
			return true
		}
		for _, ch := range item.Changes {
			if strings.TrimSpace(ch.Diff) != "" {
				return true
			}
		}
		return false
	case "mcp_tool":
		return strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Output) != "" || strings.TrimSpace(item.Text) != "" || len(item.Media) > 0
	case "plan":
		return strings.TrimSpace(item.Text) != ""
	case "collab":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "" || len(item.Subagents) > 0
	case "web_search":
		return strings.TrimSpace(item.Output) != "" || toolcards.CommandClamped(item.Query)
	case "image_view":
		return strings.TrimSpace(item.Query) != ""
	default:
		if has, matched := agentTraceStepHasDetail(item); matched {
			return has
		}
		return false
	}
}

func agentStepPreviewTarget(projectRoot string, item *agentRenderItem) (kit.FilePreviewTarget, bool) {
	switch item.Kind {
	case "file_change":
		for _, ch := range item.Changes {
			if tgt, ok := kit.MakeFileChangePreviewTarget(ch, projectRoot); ok {
				return tgt, true
			}
		}
	case "image_view":
		if raw := strings.TrimSpace(item.Query); raw != "" {
			return kit.ParseFilePreviewTarget(raw, projectRoot)
		}
	case "command":
		for _, act := range item.Actions {
			if act.Kind == "read" && strings.TrimSpace(act.Path) != "" {
				if tgt, ok := kit.ParseFilePreviewTarget(act.Path, projectRoot); ok {
					return tgt, true
				}
			}
		}
	default:
		if tgt, ok, matched := agentTraceStepPreviewTarget(projectRoot, item); matched {
			return tgt, ok
		}
	}
	return kit.FilePreviewTarget{}, false
}

func agentJoinedStepDiff(item *agentRenderItem) string {
	var parts []string
	for _, ch := range item.Changes {
		rows, _, _, _ := kit.ParseFileChangeDiffRows(ch)
		if len(rows) > 0 {
			lines := make([]string, 0, len(rows))
			for _, r := range rows {
				lines = append(lines, r.Raw)
			}
			parts = append(parts, strings.Join(lines, "\n"))
		} else if d := strings.TrimSpace(ch.Diff); d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, "\n")
}

func (a *app) attachAgentStepContextMenu(el ui.Element, c *ui.Context, tx locales.Messages, blockID, projectRoot string, item *agentRenderItem) {
	if a.wsCtrl().UseTouchUI(c) {
		// Preserve native long-press text selection on touch screens instead of
		// intercepting long press with a context menu.
		return
	}
	services := c.Services()
	tgt, hasTarget := agentStepPreviewTarget(projectRoot, item)
	joinedDiff := agentJoinedStepDiff(item)
	cmdText := strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command))
	outText := strings.TrimSpace(item.Output)
	hasCommandCopy := item.Kind == "command" && (cmdText != "" || outText != "")
	hasFileActions := hasTarget || (item.Kind == "file_change" && joinedDiff != "")
	if !hasFileActions && !hasCommandCopy {
		return
	}

	canReveal := a.gwMgr().CanOpenInLocalHostShell(a.blockWorkspaceServerIDByID(blockID))
	el.ContextMenu(func(menu *ui.Menu) {
		if hasTarget {
			if menu.Item(tx.FilePreviewOpenSplit()).Chosen() {
				a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
				services.Invalidate()
			}
			if canReveal && menu.Item(tx.FilePreviewRevealInFinder()).Chosen() {
				if a.winLifecycle.runtimeReady {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(tgt.Path)
				}
			}
			if menu.Item(tx.AgentCopyPath()).Chosen() {
				services.WriteClipboard(tgt.Path)
			}
		}
		if item.Kind == "file_change" && joinedDiff != "" {
			if menu.Item(tx.AgentCopyDiff()).Chosen() {
				services.WriteClipboard(joinedDiff)
			}
		}
		if item.Kind == "command" {
			if cmdText != "" && menu.Item(tx.AgentCopyCommand()).Chosen() {
				services.WriteClipboard(cmdText)
			}
			if outText != "" && menu.Item(tx.AgentCopyOutput()).Chosen() {
				services.WriteClipboard(outText)
			}
		}
	})
}

type agentTraceStepView struct {
	itemKey      string
	label        string
	totalAdd     int
	totalDel     int
	stepLiveMs   int64
	stepProg     float32
	hasDetail    bool
	running      bool
	background   bool
	failed       bool
	stepExpanded bool
}

func (a *app) renderAgentTraceToolStep(c *ui.Context, args agentTraceToolStepArgs) {
	t, p, tones, tx, traceMdOpts, pv, blockID, sv, projectRoot, item, showStepTimer :=
		args.t, args.p, args.tones, args.tx, args.traceMdOpts, args.pv, args.blockID, args.sv, args.projectRoot, args.item, args.showStepTimer
	if item != nil && item.Kind == "subagent" {
		a.companion().RenderSubagentRow(c, companionui.SubagentRowArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, Item: toCompanionRenderItem(item),
		})
		return
	}
	label, _ := agentToolStepLabelParts(tx, projectRoot, item)
	hasDetail := agentToolStepHasDetail(item)
	running := (!item.Completed || item.Status == "running") && !(item.Kind == "plan" && item.Source != "proposed")
	background := running && item.Kind == "command" && item.Background
	failed := item.Status != "interrupted" && (item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0))

	totalAdd, totalDel := 0, 0
	for _, ch := range item.Changes {
		add, del := kit.EffectiveFileChangeCounts(ch)
		totalAdd += add
		totalDel += del
	}

	itemKey := agentchat.ItemKey(item)
	stepExpanded := sv.isToolExpanded(item)
	stepCol := ui.Column(c.Key("trace-step-" + itemKey)).Gap(0).MinWidth(0)
	tcItem := toToolCardItem(item)
	var image *toolcards.ImageView
	if item.Kind == "image_view" && hasDetail {
		_, overridden := sv.Disclosures.ExpandedTools[itemKey]
		if !overridden {
			_, overridden = sv.Disclosures.ExpandedTools[item.ID]
		}
		image = a.toolCards().LoadImageView(stepCol, blockID, projectRoot, tcItem, !c.WindowHidden() && (!overridden || stepExpanded))
		if !overridden && image.HasThumbnail() {
			stepExpanded = true
		}
	}
	stepProg := a.agentProgress(stepCol, "tool-open", stepExpanded && hasDetail, c)
	if pv != nil && ((stepExpanded && hasDetail && stepProg < 0.999) || (!stepExpanded && stepProg > 0.005)) {
		pv.scrollAnchor.disclosureAnimating = true
	}
	a.attachAgentStepContextMenu(stepCol, c, tx, blockID, projectRoot, item)

	stepCol.Children(func() {
		var stepLiveMs int64
		if showStepTimer && running {
			stepGs := sv.timelineGroupState("step-clock:" + itemKey)
			stepLiveMs = agentLiveGroupElapsedMs(c, stepGs, itemKey, []*agentRenderItem{item})
		}
		a.renderAgentTraceToolStepHeader(c, args, agentTraceStepView{
			itemKey: itemKey, label: label, totalAdd: totalAdd, totalDel: totalDel,
			stepLiveMs: stepLiveMs, stepProg: stepProg,
			hasDetail: hasDetail, running: running, background: background,
			failed: failed, stepExpanded: stepExpanded,
		})

		if stepExpanded && item.DetailMeta.DetailTruncated && !item.DetailMeta.DetailLoading && !item.DetailMeta.DetailError {
			if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
				a.agentPullItemDetailDeferred(blk.SessionID, item.TurnID, item.ID)
			}
		}

		if hasDetail && (stepExpanded || stepProg > 0.005) {
			clip := ui.Column(c.Key("tool-clip-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			var inner ui.Element
			clip.Children(func() {
				inner = ui.Column(c.Key("tool-inner-"+itemKey)).Padding(4, 0, 6, 0).FillWidth().MinWidth(0).Shrink(0)
				inner.Children(func() {
					a.toolCards().RenderToolCard(c, toolcards.CardArgs{
						T: t, P: p, Tones: tones, Tx: tx, TraceMdOpts: traceMdOpts,
						BlockID: blockID, Session: &toolCardSession{a: a, sv: sv, item: item},
						ProjectRoot: projectRoot, Item: tcItem, Image: image,
					})
				})
			})
			if stepProg < 0.999 {
				clip.ClipY().Height(max(0, stepProg) * inner.LayoutBounds().H).Opacity(max(0, min(1, stepProg))).IgnoreInput(!stepExpanded)
			}
		}
	})
}

func (a *app) renderAgentTraceToolStepHeader(c *ui.Context, args agentTraceToolStepArgs, step agentTraceStepView) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, item :=
		args.t, args.p, args.tones, args.tx, args.pv, args.blockID, args.sv, args.projectRoot, args.item
	itemKey, label, totalAdd, totalDel, stepLiveMs, stepProg :=
		step.itemKey, step.label, step.totalAdd, step.totalDel, step.stepLiveMs, step.stepProg
	hasDetail, running, background, failed, stepExpanded :=
		step.hasDetail, step.running, step.background, step.failed, step.stepExpanded
	declined := item.Status == "declined" || item.Status == "interrupted"
	disableMotion := a.agentMotionDisabled(c)
	stepFont := a.scaledDocFont(13.5)
	ui.Row(c.Key("trace-step-hdr-" + itemKey)).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
		btn := ui.ButtonBase(c.Key("trace-step-toggle-"+itemKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).
			Gap(4).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).Label(label)
		if hasDetail {
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, btn, 0.985, disableMotion)
		}
		btn.Children(func() {
			if background {
				agentTraceStatusGutter(c).Children(func() {
					ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent)
				})
			} else if !running && (failed || declined) {
				dotColor := tones.Tertiary
				if failed {
					dotColor = p.Danger
				} else {
					dotColor = p.Warning
				}
				agentTraceStatusGutter(c).Children(func() {
					ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(dotColor)
				})
			}

			activeRow := (kit.TouchHover(c, btn) || btn.Pressed()) && hasDetail
			labelColor := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
			metaColor := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
			if running && !background {
				renderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), stepFont, t.Dark, p, disableMotion)
			} else if item.Kind == "plan" {
				kit.AgentPlanIcon.DrawView(c, 13.5, metaColor, 0, false).Shrink(0)
			}
			labelmotion.RenderMorphLabel(c, "step-label-"+itemKey, label, stepFont, labelColor,
				kit.AgentShimmerStyle(t.Dark, p, labelColor, running, disableMotion)).MinWidth(0).Shrink(1)

			if stepLiveMs >= 1000 {
				ui.Text(c, formatAgentWorkDuration(stepLiveMs)).FontSize(stepFont).
					TextColor(metaColor).FontFeatures("tnum").SingleLine().Shrink(0).Padding(0, 0, 0, 3)
			}
			if totalAdd > 0 {
				ui.Text(c, "+"+strconv.Itoa(totalAdd)).FontSize(11.5).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if totalDel > 0 {
				ui.Text(c, "-"+strconv.Itoa(totalDel)).FontSize(11.5).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			a.renderStepInlineMetaSummary(c, t, p, tones, tx, projectRoot, item)
			if item.Status == "interrupted" {
				ui.Box(c).Padding(1, 5).Radius(4).Background(p.WarningContainer).Shrink(0).Children(func() {
					ui.Text(c, tx.AgentToolInterrupted()).FontSize(10).TextColor(p.WarningOnContainer).SingleLine()
				})
			} else if item.ExitCode != nil && *item.ExitCode != 0 {
				ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
					ui.Text(c, tx.AgentToolExitCode(strconv.Itoa(int(*item.ExitCode)))).FontSize(10).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
				})
			} else if item.Status == "failed" {
				ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
					ui.Text(c, tx.AgentToolFailed()).FontSize(10).TextColor(p.DangerOnContainer).SingleLine()
				})
			} else if item.Status == "declined" {
				ui.Box(c).Padding(1, 5).Radius(4).Background(p.WarningContainer).Shrink(0).Children(func() {
					ui.Text(c, tx.AgentToolDeclined()).FontSize(10).TextColor(p.WarningOnContainer).SingleLine()
				})
			}
			if hasDetail {
				chevColor := metaColor
				if failed {
					chevColor = p.Danger
				} else if declined {
					chevColor = p.Warning
				}
				kit.RenderAgentTraceChevron(c, stepProg*90, chevColor)
			}
		})
		if background && item.ID != "" && a.agentCanStopBackgroundTask(blockID) {
			a.renderAgentStopTaskButton(c, agentStopTaskButtonOpts{
				p: p, tones: tones, tx: tx,
				keyPrefix: "trace-step-stop-" + itemKey, confirmKey: blockID + ":cmd:" + item.ID, hint: tx.AgentStopCommandHint(),
				padX: 7, marginLeft: 4, disableMotion: disableMotion,
				onConfirm: func() { a.stopClaudeTaskForSession(blockID, item.ID) },
			})
		}
		if hasDetail {
			trackAgentDisclosureAnchor(pv, "step:"+itemKey, btn)
			btn.OnClick(func() {
				a.wsCtrl().TouchHapticSelection(c)
				next := !stepExpanded
				armAgentDisclosureAnchor(pv, "step:"+itemKey, btn, disableMotion)
				sv.setToolExpanded(item, next)
				sv.closeToolNavsForItem(itemKey)
				if item.ID != "" && item.ID != itemKey {
					sv.closeToolNavsForItem(item.ID)
				}
				if next {
					sv.setToolFullExpanded(item, false)
					delete(sv.toolScrolls, itemKey)
					if item.ID != "" {
						delete(sv.toolScrolls, item.ID)
					}
					sv.Disclosures.DisclosureExpandSeq++
					if item.DetailMeta.DetailTruncated {
						if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
							item.DetailMeta.DetailError = false
							a.agentPullItemDetail(blk.SessionID, item.TurnID, item.ID)
						}
					}
				} else if pv != nil && pv.scrollAnchor.holdScrollFrames < 2 {
					pv.scrollAnchor.holdScrollFrames = 2
				}
			})
		}
	})
}
