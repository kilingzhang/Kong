package creation

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type creationWorkshopViewCtx struct {
	t                *ui.Theme
	p                kit.Palette
	card             ui.Color
	tx               locales.Messages
	surf             kit.AgentSurfaceSpec
	tertiaryTone     ui.Color
	st               kongproto.StatusSnapshot
	now              time.Time
	activeItemsCount int
	disableMotion    bool
	busy             bool
}

func (u *Controller) renderOverviewCard(c *ui.Context, vc creationWorkshopViewCtx) {
	t, p, card, tx, st := vc.t, vc.p, vc.card, vc.tx, vc.st
	kit.SettingsHeading(c, p, tx.CreationOverviewSectionTitle(), true)
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("timeline-summary-col")).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
			ui.Column(c.Key("timeline-summary-row")).FillWidth().Gap(3).MinWidth(0).Children(func() {
				curCollLabel := tx.CreationOverviewCurrentCollection(vc.activeItemsCount)
				if st.WorktreeDirty {
					curCollLabel = tx.CreationOverviewCurrentCollectionDirty(vc.activeItemsCount)
				}
				ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, curCollLabel).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
					ui.Text(c, tx.CreationOverviewActiveBuild(creationSlotLabel(tx, st))).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
					if st.PendingReady && st.LastReceipt != nil {
						creationBadge(c, p, "info", tx.CreationBuildPendingReady(shortCreationBuildID(st.LastReceipt.BuildID)))
					}
				})
				if st.RepoReady {
					ui.Text(c, creationWorkingBaseText(tx, st)).FontSize(kit.FontLabel).TextColor(p.Muted)
				} else {
					ui.Text(c, tx.CreationBannerDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
				}
			})
			ui.Row(c.Key("timeline-summary-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "timeline-open-chat", p, tx.CreationSidebarAction()).
					OnClick(func() { u.OpenSession(false) })
				if st.ToolchainReady && st.RepoReady {
					buildLabel := tx.CreationBuildAction()
					if len(st.Features) > 0 {
						buildLabel = tx.CreationRebuildStack()
					}
					kit.SettingsButton(c, "timeline-rebuild-btn", p, buildLabel).
						Disabled(vc.busy).
						OnClick(func() { u.TriggerBuild("", "") })
				}
				saveSlot := ""
				switch {
				case st.PendingReady:
					saveSlot = kongproto.SlotPending
				case st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory && st.ActiveVersionID == "":
					saveSlot = st.ActiveSlot
				}
				if saveSlot != "" && !u.Modals.SavingCurrentOpen {
					kit.SettingsButton(c, "timeline-save-version-btn", p, tx.CreationSaveVersionBtn()).
						Disabled(vc.busy).
						OnClick(func() {
							u.Modals.RenamingVersionID = ""
							u.Modals.SavingCurrentOpen = true
							u.Modals.SavingCurrentSlot = saveSlot
							u.Modals.SavingCurrentDraft = ""
							u.Modals.SavingCurrentFocus = true
						})
				}
				if st.PendingReady {
					applyLabel := tx.CreationApplyHotSwap()
					if st.PendingServerChanged {
						applyLabel = tx.CreationApplyWithServerRestart()
					}
					kit.SettingsPrimaryButton(c, "timeline-apply-btn", p, applyLabel).
						Disabled(vc.busy).
						OnClick(func() { u.applyPendingBuild() })
				}
				if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
					kit.SettingsButton(c, "timeline-revert-btn", p, tx.CreationRevertFactory()).
						Disabled(u.Applying).
						OnClick(func() { u.RevertToFactory() })
				}
				if st.RepoReady && (st.WorkingVersionID != "" || st.WorktreeDirty) {
					kit.SettingsButton(c, "timeline-dev-factory-btn", p, tx.CreationDevelopFromFactory()).
						Disabled(vc.busy).
						OnClick(func() { u.developFromVersion(kongproto.SlotFactory) })
				}
			})
			if u.Modals.SavingCurrentOpen {
				renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
					t: t, p: p, tertiaryTone: vc.tertiaryTone, surf: vc.surf, host: u.host,
					key:           "timeline-save-cur-row",
					draft:         &u.Modals.SavingCurrentDraft,
					handle:        &u.Modals.SavingNameHandle,
					focusPending:  &u.Modals.SavingCurrentFocus,
					placeholder:   tx.CreationVersionNamePlaceholder(),
					saveLabel:     tx.CreationSaveConfirm(),
					cancelLabel:   tx.CreationCancel(),
					disableMotion: vc.disableMotion,
					onSave:        func() { u.saveVersion(u.Modals.SavingCurrentSlot, u.Modals.SavingCurrentDraft, false) },
					onCancel: func() {
						u.Modals.SavingCurrentOpen = false
						u.Modals.SavingCurrentDraft = ""
						u.Modals.SavingCurrentSlot = ""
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
		u.host.RenderNoticeBanner(c, p, "creation-upgrade-notice", "warning", msg)
	}
	if u.ApplyErr != "" {
		kit.SettingsCardGap(c)
		u.host.RenderNoticeBanner(c, p, "creation-apply-error", "error", u.ApplyErr)
	} else if u.LastErr != "" {
		kit.SettingsCardGap(c)
		u.host.RenderNoticeBanner(c, p, "creation-workshop-error", "error", u.LastErr)
	}
}

func (u *Controller) renderFeaturesSection(c *ui.Context, vc creationWorkshopViewCtx) {
	p, card, tx, st := vc.p, vc.card, vc.tx, vc.st
	kit.SettingsHeading(c, p, tx.CreationItemsSectionTitle())
	if len(st.Features) == 0 {
		kit.SettingsCard(c, card, func() {
			ui.Column(c.Key("timeline-items-empty")).FillWidth().Padding(18, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.RenderEmptyMark(c, p)
				ui.Text(c, tx.CreationEmptyFeaturesTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.CreationEmptyFeaturesDesc()).FontSize(kit.FontLabel).TextColor(p.Muted).TextAlign(ui.Center)
			})
		})
		return
	}
	for i, fp := range st.Features {
		if i > 0 {
			kit.SettingsCardGap(c)
		}
		fp := fp
		isCopied := u.CopiedExportID == fp.ID && vc.now.Before(u.CopiedExportUntil)
		if isCopied {
			c.After(u.CopiedExportUntil.Sub(vc.now))
		}
		expanded := u.ExpandedDiffs[fp.ID]
		featureTitle := citation.PromptDisplayText(fp.Title)
		promptSummary := citation.PromptDisplayText(fp.PromptSummary)

		kit.SettingsCard(c, card, func() {
			ui.Column(c.Key("creation-fp-"+fp.ID)).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
				ui.Row(c).FillWidth().Gap(10).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Column(c).Gap(3).Grow(1).MinWidth(0).Children(func() {
						ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
							if md, ok := u.renderAgentMarkdown(c, AgentMarkdownOpts{
								Source: featureTitle, Tone: p.Text, ToneOverride: true, MaxLines: 1,
								Title: true, FontSize: kit.FontBody, FontWeight: kit.WeightStrong,
							}); ok {
								md.Shrink(1).MinWidth(0)
							} else {
								ui.Text(c, cleanAgentLabel(featureTitle)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
							}
							creationFeatureBadge(c, p, tx, fp)
						})
						metaText := tx.CreationVersionFilesCount(fp.BaseVersion, len(fp.Files))
						ui.Row(c).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, metaText).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							if promptSummary != "" {
								ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
								if md, ok := u.renderAgentMarkdown(c, AgentMarkdownOpts{
									Source: promptSummary, Tone: p.Muted, ToneOverride: true, MaxLines: 1, Preview: true,
								}); ok {
									md.Grow(1).Shrink(1).MinWidth(0)
								} else {
									ui.Text(c, cleanAgentLabel(promptSummary)).FontSize(kit.FontLabel).TextColor(p.Muted).
										SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
								}
							}
						})
					})

					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						if fp.Status == kongproto.FeatureStatusNeedsAdaptation {
							kit.SettingsPrimaryButton(c, "creation-adapt-"+fp.ID, p, tx.CreationAdaptWithAI()).
								OnClick(func() {
									u.adaptMigration(fp.ID, false)
								})
						}
						diffLabel := tx.CreationInspectDiff(len(fp.Files))
						if expanded {
							diffLabel = tx.CreationHideDiff()
						}
						kit.SettingsButton(c, "creation-diff-btn-"+fp.ID, p, diffLabel).
							OnClick(func() {
								u.ExpandedDiffs[fp.ID] = !expanded
							})

						exportLabel := tx.CreationContributePatch()
						if isCopied {
							exportLabel = tx.CreationPatchCopied()
						}
						services := c.Services()
						kit.SettingsButton(c, "creation-export-"+fp.ID, p, exportLabel).
							OnClick(func() {
								u.ExportPatch(fp.ID, vc.now, services.WriteClipboard)
							})

						enabledVal := fp.Enabled
						kit.SettingsSwitchKeyed(c.Key("creation-toggle-"+fp.ID), &enabledVal).Label(cleanAgentLabel(fp.Title)).
							Disabled(fp.Status == kongproto.FeatureStatusUpstreamed).
							OnChange(func() {
								u.ToggleFeature(fp.ID, enabledVal)
							})
					})
				})

				if expanded && len(fp.Files) > 0 {
					u.renderDiffViewer(c, p, "creation-diff-view-"+fp.ID, fp.Files)
				}
			})
		})
	}
}

func (u *Controller) renderSavedVersionCard(c *ui.Context, vc creationWorkshopViewCtx, v kongproto.SavedVersion) {
	t, p, card, tx, st := vc.t, vc.p, vc.card, vc.tx, vc.st
	isActive := st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory && v.ID == st.ActiveVersionID
	isWorking := v.ID == st.WorkingVersionID
	canDevelop := !isWorking || st.WorktreeDirty
	expanded := u.ExpandedVersionIDs[v.ID]
	itemsExpanded := u.ExpandedCollectionItems[v.ID]
	deleting := u.Modals.ConfirmDeleteVersionID == v.ID

	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("creation-ver-"+v.ID)).FillWidth().Padding(10, 0).Gap(8).MinWidth(0).Children(func() {
			if u.Modals.RenamingVersionID == v.ID {
				renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
					t: t, p: p, tertiaryTone: vc.tertiaryTone, surf: vc.surf, host: u.host,
					key:           "timeline-ver-ren-" + v.ID,
					draft:         &u.Modals.RenamingDraft,
					handle:        &u.Modals.RenameHandle,
					focusPending:  &u.Modals.RenamingFocus,
					placeholder:   tx.CreationVersionNamePlaceholder(),
					saveLabel:     tx.CreationSaveConfirm(),
					cancelLabel:   tx.CreationCancel(),
					disableMotion: vc.disableMotion,
					onSave:        func() { u.renameVersion(v.ID, u.Modals.RenamingDraft) },
					onCancel: func() {
						u.Modals.RenamingVersionID = ""
						u.Modals.RenamingDraft = ""
					},
				})
				return
			}

			ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, v.Name).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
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
				ui.Text(c, strings.Join(metaParts, " · ")).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
			})

			ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				if !isActive {
					actLabel := tx.CreationSwitchToVersion()
					if v.NeedsRebuild {
						actLabel = tx.CreationRebuildVersion()
					}
					kit.SettingsPrimaryButton(c, "timeline-ver-apply-"+v.ID, p, actLabel).
						Disabled(vc.busy).
						OnClick(func() { u.switchToSavedVersion(v) })
				}
				if canDevelop {
					kit.SettingsButton(c, "timeline-ver-dev-"+v.ID, p, tx.CreationDevelopFromVersionLong()).
						Disabled(vc.busy).
						OnClick(func() { u.developFromVersion(v.ID) })
				}
				kit.SettingsButton(c, "timeline-ver-rename-"+v.ID, p, tx.CreationRenameVersion()).
					OnClick(func() {
						u.Modals.SavingCurrentOpen = false
						u.Modals.ConfirmDeleteVersionID = ""
						u.Modals.RenamingVersionID = v.ID
						u.Modals.RenamingDraft = v.Name
						u.Modals.RenamingFocus = true
					})
				if len(v.Items) > 0 {
					itemsLabel := tx.CreationCollectionItemsBtn(len(v.Items))
					if itemsExpanded {
						itemsLabel = tx.CreationHideItems()
					}
					kit.SettingsButton(c, "timeline-ver-items-"+v.ID, p, itemsLabel).
						OnClick(func() {
							u.ExpandedCollectionItems[v.ID] = !itemsExpanded
						})
				}
				if len(v.Files) > 0 {
					diffLabel := tx.CreationInspectDiff(len(v.Files))
					if expanded {
						diffLabel = tx.CreationHideDiff()
					}
					kit.SettingsButton(c, "timeline-ver-diff-"+v.ID, p, diffLabel).
						OnClick(func() {
							u.ExpandedVersionIDs[v.ID] = !expanded
						})
				}
				if deleting {
					kit.SettingsDangerButton(c, "timeline-ver-del-ok-"+v.ID, p, tx.CreationConfirmDeleteVersion()).
						OnClick(func() { u.deleteVersion(v.ID) })
					kit.SettingsButton(c, "timeline-ver-del-no-"+v.ID, p, tx.CreationCancel()).
						OnClick(func() { u.Modals.ConfirmDeleteVersionID = "" })
				} else {
					kit.SettingsButton(c, "timeline-ver-del-"+v.ID, p, tx.CreationDeleteVersion()).
						OnClick(func() { u.Modals.ConfirmDeleteVersionID = v.ID })
				}
			})

			if itemsExpanded && len(v.Items) > 0 {
				ui.Column(c.Key("timeline-ver-items-list-"+v.ID)).FillWidth().Gap(4).Padding(6, 8).Radius(7).
					Background(t.Text.Alpha(0.035)).Border(0.5, p.Border.Alpha(0.5)).MinWidth(0).Children(func() {
					for _, item := range v.Items {
						ui.Row(c.Key("timeline-ver-item-" + v.ID + "-" + item.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "•").FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Shrink(0)
							if md, ok := u.renderAgentMarkdown(c, AgentMarkdownOpts{
								Source: citation.PromptDisplayText(item.Title), Tone: p.Text, ToneOverride: true, MaxLines: 1, Preview: true,
							}); ok {
								md.Shrink(1).MinWidth(0)
							} else {
								ui.Text(c, cleanAgentLabel(citation.PromptDisplayText(item.Title))).FontSize(kit.FontLabel).TextColor(p.Text).
									SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
							}
						})
					}
				})
			}

			if expanded && len(v.Files) > 0 {
				u.renderDiffViewer(c, p, "timeline-ver-diff-view-"+v.ID, v.Files)
			}
		})
	})
}

func (u *Controller) renderCollectionsSection(c *ui.Context, vc creationWorkshopViewCtx) {
	p, card, tx, st := vc.p, vc.card, vc.tx, vc.st
	kit.SettingsHeading(c, p, tx.CreationSavedVersionsTitle())
	vanillaActive := st.ActiveSlot == "" || st.ActiveSlot == kongproto.SlotFactory
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("creation-ver-vanilla")).FillWidth().Padding(10, 0).Gap(6).MinWidth(0).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Column(c).Gap(3).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.CreationVanillaCardTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
						if vanillaActive {
							creationBadge(c, p, "done", tx.CreationVersionRunningBadge())
						}
					})
					desc := tx.CreationVanillaCardDesc()
					if st.BundleVersion != "" {
						desc = "v" + st.BundleVersion + " · " + desc
					}
					ui.Text(c, desc).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
				ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if !vanillaActive {
						kit.SettingsPrimaryButton(c, "timeline-vanilla-load", p, tx.CreationSwitchToVersion()).
							Disabled(vc.busy).
							OnClick(func() { u.RevertToFactory() })
					}
					if st.RepoReady && (st.WorkingVersionID != "" || st.WorktreeDirty) {
						kit.SettingsButton(c, "timeline-vanilla-dev", p, tx.CreationDevelopFromFactory()).
							Disabled(vc.busy).
							OnClick(func() { u.developFromVersion(kongproto.SlotFactory) })
					}
				})
			})
		})
	})

	kit.SettingsCardGap(c)
	if len(st.Versions) == 0 {
		kit.SettingsCard(c, card, func() {
			ui.Column(c.Key("timeline-versions-empty")).FillWidth().Padding(18, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.RenderEmptyMark(c, p)
				ui.Text(c, tx.CreationEmptyVersionsTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.CreationEmptyVersionsDesc()).FontSize(kit.FontLabel).TextColor(p.Muted).TextAlign(ui.Center)
			})
		})
		return
	}

	for i, v := range st.Versions {
		if i > 0 {
			kit.SettingsCardGap(c)
		}
		u.renderSavedVersionCard(c, vc, v)
	}
}
