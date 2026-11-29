package usagesvc

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowLimitsModelAndHubPoolResetAt(t *testing.T) {
	if !kongproto.WindowLimitsModel("five_hour", "claude-sonnet-4-6") {
		t.Fatal("five_hour must apply to all models")
	}
	if !kongproto.WindowLimitsModel("seven_day_opus", "claude-opus-4-6") {
		t.Fatal("seven_day_opus must match claude-opus-4-6")
	}
	if kongproto.WindowLimitsModel("seven_day_opus", "claude-sonnet-4-6") {
		t.Fatal("seven_day_opus must NOT block claude-sonnet-4-6")
	}
	if kongproto.WindowLimitsModel("seven_day_opus", "") {
		t.Fatal("seven_day_opus must return false when modelID is empty")
	}

	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	accounts := []kongproto.ProviderAccountLimits{
		{
			Driver: kongproto.ProviderClaude,
			Windows: []kongproto.LimitWindow{
				{ID: "five_hour", UsedPercent: 100, ResetsAt: "2026-11-23T14:00:00Z"},
			},
		},
		{
			Driver: kongproto.ProviderClaude,
			Windows: []kongproto.LimitWindow{
				{ID: "five_hour", UsedPercent: 100, ResetsAt: "2026-11-23T13:00:00Z"},
			},
		},
	}
	if got := kongproto.HubPoolResetAt(accounts, "claude-opus-4-6", now); got != "2026-11-23T13:00:00Z" {
		t.Fatalf("expected earliest pool reset 13:00:00Z, got %q", got)
	}
	// If one account is not limited, pool is not exhausted -> returns "".
	accounts[1].Windows[0].UsedPercent = 40
	if got := kongproto.HubPoolResetAt(accounts, "claude-opus-4-6", now); got != "" {
		t.Fatalf("expected empty reset when one account has capacity, got %q", got)
	}
}

func TestConsumeClaudeResetCreditIdempotencyAndCacheInvalidation(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"oauthAccount":{"organizationUuid":"org-test-1","emailAddress":"u@example.com"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	var seenReqIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"five_hour": map[string]any{"utilization": 0.0, "resets_at": "2026-11-23T17:00:00Z"},
			})
			return
		}
		var body struct {
			GrantID   string `json:"grant_id"`
			RequestID string `json:"request_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenReqIDs = append(seenReqIDs, body.RequestID)
		if attempts.Add(1) == 1 {
			// First attempt returns unconfirmed outcome -> must retain request_id for idempotent retry!
			_ = json.NewEncoder(w).Encode(map[string]string{"result": "unavailable"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "reset"})
	}))
	defer srv.Close()

	svc, err := New(Options{
		StateDir:          t.TempDir(),
		HomeDir:           home,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CLAUDE_CODE_OAUTH_TOKEN":     "tok-123",
			"CLAUDE_OAUTH_USAGE_BASE_URL": srv.URL,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed cached limits + NextCreditID so omitted creditID defaults to NextCreditID.
	seededAt := time.Now().Add(-30 * time.Second)
	svc.mu.Lock()
	svc.quotas.claudeLimitsAt = seededAt
	svc.quotas.claudeLastLimits = []kongproto.ProviderAccountLimits{{
		Driver: kongproto.ProviderClaude,
		Windows: []kongproto.LimitWindow{
			{ID: "five_hour", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 100},
		},
		ResetCredits: &kongproto.ResetCredits{
			AvailableCount: 1,
			NextCreditID:   "grant_abc_1",
			Options:        []kongproto.ResetCreditOption{{CreditID: "grant_abc_1", Label: "5-hour reset", AvailableCount: 1}},
		},
	}}
	svc.mu.Unlock()

	ctx := context.Background()
	if _, err := svc.ConsumeResetCredit(ctx, kongproto.ConsumeResetCreditInput{Driver: kongproto.ProviderClaude}); err == nil {
		t.Fatal("expected first unconfirmed attempt to return error")
	}
	res, err := svc.ConsumeResetCredit(ctx, kongproto.ConsumeResetCreditInput{Driver: kongproto.ProviderClaude})
	if err != nil || res.Outcome != "reset" {
		t.Fatalf("expected second retry to succeed with outcome=reset, got res=%+v err=%v", res, err)
	}
	if len(seenReqIDs) != 2 || seenReqIDs[0] == "" || seenReqIDs[0] != seenReqIDs[1] {
		t.Fatalf("expected identical idempotent request_id across retry, got %+v", seenReqIDs)
	}
	svc.mu.Lock()
	refreshedAt := svc.quotas.claudeLimitsAt
	var postFiveHour float64 = -1
	if len(svc.quotas.claudeLastLimits) > 0 && len(svc.quotas.claudeLastLimits[0].Windows) > 0 {
		postFiveHour = svc.quotas.claudeLastLimits[0].Windows[0].UsedPercent
	}
	svc.mu.Unlock()
	if !refreshedAt.IsZero() && !refreshedAt.After(seededAt) {
		t.Fatalf("expected claudeLimitsAt cache to be invalidated or refreshed after redemption, seeded=%v got=%v", seededAt, refreshedAt)
	}
	if postFiveHour != 0 {
		t.Fatalf("expected post-redemption refresh to update five_hour to 0%%, got %.1f%%", postFiveHour)
	}
}

func TestClaudePoolSuppressionIgnoresModelScopedAndResetCreditsZeroLive(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	// Model-scoped seven_day_opus at 100% must NOT suppress five_hour session window.
	pools := kongproto.CollectLimitPools([]kongproto.HostLimitAccount{{
		ServerID: "local",
		Account: kongproto.ProviderAccountLimits{
			Driver:     kongproto.ProviderClaude,
			AccountKey: "u@example.com",
			Email:      "u@example.com",
			CheckedAt:  now.Format(time.RFC3339),
			Windows: []kongproto.LimitWindow{
				{ID: "five_hour", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 30, WindowDurationMins: 300, ResetsAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
				{ID: "seven_day_opus", Kind: kongproto.LimitWindowWeekly, Label: "Weekly · Opus", UsedPercent: 100, WindowDurationMins: 10080, ResetsAt: now.Add(48 * time.Hour).Format(time.RFC3339)},
			},
		},
	}}, now)
	if len(pools) != 1 {
		t.Fatalf("expected 1 claude pool, got %d", len(pools))
	}
	for _, w := range pools[0].Windows {
		if w.ID == "five_hour" && w.RemainingPercent != 70 {
			t.Fatalf("seven_day_opus wrongly suppressed five_hour session window: remaining=%d", w.RemainingPercent)
		}
	}

	// Eligible cedar_ember with 0 live grants must return AvailableCount: 0 (not nil).
	rc := claudeResetCreditsFromBlock(map[string]any{"eligible": true, "grants": []any{}}, now)
	if rc == nil || rc.AvailableCount != 0 {
		t.Fatalf("expected non-nil ResetCredits{AvailableCount:0}, got %+v", rc)
	}
}
