package settings

import (
	"github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (s *Controller) scheduledTaskDeleteConfirmDialog(p kit.Palette) {
	tx, st := s.host.Tx(), &s.SchedTasks
	cancel := func() { st.DeleteOpen, st.DeleteTaskID = false, "" }
	question{
		key: "sched-task-delete-confirm", open: live.Field(func() *bool { return &st.DeleteOpen }), shut: cancel,
		words: func() (string, string) {
			return tx.SchedTaskDeleteConfirmTitleFmt(st.DeleteTitle), tx.SchedTaskDeleteConfirmDesc()
		},
		answers: func(size style.Attr) {
			kit.SettingsButton("sched-task-del-cancel", p, tx.SchedTaskCancelAction()).Style(size).OnClick(cancel)
			kit.SettingsDangerButton("sched-task-del-confirm", p, tx.SchedTaskDeleteAction()).Style(size).OnClick(func() {
				sid, tid := st.DeleteServerID, st.DeleteTaskID
				cancel()
				s.host.DeleteScheduledTaskAsync(sid, tid, s.actOnScheduledTask(sid, tid))
			})
		},
	}.show(p)
}

func (s *Controller) scheduledTaskRotateConfirmDialog(p kit.Palette) {
	tx, st := s.host.Tx(), &s.SchedTasks
	cancel := func() { st.RotateOpen, st.RotateTaskID = false, "" }
	question{
		key: "sched-task-rotate-confirm", open: live.Field(func() *bool { return &st.RotateOpen }), shut: cancel,
		words: func() (string, string) { return tx.SchedTaskRotateConfirmTitle(), tx.SchedTaskRotateConfirmDesc() },
		answers: func(size style.Attr) {
			kit.SettingsButton("sched-task-rot-cancel", p, tx.SchedTaskCancelAction()).Style(size).OnClick(cancel)
			kit.SettingsDangerButton("sched-task-rot-confirm", p, tx.SchedTaskWebhookRotateAction()).Style(size).OnClick(func() {
				sid, tid := st.RotateServerID, st.RotateTaskID
				cancel()
				s.rotateScheduledTaskWebhook(sid, tid)
			})
		},
	}.show(p)
}

// rotateScheduledTaskWebhook gives a task another address, which its editor
// shows if it is still open.
func (s *Controller) rotateScheduledTaskWebhook(serverID, taskID string) {
	ed := &s.SchedTasks.EditorUI
	s.host.RotateScheduledTaskWebhookTokenAsync(serverID, taskID, func(task agentproto.ScheduledTask, err error) {
		if !ed.EditorOpen || kit.NormalizeServerID(ed.Draft.ServerID) != kit.NormalizeServerID(serverID) || ed.Draft.EditingID != taskID {
			return
		}
		if err != nil {
			ed.EditorErr = err.Error()
		} else if task.ID == taskID && task.Webhook != nil {
			ed.Draft.WebhookPath, ed.Draft.WebhookURL = task.Webhook.Path, task.Webhook.URL
		}
	})
}
