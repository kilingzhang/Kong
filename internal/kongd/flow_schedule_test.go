//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// schedule uses the schedule tool as a chat does.
func (b *flowBench) schedule(sessionID string, args map[string]any) (agentproto.ScheduledTask, error) {
	b.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.hs.rpc.CallRaw(b.ctx, "capability.invoke", agentproto.CapabilityInvokeRequest{Name: agentproto.CtrlMCPToolScheduleSave, SessionID: sessionID, Args: raw}); err != nil {
		return agentproto.ScheduledTask{}, err
	}
	tasks := b.hs.agent.ListScheduledTasks().Tasks
	if len(tasks) != 1 {
		b.t.Fatalf("there are %d schedules", len(tasks))
	}
	return tasks[0], nil
}

// TestAScheduleRunsAWorkflow takes a schedule from the user's words to a run at
// work, on a whole server: the run starts from the branch the schedule names,
// its chat gets what the schedule asks for, and it is found by the schedule's
// name. A schedule can have its runs work in another checkout as well.
func TestAScheduleRunsAWorkflow(t *testing.T) {
	b := newFlowBench(t)
	runGitTest(t, b.repo, "checkout", "-q", "-b", "next")
	if err := os.WriteFile(filepath.Join(b.repo, "next.txt"), []byte("next\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, b.repo, "add", ".")
	runGitTest(t, b.repo, "commit", "-q", "-m", "next")
	runGitTest(t, b.repo, "checkout", "-q", "main")

	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat.ID, "prompt": "Every Monday, run the small fix workflow on the libraries.", "skip_translation": true}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)
	b.seen = b.turns()

	args := map[string]any{
		"title": "Dependencies", "prompt": "Update the libraries.", "workflow": map[string]any{"workflow": "Small fix", "one_at_a_time": true},
		"schedule":  map[string]any{"type": "fixed_time", "time_of_day": "09:00", "weekdays": []int{1}},
		"workspace": map[string]any{"type": "worktree", "base_ref": "next", "start_from_origin": false},
	}
	if _, err := b.schedule(chat.ID, args); err == nil || !strings.Contains(err.Error(), "only the person can") {
		t.Fatalf("without the user's words it answers %v", err)
	}
	args["said"] = "run the small fix workflow"
	weekly, err := b.schedule(chat.ID, args)
	if err != nil {
		t.Fatal(err)
	}
	if weekly.SessionID != "" || weekly.Flow == nil || weekly.Flow.Template != flow.BuiltInSmallFix || !weekly.Flow.OneAtATime {
		t.Fatalf("saved %+v, %+v", weekly, weekly.Flow)
	}

	ran := b.hs.runNow(t, b.ctx, weekly.ID)
	if ran.LastRunFlow == "" || ran.LastRunSessionID != "" {
		t.Fatalf("the run: %+v", ran)
	}
	f := b.run(ran.LastRunFlow)
	if !f.Worktree || f.Folder == b.repo || f.Wanted != "Update the libraries." || f.Name != "Small fix" || f.Project == nil || f.Project.ID != b.projectID {
		t.Fatalf("the run works on %q in %q (worktree %v)", f.Wanted, f.Folder, f.Worktree)
	}
	if _, err := os.Stat(filepath.Join(f.Folder, "next.txt")); err != nil {
		t.Errorf("it does not start from the branch of the schedule: %v", err)
	}
	builder := b.working(f.ID, "build", 1)
	if sess, _, _ := b.hs.agent.FindSession(builder); sess.WorktreePath != f.Folder || sess.Lineage.SpawnedBySessionID != "" || sess.EffectiveUserSelectionEngine() != agentproto.EngineFake {
		t.Errorf("the node's chat: %+v", sess)
	}
	if _, brief := b.lastTurn(); !strings.Contains(brief, "Update the libraries.") {
		t.Errorf("it is told:\n%s", brief)
	}
	if found := b.must(chat.ID, map[string]any{"action": "find", "query": "Dependencies"}); !strings.Contains(found.raw, `"for":"schedule Dependencies"`) || !strings.Contains(found.raw, f.ID) {
		t.Errorf("found by the schedule's name: %s", found.raw)
	}
	if _, err := b.hs.agent.RunScheduledTaskNow(b.ctx, weekly.ID); err == nil || !strings.Contains(err.Error(), "not over yet") {
		t.Errorf("a second run beside it answers %v", err)
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Change: "end", Flow: f.ID, Do: agentproto.FlowDoEnd}, nil)
	b.hs.engine.endHeldTurn("completed")

	// In another checkout of the project.
	other := filepath.Join(t.TempDir(), "other")
	runGitTest(t, b.repo, "worktree", "add", "-q", other, "next")
	if other, err = filepath.EvalSymlinks(other); err != nil {
		t.Fatal(err)
	}
	if _, err := b.schedule("", map[string]any{"scheduled_task_id": weekly.ID, "workspace": map[string]any{"type": "existing_worktree", "worktree_path": other}}); err != nil {
		t.Fatal(err)
	}
	b.seen = b.turns()
	f = b.run(b.hs.runNow(t, b.ctx, weekly.ID).LastRunFlow)
	if f.Worktree || f.Folder != other {
		t.Fatalf("the run works in %q (worktree %v), want %q", f.Folder, f.Worktree, other)
	}
	builder = b.working(f.ID, "build", 1)
	if sess, _, _ := b.hs.agent.FindSession(builder); sess.WorktreePath != other {
		t.Errorf("the node's chat works in %q", sess.WorktreePath)
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.act", agentproto.FlowAct{Change: "end-2", Flow: f.ID, Do: agentproto.FlowDoEnd}, nil)
	b.hs.engine.endHeldTurn("completed")

	// So does a run that a chat in a checkout starts in the project's folder.
	there, _, err := b.hs.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: b.projectID, Engine: agentproto.EngineFake, Title: "In a checkout", WorktreePath: other})
	if err != nil {
		t.Fatal(err)
	}
	var out agentproto.FlowOutput
	b.seen = b.turns()
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "from-checkout", Template: flow.BuiltInSmallFix, Wanted: "Fix it.", From: there.ID, Folder: agentproto.FlowFolderProject,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: there.ID},
	}, &out)
	builder = b.working(out.Flow.ID, "build", 1)
	if sess, _, _ := b.hs.agent.FindSession(builder); out.Flow.Folder != other || sess.WorktreePath != other {
		t.Errorf("the run works in %q and its chat in %q, want %q", out.Flow.Folder, sess.WorktreePath, other)
	}
}

// TestAScheduleRunsAWorkflowWithItsProject: the schedule is on one computer and
// the project on another, which keeps the run. The schedule knows the run, and
// waits for it when it runs one at a time.
func TestAScheduleRunsAWorkflowWithItsProject(t *testing.T) {
	b := newIssueBench(t)
	b.project.engine.setHold(true)
	task := b.chat.task(t, b.ctx, agentproto.ScheduledTaskUpsertInput{
		Title: "Sweep", ProjectID: b.projectID, ProjectHost: b.project.hostID, UserSelection: &agentproto.ExecutionProfile{ServerID: b.chat.hostID},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree},
		Flow:              &agentproto.ScheduledFlow{Template: flow.BuiltInSmallFix, OneAtATime: true},
	})
	ran := b.chat.runNow(t, b.ctx, task.ID)
	if ran.LastRunStatus != agentproto.ScheduledRunStatusSucceeded || ran.LastRunFlow == "" || ran.LastRunFlowHost != b.project.hostID {
		t.Fatalf("the run: %s %q %q on %q", ran.LastRunStatus, ran.LastRunError, ran.LastRunFlow, ran.LastRunFlowHost)
	}
	f, err := b.project.agent.Flows().Flow(ran.LastRunFlow)
	if err != nil {
		t.Fatal(err)
	}
	if o := f.Owner; o.Kind != agentproto.FlowOwnerSchedule || o.Device != b.chat.hostID || o.ID != task.ID || o.Title != "Sweep" || !f.Worktree || f.Wanted != task.Prompt {
		t.Errorf("the run belongs to %+v, works in %q on %q", o, f.Folder, f.Wanted)
	}
	if n := len(b.chat.agent.Flows().Flows()); n != 0 {
		t.Errorf("the computer of the schedule keeps %d runs", n)
	}
	if _, err := b.chat.agent.RunScheduledTaskNow(b.ctx, task.ID); err == nil || !strings.Contains(err.Error(), "not over yet") {
		t.Errorf("a second run answers %v", err)
	}

	// With a task of the first computer the run belongs to that task, which
	// hears of it.
	callInto(t, b.ctx, b.project.rpc, "agent.flow.act", agentproto.FlowAct{Change: "end", Flow: f.ID, Do: agentproto.FlowDoEnd}, nil)
	is := b.make(b.chat, "Keep the floor clean")
	ref := is.Ref()
	b.chat.task(t, b.ctx, agentproto.ScheduledTaskUpsertInput{ID: task.ID, Title: "Sweep", ProjectID: b.projectID, ProjectHost: b.project.hostID, Issue: &agentproto.ScheduledIssue{Ref: &ref}})
	again := b.chat.runNow(t, b.ctx, task.ID)
	eventually(t, "the task to link the run", func() bool {
		for _, l := range b.issue(b.chat, is.ID).Links {
			if l.Kind == agentproto.ResourceFlow && l.ID == again.LastRunFlow && l.Device == b.project.hostID {
				return l.Relation == agentproto.RelationWorksOn
			}
		}
		return false
	})
}
