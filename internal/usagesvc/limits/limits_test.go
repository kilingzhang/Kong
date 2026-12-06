package limits

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestClaudeOAuthCedarEmberCLIProbeAndRedeem(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 18, 0, 0, 0, time.UTC)
	claudeDir := filepath.Join(tmp, "claude")
	_ = os.MkdirAll(claudeDir, 0o755)
	_ = os.WriteFile(filepath.Join(claudeDir, ".claude.json"), []byte(`{
		"oauthAccount": {
			"emailAddress": "claude@example.com",
			"organizationUuid": "org-uuid-1",
			"billingType": "max"
		}
	}`), 0o600)

	var resetResult = "reset"
	futureExp := now.Add(48 * time.Hour).Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oauth-tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/oauth/usage":
			resp := map[string]any{
				"five_hour": map[string]any{"utilization": 85.0, "resets_at": now.Add(2 * time.Hour).Format(time.RFC3339)},
				"seven_day": map[string]any{"utilization": 30.0, "resets_at": now.Add(72 * time.Hour).Format(time.RFC3339)},
				"model_scoped": []map[string]any{{
					"display_name": "Sonnet",
					"utilization":  20.0,
					"resets_at":    now.Add(72 * time.Hour).Format(time.RFC3339),
				}},
			}
			if r.URL.Query().Get("cedar_ember") == "1" {
				resp["cedar_ember"] = map[string]any{
					"eligible":      true,
					"next_grant_id": "grant-session-1",
					"grants": []map[string]any{
						{
							"id":          "grant-session-1",
							"usable_now":  true,
							"resets_left": 2,
							"ends_at":     futureExp,
							"type":        "session",
							"clears":      []string{"five_hour"},
						},
						{
							"id":          "grant-full-1",
							"usable_now":  true,
							"resets_left": 1,
							"ends_at":     futureExp,
							"type":        "full",
							"clears":      []string{"five_hour", "seven_day"},
						},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/organizations/org-uuid-1/reset_rate_limits":
			var body struct {
				Program string `json:"program"`
				GrantID string `json:"grant_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Program != "cedar_ember" || body.GrantID != "grant-session-1" {
				http.Error(w, "bad grant", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"result": resetResult})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := New(Options{
		HostID:            "hostid:claude1",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":           claudeDir,
			"CLAUDE_CODE_OAUTH_TOKEN":     "oauth-tok-1",
			"CLAUDE_OAUTH_USAGE_BASE_URL": srv.URL,
			"GROK_HOME":                   filepath.Join(tmp, "none"),
			"GROK_LIMITS_DISABLE":         "1",
			"OPENCODE_DATA_DIR":           filepath.Join(tmp, "none"),
			"OPENCODE_LIMITS_DISABLE":     "1",
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})

	snap := svc.Limits(context.Background(), true)
	if len(snap.Accounts) != 1 || snap.Accounts[0].Driver != kongproto.ProviderClaude {
		t.Fatalf("expected 1 Claude account, got %+v", snap.Accounts)
	}
	acc := snap.Accounts[0]
	if acc.ResetCredits == nil || acc.ResetCredits.AvailableCount != 3 || len(acc.ResetCredits.Options) < 2 || !acc.Redeemable {
		t.Fatalf("expected cedar_ember reset credits & options, got %+v", acc.ResetCredits)
	}

	res1, err := svc.ConsumeResetCredit(context.Background(), kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderClaude,
		CreditID:  "grant-session-1",
		RequestID: "req-1",
	})
	if err != nil || res1.Outcome != "reset" {
		t.Fatalf("ConsumeResetCredit reset = (%+v, %v)", res1, err)
	}
	resetResult = "already_used"
	res2, err := svc.ConsumeResetCredit(context.Background(), kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderClaude,
		CreditID:  "grant-session-1",
		RequestID: "req-2",
	})
	if err != nil || res2.Outcome != "alreadyRedeemed" {
		t.Fatalf("ConsumeResetCredit alreadyRedeemed = (%+v, %v)", res2, err)
	}

	// Test fake CLI stream-json fallback when OAuth token is absent (zero Keychain usage).
	stdinCapture := filepath.Join(tmp, "cli-stdin.log")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	fakeCLI := filepath.Join(binDir, "claude")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import sys, json
with open(%q, "a") as log:
    for line in sys.stdin:
        log.write(line)
        log.flush()
        msg = json.loads(line)
        req = msg.get("request", {})
        sub = req.get("subtype")
        rid = msg.get("request_id")
        if sub == "initialize":
            print(json.dumps({"type":"control_response","response":{"subtype":"success","request_id":rid,"response":{"account":{"email":"cli@example.com","subscriptionType":"ultra","tokenSource":"oauth_cli","apiProvider":"firstParty"}}}}), flush=True)
        elif sub == "get_usage":
            print(json.dumps({"type":"control_response","response":{"subtype":"success","request_id":rid,"response":{"rate_limits_available":True,"subscription_type":"ultra","rate_limits":{"five_hour":{"utilization":62.0}}}}}), flush=True)
`, stdinCapture)
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	svcCLI := New(Options{
		HostID:            "hostid:claude-cli",
		HomeDir:           tmp,
		ClaudeBin:         fakeCLI,
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":              filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":       filepath.Join(tmp, "claude-empty"),
			"GROK_HOME":               filepath.Join(tmp, "none"),
			"GROK_LIMITS_DISABLE":     "1",
			"OPENCODE_DATA_DIR":       filepath.Join(tmp, "none"),
			"OPENCODE_LIMITS_DISABLE": "1",
			"MUSE_HOME":               filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":         "off",
			"CURSOR_USAGE_DISABLE":    "1",
		},
		Now: func() time.Time { return now },
	})
	snapCLI := svcCLI.Limits(context.Background(), true)
	if len(snapCLI.Accounts) != 1 || snapCLI.Accounts[0].PlanType != "Ultra" || len(snapCLI.Accounts[0].Windows) != 1 {
		t.Fatalf("expected Claude CLI probe fallback Ultra account, got %+v", snapCLI.Accounts)
	}
	captured, _ := os.ReadFile(stdinCapture)
	if !strings.Contains(string(captured), `"skipBehaviors":true`) || !strings.Contains(string(captured), `"skip_behaviors":true`) {
		t.Fatalf("expected both skipBehaviors and skip_behaviors in CLI control_request, got %s", string(captured))
	}
}

func TestGrokAndOpenCodeGoLimits(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required")
	}

	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 19, 0, 0, 0, time.UTC)

	grokMode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/grok/billing":
			if grokMode == "privacy403" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"error":"WKE=privacy-mode: privacy mode required"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 33.5,
					"currentPeriod": map[string]any{
						"type":  "monthly",
						"start": now.Add(-15 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(15 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		case "/zen/go/v1/usage":
			if r.Header.Get("Authorization") != "Bearer oc-go-key-1" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"usage": map[string]any{
					"rolling": map[string]any{"percent": 15.0, "resetsAt": now.Add(3 * time.Hour).Format(time.RFC3339)},
					"weekly":  map[string]any{"percent": 25.0, "resetsAt": now.Add(48 * time.Hour).Format(time.RFC3339)},
					"monthly": map[string]any{"percent": 40.0, "resetsAt": now.Add(15 * 24 * time.Hour).Format(time.RFC3339)},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	_ = os.MkdirAll(grokHome, 0o700)
	_ = os.WriteFile(filepath.Join(grokHome, "auth.json"), []byte(`{
		"https://accounts.x.ai/sign-in": {
			"key": "grok-oauth-1",
			"auth_mode": "oauth",
			"email": "grok@example.com"
		}
	}`), 0o600)

	ocDir := filepath.Join(tmp, "opencode")
	_ = os.MkdirAll(ocDir, 0o755)
	ocDB := filepath.Join(ocDir, "opencode.db")
	cmd := exec.Command("sqlite3", ocDB, `
CREATE TABLE credential (id TEXT, integration_id TEXT, active INTEGER, time_created INTEGER, value TEXT);
INSERT INTO credential VALUES ('cred-1', 'opencode-go', 1, 1000, '{"type":"key","key":"oc-go-key-1","metadata":{"server":"https://opencode.ai/console"}}');
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 opencode credential failed: %v\n%s", err, string(out))
	}

	svc := New(Options{
		HostID:            "hostid:grok-oc",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "none"),
			"CLAUDE_USAGE_LIMITS_DISABLE": "1",
			"GROK_HOME":                   grokHome,
			"GROK_USAGE_URL":              srv.URL + "/grok/billing",
			"OPENCODE_DATA_DIR":           ocDir,
			"OPENCODE_DB":                 ocDB,
			"OPENCODE_GO_USAGE_URL":       srv.URL + "/zen/go/v1/usage",
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})

	snap := svc.Limits(context.Background(), true)
	var gotGrok, gotOC *kongproto.ProviderAccountLimits
	for i := range snap.Accounts {
		switch snap.Accounts[i].Driver {
		case kongproto.ProviderGrok:
			gotGrok = &snap.Accounts[i]
		case kongproto.ProviderOpenCode:
			gotOC = &snap.Accounts[i]
		}
	}
	if gotGrok == nil || len(gotGrok.Windows) != 1 || math.Abs(gotGrok.Windows[0].UsedPercent-33.5) > 0.01 {
		t.Fatalf("expected Grok 33.5%% monthly window, got %+v", gotGrok)
	}
	if gotOC == nil || len(gotOC.Windows) != 3 || gotOC.Windows[0].ID != "go_rolling" {
		t.Fatalf("expected 3 OpenCode Go windows, got %+v", gotOC)
	}

	grokMode = "privacy403"
	snap403 := svc.Limits(context.Background(), true)
	var errGrok *kongproto.ProviderAccountLimits
	for i := range snap403.Accounts {
		if snap403.Accounts[i].Driver == kongproto.ProviderGrok {
			errGrok = &snap403.Accounts[i]
		}
	}
	if errGrok == nil || errGrok.UnavailableReason != "probeFailed" || !strings.Contains(errGrok.Message, "Privacy Mode") {
		t.Fatalf("expected Grok Privacy Mode 403 message, got %+v", errGrok)
	}
}

func TestCLIProxyHubsProbingLastGoodAndRedeem(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 20, 0, 0, 0, time.UTC)
	futureExp := now.Add(48 * time.Hour).Format(time.RFC3339)

	hubUp := true
	apiCallDown := false
	var gotRedeemReqID string
	var resetQuotaAuthIdx string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hubUp {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer hub-key-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"id":         "f-codex",
						"auth_index": "idx-codex",
						"provider":   "codex",
						"email":      "hub-codex@example.com",
						"id_token":   map[string]any{"chatgpt_account_id": "hub-acc-1", "chatgpt_plan_type": "pro"},
					},
					{
						"id":         "f-claude",
						"auth_index": "idx-claude",
						"provider":   "claude",
						"email":      "hub-claude@example.com",
					},
					{
						"id":         "f-grok",
						"auth_index": "idx-grok",
						"provider":   "xai",
						"email":      "hub-grok@example.com",
					},
					{
						"id":         "f-agy",
						"auth_index": "idx-agy",
						"provider":   "antigravity",
						"project_id": "proj-hub-1",
						"email":      "hub-agy@example.com",
					},
				},
			})
		case "/v0/management/api-call":
			if apiCallDown {
				http.Error(w, "upstream down", http.StatusServiceUnavailable)
				return
			}
			var req struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
				Data      string `json:"data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case strings.Contains(req.URL, "/wham/usage"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status_code": 200,
					"body":        `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":22,"limit_window_seconds":18000}}}`,
				})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits"):
				body, _ := json.Marshal(map[string]any{
					"credits": []map[string]any{{
						"id": "cr-hub-1", "status": "available", "reset_type": "codex_rate_limits", "expires_at": futureExp,
					}},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits/consume"):
				var consumeBody struct {
					RedeemRequestID string `json:"redeem_request_id"`
				}
				_ = json.Unmarshal([]byte(req.Data), &consumeBody)
				gotRedeemReqID = consumeBody.RedeemRequestID
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"code":"reset"}`})
			case strings.Contains(req.URL, "/api/oauth/usage"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status_code": 200,
					"body":        `{"five_hour":{"utilization":55}}`,
				})
			case strings.Contains(req.URL, "/v1/billing"):
				body, _ := json.Marshal(map[string]any{
					"config": map[string]any{
						"creditUsagePercent": 12.0,
						"currentPeriod":      map[string]any{"type": "monthly", "start": now.Add(-24 * time.Hour).Format(time.RFC3339), "end": futureExp},
					},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			case strings.Contains(req.URL, "retrieveUserQuotaSummary"), strings.Contains(req.URL, "userinfo"):
				t.Fatalf("unexpected hub upstream call to internal Antigravity API: %s", req.URL)
			default:
				http.NotFound(w, r)
			}
		case "/v0/management/reset-quota":
			var body struct {
				AuthIndex string `json:"auth_index"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			resetQuotaAuthIdx = body.AuthIndex
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	hubSources := map[string]kongproto.LimitSourceConfig{
		"hub-a": {
			Kind:          "cliproxy",
			Label:         "Cluster Alpha",
			URL:           srv.URL,
			ManagementKey: "hub-key-1",
			Enabled:       true,
		},
	}
	svc := New(Options{
		HostID:            "hostid:hub",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		HubLimitSources:   func() map[string]kongproto.LimitSourceConfig { return hubSources },
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "none"),
			"CLAUDE_USAGE_LIMITS_DISABLE": "1",
			"GROK_HOME":                   filepath.Join(tmp, "none"),
			"GROK_LIMITS_DISABLE":         "1",
			"OPENCODE_DATA_DIR":           filepath.Join(tmp, "none"),
			"OPENCODE_LIMITS_DISABLE":     "1",
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})

	snap := svc.Limits(context.Background(), true)
	seen := make(map[kongproto.ProviderKind]bool)
	for _, a := range snap.Accounts {
		if a.SourceID == "hub-a" {
			seen[a.Driver] = true
			if a.SourceLabel != "Cluster Alpha" {
				t.Fatalf("unexpected SourceLabel: %+v", a)
			}
		}
	}
	for _, d := range []kongproto.ProviderKind{kongproto.ProviderCodex, kongproto.ProviderClaude, kongproto.ProviderGrok} {
		if !seen[d] {
			t.Fatalf("missing hub provider %s in %+v (errs=%v)", d, snap.Accounts, snap.SourceErrors)
		}
	}
	if seen[kongproto.ProviderAntigravity] {
		t.Fatalf("antigravity must not be probed via hub internal quota APIs: %+v", snap.Accounts)
	}

	// Simulate upstream api-call failure: keepLastGoodHubReadings preserves last good accounts.
	apiCallDown = true
	snapCached := svc.Limits(context.Background(), true)
	if len(snapCached.Accounts) != 3 {
		t.Fatalf("expected 3 cached accounts retained via keepLastGoodHubReadings, got %d (%+v)",
			len(snapCached.Accounts), snapCached.Accounts)
	}
	for _, a := range snapCached.Accounts {
		if len(a.Windows) == 0 || a.UnavailableReason != "" {
			t.Fatalf("expected preserved healthy windows after api-call failure, got %+v", a)
		}
	}
	apiCallDown = false

	// Simulate auth-files hub outage: SourceErrors reports the HTTP 503 error.
	hubUp = false
	snapDown := svc.Limits(context.Background(), true)
	if len(snapDown.SourceErrors) == 0 {
		t.Fatalf("expected SourceErrors on auth-files outage, got accs=%d errs=%v",
			len(snapDown.Accounts), snapDown.SourceErrors)
	}
	hubUp = true

	res, err := svc.ConsumeResetCredit(context.Background(), kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderCodex,
		SourceID:  "hub-a",
		AccountID: "f-codex",
		CreditID:  "cr-hub-1",
	})
	if err != nil || res.Outcome != "reset" {
		t.Fatalf("expected hub credit reset outcome, got (%+v, %v)", res, err)
	}
	if len(gotRedeemReqID) != 36 || gotRedeemReqID[14] != '5' {
		t.Fatalf("expected UUIDv5 idempotency key, got %q", gotRedeemReqID)
	}
	if resetQuotaAuthIdx != "idx-codex" {
		t.Fatalf("expected reset-quota auth_index idx-codex, got %q", resetQuotaAuthIdx)
	}
}

func TestLimitsFallsBackToFreshCodexRolloutWhenLiveProbeFails(t *testing.T) {
	now := time.Date(2026, 11, 24, 7, 32, 0, 0, time.UTC)
	eventTS := now.Add(-2 * time.Minute).Format(time.RFC3339)
	futureReset := now.Add(3*24*time.Hour + 10*time.Hour).Unix()
	pastReset := now.Add(-48 * time.Hour).Unix()

	jwtPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"or@icloud.com","https://api.openai.com/auth":{"chatgpt_account_id":"ws-local-1","chatgpt_plan_type":"prolite"}}`))
	authJSON := `{"auth_mode":"chatgpt","tokens":{"id_token":"hdr.` + jwtPayload + `.sig","account_id":"ws-local-1"}}`

	writeRollout := func(t *testing.T, codexHome, ts string, resetsAt int64, mtime time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(codexHome, "sessions", "2026", "11", "24"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(authJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		rolloutPath := filepath.Join(codexHome, "sessions", "2026", "11", "24", "rollout-1.jsonl")
		line := fmt.Sprintf(
			`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","plan_type":"prolite","primary":{"used_percent":79.0,"window_minutes":10080,"resets_at":%d},"credits":{"has_credits":true,"unlimited":false,"balance":"9442.792826"}}}}`+"\n",
			ts, resetsAt,
		)
		if err := os.WriteFile(rolloutPath, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(rolloutPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	makeSvc := func(t *testing.T, codexHome string, providerFn func(context.Context, bool) []kongproto.ProviderAccountLimits) *Manager {
		t.Helper()
		tmp := t.TempDir()
		svc := New(Options{
			HomeDir: tmp,
			Now:     func() time.Time { return now },
			Env: map[string]string{
				"CODEX_HOME":                  codexHome,
				"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "claude"),
				"GROK_HOME":                   filepath.Join(tmp, "grok"),
				"OPENCODE_DATA_DIR":           filepath.Join(tmp, "opencode"),
				"ANTIGRAVITY_DATA_DIR":        filepath.Join(tmp, "antigravity"),
				"ANTIGRAVITY_TOKEN_FILE":      "none",
				"CURSOR_STATE_DB":             "off",
				"CURSOR_USAGE_DISABLE":        "1",
				"CLAUDE_USAGE_LIMITS_DISABLE": "1",
				"GROK_LIMITS_DISABLE":         "1",
				"OPENCODE_LIMITS_DISABLE":     "1",
			},
			CodexLimitsProvider: providerFn,
		})

		return svc
	}

	t.Run("uses fresh rollout limits when live Codex probe fails", func(t *testing.T) {
		codexHome := filepath.Join(t.TempDir(), "codex")
		writeRollout(t, codexHome, eventTS, futureReset, now.Add(-2*time.Minute))
		svc := makeSvc(t, codexHome, func(context.Context, bool) []kongproto.ProviderAccountLimits {
			return []kongproto.ProviderAccountLimits{{
				Driver:            kongproto.ProviderCodex,
				AccountKey:        "or@icloud.com",
				Email:             "or@icloud.com",
				WorkspaceID:       "ws-local-1",
				AuthMode:          "chatgpt",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: "probeFailed",
				Message:           `account/rateLimits/read: rpc error: code=-32603 message="failed to fetch codex rate limits: error sending request for url (https://chatgpt.com/backend-api/wham/usage)"`,
			}}
		})
		snap := svc.Limits(context.Background(), true)
		if len(snap.Accounts) != 1 {
			t.Fatalf("expected 1 codex account, got %+v", snap.Accounts)
		}
		acc := snap.Accounts[0]
		if acc.UnavailableReason != "" || acc.Message != "" {
			t.Fatalf("expected rollout fallback to clear probeFailed error, got %+v", acc)
		}
		if len(acc.Windows) != 1 || acc.Windows[0].UsedPercent != 79 {
			t.Fatalf("expected rollout weekly window at 79%%, got %+v", acc.Windows)
		}
		if acc.Credits == nil || acc.Credits.Balance != "9442.79" {
			t.Fatalf("expected rollout credits 9442.79, got %+v", acc.Credits)
		}
		if acc.CheckedAt != eventTS {
			t.Fatalf("expected rollout event timestamp %q for CheckedAt (not fake now), got %q", eventTS, acc.CheckedAt)
		}
	})

	t.Run("keeps probeFailed when rollout limits are stale and expired", func(t *testing.T) {
		codexHome := filepath.Join(t.TempDir(), "codex")
		staleTS := now.Add(-72 * time.Hour).Format(time.RFC3339)
		writeRollout(t, codexHome, staleTS, pastReset, now.Add(-72*time.Hour))
		svc := makeSvc(t, codexHome, func(context.Context, bool) []kongproto.ProviderAccountLimits {
			return []kongproto.ProviderAccountLimits{{
				Driver:            kongproto.ProviderCodex,
				AccountKey:        "or@icloud.com",
				Email:             "or@icloud.com",
				WorkspaceID:       "ws-local-1",
				AuthMode:          "chatgpt",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: "probeFailed",
				Message:           "account/rateLimits/read: error sending request",
			}}
		})
		snap := svc.Limits(context.Background(), true)
		if len(snap.Accounts) != 1 || snap.Accounts[0].UnavailableReason != "probeFailed" {
			t.Fatalf("expected stale rollout to be ignored and probeFailed preserved, got %+v", snap.Accounts)
		}
	})

	t.Run("does not replace apiKey unavailable state with rollout limits", func(t *testing.T) {
		codexHome := filepath.Join(t.TempDir(), "codex")
		writeRollout(t, codexHome, eventTS, futureReset, now.Add(-2*time.Minute))
		svc := makeSvc(t, codexHome, func(context.Context, bool) []kongproto.ProviderAccountLimits {
			return []kongproto.ProviderAccountLimits{{
				Driver:            kongproto.ProviderCodex,
				AccountKey:        "codex-default",
				AuthMode:          "apikey",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: "apiKey",
			}}
		})
		snap := svc.Limits(context.Background(), true)
		if len(snap.Accounts) != 1 || snap.Accounts[0].UnavailableReason != "apiKey" || len(snap.Accounts[0].Windows) != 0 {
			t.Fatalf("expected apiKey state preserved, got %+v", snap.Accounts)
		}
	})
}

func TestCachedLimitsZeroIO(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	svc := New(Options{
		HostID:  "hostid:test",
		HomeDir: tmp,
		Now:     func() time.Time { return now },
	})
	svc.mu.Lock()
	svc.claude.lastLimits = []kongproto.ProviderAccountLimits{{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:a@example.com",
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100}},
	}}
	svc.hub.lastLimits = []kongproto.ProviderAccountLimits{{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "hub:b@example.com",
		SourceID:   "hub-1",
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 40}},
	}}
	svc.mu.Unlock()

	got := svc.CachedLimits()
	if len(got) != 2 {
		t.Fatalf("expected 2 cached limits, got %+v", got)
	}
	got[0].Windows[0].UsedPercent = 0
	if svc.CachedLimits()[0].Windows[0].UsedPercent != 100 {
		t.Fatalf("CachedLimits returned aliased Windows slice")
	}
}
