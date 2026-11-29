package main

import (
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type creationPopoverRenderCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	hdrLayout     creationHeaderLayout
	st            kongproto.StatusSnapshot
	se            *creationFrontendState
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

func (a *app) renderCreationPopoverBody(c *ui.Context, pc *creationPopoverRenderCtx) {
	a.renderCreationPopoverHeaderSection(c, pc)
	a.renderCreationPopoverProgressSection(c, pc)
	a.renderCreationPopoverActionsAndLogs(c, pc)
}

func (a *app) renderCreationPopoverHeaderSection(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, tones, surf, tx := pc.t, pc.p, pc.tones, pc.surf, pc.tx
	blk, pv, hdrLayout := pc.blk, pc.pv, pc.hdrLayout
	st, se, errText, disableMotion := pc.st, pc.se, pc.errText, pc.disableMotion
	// Header row inside popover: title + slot/version/toolchain badges + rename/save + revert.
	ui.Row(c.Key("creation-popover-head-" + blk.ID)).FillWidth().Wrap().Gap(8).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(0).Children(func() {
		ui.Column(c).Gap(2).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				kit.CreationIcon.StandardView(c, p.Accent).Shrink(0)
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
				creationHeaderActionButton(c, creationHeaderBtnOpts{
					t: t, p: p, surf: surf, key: "creation-pop-rename-active",
					label: tx.CreationRenameVersion(), disableMotion: disableMotion,
					onClick: func() {
						se.modals.savingCurrentOpen = false
						se.modals.confirmDeleteVersionID = ""
						se.modals.renamingVersionID = st.ActiveVersionID
						se.modals.renamingDraft = st.ActiveVersionName
						se.modals.renamingFocus = true
					},
				})
			} else if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
				creationHeaderActionButton(c, creationHeaderBtnOpts{
					t: t, p: p, surf: surf, key: "creation-pop-save-active",
					label: tx.CreationSaveVersionBtn(), disableMotion: disableMotion,
					onClick: func() {
						se.modals.renamingVersionID = ""
						se.modals.savingCurrentOpen = true
						se.modals.savingCurrentSlot = st.ActiveSlot
						se.modals.savingCurrentDraft = ""
						se.modals.savingCurrentFocus = true
					},
				})
			}
			if !hdrLayout.showInlineTimeline {
				creationPopoverButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "creation-open-workshop-btn",
					Label: tx.CreationOpenWorkshop(), DisableMotion: disableMotion,
					OnClick: func() {
						pv.reqDeck.creationPopoverOpen = false
						a.openCreativeWorkshop()
					},
				})
			}
			if st.ActiveSlot != "" && st.ActiveSlot != kongproto.SlotFactory {
				creationPopoverButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "creation-revert-btn",
					Label: tx.CreationRevertFactory(), Disabled: a.creation.applying, DisableMotion: disableMotion,
					OnClick: func() { a.revertToFactoryBuild() },
				})
			}
		})
	})

	if se.modals.savingCurrentOpen {
		renderCreationVersionNameInputRow(c, creationVersionNameRowOpts{
			t: t, p: p, tones: tones, surf: surf,
			key:           "creation-pop-save-active-row",
			draft:         &se.modals.savingCurrentDraft,
			handle:        &se.modals.savingNameHandle,
			focusPending:  &se.modals.savingCurrentFocus,
			placeholder:   tx.CreationVersionNamePlaceholder(),
			saveLabel:     tx.CreationSaveConfirm(),
			cancelLabel:   tx.CreationCancel(),
			disableMotion: disableMotion,
			onSave: func() {
				a.saveCreationVersion(se.modals.savingCurrentSlot, se.modals.savingCurrentDraft, false)
			},
			onCancel: func() {
				se.modals.savingCurrentOpen = false
				se.modals.savingCurrentDraft = ""
				se.modals.savingCurrentSlot = ""
			},
		})
	}

	if st.RepoReady {
		canResetToFactory := st.WorkingVersionID != "" || st.WorktreeDirty
		ui.Row(c.Key("creation-pop-working-base")).FillWidth().Padding(6, 9).Gap(8).Radius(8).
			Background(t.Text.Alpha(0.04)).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).Children(func() {
			ui.Text(c, creationWorkingBaseText(tx, st)).FontSize(11.5).TextColor(tones.Secondary).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if canResetToFactory {
				creationHeaderActionButton(c, creationHeaderBtnOpts{
					t: t, p: p, surf: surf, key: "creation-pop-dev-factory",
					label: tx.CreationDevelopFromFactory(), disabled: st.BuildRunning || a.creation.applying, disableMotion: disableMotion,
					onClick: func() {
						pv.reqDeck.creationPopoverOpen = false
						a.developFromCreationVersion(kongproto.SlotFactory)
					},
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
				creationPopoverButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "creation-adapt-first-btn",
					Label: tx.CreationAdaptWithAI(), DisableMotion: disableMotion,
					OnClick: func() {
						pv.reqDeck.creationPopoverOpen = false
						a.adaptCreationMigration(firstID, false)
					},
				})
			}
		})
	}

}

func (a *app) renderCreationPopoverProgressSection(c *ui.Context, pc *creationPopoverRenderCtx) {
	p, tones, surf, tx := pc.p, pc.tones, pc.surf, pc.tx
	hdrLayout, st := pc.hdrLayout, pc.st
	setupPrompt, setupBtn := pc.setupPrompt, pc.setupBtn
	srcPct, tcPct, buildPct := pc.srcPct, pc.tcPct, pc.buildPct
	sourceOnly, disableMotion := pc.sourceOnly, pc.disableMotion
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
				creationPopoverButton(c, agentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf, Key: "creation-setup-tc-btn",
					Label: setupBtn, Primary: true, DisableMotion: disableMotion,
					OnClick: func() {
						if sourceOnly {
							a.setupCreationSource()
						} else {
							a.setupCreationToolchain()
						}
					},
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

}

func (a *app) renderCreationPopoverActionsAndLogs(c *ui.Context, pc *creationPopoverRenderCtx) {
	t, p, tones, surf, tx := pc.t, pc.p, pc.tones, pc.surf, pc.tx
	hdrLayout, st, se, now := pc.hdrLayout, pc.st, pc.se, pc.now
	errText, disableMotion := pc.errText, pc.disableMotion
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
					kit.DrawHD2DShockwaveBurst(pt, r.X+r.W*0.76, r.Y+r.H*0.5, float32(raw), scale, t.Dark, p)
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
					creationPopoverButton(c, agentReqButtonOpts{
						Palette: p, Tones: tones, Surface: surf, Key: "creation-copy-logs",
						Label: copyLabel, DisableMotion: disableMotion,
						OnClick: func() {
							services.WriteClipboard(copyPayload)
							se.copiedLogUntil = now.Add(1800 * time.Millisecond)
						},
					})
				}
				if hasLogs {
					logLabel := tx.CreationShowLogs()
					if a.creation.bannerLogExpanded {
						logLabel = tx.CreationHideLogs()
					}
					creationPopoverButton(c, agentReqButtonOpts{
						Palette: p, Tones: tones, Surface: surf, Key: "creation-toggle-logs",
						Label: logLabel, DisableMotion: disableMotion,
						OnClick: func() {
							a.creation.bannerLogExpanded = !a.creation.bannerLogExpanded
						},
					})
				}
				if showPopoverBuild {
					creationPopoverButton(c, agentReqButtonOpts{
						Palette: p, Tones: tones, Surface: surf, Key: "creation-build-btn",
						Label: tx.CreationBuildAction(), Disabled: st.BuildRunning || a.creation.applying, DisableMotion: disableMotion,
						OnClick: func() {
							if !disableMotion {
								a.creation.ritualBurstAt = c.Now()
							}
							a.triggerCreationBuild("", "")
						},
					})
				}
				if showPopoverApply {
					applyLabel := tx.CreationApplyHotSwap()
					if st.PendingServerChanged {
						applyLabel = tx.CreationApplyWithServerRestart()
					}
					creationPopoverButton(c, agentReqButtonOpts{
						Palette: p, Tones: tones, Surface: surf, Key: "creation-apply-btn",
						Label: applyLabel, Primary: true, Disabled: st.BuildRunning || a.creation.applying, DisableMotion: disableMotion,
						OnClick: func() {
							if !disableMotion {
								a.creation.ritualBurstAt = c.Now()
							}
							a.applyPendingCreationBuild()
						},
					})
				}
			})
		})
	}

	if st.PendingReady && st.LastReceipt != nil && !st.BuildRunning && !a.creation.applying {
		a.renderCreationPendingSaveRow(c, pc)
	}

	if a.creation.bannerLogExpanded && hasLogs {
		ui.Box(c.Key("creation-build-log")).FillWidth().Radius(8).
			Background(p.Canvas).Border(1, p.Border).Clip().Children(func() {
			ui.Scroll(c.Key("creation-build-log-scroll")).FillWidth().MaxHeight(220).Padding(8, 10).Children(func() {
				ui.Column(c.Key("creation-build-log-content")).FillWidth().Selectable().Children(func() {
					ui.Text(c, pathfmt.ShortenHomeInText(strings.TrimSpace(st.BuildLog))).
						Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Secondary)
				})
			})
		})
	}

	if len(st.Versions) > 0 {
		a.renderCreationPopoverCollectionsSection(c, pc)
	}
}
