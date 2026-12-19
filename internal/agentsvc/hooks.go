//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
)

// SettledTier defines the deterministic cascade priority when a turn settles (P1 -> P2 -> P3 -> P4).
type SettledTier int

const (
	TierFaultRecovery  SettledTier = 10 // P1: 429 quota / transient failover along FailoverChain
	TierIntraTurnPhase SettledTier = 20 // P2: Orchestrator plan <-> execute handoff (skips P3 when continuing)
	TierStopGuard      SettledTier = 30 // P3: Swarm ParkGuard [31] -> Goal Guard [32]
	TierIdleObserver   SettledTier = 40 // P4: runs only after P1..P3 let the turn rest (Swarm deadlock check)
)

// Canonical BeforeTurnStart order and P3 StopGuard sub-priority constants.
const (
	OrderGoal         = 10
	OrderSwarm        = 20
	OrderRoom         = 20
	OrderOrchestrator = 30

	GuardPrioritySwarmPark = 31
	GuardPriorityGoal      = 32
)

// TurnPlan carries per-turn scheduler overrides and injected context prepared during BeforeTurnStart.
type TurnPlan struct {
	ProfileOverride     *agentproto.ExecutionProfile // nil = use UserSelection
	RuntimeModeOverride string                       // optional per-turn runtime mode override (e.g. "read-only" in planner phases) without mutating sess.RuntimeMode
	AppendContext       []string                     // injected hidden context blocks (delivered via developerInstructions on Codex, user turn on Claude/ACP)
	UserTurnContext     []string                     // single-turn hidden context delivered in user turn input across all providers (keeps Codex developerInstructions stable for prompt caching)
	PromptPrefix        string
	AllowedTools        []string // optional soft-gate narrowing (e.g. ["plan_enter"])
	IsSchedulerTurn     bool     // true for automatic scheduler continuations; false for user-initiated turns
	AbortReason         string
	AbortAsPaused       bool
}

// ApprovalAction indicates how a SchedulerModule intercepts an interactive tool/command request.
type ApprovalAction string

const (
	ApprovalPassThrough ApprovalAction = ""
	ApprovalAllow       ApprovalAction = "allow"
	ApprovalDeny        ApprovalAction = "deny"
)

// ApprovalRequest describes a synchronous tool/command/question approval gate before enqueueing pendingReqs.
type ApprovalRequest struct {
	RequestID               string                        `json:"request_id,omitempty"`
	TurnID                  string                        `json:"turn_id,omitempty"`
	ItemID                  string                        `json:"item_id,omitempty"`
	Kind                    agentproto.PendingRequestKind `json:"kind"`
	ToolName                string                        `json:"tool_name,omitempty"`
	ToolNamespace           string                        `json:"tool_namespace,omitempty"`
	Command                 string                        `json:"command,omitempty"`
	Cwd                     string                        `json:"cwd,omitempty"`
	Arguments               json.RawMessage               `json:"arguments,omitempty"`
	Changes                 []agentproto.FileChangeMeta   `json:"changes,omitempty"`
	IsUserInput             bool                          `json:"is_user_input,omitempty"` // AskUserQuestion / userInput is never blocked by soft gates
	BypassOverride          bool                          `json:"bypass_override,omitempty"`
	DecisionReason          string                        `json:"decision_reason,omitempty"`
	SuppressAlwaysAllowRule bool                          `json:"suppress_always_allow_rule,omitempty"`
	PushHooks               []string                      `json:"push_hooks,omitempty"`
}

// ApprovalDecision reports whether a SchedulerModule intercepted or allowed an ApprovalRequest.
type ApprovalDecision struct {
	Action    ApprovalAction `json:"action,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	HandledBy string         `json:"handled_by,omitempty"`
}

// StepKind identifies a streamed step event observed during turn execution.
type StepKind string

const (
	StepKindToolCall    StepKind = "tool_call"
	StepKindCommand     StepKind = "command"
	StepKindFileChange  StepKind = "file_change"
	StepKindTokenUsage  StepKind = "token_usage"
	StepKindControlTool StepKind = "control_tool"
	StepKindMessage     StepKind = "message"
	StepKindCompaction  StepKind = "compaction"
)

// StepEvent captures one live tool, command, diff, or token update delivered to OnStepObserved.
type StepEvent struct {
	TurnID      string                      `json:"turn_id,omitempty"`
	ItemID      string                      `json:"item_id,omitempty"`
	Kind        StepKind                    `json:"kind"`
	ToolName    string                      `json:"tool_name,omitempty"`
	Command     string                      `json:"command,omitempty"`
	Cwd         string                      `json:"cwd,omitempty"`
	ExitCode    *int32                      `json:"exit_code,omitempty"`
	StderrTail  string                      `json:"stderr_tail,omitempty"`
	Output      string                      `json:"output,omitempty"`
	Changes     []agentproto.FileChangeMeta `json:"changes,omitempty"`
	TokensDelta int64                       `json:"tokens_delta,omitempty"`
	TotalTokens int64                       `json:"total_tokens,omitempty"`
	StartedAtMs int64                       `json:"started_at_ms,omitempty"`
	DurationMs  int64                       `json:"duration_ms,omitempty"`
}

// SettledDecisionKind classifies the continuation or rest decision returned by OnTurnSettled.
type SettledDecisionKind string

const (
	SettledLetRest           SettledDecisionKind = ""
	SettledContinueTurn      SettledDecisionKind = "continue_turn"
	SettledRetryWithFailover SettledDecisionKind = "retry_with_failover"
	SettledDeferredToSwarm   SettledDecisionKind = "deferred_to_swarm_wake"
)

// TurnOutcome summarizes a completed, failed, or interrupted turn passed to OnTurnSettled.
type TurnOutcome struct {
	TurnID                   string                      `json:"turn_id,omitempty"`
	Status                   string                      `json:"status"` // "completed" | "failed" | "interrupted"
	AssistantText            string                      `json:"assistant_text,omitempty"`
	AssistantItemText        string                      `json:"assistant_item_text,omitempty"` // final reply item; empty when the turn had none
	UnifiedDiff              string                      `json:"unified_diff,omitempty"`
	TouchedFiles             []string                    `json:"touched_files,omitempty"`
	RecentCommands           []agentproto.CommandSummary `json:"recent_commands,omitempty"`
	TurnItems                []agentproto.TurnItem       `json:"-"` // the settled turn's own items; triage reads its evidence from them
	TokensUsed               int64                       `json:"tokens_used,omitempty"`
	DurationMs               int64                       `json:"duration_ms,omitempty"`
	ActiveProfile            agentproto.ExecutionProfile `json:"active_profile"`
	GoalCompleted            bool                        `json:"goal_complete_called,omitempty"`
	ControlSignal            string                      `json:"control_signal,omitempty"` // "plan_exit" | "plan_enter" | "swarm_wait" | "goal_complete"
	ControlPayload           json.RawMessage             `json:"control_payload,omitempty"`
	SwarmHasPending          bool                        `json:"swarm_has_pending,omitempty"`
	DelegatedWakePending     bool                        `json:"delegated_wake_pending,omitempty"`
	ErrorText                string                      `json:"error_text,omitempty"`
	IsRateLimited            bool                        `json:"is_rate_limited,omitempty"`
	IsTransientFault         bool                        `json:"is_transient_fault,omitempty"`
	SkipMissingReplyContinue bool                        `json:"-"`
	Origin                   string                      `json:"origin,omitempty"` // TurnOrigin* of the turn's first prompt
	Refs                     []string                    `json:"refs,omitempty"`   // what the events that started the turn are tracked by
}

// SettledAction describes the winning continuation, failover, or rest action from OnTurnSettled.
type SettledAction struct {
	Kind            SettledDecisionKind            `json:"kind,omitempty"`
	Tier            SettledTier                    `json:"tier,omitempty"`
	GuardPriority   int                            `json:"guard_priority,omitempty"` // e.g. 31 Swarm ParkGuard, 32 Goal Guard
	GuardKey        string                         `json:"guard_key,omitempty"`      // idempotency watermark key paired with StateSeq
	StateSeq        int64                          `json:"state_seq,omitempty"`      // monotonic sequence for (moduleID, guardKey, stateSeq) watermark
	NextPrompt      string                         `json:"next_prompt,omitempty"`
	ProfileOverride *agentproto.ExecutionProfile   `json:"profile_override,omitempty"`
	Handoff         *agentproto.HandoffBundle      `json:"handoff,omitempty"`
	AppendContext   []string                       `json:"append_context,omitempty"`
	UserTurnContext []string                       `json:"user_turn_context,omitempty"`
	TimelineEvent   *agentproto.SchedulerEventMeta `json:"timeline_event,omitempty"`
}

// SchedulerModule is implemented by built-in Go scheduler packages (Goal, Swarm, Orchestrator).
// package agentsvc imports zero subpackages; modules import kong/internal/agentsvc one-way.
type SchedulerModule interface {
	ID() string
	Order() int // BeforeTurnStart execution order: Goal=10, Swarm=20, Orchestrator=30
	BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *TurnPlan) error
	OnApprovalRequest(ctx context.Context, s *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error)
	OnStepObserved(ctx context.Context, s *agentproto.Session, step StepEvent) error
	OnTurnSettled(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) (SettledAction, error)
}

// SwarmPendingInspector may be implemented by the Swarm module so Goal Guard [32] can query
// whether active workers remain in flight (DeferredToSwarmWake).
type SwarmPendingInspector interface {
	HasPendingWork(s *agentproto.Session) bool
}

// IdleObserver may be implemented by modules that perform zero-token post-settle checks in P4.
type IdleObserver interface {
	OnSessionIdle(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) error
}

// HookChain coordinates ordered BeforeTurnStart, synchronous OnApprovalRequest, OnStepObserved,
// and the strict P1 -> P2 -> P3 -> P4 OnTurnSettled cascade with idempotency watermarks.
type HookChain interface {
	Register(mod SchedulerModule)
	Modules() []SchedulerModule
	RunBeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *TurnPlan) error
	RunOnApprovalRequest(ctx context.Context, s *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error)
	RunOnStepObserved(ctx context.Context, s *agentproto.Session, step StepEvent) error
	RunOnTurnSettled(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) (SettledAction, error)
	ResetSessionWatermarks(sessionID string)
	ClearSessionFailover(sessionID string)
}

// SpawnChildSessionOptions configures creating a child Swarm worker session from SchedulerHost.
type SpawnChildSessionOptions struct {
	ParentSessionID   string
	ForkFromSessionID string
	Title             string
	SwarmID           string
	MemberName        string
	Role              string // "worker" | "verifier"
	Archetype         string // "research" | "scoped_edit" | "complex_module" | "verify"
	Mode              string // "adaptive" | "strict"
	Profile           agentproto.ExecutionProfile
	WorktreeLeaseID   string
	InitialSchedulers agentproto.SessionSchedulers
}

// SlashCommandResult describes the outcome of an injected all-engine slash command handler
// (/goal, /orchestrator, /orc, /swarm) without importing scheduler subpackages into agentsvc.
type SlashCommandResult struct {
	Handled       bool
	Session       agentproto.Session
	StartPrompt   string
	TitleSeed     string
	StopActiveRun bool
}

// SlashCommandHandler intercepts and applies a slash command across any active engine.
type SlashCommandHandler func(ctx context.Context, sessionID, prompt string, hasNonText bool) (SlashCommandResult, error)

// UserInterjectionHandler notifies an active scheduler (such as Orchestrator during execute)
// when the user sends a follow-up message mid-turn without hard-killing subprocesses.
type UserInterjectionHandler func(sessionID, text string)

// SchedulerHost exposes kernel session, profile, worktree, MCP gateway, and event operations
// to built-in scheduler modules without circular imports.
type SchedulerHost interface {
	StateDir() string
	FindSession(sessionID string) (agentproto.Session, agentproto.Project, bool)
	FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool)
	ChildSessions(parentSessionID string) []agentproto.Session
	UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error)
	ResolveProfile(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error)
	SpawnChildSession(ctx context.Context, opts SpawnChildSessionOptions) (agentproto.Session, error)
	WakeSession(ctx context.Context, sessionID, prompt string, override *agentproto.ExecutionProfile, handoff *agentproto.HandoffBundle) error
	InterruptSession(ctx context.Context, sessionID string) error
	CloseChildSession(ctx context.Context, sessionID string, deleteRecord bool) error
	SessionDiffAndCommands(sessionID string) (unifiedDiff string, recent []agentproto.CommandSummary, touchedFiles []string)
	EmitSchedulerEvent(sessionID string, ev agentproto.SchedulerEventMeta)
	EmitSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta)
	Gateway() MCPGateway
	Worktrees() WorktreeManager
}

// SessionWorkHost is an optional SchedulerHost extension exposing the same live
// background-work overlay as the session index, so schedulers do not treat a
// session that is finishing background work or awaiting a wakeup as idle.
type SessionWorkHost interface {
	SessionHasActiveWork(sessionID string) bool
}

// InternalSteerHost is an optional SchedulerHost extension allowing built-in scheduler modules
// (such as Orchestrator) to deliver hidden scheduler directives (e.g. [plan review due]) into a
// live running turn without creating a visible user chat bubble.
type InternalSteerHost interface {
	InjectInternalSteer(ctx context.Context, sessionID, text string) error
}

// GoalStateEmitter is an optional SchedulerHost extension allowing the Goal module
// to push live GoalState updates (turn increments, elapsed time, auto-pauses, completion)
// directly to subscribed UI clients without waiting for rehydration.
type GoalStateEmitter interface {
	EmitGoalState(sessionID string, goal *agentproto.GoalState)
}
