//go:build !ios && !android

package orchestrator

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"unicode/utf8"
)

func (m *Module) transitionToExecute(s *agentproto.Session, fromPhase, planText, handoffBrief string, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	orc := s.Schedulers.Orchestrator
	plannerSlot := slotOrDefault(orc.PlannerSlot, agentproto.ProfileSlotPlanner)
	execSlot := slotOrDefault(orc.ExecutorSlot, agentproto.ProfileSlotExecutor)

	orc.ActivePlan = planText
	orc.Phase = PhaseExecute
	orc.InvocationsSinceHandoff = 0
	orc.ConsecutiveCmdFailures = 0

	if m.host != nil {
		_, err := m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Orchestrator != nil && cur.Schedulers.Orchestrator.Enabled {
				cur.Schedulers.Orchestrator.ActivePlan = planText
				cur.Schedulers.Orchestrator.Phase = PhaseExecute
				cur.Schedulers.Orchestrator.InvocationsSinceHandoff = 0
				cur.Schedulers.Orchestrator.ConsecutiveCmdFailures = 0
			}
		})
		if err != nil {
			return agentsvc.SettledAction{}, err
		}
	}

	m.mu.Lock()
	st := m.runtimeLocked(s.ID)
	queuedDelta := slices.Clone(st.userQueuedDelta)
	st.userQueuedDelta = nil
	st.recentCommands = nil
	st.touchedFiles = nil
	st.resetForPhaseTransition()
	st.lastHandbackReason = SoftGateNone
	m.mu.Unlock()

	if gw := m.gateway(); gw != nil {
		gw.ClearToolGate(s.ID)
		gw.NotifyToolsChanged(s.ID)
	}

	execProfile, err := m.resolveProfile(execSlot, *s)
	if err != nil {
		return agentsvc.SettledAction{}, err
	}
	cp := execProfile.Clone()

	unifiedDiff, recentCmds, touchedFiles := m.collectWorkspaceContext(s.ID, outcome, nil, nil)
	execInstruction := "Execute the approved <plan> attached below."
	if strings.TrimSpace(handoffBrief) != "" {
		execInstruction = strings.TrimSpace(handoffBrief)
		recentCmds = nil
	}
	handoff := agentsvc.BuildHandoffBundle(
		"plan_to_exec",
		execInstruction,
		unifiedDiff,
		recentCmds,
		touchedFiles,
		queuedDelta,
	)

	ev := agentproto.SchedulerEventMeta{
		Module:       ModuleID,
		EventKind:    EventKindPhaseHandoff,
		ReasonCode:   "plan_to_execute",
		FromPhase:    fromPhase,
		ToPhase:      PhaseExecute,
		FromSlot:     plannerSlot,
		ToSlot:       execSlot,
		Title:        "Handoff to executor",
		Detail:       extractPlanHeadline(planText),
		TargetTurnID: outcome.TurnID,
		CreatedAtMs:  m.now().UnixMilli(),
	}
	if m.host != nil {
		m.host.EmitSchedulerEvent(s.ID, ev)
	}

	goalActive := hasActiveGoal(s)
	nextPrompt := "Execute the approved plan and verify your changes."
	if goalActive {
		nextPrompt = "Execute the approved plan, verify your changes, and hand back via orc_enter_plan_mode when complete."
	}

	return agentsvc.SettledAction{
		Kind:            agentsvc.SettledContinueTurn,
		Tier:            agentsvc.TierIntraTurnPhase,
		NextPrompt:      nextPrompt,
		ProfileOverride: &cp,
		Handoff:         &handoff,
		TimelineEvent:   &ev,
	}, nil
}

func (m *Module) transitionToPlanReview(s *agentproto.Session, reason, handoffBrief string, handbackReason SoftGateReason, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	displayDetail := summarizeText(reason, 200)
	if isInternalOrchestratorMarkerText(displayDetail) {
		displayDetail = ""
	}
	return m.transitionToPlanReviewWithDisplay(s, reason, displayDetail, handoffBrief, handbackReason, outcome)
}

func (m *Module) transitionToPlanReviewWithDisplay(s *agentproto.Session, reason, displayDetail, handoffBrief string, handbackReason SoftGateReason, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	orc := s.Schedulers.Orchestrator
	plannerSlot := slotOrDefault(orc.PlannerSlot, agentproto.ProfileSlotPlanner)
	execSlot := slotOrDefault(orc.ExecutorSlot, agentproto.ProfileSlotExecutor)

	orc.Phase = PhasePlanReview
	orc.InvocationsSinceHandoff = 0
	orc.ConsecutiveCmdFailures = 0

	if m.host != nil {
		_, err := m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Orchestrator != nil && cur.Schedulers.Orchestrator.Enabled {
				cur.Schedulers.Orchestrator.Phase = PhasePlanReview
				cur.Schedulers.Orchestrator.InvocationsSinceHandoff = 0
				cur.Schedulers.Orchestrator.ConsecutiveCmdFailures = 0
			}
		})
		if err != nil {
			return agentsvc.SettledAction{}, err
		}
	}

	m.mu.Lock()
	st := m.runtimeLocked(s.ID)
	queuedDelta := slices.Clone(st.userQueuedDelta)
	localCmds := slices.Clone(st.recentCommands)
	localTouched := slices.Clone(st.touchedFiles)
	st.userQueuedDelta = nil
	st.recentCommands = nil
	st.touchedFiles = nil
	st.resetForPhaseTransition()
	st.lastHandbackReason = handbackReason
	m.mu.Unlock()

	if gw := m.gateway(); gw != nil {
		gw.ClearToolGate(s.ID)
		gw.NotifyToolsChanged(s.ID)
	}

	plannerProfile, err := m.resolveProfile(plannerSlot, *s)
	if err != nil {
		return agentsvc.SettledAction{}, err
	}
	cp := plannerProfile.Clone()

	unifiedDiff, recentCmds, touchedFiles := m.collectWorkspaceContext(s.ID, outcome, localCmds, localTouched)
	reviewInstruction := reason
	if strings.TrimSpace(handoffBrief) != "" {
		reviewInstruction = strings.TrimSpace(reason) + "\n\n" + strings.TrimSpace(handoffBrief)
		recentCmds = nil
	}
	handoff := agentsvc.BuildHandoffBundle(
		"exec_to_review",
		reviewInstruction,
		unifiedDiff,
		recentCmds,
		touchedFiles,
		queuedDelta,
	)

	ev := agentproto.SchedulerEventMeta{
		Module:       ModuleID,
		EventKind:    EventKindPhaseHandoff,
		ReasonCode:   "execute_to_review",
		FromPhase:    PhaseExecute,
		ToPhase:      PhasePlanReview,
		FromSlot:     execSlot,
		ToSlot:       plannerSlot,
		Title:        "Handoff to planner review",
		Detail:       strings.TrimSpace(displayDetail),
		TargetTurnID: outcome.TurnID,
		CreatedAtMs:  m.now().UnixMilli(),
	}
	if m.host != nil {
		m.host.EmitSchedulerEvent(s.ID, ev)
	}

	crossAgent := m.isCrossAgentSlotPair(*s, orc)
	reviewCtx := buildPlanReviewPrompt(reason, queuedDelta, handbackReason, crossAgent)
	reviewTrigger := "[plan review] Review the executor report."
	if len(queuedDelta) > 0 {
		var b strings.Builder
		b.WriteString("[plan review] User message(s) received during execution:")
		for _, msg := range queuedDelta {
			fmt.Fprintf(&b, "\n- %s", msg)
		}
		reviewTrigger = b.String()
	}
	return agentsvc.SettledAction{
		Kind:            agentsvc.SettledContinueTurn,
		Tier:            agentsvc.TierIntraTurnPhase,
		NextPrompt:      reviewTrigger,
		ProfileOverride: &cp,
		Handoff:         &handoff,
		UserTurnContext: []string{reviewCtx},
		TimelineEvent:   &ev,
	}, nil
}

func (m *Module) engageSoftGate(sessionID string, reason SoftGateReason, notice, eventTitle, turnID string) {
	m.mu.Lock()
	st := m.runtimeLocked(sessionID)
	wasGated := st.softGateActive
	if st.softGateActive && st.softGateReason == SoftGateTwoFailures && reason != SoftGateTwoFailures {
		// Preserve higher-priority 2-failure mandatory handback reason and notice;
		// optionally append user interjection context without downgrading softGateReason.
		if reason == SoftGateUserInterjection && strings.TrimSpace(notice) != "" && !strings.Contains(st.softGateNotice, notice) {
			st.softGateNotice = st.softGateNotice + "\n" + notice
		}
	} else {
		st.softGateActive = true
		st.softGateReason = reason
		st.softGateNotice = notice
	}
	m.mu.Unlock()

	if !wasGated {
		if gw := m.gateway(); gw != nil {
			gw.GateToolsUntil(sessionID, []string{ToolEnterPlanMode})
			gw.NotifyToolsChanged(sessionID)
		}
		if m.host != nil {
			reasonCode := "review_cadence"
			switch reason {
			case SoftGateForceReview:
				reasonCode = "manual_review"
			case SoftGateUserInterjection:
				reasonCode = "user_interjection"
			case SoftGateTwoFailures:
				reasonCode = "two_failures"
			}
			m.host.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
				Module:       ModuleID,
				EventKind:    EventKindSoftGate,
				ReasonCode:   reasonCode,
				FromPhase:    PhaseExecute,
				Title:        eventTitle,
				TargetTurnID: turnID,
				CreatedAtMs:  m.now().UnixMilli(),
			})
		}
	}
}

func (m *Module) resolveProfile(slot string, sess agentproto.Session) (agentproto.ExecutionProfile, error) {
	if m.host != nil {
		return m.host.ResolveProfile(slot, sess, nil)
	}
	reg := agentsvc.NewProfileRegistry()
	return reg.Resolve(slot, sess, nil)
}

func (m *Module) collectWorkspaceContext(
	sessionID string,
	outcome agentsvc.TurnOutcome,
	localCmds []agentproto.CommandSummary,
	localTouched []string,
) (unifiedDiff string, recentCmds []agentproto.CommandSummary, touchedFiles []string) {
	unifiedDiff = outcome.UnifiedDiff
	recentCmds = slices.Clone(outcome.RecentCommands)
	touchedFiles = slices.Clone(outcome.TouchedFiles)

	if m.host != nil {
		hostDiff, hostCmds, hostTouched := m.host.SessionDiffAndCommands(sessionID)
		if unifiedDiff == "" {
			unifiedDiff = hostDiff
		}
		if len(recentCmds) == 0 && len(hostCmds) > 0 {
			recentCmds = slices.Clone(hostCmds)
		}
		for _, p := range hostTouched {
			clean := strings.TrimSpace(p)
			if clean != "" && !slices.Contains(touchedFiles, clean) {
				touchedFiles = append(touchedFiles, clean)
			}
		}
	}
	if len(recentCmds) == 0 && len(localCmds) > 0 {
		recentCmds = slices.Clone(localCmds)
	}
	for _, p := range localTouched {
		clean := strings.TrimSpace(p)
		if clean != "" && !slices.Contains(touchedFiles, clean) {
			touchedFiles = append(touchedFiles, clean)
		}
	}
	return unifiedDiff, recentCmds, touchedFiles
}

func isCoordinatorPassthrough(s *agentproto.Session) bool {
	return s != nil && s.Schedulers.Swarm != nil && s.Schedulers.Swarm.CoordinatorPassthrough
}

func isOrchestratorActive(s *agentproto.Session) bool {
	if s == nil || s.Schedulers.Orchestrator == nil || !s.Schedulers.Orchestrator.Enabled {
		return false
	}
	return !isCoordinatorPassthrough(s)
}

func normalizePhase(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PhaseExecute:
		return PhaseExecute
	case PhasePlanReview:
		return PhasePlanReview
	default:
		return PhasePlan
	}
}

func slotOrDefault(slot, fallback string) string {
	trimmed := strings.TrimSpace(slot)
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

func isCountedExecutionStep(kind agentsvc.StepKind) bool {
	switch kind {
	case agentsvc.StepKindToolCall, agentsvc.StepKindCommand, agentsvc.StepKindFileChange:
		return true
	default:
		return false
	}
}

func normalizeCommand(cmd string) string {
	fields := strings.Fields(strings.TrimSpace(cmd))
	return strings.Join(fields, " ")
}

// isReadOnlyNonMatchProbeCommand reports whether the effective tail command of a shell invocation
// uses exit code 1 to signal a normal non-match/difference rather than a fatal error (e.g. rg, grep, diff, cmp).
func isReadOnlyNonMatchProbeCommand(normCmd string) bool {
	if normCmd == "" {
		return false
	}
	// Take the last pipeline / chain segment (after |, &&, ||, ;) because its exit code dominates.
	seg := normCmd
	for _, sep := range []string{"|", "&&", "||", ";"} {
		if idx := strings.LastIndex(seg, sep); idx >= 0 {
			seg = seg[idx+len(sep):]
		}
	}
	fields := strings.Fields(strings.TrimSpace(seg))
	for _, tok := range fields {
		// Skip leading env assignments (FOO=bar) or env/command wrappers.
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") {
			continue
		}
		base := tok
		if slash := strings.LastIndex(base, "/"); slash >= 0 {
			base = base[slash+1:]
		}
		if base == "env" || base == "command" {
			continue
		}
		switch base {
		case "rg", "grep", "egrep", "fgrep", "diff", "cmp":
			return true
		default:
			return false
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func appendCommandSummary(list []agentproto.CommandSummary, cmd agentproto.CommandSummary) []agentproto.CommandSummary {
	list = append(list, cmd)
	if len(list) > maxLocalRecentCommands {
		list = slices.Clone(list[len(list)-maxLocalRecentCommands:])
	}
	return list
}

func extractPlanText(payload json.RawMessage, fallback string) string {
	if len(payload) > 0 {
		var args ExitPlanModeArgs
		if err := json.Unmarshal(payload, &args); err == nil {
			if p := strings.TrimSpace(args.Plan); p != "" {
				return p
			}
		}
	}
	return strings.TrimSpace(fallback)
}

func extractReasonText(payload json.RawMessage, fallback string) string {
	if len(payload) > 0 {
		var args EnterPlanModeArgs
		if err := json.Unmarshal(payload, &args); err == nil {
			if r := strings.TrimSpace(args.Reason); r != "" {
				return r
			}
		}
	}
	return strings.TrimSpace(fallback)
}

func extractPlanHeadline(planText string) string {
	for _, line := range strings.Split(strings.TrimSpace(planText), "\n") {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*-0123456789. "))
		if clean != "" {
			return summarizeText(clean, 140)
		}
	}
	return ""
}

func isInternalOrchestratorMarkerText(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	return strings.Contains(lower, "[plan review due]") ||
		strings.Contains(lower, "reached review cadence") ||
		strings.Contains(lower, "orc_enter_plan_mode") ||
		strings.Contains(lower, "orc_exit_plan_mode") ||
		lower == "execution review requested"
}

func summarizeText(s string, maxBytes int) string {
	clean := strings.TrimSpace(s)
	if maxBytes <= 0 || len(clean) <= maxBytes {
		return clean
	}
	idx := maxBytes
	for idx > 0 && !utf8.RuneStart(clean[idx]) {
		idx--
	}
	return strings.TrimSpace(clean[:idx]) + "..."
}

func extractHandoffText(payload json.RawMessage, fallback string) string {
	if len(payload) > 0 {
		var args struct {
			Handoff string `json:"handoff"`
		}
		if json.Unmarshal(payload, &args) == nil && strings.TrimSpace(args.Handoff) != "" {
			return strings.TrimSpace(args.Handoff)
		}
	}
	return strings.TrimSpace(fallback)
}

func (m *Module) isCodexExecutorProfile(s agentproto.Session, orc *agentproto.OrchestratorState) bool {
	if orc != nil {
		execSlot := slotOrDefault(orc.ExecutorSlot, agentproto.ProfileSlotExecutor)
		if execProf, err := m.resolveProfile(execSlot, s); err == nil {
			if drv := strings.ToLower(strings.TrimSpace(execProf.Driver)); drv != "" {
				return drv == agentproto.DriverCodex
			}
		}
	}
	return s.EffectiveEngine() == agentproto.EngineCodex
}

func (m *Module) isCrossAgentSlotPair(s agentproto.Session, orc *agentproto.OrchestratorState) bool {
	if orc == nil {
		return false
	}
	plannerSlot := slotOrDefault(orc.PlannerSlot, agentproto.ProfileSlotPlanner)
	execSlot := slotOrDefault(orc.ExecutorSlot, agentproto.ProfileSlotExecutor)
	plannerProf, err1 := m.resolveProfile(plannerSlot, s)
	execProf, err2 := m.resolveProfile(execSlot, s)
	if err1 != nil || err2 != nil {
		return false
	}
	return !agentsvc.SameProfileVendor(plannerProf, execProf)
}

func formatPlannerInitialContextForSession(crossAgent bool) string {
	var b strings.Builder
	b.WriteString("<orchestrator_role phase=\"plan\">\n")
	b.WriteString("Plan mode is on: this turn runs on the planner (read-only). Editing tools are refused until orc_exit_plan_mode is called.\n")
	b.WriteString("- If the user asks a question, raises a design concern, or wants to discuss options before changing code, answer directly and stop without calling orc_exit_plan_mode. This overrides any default instruction to keep going until a prior task is complete.\n")
	b.WriteString("- For a clear, well-scoped task ready to implement, write a concise plan and call orc_exit_plan_mode({plan}) to hand off execution to the executor.\n")
	b.WriteString("- For a complex task, inspect read-only first, align on the design, and call orc_exit_plan_mode({plan}) when ready to implement. Do not carry out the plan yourself; that is the executor's job.\n")
	if crossAgent {
		b.WriteString("- Cross-agent handoff is active (executor runs in a separate agent session with no shared conversation memory): populate `handoff` in orc_exit_plan_mode({plan, handoff}) with a concise 10-20 line structured brief (Goal, Key Decisions & Constraints, Target Files & Key Symbols, Verification Commands, Risks) so the executor starts immediately without re-reading the codebase.\n")
	}
	b.WriteString("</orchestrator_role>")
	return b.String()
}

func formatPlannerReviewContextForSession(crossAgent bool, handbackReason SoftGateReason) string {
	var b strings.Builder
	b.WriteString("<orchestrator_role phase=\"plan_review\">\n")
	b.WriteString("[plan review] Plan mode is on: this turn runs on the planner (read-only). Editing tools are refused until orc_exit_plan_mode is called.\n")
	if crossAgent {
		b.WriteString("Review the execution so far against the plan using the attached handoff bundle (unified diff, recent command outputs, and any user follow-ups); read files or run read-only observing commands if you need to check.\n")
	} else {
		b.WriteString("Review the execution so far against the plan (and against the user's new message, if there is one): read files or run read-only observing commands if you need to check.\n")
	}
	if handbackReason == SoftGateUserInterjection {
		b.WriteString("This handback was triggered because the user sent a message mid-execution. Prioritize conversing with the user:\n")
		b.WriteString("- User asked a question, challenged a design choice, requested an explanation, or did NOT explicitly ask to resume execution right away: answer the user directly and STOP without calling orc_exit_plan_mode so the user can reply and continue discussing with you. Even if the prior plan is incomplete, stopping for user dialogue takes priority over any default instruction not to stop early.\n")
		b.WriteString("- User explicitly instructed concrete changes and asked to continue implementing now: hand back with orc_exit_plan_mode({plan}) containing the updated remaining steps (including anything to undo).\n")
		b.WriteString("- The task is complete and verified (call goal_complete if an active goal is verified), or the user asked to stop: report to the user and stop.\n")
	} else {
		b.WriteString("Then do exactly one of:\n")
		b.WriteString("- Execution is on track and no user decision is needed: hand back with orc_exit_plan_mode({plan}) and the remaining steps (it can be short), noting what is already done so the executor picks up where it left off.\n")
		b.WriteString("- Execution has drifted or the plan was wrong: hand back with orc_exit_plan_mode({plan}) and a revised plan that says what to undo, what to do instead, and how to verify it.\n")
		b.WriteString("- The user sent a question/discussion topic, a product/design decision needs user confirmation, the task is complete and verified (calling goal_complete if an active goal is verified), or the user asked to stop: reply directly to the user and STOP without calling orc_exit_plan_mode.\n")
	}
	b.WriteString("Do not carry out the plan yourself; that is the executor's job.\n")
	if crossAgent {
		b.WriteString("If starting a next execution wave, populate `handoff` in orc_exit_plan_mode({plan, handoff}) with a concise 10-20 line working-set brief for the separate executor agent.\n")
	}
	b.WriteString("</orchestrator_role>")
	return b.String()
}

func hasActiveGoal(s *agentproto.Session) bool {
	return s != nil && s.Schedulers.Goal != nil && strings.EqualFold(strings.TrimSpace(s.Schedulers.Goal.Status), "active")
}

func formatExecutorPlanContextForSession(activePlan string, goalActive, crossAgent bool) string {
	var b strings.Builder
	b.WriteString("Plan mode is off: this turn runs on the executor. Carry out the plan below now, without re-planning it. Hand back with orc_enter_plan_mode as soon as a step fails twice, the plan assumed something that is not so, or you would have to decide something the plan did not — do not improvise past the plan.\n")
	b.WriteString("<plan>\n")
	b.WriteString(strings.TrimSpace(activePlan))
	b.WriteString("\n</plan>\n")
	b.WriteString(PlanNonEscalationNotice)
	b.WriteString("\n\nExecution discipline:\n")
	b.WriteString("- Batch related file edits first, then run targeted package builds/tests; reuse passing results on unchanged packages instead of re-running full-repo builds after each edit.\n")
	b.WriteString("- Two-failure rule: on the 1st failure of a verification command, diagnose and attempt one fix. On a 2nd consecutive failure of the same command, do NOT attempt a 3rd fix—call orc_enter_plan_mode({reason}) immediately.\n")
	if goalActive {
		b.WriteString("- An outer Goal is active: when work is finished, blocked, or [plan review due] is active, report completed steps, checks run, and remaining work, then call orc_enter_plan_mode({reason}) so planner can verify and call goal_complete.")
	} else {
		b.WriteString("- Only call orc_enter_plan_mode({reason}) if blocked, if the plan needs architectural revision, or if [plan review due] is active. When all planned changes and targeted checks pass cleanly, conclude directly without calling orc_enter_plan_mode.")
	}
	if crossAgent {
		b.WriteString("\n- Cross-agent handoff is active (planner runs in a separate agent session with no shared conversation memory): whenever calling orc_enter_plan_mode({reason, handoff}), populate `handoff` with a concise 10-20 line structured brief (Goal, Completed Changes, Modified Files & Key Functions, Verification Results, Remaining Blockers & Exact Next Step).")
	}
	return b.String()
}

func buildPlanReviewPrompt(reason string, userQueuedDelta []string, handbackReason SoftGateReason, crossAgent bool) string {
	var b strings.Builder
	b.WriteString("[plan review] The executor handed back with the report below")
	switch handbackReason {
	case SoftGateUserInterjection:
		b.WriteString(" because the user sent a message while it was working.")
	case SoftGateTwoFailures:
		b.WriteString(" because a verification command failed twice consecutively.")
	case SoftGateCadence:
		b.WriteString(" because a scheduled cadence review came due.")
	case SoftGateForceReview:
		b.WriteString(" because the user requested a planner review.")
	default:
		b.WriteString(" because it needed a decision or review.")
	}
	b.WriteString("\n\nReport from the executor:\n<report>\n")
	b.WriteString(strings.TrimSpace(reason))
	b.WriteString("\n</report>")
	if len(userQueuedDelta) > 0 {
		b.WriteString("\n\nUser message(s) received during execution:")
		for _, msg := range userQueuedDelta {
			fmt.Fprintf(&b, "\n- %s", msg)
		}
	}
	if handbackReason == SoftGateUserInterjection {
		b.WriteString("\n\nAddress the user's message directly. If the user is asking a question, discussing design, or has not explicitly asked to resume implementation now, reply directly and STOP without calling orc_exit_plan_mode so the user can continue talking with you. Only call orc_exit_plan_mode({plan}) if the user explicitly asked to continue implementing immediately.")
	} else if crossAgent {
		b.WriteString("\n\nReview the attached handoff bundle and report, then either hand back with orc_exit_plan_mode({plan}) (remaining steps or revised plan with what to undo) or reply directly to the user and stop.")
	} else {
		b.WriteString("\n\nReview the report (read files or run read-only observing commands if needed), then either hand back with orc_exit_plan_mode({plan}) (remaining steps or revised plan with what to undo) or reply directly to the user and stop.")
	}
	return b.String()
}
