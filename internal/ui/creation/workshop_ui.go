package creation

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
	"time"
)

func (u *Controller) renderPopoverCollectionsSection(pc *creationPopoverRenderCtx) {
	t := pc.t
	p := pc.p
	secondaryTone := pc.secondaryTone
	tertiaryTone := pc.tertiaryTone
	surf := pc.surf
	tx := pc.tx
	st := pc.st
	ui.Column().Key("creation-pop-versions").Style(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
		ui.Row().Key("creation-pop-versions-hdr").Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
			ui.Text(tx.CreationSavedVersionsTitle()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(secondaryTone))
			creationHeaderActionButton(creationHeaderBtnOpts{
				p: p, surf: surf, key: "creation-pop-all-versions",
				label: func() string { return tx.CreationManageVersionsBtn(len(st().Versions)) },
				onClick: func() {
					*pc.popoverOpen = false
					u.OpenWorkshop()
				},
			})
		})
		ui.Box().Key("creation-pop-versions-box").Style(s.Width(s.Fill), s.Radius(8), s.Background(p.Canvas.Alpha(0.7)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.7)), s.Overflow(s.Clip)).Children(func() {
			ui.ScrollView().Key("creation-pop-versions-scroll").Style(s.Width(s.Fill), s.MaxHeight(168), s.Padding(6)).Children(func() {
				ui.Column().Key("creation-pop-versions-list").Style(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
					busy := live.Of(func() bool { return st().BuildRunning || u.Applying })
					for _, v := range live.Read(func() []kongproto.SavedVersion { return st().Versions }) {
						v := v
						isActive := live.Of(func() bool {
							return st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory && v.ID == st().ActiveVersionID
						})
						isWorking := live.Of(func() bool { return v.ID == st().WorkingVersionID })
						canDevelop := live.Of(func() bool { return !isWorking() || st().WorktreeDirty })
						deleting := live.Of(func() bool { return u.Modals.ConfirmDeleteVersionID == v.ID })

						ui.Column().Key("creation-pop-ver-"+v.ID).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(5), s.Radius(7), s.Background(t.Text.Alpha(0.035)), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.55)), s.MinWidth(0)).Children(func() {
							live.Show(func() bool { return u.Modals.RenamingVersionID == v.ID }, func() {
								renderCreationVersionNameInputRow(creationVersionNameRowOpts{
									t: t, p: p, tertiaryTone: tertiaryTone, surf: surf, host: u.host,
									key:          "creation-pop-ren-" + v.ID,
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

								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinWidth(0)).Children(func() {
									ui.Row().Style(s.Wrap(true), s.Gap(5), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
										ui.Text(v.Name).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
										live.Show(isActive, func() {
											creationBadge(p, "done", tx.CreationVersionRunningBadge())
										})
										live.Show(isWorking, func() {
											creationBadge(p, "info", tx.CreationVersionBaseBadge())
										})
										if v.NeedsRebuild {
											creationBadge(p, "warning", tx.CreationVersionNeedsRebuildBadge())
										}
									})
									if buildTag := shortCreationBuildID(v.BuildID); buildTag != "" {
										ui.Text(buildTag).Style(live.Style(func() s.Attr { return s.Font(u.host.MonoFontFamily()) }), live.Style(func() s.Attr { return s.FontSize(u.host.ScaledCardMonoFont(kit.FontMicro)) }), s.TextColor(tertiaryTone))
									}
								})

								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5), s.Align(s.Center)).Children(func() {
									live.Show(func() bool { return !isActive() }, func() {
										actLabel := tx.CreationSwitchToVersion()
										if v.NeedsRebuild {
											actLabel = tx.CreationRebuildVersion()
										}
										creationHeaderActionButton(creationHeaderBtnOpts{
											p: p, surf: surf, key: "creation-pop-ver-apply-" + v.ID,
											label: live.Just(actLabel), accentTint: live.Just(true), disabled: busy,
											onClick: func() { u.switchToSavedVersion(v) },
										})
									})
									live.Show(canDevelop, func() {
										creationHeaderActionButton(creationHeaderBtnOpts{
											p: p, surf: surf, key: "creation-pop-ver-dev-" + v.ID,
											label: live.Just(tx.CreationDevelopFromVersion()), disabled: busy,
											onClick: func() {
												*pc.popoverOpen = false
												u.developFromVersion(v.ID)
											},
										})
									})
									creationHeaderActionButton(creationHeaderBtnOpts{
										p: p, surf: surf, key: "creation-pop-ver-ren-" + v.ID,
										label: live.Just(tx.CreationRenameVersion()),
										onClick: func() {
											u.Modals.SavingCurrentOpen = false
											u.Modals.ConfirmDeleteVersionID = ""
											u.Modals.RenamingVersionID = v.ID
											u.Modals.RenamingDraft = v.Name
											u.Modals.RenamingFocus = true
										},
									})
									live.Show(deleting, func() {
										creationHeaderActionButton(creationHeaderBtnOpts{
											p: p, surf: surf, key: "creation-pop-ver-del-ok-" + v.ID,
											label:   live.Just(tx.CreationConfirmDeleteVersion()),
											onClick: func() { u.deleteVersion(v.ID) },
										})
										creationHeaderActionButton(creationHeaderBtnOpts{
											p: p, surf: surf, key: "creation-pop-ver-del-no-" + v.ID,
											label:   live.Just(tx.CreationCancel()),
											onClick: func() { u.Modals.ConfirmDeleteVersionID = "" },
										})
									}, func() {
										creationHeaderActionButton(creationHeaderBtnOpts{
											p: p, surf: surf, key: "creation-pop-ver-del-" + v.ID,
											label:   live.Just(tx.CreationDeleteVersion()),
											onClick: func() { u.Modals.ConfirmDeleteVersionID = v.ID },
										})
									})
								})
							})
						})
					}
				})
			})
		})
	})
}

func (u *Controller) RenderSettings(p kit.Palette, card s.Color) {
	tx := u.host.Tx()
	enabled := live.Of(func() bool { return u.host.CreationModeEnabled() })
	st := live.Of(func() kongproto.StatusSnapshot {
		if enabled() {
			return u.EffectiveStatus()
		}
		return kongproto.StatusSnapshot{}
	})
	activeCount := live.Of(func() int {
		activeCount := 0
		for _, fp := range st().Features {
			if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
				activeCount++
			}
		}
		return activeCount
	})

	errNotice := live.Of(func() string {
		errNotice := strings.TrimSpace(u.ApplyErr)
		if errNotice == "" {
			errNotice = strings.TrimSpace(u.LastErr)
		}
		if errNotice == "" {
			errNotice = strings.TrimSpace(st().SourceError)
		}
		if errNotice == "" {
			errNotice = strings.TrimSpace(st().ToolchainError)
		}
		if errNotice == "" {
			errNotice = strings.TrimSpace(st().BuildError)
		}
		return errNotice
	})
	kit.SettingsHeading(p, tx.CreationDevCardTitle(), true)
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.CreationModeEnable(), tx.CreationModeHint(), func() {
			on := live.Copy(func() bool {
				if u.pendingMode != nil {
					return *u.pendingMode
				}
				return enabled()
			})
			kit.SettingsSwitch(on).Key("creation-mode-enabled").Label(tx.CreationModeEnable()).
				Disabled(live.Of(func() bool { return u.pendingMode != nil })).OnChange(func() { u.setModeEnabled(on.Get()) })
		})
		live.Show(enabled, func() {
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.CreationActiveRuntimeRow(), live.Of(func() string { return creationSlotLabel(tx, st()) }), func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					live.Show(func() bool { return st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory }, func() {
						kit.SettingsButton("dev-revert-factory", p, tx.CreationRevertFactory()).
							Disabled(live.Of(func() bool { return u.Applying })).
							OnClick(func() {
								u.RevertToFactory()
							})
					})
					kit.SettingsPrimaryButton("dev-open-creation", p, tx.CreationSidebarAction()).
						Disabled(live.Of(func() bool { return u.Opening })).
						OnClick(func() {
							u.OpenSession(false)
						})
				})
			})
			setupPrompt, setupBtn, sourceOnly := live.Three(func() (string, string, bool) { return creationSetupPromptAndAction(tx, st()) })
			if live.Read(func() bool { return setupPrompt() != "" || st().SourceInstalling || st().ToolchainInstalling }) {
				kit.SettingsRule(p)
				tcDetail := live.Of(func() string {
					switch {
					case st().SourceInstalling:
						return tx.CreationDownloadingSource(st().SourceStage, int(math.Round(float64(clamp01(float32(st().SourceProgress))*100))))
					case st().ToolchainInstalling:
						return tx.CreationToolchainInstalling(st().ToolchainStage, int(math.Round(float64(clamp01(float32(st().ToolchainProgress))*100))))
					}
					return setupPrompt()
				})
				kit.SettingsRow(p, tx.CreationEnvRow(), tcDetail, func() {
					live.Show(func() bool { return st().SourceInstalling || st().ToolchainInstalling }, func() {
						btnText := live.Of(func() string {
							btnText := setupBtn()
							if btnText == "" {
								btnText = tx.CreationToolchainSetupAction()
							}
							return btnText
						})
						live.View(func() {
							kit.SettingsButton("dev-setup-tc", p, live.Read(btnText)).Disabled(true)
						})
					}, func() {
						live.View(func() {
							kit.SettingsButton("dev-setup-tc", p, live.Read(setupBtn)).
								OnClick(func() {
									if sourceOnly() {
										u.SetupSource()
									} else {
										u.SetupToolchain()
									}
								})
						})
					})
				})
			}
			kit.SettingsRule(p)
			timelineSummary := live.Of(func() string {
				timelineSummary := tx.CreationFeatureCountSummary(activeCount(), len(st().Features))
				if len(st().Versions) > 0 {
					timelineSummary = tx.CreationWorkshopSettingsSummary(activeCount(), len(st().Features), len(st().Versions))
				}
				timelineSummary = strings.TrimPrefix(timelineSummary, tx.CreationSubpageWorkshop()+"：")
				timelineSummary = strings.TrimPrefix(timelineSummary, tx.CreationSubpageWorkshop()+": ")
				return timelineSummary
			})
			kit.SettingsDrillRow("dev-open-workshop", p, tx.CreationSubpageWorkshop(), "", live.Read(timelineSummary), func() {
				u.OpenWorkshop()
			})
		})
	})
	live.Show(func() bool { return errNotice() != "" }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Margin(10, 0, 0, 0)).Children(func() {
			live.View(func() {
				u.host.RenderNoticeBanner(p, "creation-settings-error", "error", live.Read(errNotice))
			})
		})
	})
}

func (u *Controller) RenderWorkshopSubpage(p kit.Palette, card s.Color) {
	live.View(func() {
		c := ui.Current()
		live.Sync(func() {
			u.ensureMaps()
		})
		t := kit.Theme()
		tx := u.host.Tx()
		st := live.Of(func() kongproto.StatusSnapshot { return u.EffectiveStatus() })
		activeItemsCount := live.Of(func() int {
			activeItemsCount := 0
			for _, fp := range st().Features {
				if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
					activeItemsCount++
				}
			}
			return activeItemsCount
		})
		_, tertiaryTone, _ := u.host.ChatTones(t, p)
		vc := creationWorkshopViewCtx{
			t: t, p: p, card: card, tx: tx,
			surf: u.host.AgentSurfaces(t, p), tertiaryTone: tertiaryTone,
			st: st, now: live.Of(func() time.Time { return c.Now() }), activeItemsCount: activeItemsCount,
			disableMotion: u.host.PillMotionDisabled(), busy: live.Of(func() bool { return st().BuildRunning || u.Applying }),
		}
		u.renderOverviewCard(vc)
		u.renderFeaturesSection(vc)
		u.renderCollectionsSection(vc)
	})
}

func (u *Controller) renderDiffViewer(p kit.Palette, key string, files []kongproto.FileDelta) {
	monoFont := live.Of(func() string { return u.host.MonoFontFamily() })
	pathFont := live.Of(func() float32 { return u.host.ScaledCardMonoFont(kit.FontCaption) })
	diffFont := live.Of(func() float32 { return u.host.ScaledCardMonoFont(kit.FontCaption) })
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Border), s.MinWidth(0)).Selectable().Children(func() {
		for _, fd := range files {
			ui.Text(pathfmt.ShortenHome(fd.Path)).Style(s.Font(monoFont), s.FontSize(pathFont), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			if fd.Diff != "" {
				for _, line := range splitDiffPreviewLines(fd.Diff, 60) {
					col := p.Muted
					if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
						col = p.Success
					} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
						col = p.Danger
					}
					ui.Text(line).Style(s.Font(monoFont), s.FontSize(diffFont), s.TextColor(col))
				}
			}
		}
	})
}

func creationFeatureBadge(p kit.Palette, tx locales.Messages, fp kongproto.FeaturePatch) {
	switch fp.Status {
	case kongproto.FeatureStatusUpstreamed:
		ver := fp.UpstreamedInVersion
		if ver == "" {
			ver = fp.BaseVersion
		}
		creationBadge(p, "info", tx.CreationStatusUpstreamed(ver))
	case kongproto.FeatureStatusNeedsAdaptation:
		creationBadge(p, "warning", tx.CreationStatusNeedsAdapt())
	case kongproto.FeatureStatusDisabled:
		creationBadge(p, "idle", tx.CreationStatusDisabled())
	default:
		if !fp.Enabled {
			creationBadge(p, "idle", tx.CreationStatusDisabled())
		} else {
			creationBadge(p, "done", tx.CreationStatusActive())
		}
	}
}

func creationBadge(p kit.Palette, status, text string) {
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
	ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(999), s.Align(s.Center), s.Background(bg)).Children(func() {
		ui.Text(text).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(fg), s.SingleLine(true))
	})
}

func creationProgressBar(p kit.Palette, progress func() float64, disableMotion bool) {
	kit.RenderHD2DDitherProgressBar("creation-progress-bar", p, pixelart.DitherProgressBarSpec{Height: 7, Frac: live.Of(func() float32 { return clamp01(float32(progress())) }), Dark: kit.IsDark(), DisableMotion: disableMotion})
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
