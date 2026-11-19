package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"kong/internal/agentsvc"
	"kong/locales"
)

// Preferences is the versioned, application-owned settings document.
type Preferences struct {
	Server        serverClientPreferences `json:"server"`
	Version       int                     `json:"version"`
	Interface     interfacePreferences    `json:"interface"`
	Themes        themePreferences        `json:"themes"`
	Shortcuts     shortcutPreferences     `json:"shortcuts"`
	Notifications notificationPreferences `json:"notifications"`
	Integrations  integrationPreferences  `json:"integrations"`
	Updates       updatePreferences       `json:"updates"`
	Terminal      terminalPreferences     `json:"terminal"`
	Composer      composerPreferences     `json:"composer"`
	Developer     developerPreferences    `json:"developer"`
	Usage         usagePreferences        `json:"usage,omitempty"`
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
	Enabled           bool `json:"enabled"`
	PromptSuggestions bool `json:"promptSuggestions,omitempty"`
	MinimalStream     bool `json:"minimalStream,omitempty"`
	LayoutGuides      bool `json:"layoutGuides,omitempty"`
}

// composerProjectSelection is the model, reasoning effort, and access mode a
// project's new-session composer last used, restored whenever the composer
// returns to that project.
type composerProjectSelection struct {
	Engine  string `json:"engine,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Sandbox string `json:"sandbox,omitempty"`
}

type composerPreferences struct {
	Projects map[string]composerProjectSelection `json:"projects,omitempty"`
}

func (p *composerPreferences) normalize() {
	if p == nil || len(p.Projects) == 0 {
		return
	}
	for id, sel := range p.Projects {
		cleanID := strings.TrimSpace(id)
		sel.Engine = strings.TrimSpace(sel.Engine)
		if sel.Engine != "" {
			sel.Engine = agentsvc.NormalizeEngine(sel.Engine)
			if sel.Engine == agentsvc.EngineCodex {
				sel.Engine = ""
			}
		}
		sel.Model = strings.TrimSpace(sel.Model)
		sel.Effort = strings.TrimSpace(sel.Effort)
		sel.Sandbox = strings.TrimSpace(sel.Sandbox)
		if sel.Sandbox != "" {
			sel.Sandbox = agentsvc.NormalizeRuntimeMode(sel.Sandbox)
		}
		if cleanID == "" || (sel.Engine == "" && sel.Model == "" && sel.Effort == "" && sel.Sandbox == "") {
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
	sel, ok := a.prefs.Composer.Projects[pid]
	return sel, ok
}

func (a *app) setComposerSelectionForProject(projectID, model, effort, sandbox string) {
	a.setComposerSelectionForProjectWithEngine(projectID, "", model, effort, sandbox)
}

func (a *app) setComposerSelectionForProjectWithEngine(projectID, engine, model, effort, sandbox string) {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return
	}
	cleanEngine := strings.TrimSpace(engine)
	if cleanEngine != "" {
		cleanEngine = agentsvc.NormalizeEngine(cleanEngine)
		if cleanEngine == agentsvc.EngineCodex {
			cleanEngine = ""
		}
	}
	sel := composerProjectSelection{
		Engine:  cleanEngine,
		Model:   strings.TrimSpace(model),
		Effort:  strings.TrimSpace(effort),
		Sandbox: strings.TrimSpace(sandbox),
	}
	if sel.Sandbox != "" {
		sel.Sandbox = agentsvc.NormalizeRuntimeMode(sel.Sandbox)
	}
	if prev, ok := a.prefs.Composer.Projects[pid]; ok && prev == sel {
		return
	}
	if sel.Engine == "" && sel.Model == "" && sel.Effort == "" && sel.Sandbox == "" {
		delete(a.prefs.Composer.Projects, pid)
	} else {
		if a.prefs.Composer.Projects == nil {
			a.prefs.Composer.Projects = make(map[string]composerProjectSelection)
		}
		a.prefs.Composer.Projects[pid] = sel
	}
	if a.persistSettings {
		if err := writePreferences(preferencesPath(), a.prefs); err != nil {
			a.setSettingsError(errSavePreferences, err)
		} else {
			a.clearSettingsError(errSavePreferences)
		}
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
	Language            string   `json:"language"`
	Scheme              int      `json:"scheme"`
	Material            int      `json:"material"`
	Density             int      `json:"density"`
	Motion              int      `json:"motion"`
	Tint                bool     `json:"tint"`
	GlassPanes          bool     `json:"glassPanes"`
	Layout              int      `json:"layout"`
	ToolbarBehavior     string   `json:"toolbarBehavior"`
	HeaderBehavior      string   `json:"headerBehavior"`
	FontFamily          string   `json:"fontFamily,omitempty"`
	MonoFontFamily      string   `json:"monoFontFamily,omitempty"`
	FontSize            float64  `json:"fontSize"`
	LineHeight          float64  `json:"lineHeight"`
	UIScale             float64  `json:"uiScale"`
	ContentMaxWidth     float64  `json:"contentMaxWidth,omitempty"`
	ContentWidth        string   `json:"contentWidth,omitempty"`
	SidebarText         float64  `json:"sidebarText"`
	SidebarWidth        float32  `json:"sidebarWidth"`
	PreserveWidth       bool     `json:"preserveWidth"`
	Gesture             string   `json:"gesture"`
	Trackpad            bool     `json:"trackpad"`
	IconLocation        string   `json:"iconLocation"`
	ShowOnLaunch        bool     `json:"showOnLaunch"`
	TabIcons            float64  `json:"tabIcons"`
	TabColor            string   `json:"tabColor"`
	ShellTheme          string   `json:"shellTheme"`
	PaddingX            float64  `json:"paddingX"`
	PaddingY            float64  `json:"paddingY"`
	FillProgram         string   `json:"fillProgram"`
	IncludeHeader       bool     `json:"includeHeader"`
	HighlightActive     bool     `json:"highlightActive"`
	FadeInactive        string   `json:"fadeInactive"`
	AutoBalance         bool     `json:"autoBalance"`
	GoldenSplits        bool     `json:"goldenSplits,omitempty"`
	FocusMouse          bool     `json:"focusMouse"`
	FavoriteModels      []string `json:"favoriteModels,omitempty"`
	FastMode            bool     `json:"fastMode,omitempty"`
	OnboardingCompleted bool     `json:"onboardingCompleted,omitempty"`
	ScreensaverIdle     string   `json:"screensaverIdle"`
	ScreensaverShowHUD  bool     `json:"screensaverShowHUD"`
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
	return interfacePreferences{Scheme: 0, Material: 1, Tint: true, GlassPanes: true, Layout: 1, ToolbarBehavior: "Always show", HeaderBehavior: "Always show", FontSize: 14, LineHeight: defaultProseLineHeight, UIScale: 100, ContentMaxWidth: 840, SidebarText: 13, SidebarWidth: uiMetrics(false).SidebarWidth, PreserveWidth: true, Gesture: "Swipe", Trackpad: true, IconLocation: "Dock and menu bar", ShowOnLaunch: true, TabIcons: 3, TabColor: "Never", ShellTheme: "Use theme", PaddingX: 10, PaddingY: 6, FillProgram: "Automatic", IncludeHeader: true, FadeInactive: "Surface & Content", AutoBalance: true, ScreensaverIdle: "Off", ScreensaverShowHUD: true}
}
func defaultPreferences() Preferences {
	clientLabel := "Kong.app"
	if !platformDesktop {
		clientLabel = "Kong Mobile"
	}
	return Preferences{Version: 1, Server: serverClientPreferences{ClientLabel: clientLabel}, Interface: defaultInterfacePreferences(), Themes: defaultThemePreferences(), Shortcuts: defaultShortcutPreferences(), Notifications: defaultNotificationPreferences(), Integrations: defaultIntegrationPreferences(), Updates: defaultUpdatePreferences(), Terminal: defaultTerminalPreferences(), Developer: developerPreferences{Enabled: true}, Usage: defaultUsagePreferences()}
}
func preferencesPath() string {
	if path := os.Getenv("KONG_PREFERENCES_PATH"); path != "" {
		return path
	}
	if !platformDesktop {
		root, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			return ""
		}
		return filepath.Join(root, "preferences.json")
	}
	root, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "Kong", "preferences.json")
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
	p.Integrations.normalize()
	p.Updates.normalize()
	p.Terminal.normalize()
	p.Composer.normalize()
	p.Usage.normalize()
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

func writePreferences(path string, p Preferences) error {
	if path == "" {
		return errors.New("preferences directory unavailable")
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".preferences-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
func (a *app) loadPreferences() error {
	p, err := readPreferences(preferencesPath())
	if err != nil {
		return err
	}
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
	if a.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	a.prefs.Interface.Material = a.material
	a.prefs.Interface.Density = a.density
	a.paneStyle = 1 - a.density
	a.prefs.Interface.Motion = a.motion
	a.prefs.Interface.SidebarWidth = a.sidebarWidth
	a.prefs.Interface.normalize()
	a.prefs.Integrations.normalize()
	a.prefs.Terminal.normalize()
	a.prefs.Composer.normalize()
	a.prefs.Usage.normalize()
	if a.runtimeReady && platformDesktop {
		wantTray := a.prefs.Interface.IconLocation != "Dock only"
		if a.appIcon == nil || a.appIcon.palette != a.activeAppIconPalette() || wantTray != (a.tray != nil) {
			a.updateAppIcon()
		}
	} else if a.appIcon != nil {
		a.refreshThemedAppIcon()
	}
	a.applyTerminalSettingsLive()
	a.syncDiagnosticsCollection()
	if a.persistSettings {
		if err := writePreferences(preferencesPath(), a.prefs); err != nil {
			a.setSettingsError(errSavePreferences, err)
		} else {
			a.clearSettingsError(errSavePreferences)
		}
	}
	a.refreshMain()
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}
