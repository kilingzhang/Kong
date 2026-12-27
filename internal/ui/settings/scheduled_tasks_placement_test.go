package settings

import (
	"reflect"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

type placementSettingsHost struct {
	*fakeHost
	input  agentproto.ScheduledTaskUpsertInput
	hostID string
	gw     *gateway.Manager
}

func (host *placementSettingsHost) GWMgr() *gateway.Manager { return host.gw }

func (host *placementSettingsHost) UpsertScheduledTaskAsync(serverID string, input agentproto.ScheduledTaskUpsertInput, done func(agentproto.ScheduledTask, error)) {
	host.hostID = serverID
	host.input = input
}

func TestScheduledTaskDevicePlacementRoundTrip(t *testing.T) {
	for _, requirements := range []*kongproto.DeviceRequirements{nil, {}, {
		OS: "macos", Arch: "arm64", Model: "Mac Studio", Chip: "M4 Max", GPU: "Apple GPU",
		Labels: []string{"build", "quiet"}, MinCPUCores: 8, MinMemoryBytes: 32 << 30,
		MinAvailableMemoryBytes: 16 << 30, MinFreeDiskBytes: 64 << 30,
	}} {
		host := &placementSettingsHost{fakeHost: newFakeHost()}
		controller := New(host)
		task := agentproto.ScheduledTask{ID: "task", ProjectID: "project", DeviceRequirements: requirements}
		controller.SchedTasks.EditorUI.Draft = scheduledTaskToDraft("explicit-peer", task)
		controller.saveScheduledTaskUpsert("Task", "Prompt", agentproto.ScheduledTaskWorkspaceStrategy{}, agentproto.ScheduledTaskUpsertSchedule{})
		if host.hostID != "explicit-peer" || host.input.ProjectID != "project" {
			t.Fatalf("placement changed explicit device or project: %q %+v", host.hostID, host.input)
		}
		if !reflect.DeepEqual(host.input.DeviceRequirements, requirements) {
			t.Fatalf("requirements did not round-trip: got %+v want %+v", host.input.DeviceRequirements, requirements)
		}
		if requirements != nil && host.input.DeviceRequirements == requirements {
			t.Fatal("saved requirements must not alias the original task")
		}
	}
}

func TestScheduledTaskDevicePlacementCanReturnToDefault(t *testing.T) {
	host := &placementSettingsHost{fakeHost: newFakeHost()}
	controller := New(host)
	task := agentproto.ScheduledTask{ID: "task", ProjectID: "project", DeviceRequirements: &kongproto.DeviceRequirements{Labels: []string{"build"}}}
	draft := scheduledTaskToDraft(kit.LocalServerID, task)
	draft.DevicePlacement.Requirements = nil
	controller.SchedTasks.EditorUI.Draft = draft
	controller.saveScheduledTaskUpsert("Task", "Prompt", agentproto.ScheduledTaskWorkspaceStrategy{}, agentproto.ScheduledTaskUpsertSchedule{})
	if !host.input.UseDefaultDevice || host.input.DeviceRequirements != nil {
		t.Fatal("turning automatic placement off must explicitly clear saved requirements")
	}
}

func TestScheduledTaskDevicePlacementDefaultsToExistingHost(t *testing.T) {
	host := newFakeHost()
	controller := New(host)
	draft := newDefaultScheduledTaskDraft(controller, kit.LocalServerID)
	if draft.DevicePlacement.Requirements != nil {
		t.Fatal("new task must default to the existing host")
	}
}

func TestScheduledTaskKeepsThePickedDevice(t *testing.T) {
	const device = "hostid:b0b0b0b0c1c1c1c1d2d2d2d2e3e3e3e3"
	settings, rt := prefs.Default(), gateway.NewRuntime()
	host := &placementSettingsHost{fakeHost: newFakeHost(), gw: gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &settings})}
	controller := New(host)
	draft := &controller.SchedTasks.EditorUI.Draft
	open := func(task agentproto.ScheduledTask) {
		task.ID, task.ProjectID = "task", "project"
		controller.OpenEditScheduledTaskEditor(kit.LocalServerID, task)
	}
	open(agentproto.ScheduledTask{Model: "gpt-here", ReasoningEffort: "high"})
	save := func() {
		controller.saveScheduledTaskUpsert("Task", "Prompt", agentproto.ScheduledTaskWorkspaceStrategy{}, agentproto.ScheduledTaskUpsertSchedule{})
	}

	draft.DevicePlacement.TargetServerID = device
	controller.syncScheduledTaskModels(draft)
	if draft.Model != "" || draft.Effort != "" {
		t.Fatalf("the model of this computer stayed chosen for another one: %+v", draft)
	}
	draft.Model = "gpt-there"
	save()
	sel := host.input.UserSelection
	if sel == nil || sel.ServerID != device || host.input.UseDefaultDevice {
		t.Fatalf("the picked device was not saved: %+v", host.input)
	}

	open(agentproto.ScheduledTask{Model: "gpt-there", UserSelection: sel})
	controller.syncScheduledTaskModels(draft)
	if draft.DevicePlacement.Target() != device || draft.Model != "gpt-there" {
		t.Fatalf("editing the task lost its device or model: %+v", draft)
	}
	draft.DevicePlacement.TargetServerID = ""
	save()
	if host.input.UserSelection != nil || !host.input.UseDefaultDevice {
		t.Fatalf("the task did not return to the project's computer: %+v", host.input)
	}
}
