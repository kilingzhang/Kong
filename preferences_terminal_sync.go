package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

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
	wantEngine := prefs.NormalizeFavoriteAgentID(engine)
	for _, item := range a.favoriteModelsForServer(serverID) {
		gotEngine, gotSlug, ok := prefs.ParseFavoriteModelEntry(item)
		if ok && gotEngine == wantEngine && strings.EqualFold(gotSlug, wantSlug) {
			return true
		}
	}
	return false
}

func (a *app) toggleFavoriteEngineModelForServer(serverID, engine, slug string) {
	sid := normalizeServerID(serverID)
	cleanSlug := strings.TrimSpace(slug)
	wantEngine := prefs.NormalizeFavoriteAgentID(engine)
	curFavs := a.favoriteModelsForServer(sid)
	next := make([]string, 0, len(curFavs)+1)
	removed := false
	for _, item := range curFavs {
		gotEngine, gotSlug, ok := prefs.ParseFavoriteModelEntry(item)
		if !ok {
			continue
		}
		if gotEngine == wantEngine && strings.EqualFold(gotSlug, cleanSlug) {
			removed = true
			continue
		}
		next = append(next, prefs.FormatFavoriteModelEntry(gotEngine, gotSlug))
	}
	if !removed {
		next = append(next, prefs.FormatFavoriteModelEntry(wantEngine, cleanSlug))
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

func (a *app) followUpBehavior() string {
	if a == nil {
		return prefs.FollowUpBehaviorQueue
	}
	return prefs.NormalizeFollowUpBehavior(a.prefs.Interface.FollowUpBehavior)
}

func (a *app) defaultFollowUpSteer() bool {
	return a.followUpBehavior() == prefs.FollowUpBehaviorSteer
}

func (a *app) isThreadDetailsItemVisible(id string) bool {
	if a.prefs.Interface.ThreadDetailsItems != nil {
		if v, ok := a.prefs.Interface.ThreadDetailsItems[id]; ok {
			return v
		}
	}
	for _, spec := range prefs.AllThreadDetailsItemSpecs {
		if spec.ID == id {
			return spec.DefaultVisible
		}
	}
	return true
}

func (a *app) isDefaultThreadDetailsVisibility() bool {
	for _, spec := range prefs.AllThreadDetailsItemSpecs {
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
	for _, spec := range prefs.AllThreadDetailsItemSpecs {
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

func languageSelectOptions(tx locales.Messages) []kit.SelectOption {
	options := make([]kit.SelectOption, len(prefs.SupportedLanguages))
	for i, opt := range prefs.SupportedLanguages {
		label := opt.Autonym
		if opt.Tag == "" {
			label = tx.LanguageFollowSystem()
		}
		options[i] = kit.SelectOption{Value: opt.Tag, Label: label}
	}
	return options
}

// loadPreferences initializes pure in-memory preference defaults without reading
// or creating client-side preferences.json; authoritative MeshProfile arrives via
// server.bootstrap when the gateway connects.
func (a *app) loadPreferences() error {
	p := prefs.Default()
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
	prefs.NormalizeAll(&a.prefs)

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
