package settings

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// failingSchedulesHost refuses to run a task.
type failingSchedulesHost struct{ *fakeHost }

func (failingSchedulesHost) RunScheduledTaskNowAsync(_, _ string, done func(agentproto.ScheduledTaskRunNowResult, error)) {
	done(agentproto.ScheduledTaskRunNowResult{}, errors.New("the agent is signed out"))
}

func scheduleListTasks(now time.Time) []agentproto.ScheduledTask {
	iso := func(d time.Duration) string { return agentproto.FormatScheduledISO(now.Add(d)) }
	daily := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00"}
	hook := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeWebhook}
	return []agentproto.ScheduledTask{
		{ID: "over", Title: "Over", Enabled: true, Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: iso(-48 * time.Hour)}, LastRunStatus: agentproto.ScheduledRunStatusSucceeded, LastRunAt: iso(-48 * time.Hour)},
		{ID: "paused", Title: "Paused one", Schedule: daily, LastRunStatus: agentproto.ScheduledRunStatusFailed},
		{ID: "later", Title: "Later", Enabled: true, Schedule: daily, NextRunAt: iso(20 * time.Hour), LastRunStatus: agentproto.ScheduledRunStatusNever},
		{ID: "hook", Title: "Hook", Enabled: true, Schedule: hook, LastRunStatus: agentproto.ScheduledRunStatusNever},
		{ID: "soon", Title: "Soon", Enabled: true, Schedule: daily, NextRunAt: iso(30*time.Minute + 5*time.Second), LastRunStatus: agentproto.ScheduledRunStatusSucceeded, LastRunAt: iso(-3 * time.Hour)},
		{ID: "failed", Title: "Failed one", Enabled: true, Schedule: daily, NextRunAt: iso(21 * time.Hour), LastRunStatus: agentproto.ScheduledRunStatusFailed, LastRunAt: iso(-time.Hour), LastRunError: "the computer did not answer"},
		{ID: "running", Title: "Running one", Enabled: true, Schedule: daily, NextRunAt: iso(22 * time.Hour), LastRunStatus: agentproto.ScheduledRunStatusRunning, LastRunAt: iso(-time.Minute)},
	}
}

// TestSchedulesAreListedByWhatComesNext checks the groups and their order, that
// the next one to run is on top of those that wait, and what a row says, wide
// and narrow.
func TestSchedulesAreListedByWhatComesNext(t *testing.T) {
	host, tx := newFakeHost(), locales.In("en")
	host.schedTasks = map[string]ScheduledTasksServerSnapshot{kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: scheduleListTasks(time.Now())}}
	for _, w := range []int{1280, 760, 420} {
		tt := schedulesPageTester(New(host), w)
		texts, at := tt.Texts(), -1
		for _, want := range []string{
			tx.SchedTaskGroupFailed(), "Failed one", "the computer did not answer",
			tx.SchedTaskRunStatusRunning(), "Running one",
			tx.SchedTaskGroupNext(), "Soon", "Later",
			tx.SchedTaskGroupOnRequest(), "Hook",
			tx.SchedTaskStatusPaused(), "Paused one",
			tx.SchedTaskStatusFinished(), "Over",
		} {
			next := slices.Index(texts[at+1:], want)
			if next < 0 {
				t.Fatalf("%d wide: no %q after %d in %q", w, want, at, texts)
			}
			at += next + 1
		}
		if all := strings.Join(texts, "\n"); !strings.Contains(all, "in 30") || !strings.Contains(all, "3h ago") || !strings.Contains(all, tx.SchedTaskNeverRun()) {
			t.Errorf("%d wide: the rows do not say when tasks ran and will run: %q", w, texts)
		}
		if columns := slices.Contains(texts, tx.SchedTaskColumnNext()); columns != (w > 640) {
			t.Errorf("%d wide: names of columns show = %v", w, columns)
		}
	}
}

// TestScheduleRowOpensTheEditorAndItsMenu presses a row, and takes from its
// menu what a task of its kind offers.
func TestScheduleRowOpensTheEditorAndItsMenu(t *testing.T) {
	host, tx := newFakeHost(), locales.In("en")
	tasks := scheduleListTasks(time.Now())
	hook, soon := tasks[3], tasks[4]
	show := func(task agentproto.ScheduledTask) *Controller {
		host.schedTasks = map[string]ScheduledTasksServerSnapshot{kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{task}}}
		return New(host)
	}

	s := show(soon)
	tt := schedulesPageTester(s, 1280)
	if err := tt.Click("Soon"); err != nil {
		t.Fatal(err)
	}
	if ed := s.SchedTasks.EditorUI; !ed.EditorOpen || ed.Draft.EditingID != "soon" {
		t.Fatalf("pressing the row opened %v %q", ed.EditorOpen, ed.Draft.EditingID)
	}

	for _, tc := range []struct {
		task agentproto.ScheduledTask
		menu []string
	}{
		{soon, []string{tx.SchedTaskEditAction(), tx.SchedTaskRunNowAction(), tx.SchedTaskDeleteAction()}},
		{hook, []string{tx.SchedTaskEditAction(), tx.SchedTaskDeliveriesAction(), tx.SchedTaskDeleteAction()}},
	} {
		s := show(tc.task)
		tt := schedulesPageTester(s, 420)
		if err := tt.Click(tx.SchedTaskMoreActions()); err != nil {
			t.Fatal(err)
		}
		menu := slices.DeleteFunc(tt.Menu(), func(item string) bool { return strings.Trim(item, "-") == "" })
		if !slices.Equal(menu, tc.menu) {
			t.Errorf("the menu of %q has %q, want %q", tc.task.Title, menu, tc.menu)
		}
		if err := tt.ChooseMenuItem(tx.SchedTaskDeleteAction()); err != nil {
			t.Fatal(err)
		}
		if st := s.SchedTasks; !st.DeleteOpen || st.DeleteTaskID != tc.task.ID || st.EditorUI.EditorOpen {
			t.Errorf("delete asks about %q, open=%v, editor=%v", st.DeleteTaskID, st.DeleteOpen, st.EditorUI.EditorOpen)
		}
	}
}

// TestScheduleSaysWhyItDidNotRun checks that a refused run says so in the row
// that was asked, until it is asked again.
func TestScheduleSaysWhyItDidNotRun(t *testing.T) {
	host, tx := failingSchedulesHost{newFakeHost()}, locales.In("en")
	host.schedTasks = map[string]ScheduledTasksServerSnapshot{kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: scheduleListTasks(time.Now())[4:5]}}
	s := New(host)
	tt := schedulesPageTester(s, 1280)
	if err := tt.Click(tx.SchedTaskRunNowAction()); err != nil {
		t.Fatal(err)
	}
	if tt.Frame(); !tt.HasText("the agent is signed out") || len(host.toasts) > 0 || s.SchedTasks.BusyTaskKeys["local:soon"] {
		t.Fatalf("texts=%q toasts=%q busy=%v", tt.Texts(), host.toasts, s.SchedTasks.BusyTaskKeys)
	}
	s.EnterScheduledTasksPage()
	if tt.Frame(); tt.HasText("the agent is signed out") {
		t.Error("the reason stays when the page is opened again")
	}
}

// TestSchedulesNameTheirComputer checks that the rows of several computers say
// which one has the task, and that one that fails does not hide the others.
func TestSchedulesNameTheirComputer(t *testing.T) {
	host := newFakeHost()
	tasks := scheduleListTasks(time.Now())
	host.schedAway = []string{"attic"}
	host.schedTasks = map[string]ScheduledTasksServerSnapshot{
		kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: tasks[4:5]},
		"studio":          {Loaded: true, TimeZone: "UTC", Tasks: tasks[2:3]},
		"cellar":          {Err: "no answer"},
	}
	s := New(host)
	tt := schedulesPageTester(s, 1280)
	studio := s.SettingsTargetLabel(locales.In("en"), "studio")
	all := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"Soon", "Later", studio, "no answer", "attic"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %q", want, tt.Texts())
		}
	}
	s.PickScheduledTasksComputer("studio")
	if tt.Frame(); tt.HasText("Soon") || !tt.HasText("Later") || strings.Contains(strings.Join(tt.Texts(), "\n"), "attic") {
		t.Errorf("with one computer picked the page has %q", tt.Texts())
	}
}
