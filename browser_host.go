package main

import (
	"errors"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/nodebridge"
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
	return true, blk.SessionID, h.a.chatCtrl().FilesServerID(blockID)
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

// RemoteComputer routes the web views of sessions on other computers through
// them, where this one's web engine can (macOS 14 and later).
func (h *browserHost) RemoteComputer(serverID string) (nodeID, label string, ok bool) {
	gw := h.a.gwMgr()
	if !h.IsDesktopPlatform() || !h.RuntimeReady() || gw.IsSameLocalHost(serverID) || !h.a.canRouteWebViews() {
		return "", "", false
	}
	nodeID = gw.TargetNodeID(serverID)
	if g := gw.Gateway(); nodeID == "" && g != nil {
		nodeID = g.HostID()
	}
	return nodeID, gw.ServerLabel(serverID), true
}

func (a *app) canRouteWebViews() bool {
	if a.subsystems.webRoutes == nil {
		ok := runtime.GOOS == "darwin" && mygo.NewEphemeralSession().SetProxy(nil) == nil
		a.subsystems.webRoutes = &ok
	}
	return *a.subsystems.webRoutes
}

func (h *browserHost) OpenRouteTunnel(nodeID string) (browserui.RouteTunnel, error) {
	route, err := nodebridge.NewRoute(h.a.activeKongdClient, nodeID)
	if err != nil {
		return nil, err
	}
	return route, nil
}

func (h *browserHost) RouteEngine() browserui.RouteEngine { return browserui.WebEngineRoutes{} }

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

// navigateFocusedBrowserHistory moves the history of the browser tab in the
// focused Right Panel, and reports whether a browser tab consumed the command.
func (a *app) navigateFocusedBrowserHistory(delta int) bool {
	if a == nil {
		return false
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindRightPanel {
		return false
	}
	page := browserPage(a.wsCtrl().ActiveRightPanelBrowserPage(blk))
	if page == nil {
		return false
	}
	if delta < 0 {
		a.subsystems.browser.GoBack(page)
	} else {
		a.subsystems.browser.GoForward(page)
	}
	return true
}

func (h *browserHost) RecordDiag(category, event string, fields map[string]any) {
	h.a.shell().RecordDiag(category, event, fields)
}

func (h *browserHost) RemotePages() *browserui.RemotePageManager {
	if !h.RuntimeReady() {
		return nil
	}
	if h.a.subsystems.remotePages == nil {
		h.a.subsystems.remotePages = browserui.NewRemotePageManager(&remotePageHost{a: h.a})
	}
	return h.a.subsystems.remotePages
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
