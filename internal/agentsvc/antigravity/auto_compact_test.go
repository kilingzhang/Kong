package antigravity

import (
	"context"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestAntigravityAutoCompactWindowEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "AGY_CLI_AUTO_COMPACT_OVERRIDE=900000", "HOME=/tmp"}

	set := applyAntigravityAutoCompactWindowEnv(base, 200000)
	if slices.Contains(set, "AGY_CLI_AUTO_COMPACT_OVERRIDE=900000") {
		t.Fatalf("inherited override must be replaced: %v", set)
	}
	if overrides := countEnvEntries(set, "AGY_CLI_AUTO_COMPACT_OVERRIDE=200000"); overrides != 1 || !slices.Contains(set, "HOME=/tmp") {
		t.Fatalf("expected exactly one override next to preserved env: %v (overrides=%d)", set, overrides)
	}
	if got := antigravityAutoCompactWindowFromEnv(set); got != 200000 {
		t.Fatalf("window read back = %d, want 200000", got)
	}

	cleared := applyAntigravityAutoCompactWindowEnv(base, 0)
	for _, kv := range cleared {
		if strings.HasPrefix(strings.ToUpper(kv), agentproto.AntigravityAutoCompactEnvKey) {
			t.Fatalf("zero window must drop the inherited override: %v", cleared)
		}
	}
	if got := antigravityAutoCompactWindowFromEnv(cleared); got != 0 {
		t.Fatalf("cleared window read back = %d, want 0", got)
	}
	if got := antigravityAutoCompactWindowFromEnv([]string{"AGY_CLI_AUTO_COMPACT_OVERRIDE=abc"}); got != 0 {
		t.Fatalf("unparsable window read back = %d, want 0", got)
	}
}

func countEnvEntries(env []string, want string) int {
	count := 0
	for _, kv := range env {
		if kv == want {
			count++
		}
	}
	return count
}

func TestAntigravityAutoCompactWindowBounds(t *testing.T) {
	cases := map[int64]int64{
		-5:        0,
		0:         0,
		50_000:    agentproto.AntigravityAutoCompactWindowMin,
		200_000:   200_000,
		5_000_000: agentproto.AntigravityAutoCompactWindowMax,
	}
	for in, want := range cases {
		if got := agentproto.NormalizeAntigravityAutoCompactWindow(in); got != want {
			t.Fatalf("NormalizeAntigravityAutoCompactWindow(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestAntigravityAutoCompactWindowFollowsSpawnAndRecyclesIdleClient(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx := context.Background()
	d := mustAgyDriver(t, svc)

	keyCfg := agentproto.AntigravityAuthConfig{
		Method:            agentproto.AntigravityAuthGeminiAPIKey,
		APIKey:            "test-key",
		AutoCompactWindow: 200000,
	}
	st, err := d.configureAuth(ctx, keyCfg)
	if err != nil {
		t.Fatalf("configureAuth: %v", err)
	}
	if st.AuthConfig.AutoCompactWindow != 200000 || st.AutoCompactPending {
		t.Fatalf("expected saved window without a pending process, got %+v", st)
	}

	first, err := d.ensureAntigravityClientForMode(ctx, "", true)
	if err != nil {
		t.Fatalf("ensureAntigravityClientForMode: %v", err)
	}
	if got := peer.lastSpawnAutoCompactWindow(); got != 200000 {
		t.Fatalf("spawned client window = %d, want 200000", got)
	}

	d.agy.rt.mu.Lock()
	d.agy.rt.activeTurns["thread-1"] = &agyActiveTurnState{client: first, threadID: "thread-1"}
	d.agy.rt.mu.Unlock()

	keyCfg.AutoCompactWindow = 150000
	st, err = d.configureAuth(ctx, keyCfg)
	if err != nil {
		t.Fatalf("configureAuth while busy: %v", err)
	}
	if !st.AutoCompactPending {
		t.Fatalf("expected pending status while a client is busy, got %+v", st)
	}
	d.agy.rt.mu.Lock()
	busyKept := d.agy.rt.client == first
	delete(d.agy.rt.activeTurns, "thread-1")
	d.agy.rt.mu.Unlock()
	if !busyKept {
		t.Fatal("busy client must not be recycled")
	}

	second, err := d.ensureAntigravityClientForMode(ctx, "", true)
	if err != nil {
		t.Fatalf("ensureAntigravityClientForMode after turn end: %v", err)
	}
	if second == first {
		t.Fatal("idle client with a stale window must be replaced on next use")
	}
	if got := peer.lastSpawnAutoCompactWindow(); got != 150000 {
		t.Fatalf("replacement client window = %d, want 150000", got)
	}
	if st := d.antigravityStatus(ctx); st.AutoCompactPending {
		t.Fatalf("expected no pending window after replacement, got %+v", st)
	}

	keyCfg.AutoCompactWindow = 100000
	if _, err := d.configureAuth(ctx, keyCfg); err != nil {
		t.Fatalf("configureAuth while idle: %v", err)
	}
	d.agy.rt.mu.Lock()
	idleRecycled := d.agy.rt.client == nil
	d.agy.rt.mu.Unlock()
	if !idleRecycled || d.antigravityStatus(ctx).AutoCompactPending {
		t.Fatalf("idle client must be recycled immediately, got %+v", d.antigravityStatus(ctx))
	}
	if _, err := d.ensureAntigravityClientForMode(ctx, "", true); err != nil {
		t.Fatalf("ensureAntigravityClientForMode after idle recycle: %v", err)
	}
	if got := peer.lastSpawnAutoCompactWindow(); got != 100000 {
		t.Fatalf("client window after idle recycle = %d, want 100000", got)
	}
}

func (p *mockACPPeer) lastSpawnAutoCompactWindow() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return antigravityAutoCompactWindowFromEnv(p.lastSpawnSpec.Env)
}

func TestAntigravityRestartRuntimeDefersWhenBusyAndForcesOnDemand(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx := context.Background()
	d := mustAgyDriver(t, svc)
	if _, err := d.configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "test-key",
	}); err != nil {
		t.Fatalf("configureAuth: %v", err)
	}

	if restarted, deferred := d.RestartRuntime(false); restarted || deferred {
		t.Fatalf("no client: RestartRuntime = (%v, %v), want (false, false)", restarted, deferred)
	}

	first, err := d.ensureAntigravityClientForMode(ctx, "", true)
	if err != nil {
		t.Fatalf("ensureAntigravityClientForMode: %v", err)
	}
	d.agy.rt.mu.Lock()
	d.agy.rt.activeTurns["thread-1"] = &agyActiveTurnState{client: first, threadID: "thread-1"}
	d.agy.rt.mu.Unlock()

	if restarted, deferred := d.RestartRuntime(false); restarted || !deferred {
		t.Fatalf("busy without force: RestartRuntime = (%v, %v), want (false, true)", restarted, deferred)
	}
	d.agy.rt.mu.Lock()
	kept := d.agy.rt.client == first
	d.agy.rt.mu.Unlock()
	if !kept {
		t.Fatal("deferred restart must keep the busy client")
	}

	if restarted, deferred := d.RestartRuntime(true); !restarted || deferred {
		t.Fatalf("busy with force: RestartRuntime = (%v, %v), want (true, false)", restarted, deferred)
	}
	d.agy.rt.mu.Lock()
	gone := d.agy.rt.client == nil && d.agy.rt.restrictedClient == nil
	delete(d.agy.rt.activeTurns, "thread-1")
	d.agy.rt.mu.Unlock()
	if !gone {
		t.Fatal("forced restart must recycle the busy client")
	}

	if _, err := d.ensureAntigravityClientForMode(ctx, "", true); err != nil {
		t.Fatalf("respawn after forced restart: %v", err)
	}
	if restarted, deferred := d.RestartRuntime(false); !restarted || deferred {
		t.Fatalf("idle: RestartRuntime = (%v, %v), want (true, false)", restarted, deferred)
	}
	d.agy.rt.mu.Lock()
	gone = d.agy.rt.client == nil
	d.agy.rt.mu.Unlock()
	if !gone {
		t.Fatal("idle restart must recycle the client")
	}
}
