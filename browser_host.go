package main

import (
	"errors"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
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

// RemotePages streams pages from the Mac a session runs on. Only Macs and PCs
// do: a phone's screen is narrower than the smallest page a Mac can open.
func (h *browserHost) RemotePages() *browserui.RemotePageManager {
	if !h.IsDesktopPlatform() {
		return nil
	}
	if h.a.subsystems.remotePages == nil {
		h.a.subsystems.remotePages = browserui.NewRemotePageManager(&remotePageHost{a: h.a})
	}
	return h.a.subsystems.remotePages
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

// hostBrowserPage runs a paired device's browserhost request on the pages
// this Mac opens for it to stream. Only the macOS desktop app hosts pages.
func (a *app) hostBrowserPage(req kongproto.BrowserHostRequest) (kongproto.BrowserHostPageState, error) {
	if runtime.GOOS != "darwin" || !a.wsCtrl().IsDesktopPlatform() {
		return kongproto.BrowserHostPageState{}, errors.New("this device cannot open pages for other devices")
	}
	if a.subsystems.pageHost == nil {
		host := browserui.NewPageHost(browserui.MygoPageHostEnv{Post: a.postHubUIUpdate})
		a.subsystems.pageHost = host
		mygo.Screen.OnDisplaysChanged(func() { a.postHubUIUpdate(host.DisplaysChanged) })
	}
	return a.subsystems.pageHost.Handle(req)
}
