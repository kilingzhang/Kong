package shell

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type mobileCapturePromptDragKey struct{}

type mobileCapturePromptDragState struct {
	offset   ui.Point
	prevOpen bool
}

func (ctl *Controller) RenderMobileCapturePromptOverlay(c *ui.Context, p kit.Palette) {
	f := &ctl.Feedback
	drag := ui.Local(c.Root(), mobileCapturePromptDragKey{}, func() mobileCapturePromptDragState {
		return mobileCapturePromptDragState{}
	})
	if !f.Capture.CapturePromptVisible || f.Open || ctl.host.IsDesktopPlatform() {
		drag.offset = ui.Point{}
		drag.prevOpen = false
		return
	}
	now := c.Now()
	if !f.Capture.CapturePromptExpiresAt.IsZero() {
		if !now.Before(f.Capture.CapturePromptExpiresAt) {
			f.Capture.CapturePromptVisible = false
			f.Capture.CapturePromptExpiresAt = time.Time{}
			drag.offset = ui.Point{}
			drag.prevOpen = false
			return
		}
		c.After(f.Capture.CapturePromptExpiresAt.Sub(now))
	}

	tx := ctl.host.Messages(c)
	t := c.Theme()
	disableMotion := ctl.host.MotionDisabled(c) || c.Instant()
	safeTop, safeRight, _, safeLeft := c.SafeArea()
	winW, _ := c.Size()
	availW := max(float32(280), winW-safeLeft-safeRight-24)
	pillW := min(availW, float32(392))
	pillLeft := safeLeft + (winW-safeLeft-safeRight-pillW)/2
	pillTop := safeTop + 8

	isRecording := f.Capture.CaptureTrigger == "screen_recording"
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
			Desktop:       ctl.host.IsDesktopPlatform(),
			GlassMaterial: *ctl.host.MaterialPtr() == 0,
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
			Animation: ctl.host.GestureSheetAnim(c),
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
			ctl.host.TouchHapticLight(c)
			ctl.dismissCapturePrompt(now)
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
			ui.Box(c).Size(34, 34).Radius(17).Center().Shrink(0).
				Background(badgeTint.Alpha(0.13)).Border(0.5, badgeTint.Alpha(0.24)).Children(func() {
				badgeIcon.StandardView(c, badgeTint)
			})

			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FeedbackCapturePromptDesc()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Ellipsis("…")
			})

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
					ui.Text(c, tx.FeedbackCaptureReportAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
				})
				reportBtn.OnClick(func() {
					ctl.host.TouchHapticMedium(c)
					ctl.openFeedbackFromCapturePrompt()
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
					ctl.host.TouchHapticLight(c)
					ctl.dismissCapturePrompt(now)
				})
			})
		})
	})
}

func (ctl *Controller) RenderPendingCrashBanner(c *ui.Context, p kit.Palette) {
	f := &ctl.Feedback
	if !f.Capture.CrashBannerVisible || f.Capture.PendingCrash == nil {
		return
	}
	tx := ctl.host.Messages(c)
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
			ui.Text(c, tx.FeedbackCrashDetectedTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Text(c, tx.FeedbackCrashDetectedDetail()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.SettingsPrimaryButton(c, "feedback-crash-banner-report", p, tx.FeedbackCrashBannerReport()).
				OnClick(func() {
					ctl.OpenFeedbackDialog(true, true)
				})
			kit.SettingsButton(c, "feedback-crash-banner-dismiss", p, tx.FeedbackCrashBannerDismiss()).
				OnClick(func() {
					ctl.dismissPendingCrashReport()
				})
		})
	})
	kit.SettingsCardGap(c)
}

func (ctl *Controller) RenderFeedbackOverlay(c *ui.Context, p kit.Palette, inSettingsWindow bool) {
	f := &ctl.Feedback
	if !f.Open {
		return
	}
	mainWin := ctl.host.MainWindow()
	settingsWin := ctl.host.SettingsWindow()
	bothOpen := mainWin != nil && !mainWin.IsDestroyed() && settingsWin != nil && !settingsWin.IsDestroyed()
	if bothOpen && f.OpenInSettings != inSettingsWindow {
		return
	}
	tx := ctl.host.Messages(c)
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	services := c.Services()

	dismiss := func() {
		if !f.Sending {
			ctl.closeFeedbackDialog()
		}
	}

	dialog := kit.DialogBase(c.Key("feedback-report-dialog"), &f.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 490)
		panel.Column().Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		ctl.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{
			Key: "feedback-report-dialog", Sheet: sheet, Open: &f.Open, OnDismiss: dismiss, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		if files := panel.DroppedFiles(); len(files) > 0 && !f.Sending {
			ctl.AddFeedbackAttachments(files...)
		}

		title := tx.FeedbackDialogTitle()
		if f.Kind == FeedbackKindCrash {
			title = tx.FeedbackDialogCrashTitle()
		}

		panel.Children(func() {
			if !ctl.host.HasOpenMediaModal() {
				c.OnShortcut(0, ui.KeyEscape, dismiss)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0)
				kit.SettingsHeaderActionButton(c, "feedback-close", p, tx.ServerCancel()).
					Disabled(f.Sending).OnClick(dismiss)
			})

			ctl.renderFeedbackFormScrollBody(c, p, cardColor, searchBg, bodyMaxH)

			if errText := ctl.feedbackErrorText(tx); errText != "" {
				ui.Box(c.Key("feedback-err-banner")).FillWidth().Padding(8, 10).Radius(8).Shrink(0).
					Background(p.Danger.Alpha(.12)).Border(1, p.Danger.Alpha(.34)).Children(func() {
					ui.Text(c, errText).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
				})
			}

			sendLabel := tx.FeedbackSendAction()
			if f.Sending {
				if f.UploadTotal > 0 && f.UploadIndex > 0 {
					sendLabel = tx.FeedbackUploadingActionFmt(strconv.Itoa(f.UploadIndex), strconv.Itoa(f.UploadTotal))
				} else {
					sendLabel = tx.FeedbackSendingAction()
				}
			}
			btnH := ctl.host.TouchControlSize(c, 32)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.SettingsButton(c, "feedback-copy", p, tx.FeedbackCopyAction()).
					MinHeight(btnH).
					OnClick(func() {
						services.WriteClipboard(ctl.formatFeedbackClipboardText())
						ctl.pushFeedbackToast(tx.FeedbackCopiedToast())
					})
				ui.Box(c).Grow(1)
				kit.SettingsPrimaryButton(c, "feedback-send", p, sendLabel).
					MinHeight(btnH).
					Disabled(f.Sending).
					OnClick(func() {
						ctl.submitFeedbackReportAsync()
					})
			})
		})
	})
	if dialog.Dismissed() && !f.Sending && !ctl.host.HasOpenMediaModal() {
		ctl.closeFeedbackDialog()
	}
}

func (ctl *Controller) renderFeedbackFormScrollBody(c *ui.Context, p kit.Palette, cardColor, searchBg ui.Color, bodyMaxH float32) {
	f := &ctl.Feedback
	tx := ctl.host.Messages(c)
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
			kit.SettingsSegmented(c, "feedback-kind-seg", kit.MotionMode(*ctl.host.MotionPtr()), &f.Kind,
				tx.FeedbackKindFeedback(), tx.FeedbackKindBug(), tx.FeedbackKindCrash()).
				FillWidth().
				OnChange(func() {
					f.ErrKind = ""
					f.ErrDetail = ""
					if f.Kind == FeedbackKindCrash && f.Capture.PendingCrash != nil {
						f.IncludeCrashTrace = true
					}
				})

			placeholder := tx.FeedbackMessagePlaceholder()
			if f.Kind == FeedbackKindCrash {
				placeholder = tx.FeedbackCrashPlaceholder()
			}
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.FeedbackMessageLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
				msgBox := ui.Box(c.Key("feedback-msg-box")).FillWidth().Padding(8, 10).Radius(9).
					Background(fieldBg).Border(1, fieldBorder)
				msgBox.Children(func() {
					in := ui.TextAreaBase(c.Key("feedback-msg-in"), &f.Message).
						FillWidth().MinWidth(0).Lines(3, 6).
						FontSize(kit.FontBody).TextColor(p.Text).
						Placeholder(placeholder).PlaceholderColor(p.Muted).
						Label(tx.FeedbackMessageLabel())
					if in.Focused() {
						msgBox.Border(1.25, t.Accent.Alpha(.65))
					}
					in.OnChange(func() {
						if f.ErrKind == "message_required" {
							f.ErrKind = ""
						}
					})
					in.OnPaste(func(text string) bool {
						if f.Sending {
							return false
						}
						d := services.ReadClipboardData(transfer.PNG, transfer.FileList)
						if files, err := d.Files(); err == nil && len(files) > 0 {
							if ctl.AddFeedbackAttachments(files...) > 0 {
								return strings.TrimSpace(text) == ""
							}
						}
						if pngBytes, err := d.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
							return ctl.addFeedbackPastedImage(pngBytes)
						}
						return false
					})
				})
			})

			ctl.renderFeedbackAttachmentsSection(c, p, cardColor, fieldBg)

			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.FeedbackContactLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
				kit.SettingsTextField(c, "feedback-contact-in", &f.Contact,
					tx.FeedbackContactLabel(), tx.FeedbackContactPlaceholder(), 0).FillWidth()
			})

			ui.Column(c).FillWidth().Gap(8).Padding(10, 12).Radius(10).
				Background(cardColor).Border(1, t.Text.Alpha(.08)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.FeedbackIncludeDiagnostics()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
						ui.Text(c, tx.FeedbackIncludeDiagnosticsDesc()).FontSize(kit.FontCaption).TextColor(p.Muted)
					})
					kit.SettingsSwitchKeyed(c.Key("feedback-include-diag"), &f.IncludeDiagnostics).
						Label(tx.FeedbackIncludeDiagnostics())
				})
				if f.Capture.PendingCrash != nil {
					kit.SettingsRule(c, p)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, tx.FeedbackIncludeCrashTrace()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
							ui.Text(c, tx.FeedbackIncludeCrashTraceFmt(
								f.Capture.PendingCrash.Source,
								formatDiagnosticSize(f.Capture.PendingCrash.SizeBytes),
							)).FontSize(kit.FontCaption).TextColor(p.Muted)
						})
						kit.SettingsSwitchKeyed(c.Key("feedback-include-crash"), &f.IncludeCrashTrace).
							Label(tx.FeedbackIncludeCrashTrace())
					})
				}
			})

			ui.Text(c, tx.FeedbackPrivacyNote()).FontSize(kit.FontCaption).TextColor(p.Muted)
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

func (ctl *Controller) renderFeedbackAttachmentsSection(c *ui.Context, p kit.Palette, cardColor, chipBg ui.Color) {
	f := &ctl.Feedback
	tx := ctl.host.Messages(c)
	t := c.Theme()
	touch := ctl.host.UseTouchUI(c)

	ui.Column(c.Key("feedback-attachments-card")).FillWidth().Gap(8).Padding(10, 12).Radius(10).
		Background(cardColor).Border(1, t.Text.Alpha(.08)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, tx.FeedbackAttachmentsLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
				if len(f.Attachments) > 0 {
					ui.Box(c).Padding(2, 6).Radius(999).Background(p.Accent.Alpha(.14)).Children(func() {
						ui.Text(c, strconv.Itoa(len(f.Attachments))).
							FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Accent)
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
				Disabled(f.Sending)
			if !f.Sending {
				if addBtn.Pressed() {
					addBtn.Background(p.Pressed)
				} else if addBtn.Hovered() {
					addBtn.Background(t.Text.Alpha(.07))
				}
			}
			addBtn.Children(func() {
				icCol := p.Accent
				txtCol := p.Text
				if f.Sending {
					icCol = p.Muted
					txtCol = p.Muted
				}
				ctl.host.PaperclipIcon().StandardView(c, icCol)
				ui.Text(c, tx.FeedbackAddAttachmentsAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(txtCol)
			})
			if !f.Sending {
				ctl.host.BindFeedbackAttachmentPicker(c, p, addBtn)
			}
		})

		if f.Capture.CapturingMedia {
			ui.Text(c, tx.FeedbackCaptureAttachingHint()).FontSize(kit.FontCaption).TextColor(p.Accent)
		}

		if len(f.Attachments) == 0 {
			if !f.Capture.CapturingMedia {
				ui.Text(c, tx.FeedbackAttachmentsHint()).FontSize(kit.FontCaption).TextColor(p.Muted)
			}
			return
		}

		hasImages := false
		hasFiles := false
		for _, att := range f.Attachments {
			if att.IsImage {
				hasImages = true
			} else {
				hasFiles = true
			}
		}

		if hasImages {
			ctl.renderFeedbackAttachmentThumbs(c, p, chipBg, touch)
		}

		if hasFiles {
			ctl.renderFeedbackFileChips(c, p, chipBg, touch)
		}
	})
}

func (ctl *Controller) renderFeedbackFileChips(c *ui.Context, p kit.Palette, chipBg ui.Color, touch bool) {
	f := &ctl.Feedback
	tx := ctl.host.Messages(c)
	t := c.Theme()
	chipH := float32(30)
	rmSize := float32(18)
	if touch {
		chipH = 36
		rmSize = 24
	}
	ui.Row(c.Key("feedback-file-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		for idx, att := range f.Attachments {
			if att.IsImage {
				continue
			}
			removeIdx := idx
			ic := feedbackAttachmentIcon(att.MimeType)
			ui.Row(c.Key("feedback-att-file-"+att.ID)).
				Height(chipH).Padding(0, 5, 0, 8).Radius(8).Gap(6).AlignItems(ui.Center).
				Background(chipBg).Border(1, t.Text.Alpha(.12)).Children(func() {
				ic.StandardView(c, p.Muted)
				ui.Text(c, att.Name).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
					MaxWidth(156).SingleLine().Ellipsis("…")
				ui.Text(c, formatDiagnosticSize(att.SizeBytes)).FontSize(kit.FontCaption).TextColor(p.Muted).Shrink(0)
				rmBtn := ui.ButtonBase(c.Key("feedback-att-rm-"+att.ID)).
					Size(rmSize, rmSize).Radius(rmSize / 2).Center().Shrink(0).
					Label(tx.FeedbackRemoveAttachmentLabelFmt(att.Name)).
					Tooltip(tx.FeedbackRemoveAttachmentLabelFmt(att.Name)).
					Disabled(f.Sending)
				if rmBtn.Hovered() {
					rmBtn.Background(t.Text.Alpha(.12))
				}
				rmBtn.Children(func() {
					kit.CloseIcon.StandardView(c, p.Muted)
				})
				rmBtn.OnClick(func() {
					ctl.removeFeedbackAttachment(removeIdx)
				})
			})
		}
	})
}

func (ctl *Controller) renderFeedbackAttachmentThumbs(c *ui.Context, p kit.Palette, chipBg ui.Color, touch bool) {
	f := &ctl.Feedback
	tx := ctl.host.Messages(c)
	t := c.Theme()
	thumbSize, badgeSize := float32(72), float32(20)
	if touch {
		thumbSize, badgeSize = 80, 24
	}
	ui.Row(c.Key("feedback-image-thumbs")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		for idx, att := range f.Attachments {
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
					Disabled(f.Sending)
				previewBtn.Children(func() {
					if att.Thumb != nil {
						ui.Image(c, att.Thumb).Fill().Fit(ui.Cover)
					} else {
						kit.FileImageIcon.StandardView(c, p.Muted)
					}
				})
				previewBtn.OnClick(func() {
					ctl.previewFeedbackAttachment(attID)
				})

				rmBtn := ui.ButtonBase(c.Key("feedback-att-rm-"+attID)).
					Absolute().Top(3).Right(3).Size(badgeSize, badgeSize).Radius(badgeSize / 2).Center().
					Background(ui.Hex("#000000").Alpha(.66)).
					Label(tx.FeedbackRemoveAttachmentLabelFmt(attName)).
					Tooltip(tx.FeedbackRemoveAttachmentLabelFmt(attName)).
					Disabled(f.Sending)
				if rmBtn.Hovered() {
					rmBtn.Background(p.Danger.Alpha(.88))
				}
				rmBtn.Children(func() {
					kit.CloseIcon.StandardView(c, ui.Hex("#FFFFFF"))
				})
				rmBtn.OnClick(func() {
					ctl.removeFeedbackAttachment(removeIdx)
				})

				editBtn := ui.ButtonBase(c.Key("feedback-att-edit-"+attID)).
					Absolute().Bottom(3).Right(3).Size(badgeSize, badgeSize).Radius(badgeSize / 2).Center().
					Background(ui.Hex("#000000").Alpha(.66)).
					Label(tx.AgentImageEdit() + " " + attName).
					Tooltip(tx.AgentImageEdit()).
					Disabled(f.Sending)
				if editBtn.Hovered() {
					editBtn.Background(p.Accent.Alpha(.92))
				}
				editBtn.Children(func() {
					kit.WSEditIcon.StandardView(c, ui.Hex("#FFFFFF"))
				})
				editBtn.OnClick(func() {
					ctl.host.OpenFeedbackEditor(attID)
				})
			})
		}
	})
}

func (ctl *Controller) feedbackErrorText(tx locales.Messages) string {
	switch ctl.Feedback.ErrKind {
	case "message_required":
		return tx.FeedbackErrMessageRequired()
	case "not_configured":
		return tx.FeedbackErrNotConfigured()
	case "send_failed":
		return tx.FeedbackErrSendFailedFmt(ctl.Feedback.ErrDetail)
	case "too_many_attachments":
		return tx.FeedbackErrTooManyAttachmentsFmt(ctl.Feedback.ErrDetail)
	case "attachment_too_large":
		return tx.FeedbackErrAttachmentTooLargeFmt(ctl.Feedback.ErrDetail)
	case "attachments_total_too_large":
		return tx.FeedbackErrAttachmentsTotalTooLarge()
	case "attachment_read_failed":
		return tx.FeedbackErrAttachmentReadFailedFmt(ctl.Feedback.ErrDetail)
	default:
		return ""
	}
}
