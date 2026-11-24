package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func (a *app) renderMobileCapturePromptOverlay(c *ui.Context, p uiPalette) {
	f := &a.feedback
	if !f.capturePromptVisible || f.open || a.isDesktopPlatform() {
		return
	}
	now := c.Now()
	if !f.capturePromptExpiresAt.IsZero() {
		if !now.Before(f.capturePromptExpiresAt) {
			f.capturePromptVisible = false
			f.capturePromptExpiresAt = time.Time{}
			return
		}
		c.After(f.capturePromptExpiresAt.Sub(now))
	}

	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	_, safeRight, safeBottom, safeLeft := c.SafeArea()
	winW, _ := c.Size()
	availW := max(float32(260), winW-safeLeft-safeRight-28)
	cardW := min(availW, float32(420))

	title := tx.FeedbackCaptureScreenshotTitle()
	if f.captureTrigger == "screen_recording" {
		title = tx.FeedbackCaptureRecordingTitle()
	}
	borderCol := t.Text.Alpha(.14)
	shadowAlpha := float32(.26)
	if t.Dark {
		borderCol = t.Text.Alpha(.18)
		shadowAlpha = .48
	}

	cardLeft := safeLeft + (winW-safeLeft-safeRight-cardW)/2

	ui.Overlay(c, func() {
		ui.Column(c.Key("mobile-capture-prompt-card")).Absolute().Left(cardLeft).Bottom(safeBottom + 14).ZIndex(1000).
			Width(cardW).Padding(12, 14).Gap(10).Radius(14).
			Background(popupColor).Border(1, borderCol).
			Shadow(0, 14, 36, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Children(func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(32, 32).Radius(9).Center().Shrink(0).
					Background(p.Accent.Alpha(.14)).Border(1, p.Accent.Alpha(.28)).Children(func() {
					feedbackIcon.standardView(c, p.Accent)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(13.5).FontWeight(600).TextColor(p.Text)
					ui.Text(c, tx.FeedbackCapturePromptDesc()).FontSize(11.5).TextColor(p.Muted)
				})
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				settingsButton(c, "mobile-capture-dismiss", p, tx.FeedbackCrashBannerDismiss()).
					OnClick(func() {
						a.touchHapticLight(c)
						a.dismissCapturePrompt(now)
					})
				settingsPrimaryButton(c, "mobile-capture-report", p, tx.FeedbackCaptureReportAction()).
					OnClick(func() {
						a.touchHapticMedium(c)
						a.openFeedbackFromCapturePrompt()
					})
			})
		})
	})
}

func (a *app) renderPendingCrashBanner(c *ui.Context, p uiPalette) {
	f := &a.feedback
	if !f.crashBannerVisible || f.pendingCrash == nil {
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
			settingsPrimaryButton(c, "feedback-crash-banner-report", p, tx.FeedbackCrashBannerReport()).
				OnClick(func() {
					a.openFeedbackDialog(true, true)
				})
			settingsButton(c, "feedback-crash-banner-dismiss", p, tx.FeedbackCrashBannerDismiss()).
				OnClick(func() {
					a.dismissPendingCrashReport()
				})
		})
	})
	settingsCardGap(c)
}

func (a *app) renderFeedbackOverlay(c *ui.Context, p uiPalette, inSettingsWindow bool) {
	f := &a.feedback
	if !f.open {
		return
	}
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.settingsWin != nil && !a.settingsWin.IsDestroyed()
	if bothOpen && f.openInSettings != inSettingsWindow {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, popupColor := settingsSurfacesFor(t)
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "feedback-report-dialog", sheet, &f.open, dismiss, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		if files := panel.DroppedFiles(); len(files) > 0 && !f.sending {
			a.addFeedbackAttachments(files...)
		}

		title := tx.FeedbackDialogTitle()
		if f.kind == feedbackKindCrash {
			title = tx.FeedbackDialogCrashTitle()
		}
		fieldBg := searchBg
		fieldBorder := t.Text.Alpha(.18)
		if !t.Dark {
			fieldBg = cardColor.Mix(t.Text, .028)
			fieldBorder = t.Text.Alpha(.20)
		}

		panel.Children(func() {
			if !a.agent.imagePreview.open && !a.agent.imageEditor.open {
				c.OnShortcut(0, ui.KeyEscape, dismiss)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(15.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
				settingsHeaderActionButton(c, "feedback-close", p, tx.ServerCancel()).
					Disabled(f.sending).OnClick(dismiss)
			})

			ui.Scroll(c.Key("feedback-body-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Selectable().Children(func() {
					a.keyedSegmented(c, "feedback-kind-seg", &f.kind,
						tx.FeedbackKindFeedback(), tx.FeedbackKindBug(), tx.FeedbackKindCrash()).
						FillWidth().
						OnChange(func() {
							f.errKind = ""
							f.errDetail = ""
							if f.kind == feedbackKindCrash && f.pendingCrash != nil {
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
						settingsTextField(c, "feedback-contact-in", &f.contact,
							tx.FeedbackContactLabel(), tx.FeedbackContactPlaceholder(), 0).FillWidth()
					})

					ui.Column(c).FillWidth().Gap(8).Padding(10, 12).Radius(10).
						Background(cardColor).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.FeedbackIncludeDiagnostics()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
								ui.Text(c, tx.FeedbackIncludeDiagnosticsDesc()).FontSize(11).TextColor(p.Muted)
							})
							settingsSwitchKeyed(c.Key("feedback-include-diag"), &f.includeDiagnostics).
								Label(tx.FeedbackIncludeDiagnostics())
						})
						if f.pendingCrash != nil {
							settingsRule(c, p)
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Text(c, tx.FeedbackIncludeCrashTrace()).FontSize(12.5).FontWeight(500).TextColor(p.Text)
									ui.Text(c, tx.FeedbackIncludeCrashTraceFmt(
										f.pendingCrash.Source,
										formatDiagnosticSize(f.pendingCrash.SizeBytes),
									)).FontSize(11).TextColor(p.Muted)
								})
								settingsSwitchKeyed(c.Key("feedback-include-crash"), &f.includeCrashTrace).
									Label(tx.FeedbackIncludeCrashTrace())
							})
						}
					})

					ui.Text(c, tx.FeedbackPrivacyNote()).FontSize(11).TextColor(p.Muted)
				})
			})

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
				settingsButton(c, "feedback-copy", p, tx.FeedbackCopyAction()).
					MinHeight(btnH).
					OnClick(func() {
						services.WriteClipboard(a.formatFeedbackClipboardText())
						a.pushFeedbackToast(tx.FeedbackCopiedToast())
					})
				ui.Box(c).Grow(1)
				settingsPrimaryButton(c, "feedback-send", p, sendLabel).
					MinHeight(btnH).
					Disabled(f.sending).
					OnClick(func() {
						a.submitFeedbackReportAsync()
					})
			})
		})
	})
	if dialog.Dismissed() && !f.sending && !a.agent.imagePreview.open && !a.agent.imageEditor.open {
		a.closeFeedbackDialog()
	}
}

func feedbackAttachmentIcon(mimeType string) iconRef {
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return fileImageIcon
	case strings.HasPrefix(mimeType, "video/"):
		return fileVideoIcon
	case mimeType == "application/pdf":
		return filePDFIcon
	default:
		return fileDocIcon
	}
}

func (a *app) renderFeedbackAttachmentsSection(c *ui.Context, p uiPalette, cardColor, chipBg ui.Color) {
	f := &a.feedback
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
				agentPaperclipIcon.standardView(c, icCol)
				ui.Text(c, tx.FeedbackAddAttachmentsAction()).FontSize(12).FontWeight(500).TextColor(txtCol)
			})
			if !f.sending {
				a.bindFeedbackAttachmentPicker(c, p, addBtn)
			}
		})

		if f.capturingMedia {
			ui.Text(c, tx.FeedbackCaptureAttachingHint()).FontSize(11).TextColor(p.Accent)
		}

		if len(f.attachments) == 0 {
			if !f.capturingMedia {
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
			thumbSize := float32(72)
			badgeSize := float32(20)
			if touch {
				thumbSize = 80
				badgeSize = 24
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
						previewBtn := ui.ButtonBase(c.Key("feedback-att-preview-"+attID)).
							Fill().Center().
							Label(tx.AgentPreviewFileTooltip(attName)).
							Tooltip(tip).
							Disabled(f.sending)
						previewBtn.Children(func() {
							if att.Thumb != nil {
								ui.Image(c, att.Thumb).Fill().Fit(ui.Cover)
							} else {
								fileImageIcon.standardView(c, p.Muted)
							}
						})
						previewBtn.OnClick(func() {
							a.previewFeedbackAttachment(attID)
						})

						rmBtn := ui.ButtonBase(c.Key("feedback-att-rm-"+attID)).
							Absolute().Top(3).Right(3).Size(badgeSize, badgeSize).Radius(badgeSize/2).Center().
							Background(ui.Hex("#000000").Alpha(.66)).
							Label(tx.FeedbackRemoveAttachmentLabelFmt(attName)).
							Tooltip(tx.FeedbackRemoveAttachmentLabelFmt(attName)).
							Disabled(f.sending)
						if rmBtn.Hovered() {
							rmBtn.Background(p.Danger.Alpha(.88))
						}
						rmBtn.Children(func() {
							closeIcon.standardView(c, ui.Hex("#FFFFFF"))
						})
						rmBtn.OnClick(func() {
							a.removeFeedbackAttachment(removeIdx)
						})

						editBtn := ui.ButtonBase(c.Key("feedback-att-edit-"+attID)).
							Absolute().Bottom(3).Right(3).Size(badgeSize, badgeSize).Radius(badgeSize/2).Center().
							Background(ui.Hex("#000000").Alpha(.66)).
							Label(tx.AgentImageEdit() + " " + attName).
							Tooltip(tx.AgentImageEdit()).
							Disabled(f.sending)
						if editBtn.Hovered() {
							editBtn.Background(p.Accent.Alpha(.92))
						}
						editBtn.Children(func() {
							wsEditIcon.standardView(c, ui.Hex("#FFFFFF"))
						})
						editBtn.OnClick(func() {
							a.openImageEditorForFeedbackAttachment(attID)
						})
					})
				}
			})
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
						ic.standardView(c, p.Muted)
						ui.Text(c, att.Name).FontSize(11.5).FontWeight(500).TextColor(p.Text).
							MaxWidth(156).SingleLine().Ellipsis("…")
						ui.Text(c, formatDiagnosticSize(att.SizeBytes)).FontSize(10.5).TextColor(p.Muted).Shrink(0)
						rmBtn := ui.ButtonBase(c.Key("feedback-att-rm-"+att.ID)).
							Size(rmSize, rmSize).Radius(rmSize/2).Center().Shrink(0).
							Label(tx.FeedbackRemoveAttachmentLabelFmt(att.Name)).
							Tooltip(tx.FeedbackRemoveAttachmentLabelFmt(att.Name)).
							Disabled(f.sending)
						if rmBtn.Hovered() {
							rmBtn.Background(t.Text.Alpha(.12))
						}
						rmBtn.Children(func() {
							closeIcon.standardView(c, p.Muted)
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

func (a *app) feedbackErrorText(tx interface {
	FeedbackErrMessageRequired() string
	FeedbackErrNotConfigured() string
	FeedbackErrSendFailedFmt(detail string) string
	FeedbackErrTooManyAttachmentsFmt(max string) string
	FeedbackErrAttachmentTooLargeFmt(name string) string
	FeedbackErrAttachmentsTotalTooLarge() string
	FeedbackErrAttachmentReadFailedFmt(name string) string
}) string {
	switch a.feedback.errKind {
	case "message_required":
		return tx.FeedbackErrMessageRequired()
	case "not_configured":
		return tx.FeedbackErrNotConfigured()
	case "send_failed":
		return tx.FeedbackErrSendFailedFmt(a.feedback.errDetail)
	case "too_many_attachments":
		return tx.FeedbackErrTooManyAttachmentsFmt(a.feedback.errDetail)
	case "attachment_too_large":
		return tx.FeedbackErrAttachmentTooLargeFmt(a.feedback.errDetail)
	case "attachments_total_too_large":
		return tx.FeedbackErrAttachmentsTotalTooLarge()
	case "attachment_read_failed":
		return tx.FeedbackErrAttachmentReadFailedFmt(a.feedback.errDetail)
	default:
		return ""
	}
}
