package settings

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderRoutineEditorFields draws the editor body for a bot's routine. The
// bot fixes the host, folder, and chat, so the editor asks only for a name,
// where it runs, and the prompt.
func (s *Controller) renderRoutineEditorFields(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	s.schedEditorField(c, p, tx.SchedTaskFieldName(), func() {
		kit.SettingsTextField(c, "sched-ed-title", &d.Title, tx.SchedTaskFieldName(), tx.SchedTaskFieldNamePlaceholder(), 0).
			FillWidth().Disabled(st.EditorUI.EditorSaving)
	})
	where := 0
	if d.ThreadMode == agentproto.ScheduledThreadModeNewThread {
		where = 1
	}
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.BotsRoutineWhere()).FontSize(12).FontWeight(500).TextColor(p.Text)
		seg := kit.SettingsSegmented(c, "sched-ed-routine-where", kit.MotionMode(*mMotion), &where,
			tx.BotsRoutineInChat(), tx.BotsRoutineAsWork()).Label(tx.BotsRoutineWhere()).FillWidth()
		seg.Disabled(st.EditorUI.EditorSaving)
		ui.Text(c, tx.BotsRoutineWhereDesc()).FontSize(11.5).TextColor(p.Muted)
	})
	next := agentproto.ScheduledThreadModeContinue
	if where == 1 {
		next = agentproto.ScheduledThreadModeNewThread
	}
	if next != d.ThreadMode {
		d.ThreadMode = next
		st.EditorUI.Picker.Close()
	}
	// New work in one of the user's projects picks its checkout like any task.
	if _, ownFolder := s.host.BotRoutineInfo(d.ServerID, d.BotID); !ownFolder && d.ThreadMode == agentproto.ScheduledThreadModeNewThread {
		s.schedEditorField(c, p, tx.SchedTaskFieldWorkspace(), func() {
			kit.SettingsSelect(c.Key("sched-ed-workspace"), &d.WorkspaceMode, schedEditorWorkspaceOptions(tx)).
				Label(tx.SchedTaskFieldWorkspace()).FillWidth().Disabled(st.EditorUI.EditorSaving)
		})
		s.renderSchedEditorWorkspaceDetails(c, p, tx)
	}
	s.renderSchedEditorPromptField(c, t, p, tx)
}

// renderRoutineModelRow shows the model fields only for routines that start
// new work. A routine in the chat runs on the chat's model.
func (s *Controller) renderRoutineModelRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &s.SchedTasks
	d := &st.EditorUI.Draft
	if d.ThreadMode != agentproto.ScheduledThreadModeNewThread {
		if st.EditorUI.Picker.Open {
			st.EditorUI.Picker.Close()
		}
		ui.Text(c, tx.BotsRoutineChatModelHint()).FontSize(11.5).TextColor(p.Muted)
		return
	}
	projs := s.host.ProjectsOnServer(d.ServerID)
	s.renderScheduledTaskModelAndRuntimeRow(c, p, tx, st, projs, st.EditorUI.EditorSaving)
	ui.Text(c, tx.BotsRoutineEngineHint()).FontSize(11).TextColor(p.Muted)
}

func (s *Controller) routineEditorTitle(tx locales.Messages, d *ScheduledTaskDraft) string {
	if name, _ := s.host.BotRoutineInfo(d.ServerID, d.BotID); name != "" {
		return tx.BotsRoutineEditorTitle(name)
	}
	return tx.BotsRoutineBadgeUnknown()
}
