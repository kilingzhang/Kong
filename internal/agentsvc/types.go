package agentsvc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/resourcediag"
)

// StoreSchemaVersion is the persisted agent_store.json schema version (Schema v2 clean slate).
const StoreSchemaVersion = 2

// Engine / vendor runtime identifiers.
const (
	EngineCodex       = "codex"
	EngineAntigravity = "antigravity"
	EngineClaude      = "claude"
	EngineOpenCode    = "opencode"
	EngineGrok        = "grok"
	EnginePi          = "pi"
	EngineKimi        = "kimi"
	EngineCursor      = "cursor"
)

// Driver family identifiers used by ProviderDriver and ExecutionProfile.Driver.
const (
	DriverCodex  = "codex"
	DriverClaude = "claude"
	DriverACP    = "acp"
	DriverPi     = "pi"
	DriverRemote = "remote"
)

// ExternalCLIDrivers lists managed external coding-agent CLIs in display order.
var ExternalCLIDrivers = []string{EngineClaude, EngineCursor, EnginePi, EngineOpenCode, EngineGrok, EngineKimi}

// IsExternalCLIDriver reports whether driver is one of the external CLI runtimes managed by Service.
func IsExternalCLIDriver(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case EngineClaude, EngineOpenCode, EngineGrok, EnginePi, EngineCursor, EngineKimi:
		return true
	default:
		return false
	}
}

// NormalizeEngine maps raw or empty engine strings to a canonical runtime identifier.
func NormalizeEngine(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EngineAntigravity, "agy", "acp:antigravity", "acp:agy":
		return EngineAntigravity
	case EngineClaude, "claude:default":
		return EngineClaude
	case EngineOpenCode, "acp:opencode":
		return EngineOpenCode
	case EngineGrok, "acp:grok":
		return EngineGrok
	case EnginePi, "acp:pi", "pi:default":
		return EnginePi
	case EngineKimi, "acp:kimi":
		return EngineKimi
	case EngineCursor, "cursor-agent", "acp:cursor":
		return EngineCursor
	default:
		return EngineCodex
	}
}

// DriverAndInstanceForEngine maps a logical engine name to (Driver, ProviderInstanceID).
func DriverAndInstanceForEngine(engine string) (driver, instanceID string) {
	switch NormalizeEngine(engine) {
	case EngineClaude:
		return DriverClaude, "claude:default"
	case EngineAntigravity:
		return DriverACP, "acp:antigravity"
	case EngineOpenCode:
		return DriverACP, "acp:opencode"
	case EngineGrok:
		return DriverACP, "acp:grok"
	case EnginePi:
		return DriverPi, "pi:default"
	case EngineKimi:
		return DriverACP, "acp:kimi"
	case EngineCursor:
		return DriverACP, "acp:cursor"
	default:
		return DriverCodex, "codex:default"
	}
}

// EngineForProfile derives the UI/runtime engine slug from an ExecutionProfile.
func EngineForProfile(p ExecutionProfile) string {
	inst := strings.ToLower(strings.TrimSpace(p.ProviderInstanceID))
	drv := strings.ToLower(strings.TrimSpace(p.Driver))
	switch {
	case drv == DriverClaude || strings.HasPrefix(inst, "claude:"):
		return EngineClaude
	case drv == DriverPi || strings.HasPrefix(inst, "pi:") || inst == "acp:pi":
		return EnginePi
	case inst == "acp:antigravity" || inst == "acp:agy" || drv == EngineAntigravity:
		return EngineAntigravity
	case inst == "acp:opencode" || drv == EngineOpenCode:
		return EngineOpenCode
	case inst == "acp:grok" || drv == EngineGrok:
		return EngineGrok
	case inst == "acp:kimi" || drv == EngineKimi:
		return EngineKimi
	case inst == "acp:cursor" || drv == EngineCursor:
		return EngineCursor
	default:
		return EngineCodex
	}
}

// VendorFamily returns the vendor family identifier used for cross-vendor PreferHeteroAuthor checks.
func VendorFamily(p ExecutionProfile) string {
	inst := strings.ToLower(strings.TrimSpace(p.ProviderInstanceID))
	drv := strings.ToLower(strings.TrimSpace(p.Driver))
	switch {
	case drv == DriverClaude || strings.HasPrefix(inst, "claude:"):
		return DriverClaude
	case drv == DriverPi || strings.HasPrefix(inst, "pi:"):
		return DriverPi
	case drv == DriverACP || strings.HasPrefix(inst, "acp:"):
		if idx := strings.IndexByte(inst, ':'); idx >= 0 && idx+1 < len(inst) {
			return "acp:" + inst[idx+1:]
		}
		return DriverACP
	default:
		return DriverCodex
	}
}

// Built-in semantic ExecutionProfile slot identifiers.
const (
	ProfileSlotInherit    = "inherit"
	ProfileSlotPlanner    = "planner"
	ProfileSlotExecutor   = "executor"
	ProfileSlotVerifier   = "verifier"
	ProfileSlotResearcher = "researcher"
)

// BuiltInProfileSlotIDs lists the 5 standard semantic profile slots in canonical order.
var BuiltInProfileSlotIDs = []string{
	ProfileSlotInherit,
	ProfileSlotPlanner,
	ProfileSlotExecutor,
	ProfileSlotVerifier,
	ProfileSlotResearcher,
}

// IsBuiltInProfileSlot reports whether id is one of the 5 standard semantic profile slots.
func IsBuiltInProfileSlot(id string) bool {
	return slices.Contains(BuiltInProfileSlotIDs, strings.ToLower(strings.TrimSpace(id)))
}

// Session roles & project metadata keys for internal workflows such as Creation Mode and Swarm.
const (
	SessionRoleCreation    = "creation"
	SessionRoleCoordinator = "coordinator"
	SessionRoleWorker      = "worker"
	SessionRoleVerifier    = "verifier"

	ProjectMetaSystemKey = "system"
	CreationProjectName  = "Kong"
)

// Canonical session lineage kinds.
const (
	LineageKindRoot             = "root"
	LineageKindSideChatFleeting = "sidechat_fleeting"
	LineageKindSideChatRetained = "sidechat_retained"
	LineageKindSwarmChild       = "swarm_child"
	LineageKindSubagent         = "subagent"
)

// Canonical RuntimeMode values persisted on Schema v2 sessions.
// Top-level sessions default to RuntimeModeFullAccess ("full-access"), inherited by child sessions.
const (
	RuntimeModeFullAccess     = "full-access"
	RuntimeModeWorkspaceWrite = "workspace-write"
	RuntimeModeReadOnly       = "read-only"

	// CodexSandboxDangerFullAccess is the Codex wire-protocol sandbox string for RuntimeModeFullAccess.
	CodexSandboxDangerFullAccess = "danger-full-access"
)

// NormalizeRuntimeMode maps raw or empty runtime permission strings to a canonical Schema v2 mode.
// Empty values and legacy "danger-full-access" normalize to RuntimeModeFullAccess ("full-access"),
// while preserving explicit "workspace-write" and "read-only" selections.
func NormalizeRuntimeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuntimeModeReadOnly:
		return RuntimeModeReadOnly
	case RuntimeModeWorkspaceWrite:
		return RuntimeModeWorkspaceWrite
	case RuntimeModeFullAccess, CodexSandboxDangerFullAccess, "":
		return RuntimeModeFullAccess
	default:
		return RuntimeModeFullAccess
	}
}

// RuntimeModeToCodexPolicies maps a canonical RuntimeMode to Codex wire (sandbox, approvalPolicy) strings.
func RuntimeModeToCodexPolicies(mode string) (sandboxMode, approvalPolicy string) {
	switch NormalizeRuntimeMode(mode) {
	case RuntimeModeReadOnly:
		return RuntimeModeReadOnly, "on-request"
	case RuntimeModeWorkspaceWrite:
		return RuntimeModeWorkspaceWrite, "on-request"
	default:
		return CodexSandboxDangerFullAccess, "never"
	}
}

// ExecutionProfile binds a logical slot to a concrete provider account, host, model, effort,
// service tier, skills, and quota failover list. RuntimeMode always inherits from the parent session.
type ExecutionProfile struct {
	ID                 string   `json:"id"`                     // "inherit" | "planner" | "executor" | "verifier" | "researcher" | custom ID
	ProviderInstanceID string   `json:"provider_instance_id"`   // e.g. "codex:default" | "claude:work" | "acp:kimi"
	Driver             string   `json:"driver"`                 // "codex" | "claude" | "acp" | "remote"
	ServerID           string   `json:"server_id,omitempty"`    // ""/"local" or remote host ID e.g. "host:linux-gpu"
	Model              string   `json:"model"`                  // e.g. "claude-opus-5-5" | "gpt-5.3-codex-spark"
	Effort             string   `json:"effort,omitempty"`       // "minimal" | "low" | "medium" | "high" | "xhigh" | "max" | "ultrathink"
	ServiceTier        string   `json:"service_tier,omitempty"` // "standard" | "fast"
	ContextWindow      string   `json:"context_window,omitempty"`
	AlwaysThinking     *bool    `json:"always_thinking,omitempty"`
	Ultracode          bool     `json:"ultracode,omitempty"`
	DefaultSkills      []string `json:"default_skills,omitempty"`
	AppendPrompt       string   `json:"append_prompt,omitempty"`
	PreferHeteroAuthor bool     `json:"prefer_hetero_author,omitempty"` // verifier prefers a different vendor than the author under review
	FailoverChain      []string `json:"failover_chain,omitempty"`       // fallback profile IDs on 429 limits or transient outages
}

// Clone returns a deep copy of ExecutionProfile.
func (p ExecutionProfile) Clone() ExecutionProfile {
	p.DefaultSkills = slices.Clone(p.DefaultSkills)
	p.FailoverChain = slices.Clone(p.FailoverChain)
	if p.AlwaysThinking != nil {
		v := *p.AlwaysThinking
		p.AlwaysThinking = &v
	}
	return p
}

// NewUserSelectionProfile constructs a normalized user selection profile for a session.
func NewUserSelectionProfile(engine, model, effort, serviceTier string) ExecutionProfile {
	drv, inst := DriverAndInstanceForEngine(engine)
	return ExecutionProfile{
		ID:                 ProfileSlotInherit,
		ProviderInstanceID: inst,
		Driver:             drv,
		Model:              strings.TrimSpace(model),
		Effort:             strings.TrimSpace(effort),
		ServiceTier:        strings.TrimSpace(serviceTier),
	}
}

// NormalizeExecutionProfile fills missing Driver / ProviderInstanceID defaults on p.
func NormalizeExecutionProfile(p ExecutionProfile) ExecutionProfile {
	out := p.Clone()
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" {
		out.ID = ProfileSlotInherit
	}
	out.Driver = strings.ToLower(strings.TrimSpace(out.Driver))
	out.ProviderInstanceID = strings.TrimSpace(out.ProviderInstanceID)
	out.ServerID = strings.TrimSpace(out.ServerID)
	out.Model = strings.TrimSpace(out.Model)
	out.Effort = strings.TrimSpace(out.Effort)
	out.ServiceTier = strings.TrimSpace(out.ServiceTier)
	out.ContextWindow = strings.TrimSpace(out.ContextWindow)
	if out.Driver == "" && out.ProviderInstanceID != "" {
		low := strings.ToLower(out.ProviderInstanceID)
		switch {
		case strings.HasPrefix(low, "claude:"):
			out.Driver = DriverClaude
		case strings.HasPrefix(low, "pi:"):
			out.Driver = DriverPi
		case strings.HasPrefix(low, "acp:"):
			out.Driver = DriverACP
		case strings.HasPrefix(low, "remote:"):
			out.Driver = DriverRemote
		default:
			out.Driver = DriverCodex
		}
	}
	if out.Driver == "" {
		out.Driver = DriverCodex
	}
	switch out.Driver {
	case EngineAntigravity, EngineOpenCode, EngineGrok, EnginePi, EngineKimi, EngineCursor:
		drv, inst := DriverAndInstanceForEngine(out.Driver)
		out.Driver = drv
		if out.ProviderInstanceID == "" {
			out.ProviderInstanceID = inst
		}
	}
	if out.ProviderInstanceID == "" {
		switch out.Driver {
		case DriverClaude:
			out.ProviderInstanceID = "claude:default"
		case DriverPi:
			out.ProviderInstanceID = "pi:default"
		case DriverACP:
			out.ProviderInstanceID = "acp:antigravity"
		case DriverRemote:
			out.ProviderInstanceID = "remote:default"
		default:
			out.ProviderInstanceID = "codex:default"
		}
	}
	return out
}

// SessionLineage describes parent/fork/swarm ownership and kind for a Schema v2 Session.
type SessionLineage struct {
	ParentSessionID string `json:"parent_session_id,omitempty"`
	ForkedFromID    string `json:"forked_from_id,omitempty"`
	Kind            string `json:"kind"` // "root" | "sidechat_fleeting" | "sidechat_retained" | "swarm_child" | "subagent"
	SwarmID         string `json:"swarm_id,omitempty"`
	Role            string `json:"role,omitempty"` // "coordinator" | "worker" | "verifier" | "creation"
}

// SideChatState consolidates side-chat branching and parent merge-back fields on a Session.
type SideChatState struct {
	ForkPending              bool     `json:"fork_pending,omitempty"`
	ForkedFromParent         bool     `json:"forked_from_parent,omitempty"`
	OwnTurnIDs               []string `json:"own_turn_ids,omitempty"`
	CompletedTurnID          string   `json:"completed_turn_id,omitempty"`
	ContextFraming           string   `json:"context_framing,omitempty"`
	ContextDigest            string   `json:"context_digest,omitempty"`
	ContextDelivered         bool     `json:"context_delivered,omitempty"`
	MergeBackPending         bool     `json:"merge_back_pending,omitempty"`
	MergeBackDigest          string   `json:"merge_back_digest,omitempty"`
	MergeBackSourceSessionID string   `json:"merge_back_source_session_id,omitempty"`
	MergeBackPrefix          string   `json:"merge_back_prefix,omitempty"`
	MergeBackPrefixes        []string `json:"merge_back_prefixes,omitempty"`
	MergedBackAt             *int64   `json:"merged_back_at,omitempty"`
}

// Clone returns a deep copy of SideChatState.
func (sc *SideChatState) Clone() *SideChatState {
	if sc == nil {
		return nil
	}
	cp := *sc
	cp.OwnTurnIDs = slices.Clone(sc.OwnTurnIDs)
	cp.MergeBackPrefixes = slices.Clone(sc.MergeBackPrefixes)
	if sc.MergedBackAt != nil {
		v := *sc.MergedBackAt
		cp.MergedBackAt = &v
	}
	return &cp
}

// ProviderSubagentMeta holds structured metadata for provider-native or app-owned subagent sessions.
type ProviderSubagentMeta struct {
	Origin                 string `json:"origin,omitempty"` // "provider_native" | "app_owned"
	Status                 string `json:"status,omitempty"`
	SubagentID             string `json:"subagent_id,omitempty"`
	AgentPath              string `json:"agent_path,omitempty"`
	Role                   string `json:"role,omitempty"`
	ParentThreadID         string `json:"parent_thread_id,omitempty"`
	ParentTurn             string `json:"parent_turn_id,omitempty"`
	Prompt                 string `json:"prompt,omitempty"`
	Result                 string `json:"result,omitempty"`
	StartedAt              *int64 `json:"started_at,omitempty"`
	CompletedAt            *int64 `json:"completed_at,omitempty"`
	WorktreePath           string `json:"worktree_path,omitempty"`
	Branch                 string `json:"branch,omitempty"`
	RemoteEnvironmentID    string `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel string `json:"remote_environment_label,omitempty"`
	RemoteThreadID         string `json:"remote_thread_id,omitempty"`
}

// Clone returns a deep copy of ProviderSubagentMeta.
func (m *ProviderSubagentMeta) Clone() *ProviderSubagentMeta {
	if m == nil {
		return nil
	}
	cp := *m
	if m.StartedAt != nil {
		v := *m.StartedAt
		cp.StartedAt = &v
	}
	if m.CompletedAt != nil {
		v := *m.CompletedAt
		cp.CompletedAt = &v
	}
	return &cp
}

// GoalState holds cross-engine Goal & budget state inside SessionSchedulers.
type GoalState struct {
	Status          string `json:"status"` // "active" | "paused" | "completed" | "blocked" | "usage_limited" | "budget_limited"
	Objective       string `json:"objective"`
	MaxTurns        int    `json:"max_turns,omitempty"`
	MaxTokens       int64  `json:"max_tokens,omitempty"`
	DeadlineUnix    int64  `json:"deadline_unix,omitempty"`
	UsedTurns       int    `json:"used_turns"`
	UsedTokens      int64  `json:"used_tokens"`
	TimeUsedSeconds int64  `json:"time_used_seconds,omitempty"`
	CreatedAt       int64  `json:"created_at,omitempty"`
	UpdatedAt       int64  `json:"updated_at,omitempty"`
}

// Clone returns a deep copy of GoalState.
func (g *GoalState) Clone() *GoalState {
	if g == nil {
		return nil
	}
	cp := *g
	return &cp
}

// OrchestratorState holds single-session Planner <-> Executor relay state inside SessionSchedulers.
type OrchestratorState struct {
	Enabled                 bool   `json:"enabled"`
	Phase                   string `json:"phase"` // "plan" | "execute" | "plan_review"
	PlannerSlot             string `json:"planner_slot,omitempty"`
	ExecutorSlot            string `json:"executor_slot,omitempty"`
	ActivePlan              string `json:"active_plan,omitempty"`
	InvocationsSinceHandoff int    `json:"invocations_since_handoff"`
	ConsecutiveCmdFailures  int    `json:"consecutive_cmd_failures"`
}

// Clone returns a deep copy of OrchestratorState.
func (o *OrchestratorState) Clone() *OrchestratorState {
	if o == nil {
		return nil
	}
	cp := *o
	return &cp
}

// SwarmBinding binds a coordinator or worker session to a Swarm collaboration board.
type SwarmBinding struct {
	SwarmID                string `json:"swarm_id"`
	MemberName             string `json:"member_name"`
	Archetype              string `json:"archetype,omitempty"` // "research" | "scoped_edit" | "complex_module" | "verify"
	Mode                   string `json:"mode"`                // "adaptive" | "strict"
	CoordinatorPassthrough bool   `json:"coordinator_passthrough,omitempty"`
	PriorOrchestratorOn    bool   `json:"prior_orchestrator_on,omitempty"`
	LastReadSeq            int64  `json:"last_read_seq"`
	LastParkBlockedSeq     int64  `json:"last_park_blocked_seq"`
}

// Clone returns a deep copy of SwarmBinding.
func (sw *SwarmBinding) Clone() *SwarmBinding {
	if sw == nil {
		return nil
	}
	cp := *sw
	return &cp
}

// SessionSchedulers holds all three orthogonal built-in scheduler states.
// When all three pointers are nil (default), the session runs in standard single-model mode.
type SessionSchedulers struct {
	Goal         *GoalState         `json:"goal,omitempty"`
	Orchestrator *OrchestratorState `json:"orchestrator,omitempty"`
	Swarm        *SwarmBinding      `json:"swarm,omitempty"`
}

// Clone returns a deep copy of SessionSchedulers.
func (sc SessionSchedulers) Clone() SessionSchedulers {
	return SessionSchedulers{
		Goal:         sc.Goal.Clone(),
		Orchestrator: sc.Orchestrator.Clone(),
		Swarm:        sc.Swarm.Clone(),
	}
}

// ProviderThreadBinding binds a Kong Session to one native vendor thread.
type ProviderThreadBinding struct {
	Ref                    string `json:"ref"`
	ProviderInstanceID     string `json:"provider_instance_id"`
	Driver                 string `json:"driver"`
	ServerID               string `json:"server_id,omitempty"`
	NativeThreadID         string `json:"native_thread_id"`
	ThreadReadToolAttached bool   `json:"thread_read_tool_attached,omitempty"`
	CreatedAt              int64  `json:"created_at"`
}

// ProjectScript defines a user-configured shell command associated with a Project.
type ProjectScript struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Command             string `json:"command"`
	Icon                string `json:"icon,omitempty"`
	RunOnWorktreeCreate bool   `json:"run_on_worktree_create,omitempty"`
	Async               bool   `json:"async,omitempty"`
}

// NormalizeProjectScriptIcon maps raw icon identifiers to the supported 6-icon set.
func NormalizeProjectScriptIcon(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "play", "test", "lint", "configure", "build", "debug":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "play"
	}
}

// InferProjectScriptIcon chooses an icon from a script's name or command.
func InferProjectScriptIcon(name, command string) string {
	s := strings.ToLower(strings.TrimSpace(name) + " " + strings.TrimSpace(command))
	switch {
	case strings.Contains(s, "test") || strings.Contains(s, "vitest") || strings.Contains(s, "jest") || strings.Contains(s, "pytest"):
		return "test"
	case strings.Contains(s, "lint") || strings.Contains(s, "check") || strings.Contains(s, "typecheck") || strings.Contains(s, "vet") || strings.Contains(s, "fmt"):
		return "lint"
	case strings.Contains(s, "build") || strings.Contains(s, "compile") || strings.Contains(s, "bundle"):
		return "build"
	case strings.Contains(s, "debug") || strings.Contains(s, "inspect"):
		return "debug"
	case strings.Contains(s, "setup") || strings.Contains(s, "config") || strings.Contains(s, "install") || strings.Contains(s, "gen"):
		return "configure"
	default:
		return "play"
	}
}

// Project represents a workspace folder tracked by Kong for Agent sessions.
type Project struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	RootPath   string            `json:"root_path"`
	CreatedAt  int64             `json:"created_at"`
	UpdatedAt  int64             `json:"updated_at"`
	PinnedAt   *int64            `json:"pinned_at,omitempty"`
	ArchivedAt *int64            `json:"archived_at,omitempty"`
	Meta                  map[string]string `json:"meta,omitempty"`
	Scripts               []ProjectScript   `json:"scripts,omitempty"`
	TrackedRepos          []string          `json:"tracked_repos,omitempty"`
	WorktreeLayoutCommand string            `json:"worktree_layout_command,omitempty"`
}

// IsCreation reports whether the project is the internal Creation Mode system workspace.
func (p Project) IsCreation() bool {
	return p.Meta != nil && p.Meta[ProjectMetaSystemKey] == SessionRoleCreation
}

// Session represents a Schema v2 multi-engine conversational Agent session tied to a Project.
type Session struct {
	ID                   string                  `json:"id"`
	ProjectID            string                  `json:"project_id"`
	Title                string                  `json:"title,omitempty"`
	TitleAuto            bool                    `json:"title_auto,omitempty"`
	Branch               string                  `json:"branch,omitempty"`
	TitlePending         bool                    `json:"title_pending,omitempty"`
	Lineage              SessionLineage          `json:"lineage"`
	SideChat             *SideChatState          `json:"side_chat,omitempty"`
	ProviderSubagent     *ProviderSubagentMeta   `json:"provider_subagent,omitempty"`
	UserSelection        ExecutionProfile        `json:"user_selection"`
	RuntimeMode          string                  `json:"runtime_mode"` // NormalizeRuntimeMode("") == "full-access"; child sessions inherit it
	WorktreeLeaseID      string                  `json:"worktree_lease_id,omitempty"`
	WorktreePath         string                  `json:"worktree_path,omitempty"`
	TaskFolderRoot       string                  `json:"task_folder_root,omitempty"`
	ScheduledTaskID      string                  `json:"scheduled_task_id,omitempty"`
	ProviderThreads       []ProviderThreadBinding `json:"provider_threads"`
	ActiveThreadRef       string                  `json:"active_thread_ref"`
	PendingHandoff        *PendingHandoffState    `json:"pending_handoff,omitempty"`
	OpeningThreadReadTool *bool                   `json:"-"`
	Schedulers           SessionSchedulers       `json:"schedulers,omitempty"`
	ResourceProtection           *ResourceProtection     `json:"resource_protection,omitempty"`
	Status               string                  `json:"status"` // "idle" | "running" | "error" | "interrupted" | "archived"
	InterruptedByRestart bool                    `json:"interrupted_by_restart,omitempty"`
	AwaitingInput        bool                    `json:"awaiting_input,omitempty"`
	HasUnread            bool                    `json:"has_unread,omitempty"`
	LastUnreadKey        string                  `json:"last_unread_key,omitempty"`
	AckedUnreadKey       string                  `json:"acked_unread_key,omitempty"`
	MessageCount         int                     `json:"message_count,omitempty"`
	PendingCount                 int                     `json:"pendingCount,omitempty"`
	PendingApprovalCount         int                     `json:"pendingApprovalCount,omitempty"`
	BackgroundTaskCount          int                     `json:"background_task_count,omitempty"`
	BackgroundTaskStalledSinceMs int64                   `json:"background_task_stalled_since_ms,omitempty"`
	BackgroundWakeupPending      bool                    `json:"background_wakeup_pending,omitempty"`
	PinnedAt                     *int64                  `json:"pinned_at,omitempty"`
	PinOrderKey          string                  `json:"pin_order_key,omitempty"`
	TurnStartedAt        *int64                  `json:"turn_started_at,omitempty"`
	SettledAt            *int64                  `json:"settled_at,omitempty"`
	LastSettledAt        *int64                  `json:"last_settled_at,omitempty"`
	CreatedAt            int64                   `json:"created_at"`
	UpdatedAt            int64                   `json:"updated_at"`
	ArchivedAt           *int64                  `json:"archived_at,omitempty"`
	LastError            string                  `json:"last_error,omitempty"`
}

// HasActiveWork reports whether the session currently has an active turn,
// finite background tasks, or a pending post-task wakeup handoff.
func (s Session) HasActiveWork() bool {
	return s.Status == "running" || s.BackgroundTaskCount > 0 || s.BackgroundWakeupPending
}

// ActiveThread returns the currently active ProviderThreadBinding if bound.
func (s Session) ActiveThread() (ProviderThreadBinding, bool) {
	if s.ActiveThreadRef != "" {
		for _, pt := range s.ProviderThreads {
			if pt.Ref == s.ActiveThreadRef {
				return pt, true
			}
		}
	}
	if len(s.ProviderThreads) > 0 {
		return s.ProviderThreads[len(s.ProviderThreads)-1], true
	}
	return ProviderThreadBinding{}, false
}

// ActiveNativeThreadID returns the active native provider thread ID, or "" if unbound.
func (s Session) ActiveNativeThreadID() string {
	pt, ok := s.ActiveThread()
	if !ok {
		return ""
	}
	return strings.TrimSpace(pt.NativeThreadID)
}

// HasNativeThreadID reports whether nativeID matches any bound ProviderThread on s.
func (s Session) HasNativeThreadID(nativeID string) bool {
	want := strings.TrimSpace(nativeID)
	if want == "" {
		return false
	}
	for _, pt := range s.ProviderThreads {
		if pt.NativeThreadID == want {
			return true
		}
	}
	return false
}

// NativeThreadIDForInstance returns the most recent native thread bound to (driver, instanceID, serverID).
func (s Session) NativeThreadIDForInstance(driver, instanceID, serverID string) (ProviderThreadBinding, bool) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	inst := strings.TrimSpace(instanceID)
	normSrv := func(raw string) string {
		t := strings.TrimSpace(raw)
		if strings.EqualFold(t, "local") {
			return ""
		}
		return t
	}
	srv := normSrv(serverID)
	for i := len(s.ProviderThreads) - 1; i >= 0; i-- {
		pt := s.ProviderThreads[i]
		if strings.ToLower(pt.Driver) == drv &&
			(inst == "" || pt.ProviderInstanceID == inst) &&
			normSrv(pt.ServerID) == srv &&
			pt.NativeThreadID != "" {
			return pt, true
		}
	}
	return ProviderThreadBinding{}, false
}

// NativeThreadIDForEngine returns the most recent native thread ID bound to engine on s, or "" if none exists.
func (s Session) NativeThreadIDForEngine(engine string) string {
	drv, inst := DriverAndInstanceForEngine(engine)
	if drv == DriverCodex || drv == DriverClaude || drv == DriverPi {
		// Allow any instance of the same vendor driver on the same host (e.g. default or custom instance).
		inst = ""
	}
	if pt, ok := s.NativeThreadIDForInstance(drv, inst, s.UserSelection.ServerID); ok {
		return strings.TrimSpace(pt.NativeThreadID)
	}
	return ""
}

// DistinctProviderEngines returns the deduplicated normalized engines recorded in ProviderThreads
// (plus EffectiveEngine when non-empty), preserving first-seen order.
func (s Session) DistinctProviderEngines() []string {
	seen := make(map[string]bool, len(s.ProviderThreads)+1)
	out := make([]string, 0, len(s.ProviderThreads)+1)
	add := func(eng string) {
		norm := NormalizeEngine(eng)
		if norm == "" || seen[norm] {
			return
		}
		seen[norm] = true
		out = append(out, norm)
	}
	for _, pt := range s.ProviderThreads {
		if strings.TrimSpace(pt.NativeThreadID) == "" && strings.TrimSpace(pt.Driver) == "" {
			continue
		}
		add(EngineForProfile(ExecutionProfile{
			Driver:             pt.Driver,
			ProviderInstanceID: pt.ProviderInstanceID,
			ServerID:           pt.ServerID,
		}))
	}
	if len(out) > 0 || s.MessageCount > 0 || strings.TrimSpace(s.UserSelection.Driver) != "" {
		add(s.EffectiveEngine())
	}
	return out
}

// BindProviderThread idempotently records or activates a native provider thread on s.
func (s *Session) BindProviderThread(driver, instanceID, serverID, nativeThreadID string, createdAt int64) ProviderThreadBinding {
	nativeThreadID = strings.TrimSpace(nativeThreadID)
	if nativeThreadID == "" {
		if s.ProviderThreads == nil {
			s.ProviderThreads = []ProviderThreadBinding{}
		}
		return ProviderThreadBinding{}
	}
	norm := NormalizeExecutionProfile(ExecutionProfile{
		Driver:             driver,
		ProviderInstanceID: instanceID,
		ServerID:           serverID,
	})
	for i := range s.ProviderThreads {
		if s.ProviderThreads[i].NativeThreadID == nativeThreadID && s.ProviderThreads[i].Driver == norm.Driver {
			if norm.ProviderInstanceID != "" {
				s.ProviderThreads[i].ProviderInstanceID = norm.ProviderInstanceID
			}
			s.ProviderThreads[i].ServerID = norm.ServerID
			s.ActiveThreadRef = s.ProviderThreads[i].Ref
			return s.ProviderThreads[i]
		}
	}
	ref := fmt.Sprintf("pt-%d", len(s.ProviderThreads)+1)
	for {
		collision := false
		for _, existing := range s.ProviderThreads {
			if existing.Ref == ref {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
		ref += "x"
	}
	if createdAt <= 0 {
		createdAt = s.UpdatedAt
		if createdAt <= 0 {
			createdAt = s.CreatedAt
		}
	}
	threadReadAttached := s.SessionAlwaysNeedsThreadReadTool()
	if s.OpeningThreadReadTool != nil {
		threadReadAttached = *s.OpeningThreadReadTool
	}
	binding := ProviderThreadBinding{
		Ref:                    ref,
		ProviderInstanceID:     norm.ProviderInstanceID,
		Driver:                 norm.Driver,
		ServerID:               norm.ServerID,
		NativeThreadID:         nativeThreadID,
		ThreadReadToolAttached: threadReadAttached,
		CreatedAt:              createdAt,
	}
	s.ProviderThreads = append(s.ProviderThreads, binding)
	s.ActiveThreadRef = ref
	return binding
}

// SetActiveNativeThreadID binds nativeThreadID using s.UserSelection (or clears the active binding when empty).
func (s *Session) SetActiveNativeThreadID(nativeThreadID string) {
	if strings.TrimSpace(nativeThreadID) == "" {
		s.ClearActiveProviderThread()
		return
	}
	s.BindProviderThread(s.UserSelection.Driver, s.UserSelection.ProviderInstanceID, s.UserSelection.ServerID, nativeThreadID, 0)
}

// ClearActiveProviderThread clears ActiveThreadRef and removes the active binding (e.g. on thread reset).
func (s *Session) ClearActiveProviderThread() {
	if s.ActiveThreadRef == "" {
		s.ProviderThreads = []ProviderThreadBinding{}
		return
	}
	ref := s.ActiveThreadRef
	s.ActiveThreadRef = ""
	filtered := make([]ProviderThreadBinding, 0, len(s.ProviderThreads))
	for _, pt := range s.ProviderThreads {
		if pt.Ref != ref {
			filtered = append(filtered, pt)
		}
	}
	s.ProviderThreads = filtered
	if len(s.ProviderThreads) > 0 {
		s.ActiveThreadRef = s.ProviderThreads[len(s.ProviderThreads)-1].Ref
	}
}

// EffectiveEngine returns the canonical UI/runtime engine slug ("codex", "claude", "antigravity", ...).
func (s Session) EffectiveEngine() string {
	return EngineForProfile(s.UserSelection)
}

// EnsureSideChatState returns s.SideChat, allocating it on demand if nil.
func (s *Session) EnsureSideChatState() *SideChatState {
	if s.SideChat == nil {
		s.SideChat = &SideChatState{}
	}
	return s.SideChat
}

// IsCreation reports whether the session runs the internal Creation Mode agent role.
func (s Session) IsCreation() bool {
	return s.Lineage.Role == SessionRoleCreation
}

// IsSideChat reports whether the session is a fleeting or retained side chat.
func (s Session) IsSideChat() bool {
	return s.Lineage.Kind == LineageKindSideChatFleeting || s.Lineage.Kind == LineageKindSideChatRetained
}

// IsRetainedSideChat reports whether the session is a promoted/retained side chat branch.
func (s Session) IsRetainedSideChat() bool {
	return s.Lineage.Kind == LineageKindSideChatRetained
}

// IsSwarmChild reports whether the session is a child worker spawned by Swarm.
func (s Session) IsSwarmChild() bool {
	return s.Lineage.Kind == LineageKindSwarmChild
}

// SessionAlwaysNeedsThreadReadTool reports whether the session's lineage or portable side-chat
// context requires `kong_thread_read` from Turn 1 across every native thread.
func (s Session) SessionAlwaysNeedsThreadReadTool() bool {
	if s.IsSideChat() {
		return true
	}
	if strings.TrimSpace(s.Lineage.ForkedFromID) != "" {
		return true
	}
	if s.SideChat != nil && strings.TrimSpace(s.SideChat.ContextDigest) != "" {
		return true
	}
	return false
}

// NeedsThreadReadTool reports whether the active/opening native thread should expose the lazy
// `kong_thread_read` MCP tool. Tool exposure is pinned per native thread at thread creation time
// (via ProviderThreadBinding.ThreadReadToolAttached) so resuming an existing thread never mutates
// its MCP tool catalog or invalidates its prompt KV cache.
func (s Session) NeedsThreadReadTool() bool {
	if s.SessionAlwaysNeedsThreadReadTool() {
		return true
	}
	if s.OpeningThreadReadTool != nil {
		return *s.OpeningThreadReadTool
	}
	if pt, ok := s.ActiveThread(); ok && strings.TrimSpace(pt.NativeThreadID) != "" {
		return pt.ThreadReadToolAttached
	}
	return false
}

// IsSubagent reports whether the session is a provider-native or app-owned subagent child.
func (s Session) IsSubagent() bool {
	return s.ProviderSubagent != nil || s.Lineage.Kind == LineageKindSubagent
}

// IsHiddenChild reports whether the session is hidden from top-level sidebar/switcher lists.
func (s Session) IsHiddenChild() bool {
	return s.IsSideChat() || s.IsSubagent() || s.IsSwarmChild()
}

// IsProviderNativeSubagent reports whether the session is a provider-managed subagent thread.
func (s Session) IsProviderNativeSubagent() bool {
	if !s.IsSubagent() {
		return false
	}
	if s.ProviderSubagent == nil {
		return true
	}
	return s.ProviderSubagent.Origin == "" || s.ProviderSubagent.Origin == SubagentOriginProviderNative
}

// HasActiveSchedulers reports whether any of Goal, Orchestrator, or Swarm is active on s.
func (s Session) HasActiveSchedulers() bool {
	if s.Schedulers.Goal != nil && NormalizeThreadGoalStatus(s.Schedulers.Goal.Status) == "active" {
		return true
	}
	if s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled {
		return true
	}
	if s.Schedulers.Swarm != nil && s.Schedulers.Swarm.SwarmID != "" {
		return true
	}
	return false
}

// CommandSummary summarizes a recent shell command execution for cross-phase / cross-vendor handoff.
type CommandSummary struct {
	Command    string `json:"command"`
	Cwd        string `json:"cwd,omitempty"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	StderrTail string `json:"stderr_tail,omitempty"`
}

// HandoffBundle carries bounded workspace context (UnifiedDiff <= 64 KiB, CommandSummary tails <= 8 KiB each)
// across vendor switches, Orchestrator phase flips, and Verifier reviews without sharing private vendor reasoning tokens.
type HandoffBundle struct {
	Kind            string           `json:"kind"` // "user_switch" | "plan_to_exec" | "exec_to_review" | "to_verifier" | "failover"
	Instruction     string           `json:"instruction,omitempty"`
	UnifiedDiff     string           `json:"unified_diff,omitempty"`
	RecentCommands  []CommandSummary `json:"recent_commands,omitempty"`
	TouchedFiles    []string         `json:"touched_files,omitempty"`
	UserQueuedDelta []string         `json:"user_queued_delta,omitempty"`
}

// ToolDescriptor describes a dynamically scoped internal MCP or Codex control tool.
type ToolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// EventKindProviderSwitch identifies a chronological user-initiated cross-engine switch notice card.
const EventKindProviderSwitch = "provider_switch"

// PendingHandoffState tracks a deferred cross-engine context handoff (for example when the first
// message sent after switching engines is a native slash command such as /compact or /clear,
// which cannot carry inline handoff context ahead of the command).
type PendingHandoffState struct {
	FromEngine          string `json:"from_engine,omitempty"`
	ToEngine            string `json:"to_engine,omitempty"`
	ReturningToExisting bool   `json:"returning_to_existing,omitempty"`
	Strategy            string `json:"strategy,omitempty"`
	CreatedAtMs         int64  `json:"created_at_ms,omitempty"`
}

// SchedulerEventMeta describes a chronological 26pt scheduler_event timeline card
// (phase handoff, 2-failure escalation, soft-gate notice, goal pause/complete, failover).
type SchedulerEventMeta struct {
	Module       string `json:"module"`                // "goal" | "orchestrator" | "swarm" | "switch"
	EventKind    string `json:"event_kind"`            // "phase_handoff" | "two_failure_escalation" | "soft_gate" | "goal_paused" | "goal_completed" | "failover"
	ReasonCode   string `json:"reason_code,omitempty"` // structured fixed-flow code for localized UI rendering
	FromPhase    string `json:"from_phase,omitempty"`
	ToPhase      string `json:"to_phase,omitempty"`
	FromSlot     string `json:"from_slot,omitempty"`
	ToSlot       string `json:"to_slot,omitempty"`
	StepCount    int    `json:"step_count,omitempty"`    // invocations since handoff when event emitted
	StepCadence  int    `json:"step_cadence,omitempty"`  // configured review cadence threshold
	FailureCount int    `json:"failure_count,omitempty"` // consecutive command failures
	Title        string `json:"title"`
	Detail       string `json:"detail,omitempty"`
	TargetTurnID string `json:"target_turn_id,omitempty"`
	TargetSeq    int64  `json:"target_seq,omitempty"`
	CreatedAtMs  int64  `json:"created_at_ms,omitempty"`
	ResourceUsage *resourcediag.Exceedance `json:"resource_usage,omitempty"`
}

// SwarmTask describes one task entry inside a narrator-free Swarm plan.json.
type SwarmTask struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Assignee string `json:"assignee,omitempty"`
	Status   string `json:"status,omitempty"`
}

// SwarmThreadMeta describes a named channel/thread inside a Swarm plan.json.
type SwarmThreadMeta struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SwarmPlan represents the static narrator-free plan.json written by the Coordinator.
type SwarmPlan struct {
	Goal    string            `json:"goal"`
	Mode    string            `json:"mode,omitempty"` // "adaptive" | "strict"
	Tasks   []SwarmTask       `json:"tasks,omitempty"`
	Threads []SwarmThreadMeta `json:"threads,omitempty"`
}

// SwarmMemberStatus summarizes derived live state for one Swarm member on the board.
type SwarmMemberStatus struct {
	Name            string           `json:"name"`
	SessionID       string           `json:"session_id"`
	Role            string           `json:"role"`                // "coordinator" | "worker" | "verifier"
	Archetype       string           `json:"archetype,omitempty"` // "research" | "scoped_edit" | "complex_module" | "verify"
	DerivedStatus   string           `json:"derived_status"`      // "working" | "waiting_on_coordinator" | "needs_you" | "idle" | "done" | "killed"
	Profile         ExecutionProfile `json:"profile"`
	WorktreeLeaseID string           `json:"worktree_lease_id,omitempty"`
	SpawnedBy       string           `json:"spawned_by,omitempty"`
	LastSeq         int64            `json:"last_seq,omitempty"`
	OrcPromoted     bool             `json:"orc_promoted,omitempty"`
}

// SwarmBoardMessage is one monotonic #seq entry from board.jsonl.
type SwarmBoardMessage struct {
	Seq             int64    `json:"seq"`
	SwarmID         string   `json:"swarm_id,omitempty"`
	Sender          string   `json:"sender"`
	SenderSessionID string   `json:"sender_session_id,omitempty"`
	Kind            string   `json:"kind,omitempty"` // "message" | "brief" | "done" | "alert"
	Text            string   `json:"text"`
	Mentions        []string `json:"mentions,omitempty"`
	Done            bool     `json:"done,omitempty"`
	ScreenshotPath  string   `json:"screenshot_path,omitempty"`
	ScreenshotTitle string   `json:"screenshot_title,omitempty"`
	CreatedAtMs     int64    `json:"created_at_ms"`
}

// SwarmBoardDelta carries a cursor-paged (after_seq, <= 32 KiB/frame) Swarm board update.
type SwarmBoardDelta struct {
	SwarmID              string              `json:"swarm_id"`
	AfterSeq             int64               `json:"after_seq"`
	LastSeq              int64               `json:"last_seq"`
	HasMore              bool                `json:"has_more,omitempty"`
	Plan                 *SwarmPlan          `json:"plan,omitempty"`
	Members              []SwarmMemberStatus `json:"members,omitempty"`
	Messages             []SwarmBoardMessage `json:"messages,omitempty"`
	NeedsYouReason       string              `json:"needs_you_reason,omitempty"`
	WaitingOnCoordinator []string            `json:"waiting_on_coordinator,omitempty"`
}

// ThreadAttachmentMeta describes an attachment record on a Codex thread.
type ThreadAttachmentMeta struct {
	ID             string          `json:"id"`
	AttachmentType string          `json:"attachmentType"`
	IdentityKey    string          `json:"identityKey"`
	CreatedAt      int64           `json:"createdAt"`
	Payload        json.RawMessage `json:"payload"`
}

// ThreadAttachmentOwnerMeta identifies a thread owning an attachment identity.
type ThreadAttachmentOwnerMeta struct {
	ThreadID string `json:"threadId"`
	Archived bool   `json:"archived"`
}

// ForkSessionOptions configures forking a thread into a new child session.
type ForkSessionOptions struct {
	SessionID       string `json:"session_id"`
	LastTurnID      string `json:"last_turn_id,omitempty"`
	ExcludeTurns    bool   `json:"exclude_turns,omitempty"`
	Title           string `json:"title,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	RuntimeMode     string `json:"runtime_mode,omitempty"`
}

// CreateSideChatOptions configures a side chat opened beside a parent session.
type CreateSideChatOptions struct {
	ParentSessionID string `json:"parent_session_id"`
	Title           string `json:"title,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	RuntimeMode     string `json:"runtime_mode,omitempty"`
}

// Subagent origin and lifecycle status constants aligned with T3 Code orchestration contracts.
const (
	SubagentOriginProviderNative = "provider_native"
	SubagentOriginAppOwned       = "app_owned"

	SubagentStatusSpawning    = "spawning"
	SubagentStatusRunning     = "running"
	SubagentStatusWaiting     = "waiting"
	SubagentStatusCompleted   = "completed"
	SubagentStatusFailed      = "failed"
	SubagentStatusInterrupted = "interrupted"
)

// IsSubagentActiveStatus reports whether status represents an in-flight subagent.
func IsSubagentActiveStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case SubagentStatusSpawning, SubagentStatusRunning, SubagentStatusWaiting:
		return true
	default:
		return false
	}
}

// IsSubagentSettledStatus reports whether status represents a finished subagent.
func IsSubagentSettledStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case SubagentStatusCompleted, SubagentStatusFailed, SubagentStatusInterrupted:
		return true
	default:
		return false
	}
}

// UpsertSubagentSessionOptions creates or updates a hidden child session for a subagent thread.
type UpsertSubagentSessionOptions struct {
	ParentSessionID        string
	ParentThreadID         string
	ParentTurnID           string
	ThreadID               string
	SubagentID             string
	AgentPath              string
	Role                   string
	Title                  string
	Origin                 string
	Status                 string
	Model                  string
	ReasoningEffort        string
	Prompt                 string
	Result                 string
	StartedAtMs            int64
	CompletedAtMs          int64
	WorktreePath           string
	Branch                 string
	RemoteEnvironmentID    string
	RemoteEnvironmentLabel string
	RemoteThreadID         string
}

// ReviewStartOptions configures starting a native Codex code review on a session thread.
type ReviewStartOptions struct {
	SessionID    string `json:"session_id"`
	TargetKind   string `json:"target_kind,omitempty"` // "uncommittedChanges", "baseBranch", "commit", "custom"
	Branch       string `json:"branch,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	CommitTitle  string `json:"commit_title,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// ThreadGoalSetOptions creates or updates a session goal.
type ThreadGoalSetOptions struct {
	SessionID    string `json:"session_id"`
	Objective    string `json:"objective,omitempty"`
	Status       string `json:"status,omitempty"`
	MaxTurns     int    `json:"max_turns,omitempty"`
	TokenBudget  *int64 `json:"token_budget,omitempty"`
	DeadlineUnix int64  `json:"deadline_unix,omitempty"`
	ClearBudget  bool   `json:"clear_budget,omitempty"`
}

// SessionSelectionUpdate specifies fields to persist on a session's UserSelection.
type SessionSelectionUpdate struct {
	Engine             string
	ProviderInstanceID string
	Model              string
	Effort             string
	ServiceTier        string
	ContextWindow      string
	AlwaysThinking     *bool
	Ultracode          *bool
}

// ThreadMetadataPatch updates stored Git metadata on a thread.
type ThreadMetadataPatch struct {
	SessionID      string  `json:"session_id"`
	Branch         *string `json:"branch,omitempty"`
	ClearBranch    bool    `json:"clear_branch,omitempty"`
	OriginURL      *string `json:"origin_url,omitempty"`
	ClearOriginURL bool    `json:"clear_origin_url,omitempty"`
	SHA            *string `json:"sha,omitempty"`
	ClearSHA       bool    `json:"clear_sha,omitempty"`
}

// ThreadImportRecord captures normalized metadata for importing upstream provider threads.
type ThreadImportRecord struct {
	ThreadID        string
	ForkedFromID    string
	ParentThreadID  string
	IsSubagent      bool
	AgentPath       string
	Role            string
	Title           string
	TitleAuto       bool
	Model           string
	ReasoningEffort string
	CreatedAtMs     int64
	UpdatedAtMs     int64
	Archived        bool
	Status          string
}

// ExternalThreadCandidate describes one upstream provider conversation available to import into Kong.
type ExternalThreadCandidate struct {
	ThreadID        string `json:"thread_id"`
	Title           string `json:"title"`
	Preview         string `json:"preview,omitempty"`
	Model           string `json:"model,omitempty"`
	CreatedAtMs     int64  `json:"created_at_ms,omitempty"`
	UpdatedAtMs     int64  `json:"updated_at_ms,omitempty"`
	Archived        bool   `json:"archived,omitempty"`
	AlreadyImported bool   `json:"already_imported,omitempty"`
}

// IndexSnapshot is the project/session index synchronized across daemon clients.
type IndexSnapshot struct {
	Projects         []Project          `json:"projects"`
	Sessions         []Session          `json:"sessions"`
	ArchivedSessions []Session          `json:"archived_sessions,omitempty"`
	Profiles         []ExecutionProfile `json:"profiles,omitempty"`
	Revision         uint64             `json:"revision"`
}

// FirstUserMessagesBatchLimit bounds the number of sessions in a preview request.
const FirstUserMessagesBatchLimit = 16

// FirstUserMessagesResult contains previews keyed by session ID. A nil entry
// means the session has no user message. Missing entries can be retried.
type FirstUserMessagesResult struct {
	Items map[string]*TurnItem `json:"items"`
}

// ModelOption describes an available provider model and its reasoning efforts.
type ModelOption struct {
	ID                     string            `json:"id"`
	Model                  string            `json:"model"`
	DisplayName            string            `json:"display_name"`
	IsDefault              bool              `json:"is_default"`
	Status                 string            `json:"status,omitempty"`      // "current" | "legacy"
	Badge                  string            `json:"badge,omitempty"`       // e.g. "new"
	ReleasedAt             string            `json:"released_at,omitempty"` // YYYY-MM-DD
	IsCustom               bool              `json:"is_custom,omitempty"`
	DefaultReasoningEffort string            `json:"default_reasoning_effort,omitempty"`
	SupportedEfforts       []string          `json:"supported_efforts,omitempty"`
	EffortLabels           map[string]string `json:"effort_labels,omitempty"`
	EffortMap              map[string]string `json:"effort_map,omitempty"` // UI effort -> wire effort ("" means prompt-injected / null)
	InputModalities        []string          `json:"input_modalities,omitempty"`
	ServiceTiers           []string          `json:"service_tiers"`
	ContextWindows         []string          `json:"context_windows,omitempty"`
	DefaultContextWindow   string            `json:"default_context_window,omitempty"`
	ModelSuffixes          map[string]string `json:"model_suffixes,omitempty"` // contextWindow id -> model suffix e.g. "1m":"[1m]"
	FixedContextTokens     int64             `json:"fixed_context_tokens,omitempty"`
	SupportsThinkingToggle bool              `json:"supports_thinking_toggle,omitempty"`
	SupportsUltracode      bool              `json:"supports_ultracode,omitempty"`
	MinCLIVersion          string            `json:"min_cli_version,omitempty"`
	MaxCLIVersionExclusive string            `json:"max_cli_version_exclusive,omitempty"`
	Aliases                []string          `json:"aliases,omitempty"`
}

// SupportsFast reports whether this model supports Fast / priority inference.
func (m ModelOption) SupportsFast() bool {
	if m.ServiceTiers == nil {
		return true
	}
	for _, tier := range m.ServiceTiers {
		switch strings.ToLower(strings.TrimSpace(tier)) {
		case "fast", "priority", "ultrafast":
			return true
		}
	}
	return false
}

// SupportsUltracodeMode reports whether this model supports orthogonal Ultracode workflow orchestration.
func (m ModelOption) SupportsUltracodeMode() bool {
	if m.SupportsUltracode {
		return true
	}
	for _, tier := range m.ServiceTiers {
		if strings.EqualFold(strings.TrimSpace(tier), "ultracode") {
			return true
		}
	}
	return false
}

// FindModelOption resolves modelID (or default model when modelID is empty) from models,
// matching exact ID/Model, aliases, and stripped `[1m]` suffixes.
func FindModelOption(models []ModelOption, modelID string) (ModelOption, bool) {
	if len(models) == 0 {
		return ModelOption{}, false
	}
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		for _, m := range models {
			if m.IsDefault {
				return m, true
			}
		}
		return models[0], true
	}
	clean := trimmed
	if strings.HasSuffix(strings.ToLower(clean), "[1m]") {
		clean = strings.TrimSpace(clean[:len(clean)-4])
	}
	for _, m := range models {
		if m.Model == trimmed || m.ID == trimmed || m.Model == clean || m.ID == clean {
			return m, true
		}
	}
	if strings.HasPrefix(strings.ToLower(clean), "codex/") {
		bare := clean[len("codex/"):]
		for _, m := range models {
			if m.Model == bare || m.ID == bare {
				return m, true
			}
		}
	}
	for _, m := range models {
		if strings.EqualFold(m.Model, clean) || strings.EqualFold(m.ID, clean) {
			return m, true
		}
		for _, al := range m.Aliases {
			if strings.EqualFold(strings.TrimSpace(al), clean) {
				return m, true
			}
		}
	}
	return ModelOption{}, false
}

// AccountStatus summarizes the authenticated provider account visible to kongd.
type AccountStatus struct {
	SignedIn           bool   `json:"signed_in"`
	AuthMode           string `json:"auth_mode,omitempty"`
	AccountLabel       string `json:"account_label,omitempty"`
	RequiresOpenaiAuth bool   `json:"requires_openai_auth"`
}

// DaemonStatus summarizes shared Codex app-server health, account info, and available models.
type DaemonStatus struct {
	Running       bool          `json:"running"`
	CodexPath     string        `json:"codex_path,omitempty"`
	ServerVersion string        `json:"server_version,omitempty"`
	ProtocolMode  string        `json:"protocol_mode,omitempty"`
	Error         string        `json:"error,omitempty"`
	Account       AccountStatus `json:"account"`
	Models        []ModelOption `json:"models,omitempty"`
}

// CommandActionMeta describes one structured action parsed from a shell command.
type CommandActionMeta struct {
	Kind    string `json:"kind"` // "read", "list_files", "search", "unknown"
	Path    string `json:"path,omitempty"`
	Name    string `json:"name,omitempty"`
	Query   string `json:"query,omitempty"`
	Command string `json:"command,omitempty"`
}

// FileChangeMeta describes one file diff entry inside a fileChange item.
type FileChangeMeta struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"` // "add", "delete", "update"
	MovePath  string `json:"move_path,omitempty"`
	Additions int    `json:"additions,omitempty"`
	Deletions int    `json:"deletions,omitempty"`
	Diff      string `json:"diff,omitempty"`
}

// FileChangeSummary summarizes a proposed file diff for approval cards.
type FileChangeSummary = FileChangeMeta

// PendingRequestKind identifies the type of interactive server->client request.
type PendingRequestKind string

const (
	PendingRequestCommandExecution PendingRequestKind = "commandExecution"
	PendingRequestFileChange       PendingRequestKind = "fileChange"
	PendingRequestPermissions      PendingRequestKind = "permissions"
	PendingRequestUserInput        PendingRequestKind = "userInput"
	PendingRequestMcpElicitation   PendingRequestKind = "mcpElicitation"
	PendingRequestDynamicToolCall  PendingRequestKind = "dynamicToolCall"
)

// PendingQuestionOption represents one selectable choice inside a user-input prompt.
type PendingQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

// PendingQuestion describes a question requested from the user during tool execution.
type PendingQuestion struct {
	ID            string                  `json:"id"`
	Header        string                  `json:"header,omitempty"`
	Question      string                  `json:"question"`
	IsOther       bool                    `json:"isOther,omitempty"`
	IsSecret      bool                    `json:"isSecret,omitempty"`
	IsMultiSelect bool                    `json:"isMultiSelect,omitempty"`
	Options       []PendingQuestionOption `json:"options,omitempty"`
}

// PermissionSummary summarizes additional permissions requested during a turn.
type PermissionSummary struct {
	ReadRoots    []string `json:"readRoots,omitempty"`
	WriteRoots   []string `json:"writeRoots,omitempty"`
	NetworkHosts []string `json:"networkHosts,omitempty"`
	MacOSSummary []string `json:"macosSummary,omitempty"`
}

// NetworkPolicyRule represents a host-level network policy rule proposed in an approval prompt.
type NetworkPolicyRule struct {
	Action string `json:"action"` // "allow" or "deny"
	Host   string `json:"host"`
}

// ElicitationOption represents a single selectable option for an enum/oneOf/array schema field.
type ElicitationOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ElicitationField describes a single JSON Schema property in an MCP form elicitation prompt.
type ElicitationField struct {
	Name        string              `json:"name"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Type        string              `json:"type"`
	Format      string              `json:"format,omitempty"`
	Required    bool                `json:"required,omitempty"`
	IsSecret    bool                `json:"isSecret,omitempty"`
	Options     []ElicitationOption `json:"options,omitempty"`
	Default     []string            `json:"default,omitempty"`
	MinValue    *float64            `json:"minValue,omitempty"`
	MaxValue    *float64            `json:"maxValue,omitempty"`
	MinLength   *int                `json:"minLength,omitempty"`
	MaxLength   *int                `json:"maxLength,omitempty"`
	MinItems    *int                `json:"minItems,omitempty"`
	MaxItems    *int                `json:"maxItems,omitempty"`
}

// PendingRequest represents a live blocking approval, user-input, or MCP elicitation request.
type PendingRequest struct {
	ID                     string              `json:"id"`
	Kind                   PendingRequestKind  `json:"kind"`
	SessionID              string              `json:"sessionId"`
	ThreadID               string              `json:"threadId,omitempty"`
	TurnID                 string              `json:"turnId,omitempty"`
	ItemID                 string              `json:"itemId,omitempty"`
	CreatedAt              int64               `json:"createdAt"`
	Reason                 string              `json:"reason,omitempty"`
	Command                string              `json:"command,omitempty"`
	Cwd                    string              `json:"cwd,omitempty"`
	GrantRoot              string              `json:"grantRoot,omitempty"`
	AllowSessionScope      bool                `json:"allowSessionScope,omitempty"`
	SessionScopeWarning    string              `json:"sessionScopeWarning,omitempty"`
	ExecpolicyAmendment    []string            `json:"execpolicyAmendment,omitempty"`
	NetworkPolicyAmendment *NetworkPolicyRule  `json:"networkPolicyAmendment,omitempty"`
	NetworkHost            string              `json:"networkHost,omitempty"`
	NetworkProtocol        string              `json:"networkProtocol,omitempty"`
	Changes                []FileChangeSummary `json:"changes,omitempty"`
	Permissions            *PermissionSummary  `json:"permissions,omitempty"`
	Questions              []PendingQuestion   `json:"questions,omitempty"`
	ServerName             string              `json:"serverName,omitempty"`
	ElicitationMode        string              `json:"elicitationMode,omitempty"`
	ElicitationURL         string              `json:"elicitationUrl,omitempty"`
	ElicitationFields      []ElicitationField  `json:"elicitationFields,omitempty"`
	ToolName               string              `json:"toolName,omitempty"`
	ToolNamespace          string              `json:"toolNamespace,omitempty"`
	ToolArguments          string              `json:"toolArguments,omitempty"`
	ForwardedToDispatcher  bool                `json:"forwardedToDispatcher,omitempty"`
	HandlerAttribution     string              `json:"handlerAttribution,omitempty"`
	SubagentSessionID      string              `json:"subagentSessionId,omitempty"`
	SubagentTitle          string              `json:"subagentTitle,omitempty"`
}

// RequestDecision supplies the user or dispatcher response to a PendingRequest.
type RequestDecision struct {
	Action             string              `json:"action"`
	GrantScope         string              `json:"grantScope,omitempty"`
	Answers            map[string][]string `json:"answers,omitempty"`
	HandlerAttribution string              `json:"handlerAttribution,omitempty"`
}

// Canonical multimodal media input kinds and image detail levels.
const (
	MediaKindLocalImage = "localImage"
	MediaKindImage      = "image"
	MediaKindLocalAudio = "localAudio"
	MediaKindAudio      = "audio"
	MediaKindFile       = "file"

	ImageDetailAuto     = "auto"
	ImageDetailLow      = "low"
	ImageDetailHigh     = "high"
	ImageDetailOriginal = "original"
)

// MediaInput attaches a local or remote image, audio clip, or file mention to a turn.
type MediaInput struct {
	Kind       string `json:"kind"`
	Path       string `json:"path,omitempty"`
	URL        string `json:"url,omitempty"`
	FileID     string `json:"fileId,omitempty"`
	Name       string `json:"name,omitempty"`
	Detail     string `json:"detail,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	MimeType   string `json:"mimeType,omitempty"`
}

// SkillInput attaches an explicit skill reference to a turn start or steer request.
type SkillInput struct {
	Name               string `json:"name"`
	Path               string `json:"path"`
	UserInvocationOnly bool   `json:"userInvocationOnly,omitempty"`
}

// MentionInput attaches an explicit file/symbol mention to a turn start or steer request.
type MentionInput struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// StartTurnOptions configures starting or steering an Agent turn.
type StartTurnOptions struct {
	SessionID       string         `json:"session_id"`
	Prompt          string         `json:"prompt"`
	Engine          string         `json:"engine,omitempty"`
	Model           string         `json:"model,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	RuntimeMode     string         `json:"runtime_mode,omitempty"`
	ServiceTier     string         `json:"service_tier,omitempty"`
	ContextWindow   string         `json:"context_window,omitempty"`
	AlwaysThinking  *bool          `json:"always_thinking,omitempty"`
	Ultracode       bool           `json:"ultracode,omitempty"`
	Attachments     []string       `json:"attachments,omitempty"`
	Media           []MediaInput   `json:"media,omitempty"`
	Skills          []SkillInput   `json:"skills,omitempty"`
	Mentions        []MentionInput `json:"mentions,omitempty"`
	Priority        bool           `json:"priority,omitempty"`
	ScheduledTaskID string         `json:"scheduled_task_id,omitempty"`
	FreshContext    bool           `json:"fresh_context,omitempty"`
	ExtraContext    string         `json:"extra_context,omitempty"`
	SkipTranslation bool           `json:"skip_translation,omitempty"`
}

// SkillMeta describes an installed workspace skill.
type SkillMeta struct {
	Name               string `json:"name"`
	Description        string `json:"description"`
	ShortDescription   string `json:"shortDescription"`
	Path               string `json:"path"`
	Scope              string `json:"scope"`
	Enabled            bool   `json:"enabled"`
	BrandColor         string `json:"brandColor"`
	UserInvocationOnly bool   `json:"userInvocationOnly,omitempty"`
	UserInvocable      *bool  `json:"userInvocable,omitempty"`
}

// FuzzyFileHit represents a matched file path returned by fuzzy workspace search.
type FuzzyFileHit struct {
	Root     string `json:"root"`
	Path     string `json:"path"`
	FileName string `json:"fileName"`
	Score    int32  `json:"score"`
	Indices  []int  `json:"indices"`
}

// TokenUsagePair tracks non-root (subagent / auxiliary) token usage alongside main-agent usage.
type TokenUsagePair struct {
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
}

// TokenUsageSnapshot captures cumulative and last-turn token counts for a session thread.
type TokenUsageSnapshot struct {
	TotalTokens               int64           `json:"totalTokens"`
	InputTokens               int64           `json:"inputTokens"`
	CachedInputTokens         int64           `json:"cachedInputTokens"`
	CacheCreationTokens       int64           `json:"cacheCreationTokens,omitempty"`
	OutputTokens              int64           `json:"outputTokens"`
	ReasoningOutputTokens     int64           `json:"reasoningOutputTokens"`
	LastTurnTotalTokens       int64           `json:"lastTurnTotalTokens"`
	LastInputTokens           int64           `json:"lastInputTokens"`
	LastCachedInputTokens     int64           `json:"lastCachedInputTokens"`
	LastOutputTokens          int64           `json:"lastOutputTokens"`
	LastReasoningOutputTokens int64           `json:"lastReasoningOutputTokens"`
	TokensPerSecond           float64         `json:"tokensPerSecond,omitempty"`
	ModelContextWindow        *int64          `json:"modelContextWindow"`
	UsageStatus               string          `json:"usageStatus,omitempty"` // "complete" | "partial" | "unavailable"
	OtherUsage                *TokenUsagePair `json:"otherUsage,omitempty"`
	PromptCacheTTLMs          int64           `json:"promptCacheTtlMs,omitempty"`
	LocalCommand              bool            `json:"localCommand,omitempty"`
	HasSubagents              bool            `json:"hasSubagents,omitempty"`
	RootModels                []string        `json:"rootModels,omitempty"`
}

// MemoryCitationEntryMeta describes one source note inside an assistant memory citation.
type MemoryCitationEntryMeta struct {
	Path      string `json:"path,omitempty"`
	LineStart int    `json:"line_start,omitempty"`
	LineEnd   int    `json:"line_end,omitempty"`
	Note      string `json:"note,omitempty"`
}

// MemoryCitationMeta captures past-thread memory citations attached to an assistant reply.
type MemoryCitationMeta struct {
	ThreadIDs []string                  `json:"thread_ids,omitempty"`
	Entries   []MemoryCitationEntryMeta `json:"entries,omitempty"`
}

// SubagentStateMeta captures structured per-subagent identity, progress, and status.
type SubagentStateMeta struct {
	SubagentID             string `json:"subagent_id,omitempty"`
	SessionID              string `json:"session_id,omitempty"`
	ThreadID               string `json:"thread_id,omitempty"`
	AgentPath              string `json:"agent_path,omitempty"`
	Role                   string `json:"role,omitempty"`
	Title                  string `json:"title,omitempty"`
	Origin                 string `json:"origin,omitempty"`
	Model                  string `json:"model,omitempty"`
	ReasoningEffort        string `json:"reasoning_effort,omitempty"`
	Status                 string `json:"status,omitempty"`
	Message                string `json:"message,omitempty"`
	Result                 string `json:"result,omitempty"`
	Progress               string `json:"progress,omitempty"`
	StartedAtMs            int64  `json:"started_at_ms,omitempty"`
	CompletedAtMs          int64  `json:"completed_at_ms,omitempty"`
	WorktreePath           string `json:"worktree_path,omitempty"`
	Branch                 string `json:"branch,omitempty"`
	RemoteEnvironmentID    string `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel string `json:"remote_environment_label,omitempty"`
	RemoteThreadID         string `json:"remote_thread_id,omitempty"`
}

// AnsweredInputRecord persists a completed request_user_input Q&A card across session re-hydration.
type AnsweredInputRecord struct {
	ID                 string              `json:"id"`
	TurnID             string              `json:"turn_id,omitempty"`
	ItemID             string              `json:"item_id,omitempty"`
	AtMs               int64               `json:"at_ms,omitempty"`
	Questions          []PendingQuestion   `json:"questions,omitempty"`
	Answers            map[string][]string `json:"answers,omitempty"`
	HandlerAttribution string              `json:"handler_attribution,omitempty"`
}

// TurnItem is one rendered message, thought, tool step, or scheduler_event card inside a hydrated turn.
type TurnItem struct {
	ID                  string              `json:"id"`
	Kind                string              `json:"kind"` // "user", "thought", "commentary", "assistant", "command", "file_change", "mcp_tool", "web_search", "plan", "image_view", "collab", "subagent", "compaction", "scheduler_event"
	Phase               string              `json:"phase,omitempty"`
	Source              string              `json:"source,omitempty"`
	ProcessID           string              `json:"process_id,omitempty"`
	Text                string              `json:"text,omitempty"`
	ThoughtSummary      string              `json:"thought_summary,omitempty"`
	ThoughtText         string              `json:"thought_text,omitempty"`
	Command             string              `json:"command,omitempty"`
	Cwd                 string              `json:"cwd,omitempty"`
	Output              string              `json:"output,omitempty"`
	ExitCode            *int32              `json:"exit_code,omitempty"`
	Actions             []CommandActionMeta `json:"actions,omitempty"`
	Changes             []FileChangeMeta    `json:"changes,omitempty"`
	ToolServer          string              `json:"tool_server,omitempty"`
	ToolName            string              `json:"tool_name,omitempty"`
	Query               string              `json:"query,omitempty"`
	Status              string              `json:"status,omitempty"`
	StartedAtMs         int64               `json:"started_at_ms,omitempty"`
	CompletedAtMs       int64               `json:"completed_at_ms,omitempty"`
	DurationMs          int64               `json:"duration_ms,omitempty"`
	Attachments         []string            `json:"attachments,omitempty"`
	Media               []MediaInput        `json:"media,omitempty"`
	Skills              []SkillInput        `json:"skills,omitempty"`
	Mentions            []MentionInput      `json:"mentions,omitempty"`
	Citations           *MemoryCitationMeta `json:"citations,omitempty"`
	Subagents           []SubagentStateMeta `json:"subagents,omitempty"`
	SchedulerEvent      *SchedulerEventMeta `json:"scheduler_event,omitempty"`
	ArtifactCard        *ArtifactCardMeta           `json:"artifact_card,omitempty"`
	ExtensionEvent      *ExtensionEventMeta         `json:"extension_event,omitempty"`
	ExtensionOverlays   map[string]*TurnItemOverlay `json:"extension_overlays,omitempty"`
	ApprovalOutcome     string              `json:"approvalOutcome,omitempty"`
	HandlerAttribution  string              `json:"handlerAttribution,omitempty"`
	CompactedFromTokens int64               `json:"compacted_from_tokens,omitempty"`
	CompactedToTokens   int64               `json:"compacted_to_tokens,omitempty"`
	ScheduledTaskID     string              `json:"scheduled_task_id,omitempty"`
	ScheduledTaskTitle  string              `json:"scheduled_task_title,omitempty"`
	FreshContext        bool                `json:"fresh_context,omitempty"`
	DetailTruncated     bool                `json:"detail_truncated,omitempty"`
	HasDetail           bool                `json:"has_detail,omitempty"`
}

// HydrateTurn contains one turn reconstructed from provider history.
type HydrateTurn struct {
	TurnID         string     `json:"turn_id"`
	Status         string     `json:"status"`
	StartedAtMs    int64      `json:"started_at_ms,omitempty"`
	CompletedAtMs  int64      `json:"completed_at_ms,omitempty"`
	DurationMs     int64      `json:"duration_ms,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	Items          []TurnItem `json:"items"`
	ItemsTruncated bool       `json:"items_truncated,omitempty"`
	OmittedItems   int        `json:"omitted_items,omitempty"`
	OmittedBefore  string     `json:"omitted_before,omitempty"`
}

// PromptSuggestion holds a predicted next user message tied to a completed turn.
type PromptSuggestion struct {
	TurnID string `json:"turn_id"`
	Text   string `json:"text"`
}

// ExperimentalConfig persists opt-in experimental runtime switches on kongd.
type ExperimentalConfig struct {
	PromptSuggestions bool `json:"prompt_suggestions"`
}

// ExperimentalState reports active experimental switches and runtime support.
type ExperimentalState struct {
	Config                   ExperimentalConfig `json:"config"`
	SupportsPromptSuggestion bool               `json:"supports_prompt_suggestion"`
}

// Settled-session auto-archive retention options.
const (
	AutoArchiveSettledOff = "off"
	AutoArchiveSettled3d  = "3d"
	AutoArchiveSettled7d  = "7d"
	AutoArchiveSettled30d = "30d"

	DefaultAutoArchiveSettledAfter = AutoArchiveSettled3d
)

// ArchivePolicyConfig persists automatic archive retention rules on kongd.
type ArchivePolicyConfig struct {
	SettledAfter string `json:"settled_after"`
}

// NormalizeAutoArchiveSettledAfter canonicalizes the settled-session auto-archive retention value.
// Empty or unknown values default to "3d".
func NormalizeAutoArchiveSettledAfter(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AutoArchiveSettledOff, "never", "disabled", "none", "0":
		return AutoArchiveSettledOff
	case AutoArchiveSettled3d, "3", "72h":
		return AutoArchiveSettled3d
	case AutoArchiveSettled7d, "7", "168h":
		return AutoArchiveSettled7d
	case AutoArchiveSettled30d, "30", "720h":
		return AutoArchiveSettled30d
	default:
		return DefaultAutoArchiveSettledAfter
	}
}

// NormalizeArchivePolicyConfig canonicalizes cfg with defaults.
func NormalizeArchivePolicyConfig(cfg ArchivePolicyConfig) ArchivePolicyConfig {
	return ArchivePolicyConfig{
		SettledAfter: NormalizeAutoArchiveSettledAfter(cfg.SettledAfter),
	}
}

// AutoArchiveSettledDuration returns the retention duration for a policy, or 0 when disabled ("off").
func AutoArchiveSettledDuration(policy string) time.Duration {
	switch NormalizeAutoArchiveSettledAfter(policy) {
	case AutoArchiveSettledOff:
		return 0
	case AutoArchiveSettled7d:
		return 7 * 24 * time.Hour
	case AutoArchiveSettled30d:
		return 30 * 24 * time.Hour
	default:
		return 3 * 24 * time.Hour
	}
}

// QueuedTurn represents a user message queued while a session turn is running.
type QueuedTurn struct {
	ID              string         `json:"id"`
	CreatedAtMs     int64          `json:"created_at_ms"`
	Prompt          string         `json:"prompt"`
	Engine          string         `json:"engine,omitempty"`
	Model           string         `json:"model,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	RuntimeMode     string         `json:"runtime_mode,omitempty"`
	ServiceTier     string         `json:"service_tier,omitempty"`
	Attachments     []string       `json:"attachments,omitempty"`
	Media           []MediaInput   `json:"media,omitempty"`
	Skills          []SkillInput   `json:"skills,omitempty"`
	Mentions        []MentionInput `json:"mentions,omitempty"`
	Priority        bool           `json:"priority,omitempty"`
	ScheduledTaskID string         `json:"scheduled_task_id,omitempty"`
	FreshContext    bool           `json:"fresh_context,omitempty"`
	ExtraContext    string         `json:"extra_context,omitempty"`
	SkipTranslation bool           `json:"skip_translation,omitempty"`
}

// EnqueueTurnResult reports the outcome of queueing a follow-up turn.
type EnqueueTurnResult struct {
	Session     Session      `json:"session"`
	Queued      *QueuedTurn  `json:"queued,omitempty"`
	QueuedTurns []QueuedTurn `json:"queued_turns"`
	Dispatched  bool         `json:"dispatched,omitempty"`
	TurnID      string       `json:"turn_id,omitempty"`
}

// SteerQueuedTurnResult reports the outcome of promoting a queued item into Turn.Steer (or starting it if idle).
type SteerQueuedTurnResult struct {
	Session     Session      `json:"session"`
	TurnID      string       `json:"turn_id"`
	Steered     bool         `json:"steered"`
	QueuedTurns []QueuedTurn `json:"queued_turns"`
}

// KnownTurnFingerprint summarizes one cached turn held by a client so
// agent.session.attach can omit unchanged historical turns on re-hydration.
type KnownTurnFingerprint struct {
	TurnID    string `json:"turn_id"`
	Status    string `json:"status"`
	ItemCount int    `json:"item_count"`
}

// SupplementalHistoryItem is a durable extension item with its original turn,
// when known. It can be merged even when provider history is unavailable.
type SupplementalHistoryItem struct {
	TurnID string   `json:"turn_id,omitempty"`
	Item   TurnItem `json:"item"`
}

// HydrateResult contains bounded turn history for attaching a chat pane.
type HydrateResult struct {
	Session                Session               `json:"session"`
	Turns                  []HydrateTurn         `json:"turns"`
	Truncated              bool                  `json:"truncated,omitempty"`
	HasEarlierTurns        *bool                 `json:"has_earlier_turns,omitempty"`
	PreviousTurnID         string                `json:"previous_turn_id,omitempty"`
	IncrementalPrefixTurns int                   `json:"incremental_prefix_turns,omitempty"`
	Replayed               bool                  `json:"replayed,omitempty"`
	ReplayedEvents   []SessionEvent        `json:"replayed_events,omitempty"`
	ActiveTurnID     string                `json:"active_turn_id,omitempty"`
	LastSeq          uint64                `json:"last_seq,omitempty"`
	PendingRequests  []PendingRequest      `json:"pendingRequests,omitempty"`
	AnsweredInputs   []AnsweredInputRecord `json:"answeredInputs,omitempty"`
	QueuedTurns      []QueuedTurn          `json:"queued_turns,omitempty"`
	TokenUsage       *TokenUsageSnapshot   `json:"tokenUsage,omitempty"`
	TurnDiff         string                `json:"turnDiff,omitempty"`
	Goal             *GoalState            `json:"goal,omitempty"`
	Warnings         []string              `json:"warnings,omitempty"`
	ModelReroute     string                `json:"modelReroute,omitempty"`
	PromptSuggestion *PromptSuggestion     `json:"promptSuggestion,omitempty"`

	// A non-nil slice is an additive response, including when it is empty.
	SupplementalItems []SupplementalHistoryItem `json:"supplemental_items,omitzero"`
}

// SessionEvent is a live streamed update emitted to attached session subscribers.
type SessionEvent struct {
	Seq                uint64              `json:"seq,omitempty"`
	SessionID          string              `json:"session_id"`
	ThreadID           string              `json:"thread_id,omitempty"`
	TurnID             string              `json:"turn_id,omitempty"`
	ItemID             string              `json:"item_id,omitempty"`
	Type               string              `json:"type"`
	Phase              string              `json:"phase,omitempty"`
	ChunkIndex         int                 `json:"chunk_index,omitempty"`
	ChunkTotal         int                 `json:"chunk_total,omitempty"`
	Delta              string              `json:"delta,omitempty"`
	Text               string              `json:"text,omitempty"`
	WarningKey         string              `json:"warning_key,omitempty"`
	ThoughtSummary     string              `json:"thought_summary,omitempty"`
	ThoughtText        string              `json:"thought_text,omitempty"`
	SummaryIndex       int64               `json:"summary_index,omitempty"`
	DurationMs         int64               `json:"duration_ms,omitempty"`
	CompletedAtMs      int64               `json:"completed_at_ms,omitempty"`
	Status             string              `json:"status,omitempty"`
	Title              string              `json:"title,omitempty"`
	Error                   string              `json:"error,omitempty"`
	ResetAt                 string              `json:"reset_at,omitempty"`
	WillRetry               bool                `json:"will_retry,omitempty"`
	RetryAttempt            int                 `json:"retry_attempt,omitempty"`
	RetryMaxAttempts        int                 `json:"retry_max_attempts,omitempty"`
	RetryDelayMs            int64               `json:"retry_delay_ms,omitempty"`
	WillContinue            bool                `json:"will_continue,omitempty"`
	BackgroundTaskCount     int                 `json:"background_task_count,omitempty"`
	BackgroundWakeupPending bool                `json:"background_wakeup_pending,omitempty"`
	Item               *TurnItem           `json:"item,omitempty"`
	TurnItems          []TurnItem          `json:"turn_items,omitempty"`
	QueuedTurns        []QueuedTurn        `json:"queued_turns,omitempty"`
	Request            *PendingRequest     `json:"request,omitempty"`
	RequestID          string              `json:"requestId,omitempty"`
	RequestKind        PendingRequestKind  `json:"requestKind,omitempty"`
	Outcome            string              `json:"outcome,omitempty"`
	HandlerAttribution string              `json:"handlerAttribution,omitempty"`
	TokenUsage         *TokenUsageSnapshot `json:"tokenUsage,omitempty"`
	Goal               *GoalState          `json:"goal,omitempty"`
	SchedulerEvent     *SchedulerEventMeta `json:"scheduler_event,omitempty"`
	ArtifactCard       *ArtifactCardMeta   `json:"artifact_card,omitempty"`
	ExtensionEvent     *ExtensionEventMeta `json:"extension_event,omitempty"`
	Overlay            *TurnItemOverlay    `json:"overlay,omitempty"`
	SwarmDelta         *SwarmBoardDelta    `json:"swarm_delta,omitempty"`
	RawEvent           json.RawMessage     `json:"rawEvent,omitempty"`
}

// CodexBinaryMode values select how Kong resolves external CLI binaries.
const (
	BinaryModeAuto    = "auto"
	BinaryModeManaged = "managed"
	BinaryModeCustom  = "custom"
)

// CodexBinaryChannel selects the release stream used when checking for updates.
const (
	BinaryChannelStable = "stable"
	BinaryChannelBeta   = "beta"
)

// CodexBinaryPhase values describe the active lifecycle state of CLI binary operations.
const (
	BinaryPhaseIdle        = "idle"
	BinaryPhaseChecking    = "checking"
	BinaryPhaseDownloading = "downloading"
	BinaryPhaseExtracting  = "extracting"
	BinaryPhaseVerifying   = "verifying"
	BinaryPhaseUpdating    = "updating"
	BinaryPhaseRemoving    = "removing"
	BinaryPhaseSucceeded   = "succeeded"
	BinaryPhaseFailed      = "failed"
	BinaryPhaseCancelled   = "cancelled"
)

// CodexBinarySource values identify who installed or provides the active CLI binary.
const (
	BinarySourceManaged  = "managed"
	BinarySourceHomebrew = "homebrew"
	BinarySourceNpm      = "npm"
	BinarySourcePnpm     = "pnpm"
	BinarySourceBun      = "bun"
	BinarySourceYarn     = "yarn"
	BinarySourceVolta    = "volta"
	BinarySourceMise     = "mise"
	BinarySourceNative   = "native"
	BinarySourceVitePlus = "viteplus"
	BinarySourceSystem   = "system"
	BinarySourceCustom   = "custom"

	BinaryUpdatePolicyCheck  = "check"  // Auto-check and notify (default)
	BinaryUpdatePolicyAuto   = "auto"   // Auto-check and update when idle
	BinaryUpdatePolicyManual = "manual" // Manual check only

	DefaultBinaryCheckIntervalHours = 1
	MinBinaryCheckIntervalHours     = 1
	MaxBinaryCheckIntervalHours     = 24
)

// CodexBinaryConfig persists user-configured CLI binary selection and update preferences.
type CodexBinaryConfig struct {
	Mode               string  `json:"mode"` // "auto", "managed", "custom"
	CustomBinaryPath   string  `json:"custom_binary_path,omitempty"`
	Channel            string  `json:"channel"` // "stable", "beta"
	AutoUpdateEngines  bool    `json:"auto_update_engines"`
	UpdatePolicy       string  `json:"update_policy,omitempty"`        // "check", "auto", "manual"
	CheckIntervalHours float64 `json:"check_interval_hours,omitempty"` // 1..24, default 1
}

// CodexReleaseAsset describes a downloadable Codex package release archive for a host target.
type CodexReleaseAsset struct {
	Version      string `json:"version"`
	Target       string `json:"target"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256,omitempty"`
	ArchiveBytes int64  `json:"archive_bytes,omitempty"`
}

// AntigravityReleaseAsset describes a verified Google Antigravity CLI release package.
type AntigravityReleaseAsset struct {
	Version        string `json:"version"`
	Target         string `json:"target"`
	URL            string `json:"url"`
	SHA512         string `json:"sha512,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	ArchiveBytes   int64  `json:"archive_bytes,omitempty"`
	Format         string `json:"format,omitempty"`          // "tar.gz" or "executable"
	ExecutableName string `json:"executable_name,omitempty"` // "antigravity" or "agy.exe"
}

// CodexInstallOptions configures an on-demand managed Codex CLI installation.
type CodexInstallOptions struct {
	Version   string `json:"version,omitempty"`
	Reinstall bool   `json:"reinstall,omitempty"`
}

// ExternalCLIAuth values classify passive authentication readiness for optional external CLIs.
const (
	ExternalCLIAuthAuthenticated   = "authenticated"
	ExternalCLIAuthUnauthenticated = "unauthenticated"
)

// CodexBinaryState reports resolved binary metadata, compatibility, updates, and operation progress.
type CodexBinaryState struct {
	Driver                string            `json:"driver"` // "codex"
	Config                CodexBinaryConfig `json:"config"`
	Installed             bool              `json:"installed"`
	ExecutablePath        string            `json:"executable_path,omitempty"`
	RealExecutablePath    string            `json:"real_executable_path,omitempty"`
	Source                string            `json:"source,omitempty"`
	InstalledVersion      string            `json:"installed_version,omitempty"`
	AuthStatus            string            `json:"auth_status,omitempty"` // "", "authenticated", "unauthenticated"
	ManagedInstalled      bool              `json:"managed_installed"`
	ManagedVersion        string            `json:"managed_version,omitempty"`
	ManagedExecutablePath string            `json:"managed_executable_path,omitempty"`
	Compatibility         string            `json:"compatibility,omitempty"` // "supported", "legacy", "unavailable"
	ProtocolMode          string            `json:"protocol_mode,omitempty"` // "v2", "legacy"
	LatestVersion         string            `json:"latest_version,omitempty"`
	UpdateAvailable       bool              `json:"update_available"`
	UpdateCommand         string            `json:"update_command,omitempty"`
	CanInstallManaged     bool              `json:"can_install_managed"`
	CanUpdate             bool              `json:"can_update"`
	CanRemoveManaged      bool              `json:"can_remove_managed"`
	CanRemove             bool              `json:"can_remove,omitempty"`
	RemoveCommand         string            `json:"remove_command,omitempty"`
	RemoveBin             string            `json:"-"`
	RemoveArgs            []string          `json:"-"`
	RemoveEnv             []string          `json:"-"`
	RemovePaths           []string          `json:"-"`
	ActiveSessionCount    int               `json:"active_session_count"`
	DaemonRunning         bool              `json:"daemon_running"`
	DaemonBinaryPath      string            `json:"daemon_binary_path,omitempty"`
	RestartRequired       bool              `json:"restart_required"`
	Phase                 string            `json:"phase"`
	OperationID           string            `json:"operation_id,omitempty"`
	TargetVersion         string            `json:"target_version,omitempty"`
	DownloadedBytes       int64             `json:"downloaded_bytes"`
	TotalBytes            int64             `json:"total_bytes"`
	ProgressLine          string            `json:"progress_line,omitempty"`
	ErrorKind             string            `json:"error_kind,omitempty"`
	ErrorDetail           string            `json:"error_detail,omitempty"`
	LastCheckedAt         int64             `json:"last_checked_at,omitempty"`
}

// KongCLIPathSetup describes the shell startup configuration file where Kong's CLI folder can be added to PATH.
type KongCLIPathSetup struct {
	File  string `json:"file"`
	Added bool   `json:"added"`
}

// KongCLICommandState reports installation and PATH status for Kong's own `kong` command-line tool.
type KongCLICommandState struct {
	Supported     bool              `json:"supported"`
	InstalledPath string            `json:"installed_path"`
	OnPath        bool              `json:"on_path"`
	LauncherPath  string            `json:"launcher_path,omitempty"`
	ShadowedBy    string            `json:"shadowed_by"`
	PathSetup     *KongCLIPathSetup `json:"path_setup"`
	ErrorKind     string            `json:"error_kind,omitempty"`
	ErrorPath     string            `json:"error_path,omitempty"`
	ErrorDetail   string            `json:"error_detail,omitempty"`
}
