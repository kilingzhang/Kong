//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/kongproto"
	"testing"
	"time"
)

func TestUsageLimitsRetriesTransientTransportError(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}

	now := time.Now().UTC()
	weekSec := now.Add(3*24*time.Hour + 10*time.Hour).Unix()

	newSvc := func(t *testing.T, onSend func(context.Context, agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)) *agentsvc.Service {
		t.Helper()
		tr := &codexMockTransport{onSend: onSend}
		svc, err := agentsvc.New(agentsvc.Options{
			StateDir:      t.TempDir(),
			ServerVersion: "0.172.0",
			CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
				return tr, "mock-codex", nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}

	t.Run("retries once on transient reqwest error and succeeds", func(t *testing.T) {
		var rateLimitsCalls int
		svc := newSvc(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			var result any = map[string]any{}
			switch req.Method {
			case "account/read":
				result = map[string]any{
					"requiresOpenaiAuth": true,
					"account": map[string]any{
						"type":     "chatgpt",
						"email":    "or@icloud.com",
						"planType": "prolite",
					},
				}
			case "account/rateLimits/read":
				rateLimitsCalls++
				if rateLimitsCalls == 1 {
					return agentsvc.MockJSONRPCResponse{
						ID: req.ID,
						Error: &agentsvc.MockJSONRPCError{
							Code:    -32603,
							Message: "failed to fetch codex rate limits: error sending request for url (https://chatgpt.com/backend-api/wham/usage)",
						},
					}, nil
				}
				result = map[string]any{
					"accountId": "acct-retry-1",
					"rateLimits": map[string]any{
						"limitId":  "codex",
						"planType": "prolite",
						"credits": map[string]any{
							"hasCredits": true,
							"unlimited":  false,
							"balance":    "9442.79",
						},
						"primary": map[string]any{
							"usedPercent":        79,
							"resetsAt":           weekSec,
							"windowDurationMins": 10080,
						},
					},
					"rateLimitResetCredits": map[string]any{
						"availableCount": 2,
					},
				}
			}
			raw, err := json.Marshal(result)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: raw}, err
		})

		got := svc.UsageLimits(context.Background(), true)
		if rateLimitsCalls != 2 {
			t.Fatalf("expected 2 account/rateLimits/read attempts (initial + 1 retry), got %d", rateLimitsCalls)
		}
		if got.UnavailableReason != "" || got.Message != "" {
			t.Fatalf("expected retry to recover without error, got %+v", got)
		}
		if len(got.Windows) != 1 || got.Windows[0].UsedPercent != 79 {
			t.Fatalf("expected recovered weekly window at 79%%, got %+v", got.Windows)
		}
		if got.Credits == nil || got.Credits.Balance != "9442.79" {
			t.Fatalf("expected recovered credits 9442.79, got %+v", got.Credits)
		}
		if got.ResetCredits == nil || got.ResetCredits.AvailableCount != 2 {
			t.Fatalf("expected recovered reset credits 2, got %+v", got.ResetCredits)
		}
	})

	t.Run("does not retry non-transient auth error", func(t *testing.T) {
		var rateLimitsCalls int
		svc := newSvc(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			var result any = map[string]any{}
			switch req.Method {
			case "account/read":
				result = map[string]any{
					"requiresOpenaiAuth": true,
					"account": map[string]any{
						"type":     "chatgpt",
						"email":    "or@icloud.com",
						"planType": "prolite",
					},
				}
			case "account/rateLimits/read":
				rateLimitsCalls++
				return agentsvc.MockJSONRPCResponse{
					ID: req.ID,
					Error: &agentsvc.MockJSONRPCError{
						Code:    -32603,
						Message: `failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized; body={"error":{"code":"token_revoked"}}`,
					},
				}, nil
			}
			raw, err := json.Marshal(result)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: raw}, err
		})

		got := svc.UsageLimits(context.Background(), true)
		if rateLimitsCalls != 1 {
			t.Fatalf("expected 1 account/rateLimits/read attempt for auth error, got %d", rateLimitsCalls)
		}
		if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
			t.Fatalf("expected authRequired for revoked token, got %+v", got)
		}
	})
}
