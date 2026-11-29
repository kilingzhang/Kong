package main

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/configmeta"
	"kong/internal/kongproto"
	"kong/internal/translate"
	"kong/internal/transport/meshconn"
	"sort"
	"strings"
)

// Preferences is the versioned, application-owned settings document.
type Preferences struct {
	Server        serverClientPreferences      `json:"server"`
	Version       int                          `json:"version"`
	Network       networkPreferences           `json:"network,omitempty"`
	Interface     interfacePreferences         `json:"interface"`
	Themes        themePreferences             `json:"themes"`
	Shortcuts     shortcutPreferences          `json:"shortcuts"`
	Notifications notificationPreferences      `json:"notifications"`
	Integrations  integrationPreferences       `json:"integrations"`
	Updates       updatePreferences            `json:"updates"`
	Terminal      terminalPreferences          `json:"terminal"`
	Composer      composerPreferences          `json:"composer"`
	Developer     developerPreferences         `json:"developer"`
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
			nk := agentproto.NormalizeEngine(k)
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
		AutoArchiveSettledAfter: agentproto.DefaultAutoArchiveSettledAfter,
	}
}

func (p *archivePreferences) normalize() {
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
	RelaySource              string                      `json:"relaySource,omitempty"`
	RelayURL                 string                      `json:"relayURL,omitempty"`
	IrohRelays               []kongproto.CustomIrohRelay `json:"irohRelays,omitempty"`
	IrohRelaysUpdatedAtUnix  int64                       `json:"irohRelaysUpdatedAtUnix,omitempty"`
	IrohDisableDefaultRelays bool                        `json:"irohDisableDefaultRelays,omitempty"`
	BackgroundKeepAlive      bool                        `json:"backgroundKeepAlive"`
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
		if norm, _, err := meshconn.NormalizeCustomIrohRelays(p.IrohRelays, ""); err == nil {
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

//archlint:allow ARCH-STATE flat JSON serialization schema for developer settings
type developerPreferences struct {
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

var defaultConfigMetaRegistry = configmeta.NewRegistry(func() any {
	d := defaultPreferences()
	return &d
})

func (a *app) promptSuggestionsEnabledForSession(sessionID string) bool {
	if a == nil {
		return false
	}
	if a.prefs.Developer.PromptSuggestions {
		return true
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.EffectiveEngine() == agentproto.EngineFake {
		return true
	}
	return false
}
