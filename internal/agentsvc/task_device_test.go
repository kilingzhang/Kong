//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"testing"
)

// A chat is made on the computer that runs its agent, never for another one.
func TestAChatIsMadeWhereItsAgentRuns(t *testing.T) {
	service := newCheckoutTestService(t)
	service.SetSessionDirectory(SessionDirectory{Self: "here"})
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	create := func(server string) (agentproto.Session, error) {
		profile := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "model", "high", "fast")
		profile.ServerID, profile.DeviceRequirements = server, &kongproto.DeviceRequirements{OS: "linux"}
		session, _, err := service.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{ProjectID: project.ID, UserSelection: &profile})
		return session, err
	}
	for _, server := range []string{"", "local", "here"} {
		if session, err := create(server); err != nil || session.UserSelection.ServerID != "" || session.UserSelection.DeviceRequirements != nil || session.UserSelection.Model != "model" {
			t.Fatalf("made for %q: %+v, %v", server, session.UserSelection, err)
		}
	}
	if session, err := create("there"); !errors.Is(err, ErrTaskDeviceUnavailable) {
		t.Fatalf("made for another computer: %+v, %v", session, err)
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
	service.elsewhere.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		calls++
		return "peer-task", nil
	}
	runs := runsElsewhere(service, "peer-task")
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
	if first := (*runs)[0]; calls != 1 || first.Task.ProjectHost != "here" || first.Host != "here" || first.Task.DeviceRequirements != nil || run.Task.SessionHost != "peer-task" {
		t.Fatalf("first dispatch: %+v calls=%d", first, calls)
	}
	service.elsewhere.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		t.Fatal("bound task reprobed devices")
		return "", nil
	}
	if _, err := service.RunScheduledTaskNow(context.Background(), task.ID); err != nil || len(*runs) != 2 || (*runs)[1].Task.SessionID != run.SessionID {
		t.Fatalf("the next run did not go on in the chat: %+v, %v", *runs, err)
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
	if kept := reopened.ListScheduledTasks().Tasks[0]; kept.DeviceRequirements == nil || kept.SessionID != run.SessionID || kept.SessionHost != "peer-task" {
		t.Fatalf("task not persisted: %+v", kept)
	}
	_, err = reopened.HandleScheduleTaskMCP(context.Background(), caller.ID, json.RawMessage(`{"scheduled_task_id":"`+task.ID+`","use_default_device":true}`))
	if err != nil || reopened.ListScheduledTasks().Tasks[0].DeviceRequirements != nil {
		t.Fatalf("returning the task to its default device failed: %v", err)
	}
	if kept := reopened.ListScheduledTasks().Tasks[0]; kept.SessionID != run.SessionID || kept.SessionHost != "peer-task" {
		t.Fatal("changing the task default moved its existing session")
	}
}

// runsElsewhere has the computer device take scheduled runs, and lists them.
func runsElsewhere(service *Service, device string) *[]agentproto.ScheduledRun {
	runs := &[]agentproto.ScheduledRun{}
	service.SetSessionDirectory(SessionDirectory{Self: "here", ScheduledRun: func(_ context.Context, to string, run agentproto.ScheduledRun) (agentproto.ScheduledRunStarted, error) {
		if to != device {
			return agentproto.ScheduledRunStarted{}, errors.New("sent to " + to)
		}
		*runs = append(*runs, run)
		return agentproto.ScheduledRunStarted{SessionID: "sess-" + device, TurnID: fmt.Sprintf("turn-%d", len(*runs))}, nil
	}})
	return runs
}

func TestTaskDeviceScheduledFailureRetry(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	service.elsewhere.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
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
	service.elsewhere.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		calls++
		return "peer-retry", nil
	}
	runsElsewhere(service, "peer-retry")
	run, err = service.RunScheduledTaskNow(context.Background(), task.ID)
	if err != nil || run.SessionID == "" || run.Task.LastRunError != "" || calls != 2 {
		t.Fatalf("retry: %+v %v calls=%d", run, err, calls)
	}
}

func TestTaskDeviceScheduledExplicitAndExistingSession(t *testing.T) {
	service := newCheckoutTestService(t)
	project, _, err := service.AddProject("task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service.elsewhere.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) {
		t.Fatal("explicit or bound task probed devices")
		return "", nil
	}
	service.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.DriverCodex, autoComplete: true})
	runs := runsElsewhere(service, "peer-explicit")
	bound, _, err := service.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	for _, existing := range []bool{false, true} {
		input := agentproto.ScheduledTaskUpsertInput{Title: "affinity", Prompt: "work", ProjectID: project.ID, Engine: agentproto.EngineCodex, DeviceRequirements: &kongproto.DeviceRequirements{OS: "linux"}, Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 60000}, WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}}
		if existing {
			input.SessionID = bound.ID
			input.ThreadMode = agentproto.ScheduledThreadModeContinue
		} else {
			profile := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-test", "", "")
			profile.ServerID = "peer-explicit"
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
		if len(*runs) != 1 || (*runs)[0].Task.UserSelection.Model != "gpt-test" || (*runs)[0].Task.UserSelection.ServerID != "" {
			t.Fatalf("bound=%v runs elsewhere=%+v", existing, *runs)
		}
		if existing && run.SessionID != bound.ID {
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
		in.UserSelection = &agentproto.ExecutionProfile{ServerID: "peer-picked"}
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
	runs := runsElsewhere(service, "peer-picked")
	if run, err := service.RunScheduledTaskNow(context.Background(), input.ID); err != nil || run.SessionID == "" || len(*runs) != 1 || (*runs)[0].Task.Model != "gpt-there" {
		t.Fatalf("the task ran with %+v, %+v, %v", *runs, run, err)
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
