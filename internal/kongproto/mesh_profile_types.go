package kongproto

import (
	"encoding/json"
	"strings"
)

// Streaming text reveal modes and granularity units for assistant replies.
const (
	StreamRevealSoftEdge   = "soft_edge"
	StreamRevealBlurIn     = "blur"
	StreamRevealDecode     = "decode"
	StreamRevealPixelTrail = "pixel_trail"
	StreamRevealRise       = "rise"
	StreamRevealOff        = "off"

	StreamRevealUnitAuto   = "auto"
	StreamRevealUnitLetter = "letter"
	StreamRevealUnitWord   = "word"
	StreamRevealUnitPhrase = "phrase"
)

// NormalizeStreamRevealEffect canonicalizes a streaming reveal mode string.
func NormalizeStreamRevealEffect(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case StreamRevealBlurIn, "blur_in", "blur-in":
		return StreamRevealBlurIn
	case StreamRevealDecode:
		return StreamRevealDecode
	case StreamRevealPixelTrail, "pixel", "pixel-trail":
		return StreamRevealPixelTrail
	case StreamRevealRise:
		return StreamRevealRise
	case StreamRevealOff, "none":
		return StreamRevealOff
	case StreamRevealSoftEdge, "sweep", "soft-edge", "":
		return StreamRevealSoftEdge
	default:
		return StreamRevealSoftEdge
	}
}

// NormalizeStreamRevealUnit canonicalizes a streaming reveal chunk unit string.
func NormalizeStreamRevealUnit(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case StreamRevealUnitLetter, "char":
		return StreamRevealUnitLetter
	case StreamRevealUnitWord:
		return StreamRevealUnitWord
	case StreamRevealUnitPhrase:
		return StreamRevealUnitPhrase
	case StreamRevealUnitAuto, "":
		return StreamRevealUnitAuto
	default:
		return StreamRevealUnitAuto
	}
}

// SidebarSessionGroupDetached marks an explicitly detached session in SidebarSessionGroups
// so automatic parent/fork lineage no longer groups it into a parent folder.
const SidebarSessionGroupDetached = "-"

// MeshProfile holds user-personal preferences that follow the account across
// every interconnected mesh node: language, themes and typography, terminal
// rendering, shared prompt suggestions, usage and archive policy, per-project
// composer choices, the rows of keys changed in remote control, and personal
// relays. Screen layout, notifications, shortcuts, updates, developer overlays,
// terminal interaction behavior, remote-desktop viewer options, and the
// composer's last project are owned per installation by prefs.DevicePreferences
// and never replicate. It intentionally excludes machine-local binary paths,
// local service URLs, and credentials (those belong exclusively in NodeConfig).
type MeshProfile struct {
	Version         int                 `json:"version"`
	Revision        uint64              `json:"revision"`
	UpdatedAtUnixMs int64               `json:"updated_at_unix_ms,omitempty"`
	OriginHostID    string              `json:"origin_host_id,omitempty"`
	Interface       MeshInterfaceConfig `json:"interface"`
	Themes          MeshThemesConfig    `json:"themes"`
	Terminal        MeshTerminalConfig  `json:"terminal"`
	Developer       MeshDeveloperConfig `json:"developer"`
	Usage           MeshUsageConfig     `json:"usage"`
	Archive         MeshArchiveConfig   `json:"archive"`
	Composer        MeshComposerPrefs   `json:"composer"`
	Network         MeshNetworkConfig   `json:"network"`
	// RemoteKeys are the rows of keys that the user changed in remote control,
	// each a whole row, by the app it belongs to.
	RemoteKeys map[string][]RemoteKey `json:"remote_keys,omitempty"`
}

// MeshNetworkConfig holds personal, mesh-wide P2P relay preferences replicated
// across every Kong Server node and mobile/desktop client in the mesh.
type MeshNetworkConfig struct {
	IrohRelays               []CustomIrohRelay `json:"iroh_relays,omitempty"`
	IrohDisableDefaultRelays bool              `json:"iroh_disable_default_relays,omitempty"`
	IrohRelaysUpdatedAtUnix  int64             `json:"iroh_relays_updated_at_unix,omitempty"`
}

//archlint:allow ARCH-STATE flat MeshProfile JSON wire and SQLite schema
type MeshInterfaceConfig struct {
	Language           string  `json:"language"`
	Scheme             int     `json:"scheme"`
	Material           int     `json:"material"`
	Motion             int     `json:"motion"`
	StreamRevealEffect string  `json:"stream_reveal_effect,omitempty"`
	StreamRevealUnit   string  `json:"stream_reveal_unit,omitempty"`
	FontFamily         string  `json:"font_family,omitempty"`
	MonoFontFamily     string  `json:"mono_font_family,omitempty"`
	FontSize           float64 `json:"font_size"`
	LineHeight         float64 `json:"line_height"`
	// FavoriteModels is deprecated on MeshProfile (model favorites are now strictly
	// per-device in NodeConfig.Integrations.FavoriteModels). Retained only for
	// legacy JSON decoding during one-time origin-host adoption and cleared during normalization.
	FavoriteModels []string `json:"favorite_models,omitempty"`
	// OnboardingCompleted is deprecated on MeshProfile (onboarding state is now
	// strictly per-device in NodeConfig on desktop and bootstrap_gateways.json on
	// mobile). Retained only for legacy JSON decoding and cleared during normalization.
	OnboardingCompleted             bool              `json:"onboarding_completed,omitempty"`
	HideModelServiceTierWarnings    bool              `json:"hide_model_service_tier_warnings,omitempty"`
	AutoContinueRestartedSessions   bool              `json:"auto_continue_restarted_sessions"`
	DefaultGitAction                string            `json:"default_git_action,omitempty"`
	FollowUpBehavior                string            `json:"follow_up,omitempty"`
	ThreadDetailsOpen               bool              `json:"thread_details_open,omitempty"`
	ThreadDetailsItems              map[string]bool   `json:"thread_details_items,omitempty"`
	PreferredScriptByProject        map[string]string `json:"preferred_script_by_project,omitempty"`
	SidebarSessionGroups            map[string]string `json:"sidebar_session_groups,omitempty"`
	SidebarSessionGroupsUpdatedAtMs int64             `json:"sidebar_session_groups_updated_at_ms,omitempty"`
}

// MeshCustomTheme carries a full serialized AppTheme keyed by ID so kongd can
// merge and replicate custom themes across mesh nodes without importing UI code.
type MeshCustomTheme struct {
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}

type MeshThemesConfig struct {
	LightID    string            `json:"light_id"`
	DarkID     string            `json:"dark_id"`
	Custom     []MeshCustomTheme `json:"custom,omitempty"`
	DeletedIDs map[string]int64  `json:"deleted_ids,omitempty"`
}

type MeshTerminalConfig struct {
	FontFamily  string  `json:"font_family,omitempty"`
	FontSize    float64 `json:"font_size"`
	LineHeight  float64 `json:"line_height"`
	CursorStyle string  `json:"cursor_style"`
	CursorBlink bool    `json:"cursor_blink"`
}

//archlint:allow ARCH-STATE flat JSON serialization schema for developer settings
type MeshDeveloperConfig struct {
	// Enabled controls diagnostic logging and the server-side resource sampler,
	// which kongd reads directly, so it stays account-wide.
	Enabled           bool `json:"enabled"`
	PromptSuggestions bool `json:"prompt_suggestions,omitempty"`
}

type MeshUsageConfig struct {
	Metric          string   `json:"metric,omitempty"`
	WindowDays      int      `json:"window_days,omitempty"`
	BreakdownTab    string   `json:"breakdown_tab,omitempty"`
	HiddenProviders []string `json:"hidden_providers,omitempty"`
}

type MeshArchiveConfig struct {
	AutoArchiveSettledAfter string `json:"auto_archive_settled_after,omitempty"`
}

type MeshComposerProjectSelection struct {
	Engine             string `json:"engine,omitempty"`
	Model              string `json:"model,omitempty"`
	Effort             string `json:"effort,omitempty"`
	ServiceTier        string `json:"service_tier,omitempty"`
	ContextWindow      string `json:"context_window,omitempty"`
	AlwaysThinking     *bool  `json:"always_thinking,omitempty"`
	Ultracode          bool   `json:"ultracode,omitempty"`
	ProviderInstanceID string `json:"provider_instance_id,omitempty"`
}

type MeshComposerPrefs struct {
	Projects map[string]MeshComposerProjectSelection `json:"projects,omitempty"`
}

const (
	ProxyModeSystem = "system"
	ProxyModeOff    = "off"
	ProxyModeManual = "manual"
)

// NodeProxyConfig configures outbound HTTP/HTTPS/SOCKS proxy behavior for one
// Kong node and its spawned agent subprocesses.
type NodeProxyConfig struct {
	Mode    string `json:"mode,omitempty"`     // "system" (default), "off", "manual"
	URL     string `json:"url,omitempty"`      // manual proxy URL (http://, https://, socks5://, socks5h://)
	NoProxy string `json:"no_proxy,omitempty"` // optional comma-separated bypass hosts/CIDRs
}

// ProxyStatus describes the live effective outbound proxy state on a Kong node.
type ProxyStatus struct {
	Mode     string `json:"mode"`
	Active   bool   `json:"active"`
	Source   string `json:"source,omitempty"`    // "system", "env", "manual", "off", "none"
	ProxyURL string `json:"proxy_url,omitempty"` // redacted effective proxy URL (no credentials)
	Error    string `json:"error,omitempty"`
}

// NodeClientStateConfig holds machine-local UI client metadata such as update
// prompt suppression and crash report dedup state so it survives restarts.
type NodeClientStateConfig struct {
	SkippedVersion       string `json:"skipped_version,omitempty"`
	LastCheckedAt        string `json:"last_checked_at,omitempty"`
	LastReportedCrashKey string `json:"last_reported_crash_key,omitempty"`
}

// NodeConfig holds strictly machine-local environment, listener, binary path,
// and local service backend configuration for one kongd node. It is NEVER
// replicated across peers.
type NodeConfig struct {
	Version             int                          `json:"version"`
	Revision            uint64                       `json:"revision"`
	UpdatedAtUnixMs     int64                        `json:"updated_at_unix_ms,omitempty"`
	OnboardingCompleted bool                         `json:"onboarding_completed,omitempty"`
	CreationModeEnabled bool                         `json:"creation_mode_enabled,omitempty"`
	Network             ServerSettings               `json:"network"`
	Proxy               NodeProxyConfig              `json:"proxy"`
	Integrations        NodeIntegrationsConfig       `json:"integrations"`
	Terminal            NodeTerminalConfig           `json:"terminal"`
	Translation         NodeTranslationServiceConfig `json:"translation"`
	AI                  NodeAIConfig                 `json:"ai"`
	Usage               NodeUsageConfig              `json:"usage"`
	ClientState         NodeClientStateConfig        `json:"client_state,omitempty"`
}

type NodeIntegrationsConfig struct {
	RuntimeUpdatePolicy       string   `json:"runtime_update_policy,omitempty"`
	RuntimeCheckIntervalHours float64  `json:"runtime_check_interval_hours,omitempty"`
	AgentMode                 string   `json:"codex_mode,omitempty"`
	CodexBinaryPath           string   `json:"codex_binary_path,omitempty"`
	AgentChannel              string   `json:"codex_channel,omitempty"`
	AntigravityMode           string   `json:"antigravity_mode,omitempty"`
	AntigravityBinaryPath     string   `json:"antigravity_binary_path,omitempty"`
	AntigravityChannel        string   `json:"antigravity_channel,omitempty"`
	ClaudeBinaryPath          string   `json:"claude_binary_path,omitempty"`
	CursorBinaryPath          string   `json:"cursor_binary_path,omitempty"`
	OpenCodeBinaryPath        string   `json:"open_code_binary_path,omitempty"`
	GrokBinaryPath            string   `json:"grok_binary_path,omitempty"`
	PiBinaryPath              string   `json:"pi_binary_path,omitempty"`
	KimiBinaryPath            string   `json:"kimi_binary_path,omitempty"`
	FavoriteModels            []string `json:"favorite_models,omitempty"`
}

// NodeUsageConfig holds how this node watches its providers' quotas.
type NodeUsageConfig struct {
	// LimitsRefreshMinutes is the pause between two background quota checks,
	// 1 to 1440 and 5 by default. Leaving it out of an update keeps what is
	// stored.
	LimitsRefreshMinutes int `json:"limits_refresh_minutes,omitempty"`
}

// Default and upper bound for NodeUsageConfig.LimitsRefreshMinutes.
const (
	DefaultLimitsRefreshMinutes = 5
	MaxLimitsRefreshMinutes     = 24 * 60
)

type NodeTerminalConfig struct {
	ShellMode   string `json:"shell_mode"`
	CustomShell string `json:"custom_shell,omitempty"`
}

// NodeTranslationServiceConfig configures this node's local translation backend
// (typically a host-local OpenAI-compatible gateway such as Magpie at
// http://127.0.0.1:3425/v1) together with the Phrase Translate plugin settings
// for this device. APIKey is write-only on RPC input and is stored exclusively
// in the node's 0600 secret store, never returned over the wire.
type NodeTranslationServiceConfig struct {
	Enabled         bool   `json:"enabled"`
	ProviderID      string `json:"provider_id,omitempty"`
	BaseURL         string `json:"base_url,omitempty"`
	Model           string `json:"model,omitempty"`
	HasAPIKey       bool   `json:"has_api_key,omitempty"`
	APIKey          string `json:"api_key,omitempty"`
	ClearAPIKey     bool   `json:"clear_api_key,omitempty"`
	AllowMeshBorrow bool   `json:"allow_mesh_borrow"`

	// Plugin settings are per-device and never replicate through MeshProfile.
	Plugin NodeTranslationPluginConfig `json:"plugin"`
}

// NodeTranslationPluginConfig holds the Phrase Translate presentation and
// per-session/per-agent switches owned by one device.
type NodeTranslationPluginConfig struct {
	Configured       bool            `json:"configured,omitempty"`
	Enabled          bool            `json:"enabled"`
	DefaultEnabled   bool            `json:"default_enabled"`
	SourceLang       string          `json:"source_lang,omitempty"`
	TargetLang       string          `json:"target_lang,omitempty"`
	ReadingMode      string          `json:"reading_mode,omitempty"`
	LearningEnabled  bool            `json:"learning_enabled,omitempty"`
	LearningExpanded bool            `json:"learning_expanded,omitempty"`
	AgentOverrides   map[string]bool `json:"agent_overrides,omitempty"`
	SessionOverrides map[string]bool `json:"session_overrides,omitempty"`
}

// WorkspaceLayoutDocument persists the server-owned workspace split tree and
// open tabs snapshot so desktop/mobile clients render consistent workspace state.
type WorkspaceLayoutDocument struct {
	Version         int             `json:"version"`
	Revision        uint64          `json:"revision"`
	UpdatedAtUnixMs int64           `json:"updated_at_unix_ms,omitempty"`
	Layout          json.RawMessage `json:"layout,omitempty"`
}

type MeshProfileSetInput struct {
	Profile MeshProfile  `json:"profile"`
	Base    *MeshProfile `json:"base,omitempty"`
}

type NodeConfigSetInput struct {
	Config NodeConfig `json:"config"`
}

type WorkspaceLayoutPutInput struct {
	Layout json.RawMessage `json:"layout"`
}

// DefaultMeshProfile returns the canonical baseline MeshProfile.
func DefaultMeshProfile() MeshProfile {
	return MeshProfile{
		Version: 2,
		Interface: MeshInterfaceConfig{
			Scheme:                        0,
			Material:                      1,
			Motion:                        0,
			StreamRevealEffect:            StreamRevealSoftEdge,
			StreamRevealUnit:              StreamRevealUnitAuto,
			FontSize:                      14,
			LineHeight:                    1.62,
			AutoContinueRestartedSessions: true,
			DefaultGitAction:              "commit_push",
			FollowUpBehavior:              "steer",
		},
		Themes: MeshThemesConfig{
			LightID: "starlight-mist",
			DarkID:  "obsidian-dusk",
		},
		Terminal: MeshTerminalConfig{
			FontSize:    13,
			LineHeight:  1.15,
			CursorStyle: "block",
			CursorBlink: true,
		},
		Usage: MeshUsageConfig{
			Metric:       "limits",
			WindowDays:   30,
			BreakdownTab: "model",
		},
		Developer: MeshDeveloperConfig{
			Enabled: true,
		},
		Archive: MeshArchiveConfig{
			AutoArchiveSettledAfter: DefaultAutoArchiveSettledAfter,
		},
	}
}

// DefaultNodeConfig returns the baseline machine-local NodeConfig for a host.
func DefaultNodeConfig(network ServerSettings) NodeConfig {
	return NodeConfig{
		Version: 2,
		Network: network,
		Proxy: NodeProxyConfig{
			Mode: ProxyModeSystem,
		},
		Integrations: NodeIntegrationsConfig{
			RuntimeUpdatePolicy:       "auto",
			RuntimeCheckIntervalHours: 1,
			AgentMode:                 "auto",
			AgentChannel:              "stable",
			AntigravityMode:           "auto",
			AntigravityChannel:        "stable",
		},
		Terminal: NodeTerminalConfig{
			ShellMode: "system",
		},
		Translation: NodeTranslationServiceConfig{
			Enabled:         false,
			BaseURL:         DefaultTranslateBaseURL,
			AllowMeshBorrow: true,
			Plugin: NodeTranslationPluginConfig{
				DefaultEnabled: true,
				SourceLang:     "zh-CN",
				TargetLang:     "en",
				ReadingMode:    "bilingual",
			},
		},
		AI: NodeAIConfig{
			SystemOne: SystemOneConfig{
				Enabled:   false,
				Endpoint:  DefaultSystemOneURL,
				Model:     DefaultSystemOneModel,
				TimeoutMs: DefaultSystemOneTimeoutMs,
			},
		},
		Usage: NodeUsageConfig{
			LimitsRefreshMinutes: DefaultLimitsRefreshMinutes,
		},
	}
}
