package agentsvc

import (
	"encoding/json"
	"strings"
)

// EngineCodex identifies the Codex runtime engine for Milestone M1 sessions.
const EngineCodex = "codex"

// EngineAntigravity identifies the Google Antigravity CLI (agy) runtime engine.
const EngineAntigravity = "antigravity"

// External CLI runtime driver identifiers managed alongside Codex and Antigravity.
const (
	EngineClaude   = "claude"
	EngineOpenCode = "opencode"
	EngineGrok     = "grok"
	EnginePi       = "pi"
)

// ExternalCLIDrivers lists managed external coding-agent CLIs in display order.
var ExternalCLIDrivers = []string{EngineClaude, EnginePi, EngineOpenCode, EngineGrok}

// IsExternalCLIDriver reports whether driver is one of the external CLI runtimes managed by Service.
func IsExternalCLIDriver(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case EngineClaude, EngineOpenCode, EngineGrok, EnginePi:
		return true
	default:
		return false
	}
}

// Session roles & project metadata keys for internal workflows such as Creation Mode.
const (
	SessionRoleCreation  = "creation"
	ProjectMetaSystemKey = "system"
	CreationProjectName  = "Kong"
)

// Canonical sandbox access modes persisted on sessions and mapped to Codex protocol policies.
const (
	SandboxModeWorkspaceWrite = "workspace-write"
	SandboxModeReadOnly       = "read-only"
	SandboxModeFullAccess     = "danger-full-access"
)

// NormalizeSandboxMode maps raw or empty sandbox mode strings to a canonical constant.
func NormalizeSandboxMode(raw string) string {
	switch strings.TrimSpace(raw) {
	case SandboxModeReadOnly:
		return SandboxModeReadOnly
	case SandboxModeFullAccess:
		return SandboxModeFullAccess
	case SandboxModeWorkspaceWrite:
		return SandboxModeWorkspaceWrite
	default:
		return SandboxModeWorkspaceWrite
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
	Meta       map[string]string `json:"meta,omitempty"`
}

// Session represents a persistent conversational Agent thread tied to a Project.
type Session struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	ThreadID     string `json:"thread_id,omitempty"`
	ForkedFromID string `json:"forked_from_id,omitempty"`
	// ParentSessionID links a side chat to the session it was opened beside.
	// Side chats are hidden from session lists and live inside their parent.
	ParentSessionID string `json:"parent_session_id,omitempty"`
	SideChat        bool   `json:"side_chat,omitempty"`
	// Subagent marks a child thread spawned inside a parent session (either
	// provider-native subagents like Codex multi-agent threads, or reserved
	// app-owned delegations). Hidden from top-level session pickers.
	Subagent       bool   `json:"subagent,omitempty"`
	SubagentOrigin string `json:"subagent_origin,omitempty"` // "provider_native" | "app_owned"
	SubagentStatus string `json:"subagent_status,omitempty"` // "spawning" | "running" | "waiting" | "completed" | "failed" | "interrupted"
	SubagentID     string `json:"subagent_id,omitempty"`
	SubagentPath   string `json:"subagent_path,omitempty"`
	SubagentRole   string `json:"subagent_role,omitempty"`
	ParentThreadID string `json:"parent_thread_id,omitempty"`
	ParentTurnID   string `json:"parent_turn_id,omitempty"`
	SubagentPrompt string `json:"subagent_prompt,omitempty"`
	SubagentResult string `json:"subagent_result,omitempty"`
	// Reserved app_owned subagent extension fields (unused for provider_native).
	WorktreePath           string `json:"worktree_path,omitempty"`
	Branch                 string `json:"branch,omitempty"`
	RemoteEnvironmentID    string `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel string `json:"remote_environment_label,omitempty"`
	RemoteThreadID         string `json:"remote_thread_id,omitempty"`
	// SideChatRetained promotes a fleeting side chat to a kept branch
	// in place, without creating a new session.
	SideChatRetained bool `json:"side_chat_retained,omitempty"`
	// ForkPending marks a side chat whose Codex thread is created on its first
	// message, so the parent may still be running when the side chat opens.
	ForkPending bool `json:"fork_pending,omitempty"`
	// SideChatForked marks a side chat that inherited the parent's native
	// thread, so retries carry the framing without repeating the digest.
	SideChatForked     bool     `json:"side_chat_forked,omitempty"`
	SideChatOwnTurnIDs []string `json:"side_chat_own_turn_ids,omitempty"`
	// SideChatCompletedTurnID tracks the most recent successfully finished side turn.
	SideChatCompletedTurnID string `json:"side_chat_completed_turn_id,omitempty"`
	// ContextFraming is the fixed side-chat instruction. ContextDigest holds the
	// fallback prefix or the prefix inherited by a standalone fork.
	ContextFraming   string `json:"context_framing,omitempty"`
	ContextDigest    string `json:"context_digest,omitempty"`
	ContextDelivered bool   `json:"context_delivered,omitempty"`
	// MessageCount counts accepted turns, so closing a side chat deletes only
	// one the user never sent a message in.
	MessageCount int `json:"message_count,omitempty"`
	// MergeBackPending carries a side chat's delta into the parent's next turn.
	MergeBackPending bool   `json:"merge_back_pending,omitempty"`
	MergeBackDigest  string `json:"merge_back_digest,omitempty"`
	// MergeBackSourceSessionID lets the same side chat refresh its pending delta.
	MergeBackSourceSessionID string   `json:"merge_back_source_session_id,omitempty"`
	MergeBackPrefix          string   `json:"merge_back_prefix,omitempty"`
	MergeBackPrefixes        []string `json:"merge_back_prefixes,omitempty"`
	MergedBackAt             *int64   `json:"merged_back_at,omitempty"`
	Title                    string   `json:"title,omitempty"`
	// TitleAuto marks a placeholder title derived from the first prompt. It may be
	// replaced by a generated title; user renames and upstream thread names clear it.
	TitleAuto bool `json:"title_auto,omitempty"`
	// TitlePending is transient and true while a title generation sample is running.
	TitlePending         bool                `json:"title_pending,omitempty"`
	Model                string              `json:"model,omitempty"`
	ReasoningEffort      string              `json:"reasoning_effort,omitempty"`
	SandboxMode          string              `json:"sandbox_mode,omitempty"`
	Engine               string              `json:"engine,omitempty"`
	Role                 string              `json:"role,omitempty"`
	Status               string              `json:"status"`
	HasUnread            bool                `json:"has_unread,omitempty"`
	LastUnreadKey        string              `json:"last_unread_key,omitempty"`
	AckedUnreadKey       string              `json:"acked_unread_key,omitempty"`
	Goal                 *ThreadGoalSnapshot `json:"goal,omitempty"`
	CreatedAt            int64               `json:"created_at"`
	UpdatedAt            int64               `json:"updated_at"`
	TurnStartedAt        *int64              `json:"turn_started_at,omitempty"`
	SubagentStartedAt    *int64              `json:"subagent_started_at,omitempty"`
	SubagentCompletedAt  *int64              `json:"subagent_completed_at,omitempty"`
	PinnedAt             *int64              `json:"pinned_at,omitempty"`
	PinOrderKey          string              `json:"pin_order_key,omitempty"`
	SettledAt            *int64              `json:"settled_at,omitempty"`
	ArchivedAt           *int64              `json:"archived_at,omitempty"`
	LastError            string              `json:"last_error,omitempty"`
	PendingCount         int                 `json:"pendingCount,omitempty"`
	PendingApprovalCount int                 `json:"pendingApprovalCount,omitempty"`
}

// ThreadGoalSnapshot mirrors goal tracking state reported by Codex thread/goal/*.
type ThreadGoalSnapshot struct {
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	TokensUsed      int64  `json:"tokensUsed"`
	TokenBudget     *int64 `json:"tokenBudget,omitempty"`
	TimeUsedSeconds int64  `json:"timeUsedSeconds"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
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
	SandboxMode     string `json:"sandbox_mode,omitempty"`
}

// CreateSideChatOptions configures a side chat opened beside a parent session.
type CreateSideChatOptions struct {
	ParentSessionID string `json:"parent_session_id"`
	Title           string `json:"title,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	SandboxMode     string `json:"sandbox_mode,omitempty"`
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

// ThreadGoalSetOptions creates or updates a session thread goal.
type ThreadGoalSetOptions struct {
	SessionID   string `json:"session_id"`
	Objective   string `json:"objective,omitempty"`
	Status      string `json:"status,omitempty"`
	TokenBudget *int64 `json:"token_budget,omitempty"`
	ClearBudget bool   `json:"clear_budget,omitempty"`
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

// ThreadImportRecord captures normalized metadata for importing upstream Codex threads.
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

// IsCreation reports whether the project is the internal Creation Mode system workspace.
func (p Project) IsCreation() bool {
	return p.Meta != nil && p.Meta[ProjectMetaSystemKey] == SessionRoleCreation
}

// IsCreation reports whether the session runs the internal Creation Mode agent role.
func (s Session) IsCreation() bool {
	return s.Role == SessionRoleCreation
}

// IsHiddenChild reports whether the session is hidden from top-level sidebar/switcher lists.
func (s Session) IsHiddenChild() bool {
	return s.SideChat || s.Subagent
}

// IsProviderNativeSubagent reports whether the session is a provider-managed subagent thread.
func (s Session) IsProviderNativeSubagent() bool {
	return s.Subagent && (s.SubagentOrigin == "" || s.SubagentOrigin == SubagentOriginProviderNative)
}

// IndexSnapshot is the project/session index synchronized across daemon clients.
type IndexSnapshot struct {
	Projects         []Project `json:"projects"`
	Sessions         []Session `json:"sessions"`
	ArchivedSessions []Session `json:"archived_sessions,omitempty"`
	Revision         uint64    `json:"revision"`
}

// FirstUserMessagesBatchLimit bounds the number of sessions in a preview request.
const FirstUserMessagesBatchLimit = 16

// FirstUserMessagesResult contains previews keyed by session ID. A nil entry
// means the session has no user message. Missing entries can be retried.
type FirstUserMessagesResult struct {
	Items map[string]*TurnItem `json:"items"`
}

// ModelOption describes an available Codex model and its reasoning efforts.
type ModelOption struct {
	ID                     string   `json:"id"`
	Model                  string   `json:"model"`
	DisplayName            string   `json:"display_name"`
	IsDefault              bool     `json:"is_default"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort,omitempty"`
	SupportedEfforts       []string `json:"supported_efforts,omitempty"`
	InputModalities        []string `json:"input_modalities,omitempty"`
	ServiceTiers           []string `json:"service_tiers"`
}

// SupportsFast reports whether this model supports Fast / priority inference.
// A nil ServiceTiers slice means the catalog did not advertise tier metadata
// (legacy server or synthetic test fixture) and defaults to true; an explicit
// empty slice ([]string{}) means the model does not support Fast mode.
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

// FindModelOption resolves modelID (or default model when modelID is empty) from models.
// Also matches bare slugs when modelID has a "codex/" prefix (e.g. "codex/gpt-6.2-sol").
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
	for _, m := range models {
		if m.Model == trimmed || m.ID == trimmed {
			return m, true
		}
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "codex/") {
		bare := trimmed[len("codex/"):]
		for _, m := range models {
			if m.Model == bare || m.ID == bare {
				return m, true
			}
		}
	}
	return ModelOption{}, false
}

// AccountStatus summarizes the authenticated Codex account visible to kongd.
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
}

// PendingQuestion describes a question requested from the user during tool execution.
type PendingQuestion struct {
	ID       string `json:"id"`
	Header   string `json:"header,omitempty"`
	Question string `json:"question"`
	IsOther  bool   `json:"isOther,omitempty"`
	IsSecret bool   `json:"isSecret,omitempty"`
	// IsMultiSelect marks a question that accepts more than one option. The
	// current app-server request_user_input schema does not send this flag;
	// Kong also lets the user opt into multi-select from the card itself.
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
	Type        string              `json:"type"`             // "string", "number", "integer", "boolean", "array"
	Format      string              `json:"format,omitempty"` // "email", "uri", "date", "date-time", "password"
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
	Name string `json:"name"`
	Path string `json:"path"`
}

// MentionInput attaches an explicit file/symbol mention to a turn start or steer request.
type MentionInput struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// StartTurnOptions configures starting or steering a Codex turn.
type StartTurnOptions struct {
	SessionID       string         `json:"session_id"`
	Prompt          string         `json:"prompt"`
	Model           string         `json:"model,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	SandboxMode     string         `json:"sandbox_mode,omitempty"`
	ServiceTier     string         `json:"service_tier,omitempty"`
	Attachments     []string       `json:"attachments,omitempty"`
	Media           []MediaInput   `json:"media,omitempty"`
	Skills          []SkillInput   `json:"skills,omitempty"`
	Mentions        []MentionInput `json:"mentions,omitempty"`
	Priority        bool           `json:"priority,omitempty"`
}

// SkillMeta describes an installed Codex skill available in a workspace.
type SkillMeta struct {
	Name             string `json:"name"`
	Description      string `json:"description"`
	ShortDescription string `json:"shortDescription"`
	Path             string `json:"path"`
	Scope            string `json:"scope"`
	Enabled          bool   `json:"enabled"`
	BrandColor       string `json:"brandColor"`
}

// FuzzyFileHit represents a matched file path returned by fuzzy workspace search.
type FuzzyFileHit struct {
	Root     string `json:"root"`
	Path     string `json:"path"`
	FileName string `json:"fileName"`
	Score    int32  `json:"score"`
	Indices  []int  `json:"indices"`
}

// TokenUsageSnapshot captures cumulative and last-turn token counts for a session thread.
type TokenUsageSnapshot struct {
	TotalTokens               int64 `json:"totalTokens"`
	InputTokens               int64 `json:"inputTokens"`
	CachedInputTokens         int64 `json:"cachedInputTokens"`
	OutputTokens              int64 `json:"outputTokens"`
	ReasoningOutputTokens     int64 `json:"reasoningOutputTokens"`
	LastTurnTotalTokens       int64 `json:"lastTurnTotalTokens"`
	LastInputTokens           int64 `json:"lastInputTokens"`
	LastCachedInputTokens     int64 `json:"lastCachedInputTokens"`
	LastOutputTokens          int64 `json:"lastOutputTokens"`
	LastReasoningOutputTokens int64 `json:"lastReasoningOutputTokens"`
	// TokensPerSecond is the most recent measured decode rate: answer tokens
	// over the window from the answer's first streamed token to the response
	// end. Reasoning tokens stay out when an answer came. A response that
	// cannot be measured (compaction, burst reply, time-to-first-token) keeps
	// the previous session rate, so 0 means no rate has been measured yet.
	// It matches how magpie's usage page scores the same reply.
	TokensPerSecond    float64 `json:"tokensPerSecond,omitempty"`
	ModelContextWindow *int64  `json:"modelContextWindow"`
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

// TurnItem is one rendered message, thought, or tool step inside a hydrated turn.
type TurnItem struct {
	ID                  string              `json:"id"`
	Kind                string              `json:"kind"` // "user", "thought", "commentary", "assistant", "command", "file_change", "mcp_tool", "web_search", "plan", "image_view", "collab", "subagent", "compaction"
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
	ApprovalOutcome     string              `json:"approvalOutcome,omitempty"`
	HandlerAttribution  string              `json:"handlerAttribution,omitempty"`
	CompactedFromTokens int64               `json:"compacted_from_tokens,omitempty"`
	CompactedToTokens   int64               `json:"compacted_to_tokens,omitempty"`
	DetailTruncated     bool                `json:"detail_truncated,omitempty"`
	HasDetail           bool                `json:"has_detail,omitempty"`
}

// HydrateTurn contains one turn reconstructed from Thread.Read.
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

// QueuedTurn represents a user message queued while a session turn is running.
type QueuedTurn struct {
	ID              string         `json:"id"`
	CreatedAtMs     int64          `json:"created_at_ms"`
	Prompt          string         `json:"prompt"`
	Model           string         `json:"model,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	SandboxMode     string         `json:"sandbox_mode,omitempty"`
	ServiceTier     string         `json:"service_tier,omitempty"`
	Attachments     []string       `json:"attachments,omitempty"`
	Media           []MediaInput   `json:"media,omitempty"`
	Skills          []SkillInput   `json:"skills,omitempty"`
	Mentions        []MentionInput `json:"mentions,omitempty"`
	Priority        bool           `json:"priority,omitempty"`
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

// HydrateResult contains bounded turn history for attaching a chat pane.
type HydrateResult struct {
	Session          Session               `json:"session"`
	Turns            []HydrateTurn         `json:"turns"`
	Truncated        bool                  `json:"truncated,omitempty"`
	HasEarlierTurns  *bool                 `json:"has_earlier_turns,omitempty"`
	PreviousTurnID   string                `json:"previous_turn_id,omitempty"`
	Replayed         bool                  `json:"replayed,omitempty"`
	ReplayedEvents   []SessionEvent        `json:"replayed_events,omitempty"`
	ActiveTurnID     string                `json:"active_turn_id,omitempty"`
	LastSeq          uint64                `json:"last_seq,omitempty"`
	PendingRequests  []PendingRequest      `json:"pendingRequests,omitempty"`
	AnsweredInputs   []AnsweredInputRecord `json:"answeredInputs,omitempty"`
	QueuedTurns      []QueuedTurn          `json:"queued_turns,omitempty"`
	TokenUsage       *TokenUsageSnapshot   `json:"tokenUsage,omitempty"`
	TurnDiff         string                `json:"turnDiff,omitempty"`
	Goal             *ThreadGoalSnapshot   `json:"goal,omitempty"`
	Warnings         []string              `json:"warnings,omitempty"`
	ModelReroute     string                `json:"modelReroute,omitempty"`
	PromptSuggestion *PromptSuggestion     `json:"promptSuggestion,omitempty"`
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
	Status             string              `json:"status,omitempty"`
	Title              string              `json:"title,omitempty"`
	Error              string              `json:"error,omitempty"`
	WillRetry          bool                `json:"will_retry,omitempty"`
	Item               *TurnItem           `json:"item,omitempty"`
	TurnItems          []TurnItem          `json:"turn_items,omitempty"`
	QueuedTurns        []QueuedTurn        `json:"queued_turns,omitempty"`
	Request            *PendingRequest     `json:"request,omitempty"`
	RequestID          string              `json:"requestId,omitempty"`
	RequestKind        PendingRequestKind  `json:"requestKind,omitempty"`
	Outcome            string              `json:"outcome,omitempty"`
	HandlerAttribution string              `json:"handlerAttribution,omitempty"`
	TokenUsage         *TokenUsageSnapshot `json:"tokenUsage,omitempty"`
	Goal               *ThreadGoalSnapshot `json:"goal,omitempty"`
	RawEvent           json.RawMessage     `json:"rawEvent,omitempty"`
}

// CodexBinaryMode values select how Kong resolves the Codex CLI binary.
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

// CodexBinaryPhase values describe the active lifecycle state of Codex binary operations.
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

// CodexBinarySource values identify who installed or provides the active Codex CLI binary.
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

// CodexBinaryState reports resolved binary metadata, compatibility, updates, and operation progress.
type CodexBinaryState struct {
	Driver                string            `json:"driver"` // "codex"
	Config                CodexBinaryConfig `json:"config"`
	Installed             bool              `json:"installed"`
	ExecutablePath        string            `json:"executable_path,omitempty"`
	RealExecutablePath    string            `json:"real_executable_path,omitempty"`
	Source                string            `json:"source,omitempty"`
	InstalledVersion      string            `json:"installed_version,omitempty"`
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
}
