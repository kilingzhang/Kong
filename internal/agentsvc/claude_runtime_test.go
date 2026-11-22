//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/usagesvc"
)

func TestClaudeProbeClassificationModelsAndEffortCaps(t *testing.T) {
	// 1. Subscription classification (Pro/Max/Ultra/Team/Enterprise).
	cases := map[string]string{
		"max":        "Max",
		"pro":        "Pro",
		"ultra":      "Ultra",
		"team":       "Team",
		"enterprise": "Enterprise",
	}
	for raw, want := range cases {
		if got := classifyClaudeSubscriptionLabel(raw); !strings.Contains(got, want) {
			t.Errorf("classifyClaudeSubscriptionLabel(%q) = %q, want substring %q", raw, got, want)
		}
	}

	// 2. Custom endpoint auth classification (e.g. local Anthropic-compatible gateway).
	probe := ClaudeCapabilitiesProbe{
		Version:        "2.1.329",
		TokenSource:    "env",
		CustomEndpoint: "http://127.0.0.1:3425",
		Models: []ModelOption{
			{
				ID:               "custom-sonnet-gateway",
				Model:            "custom-sonnet-gateway",
				DisplayName:      "Gateway Sonnet",
				SupportedEfforts: []string{"low", "medium", "high", "max"},
			},
			{
				ID:               "claude-opus-4-6",
				Model:            "claude-opus-4-6",
				DisplayName:      "Claude Opus 4.6",
				SupportedEfforts: []string{"low", "medium", "high", "xhigh", "max"},
			},
		},
		GlobalMaxEffort: "high",
		EffortCaps: map[string]string{
			"claude-opus-4-6": "medium",
		},
	}
	authStatus, acct, _ := classifyClaudeAuth(probe)
	if authStatus != ClaudeAuthStatusAuthenticated || !acct.SignedIn || acct.AuthMode != "customEndpoint" || !strings.Contains(acct.AccountLabel, "127.0.0.1:3425") {
		t.Fatalf("unexpected custom endpoint auth classification: status=%q acct=%+v", authStatus, acct)
	}

	// 3. Bedrock classification.
	bedrockStatus, bedrockAcct, _ := classifyClaudeAuth(ClaudeCapabilitiesProbe{APIProvider: "bedrock"})
	if bedrockStatus != ClaudeAuthStatusAuthenticated || !bedrockAcct.SignedIn || bedrockAcct.AuthMode != "bedrock" || bedrockAcct.AccountLabel != "Amazon Bedrock" {
		t.Fatalf("unexpected bedrock classification: status=%q acct=%+v", bedrockStatus, bedrockAcct)
	}

	// 4. Merge models + effort capping (global cap + per-model cap + custom models).
	merged := mergeClaudeModels(probe.Models, []string{"my-custom-model"}, probe.GlobalMaxEffort, probe.EffortCaps)
	var foundGateway, foundOpus, foundCustom bool
	for _, m := range merged {
		switch m.Model {
		case "custom-sonnet-gateway":
			foundGateway = true
			for _, e := range m.SupportedEfforts {
				if e == "max" || e == "xhigh" {
					t.Fatalf("expected global cap high to filter %q from %+v", e, m.SupportedEfforts)
				}
			}
		case "claude-opus-4-6":
			foundOpus = true
			for _, e := range m.SupportedEfforts {
				if e == "high" || e == "max" || e == "xhigh" {
					t.Fatalf("expected per-model cap medium to filter %q from %+v", e, m.SupportedEfforts)
				}
			}
		case "my-custom-model":
			foundCustom = true
		}
	}
	if !foundGateway || !foundOpus || !foundCustom {
		t.Fatalf("missing merged models: gateway=%v opus=%v custom=%v", foundGateway, foundOpus, foundCustom)
	}
}

func TestDiscoverClaudeSkills(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()

	// User skill under <configDir>/skills/release/SKILL.md.
	userSkillDir := filepath.Join(cfgDir, "skills", "release")
	if err := os.MkdirAll(userSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSkillDir, "SKILL.md"), []byte(`---
name: release
description: Cut a tagged release
user-invocable: true
disable-model-invocation: yes
argument-hint: "[--beta]"
---
Run release checks.
`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Project command under <cwd>/.claude/commands/audit.md.
	cmdDir := filepath.Join(cwd, ".claude", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "audit.md"), []byte(`---
description: Audit dependencies
---
Check go.mod.
`), 0o644); err != nil {
		t.Fatal(err)
	}

	skills := DiscoverClaudeSkills(cfgDir, cwd)
	byName := make(map[string]SkillMeta, len(skills))
	for _, sk := range skills {
		byName[sk.Name] = sk
	}
	rel, ok := byName["release"]
	if !ok {
		t.Fatalf("expected release skill in %+v", skills)
	}
	if rel.Description != "Cut a tagged release" || rel.Scope != "user" {
		t.Fatalf("unexpected release skill metadata: %+v", rel)
	}
	aud, ok := byName["audit"]
	if !ok || aud.Scope != "project" {
		t.Fatalf("expected project audit command in %+v", skills)
	}
}

func TestClaudeTranscriptHistoryAndResumeSessionAt(t *testing.T) {
	cfgDir := t.TempDir()
	projSlug := filepath.Join(cfgDir, "projects", "-tmp-demo")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	nativeID := "11111111-2222-4333-8444-555555555555"
	jsonlPath := filepath.Join(projSlug, nativeID+".jsonl")

	lines := []map[string]any{
		{
			"type":      "user",
			"uuid":      "u-1",
			"sessionId": nativeID,
			"cwd":       "/tmp/demo",
			"timestamp": "2026-11-20T10:00:00Z",
			"message":   map[string]any{"role": "user", "content": "Inspect server.go"},
		},
		{
			"type":      "assistant",
			"uuid":      "a-1",
			"sessionId": nativeID,
			"timestamp": "2026-11-20T10:00:02Z",
			"message": map[string]any{
				"role": "assistant",
				"content": []map[string]any{
					{"type": "thinking", "thinking": "Reading server.go first"},
					{"type": "tool_use", "id": "tu-1", "name": "Read", "input": map[string]any{"file_path": "/tmp/demo/server.go"}},
					{"type": "text", "text": "server.go looks clean."},
				},
			},
		},
		// Interrupted marker must be skipped and not start a new turn.
		{
			"type":      "user",
			"uuid":      "u-interrupted",
			"sessionId": nativeID,
			"message":   map[string]any{"role": "user", "content": "[Request interrupted by user]"},
		},
		{
			"type":      "user",
			"uuid":      "u-2",
			"sessionId": nativeID,
			"cwd":       "/tmp/demo",
			"timestamp": "2026-11-20T10:01:00Z",
			"message":   map[string]any{"role": "user", "content": "Add unit tests"},
		},
		{
			"type":      "assistant",
			"uuid":      "a-2",
			"sessionId": nativeID,
			"timestamp": "2026-11-20T10:01:05Z",
			"message": map[string]any{
				"role": "assistant",
				"content": []map[string]any{
					{"type": "text", "text": "Added unit tests."},
				},
			},
		},
	}
	var sb strings.Builder
	for _, ln := range lines {
		raw, _ := json.Marshal(ln)
		sb.Write(raw)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(jsonlPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	turns, anchors := ReadClaudeTranscriptTurns(cfgDir, nativeID)
	if len(turns) != 2 || len(anchors) != 2 {
		t.Fatalf("expected 2 turns & anchors, got turns=%d anchors=%d", len(turns), len(anchors))
	}
	if anchors[0] != "a-1" || anchors[1] != "a-2" {
		t.Fatalf("unexpected anchors: %+v", anchors)
	}
	// Verify chronological interleaving on turn 1: user -> thought -> tool -> assistant.
	if len(turns[0].Items) < 4 {
		t.Fatalf("expected >=4 items in turn 1, got %+v", turns[0].Items)
	}
	if turns[0].Items[0].Kind != "user" || turns[0].Items[1].Kind != "thought" || turns[0].Items[3].Kind != "assistant" {
		t.Fatalf("unexpected item ordering in turn 1: %+v", turns[0].Items)
	}

	// ResolveClaudeResumeSessionAt(keepTurns=1) returns a-1.
	if at := ResolveClaudeResumeSessionAt(cfgDir, nativeID, 1); at != "a-1" {
		t.Fatalf("expected resume_session_at=a-1, got %q", at)
	}

	// ListExternalClaudeTranscripts discovers the session for /tmp/demo.
	ext := ListExternalClaudeTranscripts(cfgDir, "/tmp/demo")
	if len(ext) != 1 || ext[0].SessionID != nativeID || ext[0].Title != "Inspect server.go" {
		t.Fatalf("unexpected external transcripts: %+v", ext)
	}
}

func TestClaudeServiceRuntimeHydrateForkRollbackAndSync(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	projectDir := t.TempDir()

	// Create a fake executable that prints a valid Claude Code version so binary discovery accepts it.
	fakeBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho '2.1.329 (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Write a native transcript for external sync + hydration.
	nativeID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	projSlug := filepath.Join(claudeCfgDir, "projects", "-external")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	rawLines := []string{
		`{"type":"user","uuid":"u1","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projectDir) + `","message":{"role":"user","content":"Hello from CLI"}}`,
		`{"type":"assistant","uuid":"a1","sessionId":"` + nativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Hi there!"}]}}`,
		`{"type":"user","uuid":"u2","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projectDir) + `","message":{"role":"user","content":"Second question"}}`,
		`{"type":"assistant","uuid":"a2","sessionId":"` + nativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Second answer"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(projSlug, nativeID+".jsonl"), []byte(strings.Join(rawLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCalls := 0
	var statusBroadcasts []ClaudeStatus
	svc, err := New(Options{
		StateDir: stateDir,
		ClaudeProbeFunc: func(_ context.Context, binPath, cfgDir string, _ []string) (ClaudeCapabilitiesProbe, error) {
			probeCalls++
			return ClaudeCapabilitiesProbe{
				Version:          "2.1.329",
				SubscriptionType: "max",
				Email:            "dev@example.com",
				SlashCommands:    []string{"/compact", "/clear", "/review"},
				FastModeState:    "enabled",
				Models: []ModelOption{
					{
						ID:                     "claude-opus-4-6",
						Model:                  "claude-opus-4-6",
						DisplayName:            "Claude Opus 4.6",
						IsDefault:              true,
						DefaultReasoningEffort: "high",
						SupportedEfforts:       []string{"low", "medium", "high", "max"},
						ServiceTiers:           []string{"standard", "fast"},
					},
				},
			}, nil
		},
		OnClaudeStatusChanged: func(st ClaudeStatus) {
			statusBroadcasts = append(statusBroadcasts, st)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	ctx := context.Background()
	st, err := svc.ConfigureClaude(ctx, ClaudeConfig{ConfigDir: claudeCfgDir, CustomModels: []string{"claude-custom-1"}})
	if err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	if st.Config.ConfigDir != claudeCfgDir {
		t.Fatalf("expected ConfigDir %q, got %q", claudeCfgDir, st.Config.ConfigDir)
	}
	// Inject binary path via external CLI config override so ResolveClaudeBinaryPath finds fakeBin.
	_, err = svc.ConfigureExternalCLIBinary(ctx, EngineClaude, CodexBinaryConfig{Mode: BinaryModeCustom, CustomBinaryPath: fakeBin})
	if err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	refreshed, err := svc.RefreshClaudeStatus(ctx, true)
	if err != nil {
		t.Fatalf("RefreshClaudeStatus: %v", err)
	}
	if !refreshed.Installed || !refreshed.Account.SignedIn || !strings.Contains(refreshed.PlanLabel, "Max") || len(refreshed.Models) < 2 {
		t.Fatalf("unexpected refreshed ClaudeStatus: %+v", refreshed)
	}

	// Add project and sync external Claude CLI threads.
	proj, _, err := svc.AddProject("Demo", projectDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	importedCount, snap, err := svc.SyncExternalClaudeThreads(ctx, proj.ID, false)
	if err != nil {
		t.Fatalf("SyncExternalClaudeThreads: %v", err)
	}
	if importedCount != 1 {
		t.Fatalf("expected 1 imported Claude session, got %d", importedCount)
	}
	var sess Session
	for _, s := range snap.Sessions {
		if s.EffectiveEngine() == EngineClaude && s.ProjectID == proj.ID {
			sess = s
			break
		}
	}
	if sess.ID == "" {
		t.Fatalf("imported Claude session not found in snapshot: %+v", snap.Sessions)
	}

	// HydrateSession reads native JSONL turns.
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 2 || hyd.Turns[0].Items[0].Text != "Hello from CLI" {
		t.Fatalf("unexpected hydrated turns: %+v", hyd.Turns)
	}

	// RollbackSession trims 1 turn and records resume_session_at = a1.
	rb, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if len(rb.Turns) != 1 {
		t.Fatalf("expected 1 turn after rollback, got %d", len(rb.Turns))
	}
	persisted := svc.loadClaudeSessionData(sess.ID)
	if persisted.ResumeSessionAt != "a1" {
		t.Fatalf("expected ResumeSessionAt=a1 after rollback, got %+v", persisted)
	}

	// ForkSession creates a forked Claude session.
	forked, _, err := svc.ForkSession(ctx, ForkSessionOptions{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.EffectiveEngine() != EngineClaude || forked.ID == sess.ID {
		t.Fatalf("unexpected forked session: %+v", forked)
	}

	if probeCalls == 0 || len(statusBroadcasts) == 0 {
		t.Fatalf("expected probeCalls>0 and statusBroadcasts>0, got probe=%d broadcasts=%d", probeCalls, len(statusBroadcasts))
	}
}

func TestClaudeUsageProbeRateLimitEventAndModelRoutes(t *testing.T) {
	// 1. Bedrock & Vertex model routing extraction.
	var probe ClaudeCapabilitiesProbe
	initRaw := json.RawMessage(`{
		"claude_code_version": "2.1.329",
		"models": [
			{"value": "us.anthropic.claude-opus-4-6-v1", "resolvedModel": "us.anthropic.claude-opus-4-6-v1", "displayName": "Claude Opus 4.6 (Bedrock)"},
			{"value": "claude-sonnet-4-6@20260514", "resolvedModel": "claude-sonnet-4-6@20260514", "displayName": "Claude Sonnet 4.6 (Vertex)"}
		]
	}`)
	parseClaudeInitProbeResponse(initRaw, &probe)
	if probe.ModelRoutes["claude-opus-4-6"] != "us.anthropic.claude-opus-4-6-v1" {
		t.Fatalf("expected Bedrock route, got %+v", probe.ModelRoutes)
	}
	if probe.ModelRoutes["claude-sonnet-4-6"] != "claude-sonnet-4-6@20260514" {
		t.Fatalf("expected Vertex route, got %+v", probe.ModelRoutes)
	}

	// 2. get_usage probe parsing (five_hour, seven_day, model_scoped, spend).
	usageRaw := json.RawMessage(`{
		"rate_limits_available": true,
		"rate_limits": {
			"five_hour": {"utilization": 42.5, "resets_at": "2026-11-21T16:00:00Z"},
			"seven_day": {"utilization": 18.0, "resets_at": "2026-11-28T00:00:00Z"},
			"model_scoped": [{"display_name": "Sonnet", "utilization": 12.0, "resets_at": "2026-11-28T00:00:00Z"}],
			"spend": {"enabled": true, "used": {"amount_minor": 2500, "currency": "USD", "exponent": 2}, "limit": {"amount_minor": 10000, "currency": "USD", "exponent": 2}}
		}
	}`)
	parseClaudeUsageProbeResponse(usageRaw, &probe)
	if probe.UsageLimits == nil || len(probe.UsageLimits.Windows) != 4 || probe.ScopedLimitName != "Sonnet" {
		t.Fatalf("unexpected parsed usage limits: %+v scoped=%q", probe.UsageLimits, probe.ScopedLimitName)
	}

	// 3. Streamed rate_limit_event updates cached window and notifies OnRateLimitsUpdated.
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	var gotRateUpdates int
	svc, err := New(Options{
		StateDir: t.TempDir(),
		OnRateLimitsUpdated: func(lim usagesvc.ProviderAccountLimits) {
			if lim.Driver == usagesvc.ProviderClaude && len(lim.Windows) > 0 {
				gotRateUpdates++
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	svc.HandleClaudeRateLimitEvent(json.RawMessage(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.82,"resetsAt":1800000000}}`))
	if gotRateUpdates != 1 {
		t.Fatalf("expected 1 Claude rate limit update callback, got %d", gotRateUpdates)
	}

	// 4. ConfigureClaude clamps AutoCompactWindow and persists LaunchArgs + Env.
	st, err := svc.ConfigureClaude(context.Background(), ClaudeConfig{
		AutoCompactWindow: 50_000, // below min 100k -> clamped to 100,000
		LaunchArgs:        "--chrome",
		Env:               map[string]string{"CLAUDE_CODE_ENABLE_TODO_TOOLS": "1"},
	})
	if err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	if st.Config.AutoCompactWindow != ClaudeAutoCompactWindowMin || st.Config.LaunchArgs != "--chrome" || st.Config.Env["CLAUDE_CODE_ENABLE_TODO_TOOLS"] != "1" {
		t.Fatalf("unexpected normalized ClaudeConfig: %+v", st.Config)
	}

	// 5. Auto title generation for Claude sessions (Gap 1) & idle compaction timer lifecycle (Gap 5).
	fakeTitleBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fakeTitleBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '2.1.329 (Claude Code)'; exit 0; fi\necho '{\"result\":\"WebSocket Reconnect Backoff\",\"is_error\":false}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureExternalCLIBinary(context.Background(), EngineClaude, CodexBinaryConfig{Mode: BinaryModeCustom, CustomBinaryPath: fakeTitleBin}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("TitleProj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.Title = "Placeholder"
		st.TitleAuto = true
	}); err != nil {
		t.Fatal(err)
	}
	sess, _, _ = svc.store.FindSession(sess.ID)
	svc.saveClaudeSessionData(sess.ID, persistedClaudeSessionData{
		SessionID: sess.ID,
		Turns: []HydrateTurn{{
			TurnID: "turn-1",
			Items: []TurnItem{
				{ID: "u1", Kind: "user", Text: "Refactor WebSocket reconnect backoff"},
				{ID: "a1", Kind: "assistant", Text: "Done."},
			},
		}},
		TokenUsage: &TokenUsageSnapshot{LastInputTokens: 250_000},
	})
	if started := svc.maybeGenerateSessionTitle(sess, "", "turn-1"); !started {
		t.Fatal("expected maybeGenerateSessionTitle to start for EngineClaude session")
	}
	// Wait briefly for title update to complete.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.store.FindSession(sess.ID)
		if ok && !cur.TitlePending && cur.Title != "Placeholder" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cur, _, _ := svc.store.FindSession(sess.ID)
	if cur.Title == "Placeholder" || cur.TitlePending {
		t.Fatalf("expected auto-generated Claude session title, got title=%q pending=%v", cur.Title, cur.TitlePending)
	}

	// Idle compaction timer arms only when IdleCompactionMode == before_expiry and tokens >= 200K.
	_, _ = svc.ConfigureClaude(context.Background(), ClaudeConfig{IdleCompactionMode: ClaudeIdleCompactionBeforeExpiry})
	svc.scheduleClaudeIdleCompactionTimer(sess.ID)
	svc.claudeMu.Lock()
	armed := svc.claudeIdleCompactTimers[sess.ID] != nil
	svc.claudeMu.Unlock()
	if !armed {
		t.Fatal("expected idle compaction timer to arm for >=200K Claude session in before_expiry mode")
	}
	svc.cancelClaudeIdleCompactionTimer(sess.ID)
	svc.claudeMu.Lock()
	stillArmed := svc.claudeIdleCompactTimers[sess.ID] != nil
	svc.claudeMu.Unlock()
	if stillArmed {
		t.Fatal("expected cancelClaudeIdleCompactionTimer to clear timer")
	}
}

func TestClaudeInstancesTextGenUpgradeAdvisoryAndEnvTrampoline(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}

	// 1. Version upgrade advisory + ultracode effort normalization.
	reqsOld := ResolveClaudeUpdateRequiredModels("2.0.50")
	if len(reqsOld) == 0 {
		t.Fatal("expected upgrade-required models for Claude CLI 2.0.50")
	}
	if msg := FormatClaudeVersionUpgradeMessage("2.0.50"); !strings.Contains(msg, "v2.1.0+") {
		t.Fatalf("unexpected upgrade advisory message: %q", msg)
	}
	if reqsNew := ResolveClaudeUpdateRequiredModels("2.1.330"); len(reqsNew) != 0 {
		t.Fatalf("expected no upgrade-required models for 2.1.330, got %+v", reqsNew)
	}

	var ultraProbe ClaudeCapabilitiesProbe
	parseClaudeInitProbeResponse(json.RawMessage(`{
		"models": [
			{"value": "claude-opus-4-7", "displayName": "Claude Opus 4.7", "supportsEffort": true, "supportedEffortLevels": ["low", "medium", "high", "ultracode"]}
		]
	}`), &ultraProbe)
	if len(ultraProbe.Models) != 1 {
		t.Fatalf("expected 1 parsed model, got %+v", ultraProbe.Models)
	}
	gotEfforts := strings.Join(ultraProbe.Models[0].SupportedEfforts, ",")
	if strings.Contains(gotEfforts, "ultracode") || !strings.Contains(gotEfforts, "xhigh") {
		t.Fatalf("expected ultracode normalized to xhigh, got %+v", ultraProbe.Models[0].SupportedEfforts)
	}
	gotTiers := strings.Join(ultraProbe.Models[0].ServiceTiers, ",")
	if !strings.Contains(gotTiers, "ultracode") {
		t.Fatalf("expected ultracode marker in ServiceTiers, got %+v", ultraProbe.Models[0].ServiceTiers)
	}

	// 2. Unix env -C trampoline wraps cwd when available.
	cwd := t.TempDir()
	cmdName, cmdArgs, usedTrampoline := buildEnvChdirTrampoline("/usr/local/bin/claude", []string{"--version"}, cwd)
	if usedTrampoline {
		if !strings.HasSuffix(cmdName, "/env") || len(cmdArgs) < 5 || cmdArgs[0] != "-C" || cmdArgs[1] != cwd || cmdArgs[2] != "--" || cmdArgs[3] != "/usr/local/bin/claude" {
			t.Fatalf("unexpected env -C trampoline: %q %v", cmdName, cmdArgs)
		}
	}

	// 3. Multi-instance account lifecycle (Upsert / Select / Resolve / Remove).
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	workDir := filepath.Join(t.TempDir(), "claude-work")
	st, err := svc.UpsertClaudeInstance(context.Background(), ClaudeAccountInstance{
		Name:      "Work",
		ConfigDir: workDir,
		Env:       map[string]string{"ANTHROPIC_BASE_URL": "https://gateway.example.com"},
	})
	if err != nil {
		t.Fatalf("UpsertClaudeInstance: %v", err)
	}
	if st.Config.ActiveInstanceID != "work" || st.Config.ConfigDir != workDir || len(st.Config.Instances) != 2 {
		t.Fatalf("unexpected multi-instance state after upsert: %+v", st.Config)
	}
	if got := svc.ResolveClaudeConfigDirForInstance("work"); got != workDir {
		t.Fatalf("expected work config dir %q, got %q", workDir, got)
	}
	if got := svc.ClaudeConfigForInstance("work"); got.Env["ANTHROPIC_BASE_URL"] != "https://gateway.example.com" {
		t.Fatalf("expected work env, got %+v", got.Env)
	}
	st, err = svc.SelectClaudeInstance(context.Background(), DefaultClaudeInstanceID)
	if err != nil || st.Config.ActiveInstanceID != DefaultClaudeInstanceID {
		t.Fatalf("SelectClaudeInstance(default): st=%+v err=%v", st.Config, err)
	}
	if _, err := svc.RemoveClaudeInstance(context.Background(), DefaultClaudeInstanceID); err == nil {
		t.Fatal("expected error when attempting to remove default Claude instance")
	}
	st, err = svc.RemoveClaudeInstance(context.Background(), "work")
	if err != nil || len(st.Config.Instances) != 1 {
		t.Fatalf("RemoveClaudeInstance(work): st=%+v err=%v", st.Config, err)
	}

	// 4. GenerateClaudeText: branch/commit/pr structured output + retry without --no-session-persistence.
	fakeBin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo '2.0.60 (Claude Code)'; exit 0; fi
has_nsp=0
schema=""
prev=""
for arg in "$@"; do
  if [ "$arg" = "--no-session-persistence" ]; then has_nsp=1; fi
  if [ "$prev" = "--json-schema" ]; then schema="$arg"; fi
  prev="$arg"
done
if [ "$has_nsp" = "1" ]; then
  echo "error: unknown option '--no-session-persistence'" >&2
  exit 1
fi
case "$schema" in
  *branch_name*)
    echo '{"structured_output":{"branch_name":"feat/claude-textgen"},"is_error":false}'
    ;;
  *subject*)
    echo '{"structured_output":{"subject":"feat(claude): add reusable text generator","body":"Adds branch, commit, and PR generation."},"is_error":false}'
    ;;
  *description*)
    printf '%s\n' '{"structured_output":{"title":"Add reusable Claude text generator","description":"## Summary\n- Supports branch, commit, and PR generation."},"is_error":false}'
    ;;
  *)
    echo '{"result":"Fallback Title","is_error":false}'
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureExternalCLIBinary(context.Background(), EngineClaude, CodexBinaryConfig{Mode: BinaryModeCustom, CustomBinaryPath: fakeBin}); err != nil {
		t.Fatal(err)
	}

	branchRes, err := svc.GenerateClaudeText(context.Background(), ClaudeTextGenRequest{
		Kind:              ClaudeTextGenKindBranch,
		Cwd:               cwd,
		Prompt:            "Add reusable Claude text generator",
		IncludeJSONSchema: true,
	})
	if err != nil || branchRes.BranchName != "feat/claude-textgen" {
		t.Fatalf("GenerateClaudeText(branch): res=%+v err=%v", branchRes, err)
	}

	commitRes, err := svc.GenerateClaudeText(context.Background(), ClaudeTextGenRequest{
		Kind:              ClaudeTextGenKindCommit,
		Cwd:               cwd,
		Prompt:            "Summarize staged changes",
		AllowGitInspect:   true,
		IncludeJSONSchema: true,
	})
	if err != nil || commitRes.Subject != "feat(claude): add reusable text generator" || !strings.Contains(commitRes.Body, "PR generation") {
		t.Fatalf("GenerateClaudeText(commit): res=%+v err=%v", commitRes, err)
	}

	prRes, err := svc.GenerateClaudeText(context.Background(), ClaudeTextGenRequest{
		Kind:              ClaudeTextGenKindPR,
		Cwd:               cwd,
		Prompt:            "Draft pull request",
		IncludeJSONSchema: true,
	})
	if err != nil || prRes.Title != "Add reusable Claude text generator" || !strings.Contains(prRes.Description, "## Summary") {
		t.Fatalf("GenerateClaudeText(pr): res=%+v err=%v", prRes, err)
	}
}
