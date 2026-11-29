package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

type creationWorkshopViewCtx struct {
	t                *ui.Theme
	p                kit.Palette
	card             ui.Color
	tx               locales.Messages
	surf             kit.AgentSurfaceSpec
	tones            agentTones
	st               kongproto.StatusSnapshot
	se               *creationFrontendState
	now              time.Time
	activeItemsCount int
	disableMotion    bool
	busy             bool
}

func (a *app) renderCreationOverviewCard(c *ui.Context, vc creationWorkshopViewCtx) {
	t, p, card, tx, st, se := vc.t, vc.p, vc.card, vc.tx, vc.st, vc.se
	kit.SettingsHeading(c, p, tx.CreationOverviewSectionTitle(), true)
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("timeline-summary-col")).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
			ui.Column(c.Key("timeline-summary-row")).FillWidth().Gap(3).MinWidth(0).Children(func() {
				curCollLabel := tx.CreationOverviewCurrentCollection(vc.activeItemsCount)
				if st.WorktreeDirty {
					curCollLabel = tx.CreationOverviewCurrentCollectionDirty(vc.activeItemsCount)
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
				kit.SettingsButton(c, "timeline-open-chat", p, tx.CreationSidebarAction()).
					OnClick(func() { a.openCreationSession(false) })
				if st.ToolchainReady && st.RepoReady {
					buildLabel := tx.CreationBuildAction()
					if len(st.Features) > 0 {
						buildLabel = tx.CreationRebuildStack()
					}
					kit.SettingsButton(c, "timeline-rebuild-btn", p, buildLabel).
						Disabled(vc.busy).
						OnClick(func() { a.triggerCreationBuild("", "") })
				}
				saveSlot := ""
				switch {
				case st.PendingReady:
					saveSlot = kongproto.SlotPending
				case st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory && st.ActiveVersionID == "":
					saveSlot = st.ActiveSlot
				}
				if saveSlot != "" && !se.modals.savingCurrentOpen {
					kit.SettingsButton(c, "timeline-save-version-btn", p, tx.CreationSaveVersionBtn()).
						Disabled(vc.busy).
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
					kit.SettingsPrimaryButton(c, "timeline-apply-btn", p, applyLabel).
						Disabled(vc.busy).
						OnClick(func() { a.applyPendingCreationBuild() })
				}
				if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
					kit.SettingsButton(c, "timeline-revert-btn", p, tx.CreationRevertFactory()).
						Disabled(a.creation.applying).
						OnClick(func() { a.revertToFactoryBuild() })
				}
				if st.RepoReady && (st.WorkingVersionID != "" || st.WorktreeDirty) {
					kit.SettingsButton(c, "timeline-dev-factory-btn", p, tx.CreationDevelopFromFactory()).
						Disabled(vc.busy).
						OnClick(func() { a.developFromCreationVersion(kongproto.SlotFactory) })
				}
			})
			if se.modals.savingCurrentOpen {
				renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
					t: t, p: p, tones: vc.tones, surf: vc.surf,
					key:           "timeline-save-cur-row",
					draft:         &se.modals.savingCurrentDraft,
					handle:        &se.modals.savingNameHandle,
					focusPending:  &se.modals.savingCurrentFocus,
					placeholder:   tx.CreationVersionNamePlaceholder(),
					saveLabel:     tx.CreationSaveConfirm(),
					cancelLabel:   tx.CreationCancel(),
					disableMotion: vc.disableMotion,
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
		kit.SettingsCardGap(c)
		a.renderAgentNoticeBanner(c, p, "warning", msg)
	}
	if a.creation.applyErr != "" {
		kit.SettingsCardGap(c)
		a.renderAgentNoticeBanner(c, p, "error", a.creation.applyErr)
	} else if a.creation.lastErr != "" {
		kit.SettingsCardGap(c)
		a.renderAgentNoticeBanner(c, p, "error", a.creation.lastErr)
	}
}

func (a *app) renderCreationFeaturesSection(c *ui.Context, vc creationWorkshopViewCtx) {
	p, card, tx, st, se := vc.p, vc.card, vc.tx, vc.st, vc.se
	kit.SettingsHeading(c, p, tx.CreationItemsSectionTitle())
	if len(st.Features) == 0 {
		kit.SettingsCard(c, card, func() {
			ui.Column(c.Key("timeline-items-empty")).FillWidth().Padding(18, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.CreationEmptyFeaturesTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.CreationEmptyFeaturesDesc()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
			})
		})
		return
	}
	for i, fp := range st.Features {
		if i > 0 {
			kit.SettingsCardGap(c)
		}
		fp := fp
		isCopied := se.copiedExportID == fp.ID && vc.now.Before(se.copiedExportUntil)
		if isCopied {
			c.After(se.copiedExportUntil.Sub(vc.now))
		}
		expanded := se.expandedDiffs[fp.ID]

		kit.SettingsCard(c, card, func() {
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
						if fp.Status == kongproto.FeatureStatusNeedsAdaptation {
							kit.SettingsPrimaryButton(c, "creation-adapt-"+fp.ID, p, tx.CreationAdaptWithAI()).
								OnClick(func() {
									a.adaptCreationMigration(fp.ID, false)
								})
						}
						diffLabel := tx.CreationInspectDiff(len(fp.Files))
						if expanded {
							diffLabel = tx.CreationHideDiff()
						}
						kit.SettingsButton(c, "creation-diff-btn-"+fp.ID, p, diffLabel).
							OnClick(func() {
								se.expandedDiffs[fp.ID] = !expanded
							})

						exportLabel := tx.CreationContributePatch()
						if isCopied {
							exportLabel = tx.CreationPatchCopied()
						}
						services := c.Services()
						kit.SettingsButton(c, "creation-export-"+fp.ID, p, exportLabel).
							OnClick(func() {
								a.exportCreationPatch(fp.ID, vc.now, services.WriteClipboard)
							})

						enabledVal := fp.Enabled
						kit.SettingsSwitchKeyed(c.Key("creation-toggle-"+fp.ID), &enabledVal).Label(fp.Title).
							Disabled(fp.Status == kongproto.FeatureStatusUpstreamed).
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

func (a *app) renderCreationSavedVersionCard(c *ui.Context, vc creationWorkshopViewCtx, v kongproto.SavedVersion) {
	t, p, card, tx, st, se := vc.t, vc.p, vc.card, vc.tx, vc.st, vc.se
	isActive := st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory && v.ID == st.ActiveVersionID
	isWorking := v.ID == st.WorkingVersionID
	canDevelop := !isWorking || st.WorktreeDirty
	expanded := se.expandedVersionIDs[v.ID]
	itemsExpanded := se.expandedCollectionItems[v.ID]
	deleting := se.modals.confirmDeleteVersionID == v.ID

	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("creation-ver-"+v.ID)).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
			if se.modals.renamingVersionID == v.ID {
				renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
					t: t, p: p, tones: vc.tones, surf: vc.surf,
					key:           "timeline-ver-ren-" + v.ID,
					draft:         &se.modals.renamingDraft,
					handle:        &se.modals.renameHandle,
					focusPending:  &se.modals.renamingFocus,
					placeholder:   tx.CreationVersionNamePlaceholder(),
					saveLabel:     tx.CreationSaveConfirm(),
					cancelLabel:   tx.CreationCancel(),
					disableMotion: vc.disableMotion,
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
					kit.SettingsPrimaryButton(c, "timeline-ver-apply-"+v.ID, p, actLabel).
						Disabled(vc.busy).
						OnClick(func() { a.switchToSavedCreationVersion(v) })
				}
				if canDevelop {
					kit.SettingsButton(c, "timeline-ver-dev-"+v.ID, p, tx.CreationDevelopFromVersionLong()).
						Disabled(vc.busy).
						OnClick(func() { a.developFromCreationVersion(v.ID) })
				}
				kit.SettingsButton(c, "timeline-ver-rename-"+v.ID, p, tx.CreationRenameVersion()).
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
					kit.SettingsButton(c, "timeline-ver-items-"+v.ID, p, itemsLabel).
						OnClick(func() {
							se.expandedCollectionItems[v.ID] = !itemsExpanded
						})
				}
				if len(v.Files) > 0 {
					diffLabel := tx.CreationInspectDiff(len(v.Files))
					if expanded {
						diffLabel = tx.CreationHideDiff()
					}
					kit.SettingsButton(c, "timeline-ver-diff-"+v.ID, p, diffLabel).
						OnClick(func() {
							se.expandedVersionIDs[v.ID] = !expanded
						})
				}
				if deleting {
					kit.SettingsDangerButton(c, "timeline-ver-del-ok-"+v.ID, p, tx.CreationConfirmDeleteVersion()).
						OnClick(func() { a.deleteCreationVersion(v.ID) })
					kit.SettingsButton(c, "timeline-ver-del-no-"+v.ID, p, tx.CreationCancel()).
						OnClick(func() { se.modals.confirmDeleteVersionID = "" })
				} else {
					kit.SettingsButton(c, "timeline-ver-del-"+v.ID, p, tx.CreationDeleteVersion()).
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

func (a *app) renderCreationCollectionsSection(c *ui.Context, vc creationWorkshopViewCtx) {
	p, card, tx, st := vc.p, vc.card, vc.tx, vc.st
	kit.SettingsHeading(c, p, tx.CreationSavedVersionsTitle())
	vanillaActive := st.ActiveSlot == "" || st.ActiveSlot == kongproto.SlotFactory
	kit.SettingsCard(c, card, func() {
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
						kit.SettingsPrimaryButton(c, "timeline-vanilla-load", p, tx.CreationSwitchToVersion()).
							Disabled(vc.busy).
							OnClick(func() { a.revertToFactoryBuild() })
					}
					if st.RepoReady && (st.WorkingVersionID != "" || st.WorktreeDirty) {
						kit.SettingsButton(c, "timeline-vanilla-dev", p, tx.CreationDevelopFromFactory()).
							Disabled(vc.busy).
							OnClick(func() { a.developFromCreationVersion(kongproto.SlotFactory) })
					}
				})
			})
		})
	})

	kit.SettingsCardGap(c)
	if len(st.Versions) == 0 {
		kit.SettingsCard(c, card, func() {
			ui.Column(c.Key("timeline-versions-empty")).FillWidth().Padding(18, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.CreationEmptyVersionsTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.CreationEmptyVersionsDesc()).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
			})
		})
		return
	}

	for i, v := range st.Versions {
		if i > 0 {
			kit.SettingsCardGap(c)
		}
		a.renderCreationSavedVersionCard(c, vc, v)
	}
}
