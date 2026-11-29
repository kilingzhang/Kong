package main

import (
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestAgentAutoContinueRestartedSessionsSendsLocalizedContinueOnce(t *testing.T) {
	starts := make(chan agentsvc.MockJSONRPCRequest, 4)
	_, a, _, _, sess, _ := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/start" {
			starts <- req
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	drainInitialAgentTurn(t, starts)

	markInterrupted := func() agentproto.IndexSnapshot {
		snap := a.chatCtrl().State.Index
		for i := range snap.Sessions {
			if snap.Sessions[i].ID == sess.ID {
				snap.Sessions[i].Status = "interrupted"
				snap.Sessions[i].InterruptedByRestart = true
				snap.Sessions[i].UpdatedAt = time.Now().UnixMilli()
			}
		}
		return snap
	}
	marked := markInterrupted()
	a.chatCtrl().ApplyAgentIndex(marked)
	if !a.prefs.Interface.AutoContinueRestartedSessions {
		t.Fatal("expected AutoContinueRestartedSessions to default true")
	}
	a.chatCtrl().AgentAutoContinueRestartedSessions(localServerID)

	var req agentsvc.MockJSONRPCRequest
	select {
	case req = <-starts:
	case <-time.After(2 * time.Second):
		t.Fatal("expected an automatic continuation turn")
	}
	if got, want := extractTurnInputText(req.Params), a.msg().AgentContinuePrompt(); got != want {
		t.Fatalf("auto-continue prompt = %q, want localized %q", got, want)
	}

	// A repeated index/connection event for the same restart must not send again.
	a.chatCtrl().ApplyAgentIndex(marked)
	a.chatCtrl().AgentAutoContinueRestartedSessions(localServerID)
	select {
	case req := <-starts:
		t.Fatalf("duplicate auto-continue request: %q", extractTurnInputText(req.Params))
	case <-time.After(150 * time.Millisecond):
	}
}

func TestAgentAutoContinueRestartedSessionsHonorsSetting(t *testing.T) {
	starts := make(chan agentsvc.MockJSONRPCRequest, 2)
	_, a, _, _, sess, _ := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/start" {
			starts <- req
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	drainInitialAgentTurn(t, starts)
	snap := a.chatCtrl().State.Index
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sess.ID {
			snap.Sessions[i].Status = "interrupted"
			snap.Sessions[i].InterruptedByRestart = true
			snap.Sessions[i].UpdatedAt = time.Now().UnixMilli()
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.prefs.Interface.AutoContinueRestartedSessions = false
	a.chatCtrl().AgentAutoContinueRestartedSessions(localServerID)
	select {
	case req := <-starts:
		t.Fatalf("auto-continue ran while disabled: %q", extractTurnInputText(req.Params))
	case <-time.After(150 * time.Millisecond):
	}
}

func TestAgentRestartContinueCandidatesFiltersIneligibleSessions(t *testing.T) {
	a := newApp()
	startedAt := time.Now()
	now := startedAt.Add(time.Second).UnixMilli()
	archivedAt := now
	validLocal := agentproto.Session{ID: "sess-ok", Status: "interrupted", InterruptedByRestart: true, UpdatedAt: now}
	validRemote := agentproto.Session{ID: "@gpu-box/sess-remote", Status: "interrupted", InterruptedByRestart: true, UpdatedAt: now}
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{
		validLocal,
		validRemote,
		{ID: "sess-manual-stop", Status: "interrupted", UpdatedAt: now},
		{ID: "sess-error", Status: "error", InterruptedByRestart: true, UpdatedAt: now},
		{ID: "sess-running", Status: "running", InterruptedByRestart: true, UpdatedAt: now},
		{ID: "sess-pending", Status: "interrupted", InterruptedByRestart: true, PendingCount: 1, UpdatedAt: now},
		{ID: "sess-approval", Status: "interrupted", InterruptedByRestart: true, PendingApprovalCount: 1, UpdatedAt: now},
		{ID: "sess-awaiting-input", Status: "interrupted", InterruptedByRestart: true, AwaitingInput: true, UpdatedAt: now},
		{ID: "sess-archived", Status: "interrupted", InterruptedByRestart: true, ArchivedAt: &archivedAt, UpdatedAt: now},
		{ID: "sess-sidechat", Status: "interrupted", InterruptedByRestart: true, UpdatedAt: now, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting}},
		{ID: "sess-creation", Status: "interrupted", InterruptedByRestart: true, UpdatedAt: now, Lineage: agentproto.SessionLineage{Role: agentproto.SessionRoleCreation}},
		{ID: "sess-stale", Status: "interrupted", InterruptedByRestart: true, UpdatedAt: startedAt.Add(-10 * time.Second).UnixMilli()},
	}

	local := a.chatCtrl().AgentRestartContinueCandidates(localServerID, startedAt)
	if len(local) != 1 || local[0].ID != validLocal.ID {
		t.Fatalf("local candidates = %+v, want only %s", local, validLocal.ID)
	}
	remote := a.chatCtrl().AgentRestartContinueCandidates("gpu-box", startedAt)
	if len(remote) != 1 || remote[0].ID != validRemote.ID {
		t.Fatalf("remote candidates = %+v, want only %s", remote, validRemote.ID)
	}
}

func TestInterfaceAutoContinueRestartedSessionsSetting(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	gw := newFakeGateway("host:restart-continue")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("sessions_advanced")

	tt := testpreview.NewTester(t, a.settingsView, 900, 1100)
	tt.SetDark(false)
	tt.Frame()
	var sw ui.AccessInfo
	found := false
	for range 8 {
		info, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().InterfaceAutoContinueRestartedSessions())
		if ok && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 1090 {
			sw, found = info, true
			break
		}
		tt.Scroll(500, 700, 0, 600)
		tt.Frame()
	}
	if !found {
		t.Fatalf("missing %q switch, texts=%v", a.msg().InterfaceAutoContinueRestartedSessions(), tt.Texts())
	}
	if !sw.Checked {
		t.Fatal("auto-continue switch should default on")
	}

	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if a.prefs.Interface.AutoContinueRestartedSessions {
		t.Fatal("switch did not disable auto-continue")
	}
	if gw.bootstrap.MeshProfile == nil || gw.bootstrap.MeshProfile.Interface.AutoContinueRestartedSessions {
		t.Fatal("disabled auto-continue preference was not persisted to MeshProfile")
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}

	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Interface.AutoContinueRestartedSessions {
		t.Fatal("switch did not re-enable auto-continue")
	}
	if gw.bootstrap.MeshProfile == nil || !gw.bootstrap.MeshProfile.Interface.AutoContinueRestartedSessions {
		t.Fatal("re-enabled auto-continue preference was not persisted to MeshProfile")
	}

	legacyPath := filepath.Join(t.TempDir(), "legacy-preferences.json")
	if err := os.WriteFile(legacyPath, []byte(`{"version":1,"interface":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	legacy, err := readPreferences(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !legacy.Interface.AutoContinueRestartedSessions {
		t.Fatal("legacy preferences without autoContinueRestartedSessions should default on")
	}
}

func drainInitialAgentTurn(t *testing.T, starts <-chan agentsvc.MockJSONRPCRequest) {
	t.Helper()
	select {
	case <-starts:
	case <-time.After(2 * time.Second):
		t.Fatal("expected the harness bootstrap turn")
	}
	for {
		select {
		case <-starts:
		default:
			return
		}
	}
}
