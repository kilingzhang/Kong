package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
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

func (h *extHost) RunServerMain(fn func()) { h.a.gwMgr().RunServerMain(fn) }
func (h *extHost) InvalidateAllWindows()   { h.a.invalidateAllWindows() }
func (h *extHost) RuntimeReady() bool { return h.a.winLifecycle.runtimeReady }
func (h *extHost) IsDarkTheme() bool {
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
func (h *extHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *extHost) UseTouchUI(c *ui.Context) bool {
	return h.a.wsCtrl().UseTouchUI(c)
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
	return kit.SidebarChromeIconTone(h.a.material, t, p, active)
}
func (h *extHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *extHost) DismissCompactSidebar()             { h.a.wsCtrl().NavA.CompactSidebarOpen = false }
func (h *extHost) QueueErrorToast(title, body string) {
	h.a.shell().QueueToast("error", title, body)
}
func (h *extHost) ShowMainWindow() {
	if h.a != nil && h.a.win != nil && !h.a.win.IsDestroyed() {
		h.a.win.Show()
		h.a.win.Focus()
	}
}
func (h *extHost) OpenExternalURL(rawURL string) {
	if h.a.winLifecycle.runtimeReady && rawURL != "" {
		go func() { _ = mygo.Shell.OpenExternal(rawURL) }()
	}
}

func (a *app) openInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	if a == nil {
		return false
	}
	return a.subsystems.extUI.OpenInternalURL(anchorBlockID, serverID, rawURL)
}

func (h *extHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
}
func (h *extHost) SyncWindowFullScreenSpace(w *mygo.Window) {
	h.a.syncWindowFullScreenSpace(w)
}
func (h *extHost) BlockInfo(blockID string) (exists bool, sessionID, workspaceServerID string) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return false, "", ""
	}
	return true, blk.SessionID, h.a.blockWorkspaceServerID(blk)
}
func (h *extHost) BlockEffectiveProjectRoot(blockID string) string {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil {
		return ""
	}
	_, root, _, _ := h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
	return root
}
func (h *extHost) BlockVisibleForInlineArtideck(blockID string) bool {
	if h.a.wsCtrl().UsesPhoneSessionRoot() && h.a.wsCtrl().NavA.PhoneOnSessionList {
		return false
	}
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil {
		return false
	}
	for _, layer := range win.Layers {
		if layer.Minimized || !kit.SplitNodeContainsBlock(layer.Layout, blockID) {
			continue
		}
		if win.ZoomedBlockID != "" && kit.SplitNodeContainsBlock(layer.Layout, win.ZoomedBlockID) {
			return win.ZoomedBlockID == blockID
		}
		return !h.a.wsCtrl().NavA.PhoneWorkspace || layer.Kind != layerKindTiled || win.FocusedBlockID == blockID ||
			!kit.SplitNodeContainsBlock(layer.Layout, win.FocusedBlockID)
	}
	return false
}
func (h *extHost) RightPanelOwningSubBlock(blockID string) (string, bool) {
	parent := h.a.wsCtrl().RightPanelOwningSubBlock(blockID)
	if parent == "" {
		return "", false
	}
	rp := h.a.wsCtrl().RightPanels[parent]
	if rp == nil {
		return parent, false
	}
	for _, surf := range rp.Surfaces {
		if surf.ID == rp.ActiveSurfaceID && surf.SubBlockID == blockID {
			return parent, true
		}
	}
	return parent, false
}
func (h *extHost) ChatViewportInfo(blockID string) (availH float32, dockedComposer bool, composerH float32) {
	dockedComposer = h.a.viewport.DockedComposer
	pv := h.a.chatCtrl().State.Panes[blockID]
	if pv == nil {
		return 0, dockedComposer, 0
	}
	if pv.MdLayout.ChatViewportBounds.H > 0 {
		availH = pv.MdLayout.ChatViewportBounds.H
	} else if pv.ScrollAnchor.LastViewportH > 0 {
		availH = pv.ScrollAnchor.LastViewportH
	}
	return availH, dockedComposer, pv.ComposerH
}
func (h *extHost) UnpinChatBottom(blockID string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.Creating.PinnedBottom = false
	}
}

func (h *extHost) SessionLatestArtideckCard(sessionID string) *agentproto.ArtifactCardMeta {
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil && sv.LatestArtideckReview != nil {
		return sv.LatestArtideckReview.ArtifactCard
	}
	return nil
}
func (h *extHost) SessionHasArtideckReviews(sessionID string) bool {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	return sv != nil && len(sv.ArtideckReviewItems) > 0
}
func (h *extHost) SessionArtideckReviewCard(sessionID, kind, slug string) *agentproto.ArtifactCardMeta {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return nil
	}
	if item := sv.ArtideckReviewItem(kind, slug); item != nil {
		return item.ArtifactCard
	}
	return nil
}

func (h *extHost) RightPanelPages() []*extensionsui.PageSurface {
	var pages []*extensionsui.PageSurface
	for _, rp := range h.a.wsCtrl().RightPanels {
		if rp == nil {
			continue
		}
		for _, s := range rp.Surfaces {
			if s != nil {
				if page, _ := s.Page.(*extensionsui.PageSurface); page != nil {
					pages = append(pages, page)
				}
			}
		}
	}
	return pages
}
func (h *extHost) OpenRightPanelBrowserPage(anchorBlockID string, page *extensionsui.PageSurface) string {
	return h.a.wsCtrl().OpenRightPanelBrowserSurface(anchorBlockID, page)
}
func (h *extHost) OpenRightPanelSurfaceWithPreview(anchorBlockID, url string, preview *extensionsui.ArtifactPreview) string {
	return h.a.wsCtrl().OpenRightPanelSurfaceWithPreview(anchorBlockID, rpKindBrowser, url, preview)
}
func (h *extHost) CloseRightPanelPage(rightPanelID string, page *extensionsui.PageSurface) {
	rp := h.a.wsCtrl().RightPanels[rightPanelID]
	if rp == nil || page == nil {
		return
	}
	for _, s := range rp.Surfaces {
		if s != nil {
			if sp, _ := s.Page.(*extensionsui.PageSurface); sp == page {
				h.a.wsCtrl().CloseRightPanelSurface(rightPanelID, rp, s.ID)
				return
			}
		}
	}
}
func (h *extHost) CloseExtensionRightPanelTabs(pluginID string) {
	if h.a == nil || h.a.layout == nil || len(h.a.wsCtrl().RightPanels) == 0 {
		return
	}
	for rpID, rp := range h.a.wsCtrl().RightPanels {
		if rp == nil {
			continue
		}
		var closing []string
		for _, s := range rp.Surfaces {
			if s.Kind == rpKindBrowser && s.RelPath == "ext:"+pluginID {
				page, _ := s.Page.(*extensionsui.PageSurface)
				if page == nil || page.ExtensionPreview == nil || page.ExtensionPreview.ServerID == localServerID {
					closing = append(closing, s.ID)
				}
			}
		}
		for _, sid := range closing {
			h.a.wsCtrl().CloseRightPanelSurface(rpID, rp, sid)
		}
	}
}
func (h *extHost) NavigateBrowserPage(page *extensionsui.PageSurface, rawURL string) {
	h.a.subsystems.extUI.NavigateRightPanelBrowser(page, rawURL)
}
func (h *extHost) ReloadBrowserPage(page *extensionsui.PageSurface) {
	h.a.subsystems.extUI.ReloadRightPanelBrowser(page)
}
func (h *extHost) DestroyPageResources(page *extensionsui.PageSurface) {
	h.a.subsystems.extUI.DestroyRightPanelPageResources(page)
}

func (h *extHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *extHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}
func (h *extHost) CaptureServerNodeCall(serverID string) func(context.Context, string, any, any) (uint64, error) {
	gw := h.a.gwMgr()
	// Bind the call to this connection before the mobile ingress alias can change.
	if cli := gw.Gateway(); cli != nil {
		nodeID := gw.TargetNodeID(serverID)
		return func(ctx context.Context, method string, params, out any) (uint64, error) {
			return cli.CallNode(ctx, nodeID, method, params, out)
		}
	}
	if cli := gw.ServerClientFor(serverID); cli != nil {
		return cli.Call
	}
	return nil
}
func (h *extHost) ExtensionCatalogForServer(serverID string) ([]kongrpc.ExtensionStatusInfo, bool) {
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		return nil, false
	}
	if h.a.gwMgr().TargetNodeID(sid) == "" {
		snap := h.a.subsystems.extUI.CatalogSnapshot()
		return snap.Installed, snap.Loaded
	}
	if st := h.a.settingsCtrl().RemoteDevices[sid]; st != nil {
		return st.ExtCatalogState.Extensions, st.ExtCatalogState.ExtLoaded
	}
	return nil, false
}
func (h *extHost) HasGateway() bool { return h.a.gateway() != nil }
func (h *extHost) CallGatewayLocal(ctx context.Context, method string, params, out any) (uint64, error) {
	gw := h.a.gateway()
	if gw == nil {
		return 0, fmt.Errorf("gateway offline")
	}
	return gw.CallNode(ctx, "", method, params, out)
}
func (h *extHost) MainWindow() *mygo.Window   { return h.a.win }
func (h *extHost) HasActiveKongdClient() bool { return h.a.activeKongdClient() != nil }
func (h *extHost) TargetNodeID(serverID string) string {
	return h.a.gwMgr().TargetNodeID(serverID)
}
func (h *extHost) EnsureLoopbackPortURL(nodeID string, port int, subpath string) (string, error) {
	return h.a.nodeBridge.EnsureLoopbackPortURL(h.a.activeKongdClient, nodeID, port, subpath)
}
func (h *extHost) CloseLoopbackPort(nodeID string, port int) {
	h.a.nodeBridge.CloseLoopbackPort(nodeID, port)
}
func (h *extHost) EnsureExtURL(serverID string, req kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput) (string, error) {
	return h.a.nodeBridge.EnsureExtURL(h.a.activeKongdClient, h.a.gwMgr().TargetNodeID(serverID), req, ticket)
}
func (h *extHost) SetBridgeLocale(locale string) { h.a.nodeBridge.SetLocale(locale) }
func (h *extHost) CloseExtServerPlugin(serverID, pluginID string) {
	h.a.nodeBridge.CloseExtServerPlugin(serverID, pluginID)
}
func (h *extHost) CloseExtOrigin(origin string) {
	serverID, pluginID, ticket := h.a.nodeBridge.CloseExtOrigin(origin)
	if ticket == "" || pluginID == "" {
		return
	}
	call := h.CaptureServerNodeCall(serverID)
	if call == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = call(ctx, "plugin.revoke_view_ticket", kongrpc.PluginRevokeViewTicketInput{
			PluginID: pluginID,
			Ticket:   ticket,
		}, nil)
	}()
}
func (h *extHost) InvalidateAgentSkillsForServer(serverID string) {
	h.a.chatCtrl().InvalidateAgentSkillsForServer(serverID)
}
func (h *extHost) SetServerPlugins(plugins []kongproto.PluginInfo) {
	h.a.server.Plugins = plugins
}

func (h *extHost) SettingsMutationServerIDs() []string { return h.a.settingsCtrl().SettingsMutationServerIDs() }
func (h *extHost) FanOutDeviceMutationTimeout(sids []string, timeout time.Duration, fn func(ctx context.Context, sid string) error) {
	h.a.settingsCtrl().FanOutDeviceMutationTimeout(sids, timeout, fn)
}
func (h *extHost) SetRemoteExtensionSetting(serverID, pluginID, key, value string) {
	st := h.a.settingsCtrl().RemoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	for i := range st.ExtCatalogState.Extensions {
		if st.ExtCatalogState.Extensions[i].Record.ID != pluginID {
			continue
		}
		if st.ExtCatalogState.Extensions[i].Record.Settings == nil {
			st.ExtCatalogState.Extensions[i].Record.Settings = make(map[string]string)
		}
		st.ExtCatalogState.Extensions[i].Record.Settings[key] = value
	}
}
func (h *extHost) ClearRemoteExtensionError(serverID string) {
	if st := h.a.settingsCtrl().RemoteDeviceSettings(serverID); st != nil {
		st.ExtCatalogState.ExtErrID = ""
		st.ExtCatalogState.ExtErrText = ""
	}
}
func (h *extHost) SetRemoteExtensionError(serverID, pluginID, errText string) {
	if st := h.a.settingsCtrl().RemoteDeviceSettings(serverID); st != nil {
		st.ExtCatalogState.ExtErrID = pluginID
		st.ExtCatalogState.ExtErrText = errText
	}
}
func (h *extHost) ApplyRemoteExtensionCatalog(serverID string, extensions []kongrpc.ExtensionStatusInfo, catalog []kongrpc.OfficialCatalogEntry) {
	if st := h.a.settingsCtrl().RemoteDeviceSettings(serverID); st != nil {
		st.ExtCatalogState.Extensions = extensions
		if len(catalog) > 0 {
			st.ExtCatalogState.ExtCatalog = catalog
		}
		st.ExtCatalogState.ExtLoaded = true
	}
}

func (a *app) translation() *translationui.Controller {
	if a != nil && a.subsystems.translation == nil {
		a.subsystems.translation = translationui.NewController(&translationHost{a: a})
	}
	if a == nil {
		return translationui.NewController(nil)
	}
	return a.subsystems.translation
}

func (a *app) recordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string) {
	if a == nil || blockID == "" {
		return
	}
	pv := a.chatCtrl().State.EnsurePaneView(blockID)
	pv.TransUI.Err = strings.TrimSpace(errMsg)
	pv.TransUI.FailedDraft = prompt
	pv.TransUI.FailedSteer = steerNow
}

func (a *app) recordFollowUpSendError(sv *chat.SessionView, blockID, prompt string, steerNow bool, err error) {
	if msg, isTransErr := translationui.SendErrorMessage(err); isTransErr {
		if sv != nil {
			sv.ClearTurnError()
			sv.ContentSeq++
		}
		a.recordComposerTranslationSendFailure(blockID, prompt, steerNow, msg)
		return
	}
	if sv != nil {
		sv.SetTurnError(a.gwMgr().FormatAppError(err), "", "")
		sv.ContentSeq++
	}
}

func (a *app) selectionTranslationTargetNode(blk *UIBlock, pv *chat.PaneView, sessionID string) string {
	if a == nil {
		return ""
	}
	tryEntity := func(id string) (string, bool) {
		id = strings.TrimSpace(id)
		if id == "" {
			return "", false
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID != "" && ownerSID != localServerID {
			return ownerSID, true
		}
		return "", false
	}
	if sid, ok := tryEntity(sessionID); ok {
		return sid
	}
	if blk == nil && pv != nil {
		for blockID, pane := range a.chatCtrl().State.Panes {
			if pane == pv {
				blk = a.wsCtrl().EnsureLayout().Blocks[blockID]
				break
			}
		}
	}
	for cur, depth := blk, 0; cur != nil && depth < 4; depth++ {
		for _, id := range []string{cur.SessionID, cur.OwnerSessionID, cur.AgentSessionID, cur.TurnDiffSessionID, cur.ProjectID} {
			if sid, ok := tryEntity(id); ok {
				return sid
			}
		}
		if s := normalizeServerID(cur.ServerID); s != "" && s != localServerID {
			return s
		}
		if cur.OwnerChatBlockID == "" {
			break
		}
		cur = a.wsCtrl().EnsureLayout().Blocks[cur.OwnerChatBlockID]
	}
	return ""
}

type translationHost struct {
	a *app
}

func (h *translationHost) Prefs() *prefs.TranslationPluginPreferences { return &h.a.prefs.Translation }
func (h *translationHost) PreferencesChanged()                        { h.a.preferencesChanged() }
func (h *translationHost) NodeConfigFor(target string) (kongproto.NodeConfig, bool) {
	return h.a.gwMgr().NodeConfigFor(target)
}
func (h *translationHost) StoreNodeConfig(target string, nc kongproto.NodeConfig) {
	h.a.gwMgr().StoreNodeConfig(target, nc)
}
func (h *translationHost) PushNodeConfigAsync(target string, nc kongproto.NodeConfig, apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().PushNodeConfigAsync(target, nc, apiKey, clearAPIKey, onDone)
}
func (h *translationHost) MutateNodeConfigAsync(target string, mutate func(*kongproto.NodeConfig), apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().MutateNodeConfigAsync(target, mutate, apiKey, clearAPIKey, onDone)
}
func (h *translationHost) FetchNodeConfigAsync(target string, onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().FetchNodeConfigAsync(target, onDone)
}
func (h *translationHost) RuntimeReady() bool              { return h.a.winLifecycle.runtimeReady }
func (h *translationHost) EffectiveSettingsTarget() string { return h.a.settingsCtrl().EffectiveSettingsTarget() }
func (h *translationHost) SettingsTargetLabel(tx locales.Messages, targetID string) string {
	return h.a.settingsCtrl().SettingsTargetLabel(tx, targetID)
}
func (h *translationHost) HasControlBackendFor(target string) bool {
	return h.a.gwMgr().HasControlBackendFor(target)
}
func (h *translationHost) TargetNodeID(sid string) string { return h.a.gwMgr().TargetNodeID(sid) }
func (h *translationHost) CallNode(ctx context.Context, nodeID, method string, params, out any) (uint64, error) {
	return h.a.gwMgr().CallNode(ctx, nodeID, method, params, out)
}
func (h *translationHost) NavigateSubpage(sub string)        { h.a.settings.NavigateSubpage(sub) }
func (h *translationHost) OpenSettingsCategory(cat string)   { h.a.settingsCtrl().OpenSettingsCategory(cat) }
func (h *translationHost) PostHubUIUpdate(fn func())         { h.a.postHubUIUpdate(fn) }
func (h *translationHost) InvalidateAllWindows()             { h.a.invalidateAllWindows() }
func (h *translationHost) InvalidateSettingsViews()          { h.a.invalidateSettingsViews() }
func (h *translationHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *translationHost) Messages() locales.Messages        { return h.a.msg() }
func (h *translationHost) IsDesktopPlatform() bool           { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *translationHost) CompactDockedComposer() bool {
	return h.a.viewport.DockedComposer && h.a.viewport.IsCompact()
}
func (h *translationHost) UseGlassMaterial() bool { return h.a.material == 0 }
func (h *translationHost) UseAdaptiveSheetViewport() bool {
	return h.a.viewport.IsCompactOrShort() || h.a.viewport.KeyboardOpen
}
func (h *translationHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *translationHost) ContentFontSize() float32          { return h.a.contentFontSize() }
func (h *translationHost) ProseLineHeight() float32          { return h.a.proseLineHeight() }
func (h *translationHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *translationHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, sheet bool, borderColor ui.Color) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet: sheet, BorderColor: borderColor, DesktopRadius: 12,
		TopPad: 12, HorizPad: 12, BottomPad: 12,
	})
}
func (h *translationHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, key string, sheet bool, onDismiss func(), borderColor ui.Color) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key: key, Sheet: sheet, OnDismiss: onDismiss, BaseAlpha: 0.36, BorderColor: borderColor,
		DragHeaderHeight: 56, TrackUnderlay: true,
	})
}
func (h *translationHost) TouchHapticLight(c *ui.Context) { h.a.wsCtrl().TouchHapticLight(c) }
func (h *translationHost) IsSubagentOrSwarmSession(sessionID string) bool {
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	return ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild())
}
func (h *translationHost) ItemTextForTranslation(sessionID, itemID string) string {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return ""
	}
	for _, it := range sv.Items {
		if it != nil && it.ID == itemID {
			return h.a.chatCtrl().ItemTextForTranslation(sessionID, sv, it)
		}
	}
	return ""
}
func (h *translationHost) ApplyDirectItemOverlay(sessionID, itemID string, ov *agentproto.TurnItemOverlay) {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil || ov == nil {
		return
	}
	for _, it := range sv.Items {
		if it != nil && it.ID == itemID {
			if it.ExtensionOverlays == nil {
				it.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			it.ExtensionOverlays[translationui.PluginID] = ov.Clone()
			sv.ContentSeq++
			h.a.invalidateAllWindows()
			return
		}
	}
}
func (h *translationHost) DeleteDirectItemOverlay(sessionID, itemID string) {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return
	}
	for _, it := range sv.Items {
		if it != nil && it.ID == itemID && it.ExtensionOverlays != nil {
			delete(it.ExtensionOverlays, translationui.PluginID)
			if len(it.ExtensionOverlays) == 0 {
				it.ExtensionOverlays = nil
			}
			sv.ContentSeq++
			h.a.gwMgr().ScheduleClientCacheSaveSession(sessionID)
			h.a.invalidateAllWindows()
			return
		}
	}
}
func (h *translationHost) UserOriginalPromptInSession(sessionID, sent string) string {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return ""
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it != nil && it.Kind == "user" && strings.TrimSpace(it.Text) == sent {
			if orig := translationui.UserOriginalPromptForItem(chat.TranslationItemSnapshot(it)); orig != "" {
				return orig
			}
		}
	}
	return ""
}
func (h *translationHost) ScheduleClientCacheSaveSession(sessionID string) {
	h.a.gwMgr().ScheduleClientCacheSaveSession(sessionID)
}
func (h *translationHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }
func (h *translationHost) SubmitOrSteer(blockID, prompt string, steerNow, skipTranslation bool) {
	if skipTranslation {
		h.a.chatCtrl().AgentSubmitOrSteerSkipTranslation(blockID, prompt, steerNow)
		return
	}
	h.a.chatCtrl().AgentSubmitOrSteerMode(blockID, prompt, steerNow)
}
func (h *translationHost) PromptReferenceSpans(text string) []translationui.TextSpan {
	refs := chat.CollectAgentPromptReferences(text)
	if len(refs) == 0 {
		return nil
	}
	out := make([]translationui.TextSpan, len(refs))
	for i, r := range refs {
		out[i] = translationui.TextSpan{Start: r.Start, End: r.End}
	}
	return out
}
func (h *translationHost) RegisterBilingualCitationElement(c *ui.Context, p kit.Palette, blockID, itemID string, mdEl ui.Element) {
	pv := h.a.chatCtrl().State.Panes[blockID]
	if pv == nil || !mdEl.Valid() {
		return
	}
	if pv.Citations.CitationMessageIDs == nil {
		pv.Citations.CitationMessageIDs = make(map[uint64]string)
	}
	pv.Citations.CitationMessageIDs[mdEl.ID()] = itemID
	if pv.Citations.CitationMessageElementIDs == nil {
		pv.Citations.CitationMessageElementIDs = make(map[string][]uint64)
	}
	pv.Citations.CitationMessageElementIDs[itemID] = append(pv.Citations.CitationMessageElementIDs[itemID], mdEl.ID())
	h.a.chatCtrl().RenderAgentCitationHighlight(c, p, pv, itemID, mdEl.ID(), mdEl)
}
func (h *translationHost) NoteStreamReveal(blockID string, el ui.Element) {
	chat.NoteChatStreamReveal(h.a.chatCtrl().State.Panes[blockID], el)
}
func (h *translationHost) TurnFooterActionSize(c *ui.Context) (float32, float32) {
	return chat.TurnFooterActionSize(c)
}
func (h *translationHost) StyleTurnGhostAction(c *ui.Context, btn ui.Element, p kit.Palette, activeAccent, disableMotion bool) ui.Element {
	return chat.StyleTurnGhostAction(c, btn, p, activeAccent, disableMotion)
}
func (h *translationHost) IsTextSpeakable(text string) bool { return voiceui.HasSpeakableText(text) }
func (h *translationHost) IsSpeakingText(text string) bool  { return h.a.voice().IsSpeakingText(text) }
func (h *translationHost) ToggleSpeakText(c *ui.Context, text, lang string) {
	h.a.voice().ToggleSpeakText(c, text, lang)
}

func (a *app) orchestrator() *orchestratorui.Controller {
	if a != nil && a.subsystems.orchestrator == nil {
		a.subsystems.orchestrator = orchestratorui.New(&orchestratorHost{a: a})
	}
	if a == nil {
		return orchestratorui.New(nil)
	}
	return a.subsystems.orchestrator
}

type orchestratorHost struct {
	a *app
}

func (h *orchestratorHost) Messages() locales.Messages { return h.a.msg() }
func (h *orchestratorHost) PlanRunIcon() kit.IconRef   { return kit.AgentPlanRunIcon }
func (h *orchestratorHost) SlotProfileDetail(tx locales.Messages, slotID string) (string, string) {
	want := strings.ToLower(strings.TrimSpace(slotID))
	if want == "" {
		want = agentproto.ProfileSlotPlanner
	}
	for _, prof := range h.a.settings.ExecutionProfilesList() {
		if strings.ToLower(strings.TrimSpace(prof.ID)) == want {
			modelLabel := h.a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
			effortLabel := ""
			if eff := strings.TrimSpace(prof.Effort); eff != "" {
				effortLabel = kit.AgentEffortLabel(tx, eff)
			}
			return modelLabel, effortLabel
		}
	}
	if want == agentproto.ProfileSlotExecutor {
		return tx.SchedProfilesSlotExecutor(), ""
	}
	return tx.SchedProfilesSlotPlanner(), ""
}
func (h *orchestratorHost) ExecutionProfiles() []agentproto.ExecutionProfile {
	return h.a.settings.ExecutionProfilesList()
}
func (h *orchestratorHost) LoadScreenshotImage(path string) ui.ImageSource {
	if thumb := h.a.toolCards().LoadImageThumb(path); thumb != nil && thumb.OK {
		return thumb.Src
	}
	return nil
}
func (h *orchestratorHost) EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string {
	return h.a.ensureOrchestratorSplitOpen(chatBlockID, sessionID)
}
func (h *orchestratorHost) TriggerOrchestratorEnable(sessionID, plannerSlot, executorSlot string) {
	h.a.chatCtrl().TriggerOrchestratorEnable(sessionID, h.a.chatCtrl().State.EnsureSessionView(sessionID), plannerSlot, executorSlot)
}
func (h *orchestratorHost) TriggerOrchestratorDisable(sessionID string) {
	h.a.chatCtrl().TriggerOrchestratorDisable(sessionID, h.a.chatCtrl().State.EnsureSessionView(sessionID))
}
func (h *orchestratorHost) TriggerOrchestratorForceReview(sessionID string) {
	h.a.chatCtrl().TriggerOrchestratorForceReview(sessionID, h.a.chatCtrl().State.EnsureSessionView(sessionID))
}
func (h *orchestratorHost) SessionOrchestratorEnabled(sessionID string) bool {
	sv := h.a.chatCtrl().State.EnsureSessionView(sessionID)
	sess, _ := h.a.chatCtrl().AgentFindSession(sessionID)
	orc := h.a.chatCtrl().EffectiveSessionOrchestrator(sv, sess)
	return orc != nil && orc.Enabled
}
func (h *orchestratorHost) SetDraftPendingOrchestration(blockID, orchID string) {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	if after, ok := strings.CutPrefix(orchID, "toggle:"); ok {
		if pv.PendingOrchestrationID != "" {
			pv.PendingOrchestrationID = ""
		} else {
			pv.PendingOrchestrationID = after
		}
	} else {
		pv.PendingOrchestrationID = orchID
	}
	h.a.invalidateAllWindows()
}
func (h *orchestratorHost) OpenOrchestrationPicker(blockID string) {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = chat.ComposerScopeOrchestration
	h.a.invalidateAllWindows()
}
func (h *orchestratorHost) EnsureSwarmBoardSplitOpen(chatBlockID, sessionID string) string {
	return h.a.ensureSwarmBoardSplitOpen(chatBlockID, sessionID)
}
func (h *orchestratorHost) TriggerSwarmSetMode(sessionID, mode string) {
	h.a.chatCtrl().TriggerSwarmSetMode(sessionID, mode)
}
func (h *orchestratorHost) TriggerSwarmStop(sessionID string) { h.a.chatCtrl().TriggerSwarmStop(sessionID) }
func (h *orchestratorHost) TriggerSwarmPost(sessionID, text string, onDone func(error)) {
	h.a.chatCtrl().TriggerSwarmPost(sessionID, text, onDone)
}
func (h *orchestratorHost) TriggerSwarmMemberKill(sessionID, name string) {
	h.a.chatCtrl().TriggerSwarmMemberKill(sessionID, name)
}
func (h *orchestratorHost) TriggerSwarmMemberModel(sessionID, name, profileID string) {
	h.a.chatCtrl().TriggerSwarmMemberModel(sessionID, name, profileID)
}
func (h *orchestratorHost) SwarmBoardJumpToSeq(sessionID string, seq int64) {
	h.a.chatCtrl().SwarmBoardJumpToSeq(sessionID, seq)
}
func (h *orchestratorHost) RequestSwarmBoardDeltaOnce(sessionID, swarmID string, afterSeq int64) {
	h.a.chatCtrl().RequestSwarmBoardDeltaOnce(sessionID, swarmID, afterSeq)
}
func (h *orchestratorHost) StartSwarm(blockID, sessionID, goal, mode string) {
	if h.a.chatCtrl().HasAttachedServerForSession(sessionID) {
		h.a.chatCtrl().AgentSwarmStart(sessionID, goal, mode, func(_ chat.AgentSwarmStartResult, err error) {
			if err != nil {
				h.a.shell().QueueErrorToast(err)
				return
			}
			h.a.ensureSwarmBoardSplitOpen(blockID, sessionID)
		})
		return
	}
	h.a.chatCtrl().ApplyAgentSwarmBoardDelta(sessionID, agentproto.SwarmBoardDelta{
		SwarmID: "swarm-" + sessionID,
		Plan:    &agentproto.SwarmPlan{Goal: goal, Mode: mode},
	})
	h.a.ensureSwarmBoardSplitOpen(blockID, sessionID)
}
