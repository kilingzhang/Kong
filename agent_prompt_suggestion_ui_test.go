package main

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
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
	a.prefs.Interface.Motion = int(motionOff)
	a.material = 1
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)
	a.agent.binaryLoaded = true
	a.agent.binary = agentsvc.CodexBinaryState{
		Driver:           agentsvc.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.164.0",
		Phase:            agentsvc.BinaryPhaseIdle,
	}

	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	click(t, tt, "Labs")
	tt.Frame()
	tt.Scroll(500, 320, 0, 800)
	tt.Frame()

	if !tt.HasText("Experimental") || !tt.HasText("Prompt suggestions") {
		t.Fatal("expected Experimental section and Prompt suggestions row in Labs settings")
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
	if !tt.HasText("实验功能") || !tt.HasText("输入提示预测") {
		t.Fatal("expected zh-Hans Experimental labels after live language switch")
	}
	if !tt.HasText("当前 Codex CLI（0.164.0）低于 0.165.0") {
		t.Fatal("expected zh-Hans unsupported Codex version footnote after live language switch")
	}
	savePromptSuggestionTestPNG(t, tt, "settings-experimental-zh.png")

	// Search keyword matching in both languages.
	a.prefs.Interface.Language = "en"
	a.settings.navigate(0)
	tt.Frame()
	click(t, tt, "Search Settings")
	tt.Type("prompt suggestion")
	tt.Frame()
	if _, ok := tt.Find("Labs"); !ok {
		t.Fatal("expected Labs category matched when searching prompt suggestion")
	}
	if _, ok := tt.Find("Themes"); ok {
		t.Fatal("expected Themes filtered out when searching prompt suggestion")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("输入预测")
	tt.Frame()
	if _, ok := tt.Find("Labs"); !ok {
		t.Fatal("expected Labs category matched when searching 输入预测")
	}
}

func TestPromptSuggestionComposerInteractionsAndMotionOff(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	var (
		mu         sync.Mutex
		turnStarts int
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "initialize":
			b, _ := json.Marshal(map[string]any{"userAgent": "codex-cli/0.165.0"})
			return protocol.Response{ID: req.ID, Result: b}, nil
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
			return protocol.Response{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnStarts++
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{"id": "turn-6", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, nil
		}
		return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	a := newApp()
	a.agent.cosmosSeedOverride = 0x51a7f00d
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Motion = int(motionOff)
	a.material = 1
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := h.svc.CreateSession(proj.ID, "Feature work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(h.svc.Index())

	tt := testpreview.NewTester(t, a.view, 1024, 680)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Frame()

	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	if blk == nil {
		t.Fatal("missing focused chat block")
	}
	a.switchBlockSession(blk, sess.ID)
	tt.Frame()

	// Helper to simulate completed turns and prompt suggestions arriving from daemon.
	emitCompletedTurn := func(turnID, assistantText, suggestionText string) {
		a.applyAgentSessionEvent(agentsvc.SessionEvent{
			Type:      "turn_started",
			SessionID: sess.ID,
			TurnID:    turnID,
		})
		a.applyAgentSessionEvent(agentsvc.SessionEvent{
			Type:      "item_completed",
			SessionID: sess.ID,
			TurnID:    turnID,
			ItemID:    "msg-" + turnID,
			Status:    "assistant",
			Text:      assistantText,
		})
		a.applyAgentSessionEvent(agentsvc.SessionEvent{
			Type:      "turn_completed",
			SessionID: sess.ID,
			TurnID:    turnID,
			Status:    "completed",
		})
		if suggestionText != "" {
			a.applyAgentSessionEvent(agentsvc.SessionEvent{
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
	pv := a.agent.ensurePaneView(blk.ID)
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv.draft != "" {
		t.Fatalf("expected Tab after Escape dismiss not to fill draft, got %q", pv.draft)
	}

	// 4. Next turn suggestion: pressing Tab accepts into draft, enables Send, and typing hides badge.
	emitCompletedTurn("turn-3", "Ready for next step.", "Verify git diff --stat")
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); !ok {
		t.Fatal("expected prompt suggestion pill for new turn-3")
	}
	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pv.draft != "Verify git diff --stat" {
		t.Fatalf("expected Tab to fill draft with suggestion, got %q", pv.draft)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentPromptSuggestionAcceptAction()); ok {
		t.Fatal("expected accept-suggestion button hidden after Tab acceptance")
	}
	sendInfo, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentSend())
	if !ok || sendInfo.Disabled {
		t.Fatalf("expected Send button enabled after accepting suggestion, got ok=%v info=%+v", ok, sendInfo)
	}

	// 5. Clicking ⇥ Tab pill directly also populates draft, and typing replaces empty state cleanly.
	pv.draft = ""
	pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: 100000, Text: ""}
	tt.Frame()
	emitCompletedTurn("turn-4", "Step 4 done.", "Format and run vet")
	click(t, tt, a.msg().AgentPromptSuggestionAcceptAction())
	tt.Frame()
	if pv.draft != "Format and run vet" {
		t.Fatalf("expected clicking Tab pill to fill draft, got %q", pv.draft)
	}
	// Reset and confirm typing immediately hides suggestion.
	pv.draft = ""
	pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: 100000, Text: ""}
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
	if pv.draft != "Check logs" {
		t.Fatalf("expected Tab to fill turn-5 suggestion, got %q", pv.draft)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pv.draft != "" {
		t.Fatalf("expected Enter to clear accepted suggestion draft upon submit, got %q", pv.draft)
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
	a.prefs.Interface.Motion = int(motionOff)
	a.material = 1
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)

	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	click(t, tt, "Labs")
	tt.Frame()

	if !tt.HasText("Minimal streaming timeline") {
		t.Fatalf("expected Minimal streaming timeline row in Labs settings, texts=%v", tt.Texts())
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
	loaded, err := readPreferences(prefsPath)
	if err != nil || !loaded.Developer.MinimalStream {
		t.Fatalf("expected MinimalStream persisted to disk, err=%v minimalStream=%v", err, loaded.Developer.MinimalStream)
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
	a.settings.navigate(0)
	tt.Frame()
	click(t, tt, "Search Settings")
	tt.Type("minimal stream")
	tt.Frame()
	if _, ok := tt.Find("Labs"); !ok {
		t.Fatal("expected Labs category matched when searching 'minimal stream'")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("极简流式")
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if _, ok := tt.Find("实验室"); !ok {
		t.Fatalf("expected 实验室 category matched when searching '极简流式', texts=%v", tt.Texts())
	}

	a.resetAllSettings(tt.Now())
	if a.prefs.Developer.MinimalStream {
		t.Fatal("expected MinimalStream reset to false after resetAllSettings")
	}
}

