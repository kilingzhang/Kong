//go:build !ios && !android

package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

// OnStepObserved accumulates token usage into GoalState.UsedTokens.
func (m *Module) OnStepObserved(ctx context.Context, s *agentproto.Session, step agentsvc.StepEvent) error {
	_ = ctx
	if s == nil || s.Schedulers.Goal == nil || !isRootSession(s) {
		return nil
	}
	if s.Schedulers.Goal.Status != StatusActive {
		return nil
	}

	var delta int64
	m.mu.Lock()
	st := m.trackerLocked(s.ID)
	if step.TurnID != "" && st.activeTurnID != step.TurnID {
		st.activeTurnID = step.TurnID
		st.turnTokensAccounted = 0
		st.turnMaxTotalTokens = 0
	}
	switch {
	case step.TokensDelta > 0:
		delta = step.TokensDelta
		st.turnTokensAccounted += delta
		if st.turnTokensAccounted > st.turnMaxTotalTokens {
			st.turnMaxTotalTokens = st.turnTokensAccounted
		}
		if step.TotalTokens > st.turnMaxTotalTokens {
			st.turnMaxTotalTokens = step.TotalTokens
		}
	case step.TotalTokens > 0:
		baseline := st.turnMaxTotalTokens
		if st.turnTokensAccounted > baseline {
			baseline = st.turnTokensAccounted
		}
		if step.TotalTokens > baseline {
			delta = step.TotalTokens - baseline
			st.turnMaxTotalTokens = step.TotalTokens
			st.turnTokensAccounted += delta
		}
	}
	m.mu.Unlock()

	if delta <= 0 {
		return nil
	}

	now := m.now()
	s.Schedulers.Goal.UsedTokens += delta
	s.Schedulers.Goal.UpdatedAt = now.Unix()
	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Goal != nil && cur.Schedulers.Goal.Status == StatusActive {
				cur.Schedulers.Goal.UsedTokens += delta
				cur.Schedulers.Goal.UpdatedAt = now.Unix()
			}
		})
	}
	return nil
}

// OnTurnSettled implements P3 Goal Guard [32]:
//   - Runs ONLY on root sessions with Goal.Status == "active" and !outcome.GoalCompleted.
//   - Defers cleanly (SettledDeferredToSwarm) while Swarm has pending work so Coordinator sleeps at zero token cost.
//   - Routes into Orchestrator plan_review (planner profile) when Orchestrator is active (and not in CoordinatorPassthrough).
//   - Emits a concise continuation turn with monotonic (goal, stateSeq) watermark so identical turn states never loop endlessly.
func (m *Module) OnTurnSettled(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	_ = ctx
	if s == nil || s.Schedulers.Goal == nil || !isRootSession(s) {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}
	now := m.now()
	completedInTurn := outcome.GoalCompleted || strings.TrimSpace(outcome.ControlSignal) == ToolGoalComplete

	// Re-check persisted state in host in case goal_complete or pause/clear updated it mid-turn.
	if m.host != nil {
		if latest, _, ok := m.host.FindSession(s.ID); ok {
			if latest.Schedulers.Goal == nil {
				s.Schedulers.Goal = nil
				return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
			}
			// Sync token/turn/time counters from store if newer.
			if latest.Schedulers.Goal.UsedTokens > s.Schedulers.Goal.UsedTokens {
				s.Schedulers.Goal.UsedTokens = latest.Schedulers.Goal.UsedTokens
			}
			if latest.Schedulers.Goal.UsedTurns > s.Schedulers.Goal.UsedTurns {
				s.Schedulers.Goal.UsedTurns = latest.Schedulers.Goal.UsedTurns
			}
			if latest.Schedulers.Goal.TimeUsedSeconds > s.Schedulers.Goal.TimeUsedSeconds {
				s.Schedulers.Goal.TimeUsedSeconds = latest.Schedulers.Goal.TimeUsedSeconds
			}
			s.Schedulers.Goal.Status = latest.Schedulers.Goal.Status
		}
	}

	if completedInTurn || s.Schedulers.Goal.Status == StatusCompleted {
		// Record the finishing turn's elapsed duration & token usage onto the completed Goal
		// so the sticky Goal card reflects accurate total runtime even on single-turn completions.
		if completedInTurn {
			m.reconcileTurnOutcomeUsage(s, outcome, now)
		}
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}
	if s.Schedulers.Goal.Status != StatusActive {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	// Account any turn-level tokens or elapsed duration not yet recorded via OnStepObserved.
	m.reconcileTurnOutcomeUsage(s, outcome, now)

	// Never fight explicit user interrupts.
	if strings.EqualFold(strings.TrimSpace(outcome.Status), "interrupted") {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	// Pause cleanly if a turn failed without P1 failover recovery, except for non-rate-limit
	// transient faults (such as inactivity timeout cancellation) which keep the Goal active
	// and automatically continue up to MaxConsecutiveTransientFailures times in a row.
	transientFailureReason := ""
	if strings.EqualFold(strings.TrimSpace(outcome.Status), "failed") {
		reason := strings.TrimSpace(outcome.ErrorText)
		if reason == "" {
			reason = "turn failed"
		}
		if outcome.IsRateLimited {
			ev := m.pauseForReason(s, StatusUsageLimited, "Goal paused: usage limit reached", reason, now)
			return agentsvc.SettledAction{
				Kind:          agentsvc.SettledLetRest,
				Tier:          agentsvc.TierStopGuard,
				GuardPriority: agentsvc.GuardPriorityGoal,
				TimelineEvent: &ev,
			}, nil
		}
		if outcome.IsTransientFault {
			failures := m.recordTransientFailure(s.ID, outcome.TurnID)
			if failures <= MaxConsecutiveTransientFailures {
				transientFailureReason = reason
			} else {
				detail := fmt.Sprintf("%s (after %d consecutive transient failures)", reason, MaxConsecutiveTransientFailures)
				ev := m.pauseForReason(s, StatusPaused, "Goal paused: turn failed", detail, now)
				return agentsvc.SettledAction{
					Kind:          agentsvc.SettledLetRest,
					Tier:          agentsvc.TierStopGuard,
					GuardPriority: agentsvc.GuardPriorityGoal,
					TimelineEvent: &ev,
				}, nil
			}
		} else {
			ev := m.pauseForReason(s, StatusPaused, "Goal paused: turn failed", reason, now)
			return agentsvc.SettledAction{
				Kind:          agentsvc.SettledLetRest,
				Tier:          agentsvc.TierStopGuard,
				GuardPriority: agentsvc.GuardPriorityGoal,
				TimelineEvent: &ev,
			}, nil
		}
	} else {
		m.resetTransientFailures(s.ID)
	}

	// Re-check budgets after turn settlement to avoid starting a turn that would immediately abort.
	if reason := budgetExceededReason(s.Schedulers.Goal, now); reason != "" {
		ev := m.pauseForReason(s, StatusBudgetLimited, "Goal paused: budget exceeded", reason, now)
		return agentsvc.SettledAction{
			Kind:          agentsvc.SettledLetRest,
			Tier:          agentsvc.TierStopGuard,
			GuardPriority: agentsvc.GuardPriorityGoal,
			TimelineEvent: &ev,
		}, nil
	}

	// If Swarm, a room the session is in, or a delegated wake watcher still has
	// pending work, yield at zero token cost and mark ResumeOnWake so the Goal
	// automatically resumes if interrupted (#43504).
	inSwarm := s.Schedulers.Swarm != nil && strings.TrimSpace(s.Schedulers.Swarm.SwarmID) != ""
	inRoom := s.Schedulers.Room != nil && strings.TrimSpace(s.Schedulers.Room.RoomID) != ""
	if outcome.DelegatedWakePending || ((inSwarm || inRoom) && (outcome.SwarmHasPending || (m.inspector() != nil && m.inspector().HasPendingWork(s)))) {
		if m.host != nil && s.Schedulers.Goal != nil && !s.Schedulers.Goal.ResumeOnWake {
			s.Schedulers.Goal.ResumeOnWake = true
			_, _ = m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
				if cur.Schedulers.Goal != nil {
					cur.Schedulers.Goal.ResumeOnWake = true
					cur.Schedulers.Goal.UpdatedAt = now.Unix()
				}
			})
		}
		return agentsvc.SettledAction{
			Kind:          agentsvc.SettledDeferredToSwarm,
			Tier:          agentsvc.TierStopGuard,
			GuardPriority: agentsvc.GuardPriorityGoal,
		}, nil
	}

	// Enforce (goal, stateSeq) idempotency watermark so identical turn state cannot loop endlessly.
	var fingerprint string
	if tid := strings.TrimSpace(outcome.TurnID); tid != "" {
		fingerprint = fmt.Sprintf("turn=%s|used_turns=%d", tid, s.Schedulers.Goal.UsedTurns)
	} else {
		fingerprint = fmt.Sprintf("used_turns=%d|used_tokens=%d", s.Schedulers.Goal.UsedTurns, s.Schedulers.Goal.UsedTokens)
	}
	stateSeq, duplicate := m.claimWatermark(s.ID, fingerprint)
	if duplicate {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	// When Orchestrator is active (and not in Swarm CoordinatorPassthrough), route into plan_review (planner profile)
	// so Planner audits diffs/tests and calls goal_complete or starts the next plan wave.
	// Skip routing an incomplete transient failure into plan_review so the current phase retries cleanly.
	orcActive := s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled
	coordPassthrough := s.Schedulers.Swarm != nil && s.Schedulers.Swarm.CoordinatorPassthrough
	if orcActive && !coordPassthrough && transientFailureReason == "" {
		return m.routeToOrchestratorReview(s, outcome, stateSeq, now)
	}

	nextPrompt := buildGoalContinuePrompt(s.Schedulers.Goal, now)
	if transientFailureReason != "" {
		nextPrompt = buildGoalTransientRetryPrompt(s.Schedulers.Goal, transientFailureReason, now)
	}
	return agentsvc.SettledAction{
		Kind:          agentsvc.SettledContinueTurn,
		Tier:          agentsvc.TierStopGuard,
		GuardPriority: agentsvc.GuardPriorityGoal,
		GuardKey:      GuardKeyGoal,
		StateSeq:      stateSeq,
		NextPrompt:    nextPrompt,
	}, nil
}

// HandleGoalComplete validates and executes the goal_complete({summary, evidence}) control tool.
func (m *Module) HandleGoalComplete(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	_ = ctx
	if m.host == nil {
		return nil, errors.New("scheduler host is nil")
	}

	var args CompleteArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToolArgs, err)
	}
	summary := strings.TrimSpace(args.Summary)
	evidence := strings.TrimSpace(args.Evidence)
	if summary == "" {
		return nil, fmt.Errorf("%w: summary must be non-empty", ErrInvalidToolArgs)
	}
	if evidence == "" {
		return nil, fmt.Errorf("%w: evidence must be non-empty", ErrInvalidToolArgs)
	}

	now := m.now()
	var (
		deniedErr error
		result    CompleteResult
	)
	_, err := m.host.UpdateSession(callerSessionID, func(s *agentproto.Session) {
		if !isRootSession(s) {
			deniedErr = fmt.Errorf("%w: goal_complete may only be called by the root session", ErrCapabilityDenied)
			return
		}
		if s.Schedulers.Goal == nil || s.Schedulers.Goal.Status != StatusActive {
			deniedErr = fmt.Errorf("%w: session does not have an active goal", ErrCapabilityDenied)
			return
		}
		if isOrchestratorExecuting(s) {
			deniedErr = fmt.Errorf("%w: goal_complete cannot be called during orchestrator execute phase; hand back to planner via plan_enter", ErrCapabilityDenied)
			return
		}
		s.Schedulers.Goal.Status = StatusCompleted
		s.Schedulers.Goal.UpdatedAt = now.Unix()
		result = CompleteResult{
			Status:      StatusCompleted,
			Objective:   s.Schedulers.Goal.Objective,
			Summary:     summary,
			Evidence:    evidence,
			UsedTurns:   s.Schedulers.Goal.UsedTurns,
			UsedTokens:  s.Schedulers.Goal.UsedTokens,
			CompletedAt: now.Unix(),
		}
	})
	if err != nil {
		return nil, err
	}
	if deniedErr != nil {
		return nil, deniedErr
	}

	m.ResetSessionWatermarks(callerSessionID)
	if gw := m.gateway(); gw != nil {
		gw.NotifyToolsChanged(callerSessionID)
	}
	if latest, _, ok := m.host.FindSession(callerSessionID); ok {
		m.emitGoalState(callerSessionID, latest.Schedulers.Goal)
	}
	m.host.EmitSchedulerEvent(callerSessionID, agentproto.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   EventKindGoalCompleted,
		Title:       "Goal completed",
		Detail:      fmt.Sprintf("Summary: %s\nEvidence: %s", summary, evidence),
		CreatedAtMs: now.UnixMilli(),
	})

	payload, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func (m *Module) reconcileTurnOutcomeUsage(s *agentproto.Session, outcome agentsvc.TurnOutcome, now time.Time) {
	tid := strings.TrimSpace(outcome.TurnID)
	reconcileKey := fmt.Sprintf("used_turns=%d", s.Schedulers.Goal.UsedTurns)
	if tid != "" {
		reconcileKey = "turn=" + tid
	}

	var (
		extraTokens int64
		extraSecs   int64
	)
	m.mu.Lock()
	st := m.trackerLocked(s.ID)
	if st.lastReconciledKey == reconcileKey {
		m.mu.Unlock()
		return
	}
	if tid != "" && st.activeTurnID != tid {
		st.activeTurnID = tid
		st.turnTokensAccounted = 0
		st.turnMaxTotalTokens = 0
	}
	if outcome.TokensUsed > st.turnTokensAccounted {
		extraTokens = outcome.TokensUsed - st.turnTokensAccounted
		st.turnTokensAccounted = outcome.TokensUsed
		if outcome.TokensUsed > st.turnMaxTotalTokens {
			st.turnMaxTotalTokens = outcome.TokensUsed
		}
	}
	st.lastReconciledKey = reconcileKey
	extraSecs = outcome.DurationMs / 1000
	m.mu.Unlock()

	if extraTokens <= 0 && extraSecs <= 0 {
		return
	}
	if extraTokens > 0 {
		s.Schedulers.Goal.UsedTokens += extraTokens
	}
	if extraSecs > 0 {
		s.Schedulers.Goal.TimeUsedSeconds += extraSecs
	}
	s.Schedulers.Goal.UpdatedAt = now.Unix()
	if m.host != nil {
		if updated, err := m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Goal != nil && (cur.Schedulers.Goal.Status == StatusActive || cur.Schedulers.Goal.Status == StatusCompleted) {
				if extraTokens > 0 {
					cur.Schedulers.Goal.UsedTokens += extraTokens
				}
				if extraSecs > 0 {
					cur.Schedulers.Goal.TimeUsedSeconds += extraSecs
				}
				cur.Schedulers.Goal.UpdatedAt = now.Unix()
			}
		}); err == nil {
			m.emitGoalState(s.ID, updated.Schedulers.Goal)
		}
	}
}

func (m *Module) pauseForReason(s *agentproto.Session, targetStatus, title, reason string, now time.Time) agentproto.SchedulerEventMeta {
	if strings.TrimSpace(targetStatus) == "" {
		targetStatus = StatusPaused
	}
	s.Schedulers.Goal.Status = targetStatus
	s.Schedulers.Goal.UpdatedAt = now.Unix()
	if m.host != nil {
		if updated, err := m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Goal != nil {
				cur.Schedulers.Goal.Status = targetStatus
				cur.Schedulers.Goal.UpdatedAt = now.Unix()
			}
		}); err == nil {
			m.emitGoalState(s.ID, updated.Schedulers.Goal)
		}
	}
	if gw := m.gateway(); gw != nil {
		gw.NotifyToolsChanged(s.ID)
	}
	ev := agentproto.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   EventKindGoalPaused,
		Title:       title,
		Detail:      reason,
		CreatedAtMs: now.UnixMilli(),
	}
	if m.host != nil {
		m.host.EmitSchedulerEvent(s.ID, ev)
	}
	return ev
}

func (m *Module) claimWatermark(sessionID, fingerprint string) (seq int64, duplicate bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.trackerLocked(sessionID)
	if st.hasEmitted && st.lastFingerprint == fingerprint {
		return st.stateSeq, true
	}
	st.stateSeq++
	st.lastFingerprint = fingerprint
	st.hasEmitted = true
	return st.stateSeq, false
}

func (m *Module) recordTransientFailure(sessionID, turnID string) int {
	tid := strings.TrimSpace(turnID)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.trackerLocked(sessionID)
	if tid == "" || st.lastTransientFaultTurnID != tid {
		st.consecutiveTransientFailures++
		st.lastTransientFaultTurnID = tid
	}
	return st.consecutiveTransientFailures
}

func (m *Module) resetTransientFailures(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.sessions[sessionID]; ok {
		st.consecutiveTransientFailures = 0
		st.lastTransientFaultTurnID = ""
	}
}

func (m *Module) routeToOrchestratorReview(s *agentproto.Session, outcome agentsvc.TurnOutcome, stateSeq int64, now time.Time) (agentsvc.SettledAction, error) {
	orc := s.Schedulers.Orchestrator
	fromPhase := orc.Phase
	plannerSlot := strings.TrimSpace(orc.PlannerSlot)
	if plannerSlot == "" {
		plannerSlot = agentproto.ProfileSlotPlanner
	}

	phaseChanged := !strings.EqualFold(strings.TrimSpace(fromPhase), orchestratorPhasePlanReview)
	orc.Phase = orchestratorPhasePlanReview
	orc.InvocationsSinceHandoff = 0
	orc.ConsecutiveCmdFailures = 0
	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
			if cur.Schedulers.Orchestrator != nil && cur.Schedulers.Orchestrator.Enabled {
				cur.Schedulers.Orchestrator.Phase = orchestratorPhasePlanReview
				cur.Schedulers.Orchestrator.InvocationsSinceHandoff = 0
				cur.Schedulers.Orchestrator.ConsecutiveCmdFailures = 0
			}
		})
	}
	if phaseChanged {
		if gw := m.gateway(); gw != nil {
			gw.ClearToolGate(s.ID)
			gw.NotifyToolsChanged(s.ID)
		}
	}

	var profileOverride *agentproto.ExecutionProfile
	if m.host != nil {
		resolved, err := m.host.ResolveProfile(plannerSlot, *s, nil)
		if err != nil {
			return agentsvc.SettledAction{}, err
		}
		cp := resolved.Clone()
		profileOverride = &cp
	}

	unifiedDiff := outcome.UnifiedDiff
	recentCmds := outcome.RecentCommands
	touchedFiles := outcome.TouchedFiles
	if m.host != nil && (unifiedDiff == "" || len(recentCmds) == 0 || len(touchedFiles) == 0) {
		hostDiff, hostCmds, hostTouched := m.host.SessionDiffAndCommands(s.ID)
		if unifiedDiff == "" {
			unifiedDiff = hostDiff
		}
		if len(recentCmds) == 0 {
			recentCmds = hostCmds
		}
		if len(touchedFiles) == 0 {
			touchedFiles = hostTouched
		}
	}
	handoff := agentsvc.BuildHandoffBundle(
		"exec_to_review",
		fmt.Sprintf("Review current diffs and verification results against the active goal (%s). Call goal_complete if verified, or start the next plan wave via plan_exit.", s.Schedulers.Goal.Objective),
		unifiedDiff,
		recentCmds,
		touchedFiles,
		nil,
	)

	title := "Goal guard routed to planner review"
	if !phaseChanged {
		title = "Goal guard planner review continuation"
	}
	ev := agentproto.SchedulerEventMeta{
		Module:       ModuleID,
		EventKind:    EventKindPhaseHandoff,
		FromPhase:    fromPhase,
		ToPhase:      orchestratorPhasePlanReview,
		ToSlot:       plannerSlot,
		Title:        title,
		Detail:       "Review diffs and verification results against the goal objective, then call goal_complete or start the next plan wave.",
		TargetTurnID: outcome.TurnID,
		CreatedAtMs:  now.UnixMilli(),
	}
	if m.host != nil {
		m.host.EmitSchedulerEvent(s.ID, ev)
	}

	return agentsvc.SettledAction{
		Kind:            agentsvc.SettledContinueTurn,
		Tier:            agentsvc.TierStopGuard,
		GuardPriority:   agentsvc.GuardPriorityGoal,
		GuardKey:        GuardKeyGoal,
		StateSeq:        stateSeq,
		NextPrompt:      buildGoalPlanReviewPrompt(s.Schedulers.Goal, now),
		ProfileOverride: profileOverride,
		Handoff:         &handoff,
		TimelineEvent:   &ev,
	}, nil
}

func isRootSession(s *agentproto.Session) bool {
	if s == nil {
		return false
	}
	if s.IsHiddenChild() {
		return false
	}
	if s.Lineage.Kind != "" && s.Lineage.Kind != agentproto.LineageKindRoot {
		return false
	}
	if strings.TrimSpace(s.Lineage.ParentSessionID) != "" {
		return false
	}
	return true
}

func isOrchestratorExecuting(s *agentproto.Session) bool {
	if s == nil || s.Schedulers.Orchestrator == nil || !s.Schedulers.Orchestrator.Enabled {
		return false
	}
	if s.Schedulers.Swarm != nil && s.Schedulers.Swarm.CoordinatorPassthrough {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(s.Schedulers.Orchestrator.Phase), orchestratorPhaseExecute)
}

func budgetExceededReason(g *agentproto.GoalState, now time.Time) string {
	if g == nil {
		return ""
	}
	if g.MaxTurns > 0 && g.UsedTurns >= g.MaxTurns {
		return fmt.Sprintf("turn budget reached (%d/%d turns)", g.UsedTurns, g.MaxTurns)
	}
	if g.MaxTokens > 0 && g.UsedTokens >= g.MaxTokens {
		return fmt.Sprintf("token budget reached (%d/%d tokens)", g.UsedTokens, g.MaxTokens)
	}
	if g.DeadlineUnix > 0 && now.Unix() >= g.DeadlineUnix {
		return fmt.Sprintf("time budget deadline reached (%s)", time.Unix(g.DeadlineUnix, 0).UTC().Format(time.RFC3339))
	}
	return ""
}

func goalHasBudgetLimit(g *agentproto.GoalState) bool {
	return g != nil && (g.MaxTurns > 0 || g.MaxTokens > 0 || g.DeadlineUnix > 0)
}

func formatGoalContract(s *agentproto.Session, g *agentproto.GoalState, now time.Time) string {
	var b strings.Builder
	b.WriteString("<goal_contract>\n")
	fmt.Fprintf(&b, "objective: %s\n", g.Objective)
	if goalHasBudgetLimit(g) {
		fmt.Fprintf(&b, "budget: %s\n", formatRemainingBudget(g, now))
	} else {
		fmt.Fprintf(&b, "turn: %d\n", g.UsedTurns)
	}
	if isOrchestratorExecuting(s) {
		b.WriteString("completion: Hand verified work back to planner via plan_enter; only planner may call goal_complete.\n")
	} else {
		b.WriteString("completion: Call goal_complete({summary, evidence}) only once the objective is fully satisfied and verified with concrete evidence.\n")
	}
	b.WriteString("</goal_contract>")
	return b.String()
}

func formatRemainingBudget(g *agentproto.GoalState, now time.Time) string {
	var parts []string
	if g.MaxTurns > 0 {
		rem := g.MaxTurns - g.UsedTurns
		if rem < 0 {
			rem = 0
		}
		parts = append(parts, fmt.Sprintf("turns=%d/%d (remaining=%d)", g.UsedTurns, g.MaxTurns, rem))
	} else {
		parts = append(parts, fmt.Sprintf("turns=%d", g.UsedTurns))
	}
	if g.MaxTokens > 0 {
		rem := g.MaxTokens - g.UsedTokens
		if rem < 0 {
			rem = 0
		}
		parts = append(parts, fmt.Sprintf("tokens=%d/%d (remaining=%d)", g.UsedTokens, g.MaxTokens, rem))
	}
	if g.DeadlineUnix > 0 {
		rem := time.Unix(g.DeadlineUnix, 0).Sub(now)
		if rem < 0 {
			rem = 0
		}
		parts = append(parts, fmt.Sprintf("time_remaining=%s", formatShortDuration(rem)))
	}
	return strings.Join(parts, " | ")
}

func buildGoalStartPrompt(objective string) string {
	return "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: " + objective
}

func buildGoalResumePrompt(objective string) string {
	return "Resume working on the active goal and call goal_complete({summary, evidence}) once verified: " + objective
}

func buildGoalContinuePrompt(g *agentproto.GoalState, now time.Time) string {
	if goalHasBudgetLimit(g) {
		return fmt.Sprintf(
			"Continue working on the active goal (%s). Remaining budget: %s. Do not stop until the objective is verified, then call goal_complete({summary, evidence}).",
			g.Objective,
			formatRemainingBudget(g, now),
		)
	}
	return fmt.Sprintf(
		"Continue working on the active goal (%s). Do not stop until the objective is verified, then call goal_complete({summary, evidence}).",
		g.Objective,
	)
}

func buildGoalTransientRetryPrompt(g *agentproto.GoalState, reason string, now time.Time) string {
	if goalHasBudgetLimit(g) {
		return fmt.Sprintf(
			"The previous turn ended due to a transient interruption (%s). Continue working on the active goal (%s) from where it left off — check existing progress or files first and avoid redoing completed work. Remaining budget: %s. Do not stop until the objective is verified, then call goal_complete({summary, evidence}).",
			reason,
			g.Objective,
			formatRemainingBudget(g, now),
		)
	}
	return fmt.Sprintf(
		"The previous turn ended due to a transient interruption (%s). Continue working on the active goal (%s) from where it left off — check existing progress or files first and avoid redoing completed work. Do not stop until the objective is verified, then call goal_complete({summary, evidence}).",
		reason,
		g.Objective,
	)
}

func buildGoalPlanReviewPrompt(g *agentproto.GoalState, now time.Time) string {
	if goalHasBudgetLimit(g) {
		return fmt.Sprintf(
			"Goal review required (%s). Remaining budget: %s. Audit the latest diffs and verification outputs. If every requirement is verified, call goal_complete({summary, evidence}); otherwise refine the plan and call plan_exit({plan}) for the next execution wave.",
			g.Objective,
			formatRemainingBudget(g, now),
		)
	}
	return fmt.Sprintf(
		"Goal review required (%s). Audit the latest diffs and verification outputs. If every requirement is verified, call goal_complete({summary, evidence}); otherwise refine the plan and call plan_exit({plan}) for the next execution wave.",
		g.Objective,
	)
}
