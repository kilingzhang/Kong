//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// routine saves a routine as its editor does.
func (e *botFlowEnv) routine(t *testing.T, in agentproto.BotRoutineSaveInput) agentproto.BotRoutineView {
	t.Helper()
	in.BotID = e.bot.ID
	v, err := e.svc.SaveBotRoutine(context.Background(), in)
	if err != nil {
		t.Fatalf("SaveBotRoutine: %v", err)
	}
	return v
}

// flowRoutine is a routine whose runs a Workflow does, on a schedule and by a
// webhook.
func (e *botFlowEnv) flowRoutine(t *testing.T) agentproto.BotRoutineView {
	t.Helper()
	name, instruction := "Libraries", "Update the libraries."
	return e.routine(t, agentproto.BotRoutineSaveInput{
		Name: &name, Instruction: &instruction,
		Triggers: []agentproto.BotTrigger{schedule(agentproto.BotTrigger{EveryMinutes: 60}), {Type: agentproto.BotTriggerWebhook}},
		Flow:     &agentproto.BotRoutineFlow{Template: flow.BuiltInSmallFix, ProjectID: e.projectID(t), Allowed: []string{"merge", "build", "gone"}},
	})
}

func (e *botFlowEnv) projectID(t *testing.T) string {
	t.Helper()
	id, host, err := e.svc.projectNamed(context.Background(), "Kong")
	if err != nil || host != "" {
		t.Fatalf("the project: %q, %v", host, err)
	}
	return id
}

// flowOfRun waits until a routine's newest run has its Workflow under way.
func (e *botFlowEnv) flowOfRun(t *testing.T, routineID string) agentproto.BotRoutineRun {
	t.Helper()
	var run agentproto.BotRoutineRun
	botWait(t, "the routine's Workflow to begin", func() bool {
		d := e.detail(t, routineID)
		if len(d.Runs) > 0 {
			run = d.Runs[0]
		}
		return run.FlowID != ""
	})
	return run
}

// TestARoutineRunsAWorkflow: its instruction is what the run is to reach, the
// run belongs to the bot and names the routine, and the routine's run is over
// with it. One that is not over keeps the next from starting.
func TestARoutineRunsAWorkflow(t *testing.T) {
	env := newBotFlowEnv(t)
	r := env.flowRoutine(t)
	if f := r.Flow; f == nil || f.Name != "Small fix" || f.Project != "Kong" || !slices.Equal(f.Allowed, []string{"merge"}) {
		t.Fatalf("saved %+v", r.Flow)
	}
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	run := env.flowOfRun(t, r.ID)
	in := env.engine.last(t, 1)
	if in.Template != flow.BuiltInSmallFix || in.Name != "Libraries" || in.ProjectID != r.Flow.ProjectID || !slices.Equal(in.Allowed, []string{"merge"}) || in.From != env.bot.ChatSessionID {
		t.Errorf("begun with %+v", in)
	}
	if in.Wanted != "Update the libraries." {
		t.Errorf("it is to reach %q", in.Wanted)
	}
	if want := (agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: env.bot.ID, Title: "Watcher", Own: true, Routine: r.ID}); in.Owner != want {
		t.Errorf("it belongs to %+v", in.Owner)
	}
	if by := env.engine.by[0]; by.Kind != agentproto.IssueByBot || by.ID != env.bot.ID {
		t.Errorf("started by %+v", by)
	}
	// What the chats of its nodes use counts for the routine.
	worker := agentproto.Session{BotID: env.bot.ID}
	worker.Lineage.Kind, worker.Schedulers.Flow = agentproto.LineageKindFlowNode, &agentproto.FlowSeat{Flow: run.FlowID}
	if kind, owner := env.svc.botTurnOwner(worker, TurnOutcome{}); kind != agentproto.BotUsageRoutine || owner != r.ID {
		t.Errorf("a node's turn counts as %s of %q", kind, owner)
	}
	worker.Schedulers.Flow = &agentproto.FlowSeat{Flow: "flow_gone"}
	if kind, _ := env.svc.botTurnOwner(worker, TurnOutcome{}); kind != agentproto.BotUsageWork {
		t.Errorf("a node of no run counts as %s", kind)
	}
	env.noHelpers(t)
	env.noPrompts(t, 0, "a routine's Workflow began")
	if runs, _ := env.svc.botFlowList(t.Context(), env.bot.ID); len(runs) != 1 || runs[0].Routine != "Libraries" {
		t.Errorf("the bot sees %+v", runs)
	}

	// While it is not over nothing starts beside it; what came meanwhile
	// starts the next, with what it said.
	if err := env.svc.TestBotRoutine(r.ID); !errors.Is(err, errBotRoutineRunning) {
		t.Errorf("a second one = %v", err)
	}
	if status, _ := env.svc.TriggerBotWebhook(r.ID, env.detail(t, r.ID).Webhook.Key, WebhookRequest{Method: "POST", BodyText: "zlib 1.4 is out"}); status != 202 {
		t.Fatalf("webhook = %d", status)
	}
	env.later(10 * time.Minute)
	env.engine.last(t, 1)
	if d := env.detail(t, r.ID); !d.Running || d.Runs[0].Status != agentproto.BotRunRunning {
		t.Fatalf("it runs on: %+v", d.Runs)
	}

	env.driver.push(botTurnStep{reply: "Done.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}})
	env.kong(t, run.FlowID, endRecord("Done"))
	botWait(t, "the next run", func() bool { d := env.detail(t, r.ID); return len(d.Runs) == 2 && d.Runs[0].FlowID != "" })
	d := env.detail(t, r.ID)
	if first := d.Runs[1]; first.Status != agentproto.BotRunSucceeded || first.Error != "" || first.FlowID != run.FlowID || first.FinishedAtMs == 0 {
		t.Errorf("the first run %+v", first)
	}
	mustContain(t, "the second is to reach", env.engine.last(t, 2).Wanted, "Update the libraries.", "What started this run:", "zlib 1.4 is out", "This text comes from outside.")
	mustContain(t, "the bot hears", env.waitPrompts(t, 1)[0], `which your routine "Libraries" began`, `reached the end "Done"`, "decide with say")

	// Somebody ends the second one: the routine's run did not succeed.
	env.engine.over(t, d.Runs[0].FlowID)
	runs := env.waitRuns(t, r.ID, 2)
	if runs[0].Status != agentproto.BotRunFailed || runs[0].Error != agentproto.BotRunErrStopped {
		t.Errorf("ended by hand: %+v", runs[0])
	}
}

// TestARoutineWhoseWorkflowCannotStartSaysSo: the run fails with the reason and
// the user hears it; a Workflow that was deleted does so too.
func TestARoutineWhoseWorkflowCannotStartSaysSo(t *testing.T) {
	env := newBotFlowEnv(t)
	r := env.flowRoutine(t)
	env.engine.err = errors.New("the disk is full")
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	runs := env.waitRuns(t, r.ID, 1)
	if runs[0].Status != agentproto.BotRunFailed || runs[0].Error != "the disk is full" || runs[0].FlowID != "" {
		t.Errorf("the run %+v", runs[0])
	}
	botWait(t, "the user to hear of it", func() bool { return strings.Contains(strings.Join(env.reports(), "\n"), "the disk is full") })
	env.engine.err = nil

	tpl, err := env.engine.mod.Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	tpl.ID, tpl.BuiltIn, tpl.Name = "", false, "Mine"
	if tpl, err = env.engine.mod.SaveTemplate(tpl, "Made."); err != nil {
		t.Fatal(err)
	}
	env.routine(t, agentproto.BotRoutineSaveInput{ID: r.ID, Flow: &agentproto.BotRoutineFlow{Template: tpl.ID}})
	if err := env.engine.mod.DeleteTemplate(tpl.ID); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	if runs = env.waitRuns(t, r.ID, 2); runs[0].Status != agentproto.BotRunFailed || !strings.Contains(runs[0].Error, "deleted") {
		t.Errorf("without its Workflow: %+v", runs[0])
	}
	// It can still be changed otherwise, and given back to helpers.
	name := "Later"
	if v := env.routine(t, agentproto.BotRoutineSaveInput{ID: r.ID, Name: &name, Flow: &agentproto.BotRoutineFlow{Template: tpl.ID}}); v.Name != "Later" || v.Flow == nil || v.Flow.Name != "Mine" {
		t.Errorf("changed otherwise: %+v", v)
	}
	if v := env.routine(t, agentproto.BotRoutineSaveInput{ID: r.ID, Name: &name}); v.Flow == nil {
		t.Error("a save that says nothing of the Workflow took it away")
	}
	if v := env.routine(t, agentproto.BotRoutineSaveInput{ID: r.ID, Flow: &agentproto.BotRoutineFlow{}}); v.Flow != nil {
		t.Errorf("taken away it is %+v", v.Flow)
	}
	bad := agentproto.BotRoutineSaveInput{ID: r.ID, BotID: env.bot.ID, Flow: &agentproto.BotRoutineFlow{Template: "nothing"}}
	_, err = env.svc.SaveBotRoutine(context.Background(), bad)
	wantInvalid(t, err, "workflow")
	bad.Flow = &agentproto.BotRoutineFlow{Template: flow.BuiltInSmallFix, ProjectID: "proj-none"}
	if _, err = env.svc.SaveBotRoutine(context.Background(), bad); err == nil {
		t.Error("a project that is not there was saved")
	}
}

// TestARoutinesRunOutlivesKong: after a restart the run is known by the
// routine's run that began it, and one that was cut off before it began fails.
func TestARoutinesRunOutlivesKong(t *testing.T) {
	env := newBotFlowEnv(t)
	r := env.flowRoutine(t)
	if err := env.svc.TestBotRoutine(r.ID); err != nil {
		t.Fatal(err)
	}
	run := env.flowOfRun(t, r.ID)
	// Kong went away between the start and the note of it.
	env.svc.noteRoutineFlow(run.ID, "")
	env.later(10 * time.Minute)
	if d := env.detail(t, r.ID); !d.Running || d.Runs[0].FlowID != run.FlowID {
		t.Fatalf("found again: %+v", d.Runs[0])
	}
	// It ended while nobody listened.
	env.svc.noteRoutineFlow(run.ID, "")
	env.driver.push(botTurnStep{reply: "Ok.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}})
	env.kong(t, run.FlowID, endRecord("Done"))
	env.later(time.Minute)
	if runs := env.waitRuns(t, r.ID, 1); runs[0].Status != agentproto.BotRunSucceeded || runs[0].FlowID != run.FlowID {
		t.Fatalf("over meanwhile: %+v", runs[0])
	}

	m := env.svc.bots
	m.mu.Lock()
	rec := m.routines[r.ID]
	rec.Runs = append(rec.Runs, agentproto.BotRoutineRun{ID: "run_cut", Cause: agentproto.BotTriggerSchedule, Status: agentproto.BotRunRunning, StartedAtMs: env.clock.Now().UnixMilli()})
	m.mu.Unlock()
	env.later(time.Minute)
	if !env.detail(t, r.ID).Running {
		t.Fatal("a run that has just begun is not lost")
	}
	env.later(botRunStartGrace)
	if d := env.detail(t, r.ID); d.Running || d.Runs[0].Error != agentproto.BotRunErrPassed {
		t.Fatalf("one that never began: %+v", d.Runs[0])
	}
}

// TestABotGivesItsRoutineAWorkflow: in a turn the user directs, by its name,
// and never with a yes ahead to what reaches others.
func TestABotGivesItsRoutineAWorkflow(t *testing.T) {
	env := newBotFlowEnv(t)
	save := func(text, args string) (string, error) {
		t.Helper()
		var out string
		var err error
		env.inTurn(t, text, func(chatID string) { out, err = callRoutine(env.svc, chatID, args) })
		return out, err
	}
	const triggers = `"triggers":[{"type":"schedule","every_minutes":90}]`
	out, err := save("Every so often", `{"action":"save","routine":{"name":"Libraries","instruction":"Update them.",`+triggers+`,"workflow":"Small fix","project":"Kong"}}`)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the tool's answer", out, "Small fix")
	id := env.view(t, env.bot.ID).Routines[0].ID
	has := func() *agentproto.BotRoutineFlow { return env.detail(t, id).Flow }
	if f := has(); f == nil || f.Template != flow.BuiltInSmallFix || f.Project != "Kong" || len(f.Allowed) != 0 {
		t.Fatalf("saved %+v", f)
	}
	change := func(routine string) string { return `{"action":"save","id":"` + id + `","routine":` + routine + `}` }
	if _, err = save("", change(`{"workflow":"Development"}`)); !errors.Is(err, errBotNotAsked) {
		t.Errorf("in a turn nobody directs = %v", err)
	}
	if _, err = save("Elsewhere", change(`{"project":"none"}`)); err != nil || has().ProjectID != "" || has().Template != flow.BuiltInSmallFix {
		t.Errorf("without a project: %+v, %v", has(), err)
	}
	if _, err = save("Another name", change(`{"name":"Deps"}`)); err != nil || has() == nil {
		t.Errorf("after another name: %+v, %v", has(), err)
	}
	// What the user said yes to counts for the Workflow they said it of.
	env.routine(t, agentproto.BotRoutineSaveInput{ID: id, Flow: &agentproto.BotRoutineFlow{Template: flow.BuiltInSmallFix, Allowed: []string{"merge"}}})
	if _, err = save("In Kong", change(`{"project":"Kong"}`)); err != nil || !slices.Equal(has().Allowed, []string{"merge"}) {
		t.Errorf("another project: %+v, %v", has(), err)
	}
	if _, err = save("The big one", change(`{"workflow":"development"}`)); err != nil || has().Name != "Development" || len(has().Allowed) != 0 {
		t.Errorf("another Workflow: %+v, %v", has(), err)
	}
	_, err = save("x", change(`{"workflow":"Sweep"}`))
	wantInvalid(t, err, "workflow")
	if _, err = save("Plain again", change(`{"workflow":"none"}`)); err != nil || has() != nil {
		t.Errorf("a helper again: %+v, %v", has(), err)
	}
	_, err = save("x", change(`{"project":"Kong"}`))
	wantInvalid(t, err, "project")

	// Offered, it is saved as the card shows it; a copy of the bot has it too.
	if err := offer(env.svc, env.bot.ChatSessionID, `{"kind":"routine","title":"Fresh docs","routine":{"name":"Docs","instruction":"Keep the docs fresh.",`+triggers+`,"workflow":"Small fix","project":"Kong"}}`); err != nil {
		t.Fatal(err)
	}
	offered := env.view(t, env.bot.ID).Offers[0]
	if offered.Routine == nil || offered.Routine.Flow == nil || offered.Routine.Flow.Name != "Small fix" {
		t.Fatalf("the card shows %+v", offered.Routine)
	}
	if err := env.svc.AnswerBotOffer(context.Background(), agentproto.BotOfferAnswerInput{BotID: env.bot.ID, OfferID: offered.ID, Accept: true}); err != nil {
		t.Fatal(err)
	}
	flowOf := func(botID string) *agentproto.BotRoutineFlow {
		t.Helper()
		all := env.view(t, botID).Routines
		i := slices.IndexFunc(all, func(r agentproto.BotRoutineView) bool { return r.Name == "Docs" })
		if i < 0 {
			t.Fatalf("no such routine among %+v", all)
		}
		return all[i].Flow
	}
	if f := flowOf(env.bot.ID); f == nil || f.Template != flow.BuiltInSmallFix || f.Project != "Kong" {
		t.Errorf("after the yes it has %+v", f)
	}
	copied, err := env.svc.DuplicateBot(context.Background(), env.bot.ID, "Copy")
	if err != nil {
		t.Fatal(err)
	}
	if f := flowOf(copied.ID); f == nil || f.Template != flow.BuiltInSmallFix {
		t.Errorf("the copy has %+v", f)
	}
}
