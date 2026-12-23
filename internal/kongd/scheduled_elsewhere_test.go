package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// task saves a scheduled task on hs that runs once an hour.
func (hs *homeServer) task(t *testing.T, ctx context.Context, in agentproto.ScheduledTaskUpsertInput) agentproto.ScheduledTask {
	t.Helper()
	in.Prompt, in.Enabled, in.Engine = "sweep the floor", true, agentproto.EngineFake
	if in.Schedule.Type == "" {
		in.Schedule = agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: time.Hour.Milliseconds()}
	}
	task, err := hs.agent.UpsertScheduledTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func (hs *homeServer) runNow(t *testing.T, ctx context.Context, taskID string) agentproto.ScheduledTask {
	t.Helper()
	run, err := hs.agent.RunScheduledTaskNow(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	return run.Task
}

func (hs *homeServer) taskNow(taskID string) (agentproto.ScheduledTask, bool) {
	for _, task := range hs.agent.ListScheduledTasks().Tasks {
		if task.ID == taskID {
			return task, true
		}
	}
	return agentproto.ScheduledTask{}, false
}

// A task stays where it was made. Its runs are chats of the computer that was
// picked, which tells how they end (docs/specs/chat-home.md 8).
func TestAScheduledTaskRunsOnAnotherComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	there := &agentproto.ExecutionProfile{ServerID: p.chat.hostID}
	root := agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}

	nightly := p.project.task(t, ctx, agentproto.ScheduledTaskUpsertInput{Title: "Nightly", ProjectID: p.projectID, UserSelection: there, WorkspaceStrategy: root})
	p.chat.engine.setHold(true)
	run := p.project.runNow(t, ctx, nightly.ID)
	if run.LastRunStatus != agentproto.ScheduledRunStatusSucceeded || run.LastRunSessionID == "" {
		t.Fatalf("run = %+v", run)
	}
	sess := p.session(t, run.LastRunSessionID)
	if sess.ProjectHost != p.project.hostID || sess.ScheduledTaskID != nightly.ID || sess.Title != "Nightly" || !p.mounted(sess.ID) {
		t.Fatalf("the run's chat = %+v", sess)
	}

	// The task's computer hears how the run ended, also after it was away.
	p.restart(t, ctx, &p.project)
	p.chat.engine.setHold(false)
	p.chat.engine.endHeldTurn("interrupted")
	eventually(t, "the task to hear that its run was stopped", func() bool {
		got, _ := p.project.taskNow(nightly.ID)
		return got.LastRunStatus == agentproto.ScheduledRunStatusFailed && got.LastRunError == "The run was stopped."
	})
	// Going on by hand there makes up for it.
	p.send(t, ctx, sess.ID, "go on")
	eventually(t, "the task to hear that it was done after all", func() bool {
		got, _ := p.project.taskNow(nightly.ID)
		return got.LastRunStatus == agentproto.ScheduledRunStatusSucceeded && got.LastRunError == ""
	})

	// A task that goes on in one chat finds it there again.
	daily := p.project.task(t, ctx, agentproto.ScheduledTaskUpsertInput{Title: "Daily", ProjectID: p.projectID, UserSelection: there, WorkspaceStrategy: root, ThreadMode: agentproto.ScheduledThreadModeContinue})
	first := p.project.runNow(t, ctx, daily.ID)
	eventually(t, "the first run to end", func() bool { return p.chat.idle(first.SessionID) })
	turns := p.chat.turnCount()
	second := p.project.runNow(t, ctx, daily.ID)
	if first.SessionID == "" || first.SessionHost != p.chat.hostID || second.LastRunSessionID != first.SessionID || second.LastRunError != "" {
		t.Fatalf("first run %+v, second %+v", first, second)
	}
	eventually(t, "the second run", func() bool { return p.chat.turnCount() == turns+1 && p.chat.idle(first.SessionID) })
	// It goes with its chat.
	if _, err := p.chat.agent.DeleteSession(ctx, first.SessionID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the task to go with its chat", func() bool { _, ok := p.project.taskNow(daily.ID); return !ok })

	// A task for one time is done with its run.
	once := p.project.task(t, ctx, agentproto.ScheduledTaskUpsertInput{Title: "Once", ProjectID: p.projectID, UserSelection: there, WorkspaceStrategy: root,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeOnce, RunAt: time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)}})
	eventually(t, "the task to be done", func() bool { _, ok := p.project.taskNow(once.ID); return !ok })

	// Its own worktree is made where the project is, also when that is on no
	// branch.
	runGitTest(t, p.repo, "checkout", "-q", "--detach")
	apart := p.project.task(t, ctx, agentproto.ScheduledTaskUpsertInput{Title: "Apart", ProjectID: p.projectID, UserSelection: there,
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceWorktree}})
	run = p.project.runNow(t, ctx, apart.ID)
	if run.LastRunError != "" {
		t.Fatal(run.LastRunError)
	}
	if out := p.exec(t, ctx, run.LastRunSessionID, "git worktree list"); strings.Count(out, "\\n") < 4 || p.session(t, run.LastRunSessionID).WorktreeLeaseID == "" {
		t.Fatalf("worktrees = %s", out)
	}

	// A computer that is away is named.
	p.chat.stop()
	eventually(t, "the other computer to be gone", func() bool { return !p.project.sees(p.chat) })
	if run := p.project.runNow(t, ctx, nightly.ID); run.LastRunStatus != agentproto.ScheduledRunStatusFailed || !strings.Contains(run.LastRunError, "offline") {
		t.Fatalf("run = %+v", run)
	}
}

// Agents see and change the user's scheduled tasks on every computer, and one
// they make stays with them.
func TestAgentsUseScheduledTasksOnOtherComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	nightly := p.project.task(t, ctx, agentproto.ScheduledTaskUpsertInput{Title: "Nightly", ProjectID: p.projectID, WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}})
	agent := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeFullAccess})
	list := func() (tasks []struct {
		ID       string `json:"scheduled_task_id"`
		Title    string `json:"title"`
		Computer string `json:"computer"`
	}) {
		t.Helper()
		raw, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleList, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out struct{ Tasks json.RawMessage }
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out.Tasks, &tasks); err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	if tasks := list(); len(tasks) != 1 || tasks[0].ID != nightly.ID || tasks[0].Computer == "" {
		t.Fatalf("tasks = %+v", tasks)
	}
	if _, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleSave, map[string]any{"scheduled_task_id": nightly.ID, "title": "Every night"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.project.taskNow(nightly.ID); got.Title != "Every night" {
		t.Fatalf("task = %+v", got)
	}
	if out, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleRun, map[string]any{"scheduled_task_id": nightly.ID}); err != nil || !strings.Contains(out, agentproto.ScheduledRunStatusSucceeded) {
		t.Fatalf("run = %s, %v", out, err)
	}
	if got, _ := p.project.taskNow(nightly.ID); got.RunCount != 1 {
		t.Fatalf("task = %+v", got)
	}

	// It may not reach above its own rights there either.
	looker := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeReadOnly})
	if out, err := p.tool(t, ctx, looker.ID, ctrlmcp.ToolScheduleSave, map[string]any{"scheduled_task_id": nightly.ID, "title": "Mine"}); err == nil {
		t.Fatalf("a chat that may only read changed a task: %s", out)
	}

	// One it makes for its project runs with it, on the project's files.
	raw, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleSave, map[string]any{"title": "Mine", "prompt": "check", "bind_to_current_session": false,
		"schedule": map[string]any{"type": "interval", "every_ms": 3600000}})
	if err != nil {
		t.Fatal(err)
	}
	var made struct {
		ID string `json:"scheduled_task_id"`
	}
	if err := json.Unmarshal([]byte(raw), &made); err != nil {
		t.Fatal(err)
	}
	if got, ok := p.chat.taskNow(made.ID); !ok || got.ProjectHost != p.project.hostID {
		t.Fatalf("made %+v", got)
	}
	run := p.chat.runNow(t, ctx, made.ID)
	if run.LastRunError != "" || p.session(t, run.LastRunSessionID).ProjectHost != p.project.hostID {
		t.Fatalf("run = %+v", run)
	}
	if tasks := list(); len(tasks) != 2 {
		t.Fatalf("tasks = %+v", tasks)
	}
}
