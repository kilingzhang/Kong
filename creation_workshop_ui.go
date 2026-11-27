package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/creation"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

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
				pv.reqDeck.creationPopoverOpen = false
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
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-apply-"+v.ID, actLabel, true, busy, disableMotion, func() {
										a.switchToSavedCreationVersion(v)
									})
								}
								if canDevelop {
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-dev-"+v.ID, tx.CreationDevelopFromVersion(), false, busy, disableMotion, func() {
										pv.reqDeck.creationPopoverOpen = false
										a.developFromCreationVersion(v.ID)
									})
								}
								creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-ren-"+v.ID, tx.CreationRenameVersion(), false, false, disableMotion, func() {
									se.modals.savingCurrentOpen = false
									se.modals.confirmDeleteVersionID = ""
									se.modals.renamingVersionID = v.ID
									se.modals.renamingDraft = v.Name
									se.modals.renamingFocus = true
								})
								if deleting {
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-del-ok-"+v.ID, tx.CreationConfirmDeleteVersion(), false, false, disableMotion, func() {
										a.deleteCreationVersion(v.ID)
									})
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-del-no-"+v.ID, tx.CreationCancel(), false, false, disableMotion, func() {
										se.modals.confirmDeleteVersionID = ""
									})
								} else {
									creationHeaderActionButton(c, t, p, surf, "creation-pop-ver-del-"+v.ID, tx.CreationDeleteVersion(), false, false, disableMotion, func() {
										se.modals.confirmDeleteVersionID = v.ID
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
		setupPrompt, setupBtn, sourceOnly := creationSetupPromptAndAction(tx, st)
		if setupPrompt != "" || st.SourceInstalling || st.ToolchainInstalling {
			settingsRule(c, p)
			tcDetail := setupPrompt
			switch {
			case st.SourceInstalling:
				tcDetail = tx.CreationDownloadingSource(st.SourceStage, int(math.Round(float64(clamp01(float32(st.SourceProgress))*100))))
			case st.ToolchainInstalling:
				tcDetail = tx.CreationToolchainInstalling(st.ToolchainStage, int(math.Round(float64(clamp01(float32(st.ToolchainProgress))*100))))
			}
			settingsRow(c, p, tx.CreationEnvRow(), tcDetail, func() {
				if st.SourceInstalling || st.ToolchainInstalling {
					btnText := setupBtn
					if btnText == "" {
						btnText = tx.CreationToolchainSetupAction()
					}
					settingsButton(c, "dev-setup-tc", p, btnText).Disabled(true)
				} else {
					settingsButton(c, "dev-setup-tc", p, setupBtn).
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
		settingsRule(c, p)
		timelineSummary := tx.CreationFeatureCountSummary(activeCount, len(st.Features))
		if len(st.Versions) > 0 {
			timelineSummary = tx.CreationWorkshopSettingsSummary(activeCount, len(st.Features), len(st.Versions))
		}
		timelineSummary = strings.TrimPrefix(timelineSummary, tx.CreationSubpageWorkshop()+"：")
		timelineSummary = strings.TrimPrefix(timelineSummary, tx.CreationSubpageWorkshop()+": ")
		settingsDrillRow(c, "dev-open-workshop", p, tx.CreationSubpageWorkshop(), "", timelineSummary, func() {
			a.settings.navigateSubpage("creative_workshop")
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
func (a *app) logsSummaryRows(c *ui.Context, p uiPalette) {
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
	settingsRow(c, p, tx.LogsStorageTitle(), tx.LogsUsageFmt(formatDiagnosticSize(usageBytes), usageFiles), func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			settingsButton(c, "logs-reveal-folder", p, tx.LogsRevealAction()).
				OnClick(func() { a.revealDiagnosticsFolder() })
			settingsButton(c, "logs-clear", p, clearLabel).
				OnClick(func() { a.clearDiagnosticLogs() })
		})
	})
	if a.subsystems.feedback.capture.pendingCrash != nil {
		settingsRule(c, p)
		settingsRow(c, p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsCrashReadyDesc(), func() {
			settingsPrimaryButton(c, "logs-report-crash", p, tx.FeedbackSettingsReportCrashAction()).
				OnClick(func() {
					a.openFeedbackDialog(true, true)
				})
		})
	}
}

// systemDebugAdvancedSection renders low-frequency diagnostics & developer
// inspection tools inside System & Creation -> Advanced.
func (a *app) systemDebugAdvancedSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	isLocal := target == localServerID
	hudLayoutSeg := &a.metalPerf.metalHUDLayoutSeg
	onChange := a.preferencesChanged

	settingsHeading(c, p, tx.SystemDebugAdvancedHeading(), true)
	settingsCard(c, card, func() {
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
		if isLocal {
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
			settingsRow(c, p, tx.DeveloperDebugSummaryTitle(), tx.DeveloperDebugSummaryDesc(), func() {
				settingsButton(c, "logs-copy-debug", p, copyLabel).
					OnClick(func() {
						services.WriteClipboard(a.debugSummaryClipboardText())
						a.diag.debugCopiedUntil = now.Add(1400 * time.Millisecond)
					})
			})
		}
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
						a.metalHUDSettingChanged()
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
				if saveSlot != "" && !se.modals.savingCurrentOpen {
					settingsButton(c, "timeline-save-version-btn", p, tx.CreationSaveVersionBtn()).
						Disabled(busy).
						OnClick(func() {
							se.modals.renamingVersionID = ""
							se.modals.savingCurrentOpen = true
							se.modals.savingCurrentSlot = saveSlot
							se.modals.savingCurrentDraft = ""
							se.modals.savingCurrentFocus = true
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
			if se.modals.savingCurrentOpen {
				renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
					t: t, p: p, tones: tones, surf: surf,
					key:           "timeline-save-cur-row",
					draft:         &se.modals.savingCurrentDraft,
					handle:        &se.modals.savingNameHandle,
					focusPending:  &se.modals.savingCurrentFocus,
					placeholder:   tx.CreationVersionNamePlaceholder(),
					saveLabel:     tx.CreationSaveConfirm(),
					cancelLabel:   tx.CreationCancel(),
					disableMotion: disableMotion,
					onSave:        func() { a.saveCreationVersion(se.modals.savingCurrentSlot, se.modals.savingCurrentDraft, false) },
					onCancel: func() {
						se.modals.savingCurrentOpen = false
						se.modals.savingCurrentDraft = ""
						se.modals.savingCurrentSlot = ""
					},
				})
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
							metaText := tx.CreationVersionFilesCount(fp.BaseVersion, len(fp.Files))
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
		deleting := se.modals.confirmDeleteVersionID == v.ID

		settingsCard(c, card, func() {
			ui.Column(c.Key("creation-ver-"+v.ID)).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
				if se.modals.renamingVersionID == v.ID {
					renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
						t: t, p: p, tones: tones, surf: surf,
						key:           "timeline-ver-ren-" + v.ID,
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
							se.modals.savingCurrentOpen = false
							se.modals.confirmDeleteVersionID = ""
							se.modals.renamingVersionID = v.ID
							se.modals.renamingDraft = v.Name
							se.modals.renamingFocus = true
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
							OnClick(func() { se.modals.confirmDeleteVersionID = "" })
					} else {
						settingsButton(c, "timeline-ver-del-"+v.ID, p, tx.CreationDeleteVersion()).
							OnClick(func() { se.modals.confirmDeleteVersionID = v.ID })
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
