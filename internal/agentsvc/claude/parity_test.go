package claude

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"

	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentsvc"
)

func buildClaudeUserContent(req agentsvc.ProviderTurnRequest, skillTargets map[string]protocol.SkillTarget) any {
	return buildClaudeUserContentWithBudget(req, skillTargets, nil, "")
}

func TestPlanSkillDispatchAndMultimodalContent(t *testing.T) {
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "shot.png")
	pdfPath := filepath.Join(tmpDir, "spec.pdf")

	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n1 0 obj\n<< /Type /Page >>\nendobj\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := map[string]protocol.SkillTarget{
		"review": {Path: "/skills/review/SKILL.md", UserInvocationOnly: false},
		"deploy": {Path: "/skills/deploy/SKILL.md", UserInvocationOnly: true},
	}

	plan := protocol.PlanSkillDispatch("Please check main.go $review --strict", skills)
	if plan == nil || !strings.Contains(plan.LeadingText, "Please check main.go") || plan.CommandText != "/review --strict" {
		t.Fatalf("unexpected trailing skill dispatch: %+v", plan)
	}

	planTwo := protocol.PlanSkillDispatch("Use $deploy first then $review --strict", skills)
	if planTwo == nil || !strings.Contains(planTwo.LeadingText, "/skills/deploy/SKILL.md") || planTwo.CommandText != "/review --strict" {
		t.Fatalf("expected user-invocation-only path hint, got: %+v", planTwo)
	}

	skillsWithRoute := map[string]protocol.SkillTarget{
		"slides":  {Path: "/tmp/plugins/slides/skills/outline/SKILL.md", CommandName: "slides:outline"},
		"outline": {Path: "/tmp/plugins/slides/skills/outline/SKILL.md", CommandName: "slides:outline"},
	}
	planRoute := protocol.PlanSkillDispatch("$slides 画一个架构页", skillsWithRoute)
	if planRoute == nil || planRoute.CommandText != "/slides:outline 画一个架构页" {
		t.Fatalf("expected $slides -> /slides:outline, got %+v", planRoute)
	}
	chipRaw := buildClaudeUserContent(agentsvc.ProviderTurnRequest{
		Prompt: "画一个架构页",
		Skills: []agentproto.SkillInput{{
			Name: "outline",
			Path: "/tmp/repo/.agents/skills/outline/SKILL.md",
		}},
	}, nil)
	if chipStr, ok := chipRaw.(string); !ok || chipStr != "/agents:outline 画一个架构页" {
		t.Fatalf("expected chip req.Skills to dispatch '/agents:outline 画一个架构页', got %#v", chipRaw)
	}
	loopChipRaw := buildClaudeUserContent(agentsvc.ProviderTurnRequest{
		Prompt: "/loop 10m Refactor the project in Rust",
		Skills: []agentproto.SkillInput{{
			Name: "lang-refactor",
			Path: "/tmp/repo/.agents/skills/lang-refactor/SKILL.md",
		}},
	}, nil)
	if loopChipStr, ok := loopChipRaw.(string); !ok || loopChipStr != "/loop 10m /agents:lang-refactor Refactor the project in Rust" {
		t.Fatalf("expected /loop to remain the leading command, got %#v", loopChipRaw)
	}
	nativePath := "/tmp/repo/.claude/skills/lang-refactor/SKILL.md"
	nativeTargets := map[string]protocol.SkillTarget{
		"lang-refactor": {Path: nativePath},
	}
	nativeChipRaw := buildClaudeUserContent(agentsvc.ProviderTurnRequest{
		Prompt: "Refactor the project in Rust",
		Skills: []agentproto.SkillInput{{
			Name: "lang-refactor",
			Path: nativePath,
		}},
	}, nativeTargets)
	if nativeChipStr, ok := nativeChipRaw.(string); !ok || nativeChipStr != "/lang-refactor Refactor the project in Rust" {
		t.Fatalf("expected native chip to dispatch the bare command, got %#v", nativeChipRaw)
	}
	legacyChipRaw := buildClaudeUserContent(agentsvc.ProviderTurnRequest{
		Prompt: "Refactor the project in Rust",
		Skills: []agentproto.SkillInput{{
			Name: "agents-skills:lang-refactor",
			Path: nativePath,
		}},
	}, nativeTargets)
	if legacyChipStr, ok := legacyChipRaw.(string); !ok || legacyChipStr != "/lang-refactor Refactor the project in Rust" {
		t.Fatalf("expected legacy agents-skills chip to normalize to the bare command, got %#v", legacyChipRaw)
	}
	legacyUniversalRaw := buildClaudeUserContent(agentsvc.ProviderTurnRequest{
		Prompt: "画一个架构页",
		Skills: []agentproto.SkillInput{{
			Name: "agents-skills:outline",
			Path: "/tmp/repo/.agents/skills/outline/SKILL.md",
		}},
	}, nil)
	if legacyUniversalStr, ok := legacyUniversalRaw.(string); !ok || legacyUniversalStr != "/agents:outline 画一个架构页" {
		t.Fatalf("expected legacy universal chip to normalize to the agents namespace, got %#v", legacyUniversalRaw)
	}

	req := agentsvc.ProviderTurnRequest{
		Prompt: "Inspect this $review",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imgPath, MimeType: "image/png"},
			{Kind: agentproto.MediaKindFile, Path: pdfPath, MimeType: "application/pdf"},
		},
		Attachments: []string{filepath.Join(tmpDir, "notes.md")},
	}
	raw := buildClaudeUserContent(req, skills)
	blocks, ok := raw.([]map[string]any)
	if !ok {
		t.Fatalf("expected structured block slice, got %T (%#v)", raw, raw)
	}
	var sawImage, sawPDF, sawFileRef, sawTrailingSkill bool
	for _, blk := range blocks {
		switch blk["type"] {
		case "image":
			src, _ := blk["source"].(map[string]any)
			if src["type"] == "base64" && src["media_type"] == "image/png" {
				if _, err := base64.StdEncoding.DecodeString(src["data"].(string)); err == nil {
					sawImage = true
				}
			}
		case "document":
			src, _ := blk["source"].(map[string]any)
			if src["type"] == "base64" && src["media_type"] == "application/pdf" {
				sawPDF = true
			}
		case "text":
			txt, _ := blk["text"].(string)
			if strings.Contains(txt, "notes.md") {
				sawFileRef = true
			}
			if strings.TrimSpace(txt) == "/review" {
				sawTrailingSkill = true
			}
		}
	}
	if !sawImage || !sawPDF || !sawFileRef || !sawTrailingSkill {
		t.Fatalf("missing multimodal parts: image=%v pdf=%v fileRef=%v skill=%v blocks=%#v", sawImage, sawPDF, sawFileRef, sawTrailingSkill, blocks)
	}
}

func TestModelLedgerDeltaAndFormatTurnError(t *testing.T) {
	raw1 := json.RawMessage(`{
		"claude-opus-4-6": {"inputTokens": 1000, "outputTokens": 200, "cacheReadInputTokens": 300, "cacheCreationInputTokens": 50, "contextWindow": 200000},
		"claude-haiku-4-5": {"inputTokens": 400, "outputTokens": 100, "contextWindow": 200000}
	}`)
	raw2 := json.RawMessage(`{
		"claude-opus-4-6": {"inputTokens": 1500, "outputTokens": 350, "cacheReadInputTokens": 500, "cacheCreationInputTokens": 100, "contextWindow": 200000},
		"claude-haiku-4-5": {"inputTokens": 400, "outputTokens": 100, "contextWindow": 200000}
	}`)
	ledger1, ctxWins := protocol.ParseModelLedger(raw1)
	if ctxWins["claude-opus-4-6"] != 200000 {
		t.Fatalf("expected context window 200000, got %+v", ctxWins)
	}
	ledger2, _ := protocol.ParseModelLedger(raw2)
	delta := protocol.ComputeLedgerDelta(ledger1, ledger2)
	if delta == nil {
		t.Fatal("expected non-nil delta")
	}
	if delta.InputTokens != 750 || delta.OutputTokens != 150 {
		t.Fatalf("unexpected ledger delta (expected Input=500+200+50=750, Output=150): %+v", delta)
	}

	status, msg := protocol.FormatTurnError("error_during_execution", "", nil, "aborted_tools")
	if status != "interrupted" {
		t.Fatalf("expected interrupted for aborted_tools, got status=%q msg=%q", status, msg)
	}
	status, msg = protocol.FormatTurnError("error_during_execution", "", nil, "prompt_too_long")
	if status != "failed" || !strings.Contains(strings.ToLower(msg), "context") {
		t.Fatalf("expected context error for prompt_too_long, got status=%q msg=%q", status, msg)
	}
}

func TestTailTaskOutputLiveStreamAndFinalFlush(t *testing.T) {
	root := t.TempDir()
	sessionID := "sess-tail-1"
	taskID := "task-abc"
	outDir := filepath.Join(root, "-workspace-slug", sessionID, "tasks")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(outDir, taskID+".output")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var chunks []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		transport.TailTaskOutput(ctx, root, sessionID, taskID, func(chunk string) {
			mu.Lock()
			chunks = append(chunks, chunk)
			mu.Unlock()
		})
	}()

	time.Sleep(60 * time.Millisecond)
	if err := os.WriteFile(outPath, []byte("line 1: hello 世界\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		joined := strings.Join(chunks, "")
		mu.Unlock()
		if strings.Contains(joined, "line 1: hello 世界") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	f, err := os.OpenFile(outPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("line 2: final flush\n")
	_ = f.Close()
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("TailTaskOutput did not stop promptly on cancel")
	}

	mu.Lock()
	joined := strings.Join(chunks, "")
	mu.Unlock()
	if !strings.Contains(joined, "line 1: hello 世界") || !strings.Contains(joined, "line 2: final flush") {
		t.Fatalf("unexpected tailed output: %q", joined)
	}
}

func TestBuildPermissionResponseAndBypassPolicy(t *testing.T) {

	suggestions := []map[string]any{
		{"type": "addRules", "rules": []map[string]any{{"toolName": "Bash"}}},
	}
	resp := protocol.BuildPermissionResponse("Bash", "toolu_1", map[string]any{"command": "ls"}, suggestions, protocol.PermissionDecision{
		Action:     "acceptForSession",
		GrantScope: "session",
	})
	if resp["behavior"] != "allow" {
		t.Fatalf("expected allow, got %#v", resp)
	}
	if resp["decisionClassification"] != "user_permanent" {
		t.Fatalf("expected user_permanent classification, got %#v", resp)
	}
	if _, ok := resp["updatedPermissions"]; !ok {
		t.Fatalf("expected updatedPermissions in response: %#v", resp)
	}

	cancelResp := protocol.BuildPermissionResponse("Bash", "toolu_2", nil, nil, protocol.PermissionDecision{
		Action:  "cancel",
		Answers: map[string][]string{"feedback": {"Stop now"}},
	})
	if cancelResp["behavior"] != "deny" || cancelResp["interrupt"] != true || !strings.Contains(cancelResp["message"].(string), "Stop now") {
		t.Fatalf("unexpected cancel response: %#v", cancelResp)
	}

	if !protocol.IsDangerousRemovalDecisionReason("Dangerous removal of /tmp/foo") {
		t.Fatal("expected dangerous removal reason to be flagged")
	}
	if protocol.IsDangerousRemovalDecisionReason("Reading file contents") {
		t.Fatal("unexpected dangerous removal flag for safe reason")
	}

	cfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	avail := settings.ResolveBypassAvailability(cfgDir, t.TempDir())
	if !avail.BypassDisabled || avail.AutoDisabled {
		t.Fatalf("expected bypass disabled / auto enabled, got %+v", avail)
	}
	mode, dangerous := settings.RuntimeModeToPermissionModeWithPolicy(agentproto.RuntimeModeFullAccess, avail)
	if mode != "auto" || dangerous {
		t.Fatalf("expected fallback to auto (dangerous=false) when bypass is disabled, got mode=%q dangerous=%v", mode, dangerous)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable","disableAutoMode":"disable"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	avail2 := settings.ResolveBypassAvailability(cfgDir, t.TempDir())
	mode2, dangerous2 := settings.RuntimeModeToPermissionModeWithPolicy(agentproto.RuntimeModeFullAccess, avail2)
	if mode2 != "default" || dangerous2 {
		t.Fatalf("expected fallback to default (dangerous=false) when both bypass and auto are disabled, got mode=%q dangerous=%v", mode2, dangerous2)
	}
}

func TestLaunchSpecAutoCompactThinkingDisplayAndLaunchArgs(t *testing.T) {
	tmpDir := t.TempDir()
	promptFile := filepath.Join(tmpDir, "extra.txt")
	if err := os.WriteFile(promptFile, []byte("Follow repo style.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath:    "/usr/local/bin/claude",
		Cwd:               tmpDir,
		Model:             "claude-opus-4-6",
		AutoCompactWindow: 300000,
		LaunchArgs:        `--chrome --add-dir extra_sub --append-system-prompt-file "` + promptFile + `"`,
		RuntimeMode:       agentproto.RuntimeModeFullAccess,
	})
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"--thinking-display summarized",
		`"autoCompactWindow":300000`,
		`"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"300000"`,
		"--chrome",
		"--add-dir " + filepath.Join(tmpDir, "extra_sub"),
		"Follow repo style.",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in launch args: %s", want, joined)
		}
	}
}

func TestFormatTurnErrorDetailedAllReasonsAndCooldowns(t *testing.T) {
	now := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

	st, msg, _ := protocol.FormatTurnErrorDetailed("success", "", nil, "", 529, now)
	if st != "failed" || !strings.Contains(msg, "529") {
		t.Fatalf("expected 529 overload error, got st=%q msg=%q", st, msg)
	}

	st, msg, resetAt := protocol.FormatTurnErrorDetailed(
		"success",
		`API Error: 503 [gateway] [429]: {"type":"error","error":{"type":"rate_limit_error","message":"limit"}} (reset after 1h 30m 0s)`,
		nil,
		"api_error",
		503,
		now,
	)
	if st != "failed" || !strings.Contains(strings.ToLower(msg), "rate limit") || resetAt != "2026-11-21T11:30:00Z" {
		t.Fatalf("expected 503->429 cooldown parse, got st=%q msg=%q resetAt=%q", st, msg, resetAt)
	}

	for reason, wantSubstr := range map[string]string{
		"malformed_tool_use_exhausted":      "malformed tool calls",
		"budget_exhausted":                  "budget",
		"structured_output_retry_exhausted": "structured output",
		"tool_deferred_unavailable":         "deferred tool",
		"turn_setup_failed":                 "could not start",
		"blocking_limit":                    "context window",
		"rapid_refill_breaker":              "refilled too quickly",
		"image_error":                       "image",
		"model_error":                       "model returned an error",
	} {
		s, m, _ := protocol.FormatTurnErrorDetailed("success", "", nil, reason, 0, now)
		if s != "failed" || !strings.Contains(strings.ToLower(m), wantSubstr) {
			t.Errorf("reason=%q -> st=%q msg=%q, want %q", reason, s, m, wantSubstr)
		}
	}
}

func TestCustomModelAliasPinningPerInstance(t *testing.T) {

	if alias := settings.PinnedCustomModelAlias("sonnet", nil); alias != "" {
		t.Fatalf("expected no pinning when not in CustomModels, got %q", alias)
	}
	if alias := settings.PinnedCustomModelAlias("sonnet", []string{"sonnet"}); alias != "sonnet" {
		t.Fatalf("expected pinned alias 'sonnet', got %q", alias)
	}
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath: "/usr/local/bin/claude",
		Cwd:            t.TempDir(),
		Model:          "sonnet",
		CustomModels:   []string{"sonnet"},
	})
	var settingsJSON string
	for i := 0; i < len(spec.Args)-1; i++ {
		if spec.Args[i] == "--settings" {
			settingsJSON = spec.Args[i+1]
			break
		}
	}
	if settingsJSON == "" {
		t.Fatalf("expected --settings arg for pinned custom alias, args=%v", spec.Args)
	}
	var parsedSettings struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(settingsJSON), &parsedSettings); err != nil {
		t.Fatalf("unmarshal --settings: %v", err)
	}
	if parsedSettings.Env["ANTHROPIC_DEFAULT_SONNET_MODEL"] != "sonnet" {
		t.Fatalf("expected ANTHROPIC_DEFAULT_SONNET_MODEL=sonnet, got %+v", parsedSettings.Env)
	}

	// 2. Per-instance ResolveConfigForInstance launch env isolation.
	var capturedSpec transport.LaunchSpec
	factory := func(_ context.Context, s transport.LaunchSpec) (transport.ProcessPipes, error) {
		capturedSpec = s
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				_, _ = serverOut.Write(raw)
			}
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				if raw["type"] == "control_request" {
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					subtype, _ := reqObj["subtype"].(string)
					switch subtype {
					case protocol.ControlSubtypeInitialize:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-inst-1"},
							},
						})
						send(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-inst-1"})
					default:
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	workDir := filepath.Join(t.TempDir(), "claude-work")
	drv := NewDriver(Options{
		ExecutablePath: "/usr/local/bin/claude",
		ProcessFactory: factory,
		ResolveConfigForInstance: func(instID string) agentproto.ClaudeConfig {
			if instID == "work" {
				return agentproto.ClaudeConfig{
					ActiveInstanceID: "work",
					ConfigDir:        workDir,
					CustomModels:     []string{"opus"},
					Env:              map[string]string{"KONG_INSTANCE_TAG": "work"},
				}
			}
			return agentproto.ClaudeConfig{}
		},
	})
	defer drv.Close()

	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:          "s-inst",
		ProviderInstanceID: "work",
		Cwd:                t.TempDir(),
		Profile:            agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, Model: "opus"},
		OnEvent:            func(agentproto.SessionEvent) {},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	envMap := make(map[string]string, len(capturedSpec.Env))
	for _, entry := range capturedSpec.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["CLAUDE_CONFIG_DIR"] != workDir || envMap["KONG_INSTANCE_TAG"] != "work" {
		t.Fatalf("expected isolated work instance env, got %+v", envMap)
	}
}

func TestClaudeRuntimeModeAutoLimitsApprovalAndFallback(t *testing.T) {

	if mode, skip := settings.RuntimeModeToPermissionMode(agentproto.RuntimeModeAuto); mode != "auto" || skip {
		t.Fatalf("RuntimeModeAuto = (%q, %v), want (\"auto\", false)", mode, skip)
	}
	userDir := t.TempDir()
	projDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, ".claude", "settings.json"), []byte(`{"permissions":{"disableAutoMode":"disable"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	limits := ResolveRuntimeModeLimits(userDir, projDir, "")
	if len(limits) != 1 || limits[0].Mode != agentproto.RuntimeModeAuto || !limits[0].Disabled || limits[0].Source != agentproto.RuntimeModeLimitProjectSettings {
		t.Fatalf("unexpected project-settings mode limits: %+v", limits)
	}

	if err := os.WriteFile(filepath.Join(userDir, "settings.json"), []byte(`{"disableAutoMode":"disable"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	limitsUser := ResolveRuntimeModeLimits(userDir, projDir, "")
	if len(limitsUser) != 1 || limitsUser[0].Source != agentproto.RuntimeModeLimitUserSettings {
		t.Fatalf("expected user-settings to outrank project-settings, got %+v", limitsUser)
	}

	otherProj := t.TempDir()
	limitsLaunch := ResolveRuntimeModeLimits(t.TempDir(), otherProj, `--settings '{"disableAutoMode":"disable"}'`)
	if len(limitsLaunch) != 1 || limitsLaunch[0].Mode != agentproto.RuntimeModeAuto || limitsLaunch[0].Source != agentproto.RuntimeModeLimitUserSettings {
		t.Fatalf("expected launch --settings user-settings source, got %+v", limitsLaunch)
	}

	// 2. When Claude runs in auto mode and asks via can_use_tool, BypassOverride must be true (not auto-approved!)
	// and if Claude falls back from auto to default on init, a one-time warning is emitted.
	var (
		mu            sync.Mutex
		approvalReqs  []agentsvc.ApprovalRequest
		events        []agentproto.SessionEvent
		turnDone      = make(chan string, 2)
		capturedSpecs []transport.LaunchSpec
	)
	factory := func(_ context.Context, s transport.LaunchSpec) (transport.ProcessPipes, error) {
		mu.Lock()
		capturedSpecs = append(capturedSpecs, s)
		mu.Unlock()
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer serverIn.Close()
			defer serverOut.Close()
			var writeMu sync.Mutex
			send := func(v any) {
				raw, _ := json.Marshal(v)
				raw = append(raw, '\n')
				writeMu.Lock()
				_, _ = serverOut.Write(raw)
				writeMu.Unlock()
			}
			canUseCh := make(chan protocol.ControlResponsePayload, 2)
			sc := bufio.NewScanner(serverIn)
			for sc.Scan() {
				var raw map[string]any
				if json.Unmarshal(sc.Bytes(), &raw) != nil {
					continue
				}
				switch raw["type"] {
				case "control_request":
					reqID, _ := raw["request_id"].(string)
					reqObj, _ := raw["request"].(map[string]any)
					if reqObj["subtype"] == protocol.ControlSubtypeInitialize {
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{"session_id": "claude-auto-1"},
							},
						})
					} else {
						send(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": reqID,
								"response":   map[string]any{},
							},
						})
					}
				case "control_response":
					var env protocol.ControlResponseEnvelope
					if json.Unmarshal(sc.Bytes(), &env) == nil {
						canUseCh <- env.Response
					}
				case "user":
					wg.Add(1)
					go func() {
						defer wg.Done()
						send(map[string]any{
							"type":           "system",
							"subtype":        "init",
							"session_id":     "claude-auto-1",
							"permissionMode": "default",
						})
						send(map[string]any{
							"type":       "control_request",
							"request_id": "req-auto-bash",
							"request": map[string]any{
								"subtype":     protocol.ControlSubtypeCanUseTool,
								"tool_name":   "Bash",
								"tool_use_id": "toolu-auto-bash",
								"input":       map[string]any{"command": "rm -rf /tmp/x"},
							},
						})
						resp := <-canUseCh
						if resp.Subtype != "success" {
							t.Errorf("expected control_response success, got %+v", resp)
						}
						send(map[string]any{
							"type":       "result",
							"subtype":    "success",
							"session_id": "claude-auto-1",
							"result":     "Done",
						})
					}()
				}
			}
		}()
		return transport.ProcessPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { wg.Wait(); return nil },
			Kill:   func() error { _ = clientOut.Close(); _ = serverOut.Close(); return nil },
		}, nil
	}

	drv := NewDriver(Options{
		ExecutablePath:   "/usr/local/bin/claude",
		DefaultConfigDir: t.TempDir(),
		ProcessFactory:   factory,
	})
	defer drv.Close()

	resp, err := drv.RuntimeModeLimits(context.Background(), "", projDir)
	if err != nil {
		t.Fatalf("RuntimeModeLimits: %v", err)
	}
	if len(resp.Limits) != 1 || resp.Limits[0].Mode != agentproto.RuntimeModeAuto || resp.Limits[0].Source != agentproto.RuntimeModeLimitProjectSettings {
		t.Fatalf("unexpected Driver.RuntimeModeLimits: %+v", resp)
	}

	ctx := context.Background()
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:   "s-auto-test",
		Cwd:         otherProj,
		RuntimeMode: agentproto.RuntimeModeAuto,
		Profile:     agentproto.ExecutionProfile{Driver: agentproto.DriverClaude, Model: "claude-sonnet-4-6"},
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				turnDone <- ev.Status
			}
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			mu.Lock()
			approvalReqs = append(approvalReqs, req)
			mu.Unlock()
			return agentproto.RequestDecision{Action: "accept"}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "s-auto-test", Prompt: "check"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if st := <-turnDone; st != "completed" {
		t.Fatalf("expected completed turn, got %q", st)
	}
	mu.Lock()
	if len(capturedSpecs) == 0 || !slices.Contains(capturedSpecs[0].Args, "--permission-mode") || !slices.Contains(capturedSpecs[0].Args, "auto") {
		mu.Unlock()
		t.Fatalf("expected --permission-mode auto, got %+v", capturedSpecs)
	}
	sawFallbackWarn := false
	for _, ev := range events {
		if ev.Type == "warning" && strings.Contains(ev.Text, "auto mode") {
			sawFallbackWarn = true
		}
	}
	if !sawFallbackWarn {
		mu.Unlock()
		t.Fatalf("expected auto fallback warning event, got %+v", events)
	}
	approvalReqs = nil
	mu.Unlock()

	cs := sess.(*Session)
	cs.mu.Lock()
	cs.mcp.activePermissionMode = "auto"
	cs.mu.Unlock()
	cs.evaluateCanUseTool(ctx, "t-auto", protocol.CanUseToolRequest{
		ToolName:  "Bash",
		ToolUseID: "toolu-auto-override",
		Input:     json.RawMessage(`{"command":"ls"}`),
	})
	mu.Lock()
	defer mu.Unlock()
	if len(approvalReqs) != 1 || !approvalReqs[0].BypassOverride {
		t.Fatalf("expected BypassOverride=true when activePermissionMode==\"auto\", got %+v", approvalReqs)
	}
}
