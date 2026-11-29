package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func TestUsageRPCsAndLiveRateLimits(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}

	tmp := t.TempDir()
	codexHome := filepath.Join(tmp, "codex")
	claudeHome := filepath.Join(tmp, "claude")
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	t.Setenv("GROK_HOME", filepath.Join(tmp, "grok"))
	t.Setenv("OPENCODE_DATA_DIR", filepath.Join(tmp, "opencode"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", filepath.Join(tmp, "pi"))
	t.Setenv("ANTIGRAVITY_DATA_DIR", filepath.Join(tmp, "antigravity"))
	t.Setenv("ANTIGRAVITY_TOKEN_FILE", "none")

	sessDir := filepath.Join(codexHome, "sessions", "2026", "11", "18")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ts := now.Add(-15 * time.Minute).Format(time.RFC3339)
	rollout := filepath.Join(sessDir, "rollout-1.jsonl")
	lines := `{"timestamp":"` + ts + `","type":"session_meta","payload":{"id":"s1","model_provider":"openai"}}` + "\n" +
		`{"timestamp":"` + ts + `","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-5.4"}}` + "\n" +
		`{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":1100},"total_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":1100}}}}` + "\n"
	if err := os.WriteFile(rollout, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}

	resetSec := now.Add(2 * time.Hour).Unix()
	weekSec := now.Add(48 * time.Hour).Unix()
	transport := &stubCodexTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any = map[string]any{}
		switch req.Method {
		case "account/read":
			result = map[string]any{
				"requiresOpenaiAuth": false,
				"account": map[string]any{
					"type":          "chatgpt",
					"email":         "usage@example.com",
					"workspaceName": "Acme Corp",
					"planType":      "plus",
				},
			}
		case "account/rateLimits/read":
			result = map[string]any{
				"accountId": "acct-123",
				"rateLimits": map[string]any{
					"limitId":  "codex",
					"planType": "plus",
					"credits": map[string]any{
						"hasCredits": true,
						"unlimited":  false,
						"balance":    "19368.5053991671",
					},
					"primary": map[string]any{
						"usedPercent":        35,
						"resetsAt":           resetSec,
						"windowDurationMins": 300,
					},
					"secondary": map[string]any{
						"usedPercent":        15,
						"resetsAt":           weekSec,
						"windowDurationMins": 10080,
					},
				},
				"rateLimitResetCredits": map[string]any{
					"availableCount": 2,
					"credits": []any{
						map[string]any{
							"id":        "rc-1",
							"grantedAt": now.Unix(),
							"resetType": "codexRateLimits",
							"status":    "available",
							"expiresAt": weekSec,
						},
					},
				},
			}
		case "model/list":
			result = map[string]any{"data": []any{}}
		}
		raw, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: raw}, err
	}}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: filepath.Join(tmp, "state"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return transport, "/opt/homebrew/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	peer := &controlConn{outCh: make(chan []byte, 32)}
	srv.mu.Lock()
	srv.clients["peer-1"] = &clientState{ID: "peer-1", ActiveConn: peer}
	srv.mu.Unlock()

	ctx := context.Background()
	call := func(method string, in any, out any) {
		t.Helper()
		var rawIn json.RawMessage
		if in != nil {
			b, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			rawIn = b
		}
		rawOut, apiErr := srv.dispatchMethod(ctx, peer, kongproto.Principal{Kind: "peer"}, method, rawIn)
		if apiErr != nil {
			t.Fatalf("%s failed: %+v", method, apiErr)
		}
		if out != nil {
			if err := json.Unmarshal(rawOut, out); err != nil {
				t.Fatalf("unmarshal %s: %v", method, err)
			}
		}
	}

	// 1. usage.summary
	win := kongproto.MakeWindow(7, now, time.UTC)
	var sum kongproto.Summary
	call("usage.summary", win.ToInput(false), &sum)
	if len(sum.Buckets) != 1 || sum.Buckets[0].Totals.Total() != 1100 {
		t.Fatalf("unexpected usage.summary buckets: %+v", sum.Buckets)
	}

	// 2. usage.settings.update + broadcast
	aliasTarget := "gpt-5.4"
	var settingsOut kongproto.UsageSettings
	call("usage.settings.update", kongproto.UsageSettingsPatch{
		PriceOverrides: map[string]*kongproto.ModelPriceOverride{
			"gpt-5.4": {InputCostPerMillionTokens: 10, OutputCostPerMillionTokens: 20},
		},
		ModelAliases: map[string]*string{
			"legacy-model": &aliasTarget,
		},
	}, &settingsOut)
	if settingsOut.PriceOverrides["gpt-5.4"].InputCostPerMillionTokens != 10 {
		t.Fatalf("unexpected usage.settings.update: %+v", settingsOut)
	}

	// Verify custom price override took effect in usage.summary
	var sumOverridden kongproto.Summary
	call("usage.summary", win.ToInput(false), &sumOverridden)
	// 800 uncached + 200 cached (fallback input rate) = 1000 * 10/M = 0.01; 100 out * 20/M = 0.002 => 0.012
	if len(sumOverridden.Buckets) != 1 || sumOverridden.Buckets[0].CostUSD < 0.0119 || sumOverridden.Buckets[0].CostUSD > 0.0121 {
		t.Fatalf("overridden summary cost = %+v, want ~0.012", sumOverridden.Buckets)
	}

	// 3. usage.limits
	var lim kongproto.LimitsSnapshot
	call("usage.limits", map[string]bool{"refresh": true}, &lim)
	if len(lim.Accounts) != 1 || len(lim.Accounts[0].Windows) != 2 {
		t.Fatalf("unexpected usage.limits: %+v", lim)
	}
	if !lim.Accounts[0].SubscriptionSharing || lim.Accounts[0].ResetCredits == nil || lim.Accounts[0].ResetCredits.AvailableCount != 2 {
		t.Fatalf("missing sharing or resetCredits: %+v", lim.Accounts[0])
	}
	if lim.Accounts[0].Credits == nil || !lim.Accounts[0].Credits.HasCredits || lim.Accounts[0].Credits.Balance != "19368.51" {
		t.Fatalf("unexpected account credits from usage.limits: %+v", lim.Accounts[0].Credits)
	}

	// 4. Live account/rateLimits/updated notification -> account_rate_limits_updated broadcast
	for len(peer.outCh) > 0 {
		<-peer.outCh
	}
	transport.emitNotify(ctx, "account/rateLimits/updated", map[string]any{
		"rateLimits": map[string]any{
			"limitId": "codex",
			"primary": map[string]any{"usedPercent": 52, "resetsAt": resetSec, "windowDurationMins": 300},
		},
	})
	deadline := time.After(2 * time.Second)
	gotEvent := false
	for !gotEvent {
		select {
		case msgBytes := <-peer.outCh:
			var ev kongproto.EventMessage
			if json.Unmarshal(msgBytes, &ev) == nil && ev.Payload.Type == "account_rate_limits_updated" {
				var acct kongproto.ProviderAccountLimits
				if err := json.Unmarshal(ev.Payload.Payload, &acct); err != nil {
					t.Fatal(err)
				}
				if len(acct.Windows) > 0 && acct.Windows[0].UsedPercent == 52 {
					gotEvent = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for account_rate_limits_updated broadcast")
		}
	}

	// 5. Credits-only change (windows unchanged at 52%) MUST broadcast immediately in real time.
	transport.emitNotify(ctx, "account/rateLimits/updated", map[string]any{
		"rateLimits": map[string]any{
			"limitId": "codex",
			"primary": map[string]any{"usedPercent": 52, "resetsAt": resetSec, "windowDurationMins": 300},
			"credits": map[string]any{
				"hasCredits": true,
				"unlimited":  false,
				"balance":    "19366.2485791671",
			},
		},
	})
	deadline = time.After(2 * time.Second)
	gotCreditsEvent := false
	for !gotCreditsEvent {
		select {
		case msgBytes := <-peer.outCh:
			var ev kongproto.EventMessage
			if json.Unmarshal(msgBytes, &ev) == nil && ev.Payload.Type == "account_rate_limits_updated" {
				var acct kongproto.ProviderAccountLimits
				if err := json.Unmarshal(ev.Payload.Payload, &acct); err != nil {
					t.Fatal(err)
				}
				if acct.Credits != nil && acct.Credits.Balance == "19366.25" {
					gotCreditsEvent = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for credits-only account_rate_limits_updated broadcast")
		}
	}

	// Emitting sub-cent equivalent credits snapshot again should NOT broadcast (dirty-checked!)
	transport.emitNotify(ctx, "account/rateLimits/updated", map[string]any{
		"rateLimits": map[string]any{
			"limitId": "codex",
			"primary": map[string]any{"usedPercent": 52, "resetsAt": resetSec, "windowDurationMins": 300},
			"credits": map[string]any{
				"hasCredits": true,
				"unlimited":  false,
				"balance":    "19366.2491",
			},
		},
	})
	select {
	case msgBytes := <-peer.outCh:
		var ev kongproto.EventMessage
		if json.Unmarshal(msgBytes, &ev) == nil && ev.Payload.Type == "account_rate_limits_updated" {
			t.Fatalf("unexpected duplicate account_rate_limits_updated broadcast: %s", string(msgBytes))
		}
	case <-time.After(150 * time.Millisecond):
	}
}

func TestUsageHubsSettingsAndConsumeResetCreditRPC(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}

	tmp := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(tmp, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "claude"))
	t.Setenv("GROK_HOME", filepath.Join(tmp, "grok"))
	t.Setenv("OPENCODE_DATA_DIR", filepath.Join(tmp, "opencode"))
	t.Setenv("MUSE_HOME", filepath.Join(tmp, "muse"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", filepath.Join(tmp, "pi"))
	t.Setenv("ANTIGRAVITY_DATA_DIR", filepath.Join(tmp, "antigravity"))
	t.Setenv("ANTIGRAVITY_TOKEN_FILE", "none")
	t.Setenv("CURSOR_STATE_DB", "off")
	t.Setenv("CURSOR_USAGE_DISABLE", "1")
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	t.Setenv("GROK_LIMITS_DISABLE", "1")
	t.Setenv("OPENCODE_LIMITS_DISABLE", "1")

	var (
		resetQuotaCalled bool
		hubConsumeCalled bool
		codexRedeemID    string
	)
	futureExp := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mgmt-secret-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{{
					"id":         "auth-codex-1",
					"auth_index": "idx-1",
					"provider":   "codex",
					"email":      "hub@example.com",
					"id_token": map[string]any{
						"chatgpt_account_id": "hub-acct-1",
						"chatgpt_plan_type":  "pro",
					},
				}},
			})
		case "/v0/management/api-call":
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case strings.HasSuffix(req.URL, "/wham/usage"):
				body, _ := json.Marshal(map[string]any{
					"plan_type": "pro",
					"rate_limit": map[string]any{
						"primary_window": map[string]any{
							"used_percent":         40,
							"limit_window_seconds": 18000,
						},
					},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits"):
				body, _ := json.Marshal(map[string]any{
					"credits": []map[string]any{{
						"id":         "rc-hub-1",
						"status":     "available",
						"reset_type": "codex_rate_limits",
						"expires_at": futureExp,
					}},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits/consume"):
				hubConsumeCalled = true
				body, _ := json.Marshal(map[string]any{"code": "reset"})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			default:
				http.NotFound(w, r)
			}
		case "/v0/management/reset-quota":
			resetQuotaCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()

	resetSec := time.Now().UTC().Add(2 * time.Hour).Unix()
	transport := &stubCodexTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"userAgent": "kong-test"}
		case "account/read":
			result = map[string]any{
				"account": map[string]any{
					"type":  "chatgpt",
					"email": "native@example.com",
				},
			}
		case "account/rateLimits/read":
			result = map[string]any{
				"accountId": "native-acct-1",
				"rateLimits": map[string]any{
					"limitId": "codex",
					"primary": map[string]any{"usedPercent": 80, "resetsAt": resetSec, "windowDurationMins": 300},
				},
			}
		case "account/rateLimitResetCredit/consume":
			var p struct {
				IdempotencyKey string `json:"idempotencyKey"`
			}
			_ = json.Unmarshal(req.Params, &p)
			codexRedeemID = p.IdempotencyKey
			result = map[string]any{"outcome": "reset"}
		case "model/list":
			result = map[string]any{"data": []any{}}
		}
		raw, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: raw}, err
	}}
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: filepath.Join(tmp, "state"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return transport, "/opt/homebrew/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	peer := &controlConn{outCh: make(chan []byte, 32)}
	ctx := context.Background()
	call := func(method string, in any, out any) {
		t.Helper()
		rawIn, _ := json.Marshal(in)
		rawOut, apiErr := srv.dispatchMethod(ctx, peer, kongproto.Principal{Kind: "peer"}, method, rawIn)
		if apiErr != nil {
			t.Fatalf("%s failed: %+v", method, apiErr)
		}
		if out != nil {
			if err := json.Unmarshal(rawOut, out); err != nil {
				t.Fatalf("unmarshal %s: %v", method, err)
			}
		}
	}

	var updated kongproto.UsageSettings
	call("usage.settings.update", kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-1": {
				Kind:          "cliproxy",
				Label:         "Team Hub",
				URL:           hubSrv.URL,
				ManagementKey: "mgmt-secret-1",
				Enabled:       true,
			},
		},
	}, &updated)
	cfg1 := updated.LimitSources["hub-1"]
	if !cfg1.HasKey || cfg1.ManagementKey != "" || !cfg1.Enabled {
		t.Fatalf("expected redacted hub settings with HasKey=true, got %+v", cfg1)
	}

	gotSettings := srv.usage.Settings()
	if !gotSettings.LimitSources["hub-1"].HasKey || gotSettings.LimitSources["hub-1"].ManagementKey != "" {
		t.Fatalf("usage.Settings() leaked or dropped HasKey: %+v", gotSettings.LimitSources["hub-1"])
	}

	// Toggle Enabled false->true with empty ManagementKey and verify stored secret is preserved!
	call("usage.settings.update", kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-1": {Kind: "cliproxy", Label: "Team Hub", URL: hubSrv.URL, Enabled: false},
		},
	}, &updated)
	call("usage.settings.update", kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-1": {Kind: "cliproxy", Label: "Team Hub", URL: hubSrv.URL, Enabled: true},
		},
	}, &updated)

	var snap kongproto.LimitsSnapshot
	call("usage.limits", map[string]any{"refresh": true}, &snap)
	var hubAcc *kongproto.ProviderAccountLimits
	var nativeAcc *kongproto.ProviderAccountLimits
	for i := range snap.Accounts {
		if snap.Accounts[i].SourceID == "hub-1" {
			hubAcc = &snap.Accounts[i]
		} else if snap.Accounts[i].Driver == kongproto.ProviderCodex {
			nativeAcc = &snap.Accounts[i]
		}
	}
	if hubAcc == nil || hubAcc.HubAccountID != "auth-codex-1" || !hubAcc.Redeemable || hubAcc.ResetCredits == nil {
		t.Fatalf("expected hub Codex account with redeemable reset credit, got accounts=%+v errors=%+v", snap.Accounts, snap.SourceErrors)
	}
	if nativeAcc == nil {
		t.Fatalf("expected native Codex account alongside hub account")
	}

	var hubRes kongproto.ConsumeResetCreditResult
	call("usage.limits.consumeResetCredit", kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderCodex,
		SourceID:  "hub-1",
		AccountID: hubAcc.HubAccountID,
		CreditID:  hubAcc.ResetCredits.NextCreditID,
	}, &hubRes)
	if hubRes.Outcome != "reset" || !hubConsumeCalled || !resetQuotaCalled {
		t.Fatalf("unexpected hub redeem outcome=%+v consume=%v resetQuota=%v", hubRes, hubConsumeCalled, resetQuotaCalled)
	}

	var natRes kongproto.ConsumeResetCreditResult
	call("usage.limits.consumeResetCredit", kongproto.ConsumeResetCreditInput{
		Driver:     kongproto.ProviderCodex,
		AccountKey: nativeAcc.AccountKey,
		RequestID:  "nat-req-1",
	}, &natRes)
	if natRes.Outcome != "reset" || codexRedeemID != "nat-req-1" {
		t.Fatalf("unexpected native codex redeem=%+v id=%q", natRes, codexRedeemID)
	}

	// Remove hub via nil patch value.
	updated = kongproto.UsageSettings{}
	call("usage.settings.update", kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{"hub-1": nil},
	}, &updated)
	if len(updated.LimitSources) != 0 {
		t.Fatalf("expected hub removal, got %+v", updated.LimitSources)
	}
	gotSettings = srv.usage.Settings()
	if len(gotSettings.LimitSources) != 0 {
		t.Fatalf("expected hub removal in usage.Settings(), got %+v", gotSettings.LimitSources)
	}
}

func TestUsageLimitsUnprobedLiveNotificationDoesNotPoisonCache(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}

	tmp := t.TempDir()
	codexHome := filepath.Join(tmp, "codex")
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "claude"))
	t.Setenv("GROK_HOME", filepath.Join(tmp, "grok"))
	t.Setenv("OPENCODE_DATA_DIR", filepath.Join(tmp, "opencode"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", filepath.Join(tmp, "pi"))
	t.Setenv("ANTIGRAVITY_DATA_DIR", filepath.Join(tmp, "antigravity"))
	t.Setenv("ANTIGRAVITY_TOKEN_FILE", "none")
	t.Setenv("CURSOR_STATE_DB", "off")
	t.Setenv("CURSOR_USAGE_DISABLE", "1")
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	t.Setenv("GROK_LIMITS_DISABLE", "1")
	t.Setenv("OPENCODE_LIMITS_DISABLE", "1")

	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed auth.json to also verify fallback when account/read omits email.
	jwtPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"fallback@icloud.com","https://api.openai.com/auth":{"chatgpt_account_id":"ws-auth-1","chatgpt_plan_type":"pro"}}`))
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(`{"auth_mode":"chatgpt","tokens":{"id_token":"hdr.`+jwtPayload+`.sig","account_id":"ws-auth-1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	weekSec := now.Add(4*24*time.Hour + 23*time.Hour).Unix()
	var accountReadCalls, rateLimitsReadCalls int
	omitEmailInAccountRead := false

	transport := &stubCodexTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any = map[string]any{}
		switch req.Method {
		case "account/read":
			accountReadCalls++
			acct := map[string]any{
				"type":     "chatgpt",
				"planType": "pro",
			}
			if !omitEmailInAccountRead {
				acct["email"] = "or@icloud.com"
			}
			result = map[string]any{
				"requiresOpenaiAuth": false,
				"account":            acct,
			}
		case "account/rateLimits/read":
			rateLimitsReadCalls++
			result = map[string]any{
				"accountId": "acct-shared-1",
				"rateLimits": map[string]any{
					"limitId":  "codex",
					"planType": "pro",
					"credits": map[string]any{
						"hasCredits": true,
						"unlimited":  false,
						"balance":    "9442.79",
					},
					"secondary": map[string]any{
						"usedPercent":        21,
						"resetsAt":           weekSec,
						"windowDurationMins": 10080,
					},
				},
				"rateLimitResetCredits": map[string]any{
					"availableCount": 2,
				},
			}
		case "model/list":
			result = map[string]any{"data": []any{}}
		}
		raw, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: raw}, err
	}}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir: filepath.Join(tmp, "state"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return transport, "/opt/homebrew/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	peer := &controlConn{outCh: make(chan []byte, 32)}
	srv.mu.Lock()
	srv.clients["peer-1"] = &clientState{ID: "peer-1", ActiveConn: peer}
	srv.mu.Unlock()

	ctx := context.Background()
	// Ensure the Codex process is attached so the notification listener is registered,
	// simulating an active session before Usage -> Limits has ever been opened.
	_ = srv.agent.Status(ctx)
	for len(peer.outCh) > 0 {
		<-peer.outCh
	}

	// 1. Live notification arrives BEFORE any usage.limits probe.
	transport.emitNotify(ctx, "account/rateLimits/updated", map[string]any{
		"rateLimits": map[string]any{
			"limitId": "codex",
			"credits": map[string]any{"hasCredits": true, "unlimited": false, "balance": "9442.79"},
			"secondary": map[string]any{
				"usedPercent":        21,
				"resetsAt":           weekSec,
				"windowDurationMins": 10080,
			},
		},
	})
	// Must NOT broadcast an unprobed anonymous codex-default snapshot.
	select {
	case msgBytes := <-peer.outCh:
		var ev kongproto.EventMessage
		if json.Unmarshal(msgBytes, &ev) == nil && ev.Payload.Type == "account_rate_limits_updated" {
			t.Fatalf("unexpected unprobed account_rate_limits_updated broadcast: %s", string(msgBytes))
		}
	case <-time.After(120 * time.Millisecond):
	}

	// 2. Calling usage.limits with refresh=false MUST still perform the full probe
	// instead of returning the unprobed notification-only snapshot with empty email/resetCredits.
	rawIn, _ := json.Marshal(map[string]bool{"refresh": false})
	rawOut, apiErr := srv.dispatchMethod(ctx, peer, kongproto.Principal{Kind: "peer"}, "usage.limits", rawIn)
	if apiErr != nil {
		t.Fatalf("usage.limits(refresh=false) failed: %+v", apiErr)
	}
	var lim kongproto.LimitsSnapshot
	if err := json.Unmarshal(rawOut, &lim); err != nil {
		t.Fatal(err)
	}
	if rateLimitsReadCalls != 1 {
		t.Fatalf("expected full account/rateLimits/read probe on unprobed cache, got %d calls", rateLimitsReadCalls)
	}
	if len(lim.Accounts) != 1 {
		t.Fatalf("expected 1 codex account, got %+v", lim.Accounts)
	}
	acc := lim.Accounts[0]
	if acc.Email != "or@icloud.com" || acc.WorkspaceID != "acct-shared-1" || acc.ResetCredits == nil || acc.ResetCredits.AvailableCount != 2 {
		t.Fatalf("expected full probed identity + resetCredits, got %+v", acc)
	}

	// 3. Subsequent live notification after full probe MUST broadcast with full Email, WorkspaceID, and ResetCredits preserved.
	transport.emitNotify(ctx, "account/rateLimits/updated", map[string]any{
		"rateLimits": map[string]any{
			"limitId": "codex",
			"credits": map[string]any{"hasCredits": true, "unlimited": false, "balance": "9440.10"},
			"secondary": map[string]any{
				"usedPercent":        22,
				"resetsAt":           weekSec,
				"windowDurationMins": 10080,
			},
		},
	})
	deadline := time.After(2 * time.Second)
	var broadcasted kongproto.ProviderAccountLimits
	gotBroadcast := false
	for !gotBroadcast {
		select {
		case msgBytes := <-peer.outCh:
			var ev kongproto.EventMessage
			if json.Unmarshal(msgBytes, &ev) == nil && ev.Payload.Type == "account_rate_limits_updated" {
				if err := json.Unmarshal(ev.Payload.Payload, &broadcasted); err != nil {
					t.Fatal(err)
				}
				gotBroadcast = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for post-probe account_rate_limits_updated broadcast")
		}
	}
	if broadcasted.Email != "or@icloud.com" || broadcasted.WorkspaceID != "acct-shared-1" || broadcasted.ResetCredits == nil || broadcasted.ResetCredits.AvailableCount != 2 {
		t.Fatalf("expected broadcast to retain probed identity & resetCredits, got %+v", broadcasted)
	}

	// 4. Refresh when account/read omits email should fall back to local CODEX_HOME/auth.json.
	omitEmailInAccountRead = true
	rawInRefresh, _ := json.Marshal(map[string]bool{"refresh": true})
	rawOut, apiErr = srv.dispatchMethod(ctx, peer, kongproto.Principal{Kind: "peer"}, "usage.limits", rawInRefresh)
	if apiErr != nil {
		t.Fatalf("usage.limits(refresh=true) failed: %+v", apiErr)
	}
	var limFallback kongproto.LimitsSnapshot
	if err := json.Unmarshal(rawOut, &limFallback); err != nil {
		t.Fatal(err)
	}
	if len(limFallback.Accounts) != 1 || limFallback.Accounts[0].Email != "fallback@icloud.com" {
		t.Fatalf("expected auth.json email fallback, got %+v", limFallback.Accounts)
	}
	if accountReadCalls < 2 {
		t.Fatalf("expected account/read to be called during probes, got %d", accountReadCalls)
	}
}
