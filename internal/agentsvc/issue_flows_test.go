package agentsvc

import (
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A task that a run of a Workflow was started for links the run as what works
// on it, does what the run does, and is at the stage the run is at. Kong
// changes nothing else of a task by itself, and nothing for a run the user
// took off the task.
func TestATaskFollowsTheRunOfItsWorkflow(t *testing.T) {
	s := newPropService(t, Options{StateDir: t.TempDir()})
	s.SetSessionDirectory(SessionDirectory{Self: "mac"})
	you := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	made, err := s.Issues().Create("made", you, agentproto.IssueOpen{Title: "The phone app closes after signing in"})
	if err != nil {
		t.Fatal(err)
	}
	id := made.ID
	run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: "mac", ID: "flow-1"}
	task := func() agentproto.Issue {
		t.Helper()
		is, err := s.Issues().Issue(id)
		if err != nil {
			t.Fatal(err)
		}
		return is
	}
	link := func() *agentproto.ResourceLink {
		is := task()
		if i := slices.IndexFunc(is.Links, func(l agentproto.ResourceLink) bool { return l.Key() == run.Key() }); i >= 0 {
			return &is.Links[i]
		}
		return nil
	}
	// until waits for what a change brings: the task hears of it on the side.
	until := func(what string, holds func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !holds(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				is := task()
				t.Fatalf("%s: stage %q, links %+v", what, is.Stage, is.Links)
			}
		}
	}
	now := func() string { return task().Now(s.seenNow, nil).Activity }
	sum := agentproto.FlowSummary{
		ID: "flow-1", Name: "Development", State: agentproto.FlowRunning, Stage: agentproto.IssueStagePlan, StartedAtMs: 1, LastSeq: 2,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "mac", ID: id, Title: made.Title},
	}
	tell := func(change func(*agentproto.FlowSummary), records ...agentproto.FlowRecord) {
		sum.LastSeq++
		change(&sum)
		s.flowChanged(sum, records)
	}

	// The start links the run and moves the task to the stage of its first
	// node.
	tell(func(*agentproto.FlowSummary) {}, agentproto.FlowRecord{Kind: agentproto.FlowRecordStart})
	until("the start", func() bool { return link() != nil && task().Stage == agentproto.IssueStagePlan })
	if l := link(); l.Relation != agentproto.RelationWorksOn || l.Title != "Development" || l.State != agentproto.SeenRunning || l.From != agentproto.LinkFromFact {
		t.Fatalf("the run is linked as %+v", l)
	}
	if got := now(); got != agentproto.IssueWorking {
		t.Fatalf("with a run at work the task is %q", got)
	}

	// A run that asks has the task wait for the user, with what it asks.
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.Asks = agentproto.FlowWaiting, "Is this the plan?\nThree items."
	})
	until("the question", func() bool { return link().State == agentproto.SeenWaiting })
	if l := link(); l.Note != "Is this the plan?" || now() != agentproto.IssueWaiting {
		t.Fatalf("the task is %q, the run asks %q", now(), l.Note)
	}

	// The run moves on to another stage, and the task with it. The timeline
	// names the run that moved it.
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.Asks, f.Stage = agentproto.FlowRunning, "", agentproto.IssueStageBuild
	})
	until("the next stage", func() bool { return task().Stage == agentproto.IssueStageBuild })
	moved := task().Timeline[len(task().Timeline)-1]
	if moved.Field != agentproto.IssueFieldStage || moved.By.Kind != agentproto.IssueByKong || moved.By.ID != "flow-1" || moved.By.Name != "Development" {
		t.Fatalf("the stage was moved by %+v: %+v", moved.By, moved)
	}

	// A stage the user picks stays while the run does not enter another one.
	if _, err := s.Issues().Change(id, "by-hand", you, agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: new(agentproto.IssueStageDeploy)}}); err != nil {
		t.Fatal(err)
	}
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks = agentproto.FlowWaiting, "Go on?" })
	until("the second question", func() bool { return link().Note == "Go on?" })
	if got := task().Stage; got != agentproto.IssueStageDeploy {
		t.Fatalf("the stage the user picked became %q", got)
	}

	// A stage the task cannot have is left out.
	tell(func(f *agentproto.FlowSummary) { f.State, f.Asks, f.Stage = agentproto.FlowRunning, "", "Render" })
	until("at work again", func() bool { return link().State == agentproto.SeenRunning })
	if got := task().Stage; got != agentproto.IssueStageDeploy {
		t.Fatalf("a stage that is not the task's became %q", got)
	}

	// Kong changes nothing but the stage, and that only for a run that works
	// on the task.
	byRun := agentproto.IssueAuthor{Kind: agentproto.IssueByKong, Device: "mac", ID: "flow-1", Name: "Development"}
	for name, rec := range map[string]agentproto.IssueRecord{
		"a title":           {Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Title: new("Another")}},
		"a title and stage": {Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Title: new("Another"), Stage: new(agentproto.IssueStageTest)}},
	} {
		if _, err := s.Issues().Change(id, "kong-"+name, byRun, rec); err == nil {
			t.Errorf("Kong changed %s by itself", name)
		}
	}
	other := byRun
	other.ID = "flow-2"
	stage := agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Stage: new(agentproto.IssueStageTest)}}
	if _, err := s.Issues().Change(id, "kong-other", other, stage); err == nil {
		t.Error("a run that does not work on the task moved its stage")
	}
	if _, err := s.Issues().Change(id, "kong-none", issueByKong, stage); err == nil {
		t.Error("Kong moved the stage for no run")
	}

	// The end of the run is told in the timeline, and nothing runs any more.
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.EndName, f.EndedAtMs, f.Stage = agentproto.FlowOver, "Done", 9, agentproto.IssueStageTest
	})
	until("the end", func() bool { return link().State == agentproto.SeenClosed })
	last := task().Timeline[len(task().Timeline)-1]
	if last.Link == nil || last.Link.Kind != agentproto.ResourceFlow || last.Now != agentproto.SeenClosed || link().Note != "Done" {
		t.Fatalf("the end is told as %+v, the run ended as %q", last, link().Note)
	}
	if got, stage := now(), task().Stage; got != agentproto.IssueStopped || stage != agentproto.IssueStageDeploy {
		t.Fatalf("after the end the task is %q at %q", got, stage)
	}

	// A run the user took off the task moves it no more.
	if _, err := s.Issues().Change(id, "off", you, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &run}}); err != nil {
		t.Fatal(err)
	}
	tell(func(f *agentproto.FlowSummary) {
		f.State, f.EndName, f.EndedAtMs, f.Stage = agentproto.FlowRunning, "", 0, agentproto.IssueStagePlan
	})
	time.Sleep(50 * time.Millisecond)
	if is := task(); link() != nil || is.Stage != agentproto.IssueStageDeploy {
		t.Fatalf("a run taken off the task changed it: stage %q, links %+v", is.Stage, is.Links)
	}

	// A run that began before Kong started leaves the stage alone until it
	// moves on, and a removed one is gone for the task that links it.
	later := agentproto.FlowSummary{
		ID: "flow-3", Name: "Small fix", State: agentproto.FlowRunning, Stage: agentproto.IssueStageBuild, StartedAtMs: 1, LastSeq: 40,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: "mac", ID: id},
	}
	run.ID = "flow-3"
	s.flowChanged(later, nil)
	until("a run from before", func() bool { return link() != nil })
	if got := task().Stage; got != agentproto.IssueStageDeploy {
		t.Fatalf("a run from before the restart moved the task to %q", got)
	}
	later.Stage, later.LastSeq = agentproto.IssueStageTest, 41
	s.flowChanged(later, nil)
	until("its next stage", func() bool { return task().Stage == agentproto.IssueStageTest })
	s.flowChanged(agentproto.FlowSummary{ID: "flow-3", State: agentproto.FlowOver, EndedAtMs: -1}, nil)
	until("the removal", func() bool { return link().State == agentproto.SeenGone })
	if l := link(); l.Title != "Small fix" {
		t.Fatalf("a removed run is remembered as %+v", l)
	}

	// A run of anything but a task tells no task.
	s.flowChanged(agentproto.FlowSummary{ID: "flow-4", State: agentproto.FlowRunning, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial}}, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordStart}})
	s.issues.mu.Lock()
	_, kept := s.issues.flows["flow-4"]
	s.issues.mu.Unlock()
	if kept {
		t.Fatal("a trial run is kept for a task")
	}
}
