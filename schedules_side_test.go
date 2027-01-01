package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// TestSchedulesAreASideOfTheApp turns to the scheduled tasks from the column,
// looks at each kind of schedule in the editor, and goes back and forward.
func TestSchedulesAreASideOfTheApp(t *testing.T) {
	a, h, tt, tx := newTasksTestApp(t)
	next := func(s agentproto.ScheduledTaskSchedule) string {
		return agentproto.FormatScheduledISO(*agentproto.NextScheduledRunAt(s, time.Now()))
	}
	task := func(id, title string, s agentproto.ScheduledTaskSchedule) agentproto.ScheduledTask {
		return agentproto.ScheduledTask{ID: id, Title: title, Prompt: "Do it and report.", Enabled: true, ProjectID: "proj-1", Engine: agentproto.EngineCodex, Schedule: s, NextRunAt: next(s)}
	}
	list := []agentproto.ScheduledTask{
		task("monthly", "Log the hours", agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeMonthly, TimeOfDay: "10:00", Day: 31}),
		task("yearly", "Renew the domain", agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeYearly, TimeOfDay: "09:30", Month: 2, Day: 29}),
		task("once", "Send the invoice", agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: agentproto.FormatScheduledISO(time.Now().AddDate(0, 1, 0))}),
	}
	h.gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: list, TimeZone: "UTC"}, nil
	})
	layout := a.wsCtrl().EnsureLayout
	clickNamed(t, tt, ui.RoleTab, tx.SidesSchedules())
	waitTasks(t, tt, "the scheduled tasks", func() bool { return tt.HasText("Log the hours") && tt.HasText("Renew the domain") })
	if !layout().InSchedules() || a.settings.Window.InWindowOpen {
		t.Fatalf("on the side %q", layout().Side())
	}
	if got := a.prefs.Interface.StartSide; got != kit.WindowKindSchedules {
		t.Errorf("the next start opens on %q", got)
	}
	shotTasks(tt, "schedules-page")

	// Opening and closing Settings leaves the editor alone.
	for _, kind := range list {
		a.settings.OpenEditScheduledTaskEditor(localServerID, kind)
		settleTasks(tt)
		ed := &a.settings.SchedTasks.EditorUI
		ed.EditorScroll.ScrollTo(0, 10_000)
		settleTasks(tt)
		shotTasks(tt, "schedules-editor-"+kind.ID)
		a.settings.ClearTransientDialogs()
		if !ed.EditorOpen {
			t.Fatal("Settings closed the editor of the page")
		}
		if want := map[string]string{"monthly": tx.SchedTaskShortMonthHint(), "yearly": tx.SchedTaskLeapDayHint()}[kind.ID]; want != "" && !tt.HasText(want) {
			t.Errorf("%s does not say %q: %v", kind.ID, want, tt.Texts())
		}
		ed.EditorOpen = false
		settleTasks(tt)
	}

	if !a.chatCtrl().NavigateHistory(-1) || layout().InSchedules() {
		t.Fatalf("back stays on the side %q", layout().Side())
	}
	if !a.chatCtrl().NavigateHistory(1) || !layout().InSchedules() {
		t.Fatalf("forward goes to the side %q", layout().Side())
	}

	// A window made as narrow as a phone keeps the page, with a way back.
	tt.Resize(420, 800)
	settleTasks(tt)
	if !layout().InSchedules() || !tt.HasText("Log the hours") || !tt.HasText(tx.CatScheduledTasks()) {
		t.Errorf("the narrow window shows %v", tt.Texts())
	}
	shotTasks(tt, "schedules-narrow")
	tt.Resize(760, 800)
	settleTasks(tt)
	shotTasks(tt, "schedules-medium")
	tt.Resize(1280, 800)
	settleTasks(tt)

	// Links to them lead to the page, and Settings does not list them.
	a.showSide("")
	(&sidebarHost{a: a}).OpenScheduledTasks()
	if settleTasks(tt); !layout().InSchedules() || a.settings.Window.InWindowOpen {
		t.Errorf("the command opens the side %q", layout().Side())
	}
}
