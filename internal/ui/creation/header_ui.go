package creation

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

var creationMoreChevDn = kit.IconRef{
	Symbol: "chevron.down",
	Weight: sfsymbols.Medium,
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M3.8 6L8 10.2 12.2 6"/>` +
			`</svg>`,
	)),
}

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

func (u *Controller) activeError(st kongproto.StatusSnapshot) string {
	for _, msg := range []string{
		u.ApplyErr,
		u.LastErr,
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

func creationHeaderCapsuleSurface(c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec, btn ui.Element, selected, disabled, disableMotion bool) {
	t := c.Theme()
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
		if scale != 1 && !kit.UsesTouchControls(c) {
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
	p, surf, key, label, accentTint, disabled, disableMotion, onClick :=
		o.p, o.surf, o.key, o.label, o.accentTint, o.disabled, o.disableMotion, o.onClick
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
		creationHeaderCapsuleSurface(c, p, surf, btn, false, disabled, disableMotion)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(textCol).SingleLine()
	})
	btn.OnClick(onClick)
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
		if scale != 1 && !kit.UsesTouchControls(c) {
			btn.Scale(scale, scale)
		}
	}
	textCol := p.AccentOnSolid
	if textCol == (ui.Color{}) {
		textCol = ui.Hex("#ffffff")
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(textCol).SingleLine()
	})
	btn.OnClick(onClick)
}

// HeaderLayout controls responsive visibility of Creation pane header pills and actions.
type HeaderLayout struct {
	ShowStatusPill      bool
	ShowStatusText      bool
	ShowInlineActions   bool
	ShowInlineSecondary bool
	ShowInlineTimeline  bool
}

// ComputeHeaderLayout computes which Creation controls fit in leafW.
func ComputeHeaderLayout(leafW float32, showHeaderActions, isSingleInLayer, pendingReady bool) HeaderLayout {
	if leafW <= 0 {
		return HeaderLayout{
			ShowStatusPill:      true,
			ShowStatusText:      true,
			ShowInlineActions:   true,
			ShowInlineSecondary: true,
			ShowInlineTimeline:  true,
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
	return HeaderLayout{
		ShowStatusPill:      leafW >= 120,
		ShowStatusText:      budget >= 240,
		ShowInlineActions:   showInlineActions,
		ShowInlineSecondary: showInlineSecondary,
		ShowInlineTimeline:  budget >= 460,
	}
}

func (u *Controller) RenderHeaderActions(c *ui.Context, t *ui.Theme, p kit.Palette, _ kit.UIMetrics, tx locales.Messages, blockID string, layout HeaderLayout) {
	if !layout.ShowInlineActions && !layout.ShowInlineTimeline {
		return
	}
	st := u.EffectiveStatus()
	surf := u.host.AgentSurfaces(t, p)
	disableMotion := u.host.PillMotionDisabled(c)
	setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)
	hasSetupCTA := layout.ShowInlineSecondary && setupPrompt != "" && !st.SourceInstalling && !st.ToolchainInstalling
	hasBuildCTA := layout.ShowInlineSecondary && st.ToolchainReady && st.RepoReady && !st.SourceUpdateNeeded
	hasApplyCTA := layout.ShowInlineActions && st.PendingReady
	if !layout.ShowInlineTimeline && !hasSetupCTA && !hasBuildCTA && !hasApplyCTA {
		return
	}

	if disableMotion && !u.RitualBurstAt.IsZero() {
		u.RitualBurstAt = time.Time{}
	}
	actionsRow := ui.Row(c.Key("creation-hdr-actions-" + blockID)).Shrink(0).Gap(5).AlignItems(ui.Center)
	if !disableMotion && !u.RitualBurstAt.IsZero() {
		raw := c.Now().Sub(u.RitualBurstAt).Seconds() / 0.36
		if raw >= 0 && raw < 1 {
			scale := max(float32(1.0), u.host.HD2DEnergyScale(c)*0.95)
			c.AnimationFrame()
			actionsRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				kit.DrawHD2DShockwaveBurst(pt, r.X+r.W*0.72, r.Y+r.H*0.5, float32(raw), scale, t.Dark, p)
			})
		} else {
			u.RitualBurstAt = time.Time{}
		}
	}
	actionsRow.Children(func() {
		if layout.ShowInlineTimeline {
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-hdr-workshop-" + blockID,
				label: tx.CreationOpenWorkshop(), disableMotion: disableMotion,
				onClick: func() { u.OpenWorkshop() },
			})
		}
		if hasSetupCTA {
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-hdr-setup-" + blockID,
				label: setupBtn, accentTint: true, disableMotion: disableMotion,
				onClick: func() {
					if sourceOnly {
						u.SetupSource()
					} else {
						u.SetupToolchain()
					}
				},
			})
		}
		if hasBuildCTA {
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-hdr-build-" + blockID,
				label: tx.CreationBuildAction(), accentTint: !st.PendingReady,
				disabled: st.BuildRunning || u.Applying, disableMotion: disableMotion,
				onClick: func() {
					if !disableMotion {
						u.RitualBurstAt = c.Now()
					}
					u.TriggerBuild("", "")
				},
			})
		}
		if hasApplyCTA {
			applyLabel := tx.CreationApplyHotSwap()
			if st.PendingServerChanged {
				applyLabel = tx.CreationApplyWithServerRestart()
			}
			creationHeaderApplyButton(c, "creation-hdr-apply-"+blockID, p, applyLabel, st.BuildRunning || u.Applying, disableMotion, func() {
				if !disableMotion {
					u.RitualBurstAt = c.Now()
				}
				u.applyPendingBuild()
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

type HeaderStatusPillArgs struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	Metrics     kit.UIMetrics
	Tx          locales.Messages
	BlockID     string
	PopoverOpen *bool
	Layout      HeaderLayout
}

func (u *Controller) RenderHeaderStatusPill(c *ui.Context, args HeaderStatusPillArgs) {
	t, p, m, tx, blockID, popOpen, hdrLayout := args.Theme, args.Palette, args.Metrics, args.Tx, args.BlockID, args.PopoverOpen, args.Layout
	if popOpen == nil || !hdrLayout.ShowStatusPill {
		return
	}
	u.ensureMaps()
	st := u.EffectiveStatus()
	now := c.Now()
	surf := u.host.AgentSurfaces(t, p)
	secTone, terTone, _ := u.host.ChatTones(t, p)
	disableMotion := u.host.PillMotionDisabled(c)
	errText := u.activeError(st)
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
		if strings.TrimSpace(u.ApplyErr) != "" {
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
	case u.Applying:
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

	btn := ui.ButtonBase(c.Key("creation-hdr-status-"+blockID)).
		Height(22).Padding(0, 8).Radius(11).Gap(5).Margin(0, 0, 0, 3).
		AlignItems(ui.Center).Shrink(0).
		Label(pillText).Tooltip(tx.CreationBannerTitle()).
		AccessSelected(*popOpen)

	loc := ui.Local(btn, "creation-popover-anim", func() creationPopoverLocal { return creationPopoverLocal{} })
	if !*popOpen {
		loc.openedAt = time.Time{}
	}

	if semanticTone.A > 0 {
		kit.StylePillControl(c, btn, semanticTone, false, disableMotion, false)
		if *popOpen {
			btn.Border(1, semanticTone.Alpha(0.48))
		} else {
			btn.Border(0.5, semanticBorder)
		}
	} else {
		creationHeaderCapsuleSurface(c, p, surf, btn, *popOpen, false, disableMotion)
	}

	btn.Children(func() {
		busy := u.Applying || st.SourceInstalling || st.ToolchainInstalling || st.BuildRunning
		kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.30), busy, disableMotion)
		if hdrLayout.ShowStatusText {
			ui.Text(c, pillText).FontSize(max(10.5, m.CaptionFont)).FontWeight(500).
				TextColor(textColor).MaxWidth(148).SingleLine().Ellipsis("…")
		}
		creationMoreChevDn.StandardView(c, chevColor).Shrink(0)
	})

	btn.OnClick(func() {
		*popOpen = !*popOpen
		if *popOpen && !disableMotion && !c.Instant() {
			loc.openedAt = c.Now()
		} else {
			loc.openedAt = time.Time{}
		}
	})

	popoverBg := surf.PopoverBg
	popoverBg.A = 255
	setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)

	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{Key: "creation-popover-sheet-" + blockID, Open: popOpen, Title: tx.CreationBannerTitle(), SheetBg: popoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			*popOpen = false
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
			u.renderPopoverBody(c, &creationPopoverRenderCtx{
				t: t, p: p, secondaryTone: secTone, tertiaryTone: terTone, surf: surf, tx: tx,
				blockID: blockID, popoverOpen: popOpen, hdrLayout: hdrLayout,
				st: st, now: now, errText: errText,
				setupPrompt: setupPrompt, setupBtn: setupBtn,
				srcPct: srcPct, tcPct: tcPct, buildPct: buildPct,
				sourceOnly: sourceOnly, disableMotion: disableMotion,
			})
		}
		if sheet {
			ui.Scroll(c.Key("creation-popover-sheet-scroll-"+blockID)).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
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
	tertiaryTone  ui.Color
	surf          kit.AgentSurfaceSpec
	host          Host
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
	t, p, tertiaryTone, surf, host := opts.t, opts.p, opts.tertiaryTone, opts.surf, opts.host
	key, draft, handle, focusPending := opts.key, opts.draft, opts.handle, opts.focusPending
	placeholder, saveLabel, cancelLabel := opts.placeholder, opts.saveLabel, opts.cancelLabel
	disableMotion, onSave, onCancel := opts.disableMotion, opts.onSave, opts.onCancel
	ui.Row(c.Key(key)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		inBox := ui.Row(c.Key(key+"-box")).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(8).
			AlignItems(ui.Center)
		host.StyleTrayFieldSurface(c, inBox, t.Dark, p)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key(key+"-in"), draft).
				Bind(handle).
				FillWidth().MinWidth(0).
				FontSize(kit.FontLabel).TextColor(p.Text).
				Placeholder(placeholder).PlaceholderColor(tertiaryTone).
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

func (u *Controller) renderPendingSaveRow(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, tertiaryTone, surf, tx, disableMotion := pc.t, pc.p, pc.tertiaryTone, pc.surf, pc.tx, pc.disableMotion
	ui.Row(c.Key("creation-pending-name-row")).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		inBox := ui.Row(c.Key("creation-pending-name-box")).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(8).
			AlignItems(ui.Center)
		u.host.StyleTrayFieldSurface(c, inBox, t.Dark, p)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key("creation-pending-name-in"), &u.Modals.PendingVersionName).
				Bind(&u.Modals.PendingNameHandle).
				FillWidth().MinWidth(0).
				FontSize(kit.FontLabel).TextColor(p.Text).
				Placeholder(tx.CreationVersionNamePlaceholder()).PlaceholderColor(tertiaryTone).
				Label(tx.CreationVersionNamePlaceholder())
			if in.Focused() {
				inBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(func() {
				u.applyPendingBuild()
			})
		})
		creationHeaderActionButton(c, creationHeaderBtnOpts{
			t: t, p: p, surf: surf, key: "creation-save-only-btn",
			label: tx.CreationSaveOnlyBtn(), disableMotion: disableMotion,
			onClick: func() {
				u.saveVersion(kongproto.SlotPending, u.Modals.PendingVersionName, false)
			},
		})
	})
}
