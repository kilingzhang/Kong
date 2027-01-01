package settings

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func (s *Controller) scheduledTaskDeleteConfirmDialog(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &s.SchedTasks
	cancel := func() {
		st.DeleteOpen = false
		st.DeleteTaskID = ""
	}
	kit.DialogBase(c.Key("sched-task-delete-confirm"), &st.DeleteOpen, func(backdrop, panel ui.Element) {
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
					s.host.DeleteScheduledTaskAsync(sid, tid, s.actOnScheduledTask(sid, tid))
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
	kit.DialogBase(c.Key("sched-task-rotate-confirm"), &st.RotateOpen, func(backdrop, panel ui.Element) {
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
