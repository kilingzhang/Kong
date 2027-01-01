package settings

import (
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// TestScheduleDatesRoundTrip saves what the editor picked, and opens a saved
// schedule on the same day.
func TestScheduleDatesRoundTrip(t *testing.T) {
	host := &placementSettingsHost{fakeHost: newFakeHost()}
	s, tx := New(host), locales.In("en")
	ed := &s.SchedTasks.EditorUI
	save := func(change func(d *ScheduledTaskDraft)) agentproto.ScheduledTaskUpsertSchedule {
		t.Helper()
		ed.Draft = newDefaultScheduledTaskDraft(s, kit.LocalServerID)
		ed.Draft.Title, ed.Draft.Prompt, ed.Draft.ProjectID, ed.Draft.TimeOfDay = "Bill", "Send it", "project", "10:00"
		change(&ed.Draft)
		host.input = agentproto.ScheduledTaskUpsertInput{}
		s.submitScheduledTaskEditor(tx)
		return host.input.Schedule
	}
	if got := save(func(d *ScheduledTaskDraft) { d.Repeat, d.On.Day = agentproto.ScheduleTypeMonthly, "24" }); got.Type != agentproto.ScheduleTypeMonthly || got.Day != 24 || got.Month != 0 || got.TimeOfDay != "10:00" {
		t.Errorf("monthly saved as %+v", got)
	}
	if got := save(func(d *ScheduledTaskDraft) {
		d.Repeat, d.On = agentproto.ScheduleTypeYearly, kit.ScheduleDate{Month: "1", Day: "24"}
	}); got.Type != agentproto.ScheduleTypeYearly || got.Day != 24 || got.Month != 1 {
		t.Errorf("yearly saved as %+v", got)
	}
	next := time.Now().Year() + 1
	at := time.Date(next, 1, 24, 10, 0, 0, 0, time.Local)
	once := func(year int) func(d *ScheduledTaskDraft) {
		return func(d *ScheduledTaskDraft) {
			d.ScheduleModeIdx, d.Once, d.OnceTime = 1, kit.ScheduleDate{Year: strconv.Itoa(year), Month: "1", Day: "24"}, "10:00"
		}
	}
	if got := save(once(next)); got.Type != agentproto.ScheduleTypeOnce || got.RunAt != agentproto.FormatScheduledISO(at) {
		t.Errorf("once saved as %+v", got)
	}
	if got := save(once(next - 2)); got.Type != "" || ed.EditorErr != tx.SchedTaskErrOnceInvalid() {
		t.Errorf("a day in the past was saved as %+v, error %q", got, ed.EditorErr)
	}

	open := func(sched agentproto.ScheduledTaskSchedule) ScheduledTaskDraft {
		return scheduledTaskToDraft(kit.LocalServerID, agentproto.ScheduledTask{ID: "bill", Schedule: sched})
	}
	if d := open(agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeYearly, TimeOfDay: "10:00", Month: 2, Day: 29}); d.scheduleType() != agentproto.ScheduleTypeYearly || d.On.Month != "2" || d.On.Day != "29" {
		t.Errorf("yearly opens as %+v", d)
	}
	if d := open(agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeMonthly, TimeOfDay: "10:00", Day: 31}); d.scheduleType() != agentproto.ScheduleTypeMonthly || d.On.Day != "31" {
		t.Errorf("monthly opens as %+v", d)
	}
	if d := open(agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: agentproto.FormatScheduledISO(at)}); d.Once != kit.ScheduleDateOf(at) || d.OnceTime != "10:00" {
		t.Errorf("once opens as %+v", d)
	}
}

func TestScheduleDatesAreNamedInTheLanguage(t *testing.T) {
	monthly := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeMonthly, TimeOfDay: "10:00", Day: 24}
	yearly := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeYearly, TimeOfDay: "10:00", Month: 1, Day: 24}
	for _, tc := range []struct{ lang, monthly, yearly string }{
		{"en", "Monthly on day 24 at 10:00 UTC", "Yearly on Jan 24 at 10:00 UTC"},
		{"zh-Hans", "每月 24日 10:00 UTC", "每年 1月24日 10:00 UTC"},
	} {
		tx := locales.In(tc.lang)
		if got := kit.FormatScheduledTaskScheduleLabel(tx, monthly, "UTC"); got != tc.monthly {
			t.Errorf("monthly reads %q, want %q", got, tc.monthly)
		}
		if got := kit.FormatScheduledTaskScheduleLabel(tx, yearly, "UTC"); got != tc.yearly {
			t.Errorf("yearly reads %q, want %q", got, tc.yearly)
		}
	}
}

// TestScheduledTasksPageShowsEveryComputer lists the tasks of all computers,
// says which cannot be reached, and asks for a new time where one has passed.
func TestScheduledTasksPageShowsEveryComputer(t *testing.T) {
	past := agentproto.FormatScheduledISO(time.Now().Add(-time.Hour))
	host := &refreshCountHost{fakeHost: newFakeHost(), asked: map[string]int{}}
	host.motion, host.schedPage, host.schedAway = int(kit.MotionOff), true, []string{"game"}
	host.targetID = kit.LocalServerID
	host.schedTasks = map[string]ScheduledTasksServerSnapshot{
		kit.LocalServerID: {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{{ID: "bill", Title: "Send the invoice", Enabled: true,
			Schedule: agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: past}}}},
		"studio": {Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{{ID: "nightly", Title: "Nightly build"}}},
		"broken": {Err: "it did not answer"},
	}
	s, tx := New(host), locales.In("en")
	tt := ui.NewTesterWith(func() {
		s.RenderScheduledTasksPage(kit.Colors(kit.IsDark()), ScheduledTasksPageArgs{HeaderH: live.Just(float32(44))})
	}, 1000, 800, ui.TesterOptions{Now: time.Now()})
	for range 5 {
		tt.Frame()
	}
	for _, want := range []string{"Send the invoice", "Nightly build", "it did not answer", tx.SchedTaskAwayFmt("game")} {
		if !tt.HasText(want) {
			t.Errorf("the page does not say %q: %v", want, tt.Texts())
		}
	}
	if n := host.asked["broken"]; n != 0 {
		t.Errorf("a list that failed was asked for %d times while nobody did anything", n)
	}
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, tx.SchedTaskEnableLabelFmt("Send the invoice")); !ok || sw.Checked {
		t.Errorf("the switch of a task that is over: found %v, on %v", ok, sw.Checked)
	} else {
		tt.ClickAt(ui.Point{X: sw.Bounds.X + sw.Bounds.W/2, Y: sw.Bounds.Y + sw.Bounds.H/2})
	}
	tt.Frame()
	ed := &s.SchedTasks.EditorUI
	if !ed.EditorOpen || ed.Draft.EditingID != "bill" || !ed.Draft.Enabled {
		t.Fatalf("switching it on: editor open %v with %+v", ed.EditorOpen, ed.Draft)
	}
	ed.Draft.Prompt, ed.Draft.ProjectID = "Send it", "project"
	if s.submitScheduledTaskEditor(tx); ed.EditorErr != tx.SchedTaskErrOnceInvalid() {
		t.Errorf("the old time was taken, error %q", ed.EditorErr)
	}
	ed.EditorOpen = false

	s.PickScheduledTasksComputer("away")
	if tt.Frame(); tt.HasText("Nightly build") || tt.HasText(tx.SchedTaskEmptyTitle()) || !tt.HasText(tx.SchedTaskAwayFmt(s.SettingsTargetLabel(tx, "away"))) {
		t.Errorf("a computer that is not connected shows %v", tt.Texts())
	}
}

type refreshCountHost struct {
	*fakeHost
	asked map[string]int
}

func (h *refreshCountHost) RefreshScheduledTasksAsync(sid string) { h.asked[sid]++ }
