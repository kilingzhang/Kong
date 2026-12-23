package creation

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type creationPopoverRenderCtx struct {
	t             *ui.Theme
	p             kit.Palette
	secondaryTone ui.Color
	tertiaryTone  ui.Color
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	blockID       string
	popoverOpen   *bool
	hdrLayout     HeaderLayout
	st            kongproto.StatusSnapshot
	now           time.Time
	errText       string
	setupPrompt   string
	setupBtn      string
	srcPct        int
	tcPct         int
	buildPct      int
	sourceOnly    bool
	disableMotion bool
}

func (u *Controller) renderPopoverBody(c *ui.Context, pc *creationPopoverRenderCtx) {
	u.renderPopoverHeaderSection(c, pc)
	u.renderPopoverProgressSection(c, pc)
	u.renderPopoverActionsAndLogs(c, pc)
}

func (u *Controller) renderPopoverHeaderSection(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, secondaryTone, tertiaryTone, surf, tx := pc.t, pc.p, pc.secondaryTone, pc.tertiaryTone, pc.surf, pc.tx
	blockID, hdrLayout := pc.blockID, pc.hdrLayout
	st, errText, disableMotion := pc.st, pc.errText, pc.disableMotion
	ui.Row(c.Key("creation-popover-head-" + blockID)).FillWidth().Wrap().Gap(8).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
		ui.Column(c).Gap(2).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				kit.CreationIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.CreationBannerTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
				creationBadge(c, p, "info", creationSlotLabel(tx, st))
				if st.ToolchainReady {
					creationBadge(c, p, "done", tx.CreationToolchainReadyBadge())
				}
			})
			ui.Text(c, tx.CreationBannerDesc()).FontSize(kit.FontLabel).TextColor(secondaryTone)
		})
		ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
			if st.ActiveVersionID != "" {
				creationHeaderActionButton(c, creationHeaderBtnOpts{
					t: t, p: p, surf: surf, key: "creation-pop-rename-active",
					label: tx.CreationRenameVersion(), disableMotion: disableMotion,
					onClick: func() {
						u.Modals.SavingCurrentOpen = false
						u.Modals.ConfirmDeleteVersionID = ""
						u.Modals.RenamingVersionID = st.ActiveVersionID
						u.Modals.RenamingDraft = st.ActiveVersionName
						u.Modals.RenamingFocus = true
					},
				})
			} else if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
				creationHeaderActionButton(c, creationHeaderBtnOpts{
					t: t, p: p, surf: surf, key: "creation-pop-save-active",
					label: tx.CreationSaveVersionBtn(), disableMotion: disableMotion,
					onClick: func() {
						u.Modals.RenamingVersionID = ""
						u.Modals.SavingCurrentOpen = true
						u.Modals.SavingCurrentSlot = st.ActiveSlot
						u.Modals.SavingCurrentDraft = ""
						u.Modals.SavingCurrentFocus = true
					},
				})
			}
			if !hdrLayout.ShowInlineTimeline {
				u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
					Palette: p, Key: "creation-open-workshop-btn",
					Label: tx.CreationOpenWorkshop(), DisableMotion: disableMotion,
					OnClick: func() {
						*pc.popoverOpen = false
						u.OpenWorkshop()
					},
				})
			}
			if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
				u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
					Palette: p, Key: "creation-revert-btn",
					Label: tx.CreationRevertFactory(), Disabled: u.Applying, DisableMotion: disableMotion,
					OnClick: func() { u.RevertToFactory() },
				})
			}
		})
	})

	if u.Modals.SavingCurrentOpen {
		renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
			t: t, p: p, tertiaryTone: tertiaryTone, surf: surf, host: u.host,
			key:           "creation-pop-save-active-row",
			draft:         &u.Modals.SavingCurrentDraft,
			handle:        &u.Modals.SavingNameHandle,
			focusPending:  &u.Modals.SavingCurrentFocus,
			placeholder:   tx.CreationVersionNamePlaceholder(),
			saveLabel:     tx.CreationSaveConfirm(),
			cancelLabel:   tx.CreationCancel(),
			disableMotion: disableMotion,
			onSave: func() {
				u.saveVersion(u.Modals.SavingCurrentSlot, u.Modals.SavingCurrentDraft, false)
			},
			onCancel: func() {
				u.Modals.SavingCurrentOpen = false
				u.Modals.SavingCurrentDraft = ""
				u.Modals.SavingCurrentSlot = ""
			},
		})
	}

	if st.RepoReady {
		canResetToFactory := st.WorkingVersionID != "" || st.WorktreeDirty
		ui.Row(c.Key("creation-pop-working-base")).FillWidth().Padding(6, 9).Gap(8).Radius(8).
			Background(t.Text.Alpha(0.04)).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).Children(func() {
			ui.Text(c, creationWorkingBaseText(tx, st)).FontSize(kit.FontLabel).TextColor(secondaryTone).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if canResetToFactory {
				creationHeaderActionButton(c, creationHeaderBtnOpts{
					t: t, p: p, surf: surf, key: "creation-pop-dev-factory",
					label: tx.CreationDevelopFromFactory(), disabled: st.BuildRunning || u.Applying, disableMotion: disableMotion,
					onClick: func() {
						*pc.popoverOpen = false
						u.developFromVersion(kongproto.SlotFactory)
					},
				})
			}
		})
	}

	if st.UpgradeFallbackReason != "" {
		u.host.RenderNoticeBanner(c, p, "creation-upgrade-fallback", "warning", tx.CreationFallbackNotice(st.UpgradeFallbackReason))
	}
	if errText != "" {
		u.host.RenderNoticeBanner(c, p, "creation-popover-error", "error", errText)
	}

	if st.NeedsAdaptationCount > 0 || st.UpgradedFromSlot != "" {
		ui.Row(c.Key("creation-upgrade-banner")).FillWidth().Wrap().Padding(8, 10).Gap(8).Radius(8).
			Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.30)).
			Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
			msg := tx.CreationUpgradeBannerClean()
			if st.NeedsAdaptationCount > 0 {
				msg = tx.CreationUpgradeBannerTitle(st.NeedsAdaptationCount)
			}
			ui.Text(c, msg).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).Grow(1).MinWidth(0)
			if firstID := firstNeedsAdaptFeatureID(st.Features); firstID != "" {
				u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
					Palette: p, Key: "creation-adapt-first-btn",
					Label: tx.CreationAdaptWithAI(), DisableMotion: disableMotion,
					OnClick: func() {
						*pc.popoverOpen = false
						u.adaptMigration(firstID, false)
					},
				})
			}
		})
	}
}

func (u *Controller) renderPopoverProgressSection(c *ui.Context, pc *creationPopoverRenderCtx) {
	p, secondaryTone, tx := pc.p, pc.secondaryTone, pc.tx
	hdrLayout, st := pc.hdrLayout, pc.st
	setupPrompt, setupBtn := pc.setupPrompt, pc.setupBtn
	srcPct, tcPct, buildPct := pc.srcPct, pc.tcPct, pc.buildPct
	sourceOnly, disableMotion := pc.sourceOnly, pc.disableMotion
	if st.SourceInstalling {
		ui.Column(c.Key("creation-src-progress")).FillWidth().Gap(5).Children(func() {
			ui.Text(c, tx.CreationDownloadingSource(st.SourceStage, srcPct)).FontSize(kit.FontLabel).TextColor(p.Text)
			creationProgressBar(c, p, st.SourceProgress, disableMotion)
		})
	} else if st.ToolchainInstalling {
		ui.Column(c.Key("creation-tc-progress")).FillWidth().Gap(5).Children(func() {
			ui.Text(c, tx.CreationToolchainInstalling(st.ToolchainStage, tcPct)).FontSize(kit.FontLabel).TextColor(p.Text)
			creationProgressBar(c, p, st.ToolchainProgress, disableMotion)
		})
	} else if setupPrompt != "" {
		ui.Row(c.Key("creation-tc-setup")).FillWidth().Wrap().Gap(8).
			Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
			ui.Text(c, setupPrompt).FontSize(kit.FontLabel).TextColor(secondaryTone).Grow(1).MinWidth(0)
			if !hdrLayout.ShowInlineSecondary {
				u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
					Palette: p, Key: "creation-setup-tc-btn",
					Label: setupBtn, Primary: true, DisableMotion: disableMotion,
					OnClick: func() {
						if sourceOnly {
							u.SetupSource()
						} else {
							u.SetupToolchain()
						}
					},
				})
			}
		})
	}

	if u.Applying || st.BuildRunning {
		prog := st.BuildProgress
		stageLine := tx.CreationApplying()
		if u.Applying {
			if prog < 0.96 {
				prog = 0.96
			}
		} else {
			stageLine = tx.CreationBuildRunning(creationBuildStageLabel(tx, st.BuildStage))
		}
		ui.Column(c.Key("creation-build-progress")).FillWidth().Gap(5).MinWidth(0).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Text(c, stageLine).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Accent).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if st.BuildRunning && buildPct > 0 {
					ui.Text(c, strconv.Itoa(buildPct)+"%").
						FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Accent).Shrink(0)
				}
			})
			creationProgressBar(c, p, prog, disableMotion)
			if st.BuildRunning && strings.TrimSpace(st.BuildDetail) != "" {
				ui.Text(c, strings.TrimSpace(st.BuildDetail)).
					Font(u.host.MonoFontFamily()).FontSize(u.host.ScaledCardMonoFont(kit.FontCaption)).
					TextColor(secondaryTone).SingleLine().Ellipsis("…")
			}
		})
	}
}

func (u *Controller) renderPopoverActionsAndLogs(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, secondaryTone, tx := pc.t, pc.p, pc.secondaryTone, pc.tx
	hdrLayout, st, now := pc.hdrLayout, pc.st, pc.now
	errText, disableMotion := pc.errText, pc.disableMotion
	statusText := ""
	statusColor := p.Accent
	if st.PendingReady && st.LastReceipt != nil && !st.BuildRunning && !u.Applying {
		statusText = tx.CreationBuildPendingReady(shortCreationBuildID(st.LastReceipt.BuildID))
		statusColor = p.Text
	}
	hasLogs := strings.TrimSpace(st.BuildLog) != ""
	copyPayload := formatClipboardLog(st.BuildLog, errText)
	hasCopyable := copyPayload != ""
	logCopied := now.Before(u.CopiedLogUntil)
	if logCopied {
		c.After(u.CopiedLogUntil.Sub(now))
	}
	showPopoverBuild := !hdrLayout.ShowInlineSecondary && st.ToolchainReady && st.RepoReady && !st.SourceUpdateNeeded
	showPopoverApply := !hdrLayout.ShowInlineActions && st.PendingReady
	if statusText != "" || hasLogs || hasCopyable || showPopoverBuild || showPopoverApply {
		popActionsRow := ui.Row(c.Key("creation-actions")).FillWidth().Wrap().Gap(8).
			Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0)
		if !disableMotion && !u.RitualBurstAt.IsZero() {
			raw := c.Now().Sub(u.RitualBurstAt).Seconds() / 0.36
			if raw >= 0 && raw < 1 {
				scale := max(float32(1.0), u.host.HD2DEnergyScale(c)*0.95)
				c.AnimationFrame()
				popActionsRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
					kit.DrawHD2DShockwaveBurst(pt, r.X+r.W*0.76, r.Y+r.H*0.5, float32(raw), scale, t.Dark, p)
				})
			} else if !hdrLayout.ShowInlineActions && !hdrLayout.ShowInlineSecondary {
				u.RitualBurstAt = time.Time{}
			}
		}
		popActionsRow.Children(func() {
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				if statusText != "" {
					ui.Text(c, statusText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(statusColor)
				}
			})
			ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if hasCopyable {
					copyLabel := tx.CreationCopyLogs()
					if logCopied {
						copyLabel = tx.CreationLogsCopied()
					}
					services := c.Services()
					u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
						Palette: p, Key: "creation-copy-logs",
						Label: copyLabel, DisableMotion: disableMotion,
						OnClick: func() {
							services.WriteClipboard(copyPayload)
							u.CopiedLogUntil = now.Add(1800 * time.Millisecond)
						},
					})
				}
				if hasLogs {
					logLabel := tx.CreationShowLogs()
					if u.BannerLogExpanded {
						logLabel = tx.CreationHideLogs()
					}
					u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
						Palette: p, Key: "creation-toggle-logs",
						Label: logLabel, DisableMotion: disableMotion,
						OnClick: func() {
							u.BannerLogExpanded = !u.BannerLogExpanded
						},
					})
				}
				if showPopoverBuild {
					u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
						Palette: p, Key: "creation-build-btn",
						Label: tx.CreationBuildAction(), Disabled: st.BuildRunning || u.Applying, DisableMotion: disableMotion,
						OnClick: func() {
							if !disableMotion {
								u.RitualBurstAt = c.Now()
							}
							u.TriggerBuild("", "")
						},
					})
				}
				if showPopoverApply {
					applyLabel := tx.CreationApplyHotSwap()
					if st.PendingServerChanged {
						applyLabel = tx.CreationApplyWithServerRestart()
					}
					u.host.RenderPopoverActionButton(c, PopoverButtonOpts{
						Palette: p, Key: "creation-apply-btn",
						Label: applyLabel, Primary: true, Disabled: st.BuildRunning || u.Applying, DisableMotion: disableMotion,
						OnClick: func() {
							if !disableMotion {
								u.RitualBurstAt = c.Now()
							}
							u.applyPendingBuild()
						},
					})
				}
			})
		})
	}

	if st.PendingReady && st.LastReceipt != nil && !st.BuildRunning && !u.Applying {
		u.renderPendingSaveRow(c, pc)
	}

	if u.BannerLogExpanded && hasLogs {
		ui.Box(c.Key("creation-build-log")).FillWidth().Radius(8).
			Background(p.Canvas).Border(1, p.Border).Clip().Children(func() {
			ui.Scroll(c.Key("creation-build-log-scroll")).FillWidth().MaxHeight(220).Padding(8, 10).Children(func() {
				ui.Column(c.Key("creation-build-log-content")).FillWidth().Selectable().Children(func() {
					ui.Text(c, pathfmt.ShortenHomeInText(strings.TrimSpace(st.BuildLog))).
						Font(u.host.MonoFontFamily()).FontSize(u.host.ScaledCardMonoFont(kit.FontCaption)).TextColor(secondaryTone)
				})
			})
		})
	}

	if len(st.Versions) > 0 {
		u.renderPopoverCollectionsSection(c, pc)
	}
}
