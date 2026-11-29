package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	"kong/locales"
)

type extHost struct {
	a *app
}

func (h *extHost) PostUIUpdate(fn func()) {
	if h.a == nil || fn == nil {
		return
	}
	if h.a.subsystems.extDispatchMain != nil {
		h.a.subsystems.extDispatchMain(fn)
		return
	}
	h.a.postHubUIUpdate(fn)
}

func (h *extHost) RunServerMain(fn func())  { h.a.runServerMain(fn) }
func (h *extHost) InvalidateAllWindows()    { h.a.invalidateAllWindows() }
func (h *extHost) RuntimeReady() bool       { return h.a.winLifecycle.runtimeReady }
func (h *extHost) IsDesktopPlatform() bool  { return h.a.isDesktopPlatform() }
func (h *extHost) UseTouchUI(c *ui.Context) bool {
	return h.a.useTouchUI(c)
}
func (h *extHost) MotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}
func (h *extHost) WindowMinimizedOrBackgrounded() bool {
	return h.a.winLifecycle.windowMinimized || h.a.backgrounded
}
func (h *extHost) Messages() locales.Messages { return h.a.msg() }
func (h *extHost) MessagesForContext(c *ui.Context) locales.Messages {
	return h.a.tx(c)
}
func (h *extHost) CurrentLocale() string { return h.a.currentLocale() }
func (h *extHost) ThemePalette(dark bool, cs kit.Palette) kit.Palette {
	return h.a.themePalette(dark, cs)
}
func (h *extHost) SidebarChromeIconTone(t *ui.Theme, p kit.Palette, active bool) ui.Color {
	return h.a.sidebarChromeIconTone(t, p, active)
}
func (h *extHost) TouchHapticSelection(c *ui.Context) { h.a.touchHapticSelection(c) }
func (h *extHost) DismissCompactSidebar()            { h.a.compactNavA.compactSidebarOpen = false }
func (h *extHost) QueueErrorToast(title, body string) {
	h.a.shell().QueueToast("error", title, body)
}

func (h *extHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.canOpenInLocalHostShell(serverID)
}
func (h *extHost) SyncWindowFullScreenSpace(w *mygo.Window) {
	h.a.syncWindowFullScreenSpace(w)
}
func (h *extHost) BlockInfo(blockID string) (exists bool, sessionID, workspaceServerID string) {
	blk := h.a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return false, "", ""
	}
	return true, blk.SessionID, h.a.blockWorkspaceServerID(blk)
}
func (h *extHost) BlockEffectiveProjectRoot(blockID string) string {
	blk := h.a.ensureLayout().Blocks[blockID]
	if blk == nil {
		return ""
	}
	_, root, _, _ := h.a.agentBlockEffectiveServerAndRoot(blk)
	return root
}
func (h *extHost) BlockVisibleForInlineArtideck(blockID string) bool {
	if h.a.usesPhoneSessionRoot() && h.a.compactNavA.phoneOnSessionList {
		return false
	}
	win := h.a.ensureLayout().activeWindow()
	if win == nil {
		return false
	}
	for _, layer := range win.Layers {
		if layer.Minimized || !splitNodeContainsBlock(layer.Layout, blockID) {
			continue
		}
		if win.ZoomedBlockID != "" && splitNodeContainsBlock(layer.Layout, win.ZoomedBlockID) {
			return win.ZoomedBlockID == blockID
		}
		return !h.a.compactNavA.phoneWorkspace || layer.Kind != layerKindTiled || win.FocusedBlockID == blockID ||
			!splitNodeContainsBlock(layer.Layout, win.FocusedBlockID)
	}
	return false
}
func (h *extHost) RightPanelOwningSubBlock(blockID string) (string, bool) {
	parent := h.a.rightPanelOwningSubBlock(blockID)
	if parent == "" {
		return "", false
	}
	rp := h.a.paneMaps.rightPanels[parent]
	if rp == nil {
		return parent, false
	}
	for _, surf := range rp.surfaces {
		if surf.ID == rp.activeSurfaceID && surf.SubBlockID == blockID {
			return parent, true
		}
	}
	return parent, false
}
func (h *extHost) ChatViewportInfo(blockID string) (availH float32, dockedComposer bool, composerH float32) {
	dockedComposer = h.a.viewport.DockedComposer
	pv := h.a.agent.panes[blockID]
	if pv == nil {
		return 0, dockedComposer, 0
	}
	if pv.mdLayout.chatViewportBounds.H > 0 {
		availH = pv.mdLayout.chatViewportBounds.H
	} else if pv.scrollAnchor.lastViewportH > 0 {
		availH = pv.scrollAnchor.lastViewportH
	}
	return availH, dockedComposer, pv.composerH
}
func (h *extHost) UnpinChatBottom(blockID string) {
	if pv := h.a.agent.panes[blockID]; pv != nil {
		pv.creating.pinnedBottom = false
	}
}

func (h *extHost) SessionLatestArtideckCard(sessionID string) *agentproto.ArtifactCardMeta {
	if sv := h.a.agent.sessions[sessionID]; sv != nil && sv.latestArtideckReview != nil {
		return sv.latestArtideckReview.ArtifactCard
	}
	return nil
}
func (h *extHost) SessionHasArtideckReviews(sessionID string) bool {
	sv := h.a.agent.sessions[sessionID]
	return sv != nil && len(sv.artideckReviewItems) > 0
}
func (h *extHost) SessionArtideckReviewCard(sessionID, kind, slug string) *agentproto.ArtifactCardMeta {
	sv := h.a.agent.sessions[sessionID]
	if sv == nil {
		return nil
	}
	if item := sv.artideckReviewItem(kind, slug); item != nil {
		return item.ArtifactCard
	}
	return nil
}

func (h *extHost) RightPanelPages() []*extensionsui.PageSurface {
	var pages []*extensionsui.PageSurface
	for _, rp := range h.a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		for _, s := range rp.surfaces {
			if s != nil && s.Page != nil {
				pages = append(pages, s.Page)
			}
		}
	}
	return pages
}
func (h *extHost) OpenRightPanelBrowserPage(anchorBlockID string, page *extensionsui.PageSurface) string {
	return h.a.openRightPanelBrowserSurface(anchorBlockID, page)
}
func (h *extHost) OpenRightPanelSurfaceWithPreview(anchorBlockID, url string, preview *extensionsui.ArtifactPreview) string {
	return h.a.openRightPanelSurfaceWithPreview(anchorBlockID, rpKindBrowser, url, preview)
}
func (h *extHost) CloseRightPanelPage(rightPanelID string, page *extensionsui.PageSurface) {
	rp := h.a.paneMaps.rightPanels[rightPanelID]
	if rp == nil || page == nil {
		return
	}
	for _, s := range rp.surfaces {
		if s != nil && s.Page == page {
			h.a.closeRightPanelSurface(rightPanelID, rp, s.ID)
			return
		}
	}
}
func (h *extHost) CloseExtensionRightPanelTabs(pluginID string) {
	if h.a == nil || h.a.layout == nil || len(h.a.paneMaps.rightPanels) == 0 {
		return
	}
	for rpID, rp := range h.a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		var closing []string
		for _, s := range rp.surfaces {
			if s.Kind == rpKindBrowser && s.RelPath == "ext:"+pluginID &&
				(s.Page == nil || s.Page.ExtensionPreview == nil || s.Page.ExtensionPreview.ServerID == localServerID) {
				closing = append(closing, s.ID)
			}
		}
		for _, sid := range closing {
			h.a.closeRightPanelSurface(rpID, rp, sid)
		}
	}
}
func (h *extHost) NavigateBrowserPage(page *extensionsui.PageSurface, rawURL string) {
	h.a.navigateRightPanelBrowser(page, rawURL)
}
func (h *extHost) ReloadBrowserPage(page *extensionsui.PageSurface) {
	h.a.reloadRightPanelBrowser(page)
}
func (h *extHost) DestroyPageResources(page *extensionsui.PageSurface) {
	h.a.destroyRightPanelPageResources(page)
}

func (h *extHost) HasControlBackendFor(serverID string) bool {
	return h.a.hasControlBackendFor(serverID)
}
func (h *extHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	return h.a.callServerNode(ctx, serverID, method, params, out)
}
func (h *extHost) HasGateway() bool { return h.a.gateway() != nil }
func (h *extHost) CallGatewayLocal(ctx context.Context, method string, params, out any) (uint64, error) {
	gw := h.a.gateway()
	if gw == nil {
		return 0, fmt.Errorf("gateway offline")
	}
	return gw.CallNode(ctx, "", method, params, out)
}
func (h *extHost) EnsureExtURL(serverID string, req kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput) (string, error) {
	return h.a.nodeBridge.EnsureExtURL(h.a.activeKongdClient, h.a.targetNodeID(serverID), req, ticket)
}
func (h *extHost) SetBridgeLocale(locale string) { h.a.nodeBridge.SetLocale(locale) }
func (h *extHost) CloseExtServerPlugin(serverID, pluginID string) {
	h.a.nodeBridge.CloseExtServerPlugin(serverID, pluginID)
}
func (h *extHost) CloseExtOrigin(origin string) { h.a.nodeBridge.CloseExtOrigin(origin) }
func (h *extHost) InvalidateAgentSkillsForServer(serverID string) {
	h.a.invalidateAgentSkillsForServer(serverID)
}
func (h *extHost) SetServerPlugins(plugins []kongproto.PluginInfo) {
	h.a.server.plugins = plugins
}

func (h *extHost) SettingsMutationServerIDs() []string { return h.a.settingsMutationServerIDs() }
func (h *extHost) FanOutDeviceMutationTimeout(sids []string, timeout time.Duration, fn func(ctx context.Context, sid string) error) {
	h.a.fanOutDeviceMutationTimeout(sids, timeout, fn)
}
func (h *extHost) SetRemoteExtensionSetting(serverID, pluginID, key, value string) {
	st := h.a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	for i := range st.extCatalogState.extensions {
		if st.extCatalogState.extensions[i].Record.ID != pluginID {
			continue
		}
		if st.extCatalogState.extensions[i].Record.Settings == nil {
			st.extCatalogState.extensions[i].Record.Settings = make(map[string]string)
		}
		st.extCatalogState.extensions[i].Record.Settings[key] = value
	}
}
func (h *extHost) ClearRemoteExtensionError(serverID string) {
	if st := h.a.remoteDeviceSettings(serverID); st != nil {
		st.extCatalogState.extErrID = ""
		st.extCatalogState.extErrText = ""
	}
}
func (h *extHost) SetRemoteExtensionError(serverID, pluginID, errText string) {
	if st := h.a.remoteDeviceSettings(serverID); st != nil {
		st.extCatalogState.extErrID = pluginID
		st.extCatalogState.extErrText = errText
	}
}
func (h *extHost) ApplyRemoteExtensionCatalog(serverID string, extensions []kongrpc.ExtensionStatusInfo, catalog []kongrpc.OfficialCatalogEntry) {
	if st := h.a.remoteDeviceSettings(serverID); st != nil {
		st.extCatalogState.extensions = extensions
		if len(catalog) > 0 {
			st.extCatalogState.extCatalog = catalog
		}
		st.extCatalogState.extLoaded = true
	}
}

func syncRightPanelSurfacePageTitle(s *rightPanelSurface, page *extensionsui.PageSurface) {
	if s == nil || page == nil {
		return
	}
	if strings.TrimSpace(page.Title) != "" {
		s.Title = page.Title
	}
	if strings.TrimSpace(page.RelPath) != "" {
		s.RelPath = page.RelPath
	}
}
