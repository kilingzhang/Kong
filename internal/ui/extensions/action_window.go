package extensions

import (
	"slices"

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
