package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	browserui "kong/internal/ui/browser"
	"kong/locales"
)

type browserHost struct {
	a *app
}

func (h *browserHost) PostUIUpdate(fn func()) { h.a.postHubUIUpdate(fn) }
func (h *browserHost) InvalidateAllWindows()  { h.a.invalidateAllWindows() }
func (h *browserHost) RuntimeReady() bool     { return h.a.winLifecycle.runtimeReady }
func (h *browserHost) IsDarkTheme() bool {
	if h.a.prefs.Interface.Scheme == 1 {
		return false
	}
	if h.a.prefs.Interface.Scheme == 2 {
		return true
	}
	if h.a.subsystems.themes.AppliedTheme != nil {
		return h.a.subsystems.themes.AppliedTheme.Dark
	}
	return false
}
func (h *browserHost) IsDesktopPlatform() bool       { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *browserHost) UseTouchUI(c *ui.Context) bool { return h.a.wsCtrl().UseTouchUI(c) }
func (h *browserHost) WindowMinimizedOrBackgrounded() bool {
	return h.a.winLifecycle.windowMinimized || h.a.backgrounded
}
func (h *browserHost) MessagesForContext(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *browserHost) BlockInfo(blockID string) (exists bool, sessionID, workspaceServerID string) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return false, "", ""
	}
	return true, blk.SessionID, h.a.blockWorkspaceServerID(blk)
}
func (h *browserHost) RightPanelPages() []*browserui.PageSurface {
	var pages []*browserui.PageSurface
	for _, rp := range h.a.wsCtrl().RightPanels {
		if rp == nil {
			continue
		}
		for _, s := range rp.Surfaces {
			if s != nil {
				if page := browserPage(s.Page); page != nil {
					pages = append(pages, page)
				}
			}
		}
	}
	return pages
}
func (h *browserHost) OpenRightPanelBrowserPage(anchorBlockID string, page *browserui.PageSurface) string {
	return h.a.wsCtrl().OpenRightPanelBrowserSurface(anchorBlockID, page)
}
func (h *browserHost) ShowRightPanelBrowserPage(anchorBlockID string, match func(*browserui.PageSurface) bool) bool {
	return h.a.wsCtrl().ShowBrowserTab(anchorBlockID, func(v any) bool {
		page := browserPage(v)
		return page != nil && match(page)
	})
}
func (h *browserHost) MainWindow() *mygo.Window   { return h.a.win }
func (h *browserHost) HasActiveKongdClient() bool { return h.a.activeKongdClient() != nil }
func (h *browserHost) TargetNodeID(serverID string) string {
	return h.a.gwMgr().TargetNodeID(serverID)
}
func (h *browserHost) EnsureLoopbackPortURL(nodeID string, port int, subpath string) (string, error) {
	return h.a.nodeBridge.EnsureLoopbackPortURL(h.a.activeKongdClient, nodeID, port, subpath)
}
func (h *browserHost) CloseLoopbackPort(nodeID string, port int) {
	h.a.nodeBridge.CloseLoopbackPort(nodeID, port)
}

// browserPage unwraps the opaque page a right-panel surface holds.
func browserPage(v any) *browserui.PageSurface {
	page, _ := v.(*browserui.PageSurface)
	return page
}

func (a *app) openInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	if a == nil {
		return false
	}
	return a.subsystems.browser.Open(anchorBlockID, serverID, rawURL)
}
