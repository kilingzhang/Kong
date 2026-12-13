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
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	toolcards "kong/internal/ui/chat/toolcards"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
)

type settleStubGatewayClient struct {
	callFn func(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error)
}

func (c *settleStubGatewayClient) IsInlineTestDouble() bool { return true }
func (c *settleStubGatewayClient) Connected() bool          { return true }
func (c *settleStubGatewayClient) RawClient() *kongrpc.Client {
	return nil
}
func (c *settleStubGatewayClient) HostID() string                  { return "host:local" }
func (c *settleStubGatewayClient) Endpoint() string                { return "" }
func (c *settleStubGatewayClient) SupportsFeature(string) bool     { return false }
func (c *settleStubGatewayClient) Close(context.Context) error     { return nil }
func (c *settleStubGatewayClient) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (c *settleStubGatewayClient) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (c *settleStubGatewayClient) PrepareNodeHTTPRequest(*http.Request) {}

func (c *settleStubGatewayClient) CallNode(ctx context.Context, nodeID, method string, params, out any) error {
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

func (c *settleStubGatewayClient) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error) {
	if c.callFn == nil {
		return nil, nil
	}
	raw, err := c.callFn(ctx, nodeID, method, params)
	return raw, err
}

type settleGatewayHost struct {
	gateway.Host
	ctrl        *Controller
	indexLoaded bool
}

func (h *settleGatewayHost) IsTestProcess() bool           { return true }
func (h *settleGatewayHost) IsDesktopPlatform() bool       { return true }
func (h *settleGatewayHost) IsRuntimeReady() bool          { return false }
func (h *settleGatewayHost) IsAllowQuit() bool             { return false }
func (h *settleGatewayHost) SetAgentIndexLoaded(v bool)    { h.indexLoaded = v }
func (h *settleGatewayHost) IsAgentIndexLoaded() bool      { return h.indexLoaded }
func (h *settleGatewayHost) InvalidateAllWindows()         {}
func (h *settleGatewayHost) ResetUsageForGatewaySwitch()   {}
func (h *settleGatewayHost) OnGatewayConnectedFlush()      {}
func (h *settleGatewayHost) OnRemoteServerOnlineFlush(string) {}
func (h *settleGatewayHost) ApplyAgentIndex(s agentproto.IndexSnapshot) {
	if h.ctrl != nil {
		h.ctrl.State.Index = s
	}
}
func (h *settleGatewayHost) FindSession(id string) (agentproto.Session, bool) {
	if h.ctrl == nil {
		return agentproto.Session{}, false
	}
	return h.ctrl.AgentFindSession(id)
}

type settleChatHost struct {
	*fakeChatHost
	toasts       []error
	toastSpecs   []ui.Toast
	closedToasts []string
	closedTerms  []string
}

func newSettleChatHost() *settleChatHost {
	return &settleChatHost{fakeChatHost: newFakeChatHost()}
}

func (h *settleChatHost) PostHubUIUpdate(fn func())                              { fn() }
func (h *settleChatHost) SessionLayouts() map[string]*kit.SessionPaneLayout      { return nil }
func (h *settleChatHost) PruneStaleRightPanelSideChats()                          {}
func (h *settleChatHost) QueueErrorToast(err error)                              { h.toasts = append(h.toasts, err) }
func (h *settleChatHost) QueueToastSpec(t ui.Toast)                              { h.toastSpecs = append(h.toastSpecs, t) }
func (h *settleChatHost) CloseToastID(id string)                                 { h.closedToasts = append(h.closedToasts, id) }
func (h *settleChatHost) CloseTerminalsForSession(id string)                     { h.closedTerms = append(h.closedTerms, id) }
func (h *settleChatHost) Voice() *voiceui.Controller                             { return nil }
func (h *settleChatHost) ToolCards() *toolcards.Controller                       { return nil }
func (h *settleChatHost) ResetTDTransientState(string)                           {}
func (h *settleChatHost) StashSessionPanesForChatBlock(*kit.WorkspaceWindow, *kit.UIBlock, string, string) {
}
func (h *settleChatHost) RestoreSessionPanesForChatBlock(*kit.WorkspaceWindow, *kit.UIBlock, string) {
}
func (h *settleChatHost) ParkActiveWorkbenchForSessionSwitch(*kit.WorkspaceWindow) bool {
	return false
}
func (h *settleChatHost) SyncWorkbenchProjectID(string, string)              {}
func (h *settleChatHost) WorkbenchDockedChatForBlock(string) *kit.UIBlock    { return nil }
func (h *settleChatHost) CanSummonWorkbenchChatForBlock(string) bool         { return false }
func (h *settleChatHost) SummonWorkbenchChatForBlock(string) *kit.UIBlock    { return nil }
func (h *settleChatHost) ChatBlockOwnerKey(blk *kit.UIBlock, overrideSessionID, overrideDraftProjID string) string {
	if overrideSessionID != "" {
		return "sess:" + overrideSessionID
	}
	if overrideDraftProjID != "" {
		return "draft:" + overrideDraftProjID
	}
	if blk != nil && blk.SessionID != "" {
		return "sess:" + blk.SessionID
	}
	return "draft"
}

type settleCallRecord struct {
	nodeID     string
	sessionID  string
	sessionIDs []string
	settled    bool
}

func newTestSettleHarness(t *testing.T, callFn func(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error)) (*Controller, *settleChatHost, *prefs.Preferences) {
	t.Helper()
	p := prefs.Default()
	rt := gateway.NewRuntime()
	rt.Client = &settleStubGatewayClient{callFn: callFn}
	gwHost := &settleGatewayHost{}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  gwHost,
	})
	host := newSettleChatHost()
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gwHost.ctrl = ctrl
	return ctrl, host, &p
}

func seedSettleIndex(ctrl *Controller, local, remote []agentproto.Session) {
	ctrl.gw.Mu.Lock()
	ctrl.gw.LocalAgentIndex = agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-1", Name: "P1"}},
		Sessions: slices.Clone(local),
	}
	if len(remote) > 0 {
		ctrl.gw.Hosts = []kongproto.HostRecord{{ID: "remote-1"}}
		st := &gateway.MeshNodeState{
			ServerConnState: gateway.ServerConnState{Gen: 1, Connected: true},
		}
		st.AgentIndex = agentproto.IndexSnapshot{
			Revision: 1,
			Projects: []agentproto.Project{{ID: "@remote-1/proj-r", Name: "07"}},
			Sessions: slices.Clone(remote),
		}
		ctrl.gw.Nodes["remote-1"] = st
	}
	ctrl.gw.Mu.Unlock()
	ctrl.gwMgr.RebuildMergedAgentIndex()
}

func TestAgentSetSessionSettledCascadesAndUnbindsChildPane(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []settleCallRecord
	)
	pinnedAt := int64(1000)

	var ctrl *Controller
	ctrl, host, p := newTestSettleHarness(t, func(_ context.Context, nodeID, method string, params any) (json.RawMessage, error) {
		if method != "agent.session.settle" {
			t.Fatalf("unexpected RPC method %q", method)
		}
		raw, _ := json.Marshal(params)
		var in struct {
			SessionID  string   `json:"session_id"`
			SessionIDs []string `json:"session_ids"`
			Settled    bool     `json:"settled"`
		}
		_ = json.Unmarshal(raw, &in)
		mu.Lock()
		calls = append(calls, settleCallRecord{
			nodeID:     nodeID,
			sessionID:  in.SessionID,
			sessionIDs: in.SessionIDs,
			settled:    in.Settled,
		})
		mu.Unlock()

		// Return updated server snapshots matching the batch mutation.
		settledSet := make(map[string]bool, len(in.SessionIDs)+1)
		for _, id := range in.SessionIDs {
			settledSet[id] = true
		}
		if in.SessionID != "" {
			settledSet[in.SessionID] = true
		}
		ts := int64(2000)
		if nodeID == "" {
			ctrl.gw.Mu.RLock()
			snap := ctrl.gw.LocalAgentIndex
			snap.Revision++
			snap.Sessions = slices.Clone(snap.Sessions)
			for i := range snap.Sessions {
				if settledSet[snap.Sessions[i].ID] {
					if in.Settled {
						v := ts
						snap.Sessions[i].SettledAt = &v
						snap.Sessions[i].PinnedAt = nil
					} else {
						snap.Sessions[i].SettledAt = nil
					}
				}
			}
			ctrl.gw.Mu.RUnlock()
			out, _ := json.Marshal(map[string]any{
				"session":     snap.Sessions[0],
				"settled_ids": in.SessionIDs,
				"index":       snap,
			})
			return out, nil
		}
		out, _ := json.Marshal(map[string]any{
			"session":     map[string]any{"id": in.SessionID, "project_id": "proj-r", "settled_at": ts},
			"settled_ids": in.SessionIDs,
			"index": map[string]any{
				"revision": 2,
				"projects": []map[string]any{{"id": "proj-r", "name": "07"}},
				"sessions": []map[string]any{{
					"id":         "remote-child",
					"project_id": "proj-r",
					"status":     "idle",
					"settled_at": ts,
				}},
			},
		})
		return out, nil
	})

	localSessions := []agentproto.Session{
		{ID: "parent", ProjectID: "proj-1", Title: "Parent", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "a"},
		{ID: "child-run", ProjectID: "proj-1", Title: "Running Child", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
		{ID: "child-manual", ProjectID: "proj-1", Title: "Manual Child", Status: "idle", HasUnread: true},
		{ID: "child-detached", ProjectID: "proj-1", Title: "Detached", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "parent"}},
	}
	remoteSessions := []agentproto.Session{
		{ID: "@remote-1/remote-child", ProjectID: "@remote-1/proj-r", Title: "Remote Child", Status: "idle"},
	}
	p.Interface.SidebarSessionGroups = map[string]string{
		"child-manual":   "parent",
		"remote-child":   "parent",
		"child-detached": kongproto.SidebarSessionGroupDetached,
	}
	seedSettleIndex(ctrl, localSessions, remoteSessions)

	// Open the running child session in the active chat pane to verify it unbinds when parent settles.
	win := &kit.WorkspaceWindow{ID: "win-1"}
	host.layout.Windows = append(host.layout.Windows, win)
	host.layout.Blocks["blk-1"] = &kit.UIBlock{
		ID:        "blk-1",
		Kind:      kit.BlockKindAgentChat,
		SessionID: "child-run",
	}
	win.Layers = []*kit.WindowLayer{{Layout: &kit.SplitNode{BlockID: "blk-1"}}}

	ctrl.AgentSetSessionSettled("parent", true)

	if len(host.toasts) != 0 {
		t.Fatalf("unexpected error toasts: %v", host.toasts)
	}
	if len(host.toastSpecs) != 1 || host.toastSpecs[0].ID != settleFamilyUndoToastID || host.toastSpecs[0].Timeout != 6*time.Second || host.toastSpecs[0].OnAction == nil {
		t.Fatalf("expected 6s batch undo toast, got %+v", host.toastSpecs)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 RPC calls (local + remote-1), got %d: %+v", len(calls), calls)
	}
	if calls[0].nodeID != "" || !slices.Equal(calls[0].sessionIDs, []string{"parent", "child-run", "child-manual"}) {
		t.Fatalf("unexpected local RPC call: %+v", calls[0])
	}
	if calls[1].nodeID != "remote-1" || calls[1].sessionID != "remote-child" || !slices.Equal(calls[1].sessionIDs, []string{"remote-child"}) {
		t.Fatalf("unexpected remote RPC call: %+v", calls[1])
	}

	for _, id := range []string{"parent", "child-run", "child-manual", "@remote-1/remote-child"} {
		sess, ok := ctrl.AgentFindSession(id)
		if !ok || sess.SettledAt == nil || sess.PinnedAt != nil || sess.HasUnread {
			t.Fatalf("expected %s settled with pin/unread cleared, got ok=%v sess=%+v", id, ok, sess)
		}
	}
	if det, ok := ctrl.AgentFindSession("child-detached"); !ok || det.SettledAt != nil {
		t.Fatalf("detached session must stay unsettled, got ok=%v sess=%+v", ok, det)
	}
	if host.layout.Blocks["blk-1"].SessionID != "" {
		t.Fatalf("expected open child pane unbound to draft, got sessionID=%q", host.layout.Blocks["blk-1"].SessionID)
	}
	allByID := make(map[string]*agentproto.Session, len(ctrl.State.Index.Sessions))
	var settledPool []*agentproto.Session
	for i := range ctrl.State.Index.Sessions {
		sess := &ctrl.State.Index.Sessions[i]
		allByID[sess.ID] = sess
		if sess.SettledAt != nil {
			settledPool = append(settledPool, sess)
		}
	}
	settledFams := agentproto.BuildSessionFamilies(settledPool, allByID, p.Interface.SidebarSessionGroups, false)
	if len(settledFams) != 1 || settledFams[0].Parent.ID != "parent" || len(settledFams[0].Children) != 3 {
		t.Fatalf("expected whole family grouped together in Settled, got %+v", settledFams)
	}

	// Reopening parent only reopens parent, leaving children settled.
	calls = nil
	host.toastSpecs = nil
	ctrl.AgentSetSessionSettled("parent", false)
	if len(host.toastSpecs) != 0 {
		t.Fatalf("reopen must not queue undo toast, got %+v", host.toastSpecs)
	}
	if len(calls) != 1 || calls[0].settled || calls[0].sessionID != "parent" || len(calls[0].sessionIDs) != 0 {
		t.Fatalf("unexpected reopen RPC call: %+v", calls)
	}
	if pSess, _ := ctrl.AgentFindSession("parent"); pSess.SettledAt != nil {
		t.Fatalf("expected parent reopened, got %+v", pSess)
	}
	for _, id := range []string{"child-run", "child-manual", "@remote-1/remote-child"} {
		if ch, _ := ctrl.AgentFindSession(id); ch.SettledAt == nil {
			t.Fatalf("expected child %s to remain settled after reopening parent", id)
		}
	}
}

func TestAgentSetSessionSettledChildOnlyAndRollbackAndLegacyFallback(t *testing.T) {
	t.Run("settling child only settles that child", func(t *testing.T) {
		var gotCalls []settleCallRecord
		ctrl, host, _ := newTestSettleHarness(t, func(_ context.Context, nodeID, _ string, params any) (json.RawMessage, error) {
			raw, _ := json.Marshal(params)
			var in struct {
				SessionID  string   `json:"session_id"`
				SessionIDs []string `json:"session_ids"`
				Settled    bool     `json:"settled"`
			}
			_ = json.Unmarshal(raw, &in)
			gotCalls = append(gotCalls, settleCallRecord{nodeID: nodeID, sessionID: in.SessionID, sessionIDs: in.SessionIDs, settled: in.Settled})
			return json.RawMessage(`{"settled_ids":["child"]}`), nil
		})
		seedSettleIndex(ctrl, []agentproto.Session{
			{ID: "parent", ProjectID: "proj-1", Status: "idle"},
			{ID: "child", ProjectID: "proj-1", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
			{ID: "grandchild", ProjectID: "proj-1", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "child"}},
		}, nil)

		ctrl.AgentToggleSessionSettled("child")
		if len(gotCalls) != 1 || !slices.Equal(gotCalls[0].sessionIDs, []string{"child"}) {
			t.Fatalf("expected child-only settle batch, got %+v", gotCalls)
		}
		if len(host.toastSpecs) != 0 {
			t.Fatalf("single-session child settle must not emit undo toast, got %+v", host.toastSpecs)
		}
		if p, _ := ctrl.AgentFindSession("parent"); p.SettledAt != nil {
			t.Fatal("parent must stay unsettled")
		}
		if g, _ := ctrl.AgentFindSession("grandchild"); g.SettledAt != nil {
			t.Fatal("grandchild must stay unsettled when settling child inside active parent folder")
		}
	})

	t.Run("RPC failure rolls back entire host batch", func(t *testing.T) {
		wantErr := errors.New("rpc timeout")
		ctrl, host, _ := newTestSettleHarness(t, func(context.Context, string, string, any) (json.RawMessage, error) {
			return nil, wantErr
		})
		pinnedAt := int64(1000)
		seedSettleIndex(ctrl, []agentproto.Session{
			{ID: "parent", ProjectID: "proj-1", Status: "idle", PinnedAt: &pinnedAt, PinOrderKey: "a"},
			{ID: "child", ProjectID: "proj-1", Status: "idle", HasUnread: true, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
		}, nil)

		ctrl.AgentSetSessionSettled("parent", true)
		if len(host.toasts) != 1 || !errors.Is(host.toasts[0], wantErr) {
			t.Fatalf("expected error toast, got %v", host.toasts)
		}
		if !slices.Contains(host.closedToasts, settleFamilyUndoToastID) {
			t.Fatalf("expected RPC failure rollback to close undo toast, got %v", host.closedToasts)
		}
		p, _ := ctrl.AgentFindSession("parent")
		ch, _ := ctrl.AgentFindSession("child")
		if p.SettledAt != nil || p.PinnedAt == nil || p.PinOrderKey != "a" {
			t.Fatalf("parent state not rolled back cleanly: %+v", p)
		}
		if ch.SettledAt != nil || !ch.HasUnread {
			t.Fatalf("child state not rolled back cleanly: %+v", ch)
		}
	})

	t.Run("legacy server without settled_ids falls back sequentially", func(t *testing.T) {
		var calls []string
		ctrl, host, _ := newTestSettleHarness(t, func(_ context.Context, _ string, _ string, params any) (json.RawMessage, error) {
			raw, _ := json.Marshal(params)
			var in struct {
				SessionID string `json:"session_id"`
			}
			_ = json.Unmarshal(raw, &in)
			calls = append(calls, in.SessionID)
			return json.RawMessage(`{"session":{"id":"` + in.SessionID + `","project_id":"proj-r"}}`), nil
		})
		seedSettleIndex(ctrl, nil, []agentproto.Session{
			{ID: "@remote-1/parent", ProjectID: "@remote-1/proj-r", Status: "idle"},
			{ID: "@remote-1/child-1", ProjectID: "@remote-1/proj-r", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "@remote-1/parent"}},
			{ID: "@remote-1/child-2", ProjectID: "@remote-1/proj-r", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "@remote-1/parent"}},
		})

		ctrl.AgentSetSessionSettled("@remote-1/parent", true)
		if len(host.toasts) != 0 {
			t.Fatalf("unexpected error toasts: %v", host.toasts)
		}
		if !slices.Equal(calls, []string{"parent", "child-1", "child-2"}) {
			t.Fatalf("legacy fallback calls = %v, want [parent child-1 child-2]", calls)
		}
	})
}

func TestAgentSetSessionSettledUndoToastRestoresBatchAndPins(t *testing.T) {
	var (
		mu         sync.Mutex
		settleReqs []settleCallRecord
		pinReqs    []struct {
			nodeID string
			id     string
			pinned bool
		}
	)
	pinnedAt := int64(1000)
	ts := int64(2000)
	var ctrl *Controller
	ctrl, host, _ := newTestSettleHarness(t, func(_ context.Context, nodeID, method string, params any) (json.RawMessage, error) {
		raw, _ := json.Marshal(params)
		switch method {
		case "agent.session.settle":
			var in struct {
				SessionID  string   `json:"session_id"`
				SessionIDs []string `json:"session_ids"`
				Settled    bool     `json:"settled"`
			}
			_ = json.Unmarshal(raw, &in)
			targetSet := make(map[string]bool, len(in.SessionIDs)+1)
			for _, id := range in.SessionIDs {
				targetSet[id] = true
			}
			if len(targetSet) == 0 && in.SessionID != "" {
				targetSet[in.SessionID] = true
			}
			mu.Lock()
			settleReqs = append(settleReqs, settleCallRecord{nodeID: nodeID, sessionID: in.SessionID, sessionIDs: in.SessionIDs, settled: in.Settled})
			mu.Unlock()
			settledIDs := make([]string, 0, len(targetSet))
			for id := range targetSet {
				settledIDs = append(settledIDs, id)
			}
			slices.Sort(settledIDs)
			ctrl.gw.Mu.Lock()
			var snap agentproto.IndexSnapshot
			if nodeID == "" {
				snap = ctrl.gw.LocalAgentIndex
			} else {
				snap = ctrl.gw.Nodes[nodeID].AgentIndex
			}
			snap.Revision++
			snap.Sessions = slices.Clone(snap.Sessions)
			for i := range snap.Sessions {
				_, rawID := kit.SplitServerEntityID(snap.Sessions[i].ID)
				if targetSet[rawID] {
					if in.Settled {
						v := ts
						snap.Sessions[i].SettledAt = &v
						snap.Sessions[i].PinnedAt = nil
					} else {
						snap.Sessions[i].SettledAt = nil
					}
				}
			}
			if nodeID == "" {
				ctrl.gw.LocalAgentIndex = snap
			} else {
				ctrl.gw.Nodes[nodeID].AgentIndex = snap
			}
			ctrl.gw.Mu.Unlock()
			out, _ := json.Marshal(map[string]any{
				"session":     snap.Sessions[0],
				"settled_ids": in.SessionIDs,
				"index":       snap,
			})
			return out, nil
		case "agent.session.pin":
			var in struct {
				SessionID string `json:"session_id"`
				Pinned    bool   `json:"pinned"`
			}
			_ = json.Unmarshal(raw, &in)
			mu.Lock()
			pinReqs = append(pinReqs, struct {
				nodeID string
				id     string
				pinned bool
			}{nodeID: nodeID, id: in.SessionID, pinned: in.Pinned})
			mu.Unlock()
			ctrl.gw.Mu.Lock()
			var snap agentproto.IndexSnapshot
			if nodeID == "" {
				snap = ctrl.gw.LocalAgentIndex
			} else {
				snap = ctrl.gw.Nodes[nodeID].AgentIndex
			}
			snap.Revision++
			snap.Sessions = slices.Clone(snap.Sessions)
			var updated agentproto.Session
			for i := range snap.Sessions {
				_, rawID := kit.SplitServerEntityID(snap.Sessions[i].ID)
				if rawID == in.SessionID {
					if in.Pinned {
						v := ts
						snap.Sessions[i].PinnedAt = &v
					} else {
						snap.Sessions[i].PinnedAt = nil
					}
					updated = snap.Sessions[i]
				}
			}
			if nodeID == "" {
				ctrl.gw.LocalAgentIndex = snap
			} else {
				ctrl.gw.Nodes[nodeID].AgentIndex = snap
			}
			ctrl.gw.Mu.Unlock()
			out, _ := json.Marshal(map[string]any{
				"session": updated,
				"index":   snap,
			})
			return out, nil
		default:
			t.Fatalf("unexpected RPC method %q", method)
			return nil, nil
		}
	})

	p1 := pinnedAt
	p2 := pinnedAt + 10
	seedSettleIndex(ctrl, []agentproto.Session{
		{ID: "parent", ProjectID: "proj-1", Status: "idle", PinnedAt: &p1, PinOrderKey: "a"},
		{ID: "child-pinned", ProjectID: "proj-1", Status: "idle", PinnedAt: &p2, PinOrderKey: "b", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
		{ID: "child-unpinned", ProjectID: "proj-1", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
	}, []agentproto.Session{
		{ID: "@remote-1/remote-child", ProjectID: "@remote-1/proj-r", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
	})

	ctrl.AgentSetSessionSettled("parent", true)
	if len(host.toastSpecs) != 1 || host.toastSpecs[0].OnAction == nil {
		t.Fatalf("expected undo toast on batch settle, got %+v", host.toastSpecs)
	}
	for _, id := range []string{"parent", "child-pinned", "child-unpinned", "@remote-1/remote-child"} {
		if s, ok := ctrl.AgentFindSession(id); !ok || s.SettledAt == nil {
			t.Fatalf("expected %s settled before undo", id)
		}
	}

	settleReqs = nil
	host.toastSpecs[0].OnAction()
	// Calling OnAction twice must be idempotent.
	host.toastSpecs[0].OnAction()

	if len(settleReqs) != 2 {
		t.Fatalf("expected 2 undo settle calls (local + remote-1), got %d: %+v", len(settleReqs), settleReqs)
	}
	if settleReqs[0].settled || !slices.Equal(settleReqs[0].sessionIDs, []string{"parent", "child-pinned", "child-unpinned"}) {
		t.Fatalf("unexpected local undo settle request: %+v", settleReqs[0])
	}
	if settleReqs[1].settled || settleReqs[1].nodeID != "remote-1" || settleReqs[1].sessionID != "remote-child" || len(settleReqs[1].sessionIDs) != 0 {
		t.Fatalf("unexpected remote undo settle request: %+v", settleReqs[1])
	}
	var repinned []string
	for _, pr := range pinReqs {
		if pr.pinned {
			repinned = append(repinned, pr.id)
		}
	}
	if !slices.Equal(repinned, []string{"parent", "child-pinned"}) {
		t.Fatalf("expected only previously pinned sessions re-pinned, got %+v", pinReqs)
	}
	for _, id := range []string{"parent", "child-pinned", "child-unpinned", "@remote-1/remote-child"} {
		if s, ok := ctrl.AgentFindSession(id); !ok || s.SettledAt != nil {
			t.Fatalf("expected %s unsettled after undo, got ok=%v s=%+v", id, ok, s)
		}
	}
}

func TestAgentFamilyArchiveUnarchiveAndClearUnread(t *testing.T) {
	t.Run("archive multi-host batch and legacy fallback", func(t *testing.T) {
		var calls []struct {
			nodeID string
			method string
			id     string
			ids    []string
		}
		ctrl, host, _ := newTestSettleHarness(t, func(_ context.Context, nodeID, method string, params any) (json.RawMessage, error) {
			raw, _ := json.Marshal(params)
			var in struct {
				SessionID  string   `json:"session_id"`
				SessionIDs []string `json:"session_ids"`
			}
			_ = json.Unmarshal(raw, &in)
			calls = append(calls, struct {
				nodeID string
				method string
				id     string
				ids    []string
			}{nodeID: nodeID, method: method, id: in.SessionID, ids: in.SessionIDs})
			if nodeID == "remote-1" {
				// Simulate legacy remote server omitting archived_ids.
				return json.RawMessage(`{"index":{"revision":2}}`), nil
			}
			return json.RawMessage(`{"archived_ids":["parent","child"],"index":{"revision":2}}`), nil
		})
		seedSettleIndex(ctrl, []agentproto.Session{
			{ID: "parent", ProjectID: "proj-1", Status: "idle"},
			{ID: "child", ProjectID: "proj-1", Status: "idle", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
		}, []agentproto.Session{
			{ID: "@remote-1/r1", ProjectID: "@remote-1/proj-r", Status: "idle"},
			{ID: "@remote-1/r2", ProjectID: "@remote-1/proj-r", Status: "idle"},
		})

		ctrl.AgentArchiveSessions([]string{"parent", "child", "@remote-1/r1", "@remote-1/r2"})
		if len(host.toasts) != 0 {
			t.Fatalf("unexpected error toasts: %v", host.toasts)
		}
		if len(calls) != 3 {
			t.Fatalf("expected batch local call + batch+fallback remote calls (3), got %d: %+v", len(calls), calls)
		}
		if calls[0].nodeID != "" || !slices.Equal(calls[0].ids, []string{"parent", "child"}) {
			t.Fatalf("unexpected local archive call: %+v", calls[0])
		}
		if calls[1].nodeID != "remote-1" || !slices.Equal(calls[1].ids, []string{"r1", "r2"}) || calls[2].nodeID != "remote-1" || calls[2].id != "r2" {
			t.Fatalf("unexpected remote fallback archive calls: %+v", calls[1:])
		}
		for _, wantClosed := range []string{"parent", "child", "@remote-1/r1", "@remote-1/r2"} {
			if !slices.Contains(host.closedTerms, wantClosed) {
				t.Fatalf("expected terminal cleanup for %s, got %v", wantClosed, host.closedTerms)
			}
		}
	})

	t.Run("unarchive multi-host batch and legacy fallback", func(t *testing.T) {
		var calls []struct {
			nodeID string
			id     string
			ids    []string
		}
		ctrl, host, _ := newTestSettleHarness(t, func(_ context.Context, nodeID, method string, params any) (json.RawMessage, error) {
			if method != "agent.session.unarchive" {
				t.Fatalf("unexpected method %q", method)
			}
			raw, _ := json.Marshal(params)
			var in struct {
				SessionID  string   `json:"session_id"`
				SessionIDs []string `json:"session_ids"`
			}
			_ = json.Unmarshal(raw, &in)
			calls = append(calls, struct {
				nodeID string
				id     string
				ids    []string
			}{nodeID: nodeID, id: in.SessionID, ids: in.SessionIDs})
			if nodeID == "remote-1" {
				return json.RawMessage(`{"index":{"revision":3}}`), nil
			}
			return json.RawMessage(`{"unarchived_ids":["p1","c1"],"index":{"revision":3}}`), nil
		})

		ctrl.AgentUnarchiveSessions([]string{"p1", "c1", "@remote-1/rc1", "@remote-1/rc2"})
		if len(host.toasts) != 0 {
			t.Fatalf("unexpected error toasts: %v", host.toasts)
		}
		if len(calls) != 3 {
			t.Fatalf("expected 3 unarchive RPC calls, got %d: %+v", len(calls), calls)
		}
		if !slices.Equal(calls[0].ids, []string{"p1", "c1"}) {
			t.Fatalf("expected local batched unarchive, got %+v", calls[0])
		}
		if calls[1].nodeID != "remote-1" || !slices.Equal(calls[1].ids, []string{"rc1", "rc2"}) || calls[2].id != "rc2" {
			t.Fatalf("expected remote legacy fallback unarchive, got %+v", calls[1:])
		}
	})

	t.Run("clear unread cascades on mark read and rolls back on RPC error", func(t *testing.T) {
		var failUnread bool
		wantErr := errors.New("unread failed")
		var calls []struct {
			nodeID string
			id     string
			ids    []string
			unread bool
		}
		ctrl, host, p := newTestSettleHarness(t, func(_ context.Context, nodeID, method string, params any) (json.RawMessage, error) {
			if method != "agent.session.unread" {
				t.Fatalf("unexpected method %q", method)
			}
			raw, _ := json.Marshal(params)
			var in struct {
				SessionID  string   `json:"session_id"`
				SessionIDs []string `json:"session_ids"`
				Unread     bool     `json:"unread"`
			}
			_ = json.Unmarshal(raw, &in)
			calls = append(calls, struct {
				nodeID string
				id     string
				ids    []string
				unread bool
			}{nodeID: nodeID, id: in.SessionID, ids: in.SessionIDs, unread: in.Unread})
			if failUnread {
				return nil, wantErr
			}
			return json.RawMessage(`{"updated_ids":["parent","child-1"]}`), nil
		})
		p.Interface.SidebarSessionGroups = map[string]string{
			"child-r":   "parent",
			"child-det": kongproto.SidebarSessionGroupDetached,
		}
		seedSettleIndex(ctrl, []agentproto.Session{
			{ID: "parent", ProjectID: "proj-1", Status: "idle", HasUnread: false},
			{ID: "child-1", ProjectID: "proj-1", Status: "idle", HasUnread: true, AckedUnreadKey: "k1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
			{ID: "child-det", ProjectID: "proj-1", Status: "idle", HasUnread: true, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "parent"}},
		}, []agentproto.Session{
			{ID: "@remote-1/child-r", ProjectID: "@remote-1/proj-r", Status: "idle", HasUnread: true},
		})

		ctrl.AgentSetSessionUnread("parent", false)
		if len(calls) != 2 {
			t.Fatalf("expected 2 unread RPC calls (local + remote), got %d: %+v", len(calls), calls)
		}
		if calls[0].unread || calls[0].id != "child-1" || len(calls[0].ids) != 0 {
			t.Fatalf("unexpected local clear unread call: %+v", calls[0])
		}
		if calls[1].unread || calls[1].nodeID != "remote-1" || calls[1].id != "child-r" {
			t.Fatalf("unexpected remote clear unread call: %+v", calls[1])
		}
		if det, _ := ctrl.AgentFindSession("child-det"); !det.HasUnread {
			t.Fatalf("detached session must stay unread, got %+v", det)
		}
		if rch, _ := ctrl.AgentFindSession("@remote-1/child-r"); rch.HasUnread {
			t.Fatalf("remote grouped child should be read after mark-all-read, got %+v", rch)
		}

		// Now test rollback when RPC fails, including KeepActiveUnreadSessionID restoration.
		failUnread = true
		seedSettleIndex(ctrl, []agentproto.Session{
			{ID: "parent", ProjectID: "proj-1", Status: "idle", HasUnread: false},
			{ID: "child-1", ProjectID: "proj-1", Status: "idle", HasUnread: true, AckedUnreadKey: "k1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent"}},
		}, nil)
		ctrl.State.SidebarShelves.KeepActiveUnreadSessionID = "child-1"
		ctrl.AgentSetSessionUnread("parent", false)
		if len(host.toasts) == 0 || !errors.Is(host.toasts[len(host.toasts)-1], wantErr) {
			t.Fatalf("expected error toast on unread rollback, got %v", host.toasts)
		}
		if ch, _ := ctrl.AgentFindSession("child-1"); !ch.HasUnread || ch.AckedUnreadKey != "k1" {
			t.Fatalf("expected child-1 unread state rolled back, got %+v", ch)
		}
		if ctrl.State.SidebarShelves.KeepActiveUnreadSessionID != "child-1" {
			t.Fatalf("expected KeepActiveUnreadSessionID restored, got %q", ctrl.State.SidebarShelves.KeepActiveUnreadSessionID)
		}
	})
}
