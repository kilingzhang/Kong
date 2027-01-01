package creation

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type creationWorkshopViewCtx struct {
	t                *ui.Theme
	p                kit.Palette
	card             s.Color
	tx               locales.Messages
	surf             kit.AgentSurfaceSpec
	tertiaryTone     s.Color
	st               func() kongproto.StatusSnapshot
	now              func() time.Time
	activeItemsCount func() int
	disableMotion    bool
	busy             func() bool
}

func (u *Controller) renderOverviewCard(vc creationWorkshopViewCtx) {
	t := vc.t
	p := vc.p
	card := vc.card
	tx := vc.tx
	st := live.Of(vc.st)
	kit.SettingsHeading(p, tx.CreationOverviewSectionTitle(), true)
	kit.SettingsCard(card, func() {
		ui.Column().Key("timeline-summary-col").Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8), s.MinWidth(0)).Children(func() {
			ui.Column().Key("timeline-summary-row").Style(s.Width(s.Fill), s.Gap(3), s.MinWidth(0)).Children(func() {
				curCollLabel := live.Of(func() string {
					if st().WorktreeDirty {
						return tx.CreationOverviewCurrentCollectionDirty(vc.activeItemsCount())
					}
					return tx.CreationOverviewCurrentCollection(vc.activeItemsCount())
				})
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(curCollLabel).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					ui.Text(live.Of(func() string { return tx.CreationOverviewActiveBuild(creationSlotLabel(tx, st())) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted))
					live.Show(func() bool { return st().PendingReady && st().LastReceipt != nil }, func() {
						live.View(func() {
							creationBadge(p, "info", live.Read(func() string { return tx.CreationBuildPendingReady(shortCreationBuildID(st().LastReceipt.BuildID)) }))
						})
					})
				})
				live.Show(func() bool { return st().RepoReady }, func() {
					ui.Text(live.Of(func() string { return creationWorkingBaseText(tx, st()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				}, func() {
					ui.Text(tx.CreationBannerDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				})
			})
			ui.Row().Key("timeline-summary-actions").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.SettingsButton("timeline-open-chat", p, tx.CreationSidebarAction()).
					OnClick(func() { u.OpenSession(false) })
				live.Show(func() bool { return st().ToolchainReady && st().RepoReady }, func() {
					buildLabel := live.Of(func() string {
						if len(st().Features) > 0 {
							return tx.CreationRebuildStack()
						}
						return tx.CreationBuildAction()
					})
					live.View(func() {
						kit.SettingsButton("timeline-rebuild-btn", p, live.Read(buildLabel)).
							Disabled(vc.busy).
							OnClick(func() { u.TriggerBuild("", "") })
					})
				})
				saveSlot := live.Of(func() string {
					switch {
					case st().PendingReady:
						return kongproto.SlotPending
					case st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory && st().ActiveVersionID == "":
						return st().ActiveSlot
					}
					return ""
				})
				live.Show(func() bool { return saveSlot() != "" && !u.Modals.SavingCurrentOpen }, func() {
					kit.SettingsButton("timeline-save-version-btn", p, tx.CreationSaveVersionBtn()).
						Disabled(vc.busy).
						OnClick(func() {
							u.Modals.RenamingVersionID = ""
							u.Modals.SavingCurrentOpen = true
							u.Modals.SavingCurrentSlot = saveSlot()
							u.Modals.SavingCurrentDraft = ""
							u.Modals.SavingCurrentFocus = true
						})
				})
				live.Show(func() bool { return st().PendingReady }, func() {
					applyLabel := live.Of(func() string {
						if st().PendingServerChanged {
							return tx.CreationApplyWithServerRestart()
						}
						return tx.CreationApplyHotSwap()
					})
					live.View(func() {
						kit.SettingsPrimaryButton("timeline-apply-btn", p, live.Read(applyLabel)).
							Disabled(vc.busy).
							OnClick(func() { u.applyPendingBuild() })
					})
				})
				live.Show(func() bool { return st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory }, func() {
					kit.SettingsButton("timeline-revert-btn", p, tx.CreationRevertFactory()).
						Disabled(live.Of(func() bool { return u.Applying })).
						OnClick(func() { u.RevertToFactory() })
				})
				live.Show(func() bool { return st().RepoReady && (st().WorkingVersionID != "" || st().WorktreeDirty) }, func() {
					kit.SettingsButton("timeline-dev-factory-btn", p, tx.CreationDevelopFromFactory()).
						Disabled(vc.busy).
						OnClick(func() { u.developFromVersion(kongproto.SlotFactory) })
				})
			})
			live.Show(func() bool { return u.Modals.SavingCurrentOpen }, func() {
				renderCreationVersionNameInputRow(creationVersionNameRowOpts{
					t: t, p: p, tertiaryTone: vc.tertiaryTone, surf: vc.surf, host: u.host,
					key:          "timeline-save-cur-row",
					draft:        &u.Modals.SavingCurrentDraft,
					handle:       &u.Modals.SavingNameHandle,
					focusPending: &u.Modals.SavingCurrentFocus,
					placeholder:  tx.CreationVersionNamePlaceholder(),
					saveLabel:    tx.CreationSaveConfirm(),
					cancelLabel:  tx.CreationCancel(),
					onSave:       func() { u.saveVersion(u.Modals.SavingCurrentSlot, u.Modals.SavingCurrentDraft, false) },
					onCancel: func() {
						u.Modals.SavingCurrentOpen = false
						u.Modals.SavingCurrentDraft = ""
						u.Modals.SavingCurrentSlot = ""
					},
				})
			})
		})
	})

	live.Show(func() bool { return st().NeedsAdaptationCount > 0 || st().UpgradedFromSlot != "" }, func() {
		msg := live.Of(func() string {
			if st().NeedsAdaptationCount > 0 {
				return tx.CreationUpgradeBannerTitle(st().NeedsAdaptationCount)
			}
			return tx.CreationUpgradeBannerClean()
		})
		kit.SettingsCardGap()
		live.View(func() {
			u.host.RenderNoticeBanner(p, "creation-upgrade-notice", "warning", live.Read(msg))
		})
	})
	live.Show(func() bool { return u.ApplyErr != "" }, func() {
		kit.SettingsCardGap()
		live.View(func() {
			u.host.RenderNoticeBanner(p, "creation-apply-error", "error", live.Read(func() string { return u.ApplyErr }))
		})
	}, func() {
		live.Show(func() bool { return u.LastErr != "" }, func() {
			kit.SettingsCardGap()
			live.View(func() {
				u.host.RenderNoticeBanner(p, "creation-workshop-error", "error", live.Read(func() string { return u.LastErr }))
			})
		})
	})
}

func (u *Controller) renderFeaturesSection(vc creationWorkshopViewCtx) {
	c := ui.Current()
	p := vc.p
	card := vc.card
	tx := vc.tx
	st := live.Of(vc.st)
	kit.SettingsHeading(p, tx.CreationItemsSectionTitle())
	live.Show(func() bool { return len(st().Features) == 0 }, func() {
		kit.SettingsCard(card, func() {
			ui.Column().Key("timeline-items-empty").Style(s.Width(s.Fill), s.Padding(18, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.RenderEmptyMark(p)
				ui.Text(tx.CreationEmptyFeaturesTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(tx.CreationEmptyFeaturesDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.TextAlign(s.Center))
			})
		})
	}, func() {
		for i, fp := range live.Read(func() []kongproto.FeaturePatch { return st().Features }) {
			if i > 0 {
				kit.SettingsCardGap()
			}
			fp := fp
			isCopied := live.Of(func() bool { return u.CopiedExportID == fp.ID && vc.now().Before(u.CopiedExportUntil) })
			live.Sync(func() {
				if isCopied() {
					live.Again(u.CopiedExportUntil.Sub(vc.now()))
				}
			})
			expanded := live.Of(func() bool { return u.ExpandedDiffs[fp.ID] })
			featureTitle := live.Of(func() string { return citation.PromptDisplayText(fp.Title) })
			promptSummary := live.Of(func() string { return citation.PromptDisplayText(fp.PromptSummary) })

			kit.SettingsCard(card, func() {
				ui.Column().Key("creation-fp-"+fp.ID).Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
								if md, ok := u.renderAgentMarkdown(AgentMarkdownOpts{
									Source: featureTitle, Tone: p.Text, ToneOverride: true, MaxLines: 1,
									Title: true, FontSize: kit.FontBody, FontWeight: kit.WeightStrong,
								}); ok {
									md.Style(s.Shrink(1)).Style(s.MinWidth(0))
								} else {
									ui.Text(live.Of(func() string { return cleanAgentLabel(featureTitle()) })).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
								}
								creationFeatureBadge(p, tx, fp)
							})
							metaText := tx.CreationVersionFilesCount(fp.BaseVersion, len(fp.Files))
							ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.Align(s.Center)).Children(func() {
								ui.Text(metaText).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
								live.Show(func() bool { return promptSummary() != "" }, func() {
									ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
									if md, ok := u.renderAgentMarkdown(AgentMarkdownOpts{
										Source: promptSummary, Tone: p.Muted, ToneOverride: true, MaxLines: 1, Preview: true,
									}); ok {
										md.Style(s.Grow(1)).Style(s.Shrink(1), s.MinWidth(0))
									} else {
										ui.Text(live.Of(func() string { return cleanAgentLabel(promptSummary()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
									}
								})
							})
						})

						ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							if fp.Status == kongproto.FeatureStatusNeedsAdaptation {
								kit.SettingsPrimaryButton("creation-adapt-"+fp.ID, p, tx.CreationAdaptWithAI()).
									OnClick(func() {
										u.adaptMigration(fp.ID, false)
									})
							}
							diffLabel := live.Of(func() string {
								if expanded() {
									return tx.CreationHideDiff()
								}
								return tx.CreationInspectDiff(len(fp.Files))
							})
							live.View(func() {
								kit.SettingsButton("creation-diff-btn-"+fp.ID, p, live.Read(diffLabel)).
									OnClick(func() {
										u.ExpandedDiffs[fp.ID] = !expanded()
									})
							})

							exportLabel := live.Of(func() string {
								if isCopied() {
									return tx.CreationPatchCopied()
								}
								return tx.CreationContributePatch()
							})
							live.View(func() {
								kit.SettingsButton("creation-export-"+fp.ID, p, live.Read(exportLabel)).
									OnClick(func() {
										u.ExportPatch(fp.ID, vc.now(), c.WriteClipboard)
									})
							})

							enabledVal := live.Copy(func() bool { return fp.Enabled })
							kit.SettingsSwitch(enabledVal).Key("creation-toggle-" + fp.ID).Label(live.Of(func() string { return cleanAgentLabel(fp.Title) })).
								Disabled(fp.Status == kongproto.FeatureStatusUpstreamed).
								OnChange(func() {
									u.ToggleFeature(fp.ID, enabledVal.Get())
								})
						})
					})

					live.Show(func() bool { return expanded() && len(fp.Files) > 0 }, func() {
						u.renderDiffViewer(p, "creation-diff-view-"+fp.ID, fp.Files)
					})
				})
			})
		}
	})
}

func (u *Controller) renderSavedVersionCard(vc creationWorkshopViewCtx, v kongproto.SavedVersion) {
	t := vc.t
	p := vc.p
	card := vc.card
	tx := vc.tx
	st := live.Of(vc.st)
	isActive := live.Of(func() bool {
		return st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory && v.ID == st().ActiveVersionID
	})
	isWorking := live.Of(func() bool { return v.ID == st().WorkingVersionID })
	canDevelop := live.Of(func() bool { return !isWorking() || st().WorktreeDirty })
	expanded := live.Of(func() bool { return u.ExpandedVersionIDs[v.ID] })
	itemsExpanded := live.Of(func() bool { return u.ExpandedCollectionItems[v.ID] })
	deleting := live.Of(func() bool { return u.Modals.ConfirmDeleteVersionID == v.ID })

	kit.SettingsCard(card, func() {
		ui.Column().Key("creation-ver-"+v.ID).Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8), s.MinWidth(0)).Children(func() {
			live.Show(func() bool { return u.Modals.RenamingVersionID == v.ID }, func() {
				renderCreationVersionNameInputRow(creationVersionNameRowOpts{
					t: t, p: p, tertiaryTone: vc.tertiaryTone, surf: vc.surf, host: u.host,
					key:          "timeline-ver-ren-" + v.ID,
					draft:        &u.Modals.RenamingDraft,
					handle:       &u.Modals.RenameHandle,
					focusPending: &u.Modals.RenamingFocus,
					placeholder:  tx.CreationVersionNamePlaceholder(),
					saveLabel:    tx.CreationSaveConfirm(),
					cancelLabel:  tx.CreationCancel(),
					onSave:       func() { u.renameVersion(v.ID, u.Modals.RenamingDraft) },
					onCancel: func() {
						u.Modals.RenamingVersionID = ""
						u.Modals.RenamingDraft = ""
					},
				})
			}, func() {

				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(v.Name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
						live.Show(isActive, func() {
							creationBadge(p, "done", tx.CreationVersionRunningBadge())
						})
						live.Show(isWorking, func() {
							creationBadge(p, "info", tx.CreationVersionBaseBadge())
						})
						live.View(func() {
							if v.NeedsRebuild {
								creationBadge(p, "warning", tx.CreationVersionNeedsRebuildBadge())
							} else if live.Read(func() bool { return !isActive() }) {
								creationBadge(p, "done", tx.CreationVersionReadyBadge())
							}
						})
					})
					verTag := shortCreationBuildID(v.BuildID)
					if verTag == "" {
						verTag = v.BaseVersion
					}
					metaParts := []string{tx.CreationCollectionMetaSummary(verTag, len(v.Items), len(v.Files))}
					if v.BaseVersion != "" {
						metaParts = append(metaParts, "v"+v.BaseVersion)
					}
					ui.Text(strings.Join(metaParts, " · ")).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				})

				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
					live.Show(func() bool { return !isActive() }, func() {
						actLabel := tx.CreationSwitchToVersion()
						if v.NeedsRebuild {
							actLabel = tx.CreationRebuildVersion()
						}
						kit.SettingsPrimaryButton("timeline-ver-apply-"+v.ID, p, actLabel).
							Disabled(vc.busy).
							OnClick(func() { u.switchToSavedVersion(v) })
					})
					live.Show(canDevelop, func() {
						kit.SettingsButton("timeline-ver-dev-"+v.ID, p, tx.CreationDevelopFromVersionLong()).
							Disabled(vc.busy).
							OnClick(func() { u.developFromVersion(v.ID) })
					})
					kit.SettingsButton("timeline-ver-rename-"+v.ID, p, tx.CreationRenameVersion()).
						OnClick(func() {
							u.Modals.SavingCurrentOpen = false
							u.Modals.ConfirmDeleteVersionID = ""
							u.Modals.RenamingVersionID = v.ID
							u.Modals.RenamingDraft = v.Name
							u.Modals.RenamingFocus = true
						})
					if len(v.Items) > 0 {
						itemsLabel := live.Of(func() string {
							if itemsExpanded() {
								return tx.CreationHideItems()
							}
							return tx.CreationCollectionItemsBtn(len(v.Items))
						})
						live.View(func() {
							kit.SettingsButton("timeline-ver-items-"+v.ID, p, live.Read(itemsLabel)).
								OnClick(func() {
									u.ExpandedCollectionItems[v.ID] = !itemsExpanded()
								})
						})
					}
					if len(v.Files) > 0 {
						diffLabel := live.Of(func() string {
							if expanded() {
								return tx.CreationHideDiff()
							}
							return tx.CreationInspectDiff(len(v.Files))
						})
						live.View(func() {
							kit.SettingsButton("timeline-ver-diff-"+v.ID, p, live.Read(diffLabel)).
								OnClick(func() {
									u.ExpandedVersionIDs[v.ID] = !expanded()
								})
						})
					}
					live.Show(deleting, func() {
						kit.SettingsDangerButton("timeline-ver-del-ok-"+v.ID, p, tx.CreationConfirmDeleteVersion()).
							OnClick(func() { u.deleteVersion(v.ID) })
						kit.SettingsButton("timeline-ver-del-no-"+v.ID, p, tx.CreationCancel()).
							OnClick(func() { u.Modals.ConfirmDeleteVersionID = "" })
					}, func() {
						kit.SettingsButton("timeline-ver-del-"+v.ID, p, tx.CreationDeleteVersion()).
							OnClick(func() { u.Modals.ConfirmDeleteVersionID = v.ID })
					})
				})

				if live.Read(func() bool { return itemsExpanded() && len(v.Items) > 0 }) {
					ui.Column().Key("timeline-ver-items-list-"+v.ID).Style(s.Width(s.Fill), s.Gap(4), s.Padding(6, 8), s.Radius(7), s.Background(t.Text.Alpha(0.035)), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.5)), s.MinWidth(0)).Children(func() {
						for _, item := range v.Items {
							ui.Row().Key("timeline-ver-item-"+v.ID+"-"+item.ID).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text("•").Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
								if md, ok := u.renderAgentMarkdown(AgentMarkdownOpts{
									Source: live.Of(func() string { return citation.PromptDisplayText(item.Title) }), Tone: p.Text, ToneOverride: true, MaxLines: 1, Preview: true,
								}); ok {
									md.Style(s.Shrink(1)).Style(s.MinWidth(0))
								} else {
									ui.Text(live.Of(func() string { return cleanAgentLabel(citation.PromptDisplayText(item.Title)) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
								}
							})
						}
					})
				}

				if live.Read(func() bool { return expanded() && len(v.Files) > 0 }) {
					u.renderDiffViewer(p, "timeline-ver-diff-view-"+v.ID, v.Files)
				}
			})
		})
	})
}

func (u *Controller) renderCollectionsSection(vc creationWorkshopViewCtx) {
	p := vc.p
	card := vc.card
	tx := vc.tx
	st := live.Of(vc.st)
	kit.SettingsHeading(p, tx.CreationSavedVersionsTitle())
	vanillaActive := live.Of(func() bool { return st().ActiveSlot == "" || st().ActiveSlot == kongproto.SlotFactory })
	kit.SettingsCard(card, func() {
		ui.Column().Key("creation-ver-vanilla").Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(6), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(tx.CreationVanillaCardTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
						live.Show(vanillaActive, func() {
							creationBadge(p, "done", tx.CreationVersionRunningBadge())
						})
					})
					desc := live.Of(func() string {
						desc := tx.CreationVanillaCardDesc()
						if st().BundleVersion != "" {
							desc = "v" + st().BundleVersion + " · " + desc
						}
						return desc
					})
					ui.Text(desc).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				})
				ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					live.Show(func() bool { return !vanillaActive() }, func() {
						kit.SettingsPrimaryButton("timeline-vanilla-load", p, tx.CreationSwitchToVersion()).
							Disabled(vc.busy).
							OnClick(func() { u.RevertToFactory() })
					})
					live.Show(func() bool { return st().RepoReady && (st().WorkingVersionID != "" || st().WorktreeDirty) }, func() {
						kit.SettingsButton("timeline-vanilla-dev", p, tx.CreationDevelopFromFactory()).
							Disabled(vc.busy).
							OnClick(func() { u.developFromVersion(kongproto.SlotFactory) })
					})
				})
			})
		})
	})

	kit.SettingsCardGap()
	live.Show(func() bool { return len(st().Versions) == 0 }, func() {
		kit.SettingsCard(card, func() {
			ui.Column().Key("timeline-versions-empty").Style(s.Width(s.Fill), s.Padding(18, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.RenderEmptyMark(p)
				ui.Text(tx.CreationEmptyVersionsTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(tx.CreationEmptyVersionsDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.TextAlign(s.Center))
			})
		})
	}, func() {

		for i, v := range live.Read(func() []kongproto.SavedVersion { return st().Versions }) {
			if i > 0 {
				kit.SettingsCardGap()
			}
			u.renderSavedVersionCard(vc, v)
		}
	})
}
