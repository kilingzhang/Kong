package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"kong/locales"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
)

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

//archlint:allow ARCH-STATE flat user preferences.json persistence schema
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

func (a *app) favoriteModelsForServer(serverID string) []string {
	if a == nil {
		return nil
	}
	sid := normalizeServerID(serverID)
	if nc, ok := a.nodeConfigFor(sid); ok {
		return nc.Integrations.FavoriteModels
	}
	if sid == localServerID && a.gateway() == nil {
		return a.prefs.Interface.FavoriteModels
	}
	return nil
}

func (a *app) isFavoriteEngineModelForServer(serverID, engine, slug string) bool {
	wantSlug := strings.TrimSpace(slug)
	wantEngine := normalizeFavoriteAgentID(engine)
	for _, item := range a.favoriteModelsForServer(serverID) {
		gotEngine, gotSlug, ok := parseFavoriteModelEntry(item)
		if ok && gotEngine == wantEngine && strings.EqualFold(gotSlug, wantSlug) {
			return true
		}
	}
	return false
}

func (a *app) toggleFavoriteEngineModelForServer(serverID, engine, slug string) {
	sid := normalizeServerID(serverID)
	cleanSlug := strings.TrimSpace(slug)
	wantEngine := normalizeFavoriteAgentID(engine)
	curFavs := a.favoriteModelsForServer(sid)
	next := make([]string, 0, len(curFavs)+1)
	removed := false
	for _, item := range curFavs {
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
	if len(next) == 0 {
		next = nil
	}
	nc, hasNC := a.nodeConfigFor(sid)
	if a.gateway() != nil || hasNC {
		nc.Integrations.FavoriteModels = slices.Clone(next)
		a.storeNodeConfig(sid, nc)
		if sid == localServerID {
			a.prefs.Interface.FavoriteModels = slices.Clone(next)
		}
		if a.persistSettings && a.gateway() != nil {
			a.pushNodeConfigToGatewayAsync(sid, nc, nil, false, nil)
		}
		a.refreshMain()
		a.invalidateSettingsViews()
		return
	}
	if sid == localServerID {
		a.prefs.Interface.FavoriteModels = next
		a.preferencesChanged()
	}
}

func defaultInterfacePreferences() interfacePreferences {
	// The default sidebar follows the measured the reference app width; a saved width still wins.
	// Mobile/iPad defaults to Liquid Glass (Material=0) via MyGo plugins/glass,
	// while desktop keeps Classic (Material=1) as the default.
	defaultMaterial := 1
	if !kit.PlatformDesktop {
		defaultMaterial = 0
	}
	return interfacePreferences{Scheme: 0, Material: defaultMaterial, StreamHaptics: true, Tint: true, GlassPanes: true, Layout: 1, ToolbarBehavior: "Always show", HeaderBehavior: "Always show", FontSize: 14, LineHeight: kit.DefaultProseLineHeight, UIScale: 100, ContentMaxWidth: 840, SidebarText: 13, SidebarWidth: kit.Metrics(false).SidebarWidth, PreserveWidth: true, Gesture: "Swipe", Trackpad: true, IconLocation: "Dock and menu bar", ShowOnLaunch: true, TabIcons: 3, TabColor: "Never", ShellTheme: "Use theme", PaddingX: 10, PaddingY: 6, FillProgram: "Automatic", IncludeHeader: true, FadeInactive: "Surface & Content", AutoBalance: true, ScreensaverIdle: "Off", ScreensaverShowHUD: true, AutoContinueRestartedSessions: true, FollowUpBehavior: followUpBehaviorQueue}
}

func defaultPreferences() Preferences {
	clientLabel := "Kong"
	if runtime.GOOS == "darwin" {
		clientLabel = "Kong.app"
	} else if !kit.PlatformDesktop {
		clientLabel = "Kong Mobile"
	}
	return Preferences{Version: 1, Server: serverClientPreferences{ClientLabel: clientLabel}, Network: defaultNetworkPreferences(), Interface: defaultInterfacePreferences(), Themes: defaultThemePreferences(), Shortcuts: defaultShortcutPreferences(), Notifications: defaultNotificationPreferences(), Integrations: defaultIntegrationPreferences(), Updates: defaultUpdatePreferences(), Terminal: defaultTerminalPreferences(), Developer: developerPreferences{Enabled: true, MetalHUDLayout: metalHUDLayoutStandard}, Usage: defaultUsagePreferences(), Archive: defaultArchivePreferences(), Translation: defaultTranslationPluginPreferences()}
}

func clientDataDir() string {
	if path := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); path != "" {
		return filepath.Dir(path)
	}
	if !kit.PlatformDesktop {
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
	if !kit.PlatformDesktop {
		return filepath.Join(dir, gateway.BootstrapGatewaysFileName)
	}
	return filepath.Join(dir, "kong.db")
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
		p.LineHeight = kit.DefaultProseLineHeight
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

func languageSelectOptions(tx locales.Messages) []kit.SelectOption {
	options := make([]kit.SelectOption, len(supportedLanguages))
	for i, opt := range supportedLanguages {
		label := opt.Autonym
		if opt.Tag == "" {
			label = tx.LanguageFollowSystem()
		}
		options[i] = kit.SelectOption{Value: opt.Tag, Label: label}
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
	if a.winLifecycle.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	if a.winLifecycle.runtimeReady && kit.PlatformDesktop {
		wantTray := a.prefs.Interface.IconLocation != "Dock only"
		if a.winLifecycle.appIcon == nil || a.winLifecycle.appIcon.palette != a.activeAppIconPalette() || wantTray != (a.subsystems.tray != nil) {
			a.updateAppIcon()
		}
	} else if a.winLifecycle.appIcon != nil {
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
	if a.winLifecycle.settingsWin != nil {
		a.winLifecycle.settingsWin.Invalidate()
	}
}
