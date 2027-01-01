package bots

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// A routine is given to a Workflow on its own page. Only what changed is sent,
// and taking the Workflow away sends an empty one, which gives the routine
// back to the Bot.
func TestARoutineStartsAWorkflow(t *testing.T) {
	app, _, tt := showRoutine(t, briefRoutine())
	if tt.HasText(tx.FlowTitle()) {
		t.Fatalf("a routine of the Bot itself names a Workflow: %v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	if app.flow.Flow() != nil || app.flow.Set == nil || app.flow.Disabled() {
		t.Fatalf("the field begins as %+v", app.flow)
	}
	set := func(f *agentproto.BotRoutineFlow) {
		app.flow.Set(f)
		frames(tt)
	}
	set(&agentproto.BotRoutineFlow{Template: "builtin:report", Name: "Report", ProjectID: "p-kong", Project: "Kong", Allowed: []string{"send"}})
	shot(tt, "routine-edit.png")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","flow":{"template":"builtin:report","name":"Report","project_id":"p-kong","project":"Kong","allowed":["send"]}}`)

	// The page shows it, with the project its runs work in.
	if !tt.HasText(tx.FlowTitle()) || !tt.HasText("Report") || !tt.HasText("Kong") {
		t.Fatalf("the page lacks its Workflow: %v", tt.Texts())
	}

	// The same one again, with the yes in another order, is no change.
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	set(&agentproto.BotRoutineFlow{Template: "builtin:report", Name: "Report", ProjectID: "p-kong", Project: "Kong", Allowed: []string{"send"}})
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app)

	// Another project alone is one, and so is a yes that is taken back.
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	set(&agentproto.BotRoutineFlow{Template: "builtin:report", Name: "Report", Allowed: []string{"send"}})
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","flow":{"template":"builtin:report","name":"Report","allowed":["send"]}}`)
	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	set(&agentproto.BotRoutineFlow{Template: "builtin:report", Name: "Report"})
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","flow":{"template":"builtin:report","name":"Report"}}`)

	click(t, tt, ui.RoleButton, tx.BotsRoutineEdit())
	set(nil)
	click(t, tt, ui.RoleButton, tx.BotsSave())
	wantCalls(t, app, `routines.save {"id":"rt_1","flow":{"template":""}}`)
	if tt.HasText(tx.FlowTitle()) {
		t.Fatalf("the page still names a Workflow: %v", tt.Texts())
	}
}

// Every run of a routine leads to the Workflow run it started, and says where
// that one stands, as long as the app knows it.
func TestTheRunsOfARoutineLeadToTheirWorkflows(t *testing.T) {
	r := briefRoutine()
	r.Flow = &agentproto.BotRoutineFlow{Template: "builtin:report", Name: "Report", ProjectID: "p-kong", Project: "Kong"}
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.Routines = true, []agentproto.BotRoutineView{r} }))
	begun := time.Now().Add(-30 * time.Minute).UnixMilli()
	app.detail = agentproto.BotRoutineDetail{BotRoutineView: r, Runs: []agentproto.BotRoutineRun{
		{ID: "run_3", Cause: agentproto.BotTriggerSchedule, Status: agentproto.BotRunRunning, StartedAtMs: begun, FlowID: "f-3"},
		{ID: "run_2", Cause: agentproto.BotTriggerSchedule, Status: agentproto.BotRunSucceeded, StartedAtMs: begun - 86_400_000, FinishedAtMs: begun - 86_000_000, FlowID: "f-gone"},
		{ID: "run_1", Cause: "test", Status: agentproto.BotRunSucceeded, StartedAtMs: begun - 2*86_400_000, FinishedAtMs: begun - 2*86_000_000},
	}}
	app.flows = map[string]string{"f-3": "Asks you · Draft"}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, r.Name)
	shot(tt, "routine-page.png")
	// The first says where it stands, the second is not known any more, and
	// the third had none.
	if !tt.HasText("Asks you · Draft") || !tt.HasText(tx.SchedTaskFlowOpenRun()) {
		t.Fatalf("texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, "Asks you · Draft")
	click(t, tt, ui.RoleButton, tx.SchedTaskFlowOpenRun())
	if !slices.Equal(app.flowOpens, []string{"f-3", "f-gone"}) {
		t.Fatalf("the tags opened %v", app.flowOpens)
	}
}
