//go:build !ios && !android

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
)

func (m *Module) hasRuntimeState(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[sessionID]
	return ok
}

func (m *Module) pendingTransitionSignal(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.sessions[sessionID]; ok && st != nil {
		return strings.TrimSpace(st.pendingSignal)
	}
	return ""
}

func (m *Module) lastHandbackReasonFor(sessionID string) SoftGateReason {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.sessions[sessionID]; ok && st != nil {
		return st.lastHandbackReason
	}
	return SoftGateNone
}

func (m *Module) injectInternalSteer(sessionID, notice string) {
	if m.host == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(notice) == "" {
		return
	}
	steerer, ok := m.host.(agentsvc.InternalSteerHost)
	if !ok || steerer == nil {
		return
	}
	_ = steerer.InjectInternalSteer(context.Background(), sessionID, notice)
}

func (m *Module) clearStaleExecutionSoftGate(sessionID string) {
	m.mu.Lock()
	st, ok := m.sessions[sessionID]
	hadGate := false
	if ok && st.softGateActive {
		hadGate = true
		st.softGateActive = false
		st.softGateReason = SoftGateNone
		st.softGateNotice = ""
	}
	m.mu.Unlock()
	if hadGate {
		if gw := m.gateway(); gw != nil {
			gw.ClearToolGate(sessionID)
		}
	}
}

// OnApprovalRequest synchronously denies gated non-plan_enter tools during active soft-gate windows
// and wrong-phase orchestrator control tools, while NEVER denying req.IsUserInput == true (AskUserQuestion).
func (m *Module) OnApprovalRequest(ctx context.Context, s *agentproto.Session, req agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	_ = ctx
	if req.IsUserInput || req.Kind == agentproto.PendingRequestUserInput {
		return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
	}
	if !isOrchestratorActive(s) {
		return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
	}

	// Once a phase handoff tool has been accepted in the current turn, refuse further tool approvals
	// so the model finishes the closing window immediately instead of continuing work in the old role.
	if pending := m.pendingTransitionSignal(s.ID); pending != "" {
		return agentsvc.ApprovalDecision{
			Action:    agentsvc.ApprovalDeny,
			Reason:    fmt.Sprintf("Phase handoff already recorded (%s). Do not invoke more tools; finish this turn now to complete the handoff.", pending),
			HandledBy: ModuleID,
		}, nil
	}

	toolName := strings.TrimSpace(req.ToolName)
	baseTool := orchestratorControlToolBase(toolName)
	phase := normalizePhase(s.Schedulers.Orchestrator.Phase)

	// Guard against wrong-phase control tool invocation.
	if baseTool == ToolExitPlanMode && phase == PhaseExecute {
		return agentsvc.ApprovalDecision{
			Action:    agentsvc.ApprovalDeny,
			Reason:    fmt.Sprintf("%s: %s is only permitted in plan or plan_review phase", ErrCapabilityDenied, ToolExitPlanMode),
			HandledBy: ModuleID,
		}, nil
	}
	if baseTool == ToolEnterPlanMode && phase != PhaseExecute {
		return agentsvc.ApprovalDecision{
			Action:    agentsvc.ApprovalDeny,
			Reason:    fmt.Sprintf("%s: %s is only permitted in execute phase", ErrCapabilityDenied, ToolEnterPlanMode),
			HandledBy: ModuleID,
		}, nil
	}

	// Plan and plan_review phases are read-only: refuse workspace-mutating approval requests.
	if phase != PhaseExecute {
		if req.Kind == agentproto.PendingRequestFileChange || len(req.Changes) > 0 {
			return agentsvc.ApprovalDecision{
				Action:    agentsvc.ApprovalDeny,
				Reason:    "Plan mode is read-only: finish the plan and call plan_exit before editing the workspace.",
				HandledBy: ModuleID,
			}, nil
		}
		return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
	}

	// Check active soft-gate window (both local runtime state and MCPGateway).
	softGated, gateNotice := m.SoftGateNotice(s.ID)
	gwGated := false
	gwReason := ""
	if gw := m.gateway(); gw != nil {
		gwGated, gwReason = gw.IsToolGated(s.ID, toolName)
	}

	if softGated {
		if baseTool == ToolEnterPlanMode {
			return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
		}
		reason := gateNotice
		if reason == "" {
			reason = fmt.Sprintf("%s Tool blocked while handback is required; call %s.", PlanReviewDueMarker, ToolEnterPlanMode)
		}
		return agentsvc.ApprovalDecision{
			Action:    agentsvc.ApprovalDeny,
			Reason:    reason,
			HandledBy: ModuleID,
		}, nil
	}
	if gwGated && baseTool != ToolEnterPlanMode {
		reason := strings.TrimSpace(gwReason)
		if reason == "" {
			reason = fmt.Sprintf("%s Tool %q is gated; call %s.", PlanReviewDueMarker, toolName, ToolEnterPlanMode)
		}
		return agentsvc.ApprovalDecision{
			Action:    agentsvc.ApprovalDeny,
			Reason:    reason,
			HandledBy: ModuleID,
		}, nil
	}

	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnStepObserved tracks InvocationsSinceHandoff and consecutive failures of the same verification command:
//   - 1st failure: executor may self-fix.
//   - 2nd consecutive failure of the same command: enforces mandatory handback via GateToolsUntil(["plan_enter"]).
//   - Reaching ReviewCadence: engages [plan review due] soft gate without killing running subprocesses.
type executeStepEscalationOpts struct {
	triggerTwoFailure   bool
	triggerCadence      bool
	updatedFailures     int
	newInvocationsCount int
	twoFailureDetail    string
	twoFailureNotice    string
	cadenceNotice       string
}

func (m *Module) OnStepObserved(ctx context.Context, s *agentproto.Session, step agentsvc.StepEvent) error {
	_ = ctx
	if !isOrchestratorActive(s) {
		return nil
	}
	orc := s.Schedulers.Orchestrator
	phase := normalizePhase(orc.Phase)

	if step.Kind == agentsvc.StepKindCompaction {
		m.handleCompactionStepObserved(s, orc, phase, step)
		return nil
	}
	if phase != PhaseExecute {
		return nil
	}
	// Control tool steps do not count as executor work invocations.
	stepTool := orchestratorControlToolBase(step.ToolName)
	if step.Kind == agentsvc.StepKindControlTool || stepTool == ToolEnterPlanMode || stepTool == ToolExitPlanMode {
		return nil
	}

	var (
		invocationsDelta int
		esc              executeStepEscalationOpts
	)
	esc.updatedFailures = -1

	m.mu.Lock()
	st := m.runtimeLocked(s.ID)
	if orc.InvocationsSinceHandoff > st.invocationsSinceHandoff {
		st.invocationsSinceHandoff = orc.InvocationsSinceHandoff
	}

	// Record touched files for bounded handoff assembly.
	for _, ch := range step.Changes {
		p := strings.TrimSpace(ch.Path)
		if p != "" && !slices.Contains(st.touchedFiles, p) {
			st.touchedFiles = append(st.touchedFiles, p)
		}
	}

	// Count unique execution invocations (tool calls, commands, file changes).
	if isCountedExecutionStep(step.Kind) {
		counted := true
		if itemID := strings.TrimSpace(step.ItemID); itemID != "" {
			if st.seenStepItemIDs == nil {
				st.seenStepItemIDs = make(map[string]struct{})
			}
			if _, exists := st.seenStepItemIDs[itemID]; exists {
				counted = false
			} else {
				st.seenStepItemIDs[itemID] = struct{}{}
			}
		}
		if counted {
			invocationsDelta = 1
			st.invocationsSinceHandoff++
		}
	}

	// Evaluate completed command exit codes for the 2-failure mandatory handback rule.
	if step.Kind == agentsvc.StepKindCommand && step.ExitCode != nil {
		m.recordCommandStepOutcomeLocked(st, step, &esc)
	}

	esc.newInvocationsCount = st.invocationsSinceHandoff
	if m.reviewCadence > 0 && esc.newInvocationsCount >= m.reviewCadence && !st.softGateActive {
		esc.cadenceNotice = fmt.Sprintf(
			"%s %d invocations of the executor have run since the plan was handed off (cadence: %d), and the planner reviews execution on that cadence. Call %s now, with a status report as its reason: which plan steps are done, what verifications ran and what they showed, any repeated failures, any work outside the plan, and what remains. Do not call any other tool first.",
			PlanReviewDueMarker,
			esc.newInvocationsCount,
			m.reviewCadence,
			ToolEnterPlanMode,
		)
		st.softGateActive = true
		st.softGateReason = SoftGateCadence
		st.softGateNotice = esc.cadenceNotice
		esc.triggerCadence = true
	}
	m.mu.Unlock()

	if invocationsDelta > 0 {
		orc.InvocationsSinceHandoff = esc.newInvocationsCount
	}
	if esc.updatedFailures >= 0 {
		orc.ConsecutiveCmdFailures = esc.updatedFailures
	}
	if (invocationsDelta > 0 || esc.updatedFailures >= 0) && m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Orchestrator != nil && cur.Schedulers.Orchestrator.Enabled && normalizePhase(cur.Schedulers.Orchestrator.Phase) == PhaseExecute {
				if invocationsDelta > 0 && esc.newInvocationsCount > cur.Schedulers.Orchestrator.InvocationsSinceHandoff {
					cur.Schedulers.Orchestrator.InvocationsSinceHandoff = esc.newInvocationsCount
				}
				if esc.updatedFailures >= 0 {
					cur.Schedulers.Orchestrator.ConsecutiveCmdFailures = esc.updatedFailures
				}
			}
		})
	}

	m.emitExecuteStepEscalation(s, orc, step, esc)
	return nil
}

func (m *Module) handleCompactionStepObserved(s *agentproto.Session, orc *agentproto.OrchestratorState, phase string, step agentsvc.StepEvent) {
	// Handle context compaction across any active Orchestrator phase:
	// - Always clear cached plan-role delivery signature so the next plan turn re-anchors its role.
	// - During execute (when not already soft-gated), only re-anchor the active <plan> via hidden
	//   internal steer on engines where <plan> does not already survive compaction in thread-level
	//   DeveloperInstructions (on Codex, ThreadStart/ThreadResume DeveloperInstructions persists across
	//   compaction while older developer messages are dropped; injecting a role:user steer on every
	//   compaction accumulates permanently in Codex replacement_history).
	var reanchorNotice string
	isCodexExec := m.isCodexExecutorProfile(*s, orc)
	m.mu.Lock()
	st := m.runtimeLocked(s.ID)
	st.lastDeliveredPlanRoleKey = ""
	alreadySeen := false
	if cid := strings.TrimSpace(step.ItemID); cid != "" {
		if st.seenCompactionItemIDs == nil {
			st.seenCompactionItemIDs = make(map[string]struct{})
		}
		if _, exists := st.seenCompactionItemIDs[cid]; exists {
			alreadySeen = true
		} else {
			st.seenCompactionItemIDs[cid] = struct{}{}
		}
	}
	if !alreadySeen && !isCodexExec && phase == PhaseExecute && !st.softGateActive && strings.TrimSpace(orc.ActivePlan) != "" {
		reanchorNotice = "Context was compacted during execution. Continue carrying out the active plan below without re-planning it:\n<plan>\n" +
			strings.TrimSpace(orc.ActivePlan) + "\n</plan>\n" + PlanNonEscalationNotice
	}
	m.mu.Unlock()
	if reanchorNotice != "" {
		m.injectInternalSteer(s.ID, reanchorNotice)
	}
}

// orchestratorControlToolBase strips MCP server prefixes so a namespaced
// control tool such as mcp__kong__plan_enter matches plan_enter.
func orchestratorControlToolBase(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, pfx := range []string{
		"mcp__kong__", "mcp__kong-ctrlmcp__",
		"kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp.", "mcp_kong-ctrlmcp_",
	} {
		if strings.HasPrefix(lower, pfx) {
			return strings.TrimPrefix(lower, pfx)
		}
	}
	return lower
}

func (m *Module) recordCommandStepOutcomeLocked(st *sessionRuntime, step agentsvc.StepEvent, esc *executeStepEscalationOpts) {
	// Deduplicate finished command results by non-empty ItemID so start (ExitCode==nil) + finish (ExitCode!=nil)
	// works normally while duplicate/replayed finish events never double-increment consecutiveFailures.
	if itemID := strings.TrimSpace(step.ItemID); itemID != "" {
		if st.seenCmdResultItemIDs == nil {
			st.seenCmdResultItemIDs = make(map[string]struct{})
		}
		if _, exists := st.seenCmdResultItemIDs[itemID]; exists {
			return
		}
		st.seenCmdResultItemIDs[itemID] = struct{}{}
	}
	normCmd := normalizeCommand(step.Command)
	if normCmd == "" {
		return
	}
	exitCode := *step.ExitCode
	stderrTail := agentsvc.CapUTF8BytesTail(firstNonEmpty(step.StderrTail, step.Output), agentsvc.MaxHandoffCommandTailBytes)
	st.recentCommands = appendCommandSummary(st.recentCommands, agentproto.CommandSummary{
		Command:    strings.TrimSpace(step.Command),
		Cwd:        strings.TrimSpace(step.Cwd),
		ExitCode:   int(exitCode),
		DurationMs: step.DurationMs,
		StderrTail: stderrTail,
	})
	if exitCode == 0 {
		if normCmd == st.lastFailedCmd {
			st.lastFailedCmd = ""
			st.consecutiveFailures = 0
			st.lastFailedExitCode = 0
			st.lastStderrTail = ""
			esc.updatedFailures = 0
		}
		return
	}
	if exitCode == 1 && isReadOnlyNonMatchProbeCommand(normCmd) {
		// Exit code 1 from search/diff probes (rg, grep, diff, cmp) means "no match" or
		// "files differ", not a build/test failure; do not count toward 2-failure handback.
		return
	}
	if normCmd == st.lastFailedCmd {
		st.consecutiveFailures++
	} else {
		st.lastFailedCmd = normCmd
		st.consecutiveFailures = 1
	}
	st.lastFailedExitCode = exitCode
	st.lastStderrTail = stderrTail
	esc.updatedFailures = st.consecutiveFailures

	if st.consecutiveFailures >= m.maxConsecutiveFailures {
		alreadyTwoFailure := st.softGateActive && st.softGateReason == SoftGateTwoFailures
		esc.twoFailureDetail = fmt.Sprintf(
			"Command %q failed %d consecutive times (exit %d). Do not attempt a 3rd fix; call %s immediately to hand back to planner with unified diff and stderr.",
			normCmd,
			st.consecutiveFailures,
			exitCode,
			ToolEnterPlanMode,
		)
		esc.twoFailureNotice = fmt.Sprintf("%s %s", PlanReviewDueMarker, esc.twoFailureDetail)
		st.softGateActive = true
		st.softGateReason = SoftGateTwoFailures
		st.softGateNotice = esc.twoFailureNotice
		if !alreadyTwoFailure {
			esc.triggerTwoFailure = true
		}
	}
}

func (m *Module) emitExecuteStepEscalation(s *agentproto.Session, orc *agentproto.OrchestratorState, step agentsvc.StepEvent, esc executeStepEscalationOpts) {
	if esc.triggerTwoFailure {
		if gw := m.gateway(); gw != nil {
			gw.GateToolsUntil(s.ID, []string{ToolEnterPlanMode})
			gw.NotifyToolsChanged(s.ID)
		}
		if m.host != nil {
			m.host.EmitSchedulerEvent(s.ID, agentproto.SchedulerEventMeta{
				Module:       ModuleID,
				EventKind:    EventKindTwoFailureEscalation,
				ReasonCode:   "two_failures",
				FromPhase:    PhaseExecute,
				ToPhase:      PhasePlanReview,
				FromSlot:     slotOrDefault(orc.ExecutorSlot, agentproto.ProfileSlotExecutor),
				ToSlot:       slotOrDefault(orc.PlannerSlot, agentproto.ProfileSlotPlanner),
				FailureCount: esc.updatedFailures,
				Title:        "Two consecutive command failures: planner handback required",
				Detail:       esc.twoFailureDetail,
				TargetTurnID: step.TurnID,
				CreatedAtMs:  m.now().UnixMilli(),
			})
		}
		m.injectInternalSteer(s.ID, esc.twoFailureNotice)
	} else if esc.triggerCadence {
		if gw := m.gateway(); gw != nil {
			gw.GateToolsUntil(s.ID, []string{ToolEnterPlanMode})
			gw.NotifyToolsChanged(s.ID)
		}
		if m.host != nil {
			m.host.EmitSchedulerEvent(s.ID, agentproto.SchedulerEventMeta{
				Module:       ModuleID,
				EventKind:    EventKindSoftGate,
				ReasonCode:   "review_cadence",
				FromPhase:    PhaseExecute,
				FromSlot:     slotOrDefault(orc.ExecutorSlot, agentproto.ProfileSlotExecutor),
				ToSlot:       slotOrDefault(orc.PlannerSlot, agentproto.ProfileSlotPlanner),
				StepCount:    esc.newInvocationsCount,
				StepCadence:  m.reviewCadence,
				Title:        "Plan review check-in reached",
				TargetTurnID: step.TurnID,
				CreatedAtMs:  m.now().UnixMilli(),
			})
		}
		m.injectInternalSteer(s.ID, esc.cadenceNotice)
	}
}

// OnTurnSettled implements P2 TierIntraTurnPhase handoffs:
//   - plan_exit({plan}) in plan/plan_review -> persist ActivePlan, flip to execute, return executor SettledContinueTurn.
//   - plan_enter({reason}) in execute (or active soft gate completion) -> flip to plan_review, return planner SettledContinueTurn with bounded HandoffBundle.
//   - Pure Q&A in plan/plan_review (no plan_exit) -> return SettledLetRest (0 extra switches).
func (m *Module) OnTurnSettled(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	_ = ctx
	if !isOrchestratorActive(s) {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	phase := normalizePhase(s.Schedulers.Orchestrator.Phase)

	// Consume any pending control tool transition recorded during the turn.
	m.mu.Lock()
	st := m.runtimeLocked(s.ID)
	pendingSignal := st.pendingSignal
	pendingPlan := st.pendingPlan
	pendingReason := st.pendingReason
	pendingHandoff := st.pendingHandoff
	softGated := st.softGateActive
	softGateReason := st.softGateReason
	softGateNotice := st.softGateNotice
	st.pendingSignal = ""
	st.pendingPlan = ""
	st.pendingReason = ""
	st.pendingHandoff = ""
	m.mu.Unlock()

	if strings.EqualFold(strings.TrimSpace(outcome.Status), "interrupted") {
		if (phase == PhaseExecute || phase == PhasePlanReview) && !hasActiveGoal(s) {
			m.resetPhaseToPlan(s)
		} else if pendingSignal != "" {
			if gw := m.gateway(); gw != nil {
				gw.ClearToolGate(s.ID)
				gw.NotifyToolsChanged(s.ID)
			}
		}
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	signal := strings.TrimSpace(outcome.ControlSignal)
	if signal != ToolExitPlanMode && signal != ToolEnterPlanMode {
		signal = pendingSignal
	}

	switch {
	case signal == ToolExitPlanMode && (phase == PhasePlan || phase == PhasePlanReview):
		planText := extractPlanText(outcome.ControlPayload, pendingPlan)
		if planText == "" {
			return agentsvc.SettledAction{}, fmt.Errorf("%w: %s requires a non-empty plan", ErrInvalidToolArgs, ToolExitPlanMode)
		}
		handoffBrief := extractHandoffText(outcome.ControlPayload, pendingHandoff)
		return m.transitionToExecute(s, phase, planText, handoffBrief, outcome)

	case signal == ToolEnterPlanMode && phase == PhaseExecute:
		reason := extractReasonText(outcome.ControlPayload, pendingReason)
		if reason == "" {
			reason = "execution review requested"
		}
		handoffBrief := extractHandoffText(outcome.ControlPayload, pendingHandoff)
		return m.transitionToPlanReview(s, reason, handoffBrief, softGateReason, outcome)

	case phase == PhaseExecute && softGated && !strings.EqualFold(strings.TrimSpace(outcome.Status), "failed"):
		// Soft gate was active (2-failure rule, cadence, user interjection, or ForceReview) and the turn settled:
		// complete the ordered handback to plan_review without leaking internal LLM markers into UI event Detail.
		llmReason := softGateNotice
		if llmReason == "" {
			llmReason = fmt.Sprintf("%s Handing back to planner for review.", PlanReviewDueMarker)
		}
		return m.transitionToPlanReviewWithDisplay(s, llmReason, "", "", softGateReason, outcome)

	default:
		// Reset phase back to plan when solo Orchestrator (no active Goal) settles without a phase handoff:
		// - execute finished (completed or failed) without plan_enter or soft gate; or
		// - plan_review finished (completed or failed) without calling plan_exit.
		status := strings.ToLower(strings.TrimSpace(outcome.Status))
		if (phase == PhaseExecute || phase == PhasePlanReview) && (status == "completed" || status == "failed") && !hasActiveGoal(s) {
			m.resetPhaseToPlan(s)
		}
		// Pure Q&A in plan/plan_review (or normal execute settle without enter_plan_mode): let rest with 0 extra switches.
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}
}

func (m *Module) resetPhaseToPlan(s *agentproto.Session) {
	if s == nil || s.Schedulers.Orchestrator == nil {
		return
	}
	s.Schedulers.Orchestrator.Phase = PhasePlan
	s.Schedulers.Orchestrator.InvocationsSinceHandoff = 0
	s.Schedulers.Orchestrator.ConsecutiveCmdFailures = 0
	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Orchestrator != nil && cur.Schedulers.Orchestrator.Enabled {
				cur.Schedulers.Orchestrator.Phase = PhasePlan
				cur.Schedulers.Orchestrator.InvocationsSinceHandoff = 0
				cur.Schedulers.Orchestrator.ConsecutiveCmdFailures = 0
			}
		})
	}
	m.mu.Lock()
	rt := m.runtimeLocked(s.ID)
	rt.resetForPhaseTransition()
	rt.lastHandbackReason = SoftGateNone
	m.mu.Unlock()
	if gw := m.gateway(); gw != nil {
		gw.ClearToolGate(s.ID)
		gw.NotifyToolsChanged(s.ID)
	}
}

// HandleExitPlanMode validates and records plan_exit({plan}) during plan/plan_review.
func (m *Module) HandleExitPlanMode(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	_ = ctx
	if m.host == nil {
		return nil, errors.New("scheduler host is nil")
	}
	var args ExitPlanModeArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToolArgs, err)
	}
	planText := strings.TrimSpace(args.Plan)
	if planText == "" {
		return nil, fmt.Errorf("%w: plan must be non-empty", ErrInvalidToolArgs)
	}

	var (
		deniedErr error
		fromPhase string
	)
	_, err := m.host.UpdateSession(callerSessionID, func(s *agentproto.Session) {
		if !ExposeExitPlanMode(s) {
			deniedErr = fmt.Errorf("%w: %s is only permitted when orchestrator is active in plan or plan_review phase", ErrCapabilityDenied, ToolExitPlanMode)
			return
		}
		fromPhase = normalizePhase(s.Schedulers.Orchestrator.Phase)
	})
	if err != nil {
		return nil, err
	}
	if deniedErr != nil {
		return nil, deniedErr
	}

	m.mu.Lock()
	st := m.runtimeLocked(callerSessionID)
	st.pendingSignal = ToolExitPlanMode
	st.pendingPlan = planText
	st.pendingReason = ""
	st.pendingHandoff = strings.TrimSpace(args.Handoff)
	m.mu.Unlock()

	// Tighten closing window: block additional control tool calls until OnTurnSettled transitions phase.
	if gw := m.gateway(); gw != nil {
		gw.GateToolsUntil(callerSessionID, nil)
		gw.NotifyToolsChanged(callerSessionID)
	}

	return json.Marshal(ControlToolAck{
		Accepted:  true,
		FromPhase: fromPhase,
		NextPhase: PhaseExecute,
		Message:   "Plan recorded. Do not call any more tools; finish this turn now to hand off execution to executor.",
	})
}

// HandleEnterPlanMode validates and records plan_enter({reason}) during execute.
func (m *Module) HandleEnterPlanMode(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	_ = ctx
	if m.host == nil {
		return nil, errors.New("scheduler host is nil")
	}
	var args EnterPlanModeArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToolArgs, err)
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return nil, fmt.Errorf("%w: reason must be non-empty", ErrInvalidToolArgs)
	}

	var deniedErr error
	_, err := m.host.UpdateSession(callerSessionID, func(s *agentproto.Session) {
		if !ExposeEnterPlanMode(s) {
			deniedErr = fmt.Errorf("%w: %s is only permitted when orchestrator is active in execute phase", ErrCapabilityDenied, ToolEnterPlanMode)
			return
		}
	})
	if err != nil {
		return nil, err
	}
	if deniedErr != nil {
		return nil, deniedErr
	}

	m.mu.Lock()
	st := m.runtimeLocked(callerSessionID)
	st.pendingSignal = ToolEnterPlanMode
	st.pendingReason = reason
	st.pendingPlan = ""
	st.pendingHandoff = strings.TrimSpace(args.Handoff)
	m.mu.Unlock()

	// Tighten closing window: block additional control tool calls until OnTurnSettled transitions phase.
	if gw := m.gateway(); gw != nil {
		gw.GateToolsUntil(callerSessionID, nil)
		gw.NotifyToolsChanged(callerSessionID)
	}

	return json.Marshal(ControlToolAck{
		Accepted:  true,
		FromPhase: PhaseExecute,
		NextPhase: PhasePlanReview,
		Message:   "Handback recorded. Do not call any more tools; finish this turn now to transfer review to planner.",
	})
}
