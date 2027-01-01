package chat

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

type engineSwitchTestHost struct {
	*turnSelectionTestHost
}

func (h *engineSwitchTestHost) ModelOptionForEngine(string, string, string) (agentproto.ModelOption, bool) {
	return agentproto.ModelOption{}, false
}

func (h *engineSwitchTestHost) PostHubUIUpdate(func()) {}

type engineSwitchResumeHost struct {
	*settleChatHost
}

func (h *settleGatewayHost) IsPersistSettings() bool { return false }

func (h *settleGatewayHost) FindProject(projectID string) (agentproto.Project, bool) {
	if h.ctrl == nil {
		return agentproto.Project{}, false
	}
	return h.ctrl.AgentFindProject(projectID)
}

func (h *engineSwitchResumeHost) BlockWorkspaceServerID(*kit.UIBlock) string {
	return "srv-test"
}

func (h *engineSwitchResumeHost) ProviderCapabilitiesForServer(string, string) agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{SupportsFastMode: true}
}

func (h *engineSwitchResumeHost) ModelSupportsFastForEngine(string, string, string) bool {
	return true
}

func (h *engineSwitchResumeHost) ModelOptionForEngine(string, string, string) (agentproto.ModelOption, bool) {
	return agentproto.ModelOption{}, false
}

func (h *engineSwitchResumeHost) CanApplyAgentRPCResult(string, string, *SessionView, uint64, error) bool {
	return true
}

func newEngineSwitchTestController(t *testing.T) (*Controller, *engineSwitchTestHost) {
	t.Helper()
	baseHost := &turnSelectionTestHost{fakeChatHost: newFakeChatHost()}
	host := &engineSwitchTestHost{turnSelectionTestHost: baseHost}
	ctrl, _ := newTestChatController(baseHost.fakeChatHost)
	ctrl.Host = host
	return ctrl, host
}

func setupRunningEngineSwitchSession(t *testing.T, ctrl *Controller, host *engineSwitchTestHost) (*kit.UIBlock, *PaneView) {
	t.Helper()
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "running",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks[blk.ID] = blk
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	pv := ctrl.State.EnsurePaneView(blk.ID)
	return blk, pv
}

func TestRunningModelSwitchOpensConfirmWithoutChangingPicker(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	pv.PickerUI.ModelOverride = "gpt-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)

	st := ctrl.State.MediaModals.SwitchConfirm
	if !st.Open || st.SessionID != "sess-1" || st.BlockID != "blk-1" ||
		st.Engine != agentproto.EngineCodex || st.Model != "gpt-b" || !st.ClosePopover {
		t.Fatalf("unexpected switch confirmation state: %+v", st)
	}
	if pv.PickerUI.ModelOverride != "gpt-a" || pv.PickerUI.EngineOverride != "" {
		t.Fatalf("picker changed before confirmation: engine=%q model=%q",
			pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
}

func TestCancelRunningSwitchLeavesSelectionUnchanged(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)
	ctrl.closeAgentSwitchConfirm()

	if ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("expected cancel to close the switch confirmation")
	}
	if pv.PickerUI.EngineOverride != agentproto.EngineClaude || pv.PickerUI.ModelOverride != "claude-a" {
		t.Fatalf("cancel mutated picker: engine=%q model=%q",
			pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
}

func TestIdleModelSwitchAppliesWithoutConfirm(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	sv := ctrl.State.Sessions[blk.SessionID]
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	ctrl.State.Index.Sessions[0].Status = "idle"
	pv.PickerUI.ModelOverride = "gpt-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)

	if ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("idle switch must not ask for confirmation")
	}
	if pv.PickerUI.ModelOverride != "gpt-b" {
		t.Fatalf("idle switch did not apply model selection: %q", pv.PickerUI.ModelOverride)
	}
}

func TestBackgroundOnlySwitchAppliesWithoutConfirm(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	sv := ctrl.State.Sessions[blk.SessionID]
	sv.ActiveTurnID = ""
	ctrl.State.Index.Sessions[0].BackgroundTaskCount = 1
	pv.PickerUI.ModelOverride = "gpt-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)

	if ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("background-only work has no turn to interrupt and must switch immediately")
	}
	if pv.PickerUI.ModelOverride != "gpt-b" {
		t.Fatalf("background-only switch did not apply model selection: %q", pv.PickerUI.ModelOverride)
	}
}

func TestConfirmRunningSwitchAppliesSelection(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	pv.PickerUI.ModelOverride = "gpt-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)
	ctrl.confirmAgentSwitch(host.Msg(), false)

	if ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("expected confirm to close the switch confirmation")
	}
	if pv.PickerUI.ModelOverride != "gpt-b" {
		t.Fatalf("confirm did not apply model selection: %q", pv.PickerUI.ModelOverride)
	}
}

func TestConfirmAfterTurnFinishedAppliesWithoutInterrupt(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	pv.PickerUI.ModelOverride = "gpt-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)
	sv := ctrl.State.Sessions[blk.SessionID]
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	ctrl.State.Index.Sessions[0].Status = "idle"
	ctrl.confirmAgentSwitch(host.Msg(), false)

	if pv.PickerUI.ModelOverride != "gpt-b" {
		t.Fatalf("confirm did not apply the pending selection: %q", pv.PickerUI.ModelOverride)
	}
}

func TestResetDuringRunningTurnOpensConfirmWithoutChangingPicker(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-a"

	if !ctrl.requestAgentResetConfirm(blk, pv) {
		t.Fatal("reset that changes the running engine/model must ask for confirmation")
	}
	st := ctrl.State.MediaModals.SwitchConfirm
	if !st.Open || !st.Reset {
		t.Fatalf("unexpected reset confirmation state: %+v", st)
	}
	if pv.PickerUI.EngineOverride != agentproto.EngineClaude || pv.PickerUI.ModelOverride != "claude-a" {
		t.Fatalf("reset changed picker before confirmation: engine=%q model=%q",
			pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
}

func TestConfirmRunningResetClearsOverrides(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-a"

	if !ctrl.requestAgentResetConfirm(blk, pv) {
		t.Fatal("reset that changes the running engine/model must ask for confirmation")
	}
	ctrl.confirmAgentSwitch(host.Msg(), false)

	if pv.PickerUI.EngineOverride != "" || pv.PickerUI.ModelOverride != "" {
		t.Fatalf("confirmed reset did not clear overrides: engine=%q model=%q",
			pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
}

func TestComposerSwitchOnlyInterruptsWhenSelectionActuallyChanges(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)

	if ctrl.composerSwitchInterruptsActiveTurn(blk, pv, agentproto.EngineCodex, "gpt-a") {
		t.Fatal("unchanged model must not interrupt the active turn")
	}
	if !ctrl.composerSwitchInterruptsActiveTurn(blk, pv, agentproto.EngineCodex, "gpt-b") {
		t.Fatal("changed model must interrupt the active turn")
	}
	if !ctrl.composerSwitchInterruptsActiveTurn(blk, pv, agentproto.EngineClaude, "") {
		t.Fatal("changed engine must interrupt the active turn")
	}
}

func TestDefaultModelSwitchDuringRunningTurnAsksForConfirm(t *testing.T) {
	ctrl, host := newEngineSwitchTestController(t)
	blk, pv := setupRunningEngineSwitchSession(t, ctrl, host)

	if !ctrl.composerSwitchInterruptsActiveTurn(blk, pv, agentproto.EngineCodex, "") {
		t.Fatal("clearing an explicit model to the default must interrupt the active turn")
	}
	ctrl.State.Index.Sessions[0].UserSelection.Model = ""
	if ctrl.composerSwitchInterruptsActiveTurn(blk, pv, agentproto.EngineCodex, "") {
		t.Fatal("default-to-default must not interrupt the active turn")
	}
}

func TestConfirmRunningSwitchSteersContinueWithNewSelection(t *testing.T) {
	steerCh := make(chan map[string]any, 1)
	var (
		methodsMu sync.Mutex
		methods   []string
	)
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &settleStubGatewayClient{callFn: func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
		methodsMu.Lock()
		methods = append(methods, method)
		methodsMu.Unlock()
		switch method {
		case "agent.turn.steer":
			raw, _ := json.Marshal(params)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			steerCh <- req
			return json.RawMessage(`{"session":{"id":"sess-1","project_id":"proj-1","status":"running"},"turn_id":"turn-1","steered":true}`), nil
		case "agent.session.set_selection":
			return json.RawMessage(`{}`), nil
		}
		return json.RawMessage(`{}`), nil
	}}
	gwHost := &settleGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: gwHost})
	host := &engineSwitchResumeHost{settleChatHost: newSettleChatHost()}
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gwHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)

	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "running",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks[blk.ID] = blk
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelOverride = "gpt-a"
	pv.Draft = "keep this draft"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)
	if !ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("running model switch did not open confirmation")
	}
	ctrl.confirmAgentSwitch(host.Msg(), false)

	select {
	case req := <-steerCh:
		if got := req["model"]; got != "gpt-b" {
			t.Fatalf("steer model = %v, want gpt-b", got)
		}
		if got := req["engine"]; got != agentproto.EngineCodex {
			t.Fatalf("steer engine = %v, want codex", got)
		}
		if got := req["prompt"]; got != "Continue" {
			t.Fatalf("steer prompt = %v, want Continue", got)
		}
		if got := req["force_selection_switch"]; got != true {
			t.Fatalf("force_selection_switch = %v, want true", got)
		}
		if got := req["force_model"]; got != true {
			t.Fatalf("force_model = %v, want true", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("confirm did not send a steer request")
	}
	if pv.Draft != "keep this draft" {
		t.Fatalf("switch steering cleared the composer draft: %q", pv.Draft)
	}
	methodsMu.Lock()
	gotMethods := append([]string(nil), methods...)
	methodsMu.Unlock()
	for _, method := range gotMethods {
		if method == "agent.turn.interrupt" {
			t.Fatalf("steer-capable confirmation interrupted the active turn: %v", gotMethods)
		}
	}
}

func TestNextTurnSwitchSavesThePickAndSendsNothing(t *testing.T) {
	saved := make(chan map[string]any, 1)
	var (
		methodsMu sync.Mutex
		methods   []string
	)
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &settleStubGatewayClient{callFn: func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
		methodsMu.Lock()
		methods = append(methods, method)
		methodsMu.Unlock()
		switch method {
		case "agent.session.set_selection":
			raw, _ := json.Marshal(params)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			saved <- req
			return json.RawMessage(`{}`), nil
		}
		return json.RawMessage(`{}`), nil
	}}
	gwHost := &settleGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: gwHost})
	host := &engineSwitchResumeHost{settleChatHost: newSettleChatHost()}
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gwHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)

	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "running",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks[blk.ID] = blk
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelOverride = "gpt-a"
	pv.Draft = "keep this draft"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "gpt-b", true)
	if !ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("running model switch did not open confirmation")
	}
	ctrl.confirmAgentSwitch(host.Msg(), true)

	select {
	case req := <-saved:
		if req["model"] != "gpt-b" || req["next_turn"] != true {
			t.Fatalf("saved selection = %v, want gpt-b from the next turn", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the pick was not saved")
	}
	time.Sleep(50 * time.Millisecond)
	methodsMu.Lock()
	defer methodsMu.Unlock()
	for _, method := range methods {
		if method == "agent.turn.steer" || method == "agent.turn.interrupt" {
			t.Fatalf("the running turn was touched: %v", methods)
		}
	}
	if ctrl.State.MediaModals.SwitchConfirm.Open || pv.Draft != "keep this draft" {
		t.Fatalf("open=%v draft=%q", ctrl.State.MediaModals.SwitchConfirm.Open, pv.Draft)
	}
}

func TestConfirmRunningDefaultModelSwitchSendsAuthoritativeEmptyModel(t *testing.T) {
	steerCh := make(chan map[string]any, 1)
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &settleStubGatewayClient{callFn: func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
		switch method {
		case "agent.turn.steer":
			raw, _ := json.Marshal(params)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			steerCh <- req
			return json.RawMessage(`{"session":{"id":"sess-1","project_id":"proj-1","status":"running"},"turn_id":"turn-1","steered":true}`), nil
		case "agent.session.set_selection":
			return json.RawMessage(`{}`), nil
		}
		return json.RawMessage(`{}`), nil
	}}
	gwHost := &settleGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: gwHost})
	host := &engineSwitchResumeHost{settleChatHost: newSettleChatHost()}
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gwHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)

	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "running",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks[blk.ID] = blk
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelOverride = "gpt-a"

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineCodex, "", true)
	if !ctrl.State.MediaModals.SwitchConfirm.Open {
		t.Fatal("running default-model switch did not open confirmation")
	}
	ctrl.confirmAgentSwitch(host.Msg(), false)

	select {
	case req := <-steerCh:
		if got, ok := req["model"]; ok && got != "" {
			t.Fatalf("steer model = %v, want empty default", got)
		}
		if got := req["force_model"]; got != true {
			t.Fatalf("force_model = %v, want true", got)
		}
		if got := req["engine"]; got != agentproto.EngineCodex {
			t.Fatalf("steer engine = %v, want codex", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("confirm did not send a steer request")
	}
}

func TestConfirmRunningResetSteersEffectiveSelection(t *testing.T) {
	steerCh := make(chan map[string]any, 1)
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &settleStubGatewayClient{callFn: func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
		if method == "agent.turn.steer" {
			raw, _ := json.Marshal(params)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			steerCh <- req
			return json.RawMessage(`{"session":{"id":"sess-1","project_id":"proj-1","status":"running"},"turn_id":"turn-1","steered":true}`), nil
		}
		return json.RawMessage(`{}`), nil
	}}
	gwHost := &settleGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: gwHost})
	host := &engineSwitchResumeHost{settleChatHost: newSettleChatHost()}
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gwHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)

	pending := agentproto.ExecutionProfile{
		Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
		Model: "claude-b", Effort: "high",
	}
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "running",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
			Model: "claude-a", Effort: "low",
		},
		PendingSelection: &pending,
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks[blk.ID] = blk
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.PickerUI.EngineOverride = agentproto.EngineCodex
	pv.PickerUI.ModelOverride = "gpt-old"
	pv.Draft = "keep reset draft"

	if !ctrl.requestAgentResetConfirm(blk, pv) {
		t.Fatal("reset to the effective pending selection did not request confirmation")
	}
	ctrl.confirmAgentSwitch(host.Msg(), false)

	select {
	case req := <-steerCh:
		if got := req["engine"]; got != agentproto.EngineClaude {
			t.Fatalf("reset steer engine = %v, want claude", got)
		}
		if got := req["model"]; got != "claude-b" {
			t.Fatalf("reset steer model = %v, want claude-b", got)
		}
		if got := req["reasoning_effort"]; got != "high" {
			t.Fatalf("reset steer effort = %v, want high", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("confirmed reset did not steer the latest effective selection")
	}
	if pv.PickerUI.EngineOverride != "" || pv.PickerUI.ModelOverride != "" {
		t.Fatalf("reset left stale picker overrides: engine=%q model=%q",
			pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
	if pv.Draft != "keep reset draft" {
		t.Fatalf("reset steering cleared the composer draft: %q", pv.Draft)
	}
}

func TestSelectComposerEngineBackToLiveCancelsPendingSelection(t *testing.T) {
	selCh := make(chan map[string]any, 1)
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &settleStubGatewayClient{callFn: func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
		if method == "agent.session.set_selection" {
			raw, _ := json.Marshal(params)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			selCh <- req
			return json.RawMessage(`{"session":{"id":"sess-1","project_id":"proj-1","status":"idle","user_selection":{"driver":"acp","provider_instance_id":"acp:antigravity","model":"gemini-4-neon","effort":"high"}}}`), nil
		}
		return json.RawMessage(`{}`), nil
	}}
	gwHost := &settleGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: gwHost})
	host := &engineSwitchResumeHost{settleChatHost: newSettleChatHost()}
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gwHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)

	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:           "sess-1",
		ProjectID:    "proj-1",
		Status:       "idle",
		MessageCount: 2,
		RuntimeMode:  "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity",
			Model: "gemini-4-neon", Effort: "high",
		},
		PendingSelection: &agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "", Effort: "max",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks[blk.ID] = blk
	pv := ctrl.State.EnsurePaneView(blk.ID)

	ctrl.SelectComposerEngineAndModel(host.Msg(), blk, pv, "srv-test", agentproto.EngineAntigravity, "gemini-4-neon", true)

	select {
	case req := <-selCh:
		if got := req["engine"]; got != agentproto.EngineAntigravity {
			t.Fatalf("set_selection engine = %v, want antigravity to cancel pending codex selection", got)
		}
		if got := req["model"]; got != "gemini-4-neon" {
			t.Fatalf("set_selection model = %v, want gemini-4-neon", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("selecting live engine back did not send agent.session.set_selection")
	}
}
