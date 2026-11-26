package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/translate"
	"kong/locales"
)

// Preferences is the versioned, application-owned settings document.
type Preferences struct {
	Server        serverClientPreferences `json:"server"`
	Version       int                     `json:"version"`
	Network       networkPreferences      `json:"network,omitempty"`
	Interface     interfacePreferences    `json:"interface"`
	Themes        themePreferences        `json:"themes"`
	Shortcuts     shortcutPreferences     `json:"shortcuts"`
	Notifications notificationPreferences `json:"notifications"`
	Integrations  integrationPreferences  `json:"integrations"`
	Updates       updatePreferences       `json:"updates"`
	Terminal      terminalPreferences     `json:"terminal"`
	Composer      composerPreferences     `json:"composer"`
	Developer     developerPreferences     `json:"developer"`
	Usage         usagePreferences             `json:"usage,omitempty"`
	RemoteDesktop remoteDesktopPreferences     `json:"remoteDesktop,omitempty"`
	Archive       archivePreferences           `json:"archive,omitempty"`
	Translation   TranslationPluginPreferences `json:"translation,omitempty"`
}

const (
	translationModeBilingual = "bilingual"
	translationModeChinese   = "chinese"
	translationModeEnglish   = "english"
)

// TranslationPluginPreferences stores non-sensitive client preferences for Kong's
// built-in Phrase Translate plugin. The optional API key is never stored here; it lives
// strictly in the local OS Keychain via mygo.Secrets.
type TranslationPluginPreferences struct {
	Enabled          bool            `json:"enabled"`
	DefaultEnabled   bool            `json:"default_enabled"`
	BaseURL          string          `json:"base_url,omitempty"`
	Model            string          `json:"model,omitempty"`
	SourceLang       string          `json:"source_lang,omitempty"`
	TargetLang       string          `json:"target_lang,omitempty"`
	ReadingMode      string          `json:"reading_mode,omitempty"`
	LearningEnabled  bool            `json:"learning_enabled,omitempty"`
	LearningExpanded bool            `json:"learning_expanded,omitempty"`
	AgentOverrides   map[string]bool `json:"agent_overrides,omitempty"`
	SessionOverrides map[string]bool `json:"session_overrides,omitempty"`
}

func defaultTranslationPluginPreferences() TranslationPluginPreferences {
	return TranslationPluginPreferences{
		Enabled:        false,
		DefaultEnabled: true,
		BaseURL:        translate.DefaultBaseURL,
		Model:          "",
		SourceLang:     "zh-CN",
		TargetLang:     "en",
		ReadingMode:    translationModeBilingual,
	}
}

func (p *TranslationPluginPreferences) normalize() {
	if p == nil {
		return
	}
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	if p.BaseURL == "" {
		p.BaseURL = translate.DefaultBaseURL
	}
	p.Model = strings.TrimSpace(p.Model)
	p.SourceLang = strings.TrimSpace(p.SourceLang)
	if p.SourceLang == "" {
		p.SourceLang = "zh-CN"
	}
	p.TargetLang = strings.TrimSpace(p.TargetLang)
	if p.TargetLang == "" {
		p.TargetLang = "en"
	}
	switch strings.ToLower(strings.TrimSpace(p.ReadingMode)) {
	case translationModeChinese:
		p.ReadingMode = translationModeChinese
	case translationModeEnglish:
		p.ReadingMode = translationModeEnglish
	default:
		p.ReadingMode = translationModeBilingual
	}
	if len(p.AgentOverrides) > 0 {
		clean := make(map[string]bool, len(p.AgentOverrides))
		for k, v := range p.AgentOverrides {
			nk := agentsvc.NormalizeEngine(k)
			if nk != "" {
				clean[nk] = v
			}
		}
		p.AgentOverrides = clean
	}
	if len(p.SessionOverrides) > 256 {
		// Cap session override map size deterministically to keep preferences.json lean.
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
}

type archivePreferences struct {
	AutoArchiveSettledAfter string `json:"autoArchiveSettledAfter,omitempty"`
}

func defaultArchivePreferences() archivePreferences {
	return archivePreferences{
		AutoArchiveSettledAfter: agentsvc.DefaultAutoArchiveSettledAfter,
	}
}

func (p *archivePreferences) normalize() {
	if p == nil {
		return
	}
	p.AutoArchiveSettledAfter = agentsvc.NormalizeAutoArchiveSettledAfter(p.AutoArchiveSettledAfter)
}

type RDQuickInput struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Text  string `json:"text"`
}

type remoteDesktopPreferences struct {
	QuickInputs   []RDQuickInput `json:"quickInputs,omitempty"`
	HiddenToolbar []string       `json:"hiddenToolbar,omitempty"`
	MaxFPS        int            `json:"maxFPS,omitempty"`
}

func normalizeRemoteDesktopMaxFPS(fps int) int {
	switch fps {
	case 60, 120, 144:
		return fps
	default:
		return 0
	}
}

func (p *remoteDesktopPreferences) normalize() {
	if p == nil {
		return
	}
	p.MaxFPS = normalizeRemoteDesktopMaxFPS(p.MaxFPS)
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

func (a *app) isRDToolbarItemHidden(id string) bool {
	for _, hidden := range a.prefs.RemoteDesktop.HiddenToolbar {
		if hidden == id {
			return true
		}
	}
	return false
}

func (a *app) toggleRDToolbarItemHidden(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	next := make([]string, 0, len(a.prefs.RemoteDesktop.HiddenToolbar)+1)
	found := false
	for _, h := range a.prefs.RemoteDesktop.HiddenToolbar {
		if h == id {
			found = true
			continue
		}
		next = append(next, h)
	}
	if !found {
		next = append(next, id)
	}
	a.prefs.RemoteDesktop.HiddenToolbar = next
	a.preferencesChanged()
}

func (a *app) addRDQuickInput(label, text string) {
	if text == "" {
		return
	}
	label = strings.TrimSpace(label)
	id := fmt.Sprintf("qi-%d", len(a.prefs.RemoteDesktop.QuickInputs)+1)
	for {
		dup := false
		for _, it := range a.prefs.RemoteDesktop.QuickInputs {
			if it.ID == id {
				dup = true
				break
			}
		}
		if !dup {
			break
		}
		id += "x"
	}
	a.prefs.RemoteDesktop.QuickInputs = append(a.prefs.RemoteDesktop.QuickInputs, RDQuickInput{
		ID:    id,
		Label: label,
		Text:  text,
	})
	a.preferencesChanged()
}

func (a *app) removeRDQuickInput(id string) {
	next := make([]RDQuickInput, 0, len(a.prefs.RemoteDesktop.QuickInputs))
	for _, it := range a.prefs.RemoteDesktop.QuickInputs {
		if it.ID != id {
			next = append(next, it)
		}
	}
	a.prefs.RemoteDesktop.QuickInputs = next
	a.preferencesChanged()
}

const (
	relaySourceOff    = "off"
	relaySourceCustom = "custom"
)

// networkPreferences records this device's outgoing relay, personal Iroh relay
// nodes, and mobile keep-alive choices.
type networkPreferences struct {
	RelaySource              string                  `json:"relaySource,omitempty"`
	RelayURL                 string                  `json:"relayURL,omitempty"`
	IrohRelays               []kongd.CustomIrohRelay `json:"irohRelays,omitempty"`
	IrohRelaysUpdatedAtUnix  int64                   `json:"irohRelaysUpdatedAtUnix,omitempty"`
	IrohDisableDefaultRelays bool                    `json:"irohDisableDefaultRelays,omitempty"`
	BackgroundKeepAlive      bool                    `json:"backgroundKeepAlive"`
}

func defaultNetworkPreferences() networkPreferences {
	return networkPreferences{
		RelaySource:         relaySourceOff,
		BackgroundKeepAlive: true,
	}
}

func (p *networkPreferences) normalize() {
	if p == nil {
		return
	}
	p.RelayURL = strings.TrimSpace(p.RelayURL)
	switch strings.ToLower(strings.TrimSpace(p.RelaySource)) {
	case relaySourceOff:
		p.RelaySource = relaySourceOff
	case relaySourceCustom:
		p.RelaySource = relaySourceCustom
	default:
		p.RelaySource = relaySourceOff
	}
	if len(p.IrohRelays) > 0 {
		if norm, _, err := kongd.NormalizeCustomIrohRelays(p.IrohRelays, ""); err == nil {
			p.IrohRelays = norm
		}
	}
	if p.IrohRelaysUpdatedAtUnix < 0 {
		p.IrohRelaysUpdatedAtUnix = 0
	}
}

type usagePreferences struct {
	Metric          string   `json:"metric,omitempty"`
	WindowDays      int      `json:"windowDays,omitempty"`
	BreakdownTab    string   `json:"breakdownTab,omitempty"`
	HiddenProviders []string `json:"hiddenProviders,omitempty"`
}

func defaultUsagePreferences() usagePreferences {
	return usagePreferences{
		Metric:       "limits",
		WindowDays:   30,
		BreakdownTab: "model",
	}
}

func (p *usagePreferences) normalize() {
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

type developerPreferences struct {
	Enabled              bool   `json:"enabled"`
	PromptSuggestions    bool   `json:"promptSuggestions,omitempty"`
	MinimalStream        bool   `json:"minimalStream,omitempty"`
	LayoutGuides         bool   `json:"layoutGuides,omitempty"`
	MetalHUD             bool   `json:"metalHUD,omitempty"`
	MetalHUDLayout       string `json:"metalHUDLayout,omitempty"`
	MetalHUDScale        int    `json:"metalHUDScale,omitempty"`
	LastReportedCrashKey string `json:"lastReportedCrashKey,omitempty"`
}

func (p *developerPreferences) normalize() {
	if p == nil {
		return
	}
	p.MetalHUDLayout = normalizeMetalHUDLayout(p.MetalHUDLayout)
	p.MetalHUDScale = normalizeMetalHUDScale(p.MetalHUDScale)
}

// composerProjectSelection holds the engine, model, reasoning effort, and
// Claude-specific composer options last used by a project's composer.
type composerProjectSelection struct {
	Engine             string `json:"engine,omitempty"`
	Model              string `json:"model,omitempty"`
	Effort             string `json:"effort,omitempty"`
	ContextWindow      string `json:"contextWindow,omitempty"`
	AlwaysThinking     *bool  `json:"alwaysThinking,omitempty"`
	Ultracode          bool   `json:"ultracode,omitempty"`
	ProviderInstanceID string `json:"providerInstanceID,omitempty"`
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s composerProjectSelection) clone() composerProjectSelection {
	s.AlwaysThinking = cloneBoolPtr(s.AlwaysThinking)
	return s
}

func (s composerProjectSelection) normalized() composerProjectSelection {
	out := s.clone()
	out.Engine = strings.TrimSpace(out.Engine)
	if out.Engine != "" {
		out.Engine = agentsvc.NormalizeEngine(out.Engine)
		if out.Engine == agentsvc.EngineCodex {
			out.Engine = ""
		}
	}
	out.Model = strings.TrimSpace(out.Model)
	out.Effort = strings.TrimSpace(out.Effort)
	out.ContextWindow = strings.TrimSpace(out.ContextWindow)
	out.ProviderInstanceID = strings.TrimSpace(out.ProviderInstanceID)
	if out.Engine != agentsvc.EngineClaude {
		out.ContextWindow = ""
		out.AlwaysThinking = nil
		out.Ultracode = false
		out.ProviderInstanceID = ""
	}
	return out
}

func (s composerProjectSelection) isZero() bool {
	return s.Engine == "" &&
		s.Model == "" &&
		s.Effort == "" &&
		s.ContextWindow == "" &&
		s.AlwaysThinking == nil &&
		!s.Ultracode &&
		s.ProviderInstanceID == ""
}

func (s composerProjectSelection) equal(other composerProjectSelection) bool {
	return s.Engine == other.Engine &&
		s.Model == other.Model &&
		s.Effort == other.Effort &&
		s.ContextWindow == other.ContextWindow &&
		boolPtrEqual(s.AlwaysThinking, other.AlwaysThinking) &&
		s.Ultracode == other.Ultracode &&
		s.ProviderInstanceID == other.ProviderInstanceID
}

type composerPreferences struct {
	LastProjectID string                              `json:"lastProjectID,omitempty"`
	Projects      map[string]composerProjectSelection `json:"projects,omitempty"`
}

func (p *composerPreferences) normalize() {
	if p == nil {
		return
	}
	p.LastProjectID = strings.TrimSpace(p.LastProjectID)
	if len(p.Projects) == 0 {
		return
	}
	for id, sel := range p.Projects {
		cleanID := strings.TrimSpace(id)
		sel = sel.normalized()
		if cleanID == "" || sel.isZero() {
			delete(p.Projects, id)
			continue
		}
		if cleanID != id {
			delete(p.Projects, id)
		}
		p.Projects[cleanID] = sel
	}
}

func (a *app) composerSelectionForProject(projectID string) (composerProjectSelection, bool) {
	pid := strings.TrimSpace(projectID)
	if pid == "" || len(a.prefs.Composer.Projects) == 0 {
		return composerProjectSelection{}, false
	}
	if sel, ok := a.prefs.Composer.Projects[pid]; ok {
		return sel.clone(), true
	}
	// Cross-device MeshProfile fallback: a project used locally on another node
	// is persisted under its unqualified raw ID (`proj-...`), whereas controlling
	// that node remotely qualifies it as `@<peer>/<rawID>` (and vice versa).
	sid, rawID := splitServerEntityID(pid)
	if sid != localServerID && rawID != "" {
		if _, conflictsLocal := a.agentFindProject(rawID); !conflictsLocal {
			if sel, ok := a.prefs.Composer.Projects[rawID]; ok {
				return sel.clone(), true
			}
		}
		return composerProjectSelection{}, false
	}
	ownHostID := strings.TrimSpace(a.server.status.HostID)
	if ownHostID == "" {
		if gw := a.gateway(); gw != nil {
			ownHostID = strings.TrimSpace(gw.HostID())
		}
	}
	ownHex := strings.TrimPrefix(ownHostID, "hostid:")
	if ownHex != "" {
		suffix := "/" + pid
		for key, sel := range a.prefs.Composer.Projects {
			if !strings.HasSuffix(key, suffix) {
				continue
			}
			kSID, kRaw := splitServerEntityID(key)
			if kRaw == pid && kSID != localServerID && (strings.EqualFold(kSID, ownHostID) || strings.Contains(strings.ToLower(kSID), strings.ToLower(ownHex))) {
				return sel.clone(), true
			}
		}
	}
	return composerProjectSelection{}, false
}

func (a *app) setComposerSelectionForProject(projectID, engine, model, effort string) {
	a.setComposerSelectionForProjectFull(projectID, composerProjectSelection{
		Engine: engine,
		Model:  model,
		Effort: effort,
	})
}

func (a *app) setComposerSelectionForProjectFull(projectID string, sel composerProjectSelection) {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return
	}
	sel = sel.normalized()
	if prev, ok := a.prefs.Composer.Projects[pid]; ok && prev.equal(sel) {
		return
	}
	if sel.isZero() {
		delete(a.prefs.Composer.Projects, pid)
	} else {
		if a.prefs.Composer.Projects == nil {
			a.prefs.Composer.Projects = make(map[string]composerProjectSelection)
		}
		a.prefs.Composer.Projects[pid] = sel
	}
	if a.persistSettings {
		a.pushMeshProfileToGatewayAsync()
	}
}

func (a *app) rememberedNewSessionProjectID() string {
	if a == nil {
		return ""
	}
	return strings.TrimSpace(a.prefs.Composer.LastProjectID)
}

func (a *app) setRememberedNewSessionProjectID(projectID string) {
	if a == nil {
		return
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" || pid == virtualCreationProjectID {
		return
	}
	if proj, ok := a.agentFindProject(pid); ok && proj.IsCreation() {
		return
	}
	if strings.TrimSpace(a.prefs.Composer.LastProjectID) == pid {
		return
	}
	a.prefs.Composer.LastProjectID = pid
	if a.persistSettings {
		a.pushMeshProfileToGatewayAsync()
	}
}

type terminalPreferences struct {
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

func defaultTerminalPreferences() terminalPreferences {
	return terminalPreferences{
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

func (p *terminalPreferences) normalize() {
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

const defaultUpdateIntervalHours = 4

type updatePreferences struct {
	Automation     string  `json:"automation"`
	Channel        string  `json:"channel"`
	IntervalHours  float64 `json:"intervalHours,omitempty"`
	SkippedVersion string  `json:"skippedVersion,omitempty"`
	LastCheckedAt  string  `json:"lastCheckedAt,omitempty"`
}

func defaultUpdatePreferences() updatePreferences {
	return updatePreferences{Automation: "auto", Channel: "stable", IntervalHours: defaultUpdateIntervalHours}
}

func normalizeUpdateAutomation(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "check", "notify":
		return "check"
	case "manual", "off":
		return "manual"
	default:
		return "auto"
	}
}

func normalizeUpdateChannel(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "beta", "prerelease", "pre-release":
		return "beta"
	default:
		return "stable"
	}
}

func (p *updatePreferences) normalize() {
	p.Automation = normalizeUpdateAutomation(p.Automation)
	p.Channel = normalizeUpdateChannel(p.Channel)
	if p.IntervalHours <= 0 {
		p.IntervalHours = defaultUpdateIntervalHours
	}
	p.IntervalHours = max(1, min(24, math.Round(p.IntervalHours)))
	p.SkippedVersion = strings.TrimSpace(p.SkippedVersion)
	p.LastCheckedAt = strings.TrimSpace(p.LastCheckedAt)
}

type interfacePreferences struct {
	Language                      string            `json:"language"`
	Scheme                        int               `json:"scheme"`
	Material                      int               `json:"material"`
	Density                       int               `json:"density"`
	Motion                        int               `json:"motion"`
	StreamHaptics                 bool              `json:"streamHaptics"`
	Tint                          bool              `json:"tint"`
	GlassPanes                    bool              `json:"glassPanes"`
	Layout                        int               `json:"layout"`
	ToolbarBehavior               string            `json:"toolbarBehavior"`
	HeaderBehavior                string            `json:"headerBehavior"`
	FontFamily                    string            `json:"fontFamily,omitempty"`
	MonoFontFamily                string            `json:"monoFontFamily,omitempty"`
	FontSize                      float64           `json:"fontSize"`
	LineHeight                    float64           `json:"lineHeight"`
	UIScale                       float64           `json:"uiScale"`
	ContentMaxWidth               float64           `json:"contentMaxWidth,omitempty"`
	ContentWidth                  string            `json:"contentWidth,omitempty"`
	SidebarText                   float64           `json:"sidebarText"`
	SidebarWidth                  float32           `json:"sidebarWidth"`
	PreserveWidth                 bool              `json:"preserveWidth"`
	Gesture                       string            `json:"gesture"`
	Trackpad                      bool              `json:"trackpad"`
	IconLocation                  string            `json:"iconLocation"`
	ShowOnLaunch                  bool              `json:"showOnLaunch"`
	TabIcons                      float64           `json:"tabIcons"`
	TabColor                      string            `json:"tabColor"`
	ShellTheme                    string            `json:"shellTheme"`
	PaddingX                      float64           `json:"paddingX"`
	PaddingY                      float64           `json:"paddingY"`
	FillProgram                   string            `json:"fillProgram"`
	IncludeHeader                 bool              `json:"includeHeader"`
	HighlightActive               bool              `json:"highlightActive"`
	FadeInactive                  string            `json:"fadeInactive"`
	AutoBalance                   bool              `json:"autoBalance"`
	GoldenSplits                  bool              `json:"goldenSplits,omitempty"`
	FocusMouse                    bool              `json:"focusMouse"`
	FavoriteModels                []string          `json:"favoriteModels,omitempty"`
	FastMode                      bool              `json:"fastMode,omitempty"`
	OnboardingCompleted           bool              `json:"onboardingCompleted,omitempty"`
	ScreensaverIdle               string            `json:"screensaverIdle"`
	ScreensaverShowHUD            bool              `json:"screensaverShowHUD"`
	HideModelServiceTierWarnings  bool              `json:"hideModelServiceTierWarnings,omitempty"`
	AutoContinueRestartedSessions bool              `json:"autoContinueRestartedSessions"`
	AutoShowFloatingDevicePreview *bool             `json:"autoShowFloatingDevicePreview,omitempty"`
	DefaultOpenInApp              string            `json:"defaultOpenInApp,omitempty"`
	DefaultGitAction              string            `json:"defaultGitAction,omitempty"`
	FollowUpBehavior              string            `json:"followUpBehavior,omitempty"`
	VoicePreferBuiltInMic         bool              `json:"voicePreferBuiltInMic,omitempty"`
	ThreadDetailsOpen             bool              `json:"threadDetailsOpen,omitempty"`
	ThreadDetailsItems            map[string]bool   `json:"threadDetailsItems,omitempty"`
	PreferredScriptByProject      map[string]string `json:"preferredScriptByProject,omitempty"`
}

const favoriteDefaultModelToken = "__default__"

func normalizeFavoriteAgentID(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "codex"
	}
	return v
}

func parseFavoriteModelEntry(raw string) (engine, slug string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if prefix, rest, hasSep := strings.Cut(trimmed, ":"); hasSep {
		cleanSlug := strings.TrimSpace(rest)
		if cleanSlug == "" {
			return "", "", false
		}
		if cleanSlug == favoriteDefaultModelToken {
			cleanSlug = ""
		}
		return normalizeFavoriteAgentID(prefix), cleanSlug, true
	}
	if trimmed == favoriteDefaultModelToken {
		return "codex", "", true
	}
	return "codex", trimmed, true
}

func formatFavoriteModelEntry(engine, slug string) string {
	cleanSlug := strings.TrimSpace(slug)
	if cleanSlug == "" {
		cleanSlug = favoriteDefaultModelToken
	}
	return normalizeFavoriteAgentID(engine) + ":" + cleanSlug
}

func (a *app) isFavoriteEngineModel(engine, slug string) bool {
	wantSlug := strings.TrimSpace(slug)
	wantEngine := normalizeFavoriteAgentID(engine)
	for _, item := range a.prefs.Interface.FavoriteModels {
		gotEngine, gotSlug, ok := parseFavoriteModelEntry(item)
		if ok && gotEngine == wantEngine && strings.EqualFold(gotSlug, wantSlug) {
			return true
		}
	}
	return false
}

func (a *app) toggleFavoriteEngineModel(engine, slug string) {
	cleanSlug := strings.TrimSpace(slug)
	wantEngine := normalizeFavoriteAgentID(engine)
	next := make([]string, 0, len(a.prefs.Interface.FavoriteModels)+1)
	removed := false
	for _, item := range a.prefs.Interface.FavoriteModels {
		gotEngine, gotSlug, ok := parseFavoriteModelEntry(item)
		if !ok {
			continue
		}
		if gotEngine == wantEngine && strings.EqualFold(gotSlug, cleanSlug) {
			removed = true
			continue
		}
		next = append(next, formatFavoriteModelEntry(gotEngine, gotSlug))
	}
	if !removed {
		next = append(next, formatFavoriteModelEntry(wantEngine, cleanSlug))
	}
	a.prefs.Interface.FavoriteModels = next
	a.preferencesChanged()
}

func (a *app) isFavoriteModel(slug string) bool {
	return a.isFavoriteEngineModel("codex", slug)
}

func (a *app) toggleFavoriteModel(slug string) {
	a.toggleFavoriteEngineModel("codex", slug)
}

func defaultInterfacePreferences() interfacePreferences {
	// The default sidebar follows the measured the reference app width; a saved width still wins.
	// Mobile/iPad defaults to Liquid Glass (Material=0) via MyGo plugins/glass,
	// while desktop keeps Classic (Material=1) as the default.
	defaultMaterial := 1
	if !platformDesktop {
		defaultMaterial = 0
	}
	return interfacePreferences{Scheme: 0, Material: defaultMaterial, StreamHaptics: true, Tint: true, GlassPanes: true, Layout: 1, ToolbarBehavior: "Always show", HeaderBehavior: "Always show", FontSize: 14, LineHeight: defaultProseLineHeight, UIScale: 100, ContentMaxWidth: 840, SidebarText: 13, SidebarWidth: uiMetrics(false).SidebarWidth, PreserveWidth: true, Gesture: "Swipe", Trackpad: true, IconLocation: "Dock and menu bar", ShowOnLaunch: true, TabIcons: 3, TabColor: "Never", ShellTheme: "Use theme", PaddingX: 10, PaddingY: 6, FillProgram: "Automatic", IncludeHeader: true, FadeInactive: "Surface & Content", AutoBalance: true, ScreensaverIdle: "Off", ScreensaverShowHUD: true, AutoContinueRestartedSessions: true, FollowUpBehavior: followUpBehaviorQueue}
}
func defaultPreferences() Preferences {
	clientLabel := "Kong"
	if runtime.GOOS == "darwin" {
		clientLabel = "Kong.app"
	} else if !platformDesktop {
		clientLabel = "Kong Mobile"
	}
	return Preferences{Version: 1, Server: serverClientPreferences{ClientLabel: clientLabel}, Network: defaultNetworkPreferences(), Interface: defaultInterfacePreferences(), Themes: defaultThemePreferences(), Shortcuts: defaultShortcutPreferences(), Notifications: defaultNotificationPreferences(), Integrations: defaultIntegrationPreferences(), Updates: defaultUpdatePreferences(), Terminal: defaultTerminalPreferences(), Developer: developerPreferences{Enabled: true, MetalHUDLayout: metalHUDLayoutStandard}, Usage: defaultUsagePreferences(), Archive: defaultArchivePreferences(), Translation: defaultTranslationPluginPreferences()}
}
func clientDataDir() string {
	if path := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); path != "" {
		return filepath.Dir(path)
	}
	if !platformDesktop {
		root, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			return ""
		}
		return root
	}
	root, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "Kong")
}

func clientStateConfigPath() string {
	dir := clientDataDir()
	if dir == "" {
		return ""
	}
	if !platformDesktop {
		return filepath.Join(dir, bootstrapGatewaysFileName)
	}
	return filepath.Join(dir, "kong.db")
}

func preferencesPath() string {
	dir := clientDataDir()
	if dir == "" {
		return ""
	}
	if path := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); path != "" {
		return path
	}
	return filepath.Join(dir, "preferences.json")
}
func readPreferences(path string) (Preferences, error) {
	p := defaultPreferences()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(data, &p); err != nil {
		return defaultPreferences(), fmt.Errorf("read preferences: %w", err)
	}
	if p.Version != 1 {
		return defaultPreferences(), fmt.Errorf("unsupported preferences version %d", p.Version)
	}
	if !strings.Contains(string(data), `"runtimeUpdatePolicy"`) && p.Integrations.AutoUpdateEngines {
		p.Integrations.RuntimeUpdatePolicy = "auto"
	}
	p.Interface.normalize()
	p.Network.normalize()
	p.Integrations.normalize()
	p.Updates.normalize()
	p.Terminal.normalize()
	p.Composer.normalize()
	p.Usage.normalize()
	p.Developer.normalize()
	p.Archive.normalize()
	p.Translation.normalize()
	return p, nil
}
func (p *interfacePreferences) normalize() {
	p.Scheme = max(0, min(2, p.Scheme))
	p.Material = max(0, min(1, p.Material))
	p.Density = max(0, min(1, p.Density))
	p.Motion = max(0, min(3, p.Motion))
	p.Layout = max(0, min(2, p.Layout))
	p.FontFamily = strings.TrimSpace(p.FontFamily)
	p.MonoFontFamily = strings.TrimSpace(p.MonoFontFamily)
	if p.FontSize <= 0 {
		p.FontSize = 14
	}
	p.FontSize = max(12, min(20, math.Round(p.FontSize)))
	if p.LineHeight <= 0 {
		p.LineHeight = defaultProseLineHeight
	}
	p.LineHeight = max(1.2, min(2.0, math.Round(p.LineHeight*100)/100))
	if p.UIScale <= 0 {
		p.UIScale = 100
	}
	p.UIScale = max(80, min(150, math.Round(p.UIScale/5)*5))
	if p.ContentMaxWidth <= 0 {
		switch strings.TrimSpace(p.ContentWidth) {
		case "Standard":
			p.ContentMaxWidth = 740
		case "Wide":
			p.ContentMaxWidth = 1040
		case "Full":
			p.ContentMaxWidth = 1400
		default:
			p.ContentMaxWidth = 840
		}
	}
	p.ContentWidth = ""
	p.ContentMaxWidth = max(640, min(1400, math.Round(p.ContentMaxWidth/20)*20))
	p.SidebarWidth = max(220, min(380, p.SidebarWidth))
	p.SidebarText = max(13, min(20, p.SidebarText))
	p.TabIcons = max(0, min(3, p.TabIcons))
	p.PaddingX = max(0, min(80, p.PaddingX))
	p.PaddingY = max(0, min(80, p.PaddingY))
	switch p.IconLocation {
	case "Dock and menu bar", "Dock only", "Menu bar only":
	default:
		p.IconLocation = "Dock and menu bar"
	}
	if p.ShellTheme == "" {
		p.ShellTheme = "Use theme"
	}
	if p.FillProgram == "" {
		p.FillProgram = "Automatic"
	}
	p.Language = normalizeLanguagePreference(p.Language)
	p.ScreensaverIdle = normalizeScreensaverIdle(p.ScreensaverIdle)
	p.DefaultOpenInApp = normalizeDefaultOpenInApp(p.DefaultOpenInApp)
	p.DefaultGitAction = normalizeDefaultGitAction(p.DefaultGitAction)
	p.FollowUpBehavior = normalizeFollowUpBehavior(p.FollowUpBehavior)
}

const (
	followUpBehaviorQueue = "queue"
	followUpBehaviorSteer = "steer"
)

func normalizeFollowUpBehavior(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case followUpBehaviorSteer:
		return followUpBehaviorSteer
	default:
		return followUpBehaviorQueue
	}
}

func (a *app) followUpBehavior() string {
	if a == nil {
		return followUpBehaviorQueue
	}
	return normalizeFollowUpBehavior(a.prefs.Interface.FollowUpBehavior)
}

func (a *app) defaultFollowUpSteer() bool {
	return a.followUpBehavior() == followUpBehaviorSteer
}

func normalizeDefaultOpenInApp(v string) string {
	clean := strings.TrimSpace(strings.ToLower(v))
	if clean == "" {
		return "finder"
	}
	return clean
}

func normalizeDefaultGitAction(v string) string {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "commit":
		return "commit"
	case "create_pr":
		return "create_pr"
	default:
		return "commit_push"
	}
}

type threadDetailsItemSpec struct {
	ID             string
	DefaultVisible bool
}

var allThreadDetailsItemSpecs = []threadDetailsItemSpec{
	{ID: "runContext", DefaultVisible: true},
	{ID: "openIn", DefaultVisible: true},
	{ID: "scripts", DefaultVisible: true},
	{ID: "branch", DefaultVisible: true},
	{ID: "gitActions", DefaultVisible: true},
	{ID: "diff", DefaultVisible: true},
	{ID: "servers", DefaultVisible: true},
	{ID: "automations", DefaultVisible: true},
	{ID: "lineage", DefaultVisible: true},
	{ID: "sideChats", DefaultVisible: true},
	{ID: "usageLimits", DefaultVisible: false},
	{ID: "contextWindow", DefaultVisible: false},
}

func (a *app) isThreadDetailsItemVisible(id string) bool {
	if a.prefs.Interface.ThreadDetailsItems != nil {
		if v, ok := a.prefs.Interface.ThreadDetailsItems[id]; ok {
			return v
		}
	}
	for _, spec := range allThreadDetailsItemSpecs {
		if spec.ID == id {
			return spec.DefaultVisible
		}
	}
	return true
}

func (a *app) isDefaultThreadDetailsVisibility() bool {
	for _, spec := range allThreadDetailsItemSpecs {
		if a.isThreadDetailsItemVisible(spec.ID) != spec.DefaultVisible {
			return false
		}
	}
	return true
}

func (a *app) setThreadDetailsItemVisible(id string, visible bool) {
	if a.prefs.Interface.ThreadDetailsItems == nil {
		a.prefs.Interface.ThreadDetailsItems = make(map[string]bool)
	}
	defVal := true
	known := false
	for _, spec := range allThreadDetailsItemSpecs {
		if spec.ID == id {
			defVal = spec.DefaultVisible
			known = true
			break
		}
	}
	if !known {
		return
	}
	if visible == defVal {
		delete(a.prefs.Interface.ThreadDetailsItems, id)
		if len(a.prefs.Interface.ThreadDetailsItems) == 0 {
			a.prefs.Interface.ThreadDetailsItems = nil
		}
	} else {
		a.prefs.Interface.ThreadDetailsItems[id] = visible
	}
	a.preferencesChanged()
}

func (a *app) resetThreadDetailsVisibility() {
	if len(a.prefs.Interface.ThreadDetailsItems) == 0 {
		return
	}
	a.prefs.Interface.ThreadDetailsItems = nil
	a.preferencesChanged()
}

func (a *app) preferredProjectScriptID(projectID string) string {
	pid := strings.TrimSpace(projectID)
	if pid == "" || len(a.prefs.Interface.PreferredScriptByProject) == 0 {
		return ""
	}
	return strings.TrimSpace(a.prefs.Interface.PreferredScriptByProject[pid])
}

func (a *app) setPreferredProjectScriptID(projectID, scriptID string) {
	pid := strings.TrimSpace(projectID)
	sid := strings.TrimSpace(scriptID)
	if pid == "" {
		return
	}
	if sid == "" {
		if len(a.prefs.Interface.PreferredScriptByProject) == 0 {
			return
		}
		delete(a.prefs.Interface.PreferredScriptByProject, pid)
		if len(a.prefs.Interface.PreferredScriptByProject) == 0 {
			a.prefs.Interface.PreferredScriptByProject = nil
		}
	} else {
		if a.prefs.Interface.PreferredScriptByProject != nil && a.prefs.Interface.PreferredScriptByProject[pid] == sid {
			return
		}
		if a.prefs.Interface.PreferredScriptByProject == nil {
			a.prefs.Interface.PreferredScriptByProject = make(map[string]string)
		}
		a.prefs.Interface.PreferredScriptByProject[pid] = sid
	}
	if a.persistSettings {
		a.pushMeshProfileToGatewayAsync()
	}
}

type languageOption struct {
	Tag     string
	Autonym string
}

var supportedLanguages = []languageOption{
	{Tag: ""},
	{Tag: "en", Autonym: "English"},
	{Tag: "zh-Hans", Autonym: "简体中文"},
}

func supportedCatalogLocales() []string {
	out := make([]string, 0, len(supportedLanguages)-1)
	for _, opt := range supportedLanguages {
		if opt.Tag != "" {
			out = append(out, opt.Tag)
		}
	}
	return out
}

func languageSelectOptions(tx locales.Messages) []selectOption {
	options := make([]selectOption, len(supportedLanguages))
	for i, opt := range supportedLanguages {
		label := opt.Autonym
		if opt.Tag == "" {
			label = tx.LanguageFollowSystem()
		}
		options[i] = selectOption{Value: opt.Tag, Label: label}
	}
	return options
}

func normalizeLanguagePreference(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "", "system", "auto":
		return ""
	case "en", "en-us", "en-gb":
		return "en"
	case "zh", "zh-cn", "zh-hans", "zh-hans-cn", "zh-sg":
		return "zh-Hans"
	default:
		n := i18n.Normalize(lang)
		if n == "" {
			return ""
		}
		if m := i18n.Match([]string{n}, supportedCatalogLocales()); m != "" {
			if strings.HasPrefix(n, "zh") {
				return "zh-Hans"
			}
			return m
		}
		return ""
	}
}

// loadPreferences initializes pure in-memory preference defaults without reading
// or creating client-side preferences.json; authoritative MeshProfile arrives via
// server.bootstrap when the gateway connects.
func (a *app) loadPreferences() error {
	p := defaultPreferences()
	a.prefs = p
	a.material = p.Interface.Material
	a.density = p.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = p.Interface.Motion
	a.sidebarWidth = p.Interface.SidebarWidth
	a.persistSettings = true
	a.syncDiagnosticsCollection()
	return nil
}

// syncNativeAppearance keeps AppKit materials and native controls in the same
// appearance as the application's UI theme. ThemeSystem removes the override.
func (a *app) syncNativeAppearance() {
	applyNativeAppearance(a.prefs.Interface.Scheme, mygo.Theme.Source(), mygo.Theme.SetSource)
}

func applyNativeAppearance(scheme int, current mygo.ThemeSource, apply func(mygo.ThemeSource)) {
	source := mygo.ThemeSystem
	switch scheme {
	case 1:
		source = mygo.ThemeLight
	case 2:
		source = mygo.ThemeDark
	}
	if current != source {
		apply(source)
	}
}

func (a *app) preferencesChanged() {
	a.prefs.Interface.Material = a.material
	a.prefs.Interface.Density = a.density
	a.paneStyle = 1 - a.density
	a.prefs.Interface.Motion = a.motion
	a.prefs.Interface.SidebarWidth = a.sidebarWidth
	normalizeAllPreferences(&a.prefs)

	a.invalidateThemeCache()
	if a.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	if a.runtimeReady && platformDesktop {
		wantTray := a.prefs.Interface.IconLocation != "Dock only"
		if a.appIcon == nil || a.appIcon.palette != a.activeAppIconPalette() || wantTray != (a.tray != nil) {
			a.updateAppIcon()
		}
	} else if a.appIcon != nil {
		a.refreshThemedAppIcon()
	}
	a.applyTerminalSettingsLive()
	a.syncMobileKeepAlive()
	a.syncDiagnosticsCollection()
	a.syncMetalHUDWindows()
	if a.persistSettings {
		a.pushMeshProfileToGatewayAsync()
	}
	a.refreshMain()
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}
