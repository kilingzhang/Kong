package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

func maybeWriteRenderSnapshot(t *testing.T, name string, tt *testpreview.Tester) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	writeRender(t, dir, name, tt)
}

func TestAntigravityComposerEngineSwitchAndBanners(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{{
			ID:                     "gpt-5.4",
			Model:                  "gpt-5.4",
			DisplayName:            "GPT-5.4",
			IsDefault:              true,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        []string{"text", "image"},
		}},
	}
	a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
	a.chatCtrl().State.ProviderStat.Antigravity = agentproto.AntigravityStatus{
		Installed:  true,
		BinaryPath: "/usr/local/bin/agy",
		AuthConfig: agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthOAuthPersonal},
		AuthState:  agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseIdle},
		Account:    agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Models: []agentproto.ModelOption{
			{
				ID:                     "gemini-4-carbon",
				Model:                  "gemini-4-carbon",
				DisplayName:            "Gemini 4 Carbon",
				IsDefault:              true,
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high"},
				InputModalities:        []string{"text", "image"},
			},
			{
				ID:              "agy-opus-5-5",
				Model:           "agy-opus-5-5",
				DisplayName:     "Agy Opus 5.5",
				InputModalities: []string{"text", "image"},
			},
		},
	}

	proj, snap, err := h.svc.AddProject("Agy-Composer", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	// 1. Open Stage 1 Effort Selector card: pure Effort Slider without stacked engine bars.
	var trigger ui.AccessInfo
	var foundTrigger bool
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && (strings.Contains(info.Name, "Default Model") || strings.Contains(info.Name, "GPT-5.4")) {
			trigger = info
			foundTrigger = true
			break
		}
	}
	if !foundTrigger {
		t.Fatalf("missing model picker trigger in draft composer, texts=%v", tt.Texts())
	}
	tt.ClickAt(trigger.Bounds.X+trigger.Bounds.W/2, trigger.Bounds.Y+trigger.Bounds.H/2)
	tt.Frame()
	if tt.HasText("All models") {
		t.Fatalf("Stage 1 Effort popover should not show Stage 2 list controls, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-picker-stage1-effort-dark.png", tt)

	// 2. Drill into Stage 2 Picker (0 favorites initially -> opens on active agent Codex).
	drill, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatalf("missing model drill-down button in Effort popover, texts=%v", tt.Texts())
	}
	tt.ClickAt(drill.Bounds.X+drill.Bounds.W/2, drill.Bounds.Y+drill.Bounds.H/2)
	tt.Frame()

	for _, want := range []string{"Favorites", "Agents", "Codex", "Antigravity", "GPT-5.4"} {
		if !tt.HasText(want) {
			t.Fatalf("missing Stage 2 picker text %q, texts=%v", want, tt.Texts())
		}
	}

	// Star GPT-5.4 under Codex.
	gptOpt, ok := tt.AccessByRole(ui.RoleOption, "GPT-5.4")
	if !ok {
		t.Fatalf("missing GPT-5.4 option under Codex, texts=%v", tt.Texts())
	}
	gptStar, ok := starButtonAtY(tt.AccessAll(), a.msg().AgentModelFavoriteAdd(), gptOpt.Bounds.Y+gptOpt.Bounds.H/2)
	if !ok {
		t.Fatalf("missing star button for GPT-5.4, bounds=%v", gptOpt.Bounds)
	}
	tt.ClickAt(gptStar.Bounds.X+gptStar.Bounds.W/2, gptStar.Bounds.Y+gptStar.Bounds.H/2)
	tt.Frame()

	// 3. Click Antigravity in Left Rail -> browses Antigravity models cleanly.
	agyRail, ok := tt.AccessByRole(ui.RoleButton, "Antigravity")
	if !ok {
		t.Fatalf("missing Antigravity button in left rail, texts=%v", tt.Texts())
	}
	tt.ClickAt(agyRail.Bounds.X+agyRail.Bounds.W/2, agyRail.Bounds.Y+agyRail.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("Gemini 4 Carbon") || !tt.HasText("Agy Opus 5.5") {
		t.Fatalf("expected Antigravity models on right pane, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-picker-stage2-agents-dark.png", tt)

	// Star Gemini 4 Carbon and Agy Opus 5.5 under Antigravity.
	for _, modelTitle := range []string{"Gemini 4 Carbon", "Agy Opus 5.5"} {
		mOpt, hasOpt := tt.AccessByRole(ui.RoleOption, modelTitle)
		if !hasOpt {
			t.Fatalf("missing %s option, texts=%v", modelTitle, tt.Texts())
		}
		stBtn, hasStar := starButtonAtY(tt.AccessAll(), a.msg().AgentModelFavoriteAdd(), mOpt.Bounds.Y+mOpt.Bounds.H/2)
		if !hasStar {
			t.Fatalf("missing star button for %s", modelTitle)
		}
		tt.ClickAt(stBtn.Bounds.X+stBtn.Bounds.W/2, stBtn.Bounds.Y+stBtn.Bounds.H/2)
		tt.Frame()
	}

	// 4. Click Favorites at top of Left Rail -> shows ALL 3 cross-agent (Agent + Model) favorites together!
	favRail, ok := tt.AccessByRole(ui.RoleButton, "Favorites")
	if !ok {
		t.Fatalf("missing Favorites button in left rail, texts=%v", tt.Texts())
	}
	tt.ClickAt(favRail.Bounds.X+favRail.Bounds.W/2, favRail.Bounds.Y+favRail.Bounds.H/2)
	tt.Frame()
	for _, wantFav := range []string{"GPT-5.4", "Gemini 4 Carbon", "Agy Opus 5.5"} {
		if !tt.HasText(wantFav) {
			t.Fatalf("expected cross-agent favorite %q in Favorites view, texts=%v", wantFav, tt.Texts())
		}
	}
	maybeWriteRenderSnapshot(t, "agy-picker-stage2-favorites-dark.png", tt)

	// Also capture Light + zh-Hans snapshot of Cross-Agent Favorites.
	a.prefs.Interface.Language = "zh-Hans"
	tt.SetDark(false)
	tt.Frame()
	if !tt.HasText("收藏") || !tt.HasText("智能体") {
		t.Fatalf("expected zh-Hans labels in Stage 2 picker, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-picker-stage2-favorites-light-zh.png", tt)
	a.prefs.Interface.Language = "en"
	tt.SetDark(true)
	tt.Frame()

	// 5. One-click select "Gemini 4 Carbon" from Favorites -> switches BOTH Agent (antigravity) & Model, returns to Stage 1 Effort card!
	gemOpt, ok := tt.AccessByRole(ui.RoleOption, "Gemini 4 Carbon")
	if !ok {
		t.Fatalf("missing Gemini 4 Carbon in Favorites, texts=%v", tt.Texts())
	}
	tt.ClickAt(gemOpt.Bounds.X+gemOpt.Bounds.W/2, gemOpt.Bounds.Y+gemOpt.Bounds.H/2)
	tt.Frame()

	mem, hasMem := a.gwMgr().ComposerSelectionForProject(proj.ID)
	if !hasMem || mem.Engine != agentproto.EngineAntigravity || mem.Model != "gemini-4-carbon" {
		t.Fatalf("expected 1-click cross-agent favorite to set antigravity + gemini-4-carbon, got (%+v, %v)", mem, hasMem)
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected Full access after switching a new session to Antigravity, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-model-picker-dark.png", tt)

	// 6. Re-drill into Stage 2: since favorites exist, it automatically opens directly on ★ Favorites!
	drillAgy, ok := tt.AccessByRole(ui.RoleButton, "Gemini 4 Carbon")
	if !ok {
		t.Fatalf("missing Gemini 4 Carbon drill-down button in Effort card, texts=%v", tt.Texts())
	}
	tt.ClickAt(drillAgy.Bounds.X+drillAgy.Bounds.W/2, drillAgy.Bounds.Y+drillAgy.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("GPT-5.4") {
		t.Fatalf("expected drilling down with favorites to land directly on cross-agent Favorites, texts=%v", tt.Texts())
	}

	// Click GPT-5.4 in Favorites -> 1-click switches back to Codex + gpt-5.4!
	gptFavOpt, ok := tt.AccessByRole(ui.RoleOption, "GPT-5.4")
	if !ok {
		t.Fatal("missing GPT-5.4 in Favorites")
	}
	tt.ClickAt(gptFavOpt.Bounds.X+gptFavOpt.Bounds.W/2, gptFavOpt.Bounds.Y+gptFavOpt.Bounds.H/2)
	tt.Frame()
	mem, _ = a.gwMgr().ComposerSelectionForProject(proj.ID)
	if agentproto.NormalizeEngine(mem.Engine) != agentproto.EngineCodex || mem.Model != "gpt-5.4" {
		t.Fatalf("expected 1-click favorite back to codex + gpt-5.4, got %+v", mem)
	}

	// 7. Cross-agent search: drill in, type "opus" -> finds Antigravity's Agy Opus 5.5 and switches in 1 click!
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = agentproto.EngineCodex
	pv.PickerUI.ModelPickerQuery = "opus"
	tt.Frame()
	opusOpt, ok := tt.AccessByRole(ui.RoleOption, "Agy Opus 5.5")
	if !ok {
		t.Fatalf("expected cross-agent search 'opus' to find Agy Opus 5.5 from Codex scope, texts=%v", tt.Texts())
	}
	tt.ClickAt(opusOpt.Bounds.X+opusOpt.Bounds.W/2, opusOpt.Bounds.Y+opusOpt.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(a.msg().ComposerPickerEffortAuto()) {
		t.Fatalf("expected auto effort caption on Agy Opus 5.5 Stage 1 card, texts=%v", tt.Texts())
	}

	// Close popover and verify setup banners for Antigravity states.
	pv.PickerUI.ModelPickerOpen = false

	// State A: Missing binary banner.
	a.chatCtrl().State.ProviderStat.Antigravity.Installed = false
	a.chatCtrl().State.ProviderStat.Antigravity.BinaryPath = ""
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{Driver: agentproto.EngineAntigravity, CanInstallManaged: true})
	tt.Frame()
	if !tt.HasText("Antigravity CLI (agy) is not installed.") || !tt.HasText("Install Antigravity") {
		t.Fatalf("expected missing Antigravity binary banner, texts=%v", tt.Texts())
	}

	// State B: Installed but signed-out banner.
	a.chatCtrl().State.ProviderStat.Antigravity.Installed = true
	a.chatCtrl().State.ProviderStat.Antigravity.BinaryPath = "/usr/local/bin/agy"
	a.chatCtrl().State.ProviderStat.Antigravity.Account = agentproto.AccountStatus{SignedIn: false}
	tt.Frame()
	if !tt.HasText("Sign in to Google Antigravity to send messages.") || !tt.HasText("Sign in") {
		t.Fatalf("expected Antigravity sign-in banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-banner-signin-dark.png", tt)

	// State C: Waiting for OAuth callback banner (must NOT open host browser when a.runtimeReady == false).
	a.chatCtrl().State.ProviderStat.Antigravity.AuthState = agentproto.AntigravityAuthState{
		Phase:            agentproto.AntigravityAuthPhaseWaiting,
		FlowID:           "flow-ui-1",
		AuthorizationURL: "https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=http%3A%2F%2F127.0.0.1%3A43123%2Foauth-callback&state=st1",
	}
	tt.Frame()
	if !tt.HasText("Complete sign-in in your browser to continue.") || !tt.HasText("Open Link") || !tt.HasText("Complete") {
		t.Fatalf("expected Antigravity OAuth callback banner, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-banner-oauth-callback-dark.png", tt)
}

func TestAntigravityLiveSessionTimelineAndAskCard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.11\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	idxCh := make(chan agentproto.IndexSnapshot, 32)
	evtCh := make(chan agentproto.SessionEvent, 128)
	var reqSeq atomic.Int64

	connFactory := func(ctx context.Context, _ agentproto.AntigravitySpawnSpec) (agentproto.AntigravityStdioPipes, error) {
		stdinR, stdinW := io.Pipe()
		stdoutR, stdoutW := io.Pipe()
		stderrR, stderrW := io.Pipe()
		done := make(chan struct{})
		var once sync.Once
		var writeMu sync.Mutex
		pending := make(map[int64]chan json.RawMessage)
		var pendingMu sync.Mutex

		writeJSON := func(v any) {
			raw, _ := json.Marshal(v)
			writeMu.Lock()
			_, _ = stdoutW.Write(append(raw, '\n'))
			writeMu.Unlock()
		}
		sendUpdate := func(sid string, upd map[string]any) {
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params":  map[string]any{"sessionId": sid, "update": upd},
			})
		}
		closeAll := func() error {
			once.Do(func() {
				_ = stdinR.Close()
				_ = stdoutW.Close()
				_ = stderrW.Close()
				close(done)
			})
			return nil
		}

		go func() {
			defer closeAll()
			sc := bufio.NewScanner(stdinR)
			sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
			for sc.Scan() {
				var env struct {
					ID     *int64          `json:"id,omitempty"`
					Method string          `json:"method,omitempty"`
					Params json.RawMessage `json:"params,omitempty"`
					Result json.RawMessage `json:"result,omitempty"`
				}
				if json.Unmarshal(sc.Bytes(), &env) != nil {
					continue
				}
				if env.Method == "" && env.ID != nil {
					pendingMu.Lock()
					ch := pending[*env.ID]
					pendingMu.Unlock()
					if ch != nil {
						ch <- env.Result
					}
					continue
				}
				go func(id *int64, method string, params json.RawMessage) {
					switch method {
					case "initialize":
						writeJSON(map[string]any{
							"jsonrpc": "2.0", "id": *id,
							"result": map[string]any{
								"protocolVersion": 1,
								"agentInfo":       map[string]any{"name": "Antigravity ACP Server", "version": "1.5.11"},
								"authMethods":     []map[string]any{{"id": "gemini-api-key", "name": "Gemini API key"}},
							},
						})
					case "authenticate", "session/close", "session/set_model", "session/set_config_option":
						writeJSON(map[string]any{"jsonrpc": "2.0", "id": *id, "result": map[string]any{}})
					case "session/new", "session/resume":
						writeJSON(map[string]any{
							"jsonrpc": "2.0", "id": *id,
							"result": map[string]any{
								"sessionId": "ui-agy-thread-1",
								"configOptions": []map[string]any{
									{
										"id": "model", "category": "model", "type": "select", "currentValue": "gemini-4-carbon",
										"options": []map[string]any{{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"}},
									},
								},
							},
						})
					case "session/prompt":
						var p struct {
							SessionID string `json:"sessionId"`
						}
						_ = json.Unmarshal(params, &p)
						sendUpdate(p.SessionID, map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "Checking config files before updating deployment target."},
						})
						sendUpdate(p.SessionID, map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "tc-diff-1",
							"title":         "Edit deploy.yaml",
							"kind":          "edit",
							"status":        "completed",
							"content": []map[string]any{{
								"type":    "diff",
								"path":    "deploy.yaml",
								"oldText": "replicas: 1\n",
								"newText": "replicas: 3\n",
							}},
						})
						// Ask user via elicitation/create.
						cid := reqSeq.Add(1) + 900
						ch := make(chan json.RawMessage, 1)
						pendingMu.Lock()
						pending[cid] = ch
						pendingMu.Unlock()
						writeJSON(map[string]any{
							"jsonrpc": "2.0", "id": cid, "method": "elicitation/create",
							"params": map[string]any{
								"sessionId":     p.SessionID,
								"mode":          "form",
								"elicitationId": "ask-rollout-1",
								"message":       "Select rollout strategy",
								"requestedSchema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"select_0": map[string]any{
											"type":        "string",
											"title":       "Rollout mode",
											"description": "Choose how replicas roll out",
											"enum":        []string{"Canary 10%", "Blue-Green"},
										},
										"write_in_0": map[string]any{
											"type":        "string",
											"description": "Custom rollout note",
										},
									},
								},
							},
						})
						select {
						case <-ch:
						case <-done:
							return
						}
						// Second thought segment AFTER tool + question.
						sendUpdate(p.SessionID, map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "Applying Canary 10% rollout and summarizing."},
						})
						sendUpdate(p.SessionID, map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Updated `deploy.yaml` to 3 replicas with **Canary 10%** rollout."},
						})
						writeJSON(map[string]any{
							"jsonrpc": "2.0", "id": *id,
							"result": map[string]any{"stopReason": "end_turn"},
						})
					}
				}(env.ID, env.Method, env.Params)
			}
		}()
		return agentproto.AntigravityStdioPipes{
			Stdin: stdinW, Stdout: stdoutR, Stderr: stderrR, ServerVersion: "1.5.11",
			Wait: func() error { <-done; return nil }, Kill: closeAll,
		}, nil
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       t.TempDir(),
		Version:        "test",
		PurePATHOnly:   true,
		OnIndexChanged: func(s agentproto.IndexSnapshot) { idxCh <- s },
		OnSessionEvent: func(e agentproto.SessionEvent) { evtCh <- e },
	})
	if err != nil {
		t.Fatal(err)
	}
	agyDrv := antigravity.NewDriver(antigravity.Options{
		Service:     svc,
		ConnFactory: connFactory,
	})
	svc.RegisterDriver(agyDrv)
	defer svc.Close()

	ctx := context.Background()
	authCfgRaw, _ := json.Marshal(agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyUITestKey",
	})
	snapAuth, err := svc.ProviderAuthConfigure(ctx, agentproto.EngineAntigravity, authCfgRaw)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snapAuth)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
	a.chatCtrl().State.ProviderStat.Antigravity = st

	var qMu sync.Mutex
	var mainQ []func()
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = func(fn func()) {
		qMu.Lock()
		mainQ = append(mainQ, fn)
		qMu.Unlock()
	}

	repoDir := t.TempDir()
	proj, snap, err := svc.AddProject("Deploy-Service", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Rollout deploy.yaml",
		Engine:          agentproto.EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 780)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	pump := func() {
		for {
			qMu.Lock()
			fns := append([]func(){}, mainQ...)
			mainQ = nil
			qMu.Unlock()
			for _, fn := range fns {
				fn()
			}
			select {
			case s := <-idxCh:
				a.chatCtrl().ApplyAgentIndex(s)
			case ev := <-evtCh:
				a.chatCtrl().ApplyAgentSessionEvent(ev)
			default:
				tt.Frame()
				return
			}
		}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Scale replicas to 3 and ask me about rollout", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	// Wait until Ask Card appears in UI.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pump()
		if tt.HasText("Choose how replicas roll out") && tt.HasText("Canary 10%") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("Choose how replicas roll out") || !tt.HasText("Canary 10%") {
		t.Fatalf("expected live Antigravity Ask Card in timeline, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-live-ask-card-dark.png", tt)

	// Answer Ask Card via svc.RespondRequest.
	reqs := svc.PendingRequests(sess.ID)
	if len(reqs) != 1 {
		t.Fatalf("expected 1 pending request, got %d", len(reqs))
	}
	if err := svc.RespondRequest(ctx, sess.ID, reqs[0].ID, agentproto.RequestDecision{
		Answers: map[string][]string{"select_0": {"Canary 10%"}},
	}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}

	// Wait until turn completes and final assistant text renders.
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pump()
		curSess, ok := a.chatCtrl().AgentFindSession(sess.ID)
		if ok && curSess.Status == "idle" && tt.HasText("Canary 10%") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	pump()

	// Verify chronological non-hoisted thinking items in session view: 2 separate thought items!
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	var renderedKinds []string
	for _, it := range sv.Items {
		renderedKinds = append(renderedKinds, it.Kind)
	}
	wantRenderKinds := []string{"user", "thought", "file_change", agentproto.TurnItemKindAnsweredInput, "thought", "assistant"}
	if fmt.Sprint(renderedKinds) != fmt.Sprint(wantRenderKinds) {
		t.Fatalf("session view item kinds = %v, want %v", renderedKinds, wantRenderKinds)
	}

	// Verify in-place cross-agent switching is enabled on a normal session with turns
	// (matching T3 Code: selecting another agent stages the switch on the same session
	// until the next turn is sent, rather than opening a brand-new draft session).
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if !a.chatCtrl().CanSwitchPaneEngine(blk) {
		t.Fatal("expected canSwitchPaneEngine=true on normal session with turns")
	}

	// Open Stage 2 Model Picker on the active Antigravity session -> Codex tab must be clickable
	// without any "starts a new chat" warning, and selecting a Codex model keeps blk.SessionID
	// intact while staging pv.engineOverride=codex and clearing Antigravity's model slug.
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = agentproto.EngineCodex
	tt.Frame()
	if tt.HasText("This chat uses Antigravity · Picking a model starts a new chat") {
		t.Fatalf("did not expect new-chat hint when browsing another agent in an existing session, texts=%v", tt.Texts())
	}
	origSessID := blk.SessionID
	a.chatCtrl().SelectComposerEngineAndModel(a.msg(), blk, pv, localServerID, agentproto.EngineCodex, "gpt-5.4", false)
	tt.Frame()
	if blk.SessionID != origSessID || pv.PickerUI.EngineOverride != agentproto.EngineCodex || pv.PickerUI.ModelOverride != "gpt-5.4" {
		t.Fatalf("expected cross-agent model pick to stay on same session %q with staged override, got sess=%q eng=%q model=%q",
			origSessID, blk.SessionID, pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
	// Backend session must remain on Antigravity until a message is actually sent.
	if sessAfterPick, ok := a.chatCtrl().AgentFindSession(origSessID); !ok || sessAfterPick.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("expected backend session to remain antigravity until send, got ok=%v eng=%q", ok, sessAfterPick.EffectiveEngine())
	}
	// Switching to a draft and back preserves staged cross-agent engineOverride.
	a.chatCtrl().SwitchChatBlockToDraft(blk, proj.ID)
	a.chatCtrl().SwitchBlockSession(blk, origSessID)
	if pv.PickerUI.EngineOverride != agentproto.EngineCodex || pv.PickerUI.ModelOverride != "gpt-5.4" {
		t.Fatalf("expected staged cross-agent override restored when returning to session, got eng=%q model=%q",
			pv.PickerUI.EngineOverride, pv.PickerUI.ModelOverride)
	}
	// Picking back the session's current engine clears engineOverride and persists same-engine model selection.
	a.chatCtrl().SelectComposerEngineAndModel(a.msg(), blk, pv, localServerID, agentproto.EngineAntigravity, "gemini-3.5-pro", true)
	tt.Frame()
	if pv.PickerUI.EngineOverride != "" {
		t.Fatalf("expected engineOverride cleared when picking current session engine, got %q", pv.PickerUI.EngineOverride)
	}
	if sessPersisted, ok := a.chatCtrl().AgentFindSession(origSessID); !ok || sessPersisted.UserSelection.Model != "gemini-3.5-pro" {
		t.Fatalf("expected same-engine model pick persisted immediately on session, got ok=%v model=%q", ok, sessPersisted.UserSelection.Model)
	}
	pv.PickerUI.ModelOverride = ""
	pv.PickerUI.EffortOverride = ""
	pv.PickerUI.ModelPickerOpen = false
	tt.Frame()

	maybeWriteRenderSnapshot(t, "agy-live-timeline-complete-dark.png", tt)
	tt.SetDark(false)
	tt.Frame()
	maybeWriteRenderSnapshot(t, "agy-live-timeline-complete-light.png", tt)
}

func TestAntigravitySettingsAccountImportAndOnboarding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.11\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	var qMu sync.Mutex
	var mainQ []func()
	enqueue := func(fn func()) {
		qMu.Lock()
		mainQ = append(mainQ, fn)
		qMu.Unlock()
	}
	drain := func() {
		for {
			qMu.Lock()
			if len(mainQ) == 0 {
				qMu.Unlock()
				return
			}
			fns := append([]func(){}, mainQ...)
			mainQ = nil
			qMu.Unlock()
			for _, fn := range fns {
				fn()
			}
		}
	}
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = enqueue

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{
		Service: svc,
		OnStatusChanged: func(st agentproto.AntigravityStatus) {
			cp := st
			enqueue(func() {
				a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
				a.chatCtrl().State.ProviderStat.Antigravity = cp
			})
		},
	}))
	defer svc.Close()
	a.setTestAgentService(svc)

	repoDir := t.TempDir()
	proj, snap, err := svc.AddProject("Import-Target", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	// Seed an external Antigravity conversation matching repoDir.
	extConvDir := filepath.Join(homeDir, ".gemini", "antigravity-cli", "conversations")
	_ = os.MkdirAll(extConvDir, 0700)
	metaRaw, _ := json.Marshal(map[string]any{
		"cwd":       repoDir,
		"title":     "Imported Antigravity Thread",
		"createdAt": "2026-11-19T01:00:00Z",
		"updatedAt": "2026-11-19T02:00:00Z",
	})
	_ = os.WriteFile(filepath.Join(extConvDir, "ui-ext-conv-1.meta"), metaRaw, 0600)

	a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
	if snapAgy, sErr := svc.ProviderStatus(context.Background(), agentproto.EngineAntigravity, agentproto.ProviderStatusOptions{}); sErr == nil {
		if stAgy, ok := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snapAgy); ok {
			a.chatCtrl().State.ProviderStat.Antigravity = stAgy
		}
	}
	if binSt, bErr := svc.ProviderBinaryStatus(context.Background(), agentproto.EngineAntigravity); bErr == nil {
		a.settingsCtrl().ApplyAntigravityBinaryState(binSt)
	}

	tt := testpreview.NewTester(t, a.settingsView, 940, 660)
	tt.SetDark(true)
	tt.SetVibrancy(false)

	// 1. Settings -> Agents -> Antigravity CLI -> Manage subpage -> Antigravity Account card.
	click(t, tt, "Agents")
	drain()
	tt.Frame()

	for _, want := range []string{"Agents & Accounts", "Antigravity CLI", "Manage"} {
		if !tt.HasText(want) {
			t.Fatalf("missing Agents text %q, texts=%v", want, tt.Texts())
		}
	}
	click(t, tt, "Manage")
	tt.Frame()

	for _, want := range []string{
		"Antigravity CLI",
		"Antigravity Account", "Authentication method", "Google Account (OAuth)",
		"Account status", "Not signed in", "Sign in with Google",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing Antigravity subpage text %q, texts=%v", want, tt.Texts())
		}
	}

	// Switch method draft to Gemini API Key and verify API Key fields render.
	a.chatCtrl().State.ProviderStat.AgySettings.Inited = true
	a.chatCtrl().State.ProviderStat.AgySettings.LastSynced = a.chatCtrl().State.ProviderStat.Antigravity.AuthConfig
	a.chatCtrl().State.ProviderStat.AgySettings.AuthMethod = agentproto.AntigravityAuthGeminiAPIKey
	a.chatCtrl().State.ProviderStat.AgySettings.APIKeyDraft = "AIzaSySettingsKey"
	tt.Frame()
	if !tt.HasText("API key") || !tt.HasText("Save") {
		t.Fatalf("expected Gemini API Key fields in Antigravity Account card, texts=%v", tt.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-settings-integrations-dark-en.png", tt)

	// Verify Settings -> Integrations Antigravity Account sign-in flow phases:
	// starting -> waiting (with agy 1.5.12 http://localhost callback + Open Link / Copy Link) -> verifying -> signed-in.
	a.chatCtrl().State.ProviderStat.Antigravity.AuthConfig = agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthOAuthPersonal}
	a.chatCtrl().State.ProviderStat.AgySettings.Inited = false
	a.chatCtrl().State.ProviderStat.Antigravity.Account = agentproto.AccountStatus{SignedIn: false}
	a.chatCtrl().State.ProviderStat.Antigravity.AuthState = agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseStarting, FlowID: "flow-set-1"}
	tt.Frame()
	if !tt.HasText("Starting Antigravity sign-in…") {
		t.Fatalf("expected starting auth status text in Settings, texts=%v", tt.Texts())
	}

	a.chatCtrl().State.ProviderStat.Antigravity.AuthState = agentproto.AntigravityAuthState{
		Phase:            agentproto.AntigravityAuthPhaseWaiting,
		FlowID:           "flow-set-1",
		AuthorizationURL: "https://accounts.google.com/o/oauth2/auth?client_id=test&redirect_uri=http%3A%2F%2Flocalhost%3A59817%2Fauth%2Fcallback&state=st2",
	}
	tt.Frame()
	for _, want := range []string{"Complete sign-in in your browser to continue.", "Open Link", "Copy Link", "Complete"} {
		if !tt.HasText(want) {
			t.Fatalf("expected waiting OAuth control %q in Settings, texts=%v", want, tt.Texts())
		}
	}

	a.chatCtrl().State.ProviderStat.Antigravity.AuthState = agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseVerifying, FlowID: "flow-set-1"}
	tt.Frame()
	if !tt.HasText("Verifying Antigravity sign-in…") {
		t.Fatalf("expected verifying auth status text in Settings, texts=%v", tt.Texts())
	}

	a.chatCtrl().State.ProviderStat.Antigravity.AuthState = agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseSucceeded, FlowID: "flow-set-1"}
	a.chatCtrl().State.ProviderStat.Antigravity.Account = agentproto.AccountStatus{SignedIn: true, AccountLabel: "Google AI Ultra"}
	tt.Frame()
	if !tt.HasText("Signed in · Google AI Ultra") {
		t.Fatalf("expected signed-in tier label in Settings, texts=%v", tt.Texts())
	}

	// Verify zh-Hans + Light mode rendering on Integrations page.
	a.prefs.Interface.Language = "zh-Hans"
	tt.SetDark(false)
	tt.Frame()
	for _, wantZH := range []string{"Antigravity 账号", "认证方式", "账号状态", "已登录 · Google AI Ultra"} {
		if !tt.HasText(wantZH) {
			t.Fatalf("missing zh-Hans Integrations text %q, texts=%v", wantZH, tt.Texts())
		}
	}
	maybeWriteRenderSnapshot(t, "agy-settings-integrations-light-zh.png", tt)

	// 2. Settings -> Sessions -> Import History subpage -> Antigravity.
	a.prefs.Interface.Language = "en"
	tt.SetDark(true)
	tt.Frame()
	click(t, tt, "Sessions")
	click(t, tt, "Import History")
	tt.Frame()

	a.settings.HistoryImport.Agent = agentproto.EngineAntigravity
	a.settings.HistoryImport.ProjectID = proj.ID
	tt.Frame()
	if !tt.HasText("Import History") || !tt.HasText("Antigravity") {
		t.Fatalf("expected Antigravity selected in Import History, texts=%v", tt.Texts())
	}
	loadDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(loadDeadline) {
		drain()
		tt.Frame()
		if a.settings.HistoryImport.Loaded && len(a.settings.HistoryImport.Candidates) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !a.settings.HistoryImport.Loaded || len(a.settings.HistoryImport.Candidates) == 0 {
		t.Fatalf("expected Antigravity history import candidates to load, state=%+v", a.settings.HistoryImport)
	}
	a.settings.HistoryImport.Selected = map[string]bool{a.settings.HistoryImport.Candidates[0].ThreadID: true}
	tt.Frame()
	a.settings.HistoryImportRunFor(localServerID)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drain()
		tt.Frame()
		if a.settings.HistoryImport.Completed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !a.settings.HistoryImport.Completed || a.settings.HistoryImport.Imported != 1 {
		t.Fatalf("expected Antigravity history import to import 1 thread, state=%+v", a.settings.HistoryImport)
	}
	maybeWriteRenderSnapshot(t, "agy-settings-import-history-dark.png", tt)

	// 3. Onboarding Step 3 -> Antigravity CLI ready row.
	a.chatCtrl().State.ProviderStat.Antigravity.Account = agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"}
	a.shell().StartOnboarding(false)
	a.shell().Onboarding.Step = shellui.OnboardStepReady
	ttMain := newTester(t, a)
	ttMain.SetSize(1020, 720)
	ttMain.SetDark(true)
	ttMain.SetVibrancy(false)
	ttMain.Frame()
	if !ttMain.HasText("Antigravity CLI ready") {
		t.Fatalf("expected Onboarding Step 3 to display 'Antigravity CLI ready', texts=%v", ttMain.Texts())
	}
	maybeWriteRenderSnapshot(t, "agy-onboarding-ready-dark.png", ttMain)
}
