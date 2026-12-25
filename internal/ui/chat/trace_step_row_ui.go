package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/labelmotion"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
)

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
	// A closed step may hold what its row does not say.
	closed := item.DetailMeta.DetailTruncated
	canCopyDiff := item.Kind == "file_change" && len(item.Changes) > 0 && (closed || agentJoinedStepDiff(item) != "")
	canCopyCommand := item.Kind == "command" && strings.TrimSpace(item.Command) != ""
	canCopyOutput := item.Kind == "command" && (closed || strings.TrimSpace(item.Output) != "")
	if !hasTarget && !canCopyDiff && !canCopyCommand && !canCopyOutput {
		return
	}
	sessionID := a.agentBlockSessionID(blockID)
	copyOf := func(text func(*AgentRenderItem) string) {
		a.withWholeStep(sessionID, item, func(step *AgentRenderItem) {
			if s := strings.TrimSpace(text(step)); s != "" {
				services.WriteClipboard(s)
			}
		})
	}

	canReveal := a.gwMgr.CanOpenInLocalHostShell(a.FileServerID(blockID, tgt.Path))
	el.ContextMenu(func(menu *ui.Menu) {
		if hasTarget {
			if menu.Item(tx.FilePreviewOpenSplit()).Chosen() {
				a.withWholeStep(sessionID, item, func(step *AgentRenderItem) {
					if tgt, ok := agentStepPreviewTarget(projectRoot, step); ok {
						a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
						services.Invalidate()
					}
				})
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
		if canCopyDiff && menu.Item(tx.AgentCopyDiff()).Chosen() {
			copyOf(agentJoinedStepDiff)
		}
		if canCopyCommand && menu.Item(tx.AgentCopyCommand()).Chosen() {
			copyOf(func(step *AgentRenderItem) string { return agentproto.UnwrapShellCommand(step.Command) })
		}
		if canCopyOutput && menu.Item(tx.AgentCopyOutput()).Chosen() {
			copyOf(func(step *AgentRenderItem) string { return step.Output })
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
	if a.renderAgentMcpAppStep(c, args) {
		return
	}
	if a.renderAgentVisualToolStep(c, args) {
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
	if hasDetail {
		loadAheadOnScreen(stepCol, pv, item)
	}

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
						BlockID: blockID, Session: NewToolCardSession(a, pv, sv, item),
						ProjectRoot: projectRoot, Item: tcItem, Image: image,
					})
				})
			})
			if stepProg < 0.999 {
				pv.clipDisclosure(clip, inner, stepProg).Opacity(max(0, min(1, stepProg))).IgnoreInput(!stepExpanded)
			}
		}
	})
}

func renderAgentTraceToolStepGutter(c *ui.Context, args AgentTraceToolStepArgs, step agentTraceStepView, declined, disableMotion bool) {
	t, p := args.T, args.P
	primary, _, tertiary := kit.PixelAccents(t.Dark, p)
	if step.background {
		switch {
		case args.focusedGutter:
			ui.Box(c).Width(20).Height(18).Center().Shrink(0).Children(func() {
				kit.RenderPixelStateDot(c, 6, primary, tertiary, true, disableMotion)
			})
		case args.drawerCompact:
			ui.Box(c.Key("trace-status")).Absolute().Left(-14).Top(0).Bottom(0).
				Width(12).Center().IgnoreInput(true).AccessHidden(true).Children(func() {
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, primary, tertiary, true, disableMotion)
				})
			})
		default:
			AgentTraceStatusGutter(c).Children(func() {
				kit.RenderPixelStateDot(c, 6, primary, tertiary, true, disableMotion)
			})
		}
		return
	}
	if !step.Running && (step.failed || declined) {
		dotColor := p.Warning
		hiColor := p.Warning.Mix(ui.RGB(255, 255, 255), 0.30)
		if step.failed {
			dotColor = p.Danger
			hiColor = p.Danger.Mix(p.Warning, 0.25)
		}
		if args.drawerCompact {
			ui.Box(c.Key("trace-status")).Absolute().Left(-14).Top(0).Bottom(0).
				Width(12).Center().IgnoreInput(true).AccessHidden(true).Children(func() {
				ui.Box(c).Size(10, 10).Radius(5).Center().Background(p.Canvas).Children(func() {
					kit.RenderPixelStateDot(c, 6, dotColor, hiColor, false, disableMotion)
				})
			})
		} else {
			AgentTraceStatusGutter(c).Children(func() {
				kit.RenderPixelStateDot(c, 6, dotColor, hiColor, false, disableMotion)
			})
		}
	}
}

func renderAgentTraceToolStepStatusBadges(c *ui.Context, p kit.Palette, tx locales.Messages, item *AgentRenderItem) {
	if item.Status == "interrupted" {
		ui.Box(c).Padding(1, 5).Radius(4).Background(p.WarningContainer).Shrink(0).Children(func() {
			ui.Text(c, tx.AgentToolInterrupted()).FontSize(kit.FontMicro).TextColor(p.WarningOnContainer).SingleLine()
		})
	} else if item.ExitCode != nil && *item.ExitCode != 0 {
		ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
			ui.Text(c, tx.AgentToolExitCode(strconv.Itoa(int(*item.ExitCode)))).FontSize(kit.FontMicro).TextColor(p.DangerOnContainer).FontFeatures("tnum").SingleLine()
		})
	} else if item.Status == "failed" {
		ui.Box(c).Padding(1, 5).Radius(4).Background(p.DangerContainer).Shrink(0).Children(func() {
			ui.Text(c, tx.AgentToolFailed()).FontSize(kit.FontMicro).TextColor(p.DangerOnContainer).SingleLine()
		})
	} else if item.Status == "declined" {
		ui.Box(c).Padding(1, 5).Radius(4).Background(p.WarningContainer).Shrink(0).Children(func() {
			ui.Text(c, tx.AgentToolDeclined()).FontSize(kit.FontMicro).TextColor(p.WarningOnContainer).SingleLine()
		})
	}
}

// renderAgentTraceApprovalBadges shows a settled approval on a trace row, so
// the outcome stays readable while the tool card itself is collapsed.
func renderAgentTraceApprovalBadges(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, item *AgentRenderItem) {
	if item == nil {
		return
	}
	outcome := strings.TrimSpace(item.ApprovalOutcome)
	if outcome == "" {
		return
	}
	var (
		label      string
		bg, border ui.Color
		fg         ui.Color
	)
	switch outcome {
	case "accepted":
		label, bg, border, fg = tx.AgentReqOutcomeAccepted(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
	case "acceptedForSession":
		label, bg, border, fg = tx.AgentReqOutcomeAcceptedSession(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
	case "acceptedWithRule":
		label, bg, border, fg = tx.AgentReqOutcomeAcceptedRule(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
	case "declined":
		label, bg, border, fg = tx.AgentReqOutcomeDeclined(), p.WarningContainer, p.Warning.Alpha(0.30), p.WarningOnContainer
	case "cancelled":
		label, bg, border, fg = tx.AgentReqOutcomeCancelled(), tones.CardBg, tones.CardBorder, tones.Secondary
	case "answered":
		label, bg, border, fg = tx.AgentReqOutcomeAnswered(), p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer
	default:
		return
	}
	badge := func(text string, b, brd, f ui.Color) {
		ui.Box(c).Padding(1, 5).Radius(4).Background(b).Border(0.5, brd).Shrink(0).Children(func() {
			ui.Text(c, text).FontSize(kit.FontMicro).TextColor(f).SingleLine()
		})
	}
	if toolcards.RanByItself(outcome, item.HandlerAttribution) {
		return
	}
	badge(label, bg, border, fg)
	switch item.HandlerAttribution {
	case "user":
		badge(tx.AgentReqAttrByUser(), tones.CardBg, tones.CardBorder, tones.Secondary)
	case "dispatcher":
		badge(tx.AgentReqAttrByDispatcher(), p.InfoContainer, p.Info.Alpha(0.26), p.InfoOnContainer)
	}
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
	stepFont := a.Host.ScaledDocFont(kit.FontReading)
	minHeight := kit.TraceRowSize(c, 26)
	padY, padL, padR, marginL, marginR := float32(3), float32(6), float32(8), float32(-6), float32(0)
	if args.focusedGutter {
		stepFont = a.Host.ScaledDocFont(kit.FontBody)
		minHeight = kit.TraceRowSize(c, 24)
		padY, padL, padR, marginL, marginR = 2, 4, 6, -4, -6
	} else if args.drawerCompact {
		stepFont = a.Host.ScaledDocFont(kit.FontBody)
		minHeight = kit.TraceRowSize(c, 23)
		padY, padL, padR, marginL, marginR = 2, 6, 6, -6, -6
	}
	confirmKey := blockID + ":cmd:" + item.ID
	canStopBg := background && item.ID != "" && a.agentCanStopBackgroundTask(blockID)
	ui.Row(c.Key("trace-step-hdr-" + itemKey)).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
		rowElem := ui.Row(c.Key("trace-step-row-" + itemKey)).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center)
		rowHovered := rowElem.Hovered()
		btnMarginR := marginR
		if canStopBg && (!args.focusedGutter || rowHovered || kit.UsesTouchControls(c) || a.IsAgentStopTaskConfirming(c, confirmKey)) {
			btnMarginR = 0
		}
		rowElem.Children(func() {
			btn := ui.ButtonBase(c.Key("trace-step-toggle-"+itemKey)).MinHeight(minHeight).Padding(padY, padR, padY, padL).Margin(0, btnMarginR, 0, marginL).Radius(7).
				Gap(4).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(label)
			if args.focusedGutter || args.drawerCompact {
				btn.Grow(1)
			} else {
				btn.MaxWidthPercent(100).Shrink(1)
			}
			if hasDetail {
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if kit.TouchHover(c, btn) {
					btn.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, btn, 0.985, disableMotion)
			}
			btn.Children(func() {
				renderAgentTraceToolStepGutter(c, args, step, declined, disableMotion)

				activeRow := (kit.TouchHover(c, btn) || btn.Pressed()) && hasDetail
				labelColor := kit.AgentTraceLabelColor(t.Dark, p, activeRow)
				if args.focusedGutter {
					labelColor = p.Text.Alpha(0.60)
					if activeRow {
						labelColor = p.Text.Alpha(0.84)
					}
				}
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
					ui.Text(c, "+"+strconv.Itoa(totalAdd)).FontSize(kit.FontLabel).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if totalDel > 0 {
					ui.Text(c, "-"+strconv.Itoa(totalDel)).FontSize(kit.FontLabel).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				a.renderStepInlineMetaSummary(c, t, p, tones, tx, projectRoot, item)
				renderAgentTraceToolStepStatusBadges(c, p, tx, item)
				renderAgentTraceApprovalBadges(c, p, tones, tx, item)
				if hasDetail {
					chevColor := metaColor
					if failed {
						chevColor = p.Danger
					} else if declined {
						chevColor = p.Warning
					}
					if args.drawerCompact || args.focusedGutter {
						kit.RenderAgentTraceCompactChevron(c, stepProg*90, chevColor)
					} else {
						kit.RenderAgentTraceChevron(c, stepProg*90, chevColor)
					}
				}
			})
			showStop := canStopBg &&
				(!args.focusedGutter || rowHovered || kit.TouchHover(c, btn) || btn.Pressed() || kit.UsesTouchControls(c) || a.IsAgentStopTaskConfirming(c, confirmKey))
			if showStop {
				a.RenderAgentStopTaskButton(c, AgentStopTaskButtonOpts{
					P: p, Tones: tones, Tx: tx,
					KeyPrefix: "trace-step-stop-" + itemKey, ConfirmKey: confirmKey, Hint: tx.AgentStopCommandHint(),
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
	})
}
