package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type mobileCapturePromptDragKey struct{}

type mobileCapturePromptDragState struct {
	offset   ui.Point
	prevOpen bool
}

func (a *app) renderMobileCapturePromptOverlay(c *ui.Context, p kit.Palette) {
	f := &a.subsystems.feedback
	drag := ui.Local(c.Root(), mobileCapturePromptDragKey{}, func() mobileCapturePromptDragState {
		return mobileCapturePromptDragState{}
	})
	if !f.capture.capturePromptVisible || f.open || a.isDesktopPlatform() {
		drag.offset = ui.Point{}
		drag.prevOpen = false
		return
	}
	now := c.Now()
	if !f.capture.capturePromptExpiresAt.IsZero() {
		if !now.Before(f.capture.capturePromptExpiresAt) {
			f.capture.capturePromptVisible = false
			f.capture.capturePromptExpiresAt = time.Time{}
			drag.offset = ui.Point{}
			drag.prevOpen = false
			return
		}
		c.After(f.capture.capturePromptExpiresAt.Sub(now))
	}

	tx := a.tx(c)
	t := c.Theme()
	disableMotion := a.pillMotionDisabled(c) || c.Instant()
	safeTop, safeRight, _, safeLeft := c.SafeArea()
	winW, _ := c.Size()
	availW := max(float32(280), winW-safeLeft-safeRight-24)
	pillW := min(availW, float32(392))
	pillLeft := safeLeft + (winW-safeLeft-safeRight-pillW)/2
	pillTop := safeTop + 8

	isRecording := f.capture.captureTrigger == "screen_recording"
	title := tx.FeedbackCaptureScreenshotTitle()
	badgeIcon := kit.FileImageIcon
	badgeTint := p.Accent
	if isRecording {
		title = tx.FeedbackCaptureRecordingTitle()
		badgeIcon = kit.FileVideoIcon
		badgeTint = p.Danger
	}

	const pillH = float32(52)
	const pillRadius = pillH / 2
	const dismissThreshold = float32(-22)

	ui.Overlay(c, func() {
		pill := ui.Row(c.Key("mobile-capture-prompt-card")).
			Absolute().Left(pillLeft).Top(pillTop).ZIndex(1000).
			Width(pillW).MinHeight(pillH).Padding(8, 10, 8, 9).Gap(9).
			AlignItems(ui.Center)
		kit.ApplyMobileFloatingPillGlass(c, pill, kit.MobileFloatingPillOpts{
			Palette:       p,
			Radius:        pillRadius,
			Interactive:   true,
			Desktop:       a.isDesktopPlatform(),
			GlassMaterial: a.material == 0,
		})
		kit.ApplyHD2DCrystalRim(pill, t.Dark, c.Preferences().HighContrast, p, pillRadius, 0.35)

		if !drag.prevOpen {
			drag.prevOpen = true
			drag.offset = ui.Point{}
			if !disableMotion {
				pill.Jump("capture-prompt-enter-y", -18)
			} else {
				pill.Jump("capture-prompt-enter-y", 0)
			}
		}
		enterY := float32(0)
		if !disableMotion {
			enterY = pill.AnimateTo("capture-prompt-enter-y", 0, ui.Animation{
				Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.10, Precision: 0.25},
			})
		}
		if enterY < -0.5 || enterY > 0.5 {
			pill.Translate(0, enterY)
		}

		pill.Draggable(&drag.offset, ui.DraggableOptions{
			Axis:      ui.Vertical,
			Bounds:    &ui.Rect{Y: -72, H: 80},
			Animation: a.gestureSheetAnim(c),
			Snap: func(pt ui.Point) ui.Point {
				if pt.Y <= dismissThreshold {
					return ui.Point{Y: -72}
				}
				return ui.Point{}
			},
		})
		shown := pill.DragOffset()
		if !pill.Dragging() && drag.offset.Y <= dismissThreshold &&
			(disableMotion || !pill.Transitioning() || shown.Y <= -60) {
			drag.offset = ui.Point{}
			drag.prevOpen = false
			pill.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
			a.touchHapticLight(c)
			a.dismissCapturePrompt(now)
			return
		}
		if !disableMotion && drag.offset.Y > dismissThreshold {
			pill.Transition(ui.ElementTransition{
				ExitDuration: 145 * time.Millisecond,
				ExitEase:     kit.MotionEaseOut,
				Exit:         &ui.Motion{Y: -20, Opacity: 0},
			})
		}
		if shown.Y < -1 {
			fade := max(float32(0.15), 1+shown.Y/72)
			pill.Opacity(fade)
		}

		pill.Children(func() {
			// Circular icon emblem signaling screenshot vs screen recording.
			ui.Box(c).Size(34, 34).Radius(17).Center().Shrink(0).
				Background(badgeTint.Alpha(0.13)).Border(0.5, badgeTint.Alpha(0.24)).Children(func() {
				badgeIcon.StandardView(c, badgeTint)
			})

			// Compact two-line title + subtitle with single-line ellipsis so height stays sleek.
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FeedbackCapturePromptDesc()).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
			})

			// Primary capsule CTA + subtle circular close button.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				reportBtn := ui.ButtonBase(c.Key("mobile-capture-report")).
					Height(32).Padding(0, 12).Radius(16).Center().Shrink(0).
					Background(p.Accent).
					InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28)).
					Label(tx.FeedbackCaptureReportAction())
				if reportBtn.Pressed() {
					reportBtn.Background(p.Accent.Alpha(0.84))
				}
				kit.ApplyTouchPressScale(c, reportBtn, 0.95, disableMotion)
				reportBtn.Children(func() {
					ui.Text(c, tx.FeedbackCaptureReportAction()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				})
				reportBtn.OnClick(func() {
					a.touchHapticMedium(c)
					a.openFeedbackFromCapturePrompt()
				})

				dismissBg := p.Text.Alpha(0.06)
				if t.Dark {
					dismissBg = ui.RGBA(255, 255, 255, 0.09)
				}
				dismissBtn := ui.ButtonBase(c.Key("mobile-capture-dismiss")).
					Size(28, 28).Radius(14).Center().Shrink(0).
					Background(dismissBg).
					Label(tx.FeedbackCrashBannerDismiss()).Tooltip(tx.FeedbackCrashBannerDismiss())
				if dismissBtn.Pressed() {
					dismissBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, dismissBtn, 0.92, disableMotion)
				dismissBtn.Children(func() {
					kit.CloseIcon.StandardView(c, p.Muted)
				})
				dismissBtn.OnClick(func() {
					a.touchHapticLight(c)
					a.dismissCapturePrompt(now)
				})
			})
		})
	})
}

func (a *app) renderPendingCrashBanner(c *ui.Context, p kit.Palette) {
	f := &a.subsystems.feedback
	if !f.capture.crashBannerVisible || f.capture.pendingCrash == nil {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	warnBg := p.Warning.Alpha(.11)
	warnBorder := p.Warning.Alpha(.34)
	if t.Dark {
		warnBg = p.Warning.Alpha(.15)
		warnBorder = p.Warning.Alpha(.42)
	}
	ui.Column(c.Key("feedback-crash-banner")).FillWidth().Padding(10, 14).Gap(8).Radius(11).
		Background(warnBg).Border(1, warnBorder).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, tx.FeedbackCrashDetectedTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.FeedbackCrashDetectedDetail()).FontSize(11.5).TextColor(p.Muted)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.SettingsPrimaryButton(c, "feedback-crash-banner-report", p, tx.FeedbackCrashBannerReport()).
				OnClick(func() {
					a.openFeedbackDialog(true, true)
				})
			kit.SettingsButton(c, "feedback-crash-banner-dismiss", p, tx.FeedbackCrashBannerDismiss()).
				OnClick(func() {
					a.dismissPendingCrashReport()
				})
		})
	})
	kit.SettingsCardGap(c)
}

func (a *app) renderFeedbackOverlay(c *ui.Context, p kit.Palette, inSettingsWindow bool) {
	f := &a.subsystems.feedback
	if !f.open {
		return
	}
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed()
	if bothOpen && f.openInSettings != inSettingsWindow {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	services := c.Services()

	dismiss := func() {
		if !f.sending {
			a.closeFeedbackDialog()
		}
	}

	dialog := ui.DialogBase(c.Key("feedback-report-dialog"), &f.open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 490)
		panel.Column().Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 14, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "feedback-report-dialog", sheet: sheet, open: &f.open, onDismiss: dismiss, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		if files := panel.DroppedFiles(); len(files) > 0 && !f.sending {
			a.addFeedbackAttachments(files...)
		}

		title := tx.FeedbackDialogTitle()
		if f.kind == feedbackKindCrash {
			title = tx.FeedbackDialogCrashTitle()
		}

		panel.Children(func() {
			if !a.media().HasOpenModal() {
				c.OnShortcut(0, ui.KeyEscape, dismiss)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(15.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
				kit.SettingsHeaderActionButton(c, "feedback-close", p, tx.ServerCancel()).
					Disabled(f.sending).OnClick(dismiss)
			})

			a.renderFeedbackFormScrollBody(c, p, cardColor, searchBg, bodyMaxH)

			if errText := a.feedbackErrorText(tx); errText != "" {
				ui.Box(c.Key("feedback-err-banner")).FillWidth().Padding(8, 10).Radius(8).Shrink(0).
					Background(p.Danger.Alpha(.12)).Border(1, p.Danger.Alpha(.34)).Children(func() {
					ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Selectable()
				})
			}

			sendLabel := tx.FeedbackSendAction()
			if f.sending {
				if f.uploadTotal > 0 && f.uploadIndex > 0 {
					sendLabel = tx.FeedbackUploadingActionFmt(strconv.Itoa(f.uploadIndex), strconv.Itoa(f.uploadTotal))
				} else {
					sendLabel = tx.FeedbackSendingAction()
				}
			}
			btnH := a.touchControlSize(c, 32)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.SettingsButton(c, "feedback-copy", p, tx.FeedbackCopyAction()).
					MinHeight(btnH).
					OnClick(func() {
						services.WriteClipboard(a.formatFeedbackClipboardText())
						a.pushFeedbackToast(tx.FeedbackCopiedToast())
					})
				ui.Box(c).Grow(1)
				kit.SettingsPrimaryButton(c, "feedback-send", p, sendLabel).
					MinHeight(btnH).
					Disabled(f.sending).
					OnClick(func() {
						a.submitFeedbackReportAsync()
					})
			})
		})
	})
	if dialog.Dismissed() && !f.sending && !a.media().HasOpenModal() {
		a.closeFeedbackDialog()
	}
}

func (a *app) renderFeedbackFormScrollBody(c *ui.Context, p kit.Palette, cardColor, searchBg ui.Color, bodyMaxH float32) {
	f := &a.subsystems.feedback
	tx := a.tx(c)
	t := c.Theme()
	services := c.Services()
	fieldBg := searchBg
	fieldBorder := t.Text.Alpha(.18)
	if !t.Dark {
		fieldBg = cardColor.Mix(t.Text, .028)
		fieldBorder = t.Text.Alpha(.20)
	}
	ui.Scroll(c.Key("feedback-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
		ui.Column(c).FillWidth().Gap(12).Selectable().Children(func() {
			kit.SettingsSegmented(c, "feedback-kind-seg", kit.MotionMode(a.motion), &f.kind,
				tx.FeedbackKindFeedback(), tx.FeedbackKindBug(), tx.FeedbackKindCrash()).
				FillWidth().
				OnChange(func() {
					f.errKind = ""
					f.errDetail = ""
					if f.kind == feedbackKindCrash && f.capture.pendingCrash != nil {
						f.includeCrashTrace = true
					}
				})

			placeholder := tx.FeedbackMessagePlaceholder()
			if f.kind == feedbackKindCrash {
				placeholder = tx.FeedbackCrashPlaceholder()
			}
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.FeedbackMessageLabel()).FontSize(12).FontWeight(500).TextColor(p.Muted)
				msgBox := ui.Box(c.Key("feedback-msg-box")).FillWidth().Padding(8, 10).Radius(9).
					Background(fieldBg).Border(1, fieldBorder)
				msgBox.Children(func() {
					in := ui.TextAreaBase(c.Key("feedback-msg-in"), &f.message).
						FillWidth().MinWidth(0).Lines(3, 6).
						FontSize(13).TextColor(p.Text).
						Placeholder(placeholder).PlaceholderColor(p.Muted).
						Label(tx.FeedbackMessageLabel())
					if in.Focused() {
						msgBox.Border(1.25, t.Accent.Alpha(.65))
					}
					in.OnChange(func() {
						if f.errKind == "message_required" {
							f.errKind = ""
						}
					})
					in.OnPaste(func(text string) bool {
						if f.sending {
							return false
						}
						d := services.ReadClipboardData(transfer.PNG, transfer.FileList)
						if files, err := d.Files(); err == nil && len(files) > 0 {
							if a.addFeedbackAttachments(files...) > 0 {
								return strings.TrimSpace(text) == ""
							}
						}
						if pngBytes, err := d.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
							return a.addFeedbackPastedImage(pngBytes)
						}
						return false
					})
				})
			})

			a.renderFeedbackAttachmentsSection(c, p, cardColor, fieldBg)

			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.FeedbackContactLabel()).FontSize(12).FontWeight(500).TextColor(p.Muted)
				kit.SettingsTextField(c, "feedback-contact-in", &f.contact,
					tx.FeedbackContactLabel(), tx.FeedbackContactPlaceholder(), 0).FillWidth()
			})

			ui.Column(c).FillWidth().Gap(8).Padding(10, 12).Radius(10).
				Background(cardColor).Border(1, t.Text.Alpha(.08)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.FeedbackIncludeDiagnostics()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
						ui.Text(c, tx.FeedbackIncludeDiagnosticsDesc()).FontSize(11).TextColor(p.Muted)
					})
					kit.SettingsSwitchKeyed(c.Key("feedback-include-diag"), &f.includeDiagnostics).
						Label(tx.FeedbackIncludeDiagnostics())
				})
				if f.capture.pendingCrash != nil {
					kit.SettingsRule(c, p)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.FeedbackIncludeCrashTrace()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
							ui.Text(c, tx.FeedbackIncludeCrashTraceFmt(
								f.capture.pendingCrash.Source,
								formatDiagnosticSize(f.capture.pendingCrash.SizeBytes),
							)).FontSize(11).TextColor(p.Muted)
						})
						kit.SettingsSwitchKeyed(c.Key("feedback-include-crash"), &f.includeCrashTrace).
							Label(tx.FeedbackIncludeCrashTrace())
					})
				}
			})

			ui.Text(c, tx.FeedbackPrivacyNote()).FontSize(11).TextColor(p.Muted)
		})
	})
}

func feedbackAttachmentIcon(mimeType string) kit.IconRef {
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return kit.FileImageIcon
	case strings.HasPrefix(mimeType, "video/"):
		return kit.FileVideoIcon
	case mimeType == "application/pdf":
		return kit.FilePDFIcon
	default:
		return kit.FileDocIcon
	}
}

func (a *app) renderFeedbackAttachmentsSection(c *ui.Context, p kit.Palette, cardColor, chipBg ui.Color) {
	f := &a.subsystems.feedback
	tx := a.tx(c)
	t := c.Theme()
	touch := a.useTouchUI(c)

	ui.Column(c.Key("feedback-attachments-card")).FillWidth().Gap(8).Padding(10, 12).Radius(10).
		Background(cardColor).Border(1, t.Text.Alpha(.08)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, tx.FeedbackAttachmentsLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
				if len(f.attachments) > 0 {
					ui.Box(c).Padding(2, 6).Radius(999).Background(p.Accent.Alpha(.14)).Children(func() {
						ui.Text(c, strconv.Itoa(len(f.attachments))).
							FontSize(10.5).FontWeight(600).TextColor(p.Accent)
					})
				}
			})

			addH := float32(28)
			if touch {
				addH = 34
			}
			addBtn := ui.ButtonBase(c.Key("feedback-add-attachments")).
				Height(addH).Padding(0, 10).Radius(8).Gap(5).AlignItems(ui.Center).Shrink(0).
				Background(chipBg).Border(1, t.Text.Alpha(.14)).
				Label(tx.FeedbackAddAttachmentsAction()).
				Disabled(f.sending)
			if !f.sending {
				if addBtn.Pressed() {
					addBtn.Background(p.Pressed)
				} else if addBtn.Hovered() {
					addBtn.Background(t.Text.Alpha(.07))
				}
			}
			addBtn.Children(func() {
				icCol := p.Accent
				txtCol := p.Text
				if f.sending {
					icCol = p.Muted
					txtCol = p.Muted
				}
				agentPaperclipIcon.StandardView(c, icCol)
				ui.Text(c, tx.FeedbackAddAttachmentsAction()).FontSize(12).FontWeight(500).TextColor(txtCol)
			})
			if !f.sending {
				a.bindFeedbackAttachmentPicker(c, p, addBtn)
			}
		})

		if f.capture.capturingMedia {
			ui.Text(c, tx.FeedbackCaptureAttachingHint()).FontSize(11).TextColor(p.Accent)
		}

		if len(f.attachments) == 0 {
			if !f.capture.capturingMedia {
				ui.Text(c, tx.FeedbackAttachmentsHint()).FontSize(11).TextColor(p.Muted)
			}
			return
		}

		// Render image previews first as a crisp thumbnail grid.
		hasImages := false
		hasFiles := false
		for _, att := range f.attachments {
			if att.IsImage {
				hasImages = true
			} else {
				hasFiles = true
			}
		}

		if hasImages {
			a.renderFeedbackAttachmentThumbs(c, p, chipBg, touch)
		}

		if hasFiles {
			chipH := float32(30)
			rmSize := float32(18)
			if touch {
				chipH = 36
				rmSize = 24
			}
			ui.Row(c.Key("feedback-file-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				for idx, att := range f.attachments {
					if att.IsImage {
						continue
					}
					removeIdx := idx
					ic := feedbackAttachmentIcon(att.MimeType)
					ui.Row(c.Key("feedback-att-file-"+att.ID)).
						Height(chipH).Padding(0, 5, 0, 8).Radius(8).Gap(6).AlignItems(ui.Center).
						Background(chipBg).Border(1, t.Text.Alpha(.12)).Children(func() {
						ic.StandardView(c, p.Muted)
						ui.Text(c, att.Name).FontSize(11.5).FontWeight(500).TextColor(p.Text).
							MaxWidth(156).SingleLine().Ellipsis("…")
						ui.Text(c, formatDiagnosticSize(att.SizeBytes)).FontSize(10.5).TextColor(p.Muted).Shrink(0)
						rmBtn := ui.ButtonBase(c.Key("feedback-att-rm-"+att.ID)).
							Size(rmSize, rmSize).Radius(rmSize / 2).Center().Shrink(0).
							Label(tx.FeedbackRemoveAttachmentLabelFmt(att.Name)).
							Tooltip(tx.FeedbackRemoveAttachmentLabelFmt(att.Name)).
							Disabled(f.sending)
						if rmBtn.Hovered() {
							rmBtn.Background(t.Text.Alpha(.12))
						}
						rmBtn.Children(func() {
							kit.CloseIcon.StandardView(c, p.Muted)
						})
						rmBtn.OnClick(func() {
							a.removeFeedbackAttachment(removeIdx)
						})
					})
				}
			})
		}
	})
}

func (a *app) renderFeedbackAttachmentThumbs(c *ui.Context, p kit.Palette, chipBg ui.Color, touch bool) {
	f := &a.subsystems.feedback
	tx := a.tx(c)
	t := c.Theme()
	thumbSize, badgeSize := float32(72), float32(20)
	if touch {
		thumbSize, badgeSize = 80, 24
	}
	ui.Row(c.Key("feedback-image-thumbs")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		for idx, att := range f.attachments {
			if !att.IsImage {
				continue
			}
			removeIdx := idx
			attID := att.ID
			attName := att.Name
			tip := fmt.Sprintf("%s (%s)", attName, formatDiagnosticSize(att.SizeBytes))
			ui.Box(c.Key("feedback-att-img-"+attID)).
				Size(thumbSize, thumbSize).Radius(9).Clip().Shrink(0).
				Background(chipBg).Border(1, t.Text.Alpha(.14)).Children(func() {
				previewBtn := ui.ButtonBase(c.Key("feedback-att-preview-" + attID)).
					Fill().Center().
					Label(tx.AgentPreviewFileTooltip(attName)).
					Tooltip(tip).
					Disabled(f.sending)
				previewBtn.Children(func() {
					if att.Thumb != nil {
						ui.Image(c, att.Thumb).Fill().Fit(ui.Cover)
					} else {
						kit.FileImageIcon.StandardView(c, p.Muted)
					}
				})
				previewBtn.OnClick(func() {
					a.previewFeedbackAttachment(attID)
				})

				rmBtn := ui.ButtonBase(c.Key("feedback-att-rm-"+attID)).
					Absolute().Top(3).Right(3).Size(badgeSize, badgeSize).Radius(badgeSize / 2).Center().
					Background(ui.Hex("#000000").Alpha(.66)).
					Label(tx.FeedbackRemoveAttachmentLabelFmt(attName)).
					Tooltip(tx.FeedbackRemoveAttachmentLabelFmt(attName)).
					Disabled(f.sending)
				if rmBtn.Hovered() {
					rmBtn.Background(p.Danger.Alpha(.88))
				}
				rmBtn.Children(func() {
					kit.CloseIcon.StandardView(c, ui.Hex("#FFFFFF"))
				})
				rmBtn.OnClick(func() {
					a.removeFeedbackAttachment(removeIdx)
				})

				editBtn := ui.ButtonBase(c.Key("feedback-att-edit-"+attID)).
					Absolute().Bottom(3).Right(3).Size(badgeSize, badgeSize).Radius(badgeSize / 2).Center().
					Background(ui.Hex("#000000").Alpha(.66)).
					Label(tx.AgentImageEdit() + " " + attName).
					Tooltip(tx.AgentImageEdit()).
					Disabled(f.sending)
				if editBtn.Hovered() {
					editBtn.Background(p.Accent.Alpha(.92))
				}
				editBtn.Children(func() {
					kit.WSEditIcon.StandardView(c, ui.Hex("#FFFFFF"))
				})
				editBtn.OnClick(func() {
					a.media().OpenEditorForFeedbackAttachment(attID)
				})
			})
		}
	})
}

func (a *app) feedbackErrorText(tx interface {
	FeedbackErrMessageRequired() string
	FeedbackErrNotConfigured() string
	FeedbackErrSendFailedFmt(detail string) string
	FeedbackErrTooManyAttachmentsFmt(max string) string
	FeedbackErrAttachmentTooLargeFmt(name string) string
	FeedbackErrAttachmentsTotalTooLarge() string
	FeedbackErrAttachmentReadFailedFmt(name string) string
}) string {
	switch a.subsystems.feedback.errKind {
	case "message_required":
		return tx.FeedbackErrMessageRequired()
	case "not_configured":
		return tx.FeedbackErrNotConfigured()
	case "send_failed":
		return tx.FeedbackErrSendFailedFmt(a.subsystems.feedback.errDetail)
	case "too_many_attachments":
		return tx.FeedbackErrTooManyAttachmentsFmt(a.subsystems.feedback.errDetail)
	case "attachment_too_large":
		return tx.FeedbackErrAttachmentTooLargeFmt(a.subsystems.feedback.errDetail)
	case "attachments_total_too_large":
		return tx.FeedbackErrAttachmentsTotalTooLarge()
	case "attachment_read_failed":
		return tx.FeedbackErrAttachmentReadFailedFmt(a.subsystems.feedback.errDetail)
	default:
		return ""
	}
}
