//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestUsageLimitsRetriesTransientTransportError(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}

	now := time.Now().UTC()
	weekSec := now.Add(3*24*time.Hour + 10*time.Hour).Unix()

	newSvc := func(t *testing.T, onSend func(context.Context, protocol.Request) (protocol.Response, error)) *Service {
		t.Helper()
		tr := &mockTransport{onSend: onSend}
		client := protocol.NewClient(tr)
		proc := appserver.NewProcessFromClient(client)
		svc, err := New(Options{
			StateDir:      t.TempDir(),
			ServerVersion: "0.172.0",
			ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
				return proc, "mock-codex", nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}

	t.Run("retries once on transient reqwest error and succeeds", func(t *testing.T) {
		var rateLimitsCalls int
		svc := newSvc(t, func(_ context.Context, req protocol.Request) (protocol.Response, error) {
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
					return protocol.Response{
						ID: req.ID,
						Error: &protocol.Error{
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
			return protocol.Response{ID: req.ID, Result: raw}, err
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
		svc := newSvc(t, func(_ context.Context, req protocol.Request) (protocol.Response, error) {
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
				return protocol.Response{
					ID: req.ID,
					Error: &protocol.Error{
						Code:    -32603,
						Message: "chatgpt authentication required to read rate limits",
					},
				}, nil
			}
			raw, err := json.Marshal(result)
			return protocol.Response{ID: req.ID, Result: raw}, err
		})

		got := svc.UsageLimits(context.Background(), true)
		if rateLimitsCalls != 1 {
			t.Fatalf("expected 1 account/rateLimits/read attempt for auth error, got %d", rateLimitsCalls)
		}
		if got.UnavailableReason != "probeFailed" {
			t.Fatalf("expected probeFailed for auth error, got %+v", got)
		}
	})
}
