package agentsvc

import (
	"context"

	"kong/internal/usagesvc"
)

// ClaudeAuthPhase values describe the interactive `claude auth login` flow state.
const (
	ClaudeAuthPhaseIdle      = "idle"
	ClaudeAuthPhaseStarting  = "starting"
	ClaudeAuthPhaseWaiting   = "waiting"
	ClaudeAuthPhaseSucceeded = "succeeded"
	ClaudeAuthPhaseFailed    = "failed"
	ClaudeAuthPhaseCancelled = "cancelled"
)

// ClaudeAuthStatus values classify Claude Code authentication readiness.
const (
	ClaudeAuthStatusAuthenticated   = "authenticated"
	ClaudeAuthStatusUnauthenticated = "unauthenticated"
	ClaudeAuthStatusUnknown         = "unknown"
)

// ClaudeIdleCompactionMode controls idle/stale prompt-cache compaction behavior for >200K threads.
const (
	ClaudeIdleCompactionReturn       = "return"
	ClaudeIdleCompactionBeforeExpiry = "before_expiry"
	ClaudeIdleCompactionAfterIdle    = "after_idle"
	ClaudeIdleCompactionNever        = "never"

	ClaudeCompactionSuggestionMinTokens int64 = 200_000
	ClaudeAutoCompactWindowMin          int64 = 100_000
	ClaudeAutoCompactWindowMax          int64 = 1_000_000

	DefaultClaudeInstanceID = "default"
)

// ClaudeAccountInstance describes one named Claude Code account / router configuration
// with its own isolated CLAUDE_CONFIG_DIR, environment variables, launch args, and custom models.
type ClaudeAccountInstance struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	ConfigDir          string            `json:"config_dir,omitempty"`
	AutoCompactWindow  int64             `json:"auto_compact_window,omitempty"`
	DefaultEffort      string            `json:"default_effort,omitempty"`
	CustomModels       []string          `json:"custom_models,omitempty"`
	LaunchArgs         string            `json:"launch_args,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	IdleCompactionMode string            `json:"idle_compaction_mode,omitempty"`
}

// ClaudeConfig persists user-level Claude Code integration preferences on kongd,
// supporting both the active default config and multiple named Claude instances.
type ClaudeConfig struct {
	ActiveInstanceID   string                  `json:"active_instance_id,omitempty"`
	Instances          []ClaudeAccountInstance `json:"instances,omitempty"`
	ConfigDir          string                  `json:"config_dir,omitempty"`
	AutoCompactWindow  int64                   `json:"auto_compact_window,omitempty"`
	DefaultEffort      string                  `json:"default_effort,omitempty"`
	CustomModels       []string                `json:"custom_models,omitempty"`
	LaunchArgs         string                  `json:"launch_args,omitempty"`
	Env                map[string]string       `json:"env,omitempty"`
	IdleCompactionMode string                  `json:"idle_compaction_mode,omitempty"`
}

// ClaudeAuthState tracks an interactive `claude auth login` command started from Kong.
type ClaudeAuthState struct {
	Phase            string `json:"phase"`
	FlowID           string `json:"flow_id,omitempty"`
	AuthorizationURL string `json:"authorization_url,omitempty"`
	Message          string `json:"message,omitempty"`
}

// ClaudeUpdateRequiredModel describes a Claude model that requires upgrading the local CLI.
type ClaudeUpdateRequiredModel struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	MinVersion string `json:"min_version"`
	Badge      string `json:"badge,omitempty"`
}

// ClaudeStatus summarizes Claude Code CLI installation, auth readiness, discovered models,
// slash commands, usage limits, and active configuration (mirroring T3 Code ClaudeProvider).
type ClaudeStatus struct {
	Installed             bool                            `json:"installed"`
	BinaryPath            string                          `json:"binary_path,omitempty"`
	Version               string                          `json:"version,omitempty"`
	AuthStatus            string                          `json:"auth_status"` // "authenticated" | "unauthenticated" | "unknown"
	Account               AccountStatus                   `json:"account"`
	Email                 string                          `json:"email,omitempty"`
	WorkspaceID           string                          `json:"workspace_id,omitempty"`
	SubscriptionType      string                          `json:"subscription_type,omitempty"`
	PlanLabel             string                          `json:"plan_label,omitempty"`
	TokenSource           string                          `json:"token_source,omitempty"`
	APIKeySource          string                          `json:"api_key_source,omitempty"`
	APIProvider           string                          `json:"api_provider,omitempty"`
	CustomEndpoint        string                          `json:"custom_endpoint,omitempty"`
	FastModeState         string                          `json:"fast_mode_state,omitempty"`
	UnavailableReason     string                          `json:"unavailable_reason,omitempty"` // "unsupported" | "probeFailed"
	Probed                bool                            `json:"probed"`
	CheckedAt             int64                           `json:"checked_at,omitempty"`
	Error                 string                          `json:"error,omitempty"`
	Config                ClaudeConfig                    `json:"config"`
	AuthState             ClaudeAuthState                 `json:"auth_state"`
	Models                []ModelOption                   `json:"models,omitempty"`
	ModelRoutes           map[string]string               `json:"model_routes,omitempty"` // canonical slug -> wire apiModel ID (Bedrock/Vertex/etc.)
	UpdateRequiredModels  []ClaudeUpdateRequiredModel     `json:"update_required_models,omitempty"`
	VersionUpgradeMessage string                          `json:"version_upgrade_message,omitempty"`
	SlashCommands         []string                        `json:"slash_commands,omitempty"`
	SlashCommandDetails   []ClaudeSlashCommand            `json:"slash_command_details,omitempty"`
	EffortCaps            map[string]string               `json:"effort_caps,omitempty"`
	GlobalMaxEffort       string                          `json:"-"`
	EffortCapSources      []ClaudeSettingsEffortSource    `json:"-"`
	ProbedBaseModels      []ModelOption                   `json:"-"`
	ScopedLimitName       string                          `json:"scoped_limit_name,omitempty"`
	UsageLimits           *usagesvc.ProviderAccountLimits `json:"usage_limits,omitempty"`
	ProbeCwd              string                          `json:"probe_cwd,omitempty"`
	SettingsFingerprint   string                          `json:"settings_fingerprint,omitempty"`
}

// ClaudeSlashCommand preserves rich metadata (description & argument hint) for discovered Claude slash commands.
type ClaudeSlashCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argument_hint,omitempty"`
}

// ClaudeSettingsEffortSource retains per-source effort cap semantics (where a per-model cap in one
// settings source replaces that source's top-level cap, and across sources the lowest cap wins).
type ClaudeSettingsEffortSource struct {
	TopLevelMax string            `json:"top_level_max,omitempty"`
	PerModelMax map[string]string `json:"per_model_max,omitempty"`
}

// ClaudeCapabilitiesProbe holds the decoded result of a zero-token local Claude CLI initialize probe.
type ClaudeCapabilitiesProbe struct {
	Version              string
	Email                string
	WorkspaceID          string
	SubscriptionType     string
	TokenSource          string
	APIKeySource         string
	APIProvider          string
	CustomEndpoint       string
	FastModeState        string
	Models               []ModelOption
	ModelRoutes          map[string]string
	SlashCommands        []string
	SlashCommandDetails  []ClaudeSlashCommand
	EffortCaps           map[string]string
	EffortCapSources     []ClaudeSettingsEffortSource
	GlobalMaxEffort      string
	ScopedLimitName      string
	UnavailableReason    string
	UsageLimits          *usagesvc.ProviderAccountLimits
	ProbeCwd             string
	SettingsFingerprint  string
}

// ClaudeProbeFunc overrides the live Claude CLI probe in deterministic unit/UI tests.
type ClaudeProbeFunc func(ctx context.Context, binaryPath, configDir string, env []string) (ClaudeCapabilitiesProbe, error)

// ClaudeMCPServerStatus describes one external MCP server reported by Claude Code's `mcp_status`.
type ClaudeMCPServerStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "connected" | "needs-auth" | "pending" | "failed" | ...
	Scope  string `json:"scope,omitempty"`
}

// ClaudePermissionRule describes one effective permission rule returned by `list_permission_rules`.
type ClaudePermissionRule struct {
	Rule        string `json:"rule"`
	Behavior    string `json:"behavior,omitempty"` // "allow" | "deny" | "ask"
	Source      string `json:"source,omitempty"`   // "userSettings" | "projectSettings" | "localSettings" | "policySettings" | ...
	ToolName    string `json:"tool_name,omitempty"`
	NotInEffect bool   `json:"not_in_effect,omitempty"`
}

// ClaudeTextGenKind selects the structured text generation task for Claude Code CLI.
const (
	ClaudeTextGenKindTitle  = "title"
	ClaudeTextGenKindBranch = "branch"
	ClaudeTextGenKindCommit = "commit"
	ClaudeTextGenKindPR     = "pr"
)

// ClaudeTextGenRequest configures a non-persistent Claude CLI text generation call
// (matching T3 Code ClaudeTextGeneration: titles, branch names, commit messages, PR descriptions).
type ClaudeTextGenRequest struct {
	Kind              string   `json:"kind"` // "title" | "branch" | "commit" | "pr"
	Cwd               string   `json:"cwd,omitempty"`
	Prompt            string   `json:"prompt"`
	Model             string   `json:"model,omitempty"`
	Effort            string   `json:"effort,omitempty"`
	FastMode          bool     `json:"fast_mode,omitempty"`
	Ultracode         bool     `json:"ultracode,omitempty"`
	AlwaysThinking    *bool    `json:"always_thinking,omitempty"`
	Attachments       []string `json:"attachments,omitempty"`
	InstanceID        string   `json:"instance_id,omitempty"`
	AllowGitInspect   bool     `json:"allow_git_inspect,omitempty"`
	IncludeJSONSchema bool     `json:"include_json_schema,omitempty"`
}

// ClaudeTextGenResult returns the generated text / structured fields from Claude CLI.
type ClaudeTextGenResult struct {
	Kind        string `json:"kind"`
	Text        string `json:"text,omitempty"`
	Title       string `json:"title,omitempty"`
	Body        string `json:"body,omitempty"`
	BranchName  string `json:"branch_name,omitempty"`
	Subject     string `json:"subject,omitempty"`
	Description string `json:"description,omitempty"`
}
