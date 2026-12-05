//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type codexAuthTestState struct {
	mu              sync.Mutex
	signedIn        bool
	loginParams     map[string]any
	cancelLoginID   string
	logoutCalls     int
	accountReadCall int
}

func newCodexAuthTestService(t *testing.T, state *codexAuthTestState) (*agentsvc.Service, *mockTransport) {
	t.Helper()
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	tr := &mockTransport{}
	tr.onSend = func(_ context.Context, req protocol.Request) (protocol.Response, error) {
		var result any = map[string]any{}
		switch req.Method {
		case "account/login/start":
			var params map[string]any
			_ = json.Unmarshal(req.Params, &params)
			state.mu.Lock()
			state.loginParams = params
			state.mu.Unlock()
			result = map[string]any{
				"type":            "chatgptDeviceCode",
				"loginId":         "login-1",
				"userCode":        "ABCD-EFGH",
				"verificationUrl": "https://auth.openai.com/device",
			}
		case "account/login/cancel":
			var params struct {
				LoginID string `json:"loginId"`
			}
			_ = json.Unmarshal(req.Params, &params)
			state.mu.Lock()
			state.cancelLoginID = params.LoginID
			state.mu.Unlock()
			result = map[string]any{"status": "canceled"}
		case "account/logout":
			state.mu.Lock()
			state.logoutCalls++
			state.signedIn = false
			state.mu.Unlock()
			result = map[string]any{}
		case "account/read":
			state.mu.Lock()
			state.accountReadCall++
			signedIn := state.signedIn
			state.mu.Unlock()
			if signedIn {
				result = map[string]any{
					"requiresOpenaiAuth": true,
					"account": map[string]any{
						"type":          "chatgpt",
						"email":         "auth-test@example.com",
						"planType":      "prolite",
						"workspaceName": "Kong Labs",
					},
				}
			} else {
				result = map[string]any{"requiresOpenaiAuth": true, "account": nil}
			}
		case "models/list":
			result = map[string]any{"data": []any{}}
		}
		raw, err := json.Marshal(result)
		return protocol.Response{ID: req.ID, Result: raw}, err
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:      t.TempDir(),
		ServerVersion: "0.174.0",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return &protocolMockBridge{inner: tr}, "mock-codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(NewDriver(Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	return svc, tr
}

func decodeCodexAuthStatus(t *testing.T, snap agentproto.ProviderStatusSnapshot) agentproto.DaemonStatus {
	t.Helper()
	st, ok := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](snap)
	if !ok {
		t.Fatalf("expected codex status detail, got %+v", snap)
	}
	return st
}

func TestCodexAuthDeviceCodeLoginCompletes(t *testing.T) {
	state := &codexAuthTestState{}
	svc, tr := newCodexAuthTestService(t, state)

	snap, err := svc.ProviderAuthLogin(context.Background(), agentproto.EngineCodex, "")
	if err != nil {
		t.Fatal(err)
	}
	st := decodeCodexAuthStatus(t, snap)
	if st.AuthState.Phase != agentproto.CodexAuthPhaseWaiting {
		t.Fatalf("phase = %q, want waiting", st.AuthState.Phase)
	}
	if st.AuthState.UserCode != "ABCD-EFGH" || st.AuthState.VerificationURL != "https://auth.openai.com/device" {
		t.Fatalf("missing device-code details: %+v", st.AuthState)
	}
	state.mu.Lock()
	if got := state.loginParams["type"]; got != "chatgptDeviceCode" {
		t.Fatalf("login type = %v, want chatgptDeviceCode", got)
	}
	state.mu.Unlock()

	state.mu.Lock()
	state.signedIn = true
	state.mu.Unlock()
	tr.emitNotify(context.Background(), "account/login/completed", map[string]any{
		"success": true,
		"loginId": "login-1",
	})

	deadline := time.Now().Add(3 * time.Second)
	for {
		cached := svc.CachedStatus(context.Background())
		if cached.Account.SignedIn && cached.AuthState.Phase == agentproto.CodexAuthPhaseIdle {
			if cached.Account.AccountLabel != "auth-test@example.com" {
				t.Fatalf("account label = %q", cached.Account.AccountLabel)
			}
			if cached.Account.PlanType != "prolite" || cached.Account.WorkspaceName != "Kong Labs" {
				t.Fatalf("account plan/workspace = %q/%q", cached.Account.PlanType, cached.Account.WorkspaceName)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("login completion was not applied: %+v", cached)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCodexAuthCancelAndLogout(t *testing.T) {
	state := &codexAuthTestState{}
	svc, tr := newCodexAuthTestService(t, state)

	if _, err := svc.ProviderAuthLogin(context.Background(), agentproto.EngineCodex, ""); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.ProviderAuthCancel(context.Background(), agentproto.EngineCodex)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeCodexAuthStatus(t, snap).AuthState.Phase; got != agentproto.CodexAuthPhaseCancelled {
		t.Fatalf("phase after cancel = %q", got)
	}
	state.mu.Lock()
	cancelID := state.cancelLoginID
	state.mu.Unlock()
	if cancelID != "login-1" {
		t.Fatalf("cancel login id = %q", cancelID)
	}

	tr.emitNotify(context.Background(), "account/login/completed", map[string]any{
		"success": false,
		"loginId": "login-1",
		"error":   "device code expired",
	})
	if got := svc.CachedStatus(context.Background()).AuthState.Phase; got != agentproto.CodexAuthPhaseCancelled {
		t.Fatalf("cancelled login was overwritten by completion failure: %q", got)
	}

	state.mu.Lock()
	state.signedIn = true
	state.mu.Unlock()
	snap, err = svc.ProviderAuthLogout(context.Background(), agentproto.EngineCodex, "")
	if err != nil {
		t.Fatal(err)
	}
	st := decodeCodexAuthStatus(t, snap)
	if st.Account.SignedIn {
		t.Fatalf("expected signed-out status after logout: %+v", st.Account)
	}
	state.mu.Lock()
	logoutCalls := state.logoutCalls
	state.mu.Unlock()
	if logoutCalls != 1 {
		t.Fatalf("logout calls = %d, want 1", logoutCalls)
	}
}

func TestCodexAuthCancelledPhaseClearsWhenAccountSignedIn(t *testing.T) {
	state := &codexAuthTestState{}
	svc, _ := newCodexAuthTestService(t, state)

	if _, err := svc.ProviderAuthLogin(context.Background(), agentproto.EngineCodex, ""); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.ProviderAuthCancel(context.Background(), agentproto.EngineCodex)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeCodexAuthStatus(t, snap).AuthState.Phase; got != agentproto.CodexAuthPhaseCancelled {
		t.Fatalf("phase after cancel = %q", got)
	}

	// A sign-in completed outside the in-app flow, for example from a terminal,
	// supersedes the cancelled prompt on the next status refresh.
	state.mu.Lock()
	state.signedIn = true
	state.mu.Unlock()

	snap, err = svc.ProviderStatus(context.Background(), agentproto.EngineCodex, agentproto.ProviderStatusOptions{})
	if err != nil {
		t.Fatal(err)
	}
	st := decodeCodexAuthStatus(t, snap)
	if !st.Account.SignedIn || st.Account.AccountLabel != "auth-test@example.com" {
		t.Fatalf("expected signed-in account after external sign-in: %+v", st.Account)
	}
	if st.AuthState.Phase != agentproto.CodexAuthPhaseIdle {
		t.Fatalf("phase after external sign-in = %q, want idle", st.AuthState.Phase)
	}
	if got := svc.CachedStatus(context.Background()).AuthState.Phase; got != agentproto.CodexAuthPhaseIdle {
		t.Fatalf("cached phase after external sign-in = %q, want idle", got)
	}
}
