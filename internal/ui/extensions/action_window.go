package extensions

import (
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// ActionWindowOptions builds the standalone window options for a sidebar action.
// Like Settings, it is an ordinary window that remembers its place and never
// takes the whole screen: opening it while the main window is in full screen
// shows it above the main window instead of going full screen with it.
func ActionWindowOptions(pluginID string, action kongrpc.ExtensionSidebarAction) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: action.Label, Width: 1040, Height: 720, MinWidth: 420, MinHeight: 320,
		DisableFullScreen: true,
		StateKey:          "extension/" + pluginID + "/" + action.ID,
	}
}

// ActionRegistered reports whether the given plugin is enabled and registers action.
func (c *Controller) ActionRegistered(pluginID string, action kongrpc.ExtensionSidebarAction) bool {
	ext, ok := c.InstalledByID(pluginID)
	return ok && ext.Record.Enabled && ext.Manifest != nil && ext.Manifest.UI != nil &&
		slices.Contains(ext.Manifest.UI.SidebarActions, action)
}

// FindSidebarAction looks up a registered sidebar action for an enabled extension.
func (c *Controller) FindSidebarAction(pluginID, actionID string) (kongrpc.ExtensionSidebarAction, bool) {
	ext, ok := c.InstalledByID(pluginID)
	if !ok || !ext.Record.Enabled || ext.Manifest == nil || ext.Manifest.UI == nil {
		return kongrpc.ExtensionSidebarAction{}, false
	}
	for _, action := range ext.Manifest.UI.SidebarActions {
		if action.ID == actionID {
			return action, true
		}
	}
	return kongrpc.ExtensionSidebarAction{}, false
}

// FindSidebarActionForServer looks up a registered sidebar action for an enabled extension on serverID.
func (c *Controller) FindSidebarActionForServer(serverID, pluginID, actionID string) (kongrpc.ExtensionSidebarAction, bool) {
	sid := kit.NormalizeServerID(serverID)
	if sid == kit.LocalServerID {
		return c.FindSidebarAction(pluginID, actionID)
	}
	installed, _ := c.host.ExtensionCatalogForServer(sid)
	for _, ext := range installed {
		if ext.Record.ID != pluginID || !ext.Record.Enabled || ext.Manifest == nil || ext.Manifest.UI == nil {
			continue
		}
		for _, action := range ext.Manifest.UI.SidebarActions {
			if action.ID == actionID {
				return action, true
			}
		}
	}
	return kongrpc.ExtensionSidebarAction{}, false
}

// CreateSidebarActionPage creates and starts loading an embedded right-panel page for a registered sidebar action.
func (c *Controller) CreateSidebarActionPage(anchorBlockID, pluginID, actionID string) *PageSurface {
	serverID := kit.LocalServerID
	if exists, _, blkServerID := c.host.BlockInfo(anchorBlockID); exists && strings.TrimSpace(blkServerID) != "" {
		serverID = kit.NormalizeServerID(blkServerID)
	}
	if serverID == kit.LocalServerID && !c.host.CanOpenInLocalHostShell(kit.LocalServerID) {
		return nil
	}
	action, ok := c.FindSidebarActionForServer(serverID, pluginID, actionID)
	if !ok {
		return nil
	}
	actionCopy := action
	preview := &ArtifactPreview{
		AnchorBlockID: anchorBlockID,
		ServerID:      serverID,
		Card: agentproto.ArtifactCardMeta{
			PluginID: pluginID,
			Kind:     "library",
			Slug:     action.ID,
			Title:    action.Label,
		},
	}
	page := &PageSurface{
		Title:            action.Label,
		RelPath:          "ext:" + pluginID,
		SidebarAction:    &actionCopy,
		ExtensionPreview: preview,
	}
	c.LoadArtifactPreview(preview, page)
	return page
}

// MatchesSidebarAction reports whether page hosts the given extension sidebar action.
func MatchesSidebarAction(page *PageSurface, pluginID, actionID string) bool {
	pid, aid, ok := SidebarActionOf(page)
	return ok && pid == pluginID && aid == actionID
}

// SidebarActionOf returns the plugin and action IDs when page hosts a sidebar action.
func SidebarActionOf(page *PageSurface) (pluginID, actionID string, ok bool) {
	if page == nil || page.SidebarAction == nil || page.ExtensionPreview == nil {
		return "", "", false
	}
	return page.ExtensionPreview.Card.PluginID, page.SidebarAction.ID, true
}

// OpenActionWindow focuses or creates a standalone window for a registered sidebar action.
func (c *Controller) OpenActionWindow(pluginID string, action kongrpc.ExtensionSidebarAction) {
	if !c.host.CanOpenInLocalHostShell(kit.LocalServerID) || !c.ActionRegistered(pluginID, action) {
		return
	}
	key := ActionWindowKey{PluginID: pluginID, ActionID: action.ID}
	if s := c.ActionWindows[key]; s != nil {
		if w := s.BrowserWindow; w != nil && !w.IsDestroyed() {
			if w.IsMinimized() {
				w.Restore()
			}
			w.Show()
			w.Focus()
		}
		return
	}
	preview := &ArtifactPreview{
		ServerID: kit.LocalServerID,
		Card:     agentproto.ArtifactCardMeta{PluginID: pluginID, Title: action.Label},
	}
	s := &PageSurface{Title: action.Label, SidebarAction: &action, ExtensionPreview: preview}
	if c.ActionWindows == nil {
		c.ActionWindows = make(map[ActionWindowKey]*PageSurface)
	}
	c.ActionWindows[key] = s
	if c.host.RuntimeReady() {
		opts := ActionWindowOptions(pluginID, action)
		opts.Content = ui.View(func(uc *ui.Context) {
			t := uc.Theme()
			p := c.host.ThemePalette(t.Dark, kit.Colors(t.Dark))
			ui.Column(uc).Fill().Background(p.Canvas).Children(func() {
				c.RenderPage(uc, t, p, c.host.MessagesForContext(uc), s, false)
			})
		})
		w := mygo.NewWindow(opts)
		s.BrowserWindow = w
		c.host.SyncWindowFullScreenSpace(w)
		w.OnClosed(func() { c.RemoveActionWindow(key, s) })
		w.Show()
		w.Focus()
	}
	c.LoadArtifactPreview(preview, s)
}

// RemoveActionWindow unregisters an open action window and releases its page resources.
func (c *Controller) RemoveActionWindow(key ActionWindowKey, s *PageSurface) {
	if c.ActionWindows[key] == s {
		delete(c.ActionWindows, key)
		c.host.DestroyPageResources(s)
	}
}

// SyncActionFullScreenSpaces keeps every open extension action window windowed on
// the main window's full-screen Space, and returns them when it leaves full screen.
func (c *Controller) SyncActionFullScreenSpaces() {
	for _, s := range c.ActionWindows {
		if s != nil {
			c.host.SyncWindowFullScreenSpace(s.BrowserWindow)
		}
	}
}

// ReconcileActionWindows closes any standalone action window whose action is no longer enabled.
func (c *Controller) ReconcileActionWindows() {
	for key, s := range c.ActionWindows {
		if s != nil && s.SidebarAction != nil && c.ActionRegistered(key.PluginID, *s.SidebarAction) {
			continue
		}
		c.RemoveActionWindow(key, s)
		if s != nil {
			if w := s.BrowserWindow; w != nil && !w.IsDestroyed() {
				w.Close()
			}
		}
	}
}

// InvalidateSurface redraws the standalone window hosting s, or all windows when embedded.
func (c *Controller) InvalidateSurface(s *PageSurface) {
	if s != nil && s.BrowserWindow != nil {
		if !s.BrowserWindow.IsDestroyed() {
			s.BrowserWindow.Invalidate()
		}
		return
	}
	c.host.InvalidateAllWindows()
}
