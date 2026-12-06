package chat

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
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
	"time"
)

func agentAnyItemDetailTruncated(items []*AgentRenderItem) *AgentRenderItem {
	for _, it := range items {
		if it != nil && it.DetailMeta.DetailTruncated {
			return it
		}
	}
	return nil
}

type AgentTimelineTraceCtx struct {
	T                  *ui.Theme
	P                  kit.Palette
	Tones              kit.AgentTones
	Tx                 locales.Messages
	Pv                 *PaneView
	BlockID            string
	Sv                 *SessionView
	ProjectRoot        string
	TraceKey           string
	AutoOpenThoughtKey string
}

type agentThoughtOpenMode uint8

const (
	agentThoughtOpenDefault agentThoughtOpenMode = iota
	agentThoughtOpenAutoCompact
	agentThoughtOpenFull
)

type agentThoughtDisclosureSpec struct {
	stateKey   string
	items      []*AgentRenderItem
	DurationMs int64
	glintProg  float32
	Running    bool
	openMode   agentThoughtOpenMode
}

type agentTimelineBodySpec struct {
	stateKey  string
	prog      float32
	maxHeight float32
	Expanded  bool
	follow    bool
}

func (a *Controller) renderAgentThoughtDisclosure(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, spec agentThoughtDisclosureSpec,
) {
	t, p, tones, tx := tc.T, tc.P, tc.Tones, tc.Tx
	pv, blockID, sv, projectRoot := tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot
	stateKey, items, running, durationMs, openMode, glintProg := spec.stateKey, spec.items, spec.Running, spec.DurationMs, spec.openMode, spec.glintProg
	_ = projectRoot
	_ = glintProg
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	body := agentThoughtGroupBody(items)
	truncItem := agentAnyItemDetailTruncated(items)
	hasBody := body != "" || truncItem != nil
	gs := sv.TimelineGroupState(stateKey)
	expanded := AgentResolveGroupExpanded(gs, openMode != agentThoughtOpenDefault) && hasBody
	maxH := agentThoughtExpandedMaxHeight
	if openMode == agentThoughtOpenAutoCompact && gs.Override <= 0 {
		maxH = agentLiveThoughtMaxHeight
	}
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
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
		rawMs := AgentLiveThinkingRawElapsedMs(c, gs, activeID, items)
		if rawMs < 1000 {
			label = tx.AgentThinkingBare()
		} else {
			label = tx.AgentThinkingFor(FormatAgentWorkDuration(rawMs))
		}
	} else if durationMs > 0 {
		label = tx.AgentThoughtFor(FormatAgentWorkDuration(durationMs))
	}
	ui.Column(c.Key("timeline-group-" + stateKey)).FillWidth().MinWidth(0).Gap(0).Children(func() {
		var rowProg float32
		ui.Row(c.Key("timeline-row-wrap-" + stateKey)).FillWidth().MinWidth(0).Children(func() {
			row := ui.ButtonBase(c.Key("timeline-row-"+stateKey)).MaxWidthPercent(100).MinHeight(kit.WorkspaceControlSize(c, 26)).
				Padding(3, 8, 3, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center).Justify(ui.Start).
				MinWidth(0).Shrink(1).Label(label)
			TrackAgentDisclosureAnchor(pv, "thought:"+stateKey, row)
			rowProg = a.Host.AgentProgress(row, "timeline-expand-"+stateKey, expanded, c)
			if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
				pv.ScrollAnchor.DisclosureAnimating = true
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
					RenderAgentTimelineLoader(c, sessID, traceFont, t.Dark, p, disableMotion)
				}
				labelmotion.RenderMorphLabel(c, "work-label-"+stateKey, label, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, running, disableMotion)).Shrink(1)
				if hasBody {
					kit.RenderAgentTraceChevron(c, rowProg*90, chevCol)
				}
			})
			if hasBody {
				row.OnClick(func() {
					a.Host.TouchHapticSelection(c)
					next := !expanded
					ArmAgentDisclosureAnchor(pv, "thought:"+stateKey, row, disableMotion)
					if next {
						gs.Override = 1
						sv.Disclosures.DisclosureExpandSeq++
						if truncItem != nil && sessID != "" {
							for _, it := range items {
								if it != nil && it.DetailMeta.DetailTruncated {
									it.DetailMeta.DetailError = false
									a.AgentPullItemDetail(sessID, it.TurnID, it.ID)
								}
							}
						}
					} else {
						gs.Override = -1
						if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
							pv.ScrollAnchor.HoldScrollFrames = 2
						}
					}
				})
			}
		})
		if hasBody && (expanded || rowProg > 0.005) {
			a.renderAgentTimelineBody(c, tc, agentTimelineBodySpec{stateKey: stateKey, prog: rowProg, Expanded: expanded, maxHeight: maxH, follow: running}, func() {
				a.renderAgentQuietThoughtMarkdown(c, tc, mdOpts, body, running)
				if truncItem != nil {
					a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{T: t, P: p, Tones: tones, Tx: tx, SessionID: sessID, Sv: sv, Item: truncItem, Key: "thought-pull-" + stateKey})
				}
			})
		}
	})
}

func (a *Controller) renderAgentWorkItemsChronological(
	c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options,
	items []*AgentRenderItem, forceOpen bool, firstGlintProg float32,
) {
	t, p, tones, tx := tc.T, tc.P, tc.Tones, tc.Tx
	pv, blockID, sv, projectRoot, traceKey := tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot, tc.TraceKey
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
			var sub []*AgentRenderItem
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
			mode := agentThoughtOpenDefault
			if forceOpen {
				mode = agentThoughtOpenFull
			} else if tc.AutoOpenThoughtKey != "" && agentchat.ItemKey(it) == tc.AutoOpenThoughtKey {
				mode = agentThoughtOpenAutoCompact
			}
			a.renderAgentThoughtDisclosure(c, tc, mdOpts, agentThoughtDisclosureSpec{stateKey: traceKey + ":think:" + agentchat.ItemKey(it), items: sub, Running: subRunning, DurationMs: subDur, openMode: mode, glintProg: gp})
			i = j
			continue
		}
		if it.Kind == "compaction" {
			a.renderAgentInlineCompactionRow(c, tc, it)
			i++
			continue
		}
		a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, Item: it, glintProg: gp, showStepTimer: true})
		i++
	}
}

func (a *Controller) RenderAgentTimelineGroup(c *ui.Context, tc AgentTimelineTraceCtx, g AgentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	t, p, tones, tx := tc.T, tc.P, tc.Tones, tc.Tx
	pv, blockID, sv, projectRoot, traceKey := tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot, tc.TraceKey
	mdOpts := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{T: t, P: p, Tones: tones, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx})
	switch g.Kind {
	case AgentTimelineText:
		var first *AgentRenderItem
		body := ""
		if len(g.Items) > 0 && g.Items[0] != nil {
			first = g.Items[0]
			body = strings.TrimSpace(a.Host.Translation().AssistantDisplayTextForRender(a.TranslationSnapshotForBlock(blockID, first)))
		}
		if body == "" && (first == nil || !first.DetailMeta.DetailTruncated) {
			return
		}
		sessID := ""
		engine := ""
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
			engine = a.effectivePaneEngine(blk, pv)
		}
		commCol := ui.Column(c.Key("timeline-text-"+g.Key)).FillWidth().MinWidth(0).Padding(3, 6, 3, 2).Gap(4)
		commHovered := commCol.Hovered() || kit.UsesTouchControls(c)
		disableMotion := a.Host.AgentMotionDisabled(c)
		commCol.Children(func() {
			if body != "" {
				snap := a.TranslationSnapshotForBlock(blockID, first)
				if _, _, isBilingual := a.Host.Translation().BilingualOverlayText(snap); isBilingual {
					var paneTr *translationui.PaneState
					if pv != nil {
						paneTr = &pv.TransUI
					}
					a.Host.Translation().RenderBilingualMarkdown(c, translationui.BilingualOpts{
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
				a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{T: t, P: p, Tones: tones, Tx: tx, SessionID: sessID, Sv: sv, Item: first, Key: "commentary-pull-" + g.Key})
			}
			if first != nil {
				snap := a.TranslationSnapshotForBlock(blockID, first)
				var paneTr *translationui.PaneState
				if pv != nil {
					paneTr = &pv.TransUI
				}
				a.Host.Translation().RenderAssistantOverlay(c, translationui.AssistantOverlayOpts{
					T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
					CardBg: tones.CardBg, CardBorder: tones.CardBorder, Tx: tx,
					Pane: paneTr, SessionID: sessID, EffEngine: engine, Item: snap, DisableMotion: disableMotion,
				})
				if commHovered {
					a.Host.Translation().RenderHoverActionButton(c, translationui.HoverBtnOpts{
						P: p, Secondary: tones.Secondary, Tx: tx, SessionID: sessID, Engine: engine, Item: snap, DisableMotion: disableMotion,
					})
				}
			}
		})
		return
	case AgentTimelineThinking:
		mode := agentThoughtOpenDefault
		if forceOpen {
			mode = agentThoughtOpenFull
		} else if tc.AutoOpenThoughtKey != "" && g.Key == tc.AutoOpenThoughtKey {
			mode = agentThoughtOpenAutoCompact
		}
		a.renderAgentThoughtDisclosure(c, tc, mdOpts, agentThoughtDisclosureSpec{stateKey: traceKey + ":think:" + g.Key, items: g.Items, Running: g.Running, DurationMs: g.DurationMs, openMode: mode, glintProg: glintProg})
		return
	case agentTimelineSubagents:
		a.Host.Companion().RenderSubagentGroup(c, companionui.SubagentGroupArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, SessionView: sv, TraceKey: traceKey,
			GroupKey: g.Key, Items: ToCompanionRenderItems(g.Items), ForceOpen: forceOpen,
		})
		return
	case AgentTimelineSchedulerEvent:
		if len(g.Items) > 0 && g.Items[0] != nil {
			switch g.Items[0].Kind {
			case agentproto.TurnItemKindExtensionArtifact:
				a.Host.RenderExtensionArtifactCard(c, ExtensionArtifactCardOpts{
					Theme: t, Palette: p, CardBorder: tones.CardBorder, Secondary: tones.Secondary,
					Tx: tx, BlockID: blockID, ItemKey: agentchat.ItemKey(g.Items[0]),
					Card: g.Items[0].ArtifactCard, AutoOpen: g.Items[0] == sv.LatestArtideckReview,
					StatusLabel: a.Host.ArtideckReviewStatus(g.Items[0].ArtifactCard, tx),
				})
			case agentproto.TurnItemKindExtensionEvent:
				a.Host.RenderExtensionEventCard(c, ExtensionEventCardOpts{
					Palette: p, CardBorder: tones.CardBorder, Secondary: tones.Secondary,
					Tx: tx, BlockID: blockID, ItemKey: agentchat.ItemKey(g.Items[0]), Event: g.Items[0].ExtensionEvent,
				})
			case agentproto.TurnItemKindSessionProposal:
				sessID := ""
				if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
					sessID = blk.SessionID
				}
				ownerSID, _ := kit.SplitServerEntityID(sessID)
				RenderSessionProposalCard(c, SessionProposalCardOpts{
					Palette:    p,
					Tones:      kit.AgentTones(tones),
					Tx:         tx,
					ItemKey:    agentchat.ItemKey(g.Items[0]),
					Proposal:   g.Items[0].SessionProposal,
					BusyAction: a.SessionProposalBusyAction(g.Items[0].SessionProposal),
					OnStart: func(proposalID string) {
						a.AgentStartSessionProposal(sessID, proposalID, blockID)
					},
					OnDismiss: func(proposalID string) {
						a.AgentDismissSessionProposal(sessID, proposalID)
					},
					OnOpenSession: func(sessionID string) {
						targetSrv := ownerSID
						if g.Items[0].SessionProposal != nil {
							if s := strings.TrimSpace(g.Items[0].SessionProposal.ServerID); s != "" {
								targetSrv = s
							}
						}
						a.BindWorkspaceSession(kit.QualifyServerEntityID(targetSrv, sessionID), blockID)
					},
				})
			default:
				a.Host.ToolCards().RenderSchedulerEventCard(c, toolcards.SchedulerEventCardArgs{
					T: t, P: p, Tones: tones, Tx: tx,
					Session: NewToolCardSession(a, sv, g.Items[0]),
					BlockID: blockID, Item: ToToolCardItem(g.Items[0]),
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
			a.Host.Approvals().RenderAnsweredInputCard(c, p, tones, tx, cardID, AgentAnsweredUserInput{
				Questions: rec.Questions,
				Answers:   rec.Answers,
				At:        at,
				TurnID:    kit.FirstNonEmptyString(rec.TurnID, g.Items[0].TurnID),
				ItemID:    rec.ItemID,
			})
		}
		return
	case AgentTimelineTools:
		if len(g.Items) == 1 {
			a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{T: t, P: p, Tones: tones, Tx: tx, traceMdOpts: mdOpts, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, Item: g.Items[0], glintProg: glintProg, showStepTimer: true})
			return
		}
		if flattenTools {
			a.renderAgentWorkItemsChronological(c, tc, mdOpts, g.Items, forceOpen, glintProg)
			return
		}
		a.renderAgentTimelineToolsGroup(c, tc, mdOpts, g, forceOpen, glintProg)
	}
}

func (a *Controller) renderAgentTimelineToolsGroup(c *ui.Context, tc AgentTimelineTraceCtx, mdOpts *markdown.Options, g AgentTimelineGroup, forceOpen bool, glintProg float32) {
	t, p, tx := tc.T, tc.P, tc.Tx
	pv, blockID, sv, projectRoot, traceKey := tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot, tc.TraceKey
	disableMotion := a.Host.AgentMotionDisabled(c)
	traceFont := a.Host.ScaledDocFont(13.5)
	st := inspectAgentWorkGroup(g.Items)
	if st.toolCount == 1 && st.compactionCount == 0 && !g.Running {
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
	stateKey := traceKey + ":tools:" + g.Key
	gs := sv.TimelineGroupState(stateKey)
	if agentRevealPendingTargets(pv, g.Items) {
		// A pending banner reveal opens this group and leaves it open.
		if gs.Override != 1 {
			gs.Override = 1
		}
	}
	expanded := AgentResolveGroupExpanded(gs, forceOpen || anyChildExpanded)
	label := AgentToolGroupSummary(tx, projectRoot, g.Items)
	groupShimmer := false
	showingLiveThought := false
	var groupLiveMs int64
	if g.Running {
		switch {
		case st.activeTool != nil:
			if current := AgentToolStepLabel(tx, projectRoot, st.activeTool); strings.TrimSpace(current) != "" {
				label = current
			}
			groupShimmer = true
			groupLiveMs = AgentLiveGroupElapsedMs(c, gs, stateKey, g.Items)
			if groupLiveMs > 0 {
				if sv.Disclosures.TraceLiveElapsedMs == nil {
					sv.Disclosures.TraceLiveElapsedMs = make(map[string]int64)
				}
				if groupLiveMs > sv.Disclosures.TraceLiveElapsedMs[traceKey] {
					sv.Disclosures.TraceLiveElapsedMs[traceKey] = groupLiveMs
				}
			}
		case st.activeCompaction != nil:
			label = formatAgentCompactionNoticeText(tx, st.activeCompaction)
			groupShimmer = true
		case st.runningTailThought != nil:
			rawMs := AgentLiveThinkingRawElapsedMs(c, gs, agentchat.ItemKey(st.runningTailThought), []*AgentRenderItem{st.runningTailThought})
			if rawMs < 1000 && st.toolCount > 0 {
				if rawMs > 0 && !c.WindowHidden() {
					c.After(time.Duration(1000-rawMs) * time.Millisecond)
				}
			} else {
				showingLiveThought = true
				if rawMs < 1000 {
					label = tx.AgentThinkingBare()
				} else {
					label = tx.AgentThinkingFor(FormatAgentWorkDuration(rawMs))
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
			TrackAgentDisclosureAnchor(pv, "group:"+stateKey, row)
			rowProg = a.Host.AgentProgress(row, "timeline-expand-"+stateKey, expanded, c)
			if pv != nil && ((expanded && rowProg < 0.999) || (!expanded && rowProg > 0.005)) {
				pv.ScrollAnchor.DisclosureAnimating = true
			}
			if row.Pressed() {
				row.Background(p.Pressed)
			} else if kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, row, 0.985, disableMotion)
			row.Children(func() {
				if !expanded && st.hasFailed && !showingLiveThought {
					AgentTraceStatusGutter(c).Children(func() {
						ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(p.Danger)
					})
				}
				activeRow := kit.TouchHover(c, row) || row.Pressed()
				color := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				metaCol := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
				if groupShimmer && !expanded {
					RenderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), traceFont, t.Dark, p, disableMotion)
				}
				labelmotion.RenderMorphLabel(c, "work-label-"+stateKey, label, traceFont, color,
					kit.AgentShimmerStyle(t.Dark, p, color, groupShimmer, disableMotion)).Shrink(1)
				if groupLiveMs >= 1000 {
					ui.Text(c, FormatAgentWorkDuration(groupLiveMs)).FontSize(traceFont).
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
				a.Host.TouchHapticSelection(c)
				next := !expanded
				ArmAgentDisclosureAnchor(pv, "group:"+stateKey, row, disableMotion)
				if pv != nil && pv.Scroll.MaxY > 2 {
					pv.Creating.PinnedBottom = false
				}
				if next {
					gs.Override = 1
					sv.Disclosures.DisclosureExpandSeq++
				} else {
					gs.Override = -1
					if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
						pv.ScrollAnchor.HoldScrollFrames = 2
					}
				}
			})
		})
		if expanded || rowProg > 0.005 {
			a.renderAgentTimelineBody(c, tc, agentTimelineBodySpec{stateKey: stateKey, prog: rowProg, Expanded: expanded}, func() {
				a.renderAgentWorkItemsChronological(c, tc, mdOpts, g.Items, forceOpen, 0)
			})
		} else if !expanded && rowProg <= 0.005 {
			bg := agentBackgroundRunningItems(g.Items)
			deliv := agentGroupCollapsedDeliverableItems(g.Items)
			if len(bg) > 0 || len(deliv) > 0 {
				a.renderAgentBackgroundRunningSection(c, tc, mdOpts, bg, stateKey+":bg")
				for _, it := range deliv {
					a.RenderAgentTraceToolStep(c, AgentTraceToolStepArgs{T: t, P: p, Tones: tc.Tones, Tx: tx, traceMdOpts: mdOpts, Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: projectRoot, Item: it, showStepTimer: true})
				}
			}
		}
	})
}

func (a *Controller) renderAgentTimelineBody(c *ui.Context, tc AgentTimelineTraceCtx, spec agentTimelineBodySpec, body func()) {
	t, p, tones, tx := tc.T, tc.P, tc.Tones, tc.Tx
	pv, blockID, sv, projectRoot := tc.Pv, tc.BlockID, tc.Sv, tc.ProjectRoot
	stateKey, prog, expanded, maxHeight, follow := spec.stateKey, spec.prog, spec.Expanded, spec.maxHeight, spec.follow
	_, _, _, _, _, _ = t, p, tx, pv, blockID, projectRoot
	_ = expanded
	clip := ui.Column(c.Key("timeline-clip-" + stateKey)).FillWidth().MinWidth(0).Shrink(0)
	var inner ui.Element
	clip.Children(func() {
		inner = ui.Column(c.Key("timeline-body-"+stateKey)).FillWidth().MinWidth(0).Shrink(0).
			Padding(3, 0, 4, 16).Gap(1)
		inner.Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.H > 6 {
				pt.Fill(ui.Rect{X: r.X + 5, Y: r.Y + 3, W: 1, H: r.H - 6}, tones.Rail, 0.5)
			}
		})
		inner.Translate(0, (1-prog)*-4)
		inner.Opacity(max(0, min(1, prog)))
		inner.Children(func() {
			if maxHeight <= 0 {
				ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(body)
				return
			}
			gs := sv.TimelineGroupState(stateKey)
			if gs.Scroll == nil {
				gs.Scroll = &ui.ScrollState{}
			}
			settleSnap := !follow && gs.followPhase == 1
			if follow {
				if gs.followPhase != 1 {
					gs.followPhase = 1
					gs.PinnedBottom = gs.Scroll.MaxY <= 1 || gs.Scroll.MaxY-gs.Scroll.Y <= 1
				}
				if !gs.Scroll.Scrolling() && gs.Scroll.MaxY > 0 {
					distFromBottom := gs.Scroll.MaxY - gs.Scroll.Y
					if gs.PinnedBottom && distFromBottom > 1 {
						gs.PinnedBottom = false
					} else if !gs.PinnedBottom && distFromBottom <= 1 {
						gs.PinnedBottom = true
					}
				}
				if gs.PinnedBottom && !gs.Scroll.Scrolling() {
					gs.Scroll.Y = gs.Scroll.MaxY
				}
			} else {
				gs.followPhase = 2
				if settleSnap && gs.PinnedBottom && !gs.Scroll.Scrolling() {
					gs.Scroll.Y = gs.Scroll.MaxY
				}
			}
			sc := ui.Scroll(c.Key("timeline-scroll-"+stateKey)).FillWidth().MinWidth(0).
				MaxHeight(maxHeight).TrackScroll(gs.Scroll).
				ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(tones))
			sc.Draw(func(_ *ui.Painter, _ ui.Rect) {
				if (follow || settleSnap) && gs.PinnedBottom && !gs.Scroll.Scrolling() && gs.Scroll.MaxY > gs.Scroll.Y+0.5 {
					gs.Scroll.Y = gs.Scroll.MaxY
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

func agentToolStepHasDetail(item *AgentRenderItem) bool {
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

func agentStepPreviewTarget(projectRoot string, item *AgentRenderItem) (kit.FilePreviewTarget, bool) {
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

func agentJoinedStepDiff(item *AgentRenderItem) string {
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

func (a *Controller) attachAgentStepContextMenu(el ui.Element, c *ui.Context, tx locales.Messages, blockID, projectRoot string, item *AgentRenderItem) {
	if a.Host.UseTouchUI(c) {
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

	canReveal := a.gwMgr.CanOpenInLocalHostShell(a.Host.BlockWorkspaceServerIDByID(blockID))
	el.ContextMenu(func(menu *ui.Menu) {
		if hasTarget {
			if menu.Item(tx.FilePreviewOpenSplit()).Chosen() {
				a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
				services.Invalidate()
			}
			if canReveal && menu.Item(tx.FilePreviewRevealInFinder()).Chosen() {
				if a.Host.RuntimeReady() {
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
	Label        string
	totalAdd     int
	totalDel     int
	stepLiveMs   int64
	stepProg     float32
	hasDetail    bool
	Running      bool
	background   bool
	failed       bool
	stepExpanded bool
}

func (a *Controller) RenderAgentTraceToolStep(c *ui.Context, args AgentTraceToolStepArgs) {
	t, p, tones, tx, traceMdOpts, pv, blockID, sv, projectRoot, item, showStepTimer :=
		args.T, args.P, args.Tones, args.Tx, args.traceMdOpts, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.Item, args.showStepTimer
	if item != nil && item.Kind == "subagent" {
		a.Host.Companion().RenderSubagentRow(c, companionui.SubagentRowArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
			BlockID: blockID, Item: ToCompanionRenderItem(item),
		})
		return
	}
	if item != nil && item.Kind == "compaction" {
		a.renderAgentInlineCompactionRow(c, AgentTimelineTraceCtx{
			T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
			BlockID: blockID, Sv: sv, ProjectRoot: projectRoot,
		}, item)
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
	a.applyAgentItemReveal(c, p, pv, item, stepCol)
	tcItem := ToToolCardItem(item)
	var image *toolcards.ImageView
	if item.Kind == "image_view" && hasDetail {
		_, overridden := sv.Disclosures.ExpandedTools[itemKey]
		if !overridden {
			_, overridden = sv.Disclosures.ExpandedTools[item.ID]
		}
		image = a.Host.ToolCards().LoadImageView(stepCol, blockID, projectRoot, tcItem, !c.WindowHidden() && (!overridden || stepExpanded))
		if !overridden && image.HasThumbnail() {
			stepExpanded = true
		}
	}
	stepProg := a.Host.AgentProgress(stepCol, "tool-open", stepExpanded && hasDetail, c)
	if pv != nil && ((stepExpanded && hasDetail && stepProg < 0.999) || (!stepExpanded && stepProg > 0.005)) {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
	a.attachAgentStepContextMenu(stepCol, c, tx, blockID, projectRoot, item)

	stepCol.Children(func() {
		var stepLiveMs int64
		if showStepTimer && running {
			stepGs := sv.TimelineGroupState("step-clock:" + itemKey)
			stepLiveMs = AgentLiveGroupElapsedMs(c, stepGs, itemKey, []*AgentRenderItem{item})
		}
		a.renderAgentTraceToolStepHeader(c, args, agentTraceStepView{
			itemKey: itemKey, Label: label, totalAdd: totalAdd, totalDel: totalDel,
			stepLiveMs: stepLiveMs, stepProg: stepProg,
			hasDetail: hasDetail, Running: running, background: background,
			failed: failed, stepExpanded: stepExpanded,
		})

		if stepExpanded && item.DetailMeta.DetailTruncated && !item.DetailMeta.DetailLoading && !item.DetailMeta.DetailError {
			if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
				a.agentPullItemDetailDeferred(blk.SessionID, item.TurnID, item.ID)
			}
		}

		if hasDetail && (stepExpanded || stepProg > 0.005) {
			clip := ui.Column(c.Key("tool-clip-" + itemKey)).FillWidth().MinWidth(0).Shrink(0)
			var inner ui.Element
			clip.Children(func() {
				inner = ui.Column(c.Key("tool-inner-"+itemKey)).Padding(4, 0, 6, 0).FillWidth().MinWidth(0).Shrink(0)
				inner.Children(func() {
					a.Host.ToolCards().RenderToolCard(c, toolcards.CardArgs{
						T: t, P: p, Tones: tones, Tx: tx, TraceMdOpts: traceMdOpts,
						BlockID: blockID, Session: NewToolCardSession(a, sv, item),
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

func (a *Controller) renderAgentTraceToolStepHeader(c *ui.Context, args AgentTraceToolStepArgs, step agentTraceStepView) {
	t, p, tones, tx, pv, blockID, sv, projectRoot, item :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.Item
	itemKey, label, totalAdd, totalDel, stepLiveMs, stepProg :=
		step.itemKey, step.Label, step.totalAdd, step.totalDel, step.stepLiveMs, step.stepProg
	hasDetail, running, background, failed, stepExpanded :=
		step.hasDetail, step.Running, step.background, step.failed, step.stepExpanded
	declined := item.Status == "declined" || item.Status == "interrupted"
	disableMotion := a.Host.AgentMotionDisabled(c)
	stepFont := a.Host.ScaledDocFont(13.5)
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
				AgentTraceStatusGutter(c).Children(func() {
					ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent)
				})
			} else if !running && (failed || declined) {
				dotColor := tones.Tertiary
				if failed {
					dotColor = p.Danger
				} else {
					dotColor = p.Warning
				}
				AgentTraceStatusGutter(c).Children(func() {
					ui.Box(c).Size(4.5, 4.5).Radius(2.25).Background(dotColor)
				})
			}

			activeRow := (kit.TouchHover(c, btn) || btn.Pressed()) && hasDetail
			labelColor := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
			metaColor := kit.AgentTraceMetaColor(t.Dark, p, activeRow)
			if running && !background {
				RenderAgentTimelineLoader(c, a.agentBlockSessionID(blockID), stepFont, t.Dark, p, disableMotion)
			} else if item.Kind == "plan" {
				kit.AgentPlanIcon.DrawView(c, 13.5, metaColor, 0, false).Shrink(0)
			}
			labelmotion.RenderMorphLabel(c, "step-label-"+itemKey, label, stepFont, labelColor,
				kit.AgentShimmerStyle(t.Dark, p, labelColor, running, disableMotion)).MinWidth(0).Shrink(1)

			if stepLiveMs >= 1000 {
				ui.Text(c, FormatAgentWorkDuration(stepLiveMs)).FontSize(stepFont).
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
			a.RenderAgentStopTaskButton(c, AgentStopTaskButtonOpts{
				P: p, Tones: tones, Tx: tx,
				KeyPrefix: "trace-step-stop-" + itemKey, ConfirmKey: blockID + ":cmd:" + item.ID, Hint: tx.AgentStopCommandHint(),
				PadX: 7, marginLeft: 4, DisableMotion: disableMotion,
				OnConfirm: func() { a.StopClaudeTaskForSession(blockID, item.ID) },
			})
		}
		if item.Kind == "mcp_tool" {
			a.renderControlMCPStepActions(c, p, tones, tx, blockID, itemKey, item)
		}
		if hasDetail {
			TrackAgentDisclosureAnchor(pv, "step:"+itemKey, btn)
			btn.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				next := !stepExpanded
				ArmAgentDisclosureAnchor(pv, "step:"+itemKey, btn, disableMotion)
				sv.setToolExpanded(item, next)
				sv.CloseToolNavsForItem(itemKey)
				if item.ID != "" && item.ID != itemKey {
					sv.CloseToolNavsForItem(item.ID)
				}
				if next {
					sv.setToolFullExpanded(item, false)
					delete(sv.ToolScrolls, itemKey)
					if item.ID != "" {
						delete(sv.ToolScrolls, item.ID)
					}
					sv.Disclosures.DisclosureExpandSeq++
					if item.DetailMeta.DetailTruncated {
						if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
							item.DetailMeta.DetailError = false
							a.AgentPullItemDetail(blk.SessionID, item.TurnID, item.ID)
						}
					}
				} else if pv != nil && pv.ScrollAnchor.HoldScrollFrames < 2 {
					pv.ScrollAnchor.HoldScrollFrames = 2
				}
			})
		}
	})
}
