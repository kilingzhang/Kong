package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/chat/toolcards"
	"kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
)

func (*historyTestHost) PromoteDraftPanesToSession(*kit.UIBlock, string)       {}
func (*historyTestHost) ChatBlockOwnerKey(*kit.UIBlock, string, string) string { return "" }
func (*historyTestHost) StashSessionPanesForChatBlock(*kit.WorkspaceWindow, *kit.UIBlock, string, string) {
}
func (*historyTestHost) RestoreSessionPanesForChatBlock(*kit.WorkspaceWindow, *kit.UIBlock, string) {}
func (*historyTestHost) ParkActiveWorkbenchForSessionSwitch(*kit.WorkspaceWindow) bool              { return false }
func (*historyTestHost) SyncWorkbenchProjectID(string, string)                                      {}
func (*historyTestHost) WorkbenchDockedChatForBlock(string) *kit.UIBlock                            { return nil }
func (*historyTestHost) CanSummonWorkbenchChatForBlock(string) bool                                 { return false }
func (*historyTestHost) SummonWorkbenchChatForBlock(string) *kit.UIBlock                            { return nil }
func (*historyTestHost) ResetTDTransientState(string)                                               {}
func (*historyTestHost) Voice() *voice.Controller                                                   { return nil }
func (*historyTestHost) ToolCards() *toolcards.Controller                                           { return nil }
func (*historyTestHost) InvalidateArchiveCache()                                                    {}
func (*historyTestHost) IsAgentAutoTitleEnabled() bool                                              { return false }
func (*historyTestHost) IsSessionVisibleInWorkspace(string) bool                                    { return true }
func (*historyTestHost) ClearAgentSessionRead(string)                                               {}
func (*historyTestHost) ClaudeStatusForServer(string) (agentproto.ClaudeStatus, bool) {
	return agentproto.ClaudeStatus{Probed: true, Models: []agentproto.ModelOption{{ID: "m"}}}, true
}
func (*historyTestHost) RefreshClaudeStatusForServerAsync(string, bool) {}
func (*historyTestHost) FakeAgentSandboxEnabledForServer(string) bool   { return false }
func (*historyTestHost) ProfileSync() *gateway.ProfileSync              { return nil }
func (*historyTestHost) SyncTurnDiffPreviewPanes(string, string)        {}

func (g *historyTestGateway) CallNodeRaw(_ context.Context, _, method string, params any) (json.RawMessage, error) {
	if g.call == nil {
		return json.RawMessage(`{}`), nil
	}
	var out any
	switch method {
	case "agent.session.older_turns":
		out = new(agentproto.OlderTurnsResult)
	case "agent.session.item_detail":
		out = new(agentproto.ItemDetailResult)
	default:
		out = new(agentproto.HydrateResult)
	}
	if err := g.call(method, params, out); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	return raw, err
}

func (h *historyTestGatewayHost) FindProject(projectID string) (agentproto.Project, bool) {
	for _, p := range h.ctrl.State.Index.Projects {
		if p.ID == projectID {
			return p, true
		}
	}
	return agentproto.Project{}, false
}

func (*historyTestGatewayHost) SavePreferences()                          {}
func (*historyTestGatewayHost) IsPersistSettings() bool                   { return false }
func (*historyTestGatewayHost) RecordDiag(string, string, map[string]any) {}
func (*historyTestGatewayHost) MaybeApplyUpdateWhenIdle()                 {}
func (*historyTestGatewayHost) MaybeAdvanceServerUpdate()                 {}

func TestApplyAgentSessionEventSeqGapTriggersReplayAndDeferredTail(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	host.runtimeReady = true

	const sid = "sess-gap"
	a.State.Index.Sessions = []agentproto.Session{{ID: sid, ProjectID: "proj-1", Status: "running"}}
	sv := a.State.EnsureSessionView(sid)
	sv.Hydration.Hydrated = true
	a.State.Attached[sid] = true

	var attachAfterSeqs []uint64
	callNum := 0
	backend.call = func(method string, params, out any) error {
		if method != "agent.session.attach" {
			return fmt.Errorf("unexpected RPC %s", method)
		}
		p := params.(map[string]any)
		if p["hydrate"] != false || p["batch_replay"] != true {
			return fmt.Errorf("expected replay attach, got %v", p)
		}
		afterSeq, ok := p["after_seq"].(uint64)
		if !ok {
			return fmt.Errorf("missing after_seq in %v", p)
		}
		attachAfterSeqs = append(attachAfterSeqs, afterSeq)
		callNum++
		if callNum == 1 {
			*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
				Session:  agentproto.Session{ID: sid, ProjectID: "proj-1", Status: "running"},
				Replayed: true,
				LastSeq:  4,
				ReplayedEvents: []agentproto.SessionEvent{
					{Seq: 1, SessionID: sid, TurnID: "t-1", Type: "turn_started"},
					{Seq: 2, SessionID: sid, TurnID: "t-1", ItemID: "u-1", Type: "item_started", Status: "user", Text: "hello"},
					{Seq: 3, SessionID: sid, TurnID: "t-1", ItemID: "a-1", Type: "agent_delta", Delta: "First "},
					{Seq: 4, SessionID: sid, TurnID: "t-1", ItemID: "a-1", Type: "agent_delta", Delta: "part."},
				},
			}
			return nil
		}
		*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
			Session:  agentproto.Session{ID: sid, ProjectID: "proj-1", Status: "idle"},
			Replayed: true,
			LastSeq:  5,
			ReplayedEvents: []agentproto.SessionEvent{
				{Seq: 5, SessionID: sid, TurnID: "t-1", Type: "turn_completed", Status: "completed"},
			},
		}
		return nil
	}

	// Simulate dropped early events 1..3: seq 4 arrives first on a brand-new session.
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 4, SessionID: sid, TurnID: "t-1", ItemID: "a-1", Type: "agent_delta", Delta: "part.",
	})
	if sv.LastSeq != 0 {
		t.Fatalf("seq gap must not advance LastSeq before replay; got %d", sv.LastSeq)
	}
	if !sv.Hydration.AttachInFlight {
		t.Fatal("expected seq gap to trigger catch-up attach")
	}

	// While the first catch-up attach is in flight (which will only cover up to seq 4),
	// live seq 5 (turn_completed) arrives and must be deferred rather than lost.
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq: 5, SessionID: sid, TurnID: "t-1", Type: "turn_completed", Status: "completed",
	})
	if sv.LastSeq != 0 || sv.Hydration.DeferredLiveSeq != 5 {
		t.Fatalf("expected seq 5 deferred while attach in flight, got lastSeq=%d deferred=%d", sv.LastSeq, sv.Hydration.DeferredLiveSeq)
	}

	awaitHistoryUIUpdate(t, host)
	awaitHistoryUIUpdate(t, host)

	if len(attachAfterSeqs) != 2 || attachAfterSeqs[0] != 0 || attachAfterSeqs[1] != 4 {
		t.Fatalf("expected replay after_seq [0, 4], got %v", attachAfterSeqs)
	}
	if sv.LastSeq != 5 || sv.Status != "idle" {
		t.Fatalf("expected final LastSeq=5 Status=idle, got seq=%d status=%q", sv.LastSeq, sv.Status)
	}
	if len(sv.Items) != 2 || sv.Items[0].Text != "hello" || sv.Items[1].Text != "First part." {
		t.Fatalf("expected full recovered items [hello, First part.], got %+v", sv.Items)
	}
}

func TestBindCreatedAgentSessionRemoteAndUnattachedCatchUp(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	host.runtimeReady = true

	// Register online remote mesh peer so HasControlBackendFor("peer-b") is true.
	a.gw.Mu.Lock()
	a.gw.Nodes["peer-b"] = &gateway.MeshNodeState{
		ServerConnState: gateway.ServerConnState{
			Gen:       1,
			Connected: true,
			Providers: gateway.MeshNodeProviderSnapshots{
				DaemonLoaded:         true,
				DaemonUpdatedAt:      time.Now(),
				DaemonStatus:         agentproto.DaemonStatus{Models: []agentproto.ModelOption{{ID: "m"}}},
				AntigravityLoaded:    true,
				AntigravityUpdatedAt: time.Now(),
				AntigravityStatus:    agentproto.AntigravityStatus{Account: agentproto.AccountStatus{SignedIn: true}, Models: []agentproto.ModelOption{{ID: "m"}}},
			},
		},
	}
	a.gw.Mu.Unlock()
	a.gwMgr.EnsureExtCLIMaps()
	a.State.BinExtB.ExtBinariesServerLoaded["peer-b"] = true

	attachReqs := make(chan map[string]any, 4)
	backend.call = func(method string, params, out any) error {
		if method != "agent.session.attach" {
			return fmt.Errorf("unexpected RPC %s", method)
		}
		raw, _ := json.Marshal(params)
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		attachReqs <- p
		sid, _ := p["session_id"].(string)
		*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
			Session:  agentproto.Session{ID: sid, Status: "running"},
			Replayed: true,
			LastSeq:  2,
			ReplayedEvents: []agentproto.SessionEvent{
				{Seq: 1, SessionID: sid, TurnID: "t-1", Type: "turn_started"},
				{Seq: 2, SessionID: sid, TurnID: "t-1", ItemID: "a-1", Type: "agent_delta", Delta: "remote reply"},
			},
		}
		return nil
	}

	// Case 1: Remote peer created session returns AlreadyAttached=true, LastSeq=0.
	// Must still trigger catch-up replay from after_seq=0 to recover events dropped
	// before ingress peerHub registered trackRemoteAttach.
	remoteSessID := "@peer-b/s-remote-1"
	remoteProjID := "@peer-b/p-remote-1"
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	a.BindCreatedAgentSession(
		AgentTurnSubmitRequest{ProjectID: remoteProjID, BlockID: blk.ID, Prompt: "hi peer"},
		AgentCreatedSessionBind{
			Session:         agentproto.Session{ID: remoteSessID, ProjectID: remoteProjID, Status: "running"},
			Index:           &agentproto.IndexSnapshot{Projects: []agentproto.Project{{ID: remoteProjID}}, Sessions: []agentproto.Session{{ID: remoteSessID, ProjectID: remoteProjID, Status: "running"}}},
			AlreadyAttached: true,
			LastSeq:         0,
			TurnStarted:     true,
			StartedTurnID:   "t-1",
		},
	)
	awaitHistoryUIUpdate(t, host)
	select {
	case req := <-attachReqs:
		if req["hydrate"] != false || req["after_seq"] != float64(0) {
			t.Fatalf("expected remote create catch-up replay from 0, got %v", req)
		}
	default:
		t.Fatal("expected catch-up attach RPC for remote created session")
	}
	svRemote := a.State.EnsureSessionView(remoteSessID)
	if svRemote.LastSeq != 2 || len(svRemote.Items) < 2 || svRemote.Items[len(svRemote.Items)-1].Text != "remote reply" {
		t.Fatalf("expected remote reply recovered, got seq=%d items=%+v", svRemote.LastSeq, svRemote.Items)
	}

	// Case 2: Local session where ingress socket rotated mid-create (AlreadyAttached=false, LastSeq=2).
	// Must NOT jump sv.LastSeq to 2; SyncAgentAttachments must replay from after_seq=0.
	localSessID := "s-rotated-1"
	localProjID := "p-local-1"
	blk2 := host.layout.CreateBlock(kit.BlockKindAgentChat)
	a.BindCreatedAgentSession(
		AgentTurnSubmitRequest{ProjectID: localProjID, BlockID: blk2.ID, Prompt: "hi local"},
		AgentCreatedSessionBind{
			Session:         agentproto.Session{ID: localSessID, ProjectID: localProjID, Status: "running"},
			Index:           &agentproto.IndexSnapshot{Projects: []agentproto.Project{{ID: localProjID}}, Sessions: []agentproto.Session{{ID: localSessID, ProjectID: localProjID, Status: "running"}}},
			AlreadyAttached: false,
			LastSeq:         2,
			TurnStarted:     true,
			StartedTurnID:   "t-1",
		},
	)
	awaitHistoryUIUpdate(t, host)
	select {
	case req := <-attachReqs:
		if req["hydrate"] != false || req["after_seq"] != float64(0) {
			t.Fatalf("expected unattached create to replay from after_seq=0, got %v", req)
		}
	default:
		t.Fatal("expected SyncAgentAttachments to attach unattached created session")
	}
	svLocal := a.State.EnsureSessionView(localSessID)
	if svLocal.LastSeq != 2 {
		t.Fatalf("expected local session replayed to seq 2, got %d", svLocal.LastSeq)
	}
}

func TestApplyBoundAtomicTurnStartInsertsUserBeforeEarlyLiveItems(t *testing.T) {
	a, host, _ := newHistoryTestController(t)
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID = "s-order"
	sv := a.State.EnsureSessionView("s-order")
	sv.Items = []*AgentRenderItem{
		{ID: "thought-1", TurnID: "turn-1", Kind: "thought", ThoughtSummary: "thinking"},
		{ID: "ans-1", TurnID: "turn-1", Kind: "assistant", Text: "early delta"},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}

	opt := a.NewOptimisticAgentUserItem("first prompt", "first prompt", nil, nil, nil, nil)
	a.ApplyBoundAtomicTurnStart(sv, a.State.EnsurePaneView(blk.ID), AgentTurnSubmitRequest{
		BlockID:     blk.ID,
		Prompt:      "first prompt",
		PrebuiltOpt: opt,
	}, "turn-1")

	if len(sv.Items) != 3 || sv.Items[0] != opt || sv.Items[1].ID != "thought-1" || sv.Items[2].ID != "ans-1" {
		t.Fatalf("expected optimistic user inserted before early turn items, got %+v", sv.Items)
	}
}

func TestBuildKnownTurnFingerprintsSkipsUnhydratedView(t *testing.T) {
	sv := NewAgentSessionView()
	sv.Hydration.Hydrated = false
	sv.Items = []*AgentRenderItem{
		{ID: "a-partial", TurnID: "turn-1", Kind: "assistant", Text: "tail only", Completed: true, Status: "completed"},
	}
	if fps := BuildKnownTurnFingerprints(sv); len(fps) != 0 {
		t.Fatalf("expected nil known-turn fingerprints for unhydrated view, got %+v", fps)
	}
}
