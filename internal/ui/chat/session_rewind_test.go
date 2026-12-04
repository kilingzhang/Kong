package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

type rewindTestGateway struct {
	*historyTestGateway
}

func (g *rewindTestGateway) CallNodeRaw(_ context.Context, _, method string, params any) (json.RawMessage, uint64, error) {
	if g.call != nil {
		if err := g.call(method, params, nil); err != nil {
			return nil, 0, err
		}
	}
	return json.RawMessage(`{}`), 0, nil
}

type rewindTestHost struct {
	*historyTestHost
}

func (h *rewindTestHost) RunOnCodexBinaryMain(fn func())                     { h.updates <- fn }
func (h *rewindTestHost) AgentRunOnMain(fn func())                           { h.updates <- fn }
func (h *rewindTestHost) SessionLayouts() map[string]*kit.SessionPaneLayout  { return nil }
func (h *rewindTestHost) FindParkedOrHiddenBlock(string, string) *kit.UIBlock { return nil }
func (h *rewindTestHost) BlockWorkspaceServerIDByID(string) string            { return "" }

func newRewindTestController(t *testing.T) (*Controller, *rewindTestHost, *historyTestGateway) {
	t.Helper()
	host := &rewindTestHost{
		historyTestHost: &historyTestHost{
			fakeChatHost: newFakeChatHost(),
			updates:      make(chan func(), 16),
		},
	}
	gHost := &historyTestGatewayHost{host: host.historyTestHost}
	p, rt := prefs.Default(), gateway.NewRuntime()
	baseGW := &historyTestGateway{}
	rt.Client = &rewindTestGateway{historyTestGateway: baseGW}
	mgr := gateway.NewManager(gateway.ManagerConfig{
		RT:    &rt,
		Prefs: &p,
		Host:  gHost,
		Srv:   &gateway.ServerRuntime{Gen: 1, Status: kongproto.ServerStatus{InstanceID: "epoch"}},
	})
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)
	return ctrl, host, baseGW
}

func rewindTestTwoTurnsHydrate(sessionID string, seq uint64) agentproto.HydrateResult {
	return agentproto.HydrateResult{
		Session: agentproto.Session{ID: sessionID, ProjectID: "proj-1", Status: "idle"},
		LastSeq: seq,
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Status: "completed", Text: "first prompt"},
					{ID: "a-1", Kind: "assistant", Status: "completed", Text: "first reply"},
				},
			},
			{
				TurnID: "turn-2",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-2", Kind: "user", Status: "completed", Text: "second prompt"},
					{ID: "a-2", Kind: "assistant", Status: "completed", Text: "second reply"},
				},
			},
		},
	}
}

func rewindTestOneTurnHydrate(sessionID string, seq uint64) agentproto.HydrateResult {
	return agentproto.HydrateResult{
		Session: agentproto.Session{ID: sessionID, ProjectID: "proj-1", Status: "idle"},
		LastSeq: seq,
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Status: "completed", Text: "first prompt"},
					{ID: "a-1", Kind: "assistant", Status: "completed", Text: "first reply"},
				},
			},
		},
	}
}

func TestAgentRevertAndRollbackKeepTimelineWhenLiveSeqAdvancesDuringRewind(t *testing.T) {
	for _, mode := range []string{"revert", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			ctrl, host, backend := newRewindTestController(t)
			sessID := "s-rewind-" + mode
			ctrl.State.Index = agentproto.IndexSnapshot{
				Projects: []agentproto.Project{{ID: "proj-1", RootPath: t.TempDir()}},
				Sessions: []agentproto.Session{{ID: sessID, ProjectID: "proj-1", Status: "idle"}},
			}
			blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
			blk.SessionID = sessID
			ctrl.State.Attached[sessID] = true

			ctrl.ApplyAgentHydrateResult(rewindTestTwoTurnsHydrate(sessID, 10))
			sv := ctrl.State.EnsureSessionView(sessID)
			if len(sv.Items) != 4 || sv.LastSeq != 10 {
				t.Fatalf("initial items=%d seq=%d, want 4 and 10", len(sv.Items), sv.LastSeq)
			}

			rpcStarted := make(chan struct{}, 1)
			releaseRPC := make(chan struct{})
			attachReqs := make(chan map[string]any, 4)

			backend.call = func(method string, params, out any) error {
				switch method {
				case "agent.session.revert", "agent.session.rollback":
					rpcStarted <- struct{}{}
					<-releaseRPC
					*out.(*agentproto.HydrateResult) = rewindTestOneTurnHydrate(sessID, 11)
					return nil
				case "agent.session.attach":
					raw, _ := json.Marshal(params)
					var reqMap map[string]any
					_ = json.Unmarshal(raw, &reqMap)
					attachReqs <- reqMap
					*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
						Session:  agentproto.Session{ID: sessID, ProjectID: "proj-1", Status: "idle"},
						Replayed: true,
						LastSeq:  12,
						ReplayedEvents: []agentproto.SessionEvent{
							{SessionID: sessID, Type: "token_usage_updated", Seq: 12},
						},
					}
					return nil
				case "draft.put", "draft.delete":
					return nil
				default:
					return fmt.Errorf("unexpected RPC %s", method)
				}
			}

			var (
				doneCalled bool
				doneErr    error
			)
			if mode == "revert" {
				restore := agentRestoreDraft{BlockID: blk.ID, Text: "second prompt"}
				ctrl.agentRevertSession(sessID, "turn-2", &restore, func(err error) {
					doneCalled = true
					doneErr = err
				})
			} else {
				ctrl.agentRollbackSession(sessID, 1)
			}

			<-rpcStarted
			if sv.RewindInFlight != 1 {
				t.Fatalf("RewindInFlight = %d, want 1", sv.RewindInFlight)
			}
			// Simulate an upstream live event arriving before the rewind RPC returns
			// (e.g. Codex delayed thread/reverted notification advancing sv.LastSeq).
			ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
				SessionID: sessID,
				Type:      "thread_reverted",
				Seq:       12,
			})
			if sv.LastSeq != 12 {
				t.Fatalf("sv.LastSeq = %d, want 12 after in-flight event", sv.LastSeq)
			}

			close(releaseRPC)
			awaitHistoryUIUpdate(t, host.historyTestHost)

			if mode == "revert" {
				if !doneCalled || doneErr != nil {
					t.Fatalf("expected revert onDone(nil), got called=%v err=%v", doneCalled, doneErr)
				}
				if pv := ctrl.State.EnsurePaneView(blk.ID); pv.Draft != "second prompt" {
					t.Fatalf("restored draft = %q, want %q", pv.Draft, "second prompt")
				}
			}
			if sv.RewindInFlight != 0 {
				t.Fatalf("RewindInFlight = %d, want 0", sv.RewindInFlight)
			}
			if !sv.Hydration.Hydrated || len(sv.Items) != 2 || sv.Items[0].ID != "u-1" || sv.Items[1].ID != "a-1" {
				t.Fatalf("timeline lost items after %s: hydrated=%v items=%+v", mode, sv.Hydration.Hydrated, sv.Items)
			}
			if sv.TurnStatus["turn-2"] != "" {
				t.Fatalf("expected turn-2 status cleared, got %q", sv.TurnStatus["turn-2"])
			}

			select {
			case req := <-attachReqs:
				if hydFlag, _ := req["hydrate"].(bool); hydFlag {
					t.Fatalf("expected tail-replay attach with hydrate=false, got %+v", req)
				}
				if after, _ := req["after_seq"].(float64); uint64(after) != 11 {
					t.Fatalf("expected tail-replay attach after_seq=11, got %+v", req)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for tail-replay attach after rewind")
			}

			awaitHistoryUIUpdate(t, host.historyTestHost)
			if sv.LastSeq != 12 || len(sv.Items) != 2 {
				t.Fatalf("post-replay state: seq=%d items=%d, want 12 and 2", sv.LastSeq, len(sv.Items))
			}
		})
	}
}

func TestAgentRehydrateWithResetAppliesSnapshotWhenLiveSeqAdvanced(t *testing.T) {
	ctrl, host, backend := newRewindTestController(t)
	const sessID = "s-reset-rehydrate"
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", RootPath: t.TempDir()}},
		Sessions: []agentproto.Session{{ID: sessID, ProjectID: "proj-1", Status: "idle"}},
	}
	ctrl.State.Attached[sessID] = true
	ctrl.ApplyAgentHydrateResult(rewindTestTwoTurnsHydrate(sessID, 10))
	sv := ctrl.State.EnsureSessionView(sessID)

	attachStarted := make(chan struct{}, 1)
	releaseAttach := make(chan struct{})
	replayDone := make(chan struct{}, 1)

	backend.call = func(method string, params, out any) error {
		if method != "agent.session.attach" {
			return fmt.Errorf("unexpected RPC %s", method)
		}
		raw, _ := json.Marshal(params)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		if hydFlag, _ := req["hydrate"].(bool); hydFlag {
			attachStarted <- struct{}{}
			<-releaseAttach
			*out.(*agentproto.HydrateResult) = rewindTestOneTurnHydrate(sessID, 11)
			return nil
		}
		*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
			Session:  agentproto.Session{ID: sessID, ProjectID: "proj-1", Status: "idle"},
			Replayed: true,
			LastSeq:  12,
			ReplayedEvents: []agentproto.SessionEvent{
				{SessionID: sessID, Type: "token_usage_updated", Seq: 12},
			},
		}
		select {
		case replayDone <- struct{}{}:
		default:
		}
		return nil
	}

	ctrl.AgentRehydrateSessionWithReset(sessID, true)
	<-attachStarted

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sessID,
		Type:      "token_usage_updated",
		Seq:       12,
	})
	close(releaseAttach)
	awaitHistoryUIUpdate(t, host.historyTestHost)

	if !sv.Hydration.Hydrated || len(sv.Items) != 2 || sv.Items[0].ID != "u-1" || sv.Items[1].ID != "a-1" {
		t.Fatalf("expected reset-rehydrate to preserve turn-1 despite newer live seq, got hydrated=%v items=%+v", sv.Hydration.Hydrated, sv.Items)
	}
	<-replayDone
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if sv.LastSeq != 12 || len(sv.Items) != 2 {
		t.Fatalf("post-replay state: seq=%d items=%d, want 12 and 2", sv.LastSeq, len(sv.Items))
	}
}

func TestAgentSlashRollbackGuardsAndClearsStaleAttach(t *testing.T) {
	ctrl, host, backend := newRewindTestController(t)
	const sessID = "s-slash-rollback"
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", RootPath: t.TempDir()}},
		Sessions: []agentproto.Session{{ID: sessID, ProjectID: "proj-1", Status: "idle", MessageCount: 1}},
	}
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID = sessID

	sv := ctrl.State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Hydration.AttachInFlight = true
	prevAttachOp := sv.Hydration.AttachOp
	ctrl.applyAuthoritativeRehydrate(sessID, rewindTestOneTurnHydrate(sessID, 5))
	if sv.Hydration.AttachOp != prevAttachOp+1 || sv.Hydration.AttachInFlight {
		t.Fatalf("expected AttachOp bumped (%d -> %d) and AttachInFlight=false, got op=%d inflight=%v",
			prevAttachOp, prevAttachOp+1, sv.Hydration.AttachOp, sv.Hydration.AttachInFlight)
	}

	var rollbackRPCCalls int
	backend.call = func(method string, _, _ any) error {
		if method == "agent.session.rollback" {
			rollbackRPCCalls++
		}
		return nil
	}

	// Trailing steer and internal scheduler prompt must be skipped in favor of turn-1's real user message.
	turnUser := &AgentRenderItem{ID: "u-1", Kind: "user", TurnID: "turn-1", Text: "first prompt"}
	steerUser := &AgentRenderItem{ID: "u-steer", Kind: "user", TurnID: "turn-1", Phase: "steer", Text: "steer follow-up"}
	schedUser := &AgentRenderItem{ID: "u-sched", Kind: "user", TurnID: "turn-2", Text: "<kong_scheduler_context>auto wake</kong_scheduler_context>"}
	sv.Items = []*AgentRenderItem{turnUser, steerUser, schedUser}

	// Running / active work / in-flight rewind / hydrated empty sessions must never trigger confirm or silent rollback.
	sv.Status = "running"
	ctrl.agentExecuteSlashRollback(blk)
	if ctrl.State.MediaModals.RollbackConfirm.Open || rollbackRPCCalls != 0 {
		t.Fatalf("expected /rollback blocked while running, open=%v rpc=%d", ctrl.State.MediaModals.RollbackConfirm.Open, rollbackRPCCalls)
	}
	sv.Status = "idle"
	sv.RewindInFlight = 1
	ctrl.agentExecuteSlashRollback(blk)
	ctrl.AgentOpenRollbackConfirm(blk.ID, sv, turnUser)
	if ctrl.State.MediaModals.RollbackConfirm.Open || rollbackRPCCalls != 0 {
		t.Fatalf("expected rollback confirm blocked while RewindInFlight>0")
	}
	sv.RewindInFlight = 0

	ctrl.agentExecuteSlashRollback(blk)
	if !ctrl.State.MediaModals.RollbackConfirm.Open || ctrl.State.MediaModals.RollbackConfirm.turnID != "turn-1" || ctrl.State.MediaModals.RollbackConfirm.Restore.Text != "first prompt" {
		t.Fatalf("expected /rollback confirm targeted at turn-1 real prompt, got %+v", ctrl.State.MediaModals.RollbackConfirm)
	}
	ctrl.State.MediaModals.RollbackConfirm = AgentRollbackConfirm{}

	sv.Items = nil
	ctrl.agentExecuteSlashRollback(blk)
	if ctrl.State.MediaModals.RollbackConfirm.Open || rollbackRPCCalls != 0 {
		t.Fatalf("expected hydrated empty session /rollback not to invoke silent RPC, open=%v rpc=%d", ctrl.State.MediaModals.RollbackConfirm.Open, rollbackRPCCalls)
	}
}
