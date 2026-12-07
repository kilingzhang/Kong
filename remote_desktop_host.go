package main

import (
	"context"
	"fmt"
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
	activeLabel := kit.FirstDisplayHostLabel(h.a.gw.ActiveGatewayLabel)
	h.a.gw.Mu.RUnlock()
	return remotedesktop.IngressHostSnapshot{
		Store:          store,
		ActiveID:       activeID,
		ActiveLabel:    activeLabel,
		ServerHostID:   strings.TrimSpace(h.a.server.Status.HostID),
		ServerLabel:    kit.FirstDisplayHostLabel(h.a.server.Status.HostLabel),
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
			Label:           kit.FirstDisplayHostLabel(e.Label),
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
				Label:           kit.HostRecordDisplayLabel(rec),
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

const appleShareSecretService = "app.kong.appleshare"

func normalizeAppleShareSecretKey(hostKey string) string {
	return strings.ToLower(strings.TrimSpace(hostKey))
}

func (h *remoteDesktopHost) AppleSharePassword(hostKey string) string {
	key := normalizeAppleShareSecretKey(hostKey)
	if key == "" {
		return ""
	}
	raw, err := mygo.Secrets.Service(appleShareSecretService).Get(key)
	if err != nil || len(raw) == 0 {
		return ""
	}
	return string(raw)
}

func (h *remoteDesktopHost) SaveAppleSharePassword(hostKey, password string) error {
	key := normalizeAppleShareSecretKey(hostKey)
	if key == "" || password == "" {
		return nil
	}
	return mygo.Secrets.Service(appleShareSecretService).Set(key, []byte(password))
}

func (h *remoteDesktopHost) DeleteAppleSharePassword(hostKey string) error {
	key := normalizeAppleShareSecretKey(hostKey)
	if key == "" {
		return nil
	}
	err := mygo.Secrets.Service(appleShareSecretService).Delete(key)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "not found") {
		return nil
	}
	return err
}

func (h *remoteDesktopHost) SaveHostRemoteDesktopPrefs(rec kongproto.HostRecord) {
	if h == nil || h.a == nil {
		return
	}
	mode := rec.RemoteDesktopMode
	if mode != "" {
		mode = kongproto.NormalizeRemoteDesktopMode(mode)
	}
	addr := strings.TrimSpace(rec.AppleShareAddr)
	user := strings.TrimSpace(rec.AppleShareUser)

	var matched kongproto.HostRecord
	hasMatched := false
	h.a.gw.Mu.Lock()
	store := h.a.gw.BootstrapStore
	for i := range h.a.gw.Hosts {
		cur := &h.a.gw.Hosts[i]
		if (rec.HostID != "" && strings.EqualFold(cur.HostID, rec.HostID)) ||
			(rec.ID != "" && strings.EqualFold(cur.ID, rec.ID)) {
			if mode != "" {
				cur.RemoteDesktopMode = mode
			}
			if addr != "" {
				cur.AppleShareAddr = addr
			}
			if user != "" {
				cur.AppleShareUser = user
			}
			matched = *cur
			hasMatched = true
		}
	}
	h.a.gw.Mu.Unlock()

	if store != nil {
		gwID := kit.FirstNonEmptyString(strings.TrimSpace(rec.ID), strings.TrimSpace(rec.HostID))
		if gwID != "" {
			_ = store.Put(gateway.BootstrapGateway{
				ID:                gwID,
				HostID:            strings.TrimSpace(rec.HostID),
				Label:             kit.HostRecordDisplayLabel(rec),
				RemoteDesktopMode: mode,
				AppleShareAddr:    addr,
				AppleShareUser:    user,
			})
		}
		return
	}
	if !hasMatched && (mode != kongproto.RemoteDesktopModeAppleShare || addr == "") {
		return
	}
	saveRec := rec
	if hasMatched {
		saveRec = matched
	}
	if mode != "" {
		saveRec.RemoteDesktopMode = mode
	}
	if addr != "" {
		saveRec.AppleShareAddr = addr
	}
	if user != "" {
		saveRec.AppleShareUser = user
	}
	if gw := h.a.gateway(); gw != nil {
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
func (h *remoteDesktopHost) HasDedicatedWindow() bool {
	w := h.a.winLifecycle.desktopWin
	return w != nil && !w.IsDestroyed()
}
func (h *remoteDesktopHost) OpenDedicatedWindow(title string) bool {
	return h.a.openRemoteDesktopWindow(title)
}
func (h *remoteDesktopHost) CloseDedicatedWindow() { h.a.closeRemoteDesktopWindow() }
func (h *remoteDesktopHost) SetDedicatedWindowControlsHidden(hidden bool) {
	w := h.a.winLifecycle.desktopWin
	if w == nil || w.IsDestroyed() {
		return
	}
	if chrome := h.a.ensureWindowChrome(); chrome != nil {
		_ = chrome.SetControlsHidden(w, hidden)
	}
}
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
func (h *remoteDesktopHost) RecordDiagnostic(category, event string, fields map[string]any) {
	if h == nil || h.a == nil {
		return
	}
	if s := h.a.shell(); s != nil {
		s.RecordDiag(category, event, fields)
	}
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

func (h *remoteDesktopHost) AppQuitting() bool {
	return h.a.allowQuit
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
