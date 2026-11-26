package main

import (
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

type extensionActionWindowKey struct {
	pluginID, actionID string
}

func (a *app) extensionActionRegistered(pluginID string, action kongd.ExtensionSidebarAction) bool {
	ext, ok := a.installedExtensionByID(pluginID)
	return ok && ext.Record.Enabled && ext.Manifest != nil && ext.Manifest.UI != nil &&
		slices.Contains(ext.Manifest.UI.SidebarActions, action)
}

func (a *app) openExtensionActionWindow(pluginID string, action kongd.ExtensionSidebarAction) {
	if !a.canOpenInLocalHostShell(localServerID) || !a.extensionActionRegistered(pluginID, action) {
		return
	}
	key := extensionActionWindowKey{pluginID, action.ID}
	if s := a.extUI.actionWindows[key]; s != nil {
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
		card:     agentsvc.ArtifactCardMeta{PluginID: pluginID, Title: action.Label},
	}
	s := &rightPanelSurface{Kind: rpKindBrowser, Title: action.Label, SidebarAction: &action, ExtensionPreview: preview}
	if a.extUI.actionWindows == nil {
		a.extUI.actionWindows = make(map[extensionActionWindowKey]*rightPanelSurface)
	}
	a.extUI.actionWindows[key] = s
	if a.runtimeReady {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title: action.Label, Width: 1040, Height: 720, MinWidth: 420, MinHeight: 320,
			StateKey: "extension/" + pluginID + "/" + action.ID,
			Content: ui.View(func(c *ui.Context) {
				t := c.Theme()
				p := a.themePalette(t.Dark, uiColors(t.Dark))
				ui.Column(c).Fill().Background(p.Canvas).Children(func() {
					a.renderExtensionPage(c, t, p, a.tx(c), s, false)
				})
			}),
		})
		s.BrowserWindow = w
		w.OnClosed(func() { a.removeExtensionActionWindow(key, s) })
		w.Show()
		w.Focus()
	}
	a.loadExtensionArtifactPreview(preview, s)
}

func (a *app) removeExtensionActionWindow(key extensionActionWindowKey, s *rightPanelSurface) {
	if a.extUI.actionWindows[key] == s {
		delete(a.extUI.actionWindows, key)
		a.destroyRightPanelSurfaceResources("", s)
	}
}

func (a *app) reconcileExtensionActionWindows() {
	for key, s := range a.extUI.actionWindows {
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
