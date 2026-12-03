package gateway

import (
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

func (g *Manager) FavoriteModelsForServer(serverID string) []string {
	if g == nil {
		return nil
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if nc, ok := g.NodeConfigFor(sid); ok {
		return nc.Integrations.FavoriteModels
	}
	if sid == LocalServerID && g.Gateway() == nil {
		return g.prefs.Interface.FavoriteModels
	}
	return nil
}

func (g *Manager) IsFavoriteEngineModelForServer(serverID, engine, slug string) bool {
	wantSlug := strings.TrimSpace(slug)
	wantEngine := prefs.NormalizeFavoriteAgentID(engine)
	for _, item := range g.FavoriteModelsForServer(serverID) {
		gotEngine, gotSlug, ok := prefs.ParseFavoriteModelEntry(item)
		if ok && gotEngine == wantEngine && strings.EqualFold(gotSlug, wantSlug) {
			return true
		}
	}
	return false
}

func (g *Manager) ToggleFavoriteEngineModelForServer(serverID, engine, slug string) {
	sid := pathfmt.NormalizeServerID(serverID)
	cleanSlug := strings.TrimSpace(slug)
	wantEngine := prefs.NormalizeFavoriteAgentID(engine)
	curFavs := g.FavoriteModelsForServer(sid)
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
	nc, hasNC := g.NodeConfigFor(sid)
	if g.Gateway() != nil || hasNC {
		nc.Integrations.FavoriteModels = slices.Clone(next)
		g.StoreNodeConfig(sid, nc)
		if sid == LocalServerID {
			g.prefs.Interface.FavoriteModels = slices.Clone(next)
		}
		if g.host.IsPersistSettings() && g.Gateway() != nil {
			g.profileSync().PushNodeConfigAsync(sid, nc, nil, false, nil)
		}
		g.host.RefreshMain()
		g.host.InvalidateSettingsViews()
		return
	}
	if sid == LocalServerID {
		g.prefs.Interface.FavoriteModels = next
		g.host.PreferencesChanged()
	}
}

func ClientDataDir() string {
	if path := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); path != "" {
		return filepath.Dir(path)
	}
	if !isDesktopOS() {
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

func ClientStateConfigPath() string {
	dir := ClientDataDir()
	if dir == "" {
		return ""
	}
	if !isDesktopOS() {
		return filepath.Join(dir, BootstrapGatewaysFileName)
	}
	return filepath.Join(dir, "kong.db")
}

func (g *Manager) FollowUpBehavior() string {
	if g == nil {
		return prefs.FollowUpBehaviorQueue
	}
	return prefs.NormalizeFollowUpBehavior(g.prefs.Interface.FollowUpBehavior)
}

func (g *Manager) DefaultFollowUpSteer() bool {
	return g.FollowUpBehavior() == prefs.FollowUpBehaviorSteer
}

func (g *Manager) IsThreadDetailsItemVisible(id string) bool {
	if g.prefs.Interface.ThreadDetailsItems != nil {
		if v, ok := g.prefs.Interface.ThreadDetailsItems[id]; ok {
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

func (g *Manager) IsDefaultThreadDetailsVisibility() bool {
	for _, spec := range prefs.AllThreadDetailsItemSpecs {
		if g.IsThreadDetailsItemVisible(spec.ID) != spec.DefaultVisible {
			return false
		}
	}
	return true
}

func (g *Manager) SetThreadDetailsItemVisible(id string, visible bool) {
	if g.prefs.Interface.ThreadDetailsItems == nil {
		g.prefs.Interface.ThreadDetailsItems = make(map[string]bool)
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
		delete(g.prefs.Interface.ThreadDetailsItems, id)
		if len(g.prefs.Interface.ThreadDetailsItems) == 0 {
			g.prefs.Interface.ThreadDetailsItems = nil
		}
	} else {
		g.prefs.Interface.ThreadDetailsItems[id] = visible
	}
	g.host.PreferencesChanged()
}

func (g *Manager) ResetThreadDetailsVisibility() {
	if len(g.prefs.Interface.ThreadDetailsItems) == 0 {
		return
	}
	g.prefs.Interface.ThreadDetailsItems = nil
	g.host.PreferencesChanged()
}

func (g *Manager) PreferredProjectScriptID(projectID string) string {
	pid := strings.TrimSpace(projectID)
	if pid == "" || len(g.prefs.Interface.PreferredScriptByProject) == 0 {
		return ""
	}
	return strings.TrimSpace(g.prefs.Interface.PreferredScriptByProject[pid])
}

func (g *Manager) SetPreferredProjectScriptID(projectID, scriptID string) {
	pid := strings.TrimSpace(projectID)
	sid := strings.TrimSpace(scriptID)
	if pid == "" {
		return
	}
	if sid == "" {
		if len(g.prefs.Interface.PreferredScriptByProject) == 0 {
			return
		}
		delete(g.prefs.Interface.PreferredScriptByProject, pid)
		if len(g.prefs.Interface.PreferredScriptByProject) == 0 {
			g.prefs.Interface.PreferredScriptByProject = nil
		}
	} else {
		if g.prefs.Interface.PreferredScriptByProject != nil && g.prefs.Interface.PreferredScriptByProject[pid] == sid {
			return
		}
		if g.prefs.Interface.PreferredScriptByProject == nil {
			g.prefs.Interface.PreferredScriptByProject = make(map[string]string)
		}
		g.prefs.Interface.PreferredScriptByProject[pid] = sid
	}
	if g.host.IsPersistSettings() {
		g.profileSync().PushMeshProfileAsync()
	}
}

// loadPreferences initializes pure in-memory preference defaults without reading
// or creating client-side preferences.json; authoritative MeshProfile arrives via
// server.bootstrap when the gateway connects.
// syncNativeAppearance keeps AppKit materials and native controls in the same
// appearance as the application's UI theme. ThemeSystem removes the override.
func (g *Manager) ComposerSelectionForProject(projectID string) (prefs.ComposerProjectSelection, bool) {
	ownHostID := strings.TrimSpace(g.srv.Status.HostID)
	if ownHostID == "" {
		if gw := g.Gateway(); gw != nil {
			ownHostID = strings.TrimSpace(gw.HostID())
		}
	}
	return g.prefs.Composer.LookupProjectSelection(projectID, LocalServerID, ownHostID, pathfmt.SplitServerEntityID, func(rawID string) bool {
		_, ok := g.host.FindProject(rawID)
		return ok
	})
}

func (g *Manager) SetComposerSelectionForProjectFull(projectID string, sel prefs.ComposerProjectSelection) {
	if !g.prefs.Composer.SetProjectSelection(projectID, sel) {
		return
	}
	if g.host.IsPersistSettings() {
		g.profileSync().PushMeshProfileAsync()
	}
}

func (g *Manager) RememberedNewSessionProjectID() string {
	if g == nil {
		return ""
	}
	return strings.TrimSpace(g.prefs.Composer.LastProjectID)
}

func (g *Manager) SetRememberedNewSessionProjectID(projectID string) {
	if g == nil {
		return
	}
	if !g.prefs.Composer.SetLastProjectID(projectID, func(pid string) bool {
		if pid == agentproto.CreationVirtualProjectID {
			return true
		}
		proj, ok := g.host.FindProject(pid)
		return ok && proj.IsCreation()
	}) {
		return
	}
	if g.host.IsPersistSettings() {
		g.profileSync().PushMeshProfileAsync()
	}
}

func (g *Manager) PromptSuggestionsEnabledForSession(sessionID string) bool {
	if g == nil {
		return false
	}
	if g.prefs.Developer.PromptSuggestions {
		return true
	}
	if sess, ok := g.host.FindSession(sessionID); ok && sess.EffectiveEngine() == agentproto.EngineFake {
		return true
	}
	return false
}

// SidebarSessionGroups returns the persisted raw-ID session folder overrides.
func (g *Manager) SidebarSessionGroups() map[string]string {
	if g == nil {
		return nil
	}
	return g.prefs.Interface.SidebarSessionGroups
}

// SetSidebarSessionGroup stores, clears (when value == ""), or marks detached ("-")
// a manual sidebar folder parent override for childSessionID and syncs MeshProfile.
func (g *Manager) SetSidebarSessionGroup(childSessionID, value string) bool {
	if g == nil {
		return false
	}
	_, rawChild := pathfmt.SplitServerEntityID(childSessionID)
	rawChild = strings.TrimSpace(rawChild)
	if rawChild == "" || rawChild == kongproto.SidebarSessionGroupDetached {
		return false
	}
	val := strings.TrimSpace(value)
	if val != "" && val != kongproto.SidebarSessionGroupDetached {
		_, val = pathfmt.SplitServerEntityID(val)
		val = strings.TrimSpace(val)
	}
	if val == rawChild {
		return false
	}
	if val == "" {
		if len(g.prefs.Interface.SidebarSessionGroups) == 0 {
			return false
		}
		if _, ok := g.prefs.Interface.SidebarSessionGroups[rawChild]; !ok {
			return false
		}
		delete(g.prefs.Interface.SidebarSessionGroups, rawChild)
		if len(g.prefs.Interface.SidebarSessionGroups) == 0 {
			g.prefs.Interface.SidebarSessionGroups = nil
		}
	} else {
		if g.prefs.Interface.SidebarSessionGroups != nil && g.prefs.Interface.SidebarSessionGroups[rawChild] == val {
			return false
		}
		if g.prefs.Interface.SidebarSessionGroups == nil {
			g.prefs.Interface.SidebarSessionGroups = make(map[string]string)
		}
		g.prefs.Interface.SidebarSessionGroups[rawChild] = val
		g.prefs.Interface.Normalize()
	}
	if g.host.IsPersistSettings() {
		g.profileSync().PushMeshProfileAsync()
	}
	g.host.InvalidateAllWindows()
	return true
}
