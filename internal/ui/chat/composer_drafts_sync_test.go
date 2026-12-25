package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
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

func (c *draftSyncGatewayClient) IsInlineTestDouble() bool    { return true }
func (c *draftSyncGatewayClient) Connected() bool             { return true }
func (c *draftSyncGatewayClient) RawClient() *kongrpc.Client  { return nil }
func (c *draftSyncGatewayClient) HostID() string              { return "host:local" }
func (c *draftSyncGatewayClient) Endpoint() string            { return "" }
func (c *draftSyncGatewayClient) SupportsFeature(string) bool { return false }
func (c *draftSyncGatewayClient) Close(context.Context) error { return nil }
func (c *draftSyncGatewayClient) DialRaw(context.Context) (net.Conn, error) {
	return nil, nil
}
func (c *draftSyncGatewayClient) PrepareNodeHTTPRequest(*http.Request) {}
func (c *draftSyncGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) error {
	raw, err := c.CallNodeRaw(ctx, nodeID, method, params)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 && string(raw) != "null" {
		if uErr := json.Unmarshal(raw, out); uErr != nil {
			return uErr
		}
	}
	return nil
}

func (c *draftSyncGatewayClient) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error) {
	if c.callFn == nil {
		return nil, nil
	}
	raw, err := c.callFn(ctx, nodeID, method, params)
	return raw, err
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
	st.WriteMu.Unlock()
	if !stillPending {
		t.Fatal("a draft that could not be saved was forgotten")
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

// draftSaveGateway saves the drafts of this computer at once. Another computer
// answers when the test says so and, like any request, regardless of the
// caller's time limit.
type draftSaveGateway struct {
	gateway.Client
	saved  chan string
	answer chan error
}

func (*draftSaveGateway) Connected() bool            { return true }
func (*draftSaveGateway) RawClient() *kongrpc.Client { return nil }
func (*draftSaveGateway) HostID() string             { return "entry" }
func (g *draftSaveGateway) CallNode(_ context.Context, node, _ string, params, _ any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var in struct {
		Draft agentproto.ComposerDraft `json:"draft"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	g.saved <- node + ": " + in.Draft.Draft
	if node == "" {
		return nil
	}
	return <-g.answer
}

// runningGatewayHost is that of an app that is up, not of a headless test.
type runningGatewayHost struct{ fakeGatewayHost }

func (runningGatewayHost) IsRuntimeReady() bool { return true }

func TestOneSilentComputerHoldsUpOnlyItsOwnDrafts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, rt := prefs.Default(), gateway.NewRuntime()
		backend := &draftSaveGateway{saved: make(chan string, 16), answer: make(chan error)}
		rt.Client = backend
		rt.Nodes = map[string]*gateway.MeshNodeState{"box": {Connected: true}}
		host := newFakeChatHost()
		host.runtimeReady = true
		a := New(host, gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: runningGatewayHost{}}), &rt, &p)
		change := func(sessionID, text string) {
			t.Helper()
			key := agentchat.SessionDraftKey(sessionID)
			if !a.SetPersistedComposerDraft(key, agentchat.PersistedDraft{Key: key, SessionID: sessionID, Draft: text}, true) {
				t.Fatalf("no change for %s", sessionID)
			}
		}
		arrived := func(want ...string) {
			t.Helper()
			synctest.Wait()
			var got []string
			for len(backend.saved) > 0 {
				got = append(got, <-backend.saved)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("saved %q, want %q", got, want)
			}
		}
		// quits saves everything as the app does before it ends.
		quits := func(want time.Duration) {
			t.Helper()
			start := time.Now()
			a.FlushComposerDraftsSync(1500 * time.Millisecond)
			if took := time.Since(start); took < want || took > want+10*time.Millisecond {
				t.Fatalf("quitting took %v, want %v", took, want)
			}
		}

		change("s1", "here")
		change("@box/s1", "there")
		quits(1500 * time.Millisecond)
		arrived(": here", "box: there")

		// The other computer still says nothing.
		change("s1", "here, more")
		a.FlushComposerDraftsAsync()
		arrived(": here, more")
		change("@box/s1", "there, more")
		a.FlushComposerDraftsAsync()
		arrived()
		backend.answer <- nil
		arrived("box: there, more")

		// A save on its way is waited for.
		go func() {
			time.Sleep(300 * time.Millisecond)
			backend.answer <- errors.New("out of reach")
		}()
		quits(300 * time.Millisecond)

		// What could not be saved is sent when the computer is back.
		a.FlushPendingComposerDraftsForServer("box")
		arrived("box: there, more")
		backend.answer <- nil
		quits(0)
		a.FlushPendingComposerDraftsForServer("box")
		arrived()
	})
}
