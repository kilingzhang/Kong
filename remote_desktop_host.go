package main

import (
	"context"
	"fmt"
	"kong/internal/ui/workspace"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
	settingsui "kong/internal/ui/settings"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/locales"
)

func (a *app) remoteDesktop() *remotedesktop.Controller {
	if a.subsystems.remoteDesktop == nil {
		a.subsystems.remoteDesktop = remotedesktop.New(&remoteDesktopHost{a: a})
	}
	return a.subsystems.remoteDesktop
}

type remoteDesktopHost struct {
	a *app
}

func (h *remoteDesktopHost) StateDir() string { return h.a.server.Cfg.StateDir }

func (h *remoteDesktopHost) RemoteHostsSnapshot() []kongproto.HostRecord {
	return h.a.gwMgr().RemoteHostsSnapshot()
}

func (h *remoteDesktopHost) HostConnSnapshot(hostID string) (remotedesktop.HostConnInfo, bool) {
	conn, ok := h.a.gwMgr().RemoteConnSnapshot(hostID)
	if !ok {
		return remotedesktop.HostConnInfo{}, false
	}
	return remotedesktop.HostConnInfo{
		ActiveEndpoint: conn.ActiveEndpoint,
		IrohPathKind:   conn.IrohPathKind,
		Connected:      conn.Connected,
		Connecting:     conn.Connecting,
	}, true
}

func (h *remoteDesktopHost) ClientLabelLookup() func(context.Context) string {
	return h.a.gwMgr().RemoteClientLabelLookup()
}

func (h *remoteDesktopHost) LocalNetSnapshot() meshconn.LocalNetSnapshot {
	if h.a != nil && !h.a.wsCtrl().IsDesktopPlatform() {
		if svc := h.a.cloudMesh().EnsureService(); svc != nil {
			if np, ok := svc.(cloudmesh.NetSnapshotProvider); ok {
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				st, err := np.CurrentNetwork(ctx)
				cancel()
				if err == nil {
					return meshconn.LocalNetSnapshot{
						HasAnyNetwork:  st.HasAnyNetwork,
						HasLAN:         st.HasLAN,
						TailscaleReady: st.TailscaleReady,
						PathSignature:  st.PathSignature,
					}
				}
			}
		}
	}
	return meshconn.DetectLocalNetSnapshot()
}

func (h *remoteDesktopHost) FetchICloudPeerHosts(ctx context.Context) {
	_ = h.a.cloudMesh().FetchPeerHosts(ctx)
}

func (h *remoteDesktopHost) AskpassHandlerForHost(hostID, label string) sshaskpass.PromptHandler {
	return h.a.subsystems.devices.SSHPrompts.HandlerForHost(hostID, label)
}

func (h *remoteDesktopHost) P2PDialFor(rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error) {
	return h.a.gwMgr().HostTransportDialer(rec, ep)
}

func (h *remoteDesktopHost) IngressHostSnapshot() remotedesktop.IngressHostSnapshot {
	h.a.gw.Mu.RLock()
	store := h.a.gw.BootstrapStore
	activeID := strings.TrimSpace(h.a.gw.ActiveGatewayID)
	activeLabel := strings.TrimSpace(h.a.gw.ActiveGatewayLabel)
	h.a.gw.Mu.RUnlock()
	return remotedesktop.IngressHostSnapshot{
		Store:          store,
		ActiveID:       activeID,
		ActiveLabel:    activeLabel,
		ServerHostID:   strings.TrimSpace(h.a.server.Status.HostID),
		ServerLabel:    h.a.server.Status.HostLabel,
		ServerNodeCard: h.a.server.Status.NodeCard,
		ServerTLSFP:    h.a.server.Status.Network.TLSFingerprint,
		ServerIrohURL:  h.a.server.Status.Network.IrohRelayURL,
	}
}

func (h *remoteDesktopHost) HostEnrichmentSnapshot() remotedesktop.HostEnrichmentSnapshot {
	h.a.gw.Mu.RLock()
	store := h.a.gw.BootstrapStore
	hostsCopy := slices.Clone(h.a.gw.Hosts)
	h.a.gw.Mu.RUnlock()

	regCopy := h.a.cloudMesh().RegistrySnapshot()

	cloudEntries := make([]remotedesktop.CloudHostEntry, len(regCopy))
	for i, e := range regCopy {
		cloudEntries[i] = remotedesktop.CloudHostEntry{
			HostID:          e.HostID,
			Label:           e.Label,
			Endpoints:       e.Endpoints,
			TLSFingerprint:  e.TLSFingerprint,
			IrohRelayURL:    e.IrohRelayURL,
			IrohDirectAddrs: e.IrohDirectAddrs,
			Token:           e.Token,
			RelayURL:        e.RelayURL,
			Card:            e.Card,
		}
	}
	return remotedesktop.HostEnrichmentSnapshot{
		Store:         store,
		GatewayHosts:  hostsCopy,
		CloudRegistry: cloudEntries,
	}
}

func (h *remoteDesktopHost) PersistPairedHost(rec kongproto.HostRecord) {
	if h.a == nil || strings.TrimSpace(rec.Token) == "" {
		return
	}
	h.a.gw.Mu.Lock()
	store := h.a.gw.BootstrapStore
	for i := range h.a.gw.Hosts {
		cur := &h.a.gw.Hosts[i]
		if (rec.HostID != "" && strings.EqualFold(cur.HostID, rec.HostID)) ||
			(rec.ID != "" && strings.EqualFold(cur.ID, rec.ID)) {
			cur.Token = strings.TrimSpace(rec.Token)
			if strings.TrimSpace(cur.RelayURL) == "" && strings.TrimSpace(rec.RelayURL) != "" {
				cur.RelayURL = strings.TrimSpace(rec.RelayURL)
			}
			if strings.TrimSpace(cur.TLSFingerprint) == "" && strings.TrimSpace(rec.TLSFingerprint) != "" {
				cur.TLSFingerprint = strings.TrimSpace(rec.TLSFingerprint)
			}
		}
	}
	h.a.gw.Mu.Unlock()

	if store != nil {
		gwID := kit.FirstNonEmptyString(strings.TrimSpace(rec.ID), strings.TrimSpace(rec.HostID))
		if gwID != "" {
			_ = store.Put(gateway.BootstrapGateway{
				ID:              gwID,
				HostID:          strings.TrimSpace(rec.HostID),
				Label:           strings.TrimSpace(rec.Label),
				Endpoints:       slices.Clone(rec.Endpoints),
				TLSFingerprint:  strings.TrimSpace(rec.TLSFingerprint),
				IrohRelayURL:    strings.TrimSpace(rec.IrohRelayURL),
				IrohDirectAddrs: slices.Clone(rec.IrohDirectAddrs),
				Card:            rec.Card,
				Source:          kit.FirstNonEmptyString(strings.TrimSpace(rec.Source), "paired"),
				Token:           strings.TrimSpace(rec.Token),
				RelayURL:        strings.TrimSpace(rec.RelayURL),
			})
		}
		return
	}
	if gw := h.a.gateway(); gw != nil {
		saveRec := rec
		saveRec.Token = strings.TrimSpace(rec.Token)
		saveRec.RelayURL = strings.TrimSpace(rec.RelayURL)
		saveRec.TLSFingerprint = strings.TrimSpace(rec.TLSFingerprint)
		mgr := h.a.gwMgr()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var out kongproto.HostsPutOutput
			if _, err := gw.CallNode(ctx, "", "hosts.put", kongproto.HostsPutInput{Host: saveRec}, &out); err == nil && (len(out.Hosts) > 0 || out.Hash != "") && mgr != nil {
				mgr.RunHubUIUpdate(func() {
					mgr.ApplyHostsListOutput(kongproto.HostsListOutput{
						Hosts: out.Hosts,
						Hash:  out.Hash,
					})
				})
			}
		}()
	}
}

func (h *remoteDesktopHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *remoteDesktopHost) PhoneWorkspace() bool    { return h.a.wsCtrl().NavA.PhoneWorkspace }

func (h *remoteDesktopHost) ViewportSize(c *ui.Context) (float32, float32) {
	vp := h.a.viewport
	if c != nil && (vp.WindowW <= 0 || vp.WindowH <= 0) {
		vp = h.a.wsCtrl().UpdateViewportProfile(c)
	}
	return vp.WindowW, vp.WindowH
}

func (h *remoteDesktopHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *remoteDesktopHost) TouchControlSize(c *ui.Context, desktop float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, desktop)
}
func (h *remoteDesktopHost) ThemePalette(dark bool, base kit.Palette) kit.Palette {
	return h.a.themePalette(dark, base)
}
func (h *remoteDesktopHost) PostHubUIUpdate(fn func()) { h.a.postHubUIUpdate(fn) }
func (h *remoteDesktopHost) RunHubUIUpdate(fn func())  { h.a.gwMgr().RunHubUIUpdate(fn) }
func (h *remoteDesktopHost) DeferInvalidate() bool {
	return h.a.shell().Dispatch.DeferInvalidate()
}
func (h *remoteDesktopHost) InvalidateAllWindows()           { h.a.invalidateAllWindows() }
func (h *remoteDesktopHost) BlurFocusedInputs(c *ui.Context) { h.a.wsCtrl().BlurFocusedInputs(c) }
func (h *remoteDesktopHost) MarkVisibleActiveSessionRead() {
	h.a.chatCtrl().MarkVisibleActiveSessionRead()
}
func (h *remoteDesktopHost) OpenSettingsCategory(id string) {
	h.a.settingsCtrl().OpenSettingsCategory(id)
}
func (h *remoteDesktopHost) CloseInWindowSettings() {
	if h.a.settings.Window.InWindowOpen {
		h.a.settings.Window.InWindowOpen = false
	}
}
func (h *remoteDesktopHost) MainWindow() *mygo.Window      { return h.a.win }
func (h *remoteDesktopHost) DedicatedWindow() *mygo.Window { return h.a.winLifecycle.desktopWin }
func (h *remoteDesktopHost) SettingsWindow() *mygo.Window  { return h.a.winLifecycle.settingsWin }
func (h *remoteDesktopHost) OpenDedicatedWindow(title string) bool {
	return h.a.openRemoteDesktopWindow(title)
}
func (h *remoteDesktopHost) CloseDedicatedWindow()      { h.a.closeRemoteDesktopWindow() }
func (h *remoteDesktopHost) ToggleDedicatedFullScreen() { h.a.toggleRemoteDesktopFullScreen() }
func (h *remoteDesktopHost) IsDedicatedFullScreen() bool {
	return h.a.isRemoteDesktopFullScreen()
}
func (h *remoteDesktopHost) ResizeDedicatedWindowToAspect(frameW, frameH int) {
	h.a.resizeRemoteDesktopWindowToAspect(frameW, frameH)
}
func (h *remoteDesktopHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}

func (h *remoteDesktopHost) BindAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, cfg remotedesktop.AdaptiveDialogConfig) (bool, float32, bool) {
	sheet, bodyMaxH := h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, cfg.MaxWidth)
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet:         sheet,
		BorderColor:   cfg.BorderColor,
		DesktopRadius: cfg.DesktopRadius,
		TopPad:        cfg.TopPad,
		HorizPad:      cfg.HorizPad,
		BottomPad:     cfg.BottomPad,
	})
	dismissed := h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key:              cfg.Key,
		Sheet:            sheet,
		Open:             cfg.Open,
		OnDismiss:        cfg.OnDismiss,
		BaseAlpha:        cfg.BaseAlpha,
		BorderColor:      cfg.BorderColor,
		DragHeaderHeight: cfg.DragHeaderHeight,
		TrackUnderlay:    cfg.TrackUnderlay,
	})
	return sheet, bodyMaxH, dismissed
}

func (h *remoteDesktopHost) WorkspaceAnchorBlockID() string {
	if h.a == nil || h.a.layout == nil {
		return ""
	}
	win := h.a.layout.ActiveWindow()
	if win == nil {
		return ""
	}
	if win.FocusedBlockID != "" && h.a.layout.Blocks[win.FocusedBlockID] != nil {
		return win.FocusedBlockID
	}
	if chat := h.a.chatCtrl().PrimaryChatBlockInWindow(win); chat != nil {
		return chat.ID
	}
	return ""
}

func (h *remoteDesktopHost) BlockServerID(blockID string) string {
	if h.a == nil || h.a.layout == nil || blockID == "" {
		return ""
	}
	blk := h.a.layout.Blocks[blockID]
	if blk == nil {
		return ""
	}
	sid, _, _, _ := h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
	return sid
}

func (h *remoteDesktopHost) EnsureEmbeddedTab(anchorBlockID, title string) (string, string, bool) {
	rpID := h.a.wsCtrl().EnsureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		return "", "", false
	}
	rp := h.a.wsCtrl().EnsureRightPanelPane(rpID)
	var surf *rightPanelSurface
	for _, existing := range rp.Surfaces {
		if existing.Kind == rpKindRemoteDesktop {
			surf = existing
			surf.Title = title
			break
		}
	}
	if surf == nil {
		rp.NextSurfSeq++
		surf = &rightPanelSurface{
			ID:    fmt.Sprintf("rps-%d", rp.NextSurfSeq),
			Kind:  rpKindRemoteDesktop,
			Title: title,
		}
		rp.Surfaces = append(rp.Surfaces, surf)
	}
	rp.ActiveSurfaceID = surf.ID
	rp.RevealSurfaceID = surf.ID
	return rpID, surf.ID, true
}

func (h *remoteDesktopHost) DetachEmbeddedTab(rpID, surfID string) {
	if h.a == nil || rpID == "" || surfID == "" || h.a.wsCtrl().RightPanels == nil {
		return
	}
	rp := h.a.wsCtrl().RightPanels[rpID]
	if rp == nil {
		return
	}
	idx := -1
	for i, s := range rp.Surfaces {
		if s.ID == surfID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	rp.Surfaces = append(rp.Surfaces[:idx], rp.Surfaces[idx+1:]...)
	if rp.ActiveSurfaceID == surfID {
		if len(rp.Surfaces) == 0 {
			rp.ActiveSurfaceID = ""
		} else if idx < len(rp.Surfaces) {
			rp.ActiveSurfaceID = rp.Surfaces[idx].ID
		} else {
			rp.ActiveSurfaceID = rp.Surfaces[len(rp.Surfaces)-1].ID
		}
	}
	if len(rp.Surfaces) == 0 {
		h.a.wsCtrl().CloseEmptyRightPanel(rpID)
	}
}

func (h *remoteDesktopHost) IsEmbeddedTabVisible(rpID, surfID string) bool {
	if h.a == nil || h.a.layout == nil || rpID == "" || surfID == "" {
		return false
	}
	rp := h.a.wsCtrl().RightPanels[rpID]
	if rp == nil || rp.ActiveSurfaceID != surfID {
		return false
	}
	win := h.a.layout.WindowContainingBlock(rpID)
	if win == nil {
		return false
	}
	return win.ZoomedBlockID == "" || win.ZoomedBlockID == rpID
}

func (h *remoteDesktopHost) IsEmbeddedTabFocused(rpID string) bool {
	if h.a == nil || h.a.layout == nil || rpID == "" {
		return false
	}
	if h.a.chatCtrl().State.PaletteNav.PaletteOpen || h.a.settings.Window.InWindowOpen {
		return false
	}
	win := h.a.layout.WindowContainingBlock(rpID)
	return win != nil && win.FocusedBlockID == rpID
}

func (h *remoteDesktopHost) FocusEmbeddedTab(rpID string) bool {
	if h.a == nil || h.a.layout == nil || rpID == "" {
		return false
	}
	if win := h.a.layout.WindowContainingBlock(rpID); win != nil && win.FocusedBlockID != rpID {
		win.FocusedBlockID = rpID
		return true
	}
	return false
}

func (h *remoteDesktopHost) Msg() locales.Messages                { return h.a.msg() }
func (h *remoteDesktopHost) Tx(c *ui.Context) locales.Messages    { return h.a.tx(c) }
func (h *remoteDesktopHost) EffectiveLocale(c *ui.Context) string { return h.a.effectiveLocale(c) }
func (h *remoteDesktopHost) MaxFPS() int                          { return h.a.prefs.RemoteDesktop.MaxFPS }
func (h *remoteDesktopHost) SetMaxFPS(fps int) {
	h.a.prefs.RemoteDesktop.MaxFPS = fps
	h.a.preferencesChanged()
}
func (h *remoteDesktopHost) QuickInputs() []remotedesktop.QuickInput {
	src := h.a.prefs.RemoteDesktop.QuickInputs
	out := make([]remotedesktop.QuickInput, len(src))
	for i, q := range src {
		out[i] = remotedesktop.QuickInput{ID: q.ID, Label: q.Label, Text: q.Text}
	}
	return out
}
func (h *remoteDesktopHost) AddQuickInput(label, text string) {
	if h.a.prefs.RemoteDesktop.AddQuickInput(label, text) {
		h.a.preferencesChanged()
	}
}
func (h *remoteDesktopHost) RemoveQuickInput(id string) {
	h.a.prefs.RemoteDesktop.RemoveQuickInput(id)
	h.a.preferencesChanged()
}
func (h *remoteDesktopHost) IsToolbarItemHidden(id string) bool {
	return h.a.prefs.RemoteDesktop.IsToolbarItemHidden(id)
}
func (h *remoteDesktopHost) ToggleToolbarItemHidden(id string) {
	if h.a.prefs.RemoteDesktop.ToggleToolbarItemHidden(id) {
		h.a.preferencesChanged()
	}
}
func (h *remoteDesktopHost) CloseWindowAction() string {
	return prefs.NormalizeRemoteDesktopCloseAction(h.a.prefs.RemoteDesktop.CloseWindowAction)
}
func (h *remoteDesktopHost) KeepBackgroundFullFPS() bool {
	return h.a.prefs.RemoteDesktop.KeepBackgroundFullFPS
}
func (h *remoteDesktopHost) SetKeepBackgroundFullFPS(enabled bool) {
	if h.a.prefs.RemoteDesktop.KeepBackgroundFullFPS == enabled {
		return
	}
	h.a.prefs.RemoteDesktop.KeepBackgroundFullFPS = enabled
	h.a.preferencesChanged()
}
func (h *remoteDesktopHost) AutoPiPOnMinimize() bool {
	return h.a.prefs.RemoteDesktop.AutoPiPOnMinimize
}

func (a *app) shortcuts() *shortcutsui.Controller {
	if a.subsystems.shortcuts == nil {
		a.subsystems.shortcuts = shortcutsui.New(&shortcutsHost{a: a})
	}
	return a.subsystems.shortcuts
}

func (a *app) executeShortcut(id string) bool      { return a.shortcuts().Execute(id) }
func (a *app) shortcutDisplayFor(id string) string { return a.shortcuts().DisplayFor(id) }

// shortcutSettingsDidNavigate must run after settings navigation or history.
func (a *app) shortcutSettingsDidNavigate() {
	a.shortcuts().SettingsDidNavigate()
}

type shortcutsHost struct {
	a *app
}

func (h *shortcutsHost) Prefs() *prefs.Preferences            { return &h.a.prefs }
func (h *shortcutsHost) Messages() locales.Messages           { return h.a.msg() }
func (h *shortcutsHost) EffectiveLocale(c *ui.Context) string { return h.a.effectiveLocale(c) }
func (h *shortcutsHost) PreferencesChanged()                  { h.a.preferencesChanged() }
func (h *shortcutsHost) ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	return h.a.applyTheme(c)
}
func (h *shortcutsHost) MainWindow() *mygo.Window { return h.a.win }
func (h *shortcutsHost) IsAuxiliaryWindow(target *mygo.Window) bool {
	return target == h.a.winLifecycle.settingsWin || target == h.a.settings.ThemeEditor.Editor
}
func (h *shortcutsHost) IsToolsCategoryActive() bool {
	a := h.a
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.winLifecycle.settingsWin {
		return a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) && settingsui.Categories[a.settings.Nav.Selected].ID == "tools"
	}
	return !a.winLifecycle.runtimeReady && a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) && settingsui.Categories[a.settings.Nav.Selected].ID == "tools"
}
func (h *shortcutsHost) IsShortcutsSubpageActive() bool {
	return h.a.settings.Nav.Selected == settingsui.CategoryIndex("general") && h.a.settings.Nav.Subpage == "shortcuts"
}
func (h *shortcutsHost) OpenSettings() { h.a.openSettings() }
func (h *shortcutsHost) OpenDiagnosticsSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	h.a.openSettings()
}
func (h *shortcutsHost) OpenShortcutsSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("general"))
	h.a.settings.NavigateSubpage("shortcuts")
	h.a.openSettings()
}
func (h *shortcutsHost) OpenUpdateSettings()            { h.a.shell().OpenUpdateSettings() }
func (h *shortcutsHost) ToggleSidebar()                 { h.a.wsCtrl().ToggleSidebar() }
func (h *shortcutsHost) FocusSidebarSearch() bool       { return h.a.chatCtrl().FocusSidebarSearch() }
func (h *shortcutsHost) NavigateHistory(delta int) bool { return h.a.chatCtrl().NavigateHistory(delta) }
func (h *shortcutsHost) TriggerNewSession()             { h.a.chatCtrl().TriggerShortcutNewSession() }
func (h *shortcutsHost) ToggleActiveOrSelectedPin() bool {
	return h.a.chatCtrl().ToggleActiveOrSelectedPin()
}
func (h *shortcutsHost) ToggleQuickPalette(cmd bool) { h.a.sidebarUI().ToggleQuickPalette(cmd) }
func (h *shortcutsHost) ToggleScreensaver()          { h.a.shell().ToggleScreensaver() }
func (h *shortcutsHost) ToggleLayoutGuides()         { h.a.shell().ToggleLayoutGuides() }
func (h *shortcutsHost) CheckUpdatesInteractive(w *mygo.Window) {
	h.a.shell().CheckForUpdatesInteractive(w)
}
func (h *shortcutsHost) AcceptOrInstallUpdate(w *mygo.Window) {
	h.a.shell().AcceptOrInstallUpdate(w)
}
func (h *shortcutsHost) AcceptUpdateWhenIdle(w *mygo.Window) {
	h.a.shell().AcceptUpdateWhenIdle(w)
}
func (h *shortcutsHost) ShowUpdateStatus()              { h.a.shell().ShowUpdateStatus() }
func (h *shortcutsHost) CreationOpenSession(v bool)     { h.a.creation.OpenSession(v) }
func (h *shortcutsHost) CreationOpenWorkshop()          { h.a.creation.OpenWorkshop() }
func (h *shortcutsHost) UsageToggle()                   { h.a.usage.Toggle() }
func (h *shortcutsHost) UsageHandleCloseShortcut() bool { return h.a.usage.HandleCloseShortcut() }
func (h *shortcutsHost) VersionClipboardText(fb string) string {
	return h.a.shell().VersionClipboardText(fb)
}
func (h *shortcutsHost) DebugSummaryClipboardText() string {
	return h.a.shell().DebugSummaryClipboardText()
}
func (h *shortcutsHost) ClientStateConfigPath() string { return gateway.ClientStateConfigPath() }
func (h *shortcutsHost) ActionBlockedToast(title, body string) {
	h.a.shell().ActionBlockedToast(title, body)
}
func (h *shortcutsHost) ContentFontSizeFloat() float64 { return h.a.contentFontSizeFloat() }
func (h *shortcutsHost) InvalidateAllWindows()         { h.a.invalidateAllWindows() }
func (h *shortcutsHost) RefreshMain()                  { h.a.refreshMain() }
func (h *shortcutsHost) CycleRightPanelSurface(delta int) bool {
	return h.a.wsCtrl().CycleFocusedRightPanelSurface(delta)
}
func (h *shortcutsHost) HasActiveTerminalBlock() bool {
	blk, _ := h.a.activeTerminalBlock()
	return blk != nil
}
func (h *shortcutsHost) PasteToActiveTerminal(readClipboard func() string) {
	if _, v := h.a.activeTerminalBlock(); v != nil && v.Term != nil {
		if text := readClipboard(); text != "" {
			v.Term.Paste(text)
		}
	}
}
func (h *shortcutsHost) FocusedBlockID() string {
	if win := h.a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil {
		return win.FocusedBlockID
	}
	return ""
}
func (h *shortcutsHost) BindConfigurationMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items []shortcutsui.MenuActionItem) {
	sheetItems := make([]kit.ActionSheetItem, len(items))
	for i, it := range items {
		sheetItems[i] = kit.ActionSheetItem{
			Label: it.Label, Icon: it.Icon, Destructive: it.Destructive, Run: it.Run,
		}
	}
	if kit.IsPhoneWorkspace(c) && h.a.wsCtrl().UseTouchUI(c) {
		h.a.wsCtrl().AttachAdaptiveMenuButton(c, p, btn, key, title, sheetItems)
		return
	}
	btn.PopoverMenuButton(func(m *ui.Menu) { workspace.PopulateUIMenuFromActions(m, sheetItems) })
}

func (h *shortcutsHost) TabNew() bool {
	a := h.a
	if wl := a.wsCtrl().EnsureLayout(); wl != nil {
		if win := wl.ActiveWindow(); win != nil {
			if blk := wl.Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == blockKindRightPanel {
				rp := a.wsCtrl().EnsureRightPanelPane(blk.ID)
				if len(rp.Surfaces) > 0 {
					rp.AddMenuOpen = !rp.AddMenuOpen
					rp.AddMenuHighlightIdx = -1
				} else {
					rp.AddMenuOpen = false
				}
				a.invalidateAllWindows()
				return true
			}
		}
	}
	if blk, _ := a.activeTerminalBlock(); blk != nil {
		a.openNewTerminalInWorkspace("tab", "")
	} else {
		a.wsCtrl().EnsureLayout().AddWindow(blockKindAgentChat)
		a.chatCtrl().RecordWorkspaceNav()
	}
	return true
}

func (h *shortcutsHost) TabClose() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	if len(wl.Windows) <= 1 {
		return false
	}
	if win := wl.ActiveWindow(); win != nil {
		wl.CloseWindow(win.ID)
		h.a.chatCtrl().SyncAgentAttachments()
		h.a.chatCtrl().RecordWorkspaceNav()
	}
	return true
}

func (h *shortcutsHost) TabCloseOthers() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || len(wl.Windows) <= 1 {
		return false
	}
	var closeIDs []string
	for _, w := range wl.Windows {
		if w.ID != win.ID {
			closeIDs = append(closeIDs, w.ID)
		}
	}
	for _, wid := range closeIDs {
		wl.CloseWindow(wid)
	}
	h.a.chatCtrl().SyncAgentAttachments()
	h.a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) CycleWorkspaceTab(delta int) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	if len(wl.Windows) <= 1 {
		return false
	}
	idx := slices.IndexFunc(wl.Windows, func(w *WorkspaceWindow) bool { return w.ID == wl.ActiveWindowID })
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta + len(wl.Windows)) % len(wl.Windows)
	wl.ActiveWindowID = wl.Windows[next].ID
	if blk := wl.Blocks[wl.Windows[next].FocusedBlockID]; blk != nil && blk.Kind == blockKindTerminal {
		h.a.term.MarkPendingFocus(blk.ID, true)
	}
	h.a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) SplitPane(side string) bool {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	anchor := wl.Blocks[win.FocusedBlockID]
	kind := blockKindAgentChat
	if anchor != nil && anchor.Kind == blockKindTerminal {
		kind = blockKindTerminal
	}
	splitPct := float32(50)
	if a.prefs.Interface.GoldenSplits {
		splitPct = kit.GoldenSplitPct
	}
	newID := wl.SplitBlockSideWithPercent(win.FocusedBlockID, side, kind, splitPct)
	if newID == "" {
		return false
	}
	if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
		wl.BalanceActiveWindow()
	}
	if kind == blockKindTerminal {
		a.initTerminalBlockDefaults(wl.Blocks[newID], anchor)
		a.term.MarkPendingFocus(newID, false)
	}
	a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) FocusPane(dir string) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	nextID := wl.FocusBlockInDirection(dir)
	if nextID == "" {
		return false
	}
	if blk := wl.Blocks[nextID]; blk != nil && blk.Kind == blockKindTerminal {
		h.a.term.MarkPendingFocus(blk.ID, true)
	}
	h.a.invalidateAllWindows()
	return true
}

func (h *shortcutsHost) FloatFocusedPane() bool {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	var anchor *UIBlock
	if win != nil {
		anchor = wl.Blocks[win.FocusedBlockID]
	}
	newID, copiedSrc := wl.ToggleFloatFocusedPane()
	if newID == "" {
		return false
	}
	if copiedSrc != nil {
		a.wsCtrl().InitFloatedBlockCopy(newID, copiedSrc)
	} else if blk := wl.Blocks[newID]; blk != nil && blk.Kind == blockKindTerminal {
		a.initTerminalBlockDefaults(blk, anchor)
		a.term.MarkPendingFocus(blk.ID, true)
	}
	a.chatCtrl().RecordWorkspaceNav()
	return true
}

func (h *shortcutsHost) NewFloatingPane() {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	kind := blockKindAgentChat
	if win != nil {
		if anchor := wl.Blocks[win.FocusedBlockID]; anchor != nil && anchor.Kind == blockKindTerminal {
			kind = blockKindTerminal
		}
	}
	if kind == blockKindTerminal {
		a.openNewTerminalInWorkspace("float", "")
	} else {
		wl.AddFloatingLayer(kind)
		a.chatCtrl().RecordWorkspaceNav()
	}
}

func (h *shortcutsHost) MinimizeFocusedFloating() bool {
	return h.a.wsCtrl().EnsureLayout().MinimizeFocusedFloating()
}
func (h *shortcutsHost) MinimizeAllFloating() bool {
	return h.a.wsCtrl().EnsureLayout().MinimizeAllFloating()
}
func (h *shortcutsHost) ZoomFocusedPane() bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	wl.ToggleZoom(win.FocusedBlockID)
	return true
}
func (h *shortcutsHost) ToggleTerminalSplit() bool {
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	return win != nil && h.a.wsCtrl().ToggleWorkspaceTerminalSplit(win.FocusedBlockID)
}
func (h *shortcutsHost) ToggleRightPanel() bool {
	win := h.a.wsCtrl().EnsureLayout().ActiveWindow()
	if win == nil {
		return false
	}
	h.a.wsCtrl().ToggleWorkspaceRightPanel(win.FocusedBlockID)
	return true
}
func (h *shortcutsHost) CloseFocusedPane() bool { return h.a.closeFocusedPane() }
func (h *shortcutsHost) BalanceActiveWindow() bool {
	return h.a.wsCtrl().EnsureLayout().BalanceActiveWindow()
}
func (h *shortcutsHost) ApplyGoldenRatio() bool {
	return h.a.wsCtrl().EnsureLayout().ApplyGoldenRatioActive()
}

func (h *shortcutsHost) CloseOtherPanes() bool {
	a := h.a
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	keepParentID := ""
	if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
		childSessID := ""
		if blk.Kind == blockKindAgentChat {
			if sess, ok := a.chatCtrl().AgentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
				childSessID = sess.ID
			}
		} else if blk.Kind == blockKindRightPanel {
			if scBlk := a.wsCtrl().ActiveRightPanelSideChatBlock(blk); scBlk != nil && scBlk.SessionID != "" {
				childSessID = scBlk.SessionID
			}
		}
		if childSessID != "" {
			rootID := a.companion().RootCompanionParentID(childSessID)
			if parent := a.chatCtrl().ChatBlockForSessionInWindow(win, rootID); parent != nil {
				keepParentID = parent.ID
			}
		}
	}
	return wl.CloseOtherBlocks(win.FocusedBlockID, keepParentID) > 0
}

func (h *shortcutsHost) HandleFindShortcut(op string) bool {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil {
		return false
	}
	switch blk.Kind {
	case blockKindTerminal:
		return h.a.term.HandleFindShortcut(blk.ID, op)
	case blockKindFilePreview:
		if h.a.explorer().HandlePreviewFindShortcut(blk.ID, op) {
			return true
		}
	}
	return false
}

// closeFocusedPane closes the active tab of a focused Right Panel (closing the
// Right Panel itself when its last tab closes), or closes the pane that has the
// focus in the active workspace window, and the workspace window with it when
// that was its last pane.
func (a *app) closeFocusedPane() bool {
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && blk.Kind == blockKindRightPanel && a.wsCtrl().CloseActiveRightPanelSurface(blk.ID) {
		return true
	}
	// Never close the sole draft primary chat pane and leave an orphaned Right Panel behind.
	if blk != nil && blk.Kind == blockKindAgentChat && !a.wsCtrl().IsCompanionBlock(blk) && blk.SessionID == "" && a.wsCtrl().CountPrimaryChatBlocksInWindow(win) == 1 {
		if rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, blk); rpBlk != nil {
			if a.wsCtrl().CloseActiveRightPanelSurface(rpBlk.ID) {
				return true
			}
			if wl.CloseBlock(rpBlk.ID) {
				win.FocusedBlockID = blk.ID
				a.chatCtrl().SyncAgentAttachments()
				a.chatCtrl().RecordWorkspaceNav()
				a.invalidateAllWindows()
				return true
			}
		}
	}
	isSideChat := blk != nil && (len(blk.SideChatTabs) > 0 || (blk.Kind == blockKindRightPanel && a.wsCtrl().RightPanelHasSideChat(blk.ID)))
	if blk != nil && !isSideChat {
		if sess, ok := a.chatCtrl().AgentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	if isSideChat {
		if !a.companion().CloseSideChatPaneBlock(blk.ID) {
			return false
		}
	} else if !wl.CloseBlock(win.FocusedBlockID) {
		return false
	} else {
		a.chatCtrl().SyncAgentAttachments()
	}
	a.chatCtrl().RecordWorkspaceNav()
	a.invalidateAllWindows()
	return true
}
