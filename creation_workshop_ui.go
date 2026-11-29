package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/pixelart"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) renderCreationPopoverCollectionsSection(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, tones, surf, tx, st, se, pv, disableMotion :=
		pc.t, pc.p, pc.tones, pc.surf, pc.tx, pc.st, pc.se, pc.pv, pc.disableMotion
	ui.Column(c.Key("creation-pop-versions")).FillWidth().Gap(6).MinWidth(0).Children(func() {
		ui.Row(c.Key("creation-pop-versions-hdr")).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.CreationSavedVersionsTitle()).FontSize(11.5).FontWeight(600).TextColor(tones.Secondary)
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-pop-all-versions",
				label: tx.CreationManageVersionsBtn(len(st.Versions)), disableMotion: disableMotion,
				onClick: func() {
					pv.reqDeck.creationPopoverOpen = false
					a.openCreativeWorkshop()
				},
			})
		})
		ui.Box(c.Key("creation-pop-versions-box")).FillWidth().Radius(8).
			Background(p.Canvas.Alpha(0.7)).Border(1, p.Border.Alpha(0.7)).Clip().Children(func() {
			ui.Scroll(c.Key("creation-pop-versions-scroll")).FillWidth().MaxHeight(168).Padding(6).Children(func() {
				ui.Column(c.Key("creation-pop-versions-list")).FillWidth().Gap(6).MinWidth(0).Children(func() {
					busy := st.BuildRunning || a.creation.applying
					for _, v := range st.Versions {
						v := v
						isActive := st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory && v.ID == st.ActiveVersionID
						isWorking := v.ID == st.WorkingVersionID
						canDevelop := !isWorking || st.WorktreeDirty
						deleting := se.modals.confirmDeleteVersionID == v.ID

						ui.Column(c.Key("creation-pop-ver-"+v.ID)).FillWidth().Padding(6, 8).Gap(5).Radius(7).
							Background(t.Text.Alpha(0.035)).Border(0.5, p.Border.Alpha(0.55)).MinWidth(0).Children(func() {
							if se.modals.renamingVersionID == v.ID {
								renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
									t: t, p: p, tones: tones, surf: surf,
									key:           "creation-pop-ren-" + v.ID,
									draft:         &se.modals.renamingDraft,
									handle:        &se.modals.renameHandle,
									focusPending:  &se.modals.renamingFocus,
									placeholder:   tx.CreationVersionNamePlaceholder(),
									saveLabel:     tx.CreationSaveConfirm(),
									cancelLabel:   tx.CreationCancel(),
									disableMotion: disableMotion,
									onSave:        func() { a.renameCreationVersion(v.ID, se.modals.renamingDraft) },
									onCancel: func() {
										se.modals.renamingVersionID = ""
										se.modals.renamingDraft = ""
									},
								})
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
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-apply-" + v.ID,
										label: actLabel, accentTint: true, disabled: busy, disableMotion: disableMotion,
										onClick: func() { a.switchToSavedCreationVersion(v) },
									})
								}
								if canDevelop {
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-dev-" + v.ID,
										label: tx.CreationDevelopFromVersion(), disabled: busy, disableMotion: disableMotion,
										onClick: func() {
											pv.reqDeck.creationPopoverOpen = false
											a.developFromCreationVersion(v.ID)
										},
									})
								}
								creationHeaderActionButton(c, creationHeaderBtnOpts{
									t: t, p: p, surf: surf, key: "creation-pop-ver-ren-" + v.ID,
									label: tx.CreationRenameVersion(), disableMotion: disableMotion,
									onClick: func() {
										se.modals.savingCurrentOpen = false
										se.modals.confirmDeleteVersionID = ""
										se.modals.renamingVersionID = v.ID
										se.modals.renamingDraft = v.Name
										se.modals.renamingFocus = true
									},
								})
								if deleting {
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-del-ok-" + v.ID,
										label: tx.CreationConfirmDeleteVersion(), disableMotion: disableMotion,
										onClick: func() { a.deleteCreationVersion(v.ID) },
									})
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-del-no-" + v.ID,
										label: tx.CreationCancel(), disableMotion: disableMotion,
										onClick: func() { se.modals.confirmDeleteVersionID = "" },
									})
								} else {
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-del-" + v.ID,
										label: tx.CreationDeleteVersion(), disableMotion: disableMotion,
										onClick: func() { se.modals.confirmDeleteVersionID = v.ID },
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

func (a *app) creationSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	if a.settings.Nav.Subpage == "creative_workshop" {
		a.creationWorkshopSubpage(c, p, card)
		return
	}
	st := a.effectiveCreationStatus()
	activeCount := 0
	for _, fp := range st.Features {
		if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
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
	kit.SettingsHeading(c, p, tx.CreationDevCardTitle(), true)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.CreationActiveRuntimeRow(), creationSlotLabel(tx, st), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
					kit.SettingsButton(c, "dev-revert-factory", p, tx.CreationRevertFactory()).
						Disabled(a.creation.applying).
						OnClick(func() {
							a.revertToFactoryBuild()
						})
				}
				kit.SettingsPrimaryButton(c, "dev-open-creation", p, tx.CreationSidebarAction()).
					Disabled(a.creation.opening).
					OnClick(func() {
						a.openCreationSession(false)
					})
			})
		})
		setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)
		if setupPrompt != "" || st.SourceInstalling || st.ToolchainInstalling {
			kit.SettingsRule(c, p)
			tcDetail := setupPrompt
			switch {
			case st.SourceInstalling:
				tcDetail = tx.CreationDownloadingSource(st.SourceStage, int(math.Round(float64(clamp01(float32(st.SourceProgress))*100))))
			case st.ToolchainInstalling:
				tcDetail = tx.CreationToolchainInstalling(st.ToolchainStage, int(math.Round(float64(clamp01(float32(st.ToolchainProgress))*100))))
			}
			kit.SettingsRow(c, p, tx.CreationEnvRow(), tcDetail, func() {
				if st.SourceInstalling || st.ToolchainInstalling {
					btnText := setupBtn
					if btnText == "" {
						btnText = tx.CreationToolchainSetupAction()
					}
					kit.SettingsButton(c, "dev-setup-tc", p, btnText).Disabled(true)
				} else {
					kit.SettingsButton(c, "dev-setup-tc", p, setupBtn).
						OnClick(func() {
							if sourceOnly {
								a.setupCreationSource()
							} else {
								a.setupCreationToolchain()
							}
						})
				}
			})
		}
		kit.SettingsRule(c, p)
		timelineSummary := tx.CreationFeatureCountSummary(activeCount, len(st.Features))
		if len(st.Versions) > 0 {
			timelineSummary = tx.CreationWorkshopSettingsSummary(activeCount, len(st.Features), len(st.Versions))
		}
		timelineSummary = strings.TrimPrefix(timelineSummary, tx.CreationSubpageWorkshop()+"：")
		timelineSummary = strings.TrimPrefix(timelineSummary, tx.CreationSubpageWorkshop()+": ")
		kit.SettingsDrillRow(c, "dev-open-workshop", p, tx.CreationSubpageWorkshop(), "", timelineSummary, func() {
			a.settings.NavigateSubpage("creative_workshop")
			if a.server.connected {
				a.refreshCreationStatus()
			}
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

// logsSummaryRows renders compact local logs and pending crash rows inside
// the System & Creation main Logs & System card.
func (a *app) logsSummaryRows(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	now := c.Now()
	usageBytes, usageFiles := diagnosticsUsage(a.diagnosticsStateDir())
	logsCleared := !a.diag.logsClearedUntil.IsZero() && now.Before(a.diag.logsClearedUntil)
	if logsCleared {
		c.After(a.diag.logsClearedUntil.Sub(now))
	}
	clearLabel := tx.LogsClearAction()
	if logsCleared {
		clearLabel = "✓ " + tx.LogsClearedAction()
	}
	kit.SettingsRow(c, p, tx.LogsStorageTitle(), tx.LogsUsageFmt(formatDiagnosticSize(usageBytes), usageFiles), func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.SettingsButton(c, "logs-reveal-folder", p, tx.LogsRevealAction()).
				OnClick(func() { a.revealDiagnosticsFolder() })
			kit.SettingsButton(c, "logs-clear", p, clearLabel).
				OnClick(func() { a.clearDiagnosticLogs() })
		})
	})
	if a.subsystems.feedback.capture.pendingCrash != nil {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsCrashReadyDesc(), func() {
			kit.SettingsPrimaryButton(c, "logs-report-crash", p, tx.FeedbackSettingsReportCrashAction()).
				OnClick(func() {
					a.openFeedbackDialog(true, true)
				})
		})
	}
}

// systemDebugAdvancedSection renders low-frequency diagnostics & developer
// inspection tools inside System & Creation -> Advanced.
func (a *app) systemDebugAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	isLocal := target == localServerID
	hudLayoutSeg := &a.metalPerf.metalHUDLayoutSeg
	onChange := a.preferencesChanged

	if isLocal {
		a.renderDeveloperSandboxSection(c, p, card)
	}
	kit.SettingsHeading(c, p, tx.SystemDebugAdvancedHeading(), !isLocal)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.DeveloperModeTitle(), tx.DeveloperModeDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("logs-collection-switch"), &prefs.Developer.Enabled).
				Label(tx.DeveloperModeTitle()).
				OnChange(func() {
					onChange()
					if target == localServerID {
						a.syncDiagnosticsCollection()
					}
				})
		})
		if isLocal {
			kit.SettingsRule(c, p)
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
			kit.SettingsRow(c, p, tx.DeveloperBundleTitle(), bundleDesc, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if a.prefs.Developer.Enabled && !a.diag.exporting && a.diag.lastExportPath != "" {
						kit.SettingsButton(c, "logs-reveal-bundle", p, tx.FilePreviewRevealInFinder()).
							OnClick(func() {
								a.revealLastDiagnosticBundle()
							})
					}
					kit.SettingsButton(c, "logs-export-bundle", p, exportLabel).
						Disabled(!a.prefs.Developer.Enabled || a.diag.exporting).
						OnClick(func() {
							a.exportDiagnosticsInteractive()
						})
				})
			})
			kit.SettingsRule(c, p)
			services := c.Services()
			now := c.Now()
			debugCopied := !a.diag.debugCopiedUntil.IsZero() && now.Before(a.diag.debugCopiedUntil)
			if debugCopied {
				c.After(a.diag.debugCopiedUntil.Sub(now))
			}
			copyLabel := tx.ShortcutActionClientDebugCopy()
			if debugCopied {
				copyLabel = "✓ " + tx.ServerCopied()
			}
			kit.SettingsRow(c, p, tx.DeveloperDebugSummaryTitle(), tx.DeveloperDebugSummaryDesc(), func() {
				kit.SettingsButton(c, "logs-copy-debug", p, copyLabel).
					OnClick(func() {
						services.WriteClipboard(a.debugSummaryClipboardText())
						a.diag.debugCopiedUntil = now.Add(1400 * time.Millisecond)
					})
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.LayoutGuidesTitle(), tx.LayoutGuidesDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-layout-guides"), &prefs.Developer.LayoutGuides).
				Label(tx.LayoutGuidesTitle()).
				OnChange(onChange)
		})
		if metalHUDSupported() && kit.PlatformDesktop {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.MetalHudTitle(), tx.MetalHudDesc(), func() {
				kit.SettingsSwitchKeyed(c.Key("labs-metal-hud"), &prefs.Developer.MetalHUD).
					Label(tx.MetalHudTitle()).
					OnChange(func() {
						a.metalHUDSettingChanged()
					})
			})
			if prefs.Developer.MetalHUD {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, tx.MetalHudLayoutTitle(), "", func() {
					*hudLayoutSeg = metalHUDLayoutSegment(prefs.Developer.MetalHUDLayout)
					kit.SettingsSegmented(c, "labs-hud-layout", kit.MotionMode(a.motion), hudLayoutSeg, tx.MetalHudLayoutFPS(), tx.MetalHudLayoutFull()).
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
}

func (a *app) creationWorkshopSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	t := c.Theme()
	tx := a.tx(c)
	st := a.effectiveCreationStatus()
	se := a.ensureCreationState()
	activeItemsCount := 0
	for _, fp := range st.Features {
		if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
			activeItemsCount++
		}
	}
	vc := creationWorkshopViewCtx{
		t: t, p: p, card: card, tx: tx,
		surf: a.agentSurfaces(t, p), tones: a.agentChatTones(t, p),
		st: st, se: se, now: c.Now(), activeItemsCount: activeItemsCount,
		disableMotion: a.pillMotionDisabled(c), busy: st.BuildRunning || a.creation.applying,
	}
	a.renderCreationOverviewCard(c, vc)
	a.renderCreationFeaturesSection(c, vc)
	a.renderCreationCollectionsSection(c, vc)
}

func renderCreationDiffViewer(c *ui.Context, a *app, p kit.Palette, key string, files []kongproto.FileDelta) {
	monoFont := a.monoFontFamily()
	pathFont := a.scaledCardMonoFont(11)
	diffFont := a.scaledCardMonoFont(10.5)
	ui.Column(c.Key(key)).FillWidth().Padding(8, 10).Gap(6).Radius(8).
		Background(p.Canvas).Border(1, p.Border).Selectable().MinWidth(0).Children(func() {
		for _, fd := range files {
			ui.Text(c, pathfmt.ShortenHome(fd.Path)).Font(monoFont).FontSize(pathFont).FontWeight(600).TextColor(p.Text)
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

func creationFeatureBadge(c *ui.Context, p kit.Palette, tx locales.Messages, fp kongproto.FeaturePatch) {
	switch fp.Status {
	case kongproto.FeatureStatusUpstreamed:
		ver := fp.UpstreamedInVersion
		if ver == "" {
			ver = fp.BaseVersion
		}
		creationBadge(c, p, "info", tx.CreationStatusUpstreamed(ver))
	case kongproto.FeatureStatusNeedsAdaptation:
		creationBadge(c, p, "warning", tx.CreationStatusNeedsAdapt())
	case kongproto.FeatureStatusDisabled:
		creationBadge(c, p, "idle", tx.CreationStatusDisabled())
	default:
		if !fp.Enabled {
			creationBadge(c, p, "idle", tx.CreationStatusDisabled())
		} else {
			creationBadge(c, p, "done", tx.CreationStatusActive())
		}
	}
}

func creationBadge(c *ui.Context, p kit.Palette, status, text string) {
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

func creationProgressBar(c *ui.Context, p kit.Palette, progress float64, disableMotion bool) {
	kit.RenderHD2DDitherProgressBar(c, "creation-progress-bar", p, pixelart.DitherProgressBarSpec{Height: 7, Frac: clamp01(float32(progress)), Dark: c.Theme().Dark, DisableMotion: disableMotion})
}

func firstNeedsAdaptFeatureID(features []kongproto.FeaturePatch) string {
	for _, fp := range features {
		if fp.Status == kongproto.FeatureStatusNeedsAdaptation {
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
