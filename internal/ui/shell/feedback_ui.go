package shell

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// RenderMobileCapturePromptOverlay offers on a phone to report what a screenshot
// or a recording shows that the user just made, for a moment.
func (ctl *Controller) RenderMobileCapturePromptOverlay(p kit.Palette) {
	if ctl.host.IsDesktopPlatform() {
		return
	}
	c, f := ui.Current(), &ctl.Feedback
	live.Sync(func() {
		if f.Capture.CapturePromptVisible && !f.Capture.CapturePromptExpiresAt.IsZero() {
			if left := f.Capture.CapturePromptExpiresAt.Sub(c.Now()); left > 0 {
				live.Again(left)
				return
			}
			f.Capture.CapturePromptVisible, f.Capture.CapturePromptExpiresAt = false, time.Time{}
		}
	})
	safe := c.SafeArea()
	ui.Overlay(func() {
		ui.Column().PassThrough(true).Style(s.Position(s.Absolute), s.Insets(0), s.Align(s.Center), s.Dynamic(func() s.Attr {
			in := safe.Get()
			return s.Padding(in.Top+8, in.Right+12, 0, in.Left+12)
		})).Children(func() {
			live.Show(func() bool { return f.Capture.CapturePromptVisible && !f.Open }, func() { ctl.capturePrompt(p) })
		})
	})
}

func (ctl *Controller) capturePrompt(p kit.Palette) {
	const height = float32(52)
	tx, still := ctl.host.Tx(), kit.MotionContextDisabled()
	title, icon, tone := tx.FeedbackCaptureScreenshotTitle(), kit.FileImageIcon, p.Accent
	if ctl.Feedback.Capture.CaptureTrigger == "screen_recording" {
		title, icon, tone = tx.FeedbackCaptureRecordingTitle(), kit.FileVideoIcon, p.Danger
	}
	pill := ui.Row().Style(s.Width(s.Fill), s.MaxWidth(392), s.MinHeight(height), s.Padding(8, 10, 8, 9), s.Gap(9))
	kit.ApplyMobileFloatingPillGlass(pill, p, height/2, ui.Element{})
	pill.Style(kit.CrystalRim(kit.IsDark(), kit.HighContrast(), p, 0.35, kit.FloatingPillShadow()))
	if !still {
		pill.Style(s.Enter(s.Y(-18)), s.Exit(s.Y(-20), s.Opacity(0)), ui.Animate(&ui.Transition{
			Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.10, Precision: 0.25}},
			Pose:      true, Opacity: true, ExitDuration: 145 * time.Millisecond, ExitEase: kit.MotionEaseOut,
		}))
	}
	kit.ThrowsAway(pill, true, live.Just(true), ctl.dismissCapturePrompt)
	pill.Children(func() {
		ui.Box().Style(s.Width(34), s.Height(34), s.Radius(17), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Background(tone.Alpha(0.13)), s.BorderWidth(0.5), s.BorderColor(tone.Alpha(0.24))).Children(func() { icon.StandardView(tone) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
			ui.Text(tx.FeedbackCapturePromptDesc()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.SingleLine(true))
		})
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			report := ui.ButtonBase().Key("mobile-capture-report").Label(tx.FeedbackCaptureReportAction()).
				Style(s.Height(32), s.Padding(0, 12), s.Radius(16), s.NoShrink(true), s.Background(p.Accent),
					s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.28), Inset: true}), s.Pressed(s.Background(p.Accent.Alpha(0.84)))).
				OnClick(func() {
					kit.PlayTouchHapticMedium()
					ctl.openFeedbackFromCapturePrompt()
				})
			kit.ApplyTouchPressScale(report, 0.95, still)
			report.Children(func() {
				ui.Text(tx.FeedbackCaptureReportAction()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnSolid), s.SingleLine(true))
			})
			ground := p.Text.Alpha(0.06)
			if kit.IsDark() {
				ground = s.RGBA(255, 255, 255, 0.09)
			}
			away := ui.ButtonBase().Key("mobile-capture-dismiss").Label(tx.FeedbackCrashBannerDismiss()).Tooltip(tx.FeedbackCrashBannerDismiss()).
				Style(s.Width(28), s.Height(28), s.Radius(14), s.NoShrink(true), s.Background(ground), s.Pressed(s.Background(p.Pressed))).
				OnClick(func() {
					kit.PlayTouchHapticLight()
					ctl.dismissCapturePrompt()
				})
			kit.ApplyTouchPressScale(away, 0.92, still)
			away.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
		})
	})
}

// RenderPendingCrashBanner tells that the app stopped the last time, and offers
// to report it.
func (ctl *Controller) RenderPendingCrashBanner(p kit.Palette) {
	tx := ctl.host.Tx()
	live.Show(func() bool {
		return ctl.Feedback.Capture.CrashBannerVisible && ctl.Feedback.Capture.PendingCrash != nil
	}, func() {
		ground, edge := p.Warning.Alpha(.11), p.Warning.Alpha(.34)
		if kit.IsDark() {
			ground, edge = p.Warning.Alpha(.15), p.Warning.Alpha(.42)
		}
		ui.Column().Key("feedback-crash-banner").Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Radius(11),
			s.Background(ground), s.BorderWidth(1), s.BorderColor(edge)).Children(func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text(tx.FeedbackCrashDetectedTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(tx.FeedbackCrashDetectedDetail()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
			ui.Row().Style(s.Gap(8)).Children(func() {
				kit.SettingsPrimaryButton("feedback-crash-banner-report", p, tx.FeedbackCrashBannerReport()).
					OnClick(func() { ctl.OpenFeedbackDialog(true, true) })
				kit.SettingsButton("feedback-crash-banner-dismiss", p, tx.FeedbackCrashBannerDismiss()).
					OnClick(ctl.dismissPendingCrashReport)
			})
		})
		kit.SettingsCardGap()
	})
}

// RenderFeedbackOverlay is the dialog that sends the developers a word, a problem
// or a crash, in the window it was opened from.
func (ctl *Controller) RenderFeedbackOverlay(p kit.Palette, inSettingsWindow bool) {
	f := &ctl.Feedback
	here := func() bool {
		main, settings := ctl.host.MainWindow(), ctl.host.SettingsWindow()
		both := main != nil && !main.IsDestroyed() && settings != nil && !settings.IsDestroyed()
		return !both || f.OpenInSettings == inSettingsWindow
	}
	dismiss := func() {
		if !f.Sending && !ctl.host.HasOpenMediaModal() {
			ctl.closeFeedbackDialog()
		}
	}
	tx := ctl.host.Tx()
	title := live.Of(func() string {
		if f.Kind == FeedbackKindCrash {
			return tx.FeedbackDialogCrashTitle()
		}
		return tx.FeedbackDialogTitle()
	})
	sending := live.Of(func() bool { return f.Sending })
	kit.Dialog(live.Via(func() bool { return f.Open && here() }, func(bool) {}), kit.DialogOpts{
		Key: "feedback-report-dialog", Title: tx.FeedbackDialogTitle(),
		Width: 490, Radius: 14, Top: 18, Side: 18, Bottom: 18, Gap: 12, Shut: dismiss,
	}, func(panel ui.Element, room kit.DialogRoom) {
		panel.OnFileDrop(func(files []string) {
			if !f.Sending {
				ctl.AddFeedbackAttachments(files...)
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0))
			kit.SettingsHeaderActionButton("feedback-close", p, tx.ServerCancel()).Disabled(sending).OnClick(dismiss)
		})
		ui.ScrollView().Key("feedback-body-scroll").Style(s.Width(s.Fill), s.MaxHeight(room.Height), s.Shrink(1)).Children(func() {
			ui.Column().Selectable().Style(s.Width(s.Fill), s.Gap(12)).Children(func() { ctl.feedbackForm(p, tx) })
		})
		problem := live.Of(func() string { return ctl.feedbackErrorText(tx) })
		ui.Show(func() bool { return problem() != "" }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.NoShrink(true),
				s.Background(p.Danger.Alpha(.12)), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(.34))).Children(func() {
				ui.Text(problem).Selectable().Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger))
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			height := s.MinHeight(kit.WorkspaceControlSize(32))
			c := ui.Current()
			kit.SettingsButton("feedback-copy", p, tx.FeedbackCopyAction()).Style(height).OnClick(func() {
				c.WriteClipboard(ctl.formatFeedbackClipboardText())
				ctl.pushFeedbackToast(tx.FeedbackCopiedToast())
			})
			ui.Box().Style(s.Grow(1))
			kit.SettingsPrimaryButton("feedback-send", p, func() string {
				switch {
				case !f.Sending:
					return tx.FeedbackSendAction()
				case f.UploadTotal > 0 && f.UploadIndex > 0:
					return tx.FeedbackUploadingActionFmt(strconv.Itoa(f.UploadIndex), strconv.Itoa(f.UploadTotal))
				}
				return tx.FeedbackSendingAction()
			}).Style(height).Disabled(sending).OnClick(ctl.submitFeedbackReportAsync)
		})
	})
}

// feedbackForm is what the dialog asks for, all of which can be left out but the
// message.
func (ctl *Controller) feedbackForm(p kit.Palette, tx locales.Messages) {
	f := &ctl.Feedback
	_, _, card, search, _, _, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	field, edge := search, s.Palette.Text.Alpha(.18)
	if !kit.IsDark() {
		field, edge = card.Mix(kit.Theme().Text, .028), s.Palette.Text.Alpha(.20)
	}
	label := func(text string) {
		ui.Text(text).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted))
	}
	group := s.Of(s.Width(s.Fill), s.Gap(8), s.Padding(10, 12), s.Radius(10), s.Background(card), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.08)))

	kit.SettingsSegmented("feedback-kind-seg", live.Field(func() *int { return &f.Kind }), tx.FeedbackKindFeedback(), tx.FeedbackKindBug(), tx.FeedbackKindCrash()).
		Style(s.Width(s.Fill)).OnChange(func() {
		f.ErrKind, f.ErrDetail = "", ""
		if f.Kind == FeedbackKindCrash && f.Capture.PendingCrash != nil {
			f.IncludeCrashTrace = true
		}
	})

	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		label(tx.FeedbackMessageLabel())
		ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(9), s.Background(field), s.BorderWidth(1), s.BorderColor(edge),
			s.FocusWithin(s.Padding(7.75, 9.75), s.BorderWidth(1.25), s.BorderColor(s.Palette.Accent.Alpha(.65)))).Children(func() {
			ui.TextAreaBase(live.Field(func() *string { return &f.Message })).Lines(3, 6).
				Placeholder(live.Of(func() string {
					if f.Kind == FeedbackKindCrash {
						return tx.FeedbackCrashPlaceholder()
					}
					return tx.FeedbackMessagePlaceholder()
				})).
				OnPaste(ctl.pasteFeedback).
				OnChange(func() {
					if f.ErrKind == "message_required" {
						f.ErrKind = ""
					}
				}).
				Label(tx.FeedbackMessageLabel()).
				Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(p.Muted))
		})
	})

	ui.Column().Style(group).Children(func() { ctl.feedbackAttachments(p, tx, field) })

	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		label(tx.FeedbackContactLabel())
		kit.SettingsTextField("feedback-contact-in", live.Field(func() *string { return &f.Contact }), tx.FeedbackContactLabel(), tx.FeedbackContactPlaceholder(), 0).
			Style(s.Width(s.Fill))
	})

	choice := func(title string, detail func() string, on func() *bool) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
				ui.Text(detail).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
			})
			kit.SettingsSwitch(live.Field(on)).Label(title)
		})
	}
	ui.Column().Style(group).Children(func() {
		choice(tx.FeedbackIncludeDiagnostics(), live.Just(tx.FeedbackIncludeDiagnosticsDesc()), func() *bool { return &f.IncludeDiagnostics })
		live.Show(func() bool { return f.Capture.PendingCrash != nil }, func() {
			kit.SettingsRule(p)
			choice(tx.FeedbackIncludeCrashTrace(), live.Of(func() string {
				if crash := f.Capture.PendingCrash; crash != nil {
					return tx.FeedbackIncludeCrashTraceFmt(crash.Source, formatDiagnosticSize(crash.SizeBytes))
				}
				return ""
			}), func() *bool { return &f.IncludeCrashTrace })
		})
	})

	ui.Text(tx.FeedbackPrivacyNote()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
}

// pasteFeedback attaches files and pictures that are pasted, and says whether
// there is no text left to paste.
func (ctl *Controller) pasteFeedback(text string) bool {
	if ctl.Feedback.Sending {
		return false
	}
	data := ui.Current().Clipboard().Data(transfer.PNG, transfer.FileList)
	if files, err := data.Files(); err == nil && len(files) > 0 && ctl.AddFeedbackAttachments(files...) > 0 {
		return strings.TrimSpace(text) == ""
	}
	if picture, err := data.Read(transfer.PNG); err == nil && len(picture) > 0 {
		return ctl.addFeedbackPastedImage(picture)
	}
	return false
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

func (ctl *Controller) feedbackAttachments(p kit.Palette, tx locales.Messages, ground s.Color) {
	f := &ctl.Feedback
	touch := kit.UsesTouchControls()
	count := live.Of(func() int { return len(f.Attachments) })
	sending := live.Of(func() bool { return f.Sending })
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
			ui.Text(tx.FeedbackAttachmentsLabel()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			ui.Show(func() bool { return count() > 0 }, func() {
				ui.Box().Style(s.Padding(2, 6), s.Radius(999), s.Background(p.Accent.Alpha(.14))).Children(func() {
					ui.Text(func() string { return strconv.Itoa(count()) }).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent))
				})
			})
		})
		height := float32(28)
		if touch {
			height = 34
		}
		add := ui.ButtonBase().Key("feedback-add-attachments").Label(tx.FeedbackAddAttachmentsAction()).Disabled(sending).
			Style(s.Height(height), s.Padding(0, 10), s.Radius(8), s.Gap(5), s.NoShrink(true), s.Background(ground),
				s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.14)), kit.Hovered(s.Background(s.Palette.Text.Alpha(.07))), s.Pressed(s.Background(p.Pressed)))
		ctl.host.BindFeedbackAttachmentPicker(p, add)
		add.Children(func() {
			tone := func(rest s.Color) func() s.Color {
				return func() s.Color {
					if sending() {
						return p.Muted
					}
					return rest
				}
			}
			ctl.host.PaperclipIcon().StandardView(tone(p.Accent))
			ui.Text(tx.FeedbackAddAttachmentsAction()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone(p.Text)))
		})
	})

	hint := s.Of(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
	live.Show(func() bool { return f.Capture.CapturingMedia }, func() {
		ui.Text(tx.FeedbackCaptureAttachingHint()).Style(hint, s.TextColor(p.Accent))
	}, func() {
		ui.Show(func() bool { return count() == 0 }, func() { ui.Text(tx.FeedbackAttachmentsHint()).Style(hint) })
	})

	some := func(pictures bool, gap float32, draw func(att FeedbackAttachment)) {
		of := func() []FeedbackAttachment {
			return slices.DeleteFunc(slices.Clone(f.Attachments), func(att FeedbackAttachment) bool { return att.IsImage != pictures })
		}
		live.Show(func() bool { return len(of()) > 0 }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(gap)).Children(func() {
				live.Each(of, func(att FeedbackAttachment) string { return att.ID }, func(_ string, att func() FeedbackAttachment) { live.From(att, draw) })
			})
		})
	}
	some(true, 8, func(att FeedbackAttachment) { ctl.feedbackPicture(p, tx, att, ground, touch) })
	some(false, 6, func(att FeedbackAttachment) { ctl.feedbackFile(p, tx, att, ground, touch) })
}

// feedbackFile is an attached file, with a button that takes it off.
func (ctl *Controller) feedbackFile(p kit.Palette, tx locales.Messages, att FeedbackAttachment, ground s.Color, touch bool) {
	height, size := float32(30), float32(18)
	if touch {
		height, size = 36, 24
	}
	ui.Row().Style(s.Height(height), s.Padding(0, 5, 0, 8), s.Radius(8), s.Gap(6), s.Background(ground), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.12))).Children(func() {
		feedbackAttachmentIcon(att.MimeType).StandardView(p.Muted)
		ui.Text(att.Name).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.MaxWidth(156), s.SingleLine(true))
		ui.Text(formatDiagnosticSize(att.SizeBytes)).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.NoShrink(true))
		remove := tx.FeedbackRemoveAttachmentLabelFmt(att.Name)
		ctl.feedbackAttachmentButton("feedback-att-rm", remove, remove, size, func() { ctl.removeFeedbackAttachment(att.ID) }).
			Style(kit.Hovered(s.Background(s.Palette.Text.Alpha(.12)))).
			Children(func() { kit.CloseIcon.StandardView(p.Muted) })
	})
}

// feedbackPicture is an attached picture: a press shows it large, and it has a
// button to draw on it and one that takes it off.
func (ctl *Controller) feedbackPicture(p kit.Palette, tx locales.Messages, att FeedbackAttachment, ground s.Color, touch bool) {
	side, size := float32(72), float32(20)
	if touch {
		side, size = 80, 24
	}
	white := s.Hex("#FFFFFF")
	ui.Box().Style(s.Width(side), s.Height(side), s.Radius(9), s.Overflow(s.Clip), s.NoShrink(true),
		s.Background(ground), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.14))).Children(func() {
		ui.ButtonBase().Key("feedback-att-preview").Label(tx.AgentPreviewFileTooltip(att.Name)).
			Tooltip(att.Name+" ("+formatDiagnosticSize(att.SizeBytes)+")").Disabled(live.Of(func() bool { return ctl.Feedback.Sending })).
			Style(s.Width(s.Fill), s.Height(s.Fill)).OnClick(func() { ctl.previewFeedbackAttachment(att.ID) }).Children(func() {
			if att.Thumb == nil {
				kit.FileImageIcon.StandardView(p.Muted)
				return
			}
			ui.Image(func() ui.ImageSource { return att.Thumb }).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
		corner := s.Of(s.Position(s.Absolute), s.Right(3), s.Background(s.Hex("#000000").Alpha(.66)))
		remove := tx.FeedbackRemoveAttachmentLabelFmt(att.Name)
		ctl.feedbackAttachmentButton("feedback-att-rm", remove, remove, size, func() { ctl.removeFeedbackAttachment(att.ID) }).
			Style(corner, s.Top(3), kit.Hovered(s.Background(p.Danger.Alpha(.88)))).
			Children(func() { kit.CloseIcon.StandardView(white) })
		ctl.feedbackAttachmentButton("feedback-att-edit", tx.AgentImageEdit()+" "+att.Name, tx.AgentImageEdit(), size, func() { ctl.host.OpenFeedbackEditor(att.ID) }).
			Style(corner, s.Bottom(3), kit.Hovered(s.Background(p.Accent.Alpha(.92)))).
			Children(func() { kit.WSEditIcon.StandardView(white) })
	})
}

func (ctl *Controller) feedbackAttachmentButton(key, label, tip string, size float32, do func()) ui.Element {
	return ui.ButtonBase().Key(key).Label(label).Tooltip(tip).Disabled(live.Of(func() bool { return ctl.Feedback.Sending })).
		Style(s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true)).OnClick(do)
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
