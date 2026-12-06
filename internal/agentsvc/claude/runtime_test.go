package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// Done is read by RefreshClaudeStatusForInstance once the caller has joined a refresh.
type claudeRefreshWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (ctx claudeRefreshWaitContext) Done() <-chan struct{} {
	close(ctx.waiting)
	return ctx.Context.Done()
}

func newClaudeRefreshTestService(t *testing.T, script string, probe agentproto.ClaudeProbeFunc, opts Options) (*agentsvc.Service, *Driver) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a fake POSIX Claude executable")
	}
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(key, "")
	}
	stateDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	bin := filepath.Join(stateDir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]any{
		"update_policy": agentproto.BinaryUpdatePolicyManual,
		"runtimes": map[string]any{
			agentproto.EngineClaude: map[string]any{
				"config": agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeCustom, CustomBinaryPath: bin},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutConfig(kongdb.ConfigRow{
		Key:         "external_clis",
		Revision:    1,
		UpdatedAtMs: time.Now().UnixMilli(),
		ValueJSON:   string(config),
	}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     stateDir,
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	opts.Service = svc
	opts.ProbeFunc = probe
	drv := NewDriver(opts)
	svc.RegisterDriver(drv)
	t.Cleanup(func() { _ = svc.Close() })
	return svc, drv
}

func waitClaudeRefreshTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Claude refresh")
		var zero T
		return zero
	}
}

func TestClaudeStatusRefreshCoalescesConcurrentCallers(t *testing.T) {
	var probes, broadcasts atomic.Int32
	probeStarted := make(chan struct{}, 8)
	release := make(chan struct{})
	svc, drv := newClaudeRefreshTestService(t, `
printf '%s\n' "$1" >> "$0.calls"
printf '%s\n' '2.1.329 (Claude Code)'`, func(ctx context.Context, _, _ string, _ []string) (agentproto.ClaudeCapabilitiesProbe, error) {
		probes.Add(1)
		probeStarted <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return agentproto.ClaudeCapabilitiesProbe{}, ctx.Err()
		}
		return agentproto.ClaudeCapabilitiesProbe{
			Email: "shared@example.test", SubscriptionType: "pro",
			UsageLimits: &kongproto.ProviderAccountLimits{},
		}, nil
	}, Options{OnStatusChanged: func(agentproto.ClaudeStatus) { broadcasts.Add(1) }})

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	defer cancelLeader()
	leaderDone := make(chan error, 1)
	go func() {
		_, err := drv.RefreshClaudeStatus(leaderCtx, false)
		leaderDone <- err
	}()
	waitClaudeRefreshTest(t, probeStarted)

	waiterCtx := claudeRefreshWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	waiterDone := make(chan error, 1)
	waiterStatus := make(chan agentproto.ClaudeStatus, 1)
	go func() {
		status, err := drv.RefreshClaudeStatusForInstance(waiterCtx, "claude:default", true)
		waiterStatus <- status
		waiterDone <- err
	}()
	waitClaudeRefreshTest(t, waiterCtx.waiting)
	cancelLeader()
	if err := waitClaudeRefreshTest(t, leaderDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled refresh returned %v", err)
	}
	close(release)
	if err := waitClaudeRefreshTest(t, waiterDone); err != nil {
		t.Fatalf("shared refresh failed: %v", err)
	}
	if status := waitClaudeRefreshTest(t, waiterStatus); !status.Probed || status.Email != "shared@example.test" {
		t.Fatalf("shared refresh returned %+v", status)
	}
	if got := probes.Load(); got != 1 {
		t.Fatalf("concurrent refreshes ran %d capability probes, want 1", got)
	}
	if got := broadcasts.Load(); got != 1 {
		t.Fatalf("concurrent refreshes broadcast %d statuses, want 1", got)
	}

	if _, err := drv.RefreshClaudeStatus(t.Context(), false); err != nil {
		t.Fatalf("cached refresh: %v", err)
	}
	if got := probes.Load(); got != 1 {
		t.Fatalf("non-forced refresh ran %d capability probes, want 1", got)
	}
	if _, err := drv.RefreshClaudeStatus(t.Context(), true); err != nil {
		t.Fatalf("forced refresh: %v", err)
	}
	if got := probes.Load(); got != 2 {
		t.Fatalf("forced refresh ran %d capability probes, want 2", got)
	}
	calls, err := os.ReadFile(filepath.Join(svc.StateDir(), "claude.calls"))
	if err != nil || string(calls) != "--version\n" {
		t.Fatalf("version calls = %q, %v, want one --version launch", calls, err)
	}
}

func TestClaudeStatusRefreshCancelsWhenLastCallerLeaves(t *testing.T) {
	var probes atomic.Int32
	firstStarted := make(chan struct{})
	firstCanceled := make(chan struct{})
	releaseFirst := make(chan struct{})
	defer close(releaseFirst)
	_, drv := newClaudeRefreshTestService(t, `printf '%s\n' '2.1.329 (Claude Code)'`,
		func(ctx context.Context, _, _ string, _ []string) (agentproto.ClaudeCapabilitiesProbe, error) {
			if probes.Add(1) == 1 {
				close(firstStarted)
				<-ctx.Done()
				close(firstCanceled)
				<-releaseFirst
				return agentproto.ClaudeCapabilitiesProbe{}, ctx.Err()
			}
			return agentproto.ClaudeCapabilitiesProbe{Email: "retry@example.test", SubscriptionType: "pro"}, nil
		}, Options{})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstDone := make(chan error, 1)
	go func() {
		_, err := drv.RefreshClaudeStatus(ctx, true)
		firstDone <- err
	}()
	waitClaudeRefreshTest(t, firstStarted)
	cancel()
	if err := waitClaudeRefreshTest(t, firstDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller returned %v", err)
	}
	waitClaudeRefreshTest(t, firstCanceled)

	retryCtx, cancelRetry := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelRetry()
	status, err := drv.RefreshClaudeStatus(retryCtx, true)
	if err != nil || status.Email != "retry@example.test" || probes.Load() != 2 {
		t.Fatalf("retry returned status %+v, error %v, after %d probes", status, err, probes.Load())
	}
}

func TestClaudeStatusRefreshDoesNotCacheOldConfig(t *testing.T) {
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	defer close(releaseOld)
	_, drv := newClaudeRefreshTestService(t, `printf '%s\n' '2.1.329 (Claude Code)'`,
		func(_ context.Context, _, _ string, env []string) (agentproto.ClaudeCapabilitiesProbe, error) {
			email := "new@example.test"
			for _, variable := range env {
				if variable == "KONG_TEST_CLAUDE_ACCOUNT=old" {
					close(oldStarted)
					<-releaseOld
					email = "old@example.test"
				}
			}
			return agentproto.ClaudeCapabilitiesProbe{Email: email, SubscriptionType: "pro"}, nil
		}, Options{})
	drv.rt.mu.Lock()
	drv.rt.cfg = normalizeClaudeConfig(agentproto.ClaudeConfig{Env: map[string]string{"KONG_TEST_CLAUDE_ACCOUNT": "old"}})
	drv.rt.mu.Unlock()
	oldDone := make(chan error, 1)
	go func() {
		_, err := drv.RefreshClaudeStatus(t.Context(), true)
		oldDone <- err
	}()
	waitClaudeRefreshTest(t, oldStarted)

	status, err := drv.ConfigureClaude(t.Context(), agentproto.ClaudeConfig{Env: map[string]string{"KONG_TEST_CLAUDE_ACCOUNT": "new"}})
	if err != nil || status.Email != "new@example.test" {
		t.Fatalf("new configuration status = %+v, %v", status, err)
	}
	select {
	case releaseOld <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("old probe did not return")
	}
	if err := waitClaudeRefreshTest(t, oldDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("old configuration refresh returned %v", err)
	}
	if status = drv.ClaudeStatus(t.Context()); status.Email != "new@example.test" {
		t.Fatalf("old probe overwrote the new configuration status: %+v", status)
	}
}

func TestClaudeStatusRefreshCoalescesColdVersionFailure(t *testing.T) {
	gateDir := t.TempDir()
	startedFlag := filepath.Join(gateDir, "started")
	releaseFlag := filepath.Join(gateDir, "release")
	svc, drv := newClaudeRefreshTestService(t, `printf '%s\n' "$1" >> "$0.calls"
: > "`+startedFlag+`"
while [ ! -f "`+releaseFlag+`" ]; do
  sleep 0.02
done
exit 1`,
		func(context.Context, string, string, []string) (agentproto.ClaudeCapabilitiesProbe, error) {
			return agentproto.ClaudeCapabilitiesProbe{}, errors.New("unexpected capability probe")
		}, Options{})

	type result struct {
		status agentproto.ClaudeStatus
		err    error
	}
	refresh := func(ctx context.Context, force bool) <-chan result {
		done := make(chan result, 1)
		go func() {
			status, err := drv.RefreshClaudeStatus(ctx, force)
			done <- result{status, err}
		}()
		return done
	}
	leader := claudeRefreshWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	waiter := claudeRefreshWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	first := refresh(leader, false)
	waitClaudeRefreshTest(t, leader.waiting)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedFlag); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	second := refresh(waiter, true)
	waitClaudeRefreshTest(t, waiter.waiting)
	if err := os.WriteFile(releaseFlag, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, done := range []<-chan result{first, second} {
		got := waitClaudeRefreshTest(t, done)
		if got.err != nil || got.status.Installed || got.status.Error == "" {
			t.Fatalf("refresh with invalid version returned %+v, %v", got.status, got.err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(svc.StateDir(), "claude.calls"))
	if err != nil || string(calls) != "--version\n" {
		t.Fatalf("version calls = %q, %v, want one --version launch", calls, err)
	}
}

func TestClaudeProbeClassificationModelsAndEffortCaps(t *testing.T) {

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

	probe := agentproto.ClaudeCapabilitiesProbe{
		Version:        "2.1.329",
		TokenSource:    "env",
		CustomEndpoint: "http://127.0.0.1:3425",
		Models: []agentproto.ModelOption{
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
	if authStatus != agentproto.ClaudeAuthStatusAuthenticated || !acct.SignedIn || acct.AuthMode != "customEndpoint" || !strings.Contains(acct.AccountLabel, "127.0.0.1:3425") {
		t.Fatalf("unexpected custom endpoint auth classification: status=%q acct=%+v", authStatus, acct)
	}

	bedrockStatus, bedrockAcct, _ := classifyClaudeAuth(agentproto.ClaudeCapabilitiesProbe{APIProvider: "bedrock"})
	if bedrockStatus != agentproto.ClaudeAuthStatusAuthenticated || !bedrockAcct.SignedIn || bedrockAcct.AuthMode != "bedrock" || bedrockAcct.AccountLabel != "Amazon Bedrock" {
		t.Fatalf("unexpected bedrock classification: status=%q acct=%+v", bedrockStatus, bedrockAcct)
	}

	merged := mergeClaudeModels(probe.Models, []string{"my-custom-model"}, probe.GlobalMaxEffort, probe.EffortCaps)
	var foundGateway, foundOpus, foundCustom bool
	for _, m := range merged {
		switch m.Model {
		case "custom-sonnet-gateway":
			foundGateway = true
			if got := m.EffortLabels["max"]; got != "Max (capped to High)" {
				t.Fatalf("expected global cap high to relabel max as 'Max (capped to High)', got %q (%+v)", got, m.EffortLabels)
			}
		case "claude-opus-4-6":
			foundOpus = true
			if got := m.EffortLabels["high"]; got != "High (capped to Medium)" {
				t.Fatalf("expected per-model cap medium to relabel high as 'High (capped to Medium)', got %q (%+v)", got, m.EffortLabels)
			}
			if got := m.EffortLabels["max"]; got != "Max (capped to Medium)" {
				t.Fatalf("expected per-model cap medium to relabel max as 'Max (capped to Medium)', got %q (%+v)", got, m.EffortLabels)
			}
		case "my-custom-model":
			foundCustom = true
		}
	}
	if !foundGateway || !foundOpus || !foundCustom {
		t.Fatalf("missing merged models: gateway=%v opus=%v custom=%v", foundGateway, foundOpus, foundCustom)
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

	if len(turns[0].Items) < 4 {
		t.Fatalf("expected >=4 items in turn 1, got %+v", turns[0].Items)
	}
	if turns[0].Items[0].Kind != "user" || turns[0].Items[1].Kind != "thought" || turns[0].Items[3].Kind != "assistant" {
		t.Fatalf("unexpected item ordering in turn 1: %+v", turns[0].Items)
	}
	if turns[0].StartedAtMs <= 0 || turns[0].CompletedAtMs <= turns[0].StartedAtMs || turns[0].DurationMs != turns[0].CompletedAtMs-turns[0].StartedAtMs {
		t.Fatalf("expected hydrated turn 1 duration from timestamps, got start=%d end=%d dur=%d", turns[0].StartedAtMs, turns[0].CompletedAtMs, turns[0].DurationMs)
	}
	if turns[0].Items[0].StartedAtMs != turns[0].StartedAtMs || turns[0].Items[1].StartedAtMs <= 0 {
		t.Fatalf("expected item StartedAtMs populated from transcript timestamps, got user=%d thought=%d", turns[0].Items[0].StartedAtMs, turns[0].Items[1].StartedAtMs)
	}
	if turns[0].Items[2].StartedAtMs <= 0 {
		t.Fatalf("expected tool StartedAtMs populated from tool_use, got %+v", turns[0].Items[2])
	}

	trCfgDir := t.TempDir()
	trSlug := filepath.Join(trCfgDir, "projects", "-tmp-demo")
	if err := os.MkdirAll(trSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	toolResJSONL := filepath.Join(trSlug, "tool-res-ts.jsonl")
	trLines := []map[string]any{
		{
			"type":      "user",
			"uuid":      "u-tr-1",
			"sessionId": "tool-res-ts",
			"cwd":       "/tmp/demo",
			"timestamp": "2026-11-20T10:00:00Z",
			"message":   map[string]any{"role": "user", "content": "Run tests"},
		},
		{
			"type":      "assistant",
			"uuid":      "a-tr-1",
			"sessionId": "tool-res-ts",
			"timestamp": "2026-11-20T10:00:02Z",
			"message": map[string]any{
				"role": "assistant",
				"content": []map[string]any{
					{"type": "tool_use", "id": "tu-bash", "name": "Bash", "input": map[string]any{"command": "go test ."}},
				},
			},
		},
		{
			"type":      "user",
			"uuid":      "u-tr-res",
			"sessionId": "tool-res-ts",
			"timestamp": "2026-11-20T10:00:07Z",
			"message": map[string]any{
				"role": "user",
				"content": []map[string]any{
					{"type": "tool_result", "tool_use_id": "tu-bash", "content": "ok"},
				},
			},
		},
		{
			"type":      "assistant",
			"uuid":      "a-tr-2",
			"sessionId": "tool-res-ts",
			"timestamp": "2026-11-20T10:00:10Z",
			"message": map[string]any{
				"role":    "assistant",
				"content": []map[string]any{{"type": "text", "text": "All green."}},
			},
		},
	}
	var trSB strings.Builder
	for _, ln := range trLines {
		raw, _ := json.Marshal(ln)
		trSB.Write(raw)
		trSB.WriteByte('\n')
	}
	if err := os.WriteFile(toolResJSONL, []byte(trSB.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	trTurns, _ := ReadClaudeTranscriptTurns(trCfgDir, "tool-res-ts")
	if len(trTurns) != 1 || trTurns[0].DurationMs != 10_000 {
		t.Fatalf("expected 10000ms turn duration from Claude JSONL, got %+v", trTurns)
	}
	if len(trTurns[0].Items) < 3 || trTurns[0].Items[1].DurationMs != 5_000 {
		t.Fatalf("expected 5000ms tool duration from tool_use -> tool_result, got %+v", trTurns[0].Items)
	}

	if at := ResolveClaudeResumeSessionAt(cfgDir, nativeID, 1); at != "a-1" {
		t.Fatalf("expected resume_session_at=a-1, got %q", at)
	}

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

	fakeBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho '2.1.329 (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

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
	var statusBroadcasts []agentproto.ClaudeStatus
	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	probeFn := func(_ context.Context, binPath, cfgDir string, _ []string) (agentproto.ClaudeCapabilitiesProbe, error) {
		probeCalls++
		return agentproto.ClaudeCapabilitiesProbe{
			Version:          "2.1.329",
			SubscriptionType: "max",
			Email:            "dev@example.com",
			SlashCommands:    []string{"/compact", "/clear", "/review"},
			FastModeState:    "enabled",
			Models: []agentproto.ModelOption{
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
	}
	drv := NewDriver(Options{
		Service:   svc,
		ProbeFunc: probeFn,
		OnStatusChanged: func(st agentproto.ClaudeStatus) {
			statusBroadcasts = append(statusBroadcasts, st)
		},
	})
	svc.RegisterDriver(drv)

	ctx := context.Background()
	st, err := drv.ConfigureClaude(ctx, agentproto.ClaudeConfig{ConfigDir: claudeCfgDir, CustomModels: []string{"claude-custom-1"}})
	if err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	if st.Config.ConfigDir != claudeCfgDir {
		t.Fatalf("expected ConfigDir %q, got %q", claudeCfgDir, st.Config.ConfigDir)
	}

	_, err = svc.ConfigureExternalCLIBinary(ctx, agentproto.EngineClaude, agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeCustom, CustomBinaryPath: fakeBin})
	if err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	refreshed, err := drv.RefreshClaudeStatus(ctx, true)
	if err != nil {
		t.Fatalf("RefreshClaudeStatus: %v", err)
	}
	if !refreshed.Installed || !refreshed.Account.SignedIn || !strings.Contains(refreshed.PlanLabel, "Max") || len(refreshed.Models) < 2 {
		t.Fatalf("unexpected refreshed ClaudeStatus: %+v", refreshed)
	}

	proj, _, err := svc.AddProject("Demo", projectDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	importedCount, snap, err := drv.SyncExternalClaudeThreads(ctx, proj.ID, false)
	if err != nil {
		t.Fatalf("SyncExternalClaudeThreads: %v", err)
	}
	if importedCount != 1 {
		t.Fatalf("expected 1 imported Claude session, got %d", importedCount)
	}
	var sess agentproto.Session
	for _, s := range snap.Sessions {
		if s.EffectiveEngine() == agentproto.EngineClaude && s.ProjectID == proj.ID {
			sess = s
			break
		}
	}
	if sess.ID == "" {
		t.Fatalf("imported Claude session not found in snapshot: %+v", snap.Sessions)
	}

	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 2 || hyd.Turns[0].Items[0].Text != "Hello from CLI" {
		t.Fatalf("unexpected hydrated turns: %+v", hyd.Turns)
	}

	rb, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if len(rb.Turns) != 1 {
		t.Fatalf("expected 1 turn after rollback, got %d", len(rb.Turns))
	}
	persisted := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	if persisted.ResumeSessionAt != "a1" {
		t.Fatalf("expected ResumeSessionAt=a1 after rollback, got %+v", persisted)
	}

	forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.EffectiveEngine() != agentproto.EngineClaude || forked.ID == sess.ID {
		t.Fatalf("unexpected forked session: %+v", forked)
	}

	if probeCalls == 0 || len(statusBroadcasts) == 0 {
		t.Fatalf("expected probeCalls>0 and statusBroadcasts>0, got probe=%d broadcasts=%d", probeCalls, len(statusBroadcasts))
	}
}

type claudeForkTestDriver struct {
	*Driver
	openMu   sync.Mutex
	opened   []agentsvc.ProviderSessionConfig
	nextSeq  int
	liveSess *claudeForkTestSession
}

func (d *claudeForkTestDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	d.openMu.Lock()
	d.opened = append(d.opened, cfg)
	threadID := agentsvc.FirstNonEmptyString(cfg.ResumeNativeThreadID, "claude-thread")
	if cfg.ForkFromNativeThreadID != "" {
		d.nextSeq++
		threadID = fmt.Sprintf("claude-forked-%d", d.nextSeq)
	}
	sess := &claudeForkTestSession{
		cfg:       cfg,
		thread:    threadID,
		alive:     true,
		bgRunning: true,
	}
	if cfg.ForkFromNativeThreadID == "" && d.liveSess == nil {
		d.liveSess = sess
	}
	d.openMu.Unlock()
	return sess, nil
}

type claudeForkTestSession struct {
	cfg       agentsvc.ProviderSessionConfig
	thread    string
	alive     bool
	bgRunning bool
}

func (s *claudeForkTestSession) Driver() string             { return agentproto.DriverClaude }
func (s *claudeForkTestSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *claudeForkTestSession) ServerID() string           { return s.cfg.ServerID }
func (s *claudeForkTestSession) NativeThreadID() string     { return s.thread }
func (s *claudeForkTestSession) Cwd() string                { return s.cfg.Cwd }
func (s *claudeForkTestSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *claudeForkTestSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *claudeForkTestSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *claudeForkTestSession) Alive() bool                { return s.alive }
func (s *claudeForkTestSession) AttachMCP(context.Context, string, string) error {
	return nil
}
func (s *claudeForkTestSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *claudeForkTestSession) InterruptTurn(context.Context, string) error { return nil }
func (s *claudeForkTestSession) SteerTurn(context.Context, agentsvc.ProviderTurnRequest) (string, bool, error) {
	return "", false, nil
}
func (s *claudeForkTestSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}
func (s *claudeForkTestSession) StartTurn(_ context.Context, _ agentsvc.ProviderTurnRequest) (string, error) {
	turnID := "turn-3"
	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.thread,
			TurnID:    turnID,
			Status:    "running",
		})
	}
	return turnID, nil
}
func (s *claudeForkTestSession) Close() error {
	s.alive = false
	return nil
}
func (s *claudeForkTestSession) HasRunningBackgroundTasks() bool {
	return s.bgRunning
}

func TestReadClaudeTranscriptTurnsPlans(t *testing.T) {
	cfgDir := writeClaudeTranscriptForTest(t, "sess-plans",
		`{"type":"user","uuid":"u1","cwd":"/tmp/repo","message":{"role":"user","content":"Plan and track"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"role":"assistant","content":[`+
			`{"type":"tool_use","id":"tu-todo","name":"TodoWrite","input":{"todos":[{"content":"Audit","status":"completed"},{"content":"Patch","status":"in_progress"},{"content":"Verify","status":"pending"},{"content":"Drop","status":"cancelled"}]}},`+
			`{"type":"tool_use","id":"tu-tc","name":"TaskCreate","input":{"subject":"Internal task"}},`+
			`{"type":"tool_use","id":"tu-exit","name":"ExitPlanMode","input":{"plan":"# Migration Plan\n\n1. Update schema"}}`+
			`]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"a1","message":{"role":"user","content":[`+
			`{"type":"tool_result","tool_use_id":"tu-todo","content":"ok"},`+
			`{"type":"tool_result","tool_use_id":"tu-exit","is_error":true,"content":"Waiting for user approval"}`+
			`]}}`,
	)

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, "sess-plans")
	if len(turns) != 1 {
		t.Fatalf("expected 1 turn, got %+v", turns)
	}
	var todoItem, exitItem *agentproto.TurnItem
	for i := range turns[0].Items {
		it := &turns[0].Items[i]
		if it.Kind == "mcp_tool" {
			t.Fatalf("unexpected raw mcp_tool item for TodoWrite/TaskCreate/ExitPlanMode: %+v", *it)
		}
		switch it.ID {
		case "tu-todo":
			todoItem = it
		case "tu-exit":
			exitItem = it
		}
	}
	if todoItem == nil || todoItem.Kind != "plan" || todoItem.Source != "checklist" || todoItem.Status != "completed" {
		t.Fatalf("unexpected TodoWrite item: %+v", todoItem)
	}
	if !strings.Contains(todoItem.Text, "- [x] Audit") || !strings.Contains(todoItem.Text, "- [-] Patch") || !strings.Contains(todoItem.Text, "- [ ] Verify") || strings.Contains(todoItem.Text, "Drop") {
		t.Fatalf("unexpected TodoWrite markdown: %q", todoItem.Text)
	}
	if exitItem == nil || exitItem.Kind != "plan" || exitItem.Source != "proposed" || exitItem.Status != "completed" || !exitItem.HasDetail {
		t.Fatalf("unexpected ExitPlanMode item (must stay completed despite tool_result is_error): %+v", exitItem)
	}
}

func writeClaudeTranscriptForTest(t *testing.T, sessionID string, lines ...string) string {
	t.Helper()
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projDir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgDir
}

func TestClaudeRewindFallsBackToPortableDigestWhenTranscriptMissing(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	defer drv.Close()

	proj, _, err := svc.AddProject("ClaudeFallback", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	now := time.Now().UnixMilli()
	sess, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-missing-transcript", now)
		st.AwaitingInput = true
		st.TurnStartedAt = &now
		st.PendingHandoff = &agentproto.PendingHandoffState{FromEngine: agentproto.EngineCodex, ToEngine: agentproto.EngineClaude}
		st.MessageCount = 2
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-missing-transcript",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "claude-turn-1",
				Status:      "completed",
				StartedAtMs: now - 2000,
				Items: []agentproto.TurnItem{
					{ID: "u1", Kind: "user", Text: "First request"},
					{ID: "a1", Kind: "assistant", Text: "First response"},
				},
			},
			{
				TurnID:      "claude-turn-2",
				Status:      "completed",
				StartedAtMs: now - 1000,
				Items: []agentproto.TurnItem{
					{ID: "u2", Kind: "user", Text: "Second request"},
					{ID: "a2", Kind: "assistant", Text: "Second response"},
				},
			},
		},
	})
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "goal",
		EventKind:    "goal_set",
		Title:        "drop-claude-turn2-card",
		TargetTurnID: "claude-turn-2",
		CreatedAtMs:  now - 900,
	})

	hyd, err := svc.RevertSession(context.Background(), sess.ID, "claude-turn-2")
	if err != nil {
		t.Fatalf("RevertSession: %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != "claude-turn-1" {
		t.Fatalf("expected [claude-turn-1] after revert, got %+v", hyd.Turns)
	}
	if hyd.Session.ActiveNativeThreadID() != "" {
		t.Fatalf("expected native Claude thread binding cleared when transcript is missing, got %q", hyd.Session.ActiveNativeThreadID())
	}
	if hyd.Session.SideChat == nil || !strings.Contains(hyd.Session.SideChat.ContextDigest, "rewind_history") {
		t.Fatalf("expected portable rewind_history ContextDigest populated, got %+v", hyd.Session.SideChat)
	}
	if hyd.Session.AwaitingInput || hyd.Session.PendingHandoff != nil || hyd.Session.TurnStartedAt != nil || hyd.Session.MessageCount != 1 {
		t.Fatalf("unexpected post-rewind session metadata: %+v", hyd.Session)
	}
	persisted := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	if persisted.ThreadID != "" || len(persisted.Turns) != 1 {
		t.Fatalf("expected persisted Claude thread cleared and 1 turn kept, got %+v", persisted)
	}
	for _, it := range hyd.Turns[0].Items {
		if strings.Contains(it.Text, "drop-claude-turn2-card") {
			t.Fatalf("expected dropped turn scheduler card pruned from hydrated turn: %+v", it)
		}
	}
	evMu.Lock()
	var sawReverted bool
	for _, ev := range events {
		if ev.Type == "thread_reverted" && ev.SessionID == sess.ID {
			sawReverted = true
			break
		}
	}
	evMu.Unlock()
	if !sawReverted {
		t.Fatalf("expected thread_reverted event emitted on Claude rewind")
	}
}

// --- Deferred Claude fork runtime ---

type claudeForkRuntime struct {
	svc    *agentsvc.Service
	cfgDir string
	proj   agentproto.Project
	events func() []agentproto.SessionEvent
}

func newClaudeForkRuntime(t *testing.T, fake *fakeClaudeCLI) claudeForkRuntime {
	t.Helper()
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "claude-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := NewDriver(Options{
		Service:          svc,
		ExecutablePath:   "/fake/claude",
		DefaultConfigDir: cfgDir,
		BaseEnv:          []string{"PATH=/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + cfgDir},
		ProcessFactory:   fake.factory,
	})
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("ForkDemo", tmp)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return claudeForkRuntime{
		svc:    svc,
		cfgDir: cfgDir,
		proj:   proj,
		events: func() []agentproto.SessionEvent {
			evMu.Lock()
			defer evMu.Unlock()
			return append([]agentproto.SessionEvent(nil), events...)
		},
	}
}

// writeClaudeTurnTranscript writes a native transcript with one user/assistant pair per turn,
// chained by parentUuid, so each turn's last chain entry is the assistant UUID.
func writeClaudeTurnTranscript(t *testing.T, cfgDir, sessionID string, turns ...[2]string) {
	t.Helper()
	marshal := func(v map[string]any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var lines []string
	prev := ""
	for i, turn := range turns {
		user := map[string]any{
			"type":      "user",
			"uuid":      turn[0],
			"sessionId": sessionID,
			"cwd":       "/tmp/repo",
			"message":   map[string]any{"role": "user", "content": fmt.Sprintf("Question %d", i+1)},
		}
		if prev != "" {
			user["parentUuid"] = prev
		}
		lines = append(lines,
			marshal(user),
			marshal(map[string]any{
				"type":       "assistant",
				"uuid":       turn[1],
				"parentUuid": turn[0],
				"sessionId":  sessionID,
				"message": map[string]any{
					"role":    "assistant",
					"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("Answer %d", i+1)}},
				},
			}),
		)
		prev = turn[1]
	}
	projDir := filepath.Join(cfgDir, "projects", "-tmp-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, sessionID+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// seedClaudeNativeSession creates a Claude session bound to nativeID whose local history holds
// one turn per user/assistant UUID pair.
func seedClaudeNativeSession(t *testing.T, rt claudeForkRuntime, nativeID string, turns ...[2]string) agentproto.Session {
	t.Helper()
	sess, _, err := rt.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: rt.proj.ID,
		Title:     "Claude " + nativeID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	now := time.Now().UnixMilli()
	hist := agentsvc.PersistedSessionHistory{SessionID: sess.ID, ThreadID: nativeID}
	for i, turn := range turns {
		hist.Turns = append(hist.Turns, agentproto.HydrateTurn{
			TurnID:      turn[0],
			Status:      "completed",
			StartedAtMs: now - int64(len(turns)-i)*1000,
			Items: []agentproto.TurnItem{
				{ID: turn[0] + "-user", Kind: "user", Text: fmt.Sprintf("Question %d", i+1)},
				{ID: turn[1] + "-assistant", Kind: "assistant", Text: fmt.Sprintf("Answer %d", i+1)},
			},
		})
	}
	sess, _, err = rt.svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", nativeID, now)
		st.MessageCount = len(hist.Turns)
	})
	if err != nil {
		t.Fatalf("UpdateSessionWithIndex: %v", err)
	}
	rt.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)
	return sess
}

func runClaudeRuntimeTurn(t *testing.T, rt claudeForkRuntime, sessionID, prompt string) {
	t.Helper()
	_, turnID, err := rt.svc.StartTurnWithOptions(context.Background(), sessionID, prompt, agentproto.TurnOptions{
		Engine: agentproto.EngineClaude,
		Model:  "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatalf("StartTurnWithOptions(%q): %v", prompt, err)
	}
	waitForCondition(t, 5*time.Second, "Claude turn "+turnID+" to settle", func() bool {
		latest, _, ok := rt.svc.FindSessionByID(sessionID)
		return ok && latest.Status != "running"
	})
}

func fakeSpawnArgs(fake *fakeClaudeCLI) [][]string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	out := make([][]string, 0, len(fake.spawns))
	for _, spec := range fake.spawns {
		out = append(out, append([]string(nil), spec.Args...))
	}
	return out
}

func fakeLastUserText(fake *fakeClaudeCLI) string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.userMessages) == 0 {
		return ""
	}
	message, _ := fake.userMessages[len(fake.userMessages)-1]["message"].(map[string]any)
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		var sb strings.Builder
		for _, block := range content {
			if m, ok := block.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					sb.WriteString(text)
				}
			}
		}
		return sb.String()
	}
	return ""
}

func (f *fakeClaudeCLI) rejectConversation(nativeID string) {
	f.mu.Lock()
	if f.missingConversations == nil {
		f.missingConversations = make(map[string]bool)
	}
	f.missingConversations[nativeID] = true
	f.mu.Unlock()
}

func claudeForkHist(t *testing.T, rt claudeForkRuntime, sessionID string) agentsvc.PersistedSessionHistory {
	t.Helper()
	return rt.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID)
}

func latestClaudeSession(t *testing.T, rt claudeForkRuntime, sessionID string) agentproto.Session {
	t.Helper()
	sess, _, ok := rt.svc.FindSessionByID(sessionID)
	if !ok {
		t.Fatalf("session %s not found", sessionID)
	}
	return sess
}

func TestClaudeForkDefersNativeForkUntilFirstTurn(t *testing.T) {
	fake := &fakeClaudeCLI{}
	rt := newClaudeForkRuntime(t, fake)
	writeClaudeTurnTranscript(t, rt.cfgDir, "parent-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	parent := seedClaudeNativeSession(t, rt, "parent-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	ctx := context.Background()

	forked, _, err := rt.svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: parent.ID})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if got := len(fakeSpawnArgs(fake)); got != 0 {
		t.Fatalf("fork spawned %d Claude process(es); the native fork must wait for the forked session's first message", got)
	}
	if forked.ActiveNativeThreadID() != "" {
		t.Fatalf("fork must not bind a native thread before its first message, got %q", forked.ActiveNativeThreadID())
	}
	forkHist := claudeForkHist(t, rt, forked.ID)
	if forkHist.PendingNativeFork == nil || forkHist.PendingNativeFork.ParentThreadID != "parent-native" || forkHist.PendingNativeFork.InheritedTurns != 2 || len(forkHist.Turns) != 2 {
		t.Fatalf("unexpected deferred fork state: %+v", forkHist)
	}

	// A fork of the still-unmaterialized fork branches from the same parent for its kept prefix.
	nested, _, err := rt.svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: forked.ID, LastTurnID: "u1"})
	if err != nil {
		t.Fatalf("ForkSession(nested): %v", err)
	}
	nestedHist := claudeForkHist(t, rt, nested.ID)
	if nestedHist.PendingNativeFork == nil || nestedHist.PendingNativeFork.ParentThreadID != "parent-native" || nestedHist.PendingNativeFork.InheritedTurns != 1 || len(nestedHist.Turns) != 1 {
		t.Fatalf("unexpected nested deferred fork state: %+v", nestedHist)
	}

	runClaudeRuntimeTurn(t, rt, forked.ID, "Continue from the fork")
	spawns := fakeSpawnArgs(fake)
	if len(spawns) != 1 {
		t.Fatalf("expected the forked session's first turn to spawn exactly one process, got %d", len(spawns))
	}
	if !slices.Contains(spawns[0], "--fork-session") || flagValue(spawns[0], "--resume") != "parent-native" || flagValue(spawns[0], "--resume-session-at") != "a2" {
		t.Fatalf("first turn must fork natively from the parent at the inherited head, got args %v", spawns[0])
	}
	forkedNative := latestClaudeSession(t, rt, forked.ID).ActiveNativeThreadID()
	if forkedNative == "" || forkedNative == "parent-native" {
		t.Fatalf("expected the forked session bound to its own native thread, got %q", forkedNative)
	}
	forkHist = claudeForkHist(t, rt, forked.ID)
	if forkHist.ForkHeadUUID != "a2" || len(forkHist.Turns) != 3 {
		t.Fatalf("expected fork anchor a2 and 3 persisted turns after the first turn, got %+v", forkHist)
	}
	if text := fakeLastUserText(fake); !strings.Contains(text, "Continue from the fork") || strings.Contains(text, "Context handoff") {
		t.Fatalf("a native fork must carry context natively, without an inline summary: %q", text)
	}

	// Claude persists the forked transcript on that first message. Reopening afterwards resumes it
	// as an ordinary thread and retires the deferred fork.
	writeClaudeTurnTranscript(t, rt.cfgDir, forkedNative, [2]string{"u1", "a1"}, [2]string{"u2", "a2"}, [2]string{"u3", "a3"})
	if _, err := rt.svc.RollbackSession(ctx, forked.ID, 1); err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	runClaudeRuntimeTurn(t, rt, forked.ID, "After rewind")
	spawns = fakeSpawnArgs(fake)
	reopen := spawns[len(spawns)-1]
	if slices.Contains(reopen, "--fork-session") || flagValue(reopen, "--resume") != forkedNative || flagValue(reopen, "--resume-session-at") != "a2" {
		t.Fatalf("expected a plain resume of the forked thread at the rewind anchor, got args %v", reopen)
	}
	if forkHist = claudeForkHist(t, rt, forked.ID); forkHist.PendingNativeFork != nil {
		t.Fatalf("deferred fork must be retired once its native thread is bound, got %+v", forkHist.PendingNativeFork)
	}
}

func TestClaudeRewindBeforeDeferredForkKeepsAnchorAligned(t *testing.T) {
	fake := &fakeClaudeCLI{}
	rt := newClaudeForkRuntime(t, fake)
	writeClaudeTurnTranscript(t, rt.cfgDir, "parent-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	parent := seedClaudeNativeSession(t, rt, "parent-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	ctx := context.Background()

	forked, _, err := rt.svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: parent.ID})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if _, err := rt.svc.RollbackSession(ctx, forked.ID, 1); err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	rewound := latestClaudeSession(t, rt, forked.ID)
	if rewound.SideChat != nil && strings.TrimSpace(rewound.SideChat.ContextDigest) != "" {
		t.Fatalf("rewinding an unmaterialized fork must not replace the native fork with a text digest: %+v", rewound.SideChat)
	}
	forkHist := claudeForkHist(t, rt, forked.ID)
	if forkHist.PendingNativeFork == nil || forkHist.PendingNativeFork.InheritedTurns != 2 || len(forkHist.Turns) != 1 {
		t.Fatalf("expected the deferred fork to survive the rewind with 1 kept turn, got %+v", forkHist)
	}

	runClaudeRuntimeTurn(t, rt, forked.ID, "Continue from turn one")
	spawns := fakeSpawnArgs(fake)
	if len(spawns) != 1 || !slices.Contains(spawns[0], "--fork-session") || flagValue(spawns[0], "--resume") != "parent-native" || flagValue(spawns[0], "--resume-session-at") != "a1" {
		t.Fatalf("expected the fork anchored at the kept turn a1, got spawns %v", spawns)
	}
	if text := fakeLastUserText(fake); strings.Contains(text, "Context handoff") {
		t.Fatalf("a deferred fork must not add an inline summary: %q", text)
	}
	if forkHist = claudeForkHist(t, rt, forked.ID); forkHist.ForkHeadUUID != "a1" {
		t.Fatalf("expected fork anchor a1, got %q", forkHist.ForkHeadUUID)
	}

	// Rewinding every inherited turn retires the deferred fork: the session then starts fresh.
	cleared, _, err := rt.svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: parent.ID})
	if err != nil {
		t.Fatalf("ForkSession(cleared): %v", err)
	}
	if _, err := rt.svc.RollbackSession(ctx, cleared.ID, 2); err != nil {
		t.Fatalf("RollbackSession(cleared): %v", err)
	}
	runClaudeRuntimeTurn(t, rt, cleared.ID, "Start over")
	spawns = fakeSpawnArgs(fake)
	last := spawns[len(spawns)-1]
	if flagValue(last, "--resume") != "" || slices.Contains(last, "--fork-session") {
		t.Fatalf("expected a fresh conversation after every inherited turn was rewound, got args %v", last)
	}
	if clearedHist := claudeForkHist(t, rt, cleared.ID); clearedHist.PendingNativeFork != nil {
		t.Fatalf("expected the deferred fork retired, got %+v", clearedHist.PendingNativeFork)
	}
}

func TestClaudeDanglingForkRepairsFromParentBeforeFirstTurn(t *testing.T) {
	fake := &fakeClaudeCLI{}
	fake.rejectConversation("dangling-fork")
	rt := newClaudeForkRuntime(t, fake)
	writeClaudeTurnTranscript(t, rt.cfgDir, "parent-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	parent := seedClaudeNativeSession(t, rt, "parent-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})

	// Reproduce the legacy state: a thread ID Claude never wrote, bound to a fork whose local
	// history is entirely inherited from its parent.
	legacy, _, err := rt.svc.CreateForkedSession(parent, "dangling-fork", "Legacy fork", "claude-sonnet-4-6", "", agentproto.RuntimeModeFullAccess, false)
	if err != nil {
		t.Fatalf("CreateForkedSession: %v", err)
	}
	parentHist := claudeForkHist(t, rt, parent.ID)
	rt.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, legacy.ID, agentsvc.PersistedSessionHistory{
		SessionID: legacy.ID,
		ThreadID:  "dangling-fork",
		Turns:     parentHist.Turns,
	})
	if _, _, err := rt.svc.UpdateSessionWithIndex(legacy.ID, func(st *agentproto.Session) { st.MessageCount = len(parentHist.Turns) }); err != nil {
		t.Fatalf("UpdateSessionWithIndex: %v", err)
	}

	runClaudeRuntimeTurn(t, rt, legacy.ID, "Continue the legacy fork")
	spawns := fakeSpawnArgs(fake)
	if len(spawns) != 1 {
		t.Fatalf("expected one process for the repaired fork, got %d: %v", len(spawns), spawns)
	}
	if !slices.Contains(spawns[0], "--fork-session") || flagValue(spawns[0], "--resume") != "parent-native" || flagValue(spawns[0], "--resume-session-at") != "a2" {
		t.Fatalf("expected the dangling fork to be rebuilt from the parent, got args %v", spawns[0])
	}
	repaired := latestClaudeSession(t, rt, legacy.ID)
	if repaired.HasNativeThreadID("dangling-fork") || repaired.ActiveNativeThreadID() == "" || repaired.ActiveNativeThreadID() == "parent-native" {
		t.Fatalf("expected the dangling binding replaced by the forked thread, got %+v", repaired.ProviderThreads)
	}
	if text := fakeLastUserText(fake); !strings.Contains(text, "Continue the legacy fork") || strings.Contains(text, "Context handoff") {
		t.Fatalf("a repaired fork must carry context natively, without an inline summary: %q", text)
	}
	for _, ev := range rt.events() {
		if ev.Type == "warning" && strings.Contains(ev.Text, "could not find this conversation's transcript") {
			t.Fatalf("a repaired fork must not report a missing transcript: %q", ev.Text)
		}
	}
}

func TestClaudeMissingTranscriptFallsBackToFreshConversationWithSummary(t *testing.T) {
	fake := &fakeClaudeCLI{}
	fake.rejectConversation("vanished-native")
	rt := newClaudeForkRuntime(t, fake)
	vanished := seedClaudeNativeSession(t, rt, "vanished-native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})

	runClaudeRuntimeTurn(t, rt, vanished.ID, "Keep going")
	spawns := fakeSpawnArgs(fake)
	if len(spawns) != 2 || flagValue(spawns[0], "--resume") != "vanished-native" {
		t.Fatalf("expected a rejected resume followed by a fresh process, got %v", spawns)
	}
	if flagValue(spawns[1], "--resume") != "" || slices.Contains(spawns[1], "--fork-session") {
		t.Fatalf("expected the fallback to start a fresh conversation, got args %v", spawns[1])
	}
	text := fakeLastUserText(fake)
	if !strings.HasPrefix(text, "Context handoff (full_thread_summary):") || !strings.Contains(text, "Question 1") || !strings.HasSuffix(text, agentproto.ConversationContextSeparator+"Keep going") {
		t.Fatalf("expected the local history summary carried in front of the user message, got %q", text)
	}
	if fresh := latestClaudeSession(t, rt, vanished.ID).ActiveNativeThreadID(); fresh == "" || fresh == "vanished-native" {
		t.Fatalf("expected the session rebound to the fresh conversation, got %q", fresh)
	}
	sawWarning := false
	for _, ev := range rt.events() {
		if ev.Type == "warning" && strings.Contains(ev.Text, "could not find this conversation's transcript") && strings.Contains(ev.Text, "summary of the earlier history") {
			sawWarning = true
		}
	}
	if !sawWarning {
		t.Fatalf("expected a warning event explaining the fallback, got %+v", rt.events())
	}
	// The summary is delivered exactly once.
	runClaudeRuntimeTurn(t, rt, vanished.ID, "Next message")
	if text := fakeLastUserText(fake); text != "Next message" {
		t.Fatalf("expected the second message without a summary prefix, got %q", text)
	}

	// A deferred fork whose parent transcript disappears before its first turn takes the same
	// fallback instead of failing the turn.
	writeClaudeTurnTranscript(t, rt.cfgDir, "doomed-parent", [2]string{"d1", "b1"}, [2]string{"d2", "b2"})
	doomed := seedClaudeNativeSession(t, rt, "doomed-parent", [2]string{"d1", "b1"}, [2]string{"d2", "b2"})
	forked, _, err := rt.svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{SessionID: doomed.ID})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if err := os.Remove(filepath.Join(rt.cfgDir, "projects", "-tmp-repo", "doomed-parent.jsonl")); err != nil {
		t.Fatal(err)
	}
	fake.rejectConversation("doomed-parent")

	runClaudeRuntimeTurn(t, rt, forked.ID, "Continue the doomed fork")
	spawns = fakeSpawnArgs(fake)
	if len(spawns) != 4 || !slices.Contains(spawns[2], "--fork-session") || flagValue(spawns[2], "--resume") != "doomed-parent" || flagValue(spawns[3], "--resume") != "" {
		t.Fatalf("expected a rejected fork followed by a fresh process, got %v", spawns)
	}
	text = fakeLastUserText(fake)
	if !strings.HasPrefix(text, "Context handoff (full_thread_summary):") || !strings.Contains(text, "Question 1") || !strings.HasSuffix(text, agentproto.ConversationContextSeparator+"Continue the doomed fork") {
		t.Fatalf("expected the inherited history summarized in front of the user message, got %q", text)
	}
	if forkHist := claudeForkHist(t, rt, forked.ID); forkHist.PendingNativeFork != nil || forkHist.ForkHeadUUID != "" {
		t.Fatalf("expected the deferred fork and its anchor retired by the fallback, got %+v", forkHist)
	}
}
