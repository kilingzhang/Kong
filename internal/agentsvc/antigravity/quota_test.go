package antigravity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAntigravityACPQuotaParsingAndLiveProbe(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	remHalf := 0.5
	remFull := 1.0
	remTiny := 0.00001
	remDisabled := 0.2
	resp := agyACPQuotaResponse{
		Supported: true,
		CheckedAt: now.Format(time.RFC3339),
		Groups: []agyACPQuotaGroup{
			{
				DisplayName: "Gemini",
				Buckets: []agyACPQuotaBucket{
					{
						BucketID:          "gemini-5h",
						Window:            "5h",
						RemainingFraction: &remHalf,
						ResetTime:         now.Add(2 * time.Hour).Format(time.RFC3339),
					},
					{
						BucketID:          "gemini-weekly",
						Window:            "weekly",
						RemainingFraction: &remFull,
						// Untouched rolling full-window reset must be omitted.
						ResetTime: now.Add(7 * 24 * time.Hour).Format(time.RFC3339),
					},
					{
						BucketID:          "3p-5h",
						Window:            "5h",
						RemainingFraction: &remTiny,
						ResetTime:         now.Add(3 * time.Hour).Format(time.RFC3339),
					},
					{
						BucketID:          "disabled-bucket",
						Window:            "5h",
						RemainingFraction: &remDisabled,
						Disabled:          true,
					},
				},
			},
		},
	}

	got := parseAntigravityACPQuotaResponse(resp, agentproto.AntigravityAuthOAuthPersonal, "dev@example.com", "Google AI Ultra", now)
	if got.Driver != kongproto.ProviderAntigravity || got.UnavailableReason != "" {
		t.Fatalf("unexpected quota snapshot header: %+v", got)
	}
	if got.Email != "dev@example.com" || got.PlanType != "Google AI Ultra" {
		t.Fatalf("expected Email=dev@example.com and PlanType='Google AI Ultra', got %+v", got)
	}
	if len(got.Windows) != 3 {
		t.Fatalf("expected 3 enabled windows, got %d (%+v)", len(got.Windows), got.Windows)
	}
	if got.Windows[0].ID != "gemini-5h" || got.Windows[0].Kind != kongproto.LimitWindowSession || got.Windows[0].UsedPercent != 50 || got.Windows[0].WindowDurationMins != 300 || got.Windows[0].ResetsAt == "" {
		t.Fatalf("unexpected gemini-5h window: %+v", got.Windows[0])
	}
	if got.Windows[1].ID != "gemini-weekly" || got.Windows[1].Kind != kongproto.LimitWindowWeekly || got.Windows[1].ResetsAt != "" {
		t.Fatalf("expected untouched full-window reset omitted on gemini-weekly, got %+v", got.Windows[1])
	}
	if got.Windows[2].ID != "3p-5h" || got.Windows[2].Label != "Claude & GPT (shared) · 5-hour" || got.Windows[2].UsedPercent >= 100 {
		t.Fatalf("expected near-exhausted positive remaining fraction < 100%%, got %+v", got.Windows[2])
	}

	nonEmail := parseAntigravityACPQuotaResponse(resp, agentproto.AntigravityAuthOAuthPersonal, "Google AI Ultra", "Google AI Ultra", now)
	if nonEmail.Email != "" || nonEmail.PlanType != "Google AI Ultra" {
		t.Fatalf("expected non-email label excluded from Email and kept in PlanType, got %+v", nonEmail)
	}

	unsup := parseAntigravityACPQuotaResponse(agyACPQuotaResponse{Supported: false}, agentproto.AntigravityAuthOAuthPersonal, "", "", now)
	if unsup.UnavailableReason != "unsupported" {
		t.Fatalf("expected unsupported reason, got %+v", unsup)
	}
}

func TestAntigravityQuotaIdentityAndRefreshModelsPreservesEmail(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	peer.initCapabilities = map[string]any{
		"_meta": map[string]any{
			"antigravity": map[string]any{"quota": true},
		},
	}
	peer.authResult = map[string]any{
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"tier": map[string]any{
					"id":   "ultra",
					"name": "Google AI Ultra",
				},
			},
		},
	}
	rem := 0.9
	peer.quotaResult = agyACPQuotaResponse{
		Supported: true,
		Groups: []agyACPQuotaGroup{{
			DisplayName: "Gemini",
			Buckets: []agyACPQuotaBucket{{
				BucketID:          "gemini-5h",
				Window:            "5h",
				RemainingFraction: &rem,
				ResetTime:         time.Now().Add(35 * time.Minute).UTC().Format(time.RFC3339),
			}},
		}},
	}

	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)

	// 1. Keychain-style login without token file: TierName populates PlanType, Email stays empty.
	if _, err := drv.startLogin(ctx); err != nil {
		t.Fatalf("startLogin: %v", err)
	}
	if _, err := drv.refreshModels(ctx); err != nil {
		t.Fatalf("refreshModels (keyring): %v", err)
	}
	cached := drv.CachedUsageLimits()
	if len(cached) != 1 {
		t.Fatalf("expected 1 cached quota entry, got %+v", cached)
	}
	if cached[0].Email != "" || cached[0].PlanType != "Google AI Ultra" {
		t.Fatalf("expected keyring refreshModels Email='' PlanType='Google AI Ultra', got %+v", cached[0])
	}

	// 2. When antigravity-oauth-token carries id_token_email (or JWT id_token), refreshModels and ProbeUsageLimits preserve email + PlanType.
	acpDir := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	jwtPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"hedev@gmail.com"}`))
	oauthTok := `{"access_token":"tok","id_token":"hdr.` + jwtPayload + `.sig"}`
	if err := os.WriteFile(filepath.Join(acpDir, "antigravity-oauth-token"), []byte(oauthTok), 0o600); err != nil {
		t.Fatal(err)
	}
	st := drv.antigravityStatus(ctx)
	if st.Account.AccountLabel != "hedev@gmail.com" {
		t.Fatalf("expected AccountLabel from antigravity-oauth-token JWT, got %+v", st.Account)
	}
	if _, err := drv.refreshModels(ctx); err != nil {
		t.Fatalf("refreshModels (oauth-token): %v", err)
	}
	cached = drv.CachedUsageLimits()
	if len(cached) != 1 || cached[0].Email != "hedev@gmail.com" || cached[0].PlanType != "Google AI Ultra" {
		t.Fatalf("expected refreshModels to preserve email and PlanType, got %+v", cached)
	}
	probed := drv.ProbeUsageLimits(ctx, true)
	if len(probed) != 1 || probed[0].Email != "hedev@gmail.com" || probed[0].PlanType != "Google AI Ultra" {
		t.Fatalf("expected ProbeUsageLimits to preserve email and PlanType, got %+v", probed)
	}
}

func TestAntigravityCLIUsageParsingAndSafetyGuards(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	stdout := strings.Join([]string{
		"non-json log line",
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.25,"reset_time":"2026-12-01T15:00:00Z"},{"id":"gemini-argon-weekly","window":"weekly","remaining_fraction":0.8,"reset_time":"2026-12-05T00:00:00Z"},{"id":"3p-5h","window":"5h","remaining_fraction":0.6,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`,
	}, "\n")

	wins, ok := parseAntigravityCLIUsageWindows(stdout, now)
	if !ok || len(wins) != 3 {
		t.Fatalf("parseAntigravityCLIUsageWindows = (%+v, %v), want 3 windows", wins, ok)
	}
	if wins[0].UsedPercent != 75 || wins[0].ResetsAt != "2026-12-01T15:00:00Z" {
		t.Fatalf("unexpected gemini-5h CLI window: %+v", wins[0])
	}
	if wins[2].ResetsAt != "" {
		t.Fatalf("expected epoch-zero sentinel reset_time dropped, got %+v", wins[2])
	}

	if !antigravityCLIOutputShowsModelTurn(`{"num_turns":1,"conversation_id":"conv-1"}`) {
		t.Fatal("expected num_turns > 0 to trigger model-turn latch")
	}
	if !antigravityCLIOutputShowsModelTurn(`{"conversation_id":"conv-2"}`) {
		t.Fatal("expected non-empty conversation_id to trigger model-turn latch")
	}
	if antigravityCLIOutputShowsModelTurn(stdout) {
		t.Fatal("normal usage output must not trigger model-turn latch")
	}
	if !antigravityCLIOutputLooksSignedOut(`AGY_ERROR: {"status":"UNAUTHENTICATED","error_code":401}`) {
		t.Fatal("expected structured AGY_ERROR 401 recognized as signed out")
	}

	env := buildAntigravityUsageCLIEnv([]string{"PATH=/usr/bin", "HOME=/Users/real", "GEMINI_API_KEY=secret", "SSH_CONNECTION=1 2 3 4", "AGY_FOO=bar"}, "/tmp/prof", "")
	for _, banned := range []string{"GEMINI_API_KEY=secret", "SSH_CONNECTION=1 2 3 4", "AGY_FOO=bar", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1", "AGY_ACP_FORCE_FILE_STORAGE=1"} {
		if slices.Contains(env, banned) {
			t.Fatalf("expected %q absent from usage CLI env without isolated home: %v", banned, env)
		}
	}
	if !slices.Contains(env, "HOME=/Users/real") || !slices.Contains(env, "GEMINI_HOME=/tmp/prof") || !slices.Contains(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true") {
		t.Fatalf("expected preserved HOME, GEMINI_HOME, and AGY_CLI_DISABLE_AUTO_UPDATE=true in env: %v", env)
	}

	isolatedEnv := buildAntigravityUsageCLIEnv([]string{"PATH=/usr/bin", "HOME=/Users/real", "GEMINI_API_KEY=secret", "AGY_FOO=bar"}, "/tmp/prof", "/tmp/slot")
	if slices.Contains(isolatedEnv, "HOME=/Users/real") {
		t.Fatalf("expected ambient HOME replaced in isolated usage CLI env: %v", isolatedEnv)
	}
	for _, want := range []string{
		"HOME=/tmp/slot",
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"AGY_ACP_FORCE_FILE_STORAGE=1",
		"GEMINI_HOME=/tmp/prof",
		"AGY_CLI_DISABLE_AUTO_UPDATE=true",
	} {
		if !slices.Contains(isolatedEnv, want) {
			t.Fatalf("expected %q in isolated usage CLI env: %v", want, isolatedEnv)
		}
	}
}

func TestAntigravityCLIUsageIsolatedHomeSlotAndProbe(t *testing.T) {
	baseTmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(baseTmp); err == nil {
		baseTmp = resolved
	}
	profileDir := filepath.Join(baseTmp, "providers", "antigravity", "default")
	acpDir := filepath.Join(profileDir, "antigravity-acp")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		t.Fatal(err)
	}

	auth := persistedAntigravityAuth{Method: agentproto.AntigravityAuthOAuthPersonal}
	slotHome, cleanup, err := prepareAntigravityUsageCLISlot(profileDir, auth)
	if err != nil {
		t.Fatalf("prepareAntigravityUsageCLISlot without credentials: %v", err)
	}
	cleanup()
	if slotHome != "" {
		t.Fatalf("expected empty slotHome when no token files exist, got %q", slotHome)
	}

	const tokenBody = `{"access_token":"tok-quota-test","refresh_token":"ref-quota-test"}`
	if err := os.WriteFile(filepath.Join(acpDir, "antigravity-oauth-token"), []byte(tokenBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acpDir, "settings.json"), []byte(`{"auth":{"type":"oauth-personal"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	slotHome, cleanup, err = prepareAntigravityUsageCLISlot(profileDir, auth)
	if err != nil {
		t.Fatalf("prepareAntigravityUsageCLISlot with token: %v", err)
	}
	if slotHome == "" {
		t.Fatal("expected non-empty slotHome when antigravity-oauth-token exists")
	}
	for _, rel := range []string{
		filepath.Join(".gemini", "antigravity-cli", "settings.json"),
		filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"),
	} {
		if _, statErr := os.Stat(filepath.Join(slotHome, rel)); statErr != nil {
			t.Fatalf("expected %s in quota slot: %v", rel, statErr)
		}
	}
	if ents, readErr := os.ReadDir(filepath.Join(slotHome, ".gemini", "config")); readErr != nil || len(ents) != 0 {
		t.Fatalf("expected empty .gemini/config in quota slot, err=%v len=%d", readErr, len(ents))
	}
	cleanup()
	if _, statErr := os.Stat(slotHome); !os.IsNotExist(statErr) {
		t.Fatalf("expected quota slot removed on cleanup, stat err=%v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(acpDir, "antigravity-oauth-token")); statErr != nil {
		t.Fatalf("expected canonical token file preserved after slot cleanup: %v", statErr)
	}

	if runtime.GOOS == "windows" {
		return
	}

	disposableDir := filepath.Join(antigravityHelperProfileDir(profileDir), "disposable")
	fakeAgy := filepath.Join(baseTmp, "fake-agy.sh")
	script := `#!/bin/sh
set -eu
if [ "${AGY_CLI_FORCE_FILE_TOKEN_STORAGE:-}" != "1" ] || [ "${AGY_ACP_FORCE_FILE_STORAGE:-}" != "1" ]; then
  echo "missing file storage env" >&2
  exit 11
fi
if [ "${GEMINI_HOME:-}" != "` + profileDir + `" ]; then
  echo "unexpected GEMINI_HOME=${GEMINI_HOME:-}" >&2
  exit 12
fi
case "${HOME:-}" in
  "` + disposableDir + `"/quota-*) ;;
  *)
    echo "unexpected HOME=${HOME:-}" >&2
    exit 13
    ;;
esac
if [ "$(pwd -P)" != "$(cd "$HOME" && pwd -P)" ]; then
  echo "cwd mismatch: $(pwd -P) vs $HOME" >&2
  exit 14
fi
TOK_FILE="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
if [ ! -r "$TOK_FILE" ] || [ "$(cat "$TOK_FILE")" != '` + tokenBody + `' ]; then
  echo "missing or mismatched token at $TOK_FILE" >&2
  exit 15
fi
printf '%s\n' '{"status":"SUCCESS","num_turns":0,"conversation_id":"","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.8,"reset_time":"2026-12-08T06:00:00Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-02T17:00:00Z"}]}]}}}'
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, interactiveAuth, runErr := runAntigravityCLIUsageCommand(
		context.Background(),
		fakeAgy,
		[]string{"PATH=/usr/bin:/bin", "HOME=/Users/outside"},
		profileDir,
		auth,
	)
	if runErr != nil || interactiveAuth {
		t.Fatalf("runAntigravityCLIUsageCommand failed: err=%v interactive=%v stderr=%q stdout=%q", runErr, interactiveAuth, stderr, stdout)
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	wins, parsed := parseAntigravityCLIUsageWindows(stdout, now)
	if !parsed || len(wins) != 2 {
		t.Fatalf("parseAntigravityCLIUsageWindows = (%+v, %v), want 2 windows", wins, parsed)
	}
	if ents, readErr := os.ReadDir(disposableDir); readErr != nil || len(ents) != 0 {
		t.Fatalf("expected no lingering quota-* slots in %s, err=%v len=%d", disposableDir, readErr, len(ents))
	}
}

func TestAntigravityProfileSettingsMergeHelperProfileAndOAuthTokenFile(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)

	acpDir := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(acpDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"auth":{"type":"old"},"gcp":{"project":"stale"},"permissions":{"allow":["Bash(ls)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// #45154: merge keeps user-owned keys and drops stale gcp when cleared.
	writeAntigravityProfileSettings(settingsPath, agentproto.AntigravityAuthOAuthPersonal, "", "")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]any
	if err := json.Unmarshal(raw, &merged); err != nil {
		t.Fatalf("invalid merged settings.json: %v", err)
	}
	if _, hasPerms := merged["permissions"]; !hasPerms {
		t.Fatalf("expected user permissions preserved in settings.json, got %s", string(raw))
	}
	if _, hasGCP := merged["gcp"]; hasGCP {
		t.Fatalf("expected stale gcp cleared in settings.json, got %s", string(raw))
	}

	// #41982: 1.5.16+ file token `antigravity-oauth-token` counts as signed in.
	if err := os.WriteFile(filepath.Join(acpDir, "antigravity-oauth-token"), []byte(`{"access_token":"tok"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := drv.antigravityStatus(ctx)
	if !st.Account.SignedIn {
		t.Fatalf("expected antigravity-oauth-token recognized as signed in, got %+v", st.Account)
	}

	// #43075 & #43675: helper profile uses <profile>-helper with empty config/ and disposable app-data-dir.
	spec, cleanup, err := drv.prepareAntigravityHelperSpawnSpec("agy", []string{"PATH=/usr/bin"}, persistedAntigravityAuth{Method: agentproto.AntigravityAuthOAuthPersonal}, t.TempDir())
	if err != nil {
		t.Fatalf("prepareAntigravityHelperSpawnSpec: %v", err)
	}
	defer cleanup()
	if !strings.HasSuffix(spec.ProfileDir, "-helper") {
		t.Fatalf("expected -helper profile dir, got %q", spec.ProfileDir)
	}
	appDataIdx := slices.Index(spec.Args, "--app-data-dir")
	if appDataIdx < 0 || appDataIdx+1 >= len(spec.Args) || !strings.HasPrefix(spec.Args[appDataIdx+1], "disposable/slot-") {
		t.Fatalf("expected disposable app-data-dir slot, got args %v", spec.Args)
	}
	if _, err := os.Stat(filepath.Join(spec.ACPDir, "antigravity-oauth-token")); err != nil {
		t.Fatalf("expected auth token linked into disposable slot: %v", err)
	}
	if ents, err := os.ReadDir(filepath.Join(spec.ProfileDir, "config")); err != nil || len(ents) != 0 {
		t.Fatalf("expected empty helper config/ dir, got err=%v entries=%d", err, len(ents))
	}
}

func TestAntigravityWatchdogSteerSilenceAndPendingGuard(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	releasePrompt := make(chan struct{})
	started := make(chan struct{}, 1)
	peer.mu.Lock()
	peer.promptHandler = func(_ *mockACPPeerConn, _ string, _ []map[string]any) (string, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-releasePrompt
		return "end_turn", nil
	}
	peer.mu.Unlock()

	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)
	_, _ = drv.configureAuth(ctx, agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthGeminiAPIKey, APIKey: "k"})
	proj, _, _ := svc.AddProject("WatchdogProj", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "wd", Engine: agentproto.EngineAntigravity})

	_, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "initial", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	<-started

	curSess := mustFindSession(svc, sess.ID)
	tid := curSess.ActiveNativeThreadID()
	drv.agy.rt.mu.Lock()
	ts := drv.agy.rt.activeTurns[tid]
	drv.agy.rt.mu.Unlock()
	if ts == nil {
		t.Fatal("expected active turn state")
	}

	// #45928: steering a silent turn must NOT reset lastActivityNano.
	oldNano := time.Now().Add(-10 * time.Minute).UnixNano()
	ts.lastActivityNano.Store(oldNano)
	_, _, steered, sErr := drv.steerAntigravityTurn(ctx, curSess, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "check in"}, nil)
	if sErr != nil || !steered {
		t.Fatalf("steerAntigravityTurn = (steered=%v, err=%v)", steered, sErr)
	}
	if gotNano := ts.lastActivityNano.Load(); gotNano != oldNano {
		t.Fatalf("steer must not reset inactivity deadline: before=%d after=%d", oldNano, gotNano)
	}

	// #39799: steering while a pending permission/question is open must be declined.
	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		_, _ = svc.WaitPendingRequest(ctx, agentproto.PendingRequest{
			Kind:      agentproto.PendingRequestUserInput,
			SessionID: sess.ID,
			ThreadID:  tid,
			TurnID:    ts.turnID,
			Reason:    "Need answer",
		}, nil, func(agentproto.RequestDecision) (any, string, error) { return nil, "cancelled", nil })
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && svc.PendingCountForSession(sess.ID) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if _, _, _, declineErr := drv.steerAntigravityTurn(ctx, curSess, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "while waiting"}, nil); declineErr == nil {
		t.Fatal("expected steer declined while permission/question is pending")
	}
	svc.CancelPendingRequestsForSession(sess.ID, "cancelled")
	<-reqDone

	// #44294: inactivity timeout with finished trajectory reply classifies as completed.
	origFn := inspectAntigravitySilentTurnFinishedFn
	inspectAntigravitySilentTurnFinishedFn = func(string, int64) bool { return true }
	defer func() { inspectAntigravitySilentTurnFinishedFn = origFn }()
	ts.inactivityTimedOut.Store(true)
	out := drv.classifyAntigravityTurnOutcome(ts, agyPromptResult{}, context.DeadlineExceeded, false)
	if out.turnStatus != "completed" || out.sessionStatus != "idle" || !out.inactivityTimedOut {
		t.Fatalf("expected silent-finished timeout classified as completed with inactivityTimedOut=true, got %+v", out)
	}

	ts.inactivityTimedOut.Store(false)
	close(releasePrompt)
}

func TestAntigravitySessionResumeDisconnectRespawnsClientAndAutoModeErrors(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	var mu sync.Mutex
	connCount := 0
	var resumeClosedOnce bool

	baseFactory := peer.factory()
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)
	drv.agy.rt.mu.Lock()
	drv.agy.rt.connFactory = func(ctx context.Context, spec agentproto.AntigravitySpawnSpec) (agentproto.AntigravityStdioPipes, error) {
		mu.Lock()
		connCount++
		mu.Unlock()
		return baseFactory(ctx, spec)
	}
	drv.agy.rt.mu.Unlock()
	_, _ = drv.configureAuth(ctx, agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthGeminiAPIKey, APIKey: "k"})

	proj, _, _ := svc.AddProject("ResumeCrashProj", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "rc", Engine: agentproto.EngineAntigravity})

	// Pre-populate stale native thread ID so Turn 1 runs session/resume.
	_, _, _ = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "stale-huge-thread", 0)
	})

	peer.mu.Lock()
	peer.loadHandler = func(c *mockACPPeerConn, _ string) {
		mu.Lock()
		first := !resumeClosedOnce
		resumeClosedOnce = true
		mu.Unlock()
		if first {
			// Simulate process crash during session/resume (#46058).
			_ = c.stdoutW.Close()
		}
	}
	peer.promptHandler = func(c *mockACPPeerConn, sid string, _ []map[string]any) (string, error) {
		c.sendUpdate(sid, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "recovered"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "continue after crash", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("expected StartTurn to recover on fresh ACP client after session/resume crash, got: %v", err)
	}
	mu.Lock()
	spawns := connCount
	mu.Unlock()
	if spawns < 2 {
		t.Fatalf("expected respawned ACP client (>=2 connections), got %d", spawns)
	}

	// #40906: Auto mode must fail explicitly when the session does not offer "auto".
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeAuto, []string{"default", "accept-edits"}); got != "auto" {
		t.Fatalf("resolveAntigravityTargetMode(auto, no-auto) = %q, want auto", got)
	}
	st := agyOpenedSessionState{
		threadID:   "t-auto",
		modesAvail: []string{"default", "accept-edits"},
	}
	drv.agy.rt.mu.Lock()
	c := drv.agy.rt.client
	drv.agy.rt.mu.Unlock()
	err := drv.applyOpenedAntigravityModelEffortAndMode(ctx, c, antigravitySessionSetupParams{
		wantRuntimeMode: agentproto.RuntimeModeAuto,
	}, &st)
	if err == nil || !strings.Contains(err.Error(), `"auto"`) {
		t.Fatalf("expected explicit Auto mode error, got %v", err)
	}
}

func TestAntigravityInboxIdleErrorChildToolsExecutedModelAndMultiSelectOther(t *testing.T) {
	// 1. Parent inbox idle (#45102) + error without sourceMetadata (#45769) + executedModel (#44189/#44212).
	acpDir := t.TempDir()
	rootID := "11111111-1111-1111-1111-111111111111"
	childIdle := "22222222-2222-2222-2222-222222222222"
	childErr := "33333333-3333-3333-3333-333333333333"
	dbPath := filepath.Join(acpDir, "conversations", rootID+".db")
	inboxDir := filepath.Join(acpDir, "brain", rootID, ".system_generated", "inbox")
	logsDir := filepath.Join(acpDir, "brain", rootID, ".system_generated", "logs")
	_ = os.MkdirAll(inboxDir, 0o700)
	_ = os.MkdirAll(logsDir, 0o700)
	inboxJSON := `[
		{"sender":"system","content":"Subagent has gone idle","sourceMetadata":{"conversationId":"` + childIdle + `"}},
		{"sender":"system","content":"The subagent Read-Only Code Reviewer (research) with id \"` + childErr + `\" encountered an error and has either stopped or failed to start execution: EOF"}
	]`
	if err := os.WriteFile(filepath.Join(inboxDir, rootID+".json"), []byte(inboxJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	reports := InspectAntigravityParentInboxReports(dbPath)
	if !reports[childIdle].Reported || reports[childIdle].Errored {
		t.Fatalf("expected childIdle reported non-error, got %+v", reports[childIdle])
	}
	if !reports[childErr].Reported || !reports[childErr].Errored {
		t.Fatalf("expected childErr reported errored, got %+v", reports[childErr])
	}

	transcript := strings.Join([]string{
		`{"type":"USER_INPUT","content":"hello"}`,
		`{"type":"PLANNER_RESPONSE","model":"gemini-4-neon-low","content":"hi"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadAntigravityExecutedModel(dbPath); got != "gemini-4-neon-low" {
		t.Fatalf("ReadAntigravityExecutedModel = %q, want gemini-4-neon-low", got)
	}
	if got := NormalizeAntigravityCatalogModelSlug("gemini-4-neon-low"); got != "gemini-4-neon" {
		t.Fatalf("NormalizeAntigravityCatalogModelSlug = %q, want gemini-4-neon", got)
	}

	// 2. Forwarded child tool call (#46160) must not split open root Markdown or overwrite root plan.
	if cid, ok := antigravityChildToolSessionID(childIdle+":call-1", rootID); !ok || cid != childIdle {
		t.Fatalf("antigravityChildToolSessionID = (%q, %v), want (%q, true)", cid, ok, childIdle)
	}
	if _, ok := antigravityChildToolSessionID(rootID+":call-1", rootID); ok {
		t.Fatal("root session prefix must not be treated as child session tool")
	}

	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	drv := mustAgyDriver(t, svc)
	ts := &agyActiveTurnState{
		sessionID:   "sess-1",
		threadID:    rootID,
		turnID:      "turn-1",
		toolIdxByID: make(map[string]int),
	}
	drv.handleAntigravityMessageChunk(ts, json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"**every"}}`))
	drv.handleAntigravityToolUpdate(ts, json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"`+childIdle+`:call-1","title":"Run update_steps","kind":"other","rawInput":{"steps":[{"title":"child step","status":"in_progress"}]}}`))
	drv.handleAntigravityMessageChunk(ts, json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" worker**"}}`))

	ts.mu.Lock()
	var assistantTexts []string
	var planCount int
	for _, it := range ts.items {
		if it.Kind == "assistant" {
			assistantTexts = append(assistantTexts, it.Text)
		}
		if it.Kind == "plan" {
			planCount++
		}
	}
	ts.mu.Unlock()
	if len(assistantTexts) != 1 || assistantTexts[0] != "**every worker**" {
		t.Fatalf("expected unbroken single assistant bubble, got %q", assistantTexts)
	}
	if planCount != 0 {
		t.Fatalf("expected child update_steps not to overwrite root plan, got %d plans", planCount)
	}

	// 3. Multi-select ask_question (#40547): folds qN_other, sorts q1..q10 numerically, joins custom lines with \n.
	rawSchema := json.RawMessage(`{
		"type":"object",
		"properties":{
			"q1":{"type":"array","title":"Pick targets","items":{"type":"string","enum":["macOS","Linux"]}},
			"q1_other":{"type":"string","title":"Other"},
			"q10":{"type":"string","title":"Tenth question","enum":["Yes","No"]},
			"q2":{"type":"string","title":"Second question","enum":["A","B"]}
		}
	}`)
	qs, buildContent, ok := parseAntigravityElicitationQuestions(rawSchema, "3 questions")
	if !ok || len(qs) != 3 {
		t.Fatalf("expected 3 folded questions, got len=%d ok=%v", len(qs), ok)
	}
	if qs[0].ID != "q1" || qs[1].ID != "q2" || qs[2].ID != "q10" {
		t.Fatalf("expected numeric order q1,q2,q10, got %s,%s,%s", qs[0].ID, qs[1].ID, qs[2].ID)
	}
	if !qs[0].IsMultiSelect || !qs[0].IsOther {
		t.Fatalf("expected q1 multi-select with IsOther=true, got %+v", qs[0])
	}
	content, err := buildContent(map[string][]string{
		"q1":  {"macOS", "custom note", "attachment://a.png"},
		"q2":  {"A"},
		"q10": {"Yes"},
	})
	if err != nil {
		t.Fatalf("buildContent: %v", err)
	}
	if content["q1_other"] != "custom note\nattachment://a.png" {
		t.Fatalf("expected custom+attachment routed to q1_other joined with newline, got %#v", content["q1_other"])
	}
}
