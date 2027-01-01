//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// scheduleHome is this computer as the one that keeps a scheduled task.
type scheduleHome struct {
	mu    sync.Mutex
	task  agentproto.ScheduledTask
	saved []agentproto.ScheduledTaskUpsertInput
}

func serveDependencies(gw *FakeGateway) *scheduleHome {
	daily := agentproto.ScheduledTaskSchedule{Type: agentproto.ScheduleTypeFixedTime, TimeOfDay: "09:00", Weekdays: []int{1}}
	h := &scheduleHome{task: agentproto.ScheduledTask{
		ID: "deps", Title: "Dependencies", Prompt: "Bring the libraries up to date. Leave out those that break the build, and say which.", Enabled: true,
		ProjectID: "proj-1", Engine: agentproto.EngineCodex, Schedule: daily, NextRunAt: agentproto.FormatScheduledISO(*agentproto.NextScheduledRunAt(daily, time.Now())),
	}}
	gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		return agentproto.ScheduledTaskListResult{Tasks: []agentproto.ScheduledTask{h.task.Clone()}, TimeZone: "UTC"}, nil
	})
	gw.Handle("agent.scheduled_tasks.upsert", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		var in agentproto.ScheduledTaskUpsertInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		h.saved = append(h.saved, in)
		if h.task.Flow = in.Flow; in.Flow != nil && in.Flow.Template == "" {
			h.task.Flow = nil
		}
		return h.task.Clone(), nil
	})
	return h
}

// ran has the task start its Workflow, as its computer does on its time.
func (h *scheduleHome) ran(t *testing.T, flows *flowHome) string {
	t.Helper()
	const id = "run-of-deps"
	small := flow.BuiltIn()[slices.IndexFunc(flow.BuiltIn(), func(t agentproto.FlowTemplate) bool { return t.ID == flow.BuiltInSmallFix })]
	start := agentproto.FlowStart{
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerSchedule, Device: taskTestDevice, ID: h.task.ID, Title: h.task.Title}, Name: small.Name, Wanted: h.task.Prompt,
		Template: small.ID, Version: small.Version, Drawing: small.Drawing.Clone(), Project: &agentproto.IssueProject{ID: "proj-1"}, Folder: "/work/proj-1", Worktree: true,
	}
	enter := agentproto.FlowEnter{Visit: "v1", Node: start.Drawing.Graph().Start(), Round: 1}
	flows.mu.Lock()
	err := flows.write(id, agentproto.IssueAuthor{Kind: agentproto.IssueByKong, ID: h.task.ID, Name: h.task.Title},
		agentproto.FlowRecord{Kind: agentproto.FlowRecordStart, Start: &start}, agentproto.FlowRecord{Kind: agentproto.FlowRecordEnter, Enter: &enter})
	if err == nil {
		err = flows.settle(id)
	}
	flows.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if flows.tell != nil {
		flows.tell(flows.view(id).FlowSummary)
	}
	h.mu.Lock()
	h.task.LastRunFlow, h.task.LastRunStatus, h.task.LastRunAt = id, agentproto.ScheduledRunStatusSucceeded, agentproto.FormatScheduledISO(time.Now().Add(-3*time.Minute))
	h.mu.Unlock()
	return id
}

// TestAScheduledTaskStartsAWorkflow sets a scheduled task to a Workflow in its
// editor, follows its run from the list to the canvas, and goes from there
// back to the task (docs/specs/workflows.md 7).
func TestAScheduledTaskStartsAWorkflow(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	flows := serveFlows(gw)
	serveTasks(t, a, gw, tt)
	h := serveDependencies(gw)
	hear := func(event string, v any) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if !a.chatCtrl().HandleAgentServerEvent(event, raw) {
			t.Errorf("the app did not take %s", event)
		}
	}
	flows.tell = func(s agentproto.FlowSummary) { hear("agent_flow_changed", s) }
	settleTasks(tt)
	layout := a.wsCtrl().EnsureLayout
	clickNamed(t, tt, ui.RoleTab, tx.SidesSchedules())
	waitTasks(t, tt, "the scheduled task", func() bool { return tt.HasText("Dependencies") })
	if err := tt.Click("Dependencies"); err != nil {
		t.Fatal(err)
	}
	// It is a chat, until a Workflow is picked.
	waitTasks(t, tt, "the editor", func() bool { return tt.HasText(tx.SchedTaskFlowNone()) && tt.HasText(tx.SchedTaskFieldDestination()) })
	clickNamed(t, tt, ui.RolePopUpButton, tx.FlowTitle()+": "+tx.SchedTaskFlowNone())
	if err := tt.ChooseMenuItem(tx.FlowWordSmallFix()); err != nil {
		t.Fatalf("%v; the menu has %q", err, tt.Menu())
	}
	settleTasks(tt)
	if tt.HasText(tx.SchedTaskFieldDestination()) || !tt.HasText(tx.SchedTaskFlowHint()) {
		t.Fatalf("the editor of a Workflow shows %v", tt.Texts())
	}
	clickNamed(t, tt, ui.RoleSwitch, tx.SchedTaskFlowOneAtATime())
	settleTasks(tt)
	shotTasks(tt, "schedule-editor")
	clickNamed(t, tt, ui.RoleButton, tx.SchedTaskSaveAction())
	waitTasks(t, tt, "the save", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.saved) == 1 && !a.settings.SchedTasks.EditorUI.EditorOpen
	})
	if f := h.saved[0].Flow; f == nil || f.Template != flow.BuiltInSmallFix || !f.OneAtATime || len(f.Allowed) != 0 {
		t.Fatalf("saved %+v", f)
	}

	// Its time comes. The row says how the run goes, and leads to it.
	id := h.ran(t, flows)
	list := agentproto.ScheduledTaskListResult{Tasks: []agentproto.ScheduledTask{h.task.Clone()}, TimeZone: "UTC"}
	hear("agent_scheduled_tasks_changed", list)
	waitTasks(t, tt, "the run in the list", func() bool { return tt.HasText(tx.FlowRunRunning()) && flowButtonShows(tt, tx.FlowWordBuild()) })
	shotTasks(tt, "schedule-list")
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordBuild())
	waitTasks(t, tt, "the canvas", func() bool { return layout().InWorkflows() && tt.HasText(tx.FlowCanvas()) })
	if got := a.workflowsUI().Place(); got != "run\n"+id {
		t.Fatalf("the Workflow side shows %q", got)
	}
	shotTasks(tt, "schedule-canvas")

	// The run says that it is a scheduled task's, and leads back to it.
	clickNamed(t, tt, ui.RoleButton, tx.FlowOwnerSchedule())
	waitTasks(t, tt, "the way back to the task", func() bool { return layout().InSchedules() && a.settings.SchedTasks.EditorUI.EditorOpen })
	if d := a.settings.SchedTasks.EditorUI.Draft; d.EditingID != "deps" || d.Flow == nil || !d.Flow.OneAtATime {
		t.Fatalf("the editor has %+v", d)
	}
	// The tag of the row leads to the Workflow itself.
	a.settings.SchedTasks.EditorUI.EditorOpen = false
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.FlowWordSmallFix())
	settleTasks(tt)
	if got := a.workflowsUI().Place(); !layout().InWorkflows() || got != "workflow\n"+localServerID+"\n"+flow.BuiltInSmallFix {
		t.Fatalf("the tag leads to %q on %q", got, layout().Side())
	}
}

// TestPhoneScheduledTaskStartsAWorkflow is the same on a phone, where the
// scheduled tasks are a page of Settings and the editor a sheet.
func TestPhoneScheduledTaskStartsAWorkflow(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	flows := serveFlows(gw)
	serveTasks(t, a, gw, tt)
	h := serveDependencies(gw)
	h.task.Flow = &agentproto.ScheduledFlow{Template: flow.BuiltInSmallFix, Name: "Small fix", Allowed: []string{"merge"}}
	id := h.ran(t, flows)
	a.flows().ForgetServers() // the window read the runs before there was one
	a.openScheduledTasks(localServerID, "")
	waitTasks(t, tt, "the run in the list", func() bool { return tt.HasText("Dependencies") && tt.HasText(tx.FlowRunRunning()) })
	shotTasks(tt, "phone-schedule-list")
	a.openScheduledTasks(localServerID, "deps")
	waitTasks(t, tt, "the sheet", func() bool { return a.settings.SchedTasks.EditorUI.EditorOpen && tt.HasText(tx.SchedTaskFlowHint()) })
	a.settings.SchedTasks.EditorUI.EditorScroll.ScrollTo(0, 420)
	settleTasks(tt)
	if n, ok := tt.AccessByRole(ui.RoleSwitch, tx.FlowWordMerge()); !ok || !n.Checked {
		t.Fatalf("the yes to the merge does not show: %v", tt.Texts())
	}
	shotTasks(tt, "phone-schedule-editor")
	a.settings.SchedTasks.EditorUI.EditorOpen = false
	settleTasks(tt)

	// The row's menu opens the run as a screen, and Settings is put away.
	(&settingsHost{a: a}).OpenFlowRun(id)
	waitTasks(t, tt, "the run", func() bool { return a.workflowsUI().Opened() && tt.HasText("Dependencies") })
	if ws := a.wsCtrl(); !ws.EnsureLayout().InWorkflows() || ws.NavA.PhoneOnSessionList || a.settings.Window.InWindowOpen {
		t.Fatalf("the run opened on %q, list=%v, settings=%v", ws.EnsureLayout().Side(), ws.NavA.PhoneOnSessionList, a.settings.Window.InWindowOpen)
	}
	shotTasks(tt, "phone-schedule-run")
}
