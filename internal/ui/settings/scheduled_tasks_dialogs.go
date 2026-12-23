package settings

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) renderDeliveriesActionConfirmBar(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	filtered []agentproto.ScheduledTaskWebhookDeliverySummary,
	detailPending bool,
) {
	st := &s.SchedTasks
	ui.Row(c.Key("sched-deliv-confirm-bar")).FillWidth().Padding(10, 20).Gap(10).Wrap().
		AlignItems(ui.Center).Background(p.DangerContainer).Shrink(0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
			if detailPending {
				ui.Text(c, tx.SchedTaskDeliveryPendingDeleteConfirm()).
					FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.DangerOnContainer)
				return
			}
			filterActive := st.DeliveriesFilterActive()
			msg := tx.SchedTaskDeliveriesClearAllConfirmFmt(len(st.DelivUI.Deliveries))
			if filterActive {
				msg = tx.SchedTaskDeliveriesClearFilteredConfirmFmt(len(filtered))
			}
			ui.Text(c, msg).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.DangerOnContainer)
			hasPending := false
			targetList := st.DelivUI.Deliveries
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
				ui.Text(c, tx.SchedTaskDeliveriesClearPendingNote()).FontSize(kit.FontCaption).TextColor(p.DangerOnContainer)
			}
		})
		ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
			kit.SettingsButton(c, "sched-deliv-clear-cancel", p, tx.SchedTaskCancelAction()).
				Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
				st.DelivUI.DeliveriesConfirmClear = false
				st.DelivUI.DeliveriesConfirmDeleteID = ""
			})
			confirmLbl := tx.SchedTaskDeliveriesConfirmDeleteBtn()
			if detailPending {
				confirmLbl = tx.SchedTaskDeliveryPendingDeleteBtn()
			}
			kit.SettingsDangerButton(c, "sched-deliv-clear-confirm", p, confirmLbl).
				Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
				if detailPending {
					s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.DelivUI.DeliveriesTaskID,
						DeliveryIDs: []string{st.DelivUI.SelectedDeliveryID},
					})
					return
				}
				if st.DeliveriesFilterActive() {
					ids := make([]string, 0, len(filtered))
					for _, d := range filtered {
						ids = append(ids, d.ID)
					}
					s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.DelivUI.DeliveriesTaskID,
						DeliveryIDs: ids,
					})
					return
				}
				s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
					ID:  st.DelivUI.DeliveriesTaskID,
					All: true,
				})
			})
		})
	})
}

func (s *Controller) renderDeliveriesDialogFooter(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	filtered []agentproto.ScheduledTaskWebhookDeliverySummary,
	closeDialog func(),
) {
	st := &s.SchedTasks
	ui.Row(c).FillWidth().Padding(12, 20).Gap(8).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
		if st.DelivUI.SelectedDeliveryID != "" {
			isPending := st.DelivUI.SelectedDelivery != nil && st.DelivUI.SelectedDelivery.PendingWindow
			if !isPending {
				for _, d := range st.DelivUI.Deliveries {
					if d.ID == st.DelivUI.SelectedDeliveryID && d.PendingWindow {
						isPending = true
						break
					}
				}
			}
			kit.SettingsDangerButton(c, "sched-deliv-detail-delete", p, tx.SchedTaskDeliveryDeleteBtn()).
				Disabled(st.DelivUI.DeliveriesDeleting || st.DelivUI.SelectedDeliveryLoad).OnClick(func() {
				if isPending {
					st.DelivUI.DeliveriesConfirmClear = false
					st.DelivUI.DeliveriesConfirmDeleteID = st.DelivUI.SelectedDeliveryID
					return
				}
				s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
					ID:          st.DelivUI.DeliveriesTaskID,
					DeliveryIDs: []string{st.DelivUI.SelectedDeliveryID},
				})
			})
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, "sched-deliv-back", p, tx.SchedTaskDeliveryBack()).
				Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
				st.DelivUI.SelectedDeliveryID = ""
				st.DelivUI.SelectedDelivery = nil
				st.DelivUI.SelectedDeliveryErr = ""
				st.DelivUI.DeliveriesConfirmDeleteID = ""
				st.DelivUI.DeliveriesActionErr = ""
			})
			kit.SettingsPrimaryButton(c, "sched-deliv-done", p, tx.SchedTaskDeliveryDone()).OnClick(closeDialog)
			return
		}

		if !st.DelivUI.DeliveriesLoading && st.DelivUI.DeliveriesErr == "" && len(filtered) > 0 {
			if st.DeliveriesFilterActive() {
				kit.SettingsDangerButton(c, "sched-deliv-clear-filtered", p, tx.SchedTaskDeliveriesDeleteFilteredFmt(len(filtered))).
					Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
					st.DelivUI.DeliveriesConfirmDeleteID = ""
					st.DelivUI.DeliveriesConfirmClear = !st.DelivUI.DeliveriesConfirmClear
				})
			} else {
				kit.SettingsDangerButton(c, "sched-deliv-clear-all", p, tx.SchedTaskDeliveriesClearAll()).
					Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
					st.DelivUI.DeliveriesConfirmDeleteID = ""
					st.DelivUI.DeliveriesConfirmClear = !st.DelivUI.DeliveriesConfirmClear
				})
			}
		}
		ui.Box(c).Grow(1)
		kit.SettingsButton(c, "sched-deliv-refresh", p, tx.SchedTaskRefreshAction()).
			Disabled(st.DelivUI.DeliveriesLoading || st.DelivUI.DeliveriesDeleting).OnClick(func() {
			s.refreshDeliveriesFromDialog()
		})
		kit.SettingsPrimaryButton(c, "sched-deliv-done", p, tx.SchedTaskDeliveryDone()).OnClick(closeDialog)
	})
}

func (s *Controller) renderDeliveryMonoBlock(c *ui.Context, p kit.Palette, cardColor ui.Color, title, text string) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Muted)
		ui.Box(c).FillWidth().Padding(8, 10).Radius(8).
			Background(cardColor.Mix(p.Text, .035)).Border(1, p.Text.Alpha(.08)).Children(func() {
			ui.Text(c, text).FontSize(kit.FontLabel).Font(s.host.MonoFontFamily()).TextColor(p.Text)
		})
	})
}

func (s *Controller) scheduledTaskDeleteConfirmDialog(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &s.SchedTasks
	cancel := func() {
		st.DeleteOpen = false
		st.DeleteTaskID = ""
	}
	ui.DialogBase(c.Key("sched-task-delete-confirm"), &st.DeleteOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{Key: "sched-task-delete-confirm", Sheet: sheet, Open: &st.DeleteOpen, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := s.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SchedTaskDeleteConfirmTitleFmt(st.DeleteTitle)).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskDeleteConfirmDesc()).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "sched-task-del-cancel", p, tx.SchedTaskCancelAction()).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "sched-task-del-confirm", p, tx.SchedTaskDeleteAction()).Grow(1).MinHeight(btnH).OnClick(func() {
					sid, tid := st.DeleteServerID, st.DeleteTaskID
					cancel()
					s.host.DeleteScheduledTaskAsync(sid, tid, func(err error) {
						if err != nil {
							s.host.SetScheduledTasksError(sid, err.Error())
						}
					})
				})
			})
		})
	})
}

func (s *Controller) scheduledTaskRotateConfirmDialog(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &s.SchedTasks
	cancel := func() {
		st.RotateOpen = false
		st.RotateTaskID = ""
	}
	ui.DialogBase(c.Key("sched-task-rotate-confirm"), &st.RotateOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{Key: "sched-task-rotate-confirm", Sheet: sheet, Open: &st.RotateOpen, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := s.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.SchedTaskRotateConfirmTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskRotateConfirmDesc()).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "sched-task-rot-cancel", p, tx.SchedTaskCancelAction()).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "sched-task-rot-confirm", p, tx.SchedTaskWebhookRotateAction()).Grow(1).MinHeight(btnH).OnClick(func() {
					sid, tid := st.RotateServerID, st.RotateTaskID
					cancel()
					s.host.RotateScheduledTaskWebhookTokenAsync(sid, tid, func(task agentproto.ScheduledTask, err error) {
						if err != nil {
							if st.EditorUI.EditorOpen && kit.NormalizeServerID(st.EditorUI.Draft.ServerID) == kit.NormalizeServerID(sid) && st.EditorUI.Draft.EditingID == tid {
								st.EditorUI.EditorErr = err.Error()
							}
							return
						}
						if st.EditorUI.EditorOpen && kit.NormalizeServerID(st.EditorUI.Draft.ServerID) == kit.NormalizeServerID(sid) && st.EditorUI.Draft.EditingID == task.ID && task.Webhook != nil {
							st.EditorUI.Draft.WebhookPath = task.Webhook.Path
							st.EditorUI.Draft.WebhookURL = task.Webhook.URL
						}
					})
				})
			})
		})
	})
}
