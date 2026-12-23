//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stubSchedulerModule struct {
	id         string
	order      int
	beforeFn   func(ctx context.Context, s *agentproto.Session, plan *TurnPlan) error
	approvalFn func(ctx context.Context, s *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error)
	stepFn     func(ctx context.Context, s *agentproto.Session, step StepEvent) error
	settledFn  func(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) (SettledAction, error)

	beforeCalls   atomic.Int32
	approvalCalls atomic.Int32
	stepCalls     atomic.Int32
	settledCalls  atomic.Int32
}

func (m *stubSchedulerModule) ID() string { return m.id }
func (m *stubSchedulerModule) Order() int { return m.order }

func (m *stubSchedulerModule) BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *TurnPlan) error {
	m.beforeCalls.Add(1)
	if m.beforeFn != nil {
		return m.beforeFn(ctx, s, plan)
	}
	return nil
}

func (m *stubSchedulerModule) OnApprovalRequest(ctx context.Context, s *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error) {
	m.approvalCalls.Add(1)
	if m.approvalFn != nil {
		return m.approvalFn(ctx, s, req)
	}
	return ApprovalDecision{Action: ApprovalPassThrough}, nil
}

func (m *stubSchedulerModule) OnStepObserved(ctx context.Context, s *agentproto.Session, step StepEvent) error {
	m.stepCalls.Add(1)
	if m.stepFn != nil {
		return m.stepFn(ctx, s, step)
	}
	return nil
}

func (m *stubSchedulerModule) OnTurnSettled(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) (SettledAction, error) {
	m.settledCalls.Add(1)
	if m.settledFn != nil {
		return m.settledFn(ctx, s, outcome)
	}
	return SettledAction{Kind: SettledLetRest}, nil
}

// testGuardPriorityPeer is a stop guard that outranks Goal Guard [32].
const testGuardPriorityPeer = 31

type stubRoomModule struct {
	*stubSchedulerModule
	pendingFn func(s *agentproto.Session) bool
	idleFn    func(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) error
	idleCalls atomic.Int32
}

func (m *stubRoomModule) HasPendingWork(s *agentproto.Session) bool {
	if m.pendingFn != nil {
		return m.pendingFn(s)
	}
	return false
}

func (m *stubRoomModule) OnSessionIdle(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) error {
	m.idleCalls.Add(1)
	if m.idleFn != nil {
		return m.idleFn(ctx, s, outcome)
	}
	return nil
}

func TestHookChainDefaultSingleModelZeroCalls(t *testing.T) {
	reg := NewProfileRegistry()
	chain := NewHookChain(reg)

	goalMod := &stubSchedulerModule{id: "goal", order: OrderGoal}
	roomMod := &stubRoomModule{stubSchedulerModule: &stubSchedulerModule{id: "room", order: OrderRoom}}
	orcMod := &stubSchedulerModule{id: "orchestrator", order: OrderOrchestrator}
	customMod := &stubSchedulerModule{id: "custom", order: 50}

	chain.Register(orcMod)
	chain.Register(customMod)
	chain.Register(goalMod)
	chain.Register(roomMod)

	// Default session: all 3 SessionSchedulers pointers nil.
	sess := &agentproto.Session{
		ID:            "sess-default",
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "medium", ""),
	}

	plan := &TurnPlan{}
	if err := chain.RunBeforeTurnStart(context.Background(), sess, plan); err != nil {
		t.Fatalf("RunBeforeTurnStart: %v", err)
	}
	dec, err := chain.RunOnApprovalRequest(context.Background(), sess, ApprovalRequest{
		Kind:     agentproto.PendingRequestCommandExecution,
		ToolName: "bash",
	})
	if err != nil {
		t.Fatalf("RunOnApprovalRequest: %v", err)
	}
	if dec.Action != ApprovalPassThrough {
		t.Fatalf("expected ApprovalPassThrough, got %q", dec.Action)
	}
	if err := chain.RunOnStepObserved(context.Background(), sess, StepEvent{Kind: StepKindCommand}); err != nil {
		t.Fatalf("RunOnStepObserved: %v", err)
	}
	settled, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("RunOnTurnSettled: %v", err)
	}
	if settled.Kind != SettledLetRest {
		t.Fatalf("expected SettledLetRest, got %q", settled.Kind)
	}

	for _, mod := range []*stubSchedulerModule{goalMod, roomMod.stubSchedulerModule, orcMod, customMod} {
		if mod.beforeCalls.Load() != 0 || mod.approvalCalls.Load() != 0 || mod.stepCalls.Load() != 0 || mod.settledCalls.Load() != 0 {
			t.Fatalf("module %s was called in default single-model mode (before=%d approval=%d step=%d settled=%d)",
				mod.id, mod.beforeCalls.Load(), mod.approvalCalls.Load(), mod.stepCalls.Load(), mod.settledCalls.Load())
		}
	}
	if roomMod.idleCalls.Load() != 0 {
		t.Fatalf("expected 0 IdleObserver calls in default mode, got %d", roomMod.idleCalls.Load())
	}
}

func TestHookChainBeforeTurnStartOrderAndAbortShortCircuit(t *testing.T) {
	chain := NewHookChain(NewProfileRegistry())
	var seq []string

	orcMod := &stubSchedulerModule{
		id:    "orchestrator",
		order: OrderOrchestrator,
		beforeFn: func(_ context.Context, _ *agentproto.Session, plan *TurnPlan) error {
			seq = append(seq, "orchestrator")
			plan.AppendContext = append(plan.AppendContext, "<plan>")
			return nil
		},
	}
	roomMod := &stubSchedulerModule{
		id:    "room",
		order: OrderRoom,
		beforeFn: func(_ context.Context, _ *agentproto.Session, plan *TurnPlan) error {
			seq = append(seq, "room")
			plan.AppendContext = append(plan.AppendContext, "<room>")
			return nil
		},
	}
	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		beforeFn: func(_ context.Context, _ *agentproto.Session, plan *TurnPlan) error {
			seq = append(seq, "goal")
			plan.AppendContext = append(plan.AppendContext, "<goal>")
			return nil
		},
	}

	// Register out of order to verify sorting by Order().
	chain.Register(orcMod)
	chain.Register(roomMod)
	chain.Register(goalMod)

	mods := chain.Modules()
	gotIDs := []string{mods[0].ID(), mods[1].ID(), mods[2].ID()}
	if !slices.Equal(gotIDs, []string{"goal", "room", "orchestrator"}) {
		t.Fatalf("unexpected module order: %v", gotIDs)
	}

	sess := &agentproto.Session{
		ID: "sess-all3",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active", Objective: "ship"},
			Room:         &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "plan"},
		},
	}

	plan := &TurnPlan{}
	if err := chain.RunBeforeTurnStart(context.Background(), sess, plan); err != nil {
		t.Fatalf("RunBeforeTurnStart: %v", err)
	}
	if !slices.Equal(seq, []string{"goal", "room", "orchestrator"}) {
		t.Fatalf("expected execution order [goal room orchestrator], got %v", seq)
	}
	if !slices.Equal(plan.AppendContext, []string{"<goal>", "<room>", "<plan>"}) {
		t.Fatalf("unexpected AppendContext: %v", plan.AppendContext)
	}

	// Verify short-circuit on plan.AbortReason != "".
	seq = nil
	goalMod.beforeFn = func(_ context.Context, _ *agentproto.Session, plan *TurnPlan) error {
		seq = append(seq, "goal")
		plan.AbortReason = "token budget exceeded"
		plan.AbortAsPaused = true
		return nil
	}
	abortPlan := &TurnPlan{}
	if err := chain.RunBeforeTurnStart(context.Background(), sess, abortPlan); err != nil {
		t.Fatalf("RunBeforeTurnStart abort: %v", err)
	}
	if !slices.Equal(seq, []string{"goal"}) {
		t.Fatalf("expected short-circuit after goal abort, got %v", seq)
	}
	if abortPlan.AbortReason != "token budget exceeded" || !abortPlan.AbortAsPaused {
		t.Fatalf("expected AbortReason preserved, got %+v", abortPlan)
	}
}

func TestHookChainApprovalNeverBlocksUserInputAndShortCircuits(t *testing.T) {
	chain := NewHookChain(NewProfileRegistry())
	var called []string

	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		approvalFn: func(_ context.Context, _ *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error) {
			called = append(called, "goal")
			if req.ToolName == "read_only_check" {
				return ApprovalDecision{Action: ApprovalAllow, Reason: "auto-allowed"}, nil
			}
			return ApprovalDecision{Action: ApprovalPassThrough}, nil
		},
	}
	orcMod := &stubSchedulerModule{
		id:    "orchestrator",
		order: OrderOrchestrator,
		approvalFn: func(_ context.Context, _ *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error) {
			called = append(called, "orchestrator")
			return ApprovalDecision{Action: ApprovalDeny, Reason: "soft gate active"}, nil
		},
	}
	chain.Register(orcMod)
	chain.Register(goalMod)

	sess := &agentproto.Session{
		ID: "sess-approval",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "execute"},
		},
	}

	// 1. IsUserInput == true MUST NEVER be blocked and invokes zero modules.
	for _, req := range []ApprovalRequest{
		{Kind: agentproto.PendingRequestCommandExecution, ToolName: "AskUserQuestion", IsUserInput: true},
		{Kind: agentproto.PendingRequestUserInput, ToolName: "question"},
		{Kind: agentproto.PendingRequestDynamicToolCall, ToolName: "AskUserQuestion"},
	} {
		dec, err := chain.RunOnApprovalRequest(context.Background(), sess, req)
		if err != nil {
			t.Fatalf("userInput approval error: %v", err)
		}
		if dec.Action != ApprovalPassThrough {
			t.Fatalf("expected userInput request %+v to pass through, got %+v", req, dec)
		}
	}
	if len(called) != 0 {
		t.Fatalf("expected zero module calls for user input requests, got %v", called)
	}

	// 2. Short-circuit on ApprovalAllow from Goal (Orchestrator must not run).
	dec, err := chain.RunOnApprovalRequest(context.Background(), sess, ApprovalRequest{
		Kind:     agentproto.PendingRequestCommandExecution,
		ToolName: "read_only_check",
	})
	if err != nil {
		t.Fatalf("allow request error: %v", err)
	}
	if dec.Action != ApprovalAllow || dec.HandledBy != "goal" {
		t.Fatalf("expected ApprovalAllow handled by goal, got %+v", dec)
	}
	if !slices.Equal(called, []string{"goal"}) {
		t.Fatalf("expected short-circuit after goal allow, got %v", called)
	}

	// 3. Pass-through from Goal -> ApprovalDeny from Orchestrator.
	called = nil
	dec, err = chain.RunOnApprovalRequest(context.Background(), sess, ApprovalRequest{
		Kind:     agentproto.PendingRequestCommandExecution,
		ToolName: "bash",
	})
	if err != nil {
		t.Fatalf("deny request error: %v", err)
	}
	if dec.Action != ApprovalDeny || dec.HandledBy != "orchestrator" {
		t.Fatalf("expected ApprovalDeny handled by orchestrator, got %+v", dec)
	}
	if !slices.Equal(called, []string{"goal", "orchestrator"}) {
		t.Fatalf("expected [goal orchestrator], got %v", called)
	}
}

func TestHookChainStepObservedFanOutAndDynamicActivation(t *testing.T) {
	chain := NewHookChain(NewProfileRegistry())
	var seen []string

	errRoom := errors.New("room step warning")
	roomMod := &stubSchedulerModule{
		id:    "room",
		order: OrderRoom,
		stepFn: func(_ context.Context, s *agentproto.Session, _ StepEvent) error {
			seen = append(seen, "room")
			// Simulate a module enabling Orchestrator in memory mid-turn.
			s.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "plan_review"}
			return errRoom
		},
	}
	orcMod := &stubSchedulerModule{
		id:    "orchestrator",
		order: OrderOrchestrator,
		stepFn: func(_ context.Context, _ *agentproto.Session, _ StepEvent) error {
			seen = append(seen, "orchestrator")
			return nil
		},
	}
	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		stepFn: func(_ context.Context, _ *agentproto.Session, _ StepEvent) error {
			seen = append(seen, "goal")
			return nil
		},
	}

	chain.Register(orcMod)
	chain.Register(roomMod)
	chain.Register(goalMod)

	// Goal is nil (inactive), Room active, Orchestrator initially nil until the room module enables it.
	sess := &agentproto.Session{
		ID: "sess-worker",
		Schedulers: agentproto.SessionSchedulers{
			Room: &agentproto.RoomBinding{RoomID: "room-1", MemberID: "w1"},
		},
	}

	err := chain.RunOnStepObserved(context.Background(), sess, StepEvent{Kind: StepKindCommand, Command: "go test"})
	if !errors.Is(err, errRoom) {
		t.Fatalf("expected joined room error, got %v", err)
	}
	if !slices.Equal(seen, []string{"room", "orchestrator"}) {
		t.Fatalf("expected fan-out to [room orchestrator] (skipping inactive goal), got %v", seen)
	}
}

func TestHookChainOnTurnSettledP1FaultRecoveryChain(t *testing.T) {
	reg := NewProfileRegistry(
		agentproto.ExecutionProfile{
			ID:                 "primary",
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
			Model:              "claude-opus-4-6",
			FailoverChain:      []string{"fallback-a", "fallback-b"},
		},
		agentproto.ExecutionProfile{
			ID:                 "fallback-a",
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-5.3-codex-spark",
			FailoverChain:      []string{"primary"}, // cyclic back-edge must NOT loop
		},
		agentproto.ExecutionProfile{
			ID:                 "fallback-b",
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:backup",
			Model:              "claude-sonnet-4-6",
		},
	)
	chain := NewHookChain(reg)

	orcMod := &stubSchedulerModule{
		id:    "orchestrator",
		order: OrderOrchestrator,
		settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
			return SettledAction{Kind: SettledContinueTurn, Tier: TierIntraTurnPhase}, nil
		},
	}
	roomMod := &stubRoomModule{stubSchedulerModule: &stubSchedulerModule{id: "room", order: OrderRoom}}
	chain.Register(orcMod)
	chain.Register(roomMod)

	sess := &agentproto.Session{
		ID: "sess-failover",
		Schedulers: agentproto.SessionSchedulers{
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "execute"},
			Room:         &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"},
		},
	}

	primary, _ := reg.Get("primary")

	// Hop 1: primary hits 429 -> rotates to fallback-a and SKIPS P2/P3/P4.
	act1, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{
		Status:        "failed",
		IsRateLimited: true,
		ActiveProfile: primary,
		UnifiedDiff:   "diff --git a/x.go b/x.go\n+ok\n",
		ErrorText:     "HTTP 429 rate_limit_error",
	})
	if err != nil {
		t.Fatalf("hop 1 error: %v", err)
	}
	if act1.Kind != SettledRetryWithFailover || act1.Tier != TierFaultRecovery {
		t.Fatalf("expected P1 SettledRetryWithFailover, got %+v", act1)
	}
	if act1.ProfileOverride == nil || act1.ProfileOverride.ID != "fallback-a" {
		t.Fatalf("expected failover to fallback-a, got %+v", act1.ProfileOverride)
	}
	if act1.Handoff == nil || act1.Handoff.Kind != "failover" || act1.Handoff.UnifiedDiff == "" {
		t.Fatalf("expected failover HandoffBundle preserving diff, got %+v", act1.Handoff)
	}
	if orcMod.settledCalls.Load() != 0 || roomMod.settledCalls.Load() != 0 || roomMod.idleCalls.Load() != 0 {
		t.Fatalf("expected P2/P3/P4 skipped on P1 retry")
	}

	// Hop 2: fallback-a hits transient fault -> skips cyclic primary, rotates via origin chain to fallback-b.
	act2, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{
		Status:           "failed",
		IsTransientFault: true,
		ActiveProfile:    *act1.ProfileOverride,
		ErrorText:        "503 upstream overloaded",
	})
	if err != nil {
		t.Fatalf("hop 2 error: %v", err)
	}
	if act2.Kind != SettledRetryWithFailover || act2.ProfileOverride == nil || act2.ProfileOverride.ID != "fallback-b" {
		t.Fatalf("expected failover to fallback-b, got %+v", act2)
	}

	// Hop 3: fallback-b fails -> failover chain exhausted -> falls through to P2.
	act3, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{
		Status:           "failed",
		IsTransientFault: true,
		ActiveProfile:    *act2.ProfileOverride,
	})
	if err != nil {
		t.Fatalf("hop 3 error: %v", err)
	}
	if act3.Kind != SettledContinueTurn || act3.Tier != TierIntraTurnPhase {
		t.Fatalf("expected fallthrough to P2 once failover chain exhausted, got %+v", act3)
	}

	// Healthy turn clears failover state so primary can fail over again on a later outage.
	orcMod.settledFn = nil
	if _, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{
		Status:        "completed",
		ActiveProfile: primary,
	}); err != nil {
		t.Fatalf("healthy turn error: %v", err)
	}
	act4, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{
		Status:        "failed",
		IsRateLimited: true,
		ActiveProfile: primary,
	})
	if err != nil {
		t.Fatalf("post-recovery failover error: %v", err)
	}
	if act4.Kind != SettledRetryWithFailover || act4.ProfileOverride == nil || act4.ProfileOverride.ID != "fallback-a" {
		t.Fatalf("expected fresh failover to fallback-a after healthy turn, got %+v", act4)
	}
}

func TestHookChainOnTurnSettledP2SkipsP3AndP4(t *testing.T) {
	chain := NewHookChain(NewProfileRegistry())

	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
			return SettledAction{Kind: SettledContinueTurn, Tier: TierStopGuard, GuardPriority: GuardPriorityGoal, NextPrompt: "continue goal"}, nil
		},
	}
	roomMod := &stubRoomModule{
		stubSchedulerModule: &stubSchedulerModule{
			id:    "room",
			order: OrderRoom,
			settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
				return SettledAction{Kind: SettledContinueTurn, Tier: TierStopGuard, GuardPriority: testGuardPriorityPeer, NextPrompt: "unread mention"}, nil
			},
		},
	}
	orcMod := &stubSchedulerModule{
		id:    "orchestrator",
		order: OrderOrchestrator,
		settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
			return SettledAction{Kind: SettledContinueTurn, Tier: TierIntraTurnPhase, NextPrompt: "execute plan"}, nil
		},
	}

	chain.Register(goalMod)
	chain.Register(roomMod)
	chain.Register(orcMod)

	sess := &agentproto.Session{
		ID: "sess-p2-wins",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"},
			Room:         &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "plan"},
		},
	}

	act, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{
		Status:        "completed",
		ControlSignal: "plan_exit",
	})
	if err != nil {
		t.Fatalf("RunOnTurnSettled: %v", err)
	}
	if act.Kind != SettledContinueTurn || act.Tier != TierIntraTurnPhase || act.NextPrompt != "execute plan" {
		t.Fatalf("expected P2 Orchestrator action, got %+v", act)
	}
	if roomMod.settledCalls.Load() != 0 || goalMod.settledCalls.Load() != 0 {
		t.Fatalf("P3 guards must be skipped when P2 continues (room=%d goal=%d)", roomMod.settledCalls.Load(), goalMod.settledCalls.Load())
	}
	if roomMod.idleCalls.Load() != 0 {
		t.Fatalf("P4 IdleObserver must be skipped when P2 continues (idle=%d)", roomMod.idleCalls.Load())
	}
}

func TestHookChainOnTurnSettledP3GuardOrderWatermarkAndDeferredP4(t *testing.T) {
	chain := NewHookChain(NewProfileRegistry())
	var order []string
	var pendingWork atomic.Bool
	var sawPeerPending atomic.Bool
	var roomSeq atomic.Int64
	roomSeq.Store(5)

	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		settledFn: func(_ context.Context, _ *agentproto.Session, outcome TurnOutcome) (SettledAction, error) {
			order = append(order, "goal")
			sawPeerPending.Store(outcome.PeerWorkPending)
			if outcome.PeerWorkPending {
				return SettledAction{
					Kind:          SettledDeferredToPeers,
					Tier:          TierStopGuard,
					GuardPriority: GuardPriorityGoal,
				}, nil
			}
			return SettledAction{
				Kind:          SettledContinueTurn,
				Tier:          TierStopGuard,
				GuardPriority: GuardPriorityGoal,
				GuardKey:      "goal-turn",
				StateSeq:      1,
				NextPrompt:    "keep going on goal",
			}, nil
		},
	}

	roomMod := &stubRoomModule{
		stubSchedulerModule: &stubSchedulerModule{
			id:    "room",
			order: OrderRoom,
			settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
				order = append(order, "room")
				seq := roomSeq.Load()
				if seq <= 0 {
					return SettledAction{Kind: SettledLetRest}, nil
				}
				return SettledAction{
					Kind:          SettledContinueTurn,
					Tier:          TierStopGuard,
					GuardPriority: testGuardPriorityPeer,
					GuardKey:      "peer",
					StateSeq:      seq,
					NextPrompt:    "unread @mention",
				}, nil
			},
		},
		pendingFn: func(_ *agentproto.Session) bool {
			return pendingWork.Load()
		},
	}

	chain.Register(goalMod)
	chain.Register(roomMod)

	sess := &agentproto.Session{
		ID: "sess-p3",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active", Objective: "finish"},
			Room: &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"},
		},
	}

	// 1. First call at StateSeq=5: peer guard [31] runs FIRST and wins; Goal [32] & P4 skipped.
	act, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("call 1 error: %v", err)
	}
	if act.Kind != SettledContinueTurn || act.GuardPriority != testGuardPriorityPeer {
		t.Fatalf("expected peer guard [31] win, got %+v", act)
	}
	if !slices.Equal(order, []string{"room"}) {
		t.Fatalf("expected only [room] invoked when the peer guard wins, got %v", order)
	}
	if roomMod.idleCalls.Load() != 0 {
		t.Fatalf("P4 must not run on continuation")
	}

	// 2. Second call at EXACT SAME StateSeq=5: watermark suppresses the peer guard [31], so Goal [32] runs!
	//    With pendingWork=true, PendingWorkInspector populates outcome.PeerWorkPending=true,
	//    Goal [32] yields SettledDeferredToPeers, AND P4 IdleObserver runs!
	order = nil
	pendingWork.Store(true)
	act, err = chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("call 2 error: %v", err)
	}
	if !slices.Equal(order, []string{"room", "goal"}) {
		t.Fatalf("expected strict P3 order [room goal], got %v", order)
	}
	if !sawPeerPending.Load() {
		t.Fatalf("expected Goal Guard to observe PeerWorkPending=true via PendingWorkInspector")
	}
	if act.Kind != SettledDeferredToPeers {
		t.Fatalf("expected SettledDeferredToPeers, got %+v", act)
	}
	if roomMod.idleCalls.Load() != 1 {
		t.Fatalf("expected P4 IdleObserver called once on SettledDeferredToPeers, got %d", roomMod.idleCalls.Load())
	}

	// 3. Advancing StateSeq=6 allows peer guard [31] to intercept again.
	order = nil
	roomSeq.Store(6)
	act, err = chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("call 3 error: %v", err)
	}
	if act.Kind != SettledContinueTurn || act.GuardPriority != testGuardPriorityPeer || act.StateSeq != 6 {
		t.Fatalf("expected peer guard [31] intercept at seq 6, got %+v", act)
	}
	if roomMod.idleCalls.Load() != 1 {
		t.Fatalf("expected P4 IdleObserver NOT called on continuation, got %d", roomMod.idleCalls.Load())
	}

	// 4. ResetSessionWatermarks allows StateSeq=5 to intercept again, without affecting another session.
	otherSess := &agentproto.Session{
		ID: "sess-other",
		Schedulers: agentproto.SessionSchedulers{
			Room: &agentproto.RoomBinding{RoomID: "room-2", MemberID: "m1"},
		},
	}
	roomSeq.Store(5)
	if actOther, err := chain.RunOnTurnSettled(context.Background(), otherSess, TurnOutcome{Status: "completed"}); err != nil || actOther.Kind != SettledContinueTurn {
		t.Fatalf("expected independent watermark on otherSess, got %+v err=%v", actOther, err)
	}

	chain.ResetSessionWatermarks(sess.ID)
	actReset, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"})
	if err != nil || actReset.Kind != SettledContinueTurn || actReset.StateSeq != 5 {
		t.Fatalf("expected seq 5 to intercept again after ResetSessionWatermarks, got %+v err=%v", actReset, err)
	}
	// otherSess watermark was NOT reset so seq 5 is still suppressed there.
	actOtherDup, err := chain.RunOnTurnSettled(context.Background(), otherSess, TurnOutcome{Status: "completed"})
	if err != nil || actOtherDup.Kind != SettledLetRest {
		t.Fatalf("expected otherSess seq 5 still suppressed after resetting sess.ID, got %+v err=%v", actOtherDup, err)
	}
}

func TestHookChainConcurrentRaceSafety(t *testing.T) {
	reg := NewProfileRegistry()
	chain := NewHookChain(reg)

	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
			return SettledAction{
				Kind:          SettledContinueTurn,
				Tier:          TierStopGuard,
				GuardPriority: GuardPriorityGoal,
				GuardKey:      "goal",
				StateSeq:      1,
			}, nil
		},
	}
	roomMod := &stubRoomModule{
		stubSchedulerModule: &stubSchedulerModule{id: "room", order: OrderRoom},
	}
	chain.Register(goalMod)
	chain.Register(roomMod)

	const workers = 16
	var wg sync.WaitGroup
	var wonCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sess := &agentproto.Session{
				ID: "shared-session",
				Schedulers: agentproto.SessionSchedulers{
					Goal: &agentproto.GoalState{Status: "active"},
					Room: &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"},
				},
			}
			_ = chain.RunBeforeTurnStart(context.Background(), sess, &TurnPlan{})
			_, _ = chain.RunOnApprovalRequest(context.Background(), sess, ApprovalRequest{ToolName: "bash"})
			_ = chain.RunOnStepObserved(context.Background(), sess, StepEvent{Kind: StepKindToolCall})
			act, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"})
			if err == nil && act.Kind == SettledContinueTurn {
				wonCount.Add(1)
			}
		}(i)
	}
	wg.Wait()

	// Exactly ONE goroutine may win the watermark for ("shared-session", "goal", "goal", 1).
	if wonCount.Load() != 1 {
		t.Fatalf("expected watermark to allow exactly 1 winner across %d concurrent goroutines, got %d", workers, wonCount.Load())
	}
}

func TestHookChainUnboundRoomSkipped(t *testing.T) {
	chain := NewHookChain(NewProfileRegistry())
	roomMod := &stubRoomModule{
		stubSchedulerModule: &stubSchedulerModule{id: "room", order: OrderRoom},
	}
	chain.Register(roomMod)

	// An unbound RoomBinding with an empty RoomID must NOT activate the room module.
	sess := &agentproto.Session{
		ID: "sess-unbound-room",
		Schedulers: agentproto.SessionSchedulers{
			Room: &agentproto.RoomBinding{RoomID: ""},
		},
	}
	if err := chain.RunBeforeTurnStart(context.Background(), sess, &TurnPlan{}); err != nil {
		t.Fatalf("RunBeforeTurnStart: %v", err)
	}
	if err := chain.RunOnStepObserved(context.Background(), sess, StepEvent{Kind: StepKindCommand}); err != nil {
		t.Fatalf("RunOnStepObserved: %v", err)
	}
	if act, err := chain.RunOnTurnSettled(context.Background(), sess, TurnOutcome{Status: "completed"}); err != nil || act.Kind != SettledLetRest {
		t.Fatalf("RunOnTurnSettled: act=%+v err=%v", act, err)
	}
	if roomMod.beforeCalls.Load() != 0 || roomMod.stepCalls.Load() != 0 || roomMod.settledCalls.Load() != 0 || roomMod.idleCalls.Load() != 0 {
		t.Fatalf("an unbound RoomBinding must not invoke the room module (before=%d step=%d settled=%d idle=%d)",
			roomMod.beforeCalls.Load(), roomMod.stepCalls.Load(), roomMod.settledCalls.Load(), roomMod.idleCalls.Load())
	}
}

type mockHandoffProviderDriver struct {
	name    string
	onStart func(turnNum int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent))
}

func (d *mockHandoffProviderDriver) Name() string { return d.name }
func (d *mockHandoffProviderDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return &mockHandoffProviderSession{cfg: cfg, drv: d}, nil
}
func (d *mockHandoffProviderDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *mockHandoffProviderDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *mockHandoffProviderDriver) Close() error { return nil }

type mockHandoffProviderSession struct {
	cfg     ProviderSessionConfig
	drv     *mockHandoffProviderDriver
	mu      sync.Mutex
	turnSeq int
}

func (s *mockHandoffProviderSession) Driver() string             { return s.drv.name }
func (s *mockHandoffProviderSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *mockHandoffProviderSession) NativeThreadID() string     { return "thr-" + s.cfg.SessionID }
func (s *mockHandoffProviderSession) Cwd() string                { return s.cfg.Cwd }
func (s *mockHandoffProviderSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *mockHandoffProviderSession) CurrentModel() string       { return "mock-model" }
func (s *mockHandoffProviderSession) CurrentEffort() string      { return "medium" }
func (s *mockHandoffProviderSession) Alive() bool                { return true }
func (s *mockHandoffProviderSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *mockHandoffProviderSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *mockHandoffProviderSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	s.mu.Lock()
	s.turnSeq++
	n := s.turnSeq
	s.mu.Unlock()
	turnID := fmt.Sprintf("turn-mock-%d", n)
	go func() {
		if s.drv.onStart != nil {
			s.drv.onStart(n, turnID, req, s.cfg.OnEvent)
		} else if s.cfg.OnEvent != nil {
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.NativeThreadID(),
				TurnID:    turnID,
				Status:    "completed",
			})
		}
	}()
	return turnID, nil
}
func (s *mockHandoffProviderSession) SteerTurn(context.Context, ProviderTurnRequest) (string, bool, error) {
	return "", false, nil
}
func (s *mockHandoffProviderSession) InterruptTurn(context.Context, string) error { return nil }
func (s *mockHandoffProviderSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", nil
}
func (s *mockHandoffProviderSession) Close() error { return nil }

func TestDriverTurnContinuationHoldsRunningStatusAcrossQueueAndScheduler(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		statusMu  sync.Mutex
		statuses  []string
		recording atomic.Bool
		willCont  []bool
	)
	svc, err := New(Options{
		StateDir: t.TempDir(),
		Version:  "test",
		OnIndexChanged: func(snap agentproto.IndexSnapshot) {
			if !recording.Load() {
				return
			}
			statusMu.Lock()
			for _, s := range snap.Sessions {
				statuses = append(statuses, s.Status)
			}
			statusMu.Unlock()
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if !recording.Load() || ev.Type != "turn_completed" {
				return
			}
			statusMu.Lock()
			willCont = append(willCont, ev.WillContinue)
			statusMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	turn1Gate := make(chan struct{})
	turn1Started := make(chan struct{}, 1)
	drv := &mockHandoffProviderDriver{
		name: agentproto.DriverClaude,
		onStart: func(turnNum int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent)) {
			if turnNum == 1 {
				select {
				case turn1Started <- struct{}{}:
				default:
				}
				<-turn1Gate
			}
			time.Sleep(15 * time.Millisecond)
			emit(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: req.SessionID,
				ThreadID:  "thr-" + req.SessionID,
				TurnID:    turnID,
				Status:    "completed",
			})
		},
	}
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("handoff-repo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	waitSessStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}
	waitWillCont := func(n int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			statusMu.Lock()
			got := len(willCont)
			statusMu.Unlock()
			if got >= n {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		statusMu.Lock()
		got := len(willCont)
		statusMu.Unlock()
		t.Fatalf("timed out waiting for %d turn_completed events, got %d", n, got)
	}
	settleCallbacks := func() {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		last := -1
		stable := 0
		for time.Now().Before(deadline) {
			statusMu.Lock()
			n := len(statuses) + len(willCont)
			statusMu.Unlock()
			if n == last {
				stable++
				if stable >= 10 {
					return
				}
			} else {
				last = n
				stable = 0
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	// 1. Queue drain continuity on ProviderSession (Claude): Turn 1 completes with Turn 2 queued -> stays running.
	recording.Store(true)
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "turn 1", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	<-turn1Started
	if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "turn 2 queued", Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("EnqueueTurn: %v", err)
	}
	close(turn1Gate)

	final1 := waitSessStatus("idle")
	waitWillCont(2)
	settleCallbacks()
	if !final1.HasUnread {
		t.Fatal("expected settled Turn 2 to mark HasUnread")
	}

	statusMu.Lock()
	gotStatuses := append([]string(nil), statuses...)
	gotCont := append([]bool(nil), willCont...)
	statuses = nil
	willCont = nil
	statusMu.Unlock()

	if len(gotStatuses) < 2 || gotStatuses[len(gotStatuses)-1] != "idle" {
		t.Fatalf("expected index updates ending in idle, got %v", gotStatuses)
	}
	sawNonRunning := false
	for _, st := range gotStatuses {
		if st != "running" {
			sawNonRunning = true
		} else if sawNonRunning {
			t.Fatalf("expected zero non-running -> running flicker during queue drain, got %v", gotStatuses)
		}
	}
	if !slices.Equal(gotCont, []bool{true, false}) {
		t.Fatalf("expected WillContinue=[true false] across queued drain, got %v", gotCont)
	}

	// 2. Scheduler continuation continuity (SettledContinueTurn -> SettledLetRest) + SettledDeferredToPeers settle.
	var phase atomic.Int32
	hc := NewHookChain(svc.ProfileRegistry())
	hc.Register(&stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		settledFn: func(_ context.Context, _ *agentproto.Session, _ TurnOutcome) (SettledAction, error) {
			switch phase.Add(1) {
			case 1:
				return SettledAction{Kind: SettledContinueTurn, Tier: TierStopGuard, NextPrompt: "auto-continue"}, nil
			case 2:
				return SettledAction{Kind: SettledLetRest}, nil
			default:
				return SettledAction{Kind: SettledDeferredToPeers}, nil
			}
		},
	})
	svc.SetHookChain(hc)
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "test"}
	}); err != nil {
		t.Fatalf("enable goal: %v", err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "goal turn 1", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurn goal: %v", err)
	}
	waitSessStatus("idle")
	waitWillCont(2)
	settleCallbacks()

	statusMu.Lock()
	gotSchedStatuses := append([]string(nil), statuses...)
	gotSchedCont := append([]bool(nil), willCont...)
	statuses = nil
	willCont = nil
	statusMu.Unlock()

	if len(gotSchedStatuses) < 2 || gotSchedStatuses[len(gotSchedStatuses)-1] != "idle" {
		t.Fatalf("expected scheduler index updates ending in idle, got %v", gotSchedStatuses)
	}
	sawSchedNonRunning := false
	for _, st := range gotSchedStatuses {
		if st != "running" {
			sawSchedNonRunning = true
		} else if sawSchedNonRunning {
			t.Fatalf("expected zero non-running -> running flicker during scheduler continuation, got %v", gotSchedStatuses)
		}
	}
	if !slices.Equal(gotSchedCont, []bool{true, true}) {
		t.Fatalf("expected WillContinue=[true true] while scheduler evaluates post-turn, got %v", gotSchedCont)
	}

	// 3. SettledDeferredToPeers must release held running status back to idle
	//    and clear cycleStartedAtBySess so a future WakeSession starts a fresh clock.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "goal defer turn", agentproto.TurnOptions{Engine: agentproto.EngineClaude}); err != nil {
		t.Fatalf("StartTurn defer: %v", err)
	}
	waitSessStatus("idle")
	if got := svc.currentTurnCycleStartedAt(sess.ID); got != 0 {
		t.Fatalf("expected SettledDeferredToPeers to clear cycleStartedAtBySess, got %d", got)
	}
}

// TestAWakeWhileAGoalSettlesStartsNext is the lead of a hive that keeps going
// until done (docs/specs/hive.md 4.11): its room wakes it as its turn settles,
// and its Goal, which sleeps while the room works, must not leave that wake
// in the queue.
func TestAWakeWhileAGoalSettlesStartsNext(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	turns := make(chan string, 4)
	svc.RegisterDriver(&mockHandoffProviderDriver{
		name: agentproto.DriverCodex,
		onStart: func(_ int, turnID string, req ProviderTurnRequest, emit func(agentproto.SessionEvent)) {
			turns <- req.Prompt
			emit(agentproto.SessionEvent{Type: "turn_completed", SessionID: req.SessionID, ThreadID: "thr-" + req.SessionID, TurnID: turnID, Status: "completed"})
		},
	})
	proj, _, err := svc.AddProject("wake-repo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}

	hc := NewHookChain(svc.ProfileRegistry())
	hc.Register(&stubSchedulerModule{id: "goal", order: OrderGoal, settledFn: func(context.Context, *agentproto.Session, TurnOutcome) (SettledAction, error) {
		return SettledAction{Kind: SettledDeferredToPeers, Tier: TierStopGuard, GuardPriority: GuardPriorityGoal}, nil
	}})
	room := &stubRoomModule{stubSchedulerModule: &stubSchedulerModule{id: "room", order: OrderRoom}}
	room.idleFn = func(ctx context.Context, s *agentproto.Session, _ TurnOutcome) error {
		if room.idleCalls.Load() > 1 {
			return nil
		}
		return svc.WakeSession(ctx, s.ID, "You stopped while holding a task", nil, nil)
	}
	hc.Register(room)
	svc.SetHookChain(hc)
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "test"}
		st.Schedulers.Room = &agentproto.RoomBinding{RoomID: "r1", MemberID: "m1"}
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "go on", agentproto.TurnOptions{Engine: agentproto.EngineCodex}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go on", "You stopped while holding a task"} {
		select {
		case got := <-turns:
			if !strings.Contains(got, want) {
				t.Fatalf("the turn ran %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no turn ran %q: the wake stayed in the queue", want)
		}
	}
}
