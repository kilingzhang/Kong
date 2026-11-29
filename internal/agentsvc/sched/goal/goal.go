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
	"sync"
	"time"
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
	Session     agentproto.Session
	Goal        *agentproto.GoalState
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

func (m *Module) emitGoalState(sessionID string, g *agentproto.GoalState) {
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
func ToolDescriptor() agentproto.ToolDescriptor {
	return agentproto.ToolDescriptor{
		Name:        ToolGoalComplete,
		Description: "Mark the active root-session goal as completed after verifying the objective with concrete evidence.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string","minLength":1,"description":"Concise summary of what was accomplished."},"evidence":{"type":"string","minLength":1,"description":"Concrete verification evidence (tests run, outputs, diff checks) confirming the goal is satisfied."}},"required":["summary","evidence"],"additionalProperties":false}`),
	}
}

// ExposeGoalComplete reports whether goal_complete should be exposed to the model on sess.
// It is exposed only on root sessions with an active Goal and NEVER while Orchestrator is in execute phase
// (unless CoordinatorPassthrough is active for a Swarm Coordinator).
func ExposeGoalComplete(sess *agentproto.Session) bool {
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
func (m *Module) RegisterTools(register func(desc agentproto.ToolDescriptor, expose func(*agentproto.Session) bool, handler ToolHandler)) {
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
	updated, err := m.host.UpdateSession(sessionID, func(s *agentproto.Session) {
		if !isRootSession(s) {
			deniedErr = fmt.Errorf("%w: goals may only be set on root sessions", ErrCapabilityDenied)
			return
		}
		s.Schedulers.Goal = &agentproto.GoalState{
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
	m.host.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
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
	updated, err := m.host.UpdateSession(sessionID, func(s *agentproto.Session) {
		if s.Schedulers.Goal == nil {
			opErr = agentproto.ErrNoGoal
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
	m.host.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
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
	updated, err := m.host.UpdateSession(sessionID, func(s *agentproto.Session) {
		if !isRootSession(s) {
			opErr = fmt.Errorf("%w: goals may only be resumed on root sessions", ErrCapabilityDenied)
			return
		}
		if s.Schedulers.Goal == nil {
			opErr = agentproto.ErrNoGoal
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
	m.host.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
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
	updated, err := m.host.UpdateSession(sessionID, func(s *agentproto.Session) {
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
		m.host.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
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
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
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
			if updated, err := m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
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
			m.host.EmitSchedulerEvent(s.ID, agentproto.SchedulerEventMeta{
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
		if updated, err := m.host.UpdateSession(s.ID, func(cur *agentproto.Session) {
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
func (m *Module) OnApprovalRequest(ctx context.Context, s *agentproto.Session, req agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	_ = ctx
	if req.IsUserInput || req.Kind == agentproto.PendingRequestUserInput {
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
