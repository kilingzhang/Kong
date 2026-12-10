//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/kongproto"
)

// Frames an app-server 0.175.0 sends for the three ways a monthly spend cap
// appears: a ChatGPT spend control in dollars, and a gateway that publishes
// its own usage for an uncapped account.
const (
	accountReadChatgpt = `{"requiresOpenaiAuth": true, "account": {"type": "chatgpt", "email": "or@icloud.com", "planType": "prolite"}}`
	accountReadAPIKey  = `{"requiresOpenaiAuth": false, "account": {"type": "apiKey"}}`
	accountReadNone    = `{"requiresOpenaiAuth": false}`

	usageReadChatgptUsdCap = `{
		"accountId": "acct-1",
		"rateLimits": {
			"limitId": "codex",
			"planType": "prolite",
			"spendControlReached": false,
			"individualLimit": {"unit": "usd", "limit": "20.00", "used": "12.00", "remainingPercent": 40, "resetsAt": 1796083200},
			"primary": {"usedPercent": 79, "resetsAt": 1796083200, "windowDurationMins": 10080}
		}
	}`
	usageReadGatewayUncapped = `{
		"rateLimits": {
			"limitId": "magpie",
			"limitName": "magpie",
			"spendControlReached": false,
			"individualLimit": {"unit": "usd", "limit": "unlimited", "used": "12.3456789", "remainingPercent": 100, "resetsAt": 1796083200}
		},
		"rateLimitsByLimitId": {"magpie": {
			"limitId": "magpie",
			"limitName": "magpie",
			"spendControlReached": false,
			"individualLimit": {"unit": "usd", "limit": "unlimited", "used": "12.3456789", "remainingPercent": 100, "resetsAt": 1796083200}
		}}
	}`
)

func monthlySpend(t *testing.T, limits kongproto.ProviderAccountLimits) *kongproto.SpendCap {
	t.Helper()
	for _, window := range limits.Windows {
		if window.ID == "individual" {
			return window.Spend
		}
	}
	t.Fatalf("windows = %+v, want a monthly spend window", limits.Windows)
	return nil
}

func newProviderUsageSvc(t *testing.T, onSend func(context.Context, agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)) (*agentsvc.Service, *codexMockTransport) {
	t.Helper()
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	tr := &codexMockTransport{onSend: onSend}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:      t.TempDir(),
		ServerVersion: "0.175.0",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	return svc, tr
}

// usageReadOracle answers account/read with accountRead and
// account/rateLimits/read with usageRead. An empty usageRead is refused the
// way a provider without published usage refuses it.
func usageReadOracle(accountRead, usageRead string) func(context.Context, agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	return func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "account/read":
			return mockRPCResult(req, json.RawMessage(accountRead))
		case "account/rateLimits/read":
			if usageRead == "" {
				return agentsvc.MockJSONRPCResponse{
					ID:    req.ID,
					Error: &agentsvc.MockJSONRPCError{Code: -32600, Message: "codex account authentication required to read rate limits"},
				}, nil
			}
			return mockRPCResult(req, json.RawMessage(usageRead))
		}
		return mockRPCResult(req, map[string]any{})
	}
}

// A ChatGPT account can carry a usd spend cap. The monthly window keeps the
// exact amounts and the server's cap verdict, and a rolling notification that
// omits the monthly limit does not drop them.
func TestUsageLimitsKeepsMonthlySpendAcrossRollingNotification(t *testing.T) {
	svc, tr := newProviderUsageSvc(t, usageReadOracle(accountReadChatgpt, usageReadChatgptUsdCap))

	limits := svc.UsageLimits(context.Background(), true)
	if limits.UnavailableReason != "" {
		t.Fatalf("UnavailableReason = %q, want limits", limits.UnavailableReason)
	}
	spend := monthlySpend(t, limits)
	if spend == nil || spend.Unit != kongproto.SpendUnitUsd || spend.Used != "12.00" || spend.Limit != "20.00" {
		t.Fatalf("Spend = %+v, want the usd cap 12.00 of 20.00", spend)
	}
	if reached, known := spend.SpendCapReached(); !known || reached {
		t.Fatalf("cap verdict = %v (reported %v), want false and reported", reached, known)
	}

	tr.emitNotify(context.Background(), "account/rateLimits/updated", map[string]any{
		"rateLimits": map[string]any{
			"limitId": "codex",
			"primary": map[string]any{"usedPercent": 42.5, "windowDurationMins": 15, "resetsAt": 1700000000},
		},
	})
	limits = svc.UsageLimits(context.Background(), false)
	spend = monthlySpend(t, limits)
	if spend == nil || spend.Used != "12.00" || spend.Limit != "20.00" {
		t.Fatalf("after a rolling notification Spend = %+v, want the cap from the full read", spend)
	}
}

// A provider that publishes its own usage answers without a ChatGPT account,
// so these sessions show the spend panel instead of a sign-in state.
func TestUsageLimitsReadsProviderSpendWithoutChatGPTAccount(t *testing.T) {
	for _, tc := range []struct {
		name        string
		accountRead string
	}{
		{name: "api key session", accountRead: accountReadAPIKey},
		{name: "no account", accountRead: accountReadNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newProviderUsageSvc(t, usageReadOracle(tc.accountRead, usageReadGatewayUncapped))
			limits := svc.UsageLimits(context.Background(), true)
			if limits.UnavailableReason != "" || limits.Message != "" {
				t.Fatalf("UnavailableReason = %q, message = %q, want provider usage", limits.UnavailableReason, limits.Message)
			}
			spend := monthlySpend(t, limits)
			if spend == nil || !spend.Unlimited || spend.Used != "12.3456789" || spend.Limit != "unlimited" {
				t.Fatalf("Spend = %+v, want the uncapped gateway usage", spend)
			}
		})
	}
}

// Without published usage the read still fails for these sessions, and the
// result stays what it was before provider usage existed.
func TestUsageLimitsKeepsSignInStatesWhenProviderPublishesNoUsage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		accountRead string
		wantReason  string
	}{
		{name: "api key session", accountRead: accountReadAPIKey, wantReason: "apiKey"},
		{name: "no account", accountRead: accountReadNone, wantReason: kongproto.UnavailableReasonAuthRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newProviderUsageSvc(t, usageReadOracle(tc.accountRead, ""))
			limits := svc.UsageLimits(context.Background(), true)
			if limits.UnavailableReason != tc.wantReason {
				t.Fatalf("UnavailableReason = %q, want %q", limits.UnavailableReason, tc.wantReason)
			}
			if len(limits.Windows) != 0 {
				t.Fatalf("windows = %+v, want none", limits.Windows)
			}
		})
	}
}
