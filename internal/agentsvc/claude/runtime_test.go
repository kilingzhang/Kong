//go:build !ios && !android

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

	// 3. Bedrock classification.
	bedrockStatus, bedrockAcct, _ := classifyClaudeAuth(agentproto.ClaudeCapabilitiesProbe{APIProvider: "bedrock"})
	if bedrockStatus != agentproto.ClaudeAuthStatusAuthenticated || !bedrockAcct.SignedIn || bedrockAcct.AuthMode != "bedrock" || bedrockAcct.AccountLabel != "Amazon Bedrock" {
		t.Fatalf("unexpected bedrock classification: status=%q acct=%+v", bedrockStatus, bedrockAcct)
	}

	// 4. Merge models + effort capping (global cap + per-model cap + custom models).
	// Aligns with T3 Code capClaudeCatalogEffort: capped options stay valid and are relabeled
	// in EffortLabels ("Max (capped to High)") rather than removed.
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
	if turns[0].StartedAtMs <= 0 || turns[0].CompletedAtMs <= turns[0].StartedAtMs || turns[0].DurationMs != turns[0].CompletedAtMs-turns[0].StartedAtMs {
		t.Fatalf("expected hydrated turn 1 duration from timestamps, got start=%d end=%d dur=%d", turns[0].StartedAtMs, turns[0].CompletedAtMs, turns[0].DurationMs)
	}
	if turns[0].Items[0].StartedAtMs != turns[0].StartedAtMs || turns[0].Items[1].StartedAtMs <= 0 {
		t.Fatalf("expected item StartedAtMs populated from transcript timestamps, got user=%d thought=%d", turns[0].Items[0].StartedAtMs, turns[0].Items[1].StartedAtMs)
	}
	if turns[0].Items[2].StartedAtMs <= 0 {
		t.Fatalf("expected tool StartedAtMs populated from tool_use, got %+v", turns[0].Items[2])
	}

	// Verify tool_result populates tool CompletedAtMs and DurationMs and extends turn DurationMs.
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
	// Inject binary path via external CLI config override so ResolveClaudeBinaryPath finds fakeBin.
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

	// Add project and sync external Claude CLI threads.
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
	persisted := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	if persisted.ResumeSessionAt != "a1" {
		t.Fatalf("expected ResumeSessionAt=a1 after rollback, got %+v", persisted)
	}

	// ForkSession creates a forked Claude session.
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

func TestClaudeUsageProbeRateLimitEventAndModelRoutes(t *testing.T) {
	// 1. Bedrock & Vertex model routing extraction.
	var probe agentproto.ClaudeCapabilitiesProbe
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
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		OnRateLimitsUpdated: func(lim kongproto.ProviderAccountLimits) {
			if lim.Driver == kongproto.ProviderClaude && len(lim.Windows) > 0 {
				gotRateUpdates++
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)

	drv.HandleClaudeRateLimitEvent(json.RawMessage(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"five_hour","utilization":0.82,"resetsAt":1800000000}}`))
	if gotRateUpdates != 1 {
		t.Fatalf("expected 1 Claude rate limit update callback, got %d", gotRateUpdates)
	}

	// 4. ConfigureClaude clamps AutoCompactWindow and persists LaunchArgs + Env.
	st, err := drv.ConfigureClaude(context.Background(), agentproto.ClaudeConfig{
		AutoCompactWindow: 50_000, // below min 100k -> clamped to 100,000
		LaunchArgs:        "--chrome",
		Env:               map[string]string{"CLAUDE_CODE_ENABLE_TODO_TOOLS": "1"},
	})
	if err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	if st.Config.AutoCompactWindow != agentproto.ClaudeAutoCompactWindowMin || st.Config.LaunchArgs != "--chrome" || st.Config.Env["CLAUDE_CODE_ENABLE_TODO_TOOLS"] != "1" {
		t.Fatalf("unexpected normalized ClaudeConfig: %+v", st.Config)
	}

	// 5. Auto title generation for Claude sessions (Gap 1) & idle compaction timer lifecycle (Gap 5).
	fakeTitleBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fakeTitleBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '2.1.329 (Claude Code)'; exit 0; fi\necho '{\"result\":\"WebSocket Reconnect Backoff\",\"is_error\":false}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfigureExternalCLIBinary(context.Background(), agentproto.EngineClaude, agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeCustom, CustomBinaryPath: fakeTitleBin}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("TitleProj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.Title = "Placeholder"
		st.TitleAuto = true
	}); err != nil {
		t.Fatal(err)
	}
	sess, _, _ = svc.FindSession(sess.ID)
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID: sess.ID,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-1",
			Items: []agentproto.TurnItem{
				{ID: "u1", Kind: "user", Text: "Refactor WebSocket reconnect backoff"},
				{ID: "a1", Kind: "assistant", Text: "Done."},
			},
		}},
		TokenUsage: &agentproto.TokenUsageSnapshot{LastInputTokens: 250_000},
	})
	if _, _, err := svc.RegenerateSessionTitle(context.Background(), sess.ID); err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	cur, _, _ := svc.FindSession(sess.ID)
	if cur.Title == "Placeholder" || cur.TitlePending {
		t.Fatalf("expected auto-generated Claude session title, got title=%q pending=%v", cur.Title, cur.TitlePending)
	}

	// Idle compaction timer arms only when IdleCompactionMode == before_expiry and tokens >= 200K.
	_, _ = drv.ConfigureClaude(context.Background(), agentproto.ClaudeConfig{IdleCompactionMode: agentproto.ClaudeIdleCompactionBeforeExpiry})
	drv.scheduleClaudeIdleCompactionTimer(sess.ID)
	drv.rt.mu.Lock()
	armed := drv.rt.idleCompactTimers[sess.ID] != nil
	drv.rt.mu.Unlock()
	if !armed {
		t.Fatal("expected idle compaction timer to arm for >=200K Claude session in before_expiry mode")
	}
	drv.cancelClaudeIdleCompactionTimer(sess.ID)
	drv.rt.mu.Lock()
	stillArmed := drv.rt.idleCompactTimers[sess.ID] != nil
	drv.rt.mu.Unlock()
	if stillArmed {
		t.Fatal("expected cancelClaudeIdleCompactionTimer to clear timer")
	}

	// Clearing context (/clear -> LastTurnTotalTokens=0, LastInputTokens=0) must NOT trigger idle compaction
	// even if cumulative session InputTokens exceeds 200K.
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID:  sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{InputTokens: 500_000, TotalTokens: 500_000},
	})
	drv.scheduleClaudeIdleCompactionTimer(sess.ID)
	drv.rt.mu.Lock()
	armedAfterClear := drv.rt.idleCompactTimers[sess.ID] != nil
	drv.rt.mu.Unlock()
	if armedAfterClear {
		t.Fatal("expected idle compaction timer NOT to arm after /clear when current context tokens == 0")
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
	if msg := FormatClaudeVersionUpgradeMessage("2.0.50"); !strings.Contains(msg, "v2.1.280+") {
		t.Fatalf("unexpected upgrade advisory message: %q", msg)
	}
	if reqsNew := ResolveClaudeUpdateRequiredModels("2.1.330"); len(reqsNew) != 0 {
		t.Fatalf("expected no upgrade-required models for 2.1.330, got %+v", reqsNew)
	}

	var ultraProbe agentproto.ClaudeCapabilitiesProbe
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
	if !ultraProbe.Models[0].SupportsUltracodeMode() {
		t.Fatalf("expected orthogonal SupportsUltracodeMode() == true, got %+v", ultraProbe.Models[0])
	}

	// 2. Unix env -C trampoline wraps cwd when available.
	cwd := t.TempDir()
	cmdName, cmdArgs, usedTrampoline := BuildEnvChdirTrampoline("/usr/local/bin/claude", []string{"--version"}, cwd)
	if usedTrampoline {
		if !strings.HasSuffix(cmdName, "/env") || len(cmdArgs) < 5 || cmdArgs[0] != "-C" || cmdArgs[1] != cwd || cmdArgs[2] != "--" || cmdArgs[3] != "/usr/local/bin/claude" {
			t.Fatalf("unexpected env -C trampoline: %q %v", cmdName, cmdArgs)
		}
	}

	// 3. Multi-instance account lifecycle (Upsert / Select / Resolve / Remove).
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)

	workBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workBase); err == nil && resolved != "" {
		workBase = resolved
	}
	workDir := filepath.Join(workBase, "claude-work")
	st, err := drv.UpsertClaudeInstance(context.Background(), agentproto.ClaudeAccountInstance{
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
	if got := drv.ResolveClaudeConfigDirForInstance("work"); got != workDir {
		t.Fatalf("expected work config dir %q, got %q", workDir, got)
	}
	if got := drv.ClaudeConfigForInstance("work"); got.Env["ANTHROPIC_BASE_URL"] != "https://gateway.example.com" {
		t.Fatalf("expected work env, got %+v", got.Env)
	}
	st, err = drv.SelectClaudeInstance(context.Background(), agentproto.DefaultClaudeInstanceID)
	if err != nil || st.Config.ActiveInstanceID != agentproto.DefaultClaudeInstanceID {
		t.Fatalf("SelectClaudeInstance(default): st=%+v err=%v", st.Config, err)
	}
	if _, err := drv.RemoveClaudeInstance(context.Background(), agentproto.DefaultClaudeInstanceID); err == nil {
		t.Fatal("expected error when attempting to remove default Claude instance")
	}
	st, err = drv.RemoveClaudeInstance(context.Background(), "work")
	if err != nil || len(st.Config.Instances) != 1 {
		t.Fatalf("RemoveClaudeInstance(work): st=%+v err=%v", st.Config, err)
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

func TestForkClaudeSessionWhileActivePreservesLiveSession(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	cfgDir := t.TempDir()
	projDir := t.TempDir()
	srcNativeID := "claude-live-busy-1"
	transcriptDir := filepath.Join(cfgDir, "projects", "test-proj")
	if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcriptLines := strings.Join([]string{
		`{"type":"user","uuid":"u1","parentUuid":"","sessionId":"` + srcNativeID + `","cwd":"` + projDir + `","message":{"role":"user","content":"Turn 1"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"` + srcNativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Reply 1"}]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"a1","sessionId":"` + srcNativeID + `","cwd":"` + projDir + `","message":{"role":"user","content":"Turn 2"}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","sessionId":"` + srcNativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Reply 2"}]}}`,
		// Simulate an in-progress Turn 3 with a pending tool_use block that has no tool_result yet.
		`{"type":"user","uuid":"u3","parentUuid":"a2","sessionId":"` + srcNativeID + `","cwd":"` + projDir + `","message":{"role":"user","content":"Turn 3 in progress"}}`,
		`{"type":"assistant","uuid":"a3-pending","parentUuid":"u3","sessionId":"` + srcNativeID + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"tool-3","name":"Bash","input":{"command":"sleep 60"}}]}}`,
	}, "\n") + "\n"
	transcriptPath := filepath.Join(transcriptDir, srcNativeID+".jsonl")
	if err := os.WriteFile(transcriptPath, []byte(transcriptLines), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	drv := &claudeForkTestDriver{Driver: NewDriver(Options{Service: svc})}
	svc.RegisterDriver(drv)
	if _, err := drv.ConfigureClaude(context.Background(), agentproto.ClaudeConfig{ConfigDir: cfgDir}); err != nil {
		t.Fatal(err)
	}

	proj, _, err := svc.AddProject("BusyProj", projDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Title:     "Busy Claude Session",
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err = svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.Status = "idle"
		st.SetActiveNativeThreadID(srcNativeID)
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  srcNativeID,
		Turns: []agentproto.HydrateTurn{
			{TurnID: "turn-1", Status: "completed", Items: []agentproto.TurnItem{{ID: "u1", Kind: "user", Text: "Turn 1"}, {ID: "a1", Kind: "assistant", Text: "Reply 1"}}},
			{TurnID: "turn-2", Status: "completed", Items: []agentproto.TurnItem{{ID: "u2", Kind: "user", Text: "Turn 2"}, {ID: "a2", Kind: "assistant", Text: "Reply 2"}}},
		},
	})

	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Turn 3 in progress", agentproto.TurnOptions{
		Engine: agentproto.EngineClaude,
	}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	liveSess := drv.liveSess
	if liveSess == nil {
		t.Fatal("expected liveSess to be opened")
	}

	// 1. Forking from an earlier completed turn while turn-3 + background task are active.
	forkedHist, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{
		SessionID:  sess.ID,
		LastTurnID: "turn-1",
	})
	if err != nil {
		t.Fatalf("ForkSession(LastTurnID=turn-1) while active failed: %v", err)
	}
	if !liveSess.Alive() {
		t.Fatal("expected live source Claude session to remain alive during fork")
	}
	if forkedHist.ActiveNativeThreadID() != "claude-forked-1" {
		t.Fatalf("expected forked native thread ID claude-forked-1, got %q", forkedHist.ActiveNativeThreadID())
	}
	if len(drv.opened) != 2 || drv.opened[1].ForkFromNativeThreadID != srcNativeID || drv.opened[1].ResumeAtTurnID != "a1" {
		t.Fatalf("unexpected OpenSession config for historical fork: %+v", drv.opened)
	}
	if hist := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, forkedHist.ID); len(hist.Turns) != 1 || hist.Turns[0].TurnID != "turn-1" {
		t.Fatalf("expected forked history to keep only turn-1, got %+v", hist.Turns)
	}

	// 2. Forking from head while turn-3 + background task are active anchors at last completed turn (a2), never a3-pending.
	forkedHead, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{
		SessionID: sess.ID,
	})
	if err != nil {
		t.Fatalf("ForkSession(head) while active failed: %v", err)
	}
	if !liveSess.Alive() {
		t.Fatal("expected live source Claude session to remain alive during head fork")
	}
	if len(drv.opened) != 3 || drv.opened[2].ResumeAtTurnID != "a2" {
		t.Fatalf("expected head fork while busy to anchor at a2, got %+v", drv.opened)
	}
	if forkedHead.PendingHandoff != nil {
		t.Fatalf("expected native fork without fallback handoff, got %+v", forkedHead.PendingHandoff)
	}

	// 3. When a turn is active but no transcript anchor is available, skip native fork and preserve context via PendingHandoff.
	if err := os.Remove(transcriptPath); err != nil {
		t.Fatal(err)
	}
	forkedFallback, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{
		SessionID: sess.ID,
	})
	if err != nil {
		t.Fatalf("ForkSession(fallback) while active failed: %v", err)
	}
	if !liveSess.Alive() {
		t.Fatal("expected live source Claude session to remain alive on fallback fork")
	}
	if len(drv.opened) != 3 {
		t.Fatalf("expected native fork to be skipped without completed-turn anchor while turn is active, got %d opens", len(drv.opened))
	}
	if forkedFallback.PendingHandoff == nil || forkedFallback.PendingHandoff.Strategy != "full_thread_summary" {
		t.Fatalf("expected PendingHandoff full_thread_summary fallback, got %+v", forkedFallback.PendingHandoff)
	}

	// 4. When turn is idle and only a background task is running, native fork still runs without closing liveSess.
	liveSess.cfg.OnEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sess.ID,
		ThreadID:  srcNativeID,
		TurnID:    "turn-3",
		Status:    "completed",
	})
	bgDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(bgDeadline) {
		if !svc.IsTurnActive(sess.ID) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	forkedBgOnly, _, err := svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{
		SessionID: sess.ID,
	})
	if err != nil {
		t.Fatalf("ForkSession(bg-only) failed: %v", err)
	}
	if !liveSess.Alive() {
		t.Fatal("expected live source Claude session to remain alive during background-only fork")
	}
	if len(drv.opened) != 4 || forkedBgOnly.ActiveNativeThreadID() != "claude-forked-3" {
		t.Fatalf("expected native fork on bg-only idle turn, opens=%d tid=%q", len(drv.opened), forkedBgOnly.ActiveNativeThreadID())
	}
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
