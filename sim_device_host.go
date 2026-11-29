package main

import (
	"context"
	"math"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	"kong/internal/ui/simdevices"
	"kong/locales"
)

type cloudMeshHost struct {
	a *app
}

func (h *cloudMeshHost) WithE2E() bool          { return creationui.WithE2E }
func (h *cloudMeshHost) IsDesktopBuild() bool   { return kit.PlatformDesktop }
func (h *cloudMeshHost) IsDesktopPlatform() bool { return h.a.isDesktopPlatform() }
func (h *cloudMeshHost) StateDir() string       { return h.a.server.cfg.StateDir }
func (h *cloudMeshHost) AllowQuit() bool        { return h.a.allowQuit }
func (h *cloudMeshHost) BootstrapStore() *gateway.BootstrapGatewayStore {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	return h.a.gw.bootstrapStore
}
func (h *cloudMeshHost) LocalHostNodeCard() (string, *kongproto.NodeCard) {
	localHID := strings.TrimSpace(h.a.server.status.HostID)
	var card *kongproto.NodeCard
	if h.a.server.status.NodeCard != nil {
		cp := h.a.server.status.NodeCard.Normalized()
		card = &cp
	}
	return localHID, card
}
func (h *cloudMeshHost) OnDidBecomeActive(fn func()) func() {
	return mygo.App.OnDidBecomeActive(fn)
}
func (h *cloudMeshHost) HasLocalControlBackend() bool {
	return h.a.hasControlBackendFor(localServerID)
}
func (h *cloudMeshHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *cloudMeshHost) PostUIUpdate(fn func())             { h.a.postHubUIUpdate(fn) }
func (h *cloudMeshHost) OnConnectionWake(reason string) {
	h.a.mobileRuntime().OnConnectionWake(reason)
}
func (h *cloudMeshHost) NotifyNetworkPathChanged() { h.a.notifyNetworkPathChanged() }
func (h *cloudMeshHost) UpdateMobileConnectorFromBootstrapStore() {
	h.a.updateMobileConnectorFromBootstrapStore()
}
func (h *cloudMeshHost) TriggerMobileAutoConnectIfNeeded() {
	h.a.triggerMobileAutoConnectIfNeeded()
}
func (h *cloudMeshHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *cloudMeshHost) EffectiveRelayURL() string {
	if h.a.prefs.Network.RelaySource == prefs.RelaySourceCustom {
		return strings.TrimSpace(h.a.prefs.Network.RelayURL)
	}
	return ""
}
func (h *cloudMeshHost) RelaySyncSnapshot() (draftReady, connected, busy bool, draftRelay, serverRelay string) {
	busy = h.a.gateway() == nil || h.a.server.connecting || h.a.server.ops.stopping || h.a.server.connLife.stopRequested
	return h.a.server.prefsSync.draftReady, h.a.server.connected, busy, h.a.server.prefsSync.draft.RelayURL, h.a.server.status.Settings.RelayURL
}
func (h *cloudMeshHost) SetDraftRelayURL(val string) { h.a.server.prefsSync.draft.RelayURL = val }
func (h *cloudMeshHost) ApplyServerSettings()        { h.a.applyServerSettings() }

func (a *app) cloudMesh() *cloudmesh.Controller {
	if a.subsystems.cloudMesh == nil {
		a.subsystems.cloudMesh = cloudmesh.NewController(&cloudMeshHost{a: a})
	}
	return a.subsystems.cloudMesh
}

type profileSyncHost struct {
	a *app
}

func (h *profileSyncHost) Gateway() gateway.Client     { return h.a.gateway() }
func (h *profileSyncHost) Prefs() *prefs.Preferences   { return &h.a.prefs }
func (h *profileSyncHost) IsInlineTestGateway() bool   { return h.a.isInlineTestGateway() }
func (h *profileSyncHost) RunAgentRPC(fn func())       { h.a.runAgentRPC(fn) }
func (h *profileSyncHost) PostUIUpdate(fn func())      { h.a.postHubUIUpdate(fn) }
func (h *profileSyncHost) TargetNodeID(id string) string { return h.a.targetNodeID(id) }
func (h *profileSyncHost) StoreNodeConfig(id string, nc kongproto.NodeConfig) {
	h.a.storeNodeConfig(id, nc)
}
func (h *profileSyncHost) NodeConfigFor(id string) (kongproto.NodeConfig, bool) {
	return h.a.nodeConfigFor(id)
}
func (h *profileSyncHost) HasControlBackendFor(id string) bool {
	return h.a.hasControlBackendFor(id)
}
func (h *profileSyncHost) OnFavoriteModelsUpdated(favs []string) {
	h.a.prefs.Interface.FavoriteModels = favs
}
func (h *profileSyncHost) InvalidateSettingsAndAllWindows() {
	h.a.invalidateSettingsViews()
	h.a.invalidateAllWindows()
}
func (h *profileSyncHost) OnMeshProfileAppliedLive(_ kongproto.MeshProfile) {
	a := h.a
	a.material = a.prefs.Interface.Material
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.motionSeg = kit.MotionToSegmentIndex(kit.MotionMode(a.motion))
	a.sidebarWidth = a.prefs.Interface.SidebarWidth
	a.invalidateThemeCache()
	if a.winLifecycle.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	a.term.ApplySettingsLive()
	a.subsystems.devices.ApplyPersonalIrohRelaysToClient()
	a.shell().SyncDiagnosticsCollection()
	a.shell().SyncMetalHUDWindows()
	a.invalidateAllWindows()
}

func (a *app) profileSync() *gateway.ProfileSync {
	if a.gw.profileSync == nil {
		a.gw.profileSync = gateway.NewProfileSync(&profileSyncHost{a: a})
	}
	return a.gw.profileSync
}

func (a *app) applyServerMeshProfileLive(mp kongproto.MeshProfile) {
	a.profileSync().ApplyServerLive(mp)
}

func (a *app) invalidateSettingsViews() {
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		a.winLifecycle.settingsWin.Invalidate()
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
}

type simDeviceHost struct {
	a *app
}

func (h *simDeviceHost) RuntimeReady() bool       { return h.a.winLifecycle.runtimeReady }
func (h *simDeviceHost) MainWindow() *mygo.Window { return h.a.win }
func (h *simDeviceHost) DesktopPlatform() bool    { return h.a.isDesktopPlatform() }
func (h *simDeviceHost) AutoShowFloatingPreview() bool {
	if h.a.prefs.Interface.AutoShowFloatingDevicePreview == nil {
		return true
	}
	return *h.a.prefs.Interface.AutoShowFloatingDevicePreview
}
func (h *simDeviceHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *simDeviceHost) MonoFontFamily() string            { return h.a.monoFontFamily() }
func (h *simDeviceHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *simDeviceHost) Msg() locales.Messages             { return h.a.msg() }
func (h *simDeviceHost) ChatTones(t *ui.Theme, p kit.Palette) simdevices.ChatTones {
	tones := h.a.agentChatTones(t, p)
	return simdevices.ChatTones{Secondary: tones.Secondary, Tertiary: tones.Tertiary}
}
func (h *simDeviceHost) Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *simDeviceHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *simDeviceHost) PostUIUpdate(fn func()) {
	h.a.postHubUIUpdate(fn)
}
func (h *simDeviceHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}
func (h *simDeviceHost) HasControlBackendFor(serverID string) bool {
	return h.a.hasControlBackendFor(serverID)
}
func (h *simDeviceHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	return h.a.callServerNode(ctx, serverID, method, params, out)
}
func (h *simDeviceHost) ConfigureDeviceViewerBridge(pageHTML string, onEvent func(nodeID string, ev nodebridge.DeviceViewerEvent)) {
	h.a.nodeBridge.ConfigureDeviceViewer(pageHTML, onEvent)
}
func (h *simDeviceHost) EnsureDeviceViewerURL(params nodebridge.DeviceViewerParams) (string, error) {
	return h.a.nodeBridge.EnsureDeviceViewerURL(func() *kongrpc.Client {
		return h.a.activeKongdClient()
	}, params)
}
func (h *simDeviceHost) TargetNodeID(serverID string) string { return h.a.targetNodeID(serverID) }

func (h *simDeviceHost) FindChatBlockIDForSession(serverID, sessionID string) string {
	if h.a.layout == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wantSID := normalizeServerID(serverID)
	for id, blk := range h.a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		blkServer := normalizeServerID(blk.ServerID)
		if blkServer == wantSID && (blk.SessionID == sessionID || strings.HasSuffix(blk.SessionID, "::"+sessionID)) {
			return id
		}
	}
	if win := h.a.layout.activeWindow(); win != nil && win.FocusedBlockID != "" {
		return win.FocusedBlockID
	}
	return ""
}

func (h *simDeviceHost) ActiveWindowFocusedBlockID() string {
	if h.a.layout == nil {
		return ""
	}
	if win := h.a.layout.activeWindow(); win != nil {
		return win.FocusedBlockID
	}
	return ""
}

func (h *simDeviceHost) OpenRightPanelDeviceTarget(anchorBlockID string, target simdevices.TargetRef) string {
	return h.a.openRightPanelDeviceTarget(anchorBlockID, target)
}

func (h *simDeviceHost) CloseRightPanelSurface(rpID, surfID string, closeEmptyBlock bool) {
	rp := h.a.paneMaps.rightPanels[rpID]
	if rp != nil {
		h.a.closeRightPanelSurface(rpID, rp, surfID)
		if closeEmptyBlock && len(rp.surfaces) == 0 && h.a.layout != nil {
			h.a.layout.closeBlockWithReplacement(rpID, true)
		}
	}
}

func (h *simDeviceHost) ReconcileClosedSession(
	serverID, threadID, hostID, deviceID string, deviceRemaining bool, detach func(*simdevices.SurfaceViewerState),
) {
	if h.a.paneMaps.rightPanels == nil {
		return
	}
	sid := normalizeServerID(serverID)
	for rpID, rp := range h.a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		ownerThread := ""
		if h.a.layout != nil {
			if rpBlk := h.a.layout.Blocks[rpID]; rpBlk != nil {
				if owner := h.a.resolveRightPanelOwnerChat(h.a.layout, rpBlk); owner != nil {
					ownerThread = strings.TrimSpace(owner.SessionID)
				}
			}
		}
		for _, surf := range rp.surfaces {
			if surf == nil || surf.Kind != rpKindDevice || surf.devView.DeviceTarget == nil {
				continue
			}
			if normalizeServerID(surf.devView.DeviceTarget.ServerID) != sid ||
				surf.devView.DeviceTarget.HostID != hostID ||
				surf.devView.DeviceTarget.DeviceID != deviceID {
				continue
			}
			if ownerThread == threadID || !deviceRemaining {
				detach(&surf.devView)
				surf.devView.DeviceTarget = nil
				surf.Title = h.a.msg().RpSurfaceDevice()
			}
		}
	}
}

func (h *simDeviceHost) SettingsPreviewServerID() string {
	return h.a.settingsPreviewServerID()
}

func (h *simDeviceHost) NavigateSettingsSubpage(subpage string) {
	h.a.settings.NavigateSubpage(subpage)
}

func (h *simDeviceHost) OpenSettingsCategory(catID string) {
	h.a.openSettingsCategory(catID)
}

func (h *simDeviceHost) SettingsDeviceTargets(tx locales.Messages) []simdevices.SettingsDeviceTarget {
	raw := h.a.settingsDeviceTargets(tx)
	out := make([]simdevices.SettingsDeviceTarget, 0, len(raw))
	for _, t := range raw {
		out = append(out, simdevices.SettingsDeviceTarget{
			ID:       t.ID,
			Label:    t.Label,
			Subtitle: t.Subtitle,
		})
	}
	return out
}

func (h *simDeviceHost) SelectSettingsTargetDevice(targetID string) {
	h.a.selectSettingsTargetDevice(targetID)
}

// Theme & typography surface delegation to internal/ui/settings and internal/ui/kit.

func (a *app) invalidateThemeCache() {
	if a == nil {
		return
	}
	a.subsystems.themes.Invalidate()
}

func (a *app) themeEditorOpen() bool {
	return a.settings.ThemeEditor.IsOpen()
}

func (a *app) findTheme(id string) (prefs.AppTheme, bool) {
	return a.subsystems.themes.FindTheme(a.prefs.Themes, id)
}

func (a *app) themePalette(dark bool, p kit.Palette) kit.Palette {
	return a.subsystems.themes.Palette(a.prefs.Themes, &a.settings.ThemeEditor, dark, p)
}

func (a *app) themePaletteWithPreview(dark bool, p kit.Palette, preview bool) kit.Palette {
	return a.subsystems.themes.PaletteWithPreview(a.prefs.Themes, &a.settings.ThemeEditor, dark, p, preview)
}

func (a *app) splitDividerColor(dark bool, p kit.Palette) ui.Color {
	return kit.SplitDividerColor(a.material, a.prefs.Interface.GlassPanes, a.prefs.Interface.Tint, dark, p)
}

func (a *app) sidebarEdgeColor(dark bool, p kit.Palette) (ui.Color, float32) {
	return kit.SidebarEdgeColor(a.material, a.prefs.Interface.Tint, dark, p)
}

func (a *app) mainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color) {
	return kit.MainSurfaces(a.material, a.isDesktopPlatform(), a.prefs.Interface.GlassPanes, a.prefs.Interface.Tint, t, p)
}

func (a *app) agentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(a.material, t, p)
}

func (a *app) isOverdriveMotion(c *ui.Context) bool {
	if a == nil || a.agentMotionDisabled(c) {
		return false
	}
	return kit.MotionMode(a.motion) == kit.MotionOverdrive
}

func (a *app) hd2dEnergyScale(c *ui.Context) float32 {
	if a == nil {
		return 0
	}
	return kit.HD2DEnergyScale(kit.MotionMode(a.motion), a.agentMotionDisabled(c))
}

func (a *app) uiFontFamily() string {
	return kit.UIFontFamily(a.prefs.Interface.FontFamily)
}

func (a *app) monoFontFamily() string {
	return kit.MonoFontFamily(a.prefs.Interface.MonoFontFamily, agentCardMonoFont)
}

func (a *app) contentFontSizeFloat() float64 {
	return kit.ContentFontSizeFloat(a.prefs.Interface.FontSize)
}

func (a *app) contentFontSize() float32 {
	return float32(a.contentFontSizeFloat())
}

func (a *app) contentFontDelta() float32 {
	return a.contentFontSize() - 14
}

func (a *app) proseLineHeight() float32 {
	return kit.ProseLineHeight(a.prefs.Interface.LineHeight)
}

func (a *app) resolvedUIZoom() float32 {
	return kit.ResolvedUIZoom(a.prefs.Interface.UIScale)
}

func (a *app) contentMaxWidthSetting() float64 {
	return kit.ContentMaxWidthSetting(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth)
}

func (a *app) contentWidthDisplay(tx locales.Messages) string {
	return kit.ContentWidthDisplay(tx, a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth)
}

func (a *app) stepContentWidth(delta float64) {
	a.prefs.Interface.ContentMaxWidth = max(float64(kit.MinContentMaxWidth), min(float64(kit.MaxContentMaxWidth), a.contentMaxWidthSetting()+delta))
	a.prefs.Interface.ContentWidth = ""
	a.preferencesChanged()
}

func (a *app) agentChatColumnMaxWidth(_ float32) float32 {
	return kit.AgentChatColumnMaxWidth(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth)
}

func (a *app) agentNewSessionMaxWidth(paneW float32) float32 {
	return kit.AgentNewSessionMaxWidth(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth, paneW)
}

func (a *app) agentUserBubbleMaxWidth(paneW float32) float32 {
	return kit.AgentUserBubbleMaxWidth(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth, paneW)
}

func (a *app) filePreviewMarkdownMaxWidth(paneW float32) float32 {
	return max(740, a.agentChatColumnMaxWidth(paneW))
}

func (a *app) scaledDocFont(base float32) float32 {
	return kit.ScaledDocFont(a.prefs.Interface.FontSize, base)
}

func (a *app) scaledCardMonoFont(base float32) float32 {
	return kit.ScaledCardMonoFont(a.prefs.Interface.FontSize, base)
}

func (a *app) hasCustomTypography() bool {
	f := a.prefs.Interface
	return strings.TrimSpace(f.FontFamily) != "" ||
		strings.TrimSpace(f.MonoFontFamily) != "" ||
		a.contentFontSize() != 14 ||
		math.Abs(float64(a.proseLineHeight()-kit.DefaultProseLineHeight)) >= 0.005 ||
		math.Abs(float64(a.resolvedUIZoom()-1)) >= 0.005 ||
		a.contentMaxWidthSetting() != kit.DefaultContentMaxWidth ||
		f.SidebarText > 13
}

func (a *app) resetTypography() {
	f := &a.prefs.Interface
	f.FontFamily = ""
	f.MonoFontFamily = ""
	f.FontSize = 14
	f.LineHeight = kit.DefaultProseLineHeight
	f.UIScale = 100
	f.ContentMaxWidth = kit.DefaultContentMaxWidth
	f.ContentWidth = ""
	f.SidebarText = 13
	a.preferencesChanged()
}
