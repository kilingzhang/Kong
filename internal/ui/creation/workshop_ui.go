package creation

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (u *Controller) renderPopoverCollectionsSection(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, secondaryTone, tertiaryTone, surf, tx, st, disableMotion :=
		pc.t, pc.p, pc.secondaryTone, pc.tertiaryTone, pc.surf, pc.tx, pc.st, pc.disableMotion
	ui.Column(c.Key("creation-pop-versions")).FillWidth().Gap(6).MinWidth(0).Children(func() {
		ui.Row(c.Key("creation-pop-versions-hdr")).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.CreationSavedVersionsTitle()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(secondaryTone)
			creationHeaderActionButton(c, creationHeaderBtnOpts{
				t: t, p: p, surf: surf, key: "creation-pop-all-versions",
				label: tx.CreationManageVersionsBtn(len(st.Versions)), disableMotion: disableMotion,
				onClick: func() {
					*pc.popoverOpen = false
					u.OpenWorkshop()
				},
			})
		})
		ui.Box(c.Key("creation-pop-versions-box")).FillWidth().Radius(8).
			Background(p.Canvas.Alpha(0.7)).Border(1, p.Border.Alpha(0.7)).Clip().Children(func() {
			ui.Scroll(c.Key("creation-pop-versions-scroll")).FillWidth().MaxHeight(168).Padding(6).Children(func() {
				ui.Column(c.Key("creation-pop-versions-list")).FillWidth().Gap(6).MinWidth(0).Children(func() {
					busy := st.BuildRunning || u.Applying
					for _, v := range st.Versions {
						v := v
						isActive := st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory && v.ID == st.ActiveVersionID
						isWorking := v.ID == st.WorkingVersionID
						canDevelop := !isWorking || st.WorktreeDirty
						deleting := u.Modals.ConfirmDeleteVersionID == v.ID

						ui.Column(c.Key("creation-pop-ver-"+v.ID)).FillWidth().Padding(6, 8).Gap(5).Radius(7).
							Background(t.Text.Alpha(0.035)).Border(0.5, p.Border.Alpha(0.55)).MinWidth(0).Children(func() {
							if u.Modals.RenamingVersionID == v.ID {
								renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
									t: t, p: p, tertiaryTone: tertiaryTone, surf: surf, host: u.host,
									key:           "creation-pop-ren-" + v.ID,
									draft:         &u.Modals.RenamingDraft,
									handle:        &u.Modals.RenameHandle,
									focusPending:  &u.Modals.RenamingFocus,
									placeholder:   tx.CreationVersionNamePlaceholder(),
									saveLabel:     tx.CreationSaveConfirm(),
									cancelLabel:   tx.CreationCancel(),
									disableMotion: disableMotion,
									onSave:        func() { u.renameVersion(v.ID, u.Modals.RenamingDraft) },
									onCancel: func() {
										u.Modals.RenamingVersionID = ""
										u.Modals.RenamingDraft = ""
									},
								})
								return
							}

							ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).Children(func() {
								ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
									ui.Text(c, v.Name).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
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
									ui.Text(c, buildTag).Font(u.host.MonoFontFamily()).FontSize(u.host.ScaledCardMonoFont(kit.FontMicro)).TextColor(tertiaryTone)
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
										onClick: func() { u.switchToSavedVersion(v) },
									})
								}
								if canDevelop {
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-dev-" + v.ID,
										label: tx.CreationDevelopFromVersion(), disabled: busy, disableMotion: disableMotion,
										onClick: func() {
											*pc.popoverOpen = false
											u.developFromVersion(v.ID)
										},
									})
								}
								creationHeaderActionButton(c, creationHeaderBtnOpts{
									t: t, p: p, surf: surf, key: "creation-pop-ver-ren-" + v.ID,
									label: tx.CreationRenameVersion(), disableMotion: disableMotion,
									onClick: func() {
										u.Modals.SavingCurrentOpen = false
										u.Modals.ConfirmDeleteVersionID = ""
										u.Modals.RenamingVersionID = v.ID
										u.Modals.RenamingDraft = v.Name
										u.Modals.RenamingFocus = true
									},
								})
								if deleting {
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-del-ok-" + v.ID,
										label: tx.CreationConfirmDeleteVersion(), disableMotion: disableMotion,
										onClick: func() { u.deleteVersion(v.ID) },
									})
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-del-no-" + v.ID,
										label: tx.CreationCancel(), disableMotion: disableMotion,
										onClick: func() { u.Modals.ConfirmDeleteVersionID = "" },
									})
								} else {
									creationHeaderActionButton(c, creationHeaderBtnOpts{
										t: t, p: p, surf: surf, key: "creation-pop-ver-del-" + v.ID,
										label: tx.CreationDeleteVersion(), disableMotion: disableMotion,
										onClick: func() { u.Modals.ConfirmDeleteVersionID = v.ID },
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

func (u *Controller) RenderSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := u.host.Tx(c)
	enabled := u.host.CreationModeEnabled()
	var st kongproto.StatusSnapshot
	if enabled {
		st = u.EffectiveStatus()
	}
	activeCount := 0
	for _, fp := range st.Features {
		if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
			activeCount++
		}
	}

	errNotice := strings.TrimSpace(u.ApplyErr)
	if errNotice == "" {
		errNotice = strings.TrimSpace(u.LastErr)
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
		kit.SettingsRow(c, p, tx.CreationModeEnable(), tx.CreationModeHint(), func() {
			value := enabled
			if u.pendingMode != nil {
				value = *u.pendingMode
			}
			kit.SettingsSwitchKeyed(c.Key("creation-mode-enabled"), &value).Label(tx.CreationModeEnable()).
				Disabled(u.pendingMode != nil).OnClick(func() { u.setModeEnabled(!enabled) })
		})
		if !enabled {
			return
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.CreationActiveRuntimeRow(), creationSlotLabel(tx, st), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
					kit.SettingsButton(c, "dev-revert-factory", p, tx.CreationRevertFactory()).
						Disabled(u.Applying).
						OnClick(func() {
							u.RevertToFactory()
						})
				}
				kit.SettingsPrimaryButton(c, "dev-open-creation", p, tx.CreationSidebarAction()).
					Disabled(u.Opening).
					OnClick(func() {
						u.OpenSession(false)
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
								u.SetupSource()
							} else {
								u.SetupToolchain()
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
			u.OpenWorkshop()
		})
	})
	if errNotice != "" {
		ui.Row(c).FillWidth().Margin(10, 0, 0, 0).Children(func() {
			u.host.RenderNoticeBanner(c, p, "creation-settings-error", "error", errNotice)
		})
	}
}

func (u *Controller) RenderWorkshopSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	u.ensureMaps()
	t := c.Theme()
	tx := u.host.Tx(c)
	st := u.EffectiveStatus()
	activeItemsCount := 0
	for _, fp := range st.Features {
		if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
			activeItemsCount++
		}
	}
	_, tertiaryTone, _ := u.host.ChatTones(t, p)
	vc := creationWorkshopViewCtx{
		t: t, p: p, card: card, tx: tx,
		surf: u.host.AgentSurfaces(t, p), tertiaryTone: tertiaryTone,
		st: st, now: c.Now(), activeItemsCount: activeItemsCount,
		disableMotion: u.host.PillMotionDisabled(c), busy: st.BuildRunning || u.Applying,
	}
	u.renderOverviewCard(c, vc)
	u.renderFeaturesSection(c, vc)
	u.renderCollectionsSection(c, vc)
}

func (u *Controller) renderDiffViewer(c *ui.Context, p kit.Palette, key string, files []kongproto.FileDelta) {
	monoFont := u.host.MonoFontFamily()
	pathFont := u.host.ScaledCardMonoFont(kit.FontCaption)
	diffFont := u.host.ScaledCardMonoFont(kit.FontCaption)
	ui.Column(c.Key(key)).FillWidth().Padding(8, 10).Gap(6).Radius(8).
		Background(p.Canvas).Border(1, p.Border).Selectable().MinWidth(0).Children(func() {
		for _, fd := range files {
			ui.Text(c, pathfmt.ShortenHome(fd.Path)).Font(monoFont).FontSize(pathFont).FontWeight(kit.WeightStrong).TextColor(p.Text)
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
		ui.Text(c, text).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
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
