//go:build !ios && !android

package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
)

const (
	// ModuleID is the canonical SchedulerModule identifier for Goal.
	ModuleID = "goal"
	// GuardKeyGoal is the P3 StopGuard watermark key for Goal continuation decisions.
	GuardKeyGoal = "goal"
	// ToolGoalComplete is the control tool used to verify and finish an active Goal.
	ToolGoalComplete = "goal_complete"

	StatusActive        = "active"
	StatusPaused        = "paused"
	StatusCompleted     = "completed"
	StatusBlocked       = "blocked"
	StatusUsageLimited  = "usage_limited"
	StatusBudgetLimited = "budget_limited"

	EventKindGoalSet       = "goal_set"
	EventKindGoalPaused    = "goal_paused"
	EventKindGoalResumed   = "goal_resumed"
	EventKindGoalCleared   = "goal_cleared"
	EventKindGoalCompleted = "goal_completed"
	EventKindPhaseHandoff  = "phase_handoff"

	// MaxConsecutiveTransientFailures is the maximum number of consecutive non-rate-limit
	// transient turn failures (e.g., inactivity timeout cancellation, transient upstream faults)
	// that an active Goal automatically continues past before pausing.
	MaxConsecutiveTransientFailures = 3

	orchestratorPhaseExecute    = "execute"
	orchestratorPhasePlanReview = "plan_review"
)

var (
	// ErrCapabilityDenied indicates a caller is not authorized to invoke a goal operation or tool.
	ErrCapabilityDenied = errors.New("capability_denied")
	// ErrGoalCompleted indicates an operation cannot run on an already completed goal.
	ErrGoalCompleted = errors.New("goal is already completed")
	// ErrInvalidToolArgs indicates missing or malformed tool call arguments.
	ErrInvalidToolArgs = errors.New("invalid goal_complete arguments")
)

var _ agentsvc.SchedulerModule = (*Module)(nil)

// ToolHandler executes a dynamically scoped internal MCP/Codex control tool.
type ToolHandler func(ctx context.Context, callerSessionID string, args json.RawMessage) (json.RawMessage, error)

// Option configures a goal Module.
type Option func(*Module)

// WithSwarmPendingInspector binds a SwarmPendingInspector so Goal Guard [32] defers
// cleanly while Swarm workers remain in flight (DeferredToSwarmWake).
func WithSwarmPendingInspector(inspector agentsvc.SwarmPendingInspector) Option {
	return func(m *Module) {
		m.swarmInspector = inspector
	}
}

// WithClock overrides the wall clock used for deadline checks and event timestamps (for tests).
func WithClock(now func() time.Time) Option {
	return func(m *Module) {
		if now != nil {
			m.nowFn = now
		}
	}
}

// SetOptions configures creating or replacing a Goal on a root session.
type SetOptions struct {
	Objective string
	MaxTurns  int
	MaxTokens int64
	Minutes   int
}

// BudgetOverrides optionally extends or updates budgets when resuming a paused Goal.
type BudgetOverrides struct {
	MaxTurns  int
	MaxTokens int64
	Minutes   int
}

// CommandResult summarizes the outcome of ApplyCommand.
type CommandResult struct {
	Session     agentsvc.Session
	Goal        *agentsvc.GoalState
	Summary     string
	StartPrompt string
}

// CompleteArgs is the JSON argument payload for goal_complete({summary, evidence}).
type CompleteArgs struct {
	Summary  string `json:"summary"`
	Evidence string `json:"evidence"`
}

// CompleteResult is the structured JSON response returned by goal_complete.
type CompleteResult struct {
	Status      string `json:"status"`
	Objective   string `json:"objective"`
	Summary     string `json:"summary"`
	Evidence    string `json:"evidence"`
	UsedTurns   int    `json:"used_turns"`
	UsedTokens  int64  `json:"used_tokens"`
	CompletedAt int64  `json:"completed_at"`
}

type sessionTracker struct {
	stateSeq        int64
	lastFingerprint string
	hasEmitted      bool

	activeTurnID                 string
	turnTokensAccounted          int64
	turnMaxTotalTokens           int64
	lastReconciledKey            string
	consecutiveTransientFailures int
	lastTransientFaultTurnID     string
}

// Module implements the built-in cross-engine Goal & budget SchedulerModule.
type Module struct {
	host           agentsvc.SchedulerHost
	nowFn          func() time.Time
	mu             sync.Mutex
	swarmInspector agentsvc.SwarmPendingInspector
	sessions       map[string]*sessionTracker
}

// New constructs a built-in Goal SchedulerModule wired to host.
func New(host agentsvc.SchedulerHost, opts ...Option) *Module {
	m := &Module{
		host:     host,
		nowFn:    time.Now,
		sessions: make(map[string]*sessionTracker),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// SetSwarmPendingInspector attaches or replaces the SwarmPendingInspector at runtime.
func (m *Module) SetSwarmPendingInspector(inspector agentsvc.SwarmPendingInspector) {
	m.mu.Lock()
	m.swarmInspector = inspector
	m.mu.Unlock()
}

// ID returns "goal".
func (m *Module) ID() string {
	return ModuleID
}

// Order returns agentsvc.OrderGoal (10).
func (m *Module) Order() int {
	return agentsvc.OrderGoal
}

// ResetSessionWatermarks clears per-session guard watermarks and token tracking.
func (m *Module) ResetSessionWatermarks(sessionID string) {
	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()
}

func (m *Module) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *Module) gateway() agentsvc.MCPGateway {
	if m.host == nil {
		return nil
	}
	return m.host.Gateway()
}

func (m *Module) emitGoalState(sessionID string, g *agentsvc.GoalState) {
	if m.host == nil {
		return
	}
	if emitter, ok := m.host.(agentsvc.GoalStateEmitter); ok {
		emitter.EmitGoalState(sessionID, g.Clone())
	}
}

func (m *Module) inspector() agentsvc.SwarmPendingInspector {
	m.mu.Lock()
	insp := m.swarmInspector
	m.mu.Unlock()
	return insp
}

func (m *Module) trackerLocked(sessionID string) *sessionTracker {
	st, ok := m.sessions[sessionID]
	if !ok {
		st = &sessionTracker{}
		m.sessions[sessionID] = st
	}
	return st
}

// ToolDescriptor returns the MCP/Codex descriptor for goal_complete({summary, evidence}).
func ToolDescriptor() agentsvc.ToolDescriptor {
	return agentsvc.ToolDescriptor{
		Name:        ToolGoalComplete,
		Description: "Mark the active root-session goal as completed after verifying the objective with concrete evidence.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string","minLength":1,"description":"Concise summary of what was accomplished."},"evidence":{"type":"string","minLength":1,"description":"Concrete verification evidence (tests run, outputs, diff checks) confirming the goal is satisfied."}},"required":["summary","evidence"],"additionalProperties":false}`),
	}
}

// ExposeGoalComplete reports whether goal_complete should be exposed to the model on sess.
// It is exposed only on root sessions with an active Goal and NEVER while Orchestrator is in execute phase
// (unless CoordinatorPassthrough is active for a Swarm Coordinator).
func ExposeGoalComplete(sess *agentsvc.Session) bool {
	if !isRootSession(sess) {
		return false
	}
	if sess.Schedulers.Goal == nil || sess.Schedulers.Goal.Status != StatusActive {
		return false
	}
	if isOrchestratorExecuting(sess) {
		return false
	}
	return true
}

// RegisterTools registers the goal_complete tool descriptor, exposure predicate, and handler.
func (m *Module) RegisterTools(register func(desc agentsvc.ToolDescriptor, expose func(*agentsvc.Session) bool, handler ToolHandler)) {
	if register == nil {
		return
	}
	register(ToolDescriptor(), ExposeGoalComplete, m.HandleGoalComplete)
}

// HandleToolCall dispatches a control tool call belonging to the Goal module.
func (m *Module) HandleToolCall(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	if strings.TrimSpace(toolName) != ToolGoalComplete {
		return nil, fmt.Errorf("%w: unknown goal tool %q", ErrCapabilityDenied, toolName)
	}
	return m.HandleGoalComplete(ctx, callerSessionID, args)
}

// ApplyCommand executes a parsed /goal command against sessionID on any engine.
func (m *Module) ApplyCommand(ctx context.Context, sessionID string, cmd *Command) (CommandResult, error) {
	if cmd == nil {
		return CommandResult{}, fmt.Errorf("%w: nil command", ErrInvalidCommand)
	}
	switch cmd.Type {
	case CommandShow:
		return m.ShowGoal(sessionID)
	case CommandSet:
		return m.SetGoal(ctx, sessionID, SetOptions{
			Objective: cmd.Objective,
			MaxTurns:  cmd.MaxTurns,
			MaxTokens: cmd.MaxTokens,
			Minutes:   cmd.Minutes,
		})
	case CommandPause:
		return m.PauseGoal(ctx, sessionID, "paused by user")
	case CommandResume:
		return m.ResumeGoal(ctx, sessionID, BudgetOverrides{
			MaxTurns:  cmd.MaxTurns,
			MaxTokens: cmd.MaxTokens,
			Minutes:   cmd.Minutes,
		})
	case CommandClear:
		return m.ClearGoal(ctx, sessionID)
	default:
		return CommandResult{}, fmt.Errorf("%w: unsupported command %q", ErrInvalidCommand, cmd.Type)
	}
}

// ShowGoal returns the current GoalState and human-readable summary for sessionID.
func (m *Module) ShowGoal(sessionID string) (CommandResult, error) {
	if m.host == nil {
		return CommandResult{}, errors.New("scheduler host is nil")
	}
	sess, _, ok := m.host.FindSession(sessionID)
	if !ok {
		return CommandResult{}, agentsvc.ErrSessionNotFound
	}
	return CommandResult{
		Session: sess,
		Goal:    sess.Schedulers.Goal.Clone(),
		Summary: FormatStatus(sess.Schedulers.Goal, m.now()),
	}, nil
}

// SetGoal activates a new cross-engine Goal on root session sessionID.
func (m *Module) SetGoal(ctx context.Context, sessionID string, opts SetOptions) (CommandResult, error) {
	_ = ctx
	if m.host == nil {
		return CommandResult{}, errors.New("scheduler host is nil")
	}
	if err := ValidateObjective(opts.Objective); err != nil {
		return CommandResult{}, err
	}
	if opts.MaxTurns < 0 || opts.MaxTokens < 0 || opts.Minutes < 0 {
		return CommandResult{}, fmt.Errorf("%w: budget values must be non-negative", ErrInvalidCommand)
	}
	now := m.now()
	var deadlineUnix int64
	if opts.Minutes > 0 {
		deadlineUnix = now.Add(time.Duration(opts.Minutes) * time.Minute).Unix()
	}
	objective := strings.TrimSpace(opts.Objective)

	var deniedErr error
	updated, err := m.host.UpdateSession(sessionID, func(s *agentsvc.Session) {
		if !isRootSession(s) {
			deniedErr = fmt.Errorf("%w: goals may only be set on root sessions", ErrCapabilityDenied)
			return
		}
		s.Schedulers.Goal = &agentsvc.GoalState{
			Status:       StatusActive,
			Objective:    objective,
			MaxTurns:     opts.MaxTurns,
			MaxTokens:    opts.MaxTokens,
			DeadlineUnix: deadlineUnix,
			UsedTurns:    0,
			UsedTokens:   0,
			CreatedAt:    now.Unix(),
			UpdatedAt:    now.Unix(),
		}
	})
	if err != nil {
		return CommandResult{}, err
	}
	if deniedErr != nil {
		return CommandResult{}, deniedErr
	}

	m.ResetSessionWatermarks(sessionID)
	if gw := m.gateway(); gw != nil {
		gw.NotifyToolsChanged(sessionID)
	}
	m.emitGoalState(sessionID, updated.Schedulers.Goal)
	m.host.EmitSchedulerEvent(sessionID, agentsvc.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   EventKindGoalSet,
		Title:       "Goal activated",
		Detail:      FormatStatus(updated.Schedulers.Goal, now),
		CreatedAtMs: now.UnixMilli(),
	})

	return CommandResult{
		Session:     updated,
		Goal:        updated.Schedulers.Goal.Clone(),
		Summary:     FormatStatus(updated.Schedulers.Goal, now),
		StartPrompt: buildGoalStartPrompt(objective),
	}, nil
}

// PauseGoal pauses an active Goal on sessionID without losing objective or progress.
func (m *Module) PauseGoal(ctx context.Context, sessionID, reason string) (CommandResult, error) {
	_ = ctx
	if m.host == nil {
		return CommandResult{}, errors.New("scheduler host is nil")
	}
	now := m.now()
	var opErr error
	updated, err := m.host.UpdateSession(sessionID, func(s *agentsvc.Session) {
		if s.Schedulers.Goal == nil {
			opErr = agentsvc.ErrNoGoal
			return
		}
		if s.Schedulers.Goal.Status == StatusCompleted {
			opErr = ErrGoalCompleted
			return
		}
		s.Schedulers.Goal.Status = StatusPaused
		s.Schedulers.Goal.UpdatedAt = now.Unix()
	})
	if err != nil {
		return CommandResult{}, err
	}
	if opErr != nil {
		return CommandResult{}, opErr
	}
	if gw := m.gateway(); gw != nil {
		gw.NotifyToolsChanged(sessionID)
	}
	m.emitGoalState(sessionID, updated.Schedulers.Goal)
	detail := strings.TrimSpace(reason)
	if detail == "" {
		detail = FormatStatus(updated.Schedulers.Goal, now)
	}
	m.host.EmitSchedulerEvent(sessionID, agentsvc.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   EventKindGoalPaused,
		Title:       "Goal paused",
		Detail:      detail,
		CreatedAtMs: now.UnixMilli(),
	})
	return CommandResult{
		Session: updated,
		Goal:    updated.Schedulers.Goal.Clone(),
		Summary: FormatStatus(updated.Schedulers.Goal, now),
	}, nil
}

// ResumeGoal resumes a paused Goal on sessionID, applying any non-zero budget overrides.
func (m *Module) ResumeGoal(ctx context.Context, sessionID string, overrides BudgetOverrides) (CommandResult, error) {
	_ = ctx
	if m.host == nil {
		return CommandResult{}, errors.New("scheduler host is nil")
	}
	if overrides.MaxTurns < 0 || overrides.MaxTokens < 0 || overrides.Minutes < 0 {
		return CommandResult{}, fmt.Errorf("%w: budget values must be non-negative", ErrInvalidCommand)
	}
	now := m.now()
	var opErr error
	updated, err := m.host.UpdateSession(sessionID, func(s *agentsvc.Session) {
		if !isRootSession(s) {
			opErr = fmt.Errorf("%w: goals may only be resumed on root sessions", ErrCapabilityDenied)
			return
		}
		if s.Schedulers.Goal == nil {
			opErr = agentsvc.ErrNoGoal
			return
		}
		if s.Schedulers.Goal.Status == StatusCompleted {
			opErr = ErrGoalCompleted
			return
		}
		if overrides.MaxTurns > 0 {
			s.Schedulers.Goal.MaxTurns = overrides.MaxTurns
		} else if s.Schedulers.Goal.MaxTurns > 0 && s.Schedulers.Goal.UsedTurns >= s.Schedulers.Goal.MaxTurns {
			// Resuming an already turn-budget-exhausted Goal without an explicit cap
			// lifts the exhausted limit so Resume runs instead of immediately re-pausing.
			s.Schedulers.Goal.MaxTurns = 0
		}
		if overrides.MaxTokens > 0 {
			s.Schedulers.Goal.MaxTokens = overrides.MaxTokens
		} else if s.Schedulers.Goal.MaxTokens > 0 && s.Schedulers.Goal.UsedTokens >= s.Schedulers.Goal.MaxTokens {
			s.Schedulers.Goal.MaxTokens = 0
		}
		if overrides.Minutes > 0 {
			s.Schedulers.Goal.DeadlineUnix = now.Add(time.Duration(overrides.Minutes) * time.Minute).Unix()
		} else if s.Schedulers.Goal.DeadlineUnix > 0 && now.Unix() >= s.Schedulers.Goal.DeadlineUnix {
			s.Schedulers.Goal.DeadlineUnix = 0
		}
		s.Schedulers.Goal.Status = StatusActive
		s.Schedulers.Goal.UpdatedAt = now.Unix()
	})
	if err != nil {
		return CommandResult{}, err
	}
	if opErr != nil {
		return CommandResult{}, opErr
	}
	m.ResetSessionWatermarks(sessionID)
	if gw := m.gateway(); gw != nil {
		gw.NotifyToolsChanged(sessionID)
	}
	m.emitGoalState(sessionID, updated.Schedulers.Goal)
	m.host.EmitSchedulerEvent(sessionID, agentsvc.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   EventKindGoalResumed,
		Title:       "Goal resumed",
		Detail:      FormatStatus(updated.Schedulers.Goal, now),
		CreatedAtMs: now.UnixMilli(),
	})
	return CommandResult{
		Session:     updated,
		Goal:        updated.Schedulers.Goal.Clone(),
		Summary:     FormatStatus(updated.Schedulers.Goal, now),
		StartPrompt: buildGoalResumePrompt(updated.Schedulers.Goal.Objective),
	}, nil
}

// ClearGoal removes GoalState from sessionID while leaving conversation, Orchestrator, and Swarm intact.
func (m *Module) ClearGoal(ctx context.Context, sessionID string) (CommandResult, error) {
	_ = ctx
	if m.host == nil {
		return CommandResult{}, errors.New("scheduler host is nil")
	}
	now := m.now()
	hadGoal := false
	updated, err := m.host.UpdateSession(sessionID, func(s *agentsvc.Session) {
		if s.Schedulers.Goal != nil {
			hadGoal = true
			s.Schedulers.Goal = nil
		}
	})
	if err != nil {
		return CommandResult{}, err
	}
	m.ResetSessionWatermarks(sessionID)
	if gw := m.gateway(); gw != nil {
		gw.NotifyToolsChanged(sessionID)
	}
	if hadGoal {
		m.emitGoalState(sessionID, nil)
		m.host.EmitSchedulerEvent(sessionID, agentsvc.SchedulerEventMeta{
			Module:      ModuleID,
			EventKind:   EventKindGoalCleared,
			Title:       "Goal cleared",
			Detail:      "Goal removed from session.",
			CreatedAtMs: now.UnixMilli(),
		})
	}
	return CommandResult{
		Session: updated,
		Goal:    nil,
		Summary: "Goal cleared.",
	}, nil
}

// BeforeTurnStart checks turn/token/deadline budgets, pauses cleanly if exceeded,
// increments used turns, and appends a compact <goal_contract>.
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentsvc.Session, plan *agentsvc.TurnPlan) error {
	_ = ctx
	if s == nil || plan == nil || s.Schedulers.Goal == nil || !isRootSession(s) {
		return nil
	}
	g := s.Schedulers.Goal
	if g.Status != StatusActive {
		return nil
	}

	now := m.now()
	if reason := budgetExceededReason(g, now); reason != "" {
		g.Status = StatusBudgetLimited
		g.UpdatedAt = now.Unix()
		if m.host != nil {
			if updated, err := m.host.UpdateSession(s.ID, func(cur *agentsvc.Session) {
				if cur.Schedulers.Goal != nil {
					cur.Schedulers.Goal.Status = StatusBudgetLimited
					cur.Schedulers.Goal.UpdatedAt = now.Unix()
				}
			}); err == nil {
				m.emitGoalState(s.ID, updated.Schedulers.Goal)
			}
		}
		if gw := m.gateway(); gw != nil {
			gw.NotifyToolsChanged(s.ID)
		}
		plan.AbortReason = reason
		plan.AbortAsPaused = true
		if m.host != nil {
			m.host.EmitSchedulerEvent(s.ID, agentsvc.SchedulerEventMeta{
				Module:      ModuleID,
				EventKind:   EventKindGoalPaused,
				Title:       "Goal paused: budget exceeded",
				Detail:      reason,
				CreatedAtMs: now.UnixMilli(),
			})
		}
		return nil
	}

	g.UsedTurns++
	g.UpdatedAt = now.Unix()
	m.mu.Lock()
	st := m.trackerLocked(s.ID)
	st.activeTurnID = ""
	st.turnTokensAccounted = 0
	st.turnMaxTotalTokens = 0
	st.lastReconciledKey = ""
	m.mu.Unlock()
	if m.host != nil {
		if updated, err := m.host.UpdateSession(s.ID, func(cur *agentsvc.Session) {
			if cur.Schedulers.Goal != nil && cur.Schedulers.Goal.Status == StatusActive {
				cur.Schedulers.Goal.UsedTurns = g.UsedTurns
				cur.Schedulers.Goal.UpdatedAt = now.Unix()
			}
		}); err == nil {
			m.emitGoalState(s.ID, updated.Schedulers.Goal)
		}
	}
	plan.AppendContext = append(plan.AppendContext, formatGoalContract(s, g, now))
	return nil
}

// OnApprovalRequest enforces defense-in-depth capability gating for goal_complete across all
// providers (matching both bare and MCP-prefixed tool names) and auto-allows authorized calls
// so non-full-access runtime modes never stall waiting for user confirmation on goal_complete.
func (m *Module) OnApprovalRequest(ctx context.Context, s *agentsvc.Session, req agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	_ = ctx
	if req.IsUserInput || req.Kind == agentsvc.PendingRequestUserInput {
		return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
	}
	if base, ok := agentsvc.BuiltInControlToolBaseName(req.ToolName); ok && base == ToolGoalComplete {
		if !ExposeGoalComplete(s) {
			return agentsvc.ApprovalDecision{
				Action:    agentsvc.ApprovalDeny,
				Reason:    fmt.Sprintf("%s: goal_complete is only allowed on an active root-session goal outside orchestrator execute phase", ErrCapabilityDenied),
				HandledBy: ModuleID,
			}, nil
		}
		return agentsvc.ApprovalDecision{
			Action:    agentsvc.ApprovalAllow,
			HandledBy: ModuleID,
		}, nil
	}
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnStepObserved accumulates token usage into GoalState.UsedTokens.
func (m *Module) OnStepObserved(ctx context.Context, s *agentsvc.Session, step agentsvc.StepEvent) error {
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
		_, _ = m.host.UpdateSession(s.ID, func(cur *agentsvc.Session) {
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
func (m *Module) OnTurnSettled(ctx context.Context, s *agentsvc.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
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

	// If Swarm is active and workers still have pending work, yield at zero token cost.
	if s.Schedulers.Swarm != nil && strings.TrimSpace(s.Schedulers.Swarm.SwarmID) != "" {
		insp := m.inspector()
		if outcome.SwarmHasPending || (insp != nil && insp.HasPendingWork(s)) {
			return agentsvc.SettledAction{
				Kind:          agentsvc.SettledDeferredToSwarm,
				Tier:          agentsvc.TierStopGuard,
				GuardPriority: agentsvc.GuardPriorityGoal,
			}, nil
		}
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
	_, err := m.host.UpdateSession(callerSessionID, func(s *agentsvc.Session) {
		if !isRootSession(s) {
			deniedErr = fmt.Errorf("%w: goal_complete may only be called by the root session", ErrCapabilityDenied)
			return
		}
		if s.Schedulers.Goal == nil || s.Schedulers.Goal.Status != StatusActive {
			deniedErr = fmt.Errorf("%w: session does not have an active goal", ErrCapabilityDenied)
			return
		}
		if isOrchestratorExecuting(s) {
			deniedErr = fmt.Errorf("%w: goal_complete cannot be called during orchestrator execute phase; hand back to planner via orc_enter_plan_mode", ErrCapabilityDenied)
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
	m.host.EmitSchedulerEvent(callerSessionID, agentsvc.SchedulerEventMeta{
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

func (m *Module) reconcileTurnOutcomeUsage(s *agentsvc.Session, outcome agentsvc.TurnOutcome, now time.Time) {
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
		if updated, err := m.host.UpdateSession(s.ID, func(cur *agentsvc.Session) {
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

func (m *Module) pauseForReason(s *agentsvc.Session, targetStatus, title, reason string, now time.Time) agentsvc.SchedulerEventMeta {
	if strings.TrimSpace(targetStatus) == "" {
		targetStatus = StatusPaused
	}
	s.Schedulers.Goal.Status = targetStatus
	s.Schedulers.Goal.UpdatedAt = now.Unix()
	if m.host != nil {
		if updated, err := m.host.UpdateSession(s.ID, func(cur *agentsvc.Session) {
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
	ev := agentsvc.SchedulerEventMeta{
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

func (m *Module) routeToOrchestratorReview(s *agentsvc.Session, outcome agentsvc.TurnOutcome, stateSeq int64, now time.Time) (agentsvc.SettledAction, error) {
	orc := s.Schedulers.Orchestrator
	fromPhase := orc.Phase
	plannerSlot := strings.TrimSpace(orc.PlannerSlot)
	if plannerSlot == "" {
		plannerSlot = agentsvc.ProfileSlotPlanner
	}

	phaseChanged := !strings.EqualFold(strings.TrimSpace(fromPhase), orchestratorPhasePlanReview)
	orc.Phase = orchestratorPhasePlanReview
	orc.InvocationsSinceHandoff = 0
	orc.ConsecutiveCmdFailures = 0
	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(cur *agentsvc.Session) {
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

	var profileOverride *agentsvc.ExecutionProfile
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
		fmt.Sprintf("Review current diffs and verification results against the active goal (%s). Call goal_complete if verified, or start the next plan wave via orc_exit_plan_mode.", s.Schedulers.Goal.Objective),
		unifiedDiff,
		recentCmds,
		touchedFiles,
		nil,
	)

	title := "Goal guard routed to planner review"
	if !phaseChanged {
		title = "Goal guard planner review continuation"
	}
	ev := agentsvc.SchedulerEventMeta{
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

func isRootSession(s *agentsvc.Session) bool {
	if s == nil {
		return false
	}
	if s.IsHiddenChild() {
		return false
	}
	if s.Lineage.Kind != "" && s.Lineage.Kind != agentsvc.LineageKindRoot {
		return false
	}
	if strings.TrimSpace(s.Lineage.ParentSessionID) != "" {
		return false
	}
	return true
}

func isOrchestratorExecuting(s *agentsvc.Session) bool {
	if s == nil || s.Schedulers.Orchestrator == nil || !s.Schedulers.Orchestrator.Enabled {
		return false
	}
	if s.Schedulers.Swarm != nil && s.Schedulers.Swarm.CoordinatorPassthrough {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(s.Schedulers.Orchestrator.Phase), orchestratorPhaseExecute)
}

func budgetExceededReason(g *agentsvc.GoalState, now time.Time) string {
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

func goalHasBudgetLimit(g *agentsvc.GoalState) bool {
	return g != nil && (g.MaxTurns > 0 || g.MaxTokens > 0 || g.DeadlineUnix > 0)
}

func formatGoalContract(s *agentsvc.Session, g *agentsvc.GoalState, now time.Time) string {
	var b strings.Builder
	b.WriteString("<goal_contract>\n")
	fmt.Fprintf(&b, "objective: %s\n", g.Objective)
	if goalHasBudgetLimit(g) {
		fmt.Fprintf(&b, "budget: %s\n", formatRemainingBudget(g, now))
	} else {
		fmt.Fprintf(&b, "turn: %d\n", g.UsedTurns)
	}
	if isOrchestratorExecuting(s) {
		b.WriteString("completion: Hand verified work back to planner via orc_enter_plan_mode; only planner may call goal_complete.\n")
	} else {
		b.WriteString("completion: Call goal_complete({summary, evidence}) only once the objective is fully satisfied and verified with concrete evidence.\n")
	}
	b.WriteString("</goal_contract>")
	return b.String()
}

func formatRemainingBudget(g *agentsvc.GoalState, now time.Time) string {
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

func buildGoalContinuePrompt(g *agentsvc.GoalState, now time.Time) string {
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

func buildGoalTransientRetryPrompt(g *agentsvc.GoalState, reason string, now time.Time) string {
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

func buildGoalPlanReviewPrompt(g *agentsvc.GoalState, now time.Time) string {
	if goalHasBudgetLimit(g) {
		return fmt.Sprintf(
			"Goal review required (%s). Remaining budget: %s. Audit the latest diffs and verification outputs. If every requirement is verified, call goal_complete({summary, evidence}); otherwise refine the plan and call orc_exit_plan_mode({plan}) for the next execution wave.",
			g.Objective,
			formatRemainingBudget(g, now),
		)
	}
	return fmt.Sprintf(
		"Goal review required (%s). Audit the latest diffs and verification outputs. If every requirement is verified, call goal_complete({summary, evidence}); otherwise refine the plan and call orc_exit_plan_mode({plan}) for the next execution wave.",
		g.Objective,
	)
}
