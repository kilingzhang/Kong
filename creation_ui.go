package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strings"
	"time"
)

func shortCreationBuildID(id string) string {
	trimmed := strings.TrimSpace(id)
	if strings.HasPrefix(trimmed, "sd-") && len(trimmed) > 16 {
		if idx := strings.LastIndexByte(trimmed, '-'); idx > 3 && idx+1 < len(trimmed) {
			return "sd-" + trimmed[idx+1:]
		}
	}
	return trimmed
}

func creationSlotLabel(tx locales.Messages, st kongproto.StatusSnapshot) string {
	if st.ActiveSlot == "" || st.ActiveSlot == kongproto.SlotFactory {
		return tx.CreationSlotFactory()
	}
	if name := strings.TrimSpace(st.ActiveVersionName); name != "" {
		return name
	}
	build := shortCreationBuildID(st.CoreBuildID)
	if build == "" {
		build = st.ActiveSlot
	}
	return tx.CreationSlotCustom(build)
}

func creationWorkingBaseText(tx locales.Messages, st kongproto.StatusSnapshot) string {
	baseName := strings.TrimSpace(st.WorkingVersionName)
	if baseName == "" {
		baseName = tx.CreationSlotFactory()
	}
	if st.WorktreeDirty {
		return tx.CreationWorkingBaseModified(baseName)
	}
	return tx.CreationWorkingBaseLabel(baseName)
}

func creationSetupPromptAndAction(tx locales.Messages, st kongproto.StatusSnapshot) (prompt, action string, sourceOnly bool) {
	needSource := !st.RepoReady || st.SourceUpdateNeeded
	switch {
	case !st.ToolchainReady && needSource:
		return tx.CreationSetupAllNeeded(), tx.CreationSetupAllBtn(), false
	case st.ToolchainReady && needSource:
		if !st.RepoReady {
			return tx.CreationSourceNeeded(), tx.CreationDownloadSourceBtn(), true
		}
		return tx.CreationSourceUpgradeNeeded(), tx.CreationDownloadSourceBtn(), true
	case !st.ToolchainReady:
		return tx.CreationToolchainMissing(), tx.CreationToolchainSetupAction(), false
	default:
		return "", "", false
	}
}

func creationActiveError(a *app, st kongproto.StatusSnapshot) string {
	for _, msg := range []string{
		a.creation.applyErr,
		a.creation.lastErr,
		st.BuildError,
		st.SourceError,
		st.ToolchainError,
	} {
		if trimmed := strings.TrimSpace(msg); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

type creationPopoverLocal struct {
	openedAt time.Time
}

func creationHeaderCapsuleSurface(t *ui.Theme, p kit.Palette, surf kit.AgentSurfaceSpec, btn ui.Element, selected, disabled, disableMotion bool) {
	baseBg := t.Text.Alpha(0.055)
	if t.Dark {
		baseBg = t.Text.Alpha(0.08)
	}
	borderCol := p.Border.Alpha(0.75)
	switch {
	case disabled:
		btn.Background(baseBg).Opacity(0.45)
		btn.Jump("pill-press", 1)
	case selected:
		btn.Background(surf.RowSelected)
		borderCol = p.Accent.Alpha(0.35)
	case btn.Pressed():
		btn.Background(p.Pressed)
	case btn.Hovered():
		btn.Background(surf.RowHover)
	default:
		btn.Background(baseBg)
	}
	btn.Border(0.5, borderCol)
	if !disabled {
		crestAlpha := float32(0.55)
		if t.Dark {
			crestAlpha = 0.14
		}
		btn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, crestAlpha))
		pressTarget := float32(1)
		if btn.Pressed() {
			pressTarget = 0.95
		}
		var scale float32
		if disableMotion {
			scale = btn.Jump("pill-press", pressTarget)
		} else {
			scale = btn.AnimateTo("pill-press", pressTarget, kit.PillPressAnim)
		}
		if scale != 1 {
			btn.Scale(scale, scale)
		}
	}
}

type creationHeaderBtnOpts struct {
	t             *ui.Theme
	p             kit.Palette
	surf          kit.AgentSurfaceSpec
	key           string
	label         string
	accentTint    bool
	disabled      bool
	disableMotion bool
	onClick       func()
}

func creationHeaderActionButton(c *ui.Context, o creationHeaderBtnOpts) {
	t, p, surf, key, label, accentTint, disabled, disableMotion, onClick :=
		o.t, o.p, o.surf, o.key, o.label, o.accentTint, o.disabled, o.disableMotion, o.onClick
	btn := ui.ButtonBase(c.Key(key)).
		Height(22).Padding(0, 9).Radius(11).
		AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Disabled(disabled).Shrink(0)
	textCol := p.Text
	if accentTint {
		kit.StylePillControl(c, btn, p.Accent, disabled, disableMotion, false)
		btn.Border(0.5, p.Accent.Alpha(0.28))
		textCol = p.AccentOnContainer
	} else {
		creationHeaderCapsuleSurface(t, p, surf, btn, false, disabled, disableMotion)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(textCol).SingleLine()
	})
	btn.OnClick(onClick)
}

func creationPopoverButton(c *ui.Context, o agentReqButtonOpts) {
	btn := agentReqActionButton(c, o)
	fg := o.Palette.Text
	if o.Primary {
		fg = o.Palette.AccentOnSolid
	} else if o.Disabled {
		fg = o.Tones.Tertiary
	}
	btn.Children(func() {
		ui.Text(c, o.Label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func creationHeaderApplyButton(c *ui.Context, key string, p kit.Palette, label string, disabled, disableMotion bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Height(22).Padding(0, 10).Radius(11).
		AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Disabled(disabled).Shrink(0)
	fill := p.Accent
	switch {
	case disabled:
		fill = fill.Alpha(0.45)
		btn.Jump("pill-press", 1)
	case btn.Pressed():
		fill = fill.Mix(ui.Hex("#000000"), 0.14)
	case btn.Hovered():
		fill = fill.Mix(ui.Hex("#ffffff"), 0.10)
	}
	btn.Background(fill).Border(0.5, p.Accent.Mix(ui.Hex("#ffffff"), 0.18))
	if !disabled {
		btn.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
		pressTarget := float32(1)
		if btn.Pressed() {
			pressTarget = 0.95
		}
		var scale float32
		if disableMotion {
			scale = btn.Jump("pill-press", pressTarget)
		} else {
			scale = btn.AnimateTo("pill-press", pressTarget, kit.PillPressAnim)
		}
		if scale != 1 {
			btn.Scale(scale, scale)
		}
	}
	textCol := p.AccentOnSolid
	if textCol == (ui.Color{}) {
		textCol = ui.Hex("#ffffff")
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(textCol).SingleLine()
	})
	btn.OnClick(onClick)
}

type creationHeaderLayout struct {
	showStatusPill      bool
	showStatusText      bool
	showInlineActions   bool
	showInlineSecondary bool
	showInlineTimeline  bool
}

func computeCreationHeaderLayout(leafW float32, showHeaderActions, isSingleInLayer, pendingReady bool) creationHeaderLayout {
	if leafW <= 0 {
		return creationHeaderLayout{
			showStatusPill:      true,
			showStatusText:      true,
			showInlineActions:   true,
			showInlineSecondary: true,
			showInlineTimeline:  true,
		}
	}
	budget := leafW - 22
	if showHeaderActions {
		if isSingleInLayer {
			budget -= 114
		} else {
			budget -= 204
		}
	}
	showInlineActions := budget >= 330
	showInlineSecondary := showInlineActions && (!pendingReady || budget >= 430)
	return creationHeaderLayout{
		showStatusPill:      leafW >= 120,
		showStatusText:      budget >= 240,
		showInlineActions:   showInlineActions,
		showInlineSecondary: showInlineSecondary,
		showInlineTimeline:  budget >= 460,
	}
}

func (a *app) renderCreationHeaderActions(c *ui.Context, t *ui.Theme, p kit.Palette, _ kit.UIMetrics, tx locales.Messages, blk *UIBlock, hdrLayout creationHeaderLayout) {
	if !hdrLayout.showInlineActions && !hdrLayout.showInlineTimeline {
		return
	}
	st := a.effectiveCreationStatus()
	surf := a.agentSurfaces(t, p)
	disableMotion := a.pillMotionDisabled(c)
	setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)
	hasSetupCTA := hdrLayout.showInlineSecondary && setupPrompt != "" && !st.SourceInstalling && !st.ToolchainInstalling
	hasBuildCTA := hdrLayout.showInlineSecondary && st.ToolchainReady && st.RepoReady && !st.SourceUpdateNeeded
	hasApplyCTA := hdrLayout.showInlineActions && st.PendingReady
	if !hdrLayout.showInlineTimeline && !hasSetupCTA && !hasBuildCTA && !hasApplyCTA {
		return
	}

	if disableMotion && !a.creation.ritualBurstAt.IsZero() {
		a.creation.ritualBurstAt = time.Time{}
	}
	actionsRow := ui.Row(c.Key("creation-hdr-actions-" + blk.ID)).Shrink(0).Gap(5).AlignItems(ui.Center)
	if !disableMotion && !a.creation.ritualBurstAt.IsZero() {
		raw := c.Now().Sub(a.creation.ritualBurstAt).Seconds() / 0.36
		if raw >= 0 && raw < 1 {
			scale := max(float32(1.0), a.hd2dEnergyScale(c)*0.95)
			c.AnimationFrame()
			actionsRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				kit.DrawHD2DShockwaveBurst(pt, r.X+r.W*0.72, r.Y+r.H*0.5, float32(raw), scale, t.Dark, p)
			})
		} else {
			a.creation.ritualBurstAt = time.Time{}
		}
	}
	actionsRow.Children(func() {
		if hdrLayout.showInlineTimeline {
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-hdr-workshop-" + blk.ID,
				label: tx.CreationOpenWorkshop(), disableMotion: disableMotion,
				onClick: func() { a.openCreativeWorkshop() },
			})
		}
		if hasSetupCTA {
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-hdr-setup-" + blk.ID,
				label: setupBtn, accentTint: true, disableMotion: disableMotion,
				onClick: func() {
					if sourceOnly {
						a.setupCreationSource()
					} else {
						a.setupCreationToolchain()
					}
				},
			})
		}
		if hasBuildCTA {
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-hdr-build-" + blk.ID,
				label: tx.CreationBuildAction(), accentTint: !st.PendingReady,
				disabled: st.BuildRunning || a.creation.applying, disableMotion: disableMotion,
				onClick: func() {
					if !disableMotion {
						a.creation.ritualBurstAt = c.Now()
					}
					a.triggerCreationBuild("", "")
				},
			})
		}
		if hasApplyCTA {
			applyLabel := tx.CreationApplyHotSwap()
			if st.PendingServerChanged {
				applyLabel = tx.CreationApplyWithServerRestart()
			}
			creationHeaderApplyButton(c, "creation-hdr-apply-"+blk.ID, p, applyLabel, st.BuildRunning || a.creation.applying, disableMotion, func() {
				if !disableMotion {
					a.creation.ritualBurstAt = c.Now()
				}
				a.applyPendingCreationBuild()
			})
		}
	})
}

func creationBuildStageLabel(tx locales.Messages, stage string) string {
	switch strings.TrimSpace(stage) {
	case "", "gate0_boundary":
		return tx.CreationStageBoundary()
	case "gate1_static":
		return tx.CreationStageStatic()
	case "gate1_tests":
		return tx.CreationStageTests()
	case "gate2_build":
		return tx.CreationStageCoreBuild()
	case "gate2_server":
		return tx.CreationStageServerBuild()
	default:
		return stage
	}
}

func (a *app) renderCreationHeaderStatusPill(c *ui.Context, args creationHeaderStatusPillArgs) {
	t, p, m, tx, blk, pv, hdrLayout := args.t, args.p, args.m, args.tx, args.blk, args.pv, args.hdrLayout
	if pv == nil || !hdrLayout.showStatusPill {
		return
	}
	st := a.effectiveCreationStatus()
	se := a.ensureCreationState()
	now := c.Now()
	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	disableMotion := a.pillMotionDisabled(c)
	errText := creationActiveError(a, st)
	srcPct := int(math.Round(float64(clamp01(float32(st.SourceProgress)) * 100)))
	tcPct := int(math.Round(float64(clamp01(float32(st.ToolchainProgress)) * 100)))
	buildPct := int(math.Round(float64(clamp01(float32(st.BuildProgress)) * 100)))

	pillText := creationSlotLabel(tx, st)
	dotColor := p.Muted.Alpha(0.55)
	if st.ToolchainReady && st.RepoReady && !st.SourceUpdateNeeded {
		dotColor = p.Success
	}
	textColor := p.Text
	chevColor := p.Muted
	var semanticTone, semanticBorder ui.Color

	switch {
	case errText != "":
		if strings.TrimSpace(a.creation.applyErr) != "" {
			pillText = tx.CreationHeaderApplyFailed()
		} else {
			pillText = tx.CreationHeaderFailed()
		}
		dotColor = p.Danger
		textColor = p.DangerOnContainer
		chevColor = p.DangerOnContainer
		semanticTone = p.Danger
		semanticBorder = p.Danger.Alpha(0.32)
	case st.NeedsAdaptationCount > 0:
		pillText = tx.CreationHeaderNeedsAdapt(st.NeedsAdaptationCount)
		dotColor = p.Warning
		textColor = p.WarningOnContainer
		chevColor = p.WarningOnContainer
		semanticTone = p.Warning
		semanticBorder = p.Warning.Alpha(0.30)
	case a.creation.applying:
		pillText = tx.CreationHeaderApplying()
		dotColor = p.Accent
		textColor = p.AccentOnContainer
		chevColor = p.AccentOnContainer
		semanticTone = p.Accent
		semanticBorder = p.Accent.Alpha(0.28)
	case st.SourceInstalling:
		pillText = tx.CreationHeaderSourcePct(srcPct)
		dotColor = p.Accent
		textColor = p.AccentOnContainer
		chevColor = p.AccentOnContainer
		semanticTone = p.Accent
		semanticBorder = p.Accent.Alpha(0.28)
	case st.ToolchainInstalling:
		pillText = tx.CreationHeaderToolchainPct(tcPct)
		dotColor = p.Accent
		textColor = p.AccentOnContainer
		chevColor = p.AccentOnContainer
		semanticTone = p.Accent
		semanticBorder = p.Accent.Alpha(0.28)
	case st.BuildRunning:
		if buildPct > 0 {
			pillText = tx.CreationHeaderBuildingPct(buildPct)
		} else {
			pillText = tx.CreationHeaderBuilding()
		}
		dotColor = p.Accent
		textColor = p.AccentOnContainer
		chevColor = p.AccentOnContainer
		semanticTone = p.Accent
		semanticBorder = p.Accent.Alpha(0.28)
	}

	btn := ui.ButtonBase(c.Key("creation-hdr-status-"+blk.ID)).
		Height(22).Padding(0, 8).Radius(11).Gap(5).Margin(0, 0, 0, 3).
		AlignItems(ui.Center).Shrink(0).
		Label(pillText).Tooltip(tx.CreationBannerTitle()).
		AccessSelected(pv.reqDeck.creationPopoverOpen)

	loc := ui.Local(btn, "creation-popover-anim", func() creationPopoverLocal { return creationPopoverLocal{} })
	if !pv.reqDeck.creationPopoverOpen {
		loc.openedAt = time.Time{}
	}

	if semanticTone.A > 0 {
		kit.StylePillControl(c, btn, semanticTone, false, disableMotion, false)
		if pv.reqDeck.creationPopoverOpen {
			btn.Border(1, semanticTone.Alpha(0.48))
		} else {
			btn.Border(0.5, semanticBorder)
		}
	} else {
		creationHeaderCapsuleSurface(t, p, surf, btn, pv.reqDeck.creationPopoverOpen, false, disableMotion)
	}

	btn.Children(func() {
		busy := a.creation.applying || st.SourceInstalling || st.ToolchainInstalling || st.BuildRunning
		kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.30), busy, disableMotion)
		if hdrLayout.showStatusText {
			ui.Text(c, pillText).FontSize(max(10.5, m.CaptionFont)).FontWeight(500).
				TextColor(textColor).MaxWidth(148).SingleLine().Ellipsis("…")
		}
		agentMoreChevDn.StandardView(c, chevColor).Shrink(0)
	})

	btn.OnClick(func() {
		pv.reqDeck.creationPopoverOpen = !pv.reqDeck.creationPopoverOpen
		if pv.reqDeck.creationPopoverOpen && !disableMotion && !c.Instant() {
			loc.openedAt = c.Now()
		} else {
			loc.openedAt = time.Time{}
		}
	})

	popoverBg := surf.PopoverBg
	popoverBg.A = 255
	setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)

	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{Key: "creation-popover-sheet-" + blk.ID, Open: &pv.reqDeck.creationPopoverOpen, Title: tx.CreationBannerTitle(), SheetBg: popoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			pv.reqDeck.creationPopoverOpen = false
		})

		if !sheet {
			panel.Column().
				Width(404).MaxWidthPercent(94).
				Margin(6, 0, 0, 0).Padding(12, 14).Gap(9).Radius(13).
				Background(popoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.26)).AttachEdgeMargin(10).
				AttachTo(btn, ui.AnchorBottomStart, ui.AnchorTopStart).
				Label(tx.CreationBannerTitle())
		}

		renderBody := func() {
			a.renderCreationPopoverBody(c, &creationPopoverRenderCtx{
				t: t, p: p, tones: tones, surf: surf, tx: tx,
				blk: blk, pv: pv, hdrLayout: hdrLayout,
				st: st, se: se, now: now, errText: errText,
				setupPrompt: setupPrompt, setupBtn: setupBtn,
				srcPct: srcPct, tcPct: tcPct, buildPct: buildPct,
				sourceOnly: sourceOnly, disableMotion: disableMotion,
			})
		}
		if sheet {
			ui.Scroll(c.Key("creation-popover-sheet-scroll-"+blk.ID)).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(9).Children(renderBody)
			})
		} else {
			renderBody()
		}
	})
}

type creationVersionNameRowOpts struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
	key           string
	draft         *string
	handle        *ui.Handle
	focusPending  *bool
	placeholder   string
	saveLabel     string
	cancelLabel   string
	disableMotion bool
	onSave        func()
	onCancel      func()
}

func renderCreationVersionNameInputRow(c *ui.Context, opts creationVersionNameRowOpts) {
	t, p, tones, surf := opts.t, opts.p, opts.tones, opts.surf
	key, draft, handle, focusPending := opts.key, opts.draft, opts.handle, opts.focusPending
	placeholder, saveLabel, cancelLabel := opts.placeholder, opts.saveLabel, opts.cancelLabel
	disableMotion, onSave, onCancel := opts.disableMotion, opts.onSave, opts.onCancel
	ui.Row(c.Key(key)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		inBox := ui.Row(c.Key(key+"-box")).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(8).
			AlignItems(ui.Center)
		agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key(key+"-in"), draft).
				Bind(handle).
				FillWidth().MinWidth(0).
				FontSize(11.5).TextColor(p.Text).
				Placeholder(placeholder).PlaceholderColor(tones.Tertiary).
				Label(placeholder)
			if in.Focused() {
				inBox.Border(1, surf.ComposerFocusEdge)
			}
			if focusPending != nil && *focusPending {
				*focusPending = false
				handle.Focus(c)
			}
			in.OnSubmit(onSave)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					onCancel()
					return true
				}
				return false
			})
		})
		creationHeaderActionButton(c, creationHeaderBtnOpts{
			t: t, p: p, surf: surf, key: key + "-save",
			label: saveLabel, accentTint: true, disabled: strings.TrimSpace(*draft) == "", disableMotion: disableMotion,
			onClick: onSave,
		})
		creationHeaderActionButton(c, creationHeaderBtnOpts{
			t: t, p: p, surf: surf, key: key + "-cancel",
			label: cancelLabel, disableMotion: disableMotion,
			onClick: onCancel,
		})
	})
}

func (a *app) renderCreationPendingSaveRow(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, tones, surf, tx, se, disableMotion := pc.t, pc.p, pc.tones, pc.surf, pc.tx, pc.se, pc.disableMotion
	ui.Row(c.Key("creation-pending-name-row")).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		inBox := ui.Row(c.Key("creation-pending-name-box")).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(8).
			AlignItems(ui.Center)
		agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key("creation-pending-name-in"), &se.modals.pendingVersionName).
				Bind(&se.modals.pendingNameHandle).
				FillWidth().MinWidth(0).
				FontSize(11.5).TextColor(p.Text).
				Placeholder(tx.CreationVersionNamePlaceholder()).PlaceholderColor(tones.Tertiary).
				Label(tx.CreationVersionNamePlaceholder())
			if in.Focused() {
				inBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(func() {
				a.applyPendingCreationBuild()
			})
		})
		creationHeaderActionButton(c, creationHeaderBtnOpts{
			t: t, p: p, surf: surf, key: "creation-save-only-btn",
			label: tx.CreationSaveOnlyBtn(), disableMotion: disableMotion,
			onClick: func() {
				a.saveCreationVersion(kongproto.SlotPending, se.modals.pendingVersionName, false)
			},
		})
	})
}
