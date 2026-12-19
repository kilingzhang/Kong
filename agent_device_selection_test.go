package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/chat"
	settingsui "kong/internal/ui/settings"
)

const (
	deviceTestHostID = "hostid:d3a49483b041a1963293253f83f9bd99"
	deviceTestNodeID = "host:peer-d3a49483b041a1963293253f83f9bd99"
	deviceTestProj   = "proj-kong"
)

// devicePair is a Mac with DeepSeek on Codex, linked to build-box, which has
// GPT on Codex and Claude Code signed in to two accounts.
type devicePair struct {
	*testing.T
	a       *app
	tt      *testpreview.Tester
	gw      *FakeGateway
	blk     *UIBlock
	creates chan map[string]any
}

func newDevicePair(t *testing.T, sessions ...agentproto.Session) *devicePair {
	t.Helper()
	return newDevicePairWith(t, nil, sessions...)
}

// newDevicePairWith is newDevicePair with more computers linked to the Mac.
func newDevicePairWith(t *testing.T, others []kongrpc.MeshNodeSummary, sessions ...agentproto.Session) *devicePair {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	efforts := []string{"low", "medium", "high"}
	codex := map[bool]agentproto.DaemonStatus{
		false: {Running: true, CodexPath: "/usr/local/bin/codex", Models: []agentproto.ModelOption{
			{Model: "deepseek-v4.1-flash", DisplayName: "DeepSeek V4.1 Flash", IsDefault: true, DefaultReasoningEffort: "high", SupportedEfforts: efforts},
			{Model: "gpt-shared", DisplayName: "GPT Shared", DefaultReasoningEffort: "medium", SupportedEfforts: efforts},
		}},
		true: {Running: true, CodexPath: "/usr/bin/codex", Models: []agentproto.ModelOption{
			{Model: "gpt-remote", DisplayName: "GPT Remote", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: efforts},
			{Model: "gpt-shared", DisplayName: "GPT Shared", DefaultReasoningEffort: "medium", SupportedEfforts: efforts},
		}},
	}
	claude := map[bool]agentproto.ClaudeStatus{
		false: {Probed: true},
		true: {Installed: true, Probed: true, AuthStatus: agentproto.ClaudeAuthStatusAuthenticated, Models: []agentproto.ModelOption{
			{Model: "opus-remote", DisplayName: "Opus Remote", IsDefault: true, DefaultReasoningEffort: "high", SupportedEfforts: efforts},
		}},
	}
	gw := newFakeGateway("hostid:d578e8aac6faba342630ced4719f92d8")
	status := func(_ context.Context, nodeID string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		remote := nodeID == deviceTestNodeID
		switch agentproto.NormalizeEngine(in.Driver) {
		case agentproto.EngineCodex:
			return agentproto.BuildCodexProviderStatusSnapshot(codex[remote]), nil
		case agentproto.EngineClaude:
			return agentproto.BuildClaudeProviderStatusSnapshot("", claude[remote]), nil
		}
		return agentproto.ProviderStatusSnapshot{Driver: in.Driver}, nil
	}
	gw.Handle("provider.status", status)
	gw.Handle("provider.refresh", status)
	creates := make(chan map[string]any, 1)
	gw.Handle("agent.session.create", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in map[string]any
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		creates <- in
		return nil, context.Canceled
	})
	card := kongproto.NodeCard{HostID: deviceTestHostID, Label: "build-box", Platform: "darwin"}
	card.Capabilities.SupportsAttachedWorkspace = true
	card.Capabilities.AttachedWorkspaceStatus = kongproto.AttachedWorkspaceStatusReady
	gw.bootstrap.AgentIndex = agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: deviceTestProj, Name: "Kong", RootPath: "/Users/someone/Kong"}},
		Sessions: sessions,
	}
	gw.bootstrap.MeshNodes = append([]kongrpc.MeshNodeSummary{{
		ID: deviceTestNodeID, HostID: deviceTestHostID, Label: "build-box", Online: true, NodeCard: &card,
	}}, others...)

	a := newApp()
	a.prefs.Interface.Language = "en"
	boot, err := gw.Bootstrap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a.gwMgr().ApplyConnectedGateway(gw, boot, localServerID, "MacBook", "local", 0)
	a.chatCtrl().EnsureModelCatalogsForServerAsync(localServerID)
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if len(sessions) > 0 {
		a.chatCtrl().SwitchBlockSession(blk, sessions[0].ID)
	} else {
		a.chatCtrl().AgentSelectProjectForPane(blk.ID, deviceTestProj)
	}
	return &devicePair{T: t, a: a, tt: newTester(t, a), gw: gw, blk: blk, creates: creates}
}

func (d *devicePair) pane() *chat.PaneView { return d.a.chatCtrl().State.EnsurePaneView(d.blk.ID) }

// showsModel waits for the composer's model control to read label.
func (d *devicePair) showsModel(label string) {
	d.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		d.tt.Frame()
		if _, ok := d.tt.AccessByRole(ui.RoleButton, label); ok {
			return
		}
		if time.Now().After(deadline) {
			d.Fatalf("the model control does not read %q, texts=%v", label, d.tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (d *devicePair) snapshot(name string) {
	d.Helper()
	for range 4 {
		d.tt.Advance(250 * time.Millisecond)
		d.tt.Frame()
	}
	saveSchedulingRenderSnapshot(d.T, d.tt, name)
}

// runOn moves a new chat from current to device the way a person does:
// the chip under the message box, Run on Another Device…, the device, Done.
func (d *devicePair) runOn(current, device string) {
	d.Helper()
	tx := d.a.msg()
	chip := "Kong"
	if current != tx.DevicePlacementThisDevice() {
		chip += " · " + tx.ChatChipOn(current)
	}
	trigger, ok := d.tt.AccessByRole(ui.RolePopUpButton, chip)
	if !ok {
		d.Fatalf("no chip %q under the message box, texts=%v", chip, d.tt.Texts())
	}
	d.tt.ClickAt(trigger.Bounds.X+trigger.Bounds.W/2, trigger.Bounds.Y+trigger.Bounds.H/2)
	d.tt.Frame()
	click(d.T, d.tt, tx.RunElsewhereMenu())
	click(d.T, d.tt, device)
	click(d.T, d.tt, tx.DevicePlacementDone())
	d.tt.Frame()
}

func (d *devicePair) pick(engine, model string) {
	d.Helper()
	d.a.chatCtrl().SelectComposerEngineAndModel(d.a.msg(), d.blk, d.pane(), deviceTestNodeID, engine, model, true)
	d.tt.Frame()
}

func TestNewSessionOffersTheAgentsOfThePickedDevice(t *testing.T) {
	d := newDevicePair(t)
	d.a.gwMgr().SetComposerSelectionForProjectFull(deviceTestProj, prefs.ComposerProjectSelection{Model: "deepseek-v4.1-flash", Effort: "high"})
	home := d.a.msg().DevicePlacementThisDevice()
	d.showsModel("DeepSeek V4.1 Flash · High")
	d.snapshot("device-selection-01-this-mac")

	d.runOn(home, "build-box")
	d.showsModel("Default Model · Medium")
	if d.tt.HasText("DeepSeek V4.1 Flash") {
		t.Fatalf("still shows a model build-box does not have, texts=%v", d.tt.Texts())
	}
	d.snapshot("device-selection-02-other-device")

	agents := d.a.chatCtrl().AvailableComposerAgents(d.a.msg(), deviceTestNodeID)
	if !slices.ContainsFunc(agents, func(ag chat.ComposerAgentSpec) bool { return ag.ID == agentproto.EngineClaude }) {
		t.Fatalf("build-box's Claude Code is missing: %+v", agents)
	}
	click(t, d.tt, "Default Model · Medium")
	models, ok := d.tt.AccessByRole(ui.RoleButton, d.a.msg().AgentModelDefault())
	if !ok {
		t.Fatalf("the picker has no model list, texts=%v", d.tt.Texts())
	}
	d.tt.ClickAt(models.Bounds.X+models.Bounds.W/2, models.Bounds.Y+models.Bounds.H/2)
	d.tt.Frame()
	if !d.tt.HasText("GPT Remote") || d.tt.HasText("DeepSeek V4.1 Flash") || !hasAccessContaining(d.tt, d.a.msg().ComposerEngineClaude()) {
		t.Fatalf("the picker does not list build-box's agents and models, texts=%v", d.tt.Texts())
	}
	d.snapshot("device-selection-03-picker")
	d.pane().PickerUI.ModelPickerOpen = false

	// Each computer keeps its own choice.
	d.pick(agentproto.EngineClaude, "opus-remote")
	d.showsModel("Opus Remote · High")
	d.snapshot("device-selection-04-claude")
	d.runOn("build-box", home)
	d.showsModel("DeepSeek V4.1 Flash · High")
	d.runOn(home, "build-box")
	d.showsModel("Opus Remote · High")

	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "hello")
	var create map[string]any
	select {
	case create = <-d.creates:
	case <-time.After(3 * time.Second):
		t.Fatal("no session was created")
	}
	selection, _ := create["user_selection"].(map[string]any)
	if create["engine"] != agentproto.EngineClaude || create["model"] != "opus-remote" || selection["server_id"] != deviceTestHostID ||
		selection["workspace_attach_mode"] != kongproto.WorkspaceAttachModeAttach {
		t.Fatalf("created with %v", create)
	}
}

func TestNewDeviceStartsWithTheProjectsModelWhenItHasIt(t *testing.T) {
	d := newDevicePair(t)
	d.a.gwMgr().SetComposerSelectionForProjectFull(deviceTestProj, prefs.ComposerProjectSelection{Model: "gpt-shared", Effort: "low"})
	d.showsModel("GPT Shared · Low")
	d.runOn(d.a.msg().DevicePlacementThisDevice(), "build-box")
	d.showsModel("GPT Shared · Low")
}

func TestAutomaticPlacementForgetsThePickedDevice(t *testing.T) {
	d := newDevicePair(t)
	d.showsModel("Default Model · High")
	d.runOn(d.a.msg().DevicePlacementThisDevice(), "build-box")
	d.showsModel("Default Model · Medium")
	d.pane().DevicePlacement.Requirements = &kongproto.DeviceRequirements{}
	d.showsModel("Default Model · High")
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "hello")
	select {
	case create := <-d.creates:
		if create["device_requirements"] == nil || create["user_selection"] != nil {
			t.Fatalf("automatic placement was sent with a fixed device: %v", create)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no session was created")
	}
}

func TestSessionOnAnotherDeviceOffersItsModels(t *testing.T) {
	sess := agentproto.Session{
		ID: "sess-remote", ProjectID: deviceTestProj, Title: "Remote work", Status: "idle", MessageCount: 2,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, ServerID: deviceTestHostID, Model: "gpt-remote", Effort: "low"},
	}
	d := newDevicePair(t, sess)
	d.showsModel("GPT Remote · Low")
	d.a.gwMgr().SetComposerSelectionForProjectFull(deviceTestProj, prefs.ComposerProjectSelection{Model: "deepseek-v4.1-flash"})
	d.pick(agentproto.EngineCodex, "gpt-shared")
	if sel, _ := d.a.gwMgr().ComposerSelectionForProject(deviceTestProj); sel.Model != "deepseek-v4.1-flash" {
		t.Fatalf("a choice for build-box replaced the one for this Mac: %+v", sel)
	}
	if sel, _ := d.a.gwMgr().ComposerSelectionForProject(prefs.ComposerSelectionKey(deviceTestProj, deviceTestHostID)); sel.Model != "gpt-shared" {
		t.Fatalf("the choice for build-box was not remembered: %+v", sel)
	}
}

func TestSkillMenuOffersWhatThePickedDeviceHas(t *testing.T) {
	d := newDevicePair(t)
	d.gw.Handle("agent.skills.list", func(_ context.Context, nodeID string, raw json.RawMessage) (any, error) {
		var in struct {
			ProjectID string `json:"project_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if nodeID == deviceTestNodeID {
			if in.ProjectID != "" {
				return nil, fmt.Errorf("build-box has no project %s", in.ProjectID)
			}
			return map[string]any{"skills": []agentproto.SkillMeta{{Name: "box-deploy", Path: "/home/box/SKILL.md", Scope: "user", Enabled: true}}}, nil
		}
		return map[string]any{"skills": []agentproto.SkillMeta{
			{Name: "mac-notes", Path: "/Users/someone/.agents/skills/mac-notes/SKILL.md", Scope: "user", Enabled: true},
			{Name: "repo-check", Path: "/Users/someone/Kong/.agents/skills/repo-check/SKILL.md", Scope: "repo", Enabled: true},
		}}, nil
	})
	offers := func(want, not string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !d.tt.HasText(want) || !d.tt.HasText("repo-check") || d.tt.HasText(not) {
			if time.Now().After(deadline) {
				t.Fatalf("the menu should offer %q and repo-check but not %q, texts=%v", want, not, d.tt.Texts())
			}
			time.Sleep(5 * time.Millisecond)
			d.tt.Frame()
		}
	}
	d.tt.Frame()
	field, ok := d.tt.AccessByRole(ui.RoleTextField, d.a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("no composer")
	}
	d.tt.ClickAt(field.Bounds.X+20, field.Bounds.Y+field.Bounds.H/2)
	d.tt.Type("$")
	offers("mac-notes", "box-deploy")
	d.pane().DevicePlacement.TargetServerID = deviceTestHostID
	offers("box-deploy", "mac-notes")
	d.snapshot("device-selection-05-skills")
}

func TestScheduledTaskEditorOffersTheModelsOfThePickedDevice(t *testing.T) {
	d := newDevicePair(t)
	settings := d.a.settingsCtrl()
	settings.Window.InWindowOpen = true
	settings.Navigate(settingsui.CategoryIndex("scheduled_tasks"))
	settings.OpenNewScheduledTaskEditor(localServerID)
	editor := &settings.SchedTasks.EditorUI
	editor.Draft.Engine, editor.Draft.Model = agentproto.EngineCodex, "deepseek-v4.1-flash"
	lists := func(want, not string) {
		t.Helper()
		editor.Picker.Open, editor.Picker.ListOpen = true, true
		deadline := time.Now().Add(3 * time.Second)
		for !d.tt.HasText(want) || d.tt.HasText(not) {
			if time.Now().After(deadline) {
				t.Fatalf("the editor should offer %q but not %q, texts=%v", want, not, d.tt.Texts())
			}
			time.Sleep(5 * time.Millisecond)
			d.tt.Frame()
		}
	}
	lists("DeepSeek V4.1 Flash", "GPT Remote")
	editor.Draft.DevicePlacement.TargetServerID = deviceTestHostID
	d.tt.Frame()
	lists("GPT Remote", "DeepSeek V4.1 Flash")
	if editor.Draft.Model != "" {
		t.Fatalf("kept the model %q of this Mac", editor.Draft.Model)
	}
	d.snapshot("device-selection-06-task")
}

func TestRelaunchKeepsThePickedDeviceWithItsModel(t *testing.T) {
	d := newDevicePair(t)
	d.runOn(d.a.msg().DevicePlacementThisDevice(), "build-box")
	d.pick(agentproto.EngineCodex, "gpt-remote")
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := d.a.saveCreationUISnapshot(path); err != nil {
		t.Fatal(err)
	}
	next := newDevicePair(t)
	next.a.restoreCreationUISnapshot(path)
	next.blk = next.a.wsCtrl().EnsureLayout().Blocks[d.blk.ID]
	// The app restores its pages first and loads this once the device is linked.
	next.a.chatCtrl().EnsureModelCatalogsForServerAsync(deviceTestNodeID)
	next.showsModel("GPT Remote · Medium")
	if got := next.pane().DevicePlacement.Target(); got != deviceTestHostID {
		t.Fatalf("the relaunched page runs the agent on %q", got)
	}
}
