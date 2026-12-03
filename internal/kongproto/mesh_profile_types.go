package kongproto

import (
	"encoding/json"
)

// SidebarSessionGroupDetached marks an explicitly detached session in SidebarSessionGroups
// so automatic parent/fork lineage no longer groups it into a parent folder.
const SidebarSessionGroupDetached = "-"

// MeshProfile holds all user-personal, machine-independent display and interaction
// preferences owned by kongd and replicated automatically across interconnected
// mesh nodes. It intentionally excludes machine-local binary paths, local service
// URLs, and credentials (those belong exclusively in NodeConfig).
type MeshProfile struct {
	Version         int                     `json:"version"`
	Revision        uint64                  `json:"revision"`
	UpdatedAtUnixMs int64                   `json:"updated_at_unix_ms,omitempty"`
	OriginHostID    string                  `json:"origin_host_id,omitempty"`
	Interface       MeshInterfaceConfig     `json:"interface"`
	Themes          MeshThemesConfig        `json:"themes"`
	Shortcuts       MeshShortcutsConfig     `json:"shortcuts"`
	Notifications   MeshNotificationsConfig `json:"notifications"`
	Terminal        MeshTerminalConfig      `json:"terminal"`
	Updates         MeshUpdatesConfig       `json:"updates"`
	Developer       MeshDeveloperConfig     `json:"developer"`
	Usage           MeshUsageConfig         `json:"usage"`
	RemoteDesktop   MeshRemoteDesktopConfig `json:"remote_desktop"`
	Archive         MeshArchiveConfig       `json:"archive"`
	Translation     MeshTranslationPrefs    `json:"translation"`
	Composer        MeshComposerPrefs       `json:"composer"`
	Network         MeshNetworkConfig       `json:"network"`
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
	Language        string  `json:"language"`
	Scheme          int     `json:"scheme"`
	Material        int     `json:"material"`
	MobileMaterial  *int    `json:"mobile_material,omitempty"`
	Density         int     `json:"density"`
	Motion          int     `json:"motion"`
	StreamHaptics   bool    `json:"stream_haptics"`
	Tint            bool    `json:"tint"`
	GlassPanes      bool    `json:"glass_panes"`
	Layout          int     `json:"layout"`
	ToolbarBehavior string  `json:"toolbar_behavior"`
	HeaderBehavior  string  `json:"header_behavior"`
	FontFamily      string  `json:"font_family,omitempty"`
	MonoFontFamily  string  `json:"mono_font_family,omitempty"`
	FontSize        float64 `json:"font_size"`
	LineHeight      float64 `json:"line_height"`
	UIScale         float64 `json:"ui_scale"`
	ContentMaxWidth float64 `json:"content_max_width,omitempty"`
	SidebarText     float64 `json:"sidebar_text"`
	SidebarWidth    float32 `json:"sidebar_width"`
	PreserveWidth   bool    `json:"preserve_width"`
	Gesture         string  `json:"gesture"`
	Trackpad        bool    `json:"trackpad"`
	IconLocation    string  `json:"icon_location"`
	ShowOnLaunch    bool    `json:"show_on_launch"`
	TabIcons        float64 `json:"tab_icons"`
	TabColor        string  `json:"tab_color"`
	ShellTheme      string  `json:"shell_theme"`
	PaddingX        float64 `json:"padding_x"`
	PaddingY        float64 `json:"padding_y"`
	FillProgram     string  `json:"fill_program"`
	IncludeHeader   bool    `json:"include_header"`
	HighlightActive bool    `json:"highlight_active"`
	FadeInactive    string  `json:"fade_inactive"`
	AutoBalance     bool    `json:"auto_balance"`
	GoldenSplits    bool    `json:"golden_splits,omitempty"`
	FocusMouse      bool    `json:"focus_mouse"`
	// FavoriteModels is deprecated on MeshProfile (model favorites are now strictly
	// per-device in NodeConfig.Integrations.FavoriteModels). Retained only for
	// legacy JSON decoding during one-time origin-host adoption and cleared during normalization.
	FavoriteModels []string `json:"favorite_models,omitempty"`
	FastMode       bool     `json:"fast_mode,omitempty"`
	// OnboardingCompleted is deprecated on MeshProfile (onboarding state is now
	// strictly per-device in NodeConfig on desktop and bootstrap_gateways.json on
	// mobile). Retained only for legacy JSON decoding and cleared during normalization.
	OnboardingCompleted           bool              `json:"onboarding_completed,omitempty"`
	ScreensaverIdle               string            `json:"screensaver_idle"`
	ScreensaverShowHUD            bool              `json:"screensaver_show_hud"`
	HideModelServiceTierWarnings  bool              `json:"hide_model_service_tier_warnings,omitempty"`
	AutoContinueRestartedSessions bool              `json:"auto_continue_restarted_sessions"`
	AutoShowFloatingDevicePreview *bool             `json:"auto_show_floating_device_preview,omitempty"`
	DefaultOpenInApp              string            `json:"default_open_in_app,omitempty"`
	DefaultGitAction              string            `json:"default_git_action,omitempty"`
	FollowUpBehavior              string            `json:"follow_up_behavior,omitempty"`
	VoicePreferBuiltInMic         bool              `json:"voice_prefer_built_in_mic,omitempty"`
	ThreadDetailsOpen             bool              `json:"thread_details_open,omitempty"`
	ThreadDetailsItems            map[string]bool   `json:"thread_details_items,omitempty"`
	PreferredScriptByProject      map[string]string `json:"preferred_script_by_project,omitempty"`
	SidebarSessionGroups          map[string]string `json:"sidebar_session_groups,omitempty"`
	SidebarSessionGroupsUpdatedAtMs int64           `json:"sidebar_session_groups_updated_at_ms,omitempty"`
}

// MeshCustomTheme carries a full serialized AppTheme keyed by ID so kongd can
// merge and replicate custom themes across mesh nodes without importing UI code.
type MeshCustomTheme struct {
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}

type MeshThemesConfig struct {
	LightExtended bool              `json:"light_extended"`
	DarkExtended  bool              `json:"dark_extended"`
	LightID       string            `json:"light_id"`
	DarkID        string            `json:"dark_id"`
	Custom        []MeshCustomTheme `json:"custom,omitempty"`
	DeletedIDs    map[string]int64  `json:"deleted_ids,omitempty"`
}

type MeshShortcutBinding struct {
	Action string `json:"action"`
	Key    string `json:"key"`
}

type MeshShortcutsConfig struct {
	Recorded     map[string]string     `json:"recorded,omitempty"`
	Order        []string              `json:"order,omitempty"`
	FileBindings []MeshShortcutBinding `json:"file_bindings,omitempty"`
}

type MeshStatusNotificationConfig struct {
	Enabled   bool   `json:"enabled"`
	Tabs      bool   `json:"tabs"`
	System    bool   `json:"system"`
	Dock      bool   `json:"dock"`
	Sound     bool   `json:"sound"`
	SoundName string `json:"sound_name"`
}

//archlint:allow ARCH-STATE flat MeshProfile JSON wire and SQLite schema
type MeshNotificationsConfig struct {
	Position          int                          `json:"position"`
	Tabs              bool                         `json:"tabs"`
	System            bool                         `json:"system"`
	Dock              bool                         `json:"dock"`
	Sounds            bool                         `json:"sounds"`
	Terminal          bool                         `json:"terminal"`
	TailscaleSignIn   bool                         `json:"tailscale_sign_in"`
	TailscaleApproval bool                         `json:"tailscale_approval"`
	TailscaleFailures bool                         `json:"tailscale_failures"`
	Volume            float64                      `json:"volume"`
	Working           MeshStatusNotificationConfig `json:"working"`
	Blocked           MeshStatusNotificationConfig `json:"blocked"`
	Error             MeshStatusNotificationConfig `json:"error"`
	Done              MeshStatusNotificationConfig `json:"done"`
}

type MeshTerminalConfig struct {
	ExitBehavior string  `json:"exit_behavior"`
	FontFamily   string  `json:"font_family,omitempty"`
	FontSize     float64 `json:"font_size"`
	LineHeight   float64 `json:"line_height"`
	CellWidth    float64 `json:"cell_width"`
	FontThicken  bool    `json:"font_thicken"`
	CursorStyle  string  `json:"cursor_style"`
	CursorBlink  bool    `json:"cursor_blink"`
	OptionAsAlt  bool    `json:"option_as_alt"`
	CopyOnSelect bool    `json:"copy_on_select"`
	RightClick   string  `json:"right_click"`
	ScrollbackMB float64 `json:"scrollback_mb"`
	ScrollSpeed  float64 `json:"scroll_speed"`
	MinContrast  float64 `json:"min_contrast"`
}

type MeshUpdatesConfig struct {
	Automation    string  `json:"automation"`
	Channel       string  `json:"channel"`
	IntervalHours float64 `json:"interval_hours,omitempty"`
}

//archlint:allow ARCH-STATE flat JSON serialization schema for developer settings
type MeshDeveloperConfig struct {
	Enabled           bool   `json:"enabled"`
	FakeAgentSandbox  bool   `json:"fake_agent_sandbox,omitempty"`
	PromptSuggestions bool   `json:"prompt_suggestions,omitempty"`
	MinimalStream     bool   `json:"minimal_stream,omitempty"`
	LayoutGuides      bool   `json:"layout_guides,omitempty"`
	MetalHUD          bool   `json:"metal_hud,omitempty"`
	MetalHUDLayout    string `json:"metal_hud_layout,omitempty"`
	MetalHUDScale     int    `json:"metal_hud_scale,omitempty"`
}

type MeshUsageConfig struct {
	Metric          string   `json:"metric,omitempty"`
	WindowDays      int      `json:"window_days,omitempty"`
	BreakdownTab    string   `json:"breakdown_tab,omitempty"`
	HiddenProviders []string `json:"hidden_providers,omitempty"`
}

type MeshRDQuickInput struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Text  string `json:"text"`
}

type MeshRemoteDesktopConfig struct {
	QuickInputs           []MeshRDQuickInput `json:"quick_inputs,omitempty"`
	HiddenToolbar         []string           `json:"hidden_toolbar,omitempty"`
	MaxFPS                int                `json:"max_fps,omitempty"`
	CloseWindowAction     string             `json:"close_window_action,omitempty"`
	KeepBackgroundFullFPS bool               `json:"keep_background_full_fps,omitempty"`
	AutoPiPOnMinimize     bool               `json:"auto_pip_on_minimize,omitempty"`
	UpdatedAtMs           int64              `json:"updated_at_ms,omitempty"`
}

type MeshArchiveConfig struct {
	AutoArchiveSettledAfter string `json:"auto_archive_settled_after,omitempty"`
}

// MeshTranslationPrefs holds ONLY machine-independent translation presentation
// preferences. Service endpoint URLs, model names, and API keys belong strictly
// in NodeConfig.Translation on each node.
type MeshTranslationPrefs struct {
	Enabled          bool            `json:"enabled"`
	DefaultEnabled   bool            `json:"default_enabled"`
	SourceLang       string          `json:"source_lang,omitempty"`
	TargetLang       string          `json:"target_lang,omitempty"`
	ReadingMode      string          `json:"reading_mode,omitempty"` // "bilingual" | "chinese" | "english"
	LearningEnabled  bool            `json:"learning_enabled,omitempty"`
	LearningExpanded bool            `json:"learning_expanded,omitempty"`
	AgentOverrides   map[string]bool `json:"agent_overrides,omitempty"`
	SessionOverrides map[string]bool `json:"session_overrides,omitempty"`
	UpdatedAtMs      int64           `json:"updated_at_ms,omitempty"`
}

type MeshComposerProjectSelection struct {
	Engine             string `json:"engine,omitempty"`
	Model              string `json:"model,omitempty"`
	Effort             string `json:"effort,omitempty"`
	ContextWindow      string `json:"context_window,omitempty"`
	AlwaysThinking     *bool  `json:"always_thinking,omitempty"`
	Ultracode          bool   `json:"ultracode,omitempty"`
	ProviderInstanceID string `json:"provider_instance_id,omitempty"`
}

type MeshComposerPrefs struct {
	LastProjectID string                                  `json:"last_project_id,omitempty"`
	Projects      map[string]MeshComposerProjectSelection `json:"projects,omitempty"`
}

const (
	ProxyModeSystem = "system"
	ProxyModeOff    = "off"
	ProxyModeManual = "manual"
)

// NodeProxyConfig configures outbound HTTP/HTTPS/SOCKS proxy behavior for one
// Kong node and its spawned extension/agent subprocesses.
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
	ClientState         NodeClientStateConfig        `json:"client_state,omitempty"`
}

type NodeIntegrationsConfig struct {
	AutoUpdateEngines         bool     `json:"auto_update_engines"`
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

type NodeTerminalConfig struct {
	ShellMode   string `json:"shell_mode"`
	CustomShell string `json:"custom_shell,omitempty"`
}

// NodeTranslationServiceConfig configures this node's local translation backend
// (typically a host-local OpenAI-compatible gateway such as Magpie at
// http://127.0.0.1:3425/v1). APIKey is write-only on RPC input and is stored
// exclusively in the node's 0600 secret store, never returned over the wire.
type NodeTranslationServiceConfig struct {
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"base_url,omitempty"`
	Model           string `json:"model,omitempty"`
	HasAPIKey       bool   `json:"has_api_key,omitempty"`
	APIKey          string `json:"api_key,omitempty"`
	ClearAPIKey     bool   `json:"clear_api_key,omitempty"`
	AllowMeshBorrow bool   `json:"allow_mesh_borrow"`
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
	activeNotif := MeshStatusNotificationConfig{
		Enabled:   true,
		Tabs:      true,
		System:    true,
		Dock:      true,
		Sound:     true,
		SoundName: "Attention",
	}
	errNotif := activeNotif
	errNotif.SoundName = "Error"
	doneNotif := activeNotif
	doneNotif.SoundName = "Success"

	return MeshProfile{
		Version: 2,
		Interface: MeshInterfaceConfig{
			Scheme:                        0,
			Material:                      1,
			Density:                       0,
			Motion:                        0,
			StreamHaptics:                 true,
			Tint:                          true,
			GlassPanes:                    true,
			Layout:                        1,
			ToolbarBehavior:               "Always show",
			HeaderBehavior:                "Always show",
			FontSize:                      14,
			LineHeight:                    1.62,
			UIScale:                       100,
			ContentMaxWidth:               840,
			SidebarText:                   13,
			SidebarWidth:                  288,
			PreserveWidth:                 true,
			Gesture:                       "Swipe",
			Trackpad:                      true,
			IconLocation:                  "Dock and menu bar",
			ShowOnLaunch:                  true,
			TabIcons:                      3,
			TabColor:                      "Never",
			ShellTheme:                    "Use theme",
			PaddingX:                      10,
			PaddingY:                      6,
			FillProgram:                   "Automatic",
			IncludeHeader:                 true,
			FadeInactive:                  "Surface & Content",
			AutoBalance:                   true,
			ScreensaverIdle:               "Off",
			ScreensaverShowHUD:            true,
			AutoContinueRestartedSessions: true,
			DefaultOpenInApp:              "finder",
			DefaultGitAction:              "commit_push",
			FollowUpBehavior:              "queue",
		},
		Themes: MeshThemesConfig{
			LightExtended: true,
			DarkExtended:  true,
			LightID:       "starlight-mist",
			DarkID:        "obsidian-dusk",
		},
		Shortcuts: MeshShortcutsConfig{
			Recorded: map[string]string{},
		},
		Notifications: MeshNotificationsConfig{
			Position:          5,
			Tabs:              true,
			System:            true,
			Dock:              true,
			Sounds:            false,
			Terminal:          false,
			TailscaleSignIn:   true,
			TailscaleApproval: true,
			TailscaleFailures: true,
			Volume:            0.6,
			Working:           MeshStatusNotificationConfig{Enabled: true, Tabs: true, SoundName: "Loading"},
			Blocked:           activeNotif,
			Error:             errNotif,
			Done:              doneNotif,
		},
		Terminal: MeshTerminalConfig{
			ExitBehavior: "keep",
			FontSize:     13,
			LineHeight:   1.15,
			CellWidth:    1.0,
			CursorStyle:  "block",
			CursorBlink:  true,
			RightClick:   "menu",
			ScrollbackMB: 10,
			ScrollSpeed:  1.0,
			MinContrast:  1.0,
		},
		Updates: MeshUpdatesConfig{
			Automation:    "auto",
			Channel:       "stable",
			IntervalHours: 4,
		},
		Developer: MeshDeveloperConfig{
			Enabled:        true,
			MetalHUDLayout: "standard",
			MetalHUDScale:  0,
		},
		Usage: MeshUsageConfig{
			Metric:       "limits",
			WindowDays:   30,
			BreakdownTab: "model",
		},
		Archive: MeshArchiveConfig{
			AutoArchiveSettledAfter: DefaultAutoArchiveSettledAfter,
		},
		Translation: MeshTranslationPrefs{
			DefaultEnabled: true,
			SourceLang:     "zh-CN",
			TargetLang:     "en",
			ReadingMode:    "bilingual",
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
			AutoUpdateEngines:         false,
			RuntimeUpdatePolicy:       "check",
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
		},
	}
}
