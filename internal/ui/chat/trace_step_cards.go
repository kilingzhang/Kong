package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"path/filepath"
	"strconv"
	"strings"

	"kong/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/pathfmt"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
)

type reviewTargetMatchKey struct{}

func renderSessionActionPopoverFrame(
	c *ui.Context, t *ui.Theme, surf kit.AgentSurfaceSpec, panel ui.Element,
	width float32, title string, anchor ui.Element,
) {
	shadowCol := ui.RGBA(0, 0, 0, 0.16)
	if t.Dark {
		shadowCol = ui.RGBA(0, 0, 0, 0.34)
	}
	panel.Column().
		Width(width).MaxWidthPercent(94).
		Margin(0, 0, 6, 0).Padding(12, 12, 12, 12).Gap(10).Radius(16).Clip().
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
		Shadow(0, 12, 34, 0, shadowCol).AttachEdgeMargin(10).
		AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).
		Label(title)
	panel.Draw(func(pt *ui.Painter, r ui.Rect) {
		if t.Dark {
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.14), 0.45)
		} else {
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.85), 0.45)
		}
	})
}

func (a *Controller) renderAgentReviewPopover(
	c *ui.Context, args AgentComposerDeckArgs, anchor ui.Element,
) {
	t, p, tx, pv, sess := args.T, args.P, args.Tx, args.Pv, args.Sess
	if pv == nil || (!pv.ReqDeck.ReviewPopoverOpen && !kit.IsPhoneWorkspace(c)) {
		return
	}
	surf := a.Host.AgentSurfaces(t, p)
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "review-sheet-" + sess.ID, Open: &pv.ReqDeck.ReviewPopoverOpen, Title: tx.AgentReviewTitle(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() { pv.CompFocus.ComposerFocused = false }}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			pv.ReqDeck.ReviewPopoverOpen = false
		})
		if !sheet {
			renderSessionActionPopoverFrame(c, t, surf, panel, 360, tx.AgentReviewTitle(), anchor)
		}
		ui.Row(c.Key("review-pop-hdr")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			AgentReviewIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, tx.AgentReviewTitle()).FontSize(14).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		})
		a.renderAgentReviewTargetChips(c, surf, args, sheet)
		a.renderAgentReviewBody(c, surf, args)
	})
}

func (a *Controller) renderAgentReviewTargetChips(c *ui.Context, surf kit.AgentSurfaceSpec, args AgentComposerDeckArgs, sheet bool) {
	p, tones, tx, pv := args.P, args.Tones, args.Tx, args.Pv
	disableMotion := a.Host.AgentMotionDisabled(c)
	targets := []struct {
		Kind  string
		Label string
	}{
		{"uncommittedChanges", tx.AgentReviewUncommitted()},
		{"baseBranch", tx.AgentReviewBaseBranch()},
		{"commit", tx.AgentReviewCommit()},
		{"custom", tx.AgentReviewCustom()},
	}
	if pv.ReqDeck.reviewTargetKind == "" {
		pv.ReqDeck.reviewTargetKind = "uncommittedChanges"
	}
	tgtH := float32(24)
	if sheet || a.Host.UseTouchUI(c) {
		tgtH = 38
	}
	ui.Row(c.Key("review-targets")).FillWidth().Wrap().Gap(6).Children(func() {
		for _, opt := range targets {
			selected := pv.ReqDeck.reviewTargetKind == opt.Kind
			btn := ui.ButtonBase(c.Key("review-tgt-"+opt.Kind)).Height(tgtH).Padding(0, 12).Radius(9).
				Center().Label(opt.Label).AccessSelected(selected)
			if !selected {
				if btn.Pressed() {
					btn.Background(p.Pressed).Border(0.5, surf.PopoverBorder)
				} else if kit.TouchHover(c, btn) {
					btn.Background(surf.RowHover).Border(0.5, surf.PopoverBorder)
				} else {
					btn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
				}
			}
			kit.ApplyHoverColorTransition(c, btn)
			kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
			fg := tones.Secondary
			if selected {
				fg = p.Accent
			}
			btn.Children(func() {
				if selected {
					glide := ui.Box(c.Key("review-tgt-glide-"+opt.Kind)).Absolute().Fill().ZIndex(-1).Radius(9).
						Background(surf.SegmentActiveBg).Border(0.5, p.Accent.Alpha(0.38)).IgnoreInput(true)
					kit.ApplySharedSelectionMatch(c, glide, reviewTargetMatchKey{})
				}
				ui.Text(c, opt.Label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
			kind := opt.Kind
			btn.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				pv.ReqDeck.reviewTargetKind = kind
			})
		}
	})
}

func (a *Controller) renderAgentReviewBody(c *ui.Context, surf kit.AgentSurfaceSpec, args AgentComposerDeckArgs) {
	t, p, tones, m, tx, pv, sess := args.T, args.P, args.Tones, args.M, args.Tx, args.Pv, args.Sess
	disableMotion := a.Host.AgentMotionDisabled(c)
	reviewKey := AgentPendingOpKey(AgentPendingReview, sess.ID)
	reviewPending := a.AgentPendingOpActive(c, reviewKey)
	submitReview := func() {
		if reviewPending {
			return
		}
		var opts agentproto.ReviewStartOptions
		opts.TargetKind = pv.ReqDeck.reviewTargetKind
		switch pv.ReqDeck.reviewTargetKind {
		case "baseBranch":
			opts.Branch = strings.TrimSpace(pv.ReqDeck.reviewBranch)
			if opts.Branch == "" {
				return
			}
		case "commit":
			opts.CommitSHA = strings.TrimSpace(pv.ReqDeck.reviewCommitSHA)
			if opts.CommitSHA == "" {
				return
			}
		case "custom":
			opts.Instructions = strings.TrimSpace(pv.ReqDeck.reviewInstructions)
			if opts.Instructions == "" {
				return
			}
		}
		pv.ReqDeck.ReviewError = ""
		a.agentStartReview(sess.ID, opts, func(err error) {
			if err != nil {
				// Keep the popover open with the reason where the user acted,
				// instead of closing it and leaving the error at the transcript
				// end, which may be far above or below the current scroll.
				pv.ReqDeck.ReviewError = err.Error()
				a.Host.InvalidateAllWindows()
				return
			}
			pv.ReqDeck.ReviewPopoverOpen = false
			a.Host.InvalidateAllWindows()
		})
	}

	var fieldPtr *string
	var ph, keyID string
	switch pv.ReqDeck.reviewTargetKind {
	case "baseBranch":
		if strings.TrimSpace(pv.ReqDeck.reviewBranch) == "" {
			if proj, ok := a.AgentFindProject(sess.ProjectID); ok && strings.TrimSpace(proj.RootPath) != "" {
				sid, _ := kit.SplitServerEntityID(proj.ID)
				if sum, _, _ := a.AgentGitSummaryForServer(pathfmt.NormalizeServerID(sid), proj.RootPath, "", false); strings.TrimSpace(sum.DefaultBranch) != "" {
					pv.ReqDeck.reviewBranch = strings.TrimSpace(sum.DefaultBranch)
				}
			}
			if strings.TrimSpace(pv.ReqDeck.reviewBranch) == "" {
				pv.ReqDeck.reviewBranch = "main"
			}
		}
		fieldPtr, ph, keyID = &pv.ReqDeck.reviewBranch, tx.AgentReviewBranchPlaceholder(), "review-branch-in"
	case "commit":
		fieldPtr, ph, keyID = &pv.ReqDeck.reviewCommitSHA, tx.AgentReviewCommitPlaceholder(), "review-commit-in"
	case "custom":
		fieldPtr, ph, keyID = &pv.ReqDeck.reviewInstructions, tx.AgentReviewPromptPlaceholder(), "review-custom-in"
	}
	if fieldPtr != nil {
		inBox := kit.ApplyCollapseTransition(c, ui.Row(c.Key("review-in-box")).FillWidth().Padding(6, 9).Radius(8).
			AlignItems(ui.Center).MinWidth(0))
		kit.AgentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key(keyID), fieldPtr).FillWidth().MinWidth(0).
				FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).
				Placeholder(ph).PlaceholderColor(tones.Tertiary).Label(ph)
			if autoFocus := ui.Local(in, "review-in-autofocus", func() bool { return false }); !*autoFocus {
				*autoFocus = true
				in.Focus()
			}
			if in.Focused() {
				inBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(submitReview)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					pv.ReqDeck.ReviewPopoverOpen = false
					return true
				}
				return false
			})
		})
	}

	canStart := pv.ReqDeck.reviewTargetKind == "uncommittedChanges" ||
		(pv.ReqDeck.reviewTargetKind == "baseBranch" && strings.TrimSpace(pv.ReqDeck.reviewBranch) != "") ||
		(pv.ReqDeck.reviewTargetKind == "commit" && strings.TrimSpace(pv.ReqDeck.reviewCommitSHA) != "") ||
		(pv.ReqDeck.reviewTargetKind == "custom" && strings.TrimSpace(pv.ReqDeck.reviewInstructions) != "")

	if pv.ReqDeck.ReviewError != "" && !reviewPending {
		errRow := kit.ApplyCollapseTransition(c, ui.Row(c.Key("review-pop-error")).FillWidth().Padding(6, 9).Gap(8).AlignItems(ui.Center))
		errStyle := kit.ApplyNoticeSurface(errRow, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: tones.CardBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneDanger,
			Radius:     10,
			Flat:       true,
		})
		errRow.Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(pv.ReqDeck.ReviewError)).FontSize(11.5).TextColor(errStyle.Text).Grow(1).MinWidth(0).Selectable()
		})
	}

	ui.Row(c.Key("review-pop-actions")).FillWidth().Justify(ui.End).Gap(6).Children(func() {
		cancelBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "review-start-cancel", Label: tx.AgentReqCancel(),
			DisableMotion: disableMotion,
			OnClick: func() {
				pv.ReqDeck.ReviewPopoverOpen = false
			},
		})
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		startLabel := tx.AgentReviewStartAction()
		if reviewPending {
			startLabel = tx.AgentReviewStartingAction()
		}
		startBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "review-start-submit", Label: startLabel,
			Primary: !reviewPending, Disabled: !canStart || reviewPending,
			DisableMotion: disableMotion, OnClick: submitReview,
		})
		startBtn.Children(func() {
			if reviewPending {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
				ui.Text(c, startLabel).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				return
			}
			ui.Text(c, startLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		})
	})
}

func (a *Controller) renderAgentSessionNoticesBar(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec, tx locales.Messages,
	sv *SessionView, sess agentproto.Session,
) {
	if sv == nil {
		return
	}
	warnings := a.visibleAgentSessionWarnings(sv.Warnings)
	if sess.IsBotChat() {
		// Engine setup warnings (an MCP server that did not start) are about
		// the user's engine, not the assistant; ordinary sessions show them.
		warnings = nil
	}
	if strings.TrimSpace(sv.ModelReroute) == "" && len(warnings) == 0 {
		return
	}
	rowH := kit.NoticeRowHeight(c)
	padEnd := float32(5)
	if kit.UsesTouchControls(c) {
		padEnd = 4
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
	ui.Column(c.Key("session-notices-" + sess.ID)).FillWidth().Gap(6).MinWidth(0).Children(func() {
		if reroute := strings.TrimSpace(sv.ModelReroute); reroute != "" {
			bar := ui.Row(c.Key("reroute-banner-"+sess.ID)).FillWidth().MinHeight(rowH).
				Padding(4, padEnd, 4, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
			style := kit.ApplyNoticeSurface(bar, c, kit.NoticeSurfaceOpts{
				Palette:    p,
				CardBorder: tones.CardBorder,
				BaseBg:     surf.PopoverBg,
				Tone:       kit.NoticeToneNeutral,
				Radius:     rowH / 2,
			})
			bar.Children(func() {
				kit.InfoIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.AgentModelReroutedFmt(reroute)).FontSize(12).FontWeight(500).
					TextColor(style.Text).Grow(1).MinWidth(0)
				kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, func() {
					sv.ModelReroute = ""
					a.Host.InvalidateAllWindows()
				})
			})
		}
		for i, warn := range warnings {
			msg := strings.TrimSpace(warn)
			if msg == "" {
				continue
			}
			idx := i
			bar := ui.Row(c.Key("warning-banner-"+sess.ID+"-"+strconv.Itoa(idx))).FillWidth().MinHeight(rowH).
				Padding(5, padEnd, 5, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
			style := kit.ApplyNoticeSurface(bar, c, kit.NoticeSurfaceOpts{
				Palette:    p,
				CardBorder: tones.CardBorder,
				BaseBg:     surf.PopoverBg,
				Tone:       kit.NoticeToneWarning,
				Radius:     16,
			})
			bar.Children(func() {
				kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.Hex("#ffffff"), 0.30), false, disableMotion)
				ui.Text(c, msg).FontSize(12).FontWeight(500).
					TextColor(style.Text).Grow(1).MinWidth(0)
				kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, func() {
					a.agentDismissAgentWarning(sess.ID, msg)
				})
			})
		}
	})
	_ = surf
	_ = tones
}

func (a *Controller) visibleAgentSessionWarnings(warnings []string) []string {
	if !a.prefs.Interface.HideModelServiceTierWarnings {
		return warnings
	}
	return nil
}

func agentTraceStepMonoTarget(projectRoot string, item *AgentRenderItem) (string, bool) {
	switch item.Kind {
	case "image_gen":
		return kit.RelPath(projectRoot, item.Query), true
	case "hook_prompt":
		return strings.TrimSpace(item.Query), true
	case "hook":
		target := strings.TrimSpace(kit.FirstNonEmptyString(item.Query, item.Source))
		if target == "hook_run" {
			target = ""
		}
		if target != "" {
			return kit.HookShortPath(projectRoot, target), true
		}
		return "", true
	case "tool_output":
		if strings.TrimSpace(item.ToolServer) != "" {
			return strings.TrimSpace(item.ToolServer), true
		}
		return "", true
	case "review_entered", "review_exited", "sleep", "unknown_item":
		return "", true
	default:
		return "", false
	}
}

func agentTraceStepLabel(tx locales.Messages, projectRoot string, item *AgentRenderItem) (string, bool) {
	running := !item.Completed || item.Status == "running"
	switch item.Kind {
	case "review_entered":
		return tx.AgentStepReviewEntered(), true
	case "review_exited":
		return tx.AgentStepReviewExited(), true
	case "image_gen":
		if running {
			return tx.AgentStepImageGenRunning(), true
		}
		return tx.AgentStepImageGenDone(), true
	case "hook_prompt":
		return tx.AgentStepHookPrompt(), true
	case "hook":
		name := strings.TrimSpace(kit.FirstNonEmptyString(item.ToolName, item.Query))
		if running {
			if name != "" {
				return tx.AgentStepHookRunningFmt(name), true
			}
			return tx.AgentStepHookRunningDefault(), true
		}
		if name != "" {
			return tx.AgentStepHookDoneFmt(name), true
		}
		return tx.AgentStepHookDefault(), true
	case "sleep":
		durMs := item.DurationMs
		if durMs <= 0 && strings.TrimSpace(item.Query) != "" {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(item.Query), 10, 64); err == nil {
				durMs = parsed
			}
		}
		return tx.AgentStepSleepFmt(formatDurationSeconds(durMs) + "s"), true
	case "tool_output":
		name := kit.FirstNonEmptyString(item.ToolName, "tool")
		return tx.AgentStepToolOutputFmt(name), true
	case "unknown_item":
		kind := kit.FirstNonEmptyString(item.ToolName, item.ID, "item")
		return tx.AgentStepUnknownFmt(kind), true
	default:
		return "", false
	}
}

func agentTraceStepHasDetail(item *AgentRenderItem) (bool, bool) {
	switch item.Kind {
	case "image_gen":
		has := strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" ||
			strings.TrimSpace(item.Output) != "" || len(item.Media) > 0
		return has, true
	case "review_entered", "review_exited", "hook_prompt", "hook":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "", true
	case "tool_output", "unknown_item":
		return strings.TrimSpace(item.Output) != "", true
	case "sleep":
		return false, true
	default:
		return false, false
	}
}

func agentTraceStepPreviewTarget(projectRoot string, item *AgentRenderItem) (kit.FilePreviewTarget, bool, bool) {
	if item.Kind != "image_gen" {
		return kit.FilePreviewTarget{}, false, false
	}
	rawPath := strings.TrimSpace(item.Query)
	if rawPath == "" && len(item.Media) > 0 {
		rawPath = strings.TrimSpace(item.Media[0].Path)
	}
	if rawPath == "" {
		return kit.FilePreviewTarget{}, false, true
	}
	tgt, ok := kit.ParseFilePreviewTarget(rawPath, projectRoot)
	return tgt, ok, true
}

type AgentTraceCardRenderCtx struct {
	Palette     kit.Palette
	Tones       kit.AgentTones
	CardPalette kit.CardPalette
	Tx          locales.Messages
	CardMdOpts  *markdown.Options
}

func (a *Controller) PrepareAgentTraceStepCard(
	c *ui.Context, rc AgentTraceCardRenderCtx, blockID, projectRoot string, item *AgentRenderItem,
) (toolcards.CardPrep, bool) {
	p, tones, ct, tx, cardMdOpts := rc.Palette, rc.Tones, rc.CardPalette, rc.Tx, rc.CardMdOpts
	itemKey := agentchat.ItemKey(item)
	switch item.Kind {
	case "image_gen":
		rawPath := strings.TrimSpace(item.Query)
		if rawPath == "" && len(item.Media) > 0 {
			rawPath = strings.TrimSpace(item.Media[0].Path)
		}
		if rawPath != "" && !filepath.IsAbs(rawPath) && projectRoot != "" {
			rawPath = filepath.Join(projectRoot, rawPath)
		}
		tgt, canOpen := kit.ParseFilePreviewTarget(rawPath, projectRoot)
		var thumb *AgentThumbEntry
		if canOpen {
			thumb = a.Host.ToolCards().LoadImageThumbForBlock(blockID, tgt.Path)
		}
		var actions []toolcards.CardAction
		rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), rawPath)
		if canOpen {
			actions = append(actions, toolcards.CardAction{
				Kind:    "open",
				Key:     "imggen-" + itemKey,
				Label:   rel,
				Tooltip: tx.FilePreviewOpenSplit(),
				OnOpen: func() {
					a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				},
			})
		}
		hasThumb := thumb != nil && thumb.OK && thumb.Src != nil
		promptText := strings.TrimSpace(item.Text)
		outText := strings.TrimSpace(item.Output)
		if !hasThumb && !canOpen && promptText == "" && outText == "" {
			return toolcards.CardPrep{}, true
		}
		renderBody := func(fullView bool) {
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Column(c.Key("imggen-body-"+itemKey)).Padding(8, rPad, 8, 9).Gap(6).FillWidth().MinWidth(0).Children(func() {
				if hasThumb {
					iw, ih := ui.ImageSize(thumb.Src)
					dispW, dispH := kit.FitMediaBoxSize(iw, ih, 288, 160)
					renderThumbImg := func() {
						img := ui.Image(c, thumb.Src).Radius(5).Fit(ui.Contain)
						if dispW > 0 && dispH > 0 {
							img.Width(dispW).MaxWidthPercent(100).MaxHeight(dispH).AspectRatio(iw / ih)
						} else {
							img.MaxWidthPercent(100).MaxHeight(160)
						}
					}
					if canOpen {
						picBtn := ui.ButtonBase(c.Key("imggen-thumb-" + itemKey)).Radius(6).Center().MinWidth(0).
							Label(tx.FilePreviewOpenSplit()).Tooltip(tx.FilePreviewOpenSplit())
						if picBtn.Hovered() {
							picBtn.Border(1, p.Accent)
						} else {
							picBtn.Border(0.5, ct.Sep)
						}
						picBtn.Children(renderThumbImg)
						picBtn.OnClick(func() {
							a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
							c.Services().Invalidate()
						})
					} else {
						ui.Box(c).Radius(6).Border(0.5, ct.Sep).Center().Children(renderThumbImg)
					}
				} else if canOpen {
					btn := ui.ButtonBase(c.Key("imggen-open-"+itemKey)).Height(22).Padding(0, 6).Radius(5).
						Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(rel)
					if btn.Hovered() {
						btn.Background(p.Hover)
					}
					btn.Children(func() {
						kit.AgentVisionIcon.StandardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(a.Host.MonoFontFamily()).FontSize(a.Host.ScaledCardMonoFont(11)).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
					btn.OnClick(func() {
						a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
						c.Services().Invalidate()
					})
				}
				if promptText != "" {
					a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
						BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
						Source: promptText, MarkdownOpts: cardMdOpts,
						Tone: tones.Secondary, ToneOverride: true,
					})
				}
				if outText != "" {
					outCol := tones.Secondary
					if item.Status == "failed" {
						outCol = p.Danger
					}
					a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
						BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
						Source: outText, MarkdownOpts: cardMdOpts,
						Tone: outCol, ToneOverride: true,
					})
				}
			})
		}
		return toolcards.CardPrep{Actions: actions, RenderBody: renderBody}, true

	case "review_entered", "review_exited", "hook_prompt":
		return a.Host.ToolCards().PrepareAgentProseCard(c, tones, cardMdOpts, ToToolCardItem(item)), true

	case "hook":
		return a.prepareAgentHookCard(c, rc, blockID, projectRoot, item), true
	case "tool_output":
		return a.Host.ToolCards().PrepareGenericCard(c, tones, cardMdOpts, ToToolCardItem(item)), true

	case "unknown_item":
		body := strings.TrimSpace(item.Output)
		if body == "" {
			return toolcards.CardPrep{}, true
		}
		lines := kit.SplitLines(body)
		win := toolcards.ComputeLineWindow(len(lines), 6, 0, 1)
		hasMore := win.HiddenCount > 0
		monoFont := a.Host.MonoFontFamily()
		renderBody := func(fullView bool) {
			w := win
			if fullView {
				w = toolcards.ComputeLineWindow(len(lines), toolcards.FullMaxHeadLines, toolcards.FullMaxTailLines, 0)
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Column(c.Key("unknown-raw-"+itemKey)).Padding(7, rPad, 7, 9).Gap(2).FillWidth().MinWidth(0).Children(func() {
				for i := 0; i < w.HeadEnd; i++ {
					txt := ui.Text(c, lines[i]).Font(monoFont).FontSize(a.Host.ScaledCardMonoFont(11)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
				if w.HiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}
		return toolcards.CardPrep{HasMore: hasMore, HiddenLines: win.HiddenCount, RenderBody: renderBody}, true

	default:
		return toolcards.CardPrep{}, false
	}
}

func agentHookCardNeedsTrustAction(item *AgentRenderItem) bool {
	if item == nil || item.Kind != "hook" || item.Status != "failed" {
		return false
	}
	lower := strings.ToLower(item.Output + "\n" + item.Text)
	return strings.Contains(lower, "hook approval required") ||
		strings.Contains(lower, "untrusted") ||
		strings.Contains(lower, "modified")
}

func (a *Controller) prepareAgentHookCard(
	c *ui.Context, rc AgentTraceCardRenderCtx, blockID, projectRoot string, item *AgentRenderItem,
) toolcards.CardPrep {
	p, tones, tx := rc.Palette, rc.Tones, rc.Tx
	itemKey := agentchat.ItemKey(item)
	statusText := strings.TrimSpace(item.Text)
	outText := strings.TrimSpace(item.Output)
	lines := kit.SplitLines(outText)
	win := toolcards.ComputeLineWindow(len(lines), 6, 0, 1)
	hasMore := win.HiddenCount > 0
	canTrustAction := agentHookCardNeedsTrustAction(item) && a.agentBlockSupportsHooks(blockID)
	if statusText == "" && outText == "" && !canTrustAction {
		return toolcards.CardPrep{}
	}
	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = toolcards.ComputeLineWindow(len(lines), toolcards.FullMaxHeadLines, toolcards.FullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c.Key("hook-body-"+itemKey)).Padding(7, rPad, 7, 9).Gap(5).FillWidth().MinWidth(0).Children(func() {
			if statusText != "" && statusText != outText {
				txt := ui.Text(c, statusText).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
				if !fullView {
					txt.SingleLine().Ellipsis("…")
				}
			}
			if len(lines) > 0 {
				outCol := tones.Secondary
				if item.Status == "failed" {
					outCol = p.Danger
				}
				for i := 0; i < w.HeadEnd; i++ {
					txt := ui.Text(c, lines[i]).FontSize(11.5).TextColor(outCol).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
				if w.HiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			}
			if canTrustAction {
				a.renderAgentHookCardReviewAction(c, p, tones, tx, blockID, itemKey)
			}
		})
	}
	return toolcards.CardPrep{
		HasMore:     hasMore,
		HiddenLines: win.HiddenCount,
		RenderBody:  renderBody,
	}
}
