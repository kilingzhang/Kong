package usagesvc

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newGrokTestService(t *testing.T, tmp, grokHome string, client *http.Client, extraEnv map[string]string, now time.Time) *Service {
	t.Helper()
	env := map[string]string{
		"CODEX_HOME":                  filepath.Join(tmp, "none-codex"),
		"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "none-claude"),
		"CLAUDE_USAGE_LIMITS_DISABLE": "1",
		"GROK_HOME":                   grokHome,
		"OPENCODE_DATA_DIR":           filepath.Join(tmp, "none-oc"),
		"OPENCODE_DB":                 filepath.Join(tmp, "none-oc", "opencode.db"),
		"MUSE_HOME":                   filepath.Join(tmp, "none-muse"),
		"CURSOR_STATE_DB":             "off",
		"CURSOR_USAGE_DISABLE":        "1",
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state"),
		HostID:            "hostid:grok-test",
		HomeDir:           tmp,
		HTTPClient:        client,
		AllowNetworkFetch: true,
		Env:               env,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New usagesvc: %v", err)
	}
	return svc
}

func TestGrokOIDCProactiveRefreshAndPersist(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	var tokenCalls atomic.Int32
	var gotForm map[string]string
	var billingAuthHeader, billingTokenAuthHeader string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls.Add(1)
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotForm = map[string]string{
				"grant_type":     r.Form.Get("grant_type"),
				"client_id":      r.Form.Get("client_id"),
				"refresh_token":  r.Form.Get("refresh_token"),
				"principal_type": r.Form.Get("principal_type"),
				"principal_id":   r.Form.Get("principal_id"),
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "fresh-oidc-access-token",
				"refresh_token": "rotated-oidc-refresh-token",
				"expires_in":    21600,
			})
		case "/v1/billing":
			billingAuthHeader = r.Header.Get("Authorization")
			billingTokenAuthHeader = r.Header.Get("X-XAI-Token-Auth")
			if billingAuthHeader != "Bearer fresh-oidc-access-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":"Invalid or expired credentials"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 42.5,
					"currentPeriod": map[string]any{
						"type":  "USAGE_PERIOD_TYPE_MONTHLY",
						"start": now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(20 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	if err := os.MkdirAll(grokHome, 0o700); err != nil {
		t.Fatal(err)
	}
	authPath := filepath.Join(grokHome, "auth.json")
	initialAuth := `{
  "https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
    "key": "expired-oidc-access-token",
    "auth_mode": "oidc",
    "create_time": "2026-10-16T02:19:40.358563Z",
    "user_id": "user-123",
    "email": "grok-oidc@example.com",
    "principal_type": "User",
    "principal_id": "user-123",
    "team_id": "team-456",
    "coding_data_retention_opt_out": true,
    "refresh_token": "old-oidc-refresh-token",
    "expires_at": "2026-10-16T08:19:40.358563Z",
    "oidc_issuer": "https://auth.x.ai",
    "oidc_client_id": "b1a00492-073a-47ea-816f-4c329264a828"
  },
  "https://other.scope": {
    "key": "preserve-me"
  }
}`
	if err := os.WriteFile(authPath, []byte(initialAuth), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := newGrokTestService(t, tmp, grokHome, srv.Client(), map[string]string{
		"GROK_USAGE_URL":      srv.URL + "/v1/billing",
		"GROK_OIDC_TOKEN_URL": srv.URL + "/oauth2/token",
	}, now)

	accounts := svc.probeGrokLimits(context.Background(), true)
	if len(accounts) != 1 {
		t.Fatalf("expected 1 grok account, got %+v", accounts)
	}
	acc := accounts[0]
	if acc.UnavailableReason != "" || len(acc.Windows) != 1 || math.Abs(acc.Windows[0].UsedPercent-42.5) > 0.01 {
		t.Fatalf("expected refreshed 42.5%% window, got %+v", acc)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected 1 token refresh call, got %d", tokenCalls.Load())
	}
	if gotForm["grant_type"] != "refresh_token" ||
		gotForm["client_id"] != defaultGrokOIDCClientID ||
		gotForm["refresh_token"] != "old-oidc-refresh-token" ||
		gotForm["principal_type"] != "User" ||
		gotForm["principal_id"] != "user-123" {
		t.Fatalf("unexpected OIDC refresh form params: %+v", gotForm)
	}
	if billingTokenAuthHeader != "" {
		t.Fatalf("expected no X-XAI-Token-Auth header for OIDC credential, got %q", billingTokenAuthHeader)
	}

	// Verify auth.json was atomically updated with rotated tokens while preserving unknown fields and sibling scopes.
	info, err := os.Stat(authPath)
	if err != nil {
		t.Fatalf("stat updated auth.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected auth.json mode 0600, got %o", info.Mode().Perm())
	}
	updatedRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read updated auth.json: %v", err)
	}
	var updatedDoc map[string]map[string]any
	if err := json.Unmarshal(updatedRaw, &updatedDoc); err != nil {
		t.Fatalf("unmarshal updated auth.json: %v", err)
	}
	entry := updatedDoc[defaultGrokOIDCScopeKey]
	if entry["key"] != "fresh-oidc-access-token" {
		t.Fatalf("expected persisted access token, got %v", entry["key"])
	}
	if entry["refresh_token"] != "rotated-oidc-refresh-token" {
		t.Fatalf("expected persisted rotated refresh_token, got %v", entry["refresh_token"])
	}
	if entry["team_id"] != "team-456" || entry["coding_data_retention_opt_out"] != true {
		t.Fatalf("expected unknown fields preserved, got %+v", entry)
	}
	if updatedDoc["https://other.scope"]["key"] != "preserve-me" {
		t.Fatalf("expected sibling scope preserved, got %+v", updatedDoc["https://other.scope"])
	}
	expStr, _ := entry["expires_at"].(string)
	expTime, okExp := parseISO8601Strict(expStr)
	if !okExp || !expTime.Equal(now.Add(6*time.Hour)) {
		t.Fatalf("expected expires_at %v, got %q", now.Add(6*time.Hour), expStr)
	}

	// A subsequent forced refresh should use the persisted fresh token without hitting /oauth2/token again.
	accounts2 := svc.probeGrokLimits(context.Background(), true)
	if len(accounts2) != 1 || len(accounts2[0].Windows) != 1 {
		t.Fatalf("expected second probe to succeed, got %+v", accounts2)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected no second token refresh after persistence, got %d calls", tokenCalls.Load())
	}
}

func TestGrokOIDCReactiveRefreshOn401(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	var tokenCalls atomic.Int32
	var billingCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "reissued-token",
				"refresh_token": "reissued-rt",
				"expires_in":    3600,
			})
		case "/v1/billing":
			billingCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer reissued-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":"Invalid or expired credentials"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 12.0,
					"currentPeriod": map[string]any{
						"type":  "WEEKLY",
						"start": now.Add(-2 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(5 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	_ = os.MkdirAll(grokHome, 0o700)
	// Token appears unexpired locally, but server rejects it with 401.
	_ = os.WriteFile(filepath.Join(grokHome, "auth.json"), []byte(`{
		"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
			"key": "revoked-early-token",
			"auth_mode": "oidc",
			"email": "grok@example.com",
			"refresh_token": "valid-rt",
			"expires_at": "2026-11-22T23:00:00Z"
		}
	}`), 0o600)

	svc := newGrokTestService(t, tmp, grokHome, srv.Client(), map[string]string{
		"GROK_USAGE_URL":      srv.URL + "/v1/billing",
		"GROK_OIDC_TOKEN_URL": srv.URL + "/oauth2/token",
	}, now)

	accounts := svc.probeGrokLimits(context.Background(), true)
	if len(accounts) != 1 || len(accounts[0].Windows) != 1 || math.Abs(accounts[0].Windows[0].UsedPercent-12.0) > 0.01 {
		t.Fatalf("expected reactive 401 refresh to succeed, got %+v", accounts)
	}
	if billingCalls.Load() != 2 || tokenCalls.Load() != 1 {
		t.Fatalf("expected 2 billing calls and 1 token call, got billing=%d token=%d", billingCalls.Load(), tokenCalls.Load())
	}
}

func TestGrokOIDCAdoptsSiblingRefreshUnderLock(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls.Add(1)
			http.Error(w, "should not be called when sibling refreshed", http.StatusInternalServerError)
		case "/v1/billing":
			if r.Header.Get("Authorization") != "Bearer sibling-fresh-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 55.0,
					"currentPeriod": map[string]any{
						"type":  "MONTHLY",
						"start": now.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(25 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		}
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	_ = os.MkdirAll(grokHome, 0o700)
	authPath := filepath.Join(grokHome, "auth.json")
	_ = os.WriteFile(authPath, []byte(`{
		"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
			"key": "stale-token",
			"auth_mode": "oidc",
			"email": "grok@example.com",
			"refresh_token": "stale-rt",
			"expires_at": "2026-10-16T08:00:00Z"
		}
	}`), 0o600)

	// Simulate a sibling Grok CLI holding auth.json.lock, refreshing auth.json, then releasing lock.
	siblingLock, err := acquireGrokAuthLock(context.Background(), authPath, now, 2*time.Second)
	if err != nil {
		t.Fatalf("acquire sibling lock: %v", err)
	}
	go func() {
		time.Sleep(120 * time.Millisecond)
		_ = os.WriteFile(authPath, []byte(`{
			"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
				"key": "sibling-fresh-token",
				"auth_mode": "oidc",
				"email": "grok@example.com",
				"refresh_token": "sibling-new-rt",
				"expires_at": "2026-11-23T00:00:00Z"
			}
		}`), 0o600)
		_ = siblingLock.Close()
	}()

	svc := newGrokTestService(t, tmp, grokHome, srv.Client(), map[string]string{
		"GROK_USAGE_URL":      srv.URL + "/v1/billing",
		"GROK_OIDC_TOKEN_URL": srv.URL + "/oauth2/token",
	}, now)

	accounts := svc.probeGrokLimits(context.Background(), true)
	if len(accounts) != 1 || len(accounts[0].Windows) != 1 || math.Abs(accounts[0].Windows[0].UsedPercent-55.0) > 0.01 {
		t.Fatalf("expected adopted sibling token to succeed, got %+v", accounts)
	}
	if tokenCalls.Load() != 0 {
		t.Fatalf("expected 0 token calls when sibling refreshed under lock, got %d", tokenCalls.Load())
	}
}

func TestGrokOIDCPermanentInvalidGrantAvoidsRepeatCallsAndRecoversOnRelogin(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid or unknown refresh token"}`)
		case "/v1/billing":
			if r.Header.Get("Authorization") != "Bearer relogin-fresh-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 7.5,
					"currentPeriod": map[string]any{
						"type":  "MONTHLY",
						"start": now.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(29 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		}
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	_ = os.MkdirAll(grokHome, 0o700)
	authPath := filepath.Join(grokHome, "auth.json")
	_ = os.WriteFile(authPath, []byte(`{
		"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
			"key": "expired-token",
			"auth_mode": "oidc",
			"email": "expired@example.com",
			"refresh_token": "dead-rt",
			"expires_at": "2026-10-16T08:00:00Z"
		}
	}`), 0o600)

	svc := newGrokTestService(t, tmp, grokHome, srv.Client(), map[string]string{
		"GROK_USAGE_URL":      srv.URL + "/v1/billing",
		"GROK_OIDC_TOKEN_URL": srv.URL + "/oauth2/token",
	}, now)

	accounts1 := svc.probeGrokLimits(context.Background(), true)
	if len(accounts1) != 1 || accounts1[0].UnavailableReason != "authUnavailable" || !strings.Contains(accounts1[0].Message, "grok login") {
		t.Fatalf("expected actionable authUnavailable message on invalid_grant, got %+v", accounts1)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected 1 token refresh attempt, got %d", tokenCalls.Load())
	}

	// Second probe with identical dead auth.json must not hammer /oauth2/token again.
	accounts2 := svc.probeGrokLimits(context.Background(), true)
	if len(accounts2) != 1 || accounts2[0].UnavailableReason != "authUnavailable" {
		t.Fatalf("expected cached permanent authUnavailable, got %+v", accounts2)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected 0 repeat token calls for dead refresh token, got %d total", tokenCalls.Load())
	}

	// Simulate user running `grok login`: new valid credential immediately recovers.
	_ = os.WriteFile(authPath, []byte(`{
		"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
			"key": "relogin-fresh-token",
			"auth_mode": "oidc",
			"email": "expired@example.com",
			"refresh_token": "new-live-rt",
			"expires_at": "2026-11-23T00:00:00Z"
		}
	}`), 0o600)

	accounts3 := svc.probeGrokLimits(context.Background(), true)
	if len(accounts3) != 1 || len(accounts3[0].Windows) != 1 || math.Abs(accounts3[0].Windows[0].UsedPercent-7.5) > 0.01 {
		t.Fatalf("expected immediate recovery after grok login, got %+v", accounts3)
	}
}

func TestGrokLegacySessionHeaderAnd401Message(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	legacyMode := "ok"
	var gotTokenAuthHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTokenAuthHeader = r.Header.Get("X-XAI-Token-Auth")
		if legacyMode == "401" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"Invalid or expired credentials"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"config": map[string]any{
				"creditUsagePercent": 21.0,
				"currentPeriod": map[string]any{
					"type":  "MONTHLY",
					"start": now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
					"end":   now.Add(20 * 24 * time.Hour).Format(time.RFC3339),
				},
			},
		})
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	_ = os.MkdirAll(grokHome, 0o700)
	_ = os.WriteFile(filepath.Join(grokHome, "auth.json"), []byte(`{
		"https://accounts.x.ai/sign-in": {
			"key": "legacy-session-token",
			"auth_mode": "oauth",
			"email": "legacy@example.com"
		}
	}`), 0o600)

	svc := newGrokTestService(t, tmp, grokHome, srv.Client(), map[string]string{
		"GROK_USAGE_URL": srv.URL + "/v1/billing",
	}, now)

	accounts := svc.probeGrokLimits(context.Background(), true)
	if len(accounts) != 1 || len(accounts[0].Windows) != 1 {
		t.Fatalf("expected legacy session probe success, got %+v", accounts)
	}
	if gotTokenAuthHeader != "xai-grok-cli" {
		t.Fatalf("expected X-XAI-Token-Auth: xai-grok-cli for legacy session, got %q", gotTokenAuthHeader)
	}

	legacyMode = "401"
	accounts401 := svc.probeGrokLimits(context.Background(), true)
	if len(accounts401) != 1 || accounts401[0].UnavailableReason != "authUnavailable" || !strings.Contains(accounts401[0].Message, "grok login") {
		t.Fatalf("expected authUnavailable on legacy 401, got %+v", accounts401)
	}
}

func TestGrokOIDCEnvInMemoryRefreshCache(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "env-refreshed-token",
				"refresh_token": "env-rotated-rt",
				"expires_in":    7200,
			})
		case "/v1/billing":
			if r.Header.Get("Authorization") != "Bearer env-refreshed-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 64.0,
					"currentPeriod": map[string]any{
						"type":  "MONTHLY",
						"start": now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(20 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		}
	}))
	defer srv.Close()

	svc := newGrokTestService(t, tmp, filepath.Join(tmp, "unused-grok"), srv.Client(), map[string]string{
		"GROK_USAGE_URL":      srv.URL + "/v1/billing",
		"GROK_OIDC_TOKEN_URL": srv.URL + "/oauth2/token",
		"GROK_AUTH": `{
			"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
				"key": "env-expired-token",
				"auth_mode": "oidc",
				"email": "env@example.com",
				"refresh_token": "env-rt",
				"expires_at": "2026-10-16T08:00:00Z"
			}
		}`,
	}, now)

	a1 := svc.probeGrokLimits(context.Background(), true)
	a2 := svc.probeGrokLimits(context.Background(), true)
	if len(a1) != 1 || len(a1[0].Windows) != 1 || len(a2) != 1 || len(a2[0].Windows) != 1 {
		t.Fatalf("expected both env probes to succeed, got %+v / %+v", a1, a2)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("expected 1 in-memory cached OIDC refresh call, got %d", tokenCalls.Load())
	}
}

func TestGrokLimitsSkipsWhenCLIUninstalled(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 24, 1, 0, 0, 0, time.UTC)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	if err := os.MkdirAll(filepath.Join(grokHome, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Leftover internal agent binary and expired auth.json after `grok` CLI was uninstalled.
	if err := os.WriteFile(filepath.Join(grokHome, "bin", "agent"), []byte("leftover"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(grokHome, "auth.json"), []byte(`{
		"https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828": {
			"key": "expired-token",
			"auth_mode": "oidc",
			"email": "uninstalled@example.com",
			"refresh_token": "dead-rt",
			"expires_at": "2026-10-16T08:00:00Z"
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	installed := false
	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state"),
		HostID:            "hostid:grok-uninstalled",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		GrokBinaryResolver: func(context.Context) string {
			if installed {
				return "/usr/local/bin/grok"
			}
			return ""
		},
		Env: map[string]string{
			"GROK_HOME":           grokHome,
			"GROK_USAGE_URL":      srv.URL + "/v1/billing",
			"GROK_OIDC_TOKEN_URL": srv.URL + "/oauth2/token",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := svc.probeGrokLimits(context.Background(), true); len(got) != 0 {
		t.Fatalf("expected no Grok limits/errors when CLI is uninstalled, got %+v", got)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests when Grok CLI is uninstalled, got %d", hits.Load())
	}

	// Simulate CLI installed -> probes and caches error; uninstalling CLI clears cache immediately.
	installed = true
	if got := svc.probeGrokLimits(context.Background(), true); len(got) != 1 || got[0].UnavailableReason != "authUnavailable" {
		t.Fatalf("expected authUnavailable when CLI is installed with expired creds, got %+v", got)
	}
	installed = false
	if got := svc.probeGrokLimits(context.Background(), false); len(got) != 0 {
		t.Fatalf("expected cached Grok limits/errors to clear once CLI is uninstalled, got %+v", got)
	}
}
