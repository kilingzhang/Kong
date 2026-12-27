package bots

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// briefRoutine runs at a time of day, twice a week.
func briefRoutine() agentproto.BotRoutineView {
	return agentproto.BotRoutineView{BotRoutine: agentproto.BotRoutine{
		ID: "rt_1", BotID: "b1", Name: "Morning brief", Enabled: true, Instruction: "Sum up my day.",
		Triggers: []agentproto.BotTrigger{{ID: "t_1", Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:30", Weekdays: []int{1, 3}}},
	}}
}

// showRoutine opens the page of r.
func showRoutine(t *testing.T, r agentproto.BotRoutineView) (*fakeApp, *Controller, *ui.Tester) {
	t.Helper()
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.Routines = true, []agentproto.BotRoutineView{r} }))
	app.detail = agentproto.BotRoutineDetail{BotRoutineView: r}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, r.Name)
	app.takeCalls()
	return app, ctl, tt
}

func wantCalls(t *testing.T, app *fakeApp, want ...string) {
	t.Helper()
	if got := app.takeCalls(); !slices.Equal(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

// A routine is changed on its own page, and only what changed is sent.
func TestEditARoutine(t *testing.T) {
	app, _, tt := showRoutine(t, briefRoutine())
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	retype(t, tt, tx.BotsFieldName(), "Evening brief")
	retype(t, tt, tx.BotsRoutineInstruction(), "Keep it short.")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","name":"Evening brief","instruction":"Keep it short."}`)
	if !tt.HasText("Evening brief") || !tt.HasText("Keep it short.") || tt.HasText(tx.BotsRoutineEditTitle()) {
		t.Fatalf("the page should show what was saved, texts=%v", tt.Texts())
	}

	// Every day instead of two of them.
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	for _, day := range []string{tx.SchedTaskWeekdayTu(), tx.SchedTaskWeekdayTh(), tx.SchedTaskWeekdayFr(), tx.SchedTaskWeekdaySa(), tx.SchedTaskWeekdaySu()} {
		click(t, tt, ui.RoleButton, day)
	}
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","triggers":[{"id":"t_1","type":"schedule","time_of_day":"08:30"}]}`)

	// Every two hours instead of at a time.
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	click(t, tt, ui.RoleRadio, tx.SchedTaskModeInterval())
	retype(t, tt, tx.BotsTriggerEvery(), "2")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","triggers":[{"id":"t_1","type":"schedule","every_minutes":120}]}`)

	// Nothing changed, so nothing is sent.
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app)
	if tt.HasText(tx.BotsRoutineEditTitle()) {
		t.Fatal("the fields stay open")
	}
}

// A routine that was deleted elsewhere leaves a page without a menu: the Bot's
// own menu would delete the Bot.
func TestDeletedRoutineHasNoMenu(t *testing.T) {
	app, _, tt := showRoutine(t, briefRoutine())
	app.Bots().ApplyList(kit.LocalServerID, agentproto.BotListResult{Bots: []agentproto.BotView{bot("b1", "Assistant", primary)}})
	tt.Frame()
	if !tt.HasText(tx.BotsRoutineGone()) {
		t.Fatalf("the page should say that the routine is gone, texts=%v", tt.Texts())
	}
	for _, name := range []string{"Assistant", "Morning brief"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsMoreActions(name)); ok {
			t.Errorf("the page still has the menu of %s", name)
		}
	}
}

// What the user wrote survives a failed save and a closed profile, and Cancel
// asks before it drops anything.
func TestRoutineDraftStays(t *testing.T) {
	app, ctl, tt := showRoutine(t, briefRoutine())
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	retype(t, tt, tx.BotsFieldName(), " ")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if !tt.HasText(tx.BotsRoutineNeedsName()) {
		t.Fatalf("texts=%v", tt.Texts())
	}
	retype(t, tt, tx.BotsFieldName(), "Evening brief")
	app.fail["routines.save"] = errors.New("the computer is asleep")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if !tt.HasText("the computer is asleep") || !tt.HasText(tx.BotsRoutineEditTitle()) {
		t.Fatalf("a failure should stay on the page, texts=%v", tt.Texts())
	}

	click(t, tt, ui.RoleButton, tx.BotsProfileClose())
	click(t, tt, ui.RoleButton, tx.BotsScreen())
	click(t, tt, ui.RoleButton, "Morning brief")
	if ed := ctl.pages[kit.LocalServerID+"/b1"].drafts["rt_1"]; ed == nil || ed.name != "Evening brief" || !tt.HasText(tx.BotsRoutineEditTitle()) {
		t.Fatalf("the draft is gone, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsCancel())
	if !tt.HasText(tx.BotsRoutineDiscardTitle()) {
		t.Fatalf("Cancel should ask first, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsRoutineDiscard())
	if tt.HasText(tx.BotsRoutineEditTitle()) || !tt.HasText("Morning brief") {
		t.Fatalf("texts=%v", tt.Texts())
	}

	// Without a change there is nothing to ask, and Escape leaves as well.
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	tt.Key(0, ui.KeyEscape)
	frames(tt)
	if ctl.confirm.open || tt.HasText(tx.BotsRoutineEditTitle()) || !ctl.profileOpen {
		t.Fatalf("Escape should leave the fields only, texts=%v", tt.Texts())
	}
}

// Several things can start a routine, and what the page cannot show stays.
func TestRoutineTriggers(t *testing.T) {
	r := briefRoutine()
	r.Triggers = append(r.Triggers,
		agentproto.BotTrigger{ID: "t_2", Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFailed}, Project: "website"},
		agentproto.BotTrigger{ID: "t_3", Type: agentproto.BotTriggerWatch, URL: "https://example.com/menu", InBrowser: true, Pattern: "soup", EveryMinutes: 90},
		agentproto.BotTrigger{ID: "t_4", Type: agentproto.BotTriggerSchedule, RunAt: "2026-01-31T09:00:00+01:00"},
	)
	app, ctl, tt := showRoutine(t, r)
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	ed := ctl.pages[kit.LocalServerID+"/b1"].drafts["rt_1"]
	if in, changed := ed.input(); changed {
		t.Fatalf("nothing changed yet, got %+v", in)
	}
	click(t, tt, ui.RoleButton, tx.BotsTriggerRemove(tx.BotsTriggerSchedule()))
	click(t, tt, ui.RoleCheckBox, tx.BotsWhenEvent(agentproto.BotEventSessionFinished))
	run(t, app.menus["bot-trigger-kinds"](), tx.BotsWhenWebhook())
	frames(tt)
	if got := labels(app.menus["bot-trigger-kinds"]()); strings.Contains(got, tx.BotsWhenWebhook()) {
		t.Fatalf("one webhook is enough: %s", got)
	}
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","triggers":[`+
		`{"id":"t_2","type":"kong_event","events":["session_failed","session_finished"],"project":"website"},`+
		`{"id":"t_3","type":"watch","every_minutes":90,"url":"https://example.com/menu","in_browser":true,"pattern":"soup"},`+
		`{"id":"t_4","type":"schedule","run_at":"2026-01-31T09:00:00+01:00"},{"type":"webhook"}]}`)
}

func TestRoutineByTheMonthAndTheYear(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	ed := editRoutine(briefRoutine().BotRoutine, now)
	ed.add(agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "10:00", Month: 2, Day: 29}, now)
	te := ed.triggers[1]
	if got := te.trigger(); got.Month != 2 || got.Day != 29 || got.Weekdays != nil || te.repeat != agentproto.ScheduleTypeYearly {
		t.Fatalf("opened and saved as %+v", got)
	}
	te.repeat, te.on.Day = agentproto.ScheduleTypeMonthly, "31"
	if got := te.trigger(); got.Month != 0 || got.Day != 31 {
		t.Errorf("monthly saved as %+v", got)
	}
	te.repeat = agentproto.ScheduleTypeFixedTime
	if got := te.trigger(); got.Month != 0 || got.Day != 0 || got.TimeOfDay != "10:00" {
		t.Errorf("weekly saved as %+v", got)
	}
}

func TestRoutineProblems(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	every := agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, EveryMinutes: 30}
	daily := agentproto.BotTrigger{Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:00"}
	page := agentproto.BotTrigger{Type: agentproto.BotTriggerWatch}
	event := agentproto.BotTrigger{Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventDeviceOnline}}
	for name, tc := range map[string]struct {
		trigger agentproto.BotTrigger
		change  func(*triggerEdit)
		want    string
	}{
		"too often":       {every, func(te *triggerEdit) { te.pace = "2" }, tx.BotsRoutineScheduleTooOften()},
		"not a number":    {every, func(te *triggerEdit) { te.pace = "often" }, tx.BotsRoutineScheduleTooOften()},
		"page too often":  {page, func(te *triggerEdit) { te.url, te.pace, te.unit = "example.com", "10", 0 }, tx.BotsRoutineTooOften(15)},
		"no page":         {page, func(*triggerEdit) {}, tx.BotsRoutineNeedsSource()},
		"page in short":   {page, func(te *triggerEdit) { te.url = "example.com/menu" }, ""},
		"no event":        {event, func(te *triggerEdit) { te.events = nil }, tx.BotsRoutineNeedsEvent()},
		"a moment passed": {daily, func(te *triggerEdit) { te.mode, te.once = scheduleOnce, now.Add(-time.Minute) }, tx.BotsRoutinePast()},
		"a moment ahead":  {daily, func(te *triggerEdit) { te.mode = scheduleOnce }, ""},
	} {
		ed := editRoutine(briefRoutine().BotRoutine, now)
		ed.add(tc.trigger, now)
		tc.change(ed.triggers[1])
		in, _ := ed.input()
		if got := ed.problem(tx, in, now); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestKeepLines(t *testing.T) {
	got := keepLines("One\ntwo\n\n- three\n- four\n```\na\nb\n```\nfive")
	if want := "One  \ntwo\n\n- three  \n- four  \n```\na\nb\n```\nfive"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}
