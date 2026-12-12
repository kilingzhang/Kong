//go:build !ios && !android

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

type mockGateway struct {
	mu           sync.Mutex
	gatedBySess  map[string][]string
	gateCalls    map[string]int
	clearCalls   map[string]int
	notifyCounts map[string]int
}

func newMockGateway() *mockGateway {
	return &mockGateway{
		gatedBySess:  make(map[string][]string),
		gateCalls:    make(map[string]int),
		clearCalls:   make(map[string]int),
		notifyCounts: make(map[string]int),
	}
}

func (g *mockGateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	return "http://127.0.0.1:0/mcp", "tok", nil
}
func (g *mockGateway) RevokeSession(sessionID string) {}
func (g *mockGateway) VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor {
	var out []agentproto.ToolDescriptor
	if ExposeExitPlanMode(sess) {
		out = append(out, ExitPlanModeDescriptor())
	}
	if ExposeEnterPlanMode(sess) {
		out = append(out, EnterPlanModeDescriptor())
	}
	g.mu.Lock()
	allowed, gated := g.gatedBySess[sess.ID]
	g.mu.Unlock()
	if !gated {
		return out
	}
	var filtered []agentproto.ToolDescriptor
	for _, td := range out {
		if slices.Contains(allowed, td.Name) {
			filtered = append(filtered, td)
		}
	}
	return filtered
}
func (g *mockGateway) GateToolsUntil(sessionID string, allowedTools []string) {
	g.mu.Lock()
	g.gatedBySess[sessionID] = slices.Clone(allowedTools)
	g.gateCalls[sessionID]++
	g.mu.Unlock()
}
func (g *mockGateway) ClearToolGate(sessionID string) {
	g.mu.Lock()
	delete(g.gatedBySess, sessionID)
	g.clearCalls[sessionID]++
	g.mu.Unlock()
}
func (g *mockGateway) NotifyToolsChanged(sessionID string) {
	g.mu.Lock()
	g.notifyCounts[sessionID]++
	g.mu.Unlock()
}
func (g *mockGateway) IsToolGated(sessionID, toolName string) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	allowed, ok := g.gatedBySess[sessionID]
	if !ok {
		return false, ""
	}
	if slices.Contains(allowed, toolName) {
		return false, ""
	}
	return true, "soft gate active"
}
func (g *mockGateway) CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	return nil, errors.New("not implemented")
}
func (g *mockGateway) allowedTools(sessionID string) ([]string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	v, ok := g.gatedBySess[sessionID]
	return slices.Clone(v), ok
}
func (g *mockGateway) notifyCount(sessionID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.notifyCounts[sessionID]
}
func (g *mockGateway) clearCount(sessionID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.clearCalls[sessionID]
}

type mockHost struct {
	mu             sync.Mutex
	sessions       map[string]agentproto.Session
	profiles       *agentsvc.ProfileRegistry
	gw             *mockGateway
	events         map[string][]agentproto.SchedulerEventMeta
	diff           map[string]string
	cmds           map[string][]agentproto.CommandSummary
	touched        map[string][]string
	interruptCalls map[string]int
	internalSteers map[string][]string
}

func newMockHost() *mockHost {
	return &mockHost{
		sessions:       make(map[string]agentproto.Session),
		profiles:       agentsvc.NewProfileRegistry(),
		gw:             newMockGateway(),
		events:         make(map[string][]agentproto.SchedulerEventMeta),
		diff:           make(map[string]string),
		cmds:           make(map[string][]agentproto.CommandSummary),
		touched:        make(map[string][]string),
		interruptCalls: make(map[string]int),
		internalSteers: make(map[string][]string),
	}
}

func cloneSession(s agentproto.Session) agentproto.Session {
	cp := s
	cp.UserSelection = s.UserSelection.Clone()
	cp.SideChat = s.SideChat.Clone()
	cp.ProviderSubagent = s.ProviderSubagent.Clone()
	cp.Schedulers = s.Schedulers.Clone()
	cp.ProviderThreads = slices.Clone(s.ProviderThreads)
	return cp
}

func (h *mockHost) putSession(s agentproto.Session) {
	h.mu.Lock()
	h.sessions[s.ID] = cloneSession(s)
	h.mu.Unlock()
}

func (h *mockHost) getSession(id string) agentproto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return cloneSession(h.sessions[id])
}

func (h *mockHost) eventsFor(id string) []agentproto.SchedulerEventMeta {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events[id])
}

func (h *mockHost) interruptsFor(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.interruptCalls[id]
}

func (h *mockHost) InjectInternalSteer(ctx context.Context, sessionID, text string) error {
	_ = ctx
	h.mu.Lock()
	h.internalSteers[sessionID] = append(h.internalSteers[sessionID], text)
	h.mu.Unlock()
	return nil
}

func (h *mockHost) internalSteersFor(id string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.internalSteers[id])
}

func (h *mockHost) StateDir() string { return "/tmp/mock-orc-state" }
func (h *mockHost) FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return cloneSession(s), agentproto.Project{ID: s.ProjectID, RootPath: "/repo"}, true
}
func (h *mockHost) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	return h.FindSession(sessionID)
}
func (h *mockHost) ChildSessions(parentSessionID string) []agentproto.Session { return nil }
func (h *mockHost) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[sessionID]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	cp := cloneSession(s)
	if fn != nil {
		fn(&cp)
	}
	h.sessions[sessionID] = cloneSession(cp)
	return cloneSession(cp), nil
}
func (h *mockHost) ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	return h.profiles.Resolve(slotOrID, parent, author)
}
func (h *mockHost) SpawnChildSession(ctx context.Context, opts agentsvc.SpawnChildSessionOptions) (agentproto.Session, error) {
	return agentproto.Session{}, errors.New("unused")
}
func (h *mockHost) WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error {
	return nil
}
func (h *mockHost) InterruptSession(ctx context.Context, sessionID string) error {
	h.mu.Lock()
	h.interruptCalls[sessionID]++
	h.mu.Unlock()
	return nil
}
func (h *mockHost) CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error {
	return nil
}
func (h *mockHost) SessionDiffAndCommands(sessionID string) (string, []agentproto.CommandSummary, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.diff[sessionID], slices.Clone(h.cmds[sessionID]), slices.Clone(h.touched[sessionID])
}
func (h *mockHost) EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta) {
	h.mu.Lock()
	h.events[sessionID] = append(h.events[sessionID], ev)
	h.mu.Unlock()
}
func (h *mockHost) EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {}
func (h *mockHost) Gateway() agentsvc.MCPGateway                                           { return h.gw }
func (h *mockHost) Worktrees() agentsvc.WorktreeManager                                    { return nil }

func newRootSession(id string) agentproto.Session {
	return agentproto.Session{
		ID:            id,
		ProjectID:     "proj-1",
		Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "medium", ""),
		RuntimeMode:   agentproto.RuntimeModeFullAccess,
		Status:        "idle",
	}
}

func int32Ptr(v int32) *int32 { return &v }

func TestParseOrchestratorCommand(t *testing.T) {
	tests := []struct {
		name     string
		prompt   string
		nonText  bool
		wantNil  bool
		wantErr  bool
		wantType CommandType
		wantPlan string
		wantExec string
	}{
		{name: "show", prompt: "/orc", wantType: CommandShow},
		{name: "full name status", prompt: "/orchestrator status", wantType: CommandShow},
		{name: "enable defaults", prompt: "/orc on", wantType: CommandEnable},
		{name: "enable custom slots", prompt: "/orchestrator enable --planner opus-custom --executor=spark-fast", wantType: CommandEnable, wantPlan: "opus-custom", wantExec: "spark-fast"},
		{name: "disable", prompt: "/orc off", wantType: CommandDisable},
		{name: "force review", prompt: "/orc review", wantType: CommandForceReview},
		{name: "not orc command", prompt: "/orchid", wantNil: true},
		{name: "non text bypass", prompt: "/orc on", nonText: true, wantNil: true},
		{name: "unknown subcommand", prompt: "/orc bogus", wantErr: true},
		{name: "missing planner arg", prompt: "/orc on --planner", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCommand(tt.prompt, tt.nonText)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil || got.Type != tt.wantType || got.PlannerSlot != tt.wantPlan || got.ExecutorSlot != tt.wantExec {
				t.Fatalf("got %+v, want type=%q planner=%q executor=%q", got, tt.wantType, tt.wantPlan, tt.wantExec)
			}
		})
	}
}

func TestPureQADirectAnswerZeroExtraSwitches(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host)

	if mod.ID() != ModuleID || mod.Order() != agentsvc.OrderOrchestrator {
		t.Fatalf("unexpected id=%q order=%d", mod.ID(), mod.Order())
	}

	sess := newRootSession("s-qa")
	host.putSession(sess)
	if err := mod.Enable(&sess, "", ""); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	plan := &agentsvc.TurnPlan{}
	if err := mod.BeforeTurnStart(ctx, &sess, plan); err != nil {
		t.Fatalf("BeforeTurnStart: %v", err)
	}
	if plan.ProfileOverride == nil || plan.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
		t.Fatalf("expected planner profile override in plan phase, got %+v", plan.ProfileOverride)
	}
	if !ExposeExitPlanMode(&sess) || ExposeEnterPlanMode(&sess) {
		t.Fatal("expected only plan_exit exposed in plan phase")
	}

	// Planner answers pure Q&A without calling plan_exit.
	act, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
		TurnID:        "t-qa",
		Status:        "completed",
		AssistantText: "HookChain runs Goal=10, Swarm=20, Orchestrator=30.",
	})
	if err != nil {
		t.Fatalf("OnTurnSettled: %v", err)
	}
	if act.Kind != agentsvc.SettledLetRest {
		t.Fatalf("expected SettledLetRest (0 extra switches) for pure Q&A, got %+v", act)
	}
	if got := host.getSession(sess.ID).Schedulers.Orchestrator.Phase; got != PhasePlan {
		t.Fatalf("phase should stay plan, got %q", got)
	}
}

func TestPlanExecuteReviewRelayAndBoundedHandoff(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	now := time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)
	mod := New(host, WithClock(func() time.Time { return now }))

	sess := newRootSession("s-relay")
	host.putSession(sess)
	if err := mod.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	// Wrong-phase enter_plan_mode rejected in plan phase.
	if _, err := mod.HandleEnterPlanMode(ctx, sess.ID, json.RawMessage(`{"reason":"too early"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for plan_enter in plan phase, got %v", err)
	}

	// Planner invokes plan_exit({plan}).
	ackRaw, err := mod.HandleExitPlanMode(ctx, sess.ID, json.RawMessage(`{"plan":"1. Add parser\n2. Run go test -race"}`))
	if err != nil {
		t.Fatalf("HandleExitPlanMode: %v", err)
	}
	var ack ControlToolAck
	if err := json.Unmarshal(ackRaw, &ack); err != nil || !ack.Accepted || ack.NextPhase != PhaseExecute {
		t.Fatalf("unexpected ack: %s err=%v", ackRaw, err)
	}

	// Turn settles -> P2 flips to execute, returns executor override & plan_to_exec handoff.
	actExec, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t-plan", Status: "completed"})
	if err != nil {
		t.Fatalf("OnTurnSettled plan->exec: %v", err)
	}
	if actExec.Kind != agentsvc.SettledContinueTurn || actExec.Tier != agentsvc.TierIntraTurnPhase {
		t.Fatalf("expected P2 SettledContinueTurn, got %+v", actExec)
	}
	if actExec.ProfileOverride == nil || actExec.ProfileOverride.ID != agentproto.ProfileSlotExecutor {
		t.Fatalf("expected executor ProfileOverride, got %+v", actExec.ProfileOverride)
	}
	if actExec.Handoff == nil || actExec.Handoff.Kind != "plan_to_exec" {
		t.Fatalf("expected plan_to_exec handoff, got %+v", actExec.Handoff)
	}
	stored := host.getSession(sess.ID)
	if stored.Schedulers.Orchestrator.Phase != PhaseExecute || stored.Schedulers.Orchestrator.ActivePlan != "1. Add parser\n2. Run go test -race" {
		t.Fatalf("unexpected stored orchestrator state: %+v", stored.Schedulers.Orchestrator)
	}

	// Execute turn BeforeTurnStart injects <plan> wrapped with EXACT non-escalation notice.
	execPlan := &agentsvc.TurnPlan{}
	if err := mod.BeforeTurnStart(ctx, &stored, execPlan); err != nil {
		t.Fatalf("BeforeTurnStart execute: %v", err)
	}
	if execPlan.ProfileOverride == nil || execPlan.ProfileOverride.ID != agentproto.ProfileSlotExecutor {
		t.Fatalf("expected executor override, got %+v", execPlan.ProfileOverride)
	}
	joined := strings.Join(execPlan.AppendContext, "\n")
	if !strings.Contains(joined, "<plan>\n1. Add parser\n2. Run go test -race\n</plan>\n"+PlanNonEscalationNotice) {
		t.Fatalf("missing exact <plan> + PlanNonEscalationNotice block:\n%s", joined)
	}

	// Wrong-phase exit_plan_mode rejected in execute phase.
	if _, err := mod.HandleExitPlanMode(ctx, sess.ID, json.RawMessage(`{"plan":"illegal"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected capability_denied for plan_exit in execute phase, got %v", err)
	}

	// Simulate oversized diff (>64 KiB) and oversized stderr (>8 KiB) to verify HandoffBundle bounding.
	host.diff[sess.ID] = strings.Repeat("a", agentsvc.MaxHandoffUnifiedDiffBytes+4096)
	host.cmds[sess.ID] = []agentproto.CommandSummary{
		{Command: "go test ./...", ExitCode: 0, StderrTail: strings.Repeat("z", agentsvc.MaxHandoffCommandTailBytes+2048)},
	}
	host.touched[sess.ID] = []string{"parser.go"}

	// Executor invokes plan_enter({reason}) -> P2 flips to plan_review with bounded handoff & reset counters.
	_ = mod.OnStepObserved(ctx, &stored, agentsvc.StepEvent{ItemID: "step-1", Kind: agentsvc.StepKindFileChange})
	if stored.Schedulers.Orchestrator.InvocationsSinceHandoff != 1 {
		t.Fatalf("expected InvocationsSinceHandoff=1, got %d", stored.Schedulers.Orchestrator.InvocationsSinceHandoff)
	}
	if _, err := mod.HandleEnterPlanMode(ctx, sess.ID, json.RawMessage(`{"reason":"All parser changes and tests complete"}`)); err != nil {
		t.Fatalf("HandleEnterPlanMode: %v", err)
	}
	actRev, err := mod.OnTurnSettled(ctx, &stored, agentsvc.TurnOutcome{TurnID: "t-exec", Status: "completed"})
	if err != nil {
		t.Fatalf("OnTurnSettled exec->review: %v", err)
	}
	if actRev.Kind != agentsvc.SettledContinueTurn || actRev.Tier != agentsvc.TierIntraTurnPhase {
		t.Fatalf("expected P2 SettledContinueTurn to review, got %+v", actRev)
	}
	if actRev.ProfileOverride == nil || actRev.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
		t.Fatalf("expected planner ProfileOverride, got %+v", actRev.ProfileOverride)
	}
	if actRev.Handoff == nil || actRev.Handoff.Kind != "exec_to_review" {
		t.Fatalf("expected exec_to_review handoff, got %+v", actRev.Handoff)
	}
	if len(actRev.Handoff.UnifiedDiff) > agentsvc.MaxHandoffUnifiedDiffBytes {
		t.Fatalf("unified diff exceeded 64 KiB cap: %d", len(actRev.Handoff.UnifiedDiff))
	}
	if len(actRev.Handoff.RecentCommands) != 1 || len(actRev.Handoff.RecentCommands[0].StderrTail) > agentsvc.MaxHandoffCommandTailBytes {
		t.Fatalf("command stderr tail exceeded 8 KiB cap: %+v", actRev.Handoff.RecentCommands)
	}
	afterReview := host.getSession(sess.ID)
	if afterReview.Schedulers.Orchestrator.Phase != PhasePlanReview ||
		afterReview.Schedulers.Orchestrator.InvocationsSinceHandoff != 0 ||
		afterReview.Schedulers.Orchestrator.ConsecutiveCmdFailures != 0 {
		t.Fatalf("expected counters reset in plan_review, got %+v", afterReview.Schedulers.Orchestrator)
	}
}

func TestTwoFailureRuleAndSoftGateApprovalEnforcement(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host, WithReviewCadence(20))

	sess := newRootSession("s-two-fail")
	host.putSession(sess)
	_ = mod.Enable(&sess, "", "")
	// Enter execute phase.
	_, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
		TurnID:         "t0",
		Status:         "completed",
		ControlSignal:  ToolExitPlanMode,
		ControlPayload: json.RawMessage(`{"plan":"Fix failing test"}`),
	})
	if err != nil {
		t.Fatalf("transition to execute: %v", err)
	}

	cur := host.getSession(sess.ID)
	// 1st failure of `go test ./...` -> executor may self-fix (NO soft gate).
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{
		TurnID:     "t1",
		ItemID:     "cmd-1",
		Kind:       agentsvc.StepKindCommand,
		Command:    "go test ./...",
		ExitCode:   int32Ptr(1),
		StderrTail: "FAIL TestFoo",
	})
	if cur.Schedulers.Orchestrator.ConsecutiveCmdFailures != 1 {
		t.Fatalf("expected ConsecutiveCmdFailures=1, got %d", cur.Schedulers.Orchestrator.ConsecutiveCmdFailures)
	}
	if gated, _ := mod.SoftGateNotice(sess.ID); gated {
		t.Fatal("1st failure must NOT engage soft gate; executor is allowed one self-fix")
	}

	// Intervening file edit + unrelated exit-0 command during self-fix must NOT clear the 1st failure.
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{TurnID: "t1", ItemID: "edit-1", Kind: agentsvc.StepKindFileChange})
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{TurnID: "t1", ItemID: "cmd-git", Kind: agentsvc.StepKindCommand, Command: "git status", ExitCode: int32Ptr(0)})
	if gated, _ := mod.SoftGateNotice(sess.ID); gated {
		t.Fatal("soft gate should still be off before 2nd failure")
	}

	// 2nd consecutive failure of the SAME command (with extra whitespace normalized) -> mandatory handback!
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{
		TurnID:     "t1",
		ItemID:     "cmd-2",
		Kind:       agentsvc.StepKindCommand,
		Command:    "go   test  ./...",
		ExitCode:   int32Ptr(1),
		StderrTail: "FAIL TestFoo again",
	})
	if cur.Schedulers.Orchestrator.ConsecutiveCmdFailures != 2 {
		t.Fatalf("expected ConsecutiveCmdFailures=2, got %d", cur.Schedulers.Orchestrator.ConsecutiveCmdFailures)
	}
	gated, notice := mod.SoftGateNotice(sess.ID)
	if !gated || !strings.Contains(notice, "Do not attempt a 3rd fix") || !strings.Contains(notice, ToolEnterPlanMode) {
		t.Fatalf("expected 2-failure mandatory handback notice, got gated=%v notice=%q", gated, notice)
	}
	allowed, gwGated := host.gw.allowedTools(sess.ID)
	if !gwGated || !slices.Equal(allowed, []string{ToolEnterPlanMode}) {
		t.Fatalf("expected gateway GateToolsUntil([plan_enter]), got gated=%v allowed=%v", gwGated, allowed)
	}

	// Verify two_failure_escalation event emitted and subprocess was NOT hard-killed.
	if host.interruptsFor(sess.ID) != 0 {
		t.Fatalf("must not hard-kill subprocess on 2-failure soft gate, got %d interrupts", host.interruptsFor(sess.ID))
	}
	events := host.eventsFor(sess.ID)
	foundEsc := false
	for _, ev := range events {
		if ev.EventKind == EventKindTwoFailureEscalation {
			foundEsc = true
		}
	}
	if !foundEsc {
		t.Fatalf("expected two_failure_escalation event, got %+v", events)
	}

	// OnApprovalRequest synchronously denies 3rd fix attempts (tools, commands, file changes).
	denyEdit, _ := mod.OnApprovalRequest(ctx, &cur, agentsvc.ApprovalRequest{Kind: agentproto.PendingRequestFileChange, ToolName: "write_file"})
	if denyEdit.Action != agentsvc.ApprovalDeny {
		t.Fatalf("expected ApprovalDeny for write_file under soft gate, got %+v", denyEdit)
	}
	denyCmd, _ := mod.OnApprovalRequest(ctx, &cur, agentsvc.ApprovalRequest{Kind: agentproto.PendingRequestCommandExecution, Command: "go test ./..."})
	if denyCmd.Action != agentsvc.ApprovalDeny {
		t.Fatalf("expected ApprovalDeny for shell command under soft gate, got %+v", denyCmd)
	}

	// OnApprovalRequest MUST allow plan_enter AND MUST NEVER deny IsUserInput (AskUserQuestion)!
	allowEnter, _ := mod.OnApprovalRequest(ctx, &cur, agentsvc.ApprovalRequest{Kind: agentproto.PendingRequestDynamicToolCall, ToolName: ToolEnterPlanMode})
	if allowEnter.Action != agentsvc.ApprovalPassThrough {
		t.Fatalf("expected plan_enter allowed under soft gate, got %+v", allowEnter)
	}
	allowAsk, _ := mod.OnApprovalRequest(ctx, &cur, agentsvc.ApprovalRequest{Kind: agentproto.PendingRequestUserInput, ToolName: "AskUserQuestion", IsUserInput: true})
	if allowAsk.Action != agentsvc.ApprovalPassThrough {
		t.Fatalf("AskUserQuestion (IsUserInput) must NEVER be denied under soft gate, got %+v", allowAsk)
	}
}

func TestCommandPassResetsFailureCounter(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host, WithReviewCadence(20))

	sess := newRootSession("s-reset")
	host.putSession(sess)
	_ = mod.Enable(&sess, "", "")
	_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
		TurnID:         "t0",
		Status:         "completed",
		ControlSignal:  ToolExitPlanMode,
		ControlPayload: json.RawMessage(`{"plan":"Test reset"}`),
	})
	cur := host.getSession(sess.ID)

	// Fail once -> pass -> fail once again: should remain 1, never triggering 2-failure escalation.
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "c1", Kind: agentsvc.StepKindCommand, Command: "go test ./pkg", ExitCode: int32Ptr(1)})
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "c2", Kind: agentsvc.StepKindCommand, Command: "go test ./pkg", ExitCode: int32Ptr(0)})
	if cur.Schedulers.Orchestrator.ConsecutiveCmdFailures != 0 {
		t.Fatalf("expected failure counter reset on exit 0, got %d", cur.Schedulers.Orchestrator.ConsecutiveCmdFailures)
	}
	_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "c3", Kind: agentsvc.StepKindCommand, Command: "go test ./pkg", ExitCode: int32Ptr(1)})
	if cur.Schedulers.Orchestrator.ConsecutiveCmdFailures != 1 {
		t.Fatalf("expected failure counter=1 after reset, got %d", cur.Schedulers.Orchestrator.ConsecutiveCmdFailures)
	}
	if gated, _ := mod.SoftGateNotice(sess.ID); gated {
		t.Fatal("should not soft-gate after reset + single failure")
	}
}

func TestCadenceAndUserInterjectionSoftGateWithoutHardKill(t *testing.T) {
	ctx := context.Background()

	t.Run("review cadence engages [plan review due] soft gate", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithReviewCadence(3))
		sess := newRootSession("s-cadence")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")
		_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"Long task"}`),
		})
		cur := host.getSession(sess.ID)

		// Same ItemID twice should count as only 1 invocation.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "i1", Kind: agentsvc.StepKindToolCall, ToolName: "read_file"})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "i1", Kind: agentsvc.StepKindToolCall, ToolName: "read_file"})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "i2", Kind: agentsvc.StepKindFileChange})
		if gated, _ := mod.SoftGateNotice(sess.ID); gated {
			t.Fatal("should not engage cadence soft gate at 2/3")
		}

		// 3rd unique invocation hits cadence=3.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "i3", Kind: agentsvc.StepKindFileChange})
		gated, notice := mod.SoftGateNotice(sess.ID)
		if !gated || !strings.Contains(notice, PlanReviewDueMarker) {
			t.Fatalf("expected [plan review due] soft gate at cadence=3, got gated=%v notice=%q", gated, notice)
		}
		if host.interruptsFor(sess.ID) != 0 {
			t.Fatal("cadence soft gate must never call InterruptSession")
		}
	})

	t.Run("mid-run user interjection engages [plan review due] and forwards UserQueuedDelta", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithReviewCadence(12))
		sess := newRootSession("s-interject")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")
		_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"Implement feature A"}`),
		})

		mod.NotifyUserInterjection(sess.ID, "Also preserve backwards compatibility with v1 flags")
		if host.interruptsFor(sess.ID) != 0 {
			t.Fatal("NotifyUserInterjection must NOT hard-kill subprocesses")
		}
		gated, notice := mod.SoftGateNotice(sess.ID)
		if !gated || !strings.Contains(notice, PlanReviewDueMarker) {
			t.Fatalf("expected [plan review due] notice, got gated=%v notice=%q", gated, notice)
		}
		allowed, gwGated := host.gw.allowedTools(sess.ID)
		if !gwGated || !slices.Equal(allowed, []string{ToolEnterPlanMode}) {
			t.Fatalf("expected GateToolsUntil([plan_enter]), got gated=%v allowed=%v", gwGated, allowed)
		}

		// BeforeTurnStart while still gated propagates AllowedTools and [plan review due].
		cur := host.getSession(sess.ID)
		tp := &agentsvc.TurnPlan{}
		_ = mod.BeforeTurnStart(ctx, &cur, tp)
		if !slices.Equal(tp.AllowedTools, []string{ToolEnterPlanMode}) {
			t.Fatalf("expected AllowedTools=[plan_enter], got %v", tp.AllowedTools)
		}
		if !strings.Contains(strings.Join(tp.AppendContext, "\n"), PlanReviewDueMarker) {
			t.Fatalf("expected [plan review due] in AppendContext: %v", tp.AppendContext)
		}

		// Handback to planner forwards UserQueuedDelta and clears gate.
		act, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID:         "t1",
			Status:         "completed",
			ControlSignal:  ToolEnterPlanMode,
			ControlPayload: json.RawMessage(`{"reason":"Paused for user follow-up"}`),
		})
		if err != nil {
			t.Fatalf("OnTurnSettled: %v", err)
		}
		if act.Handoff == nil || !slices.Contains(act.Handoff.UserQueuedDelta, "Also preserve backwards compatibility with v1 flags") {
			t.Fatalf("expected UserQueuedDelta in handoff, got %+v", act.Handoff)
		}
		if gatedAfter, _ := mod.SoftGateNotice(sess.ID); gatedAfter {
			t.Fatal("soft gate should be cleared after handback")
		}
	})
}

func TestLiveDisablementAndCoordinatorPassthrough(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host)

	sess := newRootSession("s-disable")
	origSelection := sess.UserSelection.Clone()
	host.putSession(sess)

	// Enable, move to execute, engage ForceReview soft gate, then Disable live!
	if err := mod.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
		TurnID:         "t1",
		Status:         "completed",
		ControlSignal:  ToolExitPlanMode,
		ControlPayload: json.RawMessage(`{"plan":"Do work"}`),
	})
	cur := host.getSession(sess.ID)
	if err := mod.ForceReview(&cur); err != nil {
		t.Fatalf("ForceReview: %v", err)
	}
	if gated, _ := mod.SoftGateNotice(sess.ID); !gated {
		t.Fatal("expected ForceReview in execute phase to engage soft gate")
	}

	// Disable restores single-model UserSelection cleanly with zero overrides and zero soft gates.
	if err := mod.Disable(&cur); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	after := host.getSession(sess.ID)
	if after.Schedulers.Orchestrator != nil {
		t.Fatalf("expected Orchestrator=nil after Disable, got %+v", after.Schedulers.Orchestrator)
	}
	if after.UserSelection.Model != origSelection.Model || after.UserSelection.Driver != origSelection.Driver || after.UserSelection.Effort != origSelection.Effort {
		t.Fatalf("UserSelection was mutated: got %+v want %+v", after.UserSelection, origSelection)
	}
	if gated, _ := mod.SoftGateNotice(sess.ID); gated {
		t.Fatal("soft gate must be cleared on Disable")
	}
	plan := &agentsvc.TurnPlan{}
	if err := mod.BeforeTurnStart(ctx, &after, plan); err != nil {
		t.Fatalf("BeforeTurnStart after disable: %v", err)
	}
	if plan.ProfileOverride != nil || len(plan.AppendContext) != 0 || len(plan.AllowedTools) != 0 {
		t.Fatalf("disabled orchestrator must produce zero overrides/context/gates, got %+v", plan)
	}

	// CoordinatorPassthrough yields immediately even when Orchestrator is enabled.
	passSess := newRootSession("s-passthrough")
	passSess.Schedulers.Swarm = &agentproto.SwarmBinding{
		SwarmID:                "sw-1",
		MemberName:             "coordinator",
		CoordinatorPassthrough: true,
	}
	host.putSession(passSess)
	_ = mod.Enable(&passSess, "", "")
	passCur := host.getSession(passSess.ID)
	passPlan := &agentsvc.TurnPlan{}
	if err := mod.BeforeTurnStart(ctx, &passCur, passPlan); err != nil {
		t.Fatalf("BeforeTurnStart passthrough: %v", err)
	}
	if passPlan.ProfileOverride != nil || len(passPlan.AppendContext) != 0 {
		t.Fatalf("CoordinatorPassthrough must yield immediately, got %+v", passPlan)
	}
	if ExposeExitPlanMode(&passCur) || ExposeEnterPlanMode(&passCur) {
		t.Fatal("orchestrator control tools must not be exposed under CoordinatorPassthrough")
	}
}

func TestOrchestratorConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host, WithReviewCadence(4))

	const workers = 6
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		sessID := fmt.Sprintf("orc-race-%d", i)
		sess := newRootSession(sessID)
		host.putSession(sess)
		if err := mod.Enable(&sess, "", ""); err != nil {
			t.Fatalf("Enable %s: %v", sessID, err)
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			cur := host.getSession(id)
			plan := &agentsvc.TurnPlan{}
			_ = mod.BeforeTurnStart(ctx, &cur, plan)
			_, _ = mod.HandleExitPlanMode(ctx, id, json.RawMessage(`{"plan":"Concurrent plan"}`))
			_, _ = mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t1", Status: "completed"})

			execSess := host.getSession(id)
			var inner sync.WaitGroup
			for j := 0; j < 5; j++ {
				inner.Add(1)
				go func(stepIdx int) {
					defer inner.Done()
					snap := host.getSession(id)
					_ = mod.OnStepObserved(ctx, &snap, agentsvc.StepEvent{
						TurnID:   "t2",
						ItemID:   fmt.Sprintf("item-%d", stepIdx),
						Kind:     agentsvc.StepKindCommand,
						Command:  "go test ./...",
						ExitCode: int32Ptr(1),
					})
					_, _ = mod.OnApprovalRequest(ctx, &snap, agentsvc.ApprovalRequest{ToolName: "write_file"})
					mod.NotifyUserInterjection(id, fmt.Sprintf("note %d", stepIdx))
				}(j)
			}
			inner.Wait()

			_, _ = mod.HandleEnterPlanMode(ctx, id, json.RawMessage(`{"reason":"Handing back"}`))
			execSess = host.getSession(id)
			_, _ = mod.OnTurnSettled(ctx, &execSess, agentsvc.TurnOutcome{TurnID: "t2", Status: "completed"})
		}(sessID)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		sessID := fmt.Sprintf("orc-race-%d", i)
		got := host.getSession(sessID)
		if got.Schedulers.Orchestrator == nil || got.Schedulers.Orchestrator.Phase != PhasePlanReview {
			t.Fatalf("session %s expected plan_review, got %+v", sessID, got.Schedulers.Orchestrator)
		}
	}
}

func TestInterruptedPendingSignalClearedAndSoftGateAutoHandback(t *testing.T) {
	ctx := context.Background()
	host := newMockHost()
	mod := New(host, WithReviewCadence(12))

	sess := newRootSession("s-int-clear")
	host.putSession(sess)
	_ = mod.Enable(&sess, "", "")

	// Planner calls plan_exit, then user interrupts the turn -> pending transition must be discarded.
	if _, err := mod.HandleExitPlanMode(ctx, sess.ID, json.RawMessage(`{"plan":"Aborted plan"}`)); err != nil {
		t.Fatalf("HandleExitPlanMode: %v", err)
	}
	actInt, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t1", Status: "interrupted"})
	if err != nil || actInt.Kind != agentsvc.SettledLetRest {
		t.Fatalf("expected SettledLetRest on interrupted turn, got %+v err=%v", actInt, err)
	}
	// Subsequent Q&A turn without calling plan_exit must NOT fire the stale aborted plan.
	actQA, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{TurnID: "t2", Status: "completed", AssistantText: "Just answering."})
	if err != nil || actQA.Kind != agentsvc.SettledLetRest {
		t.Fatalf("stale pending transition leaked after interrupt: got %+v err=%v", actQA, err)
	}

	// Move into execute, send two interjections, and verify auto-handback if executor settles without explicit tool call.
	_, err = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
		TurnID:         "t3",
		Status:         "completed",
		ControlSignal:  ToolExitPlanMode,
		ControlPayload: json.RawMessage(`{"plan":"Execute step"}`),
	})
	if err != nil {
		t.Fatalf("enter execute: %v", err)
	}
	notifsBefore := host.gw.notifyCount(sess.ID)
	mod.NotifyUserInterjection(sess.ID, "First follow-up")
	mod.NotifyUserInterjection(sess.ID, "Second follow-up")
	if got := host.gw.notifyCount(sess.ID) - notifsBefore; got != 1 {
		t.Fatalf("expected single NotifyToolsChanged on repeated interjections while already gated, got %d", got)
	}

	cur := host.getSession(sess.ID)
	actAuto, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t4", Status: "completed"})
	if err != nil || actAuto.Kind != agentsvc.SettledContinueTurn || actAuto.ProfileOverride == nil || actAuto.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
		t.Fatalf("expected soft-gate auto-handback to planner, got %+v err=%v", actAuto, err)
	}
	if actAuto.Handoff == nil || len(actAuto.Handoff.UserQueuedDelta) != 2 {
		t.Fatalf("expected both queued user interjections in handoff, got %+v", actAuto.Handoff)
	}
}

func TestOrchestratorAuditRegressionsCmdItemDedupAndPreserveTwoFailureGate(t *testing.T) {
	ctx := context.Background()

	t.Run("duplicate command finish event with same ItemID does not falsely trigger 2-failure handback or duplicate recentCommands", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithReviewCadence(20))
		sess := newRootSession("s-cmd-dedup")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")
		_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"Run tests"}`),
		})
		cur := host.getSession(sess.ID)

		// Start event (ExitCode == nil), then finish event (ExitCode == 1), then replayed finish event with same ItemID.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "cmd-1", Kind: agentsvc.StepKindCommand, Command: "go test ./..."})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "cmd-1", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1), StderrTail: "FAIL once"})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "cmd-1", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1), StderrTail: "FAIL once"})

		if cur.Schedulers.Orchestrator.InvocationsSinceHandoff != 1 {
			t.Fatalf("expected InvocationsSinceHandoff=1, got %d", cur.Schedulers.Orchestrator.InvocationsSinceHandoff)
		}
		if cur.Schedulers.Orchestrator.ConsecutiveCmdFailures != 1 {
			t.Fatalf("replayed finish with same ItemID must keep ConsecutiveCmdFailures=1, got %d", cur.Schedulers.Orchestrator.ConsecutiveCmdFailures)
		}
		if gated, _ := mod.SoftGateNotice(sess.ID); gated {
			t.Fatal("single failed command replayed with same ItemID must NOT trigger 2-failure soft gate")
		}

		// Verify handoff carries only 1 recent command summary for cmd-1.
		act, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID:         "t1",
			Status:         "completed",
			ControlSignal:  ToolEnterPlanMode,
			ControlPayload: json.RawMessage(`{"reason":"done"}`),
		})
		if err != nil {
			t.Fatalf("OnTurnSettled: %v", err)
		}
		if act.Handoff == nil || len(act.Handoff.RecentCommands) != 1 {
			t.Fatalf("expected exactly 1 deduplicated command summary, got %+v", act.Handoff)
		}
	})

	t.Run("interjection or ForceReview preserves active SoftGateTwoFailures and prevents duplicate escalation events", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithReviewCadence(20))
		sess := newRootSession("s-preserve-2fail")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")
		_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"Fix bug"}`),
		})
		cur := host.getSession(sess.ID)

		// Trigger 2-failure mandatory handback.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "c1", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1)})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "c2", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1)})

		// Follow-up user interjection + ForceReview must preserve 2-failure guidance and reason.
		mod.NotifyUserInterjection(sess.ID, "Please check timeout logic too")
		if err := mod.ForceReview(&cur); err != nil {
			t.Fatalf("ForceReview: %v", err)
		}
		gated, notice := mod.SoftGateNotice(sess.ID)
		if !gated || !strings.Contains(notice, "Do not attempt a 3rd fix") || !strings.Contains(notice, "Please check timeout logic too") {
			t.Fatalf("expected 2-failure notice preserved alongside user follow-up, got gated=%v notice=%q", gated, notice)
		}

		// A 3rd failure must NOT emit a duplicate two_failure_escalation event because SoftGateTwoFailures was preserved.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "c3", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1)})
		escCount := 0
		for _, ev := range host.eventsFor(sess.ID) {
			if ev.EventKind == EventKindTwoFailureEscalation {
				escCount++
			}
		}
		if escCount != 1 {
			t.Fatalf("expected exactly 1 two_failure_escalation event (no downgrade/duplicate), got %d", escCount)
		}
	})
}

func TestAntigravityAlignmentPlanReviewResetDialogueReadOnlyAndInternalSteer(t *testing.T) {
	ctx := context.Background()

	t.Run("plan_review settles without plan_exit resets cleanly to plan", func(t *testing.T) {
		host := newMockHost()
		mod := New(host)
		sess := newRootSession("s-review-reset")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")

		// Enter execute, receive user interjection, hand back to plan_review.
		actExec, err := mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"1. Refactor discovery"}`),
		})
		if err != nil {
			t.Fatalf("plan->execute: %v", err)
		}
		// Plan -> execute must NOT duplicate <plan> in SettledAction.AppendContext (BeforeTurnStart injects it once).
		if len(actExec.AppendContext) != 0 {
			t.Fatalf("expected SettledAction.AppendContext empty so BeforeTurnStart injects <plan> once, got %v", actExec.AppendContext)
		}

		cur := host.getSession(sess.ID)
		execPlan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, execPlan); err != nil {
			t.Fatalf("BeforeTurnStart execute: %v", err)
		}
		if execPlan.RuntimeModeOverride != "" {
			t.Fatalf("expected no RuntimeModeOverride in execute phase, got %q", execPlan.RuntimeModeOverride)
		}
		if strings.Count(strings.Join(execPlan.AppendContext, "\n"), "<plan>") != 1 {
			t.Fatalf("expected <plan> exactly once in execute context, got: %v", execPlan.AppendContext)
		}

		// Mid-execution user question triggers user_interjection handback.
		mod.NotifyUserInterjection(sess.ID, "见证是啥意思")
		actRev, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID:         "t1",
			Status:         "completed",
			ControlSignal:  ToolEnterPlanMode,
			ControlPayload: json.RawMessage(`{"reason":"Completed step 1, paused for user question"}`),
		})
		if err != nil {
			t.Fatalf("execute->plan_review: %v", err)
		}
		if !strings.Contains(actRev.NextPrompt, "见证是啥意思") {
			t.Fatalf("expected user-interjection plan_review trigger to preserve user message, got:\n%s", actRev.NextPrompt)
		}
		if strings.Contains(actRev.NextPrompt, "<report>") {
			t.Fatalf("expected <report> in UserTurnContext (not raw NextPrompt), got NextPrompt:\n%s", actRev.NextPrompt)
		}
		if len(actRev.AppendContext) != 0 {
			t.Fatalf("expected plan_review handback AppendContext empty so Codex developerInstructions stays cache-stable, got: %v", actRev.AppendContext)
		}
		revActionCtx := strings.Join(actRev.UserTurnContext, "\n")
		if !strings.Contains(revActionCtx, "<report>") ||
			!strings.Contains(revActionCtx, "STOP without calling plan_exit") {
			t.Fatalf("expected user-interjection plan_review UserTurnContext with <report> and explicit dialogue stop rule, got:\n%s", revActionCtx)
		}
		if strings.Contains(revActionCtx, "attached unified diff") {
			t.Fatalf("same-thread plan_review context must not claim attached unified diff:\n%s", revActionCtx)
		}

		// Planner review turn preserves user runtime mode for diagnostics + user-dialogue priority context.
		cur = host.getSession(sess.ID)
		revPlan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &cur, revPlan); err != nil {
			t.Fatalf("BeforeTurnStart plan_review: %v", err)
		}
		if revPlan.RuntimeModeOverride != "" {
			t.Fatalf("expected no OS sandbox RuntimeModeOverride in plan_review so diagnostic commands stay unblocked, got %q", revPlan.RuntimeModeOverride)
		}
		if len(revPlan.AppendContext) != 0 {
			t.Fatalf("expected plan_review BeforeTurnStart AppendContext empty so Codex developerInstructions stays cache-stable, got: %v", revPlan.AppendContext)
		}
		revCtx := strings.Join(revPlan.UserTurnContext, "\n")
		if !strings.Contains(revCtx, "Prioritize conversing with the user") ||
			!strings.Contains(revCtx, "STOP without calling plan_exit") {
			t.Fatalf("expected user-dialogue priority guidance in plan_review UserTurnContext, got:\n%s", revCtx)
		}

		// Planner answers directly and stops without calling plan_exit -> must reset back to PhasePlan!
		restAct, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{
			TurnID: "t2",
			Status: "completed",
		})
		if err != nil {
			t.Fatalf("plan_review settle: %v", err)
		}
		if restAct.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected SettledLetRest, got %+v", restAct)
		}
		after := host.getSession(sess.ID)
		if after.Schedulers.Orchestrator.Phase != PhasePlan {
			t.Fatalf("expected phase reset from plan_review back to plan, got %q", after.Schedulers.Orchestrator.Phase)
		}

		// Next follow-up user turn runs in normal PhasePlan with plan context, not stale plan_review.
		nextPlan := &agentsvc.TurnPlan{}
		if err := mod.BeforeTurnStart(ctx, &after, nextPlan); err != nil {
			t.Fatalf("BeforeTurnStart next plan: %v", err)
		}
		if nextPlan.RuntimeModeOverride != "" {
			t.Fatalf("expected no OS sandbox RuntimeModeOverride in plan phase, got %q", nextPlan.RuntimeModeOverride)
		}
		nextCtx := strings.Join(nextPlan.AppendContext, "\n")
		if !strings.Contains(nextCtx, `phase="plan"`) || strings.Contains(nextCtx, `phase="plan_review"`) {
			t.Fatalf("expected normal plan context after reset, got:\n%s", nextCtx)
		}
	})

	t.Run("planner phases deny file_change approvals, allow diagnostic commands, and cadence/2-fail deliver internal steer", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithReviewCadence(3))
		sess := newRootSession("s-ro-steer")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")

		// In PhasePlan, file_change approval must be denied as read-only while diagnostic command passes through.
		dec, err := mod.OnApprovalRequest(ctx, &sess, agentsvc.ApprovalRequest{
			Kind:    agentproto.PendingRequestFileChange,
			Changes: []agentproto.FileChangeMeta{{Path: "main.go", Kind: "edit"}},
		})
		if err != nil || dec.Action != agentsvc.ApprovalDeny || !strings.Contains(dec.Reason, "read-only") {
			t.Fatalf("expected read-only denial for file_change in plan phase, got dec=%+v err=%v", dec, err)
		}
		cmdDec, err := mod.OnApprovalRequest(ctx, &sess, agentsvc.ApprovalRequest{
			Kind:    agentproto.PendingRequestCommandExecution,
			Command: "ps -axo pid=,comm=",
		})
		if err != nil || cmdDec.Action != agentsvc.ApprovalPassThrough {
			t.Fatalf("expected pass-through for diagnostic command in plan phase, got dec=%+v err=%v", cmdDec, err)
		}

		// Transition to execute and hit 3-step cadence -> delivers hidden internal steer.
		_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"1. Edit"}`),
		})
		cur := host.getSession(sess.ID)
		for i := 1; i <= 3; i++ {
			_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{
				ItemID: fmt.Sprintf("step-%d", i),
				Kind:   agentsvc.StepKindFileChange,
			})
		}
		steers := host.internalSteersFor(sess.ID)
		if len(steers) != 1 || !strings.Contains(steers[0], PlanReviewDueMarker) || !strings.Contains(steers[0], ToolEnterPlanMode) {
			t.Fatalf("expected 1 internal steer with [plan review due] at cadence, got %v", steers)
		}

		// Trigger 2 consecutive failures -> also delivers internal steer for 2-failure escalation.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "cmd-1", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1)})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "cmd-2", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1)})
		steers = host.internalSteersFor(sess.ID)
		if len(steers) != 2 || !strings.Contains(steers[1], "failed 2 consecutive times") {
			t.Fatalf("expected 2nd internal steer for 2-failure escalation, got %v", steers)
		}
	})

	t.Run("interrupted and failed execute turns reset to plan and read-only exit-1 probes do not false-trigger 2-failure", func(t *testing.T) {
		host := newMockHost()
		mod := New(host, WithReviewCadence(60))
		sess := newRootSession("s-int-fail-probe")
		host.putSession(sess)
		_ = mod.Enable(&sess, "", "")

		// Enter execute phase.
		_, _ = mod.OnTurnSettled(ctx, &sess, agentsvc.TurnOutcome{
			TurnID:         "t0",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"1. Check"}`),
		})
		cur := host.getSession(sess.ID)

		// Two consecutive rg / grep / diff exit-1 (no match) must NOT trigger 2-failure handback.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "rg-1", Kind: agentsvc.StepKindCommand, Command: "rg 'missing' internal/", ExitCode: int32Ptr(1)})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "rg-2", Kind: agentsvc.StepKindCommand, Command: "rg 'missing' internal/", ExitCode: int32Ptr(1)})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "pipe-1", Kind: agentsvc.StepKindCommand, Command: "git status | grep foo", ExitCode: int32Ptr(1)})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "pipe-2", Kind: agentsvc.StepKindCommand, Command: "git status | grep foo", ExitCode: int32Ptr(1)})
		if gated, notice := mod.SoftGateNotice(sess.ID); gated {
			t.Fatalf("expected read-only exit-1 probes not to trigger soft gate, got %q", notice)
		}

		// Exit code 2 from rg IS a real error and twice in a row MUST trigger 2-failure handback.
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "rg-err-1", Kind: agentsvc.StepKindCommand, Command: "rg '[bad' internal/", ExitCode: int32Ptr(2)})
		_ = mod.OnStepObserved(ctx, &cur, agentsvc.StepEvent{ItemID: "rg-err-2", Kind: agentsvc.StepKindCommand, Command: "rg '[bad' internal/", ExitCode: int32Ptr(2)})
		if gated, _ := mod.SoftGateNotice(sess.ID); !gated {
			t.Fatal("expected exit-2 rg error twice to trigger 2-failure soft gate")
		}

		// User clicks Stop (interrupted) during execute -> resets cleanly to PhasePlan and clears soft gate.
		actInt, err := mod.OnTurnSettled(ctx, &cur, agentsvc.TurnOutcome{TurnID: "t1", Status: "interrupted"})
		if err != nil || actInt.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected SettledLetRest on interrupt, got %+v err=%v", actInt, err)
		}
		afterInt := host.getSession(sess.ID)
		if afterInt.Schedulers.Orchestrator.Phase != PhasePlan {
			t.Fatalf("expected interrupted execute turn to reset phase to plan, got %q", afterInt.Schedulers.Orchestrator.Phase)
		}
		if gated, _ := mod.SoftGateNotice(sess.ID); gated {
			t.Fatal("expected soft gate cleared after interrupted reset to plan")
		}

		// Enter execute again, then fail -> resets cleanly to PhasePlan so planner handles recovery.
		_, _ = mod.OnTurnSettled(ctx, &afterInt, agentsvc.TurnOutcome{
			TurnID:         "t2",
			Status:         "completed",
			ControlSignal:  ToolExitPlanMode,
			ControlPayload: json.RawMessage(`{"plan":"1. Retry"}`),
		})
		cur2 := host.getSession(sess.ID)
		actFail, err := mod.OnTurnSettled(ctx, &cur2, agentsvc.TurnOutcome{TurnID: "t3", Status: "failed"})
		if err != nil || actFail.Kind != agentsvc.SettledLetRest {
			t.Fatalf("expected SettledLetRest on failed execute, got %+v err=%v", actFail, err)
		}
		afterFail := host.getSession(sess.ID)
		if afterFail.Schedulers.Orchestrator.Phase != PhasePlan {
			t.Fatalf("expected failed execute turn to reset phase to plan, got %q", afterFail.Schedulers.Orchestrator.Phase)
		}
	})

	t.Run("crash-recovery self-heal, plan role dedup, closing window lock, and compaction re-anchor", func(t *testing.T) {
		host := newMockHost()
		mod := New(host)

		// 1) Simulate crash-recovered session on disk stuck in PhaseExecute with no in-memory runtime.
		crashed := newRootSession("s-crashed")
		crashed.Schedulers.Orchestrator = &agentproto.OrchestratorState{
			Enabled:    true,
			Phase:      PhaseExecute,
			ActivePlan: "Old interrupted plan",
		}
		crashed.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "thr-1", 1)
		host.putSession(crashed)

		// User-initiated turn (!IsSchedulerTurn) must auto-heal back to PhasePlan + planner profile.
		tp1 := &agentsvc.TurnPlan{IsSchedulerTurn: false}
		if err := mod.BeforeTurnStart(ctx, &crashed, tp1); err != nil {
			t.Fatalf("BeforeTurnStart crashed: %v", err)
		}
		if tp1.ProfileOverride == nil || tp1.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
			t.Fatalf("expected auto-healed planner profile, got %+v", tp1.ProfileOverride)
		}
		healed := host.getSession(crashed.ID)
		if healed.Schedulers.Orchestrator.Phase != PhasePlan {
			t.Fatalf("expected persisted phase healed to plan, got %q", healed.Schedulers.Orchestrator.Phase)
		}
		if len(tp1.AppendContext) != 1 || !strings.Contains(tp1.AppendContext[0], `phase="plan"`) {
			t.Fatalf("expected initial plan role block injected on turn 1, got %v", tp1.AppendContext)
		}

		// 2) Second consecutive user turn in PhasePlan on the same thread skips duplicate role block.
		tp2 := &agentsvc.TurnPlan{IsSchedulerTurn: false}
		if err := mod.BeforeTurnStart(ctx, &healed, tp2); err != nil {
			t.Fatalf("BeforeTurnStart plan turn 2: %v", err)
		}
		if len(tp2.AppendContext) != 0 {
			t.Fatalf("expected repeated <orchestrator_role phase=\"plan\"> deduplicated on same thread, got %v", tp2.AppendContext)
		}

		// Compaction clears the cached plan-role signature so the next plan turn re-anchors cleanly.
		_ = mod.OnStepObserved(ctx, &healed, agentsvc.StepEvent{ItemID: "cmp-plan-1", Kind: agentsvc.StepKindCompaction})
		tp3 := &agentsvc.TurnPlan{IsSchedulerTurn: false}
		if err := mod.BeforeTurnStart(ctx, &healed, tp3); err != nil {
			t.Fatalf("BeforeTurnStart after compaction: %v", err)
		}
		if len(tp3.AppendContext) != 1 || !strings.Contains(tp3.AppendContext[0], `phase="plan"`) {
			t.Fatalf("expected plan role block re-injected after compaction, got %v", tp3.AppendContext)
		}

		// 3) Closing window tightening: after plan_exit is recorded, further approvals are denied
		//    and control tools are gated until OnTurnSettled transitions phase.
		if _, err := mod.HandleExitPlanMode(ctx, healed.ID, json.RawMessage(`{"plan":"1. Edit core\n2. Run tests"}`)); err != nil {
			t.Fatalf("HandleExitPlanMode: %v", err)
		}
		dec, err := mod.OnApprovalRequest(ctx, &healed, agentsvc.ApprovalRequest{
			Kind:    agentproto.PendingRequestCommandExecution,
			Command: "go test ./...",
		})
		if err != nil || dec.Action != agentsvc.ApprovalDeny || !strings.Contains(dec.Reason, "Phase handoff already recorded") {
			t.Fatalf("expected closing-window denial after HandleExitPlanMode, got dec=%+v err=%v", dec, err)
		}
		if allowed, gated := host.gw.allowedTools(healed.ID); !gated || len(allowed) != 0 {
			t.Fatalf("expected all control tools gated during closing window, got gated=%v allowed=%v", gated, allowed)
		}

		// Complete transition to execute.
		if _, err := mod.OnTurnSettled(ctx, &healed, agentsvc.TurnOutcome{TurnID: "t-plan", Status: "completed"}); err != nil {
			t.Fatalf("OnTurnSettled plan->execute: %v", err)
		}
		execSess := host.getSession(healed.ID)

		// 4) Compaction during execute:
		//    - On Codex, <plan> already persists in ThreadStart/ThreadResume DeveloperInstructions across
		//      compaction, so StepKindCompaction must NOT accumulate redundant role:user internal steers.
		_ = mod.OnStepObserved(ctx, &execSess, agentsvc.StepEvent{ItemID: "cmp-exec-codex-1", Kind: agentsvc.StepKindCompaction})
		if steers := host.internalSteersFor(healed.ID); len(steers) != 0 {
			t.Fatalf("expected 0 compaction role:user steers on Codex (plan persists in DeveloperInstructions), got %v", steers)
		}

		//    - On Claude (where CLI --append-system-prompt is static at launch), StepKindCompaction
		//      re-anchors ActivePlan once (deduplicated by ItemID).
		claudeExecSess := cloneSession(execSess)
		claudeExecSess.ID = "sess-claude-compact"
		claudeExecSess.UserSelection.Driver = agentproto.DriverClaude
		claudeExecSess.ProviderThreads = nil
		claudeExecSess.ActiveThreadRef = ""
		claudeExecSess.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-1", 1)
		claudeHost := newMockHost()
		claudeHost.putSession(claudeExecSess)
		_, _ = claudeHost.profiles.Upsert(agentproto.ExecutionProfile{
			ID:     agentproto.ProfileSlotExecutor,
			Driver: agentproto.DriverClaude,
			Model:  "claude-sonnet-4-6",
		})
		claudeMod := New(claudeHost)
		_ = claudeMod.OnStepObserved(ctx, &claudeExecSess, agentsvc.StepEvent{ItemID: "cmp-exec-1", Kind: agentsvc.StepKindCompaction})
		_ = claudeMod.OnStepObserved(ctx, &claudeExecSess, agentsvc.StepEvent{ItemID: "cmp-exec-1", Kind: agentsvc.StepKindCompaction})
		steers := claudeHost.internalSteersFor(claudeExecSess.ID)
		if len(steers) != 1 || !strings.Contains(steers[0], "<plan>\n1. Edit core\n2. Run tests\n</plan>") {
			t.Fatalf("expected 1 compaction plan re-anchor internal steer on Claude, got %v", steers)
		}
	})
}

func TestNamespacedControlToolsMatchPhaseGuards(t *testing.T) {
	for name, want := range map[string]string{
		"mcp__kong__plan_enter":        ToolEnterPlanMode,
		"mcp__kong-ctrlmcp__plan_exit": ToolExitPlanMode,
		"kong-ctrlmcp:plan_enter":      ToolEnterPlanMode,
		"plan_exit":                    ToolExitPlanMode,
	} {
		if got := orchestratorControlToolBase(name); got != want {
			t.Fatalf("orchestratorControlToolBase(%q) = %q, want %q", name, got, want)
		}
	}

	host := newMockHost()
	mod := New(host)
	sess := newRootSession("s-ns")
	host.putSession(sess)
	_ = mod.Enable(&sess, "", "")
	cur := host.getSession(sess.ID)
	cur.Schedulers.Orchestrator.Phase = PhasePlan
	host.putSession(cur)

	dec, err := mod.OnApprovalRequest(context.Background(), &cur, agentsvc.ApprovalRequest{
		Kind:     agentproto.PendingRequestDynamicToolCall,
		ToolName: "mcp__kong__plan_enter",
	})
	if err != nil || dec.Action != agentsvc.ApprovalDeny || !strings.Contains(dec.Reason, "only permitted in execute phase") {
		t.Fatalf("namespaced plan_enter outside execute must be denied, got dec=%+v err=%v", dec, err)
	}

	cur.Schedulers.Orchestrator.Phase = PhaseExecute
	host.putSession(cur)
	dec, err = mod.OnApprovalRequest(context.Background(), &cur, agentsvc.ApprovalRequest{
		Kind:     agentproto.PendingRequestDynamicToolCall,
		ToolName: "mcp__kong-ctrlmcp__plan_exit",
	})
	if err != nil || dec.Action != agentsvc.ApprovalDeny || !strings.Contains(dec.Reason, "only permitted in plan or plan_review phase") {
		t.Fatalf("namespaced plan_exit during execute must be denied, got dec=%+v err=%v", dec, err)
	}

	before := host.getSession(sess.ID).Schedulers.Orchestrator.InvocationsSinceHandoff
	_ = mod.OnStepObserved(context.Background(), &cur, agentsvc.StepEvent{
		ItemID:   "ctl-ns-1",
		Kind:     agentsvc.StepKindToolCall,
		ToolName: "mcp__kong__plan_enter",
	})
	after := host.getSession(sess.ID).Schedulers.Orchestrator.InvocationsSinceHandoff
	if after != before {
		t.Fatalf("namespaced control tool counted as executor work: %d -> %d", before, after)
	}
}
