package kongd

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/translate"
)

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

type MeshInterfaceConfig struct {
	Language                      string            `json:"language"`
	Scheme                        int               `json:"scheme"`
	Material                      int               `json:"material"`
	Density                       int               `json:"density"`
	Motion                        int               `json:"motion"`
	StreamHaptics                 bool              `json:"stream_haptics"`
	Tint                          bool              `json:"tint"`
	GlassPanes                    bool              `json:"glass_panes"`
	Layout                        int               `json:"layout"`
	ToolbarBehavior               string            `json:"toolbar_behavior"`
	HeaderBehavior                string            `json:"header_behavior"`
	FontFamily                    string            `json:"font_family,omitempty"`
	MonoFontFamily                string            `json:"mono_font_family,omitempty"`
	FontSize                      float64           `json:"font_size"`
	LineHeight                    float64           `json:"line_height"`
	UIScale                       float64           `json:"ui_scale"`
	ContentMaxWidth               float64           `json:"content_max_width,omitempty"`
	SidebarText                   float64           `json:"sidebar_text"`
	SidebarWidth                  float32           `json:"sidebar_width"`
	PreserveWidth                 bool              `json:"preserve_width"`
	Gesture                       string            `json:"gesture"`
	Trackpad                      bool              `json:"trackpad"`
	IconLocation                  string            `json:"icon_location"`
	ShowOnLaunch                  bool              `json:"show_on_launch"`
	TabIcons                      float64           `json:"tab_icons"`
	TabColor                      string            `json:"tab_color"`
	ShellTheme                    string            `json:"shell_theme"`
	PaddingX                      float64           `json:"padding_x"`
	PaddingY                      float64           `json:"padding_y"`
	FillProgram                   string            `json:"fill_program"`
	IncludeHeader                 bool              `json:"include_header"`
	HighlightActive               bool              `json:"highlight_active"`
	FadeInactive                  string            `json:"fade_inactive"`
	AutoBalance                   bool              `json:"auto_balance"`
	GoldenSplits                  bool              `json:"golden_splits,omitempty"`
	FocusMouse                    bool              `json:"focus_mouse"`
	FavoriteModels                []string          `json:"favorite_models,omitempty"`
	FastMode                      bool              `json:"fast_mode,omitempty"`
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

type MeshDeveloperConfig struct {
	Enabled           bool   `json:"enabled"`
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
	QuickInputs   []MeshRDQuickInput `json:"quick_inputs,omitempty"`
	HiddenToolbar []string           `json:"hidden_toolbar,omitempty"`
	MaxFPS        int                `json:"max_fps,omitempty"`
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

// NodeConfig holds strictly machine-local environment, listener, binary path,
// and local service backend configuration for one kongd node. It is NEVER
// replicated across peers.
type NodeConfig struct {
	Version             int                          `json:"version"`
	Revision            uint64                       `json:"revision"`
	UpdatedAtUnixMs     int64                        `json:"updated_at_unix_ms,omitempty"`
	OnboardingCompleted bool                         `json:"onboarding_completed,omitempty"`
	Network             ServerSettings               `json:"network"`
	Integrations        NodeIntegrationsConfig       `json:"integrations"`
	Terminal            NodeTerminalConfig           `json:"terminal"`
	Translation         NodeTranslationServiceConfig `json:"translation"`
}

type NodeIntegrationsConfig struct {
	AutoUpdateEngines         bool    `json:"auto_update_engines"`
	RuntimeUpdatePolicy       string  `json:"runtime_update_policy,omitempty"`
	RuntimeCheckIntervalHours float64 `json:"runtime_check_interval_hours,omitempty"`
	AgentMode                 string  `json:"codex_mode,omitempty"`
	CodexBinaryPath           string  `json:"codex_binary_path,omitempty"`
	AgentChannel              string  `json:"codex_channel,omitempty"`
	AntigravityMode           string  `json:"antigravity_mode,omitempty"`
	AntigravityBinaryPath     string  `json:"antigravity_binary_path,omitempty"`
	AntigravityChannel        string  `json:"antigravity_channel,omitempty"`
	ClaudeBinaryPath          string  `json:"claude_binary_path,omitempty"`
	CursorBinaryPath          string  `json:"cursor_binary_path,omitempty"`
	OpenCodeBinaryPath        string  `json:"open_code_binary_path,omitempty"`
	GrokBinaryPath            string  `json:"grok_binary_path,omitempty"`
	PiBinaryPath              string  `json:"pi_binary_path,omitempty"`
	KimiBinaryPath            string  `json:"kimi_binary_path,omitempty"`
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
			AutoArchiveSettledAfter: agentsvc.DefaultAutoArchiveSettledAfter,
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
			BaseURL:         translate.DefaultBaseURL,
			AllowMeshBorrow: true,
		},
	}
}

// NormalizeMeshProfile clamps and canonicalizes all MeshProfile fields.
func NormalizeMeshProfile(p *MeshProfile) {
	if p == nil {
		return
	}
	if p.Version == 0 {
		p.Version = 2
	}
	p.OriginHostID = strings.TrimSpace(p.OriginHostID)

	// Interface
	iface := &p.Interface
	iface.Scheme = max(0, min(2, iface.Scheme))
	iface.Material = max(0, min(1, iface.Material))
	iface.Density = max(0, min(1, iface.Density))
	iface.Motion = max(0, min(3, iface.Motion))
	iface.Layout = max(0, min(2, iface.Layout))
	iface.FontFamily = strings.TrimSpace(iface.FontFamily)
	iface.MonoFontFamily = strings.TrimSpace(iface.MonoFontFamily)
	if iface.FontSize <= 0 {
		iface.FontSize = 14
	}
	iface.FontSize = max(12, min(20, math.Round(iface.FontSize)))
	if iface.LineHeight <= 0 {
		iface.LineHeight = 1.62
	}
	iface.LineHeight = max(1.2, min(2.0, math.Round(iface.LineHeight*100)/100))
	if iface.UIScale <= 0 {
		iface.UIScale = 100
	}
	iface.UIScale = max(80, min(150, math.Round(iface.UIScale/5)*5))
	if iface.ContentMaxWidth <= 0 {
		iface.ContentMaxWidth = 840
	}
	iface.ContentMaxWidth = max(640, min(1400, math.Round(iface.ContentMaxWidth/20)*20))
	if iface.SidebarWidth <= 0 {
		iface.SidebarWidth = 288
	}
	iface.SidebarWidth = max(220, min(380, iface.SidebarWidth))
	if iface.SidebarText <= 0 {
		iface.SidebarText = 13
	}
	iface.SidebarText = max(13, min(20, iface.SidebarText))
	iface.TabIcons = max(0, min(3, iface.TabIcons))
	iface.PaddingX = max(0, min(80, iface.PaddingX))
	iface.PaddingY = max(0, min(80, iface.PaddingY))
	switch iface.IconLocation {
	case "Dock and menu bar", "Dock only", "Menu bar only":
	default:
		iface.IconLocation = "Dock and menu bar"
	}
	if strings.TrimSpace(iface.ShellTheme) == "" {
		iface.ShellTheme = "Use theme"
	}
	if strings.TrimSpace(iface.FillProgram) == "" {
		iface.FillProgram = "Automatic"
	}
	if strings.TrimSpace(iface.DefaultOpenInApp) == "" {
		iface.DefaultOpenInApp = "finder"
	} else {
		iface.DefaultOpenInApp = strings.ToLower(strings.TrimSpace(iface.DefaultOpenInApp))
	}
	switch strings.ToLower(strings.TrimSpace(iface.DefaultGitAction)) {
	case "commit", "create_pr":
		iface.DefaultGitAction = strings.ToLower(strings.TrimSpace(iface.DefaultGitAction))
	default:
		iface.DefaultGitAction = "commit_push"
	}
	switch strings.ToLower(strings.TrimSpace(iface.FollowUpBehavior)) {
	case "steer":
		iface.FollowUpBehavior = "steer"
	default:
		iface.FollowUpBehavior = "queue"
	}
	// Onboarding completion is strictly per-device and must never replicate via MeshProfile.
	iface.OnboardingCompleted = false

	// Themes
	if len(p.Themes.Custom) > 0 {
		seen := make(map[string]bool, len(p.Themes.Custom))
		clean := make([]MeshCustomTheme, 0, len(p.Themes.Custom))
		for _, th := range p.Themes.Custom {
			id := strings.TrimSpace(th.ID)
			if id == "" || seen[id] || len(th.Data) == 0 {
				continue
			}
			if p.Themes.DeletedIDs[id] > 0 {
				continue
			}
			seen[id] = true
			th.ID = id
			clean = append(clean, th)
		}
		sort.Slice(clean, func(i, j int) bool { return clean[i].ID < clean[j].ID })
		p.Themes.Custom = clean
	}

	// Terminal display
	term := &p.Terminal
	switch strings.ToLower(strings.TrimSpace(term.ExitBehavior)) {
	case "close-clean", "close-always":
		term.ExitBehavior = strings.ToLower(strings.TrimSpace(term.ExitBehavior))
	default:
		term.ExitBehavior = "keep"
	}
	if term.FontSize <= 0 {
		term.FontSize = 13
	}
	term.FontSize = max(9, min(32, term.FontSize))
	if term.LineHeight <= 0 {
		term.LineHeight = 1.15
	}
	term.LineHeight = max(0.9, min(2.0, term.LineHeight))
	if term.CellWidth <= 0 {
		term.CellWidth = 1.0
	}
	term.CellWidth = max(0.7, min(1.5, term.CellWidth))
	switch strings.ToLower(strings.TrimSpace(term.CursorStyle)) {
	case "bar", "underline":
		term.CursorStyle = strings.ToLower(strings.TrimSpace(term.CursorStyle))
	default:
		term.CursorStyle = "block"
	}
	switch strings.ToLower(strings.TrimSpace(term.RightClick)) {
	case "copy-or-paste", "paste":
		term.RightClick = strings.ToLower(strings.TrimSpace(term.RightClick))
	default:
		term.RightClick = "menu"
	}
	if term.ScrollbackMB <= 0 {
		term.ScrollbackMB = 10
	}
	term.ScrollbackMB = max(1, min(256, term.ScrollbackMB))
	if term.ScrollSpeed <= 0 {
		term.ScrollSpeed = 1.0
	}
	term.ScrollSpeed = max(0.25, min(4.0, term.ScrollSpeed))
	if term.MinContrast <= 0 {
		term.MinContrast = 1.0
	}
	term.MinContrast = max(1.0, min(21.0, term.MinContrast))

	// Updates
	switch strings.ToLower(strings.TrimSpace(p.Updates.Automation)) {
	case "check", "notify":
		p.Updates.Automation = "check"
	case "manual", "off":
		p.Updates.Automation = "manual"
	default:
		p.Updates.Automation = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.Updates.Channel)) {
	case "beta", "prerelease", "pre-release":
		p.Updates.Channel = "beta"
	default:
		p.Updates.Channel = "stable"
	}
	if p.Updates.IntervalHours <= 0 {
		p.Updates.IntervalHours = 4
	}
	p.Updates.IntervalHours = max(1, min(24, math.Round(p.Updates.IntervalHours)))

	// Usage
	switch strings.ToLower(strings.TrimSpace(p.Usage.Metric)) {
	case "cost", "tokens":
		p.Usage.Metric = strings.ToLower(strings.TrimSpace(p.Usage.Metric))
	default:
		p.Usage.Metric = "limits"
	}
	switch p.Usage.WindowDays {
	case 1, 7, 30, 90:
	default:
		p.Usage.WindowDays = 30
	}
	switch strings.ToLower(strings.TrimSpace(p.Usage.BreakdownTab)) {
	case "time":
		p.Usage.BreakdownTab = "time"
	default:
		p.Usage.BreakdownTab = "model"
	}

	// Remote Desktop
	switch p.RemoteDesktop.MaxFPS {
	case 60, 120, 144:
	default:
		p.RemoteDesktop.MaxFPS = 0
	}

	// Archive
	p.Archive.AutoArchiveSettledAfter = agentsvc.NormalizeAutoArchiveSettledAfter(p.Archive.AutoArchiveSettledAfter)

	// Translation display prefs (no URL/model/secret)
	tr := &p.Translation
	tr.SourceLang = strings.TrimSpace(tr.SourceLang)
	if tr.SourceLang == "" {
		tr.SourceLang = "zh-CN"
	}
	tr.TargetLang = strings.TrimSpace(tr.TargetLang)
	if tr.TargetLang == "" {
		tr.TargetLang = "en"
	}
	switch strings.ToLower(strings.TrimSpace(tr.ReadingMode)) {
	case "chinese", "english":
		tr.ReadingMode = strings.ToLower(strings.TrimSpace(tr.ReadingMode))
	default:
		tr.ReadingMode = "bilingual"
	}
	if len(tr.AgentOverrides) > 0 {
		clean := make(map[string]bool, len(tr.AgentOverrides))
		for k, v := range tr.AgentOverrides {
			if nk := agentsvc.NormalizeEngine(k); nk != "" {
				clean[nk] = v
			}
		}
		tr.AgentOverrides = clean
	}
	if len(tr.SessionOverrides) > 256 {
		keys := make([]string, 0, len(tr.SessionOverrides))
		for k := range tr.SessionOverrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		clean := make(map[string]bool, 256)
		for _, k := range keys[len(keys)-256:] {
			clean[k] = tr.SessionOverrides[k]
		}
		tr.SessionOverrides = clean
	}

	// Network (personal Iroh relay list replicated across all mesh nodes/clients)
	if len(p.Network.IrohRelays) > 0 {
		if norm, _, err := NormalizeCustomIrohRelays(p.Network.IrohRelays, ""); err == nil {
			p.Network.IrohRelays = norm
		}
	}
	if p.Network.IrohRelaysUpdatedAtUnix < 0 {
		p.Network.IrohRelaysUpdatedAtUnix = 0
	}
}

// NormalizeNodeConfig clamps and sanitizes node-local settings.
func NormalizeNodeConfig(c *NodeConfig) {
	if c == nil {
		return
	}
	if c.Version == 0 {
		c.Version = 2
	}
	integ := &c.Integrations
	switch strings.ToLower(strings.TrimSpace(integ.RuntimeUpdatePolicy)) {
	case "auto":
		integ.RuntimeUpdatePolicy = "auto"
		integ.AutoUpdateEngines = true
	case "manual", "off":
		integ.RuntimeUpdatePolicy = "manual"
		integ.AutoUpdateEngines = false
	case "check", "notify":
		integ.RuntimeUpdatePolicy = "check"
		integ.AutoUpdateEngines = false
	default:
		if integ.AutoUpdateEngines {
			integ.RuntimeUpdatePolicy = "auto"
		} else {
			integ.RuntimeUpdatePolicy = "check"
		}
	}
	if integ.RuntimeCheckIntervalHours <= 0 {
		integ.RuntimeCheckIntervalHours = 1
	}
	integ.RuntimeCheckIntervalHours = max(1, min(24, math.Round(integ.RuntimeCheckIntervalHours)))
	switch strings.ToLower(strings.TrimSpace(integ.AgentMode)) {
	case "managed", "custom":
		integ.AgentMode = strings.ToLower(strings.TrimSpace(integ.AgentMode))
	default:
		integ.AgentMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(integ.AgentChannel)) {
	case "beta", "prerelease", "pre-release":
		integ.AgentChannel = "beta"
	default:
		integ.AgentChannel = "stable"
	}
	switch strings.ToLower(strings.TrimSpace(integ.AntigravityMode)) {
	case "managed", "custom":
		integ.AntigravityMode = strings.ToLower(strings.TrimSpace(integ.AntigravityMode))
	default:
		integ.AntigravityMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(integ.AntigravityChannel)) {
	case "beta", "prerelease", "pre-release":
		integ.AntigravityChannel = "beta"
	default:
		integ.AntigravityChannel = "stable"
	}
	integ.CodexBinaryPath = strings.TrimSpace(integ.CodexBinaryPath)
	integ.AntigravityBinaryPath = strings.TrimSpace(integ.AntigravityBinaryPath)
	integ.ClaudeBinaryPath = strings.TrimSpace(integ.ClaudeBinaryPath)
	integ.CursorBinaryPath = strings.TrimSpace(integ.CursorBinaryPath)
	integ.OpenCodeBinaryPath = strings.TrimSpace(integ.OpenCodeBinaryPath)
	integ.GrokBinaryPath = strings.TrimSpace(integ.GrokBinaryPath)
	integ.PiBinaryPath = strings.TrimSpace(integ.PiBinaryPath)
	integ.KimiBinaryPath = strings.TrimSpace(integ.KimiBinaryPath)

	switch strings.ToLower(strings.TrimSpace(c.Terminal.ShellMode)) {
	case "zsh", "bash", "powershell", "cmd", "custom":
		c.Terminal.ShellMode = strings.ToLower(strings.TrimSpace(c.Terminal.ShellMode))
	default:
		c.Terminal.ShellMode = "system"
	}
	c.Terminal.CustomShell = strings.TrimSpace(c.Terminal.CustomShell)

	c.Translation.BaseURL = strings.TrimSpace(c.Translation.BaseURL)
	if c.Translation.BaseURL == "" {
		c.Translation.BaseURL = translate.DefaultBaseURL
	}
	c.Translation.Model = strings.TrimSpace(c.Translation.Model)
}

func meshProfileWins(candidate, current MeshProfile) bool {
	if candidate.UpdatedAtUnixMs != current.UpdatedAtUnixMs {
		return candidate.UpdatedAtUnixMs > current.UpdatedAtUnixMs
	}
	if candidate.Revision != current.Revision {
		return candidate.Revision > current.Revision
	}
	return candidate.OriginHostID > current.OriginHostID
}

func meshSectionJSONEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ab) == string(bb)
}

func mergeChangedMapEntries[K comparable, V comparable](cur, base, next map[K]V) map[K]V {
	out := maps.Clone(cur)
	for k, bVal := range base {
		if nVal, ok := next[k]; !ok {
			if curVal, exists := out[k]; exists && curVal == bVal {
				delete(out, k)
			}
		} else if nVal != bVal {
			if out == nil {
				out = make(map[K]V)
			}
			out[k] = nVal
		}
	}
	for k, nVal := range next {
		if _, wasInBase := base[k]; !wasInBase {
			if out == nil {
				out = make(map[K]V)
			}
			out[k] = nVal
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ReconcileClientMeshProfileSet merges a client's MeshProfile update against the
// server's authoritative current profile when the client edited on top of an older
// snapshot (e.g., mobile waking from background or concurrent client changes).
// Only sections and map entries actually modified between base and next are applied
// onto cur, preventing unrelated client actions (such as Composer model selection)
// from resetting Translation toggles or overrides set on another device.
func ReconcileClientMeshProfileSet(cur MeshProfile, base *MeshProfile, next MeshProfile) MeshProfile {
	NormalizeMeshProfile(&cur)
	NormalizeMeshProfile(&next)
	if base == nil {
		if next.Revision > 0 && next.Revision < cur.Revision {
			isDefaultTr := func(t MeshTranslationPrefs) bool {
				return !t.Enabled && !t.LearningEnabled && len(t.AgentOverrides) == 0 && len(t.SessionOverrides) == 0
			}
			if isDefaultTr(next.Translation) && !isDefaultTr(cur.Translation) {
				next.Translation = cur.Translation
				next.Translation.AgentOverrides = maps.Clone(cur.Translation.AgentOverrides)
				next.Translation.SessionOverrides = maps.Clone(cur.Translation.SessionOverrides)
			}
		}
		return next
	}

	b := *base
	NormalizeMeshProfile(&b)
	if b.Revision == cur.Revision {
		return next
	}

	out := cur
	if !meshSectionJSONEqual(b.Interface, next.Interface) {
		mergedDetails := mergeChangedMapEntries(cur.Interface.ThreadDetailsItems, b.Interface.ThreadDetailsItems, next.Interface.ThreadDetailsItems)
		mergedScripts := mergeChangedMapEntries(cur.Interface.PreferredScriptByProject, b.Interface.PreferredScriptByProject, next.Interface.PreferredScriptByProject)
		out.Interface = next.Interface
		out.Interface.ThreadDetailsItems = mergedDetails
		out.Interface.PreferredScriptByProject = mergedScripts
	}
	if !meshSectionJSONEqual(b.Themes, next.Themes) {
		out.Themes = next.Themes
	}
	if !meshSectionJSONEqual(b.Shortcuts, next.Shortcuts) {
		out.Shortcuts = next.Shortcuts
	}
	if !meshSectionJSONEqual(b.Notifications, next.Notifications) {
		out.Notifications = next.Notifications
	}
	if !meshSectionJSONEqual(b.Terminal, next.Terminal) {
		out.Terminal = next.Terminal
	}
	if !meshSectionJSONEqual(b.Updates, next.Updates) {
		out.Updates = next.Updates
	}
	if !meshSectionJSONEqual(b.Developer, next.Developer) {
		out.Developer = next.Developer
	}
	if !meshSectionJSONEqual(b.Usage, next.Usage) {
		out.Usage = next.Usage
	}
	if !meshSectionJSONEqual(b.RemoteDesktop, next.RemoteDesktop) {
		out.RemoteDesktop = next.RemoteDesktop
	}
	if !meshSectionJSONEqual(b.Archive, next.Archive) {
		out.Archive = next.Archive
	}
	if !meshSectionJSONEqual(b.Network, next.Network) {
		out.Network = next.Network
	}
	if !meshSectionJSONEqual(b.Translation, next.Translation) {
		if b.Translation.Enabled != next.Translation.Enabled {
			out.Translation.Enabled = next.Translation.Enabled
		}
		if b.Translation.DefaultEnabled != next.Translation.DefaultEnabled {
			out.Translation.DefaultEnabled = next.Translation.DefaultEnabled
		}
		if b.Translation.SourceLang != next.Translation.SourceLang {
			out.Translation.SourceLang = next.Translation.SourceLang
		}
		if b.Translation.TargetLang != next.Translation.TargetLang {
			out.Translation.TargetLang = next.Translation.TargetLang
		}
		if b.Translation.ReadingMode != next.Translation.ReadingMode {
			out.Translation.ReadingMode = next.Translation.ReadingMode
		}
		if b.Translation.LearningEnabled != next.Translation.LearningEnabled {
			out.Translation.LearningEnabled = next.Translation.LearningEnabled
		}
		if b.Translation.LearningExpanded != next.Translation.LearningExpanded {
			out.Translation.LearningExpanded = next.Translation.LearningExpanded
		}
		out.Translation.AgentOverrides = mergeChangedMapEntries(cur.Translation.AgentOverrides, b.Translation.AgentOverrides, next.Translation.AgentOverrides)
		out.Translation.SessionOverrides = mergeChangedMapEntries(cur.Translation.SessionOverrides, b.Translation.SessionOverrides, next.Translation.SessionOverrides)
	}
	if !meshSectionJSONEqual(b.Composer, next.Composer) {
		if b.Composer.LastProjectID != next.Composer.LastProjectID {
			out.Composer.LastProjectID = next.Composer.LastProjectID
		}
		mergedProj := maps.Clone(cur.Composer.Projects)
		for pid, bSel := range b.Composer.Projects {
			if nSel, ok := next.Composer.Projects[pid]; !ok {
				if curSel, exists := mergedProj[pid]; exists && meshSectionJSONEqual(curSel, bSel) {
					delete(mergedProj, pid)
				}
			} else if !meshSectionJSONEqual(bSel, nSel) {
				if mergedProj == nil {
					mergedProj = make(map[string]MeshComposerProjectSelection)
				}
				mergedProj[pid] = nSel
			}
		}
		for pid, nSel := range next.Composer.Projects {
			if _, wasInBase := b.Composer.Projects[pid]; !wasInBase {
				if mergedProj == nil {
					mergedProj = make(map[string]MeshComposerProjectSelection)
				}
				mergedProj[pid] = nSel
			}
		}
		if len(mergedProj) == 0 {
			out.Composer.Projects = nil
		} else {
			out.Composer.Projects = mergedProj
		}
	}
	NormalizeMeshProfile(&out)
	return out
}

// MergeMeshProfiles reconciles a local MeshProfile with an incoming peer
// MeshProfile deterministically via (Revision, UpdatedAtUnixMs, OriginHostID)
// while union-merging custom themes and respecting theme deletion tombstones.
func MergeMeshProfiles(local, incoming MeshProfile) (MeshProfile, bool) {
	NormalizeMeshProfile(&local)
	NormalizeMeshProfile(&incoming)

	// Merge custom theme tombstones (keep maximum deletion timestamp per theme ID).
	mergedDeleted := make(map[string]int64)
	for id, ts := range local.Themes.DeletedIDs {
		if ts > 0 {
			mergedDeleted[id] = ts
		}
	}
	for id, ts := range incoming.Themes.DeletedIDs {
		if ts > mergedDeleted[id] {
			mergedDeleted[id] = ts
		}
	}

	// Decide winner for scalar fields.
	winner := local
	loser := incoming
	wonByIncoming := meshProfileWins(incoming, local)
	if wonByIncoming {
		winner = incoming
		loser = local
	}

	// Union custom themes (winner takes precedence on duplicate IDs; tombstones filter deleted themes).
	byID := make(map[string]MeshCustomTheme, len(winner.Themes.Custom)+len(loser.Themes.Custom))
	for _, th := range loser.Themes.Custom {
		if mergedDeleted[th.ID] == 0 {
			byID[th.ID] = th
		}
	}
	for _, th := range winner.Themes.Custom {
		if mergedDeleted[th.ID] == 0 {
			byID[th.ID] = th
		}
	}
	mergedCustom := make([]MeshCustomTheme, 0, len(byID))
	for _, th := range byID {
		mergedCustom = append(mergedCustom, th)
	}
	sort.Slice(mergedCustom, func(i, j int) bool { return mergedCustom[i].ID < mergedCustom[j].ID })

	out := winner
	if loser.Revision > out.Revision {
		out.Revision = loser.Revision
	}
	if loser.UpdatedAtUnixMs > out.UpdatedAtUnixMs {
		out.UpdatedAtUnixMs = loser.UpdatedAtUnixMs
	}
	out.Themes.Custom = mergedCustom
	if len(mergedDeleted) > 0 {
		out.Themes.DeletedIDs = mergedDeleted
	} else {
		out.Themes.DeletedIDs = nil
	}

	// Reconcile personal Iroh relay config by its own timestamp so a node with
	// unconfigured relays never wipes another node's relays due to unrelated edits.
	localHasRelays := len(local.Network.IrohRelays) > 0 || local.Network.IrohDisableDefaultRelays
	incomingHasRelays := len(incoming.Network.IrohRelays) > 0 || incoming.Network.IrohDisableDefaultRelays
	switch {
	case incoming.Network.IrohRelaysUpdatedAtUnix > local.Network.IrohRelaysUpdatedAtUnix:
		out.Network = MeshNetworkConfig{
			IrohRelays:               slices.Clone(incoming.Network.IrohRelays),
			IrohDisableDefaultRelays: incoming.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  incoming.Network.IrohRelaysUpdatedAtUnix,
		}
	case local.Network.IrohRelaysUpdatedAtUnix > incoming.Network.IrohRelaysUpdatedAtUnix:
		out.Network = MeshNetworkConfig{
			IrohRelays:               slices.Clone(local.Network.IrohRelays),
			IrohDisableDefaultRelays: local.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  local.Network.IrohRelaysUpdatedAtUnix,
		}
	case incomingHasRelays && !localHasRelays:
		out.Network = MeshNetworkConfig{
			IrohRelays:               slices.Clone(incoming.Network.IrohRelays),
			IrohDisableDefaultRelays: incoming.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  incoming.Network.IrohRelaysUpdatedAtUnix,
		}
	case localHasRelays && !incomingHasRelays:
		out.Network = MeshNetworkConfig{
			IrohRelays:               slices.Clone(local.Network.IrohRelays),
			IrohDisableDefaultRelays: local.Network.IrohDisableDefaultRelays,
			IrohRelaysUpdatedAtUnix:  local.Network.IrohRelaysUpdatedAtUnix,
		}
	}

	// Protect configured Translation preferences when a newly paired peer with a
	// higher revision (from unrelated UI edits) still carries an untouched default
	// Translation block.
	isUnconfiguredTranslation := func(t MeshTranslationPrefs) bool {
		return !t.Enabled && t.DefaultEnabled && t.ReadingMode == "bilingual" &&
			!t.LearningEnabled && !t.LearningExpanded &&
			len(t.AgentOverrides) == 0 && len(t.SessionOverrides) == 0
	}
	if isUnconfiguredTranslation(winner.Translation) && !isUnconfiguredTranslation(loser.Translation) {
		out.Translation = loser.Translation
		out.Translation.AgentOverrides = maps.Clone(loser.Translation.AgentOverrides)
		out.Translation.SessionOverrides = maps.Clone(loser.Translation.SessionOverrides)
	}

	NormalizeMeshProfile(&out)

	translationChanged := local.Translation.Enabled != out.Translation.Enabled ||
		local.Translation.DefaultEnabled != out.Translation.DefaultEnabled ||
		local.Translation.ReadingMode != out.Translation.ReadingMode ||
		local.Translation.LearningEnabled != out.Translation.LearningEnabled ||
		local.Translation.LearningExpanded != out.Translation.LearningExpanded ||
		!maps.Equal(local.Translation.AgentOverrides, out.Translation.AgentOverrides) ||
		!maps.Equal(local.Translation.SessionOverrides, out.Translation.SessionOverrides)

	changed := wonByIncoming ||
		out.Revision != local.Revision ||
		out.UpdatedAtUnixMs != local.UpdatedAtUnixMs ||
		translationChanged ||
		!slices.EqualFunc(local.Themes.Custom, out.Themes.Custom, func(a, b MeshCustomTheme) bool {
			return a.ID == b.ID && string(a.Data) == string(b.Data)
		}) ||
		len(local.Themes.DeletedIDs) != len(out.Themes.DeletedIDs) ||
		!slices.Equal(local.Network.IrohRelays, out.Network.IrohRelays) ||
		local.Network.IrohDisableDefaultRelays != out.Network.IrohDisableDefaultRelays ||
		local.Network.IrohRelaysUpdatedAtUnix != out.Network.IrohRelaysUpdatedAtUnix
	return out, changed
}
