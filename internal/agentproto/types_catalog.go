package agentproto

import (
	"encoding/json"
	"kong/internal/resourcediag"
	"strings"
)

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
	Module        string                   `json:"module"`                // "goal" | "orchestrator" | "swarm" | "switch" | "bot"
	EventKind     string                   `json:"event_kind"`            // "phase_handoff" | "two_failure_escalation" | "soft_gate" | "goal_paused" | "goal_completed" | "failover"
	ReasonCode    string                   `json:"reason_code,omitempty"` // structured fixed-flow code for localized UI rendering
	FromPhase     string                   `json:"from_phase,omitempty"`
	ToPhase       string                   `json:"to_phase,omitempty"`
	FromSlot      string                   `json:"from_slot,omitempty"`
	ToSlot        string                   `json:"to_slot,omitempty"`
	StepCount     int                      `json:"step_count,omitempty"`    // invocations since handoff when event emitted
	StepCadence   int                      `json:"step_cadence,omitempty"`  // configured review cadence threshold
	FailureCount  int                      `json:"failure_count,omitempty"` // consecutive command failures
	Title         string                   `json:"title"`
	Detail        string                   `json:"detail,omitempty"`
	TargetTurnID  string                   `json:"target_turn_id,omitempty"`
	TargetSeq     int64                    `json:"target_seq,omitempty"`
	CreatedAtMs   int64                    `json:"created_at_ms,omitempty"`
	ResourceUsage *resourcediag.Exceedance `json:"resource_usage,omitempty"`
	Bot           *BotEventDetail          `json:"bot,omitempty"`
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
	TaskType               string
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
	Workflow               *SubagentWorkflowMeta
	AllowReopen            bool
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
	RuntimeMode        string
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
	PlanType           string `json:"plan_type,omitempty"`
	WorkspaceName      string `json:"workspace_name,omitempty"`
	RequiresOpenaiAuth bool   `json:"requires_openai_auth"`
}

// DaemonStatus summarizes shared Codex app-server health, account info, and available models.
type DaemonStatus struct {
	Running       bool           `json:"running"`
	CodexPath     string         `json:"codex_path,omitempty"`
	ServerVersion string         `json:"server_version,omitempty"`
	ProtocolMode  string         `json:"protocol_mode,omitempty"`
	Error         string         `json:"error,omitempty"`
	Account       AccountStatus  `json:"account"`
	AuthState     CodexAuthState `json:"auth_state"`
	Models        []ModelOption  `json:"models,omitempty"`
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
	ChoicesOnly   bool                    `json:"choicesOnly,omitempty"`
	IsSecret      bool                    `json:"isSecret,omitempty"`
	IsMultiSelect bool                    `json:"isMultiSelect,omitempty"`
	Optional      bool                    `json:"optional,omitempty"`
	Options       []PendingQuestionOption `json:"options,omitempty"`
}

// AllowsTypedAnswer reports whether the question accepts a typed custom answer alongside any options.
func (q PendingQuestion) AllowsTypedAnswer() bool {
	return q.IsOther || !q.ChoicesOnly || q.IsSecret || len(q.Options) == 0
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
	PushHooks              []string            `json:"pushHooks,omitempty"`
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
	// Review is set on a request of a bot that Auto Review leaves to the user.
	Review                 *RequestReview              `json:"review,omitempty"`
	// Parked is set on a request of a bot, which goes on without the answer.
	// The answer starts it again.
	Parked                 bool                        `json:"parked,omitempty"`
	ForwardedToDispatcher bool                        `json:"forwardedToDispatcher,omitempty"`
	HandlerAttribution     string                      `json:"handlerAttribution,omitempty"`
	SubagentSessionID      string                      `json:"subagentSessionId,omitempty"`
	SubagentTitle          string                      `json:"subagentTitle,omitempty"`
	ExtensionOverlays      map[string]*TurnItemOverlay `json:"extension_overlays,omitempty"`
}

// RequestDecision supplies the user or dispatcher response to a PendingRequest.
type RequestDecision struct {
	Action             string              `json:"action"`
	GrantScope         string              `json:"grantScope,omitempty"`
	RememberForProject bool                `json:"rememberForProject,omitempty"`
	RulePattern        string              `json:"rulePattern,omitempty"`
	// AlwaysAllow saves the rule an Auto Review card offers, along with
	// accepting, or opens the computer the card is about to bots.
	AlwaysAllow bool `json:"alwaysAllow,omitempty"`
	// NeverAllow closes the computer the card is about to bots, along with declining.
	NeverAllow         bool                `json:"neverAllow,omitempty"`
	Answers            map[string][]string `json:"answers,omitempty"`
	HandlerAttribution string              `json:"handlerAttribution,omitempty"`
	SkipTranslation    bool                `json:"skip_translation,omitempty"`
}

// Canonical multimodal media input kinds and image detail levels.
const (
	MediaKindLocalImage = "localImage"
	MediaKindImage      = "image"
	MediaKindLocalAudio = "localAudio"
	MediaKindAudio      = "audio"
	MediaKindLocalVideo = "localVideo"
	MediaKindVideo      = "video"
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
	SessionID       string `json:"session_id"`
	Prompt          string `json:"prompt"`
	ClientMessageID string `json:"client_message_id,omitempty"`
	Engine          string `json:"engine,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	RuntimeMode     string `json:"runtime_mode,omitempty"`
	ServiceTier     string `json:"service_tier,omitempty"`
	ContextWindow   string `json:"context_window,omitempty"`
	AlwaysThinking  *bool  `json:"always_thinking,omitempty"`
	Ultracode       bool   `json:"ultracode,omitempty"`
	// ForceModel marks Model as authoritative even when it is empty. An empty
	// model then means the provider default instead of inheriting the current one.
	ForceModel bool `json:"force_model,omitempty"`
	// ForceSelectionSwitch allows an explicit, confirmed model or agent switch
	// to interrupt an active turn even when background work is running.
	ForceSelectionSwitch bool           `json:"force_selection_switch,omitempty"`
	Attachments          []string       `json:"attachments,omitempty"`
	Media                []MediaInput   `json:"media,omitempty"`
	Skills               []SkillInput   `json:"skills,omitempty"`
	Mentions             []MentionInput `json:"mentions,omitempty"`
	Priority             bool           `json:"priority,omitempty"`
	ScheduledTaskID      string         `json:"scheduled_task_id,omitempty"`
	FreshContext         bool           `json:"fresh_context,omitempty"`
	ExtraContext         string         `json:"extra_context,omitempty"`
	SkipTranslation      bool           `json:"skip_translation,omitempty"`
}

// RuntimeModeLimitReason identifies whose settings prevent running a runtime mode in a directory.
const (
	RuntimeModeLimitManagedSettings = "managed-settings"
	RuntimeModeLimitUserSettings    = "user-settings"
	RuntimeModeLimitProjectSettings = "project-settings"
	RuntimeModeLimitSettings        = "settings"
)

// RuntimeModeLimit describes one runtime mode restricted for the queried directory.
type RuntimeModeLimit struct {
	Mode     string `json:"mode"`
	Disabled bool   `json:"disabled"`
	Reason   string `json:"reason,omitempty"`
	Source   string `json:"source,omitempty"`
}

// RuntimeModeLimitsResponse reports supported runtime modes and per-directory limits for a provider.
type RuntimeModeLimitsResponse struct {
	Driver         string             `json:"driver"`
	InstanceID     string             `json:"instance_id,omitempty"`
	Cwd            string             `json:"cwd,omitempty"`
	SupportedModes []string           `json:"supported_modes"`
	Limits         []RuntimeModeLimit `json:"limits,omitempty"`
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
	SpeedModel                string          `json:"speedModel,omitempty"`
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
	SubagentID             string                `json:"subagent_id,omitempty"`
	TaskType               string                `json:"task_type,omitempty"`
	SessionID              string                `json:"session_id,omitempty"`
	ThreadID               string                `json:"thread_id,omitempty"`
	AgentPath              string                `json:"agent_path,omitempty"`
	Role                   string                `json:"role,omitempty"`
	Title                  string                `json:"title,omitempty"`
	Origin                 string                `json:"origin,omitempty"`
	Model                  string                `json:"model,omitempty"`
	ReasoningEffort        string                `json:"reasoning_effort,omitempty"`
	Status                 string                `json:"status,omitempty"`
	Message                string                `json:"message,omitempty"`
	Result                 string                `json:"result,omitempty"`
	Progress               string                `json:"progress,omitempty"`
	StartedAtMs            int64                 `json:"started_at_ms,omitempty"`
	CompletedAtMs          int64                 `json:"completed_at_ms,omitempty"`
	WorktreePath           string                `json:"worktree_path,omitempty"`
	Branch                 string                `json:"branch,omitempty"`
	RemoteEnvironmentID    string                `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel string                `json:"remote_environment_label,omitempty"`
	RemoteThreadID         string                `json:"remote_thread_id,omitempty"`
	Workflow               *SubagentWorkflowMeta `json:"workflow,omitempty"`
}

// AnsweredInputRecord persists a completed request_user_input Q&A card across session re-hydration.
type AnsweredInputRecord struct {
	ID                 string                      `json:"id"`
	TurnID             string                      `json:"turn_id,omitempty"`
	ItemID             string                      `json:"item_id,omitempty"`
	AtMs               int64                       `json:"at_ms,omitempty"`
	Questions          []PendingQuestion           `json:"questions,omitempty"`
	Answers            map[string][]string         `json:"answers,omitempty"`
	ExtensionOverlays  map[string]*TurnItemOverlay `json:"extension_overlays,omitempty"`
	HandlerAttribution string                      `json:"handler_attribution,omitempty"`
}
