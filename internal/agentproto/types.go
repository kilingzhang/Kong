package agentproto

import (
	"fmt"
	"kong/internal/kongproto"
	"slices"
	"strings"
)

// StoreSchemaVersion is the persisted agent_store.json schema version (Schema v2 clean slate).
const StoreSchemaVersion = 2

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
	case EngineFake:
		return DriverFake, "fake:default"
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
	case drv == DriverFake || strings.HasPrefix(inst, "fake:"):
		return EngineFake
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
	case drv == DriverFake || strings.HasPrefix(inst, "fake:"):
		return DriverFake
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

	ProjectMetaSystemKey     = "system"
	CreationProjectName      = "Kong"
	CreationVirtualProjectID = "__creation_kong__"
)

// Canonical session lineage kinds.
const (
	LineageKindRoot             = "root"
	LineageKindSideChatFleeting = "sidechat_fleeting"
	LineageKindSwarmChild       = "swarm_child"
	LineageKindSubagent         = "subagent"
)

// Canonical RuntimeMode values persisted on Schema v2 sessions.
// Top-level sessions default to RuntimeModeFullAccess ("full-access"), inherited by child sessions.
const (
	RuntimeModeFullAccess     = "full-access"
	RuntimeModeAuto           = "auto"
	RuntimeModeWorkspaceWrite = "workspace-write"
	RuntimeModeReadOnly       = "read-only"

	// CodexSandboxDangerFullAccess is the Codex wire-protocol sandbox string for RuntimeModeFullAccess.
	CodexSandboxDangerFullAccess = "danger-full-access"
)

// NormalizeRuntimeMode maps raw or empty runtime permission strings to a canonical Schema v2 mode.
// Empty values and legacy "danger-full-access" normalize to RuntimeModeFullAccess ("full-access"),
// while preserving explicit "auto", "workspace-write", and "read-only" selections.
func NormalizeRuntimeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuntimeModeReadOnly:
		return RuntimeModeReadOnly
	case RuntimeModeWorkspaceWrite:
		return RuntimeModeWorkspaceWrite
	case RuntimeModeAuto:
		return RuntimeModeAuto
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
	case RuntimeModeWorkspaceWrite, RuntimeModeAuto:
		return RuntimeModeWorkspaceWrite, "on-request"
	default:
		return CodexSandboxDangerFullAccess, "never"
	}
}

// ExecutionProfile binds a logical slot to a concrete provider account, host, model, effort,
// service tier, skills, and quota failover list. RuntimeMode always inherits from the parent session.
type ExecutionProfile struct {
	DeviceRequirements *kongproto.DeviceRequirements `json:"device_requirements,omitempty"`
	ID                 string                        `json:"id"`                     // "inherit" | "planner" | "executor" | "verifier" | "researcher" | custom ID
	ProviderInstanceID string                        `json:"provider_instance_id"`   // e.g. "codex:default" | "claude:work" | "acp:kimi"
	Driver             string                        `json:"driver"`                 // "codex" | "claude" | "acp" | "remote"
	ServerID           string                        `json:"server_id,omitempty"`    // ""/"local" or remote host ID e.g. "host:linux-gpu"
	Model              string                        `json:"model"`                  // e.g. "claude-opus-5-5" | "gpt-5.3-codex-spark"
	Effort             string                        `json:"effort,omitempty"`       // "minimal" | "low" | "medium" | "high" | "xhigh" | "max" | "ultrathink"
	ServiceTier        string                        `json:"service_tier,omitempty"` // "standard" | "fast"
	ContextWindow      string                        `json:"context_window,omitempty"`
	AlwaysThinking      *bool                         `json:"always_thinking,omitempty"`
	Ultracode           bool                          `json:"ultracode,omitempty"`
	DefaultSkills       []string                      `json:"default_skills,omitempty"`
	AppendPrompt        string                        `json:"append_prompt,omitempty"`
	PreferHeteroAuthor  bool                          `json:"prefer_hetero_author,omitempty"` // verifier prefers a different vendor than the author under review
	FailoverChain       []string                      `json:"failover_chain,omitempty"`       // fallback profile IDs on 429 limits or transient outages
	AIProxy             *kongproto.AIProxyConfig      `json:"ai_proxy,omitempty"`             // Tier 1 remote model inference bridge
	WorkspaceAttachMode string                        `json:"workspace_attach_mode,omitempty"` // "" | "attach" | "remote_native"
}

// Clone returns a deep copy of ExecutionProfile.
func (p ExecutionProfile) Clone() ExecutionProfile {
	p.DeviceRequirements = CloneDeviceRequirements(p.DeviceRequirements)
	p.DefaultSkills = slices.Clone(p.DefaultSkills)
	p.FailoverChain = slices.Clone(p.FailoverChain)
	if p.AlwaysThinking != nil {
		v := *p.AlwaysThinking
		p.AlwaysThinking = &v
	}
	if p.AIProxy != nil {
		cp := *p.AIProxy
		p.AIProxy = &cp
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
		case strings.HasPrefix(low, "fake:"):
			out.Driver = DriverFake
		default:
			out.Driver = DriverCodex
		}
	}
	if out.Driver == "" {
		out.Driver = DriverCodex
	}
	switch out.Driver {
	case EngineAntigravity, EngineOpenCode, EngineGrok, EnginePi, EngineKimi, EngineCursor, EngineFake:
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
		case DriverFake:
			out.ProviderInstanceID = "fake:default"
		default:
			out.ProviderInstanceID = "codex:default"
		}
	}
	return out
}

// SessionLineage describes parent/fork/swarm ownership and kind for a Schema v2 Session.
type SessionLineage struct {
	ParentSessionID     string `json:"parent_session_id,omitempty"`
	ForkedFromID        string `json:"forked_from_id,omitempty"`
	SpawnedBySessionID  string `json:"spawned_by_session_id,omitempty"`
	WakeParentSessionID string `json:"wake_parent_session_id,omitempty"`
	Kind                string `json:"kind"` // "root" | "sidechat_fleeting" | "swarm_child" | "subagent"
	SwarmID             string `json:"swarm_id,omitempty"`
	Role                string `json:"role,omitempty"` // "coordinator" | "worker" | "verifier" | "creation"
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
	Origin                 string                `json:"origin,omitempty"` // "provider_native" | "app_owned"
	Status                 string                `json:"status,omitempty"`
	SubagentID             string                `json:"subagent_id,omitempty"`
	TaskType               string                `json:"task_type,omitempty"`
	AgentPath              string                `json:"agent_path,omitempty"`
	Role                   string                `json:"role,omitempty"`
	ParentThreadID         string                `json:"parent_thread_id,omitempty"`
	ParentTurn             string                `json:"parent_turn_id,omitempty"`
	Prompt                 string                `json:"prompt,omitempty"`
	Result                 string                `json:"result,omitempty"`
	StartedAt              *int64                `json:"started_at,omitempty"`
	CompletedAt            *int64                `json:"completed_at,omitempty"`
	WorktreePath           string                `json:"worktree_path,omitempty"`
	Branch                 string                `json:"branch,omitempty"`
	RemoteEnvironmentID    string                `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel string                `json:"remote_environment_label,omitempty"`
	RemoteThreadID         string                `json:"remote_thread_id,omitempty"`
	WakeTurnID             string                `json:"wake_turn_id,omitempty"`
	Workflow               *SubagentWorkflowMeta `json:"workflow,omitempty"`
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
	cp.Workflow = m.Workflow.Clone()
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
	ResumeOnWake    bool   `json:"resume_on_wake,omitempty"`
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
	ID                    string                `json:"id"`
	Name                  string                `json:"name"`
	RootPath              string                `json:"root_path"`
	CreatedAt             int64                 `json:"created_at"`
	UpdatedAt             int64                 `json:"updated_at"`
	PinnedAt              *int64                `json:"pinned_at,omitempty"`
	ArchivedAt            *int64                `json:"archived_at,omitempty"`
	Meta                  map[string]string     `json:"meta,omitempty"`
	Scripts               []ProjectScript       `json:"scripts,omitempty"`
	ApprovalRules         []ProjectApprovalRule `json:"approval_rules,omitempty"`
	TrackedRepos          []string              `json:"tracked_repos,omitempty"`
	ExtraRoots            []kongproto.ExtraRoot `json:"extra_roots,omitempty"`
	WorktreeLayoutCommand string                `json:"worktree_layout_command,omitempty"`
}

// IsCreation reports whether the project is the internal Creation Mode system workspace.
func (p Project) IsCreation() bool {
	return p.Meta != nil && p.Meta[ProjectMetaSystemKey] == SessionRoleCreation
}

// SessionUnreadState tracks unread indicators and acknowledgement keys for a Session.
type SessionUnreadState struct {
	HasUnread      bool   `json:"has_unread,omitempty"`
	LastUnreadKey  string `json:"last_unread_key,omitempty"`
	AckedUnreadKey string `json:"acked_unread_key,omitempty"`
}

// SessionBackgroundState tracks finite background tasks, stall warnings, and pending wakeup handoffs.
type SessionBackgroundState struct {
	BackgroundTaskCount          int                `json:"background_task_count,omitempty"`
	RunningSubagentCount         int                `json:"running_subagent_count,omitempty"`
	BackgroundTaskStalledSinceMs int64              `json:"background_task_stalled_since_ms,omitempty"`
	BackgroundTaskItemID         string             `json:"background_task_item_id,omitempty"`
	BackgroundTaskItemIDs        []string           `json:"background_task_item_ids,omitempty"`
	TurnStall                    *SessionStallState `json:"turn_stall,omitempty"`
	BackgroundWakeupPending      bool               `json:"background_wakeup_pending,omitempty"`
}

// SessionPinState stores sidebar pinning timestamp and sort key.
type SessionPinState struct {
	PinnedAt    *int64 `json:"pinned_at,omitempty"`
	PinOrderKey string `json:"pin_order_key,omitempty"`
}

// SessionErrorState stores the last terminal error, classification, reset time, and optional action URL.
type SessionErrorState struct {
	LastError          string `json:"last_error,omitempty"`
	LastErrorClass     string `json:"last_error_class,omitempty"`
	LastErrorResetAt   string `json:"last_error_reset_at,omitempty"`
	LastErrorActionURL string `json:"last_error_action_url,omitempty"`
}

// ClearErrorState resets all terminal error fields.
func (e *SessionErrorState) ClearErrorState() {
	e.LastError = ""
	e.LastErrorClass = ""
	e.LastErrorResetAt = ""
	e.LastErrorActionURL = ""
}

// Session represents a Schema v2 multi-engine conversational Agent session tied to a Project.
type Session struct {
	ID                    string                   `json:"id"`
	ProjectID             string                   `json:"project_id"`
	Title                 string                   `json:"title,omitempty"`
	TitleAuto             bool                     `json:"title_auto,omitempty"`
	Branch                string                   `json:"branch,omitempty"`
	TitlePending          bool                     `json:"title_pending,omitempty"`
	Lineage               SessionLineage           `json:"lineage"`
	SideChat              *SideChatState           `json:"side_chat,omitempty"`
	ProviderSubagent      *ProviderSubagentMeta    `json:"provider_subagent,omitempty"`
	UserSelection         ExecutionProfile         `json:"user_selection"`
	RuntimeMode           string                   `json:"runtime_mode"` // NormalizeRuntimeMode("") == "full-access"; child sessions inherit it
	WorktreeLeaseID       string                   `json:"worktree_lease_id,omitempty"`
	WorktreePath          string                   `json:"worktree_path,omitempty"`
	AttachedWorkspace     *AttachedWorkspaceState  `json:"attached_workspace,omitempty"`
	TaskFolderRoot        string                   `json:"task_folder_root,omitempty"`
	ScheduledTaskID       string                   `json:"scheduled_task_id,omitempty"`
	ProviderThreads       []ProviderThreadBinding  `json:"provider_threads"`
	ActiveThreadRef       string                   `json:"active_thread_ref"`
	PendingHandoff        *PendingHandoffState     `json:"pending_handoff,omitempty"`
	OpeningThreadReadTool *bool                    `json:"-"`
	Schedulers            SessionSchedulers        `json:"schedulers,omitempty"`
	ResourceProtection    *ResourceProtection      `json:"resource_protection,omitempty"`
	UsageLimitRecovery    *UsageLimitRecoveryState `json:"usage_limit_recovery,omitempty"`
	RestartRecovery       *RestartRecoveryState    `json:"restart_recovery,omitempty"`
	Status                string                   `json:"status"` // "idle" | "running" | "error" | "interrupted" | "archived"
	InterruptedByRestart  bool                     `json:"interrupted_by_restart,omitempty"`
	TurnStartPending      bool                     `json:"turn_start_pending,omitempty"` // running, but the provider has not accepted the turn yet
	AwaitingInput         bool                     `json:"awaiting_input,omitempty"`
	SessionUnreadState
	MessageCount         int  `json:"message_count,omitempty"`
	PendingCount         int  `json:"pendingCount,omitempty"`
	PendingApprovalCount int  `json:"pendingApprovalCount,omitempty"`
	ActiveServiceCount   int  `json:"active_service_count,omitempty"`
	PinnedByService      bool `json:"pinned_by_service,omitempty"`
	SessionBackgroundState
	SessionPinState
	Triage        *SessionTriageState    `json:"triage,omitempty"`
	TopPending    *PendingRequestSummary `json:"top_pending,omitempty"`
	TurnStartedAt *int64                 `json:"turn_started_at,omitempty"`
	SettledAt     *int64                 `json:"settled_at,omitempty"`
	LastSettledAt *int64                 `json:"last_settled_at,omitempty"`
	CreatedAt     int64                  `json:"created_at"`
	UpdatedAt     int64                  `json:"updated_at"`
	ArchivedAt    *int64                 `json:"archived_at,omitempty"`
	SessionErrorState
}

// HasActiveWork reports whether the session currently has an active turn,
// finite background tasks, or a pending post-task wakeup handoff.
func (s Session) HasActiveWork() bool {
	return s.Status == "running" || s.BackgroundTaskCount > 0 || s.BackgroundWakeupPending
}

// HasRunningServices reports whether the session owns detached services or is
// pinned by an unmanaged listener in its provider process tree.
func (s Session) HasRunningServices() bool {
	return s.ActiveServiceCount > 0 || s.PinnedByService
}

const (
	StallKindSilentOutput   = "silent_output"
	StallKindSingleCoreSpin = "single_core_spin"
	StallKindIdleProcess    = "idle_process"
	StallKindChannelSilent  = "channel_silent"
)

// SessionStallState describes an active stall warning on a running or detached session.
type SessionStallState struct {
	Kind        string  `json:"kind"`
	SinceMs     int64   `json:"since_ms"`
	WarnedAtMs  int64   `json:"warned_at_ms,omitempty"`
	TimeoutAtMs int64   `json:"timeout_at_ms,omitempty"`
	ProcessName string  `json:"process_name,omitempty"`
	ProcessPID  int     `json:"process_pid,omitempty"`
	CPUPercent  float64 `json:"cpu_percent,omitempty"`
	Command     string  `json:"command,omitempty"`
	// ItemID names the timeline step the stall belongs to when the driver
	// knows it, such as the command that launched a stalled background task.
	ItemID string `json:"item_id,omitempty"`
}

func CloneSessionStallState(st *SessionStallState) *SessionStallState {
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

// ClearUnread clears unread state and acknowledges LastUnreadKey.
func (s *Session) ClearUnread() bool {
	nextAcked := s.AckedUnreadKey
	if s.LastUnreadKey != "" {
		nextAcked = s.LastUnreadKey
	}
	if !s.HasUnread && nextAcked == s.AckedUnreadKey {
		return false
	}
	s.HasUnread = false
	s.AckedUnreadKey = nextAcked
	return true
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

// ActiveEngine returns the engine of the currently active provider thread, falling
// back to the configured engine when no thread is bound.
func (s Session) ActiveEngine() string {
	if pt, ok := s.ActiveThread(); ok && strings.TrimSpace(pt.Driver) != "" {
		return EngineForProfile(ExecutionProfile{
			Driver:             pt.Driver,
			ProviderInstanceID: pt.ProviderInstanceID,
			ServerID:           pt.ServerID,
		})
	}
	return s.EffectiveEngine()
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

// HasConversationHistory reports whether the session retains at least one dispatched turn.
// Rewinding the first turn to an empty timeline resets MessageCount to zero, so the session
// then behaves like a brand-new session when the user switches agents.
func (s Session) HasConversationHistory() bool {
	return s.MessageCount > 0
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

// IsSideChat reports whether the session is a side chat attached to a parent session.
func (s Session) IsSideChat() bool {
	return s.Lineage.Kind == LineageKindSideChatFleeting
}

// IsSwarmChild reports whether the session is a child worker spawned by Swarm.
func (s Session) IsSwarmChild() bool {
	return s.Lineage.Kind == LineageKindSwarmChild
}

// SessionAlwaysNeedsThreadReadTool reports whether the session's lineage or portable side-chat
// context requires `session_read` from Turn 1 across every native thread.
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
// `session_read` MCP tool. Tool exposure is pinned per native thread at thread creation time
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

// SidebarGroupParentID returns the parent/origin session ID used to group visible child
// sessions (agent-spawned tasks, manual forks, promoted sidechats, and active wake children)
// into a parent folder in the sidebar.
func (s Session) SidebarGroupParentID() string {
	for _, candidate := range []string{
		s.Lineage.SpawnedBySessionID,
		s.Lineage.ForkedFromID,
		s.Lineage.WakeParentSessionID,
	} {
		id := strings.TrimSpace(candidate)
		if id != "" && id != s.ID {
			return id
		}
	}
	return ""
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

// HasActiveSchedulers reports whether a built-in scheduler or Claude cron is active on s.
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
	if s.Schedulers.ClaudeCron != nil && len(s.Schedulers.ClaudeCron.Jobs) > 0 {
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
