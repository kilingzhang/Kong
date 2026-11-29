package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
)

func (a *app) renderDeliveriesActionConfirmBar(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	filtered []agentproto.ScheduledTaskWebhookDeliverySummary,
	detailPending bool,
) {
	st := &a.settingsDeferred.schedTasks
	ui.Row(c.Key("sched-deliv-confirm-bar")).FillWidth().Padding(10, 20).Gap(10).Wrap().
		AlignItems(ui.Center).Background(p.DangerContainer).Shrink(0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
			if detailPending {
				ui.Text(c, tx.SchedTaskDeliveryPendingDeleteConfirm()).
					FontSize(12).FontWeight(500).TextColor(p.DangerOnContainer)
				return
			}
			filterActive := st.deliveriesFilterActive()
			msg := tx.SchedTaskDeliveriesClearAllConfirmFmt(len(st.delivUI.deliveries))
			if filterActive {
				msg = tx.SchedTaskDeliveriesClearFilteredConfirmFmt(len(filtered))
			}
			ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.DangerOnContainer)
			hasPending := false
			targetList := st.delivUI.deliveries
			if filterActive {
				targetList = filtered
			}
			for _, d := range targetList {
				if d.PendingWindow {
					hasPending = true
					break
				}
			}
			if hasPending {
				ui.Text(c, tx.SchedTaskDeliveriesClearPendingNote()).FontSize(11).TextColor(p.DangerOnContainer)
			}
		})
		ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
			kit.SettingsButton(c, "sched-deliv-clear-cancel", p, tx.SchedTaskCancelAction()).
				Disabled(st.delivUI.deliveriesDeleting).OnClick(func() {
				st.delivUI.deliveriesConfirmClear = false
				st.delivUI.deliveriesConfirmDeleteID = ""
			})
			confirmLbl := tx.SchedTaskDeliveriesConfirmDeleteBtn()
			if detailPending {
				confirmLbl = tx.SchedTaskDeliveryPendingDeleteBtn()
			}
			kit.SettingsDangerButton(c, "sched-deliv-clear-confirm", p, confirmLbl).
				Disabled(st.delivUI.deliveriesDeleting).OnClick(func() {
				if detailPending {
					a.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.delivUI.deliveriesTaskID,
						DeliveryIDs: []string{st.delivUI.selectedDeliveryID},
					})
					return
				}
				if st.deliveriesFilterActive() {
					ids := make([]string, 0, len(filtered))
					for _, d := range filtered {
						ids = append(ids, d.ID)
					}
					a.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.delivUI.deliveriesTaskID,
						DeliveryIDs: ids,
					})
					return
				}
				a.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
					ID:  st.delivUI.deliveriesTaskID,
					All: true,
				})
			})
		})
	})
}

func (a *app) renderDeliveriesDialogFooter(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	filtered []agentproto.ScheduledTaskWebhookDeliverySummary,
	closeDialog func(),
) {
	st := &a.settingsDeferred.schedTasks
	ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
		if st.delivUI.selectedDeliveryID != "" {
			isPending := st.delivUI.selectedDelivery != nil && st.delivUI.selectedDelivery.PendingWindow
			if !isPending {
				for _, d := range st.delivUI.deliveries {
					if d.ID == st.delivUI.selectedDeliveryID && d.PendingWindow {
						isPending = true
						break
					}
				}
			}
			kit.SettingsDangerButton(c, "sched-deliv-detail-delete", p, tx.SchedTaskDeliveryDeleteBtn()).
				Disabled(st.delivUI.deliveriesDeleting || st.delivUI.selectedDeliveryLoad).OnClick(func() {
				if isPending {
					st.delivUI.deliveriesConfirmClear = false
					st.delivUI.deliveriesConfirmDeleteID = st.delivUI.selectedDeliveryID
					return
				}
				a.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
					ID:          st.delivUI.deliveriesTaskID,
					DeliveryIDs: []string{st.delivUI.selectedDeliveryID},
				})
			})
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, "sched-deliv-back", p, tx.SchedTaskDeliveryBack()).
				Disabled(st.delivUI.deliveriesDeleting).OnClick(func() {
				st.delivUI.selectedDeliveryID = ""
				st.delivUI.selectedDelivery = nil
				st.delivUI.selectedDeliveryErr = ""
				st.delivUI.deliveriesConfirmDeleteID = ""
				st.delivUI.deliveriesActionErr = ""
			})
			kit.SettingsPrimaryButton(c, "sched-deliv-done", p, tx.SchedTaskDeliveryDone()).OnClick(closeDialog)
			return
		}

		if !st.delivUI.deliveriesLoading && st.delivUI.deliveriesErr == "" && len(filtered) > 0 {
			if st.deliveriesFilterActive() {
				kit.SettingsDangerButton(c, "sched-deliv-clear-filtered", p, tx.SchedTaskDeliveriesDeleteFilteredFmt(len(filtered))).
					Disabled(st.delivUI.deliveriesDeleting).OnClick(func() {
					st.delivUI.deliveriesConfirmDeleteID = ""
					st.delivUI.deliveriesConfirmClear = !st.delivUI.deliveriesConfirmClear
				})
			} else {
				kit.SettingsDangerButton(c, "sched-deliv-clear-all", p, tx.SchedTaskDeliveriesClearAll()).
					Disabled(st.delivUI.deliveriesDeleting).OnClick(func() {
					st.delivUI.deliveriesConfirmDeleteID = ""
					st.delivUI.deliveriesConfirmClear = !st.delivUI.deliveriesConfirmClear
				})
			}
		}
		ui.Box(c).Grow(1)
		kit.SettingsButton(c, "sched-deliv-refresh", p, tx.SchedTaskRefreshAction()).
			Disabled(st.delivUI.deliveriesLoading || st.delivUI.deliveriesDeleting).OnClick(func() {
			a.refreshDeliveriesFromDialog()
		})
		kit.SettingsPrimaryButton(c, "sched-deliv-done", p, tx.SchedTaskDeliveryDone()).OnClick(closeDialog)
	})
}

func (a *app) renderDeliveryMonoBlock(c *ui.Context, p kit.Palette, cardColor ui.Color, title, text string) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(p.Muted)
		ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
			Background(cardColor.Mix(p.Text, .035)).Border(1, p.Text.Alpha(.08)).Children(func() {
			ui.Text(c, text).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Text)
		})
	})
}

func (a *app) scheduledTaskDeleteConfirmDialog(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &a.settingsDeferred.schedTasks
	cancel := func() {
		st.deleteOpen = false
		st.deleteTaskID = ""
	}
	ui.DialogBase(c.Key("sched-task-delete-confirm"), &st.deleteOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "sched-task-delete-confirm", sheet: sheet, open: &st.deleteOpen, onDismiss: cancel, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SchedTaskDeleteConfirmTitleFmt(st.deleteTitle)).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskDeleteConfirmDesc()).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "sched-task-del-cancel", p, tx.SchedTaskCancelAction()).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "sched-task-del-confirm", p, tx.SchedTaskDeleteAction()).Grow(1).MinHeight(btnH).OnClick(func() {
					sid, tid := st.deleteServerID, st.deleteTaskID
					cancel()
					a.deleteScheduledTaskAsync(sid, tid, func(err error) {
						if err != nil {
							a.scheduledTasksStateForServer(sid).err = err.Error()
						}
					})
				})
			})
		})
	})
}

func (a *app) scheduledTaskRotateConfirmDialog(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &a.settingsDeferred.schedTasks
	cancel := func() {
		st.rotateOpen = false
		st.rotateTaskID = ""
	}
	ui.DialogBase(c.Key("sched-task-rotate-confirm"), &st.rotateOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "sched-task-rotate-confirm", sheet: sheet, open: &st.rotateOpen, onDismiss: cancel, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SchedTaskRotateConfirmTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskRotateConfirmDesc()).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "sched-task-rot-cancel", p, tx.SchedTaskCancelAction()).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "sched-task-rot-confirm", p, tx.SchedTaskWebhookRotateAction()).Grow(1).MinHeight(btnH).OnClick(func() {
					sid, tid := st.rotateServerID, st.rotateTaskID
					cancel()
					a.rotateScheduledTaskWebhookTokenAsync(sid, tid, func(task agentproto.ScheduledTask, err error) {
						if err != nil {
							if st.editorUI.editorOpen && normalizeServerID(st.editorUI.draft.serverID) == normalizeServerID(sid) && st.editorUI.draft.editingID == tid {
								st.editorUI.editorErr = err.Error()
							}
							return
						}
						if st.editorUI.editorOpen && normalizeServerID(st.editorUI.draft.serverID) == normalizeServerID(sid) && st.editorUI.draft.editingID == task.ID && task.Webhook != nil {
							st.editorUI.draft.webhookPath = task.Webhook.Path
							st.editorUI.draft.webhookURL = task.Webhook.URL
						}
					})
				})
			})
		})
	})
}

// renderAgentFreshSessionDivider renders a compact horizontal context-boundary divider
// immediately above a fresh-context scheduled run (aligned with T3 Code's FreshSessionRow).
func (a *app) renderAgentFreshSessionDivider(c *ui.Context, tones agentTones, tx locales.Messages, key string) {
	ui.Row(c.Key(key)).FillWidth().Padding(8, 0, 4, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).Height(0.75).Background(tones.CardBorder)
		ui.Text(c, tx.SchedTaskThreadFreshDivider()).FontSize(11).FontWeight(500).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		ui.Box(c).Grow(1).Height(0.75).Background(tones.CardBorder)
	})
}

// renderAgentScheduledPromptCard renders a compact collapsible prompt card for turns triggered by
// a scheduled task or webhook (aligned with T3 Code's AutomationMessageRow).
func (a *app) renderAgentScheduledPromptCard(c *ui.Context, args scheduledPromptCardArgs) {
	tones, p, tx, sv, blockID, sessionID, projectRoot, item, paneW :=
		args.tones, args.p, args.tx, args.sv, args.blockID, args.sessionID, args.projectRoot, args.item, args.paneW
	userKey := agentItemKey(item)
	expanded := sv != nil && sv.disclosures.schedPromptExpanded != nil && sv.disclosures.schedPromptExpanded[userKey]

	title := a.scheduledTaskTitleByID(sessionID, item.detailMeta.ScheduledTaskID)
	if title == "" {
		title = strings.TrimSpace(item.detailMeta.ScheduledTaskTitle)
	}
	firstLine := firstSingleLine(item.Text)
	if title == "" {
		title = firstLine
	}
	if title == "" {
		title = tx.SchedTaskPromptBadge()
	}

	dark := c.Theme().Dark
	cardBg := tones.UserBubbleBg
	cardBorder := p.Text.Alpha(0.08)
	if dark {
		cardBorder = p.Text.Alpha(0.11)
	} else if a.material == 0 {
		cardBg = ui.RGBA(255, 255, 255, 0.78)
	} else if p.SurfaceRaised.A > 0 {
		cardBg = p.SurfaceRaised
	}

	card := ui.Column(c.Key("sched-prompt-card-"+userKey)).
		MaxWidthPercent(80).MaxWidth(a.agentUserBubbleMaxWidth(paneW)).MinWidth(0).Shrink(1).
		Radius(14).Background(cardBg).Border(0.75, cardBorder)
	card.Children(func() {
		hdr := ui.ButtonBase(c.Key("sched-prompt-toggle-"+userKey)).
			FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Label(title)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if kit.TouchHover(c, hdr) {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			kit.TdAutomateIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Box(c).Padding(1, 6).Radius(99).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskPromptBadge()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
			})
			deg := float32(0)
			if expanded {
				deg = 90
			}
			kit.RenderDisclosureChevron(c, 12, 0.8, deg, tones.Tertiary)
		})
		hdr.OnClick(func() {
			if sv == nil {
				return
			}
			if sv.disclosures.schedPromptExpanded == nil {
				sv.disclosures.schedPromptExpanded = make(map[string]bool)
			}
			sv.disclosures.schedPromptExpanded[userKey] = !sv.disclosures.schedPromptExpanded[userKey]
			c.Services().Invalidate()
		})

		if !expanded && firstLine != "" && firstLine != title {
			ui.Box(c).FillWidth().Padding(0, 12, 8, 12).Children(func() {
				ui.Text(c, firstLine).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		}

		if expanded {
			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder)
			body := ui.Box(c.Key("sched-prompt-body-"+userKey)).FillWidth().Padding(8, 14, 10, 14)
			a.renderAgentUserMessageBody(c, body, agentUserMsgBodyArgs{
				tones: tones, p: p, tx: tx, sv: sv,
				location: a.agentMessageLocation(blockID, projectRoot), item: item,
			})
		}
	})
}

// scheduledTaskMCPToolLabel formats Kong's 5 scheduled-task MCP tools into crisp localized step labels.
func scheduledTaskMCPToolLabel(tx locales.Messages, rawToolName string, running bool) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(rawToolName))
	for _, pfx := range []string{"mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."} {
		if strings.HasPrefix(name, pfx) {
			name = strings.TrimPrefix(name, pfx)
			break
		}
	}
	if strings.HasPrefix(name, "mcp_kong-ctrlmcp_") {
		rest := strings.TrimPrefix(name, "mcp_kong-ctrlmcp_")
		if idx := strings.IndexByte(rest, '_'); idx >= 0 && idx+1 < len(rest) {
			name = rest[idx+1:]
		}
	}
	switch name {
	case "schedule_task":
		if running {
			return tx.SchedTaskMcpScheduleRunning(), true
		}
		return tx.SchedTaskMcpScheduleDone(), true
	case "update_scheduled_task":
		if running {
			return tx.SchedTaskMcpUpdateRunning(), true
		}
		return tx.SchedTaskMcpUpdateDone(), true
	case "list_scheduled_tasks":
		if running {
			return tx.SchedTaskMcpListRunning(), true
		}
		return tx.SchedTaskMcpListDone(), true
	case "delete_scheduled_task":
		if running {
			return tx.SchedTaskMcpDeleteRunning(), true
		}
		return tx.SchedTaskMcpDeleteDone(), true
	case "run_scheduled_task_now":
		if running {
			return tx.SchedTaskMcpRunRunning(), true
		}
		return tx.SchedTaskMcpRunDone(), true
	default:
		return "", false
	}
}
