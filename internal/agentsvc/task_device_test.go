//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"testing"
)

func TestTaskDeviceCreation(t *testing.T) {
	for _, test := range []struct {
		name         string
		requirements *kongproto.DeviceRequirements
		explicit     string
		choice       string
		selectionErr error
		wantErr      bool
	}{
		{name: "ordinary"},
		{name: "local", requirements: &kongproto.DeviceRequirements{}, choice: "local"},
		{name: "remote", requirements: &kongproto.DeviceRequirements{Labels: []string{"gpu"}}, choice: "peer-gpu"},
		{name: "explicit", requirements: &kongproto.DeviceRequirements{}, explicit: "peer-explicit"},
		{name: "explicit local", requirements: &kongproto.DeviceRequirements{}, explicit: "local"},
		{name: "no match", requirements: &kongproto.DeviceRequirements{}, selectionErr: errors.New("no match"), wantErr: true},
		{name: "empty result", requirements: &kongproto.DeviceRequirements{}, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := newCheckoutTestService(t)
			root := t.TempDir()
			project, _, err := service.AddProject("task", root)
			if err != nil {
				t.Fatal(err)
			}
			root = project.RootPath
			calls := 0
			service.selectTaskDevice = func(_ context.Context, requirements kongproto.DeviceRequirements, cwd string) (string, error) {
				calls++
				if cwd != root {
					t.Fatalf("workspace = %q, want %q", cwd, root)
				}
				if len(requirements.Labels) > 0 {
					requirements.Labels[0] = "changed"
				}
				return test.choice, test.selectionErr
			}
			thinking := true
			opts := agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineCodex, Model: "model", ReasoningEffort: "high", ServiceTier: "fast", ContextWindow: "1m", AlwaysThinking: &thinking, Ultracode: true, RuntimeMode: agentproto.RuntimeModeReadOnly, DeviceRequirements: test.requirements}
			if test.explicit != "" {
				profile := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "model", "high", "fast")
				profile.ServerID = test.explicit
				opts.UserSelection = &profile
			}
			session, _, err := service.CreateSessionWithContext(context.Background(), opts)
			if test.wantErr {
				if !errors.Is(err, ErrTaskDeviceUnavailable) {
					t.Fatalf("error = %v", err)
				}
				if len(service.Index().Sessions) != 0 {
					t.Fatal("no-match created a session")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			wantCalls := 0
			wantServer := test.explicit
			if test.requirements != nil && test.explicit == "" {
				wantCalls = 1
				wantServer = test.choice
			}
			if calls != wantCalls || session.UserSelection.ServerID != wantServer {
				t.Fatalf("calls=%d server=%q", calls, session.UserSelection.ServerID)
			}
			if session.RuntimeMode != agentproto.RuntimeModeReadOnly {
				t.Fatal("lost runtime mode")
			}
			if test.explicit == "" && (session.UserSelection.ContextWindow != "1m" || session.UserSelection.AlwaysThinking == nil || !*session.UserSelection.AlwaysThinking || !session.UserSelection.Ultracode) {
				t.Fatal("lost execution options")
			}
			if test.requirements != nil && len(test.requirements.Labels) > 0 && test.requirements.Labels[0] != "gpu" {
				t.Fatal("selector mutated caller requirements")
			}
		})
	}
}

func TestTaskDeviceMissingSelectorAndPreparedWorkspaces(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: project.ID, DeviceRequirements: &kongproto.DeviceRequirements{}}); !errors.Is(err, ErrTaskDeviceUnavailable) {
		t.Fatalf("missing selector: %v", err)
	}
	if _, _, err := service.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: project.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{Create: agentproto.CreateSessionOptions{ProjectID: project.ID, DeviceRequirements: &kongproto.DeviceRequirements{}}, Strategy: agentproto.WorkspaceStrategy{Type: agentproto.WorkspaceStrategyExistingWorktree}}); err == nil {
		t.Fatal("empty checkout silently used the project root")
	}
	checkout := t.TempDir()
	manager := &checkoutTestManager{leases: map[string]WorktreeLease{"lease": {ID: "lease", ProjectID: project.ID, Path: checkout, Branch: "task"}}}
	service.SetWorktrees(manager)
	driver := &crossEngineSteerMockDriver{name: agentproto.DriverRemote, autoComplete: true}
	service.RegisterDriver(driver)
	service.selectTaskDevice = func(_ context.Context, _ kongproto.DeviceRequirements, cwd string) (string, error) {
		if cwd != checkout {
			t.Fatalf("selected root %q instead of execution checkout %q", cwd, checkout)
		}
		return "peer-checkout", nil
	}
	for _, strategy := range []agentproto.WorkspaceStrategy{
		{Type: agentproto.WorkspaceStrategyExistingWorktree, WorktreePath: checkout},
		{Type: agentproto.WorkspaceStrategyWorktree},
	} {
		session, _, err := service.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{Create: agentproto.CreateSessionOptions{ProjectID: project.ID, DeviceRequirements: &kongproto.DeviceRequirements{}}, Strategy: strategy, InitialPrompt: "work", InitialTurnOpts: agentproto.TurnOptions{SkipTranslation: true}})
		if err != nil {
			t.Fatal(err)
		}
		if session.UserSelection.ServerID != "peer-checkout" || session.WorktreePath != checkout {
			t.Fatalf("wrong execution workspace: %+v", session)
		}
		driver.mu.Lock()
		opened := driver.activeSessions[session.ID]
		driver.mu.Unlock()
		if opened == nil || opened.cfg.Cwd != checkout {
			t.Fatal("driver did not execute in the selected checkout")
		}
	}
	before := len(service.Index().Sessions)
	service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		return "", errors.New("no match")
	}
	if _, _, err := service.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{Create: agentproto.CreateSessionOptions{ProjectID: project.ID, DeviceRequirements: &kongproto.DeviceRequirements{}}, Strategy: agentproto.WorkspaceStrategy{Type: agentproto.WorkspaceStrategyWorktree}}); !errors.Is(err, ErrTaskDeviceUnavailable) {
		t.Fatalf("no match: %v", err)
	}
	if len(service.Index().Sessions) != before || len(manager.releases) != 1 {
		t.Fatal("failed placement leaked session or lease")
	}
	if _, _, err := service.SetProjectScripts(project.ID, []agentproto.ProjectScript{{Name: "Setup", Command: "must not execute", RunOnWorktreeCreate: true}}); err != nil {
		t.Fatal(err)
	}
	for _, choice := range []string{"local", "peer-checkout"} {
		service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) { return choice, nil }
		if _, _, err := service.LaunchSessionWithWorkspace(context.Background(), agentproto.LaunchSessionWithWorkspaceOptions{Create: agentproto.CreateSessionOptions{ProjectID: project.ID, DeviceRequirements: &kongproto.DeviceRequirements{}}, Strategy: agentproto.WorkspaceStrategy{Type: agentproto.WorkspaceStrategyWorktree}}); err == nil {
			t.Fatal("unavailable setup silently skipped")
		}
		if len(service.Index().Sessions) != before {
			t.Fatal("unprepared worktree created a session")
		}
	}
}

func TestTaskDeviceLocalDispatchKeepsExecutionOptions(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		service := newCheckoutTestService(t)
		project, _, err := service.AddProject("task", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		if automatic {
			service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
				calls++
				return "local", nil
			}
		}
		driver := &crossEngineSteerMockDriver{name: agentproto.DriverCodex, autoComplete: true}
		service.RegisterDriver(driver)
		thinking := true
		opts := agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineCodex, Model: "gpt-test", ReasoningEffort: "high", ServiceTier: "fast", ContextWindow: "1m", AlwaysThinking: &thinking, Ultracode: true, RuntimeMode: agentproto.RuntimeModeReadOnly}
		if automatic {
			opts.DeviceRequirements = &kongproto.DeviceRequirements{}
		}
		session, _, err := service.CreateSessionWithOptions(opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.StartTurnWithOptions(context.Background(), session.ID, "work", agentproto.TurnOptions{Engine: agentproto.EngineCodex, SkipTranslation: true}); err != nil {
			t.Fatal(err)
		}
		driver.mu.Lock()
		opened := driver.activeSessions[session.ID]
		driver.mu.Unlock()
		if opened == nil {
			t.Fatal("did not dispatch to the local driver")
		}
		config := opened.cfg
		if config.Profile.ContextWindow != "1m" || config.Profile.AlwaysThinking == nil || !*config.Profile.AlwaysThinking || !config.Profile.Ultracode || config.RuntimeMode != agentproto.RuntimeModeReadOnly {
			t.Fatalf("lost local options: %+v", config)
		}
		if automatic && calls != 1 || !automatic && calls != 0 {
			t.Fatalf("automatic=%v probes=%d", automatic, calls)
		}
	}
}

func TestTaskDeviceScheduledMCPPersistenceAndBoundAffinity(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller, _, err := service.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineCodex, RuntimeMode: agentproto.RuntimeModeWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		calls++
		return "peer-task", nil
	}
	driver := &crossEngineSteerMockDriver{name: agentproto.DriverRemote, autoComplete: true}
	service.RegisterDriver(driver)
	result, err := service.HandleScheduleTaskMCP(context.Background(), caller.ID, json.RawMessage(`{"title":"auto task","prompt":"work","enabled":false,"bind_to_current_session":false,"device_requirements":{"labels":["gpu"]},"schedule":{"type":"interval","every_ms":60000}}`))
	if err != nil {
		t.Fatal(err)
	}
	var summary mcpScheduledTaskSummary
	if err := json.Unmarshal(result, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.DeviceRequirements == nil || calls != 0 {
		t.Fatal("MCP did not preserve deferred requirements")
	}
	updated, err := service.HandleScheduleTaskMCP(context.Background(), caller.ID, json.RawMessage(`{"scheduled_task_id":"`+summary.ScheduledTaskID+`","title":"updated"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(updated, &summary); err != nil || summary.DeviceRequirements == nil {
		t.Fatalf("update lost requirements: %s, %v", updated, err)
	}
	task := service.ListScheduledTasks().Tasks[0]
	task.ThreadMode = agentproto.ScheduledThreadModeContinue
	input := agentproto.ScheduledTaskUpsertInput{ID: task.ID, Title: task.Title, Prompt: task.Prompt, Enabled: false, ProjectID: project.ID, ThreadMode: task.ThreadMode, WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}, Engine: agentproto.EngineCodex, RuntimeMode: caller.RuntimeMode, Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60000}}
	if _, err := service.UpsertScheduledTask(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	run, err := service.RunScheduledTaskNow(context.Background(), task.ID)
	if err != nil || run.SessionID == "" || run.Task.LastRunError != "" {
		t.Fatalf("run: %+v %v", run, err)
	}
	session, _, ok := service.FindSession(run.SessionID)
	if !ok || session.UserSelection.ServerID != "peer-task" || calls != 1 {
		t.Fatalf("first dispatch: %+v calls=%d", session, calls)
	}
	service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		t.Fatal("bound task reprobed devices")
		return "", nil
	}
	if _, err := service.RunScheduledTaskNow(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	stateDir := service.StateDir()
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	persisted, _, ok := reopened.FindSession(session.ID)
	if !ok || persisted.UserSelection.ServerID != "peer-task" || persisted.UserSelection.DeviceRequirements == nil {
		t.Fatalf("session persistence: %+v", persisted)
	}
	if reopened.ListScheduledTasks().Tasks[0].DeviceRequirements == nil {
		t.Fatal("task requirements not persisted")
	}
	_, err = reopened.HandleScheduleTaskMCP(context.Background(), caller.ID, json.RawMessage(`{"scheduled_task_id":"`+task.ID+`","use_default_device":true}`))
	if err != nil || reopened.ListScheduledTasks().Tasks[0].DeviceRequirements != nil {
		t.Fatalf("returning the task to its default device failed: %v", err)
	}
	bound, _, ok := reopened.FindSession(session.ID)
	if !ok || bound.UserSelection.ServerID != "peer-task" {
		t.Fatal("changing the task default moved its existing session")
	}
}

func TestTaskDeviceScheduledFailureRetryAndRoomMemberProfiles(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		calls++
		return "", errors.New("no device")
	}
	task, err := service.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{Title: "retry", Prompt: "work", ProjectID: project.ID, ThreadMode: agentproto.ScheduledThreadModeContinue, WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}, Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60000}, DeviceRequirements: &kongproto.DeviceRequirements{}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := service.RunScheduledTaskNow(context.Background(), task.ID)
	if err != nil || run.Task.LastRunStatus != agentproto.ScheduledRunStatusFailed || run.Task.LastRunError == "" || run.SessionID != "" || len(service.Index().Sessions) != 0 {
		t.Fatalf("failure not reported cleanly: %+v %v", run, err)
	}
	service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		calls++
		return "peer-retry", nil
	}
	service.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.DriverRemote, autoComplete: true})
	run, err = service.RunScheduledTaskNow(context.Background(), task.ID)
	if err != nil || run.SessionID == "" || run.Task.LastRunError != "" || calls != 2 {
		t.Fatalf("retry: %+v %v calls=%d", run, err, calls)
	}
	profile := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "model", "high", "")
	profile.DeviceRequirements = &kongproto.DeviceRequirements{OS: "linux"}
	// Room members are started like this (kongd room_tools.go), so they
	// pick a device the same way.
	member := func(sel agentproto.ExecutionProfile) (agentproto.Session, error) {
		sess, _, err := service.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{
			ProjectID:     project.ID,
			UserSelection: &sel,
			Lineage:       &agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember, SpawnedBySessionID: run.SessionID},
		})
		return sess, err
	}
	child, err := member(profile)
	if err != nil || child.UserSelection.ServerID != "peer-retry" || calls != 3 {
		t.Fatalf("member: %+v %v calls=%d", child, err, calls)
	}
	profile.ServerID = "peer-explicit"
	child, err = member(profile)
	if err != nil || child.UserSelection.ServerID != "peer-explicit" || calls != 3 {
		t.Fatalf("explicit member: %+v %v calls=%d", child, err, calls)
	}
}

func TestTaskDeviceScheduledExplicitAndExistingSession(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		t.Fatal("explicit or bound task probed devices")
		return "", nil
	}
	service.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.DriverCodex, autoComplete: true})
	service.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.DriverRemote, autoComplete: true})
	bound, _, err := service.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	for _, existing := range []bool{false, true} {
		input := agentproto.ScheduledTaskUpsertInput{Title: "affinity", Prompt: "work", ProjectID: project.ID, Engine: agentproto.EngineCodex, DeviceRequirements: &kongproto.DeviceRequirements{OS: "linux"}, Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60000}, WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}}
		wantServer := "peer-explicit"
		if existing {
			input.SessionID = bound.ID
			input.ThreadMode = agentproto.ScheduledThreadModeContinue
			wantServer = ""
		} else {
			profile := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-test", "", "")
			profile.ServerID = wantServer
			input.UserSelection = &profile
		}
		task, err := service.UpsertScheduledTask(context.Background(), input)
		if err != nil {
			t.Fatal(err)
		}
		run, err := service.RunScheduledTaskNow(context.Background(), task.ID)
		if err != nil || run.SessionID == "" || run.Task.LastRunError != "" {
			t.Fatalf("run=%+v %v", run, err)
		}
		session, _, ok := service.FindSession(run.SessionID)
		if !ok || session.UserSelection.ServerID != wantServer {
			t.Fatalf("bound=%v session=%+v", existing, session)
		}
		if existing && session.ID != bound.ID {
			t.Fatal("replaced a bound session")
		}
	}
}

func TestScheduledTaskDeviceChoiceReplacesTheEarlierOne(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	input := agentproto.ScheduledTaskUpsertInput{
		Title: "device", Prompt: "work", ProjectID: project.ID, Engine: agentproto.EngineCodex, Model: "gpt-there",
		Schedule:          agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60000},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot},
	}
	save := func(change func(in *agentproto.ScheduledTaskUpsertInput)) agentproto.ScheduledTask {
		t.Helper()
		in := input
		change(&in)
		task, err := service.UpsertScheduledTask(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		input.ID = task.ID
		return task
	}
	device := func(task agentproto.ScheduledTask) string {
		if task.UserSelection == nil {
			return ""
		}
		return task.UserSelection.ServerID
	}
	pick := func(in *agentproto.ScheduledTaskUpsertInput) {
		in.UserSelection = &agentproto.ExecutionProfile{ServerID: "peer-picked", WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach}
	}
	if task := save(func(in *agentproto.ScheduledTaskUpsertInput) {
		in.DeviceRequirements = &kongproto.DeviceRequirements{OS: "linux"}
	}); task.DeviceRequirements == nil {
		t.Fatalf("requirements not saved: %+v", task)
	}
	if task := save(pick); device(task) != "peer-picked" || task.DeviceRequirements != nil {
		t.Fatalf("picking a device kept the requirements: %+v", task)
	}
	if task := save(func(*agentproto.ScheduledTaskUpsertInput) {}); device(task) != "peer-picked" {
		t.Fatalf("an edit that does not name a device lost it: %+v", task)
	}
	session, err := service.createScheduledTaskSession(context.Background(), service.ListScheduledTasks().Tasks[0], project)
	if err != nil || session.UserSelection.ServerID != "peer-picked" || session.UserSelection.Model != "gpt-there" {
		t.Fatalf("the task's session runs on %+v, %v", session.UserSelection, err)
	}
	if task := save(func(in *agentproto.ScheduledTaskUpsertInput) {
		in.DeviceRequirements = &kongproto.DeviceRequirements{OS: "linux"}
	}); device(task) != "" || task.DeviceRequirements == nil {
		t.Fatalf("requirements kept the picked device: %+v", task)
	}
	save(pick)
	if task := save(func(in *agentproto.ScheduledTaskUpsertInput) { in.UseDefaultDevice = true }); device(task) != "" || task.DeviceRequirements != nil {
		t.Fatalf("the default device kept the earlier choice: %+v", task)
	}
}
