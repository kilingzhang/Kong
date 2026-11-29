package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
	"kong/locales"
)

func (a *app) remoteDesktop() *remotedesktop.Controller {
	if a.subsystems.remoteHostsUI.rd == nil {
		a.subsystems.remoteHostsUI.rd = remotedesktop.New(&remoteDesktopHost{a: a})
	}
	return a.subsystems.remoteHostsUI.rd
}

type remoteDesktopHost struct {
	a *app
}

func (h *remoteDesktopHost) StateDir() string { return h.a.server.cfg.StateDir }

func (h *remoteDesktopHost) RemoteHostsSnapshot() []kongproto.HostRecord {
	return h.a.remoteHostsSnapshot()
}

func (h *remoteDesktopHost) HostConnSnapshot(hostID string) (remotedesktop.HostConnInfo, bool) {
	conn, ok := h.a.remoteConnSnapshot(hostID)
	if !ok {
		return remotedesktop.HostConnInfo{}, false
	}
	return remotedesktop.HostConnInfo{
		ActiveEndpoint: conn.activeEndpoint,
		IrohPathKind:   conn.irohPathKind,
		Connected:      conn.connected,
		Connecting:     conn.connecting,
	}, true
}

func (h *remoteDesktopHost) ClientLabel() string { return h.a.remoteClientLabel() }

func (h *remoteDesktopHost) LocalNetSnapshot() meshconn.LocalNetSnapshot {
	if h.a != nil && !h.a.isDesktopPlatform() {
		if svc := h.a.ensureAppleCloudService(); svc != nil {
			if np, ok := svc.(cloudNetSnapshotProvider); ok {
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
	_ = h.a.fetchICloudPeerHosts(ctx)
}

func (h *remoteDesktopHost) AskpassHandlerForHost(hostID, label string) sshaskpass.PromptHandler {
	return h.a.subsystems.sshPrompts.HandlerForHost(hostID, label)
}

func (h *remoteDesktopHost) P2PDialFor(rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error) {
	return h.a.hostTransportDialer(rec, ep)
}

func (h *remoteDesktopHost) IngressHostSnapshot() remotedesktop.IngressHostSnapshot {
	h.a.gw.mu.RLock()
	store := h.a.gw.bootstrapStore
	activeID := strings.TrimSpace(h.a.gw.activeGatewayID)
	activeLabel := strings.TrimSpace(h.a.gw.activeGatewayLabel)
	h.a.gw.mu.RUnlock()
	return remotedesktop.IngressHostSnapshot{
		Store:          store,
		ActiveID:       activeID,
		ActiveLabel:    activeLabel,
		ServerHostID:   strings.TrimSpace(h.a.server.status.HostID),
		ServerLabel:    h.a.server.status.HostLabel,
		ServerNodeCard: h.a.server.status.NodeCard,
		ServerTLSFP:    h.a.server.status.Network.TLSFingerprint,
		ServerIrohURL:  h.a.server.status.Network.IrohRelayURL,
	}
}

func (h *remoteDesktopHost) HostEnrichmentSnapshot() remotedesktop.HostEnrichmentSnapshot {
	h.a.gw.mu.RLock()
	store := h.a.gw.bootstrapStore
	hostsCopy := slices.Clone(h.a.gw.hosts)
	h.a.gw.mu.RUnlock()

	h.a.subsystems.cloudMesh.mu.Lock()
	regCopy := slices.Clone(h.a.subsystems.cloudMesh.registry)
	h.a.subsystems.cloudMesh.mu.Unlock()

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
	h.a.gw.mu.Lock()
	store := h.a.gw.bootstrapStore
	for i := range h.a.gw.hosts {
		cur := &h.a.gw.hosts[i]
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
	h.a.gw.mu.Unlock()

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
	}
}

func (h *remoteDesktopHost) IsDesktopPlatform() bool { return h.a.isDesktopPlatform() }
func (h *remoteDesktopHost) PhoneWorkspace() bool    { return h.a.compactNavA.phoneWorkspace }

func (h *remoteDesktopHost) ViewportSize(c *ui.Context) (float32, float32) {
	vp := h.a.viewport
	if c != nil && (vp.WindowW <= 0 || vp.WindowH <= 0) {
		vp = h.a.updateViewportProfile(c)
	}
	return vp.WindowW, vp.WindowH
}

func (h *remoteDesktopHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *remoteDesktopHost) TouchControlSize(c *ui.Context, desktop float32) float32 {
	return h.a.touchControlSize(c, desktop)
}
func (h *remoteDesktopHost) ThemePalette(dark bool, base kit.Palette) kit.Palette {
	return h.a.themePalette(dark, base)
}
func (h *remoteDesktopHost) PostHubUIUpdate(fn func()) { h.a.postHubUIUpdate(fn) }
func (h *remoteDesktopHost) RunHubUIUpdate(fn func())  { h.a.runHubUIUpdate(fn) }
func (h *remoteDesktopHost) DeferInvalidate() bool {
	return h.a.subsystems.uiDispatch.deferInvalidate()
}
func (h *remoteDesktopHost) InvalidateAllWindows()           { h.a.invalidateAllWindows() }
func (h *remoteDesktopHost) BlurFocusedInputs(c *ui.Context) { h.a.blurFocusedInputs(c) }
func (h *remoteDesktopHost) MarkVisibleActiveSessionRead()   { h.a.markVisibleActiveSessionRead() }
func (h *remoteDesktopHost) OpenSettingsCategory(id string)  { h.a.openSettingsCategory(id) }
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

func (h *remoteDesktopHost) BindAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, cfg remotedesktop.AdaptiveDialogConfig) (bool, float32, bool) {
	sheet, bodyMaxH := h.a.configureAdaptiveDialog(c, backdrop, panel, cfg.MaxWidth)
	h.a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{
		sheet:         sheet,
		borderColor:   cfg.BorderColor,
		desktopRadius: cfg.DesktopRadius,
		topPad:        cfg.TopPad,
		horizPad:      cfg.HorizPad,
		bottomPad:     cfg.BottomPad,
	})
	dismissed := h.a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{
		key:         cfg.Key,
		sheet:       sheet,
		open:        cfg.Open,
		onDismiss:   cfg.OnDismiss,
		baseAlpha:   cfg.BaseAlpha,
		borderColor: cfg.BorderColor,
	})
	return sheet, bodyMaxH, dismissed
}

func (h *remoteDesktopHost) WorkspaceAnchorBlockID() string {
	if h.a == nil || h.a.layout == nil {
		return ""
	}
	win := h.a.layout.activeWindow()
	if win == nil {
		return ""
	}
	if win.FocusedBlockID != "" && h.a.layout.Blocks[win.FocusedBlockID] != nil {
		return win.FocusedBlockID
	}
	if chat := h.a.primaryChatBlockInWindow(win); chat != nil {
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
	sid, _, _, _ := h.a.agentBlockEffectiveServerAndRoot(blk)
	return sid
}

func (h *remoteDesktopHost) EnsureEmbeddedTab(anchorBlockID, title string) (string, string, bool) {
	rpID := h.a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		return "", "", false
	}
	rp := h.a.ensureRightPanelPane(rpID)
	var surf *rightPanelSurface
	for _, existing := range rp.surfaces {
		if existing.Kind == rpKindRemoteDesktop {
			surf = existing
			surf.Title = title
			break
		}
	}
	if surf == nil {
		rp.nextSurfSeq++
		surf = &rightPanelSurface{
			ID:    fmt.Sprintf("rps-%d", rp.nextSurfSeq),
			Kind:  rpKindRemoteDesktop,
			Title: title,
		}
		rp.surfaces = append(rp.surfaces, surf)
	}
	rp.activeSurfaceID = surf.ID
	rp.revealSurfaceID = surf.ID
	return rpID, surf.ID, true
}

func (h *remoteDesktopHost) DetachEmbeddedTab(rpID, surfID string) {
	if h.a == nil || rpID == "" || surfID == "" || h.a.paneMaps.rightPanels == nil {
		return
	}
	rp := h.a.paneMaps.rightPanels[rpID]
	if rp == nil {
		return
	}
	idx := -1
	for i, s := range rp.surfaces {
		if s.ID == surfID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	rp.surfaces = append(rp.surfaces[:idx], rp.surfaces[idx+1:]...)
	if rp.activeSurfaceID == surfID {
		if len(rp.surfaces) == 0 {
			rp.activeSurfaceID = ""
		} else if idx < len(rp.surfaces) {
			rp.activeSurfaceID = rp.surfaces[idx].ID
		} else {
			rp.activeSurfaceID = rp.surfaces[len(rp.surfaces)-1].ID
		}
	}
	if len(rp.surfaces) == 0 {
		h.a.closeEmptyRightPanel(rpID)
	}
}

func (h *remoteDesktopHost) IsEmbeddedTabVisible(rpID, surfID string) bool {
	if h.a == nil || h.a.layout == nil || rpID == "" || surfID == "" {
		return false
	}
	rp := h.a.paneMaps.rightPanels[rpID]
	if rp == nil || rp.activeSurfaceID != surfID {
		return false
	}
	win := h.a.layout.windowContainingBlock(rpID)
	if win == nil {
		return false
	}
	return win.ZoomedBlockID == "" || win.ZoomedBlockID == rpID
}

func (h *remoteDesktopHost) IsEmbeddedTabFocused(rpID string) bool {
	if h.a == nil || h.a.layout == nil || rpID == "" {
		return false
	}
	if h.a.agent.paletteNav.paletteOpen || h.a.settings.Window.InWindowOpen {
		return false
	}
	win := h.a.layout.windowContainingBlock(rpID)
	return win != nil && win.FocusedBlockID == rpID
}

func (h *remoteDesktopHost) FocusEmbeddedTab(rpID string) bool {
	if h.a == nil || h.a.layout == nil || rpID == "" {
		return false
	}
	if win := h.a.layout.windowContainingBlock(rpID); win != nil && win.FocusedBlockID != rpID {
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
func (h *remoteDesktopHost) AddQuickInput(label, text string)   { h.a.addRDQuickInput(label, text) }
func (h *remoteDesktopHost) RemoveQuickInput(id string)         { h.a.removeRDQuickInput(id) }
func (h *remoteDesktopHost) IsToolbarItemHidden(id string) bool { return h.a.isRDToolbarItemHidden(id) }
func (h *remoteDesktopHost) ToggleToolbarItemHidden(id string)  { h.a.toggleRDToolbarItemHidden(id) }
