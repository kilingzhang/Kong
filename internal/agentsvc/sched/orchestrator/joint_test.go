//go:build !ios && !android

package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
)

type jointGateway struct {
	mu      sync.Mutex
	gated   map[string][]string
	notifs  map[string]int
	clears  map[string]int
	handler map[string]func(context.Context, string, json.RawMessage) (json.RawMessage, error)
}

func newJointGateway() *jointGateway {
	return &jointGateway{
		gated:   make(map[string][]string),
		notifs:  make(map[string]int),
		clears:  make(map[string]int),
		handler: make(map[string]func(context.Context, string, json.RawMessage) (json.RawMessage, error)),
	}
}

func (g *jointGateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	return "http://127.0.0.1:0/mcp", "tok", nil
}
func (g *jointGateway) RevokeSession(sessionID string) {}
func (g *jointGateway) VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor {
	var out []agentproto.ToolDescriptor
	if goal.ExposeGoalComplete(sess) {
		out = append(out, goal.ToolDescriptor())
	}
	if orchestrator.ExposeExitPlanMode(sess) {
		out = append(out, orchestrator.ExitPlanModeDescriptor())
	}
	if orchestrator.ExposeEnterPlanMode(sess) {
		out = append(out, orchestrator.EnterPlanModeDescriptor())
	}
	g.mu.Lock()
	allowed, isGated := g.gated[sess.ID]
	g.mu.Unlock()
	if !isGated {
		return out
	}
	var trimmed []agentproto.ToolDescriptor
	for _, td := range out {
		if slices.Contains(allowed, td.Name) {
			trimmed = append(trimmed, td)
		}
	}
	return trimmed
}
func (g *jointGateway) GateToolsUntil(sessionID string, allowedTools []string) {
	g.mu.Lock()
	g.gated[sessionID] = slices.Clone(allowedTools)
	g.mu.Unlock()
}
func (g *jointGateway) ClearToolGate(sessionID string) {
	g.mu.Lock()
	delete(g.gated, sessionID)
	g.clears[sessionID]++
	g.mu.Unlock()
}
func (g *jointGateway) NotifyToolsChanged(sessionID string) {
	g.mu.Lock()
	g.notifs[sessionID]++
	g.mu.Unlock()
}
func (g *jointGateway) IsToolGated(sessionID, toolName string) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	allowed, ok := g.gated[sessionID]
	if !ok || slices.Contains(allowed, toolName) {
		return false, ""
	}
	return true, "soft gate active"
}
func (g *jointGateway) CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	g.mu.Lock()
	fn := g.handler[toolName]
	g.mu.Unlock()
	if fn == nil {
		return nil, errors.New("tool not found")
	}
	return fn(ctx, callerSessionID, args)
}

type jointHost struct {
	mu       sync.Mutex
	sessions map[string]agentproto.Session
	profiles *agentsvc.ProfileRegistry
	gw       *jointGateway
	events   map[string][]agentproto.SchedulerEventMeta
	diff     map[string]string
	cmds     map[string][]agentproto.CommandSummary
	touched  map[string][]string
}

func newJointHost() *jointHost {
	return &jointHost{
		sessions: make(map[string]agentproto.Session),
		profiles: agentsvc.NewProfileRegistry(),
		gw:       newJointGateway(),
		events:   make(map[string][]agentproto.SchedulerEventMeta),
		diff:     make(map[string]string),
		cmds:     make(map[string][]agentproto.CommandSummary),
		touched:  make(map[string][]string),
	}
}

func cloneSess(s agentproto.Session) agentproto.Session {
	cp := s
	cp.UserSelection = s.UserSelection.Clone()
	cp.SideChat = s.SideChat.Clone()
	cp.ProviderSubagent = s.ProviderSubagent.Clone()
	cp.Schedulers = s.Schedulers.Clone()
	cp.ProviderThreads = slices.Clone(s.ProviderThreads)
	return cp
}

func (h *jointHost) put(s agentproto.Session) {
	h.mu.Lock()
	h.sessions[s.ID] = cloneSess(s)
	h.mu.Unlock()
}

func (h *jointHost) get(id string) agentproto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return cloneSess(h.sessions[id])
}

func (h *jointHost) StateDir() string { return "/tmp/joint-state" }
func (h *jointHost) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return cloneSess(s), agentproto.Project{ID: s.ProjectID, RootPath: "/repo"}, true
}
func (h *jointHost) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	return h.FindSession(sessionID)
}
func (h *jointHost) ChildSessions(parentSessionID string) []agentproto.Session { return nil }
func (h *jointHost) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	cp := cloneSess(s)
	if fn != nil {
		fn(&cp)
	}
	h.sessions[sessionID] = cloneSess(cp)
	return cloneSess(cp), nil
}
func (h *jointHost) ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	return h.profiles.Resolve(slotOrID, parent, author)
}
func (h *jointHost) SpawnChildSession(ctx context.Context, opts agentsvc.SpawnChildSessionOptions) (agentproto.Session, error) {
	return agentproto.Session{}, errors.New("unused")
}
func (h *jointHost) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	return nil
}
func (h *jointHost) InterruptSession(ctx context.Context, sessionID string) error { return nil }
func (h *jointHost) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	return nil
}
func (h *jointHost) SessionDiffAndCommands(sessionID string) (string, []agentproto.CommandSummary, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.diff[sessionID], slices.Clone(h.cmds[sessionID]), slices.Clone(h.touched[sessionID])
}
func (h *jointHost) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	h.mu.Lock()
	h.events[sessionID] = append(h.events[sessionID], ev)
	h.mu.Unlock()
}
func (h *jointHost) EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {}
func (h *jointHost) Gateway() agentsvc.MCPGateway                                           { return h.gw }
func (h *jointHost) Worktrees() agentsvc.WorktreeManager                                    { return nil }

type pendingFlag struct {
	mu      sync.Mutex
	pending bool
}

func (p *pendingFlag) HasPendingWork(s *agentproto.Session) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pending
}

func (p *pendingFlag) set(v bool) {
	p.mu.Lock()
	p.pending = v
	p.mu.Unlock()
}

func toolNames(descs []agentproto.ToolDescriptor) []string {
	names := make([]string, len(descs))
	for i, d := range descs {
		names[i] = d.Name
	}
	return names
}

// runJointBeforeTurn simulates HookChain ordered BeforeTurnStart (Goal[10] -> Orchestrator[30]).
func runJointBeforeTurn(ctx context.Context, s *agentproto.Session, gMod *goal.Module, oMod *orchestrator.Module) (*agentsvc.TurnPlan, error) {
	plan := &agentsvc.TurnPlan{}
	if err := gMod.BeforeTurnStart(ctx, s, plan); err != nil {
		return plan, err
	}
	if plan.AbortReason != "" {
		return plan, nil
	}
	if err := oMod.BeforeTurnStart(ctx, s, plan); err != nil {
		return plan, err
	}
	return plan, nil
}

// runJointSettled simulates HookChain P2 (Orchestrator) -> P3 (Goal Guard [32]) cascade.
func runJointSettled(ctx context.Context, s *agentproto.Session, out agentsvc.TurnOutcome, gMod *goal.Module, oMod *orchestrator.Module) (agentsvc.SettledAction, error) {
	actP2, err := oMod.OnTurnSettled(ctx, s, out)
	if err != nil {
		return agentsvc.SettledAction{}, err
	}
	if actP2.Kind != agentsvc.SettledLetRest {
		return actP2, nil
	}
	return gMod.OnTurnSettled(ctx, s, out)
}

func TestJointGoalPlusOrchestratorLifecycle(t *testing.T) {
	ctx := context.Background()
	host := newJointHost()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)

	gMod := goal.New(host, goal.WithClock(func() time.Time { return now }))
	oMod := orchestrator.New(host, orchestrator.WithClock(func() time.Time { return now }))

	// Wire both modules' tools into the joint gateway via RegisterTools.
	gMod.RegisterTools(func(desc agentproto.ToolDescriptor, _ func(*agentproto.Session) bool, h goal.ToolHandler) {
		host.gw.handler[desc.Name] = h
	})
	oMod.RegisterTools(func(desc agentproto.ToolDescriptor, _ func(*agentproto.Session) bool, h orchestrator.ToolHandler) {
		host.gw.handler[desc.Name] = h
	})

	sess := agentproto.Session{
		ID:            "joint-1",
		ProjectID:     "proj-1",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "medium", ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Status:        "idle",
	}
	host.put(sess)

	// Enable both Orchestrator and Goal.
	if err := oMod.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatalf("Enable orchestrator: %v", err)
	}
	cmd, err := goal.ParseCommand("/goal set Implement parser and pass tests --max-turns 8 --max-tokens 100k", false)
	if err != nil {
		t.Fatalf("ParseCommand: %v", err)
	}
	if _, err := gMod.ApplyCommand(ctx, sess.ID, cmd); err != nil {
		t.Fatalf("ApplyCommand: %v", err)
	}

	// Phase 1 (plan): both goal_complete and orc_exit_plan_mode are visible.
	cur := host.get(sess.ID)
	visPlan := toolNames(host.gw.VisibleTools(&cur))
	if !slices.Contains(visPlan, goal.ToolGoalComplete) || !slices.Contains(visPlan, orchestrator.ToolExitPlanMode) || slices.Contains(visPlan, orchestrator.ToolEnterPlanMode) {
		t.Fatalf("unexpected visible tools in plan phase: %v", visPlan)
	}

	plan1, err := runJointBeforeTurn(ctx, &cur, gMod, oMod)
	if err != nil {
		t.Fatalf("BeforeTurnStart turn 1: %v", err)
	}
	if plan1.ProfileOverride == nil || plan1.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
		t.Fatalf("expected planner profile on turn 1, got %+v", plan1.ProfileOverride)
	}
	if !strings.Contains(strings.Join(plan1.AppendContext, "\n"), "<goal_contract>") {
		t.Fatalf("expected <goal_contract> in turn 1 context: %v", plan1.AppendContext)
	}

	// Planner calls orc_exit_plan_mode -> P2 transitions to execute (skipping P3 Goal Guard).
	if _, err := host.gw.CallTool(ctx, sess.ID, orchestrator.ToolExitPlanMode, json.RawMessage(`{"plan":"1. Write parser.go\n2. Run go test"}`)); err != nil {
		t.Fatalf("CallTool orc_exit_plan_mode: %v", err)
	}
	act1, err := runJointSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "turn-1", Status: "completed"}, gMod, oMod)
	if err != nil {
		t.Fatalf("OnTurnSettled turn 1: %v", err)
	}
	if act1.Kind != agentsvc.SettledContinueTurn || act1.Tier != agentsvc.TierIntraTurnPhase || act1.ProfileOverride.ID != agentproto.ProfileSlotExecutor {
		t.Fatalf("expected P2 handoff to executor, got %+v", act1)
	}

	// Phase 2 (execute): goal_complete MUST be hidden AND rejected if called!
	cur = host.get(sess.ID)
	visExec := toolNames(host.gw.VisibleTools(&cur))
	if slices.Contains(visExec, goal.ToolGoalComplete) || !slices.Equal(visExec, []string{orchestrator.ToolEnterPlanMode}) {
		t.Fatalf("execute phase must expose ONLY orc_enter_plan_mode (hide goal_complete), got %v", visExec)
	}
	if _, err := host.gw.CallTool(ctx, sess.ID, goal.ToolGoalComplete, json.RawMessage(`{"summary":"bypass","evidence":"none"}`)); !errors.Is(err, goal.ErrCapabilityDenied) {
		t.Fatalf("executor calling goal_complete must fail with capability_denied, got %v", err)
	}

	plan2, err := runJointBeforeTurn(ctx, &cur, gMod, oMod)
	if err != nil {
		t.Fatalf("BeforeTurnStart turn 2: %v", err)
	}
	joinedExecCtx := strings.Join(plan2.AppendContext, "\n")
	if !strings.Contains(joinedExecCtx, orchestrator.PlanNonEscalationNotice) || !strings.Contains(joinedExecCtx, "<goal_contract>") {
		t.Fatalf("expected both <goal_contract> and non-escalation notice in execute context:\n%s", joinedExecCtx)
	}

	// Executor finishes turn 2 WITHOUT calling orc_enter_plan_mode:
	// P2 Orchestrator rests -> P3 Goal Guard [32] routes into Orchestrator plan_review with planner profile!
	host.diff[sess.ID] = "diff --git a/parser.go b/parser.go\n+func Parse() error { return nil }\n"
	host.cmds[sess.ID] = []agentproto.CommandSummary{{Command: "go test ./...", ExitCode: 0}}
	act2, err := runJointSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "turn-2", Status: "completed", TokensUsed: 4200}, gMod, oMod)
	if err != nil {
		t.Fatalf("OnTurnSettled turn 2: %v", err)
	}
	if act2.Kind != agentsvc.SettledContinueTurn || act2.Tier != agentsvc.TierStopGuard || act2.GuardPriority != agentsvc.GuardPriorityGoal {
		t.Fatalf("expected P3 Goal Guard routing to plan_review, got %+v", act2)
	}
	if act2.ProfileOverride == nil || act2.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
		t.Fatalf("expected planner profile override from Goal Guard, got %+v", act2.ProfileOverride)
	}
	if host.get(sess.ID).Schedulers.Orchestrator.Phase != orchestrator.PhasePlanReview {
		t.Fatalf("expected orchestrator phase=plan_review, got %q", host.get(sess.ID).Schedulers.Orchestrator.Phase)
	}

	// Phase 3 (plan_review): goal_complete is exposed again; Planner verifies diffs & completes Goal!
	cur = host.get(sess.ID)
	visReview := toolNames(host.gw.VisibleTools(&cur))
	if !slices.Contains(visReview, goal.ToolGoalComplete) || !slices.Contains(visReview, orchestrator.ToolExitPlanMode) {
		t.Fatalf("plan_review should expose goal_complete and orc_exit_plan_mode, got %v", visReview)
	}
	if _, err := runJointBeforeTurn(ctx, &cur, gMod, oMod); err != nil {
		t.Fatalf("BeforeTurnStart turn 3: %v", err)
	}
	if _, err := host.gw.CallTool(ctx, sess.ID, goal.ToolGoalComplete, json.RawMessage(`{"summary":"Parser complete","evidence":"go test ./... passed and diff verified"}`)); err != nil {
		t.Fatalf("planner calling goal_complete in plan_review failed: %v", err)
	}

	act3, err := runJointSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "turn-3", Status: "completed"}, gMod, oMod)
	if err != nil {
		t.Fatalf("OnTurnSettled turn 3: %v", err)
	}
	if act3.Kind != agentsvc.SettledLetRest {
		t.Fatalf("completed goal should settle cleanly, got %+v", act3)
	}
	final := host.get(sess.ID)
	if final.Schedulers.Goal.Status != goal.StatusCompleted || final.Schedulers.Goal.UsedTokens != 4200 {
		t.Fatalf("unexpected final goal state: %+v", final.Schedulers.Goal)
	}
}

func TestJointThreeLayerGoalOrchestratorSwarmComposition(t *testing.T) {
	ctx := context.Background()
	host := newJointHost()
	swarmPending := &pendingFlag{pending: true}
	gMod := goal.New(host, goal.WithSwarmPendingInspector(swarmPending))
	oMod := orchestrator.New(host)

	sess := agentproto.Session{
		ID:            "coord-1",
		ProjectID:     "proj-1",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SwarmID: "sw-9", Role: agentproto.SessionRoleCoordinator},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "claude-opus-4-6", "high", ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{
				SwarmID:                "sw-9",
				MemberName:             "coordinator",
				Mode:                   "adaptive",
				CoordinatorPassthrough: true,
			},
		},
	}
	host.put(sess)
	_ = oMod.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor)
	_, _ = gMod.SetGoal(ctx, sess.ID, goal.SetOptions{Objective: "Deliver all 3 swarm tracks", MaxTurns: 10})

	// Turn 1 while Swarm workers are running:
	// - Orchestrator yields due to CoordinatorPassthrough
	// - Goal Guard defers to Swarm (zero-token Coordinator sleep!)
	cur := host.get(sess.ID)
	tp, err := runJointBeforeTurn(ctx, &cur, gMod, oMod)
	if err != nil {
		t.Fatalf("BeforeTurnStart: %v", err)
	}
	if tp.ProfileOverride != nil {
		t.Fatalf("Orchestrator must yield on CoordinatorPassthrough, got override %+v", tp.ProfileOverride)
	}
	if !goal.ExposeGoalComplete(&cur) {
		t.Fatal("Coordinator with active Goal must have goal_complete exposed even with Orchestrator enabled in passthrough")
	}

	actWait, err := runJointSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"}, gMod, oMod)
	if err != nil {
		t.Fatalf("OnTurnSettled while swarm pending: %v", err)
	}
	if actWait.Kind != agentsvc.SettledDeferredToSwarm {
		t.Fatalf("expected SettledDeferredToSwarm while workers run, got %+v", actWait)
	}

	// Once all Swarm workers settle, Coordinator gets a concise Goal continuation (NOT an Orchestrator plan_review detour).
	swarmPending.set(false)
	actAfterSwarm, err := runJointSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t2", Status: "completed"}, gMod, oMod)
	if err != nil {
		t.Fatalf("OnTurnSettled after swarm settled: %v", err)
	}
	if actAfterSwarm.Kind != agentsvc.SettledContinueTurn || actAfterSwarm.ProfileOverride != nil {
		t.Fatalf("expected concise Goal continuation without Orchestrator detour under passthrough, got %+v", actAfterSwarm)
	}

	// Coordinator verifies and completes Goal.
	if _, err := gMod.HandleGoalComplete(ctx, sess.ID, json.RawMessage(`{"summary":"All tracks merged","evidence":"verifier passed"}`)); err != nil {
		t.Fatalf("Coordinator goal_complete failed: %v", err)
	}
	if host.get(sess.ID).Schedulers.Goal.Status != goal.StatusCompleted {
		t.Fatalf("expected goal completed")
	}
}

func TestJointLiveOrchestratorDisableKeepsGoalActive(t *testing.T) {
	ctx := context.Background()
	host := newJointHost()
	gMod := goal.New(host)
	oMod := orchestrator.New(host)

	sess := agentproto.Session{
		ID:            "live-off",
		ProjectID:     "proj-1",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "xhigh", ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
	}
	host.put(sess)
	_ = oMod.Enable(&sess, "", "")
	_, _ = gMod.SetGoal(ctx, sess.ID, goal.SetOptions{Objective: "Finish migration", MaxTurns: 5})

	// Disable Orchestrator mid-session while Goal remains active.
	cur := host.get(sess.ID)
	if err := oMod.Disable(&cur); err != nil {
		t.Fatalf("Disable orchestrator: %v", err)
	}

	cur = host.get(sess.ID)
	tp, err := runJointBeforeTurn(ctx, &cur, gMod, oMod)
	if err != nil {
		t.Fatalf("BeforeTurnStart: %v", err)
	}
	if tp.ProfileOverride != nil {
		t.Fatalf("expected UserSelection single-model (nil ProfileOverride) after Orchestrator Disable, got %+v", tp.ProfileOverride)
	}
	if !strings.Contains(strings.Join(tp.AppendContext, "\n"), "<goal_contract>") {
		t.Fatal("Goal must remain active after Orchestrator is disabled")
	}

	// Goal Guard now continues directly on UserSelection without routing through Orchestrator.
	act, err := runJointSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"}, gMod, oMod)
	if err != nil {
		t.Fatalf("OnTurnSettled: %v", err)
	}
	if act.Kind != agentsvc.SettledContinueTurn || act.ProfileOverride != nil {
		t.Fatalf("expected single-model Goal continuation after Orchestrator Disable, got %+v", act)
	}
}
