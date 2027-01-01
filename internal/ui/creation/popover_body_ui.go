package creation

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type creationPopoverRenderCtx struct {
	t             *ui.Theme
	p             kit.Palette
	secondaryTone s.Color
	tertiaryTone  s.Color
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	blockID       string
	popoverOpen   *bool
	hdrLayout     func() kit.CreationHeader
	st            func() kongproto.StatusSnapshot
	now           func() time.Time
	errText       func() string
	setupPrompt   func() string
	setupBtn      func() string
	srcPct        func() int
	tcPct         func() int
	buildPct      func() int
	sourceOnly    func() bool
	disableMotion bool
}

func (u *Controller) renderPopoverBody(pc *creationPopoverRenderCtx) {
	u.renderPopoverHeaderSection(pc)
	u.renderPopoverProgressSection(pc)
	u.renderPopoverActionsAndLogs(pc)
}

func (u *Controller) renderPopoverHeaderSection(pc *creationPopoverRenderCtx) {
	t, p, secondaryTone, tertiaryTone, surf, tx := pc.t, pc.p, pc.secondaryTone, pc.tertiaryTone, pc.surf, pc.tx
	blockID, hdrLayout := pc.blockID, pc.hdrLayout
	st := pc.st
	errText := pc.errText
	disableMotion := pc.disableMotion
	ui.Row().Key("creation-popover-head-"+blockID).Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		ui.Column().Style(s.Gap(2), s.Shrink(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.CreationIcon.StandardView(p.Accent).Style(s.NoShrink(true))
				ui.Text(tx.CreationBannerTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				live.View(func() {
					creationBadge(p, "info", live.Read(func() string { return creationSlotLabel(tx, st()) }))
				})
				live.Show(func() bool { return st().ToolchainReady }, func() {
					creationBadge(p, "done", tx.CreationToolchainReadyBadge())
				})
			})
			ui.Text(tx.CreationBannerDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(secondaryTone))
		})
		ui.Row().Style(s.Wrap(true), s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			live.Show(func() bool { return st().ActiveVersionID != "" }, func() {
				creationHeaderActionButton(creationHeaderBtnOpts{
					p: p, surf: surf, key: "creation-pop-rename-active",
					label: live.Just(tx.CreationRenameVersion()),
					onClick: func() {
						u.Modals.SavingCurrentOpen = false
						u.Modals.ConfirmDeleteVersionID = ""
						u.Modals.RenamingVersionID = st().ActiveVersionID
						u.Modals.RenamingDraft = st().ActiveVersionName
						u.Modals.RenamingFocus = true
					},
				})
			}, func() {
				live.Show(func() bool { return st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory }, func() {
					creationHeaderActionButton(creationHeaderBtnOpts{
						p: p, surf: surf, key: "creation-pop-save-active",
						label: live.Just(tx.CreationSaveVersionBtn()),
						onClick: func() {
							u.Modals.RenamingVersionID = ""
							u.Modals.SavingCurrentOpen = true
							u.Modals.SavingCurrentSlot = st().ActiveSlot
							u.Modals.SavingCurrentDraft = ""
							u.Modals.SavingCurrentFocus = true
						},
					})
				})
			})
			live.Show(func() bool { return !hdrLayout().ShowInlineTimeline }, func() {
				u.host.RenderPopoverActionButton(PopoverButtonOpts{
					Palette: p, Key: "creation-open-workshop-btn",
					Label: live.Just(tx.CreationOpenWorkshop()), DisableMotion: disableMotion,
					OnClick: func() {
						*pc.popoverOpen = false
						u.OpenWorkshop()
					},
				})
			})
			live.Show(func() bool { return st().ActiveSlot != "" && st().ActiveSlot != kongproto.SlotFactory }, func() {
				u.host.RenderPopoverActionButton(PopoverButtonOpts{
					Palette: p, Key: "creation-revert-btn",
					Label: live.Just(tx.CreationRevertFactory()), Disabled: live.Of(func() bool { return u.Applying }), DisableMotion: disableMotion,
					OnClick: func() { u.RevertToFactory() },
				})
			})
		})
	})

	live.Show(func() bool { return u.Modals.SavingCurrentOpen }, func() {
		renderCreationVersionNameInputRow(creationVersionNameRowOpts{
			t: t, p: p, tertiaryTone: tertiaryTone, surf: surf, host: u.host,
			key:          "creation-pop-save-active-row",
			draft:        &u.Modals.SavingCurrentDraft,
			handle:       &u.Modals.SavingNameHandle,
			focusPending: &u.Modals.SavingCurrentFocus,
			placeholder:  tx.CreationVersionNamePlaceholder(),
			saveLabel:    tx.CreationSaveConfirm(),
			cancelLabel:  tx.CreationCancel(),
			onSave: func() {
				u.saveVersion(u.Modals.SavingCurrentSlot, u.Modals.SavingCurrentDraft, false)
			},
			onCancel: func() {
				u.Modals.SavingCurrentOpen = false
				u.Modals.SavingCurrentDraft = ""
				u.Modals.SavingCurrentSlot = ""
			},
		})
	})

	live.Show(func() bool { return st().RepoReady }, func() {
		canResetToFactory := live.Of(func() bool { return st().WorkingVersionID != "" || st().WorktreeDirty })
		ui.Row().Key("creation-pop-working-base").Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(8), s.Background(t.Text.Alpha(0.04)), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinWidth(0)).Children(func() {
			ui.Text(live.Of(func() string { return creationWorkingBaseText(tx, st()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(secondaryTone), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			live.Show(canResetToFactory, func() {
				creationHeaderActionButton(creationHeaderBtnOpts{
					p: p, surf: surf, key: "creation-pop-dev-factory",
					label: live.Just(tx.CreationDevelopFromFactory()), disabled: live.Of(func() bool { return st().BuildRunning || u.Applying }),
					onClick: func() {
						*pc.popoverOpen = false
						u.developFromVersion(kongproto.SlotFactory)
					},
				})
			})
		})
	})

	live.Show(func() bool { return st().UpgradeFallbackReason != "" }, func() {
		live.View(func() {
			u.host.RenderNoticeBanner(p, "creation-upgrade-fallback", "warning", live.Read(func() string { return tx.CreationFallbackNotice(st().UpgradeFallbackReason) }))
		})
	})
	live.Show(func() bool { return errText() != "" }, func() {
		live.View(func() {
			u.host.RenderNoticeBanner(p, "creation-popover-error", "error", live.Read(errText))
		})
	})

	live.Show(func() bool { return st().NeedsAdaptationCount > 0 || st().UpgradedFromSlot != "" }, func() {
		ui.Row().Key("creation-upgrade-banner").Style(s.Width(s.Fill), s.Wrap(true), s.Padding(8, 10), s.Gap(8), s.Radius(8), s.Background(p.AccentContainer), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(0.30)), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			msg := live.Of(func() string {
				if st().NeedsAdaptationCount > 0 {
					return tx.CreationUpgradeBannerTitle(st().NeedsAdaptationCount)
				}
				return tx.CreationUpgradeBannerClean()
			})
			ui.Text(msg).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0))
			live.From(func() string { return firstNeedsAdaptFeatureID(st().Features) }, func(firstID string) {
				if firstID != "" {
					u.host.RenderPopoverActionButton(PopoverButtonOpts{
						Palette: p, Key: "creation-adapt-first-btn",
						Label: live.Just(tx.CreationAdaptWithAI()), DisableMotion: disableMotion,
						OnClick: func() {
							*pc.popoverOpen = false
							u.adaptMigration(firstID, false)
						},
					})
				}
			})
		})
	})
}

func (u *Controller) renderPopoverProgressSection(pc *creationPopoverRenderCtx) {
	p, secondaryTone, tx := pc.p, pc.secondaryTone, pc.tx
	hdrLayout := pc.hdrLayout
	st := pc.st
	setupPrompt := pc.setupPrompt
	setupBtn := pc.setupBtn
	srcPct := pc.srcPct
	tcPct := pc.tcPct
	buildPct := pc.buildPct
	sourceOnly := pc.sourceOnly
	disableMotion := pc.disableMotion
	live.Show(func() bool { return st().SourceInstalling }, func() {
		ui.Column().Key("creation-src-progress").Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(live.Of(func() string { return tx.CreationDownloadingSource(st().SourceStage, srcPct()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text))
			creationProgressBar(p, func() float64 { return st().SourceProgress }, disableMotion)
		})
	}, func() {
		live.Show(func() bool { return st().ToolchainInstalling }, func() {
			ui.Column().Key("creation-tc-progress").Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text(live.Of(func() string { return tx.CreationToolchainInstalling(st().ToolchainStage, tcPct()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text))
				creationProgressBar(p, func() float64 { return st().ToolchainProgress }, disableMotion)
			})
		}, func() {
			live.Show(func() bool { return setupPrompt() != "" }, func() {
				ui.Row().Key("creation-tc-setup").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
					ui.Text(setupPrompt).Style(s.FontSize(kit.FontLabel), s.TextColor(secondaryTone), s.Grow(1), s.MinWidth(0))
					live.Show(func() bool { return !hdrLayout().ShowInlineSecondary }, func() {
						u.host.RenderPopoverActionButton(PopoverButtonOpts{
							Palette: p, Key: "creation-setup-tc-btn",
							Label: setupBtn, Primary: true, DisableMotion: disableMotion,
							OnClick: func() {
								if sourceOnly() {
									u.SetupSource()
								} else {
									u.SetupToolchain()
								}
							},
						})
					})
				})
			})
		})
	})

	live.Show(func() bool { return u.Applying || st().BuildRunning }, func() {
		prog := live.Of(func() float64 {
			prog := st().BuildProgress
			if u.Applying {
				if prog < 0.96 {
					prog = 0.96
				}
			}
			return prog
		})
		stageLine := live.Of(func() string {
			stageLine := tx.CreationApplying()
			if u.Applying {
			} else {
				stageLine = tx.CreationBuildRunning(creationBuildStageLabel(tx, st().BuildStage))
			}
			return stageLine
		})
		ui.Column().Key("creation-build-progress").Style(s.Width(s.Fill), s.Gap(5), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				ui.Text(stageLine).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				live.Show(func() bool { return st().BuildRunning && buildPct() > 0 }, func() {
					ui.Text(live.Of(func() string { return strconv.Itoa(buildPct()) + "%" })).
						Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.NoShrink(true))
				})
			})
			creationProgressBar(p, prog, disableMotion)
			live.Show(func() bool { return st().BuildRunning && strings.TrimSpace(st().BuildDetail) != "" }, func() {
				ui.Text(live.Of(func() string { return strings.TrimSpace(st().BuildDetail) })).
					Style(live.Style(func() s.Attr { return s.Font(u.host.MonoFontFamily()) }), live.Style(func() s.Attr { return s.FontSize(u.host.ScaledCardMonoFont(kit.FontCaption)) }), s.TextColor(secondaryTone), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	})
}

func (u *Controller) renderPopoverActionsAndLogs(pc *creationPopoverRenderCtx) {
	c := ui.Current()
	p, secondaryTone, tx := pc.p, pc.secondaryTone, pc.tx
	hdrLayout := pc.hdrLayout
	st := pc.st
	now := pc.now
	errText := pc.errText
	disableMotion := pc.disableMotion
	statusText := live.Of(func() string {
		if st().PendingReady && st().LastReceipt != nil && !st().BuildRunning && !u.Applying {
			return tx.CreationBuildPendingReady(shortCreationBuildID(st().LastReceipt.BuildID))
		}
		return ""
	})
	statusColor := live.Of(func() s.Color {
		if st().PendingReady && st().LastReceipt != nil && !st().BuildRunning && !u.Applying {
			return p.Text
		}
		return p.Accent
	})
	hasLogs := live.Of(func() bool { return strings.TrimSpace(st().BuildLog) != "" })
	copyPayload := live.Of(func() string { return formatClipboardLog(st().BuildLog, errText()) })
	hasCopyable := live.Of(func() bool { return copyPayload() != "" })
	logCopied := live.Of(func() bool { return now().Before(u.CopiedLogUntil) })
	live.Sync(func() {
		if logCopied() {
			live.Again(u.CopiedLogUntil.Sub(now()))
		}
	})
	showPopoverBuild := live.Of(func() bool {
		return !hdrLayout().ShowInlineSecondary && st().ToolchainReady && st().RepoReady && !st().SourceUpdateNeeded
	})
	showPopoverApply := live.Of(func() bool { return !hdrLayout().ShowInlineActions && st().PendingReady })
	live.Show(func() bool {
		return statusText() != "" || hasLogs() || hasCopyable() || showPopoverBuild() || showPopoverApply()
	}, func() {
		popActionsRow := ui.Row().Key("creation-actions").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.MinWidth(0))
		u.showBurst(popActionsRow, 0.76, p)
		popActionsRow.Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				live.Show(func() bool { return statusText() != "" }, func() {
					ui.Text(statusText).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(statusColor))
				})
			})
			ui.Row().Style(s.Wrap(true), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				live.Show(hasCopyable, func() {
					copyLabel := live.Of(func() string {
						if logCopied() {
							return tx.CreationLogsCopied()
						}
						return tx.CreationCopyLogs()
					})
					u.host.RenderPopoverActionButton(PopoverButtonOpts{
						Palette: p, Key: "creation-copy-logs",
						Label: copyLabel, DisableMotion: disableMotion,
						OnClick: func() {
							c.WriteClipboard(copyPayload())
							u.CopiedLogUntil = now().Add(1800 * time.Millisecond)
						},
					})
				})
				live.Show(hasLogs, func() {
					logLabel := live.Of(func() string {
						if u.BannerLogExpanded {
							return tx.CreationHideLogs()
						}
						return tx.CreationShowLogs()
					})
					u.host.RenderPopoverActionButton(PopoverButtonOpts{
						Palette: p, Key: "creation-toggle-logs",
						Label: logLabel, DisableMotion: disableMotion,
						OnClick: func() {
							u.BannerLogExpanded = !u.BannerLogExpanded
						},
					})
				})
				live.Show(showPopoverBuild, func() {
					u.host.RenderPopoverActionButton(PopoverButtonOpts{
						Palette: p, Key: "creation-build-btn",
						Label: live.Just(tx.CreationBuildAction()), Disabled: live.Of(func() bool { return st().BuildRunning || u.Applying }), DisableMotion: disableMotion,
						OnClick: func() {
							u.startsBurst()
							u.TriggerBuild("", "")
						},
					})
				})
				live.Show(showPopoverApply, func() {
					applyLabel := live.Of(func() string {
						if st().PendingServerChanged {
							return tx.CreationApplyWithServerRestart()
						}
						return tx.CreationApplyHotSwap()
					})
					u.host.RenderPopoverActionButton(PopoverButtonOpts{
						Palette: p, Key: "creation-apply-btn",
						Label: applyLabel, Primary: true, Disabled: live.Of(func() bool { return st().BuildRunning || u.Applying }), DisableMotion: disableMotion,
						OnClick: func() {
							u.startsBurst()
							u.applyPendingBuild()
						},
					})
				})
			})
		})
	})

	live.Show(func() bool { return st().PendingReady && st().LastReceipt != nil && !st().BuildRunning && !u.Applying }, func() {
		u.renderPendingSaveRow(pc)
	})

	live.Show(func() bool { return u.BannerLogExpanded && hasLogs() }, func() {
		ui.Box().Key("creation-build-log").Style(s.Width(s.Fill), s.Radius(8), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(func() {
			ui.ScrollView().Key("creation-build-log-scroll").Style(s.Width(s.Fill), s.MaxHeight(220), s.Padding(8, 10)).Children(func() {
				ui.Column().Key("creation-build-log-content").Style(s.Width(s.Fill)).Selectable().Children(func() {
					ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(strings.TrimSpace(st().BuildLog)) })).
						Style(live.Style(func() s.Attr { return s.Font(u.host.MonoFontFamily()) }), live.Style(func() s.Attr { return s.FontSize(u.host.ScaledCardMonoFont(kit.FontCaption)) }), s.TextColor(secondaryTone))
				})
			})
		})
	})

	live.Show(func() bool { return len(st().Versions) > 0 }, func() {
		u.renderPopoverCollectionsSection(pc)
	})
}
