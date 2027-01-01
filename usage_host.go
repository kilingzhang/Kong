package main

import (
	"context"
	"slices"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type usageHost struct {
	a *app
}

func (h *usageHost) UsagePrefs() *prefs.UsagePreferences { return &h.a.prefs.Usage }
func (h *usageHost) PreferencesChanged()                 { h.a.preferencesChanged() }
func (h *usageHost) Material() int                       { return h.a.material }
func (h *usageHost) PopoverSurface(t *ui.Theme, p kit.Palette) (bg, border s.Color) {
	specs := h.a.agentSurfaces(t, p)
	return specs.PopoverBg, specs.PopoverBorder
}
func (h *usageHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *usageHost) EmbeddedVisible() bool {
	ws := h.a.wsCtrl()
	return ws.UsesPhoneSessionRoot() && ws.NavA.PhoneOnSessionList && ws.PhoneShell.Tab == kit.PhoneTabUsage
}
func (h *usageHost) ActivateEmbeddedHost() bool {
	if h == nil || h.a == nil {
		return false
	}
	ws := h.a.wsCtrl()
	if !ws.UsesPhoneSessionRoot() || !ws.NavA.PhoneOnSessionList {
		return false
	}
	ws.PhoneShell.Tab = kit.PhoneTabUsage
	ws.PhoneShell.ActiveModal = kit.PhoneModalNone
	return true
}
func (h *usageHost) Viewport() kit.ViewportProfile { return h.a.viewport }
func (h *usageHost) Tx() locales.Messages          { return h.a.tx() }
func (h *usageHost) FormatAppError(_ locales.Messages, err error) string {
	return h.a.gwMgr().FormatAppError(err)
}
func (h *usageHost) PaletteOpen() bool { return h.a.chatCtrl().State.PaletteNav.PaletteOpen }

func (h *usageHost) CloseCompactSidebar() { h.a.wsCtrl().NavA.CompactSidebarOpen = false }
func (h *usageHost) ShowMainWindow() {
	if h.a.winLifecycle.runtimeReady && h.a.win != nil && !h.a.win.IsDestroyed() {
		h.a.win.Show()
		h.a.win.Focus()
	}
}
func (h *usageHost) MobileToggleAppearance() { h.a.toggleAppearance() }
func (h *usageHost) OpenSettings() {
	h.a.openSettings()
}
func (h *usageHost) AnySessionRunning() bool {
	return h.a.sidebarUI().AnySessionRunning()
}
func (h *usageHost) OpenInternalBrowserURL(serverID, rawURL string) {
	if h.a.openInternalBrowserURL("", serverID, rawURL) && h.a.wsCtrl().IsDesktopPlatform() {
		h.ShowMainWindow()
	}
}
func (h *usageHost) InvalidateAllWindows()         { h.a.invalidateAllWindows() }
func (h *usageHost) MarkVisibleActiveSessionRead() { h.a.chatCtrl().MarkVisibleActiveSessionRead() }

func (h *usageHost) AllHostIDs() []string {
	ids := []string{localServerID}
	for _, rm := range h.a.gwMgr().RemoteHostsSnapshot() {
		if rm.Disabled {
			continue
		}
		sid := normalizeServerID(rm.ID)
		if sid != localServerID && !slices.Contains(ids, sid) {
			ids = append(ids, sid)
		}
	}
	return ids
}

func (h *usageHost) HostReady(serverID string) (connected, connecting bool, errMsg string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if gw := h.a.gateway(); gw != nil && gw.Connected() {
			return true, false, ""
		}
		if h.a.server.Connected {
			return true, false, ""
		}
		return false, h.a.server.Connecting, h.a.server.LastErr
	}
	st, ok := h.a.gwMgr().RemoteConnSnapshot(sid)
	if !ok {
		return false, false, ""
	}
	return st.Connected, st.Connecting, st.LastErr
}

func (h *usageHost) ServerLabel(serverID string) string {
	return h.a.gwMgr().ServerLabel(serverID)
}

func (h *usageHost) CallUsageRPC(ctx context.Context, hostID, method string, params, out any) error {
	if h.a.gwMgr().HasControlBackendFor(hostID) {
		err := h.a.gwMgr().CallServerNode(ctx, hostID, method, params, out)
		return err
	}
	return hostNotConnectedError{ServerID: hostID}
}

func (h *usageHost) RunAsync(fn func()) {
	if h.a.winLifecycle.runtimeReady {
		go fn()
		return
	}
	fn()
}
func (h *usageHost) RunRPC(fn func()) { h.a.gwMgr().RunAgentRPC(fn) }

func (h *usageHost) PublishUI(fn func()) {
	if h.a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}
