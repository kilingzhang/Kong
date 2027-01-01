package chat

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

type turnSelectionTestHost struct {
	*fakeChatHost
}

func (h *turnSelectionTestHost) BlockWorkspaceServerID(*kit.UIBlock) string {
	return "srv-test"
}

func (h *turnSelectionTestHost) ProviderCapabilitiesForServer(string, string) agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{SupportsFastMode: true}
}

func (h *turnSelectionTestHost) ModelSupportsFastForEngine(string, string, string) bool {
	return true
}

func newTurnSelectionController(t *testing.T) (*Controller, *turnSelectionTestHost) {
	t.Helper()
	host := &turnSelectionTestHost{fakeChatHost: newFakeChatHost()}
	p := prefs.Default()
	rt := gateway.NewRuntime()
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  fakeGatewayHost{},
	})
	return New(host, mgr, &rt, &p), host
}

func TestAgentResolveTurnSelectionFollowsLatestPanePick(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks["blk-1"] = blk
	pv := &PaneView{}
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-b"
	pv.PickerUI.EffortOverride = "high"
	pv.PickerUI.SandboxOverride = "read-only"
	pv.PickerUI.ServiceTierOverride = agentproto.ServiceTierFast
	if ctrl.State.Panes == nil {
		ctrl.State.Panes = make(map[string]*PaneView)
	}
	ctrl.State.Panes["blk-1"] = pv

	got := ctrl.AgentResolveTurnSelection("sess-1", "blk-1", "", "", "", "", "")
	if got.Engine != agentproto.EngineClaude || got.Model != "claude-b" || got.Effort != "high" {
		t.Fatalf("expected latest pane engine/model/effort, got %+v", got)
	}
	if got.SandboxMode != "read-only" {
		t.Fatalf("expected pane sandbox override, got %q", got.SandboxMode)
	}
	if got.ServiceTier != "fast" {
		t.Fatalf("expected fast service tier, got %q", got.ServiceTier)
	}
}

func TestAgentResolveTurnSelectionUsesSavedPaneWithoutLivePane(t *testing.T) {
	ctrl, _ := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	sv := NewAgentSessionView()
	sv.SavedPane.HasSavedPaneState = true
	sv.SavedPane.SavedEngineOverride = agentproto.EngineClaude
	sv.SavedPane.SavedModelOverride = "claude-b"
	sv.SavedPane.SavedEffortOverride = "high"
	if ctrl.State.Sessions == nil {
		ctrl.State.Sessions = make(map[string]*SessionView)
	}
	ctrl.State.Sessions["sess-1"] = sv

	got := ctrl.AgentResolveTurnSelection("sess-1", "", "", "", "", "", "")
	if got.Engine != agentproto.EngineClaude || got.Model != "claude-b" || got.Effort != "high" {
		t.Fatalf("expected saved pane selection, got %+v", got)
	}
}

func TestAgentResolveTurnSelectionUsesPendingSelectionWithoutPane(t *testing.T) {
	ctrl, _ := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
			Model: "claude-a", Effort: "medium",
		},
		PendingSelection: &agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-b", Effort: "high",
		},
	}}

	got := ctrl.AgentResolveTurnSelection("sess-1", "", "", "", "", "", "")
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-b" || got.Effort != "high" {
		t.Fatalf("expected pending cross-engine selection, got %+v", got)
	}
}

func TestAgentResolveTurnSelectionPendingLosesToLivePane(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
			Model: "claude-a", Effort: "medium",
		},
		PendingSelection: &agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-b", Effort: "high",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks["blk-1"] = blk
	pv := &PaneView{}
	pv.PickerUI.EngineOverride = agentproto.EngineCodex
	pv.PickerUI.ModelOverride = "gpt-c"
	pv.PickerUI.EffortOverride = "low"
	if ctrl.State.Panes == nil {
		ctrl.State.Panes = make(map[string]*PaneView)
	}
	ctrl.State.Panes["blk-1"] = pv

	got := ctrl.AgentResolveTurnSelection("sess-1", "blk-1", "", "", "", "", "")
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-c" || got.Effort != "low" {
		t.Fatalf("expected live pane selection to beat pending, got %+v", got)
	}
}

func TestAgentResolveDeferredTurnSelectionUsesCapturedSelection(t *testing.T) {
	ctrl, _ := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
			Model: "claude-old", Effort: "medium",
		},
	}}

	got := ctrl.AgentResolveDeferredTurnSelection("sess-1", "", AgentDeferredSelection{
		Engine: agentproto.EngineCodex, Model: "gpt-captured", Effort: "high",
		SandboxMode: "read-only", ServiceTier: "fast",
	})
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-captured" || got.Effort != "high" {
		t.Fatalf("expected captured selection to beat the older session selection, got %+v", got)
	}
	if got.SandboxMode != "read-only" || got.ServiceTier != "fast" {
		t.Fatalf("expected captured sandbox and service tier, got %+v", got)
	}
}

func TestAgentResolveDeferredTurnSelectionPaneWins(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
			Model: "claude-old", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks["blk-1"] = blk
	pv := &PaneView{}
	pv.PickerUI.EngineOverride = agentproto.EngineCodex
	pv.PickerUI.ModelOverride = "gpt-pane"
	pv.PickerUI.EffortOverride = "low"
	if ctrl.State.Panes == nil {
		ctrl.State.Panes = make(map[string]*PaneView)
	}
	ctrl.State.Panes["blk-1"] = pv

	got := ctrl.AgentResolveDeferredTurnSelection("sess-1", "blk-1", AgentDeferredSelection{
		Engine: agentproto.EngineClaude, Model: "claude-captured",
	})
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-pane" || got.Effort != "low" {
		t.Fatalf("expected live pane selection to beat the captured selection, got %+v", got)
	}
}

func TestAgentResolveDeferredTurnSelectionPendingWins(t *testing.T) {
	ctrl, _ := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverClaude, ProviderInstanceID: "claude:default",
			Model: "claude-old", Effort: "medium",
		},
		PendingSelection: &agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-pending", Effort: "high",
		},
	}}

	got := ctrl.AgentResolveDeferredTurnSelection("sess-1", "", AgentDeferredSelection{
		Engine: agentproto.EngineClaude, Model: "claude-captured",
	})
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-pending" || got.Effort != "high" {
		t.Fatalf("expected pending selection to beat the captured selection, got %+v", got)
	}
}

func TestAgentResolveTurnSelectionExplicitValuesWin(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks["blk-1"] = blk
	pv := &PaneView{}
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-b"
	if ctrl.State.Panes == nil {
		ctrl.State.Panes = make(map[string]*PaneView)
	}
	ctrl.State.Panes["blk-1"] = pv

	got := ctrl.AgentResolveTurnSelection("sess-1", "blk-1", agentproto.EngineClaude, "claude-c", "low", "read-only", "default")
	if got.Engine != agentproto.EngineClaude || got.Model != "claude-c" || got.Effort != "low" || got.SandboxMode != "read-only" || got.ServiceTier != "default" {
		t.Fatalf("expected explicit retry selection, got %+v", got)
	}

	got = ctrl.AgentResolveTurnSelection("sess-1", "blk-1", agentproto.EngineCodex, "", "", "", "")
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-a" {
		t.Fatalf("expected explicit engine to fall back to the session model, got %+v", got)
	}
}

func TestAgentResolveTurnSelectionClearsForeignPaneModelOnExplicitEngine(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "gpt-a", Effort: "medium",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks["blk-1"] = blk
	pv := &PaneView{}
	pv.PickerUI.ModelOverride = "claude-b"
	if ctrl.State.Panes == nil {
		ctrl.State.Panes = make(map[string]*PaneView)
	}
	ctrl.State.Panes["blk-1"] = pv

	got := ctrl.AgentResolveTurnSelection("sess-1", "blk-1", agentproto.EngineClaude, "", "", "", "")
	if got.Engine != agentproto.EngineClaude || got.Model != "" {
		t.Fatalf("expected foreign pane model to be dropped, got %+v", got)
	}
}

func TestAgentResolveTurnSelectionReconciledPendingWithPaneEffortOverride(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID:          "sess-1",
		ProjectID:   "proj-1",
		Status:      "idle",
		RuntimeMode: "full-access",
		UserSelection: agentproto.ExecutionProfile{
			Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity",
			Model: "gemini-4-neon", Effort: "high",
		},
		PendingSelection: &agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default",
			Model: "", Effort: "high",
		},
	}}
	blk := &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat, SessionID: "sess-1"}
	host.layout.Blocks["blk-1"] = blk
	pv := &PaneView{}
	// EngineOverride has already reconciled to "" after staging PendingSelection;
	// a subsequent model or effort pick on the pending engine must still apply.
	pv.PickerUI.ModelOverride = "gpt-5.4"
	pv.PickerUI.EffortOverride = "max"
	if ctrl.State.Panes == nil {
		ctrl.State.Panes = make(map[string]*PaneView)
	}
	ctrl.State.Panes["blk-1"] = pv

	got := ctrl.AgentResolveTurnSelection("sess-1", "blk-1", "", "", "", "", "")
	if got.Engine != agentproto.EngineCodex || got.Model != "gpt-5.4" || got.Effort != "max" {
		t.Fatalf("expected unreconciled pane overrides for pending engine to apply, got %+v", got)
	}
}

// TestFastModeOfOneChat puts two chats next to each other and turns fast mode on
// in one of them.
func TestFastModeOfOneChat(t *testing.T) {
	ctrl, host := newTurnSelectionController(t)
	codex := func(tier string) agentproto.ExecutionProfile {
		return agentproto.ExecutionProfile{
			Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default", Model: "gpt-a", ServiceTier: tier,
		}
	}
	bot := agentproto.Session{ID: "bot", ProjectID: "proj-1", UserSelection: codex("")}
	bot.Lineage.Kind = agentproto.LineageKindBot
	ctrl.State.Index.Sessions = []agentproto.Session{
		{ID: "left", ProjectID: "proj-1", UserSelection: codex("")},
		{ID: "right", ProjectID: "proj-1", UserSelection: codex("")},
		{ID: "closed", ProjectID: "proj-1", UserSelection: codex("")},
		{ID: "closed-fast", ProjectID: "proj-1", UserSelection: codex("fast")},
		bot,
	}
	ctrl.State.Panes = map[string]*PaneView{}
	pane := func(sessionID string) (*kit.UIBlock, *PaneView) {
		blk := &kit.UIBlock{ID: "blk-" + sessionID, Kind: kit.BlockKindAgentChat, SessionID: sessionID}
		host.layout.Blocks[blk.ID] = blk
		ctrl.State.Panes[blk.ID] = &PaneView{}
		return blk, ctrl.State.Panes[blk.ID]
	}
	left, leftPane := pane("left")
	right, rightPane := pane("right")

	ctrl.AgentSetPaneFastMode(left, leftPane, true)
	if !ctrl.AgentPaneFastMode(left, leftPane) || ctrl.AgentPaneFastMode(right, rightPane) {
		t.Fatalf("fast mode: left %v, right %v", ctrl.AgentPaneFastMode(left, leftPane), ctrl.AgentPaneFastMode(right, rightPane))
	}
	for id, want := range map[string]string{
		"left": "fast", "right": "default", "closed": "default", "closed-fast": "fast", "bot": "default",
	} {
		if got := ctrl.AgentResolveTurnSelection(id, "", "", "", "", "", "").ServiceTier; got != want {
			t.Errorf("%s would send with %q, want %q", id, got, want)
		}
	}

	// The choice goes with its chat when the pane shows another one.
	sv := NewAgentSessionView()
	ApplyAgentPaneDraftToSession(sv, leftPane)
	leftPane.ClearDraftAll()
	left.SessionID = "closed"
	if ctrl.AgentPaneFastMode(left, leftPane) {
		t.Error("the pane took fast mode along to another chat")
	}
	ctrl.State.Sessions = map[string]*SessionView{"left": sv}
	if got := ctrl.AgentResolveTurnSelection("left", "", "", "", "", "", "").ServiceTier; got != "fast" {
		t.Errorf("the chat that left the pane would send with %q", got)
	}
	left.SessionID = "left"
	restoreAgentPaneDraftFromSession(leftPane, sv)
	if !ctrl.AgentPaneFastMode(left, leftPane) {
		t.Error("the chat came back without its fast mode")
	}

	// Once the server has it, the chat holds it and the pane lets go.
	saved := ctrl.State.Index.Sessions[0]
	saved.UserSelection.ServiceTier = "fast"
	ctrl.State.Index.Sessions[0] = saved
	ctrl.reconcilePaneSelectionAfterSessionUpdate(left.ID, saved)
	if leftPane.PickerUI.ServiceTierOverride != "" || !ctrl.AgentPaneFastMode(left, leftPane) {
		t.Errorf("after saving: override %q, fast %v", leftPane.PickerUI.ServiceTierOverride, ctrl.AgentPaneFastMode(left, leftPane))
	}
	ctrl.AgentSetPaneFastMode(left, leftPane, false)
	if ctrl.AgentPaneFastMode(left, leftPane) {
		t.Error("fast mode stays on after it was turned off")
	}
	if got := ctrl.AgentResolveTurnSelection("left", "", "", "", "", "", "").ServiceTier; got != "default" {
		t.Errorf("turned off, the chat would send with %q", got)
	}
}
