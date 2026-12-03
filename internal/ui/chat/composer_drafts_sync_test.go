package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
)

type draftSyncGatewayClient struct {
	callFn func(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error)
}

func (c *draftSyncGatewayClient) IsInlineTestDouble() bool      { return true }
func (c *draftSyncGatewayClient) Connected() bool               { return true }
func (c *draftSyncGatewayClient) RawClient() *kongrpc.Client    { return nil }
func (c *draftSyncGatewayClient) HostID() string                { return "host:local" }
func (c *draftSyncGatewayClient) Endpoint() string              { return "" }
func (c *draftSyncGatewayClient) SupportsFeature(string) bool   { return false }
func (c *draftSyncGatewayClient) Close(context.Context) error   { return nil }
func (c *draftSyncGatewayClient) DialRaw(context.Context) (net.Conn, error) {
	return nil, nil
}
func (c *draftSyncGatewayClient) PrepareExtensionHTTPRequest(*http.Request) {}
func (c *draftSyncGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}

func (c *draftSyncGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) (uint64, error) {
	raw, _, err := c.CallNodeRaw(ctx, nodeID, method, params)
	if err != nil {
		return 0, err
	}
	if out != nil && len(raw) > 0 && string(raw) != "null" {
		if uErr := json.Unmarshal(raw, out); uErr != nil {
			return 0, uErr
		}
	}
	return 1, nil
}

func (c *draftSyncGatewayClient) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	if c.callFn == nil {
		return nil, 1, nil
	}
	raw, err := c.callFn(ctx, nodeID, method, params)
	return raw, 1, err
}

type draftSyncGatewayHost struct {
	fakeGatewayHost
	ctrl *Controller
}

func (h *draftSyncGatewayHost) IsTestProcess() bool     { return true }
func (h *draftSyncGatewayHost) IsDesktopPlatform() bool { return true }
func (h *draftSyncGatewayHost) IsRuntimeReady() bool    { return false }
func (h *draftSyncGatewayHost) IsAllowQuit() bool       { return false }

type draftSyncChatHost struct {
	*fakeChatHost
	toasts []error
}

func (h *draftSyncChatHost) PostHubUIUpdate(fn func()) { fn() }
func (h *draftSyncChatHost) AgentRunOnMain(fn func())  { fn() }
func (h *draftSyncChatHost) QueueErrorToast(err error) { h.toasts = append(h.toasts, err) }

func newDraftSyncHarness(callFn func(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error)) (*Controller, *draftSyncChatHost) {
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &draftSyncGatewayClient{callFn: callFn}
	gwHost := &draftSyncGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  gwHost,
	})
	host := &draftSyncChatHost{fakeChatHost: newFakeChatHost()}
	ctrl := New(host, mgr, &rt, &p)
	gwHost.ctrl = ctrl
	return ctrl, host
}

func TestComposerDraftOfflineRequeueAndSyncFlush(t *testing.T) {
	var (
		mu     sync.Mutex
		calls  []string
		rpcErr = errors.New("network unreachable")
	)
	ctrl, _ := newDraftSyncHarness(func(_ context.Context, nodeID, method string, _ any) (json.RawMessage, error) {
		mu.Lock()
		calls = append(calls, nodeID+":"+method)
		err := rpcErr
		mu.Unlock()
		return json.RawMessage(`{}`), err
	})

	ctrl.SetPersistedComposerDraft("sess:sess-1", agentchat.PersistedDraft{
		Key:         "sess:sess-1",
		SessionID:   "sess-1",
		Draft:       "unsent offline draft",
		UpdatedAtMs: 100,
	}, true)
	ctrl.FlushComposerDraftsSync(time.Second)

	mu.Lock()
	firstCalls := len(calls)
	rpcErr = nil
	mu.Unlock()
	if firstCalls != 1 {
		t.Fatalf("expected 1 failed draft.put call, got %d (%v)", firstCalls, calls)
	}
	st := &ctrl.State.ComposerDrafts
	st.WriteMu.Lock()
	stillPending := st.PendingKeys["sess:sess-1"]
	dirty := st.Dirty
	st.WriteMu.Unlock()
	if !stillPending || !dirty {
		t.Fatalf("expected failed draft.put re-queued (pending=%v dirty=%v)", stillPending, dirty)
	}

	ctrl.FlushPendingComposerDraftsForServer(gateway.LocalServerID)
	mu.Lock()
	totalCalls := len(calls)
	mu.Unlock()
	if totalCalls != 2 {
		t.Fatalf("expected retry on server flush, got %d calls (%v)", totalCalls, calls)
	}
	st.WriteMu.Lock()
	pendingAfter := len(st.PendingKeys)
	st.WriteMu.Unlock()
	if pendingAfter != 0 {
		t.Fatalf("expected PendingKeys drained after recovery, got %d", pendingAfter)
	}
}

func TestMarkReadAndDismissWarningRollbackOnRPCError(t *testing.T) {
	wantErr := errors.New("mark/dismiss failed")
	ctrl, host := newDraftSyncHarness(func(_ context.Context, _ string, _ string, _ any) (json.RawMessage, error) {
		return nil, wantErr
	})
	sess := agentproto.Session{
		ID:             "sess-1",
		ProjectID:      "proj-1",
		Status:         "idle",
		HasUnread:      true,
		LastUnreadKey:  "k-last",
		AckedUnreadKey: "k-ack",
	}
	ctrl.gw.Mu.Lock()
	ctrl.gw.LocalAgentIndex = agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "P1"}},
		Sessions: []agentproto.Session{sess},
	}
	ctrl.gw.Mu.Unlock()
	ctrl.State.Index = ctrl.gw.LocalAgentIndex

	sv := ctrl.State.EnsureSessionView("sess-1")
	sv.Warnings = []string{"warn one"}

	ctrl.AgentMarkSessionRead("sess-1")
	if got, ok := ctrl.AgentFindSession("sess-1"); !ok || !got.HasUnread || got.LastUnreadKey != "k-last" || got.AckedUnreadKey != "k-ack" {
		t.Fatalf("expected AgentMarkSessionRead rollback on error, got %+v (ok=%v)", got, ok)
	}

	ctrl.agentDismissAgentWarning("sess-1", "warn one")
	if len(sv.Warnings) != 1 || sv.Warnings[0] != "warn one" {
		t.Fatalf("expected warning restored on RPC failure, got %v", sv.Warnings)
	}
	if len(host.toasts) == 0 || !errors.Is(host.toasts[len(host.toasts)-1], wantErr) {
		t.Fatalf("expected error toast after warning dismiss rollback, got %v", host.toasts)
	}
}
