package main

import (
	"kong/internal/agentproto"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

type extensionActionWindowKey struct {
	pluginID, actionID string
}

// extensionActionWindowOptions is the standalone window of a sidebar action.
// Like Settings, it is an ordinary window that remembers its place and never
// takes the whole screen: opening it while the main window is in full screen
// shows it above the main window instead of going full screen with it.
func extensionActionWindowOptions(pluginID string, action kongrpc.ExtensionSidebarAction) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: action.Label, Width: 1040, Height: 720, MinWidth: 420, MinHeight: 320,
		DisableFullScreen: true,
		StateKey:          "extension/" + pluginID + "/" + action.ID,
	}
}

func (a *app) extensionActionRegistered(pluginID string, action kongrpc.ExtensionSidebarAction) bool {
	ext, ok := a.installedExtensionByID(pluginID)
	return ok && ext.Record.Enabled && ext.Manifest != nil && ext.Manifest.UI != nil &&
		slices.Contains(ext.Manifest.UI.SidebarActions, action)
}

func (a *app) openExtensionActionWindow(pluginID string, action kongrpc.ExtensionSidebarAction) {
	if !a.canOpenInLocalHostShell(localServerID) || !a.extensionActionRegistered(pluginID, action) {
		return
	}
	key := extensionActionWindowKey{pluginID, action.ID}
	if s := a.subsystems.extUI.actionWindows[key]; s != nil {
		if w := s.BrowserWindow; w != nil && !w.IsDestroyed() {
			if w.IsMinimized() {
				w.Restore()
			}
			w.Show()
			w.Focus()
		}
		return
	}
	preview := &extensionArtifactPreview{
		serverID: localServerID,
		card:     agentproto.ArtifactCardMeta{PluginID: pluginID, Title: action.Label},
	}
	s := &rightPanelSurface{Kind: rpKindBrowser, Title: action.Label, SidebarAction: &action, ExtensionPreview: preview}
	if a.subsystems.extUI.actionWindows == nil {
		a.subsystems.extUI.actionWindows = make(map[extensionActionWindowKey]*rightPanelSurface)
	}
	a.subsystems.extUI.actionWindows[key] = s
	if a.winLifecycle.runtimeReady {
		opts := extensionActionWindowOptions(pluginID, action)
		opts.Content = ui.View(func(c *ui.Context) {
			t := c.Theme()
			p := a.themePalette(t.Dark, kit.Colors(t.Dark))
			ui.Column(c).Fill().Background(p.Canvas).Children(func() {
				a.renderExtensionPage(c, t, p, a.tx(c), s, false)
			})
		})
		w := mygo.NewWindow(opts)
		s.BrowserWindow = w
		a.syncWindowFullScreenSpace(w)
		w.OnClosed(func() { a.removeExtensionActionWindow(key, s) })
		w.Show()
		w.Focus()
	}
	a.loadExtensionArtifactPreview(preview, s)
}

func (a *app) removeExtensionActionWindow(key extensionActionWindowKey, s *rightPanelSurface) {
	if a.subsystems.extUI.actionWindows[key] == s {
		delete(a.subsystems.extUI.actionWindows, key)
		a.destroyRightPanelSurfaceResources("", s)
	}
}

// syncExtensionActionFullScreenSpaces keeps every open extension action
// window windowed on the main window's full-screen Space, and returns them to
// their own Space when it leaves full screen.
func (a *app) syncExtensionActionFullScreenSpaces() {
	for _, s := range a.subsystems.extUI.actionWindows {
		if s != nil {
			a.syncWindowFullScreenSpace(s.BrowserWindow)
		}
	}
}

func (a *app) reconcileExtensionActionWindows() {
	for key, s := range a.subsystems.extUI.actionWindows {
		if a.extensionActionRegistered(key.pluginID, *s.SidebarAction) {
			continue
		}
		a.removeExtensionActionWindow(key, s)
		if w := s.BrowserWindow; w != nil && !w.IsDestroyed() {
			w.Close()
		}
	}
}

func (a *app) invalidateExtensionSurface(s *rightPanelSurface) {
	if s != nil && s.BrowserWindow != nil {
		if !s.BrowserWindow.IsDestroyed() {
			s.BrowserWindow.Invalidate()
		}
		return
	}
	a.invalidateAllWindows()
}
