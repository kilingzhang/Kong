//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/kongproto"
)

type rateLimitAuthHarness struct {
	svc              *agentsvc.Service
	accountReadCalls atomic.Int32
	rateLimitsCalls  atomic.Int32
	logoutCalls      atomic.Int32
}

func newRateLimitAuthHarness(t *testing.T, onSend func(context.Context, agentsvc.MockJSONRPCRequest, *rateLimitAuthHarness) (agentsvc.MockJSONRPCResponse, error)) *rateLimitAuthHarness {
	t.Helper()
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	h := &rateLimitAuthHarness{}
	tr := &codexMockTransport{onSend: func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			h.accountReadCalls.Add(1)
		case "account/rateLimits/read":
			h.rateLimitsCalls.Add(1)
		case "account/logout":
			h.logoutCalls.Add(1)
		}
		return onSend(ctx, req, h)
	}}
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
	h.svc = svc
	return h
}

func mockRPCError(req agentsvc.MockJSONRPCRequest, message string) (agentsvc.MockJSONRPCResponse, error) {
	return agentsvc.MockJSONRPCResponse{
		ID:    req.ID,
		Error: &agentsvc.MockJSONRPCError{Code: -32603, Message: message},
	}, nil
}

func mockRPCResult(req agentsvc.MockJSONRPCRequest, result any) (agentsvc.MockJSONRPCResponse, error) {
	raw, err := json.Marshal(result)
	return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: raw}, err
}

func waitForCounter(t *testing.T, counter *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if counter.Load() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("counter = %d, want at least %d", counter.Load(), want)
}

func TestUsageLimitsDoesNotProbeRateLimitsAfterRevokedAuth(t *testing.T) {
	h := newRateLimitAuthHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, h *rateLimitAuthHarness) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			return mockRPCError(req, `401 Unauthorized; body={"error":{"code":"token_revoked"}}`)
		case "account/logout":
			return mockRPCResult(req, map[string]any{})
		}
		return mockRPCResult(req, map[string]any{})
	})

	got := h.svc.UsageLimits(context.Background(), true)
	if h.rateLimitsCalls.Load() != 0 {
		t.Fatalf("account/rateLimits/read calls = %d, want 0", h.rateLimitsCalls.Load())
	}
	if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
		t.Fatalf("UnavailableReason = %q, want authRequired", got.UnavailableReason)
	}
	waitForCounter(t, &h.logoutCalls, 1)

	firstReads := h.accountReadCalls.Load()
	got = h.svc.UsageLimits(context.Background(), false)
	if h.accountReadCalls.Load() != firstReads {
		t.Fatalf("non-forced read probed again: reads = %d, want %d", h.accountReadCalls.Load(), firstReads)
	}
	if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
		t.Fatalf("cached UnavailableReason = %q, want authRequired", got.UnavailableReason)
	}

	_ = h.svc.UsageLimits(context.Background(), true)
	if h.accountReadCalls.Load() <= firstReads {
		t.Fatal("explicit refresh must probe the account again")
	}
}

// Without a ChatGPT account only a provider that publishes its own usage can
// answer, so the read is attempted once and its refusal is not retried.
func TestUsageLimitsReportsAuthRequiredWhenNoAccountSignedIn(t *testing.T) {
	h := newRateLimitAuthHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, _ *rateLimitAuthHarness) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "account/read" {
			return mockRPCResult(req, map[string]any{"requiresOpenaiAuth": true})
		}
		return mockRPCError(req, "codex account authentication required to read rate limits")
	})

	got := h.svc.UsageLimits(context.Background(), true)
	if h.rateLimitsCalls.Load() != 1 {
		t.Fatalf("account/rateLimits/read calls = %d, want 1", h.rateLimitsCalls.Load())
	}
	if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
		t.Fatalf("UnavailableReason = %q, want authRequired", got.UnavailableReason)
	}
	if got.Message != "codex authentication required: no ChatGPT account signed in" {
		t.Fatalf("Message = %q, want the known signed-out state", got.Message)
	}
}

func TestUsageLimitsDropsStaleQuotaAfterAuthFailure(t *testing.T) {
	var revoked atomic.Bool
	h := newRateLimitAuthHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, _ *rateLimitAuthHarness) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			if revoked.Load() {
				return mockRPCError(req, `401 Unauthorized; code=token_revoked`)
			}
			return mockRPCResult(req, map[string]any{
				"requiresOpenaiAuth": true,
				"account": map[string]any{
					"type":     "chatgpt",
					"email":    "user@example.com",
					"planType": "prolite",
				},
			})
		case "account/rateLimits/read":
			return mockRPCResult(req, map[string]any{
				"accountId": "acct-1",
				"rateLimits": map[string]any{
					"limitId":  "codex",
					"planType": "prolite",
					"primary": map[string]any{
						"usedPercent":        40,
						"resetsAt":           time.Now().Add(2 * time.Hour).Unix(),
						"windowDurationMins": 300,
					},
				},
			})
		}
		return mockRPCResult(req, map[string]any{})
	})

	got := h.svc.UsageLimits(context.Background(), true)
	if len(got.Windows) == 0 || got.Email == "" {
		t.Fatalf("expected a signed-in snapshot, got %+v", got)
	}

	revoked.Store(true)
	got = h.svc.UsageLimits(context.Background(), true)
	if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
		t.Fatalf("UnavailableReason = %q, want authRequired", got.UnavailableReason)
	}
	if len(got.Windows) != 0 || got.Email != "" || got.AccountKey != "codex-default" {
		t.Fatalf("stale identity or quota survived auth failure: %+v", got)
	}
}

func TestUsageLimitsKeepsCredentialsOnGenericUnauthorized(t *testing.T) {
	h := newRateLimitAuthHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, _ *rateLimitAuthHarness) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "account/read" {
			return mockRPCError(req, "401 Unauthorized from upstream proxy")
		}
		return mockRPCResult(req, map[string]any{})
	})

	got := h.svc.UsageLimits(context.Background(), true)
	if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
		t.Fatalf("UnavailableReason = %q, want authRequired", got.UnavailableReason)
	}
	time.Sleep(100 * time.Millisecond)
	if h.logoutCalls.Load() != 0 {
		t.Fatalf("generic 401 cleared credentials: logout calls = %d", h.logoutCalls.Load())
	}
}

func TestCodexStatusClearsRevokedCredentialsAndCachesFailure(t *testing.T) {
	h := newRateLimitAuthHarness(t, func(_ context.Context, req agentsvc.MockJSONRPCRequest, _ *rateLimitAuthHarness) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			return mockRPCError(req, `401 Unauthorized; body={"error":{"code":"token_revoked"}}`)
		case "account/logout":
			return mockRPCResult(req, map[string]any{})
		}
		return mockRPCResult(req, map[string]any{})
	})

	st := h.svc.Status(context.Background())
	if st.Account.SignedIn || !st.Account.RequiresOpenaiAuth {
		t.Fatalf("stale signed-in account survived rejected status read: %+v", st.Account)
	}
	waitForCounter(t, &h.logoutCalls, 1)

	reads := h.accountReadCalls.Load()
	got := h.svc.UsageLimits(context.Background(), false)
	if h.accountReadCalls.Load() != reads {
		t.Fatalf("usage limits probed again after status auth failure: reads = %d, want %d", h.accountReadCalls.Load(), reads)
	}
	if got.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
		t.Fatalf("UnavailableReason = %q, want authRequired", got.UnavailableReason)
	}
}
