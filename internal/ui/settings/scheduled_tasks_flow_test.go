package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// flowSchedulesHost stands in for the Workflow side: a field that picks one,
// and the runs the app knows.
type flowSchedulesHost struct {
	*scheduleWindowsHost
	field  ScheduleFlowField
	tags   []string
	runs   map[string]ScheduleFlowRun
	opened []string
	models []string
}

func (h *flowSchedulesHost) RenderScheduleFlowField(c *ui.Context, _ *ui.Theme, _ kit.Palette, f ScheduleFlowField) {
	h.field = f
	ui.Text(c, "the Workflow field")
}
func (h *flowSchedulesHost) RenderScheduleFlowTag(c *ui.Context, _ *ui.Theme, _ kit.Palette, projectID string, f agentproto.ScheduledFlow) {
	h.tags = append(h.tags, projectID+" "+f.Template)
	ui.Text(c, "tag:"+f.Name)
}
func (h *flowSchedulesHost) ScheduleFlowRun(c *ui.Context, _ *ui.Theme, _ kit.Palette, id string) (ScheduleFlowRun, bool) {
	r, ok := h.runs[id]
	r.Mark = func() { ui.Text(c, "mark:"+id) }
	return r, ok
}
func (h *flowSchedulesHost) OpenFlowRun(id string) { h.opened = append(h.opened, id) }
func (h *flowSchedulesHost) EnsureScheduledTaskModelCatalogsAsync(sid string) {
	h.models = append(h.models, sid)
}

func (h *flowSchedulesHost) ScheduledTaskEntityID(serverID, device, raw string) string {
	return kit.QualifyServerEntityID(max(serverID, device), raw)
}

// TestAScheduleStartsAWorkflowInPlaceOfAChat picks a Workflow in the editor.
// What only a chat needs goes away and comes back, the agent is one of the
// computer that has the project, and the schedule is saved with it.
func TestAScheduleStartsAWorkflowInPlaceOfAChat(t *testing.T) {
	tx := locales.In("en")
	host := &flowSchedulesHost{scheduleWindowsHost: newScheduleWindowsHost()}
	s := New(host)
	tt := schedulesPageTester(s, 1280)
	s.OpenEditScheduledTaskEditor(kit.LocalServerID, agentproto.ScheduledTask{
		ID: "deps", Title: "Dependencies", Prompt: "Bring them up to date", Enabled: true, ProjectID: "project", ProjectHost: "studio", Engine: agentproto.EngineCodex,
		Model: "gpt-here", ThreadMode: agentproto.ScheduledThreadModeContinue, SessionID: "sess-1",
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"},
	})
	frames(tt)
	draft := &s.SchedTasks.EditorUI.Draft
	chat := []string{tx.SchedTaskFieldDestination(), tx.RunElsewhereRunsOn(), tx.SchedTaskFieldThread(), tx.SchedTaskBoundModelHint()}
	for _, name := range chat {
		if !tt.HasText(name) {
			t.Errorf("the editor of a chat has no %q: %q", name, tt.Texts())
		}
	}
	if f := host.field; f.Flow != nil || f.KeptOn != kit.LocalServerID || f.ProjectID != kit.QualifyServerEntityID("studio", "project") || f.Disabled {
		t.Fatalf("the field is for %+v", f)
	}

	host.field.Set(&agentproto.ScheduledFlow{Template: "builtin:small-fix", Name: "Small fix"})
	host.models = nil
	frames(tt)
	for _, name := range chat {
		if tt.HasText(name) {
			t.Errorf("a schedule of a Workflow asks for %q", name)
		}
	}
	if !tt.HasText(tx.SchedTaskFieldWorkspace()) || !tt.HasText(tx.SchedTaskFieldProject()) {
		t.Errorf("the editor lost where the runs work: %q", tt.Texts())
	}
	if draft.Model != "" || !slices.Equal(host.models, []string{"studio"}) {
		t.Errorf("the model %q of this computer stayed for a run on another, asked %v", draft.Model, host.models)
	}
	if err := tt.Click(tx.SchedTaskSaveAction()); err != nil {
		t.Fatal(err)
	}
	if len(host.saved) != 1 || host.saved[0].Flow == nil || host.saved[0].Flow.Template != "builtin:small-fix" {
		t.Fatalf("saved %+v", host.saved)
	}

	// Without one it is a chat again, and the save says so.
	s.OpenEditScheduledTaskEditor(kit.LocalServerID, agentproto.ScheduledTask{
		ID: "deps", Title: "Dependencies", Prompt: "Bring them up to date", ProjectID: "project", Engine: agentproto.EngineCodex, Model: "gpt-here",
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"},
		Flow:     &agentproto.ScheduledFlow{Template: "builtin:small-fix", Name: "Small fix", OneAtATime: true, Allowed: []string{"merge"}},
	})
	frames(tt)
	if f := host.field.Flow; f == nil || !f.OneAtATime || !slices.Equal(f.Allowed, []string{"merge"}) || draft.Model != "gpt-here" {
		t.Fatalf("the editor opened with %+v and the model %q", f, draft.Model)
	}
	host.field.Set(nil)
	frames(tt)
	if !tt.HasText(tx.SchedTaskFieldDestination()) || !tt.HasText(tx.RunElsewhereRunsOn()) {
		t.Error("without a Workflow the editor does not ask for the chat")
	}
	if err := tt.Click(tx.SchedTaskSaveAction()); err != nil {
		t.Fatal(err)
	}
	if last := host.saved[len(host.saved)-1].Flow; last == nil || last.Template != "" {
		t.Fatalf("taking it away saved %+v", last)
	}
}

// TestScheduleListShowsWhereItsWorkflowStands looks at the row of a task whose
// last run started a Workflow: how that goes, and what opens it.
func TestScheduleListShowsWhereItsWorkflowStands(t *testing.T) {
	tx, now := locales.In("en"), time.Now()
	host := &flowSchedulesHost{scheduleWindowsHost: newScheduleWindowsHost()}
	task := agentproto.ScheduledTask{
		ID: "deps", Title: "Dependencies", Prompt: "Bring them up to date", Enabled: true, ProjectID: "project", ProjectHost: "studio",
		Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"}, NextRunAt: agentproto.FormatScheduledISO(now.Add(time.Hour)),
		Flow:          &agentproto.ScheduledFlow{Template: "builtin:small-fix", Name: "Small fix"},
		LastRunStatus: agentproto.ScheduledRunStatusSucceeded, LastRunAt: agentproto.FormatScheduledISO(now.Add(-3 * time.Hour)), LastRunFlow: "flow-1", LastRunFlowHost: "studio",
	}
	show := func(w int) *ui.Tester {
		host.schedTasks = map[string]ScheduledTasksServerSnapshot{kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{task}}}
		return schedulesPageTester(New(host), w)
	}
	menu := func(tt *ui.Tester) []string {
		t.Helper()
		if err := tt.Click(tx.SchedTaskMoreActions()); err != nil {
			t.Fatal(err)
		}
		return tt.Menu()
	}

	// The run is one this app does not know: it was started, no more.
	tt := show(1280)
	if all := strings.Join(tt.Texts(), "\n"); !strings.Contains(all, tx.SchedTaskRunStatusStarted()) || strings.Contains(all, tx.SchedTaskRunStatusSucceeded()) || !strings.Contains(all, "tag:Small fix") {
		t.Fatalf("texts=%q", tt.Texts())
	}
	if want := kit.QualifyServerEntityID("studio", "project") + " builtin:small-fix"; host.tags[0] != want {
		t.Errorf("the tag is of %q, want %q", host.tags[0], want)
	}
	// It works on the computer of its project, not on the one that keeps it.
	if ctl := New(host); !tt.HasText(ctl.SettingsTargetLabel(tx, kit.LocalServerID) + " → " + ctl.SettingsTargetLabel(tx, "studio")) {
		t.Errorf("the row does not say where its runs are: %q", tt.Texts())
	}
	if slices.Contains(menu(tt), tx.SchedTaskFlowOpenRun()) {
		t.Error("the menu opens a run nobody knows")
	}

	host.runs = map[string]ScheduleFlowRun{"flow-1": {State: "Asks you", At: "You accept"}}
	tt = show(1280)
	all := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"mark:flow-1", "Asks you", "3h ago", "You accept"} {
		if !strings.Contains(all, want) {
			t.Errorf("the row has no %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("You accept"); err != nil || !slices.Equal(host.opened, []string{"flow-1"}) {
		t.Fatalf("the link opened %v: %v", host.opened, err)
	}

	// Narrow, the row says the same and its menu opens the run.
	tt = show(420)
	if !tt.HasText("Asks you") || !slices.Contains(menu(tt), tx.SchedTaskFlowOpenRun()) {
		t.Errorf("the narrow row has %q, its menu %q", tt.Texts(), tt.Menu())
	}
	if err := tt.ChooseMenuItem(tx.SchedTaskFlowOpenRun()); err != nil || len(host.opened) != 2 {
		t.Errorf("the menu opened %v: %v", host.opened, err)
	}

	// One that was skipped says why, and leads to the run it waits for.
	task.LastRunStatus, task.LastRunError = agentproto.ScheduledRunStatusSkipped, "The last run is not over yet, so this did not run."
	tt = show(1280)
	if !tt.HasText(tx.SchedTaskRunStatusSkipped()) || !tt.HasText(task.LastRunError) || !tt.HasText("You accept") || tt.HasText("Asks you") {
		t.Errorf("the skipped row has %q", tt.Texts())
	}
}
