//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// scheduleLink is what a task has of a schedule.
func (b *issueBench) scheduleLink(on *homeServer, id, scheduleID string) agentproto.ResourceLink {
	b.t.Helper()
	links := b.issue(on, id).Links
	if i := slices.IndexFunc(links, func(l agentproto.ResourceLink) bool {
		return l.Kind == agentproto.ResourceSchedule && l.ID == scheduleID
	}); i >= 0 {
		return links[i]
	}
	return agentproto.ResourceLink{}
}

func (b *issueBench) close(on *homeServer, id string) {
	b.t.Helper()
	b.change(on, id, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted}})
}

// TestRunsWorkOnATask: a schedule has its runs work on a task of any computer,
// wherever they run, and not once that is closed.
func TestRunsWorkOnATask(t *testing.T) {
	b := newIssueBench(t)
	there := &agentproto.ExecutionProfile{ServerID: b.chat.hostID}
	far := b.make(b.chat, "Keep the main branch green")
	ref := far.Ref()
	nightly := b.project.task(t, b.ctx, agentproto.ScheduledTaskUpsertInput{
		Title: "Nightly", ProjectID: b.projectID, UserSelection: there, Issue: &agentproto.ScheduledIssue{Ref: &ref},
	})
	eventually(t, "the task to link the schedule", func() bool {
		l := b.scheduleLink(b.chat, far.ID, nightly.ID)
		return l.Relation == agentproto.RelationWorksOn && l.Title == "Nightly" && l.Device == b.project.hostID && l.By.Kind == agentproto.IssueByPerson
	})

	run := b.project.runNow(t, b.ctx, nightly.ID)
	if sess := b.session(t, run.LastRunSessionID); sess.Issue == nil || !sess.Issue.Is(ref) || !strings.Contains(sess.Issue.Why, "Nightly") {
		t.Fatalf("the run works on %+v", sess.Issue)
	}
	b.link(b.chat, far.ID, run.LastRunSessionID, "the task to link the run", anyLink)
	eventually(t, "the agent of the run to hear of the task", func() bool { return strings.Contains(b.told(), far.Title) })

	// A new name of the schedule arrives, and one of the task as well.
	title := "Keep main green"
	b.change(b.chat, far.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Title: &title}})
	nightly = b.project.task(t, b.ctx, agentproto.ScheduledTaskUpsertInput{ID: nightly.ID, Title: "Every night", ProjectID: b.projectID, UserSelection: there})
	if nightly.Issue == nil || nightly.Issue.Ref == nil || !nightly.Issue.Ref.Is(ref) {
		t.Fatalf("a save that says nothing of the task leaves %+v", nightly.Issue)
	}
	eventually(t, "the schedule's new name", func() bool { return b.scheduleLink(b.chat, far.ID, nightly.ID).Title == "Every night" })
	if run = b.project.runNow(t, b.ctx, nightly.ID); run.Issue.Ref.Title != title || !run.Issue.Worked {
		t.Errorf("after a run the schedule knows %+v", run.Issue)
	}

	b.close(b.chat, far.ID)
	if _, err := b.project.agent.RunScheduledTaskNow(b.ctx, nightly.ID); err == nil || !strings.Contains(err.Error(), "is closed") {
		t.Errorf("a run for a closed task answers %v", err)
	}
	b.change(b.chat, far.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordReopen, Reopen: &agentproto.IssueReopen{}})

	// Taken off at the task, it runs without one.
	b.change(b.chat, far.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{LinkID: b.scheduleLink(b.chat, far.ID, nightly.ID).LinkID}})
	if run = b.project.runNow(t, b.ctx, nightly.ID); run.Issue != nil || b.session(t, run.LastRunSessionID).Issue != nil {
		t.Errorf("a schedule taken off its task runs for %+v", run.Issue)
	}
}

// TestRunsMakeATask: a run makes a task, the next ones go on with it, and the
// first after it is closed makes another. The chat they go on in follows.
func TestRunsMakeATask(t *testing.T) {
	b := newIssueBench(t)
	chat := b.create(t, b.ctx, nil)
	args, _ := json.Marshal(map[string]any{
		"title": "Sweep", "prompt": "sweep the floor", "task": "new", "schedule": map[string]any{"type": "interval", "every_ms": 3_600_000},
	})
	if _, err := b.chat.agent.HandleScheduleTaskMCP(b.ctx, chat.ID, args); err != nil {
		t.Fatal(err)
	}
	sweep := b.chat.agent.ListScheduledTasks().Tasks[0]
	if sweep.SessionID != chat.ID || sweep.Issue == nil || !sweep.Issue.New || sweep.Issue.Ref != nil {
		t.Fatalf("the agent made %+v of %+v", sweep, sweep.Issue)
	}

	first := *b.chat.runNow(t, b.ctx, sweep.ID).Issue.Ref
	is := b.issue(b.chat, first.ID)
	if is.Title != "Sweep" || is.Description != "sweep the floor" || is.Project == nil || is.Project.ID != b.projectID || is.Project.Device != b.project.hostID {
		t.Errorf("the run made %+v", is.IssueSummary)
	}
	if got := b.session(t, chat.ID).Issue; got == nil || !got.Is(first) {
		t.Errorf("the chat works on %+v", got)
	}
	b.link(b.chat, first.ID, chat.ID, "the task to link the chat", anyLink)
	if again := b.chat.runNow(t, b.ctx, sweep.ID); !again.Issue.Ref.Is(first) {
		t.Errorf("the next run works on %+v", again.Issue.Ref)
	}

	b.close(b.chat, first.ID)
	second := *b.chat.runNow(t, b.ctx, sweep.ID).Issue.Ref
	if second.Is(first) || second.Number != first.Number+1 {
		t.Fatalf("after %+v is closed a run works on %+v", first, second)
	}
	if was, now := b.scheduleLink(b.chat, first.ID, sweep.ID), b.scheduleLink(b.chat, second.ID, sweep.ID); was.Relation != agentproto.RelationRelated || now.Relation != agentproto.RelationWorksOn {
		t.Errorf("the closed task has the schedule as %q, the new one as %q", was.Relation, now.Relation)
	}
	if got := b.session(t, chat.ID).Issue; got == nil || !got.Is(second) {
		t.Errorf("then the chat works on %+v", got)
	}

	raw, err := b.chat.agent.HandleListScheduledTasksMCP(b.ctx, chat.ID, json.RawMessage(`{"project_id":"*"}`))
	if err != nil || !strings.Contains(string(raw), agentproto.IssueURI(second)) {
		t.Errorf("the agent reads %s, %v", raw, err)
	}

	// A schedule that is deleted stays on the task as what it was.
	if err := b.chat.agent.DeleteScheduledTask(sweep.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the task to hear that the schedule is gone", func() bool { return b.scheduleLink(b.chat, second.ID, sweep.ID).State == agentproto.SeenGone })
}

// TestScheduleToolSetsTheTask: an agent sets, changes, and clears the task of a
// schedule on another computer.
func TestScheduleToolSetsTheTask(t *testing.T) {
	b := newIssueBench(t)
	is := b.make(b.project, "Watch the queue")
	watch := b.project.task(t, b.ctx, agentproto.ScheduledTaskUpsertInput{Title: "Watch", ProjectID: b.projectID})
	chat := b.create(t, b.ctx, nil)
	save := func(task string) agentproto.ScheduledTask {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"scheduled_task_id": watch.ID, "task": task})
		if _, err := b.chat.rpc.CallRaw(b.ctx, "capability.invoke", agentproto.CapabilityInvokeRequest{Name: ctrlmcp.ToolScheduleSave, SessionID: chat.ID, Args: args}); err != nil {
			t.Fatal(err)
		}
		got, _ := b.project.taskNow(watch.ID)
		return got
	}
	if got := save(agentproto.IssueURI(is.Ref())); got.Issue == nil || got.Issue.Ref == nil || !got.Issue.Ref.Is(is.Ref()) {
		t.Fatalf("the schedule works on %+v", got.Issue)
	}
	if l := b.scheduleLink(b.project, is.ID, watch.ID); l.By.ID != chat.ID || l.By.Device != b.chat.hostID {
		t.Errorf("the link is by %+v", l.By)
	}
	if got := save("none"); got.Issue != nil {
		t.Errorf("without a task it has %+v", got.Issue)
	}
	if l := b.scheduleLink(b.project, is.ID, watch.ID); l.ID != "" {
		t.Errorf("a schedule that never ran for the task leaves %+v", l)
	}
}
