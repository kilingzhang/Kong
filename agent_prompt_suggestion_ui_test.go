package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"log"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func savePromptSuggestionTestPNG(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestPromptSuggestionExperimentalSettings(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.BinCodex.BinaryLoaded = true
	a.chatCtrl().State.BinCodex.Binary = agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.164.0",
		Phase:            agentproto.BinaryPhaseIdle,
	}

	tt := testpreview.NewTester(t, a.settingsView, 900, 1400)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	click(t, tt, "Sessions")
	a.settings.NavigateSubpage("sessions_advanced")
	tt.Frame()

	if !tt.HasText("Session behavior") || !tt.HasText("Prompt suggestions") {
		t.Fatal("expected Session behavior section and Prompt suggestions row in Sessions -> Advanced")
	}
	if !tt.HasText("Current Codex CLI (0.164.0) is older than 0.165.0") {
		t.Fatal("expected unsupported Codex version footnote for 0.164.0")
	}

	sw, ok := tt.AccessByRole(ui.RoleSwitch, "Prompt suggestions")
	if !ok || sw.Checked {
		t.Fatalf("expected Prompt suggestions switch default off, got ok=%v checked=%v", ok, sw.Checked)
	}
	if tt.FramePending() {
		t.Fatal("expected no pending animation frame at rest when Animation Style is Off")
	}

	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Developer.PromptSuggestions {
		t.Fatal("expected PromptSuggestions preference enabled after clicking switch")
	}
	if !h.svc.PromptSuggestionsEnabled() {
		t.Fatal("expected local codexsvc prompt suggestions synced after clicking switch")
	}

	savePromptSuggestionTestPNG(t, tt, "settings-experimental-en.png")

	a.prefs.Interface.Language = "zh-Hans"
	a.preferencesChanged()
	tt.Frame()
	if !tt.HasText("会话行为") || !tt.HasText("输入提示预测") {
		t.Fatal("expected zh-Hans Session behavior labels after live language switch")
	}
	if !tt.HasText("当前 Codex CLI（0.164.0）低于 0.165.0") {
		t.Fatal("expected zh-Hans unsupported Codex version footnote after live language switch")
	}
	savePromptSuggestionTestPNG(t, tt, "settings-experimental-zh.png")

	// Search keyword matching in both languages.
	a.prefs.Interface.Language = "en"
	a.settings.Navigate(0)
	tt.Frame()
	click(t, tt, "Search Settings")
	tt.Type("prompt suggestion")
	tt.Frame()
	if _, ok := tt.Find("Sessions"); !ok {
		t.Fatal("expected Sessions category matched when searching prompt suggestion")
	}
	if _, ok := tt.Find("Appearance"); ok {
		t.Fatal("expected Appearance filtered out when searching prompt suggestion")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("输入预测")
	tt.Frame()
	if _, ok := tt.Find("Sessions"); !ok {
		t.Fatal("expected Sessions category matched when searching 输入预测")
	}
}

func TestPromptSuggestionComposerInteractionsAndMotionOff(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	var (
		mu         sync.Mutex
		turnStarts int
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "initialize":
			b, _ := json.Marshal(map[string]any{"userAgent": "codex-cli/0.165.0"})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-ps-1", h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnStarts++
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-6", "status": "inProgress", "items": []any{}},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.chatCtrl().State.CosmosSeedOverride = 0x51a7f00d
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := h.svc.CreateSession(proj.ID, "Feature work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())

	tt := testpreview.NewTester(t, a.view, 1024, 680)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if blk == nil {
		t.Fatal("missing focused chat block")
	}
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	tt.Frame()

	// Helper to simulate completed turns and prompt suggestions arriving from daemon.
	emitCompletedTurn := func(turnID, assistantText, suggestionText string) {
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: sess.ID,
			TurnID:    turnID,
		})
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: sess.ID,
			TurnID:    turnID,
			ItemID:    "msg-" + turnID,
			Status:    "assistant",
			Text:      assistantText,
		})
		a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: sess.ID,
			TurnID:    turnID,
			Status:    "completed",
		})
		if suggestionText != "" {
			a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
				Type:      "prompt_suggestion",
				SessionID: sess.ID,
				TurnID:    turnID,
				Text:      suggestionText,
			})
		}
		tt.Frame()
	}

	// 1. Toggle OFF: incoming prompt_suggestion must stay hidden.
	emitCompletedTurn("turn-1", "Done with step 1.", "Run go test ./... next")
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); ok {
		t.Fatal("prompt suggestion pill must stay hidden while experimental switch is off")
	}
	if _, ok := tt.Find(a.msg().AgentComposerPlaceholder()); !ok {
		t.Fatal("expected default composer placeholder while switch is off")
	}

	// 2. Toggle ON: incoming prompt_suggestion displays ghost text & ⇥ Tab pill with zero idle redraws.
	a.prefs.Developer.PromptSuggestions = true
	emitCompletedTurn("turn-2", "Tests finished.", "Run go test ./... and summarize failures")

	if tt.FramePending() {
		t.Fatal("expected zero pending animation frames at rest with Animation Style: Off")
	}
	acceptInfo, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction())
	if !ok || acceptInfo.Disabled {
		t.Fatalf("expected enabled accept-suggestion button, got ok=%v info=%+v", ok, acceptInfo)
	}
	savePromptSuggestionTestPNG(t, tt, "composer-prompt-suggestion-en.png")

	a.prefs.Interface.Language = "zh-Hans"
	a.preferencesChanged()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "采纳输入建议"); !ok {
		t.Fatal("expected zh-Hans accessible label 采纳输入建议")
	}
	savePromptSuggestionTestPNG(t, tt, "composer-prompt-suggestion-zh.png")

	a.prefs.Interface.Language = "en"
	a.preferencesChanged()
	tt.Frame()

	// 3. Pressing Escape dismisses suggestion for this turn and Tab does not fill it.
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); ok {
		t.Fatal("expected Escape to dismiss prompt suggestion for the turn")
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv.Draft != "" {
		t.Fatalf("expected Tab after Escape dismiss not to fill draft, got %q", pv.Draft)
	}

	// 4. Next turn suggestion: pressing Tab accepts into draft, enables Send, and typing hides badge.
	emitCompletedTurn("turn-3", "Ready for next step.", "Verify git diff --stat")
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); !ok {
		t.Fatal("expected prompt suggestion pill for new turn-3")
	}
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv.Draft != "Verify git diff --stat" {
		t.Fatalf("expected Tab to fill draft with suggestion, got %q", pv.Draft)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); ok {
		t.Fatal("expected accept-suggestion button hidden after Tab acceptance")
	}
	sendInfo, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentSend())
	if !ok || sendInfo.Disabled {
		t.Fatalf("expected Send button enabled after accepting suggestion, got ok=%v info=%+v", ok, sendInfo)
	}

	// 5. Clicking ⇥ Tab pill directly also populates draft, and typing replaces empty state cleanly.
	pv.Draft = ""
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 100000, Text: ""}
	tt.Frame()
	emitCompletedTurn("turn-4", "Step 4 done.", "Format and run vet")
	click(t, tt, a.msg().AgentPromptSuggestionAcceptAction())
	tt.Frame()
	if pv.Draft != "Format and run vet" {
		t.Fatalf("expected clicking Tab pill to fill draft, got %q", pv.Draft)
	}
	// Reset and confirm typing immediately hides suggestion.
	pv.Draft = ""
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: 100000, Text: ""}
	tt.Frame()
	emitCompletedTurn("turn-5", "Step 5 done.", "Check logs")
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Type("hi")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); ok {
		t.Fatal("expected typing to hide prompt suggestion immediately")
	}

	// Clearing typed text while still on turn-5 restores the non-dismissed suggestion pill.
	tt.Key(ui.Super, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); !ok {
		t.Fatal("expected prompt suggestion restored once typed text is cleared")
	}
	// Accept with Tab and press Enter to submit/clear.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv.Draft != "Check logs" {
		t.Fatalf("expected Tab to fill turn-5 suggestion, got %q", pv.Draft)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pv.Draft != "" {
		t.Fatalf("expected Enter to clear accepted suggestion draft upon submit, got %q", pv.Draft)
	}
	mu.Lock()
	gotStarts := turnStarts
	mu.Unlock()
	if gotStarts != 1 {
		t.Fatalf("expected Enter after Tab to start 1 turn, got %d", gotStarts)
	}
}

func TestMinimalStreamExperimentalSettings(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.persistSettings = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	tt := testpreview.NewTester(t, a.settingsView, 900, 1400)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	click(t, tt, "Sessions")
	a.settings.NavigateSubpage("sessions_advanced")
	tt.Frame()
	tt.Scroll(500, 400, 0, 500)
	tt.Frame()

	if !tt.HasText("Minimal streaming timeline") {
		t.Fatalf("expected Minimal streaming timeline row in Sessions -> Advanced, texts=%v", tt.Texts())
	}
	sw, ok := tt.AccessByRole(ui.RoleSwitch, "Minimal streaming timeline")
	if !ok || sw.Checked {
		t.Fatalf("expected Minimal streaming timeline switch default off, got ok=%v checked=%v", ok, sw.Checked)
	}

	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Developer.MinimalStream {
		t.Fatal("expected MinimalStream preference enabled after clicking switch")
	}
	if !a.profileSync().Current().Developer.MinimalStream {
		t.Fatalf("expected MinimalStream persisted to MeshProfile, got %+v", a.profileSync().Current().Developer)
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}
	savePromptSuggestionTestPNG(t, tt, "settings-labs-minimal-stream-en.png")

	a.prefs.Interface.Language = "zh-Hans"
	a.preferencesChanged()
	tt.Frame()
	if !tt.HasText("极简流式时间线") {
		t.Fatalf("expected zh-Hans Minimal streaming timeline label, texts=%v", tt.Texts())
	}
	savePromptSuggestionTestPNG(t, tt, "settings-labs-minimal-stream-zh.png")

	// Search keyword matching in both languages.
	a.prefs.Interface.Language = "en"
	a.settings.Navigate(0)
	tt.Frame()
	click(t, tt, "Search Settings")
	tt.Type("minimal stream")
	tt.Frame()
	if _, ok := tt.Find("Sessions"); !ok {
		t.Fatal("expected Sessions category matched when searching 'minimal stream'")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("极简流式")
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if _, ok := tt.Find("会话与工作区"); !ok {
		t.Fatalf("expected 会话与工作区 category matched when searching '极简流式', texts=%v", tt.Texts())
	}

	a.resetAllSettings(tt.Now())
	if a.prefs.Developer.MinimalStream {
		t.Fatal("expected MinimalStream reset to false after resetAllSettings")
	}
}

func promptSuggestionTestLocalServer(t *testing.T) (context.Context, *kongrpc.Client) {
	t.Helper()
	stateDir := t.TempDir()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, SocketPath: filepath.Join(stateDir, "local.sock")})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(cfg.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "prompt-suggestion-ui-test",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect local server: %v", err)
	}
	t.Cleanup(func() { cl.Close(context.Background()) })
	return ctx, cl
}

func withSynchronousExperimentalApply(t *testing.T) chan struct{} {
	t.Helper()
	done := make(chan struct{}, 1)
	prev := chat.AgentExperimentalRunOnMain
	chat.AgentExperimentalRunOnMain = func(fn func()) {
		fn()
		done <- struct{}{}
	}
	t.Cleanup(func() { chat.AgentExperimentalRunOnMain = prev })
	return done
}

func TestPromptSuggestionConnectPullsServerState(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	ctx, cl := promptSuggestionTestLocalServer(t)
	if _, err := cl.Call(ctx, "agent.experimental.configure", agentproto.ExperimentalConfig{PromptSuggestions: true}, nil); err != nil {
		t.Fatalf("configure server: %v", err)
	}

	a := newApp()
	a.prefs.Developer.PromptSuggestions = false
	a.server.Client = cl
	a.server.Connected = true
	done := withSynchronousExperimentalApply(t)

	a.chatCtrl().RefreshAgentExperimentalStatusAsync()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for experimental status pull")
	}

	if !a.prefs.Developer.PromptSuggestions {
		t.Fatal("expected connect to pull PromptSuggestions=true from the local server")
	}
	var st agentproto.ExperimentalState
	if _, err := cl.Call(ctx, "agent.experimental.status", nil, &st); err != nil {
		t.Fatalf("agent.experimental.status: %v", err)
	}
	if !st.Config.PromptSuggestions {
		t.Fatal("connect must not push the client's stale preference over the server")
	}
}

func TestPromptSuggestionConnectDoesNotPushLocalPreferences(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, cl := promptSuggestionTestLocalServer(t)

	prevFetch := chat.AgentExperimentalStatusFetch
	chat.AgentExperimentalStatusFetch = func(context.Context, *kongrpc.Client) (agentproto.ExperimentalState, error) {
		return agentproto.ExperimentalState{}, context.DeadlineExceeded
	}
	t.Cleanup(func() { chat.AgentExperimentalStatusFetch = prevFetch })

	a := newApp()
	a.prefs.Developer.PromptSuggestions = true
	a.server.Client = cl
	a.server.Connected = true

	a.chatCtrl().OnAgentServerConnected(agentproto.IndexSnapshot{}, false)
	time.Sleep(250 * time.Millisecond)

	var st agentproto.ExperimentalState
	if _, err := cl.Call(context.Background(), "agent.experimental.status", nil, &st); err != nil {
		t.Fatalf("agent.experimental.status: %v", err)
	}
	if st.Config.PromptSuggestions {
		t.Fatal("connect must not overwrite the server with the client's local preference")
	}
	if !a.prefs.Developer.PromptSuggestions {
		t.Fatal("connect must not clear the local preference when the status pull fails")
	}
}

func TestPromptSuggestionStaleStatusPullDoesNotRevertToggle(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	_, cl := promptSuggestionTestLocalServer(t)

	a := newApp()
	a.prefs.Developer.PromptSuggestions = false
	a.server.Client = cl
	a.server.Connected = true

	release := make(chan struct{})
	fetchStarted := make(chan struct{})
	prevFetch := chat.AgentExperimentalStatusFetch
	chat.AgentExperimentalStatusFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ExperimentalState, error) {
		close(fetchStarted)
		<-release
		return agentproto.ExperimentalState{Config: agentproto.ExperimentalConfig{PromptSuggestions: false}}, nil
	}
	t.Cleanup(func() { chat.AgentExperimentalStatusFetch = prevFetch })
	done := withSynchronousExperimentalApply(t)

	a.chatCtrl().RefreshAgentExperimentalStatusAsync()
	select {
	case <-fetchStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for status fetch to start")
	}

	a.prefs.Developer.PromptSuggestions = true
	a.chatCtrl().SyncAgentExperimentalSettings()
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stale status response")
	}

	if !a.prefs.Developer.PromptSuggestions {
		t.Fatal("stale status pull must not revert the user's toggle")
	}
}

func TestPromptSuggestionPreservedAcrossSessionSwitchAndAttach(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Developer.PromptSuggestions = true
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := h.svc.CreateSession(proj.ID, "Session A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, _, err := h.svc.CreateSession(proj.ID, "Session B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())

	tt := testpreview.NewTester(t, a.view, 1024, 680)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if blk == nil {
		t.Fatal("missing focused chat block")
	}

	// Start in Session A, begin turn-1, then switch to Session B without waiting.
	a.chatCtrl().SwitchBlockSession(blk, sessA.ID)
	tt.Frame()
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sessA.ID,
		TurnID:    "turn-a-1",
	})
	a.chatCtrl().SwitchBlockSession(blk, sessB.ID)
	tt.Frame()

	// Session A finishes in background and emits prompt_suggestion.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessA.ID,
		TurnID:    "turn-a-1",
		ItemID:    "msg-a-1",
		Status:    "assistant",
		Text:      "Done in background.",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sessA.ID,
		TurnID:    "turn-a-1",
		Status:    "completed",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "prompt_suggestion",
		SessionID: sessA.ID,
		TurnID:    "turn-a-1",
		Text:      "Run go vet ./...",
	})

	// Simulate disk-cache restore (or a hydrate missing PromptSuggestion for the same turn)
	// followed by lightweight attach/replay before switching back to Session A.
	a.chatCtrl().ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: agentproto.Session{ID: sessA.ID, ProjectID: proj.ID, Status: "idle"},
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-a-1",
			Status: "completed",
			Items: []agentproto.TurnItem{{
				ID:     "msg-a-1",
				Kind:   "assistant",
				Text:   "Done in background.",
				Status: "completed",
			}},
		}},
	}, false, true)
	a.chatCtrl().ApplyAgentAttachResult(sessA.ID, agentproto.HydrateResult{
		Session:  agentproto.Session{ID: sessA.ID, ProjectID: proj.ID, Status: "idle"},
		Replayed: true,
		PromptSuggestion: &agentproto.PromptSuggestion{
			TurnID: "turn-a-1",
			Text:   "Run go vet ./...",
		},
	})

	// Switch back to Session A and verify the suggestion pill & Tab fill work.
	a.chatCtrl().SwitchBlockSession(blk, sessA.ID)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); !ok {
		t.Fatal("expected prompt suggestion accept pill visible after switching back to Session A")
	}
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv := a.chatCtrl().State.EnsurePaneView(blk.ID); pv.Draft != "Run go vet ./..." {
		t.Fatalf("expected Tab after switching back to fill suggestion draft, got %q", pv.Draft)
	}
}
