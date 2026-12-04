package prefs

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"maps"
	"math"
	"sort"
	"strings"
)

const (
	TranslationModeBilingual = "bilingual"
	TranslationModeChinese   = "chinese"
	TranslationModeEnglish   = "english"
)

// TranslationPluginPreferences is the client-side view of one device's Phrase
// Translate settings. The authoritative copy lives in that device's
// NodeConfig.Translation; backend URLs, models, and API keys are not mirrored here.
type TranslationPluginPreferences struct {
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

func DefaultTranslationPluginPreferences() TranslationPluginPreferences {
	return TranslationPluginPreferences{
		Enabled:        false,
		DefaultEnabled: true,
		SourceLang:     "zh-CN",
		TargetLang:     "en",
		ReadingMode:    TranslationModeBilingual,
	}
}

// TranslationPluginPreferencesFromNode projects one device's NodeConfig
// translation section into the client view used by the chat UI.
func TranslationPluginPreferencesFromNode(c kongproto.NodeTranslationServiceConfig) TranslationPluginPreferences {
	tp := TranslationPluginPreferences{
		Enabled:          c.Plugin.Enabled,
		DefaultEnabled:   c.Plugin.DefaultEnabled,
		SourceLang:       c.Plugin.SourceLang,
		TargetLang:       c.Plugin.TargetLang,
		ReadingMode:      c.Plugin.ReadingMode,
		LearningEnabled:  c.Plugin.LearningEnabled,
		LearningExpanded: c.Plugin.LearningExpanded,
		AgentOverrides:   maps.Clone(c.Plugin.AgentOverrides),
		SessionOverrides: maps.Clone(c.Plugin.SessionOverrides),
	}
	tp.Normalize()
	return tp
}

// ApplyTranslationPluginPreferences writes the client view back into one
// device's NodeConfig translation section without touching its backend fields.
func ApplyTranslationPluginPreferences(c *kongproto.NodeTranslationServiceConfig, tp TranslationPluginPreferences) {
	if c == nil {
		return
	}
	tp.Normalize()
	c.Plugin.Enabled = tp.Enabled
	c.Plugin.Configured = true
	c.Plugin.DefaultEnabled = tp.DefaultEnabled
	c.Plugin.SourceLang = tp.SourceLang
	c.Plugin.TargetLang = tp.TargetLang
	c.Plugin.ReadingMode = tp.ReadingMode
	c.Plugin.LearningEnabled = tp.LearningEnabled
	c.Plugin.LearningExpanded = tp.LearningExpanded
	c.Plugin.AgentOverrides = maps.Clone(tp.AgentOverrides)
	c.Plugin.SessionOverrides = maps.Clone(tp.SessionOverrides)
}

func (p *TranslationPluginPreferences) Normalize() {
	if p == nil {
		return
	}
	p.SourceLang = strings.TrimSpace(p.SourceLang)
	if p.SourceLang == "" {
		p.SourceLang = "zh-CN"
	}
	p.TargetLang = strings.TrimSpace(p.TargetLang)
	if p.TargetLang == "" {
		p.TargetLang = "en"
	}
	switch strings.ToLower(strings.TrimSpace(p.ReadingMode)) {
	case TranslationModeChinese:
		p.ReadingMode = TranslationModeChinese
	case TranslationModeEnglish:
		p.ReadingMode = TranslationModeEnglish
	default:
		p.ReadingMode = TranslationModeBilingual
	}
	if len(p.AgentOverrides) > 0 {
		clean := make(map[string]bool, len(p.AgentOverrides))
		for k, v := range p.AgentOverrides {
			nk := agentproto.NormalizeEngine(k)
			if nk != "" {
				clean[nk] = v
			}
		}
		if len(clean) == 0 {
			clean = nil
		}
		p.AgentOverrides = clean
	} else {
		p.AgentOverrides = nil
	}
	if len(p.SessionOverrides) > 256 {
		// Cap session override map size deterministically to keep config lean.
		keys := make([]string, 0, len(p.SessionOverrides))
		for k := range p.SessionOverrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		clean := make(map[string]bool, 256)
		for _, k := range keys[len(keys)-256:] {
			clean[k] = p.SessionOverrides[k]
		}
		p.SessionOverrides = clean
	}
	if len(p.SessionOverrides) == 0 {
		p.SessionOverrides = nil
	}
}

type ArchivePreferences struct {
	AutoArchiveSettledAfter string `json:"autoArchiveSettledAfter,omitempty"`
}

func DefaultArchivePreferences() ArchivePreferences {
	return ArchivePreferences{
		AutoArchiveSettledAfter: agentproto.DefaultAutoArchiveSettledAfter,
	}
}

func (p *ArchivePreferences) Normalize() {
	if p == nil {
		return
	}
	p.AutoArchiveSettledAfter = agentproto.NormalizeAutoArchiveSettledAfter(p.AutoArchiveSettledAfter)
}

type RDQuickInput struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Text  string `json:"text"`
}

type RemoteDesktopPreferences struct {
	QuickInputs           []RDQuickInput `json:"quickInputs,omitempty"`
	HiddenToolbar         []string       `json:"hiddenToolbar,omitempty"`
	MaxFPS                int            `json:"maxFPS,omitempty"`
	CloseWindowAction     string         `json:"closeWindowAction,omitempty"`
	KeepBackgroundFullFPS bool           `json:"keepBackgroundFullFPS,omitempty"`
	AutoPiPOnMinimize     bool           `json:"autoPiPOnMinimize,omitempty"`
}

func normalizeRemoteDesktopMaxFPS(fps int) int {
	switch fps {
	case 60, 120, 144:
		return fps
	default:
		return 0
	}
}

// NormalizeRemoteDesktopCloseAction canonicalizes close-window behavior ("", "pip", or "disconnect").
func NormalizeRemoteDesktopCloseAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "pip":
		return "pip"
	case "disconnect":
		return "disconnect"
	default:
		return ""
	}
}

func (p *RemoteDesktopPreferences) Normalize() {
	if p == nil {
		return
	}
	p.MaxFPS = normalizeRemoteDesktopMaxFPS(p.MaxFPS)
	p.CloseWindowAction = NormalizeRemoteDesktopCloseAction(p.CloseWindowAction)
	if len(p.QuickInputs) > 0 {
		clean := make([]RDQuickInput, 0, len(p.QuickInputs))
		seen := make(map[string]bool, len(p.QuickInputs))
		for _, item := range p.QuickInputs {
			item.ID = strings.TrimSpace(item.ID)
			item.Label = strings.TrimSpace(item.Label)
			if item.Text == "" {
				continue
			}
			if item.ID == "" {
				item.ID = fmt.Sprintf("qi-%d", len(clean)+1)
			}
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			clean = append(clean, item)
		}
		p.QuickInputs = clean
	}
	if len(p.HiddenToolbar) > 0 {
		clean := make([]string, 0, len(p.HiddenToolbar))
		seen := make(map[string]bool, len(p.HiddenToolbar))
		for _, raw := range p.HiddenToolbar {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			clean = append(clean, id)
		}
		p.HiddenToolbar = clean
	}
}

const (
	RelaySourceOff    = "off"
	RelaySourceCustom = "custom"
)

// NetworkPreferences records this device's outgoing relay, personal Iroh relay
// nodes, and mobile keep-alive choices.
type NetworkPreferences struct {
	RelaySource              string                      `json:"relaySource,omitempty"`
	RelayURL                 string                      `json:"relayURL,omitempty"`
	IrohRelays               []kongproto.CustomIrohRelay `json:"irohRelays,omitempty"`
	IrohRelaysUpdatedAtUnix  int64                       `json:"irohRelaysUpdatedAtUnix,omitempty"`
	IrohDisableDefaultRelays bool                        `json:"irohDisableDefaultRelays,omitempty"`
	BackgroundKeepAlive      bool                        `json:"backgroundKeepAlive"`
}

func DefaultNetworkPreferences() NetworkPreferences {
	return NetworkPreferences{
		RelaySource:         RelaySourceOff,
		BackgroundKeepAlive: true,
	}
}

func (p *NetworkPreferences) Normalize() {
	if p == nil {
		return
	}
	p.RelayURL = strings.TrimSpace(p.RelayURL)
	switch strings.ToLower(strings.TrimSpace(p.RelaySource)) {
	case RelaySourceOff:
		p.RelaySource = RelaySourceOff
	case RelaySourceCustom:
		p.RelaySource = RelaySourceCustom
	default:
		p.RelaySource = RelaySourceOff
	}
	if len(p.IrohRelays) > 0 {
		if norm, _, err := meshconn.NormalizeCustomIrohRelays(p.IrohRelays, ""); err == nil {
			p.IrohRelays = norm
		}
	}
	if p.IrohRelaysUpdatedAtUnix < 0 {
		p.IrohRelaysUpdatedAtUnix = 0
	}
}

type UsagePreferences struct {
	Metric          string   `json:"metric,omitempty"`
	WindowDays      int      `json:"windowDays,omitempty"`
	BreakdownTab    string   `json:"breakdownTab,omitempty"`
	HiddenProviders []string `json:"hiddenProviders,omitempty"`
}

func DefaultUsagePreferences() UsagePreferences {
	return UsagePreferences{
		Metric:       "limits",
		WindowDays:   30,
		BreakdownTab: "model",
	}
}

func (p *UsagePreferences) Normalize() {
	switch strings.ToLower(strings.TrimSpace(p.Metric)) {
	case "cost":
		p.Metric = "cost"
	case "tokens":
		p.Metric = "tokens"
	default:
		p.Metric = "limits"
	}
	switch p.WindowDays {
	case 1, 7, 30, 90:
	default:
		p.WindowDays = 30
	}
	switch strings.ToLower(strings.TrimSpace(p.BreakdownTab)) {
	case "time":
		p.BreakdownTab = "time"
	default:
		p.BreakdownTab = "model"
	}
	if len(p.HiddenProviders) > 0 {
		seen := make(map[string]bool, len(p.HiddenProviders))
		clean := p.HiddenProviders[:0]
		for _, raw := range p.HiddenProviders {
			v := strings.ToLower(strings.TrimSpace(raw))
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			clean = append(clean, v)
		}
		if len(clean) == 0 {
			p.HiddenProviders = nil
		} else {
			p.HiddenProviders = clean
		}
	}
}

const (
	// MetalHUDLayoutStandard draws the full performance card aligned with the
	// remote desktop debug HUD (backend, Hz, resolution, FPS, GPU, CPU,
	// frame interval, frame count, and slow/dropped count).
	MetalHUDLayoutStandard = "standard"
	// MetalHUDLayoutFPS draws a compact single-row FPS readout.
	MetalHUDLayoutFPS = "fps"

	MetalHUDScaleMinPercent         = 10
	MetalHUDScaleMaxPercent         = 100
	MetalHUDDefaultFPSScalePercent  = 10
	MetalHUDDefaultFullScalePercent = 24
)

// NormalizeMetalHUDLayout maps a stored layout onto a supported value.
func NormalizeMetalHUDLayout(layout string) string {
	if strings.ToLower(strings.TrimSpace(layout)) == MetalHUDLayoutFPS {
		return MetalHUDLayoutFPS
	}
	return MetalHUDLayoutStandard
}

// NormalizeMetalHUDScale keeps an explicit persisted size inside bounds for
// backwards compatibility with older preference files.
func NormalizeMetalHUDScale(percent int) int {
	if percent == 0 {
		return 0
	}
	return min(max(percent, MetalHUDScaleMinPercent), MetalHUDScaleMaxPercent)
}

//archlint:allow ARCH-STATE flat JSON serialization schema for developer settings
type DeveloperPreferences struct {
	Enabled              bool   `json:"enabled"`
	FakeAgentSandbox     bool   `json:"fakeAgentSandbox,omitempty"`
	PromptSuggestions    bool   `json:"promptSuggestions,omitempty"`
	MinimalStream        bool   `json:"minimalStream,omitempty"`
	LayoutGuides         bool   `json:"layoutGuides,omitempty"`
	MetalHUD             bool   `json:"metalHUD,omitempty"`
	MetalHUDLayout       string `json:"metalHUDLayout,omitempty"`
	MetalHUDScale        int    `json:"metalHUDScale,omitempty"`
	LastReportedCrashKey string `json:"lastReportedCrashKey,omitempty"`
}

func (p *DeveloperPreferences) Normalize() {
	if p == nil {
		return
	}
	p.MetalHUDLayout = NormalizeMetalHUDLayout(p.MetalHUDLayout)
	p.MetalHUDScale = NormalizeMetalHUDScale(p.MetalHUDScale)
}

// ComposerProjectSelection holds the engine, model, reasoning effort, and
// Claude-specific composer options last used by a project's composer.
type ComposerProjectSelection struct {
	Engine             string `json:"engine,omitempty"`
	Model              string `json:"model,omitempty"`
	Effort             string `json:"effort,omitempty"`
	ContextWindow      string `json:"contextWindow,omitempty"`
	AlwaysThinking     *bool  `json:"alwaysThinking,omitempty"`
	Ultracode          bool   `json:"ultracode,omitempty"`
	ProviderInstanceID string `json:"providerInstanceID,omitempty"`
}

func CloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func CloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func BoolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s ComposerProjectSelection) Clone() ComposerProjectSelection {
	s.AlwaysThinking = CloneBoolPtr(s.AlwaysThinking)
	return s
}

func (s ComposerProjectSelection) Normalized() ComposerProjectSelection {
	out := s.Clone()
	out.Engine = strings.TrimSpace(out.Engine)
	if out.Engine != "" {
		out.Engine = agentproto.NormalizeEngine(out.Engine)
		if out.Engine == agentproto.EngineCodex {
			out.Engine = ""
		}
	}
	out.Model = strings.TrimSpace(out.Model)
	out.Effort = strings.TrimSpace(out.Effort)
	out.ContextWindow = strings.TrimSpace(out.ContextWindow)
	out.ProviderInstanceID = strings.TrimSpace(out.ProviderInstanceID)
	if out.Engine != agentproto.EngineClaude {
		out.ContextWindow = ""
		out.AlwaysThinking = nil
		out.Ultracode = false
		out.ProviderInstanceID = ""
	}
	return out
}

func (s ComposerProjectSelection) IsZero() bool {
	return s.Engine == "" &&
		s.Model == "" &&
		s.Effort == "" &&
		s.ContextWindow == "" &&
		s.AlwaysThinking == nil &&
		!s.Ultracode &&
		s.ProviderInstanceID == ""
}

func (s ComposerProjectSelection) Equal(other ComposerProjectSelection) bool {
	return s.Engine == other.Engine &&
		s.Model == other.Model &&
		s.Effort == other.Effort &&
		s.ContextWindow == other.ContextWindow &&
		BoolPtrEqual(s.AlwaysThinking, other.AlwaysThinking) &&
		s.Ultracode == other.Ultracode &&
		s.ProviderInstanceID == other.ProviderInstanceID
}

type ComposerPreferences struct {
	LastProjectID string                              `json:"lastProjectID,omitempty"`
	Projects      map[string]ComposerProjectSelection `json:"projects,omitempty"`
}

func (p *ComposerPreferences) Normalize() {
	if p == nil {
		return
	}
	p.LastProjectID = strings.TrimSpace(p.LastProjectID)
	if len(p.Projects) == 0 {
		return
	}
	for id, sel := range p.Projects {
		cleanID := strings.TrimSpace(id)
		sel = sel.Normalized()
		if cleanID == "" || sel.IsZero() {
			delete(p.Projects, id)
			continue
		}
		if cleanID != id {
			delete(p.Projects, id)
		}
		p.Projects[cleanID] = sel
	}
}

type TerminalPreferences struct {
	ShellMode    string  `json:"shellMode"`
	CustomShell  string  `json:"customShell"`
	ExitBehavior string  `json:"exitBehavior"`
	FontFamily   string  `json:"fontFamily"`
	FontSize     float64 `json:"fontSize"`
	LineHeight   float64 `json:"lineHeight"`
	CellWidth    float64 `json:"cellWidth"`
	FontThicken  bool    `json:"fontThicken"`
	CursorStyle  string  `json:"cursorStyle"`
	CursorBlink  bool    `json:"cursorBlink"`
	OptionAsAlt  bool    `json:"optionAsAlt"`
	CopyOnSelect bool    `json:"copyOnSelect"`
	RightClick   string  `json:"rightClick"`
	ScrollbackMB float64 `json:"scrollbackMB"`
	ScrollSpeed  float64 `json:"scrollSpeed"`
	MinContrast  float64 `json:"minContrast"`
}

func DefaultTerminalPreferences() TerminalPreferences {
	return TerminalPreferences{
		ShellMode:    "system",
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
	}
}

func (p *TerminalPreferences) Normalize() {
	switch strings.ToLower(strings.TrimSpace(p.ShellMode)) {
	case "zsh":
		p.ShellMode = "zsh"
	case "bash":
		p.ShellMode = "bash"
	case "powershell":
		p.ShellMode = "powershell"
	case "cmd":
		p.ShellMode = "cmd"
	case "custom":
		p.ShellMode = "custom"
	default:
		p.ShellMode = "system"
	}
	switch strings.ToLower(strings.TrimSpace(p.ExitBehavior)) {
	case "close-clean":
		p.ExitBehavior = "close-clean"
	case "close-always":
		p.ExitBehavior = "close-always"
	default:
		p.ExitBehavior = "keep"
	}
	if p.FontSize <= 0 {
		p.FontSize = 13
	}
	p.FontSize = max(9, min(32, p.FontSize))
	if p.LineHeight <= 0 {
		p.LineHeight = 1.15
	}
	p.LineHeight = max(0.9, min(2.0, p.LineHeight))
	if p.CellWidth <= 0 {
		p.CellWidth = 1.0
	}
	p.CellWidth = max(0.7, min(1.5, p.CellWidth))
	switch strings.ToLower(strings.TrimSpace(p.CursorStyle)) {
	case "bar":
		p.CursorStyle = "bar"
	case "underline":
		p.CursorStyle = "underline"
	default:
		p.CursorStyle = "block"
	}
	switch strings.ToLower(strings.TrimSpace(p.RightClick)) {
	case "copy-or-paste":
		p.RightClick = "copy-or-paste"
	case "paste":
		p.RightClick = "paste"
	default:
		p.RightClick = "menu"
	}
	if p.ScrollbackMB <= 0 {
		p.ScrollbackMB = 10
	}
	p.ScrollbackMB = max(1, min(256, p.ScrollbackMB))
	if p.ScrollSpeed <= 0 {
		p.ScrollSpeed = 1.0
	}
	p.ScrollSpeed = max(0.25, min(4.0, p.ScrollSpeed))
	if p.MinContrast <= 0 {
		p.MinContrast = 1.0
	}
	p.MinContrast = max(1.0, min(21.0, p.MinContrast))
}

type IntegrationPreferences struct {
	AutoUpdateEngines         bool    `json:"autoUpdateEngines"`
	RuntimeUpdatePolicy       string  `json:"runtimeUpdatePolicy,omitempty"`
	RuntimeCheckIntervalHours float64 `json:"runtimeCheckIntervalHours,omitempty"`
	AgentMode                 string  `json:"codexMode,omitempty"`
	CodexBinaryPath           string  `json:"codexBinaryPath,omitempty"`
	AgentChannel              string  `json:"codexChannel,omitempty"`
	AntigravityMode           string  `json:"antigravityMode,omitempty"`
	AntigravityBinaryPath     string  `json:"antigravityBinaryPath,omitempty"`
	AntigravityChannel        string  `json:"antigravityChannel,omitempty"`
	ClaudeBinaryPath          string  `json:"claudeBinaryPath,omitempty"`
	CursorBinaryPath          string  `json:"cursorBinaryPath,omitempty"`
	OpenCodeBinaryPath        string  `json:"openCodeBinaryPath,omitempty"`
	GrokBinaryPath            string  `json:"grokBinaryPath,omitempty"`
	PiBinaryPath              string  `json:"piBinaryPath,omitempty"`
	KimiBinaryPath            string  `json:"kimiBinaryPath,omitempty"`
}

func DefaultIntegrationPreferences() IntegrationPreferences {
	return IntegrationPreferences{
		AutoUpdateEngines:         false,
		RuntimeUpdatePolicy:       "check",
		RuntimeCheckIntervalHours: 1,
		AgentMode:                 "auto",
		AgentChannel:              "stable",
		AntigravityMode:           "auto",
		AntigravityChannel:        "stable",
	}
}

func (p *IntegrationPreferences) Normalize() {
	switch strings.ToLower(strings.TrimSpace(p.RuntimeUpdatePolicy)) {
	case "auto":
		p.RuntimeUpdatePolicy = "auto"
		p.AutoUpdateEngines = true
	case "manual", "off":
		p.RuntimeUpdatePolicy = "manual"
		p.AutoUpdateEngines = false
	case "check", "notify":
		p.RuntimeUpdatePolicy = "check"
		p.AutoUpdateEngines = false
	default:
		if p.AutoUpdateEngines {
			p.RuntimeUpdatePolicy = "auto"
		} else {
			p.RuntimeUpdatePolicy = "check"
		}
	}
	if p.RuntimeCheckIntervalHours <= 0 {
		p.RuntimeCheckIntervalHours = 1
	}
	p.RuntimeCheckIntervalHours = max(1, min(24, math.Round(p.RuntimeCheckIntervalHours)))

	switch strings.ToLower(strings.TrimSpace(p.AgentMode)) {
	case "managed":
		p.AgentMode = "managed"
	case "custom":
		p.AgentMode = "custom"
	default:
		p.AgentMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.AgentChannel)) {
	case "beta", "prerelease", "pre-release":
		p.AgentChannel = "beta"
	default:
		p.AgentChannel = "stable"
	}
	p.CodexBinaryPath = strings.TrimSpace(p.CodexBinaryPath)

	switch strings.ToLower(strings.TrimSpace(p.AntigravityMode)) {
	case "managed":
		p.AntigravityMode = "managed"
	case "custom":
		p.AntigravityMode = "custom"
	default:
		p.AntigravityMode = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(p.AntigravityChannel)) {
	case "beta", "prerelease", "pre-release":
		p.AntigravityChannel = "beta"
	default:
		p.AntigravityChannel = "stable"
	}
	p.AntigravityBinaryPath = strings.TrimSpace(p.AntigravityBinaryPath)
	p.ClaudeBinaryPath = strings.TrimSpace(p.ClaudeBinaryPath)
	p.CursorBinaryPath = strings.TrimSpace(p.CursorBinaryPath)
	p.OpenCodeBinaryPath = strings.TrimSpace(p.OpenCodeBinaryPath)
	p.GrokBinaryPath = strings.TrimSpace(p.GrokBinaryPath)
	p.PiBinaryPath = strings.TrimSpace(p.PiBinaryPath)
	p.KimiBinaryPath = strings.TrimSpace(p.KimiBinaryPath)
}

const DefaultUpdateIntervalHours = 4

type UpdatePreferences struct {
	Automation     string  `json:"automation"`
	Channel        string  `json:"channel"`
	IntervalHours  float64 `json:"intervalHours,omitempty"`
	SkippedVersion string  `json:"skippedVersion,omitempty"`
	LastCheckedAt  string  `json:"lastCheckedAt,omitempty"`
}

func DefaultUpdatePreferences() UpdatePreferences {
	return UpdatePreferences{Automation: "auto", Channel: "stable", IntervalHours: DefaultUpdateIntervalHours}
}

func NormalizeUpdateAutomation(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "check", "notify":
		return "check"
	case "manual", "off":
		return "manual"
	default:
		return "auto"
	}
}

func NormalizeUpdateChannel(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "beta", "prerelease", "pre-release":
		return "beta"
	default:
		return "stable"
	}
}

func (p *UpdatePreferences) Normalize() {
	p.Automation = NormalizeUpdateAutomation(p.Automation)
	p.Channel = NormalizeUpdateChannel(p.Channel)
	if p.IntervalHours <= 0 {
		p.IntervalHours = DefaultUpdateIntervalHours
	}
	p.IntervalHours = max(1, min(24, math.Round(p.IntervalHours)))
	p.SkippedVersion = strings.TrimSpace(p.SkippedVersion)
	p.LastCheckedAt = strings.TrimSpace(p.LastCheckedAt)
}
