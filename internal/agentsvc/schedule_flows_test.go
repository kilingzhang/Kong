//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// beginner is an engine that writes down the runs it is asked to begin and
// moves none.
type beginner struct {
	FlowEngine
	mod    *flow.Module
	begins []agentproto.FlowBegin
	by     []agentproto.IssueAuthor
	acts   []agentproto.FlowAct
	err    error
}

func (e *beginner) SeatOf(string) (string, string, bool) { return "", "", false }

func (e *beginner) Sharing(string) []agentproto.FlowSummary { return nil }

func (e *beginner) Begin(_ context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowBegin) (agentproto.Flow, error) {
	e.begins, e.by = append(e.begins, in), append(e.by, by)
	if e.err != nil {
		return agentproto.Flow{}, e.err
	}
	tpl, err := e.mod.ForProject(in.Template, &agentproto.IssueProject{ID: in.ProjectID})
	if err != nil {
		return agentproto.Flow{}, err
	}
	return e.mod.Start(in.Change, by, said, agentproto.FlowStart{
		Owner: in.Owner, Name: firstNonEmptyString(in.Name, tpl.Name), Template: tpl.ID, Version: tpl.Version, Drawing: tpl.Drawing, Wanted: in.Wanted, Mode: in.Mode, Who: in.Who, Allowed: in.Allowed,
		Project: &agentproto.IssueProject{ID: in.ProjectID},
	})
}

// Act does to a run what the records alone can say of it.
func (e *beginner) Act(_ context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowAct) (agentproto.Flow, error) {
	e.acts = append(e.acts, in)
	if e.err != nil {
		return agentproto.Flow{}, e.err
	}
	f, _, err := e.mod.Do(in.Flow, in.Change, by, func(st *flow.State) ([]agentproto.FlowRecord, error) {
		switch in.Do {
		case agentproto.FlowDoEnd:
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, Said: said, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}}, nil
		case agentproto.FlowDoResume:
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordResume, Said: said, Resume: &agentproto.FlowResume{}}}, nil
		case agentproto.FlowDoAnswer:
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordAnswer, Said: said, Answer: &agentproto.FlowAnswer{Visit: "v-" + in.Node, Exit: in.Exit, Text: in.Text}}}, nil
		}
		return nil, errors.New("not in this test")
	})
	return f, err
}

func (e *beginner) last(t *testing.T, n int) agentproto.FlowBegin {
	t.Helper()
	if len(e.begins) != n {
		t.Fatalf("%d runs were begun, want %d", len(e.begins), n)
	}
	if n == 0 {
		return agentproto.FlowBegin{}
	}
	return e.begins[n-1]
}

// over ends a run as the user does.
func (e *beginner) over(t *testing.T, id string) {
	t.Helper()
	if _, _, err := e.mod.Do(id, "end-"+id, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, func(*flow.State) ([]agentproto.FlowRecord, error) {
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

type scheduleFlowBench struct {
	*scheduleBench
	engine *beginner
}

func newScheduleFlowBench(t *testing.T) *scheduleFlowBench {
	b := &scheduleFlowBench{scheduleBench: newScheduleBench(t, agentproto.RuntimeModeFullAccess)}
	b.engine = &beginner{mod: b.svc.Flows()}
	b.svc.SetFlowEngine(b.engine)
	return b
}

// upsert saves a schedule as the editor does.
func (b *scheduleFlowBench) upsert(change func(*agentproto.ScheduledTaskUpsertInput)) (agentproto.ScheduledTask, error) {
	in := agentproto.ScheduledTaskUpsertInput{
		Title: "Dependencies", Prompt: "Update the libraries.", ProjectID: b.proj.ID, Enabled: true, Engine: "codex", Model: "gpt-big", ReasoningEffort: "high", RuntimeMode: "workspace-write",
		Schedule:          agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 3_600_000},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree, BaseRef: "main", StartFromOrigin: true},
		Flow:              &agentproto.ScheduledFlow{Template: flow.BuiltInSmallFix},
	}
	change(&in)
	return b.svc.UpsertScheduledTask(context.Background(), in)
}

func (b *scheduleFlowBench) schedule(change func(*agentproto.ScheduledTaskUpsertInput)) agentproto.ScheduledTask {
	b.t.Helper()
	task, err := b.upsert(change)
	if err != nil {
		b.t.Fatal(err)
	}
	return task
}

// due runs a schedule as its clock does, and returns what it is after that.
func (b *scheduleFlowBench) due(id string) (agentproto.ScheduledTask, bool) {
	b.t.Helper()
	m := b.svc.schedTasks
	m.mu.Lock()
	m.tasks[id].Task.NextRunAt = agentproto.FormatScheduledISO(b.svc.currentTime().Add(-time.Second))
	task := b.svc.decorateTaskLocked(m.tasks[id])
	m.mu.Unlock()
	if _, _, err := b.svc.executeScheduledTask(context.Background(), task, "scheduled", ""); err != nil {
		b.t.Fatal(err)
	}
	return b.svc.findScheduledTask(id)
}

func (b *scheduleFlowBench) now(id string) agentproto.ScheduledTask {
	b.t.Helper()
	res, err := b.svc.RunScheduledTaskNow(context.Background(), id)
	if err != nil {
		b.t.Fatal(err)
	}
	if res.SessionID != "" {
		b.t.Errorf("a run of a Workflow made the chat %s", res.SessionID)
	}
	return res.Task
}

// TestAScheduleStartsAWorkflow: what the editor saves is what the run begins
// with, and the schedule knows the run it started.
func TestAScheduleStartsAWorkflow(t *testing.T) {
	b := newScheduleFlowBench(t)
	task := b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) {
		// What only a chat has is left behind, and a yes counts for nodes that
		// reach others.
		in.SessionID, in.ThreadMode, in.UserSelection = b.chat.ID, agentproto.ScheduledThreadModeContinue, &agentproto.ExecutionProfile{ServerID: "studio"}
		in.Flow = &agentproto.ScheduledFlow{Template: flow.BuiltInDevelopment, Allowed: []string{"merge", "build", "gone"}}
	})
	if f := task.Flow; f == nil || f.Name != "Development" || !slices.Equal(f.Allowed, []string{"merge"}) || f.OneAtATime {
		t.Fatalf("saved %+v", task.Flow)
	}
	if task.SessionID != "" || task.ThreadMode != agentproto.ScheduledThreadModeNewThread || scheduleRunsOn(task) != "" {
		t.Errorf("it goes on in %q (%s) on %q", task.SessionID, task.ThreadMode, scheduleRunsOn(task))
	}

	ran := b.now(task.ID)
	in := b.engine.last(t, 1)
	if in.Template != flow.BuiltInDevelopment || in.Wanted != task.Prompt || in.ProjectID != b.proj.ID || in.Mode != "workspace-write" || !slices.Equal(in.Allowed, []string{"merge"}) {
		t.Errorf("begun with %+v", in)
	}
	if in.Who != (agentproto.FlowAgent{Agent: "codex", Model: "gpt-big", Effort: "high"}) {
		t.Errorf("done by %+v", in.Who)
	}
	if in.Owner != (agentproto.FlowOwner{Kind: agentproto.FlowOwnerSchedule, Device: "here", ID: task.ID, Title: "Dependencies"}) || b.engine.by[0].Kind != agentproto.IssueByKong || b.engine.by[0].ID != task.ID {
		t.Errorf("it belongs to %+v, started by %+v", in.Owner, b.engine.by[0])
	}
	if in.Folder != agentproto.FlowFolderOwn || in.Base == nil || *in.Base != (agentproto.FlowBase{Ref: "main", FromOrigin: true}) || in.Checkout != "" {
		t.Errorf("it works in %q from %+v, %q", in.Folder, in.Base, in.Checkout)
	}
	if f, err := b.engine.mod.Flow(ran.LastRunFlow); err != nil || f.Owner.ID != task.ID || ran.LastRunFlowHost != "" || ran.LastRunStatus != agentproto.ScheduledRunStatusSucceeded || ran.RunCount != 1 {
		t.Errorf("after the run %+v (%v)", ran, err)
	}

	// A save that says nothing of the Workflow leaves it, and an empty one
	// takes it away.
	task = b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) {
		in.ID, in.Flow, in.WorkspaceStrategy = task.ID, nil, agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}
	})
	if task.Flow == nil || task.Flow.Template != flow.BuiltInDevelopment || task.LastRunFlow != ran.LastRunFlow {
		t.Fatalf("after a save that says nothing of it %+v, %q", task.Flow, task.LastRunFlow)
	}
	b.now(task.ID)
	if in := b.engine.last(t, 2); in.Folder != agentproto.FlowFolderProject || in.Checkout != "" || in.Base != nil {
		t.Errorf("in the project's folder: %q %q %+v", in.Folder, in.Checkout, in.Base)
	}
	other := t.TempDir()
	b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) {
		in.ID, in.Flow, in.WorkspaceStrategy = task.ID, nil, agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceExistingWorktree, WorktreePath: other}
	})
	b.now(task.ID)
	if in := b.engine.last(t, 3); in.Folder != agentproto.FlowFolderProject || in.Checkout != other {
		t.Errorf("in another checkout: %q %q", in.Folder, in.Checkout)
	}
	if task = b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) { in.ID, in.Flow = task.ID, &agentproto.ScheduledFlow{} }); task.Flow != nil {
		t.Errorf("taken away it is %+v", task.Flow)
	}

	if _, err := b.upsert(func(in *agentproto.ScheduledTaskUpsertInput) { in.Flow.Template = "nothing" }); err == nil || !strings.Contains(err.Error(), "nothing") {
		t.Errorf("a Workflow that is not there is saved: %v", err)
	}
}

// TestAScheduleRunsOneAtATime: without the setting the next run starts beside
// one that is not over; with it a timed run is skipped with a note that keeps
// the run it waited for, and one started by hand is refused.
func TestAScheduleRunsOneAtATime(t *testing.T) {
	b := newScheduleFlowBench(t)
	task := b.schedule(func(*agentproto.ScheduledTaskUpsertInput) {})
	first, _ := b.due(task.ID)
	second, _ := b.due(task.ID)
	b.engine.last(t, 2)
	if first.LastRunFlow == "" || second.LastRunFlow == first.LastRunFlow {
		t.Fatalf("the runs are %q and %q", first.LastRunFlow, second.LastRunFlow)
	}

	one := func(on bool) {
		b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) { in.ID, in.Flow.OneAtATime = task.ID, on })
	}
	one(true)
	b.engine.over(t, second.LastRunFlow)
	skipped, _ := b.due(task.ID)
	b.engine.last(t, 2)
	if skipped.LastRunStatus != agentproto.ScheduledRunStatusSkipped || skipped.LastRunError != flowBusy || skipped.LastRunFlow != first.LastRunFlow || skipped.RunCount != 2 {
		t.Errorf("while a run is not over: %s %q %q, %d runs", skipped.LastRunStatus, skipped.LastRunError, skipped.LastRunFlow, skipped.RunCount)
	}
	if next, ok := agentproto.ParseScheduledISO(skipped.NextRunAt); !ok || !next.After(b.svc.currentTime()) {
		t.Errorf("then it runs next at %q", skipped.NextRunAt)
	}
	if _, err := b.svc.RunScheduledTaskNow(context.Background(), task.ID); err == nil || err.Error() != flowBusy {
		t.Errorf("by hand it answers %v", err)
	}
	if after, _ := b.svc.findScheduledTask(task.ID); after.LastRunStatus != skipped.LastRunStatus || after.LastRunAt != skipped.LastRunAt || after.LastRunFlow != skipped.LastRunFlow {
		t.Errorf("a run refused by hand left %+v", after)
	}

	b.engine.over(t, first.LastRunFlow)
	if ran, _ := b.due(task.ID); ran.LastRunStatus != agentproto.ScheduledRunStatusSucceeded || ran.LastRunError != "" || ran.LastRunFlow == first.LastRunFlow {
		t.Errorf("once it is over: %+v", ran)
	}
	b.engine.last(t, 3)
}

// TestAScheduleThatRunsOnceGoesWithItsRun: its run is on the Workflow side, so
// the spent schedule goes. One whose run did not start stays and says why, and
// a run by hand before its time does not use it up.
func TestAScheduleThatRunsOnceGoesWithItsRun(t *testing.T) {
	b := newScheduleFlowBench(t)
	once := func(in *agentproto.ScheduledTaskUpsertInput) {
		in.Schedule = agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: agentproto.FormatScheduledISO(b.svc.currentTime().Add(time.Hour))}
	}
	pass := func(id string) {
		m := b.svc.schedTasks
		m.mu.Lock()
		m.tasks[id].Task.Schedule.RunAt = agentproto.FormatScheduledISO(b.svc.currentTime().Add(-time.Second))
		m.mu.Unlock()
	}
	task := b.schedule(once)
	if ran := b.now(task.ID); ran.NextRunAt == "" || ran.LastRunFlow == "" {
		t.Errorf("run by hand before its time: %+v", ran)
	}
	if _, there := b.svc.findScheduledTask(task.ID); !there {
		t.Fatal("a run by hand before its time took the schedule away")
	}
	b.engine.err = errors.New("the disk is full")
	pass(task.ID)
	if kept, there := b.due(task.ID); !there || kept.LastRunStatus != agentproto.ScheduledRunStatusFailed || kept.LastRunError != "the disk is full" || kept.LastRunFlow != "" {
		t.Fatalf("after a run that did not start: %+v", kept)
	}
	b.engine.err = nil
	if _, there := b.due(task.ID); there {
		t.Error("the spent schedule is still there")
	}
	b.engine.last(t, 3)

	// A run that began on another computer and failed there is not lost with
	// its schedule.
	b.svc.SetSessionDirectory(SessionDirectory{Self: "here", Agents: b.agents, ScheduledRun: func(context.Context, string, agentproto.ScheduledRun) (agentproto.ScheduledRunStarted, error) {
		return agentproto.ScheduledRunStarted{FlowID: "flow-there", Error: "its folder is gone"}, nil
	}})
	task = b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) {
		once(in)
		in.ProjectID, in.ProjectHost, in.Flow = "proj-there", "studio", &agentproto.ScheduledFlow{Template: "theirs", Name: "Theirs"}
	})
	pass(task.ID)
	if kept, there := b.due(task.ID); !there || kept.LastRunStatus != agentproto.ScheduledRunStatusFailed || kept.LastRunError != "its folder is gone" || kept.LastRunFlow != "flow-there" {
		t.Errorf("after a run that failed as it began: %v %+v", there, kept)
	}
}

// TestAScheduleHandsItsTaskToTheWorkflow: with a task of its own the run
// belongs to that task, which has one run at a time.
func TestAScheduleHandsItsTaskToTheWorkflow(t *testing.T) {
	b := newScheduleFlowBench(t)
	is, err := b.svc.CreateIssue(context.Background(), "make", agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, agentproto.IssueOpen{Title: "Keep the libraries new"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := is.Ref()
	task := b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) { in.Issue = &agentproto.ScheduledIssue{Ref: &ref} })
	ran, _ := b.due(task.ID)
	if o := b.engine.last(t, 1).Owner; o.Kind != agentproto.FlowOwnerTask || o.ID != is.ID || o.Device != ref.Device || o.Title != is.Title {
		t.Fatalf("the run belongs to %+v", o)
	}
	if ran.LastRunFlow == "" || !ran.Issue.Worked {
		t.Errorf("after the run %+v, %+v", ran, ran.Issue)
	}
	if again, _ := b.due(task.ID); again.LastRunStatus != agentproto.ScheduledRunStatusSkipped || again.LastRunFlow != ran.LastRunFlow {
		t.Errorf("while the task has a run: %s, %q", again.LastRunStatus, again.LastRunFlow)
	}
	b.engine.last(t, 1)
}

// TestARunAskedForTwiceBeginsOnce: a request sent again after its answer was
// lost names the run it started, also with one at a time.
func TestARunAskedForTwiceBeginsOnce(t *testing.T) {
	b := newScheduleFlowBench(t)
	task := b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) { in.Flow.OneAtATime = true })
	task.ProjectHost = "here" // as the computer that keeps the schedule says it
	run := agentproto.ScheduledRun{ID: "run-1", Host: "studio", Task: task, Prompt: "Update them."}
	first, err := b.svc.StartScheduledRun(context.Background(), run)
	if err != nil || first.FlowID == "" || first.Busy {
		t.Fatalf("the first answers %+v, %v", first, err)
	}
	if o := b.engine.last(t, 1).Owner; o.Device != "studio" {
		t.Errorf("it belongs to a schedule on %q", o.Device)
	}
	if again, err := b.svc.StartScheduledRun(context.Background(), run); err != nil || again != first {
		t.Errorf("again it answers %+v, %v", again, err)
	}
	run.ID = "run-2"
	if next, err := b.svc.StartScheduledRun(context.Background(), run); err != nil || !next.Busy || next.FlowID != first.FlowID {
		t.Errorf("the next one answers %+v, %v", next, err)
	}
	b.engine.last(t, 1)
}

// TestAScheduleOfADeletedWorkflowSaysSo: it stays as it is, can be changed
// otherwise, and its runs fail with the reason.
func TestAScheduleOfADeletedWorkflowSaysSo(t *testing.T) {
	b := newScheduleFlowBench(t)
	tpl, err := b.engine.mod.Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	tpl.ID, tpl.BuiltIn, tpl.Name = "", false, "Mine"
	if tpl, err = b.engine.mod.SaveTemplate(tpl, "Made."); err != nil {
		t.Fatal(err)
	}
	task := b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) { in.Flow.Template = tpl.ID })
	if err := b.engine.mod.DeleteTemplate(tpl.ID); err != nil {
		t.Fatal(err)
	}
	if ran := b.now(task.ID); ran.LastRunStatus != agentproto.ScheduledRunStatusFailed || !strings.Contains(ran.LastRunError, `"Mine" was deleted`) {
		t.Errorf("its run says %s %q", ran.LastRunStatus, ran.LastRunError)
	}
	b.engine.last(t, 0)
	if kept := b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) {
		in.ID, in.Title, in.Flow.Template = task.ID, "Later", tpl.ID
	}); kept.Title != "Later" || kept.Flow.Name != "Mine" {
		t.Errorf("changed otherwise it is %q with %+v", kept.Title, kept.Flow)
	}
}

// TestAWorkflowOfAScheduleRunsWithItsProject: with a project on another
// computer the run is that one's, whatever computer was picked before.
func TestAWorkflowOfAScheduleRunsWithItsProject(t *testing.T) {
	b := newScheduleFlowBench(t)
	var asked []agentproto.ScheduledRun
	b.svc.SetSessionDirectory(SessionDirectory{Self: "here", Agents: b.agents, ScheduledRun: func(_ context.Context, to string, run agentproto.ScheduledRun) (agentproto.ScheduledRunStarted, error) {
		if to != "studio" {
			return agentproto.ScheduledRunStarted{}, errors.New("sent to " + to)
		}
		asked = append(asked, run)
		return agentproto.ScheduledRunStarted{FlowID: "flow-there", Busy: len(asked) > 1}, nil
	}})
	task := b.schedule(func(in *agentproto.ScheduledTaskUpsertInput) {
		in.ProjectID, in.ProjectHost, in.Flow = "proj-there", "studio", &agentproto.ScheduledFlow{Template: "theirs", Name: "Theirs", Allowed: []string{"send"}}
	})
	ran := b.now(task.ID)
	if ran.LastRunFlow != "flow-there" || ran.LastRunFlowHost != "studio" || ran.LastRunStatus != agentproto.ScheduledRunStatusSucceeded {
		t.Fatalf("after the run %+v", ran)
	}
	if in := asked[0]; in.ID == "" || in.Host != "here" || in.Task.Flow == nil || in.Task.Flow.Template != "theirs" || !slices.Equal(in.Task.Flow.Allowed, []string{"send"}) {
		t.Errorf("it was asked for as %+v", in)
	}
	if skipped, _ := b.due(task.ID); skipped.LastRunStatus != agentproto.ScheduledRunStatusSkipped || skipped.LastRunFlow != "flow-there" || skipped.LastRunFlowHost != "studio" || asked[0].ID == asked[1].ID {
		t.Errorf("while it is not over: %+v", skipped)
	}
	b.engine.last(t, 0)
}

// TestAnAgentSetsTheWorkflowOfASchedule: it can set all that the user can, in
// the user's words, and reads it back.
func TestAnAgentSetsTheWorkflowOfASchedule(t *testing.T) {
	b := newScheduleFlowBench(t)
	b.refused(`{`+hourly+`,"workflow":{"workflow":"Small fix"}}`, "only the person can")
	b.refused(`{`+hourly+`,"workflow":{"workflow":"Small fix"},"said":"run it"}`, "did not write that")

	// The user, on the command line, needs no words.
	chat := b.chat.ID
	b.chat.ID = ""
	out, task := b.save(`{` + hourly + `,"project_id":"` + b.proj.ID + `","workflow":{"workflow":"development","yes":["merge"]}}`)
	if task.Flow == nil || task.Flow.Template != flow.BuiltInDevelopment || task.SessionID != "" || task.WorkspaceStrategy.Type != agentproto.ScheduledWorkspaceWorktree {
		t.Fatalf("saved %+v with %+v", task, task.Flow)
	}
	if w := out.Workflow; w == nil || w.Workflow != flow.BuiltInDevelopment || w.Name != "Development" || w.OneAtATime || !slices.Equal(w.Yes, []string{"merge"}) {
		t.Errorf("told %+v", out.Workflow)
	}
	at := `{"scheduled_task_id":"` + task.ID + `",`
	for args, want := range map[string]string{
		`{` + hourly + `,"workflow":{"one_at_a_time":true}}`:                    "say which Workflow",
		`{` + hourly + `,"workflow":{"workflow":"Sweep"}}`:                      `no Workflow "Sweep"`,
		`{` + hourly + `,"workflow":{"workflow":"Small fix","twice":1}}`:        "twice",
		at + `"workflow":{"yes":["build"]}}`:                                    `no node "build" that reaches others`,
		at + `"run_in":"` + chat + `"}`:                                         "goes on in none",
		at + `"fresh_session":true}`:                                            "goes on in none",
		at + `"server_id":"studio"}`:                                            "the computer of its project",
		`{` + hourly + `,"run_in":"first","workflow":{"workflow":"Small fix"}}`: "goes on in none",
	} {
		b.refused(args, want)
	}

	// What a call leaves out stays, also beside a setting for its chats.
	if _, task = b.save(at + `"workflow":{"one_at_a_time":true}}`); !task.Flow.OneAtATime || !slices.Equal(task.Flow.Allowed, []string{"merge"}) {
		t.Errorf("one at a time: %+v", task.Flow)
	}
	if _, task = b.save(at + `"model":"gpt-small"}`); task.Model != "gpt-small" || task.Flow == nil || !task.Flow.OneAtATime {
		t.Errorf("another model: %+v, %+v", task, task.Flow)
	}
	if _, task = b.save(at + `"workflow":{"workflow":"Small fix"}}`); task.Flow.Template != flow.BuiltInSmallFix || !task.Flow.OneAtATime || len(task.Flow.Allowed) != 0 {
		t.Errorf("another Workflow: %+v", task.Flow)
	}

	raw, err := b.svc.HandleRunScheduledTaskNowMCP(context.Background(), "", json.RawMessage(at+`"task_id":""}`))
	var ran struct {
		Run string `json:"last_run_workflow"`
	}
	if err != nil || json.Unmarshal(raw, &ran) != nil || ran.Run == "" || ran.Run != b.engine.mod.OfOwner(agentproto.FlowOwnerSchedule, "here", task.ID)[0].ID {
		t.Errorf("a run answers %s, %v", raw, err)
	}

	// An agent takes it away without words, and a chat can have the runs again.
	b.chat.ID = chat
	if out, task = b.save(at + `"workflow":{"workflow":"none"}}`); task.Flow != nil || out.Workflow != nil || out.LastRunWorkflow != ran.Run {
		t.Errorf("without one: %+v, told %+v", task.Flow, out)
	}
	if _, task = b.save(at + `"run_in":"self"}`); task.SessionID != chat {
		t.Errorf("then it goes on in %q", task.SessionID)
	}
	// A Workflow of this computer is not on the one another project lives on;
	// those that come with Kong are everywhere.
	b.chat.ID = ""
	mine, err := b.engine.mod.Template(flow.BuiltInSmallFix, 0)
	if err != nil {
		t.Fatal(err)
	}
	mine.ID, mine.BuiltIn, mine.Name = "", false, "Mine"
	if _, err = b.engine.mod.SaveTemplate(mine, "Made."); err != nil {
		t.Fatal(err)
	}
	b.svc.SetSessionDirectory(SessionDirectory{Self: "here", Agents: b.agents, Computers: func() []SessionComputer {
		return []SessionComputer{{HostID: "studio", Name: "Studio", Online: true, Projects: []agentproto.Project{{ID: "proj-there"}}}}
	}})
	b.refused(`{`+hourly+`,"project_id":"proj-there","workflow":{"workflow":"Mine"}}`, "the one of its project, Studio")
	if _, there := b.save(`{` + hourly + `,"project_id":"proj-there","agent":"grok","workflow":{"workflow":"Small fix"}}`); there.ProjectHost != "studio" || there.Flow == nil || there.Flow.Template != flow.BuiltInSmallFix {
		t.Errorf("one of Kong's for a project on another computer: %+v, %+v", there, there.Flow)
	}
	// Set to a Workflow, it leaves the chat it went on in.
	if _, task = b.save(at + `"workflow":{"workflow":"Small fix"}}`); task.SessionID != "" || task.Flow == nil {
		t.Errorf("set to a Workflow it goes on in %q", task.SessionID)
	}
}
