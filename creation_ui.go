package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/creation"
	"kong/locales"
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

func creationSlotLabel(tx locales.Messages, st creation.StatusSnapshot) string {
	if st.ActiveSlot == "" || st.ActiveSlot == creation.SlotFactory {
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

func creationWorkingBaseText(tx locales.Messages, st creation.StatusSnapshot) string {
	baseName := strings.TrimSpace(st.WorkingVersionName)
	if baseName == "" {
		baseName = tx.CreationSlotFactory()
	}
	if st.WorktreeDirty {
		return tx.CreationWorkingBaseModified(baseName)
	}
	return tx.CreationWorkingBaseLabel(baseName)
}

func creationSetupPromptAndAction(tx locales.Messages, st creation.StatusSnapshot) (prompt, action string, sourceOnly bool) {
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

func creationActiveError(a *app, st creation.StatusSnapshot) string {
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

func creationHeaderCapsuleSurface(t *ui.Theme, p uiPalette, surf agentSurfaceSpec, btn ui.Element, selected, disabled, disableMotion bool) {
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
			scale = btn.AnimateTo("pill-press", pressTarget, pillPressAnim)
		}
		if scale != 1 {
			btn.Scale(scale, scale)
		}
	}
}

func creationHeaderActionButton(c *ui.Context, t *ui.Theme, p uiPalette, surf agentSurfaceSpec, key, label string, accentTint, disabled, disableMotion bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Height(22).Padding(0, 9).Radius(11).
		AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Disabled(disabled).Shrink(0)
	textCol := p.Text
	if accentTint {
		stylePillControl(c, btn, p.Accent, disabled, disableMotion, false)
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

func creationPopoverButton(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	key, label string, primary, disabled, disableMotion bool,
	onClick func(),
) {
	btn := agentReqActionButton(c, p, tones, surf, key, label, primary, false, disabled, disableMotion, onClick)
	fg := p.Text
	if primary {
		fg = p.AccentOnSolid
	} else if disabled {
		fg = tones.Tertiary
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func creationHeaderApplyButton(c *ui.Context, key string, p uiPalette, label string, disabled, disableMotion bool, onClick func()) {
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
			scale = btn.AnimateTo("pill-press", pressTarget, pillPressAnim)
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

func (a *app) renderCreationHeaderActions(c *ui.Context, t *ui.Theme, p uiPalette, _ UIMetrics, tx locales.Messages, blk *UIBlock, hdrLayout creationHeaderLayout) {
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
				drawHD2DShockwaveBurst(pt, r.X+r.W*0.72, r.Y+r.H*0.5, float32(raw), scale, t.Dark, p)
			})
		} else {
			a.creation.ritualBurstAt = time.Time{}
		}
	}
	actionsRow.Children(func() {
		if hdrLayout.showInlineTimeline {
			creationHeaderActionButton(c, t, p, surf, "creation-hdr-workshop-"+blk.ID, tx.CreationOpenWorkshop(), false, false, disableMotion, func() {
				a.openCreativeWorkshop()
			})
		}
		if hasSetupCTA {
			creationHeaderActionButton(c, t, p, surf, "creation-hdr-setup-"+blk.ID, setupBtn, true, false, disableMotion, func() {
				if sourceOnly {
					a.setupCreationSource()
				} else {
					a.setupCreationToolchain()
				}
			})
		}
		if hasBuildCTA {
			creationHeaderActionButton(c, t, p, surf, "creation-hdr-build-"+blk.ID, tx.CreationBuildAction(), !st.PendingReady, st.BuildRunning || a.creation.applying, disableMotion, func() {
				if !disableMotion {
					a.creation.ritualBurstAt = c.Now()
				}
				a.triggerCreationBuild("", "")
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

func (a *app) renderCreationHeaderStatusPill(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages, blk *UIBlock, pv *agentPaneView, hdrLayout creationHeaderLayout) {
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
		AccessSelected(pv.creationPopoverOpen)

	loc := ui.Local(btn, "creation-popover-anim", func() creationPopoverLocal { return creationPopoverLocal{} })
	if !pv.creationPopoverOpen {
		loc.openedAt = time.Time{}
	}

	if semanticTone.A > 0 {
		stylePillControl(c, btn, semanticTone, false, disableMotion, false)
		if pv.creationPopoverOpen {
			btn.Border(1, semanticTone.Alpha(0.48))
		} else {
			btn.Border(0.5, semanticBorder)
		}
	} else {
		creationHeaderCapsuleSurface(t, p, surf, btn, pv.creationPopoverOpen, false, disableMotion)
	}

	btn.Children(func() {
		busy := a.creation.applying || st.SourceInstalling || st.ToolchainInstalling || st.BuildRunning
		renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.30), busy, disableMotion)
		if hdrLayout.showStatusText {
			ui.Text(c, pillText).FontSize(max(10.5, m.CaptionFont)).FontWeight(500).
				TextColor(textColor).MaxWidth(148).SingleLine().Ellipsis("…")
		}
		agentMoreChevDn.standardView(c, chevColor).Shrink(0)
	})

	btn.OnClick(func() {
		pv.creationPopoverOpen = !pv.creationPopoverOpen
		if pv.creationPopoverOpen && !disableMotion && !c.Instant() {
			loc.openedAt = c.Now()
		} else {
			loc.openedAt = time.Time{}
		}
	})

	popoverBg := surf.PopoverBg
	popoverBg.A = 255
	setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)

	phonePopoverOrSheet(c, "creation-popover-sheet-"+blk.ID, btn, &pv.creationPopoverOpen, tx.CreationBannerTitle(), popoverBg, surf.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			pv.creationPopoverOpen = false
		})

		if !sheet {
			panel.Column().
				Width(404).MaxWidthPercent(94).
				Margin(6, 0, 0, 0).Padding(12, 14).Gap(9).Radius(13).
				Background(popoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.26)).AttachEdgeMargin(10).
				AttachTo(btn, ui.AnchorBottomStart, ui.AnchorTopStart).
				Label(tx.CreationBannerTitle())

			enterOp, enterSc, enterY, entering := agentPopoverEntrance(c.Now(), loc.openedAt, disableMotion || c.Instant())
			if entering {
				panel.Opacity(enterOp).Scale(enterSc, enterSc)
				c.AnimationFrame()
			}
			if enterY != 0 {
				panel.Translate(0, -enterY)
			}
		}

		renderBody := func() {

			// Header row inside popover: title + slot/version/toolchain badges + rename/save + revert.
			ui.Row(c.Key("creation-popover-head-" + blk.ID)).FillWidth().Wrap().Gap(8).
				Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Column(c).Gap(2).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
						creationIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, tx.CreationBannerTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
						creationBadge(c, p, "info", creationSlotLabel(tx, st))
						if st.ToolchainReady {
							creationBadge(c, p, "done", tx.CreationToolchainReadyBadge())
						}
					})
					ui.Text(c, tx.CreationBannerDesc()).FontSize(11.5).TextColor(tones.Secondary)
				})
				ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
					if st.ActiveVersionID != "" {
						creationHeaderActionButton(c, t, p, surf, "creation-pop-rename-active", tx.CreationRenameVersion(), false, false, disableMotion, func() {
							se.savingCurrentOpen = false
							se.confirmDeleteVersionID = ""
							se.renamingVersionID = st.ActiveVersionID
							se.renamingDraft = st.ActiveVersionName
							se.renamingFocus = true
						})
					} else if st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory {
						creationHeaderActionButton(c, t, p, surf, "creation-pop-save-active", tx.CreationSaveVersionBtn(), false, false, disableMotion, func() {
							se.renamingVersionID = ""
							se.savingCurrentOpen = true
							se.savingCurrentSlot = st.ActiveSlot
							se.savingCurrentDraft = ""
							se.savingCurrentFocus = true
						})
					}
					if !hdrLayout.showInlineTimeline {
						creationPopoverButton(c, p, tones, surf, "creation-open-workshop-btn", tx.CreationOpenWorkshop(), false, false, disableMotion, func() {
							pv.creationPopoverOpen = false
							a.openCreativeWorkshop()
						})
					}
					if st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory {
						creationPopoverButton(c, p, tones, surf, "creation-revert-btn", tx.CreationRevertFactory(), false, a.creation.applying, disableMotion, func() {
							a.revertToFactoryBuild()
						})
					}
				})
			})

			if se.savingCurrentOpen {
				renderCreationVersionNameInputRow(
					c, t, p, tones, surf,
					"creation-pop-save-active-row",
					&se.savingCurrentDraft,
					&se.savingNameHandle,
					&se.savingCurrentFocus,
					tx.CreationVersionNamePlaceholder(),
					tx.CreationSaveConfirm(),
					tx.CreationCancel(),
					disableMotion,
					func() {
						a.saveCreationVersion(se.savingCurrentSlot, se.savingCurrentDraft, false)
					},
					func() {
						se.savingCurrentOpen = false
						se.savingCurrentDraft = ""
						se.savingCurrentSlot = ""
					},
				)
			}

			if st.RepoReady {
				canResetToFactory := st.WorkingVersionID != "" || st.WorktreeDirty
				ui.Row(c.Key("creation-pop-working-base")).FillWidth().Padding(6, 9).Gap(8).Radius(8).
					Background(t.Text.Alpha(0.04)).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).Children(func() {
					ui.Text(c, creationWorkingBaseText(tx, st)).FontSize(11.5).TextColor(tones.Secondary).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if canResetToFactory {
						creationHeaderActionButton(c, t, p, surf, "creation-pop-dev-factory", tx.CreationDevelopFromFactory(), false, st.BuildRunning || a.creation.applying, disableMotion, func() {
							pv.creationPopoverOpen = false
							a.developFromCreationVersion(creation.SlotFactory)
						})
					}
				})
			}

			if st.UpgradeFallbackReason != "" {
				a.renderAgentNoticeBanner(c, p, "warning", tx.CreationFallbackNotice(st.UpgradeFallbackReason))
			}
			if errText != "" {
				a.renderAgentNoticeBanner(c, p, "error", errText)
			}

			if st.NeedsAdaptationCount > 0 || st.UpgradedFromSlot != "" {
				ui.Row(c.Key("creation-upgrade-banner")).FillWidth().Wrap().Padding(8, 10).Gap(8).Radius(8).
					Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.30)).
					Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
					msg := tx.CreationUpgradeBannerClean()
					if st.NeedsAdaptationCount > 0 {
						msg = tx.CreationUpgradeBannerTitle(st.NeedsAdaptationCount)
					}
					ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
					if firstID := firstNeedsAdaptFeatureID(st.Features); firstID != "" {
						creationPopoverButton(c, p, tones, surf, "creation-adapt-first-btn", tx.CreationAdaptWithAI(), false, false, disableMotion, func() {
							pv.creationPopoverOpen = false
							a.adaptCreationMigration(firstID, false)
						})
					}
				})
			}

			if st.SourceInstalling {
				ui.Column(c.Key("creation-src-progress")).FillWidth().Gap(5).Children(func() {
					ui.Text(c, tx.CreationDownloadingSource(st.SourceStage, srcPct)).FontSize(11.5).TextColor(p.Text)
					creationProgressBar(c, p, st.SourceProgress, disableMotion)
				})
			} else if st.ToolchainInstalling {
				ui.Column(c.Key("creation-tc-progress")).FillWidth().Gap(5).Children(func() {
					ui.Text(c, tx.CreationToolchainInstalling(st.ToolchainStage, tcPct)).FontSize(11.5).TextColor(p.Text)
					creationProgressBar(c, p, st.ToolchainProgress, disableMotion)
				})
			} else if setupPrompt != "" {
				ui.Row(c.Key("creation-tc-setup")).FillWidth().Wrap().Gap(8).
					Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, setupPrompt).FontSize(12).TextColor(tones.Secondary).Grow(1).MinWidth(0)
					if !hdrLayout.showInlineSecondary {
						creationPopoverButton(c, p, tones, surf, "creation-setup-tc-btn", setupBtn, true, false, disableMotion, func() {
							if sourceOnly {
								a.setupCreationSource()
							} else {
								a.setupCreationToolchain()
							}
						})
					}
				})
			}

			if a.creation.applying || st.BuildRunning {
				prog := st.BuildProgress
				stageLine := tx.CreationApplying()
				if a.creation.applying {
					if prog < 0.96 {
						prog = 0.96
					}
				} else {
					stageLine = tx.CreationBuildRunning(creationBuildStageLabel(tx, st.BuildStage))
				}
				ui.Column(c.Key("creation-build-progress")).FillWidth().Gap(5).MinWidth(0).Children(func() {
					ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, stageLine).FontSize(12).FontWeight(500).TextColor(p.Accent).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if st.BuildRunning && buildPct > 0 {
							ui.Text(c, strconv.Itoa(buildPct)+"%").
								FontSize(11.5).FontWeight(600).TextColor(p.Accent).Shrink(0)
						}
					})
					creationProgressBar(c, p, prog, disableMotion)
					if st.BuildRunning && strings.TrimSpace(st.BuildDetail) != "" {
						ui.Text(c, strings.TrimSpace(st.BuildDetail)).
							Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
							TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					}
				})
			}

			statusText := ""
			statusColor := p.Accent
			if st.PendingReady && st.LastReceipt != nil && !st.BuildRunning && !a.creation.applying {
				statusText = tx.CreationBuildPendingReady(shortCreationBuildID(st.LastReceipt.BuildID))
				statusColor = p.Text
			}
			hasLogs := strings.TrimSpace(st.BuildLog) != ""
			copyPayload := formatCreationClipboardLog(st.BuildLog, errText)
			hasCopyable := copyPayload != ""
			logCopied := now.Before(se.copiedLogUntil)
			if logCopied {
				c.After(se.copiedLogUntil.Sub(now))
			}
			showPopoverBuild := !hdrLayout.showInlineSecondary && st.ToolchainReady && st.RepoReady && !st.SourceUpdateNeeded
			showPopoverApply := !hdrLayout.showInlineActions && st.PendingReady
			if statusText != "" || hasLogs || hasCopyable || showPopoverBuild || showPopoverApply {
				popActionsRow := ui.Row(c.Key("creation-actions")).FillWidth().Wrap().Gap(8).
					Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0)
				if !disableMotion && !a.creation.ritualBurstAt.IsZero() {
					raw := c.Now().Sub(a.creation.ritualBurstAt).Seconds() / 0.36
					if raw >= 0 && raw < 1 {
						scale := max(float32(1.0), a.hd2dEnergyScale(c)*0.95)
						c.AnimationFrame()
						popActionsRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
							drawHD2DShockwaveBurst(pt, r.X+r.W*0.76, r.Y+r.H*0.5, float32(raw), scale, t.Dark, p)
						})
					} else if !hdrLayout.showInlineActions && !hdrLayout.showInlineSecondary {
						a.creation.ritualBurstAt = time.Time{}
					}
				}
				popActionsRow.Children(func() {
					ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
						if statusText != "" {
							ui.Text(c, statusText).FontSize(12).FontWeight(500).TextColor(statusColor)
						}
					})
					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						if hasCopyable {
							copyLabel := tx.CreationCopyLogs()
							if logCopied {
								copyLabel = tx.CreationLogsCopied()
							}
							services := c.Services()
							creationPopoverButton(c, p, tones, surf, "creation-copy-logs", copyLabel, false, false, disableMotion, func() {
								services.WriteClipboard(copyPayload)
								se.copiedLogUntil = now.Add(1800 * time.Millisecond)
							})
						}
						if hasLogs {
							logLabel := tx.CreationShowLogs()
							if a.creation.bannerLogExpanded {
								logLabel = tx.CreationHideLogs()
							}
							creationPopoverButton(c, p, tones, surf, "creation-toggle-logs", logLabel, false, false, disableMotion, func() {
								a.creation.bannerLogExpanded = !a.creation.bannerLogExpanded
							})
						}
						if showPopoverBuild {
							creationPopoverButton(c, p, tones, surf, "creation-build-btn", tx.CreationBuildAction(), false, st.BuildRunning || a.creation.applying, disableMotion, func() {
								if !disableMotion {
									a.creation.ritualBurstAt = c.Now()
								}
								a.triggerCreationBuild("", "")
							})
						}
						if showPopoverApply {
							applyLabel := tx.CreationApplyHotSwap()
							if st.PendingServerChanged {
								applyLabel = tx.CreationApplyWithServerRestart()
							}
							creationPopoverButton(c, p, tones, surf, "creation-apply-btn", applyLabel, true, st.BuildRunning || a.creation.applying, disableMotion, func() {
								if !disableMotion {
										a.creation.ritualBurstAt = c.Now()
									}
									a.applyPendingCreationBuild()
								})
						}
					})
				})
			}

			if st.PendingReady && st.LastReceipt != nil && !st.BuildRunning && !a.creation.applying {
				renderCreationPendingSaveRow(c, t, p, tones, surf, tx, se, disableMotion, a)
			}

			if a.creation.bannerLogExpanded && hasLogs {
				ui.Box(c.Key("creation-build-log")).FillWidth().Radius(8).
					Background(p.Canvas).Border(1, p.Border).Clip().Children(func() {
					ui.Scroll(c.Key("creation-build-log-scroll")).FillWidth().MaxHeight(220).Padding(8, 10).Children(func() {
						ui.Column(c.Key("creation-build-log-content")).FillWidth().Selectable().Children(func() {
							ui.Text(c, displayHomeText(strings.TrimSpace(st.BuildLog))).
								Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Secondary)
						})
					})
				})
			}

			if len(st.Versions) > 0 {
				renderCreationPopoverCollectionsSection(c, t, p, tones, surf, tx, st, se, pv, disableMotion, a)
			}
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

func renderCreationVersionNameInputRow(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	surf agentSurfaceSpec,
	key string,
	draft *string,
	handle *ui.Handle,
	focusPending *bool,
	placeholder string,
	saveLabel string,
	cancelLabel string,
	disableMotion bool,
	onSave func(),
	onCancel func(),
) {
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
		creationHeaderActionButton(c, t, p, surf, key+"-save", saveLabel, true, strings.TrimSpace(*draft) == "", disableMotion, onSave)
		creationHeaderActionButton(c, t, p, surf, key+"-cancel", cancelLabel, false, false, disableMotion, onCancel)
	})
}

func renderCreationPendingSaveRow(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	surf agentSurfaceSpec,
	tx locales.Messages,
	se *creationFrontendState,
	disableMotion bool,
	a *app,
) {
	ui.Row(c.Key("creation-pending-name-row")).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		inBox := ui.Row(c.Key("creation-pending-name-box")).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(8).
			AlignItems(ui.Center)
		agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key("creation-pending-name-in"), &se.pendingVersionName).
				Bind(&se.pendingNameHandle).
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
		creationHeaderActionButton(c, t, p, surf, "creation-save-only-btn", tx.CreationSaveOnlyBtn(), false, false, disableMotion, func() {
			a.saveCreationVersion(creation.SlotPending, se.pendingVersionName, false)
		})
	})
}

func renderCreationPopoverCollectionsSection(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	surf agentSurfaceSpec,
	tx locales.Messages,
	st creation.StatusSnapshot,
	se *creationFrontendState,
	pv *agentPaneView,
	disableMotion bool,
	a *app,
) {
	ui.Column(c.Key("creation-pop-versions")).FillWidth().Gap(6).MinWidth(0).Children(func() {
		ui.Row(c.Key("creation-pop-versions-hdr")).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.CreationSavedVersionsTitle()).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary)
			creationHeaderActionButton(c, t, p, surf, "creation-pop-all-versions", tx.CreationManageVersionsBtn(len(st.Versions)), false, false, disableMotion, func() {
				pv.creationPopoverOpen = false
				a.openCreativeWorkshop()
			})
		})
		ui.Box(c.Key("creation-pop-versions-box")).FillWidth().Radius(8).
			Background(p.Canvas.Alpha(0.7)).Border(1, p.Border.Alpha(0.7)).Clip().Children(func() {
			ui.Scroll(c.Key("creation-pop-versions-scroll")).FillWidth().MaxHeight(168).Padding(6).Children(func() {
				ui.Column(c.Key("creation-pop-versions-list")).FillWidth().Gap(6).MinWidth(0).Children(func() {
					busy := st.BuildRunning || a.creation.applying
					for _, v := range st.Versions {
						v := v
						isActive := st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory && v.ID == st.ActiveVersionID
						isWorking := v.ID == st.WorkingVersionID
						canDevelop := !isWorking || st.WorktreeDirty
						deleting := se.confirmDeleteVersionID == v.ID

						ui.Column(c.Key("creation-pop-ver-"+v.ID)).FillWidth().Padding(6, 8).Gap(5).Radius(7).
							Background(t.Text.Alpha(0.035)).Border(0.5, p.Border.Alpha(0.55)).MinWidth(0).Children(func() {
							if se.renamingVersionID == v.ID {
								renderCreationVersionNameInputRow(
									c, t, p, tones, surf,
									"creation-pop-ren-"+v.ID,
									&se.renamingDraft,
									&se.renameHandle,
									&se.renamingFocus,
									tx.CreationVersionNamePlaceholder(),
									tx.CreationSaveConfirm(),
									tx.CreationCancel(),
									disableMotion,
									func() { a.renameCreationVersion(v.ID, se.renamingDraft) },
									func() {
										se.renamingVersionID = ""
										se.renamingDraft = ""
									},
								)
								return
							}

							ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).Children(func() {
								ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
									ui.Text(c, v.Name).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
									if isActive {
										creationBadge(c, p, "done", tx.CreationVersionRunningBadge())
									}
									if isWorking {
										creationBadge(c, p, "info", tx.CreationVersionBaseBadge())
									}
									if v.NeedsRebuild {
										creationBadge(c, p, "warning", tx.CreationVersionNeedsRebuildBadge())
									}
								})
								if buildTag := shortCreationBuildID(v.BuildID); buildTag != "" {
									ui.Text(c, buildTag).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10)).TextColor(tones.Tertiary)
								}
							})

							ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
								if !isActive {
									actLabel := tx.CreationSwitchToVersion()
									if v.NeedsRebuild {
										actLabel = tx.CreationRebuildVersion()
									}
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-apply-"+v.ID, actLabel, true, busy, disableMotion, func() {
										a.switchToSavedCreationVersion(v)
									})
								}
								if canDevelop {
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-dev-"+v.ID, tx.CreationDevelopFromVersion(), false, busy, disableMotion, func() {
										pv.creationPopoverOpen = false
										a.developFromCreationVersion(v.ID)
									})
								}
								creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-ren-"+v.ID, tx.CreationRenameVersion(), false, false, disableMotion, func() {
									se.savingCurrentOpen = false
									se.confirmDeleteVersionID = ""
									se.renamingVersionID = v.ID
									se.renamingDraft = v.Name
									se.renamingFocus = true
								})
								if deleting {
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-del-ok-"+v.ID, tx.CreationConfirmDeleteVersion(), false, false, disableMotion, func() {
										a.deleteCreationVersion(v.ID)
									})
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-del-no-"+v.ID, tx.CreationCancel(), false, false, disableMotion, func() {
										se.confirmDeleteVersionID = ""
									})
								} else {
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-del-"+v.ID, tx.CreationDeleteVersion(), false, false, disableMotion, func() {
										se.confirmDeleteVersionID = v.ID
									})
								}
							})
						})
					}
				})
			})
		})
	})
}

func (a *app) creationSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	if a.settings.subpage == "creative_workshop" {
		a.creationWorkshopSubpage(c, p, card)
		return
	}
	st := a.effectiveCreationStatus()
	activeCount := 0
	for _, fp := range st.Features {
		if fp.Enabled && fp.Status == creation.FeatureStatusActive {
			activeCount++
		}
	}

	errNotice := strings.TrimSpace(a.creation.applyErr)
	if errNotice == "" {
		errNotice = strings.TrimSpace(a.creation.lastErr)
	}
	if errNotice == "" {
		errNotice = strings.TrimSpace(st.SourceError)
	}
	if errNotice == "" {
		errNotice = strings.TrimSpace(st.ToolchainError)
	}
	if errNotice == "" {
		errNotice = strings.TrimSpace(st.BuildError)
	}
	settingsHeading(c, p, tx.CreationDevCardTitle(), true)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.CreationActiveRuntimeRow(), creationSlotLabel(tx, st), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory {
					settingsButton(c, "dev-revert-factory", p, tx.CreationRevertFactory()).
						Disabled(a.creation.applying).
						OnClick(func() {
							a.revertToFactoryBuild()
						})
				}
				settingsPrimaryButton(c, "dev-open-creation", p, tx.CreationSidebarAction()).
					Disabled(a.creation.opening).
					OnClick(func() {
						a.openCreationSession(false)
					})
			})
		})
		settingsRule(c, p)
		setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)
		tcDetail := tx.CreationToolchainReadyBadge()
		switch {
		case st.SourceInstalling:
			tcDetail = tx.CreationDownloadingSource(st.SourceStage, int(math.Round(float64(clamp01(float32(st.SourceProgress))*100))))
		case st.ToolchainInstalling:
			tcDetail = tx.CreationToolchainInstalling(st.ToolchainStage, int(math.Round(float64(clamp01(float32(st.ToolchainProgress))*100))))
		case setupPrompt != "":
			tcDetail = setupPrompt
		}
		settingsRow(c, p, tx.CreationEnvRow(), tcDetail, func() {
			switch {
			case st.SourceInstalling || st.ToolchainInstalling:
				btnText := setupBtn
				if btnText == "" {
					btnText = tx.CreationToolchainSetupAction()
				}
				settingsButton(c, "dev-setup-tc", p, btnText).Disabled(true)
			case setupPrompt != "":
				settingsButton(c, "dev-setup-tc", p, setupBtn).
					OnClick(func() {
						if sourceOnly {
							a.setupCreationSource()
						} else {
							a.setupCreationToolchain()
						}
					})
			default:
				creationBadge(c, p, "done", tx.CreationToolchainReadyBadge())
			}
		})
		settingsRule(c, p)
		timelineSummary := tx.CreationFeatureCountSummary(activeCount, len(st.Features))
		if len(st.Versions) > 0 {
			timelineSummary = tx.CreationWorkshopSettingsSummary(activeCount, len(st.Features), len(st.Versions))
		}
		settingsRow(c, p, tx.CreationSubpageWorkshop(), timelineSummary, func() {
			settingsButton(c, "dev-open-workshop", p, tx.CreationOpenWorkshop()).
				OnClick(func() {
					a.settings.navigateSubpage("creative_workshop")
					if a.server.connected {
						a.refreshCreationStatus()
					}
				})
		})
	})
	// The error sits below the card, so a failure never pushes the control the
	// user just pressed out from under the pointer.
	if errNotice != "" {
		ui.Row(c).FillWidth().Margin(10, 0, 0, 0).Children(func() {
			a.renderAgentNoticeBanner(c, p, "error", errNotice)
		})
	}

}

func (a *app) logsSettings(c *ui.Context, p uiPalette, card ui.Color, firstArg ...bool) {
	tx := a.tx(c)
	first := true
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	target, prefs := a.targetSettingsPrefs()
	isLocal := target == localServerID
	settingsHeading(c, p, tx.CatLogs(), first)
	if isLocal {
		a.renderPendingCrashBanner(c, p)
	}
	settingsCard(c, card, func() {
		services := c.Services()
		now := c.Now()
		onChange := a.settingsPrefsOnChange()
		settingsRow(c, p, tx.DeveloperModeTitle(), tx.DeveloperModeDesc(), func() {
			settingsSwitchKeyed(c.Key("logs-collection-switch"), &prefs.Developer.Enabled).
				Label(tx.DeveloperModeTitle()).
				OnChange(func() {
					onChange()
					if target == localServerID {
						a.syncDiagnosticsCollection()
					}
				})
		})
		if !isLocal {
			return
		}
		settingsRule(c, p)

		usageBytes, usageFiles := diagnosticsUsage(a.diagnosticsStateDir())
		logsCleared := !a.diag.logsClearedUntil.IsZero() && now.Before(a.diag.logsClearedUntil)
		if logsCleared {
			c.After(a.diag.logsClearedUntil.Sub(now))
		}
		clearLabel := tx.LogsClearAction()
		if logsCleared {
			clearLabel = "✓ " + tx.LogsClearedAction()
		}
		settingsRow(c, p, tx.LogsStorageTitle(), tx.LogsUsageFmt(formatDiagnosticSize(usageBytes), usageFiles), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				settingsButton(c, "logs-reveal-folder", p, tx.LogsRevealAction()).
					OnClick(func() { a.revealDiagnosticsFolder() })
				settingsButton(c, "logs-clear", p, clearLabel).
					OnClick(func() { a.clearDiagnosticLogs() })
			})
		})
		settingsRule(c, p)

		bundleDesc := tx.DeveloperBundleDisabledDesc()
		switch {
		case a.diag.exporting:
			bundleDesc = tx.DeveloperBundleExportingDesc()
		case a.prefs.Developer.Enabled && a.diag.lastExportPath != "":
			bundleDesc = tx.DeveloperBundleSavedFmt(filepath.Base(a.diag.lastExportPath))
		case a.prefs.Developer.Enabled:
			bundleDesc = tx.DeveloperBundleReadyDesc()
		}
		exportLabel := tx.DeveloperExportBundleAction()
		if a.diag.exporting {
			exportLabel = tx.DeveloperExportingAction()
		}
		settingsRow(c, p, tx.DeveloperBundleTitle(), bundleDesc, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if a.prefs.Developer.Enabled && !a.diag.exporting && a.diag.lastExportPath != "" {
					settingsButton(c, "logs-reveal-bundle", p, tx.FilePreviewRevealInFinder()).
						OnClick(func() {
							a.revealLastDiagnosticBundle()
						})
				}
				settingsButton(c, "logs-export-bundle", p, exportLabel).
					Disabled(!a.prefs.Developer.Enabled || a.diag.exporting).
					OnClick(func() {
						a.exportDiagnosticsInteractive()
					})
			})
		})
		settingsRule(c, p)

		debugCopied := !a.diag.debugCopiedUntil.IsZero() && now.Before(a.diag.debugCopiedUntil)
		if debugCopied {
			c.After(a.diag.debugCopiedUntil.Sub(now))
		}
		copyLabel := tx.ShortcutActionClientDebugCopy()
		if debugCopied {
			copyLabel = "✓ " + tx.ServerCopied()
		}
		settingsRow(c, p, tx.DeveloperDebugSummaryTitle(), tx.DeveloperDebugSummaryDesc(), func() {
			settingsButton(c, "logs-copy-debug", p, copyLabel).
				OnClick(func() {
					services.WriteClipboard(a.debugSummaryClipboardText())
					a.diag.debugCopiedUntil = now.Add(1400 * time.Millisecond)
				})
		})
		settingsRule(c, p)
		feedbackDesc := tx.FeedbackSettingsDesc()
		if a.feedback.pendingCrash != nil {
			feedbackDesc = tx.FeedbackSettingsCrashReadyDesc()
		}
		settingsRow(c, p, tx.FeedbackSettingsTitle(), feedbackDesc, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if a.feedback.pendingCrash != nil {
					settingsPrimaryButton(c, "logs-report-crash", p, tx.FeedbackSettingsReportCrashAction()).
						OnClick(func() {
							a.openFeedbackDialog(true, true)
						})
				}
				settingsButton(c, "logs-send-feedback", p, tx.FeedbackSettingsSendAction()).
					OnClick(func() {
						a.openFeedbackDialog(false, true)
					})
			})
		})
	})
	settingsFootnote(c, p, tx.LogsRetentionNote())
}

func (a *app) labsSettings(c *ui.Context, p uiPalette, card ui.Color, firstArg ...bool) {
	tx := a.tx(c)
	first := true
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	settingsHeading(c, p, tx.ExperimentalHeading(), first)
	target, prefs := a.targetSettingsPrefs()
	hudLayoutSeg := a.targetSettingsMetalHUDLayoutSeg(target)
	onChange := a.settingsPrefsOnChange()
	settingsCard(c, card, func() {
		promptSugVal := prefs.Developer.PromptSuggestions
		remoteOffline := false
		if target != localServerID {
			a.refreshRemoteDeviceExperimentalAsync(target, false)
			if r := a.remoteDeviceSettings(target); r != nil && r.experimentalLoaded {
				promptSugVal = r.experimental.Config.PromptSuggestions
			}
			remoteOffline = a.serverClientFor(target) == nil
		}
		settingsRow(c, p, tx.ExperimentalPromptSuggestionsTitle(), tx.ExperimentalPromptSuggestionsDesc(), func() {
			settingsSwitchKeyed(c.Key("labs-prompt-suggestions"), &promptSugVal).
				Label(tx.ExperimentalPromptSuggestionsTitle()).
				Disabled(remoteOffline).
				OnChange(func() {
					a.configureExperimentalPromptSuggestionsForTarget(target, promptSugVal)
				})
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.ExperimentalMinimalStreamTitle(), tx.ExperimentalMinimalStreamDesc(), func() {
			settingsSwitchKeyed(c.Key("labs-minimal-stream"), &prefs.Developer.MinimalStream).
				Label(tx.ExperimentalMinimalStreamTitle()).
				OnChange(onChange)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.LayoutGuidesTitle(), tx.LayoutGuidesDesc(), func() {
			settingsSwitchKeyed(c.Key("labs-layout-guides"), &prefs.Developer.LayoutGuides).
				Label(tx.LayoutGuidesTitle()).
				OnChange(onChange)
		})
		if metalHUDSupported() && platformDesktop {
			settingsRule(c, p)
			settingsRow(c, p, tx.MetalHudTitle(), tx.MetalHudDesc(), func() {
				settingsSwitchKeyed(c.Key("labs-metal-hud"), &prefs.Developer.MetalHUD).
					Label(tx.MetalHudTitle()).
					OnChange(func() {
						a.withTargetSettingsAction(target, a.metalHUDSettingChanged)
					})
			})
			if prefs.Developer.MetalHUD {
				settingsRule(c, p)
				settingsRow(c, p, tx.MetalHudLayoutTitle(), "", func() {
					*hudLayoutSeg = metalHUDLayoutSegment(prefs.Developer.MetalHUDLayout)
					a.keyedSegmented(c, "labs-hud-layout", hudLayoutSeg, tx.MetalHudLayoutFPS(), tx.MetalHudLayoutFull()).
						Label(tx.MetalHudLayoutTitle()).
						MinWidth(176).
						OnChange(func() {
							prefs.Developer.MetalHUDLayout = metalHUDLayoutFromSegment(*hudLayoutSeg)
							onChange()
						})
				})
			}
		}
	})
	var codexSt agentsvc.CodexBinaryState
	if target == localServerID {
		codexSt = a.currentCodexBinaryState()
	} else if r := a.remoteDeviceSettings(target); r != nil && r.codexBinaryLoaded {
		codexSt = r.codexBinary
	}
	if codexSt.Installed && strings.TrimSpace(codexSt.InstalledVersion) != "" {
		if sv := agentsvc.ParseCodexServerVersion("", codexSt.InstalledVersion); sv.Known && !sv.AtLeast(0, 165, 0) {
			settingsFootnote(c, p, tx.ExperimentalPromptSuggestionsUnsupportedFmt(codexSt.InstalledVersion))
		}
	}
}

func (a *app) creationWorkshopSubpage(c *ui.Context, p uiPalette, card ui.Color) {
	t := c.Theme()
	tx := a.tx(c)
	st := a.effectiveCreationStatus()
	se := a.ensureCreationState()
	now := c.Now()
	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	disableMotion := a.pillMotionDisabled(c)
	busy := st.BuildRunning || a.creation.applying

	activeItemsCount := 0
	for _, fp := range st.Features {
		if fp.Enabled && fp.Status == creation.FeatureStatusActive {
			activeItemsCount++
		}
	}

	// 1. Overview section.
	settingsHeading(c, p, tx.CreationOverviewSectionTitle(), true)
	settingsCard(c, card, func() {
		ui.Column(c.Key("timeline-summary-col")).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
			ui.Column(c.Key("timeline-summary-row")).FillWidth().Gap(3).MinWidth(0).Children(func() {
				curCollLabel := tx.CreationOverviewCurrentCollection(activeItemsCount)
				if st.WorktreeDirty {
					curCollLabel = tx.CreationOverviewCurrentCollectionDirty(activeItemsCount)
				}
				ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, curCollLabel).FontSize(13).FontWeight(600).TextColor(p.Text)
					ui.Text(c, tx.CreationOverviewActiveBuild(creationSlotLabel(tx, st))).FontSize(12).FontWeight(500).TextColor(p.Muted)
					if st.PendingReady && st.LastReceipt != nil {
						creationBadge(c, p, "info", tx.CreationBuildPendingReady(shortCreationBuildID(st.LastReceipt.BuildID)))
					}
				})
				if st.RepoReady {
					ui.Text(c, creationWorkingBaseText(tx, st)).FontSize(11.5).TextColor(p.Muted)
				} else {
					ui.Text(c, tx.CreationBannerDesc()).FontSize(11.5).TextColor(p.Muted)
				}
			})
			ui.Row(c.Key("timeline-summary-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				settingsButton(c, "timeline-open-chat", p, tx.CreationSidebarAction()).
					OnClick(func() { a.openCreationSession(false) })
				if st.ToolchainReady && st.RepoReady {
					buildLabel := tx.CreationBuildAction()
					if len(st.Features) > 0 {
						buildLabel = tx.CreationRebuildStack()
					}
					settingsButton(c, "timeline-rebuild-btn", p, buildLabel).
						Disabled(busy).
						OnClick(func() { a.triggerCreationBuild("", "") })
				}
				saveSlot := ""
				switch {
				case st.PendingReady:
					saveSlot = creation.SlotPending
				case st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory && st.ActiveVersionID == "":
					saveSlot = st.ActiveSlot
				}
				if saveSlot != "" && !se.savingCurrentOpen {
					settingsButton(c, "timeline-save-version-btn", p, tx.CreationSaveVersionBtn()).
						Disabled(busy).
						OnClick(func() {
							se.renamingVersionID = ""
							se.savingCurrentOpen = true
							se.savingCurrentSlot = saveSlot
							se.savingCurrentDraft = ""
							se.savingCurrentFocus = true
						})
				}
				if st.PendingReady {
					applyLabel := tx.CreationApplyHotSwap()
					if st.PendingServerChanged {
						applyLabel = tx.CreationApplyWithServerRestart()
					}
					settingsPrimaryButton(c, "timeline-apply-btn", p, applyLabel).
						Disabled(busy).
						OnClick(func() { a.applyPendingCreationBuild() })
				}
				if st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory {
					settingsButton(c, "timeline-revert-btn", p, tx.CreationRevertFactory()).
						Disabled(a.creation.applying).
						OnClick(func() { a.revertToFactoryBuild() })
				}
				if st.RepoReady && (st.WorkingVersionID != "" || st.WorktreeDirty) {
					settingsButton(c, "timeline-dev-factory-btn", p, tx.CreationDevelopFromFactory()).
						Disabled(busy).
						OnClick(func() { a.developFromCreationVersion(creation.SlotFactory) })
				}
			})
			if se.savingCurrentOpen {
				renderCreationVersionNameInputRow(
					c, t, p, tones, surf,
					"timeline-save-cur-row",
					&se.savingCurrentDraft,
					&se.savingNameHandle,
					&se.savingCurrentFocus,
					tx.CreationVersionNamePlaceholder(),
					tx.CreationSaveConfirm(),
					tx.CreationCancel(),
					disableMotion,
					func() { a.saveCreationVersion(se.savingCurrentSlot, se.savingCurrentDraft, false) },
					func() {
						se.savingCurrentOpen = false
						se.savingCurrentDraft = ""
						se.savingCurrentSlot = ""
					},
				)
			}
		})
	})

	if st.NeedsAdaptationCount > 0 || st.UpgradedFromSlot != "" {
		msg := tx.CreationUpgradeBannerClean()
		if st.NeedsAdaptationCount > 0 {
			msg = tx.CreationUpgradeBannerTitle(st.NeedsAdaptationCount)
		}
		settingsCardGap(c)
		a.renderAgentNoticeBanner(c, p, "warning", msg)
	}
	if a.creation.applyErr != "" {
		settingsCardGap(c)
		a.renderAgentNoticeBanner(c, p, "error", a.creation.applyErr)
	} else if a.creation.lastErr != "" {
		settingsCardGap(c)
		a.renderAgentNoticeBanner(c, p, "error", a.creation.lastErr)
	}

	// 2. Workshop Items section.
	settingsHeading(c, p, tx.CreationItemsSectionTitle())
	if len(st.Features) == 0 {
		settingsCard(c, card, func() {
			ui.Column(c.Key("timeline-items-empty")).FillWidth().Padding(18, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.CreationEmptyFeaturesTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.CreationEmptyFeaturesDesc()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
			})
		})
	} else {
		for i, fp := range st.Features {
			if i > 0 {
				settingsCardGap(c)
			}
			fp := fp
			isCopied := se.copiedExportID == fp.ID && now.Before(se.copiedExportUntil)
			if isCopied {
				c.After(se.copiedExportUntil.Sub(now))
			}
			expanded := se.expandedDiffs[fp.ID]

			settingsCard(c, card, func() {
				ui.Column(c.Key("creation-fp-"+fp.ID)).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
					ui.Row(c).FillWidth().Gap(10).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Column(c).Gap(3).Grow(1).MinWidth(0).Children(func() {
							ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, fp.Title).FontSize(13).FontWeight(600).TextColor(p.Text)
								creationFeatureBadge(c, p, tx, fp)
							})
							metaText := fmt.Sprintf("v%s · %d file(s)", fp.BaseVersion, len(fp.Files))
							if fp.PromptSummary != "" {
								metaText = metaText + " · " + fp.PromptSummary
							}
							ui.Text(c, metaText).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
						})

						ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							if fp.Status == creation.FeatureStatusNeedsAdaptation {
								settingsPrimaryButton(c, "creation-adapt-"+fp.ID, p, tx.CreationAdaptWithAI()).
									OnClick(func() {
										a.adaptCreationMigration(fp.ID, false)
									})
							}
							diffLabel := tx.CreationInspectDiff(len(fp.Files))
							if expanded {
								diffLabel = tx.CreationHideDiff()
							}
							settingsButton(c, "creation-diff-btn-"+fp.ID, p, diffLabel).
								OnClick(func() {
									se.expandedDiffs[fp.ID] = !expanded
								})

							exportLabel := tx.CreationContributePatch()
							if isCopied {
								exportLabel = tx.CreationPatchCopied()
							}
							services := c.Services()
							settingsButton(c, "creation-export-"+fp.ID, p, exportLabel).
								OnClick(func() {
									a.exportCreationPatch(fp.ID, now, services.WriteClipboard)
								})

							enabledVal := fp.Enabled
							settingsSwitchKeyed(c.Key("creation-toggle-"+fp.ID), &enabledVal).Label(fp.Title).
								Disabled(fp.Status == creation.FeatureStatusUpstreamed).
								OnChange(func() {
									a.toggleCreationFeature(fp.ID, enabledVal)
								})
						})
					})

					if expanded && len(fp.Files) > 0 {
						renderCreationDiffViewer(c, a, p, "creation-diff-view-"+fp.ID, fp.Files)
					}
				})
			})
		}
	}

	// 3. Collections section (always starting with pinned Vanilla card).
	settingsHeading(c, p, tx.CreationSavedVersionsTitle())
	vanillaActive := st.ActiveSlot == "" || st.ActiveSlot == creation.SlotFactory
	settingsCard(c, card, func() {
		ui.Column(c.Key("creation-ver-vanilla")).FillWidth().Padding(10, 0).Gap(6).MinWidth(0).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Column(c).Gap(3).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.CreationVanillaCardTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
						if vanillaActive {
							creationBadge(c, p, "done", tx.CreationVersionRunningBadge())
						}
					})
					desc := tx.CreationVanillaCardDesc()
					if st.BundleVersion != "" {
						desc = "v" + st.BundleVersion + " · " + desc
					}
					ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
				ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if !vanillaActive {
						settingsPrimaryButton(c, "timeline-vanilla-load", p, tx.CreationSwitchToVersion()).
							Disabled(busy).
							OnClick(func() { a.revertToFactoryBuild() })
					}
					if st.RepoReady && (st.WorkingVersionID != "" || st.WorktreeDirty) {
						settingsButton(c, "timeline-vanilla-dev", p, tx.CreationDevelopFromFactory()).
							Disabled(busy).
							OnClick(func() { a.developFromCreationVersion(creation.SlotFactory) })
					}
				})
			})
		})
	})

	settingsCardGap(c)
	if len(st.Versions) == 0 {
		settingsCard(c, card, func() {
			ui.Column(c.Key("timeline-versions-empty")).FillWidth().Padding(18, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.CreationEmptyVersionsTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.CreationEmptyVersionsDesc()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
			})
		})
		return
	}

	for i, v := range st.Versions {
		if i > 0 {
			settingsCardGap(c)
		}
		v := v
		isActive := st.ActiveSlot != "" && st.ActiveSlot != creation.SlotFactory && v.ID == st.ActiveVersionID
		isWorking := v.ID == st.WorkingVersionID
		canDevelop := !isWorking || st.WorktreeDirty
		expanded := se.expandedVersionIDs[v.ID]
		itemsExpanded := se.expandedCollectionItems[v.ID]
		deleting := se.confirmDeleteVersionID == v.ID

		settingsCard(c, card, func() {
			ui.Column(c.Key("creation-ver-"+v.ID)).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
				if se.renamingVersionID == v.ID {
					renderCreationVersionNameInputRow(
						c, t, p, tones, surf,
						"timeline-ver-ren-"+v.ID,
						&se.renamingDraft,
						&se.renameHandle,
						&se.renamingFocus,
						tx.CreationVersionNamePlaceholder(),
						tx.CreationSaveConfirm(),
						tx.CreationCancel(),
						disableMotion,
						func() { a.renameCreationVersion(v.ID, se.renamingDraft) },
						func() {
							se.renamingVersionID = ""
							se.renamingDraft = ""
						},
					)
					return
				}

				ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, v.Name).FontSize(13).FontWeight(600).TextColor(p.Text)
						if isActive {
							creationBadge(c, p, "done", tx.CreationVersionRunningBadge())
						}
						if isWorking {
							creationBadge(c, p, "info", tx.CreationVersionBaseBadge())
						}
						if v.NeedsRebuild {
							creationBadge(c, p, "warning", tx.CreationVersionNeedsRebuildBadge())
						} else if !isActive {
							creationBadge(c, p, "done", tx.CreationVersionReadyBadge())
						}
					})
					verTag := shortCreationBuildID(v.BuildID)
					if verTag == "" {
						verTag = v.BaseVersion
					}
					metaParts := []string{tx.CreationCollectionMetaSummary(verTag, len(v.Items), len(v.Files))}
					if v.BaseVersion != "" {
						metaParts = append(metaParts, "v"+v.BaseVersion)
					}
					ui.Text(c, strings.Join(metaParts, " · ")).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})

				ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					if !isActive {
						actLabel := tx.CreationSwitchToVersion()
						if v.NeedsRebuild {
							actLabel = tx.CreationRebuildVersion()
						}
						settingsPrimaryButton(c, "timeline-ver-apply-"+v.ID, p, actLabel).
							Disabled(busy).
							OnClick(func() { a.switchToSavedCreationVersion(v) })
					}
					if canDevelop {
						settingsButton(c, "timeline-ver-dev-"+v.ID, p, tx.CreationDevelopFromVersionLong()).
							Disabled(busy).
							OnClick(func() { a.developFromCreationVersion(v.ID) })
					}
					settingsButton(c, "timeline-ver-rename-"+v.ID, p, tx.CreationRenameVersion()).
						OnClick(func() {
							se.savingCurrentOpen = false
							se.confirmDeleteVersionID = ""
							se.renamingVersionID = v.ID
							se.renamingDraft = v.Name
							se.renamingFocus = true
						})
					if len(v.Items) > 0 {
						itemsLabel := tx.CreationCollectionItemsBtn(len(v.Items))
						if itemsExpanded {
							itemsLabel = tx.CreationHideItems()
						}
						settingsButton(c, "timeline-ver-items-"+v.ID, p, itemsLabel).
							OnClick(func() {
								se.expandedCollectionItems[v.ID] = !itemsExpanded
							})
					}
					if len(v.Files) > 0 {
						diffLabel := tx.CreationInspectDiff(len(v.Files))
						if expanded {
							diffLabel = tx.CreationHideDiff()
						}
						settingsButton(c, "timeline-ver-diff-"+v.ID, p, diffLabel).
							OnClick(func() {
								se.expandedVersionIDs[v.ID] = !expanded
							})
					}
					if deleting {
						settingsDangerButton(c, "timeline-ver-del-ok-"+v.ID, p, tx.CreationConfirmDeleteVersion()).
							OnClick(func() { a.deleteCreationVersion(v.ID) })
						settingsButton(c, "timeline-ver-del-no-"+v.ID, p, tx.CreationCancel()).
							OnClick(func() { se.confirmDeleteVersionID = "" })
					} else {
						settingsButton(c, "timeline-ver-del-"+v.ID, p, tx.CreationDeleteVersion()).
							OnClick(func() { se.confirmDeleteVersionID = v.ID })
					}
				})

				if itemsExpanded && len(v.Items) > 0 {
					ui.Column(c.Key("timeline-ver-items-list-"+v.ID)).FillWidth().Gap(4).Padding(6, 8).Radius(7).
						Background(t.Text.Alpha(0.035)).Border(0.5, p.Border.Alpha(0.5)).MinWidth(0).Children(func() {
						for _, item := range v.Items {
							ui.Row(c.Key("timeline-ver-item-" + v.ID + "-" + item.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "• "+item.Title).FontSize(11.5).TextColor(p.Text).SingleLine().Ellipsis("…")
							})
						}
					})
				}

				if expanded && len(v.Files) > 0 {
					renderCreationDiffViewer(c, a, p, "timeline-ver-diff-view-"+v.ID, v.Files)
				}
			})
		})
	}
}

func renderCreationDiffViewer(c *ui.Context, a *app, p uiPalette, key string, files []creation.FileDelta) {
	monoFont := a.monoFontFamily()
	pathFont := a.scaledCardMonoFont(11)
	diffFont := a.scaledCardMonoFont(10.5)
	ui.Column(c.Key(key)).FillWidth().Padding(8, 10).Gap(6).Radius(8).
		Background(p.Canvas).Border(1, p.Border).Selectable().MinWidth(0).Children(func() {
		for _, fd := range files {
			ui.Text(c, displayHomePath(fd.Path)).Font(monoFont).FontSize(pathFont).FontWeight(600).TextColor(p.Text)
			if fd.Diff != "" {
				for _, line := range splitDiffPreviewLines(fd.Diff, 60) {
					col := p.Muted
					if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
						col = p.Success
					} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
						col = p.Danger
					}
					ui.Text(c, line).Font(monoFont).FontSize(diffFont).TextColor(col)
				}
			}
		}
	})
}

func creationFeatureBadge(c *ui.Context, p uiPalette, tx locales.Messages, fp creation.FeaturePatch) {
	switch fp.Status {
	case creation.FeatureStatusUpstreamed:
		ver := fp.UpstreamedInVersion
		if ver == "" {
			ver = fp.BaseVersion
		}
		creationBadge(c, p, "info", tx.CreationStatusUpstreamed(ver))
	case creation.FeatureStatusNeedsAdaptation:
		creationBadge(c, p, "warning", tx.CreationStatusNeedsAdapt())
	case creation.FeatureStatusDisabled:
		creationBadge(c, p, "idle", tx.CreationStatusDisabled())
	default:
		if !fp.Enabled {
			creationBadge(c, p, "idle", tx.CreationStatusDisabled())
		} else {
			creationBadge(c, p, "done", tx.CreationStatusActive())
		}
	}
}

func creationBadge(c *ui.Context, p uiPalette, status, text string) {
	bg, fg := p.Hover, p.Muted
	switch status {
	case "info":
		bg, fg = p.InfoContainer, p.InfoOnContainer
	case "done":
		bg, fg = p.SuccessContainer, p.SuccessOnContainer
	case "warning":
		bg, fg = p.WarningContainer, p.WarningOnContainer
	case "error":
		bg, fg = p.DangerContainer, p.DangerOnContainer
	}
	ui.Row(c).Height(20).Padding(0, 7).Radius(999).AlignItems(ui.Center).
		Background(bg).Children(func() {
		ui.Text(c, text).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func creationProgressBar(c *ui.Context, p uiPalette, progress float64, disableMotion bool) {
	renderHD2DDitherProgressBar(c, "creation-progress-bar", 7, clamp01(float32(progress)), c.Theme().Dark, p, ui.Color{}, disableMotion)
}

func firstNeedsAdaptFeatureID(features []creation.FeaturePatch) string {
	for _, fp := range features {
		if fp.Status == creation.FeatureStatusNeedsAdaptation {
			return fp.ID
		}
	}
	return ""
}

func splitDiffPreviewLines(diff string, maxLines int) []string {
	raw := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	if maxLines > 0 && len(raw) > maxLines {
		out := append([]string(nil), raw[:maxLines]...)
		out = append(out, "… ("+strconv.Itoa(len(raw)-maxLines)+" more lines)")
		return out
	}
	return raw
}
