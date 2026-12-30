package main

import (
	"context"
	chat "kong/internal/ui/chat"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	worktreeui "kong/internal/ui/chat/worktree"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	"kong/internal/ui/simdevices"
	"kong/locales"
)

type cloudMeshHost struct {
	a *app
}

func (h *cloudMeshHost) WithE2E() bool           { return creationui.WithE2E }
func (h *cloudMeshHost) IsDesktopBuild() bool    { return kit.PlatformDesktop }
func (h *cloudMeshHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *cloudMeshHost) StateDir() string        { return h.a.server.Cfg.StateDir }
func (h *cloudMeshHost) AllowQuit() bool         { return h.a.allowQuit }
func (h *cloudMeshHost) BootstrapStore() *gateway.BootstrapGatewayStore {
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	return h.a.gw.BootstrapStore
}
func (h *cloudMeshHost) LocalHostNodeCard() (string, *kongproto.NodeCard) {
	localHID := strings.TrimSpace(h.a.server.Status.HostID)
	var card *kongproto.NodeCard
	if h.a.server.Status.NodeCard != nil {
		cp := h.a.server.Status.NodeCard.Normalized()
		card = &cp
	}
	return localHID, card
}
func (h *cloudMeshHost) OnDidBecomeActive(fn func()) func() {
	return mygo.App.OnDidBecomeActive(fn)
}
func (h *cloudMeshHost) HasLocalControlBackend() bool {
	return h.a.gwMgr().HasControlBackendFor(localServerID)
}
func (h *cloudMeshHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *cloudMeshHost) PostUIUpdate(fn func())             { h.a.postHubUIUpdate(fn) }
func (h *cloudMeshHost) OnConnectionWake(reason string) {
	h.a.mobileRuntime().OnConnectionWake(reason)
}
func (h *cloudMeshHost) NotifyNetworkPathChanged() {
	h.a.gwMgr().NotifyNetworkPathChanged()
	h.a.remoteDesktop().NotifyNetworkOrHostReady("")
}
func (h *cloudMeshHost) UpdateMobileIngressFromBootstrapStore() {
	h.a.gwMgr().UpdateMobileIngressFromBootstrapStore()
}
func (h *cloudMeshHost) TriggerMobileAutoConnectIfNeeded() {
	h.a.gwMgr().TriggerMobileAutoConnectIfNeeded()
}
func (h *cloudMeshHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *cloudMeshHost) RecordDiag(category, event string, fields map[string]any) {
	h.a.shell().RecordDiag(category, event, fields)
}

func (a *app) cloudMesh() *cloudmesh.Controller {
	if a.subsystems.cloudMesh == nil {
		a.subsystems.cloudMesh = cloudmesh.NewController(&cloudMeshHost{a: a})
	}
	return a.subsystems.cloudMesh
}

type profileSyncHost struct {
	a *app
}

func (h *profileSyncHost) Gateway() gateway.Client       { return h.a.gateway() }
func (h *profileSyncHost) Prefs() *prefs.Preferences     { return &h.a.prefs }
func (h *profileSyncHost) IsInlineTestGateway() bool     { return h.a.gwMgr().IsInlineTestGateway() }
func (h *profileSyncHost) RunAgentRPC(fn func())         { h.a.gwMgr().RunAgentRPC(fn) }
func (h *profileSyncHost) PostUIUpdate(fn func())        { h.a.postHubUIUpdate(fn) }
func (h *profileSyncHost) TargetNodeID(id string) string { return h.a.gwMgr().TargetNodeID(id) }
func (h *profileSyncHost) StoreNodeConfig(id string, nc kongproto.NodeConfig) {
	h.a.gwMgr().StoreNodeConfig(id, nc)
}
func (h *profileSyncHost) NodeConfigFor(id string) (kongproto.NodeConfig, bool) {
	return h.a.gwMgr().NodeConfigFor(id)
}
func (h *profileSyncHost) HasControlBackendFor(id string) bool {
	return h.a.gwMgr().HasControlBackendFor(id)
}
func (h *profileSyncHost) OnLocalNodeConfigUpdated(nc kongproto.NodeConfig) {
	gateway.ApplyLocalNodeConfigToPrefs(&h.a.prefs, nc)
}
func (h *profileSyncHost) InvalidateSettingsAndAllWindows() {
	h.a.invalidateSettingsViews()
	h.a.invalidateAllWindows()
}
func (h *profileSyncHost) OnMeshProfileAppliedLive(_ kongproto.MeshProfile) {
	a := h.a
	a.material = a.prefs.Interface.EffectiveMaterial(kit.PlatformDesktop)
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.motionSeg = kit.MotionToSegmentIndex(kit.MotionMode(a.motion))
	a.sidebarWidth = a.prefs.Interface.SidebarWidth
	a.invalidateThemeCache()
	if a.winLifecycle.runtimeReady && mygo.App.IsReady() {
		a.syncNativeAppearance()
	}
	a.syncTrayIconForAppearance()
	a.applyLanguageChange(a.prefs.Interface.Language)
	a.term.ApplySettingsLive()
	a.subsystems.devices.ApplyPersonalIrohRelaysToClient()
	a.shell().SyncDiagnosticsCollection()
	a.shell().SyncMetalHUDWindows()
	a.invalidateAllWindows()
}

func (a *app) profileSync() *gateway.ProfileSync {
	if a.gw.ProfileSync == nil {
		a.gw.ProfileSync = gateway.NewProfileSync(&profileSyncHost{a: a})
	}
	return a.gw.ProfileSync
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
func (h *simDeviceHost) DesktopPlatform() bool    { return h.a.wsCtrl().IsDesktopPlatform() }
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
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *simDeviceHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}
func (h *simDeviceHost) ConfigureDeviceViewerBridge(pageHTML string, onEvent func(nodeID string, ev nodebridge.DeviceViewerEvent)) {
	h.a.nodeBridge.ConfigureDeviceViewer(pageHTML, onEvent)
}
func (h *simDeviceHost) EnsureDeviceViewerURL(params nodebridge.DeviceViewerParams) (string, error) {
	return h.a.nodeBridge.EnsureDeviceViewerURL(func() *kongrpc.Client {
		return h.a.activeKongdClient()
	}, params)
}
func (h *simDeviceHost) TargetNodeID(serverID string) string {
	return h.a.gwMgr().TargetNodeID(serverID)
}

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
	if win := h.a.layout.ActiveWindow(); win != nil && win.FocusedBlockID != "" {
		return win.FocusedBlockID
	}
	return ""
}

func (h *simDeviceHost) ActiveWindowFocusedBlockID() string {
	if h.a.layout == nil {
		return ""
	}
	if win := h.a.layout.ActiveWindow(); win != nil {
		return win.FocusedBlockID
	}
	return ""
}

func (h *simDeviceHost) OpenRightPanelDeviceTarget(anchorBlockID string, target simdevices.TargetRef) string {
	return h.a.wsCtrl().OpenRightPanelDeviceTarget(anchorBlockID, target)
}

func (h *simDeviceHost) CloseRightPanelSurface(rpID, surfID string, closeEmptyBlock bool) {
	rp := h.a.wsCtrl().RightPanels[rpID]
	if rp != nil {
		h.a.wsCtrl().CloseRightPanelSurface(rpID, rp, surfID)
		if closeEmptyBlock && len(rp.Surfaces) == 0 && h.a.layout != nil {
			h.a.layout.CloseBlockWithReplacement(rpID, true)
		}
	}
}

func (h *simDeviceHost) ReconcileClosedSession(
	serverID, threadID, hostID, deviceID string, deviceRemaining bool, detach func(*simdevices.SurfaceViewerState),
) {
	if len(h.a.wsCtrl().RightPanels) == 0 {
		return
	}
	sid := normalizeServerID(serverID)
	for rpID, rp := range h.a.wsCtrl().RightPanels {
		if rp == nil {
			continue
		}
		ownerThread := ""
		if h.a.layout != nil {
			if rpBlk := h.a.layout.Blocks[rpID]; rpBlk != nil {
				if owner := h.a.wsCtrl().ResolveRightPanelOwnerChat(h.a.layout, rpBlk); owner != nil {
					ownerThread = strings.TrimSpace(owner.SessionID)
				}
			}
		}
		for _, surf := range rp.Surfaces {
			if surf == nil || surf.Kind != rpKindDevice {
				continue
			}
			dv, _ := surf.DevView.(*simdevices.SurfaceViewerState)
			if dv == nil || dv.DeviceTarget == nil {
				continue
			}
			if normalizeServerID(dv.DeviceTarget.ServerID) != sid ||
				dv.DeviceTarget.HostID != hostID ||
				dv.DeviceTarget.DeviceID != deviceID {
				continue
			}
			if ownerThread == threadID || !deviceRemaining {
				detach(dv)
				dv.DeviceTarget = nil
				surf.Title = h.a.msg().RpSurfaceDevice()
			}
		}
	}
}

func (h *simDeviceHost) SettingsPreviewServerID() string {
	return h.a.settingsCtrl().SettingsPreviewServerID()
}

func (h *simDeviceHost) NavigateSettingsSubpage(subpage string) {
	h.a.settings.NavigateSubpage(subpage)
}

func (h *simDeviceHost) OpenSettingsCategory(catID string) {
	h.a.settingsCtrl().OpenSettingsCategory(catID)
}

func (h *simDeviceHost) SettingsDeviceTargets(tx locales.Messages) []simdevices.SettingsDeviceTarget {
	raw := h.a.settingsCtrl().SettingsDeviceTargets(tx)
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

func (h *simDeviceHost) OpenMobileDevicesOn(serverID string) {
	h.a.settingsCtrl().OpenDeviceSettingsSubpage(serverID, "tools", "mobile_devices")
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

func (a *app) sidebarEdgeColor(dark bool, p kit.Palette) (ui.Color, float32) {
	return kit.SidebarEdgeColor(a.material, dark, p)
}

func (a *app) mainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color) {
	return kit.MainSurfaces(a.material, a.wsCtrl().IsDesktopPlatform(), t, p)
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
	return kit.TextFont(a.prefs.Interface.FontFamily)
}

func (a *app) monoFontFamily() string {
	return kit.CodeFont(a.prefs.Interface.MonoFontFamily)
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
	return kit.ContentMaxWidthSetting(a.prefs.Interface.ContentMaxWidth)
}

func (a *app) contentWidthDisplay(tx locales.Messages) string {
	return kit.ContentWidthDisplay(tx, a.prefs.Interface.ContentMaxWidth)
}

func (a *app) stepContentWidth(delta float64) {
	a.prefs.Interface.ContentMaxWidth = max(float64(kit.MinContentMaxWidth), min(float64(kit.MaxContentMaxWidth), a.contentMaxWidthSetting()+delta))
	a.preferencesChanged()
}

func (a *app) agentChatColumnMaxWidth(_ float32) float32 {
	return kit.AgentChatColumnMaxWidth(a.prefs.Interface.ContentMaxWidth)
}

func (a *app) agentNewSessionMaxWidth(paneW float32) float32 {
	return kit.AgentNewSessionMaxWidth(a.prefs.Interface.ContentMaxWidth, paneW)
}

func (a *app) agentUserBubbleMaxWidth(paneW float32) float32 {
	return kit.AgentUserBubbleMaxWidth(a.prefs.Interface.ContentMaxWidth, paneW)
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
		a.contentMaxWidthSetting() != kit.DefaultContentMaxWidth
}

func (a *app) resetTypography() {
	f := &a.prefs.Interface
	f.FontFamily = ""
	f.MonoFontFamily = ""
	f.FontSize = 14
	f.LineHeight = kit.DefaultProseLineHeight
	f.UIScale = 100
	f.ContentMaxWidth = kit.DefaultContentMaxWidth
	a.preferencesChanged()
}

func (a *app) agentRunOnMain(fn func()) {
	if fn == nil {
		return
	}
	if a == nil {
		fn()
		return
	}
	a.shell().RunOnMain(fn)
}

func (a *app) postHubUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	a.shell().PostHubUIUpdate(fn)
}

func (a *app) markdown() *markdownui.Controller {
	if a != nil && a.subsystems.markdown == nil {
		a.subsystems.markdown = markdownui.New(&markdownHost{a: a})
	}
	if a == nil {
		return markdownui.New(nil)
	}
	return a.subsystems.markdown
}

type markdownHost struct {
	a *app
}

func (h *markdownHost) Messages(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *markdownHost) Msg() locales.Messages                   { return h.a.msg() }
func (h *markdownHost) Language() string                        { return h.a.prefs.Interface.Language }
func (h *markdownHost) Viewport() kit.ViewportProfile           { return h.a.viewport }
func (h *markdownHost) RuntimeReady() bool                      { return h.a.winLifecycle.runtimeReady }
func (h *markdownHost) InvalidateAllWindows()                   { h.a.invalidateAllWindows() }
func (h *markdownHost) MotionDisabled(c *ui.Context) bool       { return h.a.agentMotionDisabled(c) }
func (h *markdownHost) ThemePalette(dark bool, base kit.Palette) kit.Palette {
	return h.a.themePalette(dark, base)
}
func (h *markdownHost) ChatTones(t *ui.Theme, p kit.Palette) markdownui.Tones {
	tones := h.a.agentChatTones(t, p)
	surf := h.a.agentSurfaces(t, p)
	return markdownui.Tones{
		Secondary:     tones.Secondary,
		Tertiary:      tones.Tertiary,
		CardBg:        tones.CardBg,
		CardBorder:    tones.CardBorder,
		PopoverBg:     surf.PopoverBg,
		PopoverBorder: surf.PopoverBorder,
	}
}
func (h *markdownHost) MonoFontFamily() string                  { return h.a.monoFontFamily() }
func (h *markdownHost) ScaledCardMonoFont(base float32) float32 { return h.a.scaledCardMonoFont(base) }
func (h *markdownHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}
func (h *markdownHost) NormalizeServerID(serverID string) string { return normalizeServerID(serverID) }
func (h *markdownHost) CanOpenInLocalHostShell(sid string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(sid)
}
func (h *markdownHost) StageCommandInWorkspaceTerminal(sourceBlockID, rawCommand string) string {
	return h.a.stageCommandInWorkspaceTerminal(sourceBlockID, rawCommand)
}
func (h *markdownHost) LoadMarkdownImage(serverID, baseDir, rawDest string) *markdownui.ImageThumb {
	thumb := h.a.toolCards().LoadMarkdownImage(serverID, baseDir, rawDest)
	if thumb == nil {
		// A file on a computer that is not connected failed; an address this
		// app does not load at all is only its name.
		sid := normalizeServerID(serverID)
		if !h.a.gwMgr().HasControlBackendFor(sid) &&
			len(resolveMarkdownImageCandidatesForFS(rawDest, baseDir, h.a.gwMgr().UsesGatewayFS(sid))) > 0 {
			return &markdownui.ImageThumb{Failure: kit.ImageFailureUnreachable}
		}
		return nil
	}
	return markdownThumb(thumb)
}
func (h *markdownHost) LoadWebPicture(address string) *markdownui.ImageThumb {
	return markdownThumb(h.a.toolCards().LoadWebPicture(address))
}
func (h *markdownHost) RetryWebPicture(address string) { h.a.toolCards().RetryWebPicture(address) }

func markdownThumb(thumb *chat.AgentThumbEntry) *markdownui.ImageThumb {
	if thumb == nil {
		return nil
	}
	return &markdownui.ImageThumb{
		Src:     thumb.Src,
		OK:      thumb.OK,
		Loading: thumb.Loading,
		Failure: thumb.Failure,
		Raw:     thumb,
	}
}
func (h *markdownHost) RetryMarkdownImage(serverID, baseDir, rawDest string) {
	h.a.toolCards().RetryMarkdownImage(serverID, baseDir, rawDest)
}
func (h *markdownHost) OpenImagePreview(images []markdownui.PreviewImage, index int) {
	h.a.openImagePreviewSet(len(images), index, func(i int) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
		thumb := images[i].Load()
		if thumb == nil {
			return mediaui.ImagePreviewOpenOpts{}, mediaui.PictureUnavailable
		}
		if thumb.Loading {
			return mediaui.ImagePreviewOpenOpts{}, mediaui.PictureLoading
		}
		raw, _ := thumb.Raw.(*chat.AgentThumbEntry)
		return h.a.imagePreviewOfThumb(images[i].Label, raw, nil)
	})
}
func (h *markdownHost) OpenVideoPreview(req markdownui.VideoPreviewRequest) {
	h.a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
		Title:      req.Title,
		Path:       req.Path,
		ModTime:    req.ModTime,
		Size:       req.Size,
		BlockID:    req.BlockID,
		BaseDir:    req.BaseDir,
		Borrowed:   req.Borrowed,
		FromInline: req.FromInline,
	})
}
func (h *markdownHost) IsVideoPlayerInLightbox(player *ui.VideoPlayer) bool {
	return h.a.media().IsVideoPlayerInLightbox(player)
}
func (h *markdownHost) DetachInlineVideoIfBorrowed(player *ui.VideoPlayer) {
	h.a.media().DetachInlineVideoIfBorrowed(player)
}
func (h *markdownHost) OpenFilePreviewFromBlock(blockID, baseDir, path, serverID string) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: path, ServerID: serverID})
}
func (h *markdownHost) PauseExplorerVideoPreviews() { h.a.explorer().PauseAllVideoPreviews() }
func (h *markdownHost) StopAudioPlayback()          { h.a.voice().StopAudioPlayback() }
func (h *markdownHost) ResolvedAudioSource(serverID, source string) string {
	return h.a.voice().ResolvedAudioSource(serverID, source)
}
func (h *markdownHost) RemoteAudioLoading(serverID, source string) bool {
	return h.a.voice().RemoteAudioLoading(serverID, source)
}
func (h *markdownHost) AudioPlaybackState(source string) (active, playing bool, pos, dur time.Duration) {
	active, playing, pos, dur, _ = h.a.voice().AudioPlaybackState(source)
	return active, playing, pos, dur
}
func (h *markdownHost) AudioDurationMeta(source string) time.Duration {
	return h.a.voice().ProbeAudioMeta(source).Duration
}
func (h *markdownHost) ToggleAudioPlaybackForServer(serverID, source string) {
	h.a.voice().ToggleAudioPlaybackForServer(serverID, source)
}
func (h *markdownHost) SeekAudioPlayback(frac float64) { h.a.voice().SeekAudioPlayback(frac) }

// stageCommandInWorkspaceTerminal reuses an open terminal split pane belonging
// to the active session/window (or opens a new terminal split pane if none is
// open), focuses the terminal, and fills rawCommand without pressing Enter.
func (a *app) stageCommandInWorkspaceTerminal(sourceBlockID, rawCommand string) string {
	cmd := strings.TrimRight(rawCommand, "\r\n")
	if strings.TrimSpace(cmd) == "" {
		return ""
	}

	wl := a.wsCtrl().EnsureLayout()
	win := wl.WindowContainingBlock(sourceBlockID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	if win == nil {
		return ""
	}
	wl.ActiveWindowID = win.ID

	sourceBlk := wl.Blocks[sourceBlockID]
	var chatBlk *UIBlock
	if sourceBlk != nil && sourceBlk.Kind == blockKindAgentChat {
		chatBlk = sourceBlk
	} else {
		chatBlk = a.chatCtrl().PrimaryChatBlockInWindow(win)
	}

	var parentSessionID string
	if chatBlk != nil && chatBlk.SessionID != "" {
		if sess, ok := a.chatCtrl().AgentFindSession(chatBlk.SessionID); ok && sess.IsHiddenChild() {
			parentSessionID = a.companion().RootCompanionParentID(sess.ID)
		}
	}

	singleChat := a.wsCtrl().CountPrimaryChatBlocksInWindow(win) <= 1
	canReuse := func(candidate *UIBlock) bool {
		if candidate == nil || candidate.Kind != blockKindTerminal {
			return false
		}
		if chatBlk != nil {
			if owned, _ := a.wsCtrl().BlockBelongsToChatSlot(win, candidate, chatBlk, chatBlk.SessionID, singleChat); owned {
				return true
			}
			if parentSessionID != "" && firstNonEmptyString(candidate.OwnerSessionID, candidate.AgentSessionID) == parentSessionID {
				return true
			}
			return false
		}
		if sourceBlk != nil {
			return a.blockWorkspaceServerID(candidate) == a.blockWorkspaceServerID(sourceBlk)
		}
		return true
	}

	var tiled *WindowLayer
	for _, l := range win.Layers {
		if l != nil && l.Kind == layerKindTiled {
			tiled = l
			break
		}
	}
	var tiledIDs []string
	if tiled != nil {
		kit.CollectLeafBlockIDs(tiled.Layout, &tiledIDs)
	}

	var termBlk *UIBlock
	if focused := wl.Blocks[win.FocusedBlockID]; canReuse(focused) {
		for _, l := range win.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, focused.ID) {
				l.Minimized = false
				termBlk = focused
				break
			}
		}
	}
	if termBlk == nil {
		for _, id := range tiledIDs {
			if cand := wl.Blocks[id]; canReuse(cand) {
				termBlk = cand
				break
			}
		}
	}
	if termBlk == nil {
		for _, l := range win.Layers {
			if l == nil || l.Kind != layerKindFloating {
				continue
			}
			var ids []string
			kit.CollectLeafBlockIDs(l.Layout, &ids)
			for _, id := range ids {
				if cand := wl.Blocks[id]; canReuse(cand) {
					l.Minimized = false
					termBlk = cand
					break
				}
			}
			if termBlk != nil {
				break
			}
		}
	}

	if termBlk == nil {
		anchorID := sourceBlockID
		if anchorID == "" || !slices.Contains(tiledIDs, anchorID) {
			if chatBlk != nil && slices.Contains(tiledIDs, chatBlk.ID) {
				anchorID = chatBlk.ID
			} else if slices.Contains(tiledIDs, win.FocusedBlockID) {
				anchorID = win.FocusedBlockID
			} else if len(tiledIDs) > 0 {
				anchorID = tiledIDs[len(tiledIDs)-1]
			}
		}
		if anchorID == "" {
			return ""
		}
		direction := "horizontal"
		if len(tiledIDs) >= 2 && tiled.Layout != nil && tiled.Layout.Direction == "horizontal" {
			direction = "vertical"
		}
		newID := wl.SplitBlockWithPercent(anchorID, direction, blockKindTerminal, kit.GoldenSplitPct)
		if newID == "" {
			return ""
		}
		termBlk = wl.Blocks[newID]
		if termBlk == nil {
			return ""
		}
		anchorBlk := wl.Blocks[anchorID]
		if chatBlk != nil {
			anchorBlk = chatBlk
		}
		a.initTerminalBlockDefaults(termBlk, anchorBlk)
	}

	win.FocusedBlockID = termBlk.ID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != termBlk.ID {
		win.ZoomedBlockID = ""
	}
	a.term.StageInput(termBlk.ID, cmd, false, true)
	return termBlk.ID
}

func (a *app) worktreeUI() *worktreeui.Controller {
	if a.subsystems.worktree == nil {
		a.subsystems.worktree = worktreeui.NewController(&worktreeHost{a: a})
	}
	return a.subsystems.worktree
}

type worktreeHost struct {
	a *app
}

func (h *worktreeHost) LocalServerID() string { return localServerID }
func (h *worktreeHost) SplitServerEntityID(id string) (string, string) {
	return splitServerEntityID(id)
}
func (h *worktreeHost) DraftState() *worktreeui.DraftState { return &h.a.chatCtrl().State.WtPrefsA }
func (h *worktreeHost) OrphanConfirm() *worktreeui.OrphanConfirm {
	return &h.a.chatCtrl().State.MediaModals.OrphanWTConfirm
}
func (h *worktreeHost) SelectedRepos(projectID string) []string {
	if h.a.chatCtrl().State.WtPrefsB.SelectedReposByProject == nil {
		return nil
	}
	return h.a.chatCtrl().State.WtPrefsB.SelectedReposByProject[projectID]
}
func (h *worktreeHost) SetSelectedRepos(projectID string, repos []string) {
	if h.a.chatCtrl().State.WtPrefsB.SelectedReposByProject == nil {
		h.a.chatCtrl().State.WtPrefsB.SelectedReposByProject = make(map[string][]string)
	}
	h.a.chatCtrl().State.WtPrefsB.SelectedReposByProject[projectID] = repos
}
func (h *worktreeHost) FindSession(sessionID string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(sessionID)
}
func (h *worktreeHost) FindSessionAny(sessionID string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSessionAny(sessionID)
}
func (h *worktreeHost) AllSessions() ([]agentproto.Session, []agentproto.Session) {
	return h.a.chatCtrl().State.Index.Sessions, h.a.chatCtrl().State.Index.ArchivedSessions
}
func (h *worktreeHost) SidebarSessionGroups() map[string]string {
	return h.a.chatCtrl().AgentSidebarSessionGroups()
}
func (h *worktreeHost) FindProject(projectID string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(projectID)
}
func (h *worktreeHost) PaneBranches(blockID, rootPath string) worktreeui.BranchList {
	td := h.a.paneTD(blockID, false)
	if td == nil {
		return worktreeui.BranchList{}
	}
	out := worktreeui.BranchList{Loading: td.wsGitA.BranchesLoading, Err: td.wsGitA.BranchesErr}
	if td.wsGitA.BranchesRoot != rootPath {
		return out // the branches of the project shown before
	}
	for _, b := range td.wsGitA.Branches {
		if !b.Remote && strings.TrimSpace(b.Name) != "" {
			out.Branches = append(out.Branches, b)
		}
	}
	return out
}
func (h *worktreeHost) OpenBranchesPopover(c *ui.Context, blockID string) {
	h.a.threadDetails().OpenWorkspacePopover(c, blockID, "branches")
}
func (h *worktreeHost) LoadBranches(blockID, rootPath string) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || rootPath == "" {
		return
	}
	td := h.a.paneTD(blockID, true)
	h.a.threadDetails().LoadWorkspacePopoverBranches(blockID, td.tdState(), h.a.chatCtrl().FilesServerID(blockID), rootPath)
}
func (h *worktreeHost) OnCheckoutPRResult(blockID, _ string, branch, _ string, err error) {
	if cur := h.a.paneTD(blockID, false); cur != nil {
		cur.wsGitA.CheckoutBusy = false
		if err != nil {
			cur.wsGitA.BranchesErr = err.Error()
		} else {
			cur.wsGitA.BranchesErr = ""
			cur.wsGitA.BranchQuery = ""
			cur.closeAllTDMenus()
			h.a.shell().QueueToast("success", h.a.msg().WorkspaceBranchSwitchedTitle(), branch)
		}
	}
}
func (h *worktreeHost) OnRebindPane(blockID, wtPath, branch string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.WtPicker.Mode = agentproto.WorkspaceStrategyExistingWorktree
		pv.WtPicker.ExistingPath = wtPath
		pv.WtPicker.ExistingBranch = branch
	}
	if td := h.a.paneTD(blockID, true); td != nil {
		td.wsGitA.BranchHold = branch
		td.wsGitA.BranchHoldUntil = time.Now().Add(4 * time.Second)
		td.closeAllTDMenus()
	}
}
func (h *worktreeHost) RestoreSetupDraft(blockID, prompt string, atts []string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil && strings.TrimSpace(prompt) != "" {
		pv.Draft = prompt
		pv.Attachments = append([]string(nil), atts...)
	}
}
func (h *worktreeHost) ActivateOrOpenTerminalByID(terminalID string) {
	wl := h.a.wsCtrl().EnsureLayout()
	for _, b := range wl.Blocks {
		if b != nil && b.Kind == blockKindTerminal && b.TerminalID == terminalID {
			if win := wl.WindowContainingBlock(b.ID); win != nil {
				wl.ActiveWindowID = win.ID
				win.FocusedBlockID = b.ID
			}
			h.a.invalidateAllWindows()
			return
		}
	}
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	anchorID := win.FocusedBlockID
	if anchorID == "" {
		return
	}
	newID := wl.SplitBlockSideWithPercent(anchorID, "down", blockKindTerminal, kit.GoldenSplitPct)
	if newID == "" {
		return
	}
	if termBlk := wl.Blocks[newID]; termBlk != nil {
		termBlk.TerminalID = terminalID
		win.FocusedBlockID = termBlk.ID
		h.a.term.MarkPendingFocus(termBlk.ID, false)
		h.a.invalidateAllWindows()
	}
}
func (h *worktreeHost) ArchiveSession(sessionID string) {
	h.a.chatCtrl().AgentArchiveSession(sessionID)
}
func (h *worktreeHost) ArchiveSessions(sessionIDs []string) {
	h.a.chatCtrl().AgentArchiveSessions(sessionIDs)
}
func (h *worktreeHost) DeleteSession(sessionID string) {
	h.a.chatCtrl().AgentDeleteSessionWithResult(sessionID, nil)
}
func (h *worktreeHost) CallAgentRPCWithGeneration(ctx context.Context, serverID, method string, params, out any) error {
	_, _, err := h.a.gwMgr().CallAgentRPCWithGeneration(ctx, serverID, method, params, out)
	return err
}
func (h *worktreeHost) BeginSettingsFetch() bool {
	if h.a.settings.Worktrees.Loading {
		return true
	}
	h.a.settings.Worktrees.Loading = true
	return false
}
func (h *worktreeHost) EndSettingsFetch() { h.a.settings.Worktrees.Loading = false }
func (h *worktreeHost) SyncHydratedWorktreeDraft(serverID string, settings agentproto.WorktreeSettings) {
	h.a.settings.SyncHydratedWorktreeDraft(serverID, settings)
}
func (h *worktreeHost) RunOnMain(fn func())                { mygo.RunOnMain(fn) }
func (h *worktreeHost) MonoFontFamily() string             { return h.a.monoFontFamily() }
func (h *worktreeHost) MotionDisabled(c *ui.Context) bool  { return h.a.agentMotionDisabled(c) }
func (h *worktreeHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *worktreeHost) Msg() locales.Messages              { return h.a.msg() }
func (h *worktreeHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}
func (h *worktreeHost) QueueErrorToast(err error) { h.a.shell().QueueErrorToast(err) }
func (h *worktreeHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, desktopMaxW float32) bool {
	sheet, _ := h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, desktopMaxW)
	return sheet
}
func (h *worktreeHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts worktreeui.AdaptivePanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet:         opts.Sheet,
		BorderColor:   opts.BorderColor,
		DesktopRadius: opts.DesktopRadius,
		TopPad:        opts.TopPad,
		HorizPad:      opts.HorizPad,
		BottomPad:     opts.BottomPad,
	})
}
func (h *worktreeHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
func (h *worktreeHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }

var _ worktreeui.Host = (*worktreeHost)(nil)
