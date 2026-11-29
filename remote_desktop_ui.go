package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/locales"
	"strings"
	"sync/atomic"
	"time"
)

// remoteDesktopPhase is what the shared desktop stage is doing right now.
// Every status, capture error, or pairing failure maps to one explicit state.
type remoteDesktopPhase int

const (
	remoteDesktopIdle remoteDesktopPhase = iota
	remoteDesktopConnecting
	remoteDesktopReady
	remoteDesktopStreaming
	remoteDesktopUnsupported
	remoteDesktopNeedsEncryption
	remoteDesktopPermissionNeeded
	remoteDesktopNeedsRestart
	remoteDesktopNeedsPairing
	remoteDesktopRemoteDisabled
	remoteDesktopError
)

const (
	remoteDesktopPressSlop = float32(6)
	remoteDesktopLongPress = 450 * time.Millisecond
)

const (
	rdQualityHigh     = "high"
	rdQualityBalanced = "balanced"
	rdQualityLow      = "low"
)

// remoteDesktopFrame is one media frame handed from the reader goroutine to
// the main thread, where the hardware decoder displays it.
type remoteDesktopFrame struct {
	codec     kongproto.RemoteHostCodec
	configure bool
	width     int
	height    int
	avcc      []byte
	fps       int
	data      []byte
	keyframe  bool
	pts       int64
	bitmap    *ui.Bitmap
	bitmapW   int
	bitmapH   int
}

type remoteDesktopState struct {
	open           bool
	connMeta       rdConnTargetState
	pickerOpen     bool
	gen            uint64
	recordID       string
	hostID         string
	label          string
	endpoints      []string
	phase          remoteDesktopPhase
	detail         string
	status         kongproto.RemoteHostStatus
	client         *kongrpc.Client
	stream         *kongrpc.RemoteHostStream
	decoder        rdDecoderSurfaceState
	svc            remoteview.Service
	surface        remoteview.Surface
	displays       []kongproto.RemoteHostDisplay
	displayModes   []kongproto.RemoteHostDisplayMode
	displayModesID uint32
	windows        []kongproto.RemoteHostWindow
	target         kongproto.RemoteHostTarget
	sessionID      string
	leaseID        string
	codec          kongproto.RemoteHostCodec
	quality        string
	pin            string
	code           string
	busy           bool
	leaseInput     rdLeaseInputState
	errText        string
	cursorClip     rdCursorClipboardState
	menusA         rdPopoverMenusState
	unlockUI       rdUnlockModalState
	viewportHUD    rdViewportTelemetryState
	switching      bool
	avDisplay      rdAVVirtualDisplayState
	appLib         rdAppLibraryState
	appStage       rdAppStageState
	appShot        rdAppScreenshotState
	softKB         rdSoftKeyboardState
	zoom           float64
}

const (
	rdTelemetryFlagHUDOrInfo uint32 = 1 << 0
	rdTelemetryFlagDebugHUD  uint32 = 1 << 1
)

func (st *remoteDesktopState) ensureTelemetryFlags() *atomic.Uint32 {
	if st.softKB.telemetryFlags == nil {
		st.softKB.telemetryFlags = &atomic.Uint32{}
	}
	return st.softKB.telemetryFlags
}

func (st *remoteDesktopState) syncTelemetryFlags() {
	if st.softKB.telemetryFlags == nil {
		return
	}
	var bits uint32
	if st.unlockUI.showDebugHUD || st.menusA.infoMenuOpen {
		bits |= rdTelemetryFlagHUDOrInfo
	}
	if st.unlockUI.showDebugHUD {
		bits |= rdTelemetryFlagDebugHUD
	}
	st.softKB.telemetryFlags.Store(bits)
}

func closeRemoteHostStreamAsync(stream *kongrpc.RemoteHostStream) {
	if stream == nil {
		return
	}
	go func() {
		_ = stream.Close()
	}()
}

func closeKongClientAsync(client *kongrpc.Client) {
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		client.Close(ctx)
	}()
}

func (st *remoteDesktopState) reset() {
	gen := st.gen + 1
	*st = remoteDesktopState{gen: gen}
}

func (st *remoteDesktopState) closeMenus() {
	st.menusA.infoMenuOpen = false
	st.menusA.targetMenuOpen = false
	st.menusA.clipMenuOpen = false
	st.menusA.cmdMenuOpen = false
	st.menusA.mobileSheetOpen = false
}

func (st *remoteDesktopState) needsCleanup() bool {
	return st.open || st.hostID != "" || st.client != nil || st.stream != nil || st.svc != nil || st.sessionID != "" || len(st.softKB.windowOff) > 0
}

func (st *remoteDesktopState) clearVideoSurface() {
	if st.svc != nil {
		_ = st.svc.SetVisible(false)
		_ = st.svc.Reset()
	}
	st.decoder.svcVisible = false
	st.decoder.decoderConfigured = false
	st.decoder.hasDecodedFrame = false
	st.surface = nil
	st.decoder.frameW, st.decoder.frameH = 0, 0
}

// teardownLocal drops every local handle without blocking the main thread.
func (st *remoteDesktopState) teardownLocal() {
	st.teardownLocalWith(true)
}

// teardownLocalWith drops local stream/video/UI handles and optionally closes
// the client asynchronously. Passing closeClient=false lets a background
// cleanup goroutine send host release/stop RPCs before closing the client.
func (st *remoteDesktopState) teardownLocalWith(closeClient bool) {
	if st.avDisplay.virtualResizeTimer != nil {
		st.avDisplay.virtualResizeTimer.Stop()
		st.avDisplay.virtualResizeTimer = nil
	}
	if st.stream != nil {
		closeRemoteHostStreamAsync(st.stream)
		st.stream = nil
	}
	if st.softKB.telemetryFlags != nil {
		st.softKB.telemetryFlags.Store(0)
	}
	if st.svc != nil {
		if st.decoder.audioSvc != nil {
			st.decoder.audioSvc.Store(nil)
		}
		_ = st.svc.SetAudioEnabled(false)
		_ = st.svc.SetVisible(false)
		_ = st.svc.Reset()
		_ = st.svc.Close()
		st.svc = nil
	}
	st.decoder.svcVisible = false
	st.decoder.decoderConfigured = false
	st.decoder.hasDecodedFrame = false
	st.surface = nil
	st.decoder.jpeg = nil
	st.decoder.frameW, st.decoder.frameH = 0, 0
	st.decoder.measuredFPS = 0
	st.viewportHUD.frameDecoded, st.viewportHUD.frameDrops = 0, 0
	st.viewportHUD.rttMs = 0
	st.viewportHUD.rttUs = 0
	st.viewportHUD.hasRTT = false
	st.viewportHUD.decodeMs = 0
	st.viewportHUD.bitrateBps = 0
	st.viewportHUD.shownFPS = 0
	st.viewportHUD.stutters = 0
	st.viewportHUD.stutterTimeline = nil
	st.cursorClip.dropHover = false
	st.appShot.occluded = false
	st.appShot.occlusionGen++
	st.appShot.aspectSized = false
	st.softKB.hasLastInteraction = false
	st.viewportHUD.pointerLocked = false
	st.viewportHUD.pointerLockDesired = false
	st.viewportHUD.zoomMode = false
	if st.client != nil {
		client := st.client
		st.client = nil
		if closeClient {
			closeKongClientAsync(client)
		}
	}
	st.leaseID = ""
	st.sessionID = ""
	st.leaseInput.acquiringLease = false
	st.leaseInput.pendingInputs = nil
	st.leaseInput.pendingClipboardSync = false
	st.leaseInput.pressActive = false
	st.leaseInput.pressDragged = false
	st.appStage.pressAppScroll = false
	remoteDesktopDismissAppScreenshot(st)
}

func remoteDesktopPhaseForError(err error) (remoteDesktopPhase, string) {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongproto.ErrCodeRemoteHostUnsupported:
			return remoteDesktopUnsupported, apiErr.Message
		case kongproto.ErrCodePermissionRequired, kongproto.ErrCodePermissionDenied:
			return remoteDesktopPermissionNeeded, apiErr.Message
		case kongproto.ErrCodePermissionNeedsRestart:
			return remoteDesktopNeedsRestart, apiErr.Message
		case kongproto.ErrCodeRemoteDisabled:
			return remoteDesktopRemoteDisabled, apiErr.Message
		case kongproto.ErrCodeDesktopIdentityRequired, kongproto.ErrCodeInvalidTicket:
			return remoteDesktopNeedsPairing, apiErr.Message
		}
	}
	return remoteDesktopError, err.Error()
}

// remoteDesktopLetterbox fits a frame of frameW x frameH inside a view of
// viewW x viewH, centered, and reports the painted rectangle.
func remoteDesktopLetterbox(viewW, viewH float32, frameW, frameH int) (x, y, w, h float32) {
	if viewW <= 0 || viewH <= 0 || frameW <= 0 || frameH <= 0 {
		return 0, 0, viewW, viewH
	}
	scale := viewW / float32(frameW)
	if s := viewH / float32(frameH); s < scale {
		scale = s
	}
	w = float32(frameW) * scale
	h = float32(frameH) * scale
	x = (viewW - w) / 2
	y = (viewH - h) / 2
	return x, y, w, h
}

func (a *app) remoteDesktopState() *remoteDesktopState {
	return &a.subsystems.remoteHostsUI.desktop
}

func (a *app) remoteDesktopApply(gen uint64, fn func(*remoteDesktopState)) {
	a.postHubUIUpdate(func() {
		st := a.remoteDesktopState()
		if !st.open || st.gen != gen {
			return
		}
		fn(st)
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateRemoteDesktopWindow()
	})
}

func (a *app) invalidateRemoteDesktopWindow() {
	if a.subsystems.uiDispatch.deferInvalidate() {
		return
	}
	if w := a.remoteDesktopWindow(); w != nil && !w.IsDestroyed() {
		w.Invalidate()
		return
	}
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopWindow() *mygo.Window {
	if a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() {
		return a.winLifecycle.desktopWin
	}
	st := a.remoteDesktopState()
	if st.connMeta.openInSettings && a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && a.winLifecycle.settingsWin.IsVisible() {
		return a.winLifecycle.settingsWin
	}
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && a.winLifecycle.settingsWin.IsVisible() {
		return a.winLifecycle.settingsWin
	}
	return nil
}

func (a *app) enabledRemoteHosts() []kongproto.HostRecord {
	var out []kongproto.HostRecord
	seenID := make(map[string]bool)
	seenHostID := make(map[string]bool)
	if ingress, ok := a.mobileIngressRemoteDesktopHost(); ok {
		out = append(out, ingress)
		if id := strings.ToLower(strings.TrimSpace(ingress.ID)); id != "" {
			seenID[id] = true
		}
		if hid := strings.ToLower(strings.TrimSpace(ingress.HostID)); hid != "" {
			seenHostID[hid] = true
		}
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if id := strings.ToLower(strings.TrimSpace(rec.ID)); id != "" && seenID[id] {
			continue
		}
		if hid := strings.ToLower(strings.TrimSpace(rec.HostID)); hid != "" && seenHostID[hid] {
			continue
		}
		out = append(out, a.enrichRemoteDesktopHostRecord(rec))
	}
	return out
}

func (a *app) sessionRemoteDesktopHost(blk *UIBlock) (kongproto.HostRecord, bool) {
	if a == nil || blk == nil {
		return kongproto.HostRecord{}, false
	}
	sid, _, _, _ := a.agentBlockEffectiveServerAndRoot(blk)
	sid = normalizeServerID(sid)
	if sid == "" || sid == localServerID {
		return a.mobileIngressRemoteDesktopHost()
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if rec.ID == sid || rec.HostID == sid {
			return a.enrichRemoteDesktopHostRecord(rec), true
		}
	}
	return kongproto.HostRecord{}, false
}

func (a *app) canQuickOpenRemoteDesktop(blk *UIBlock) bool {
	if _, ok := a.sessionRemoteDesktopHost(blk); ok {
		return true
	}
	return len(a.enabledRemoteHosts()) > 0
}

func (a *app) isRemoteDesktopActiveForBlock(blk *UIBlock) bool {
	st := a.remoteDesktopState()
	if !st.open {
		return false
	}
	if rec, ok := a.sessionRemoteDesktopHost(blk); ok {
		return st.recordID == rec.ID || (rec.HostID != "" && st.hostID == rec.HostID)
	}
	return true
}

func (a *app) remoteDesktopTooltipForBlock(tx locales.Messages, blk *UIBlock) string {
	if rec, ok := a.sessionRemoteDesktopHost(blk); ok {
		lbl := displayHostLabel(rec.Label)
		if lbl != "" {
			return tx.RemoteDesktopSessionHostTooltip(lbl)
		}
	}
	return tx.RemoteDesktopSessionTooltip()
}

func (a *app) isEmbeddedRemoteDesktop() bool {
	if a == nil {
		return false
	}
	st := a.remoteDesktopState()
	return st.open && st.connMeta.embeddedRPBlockID != "" && (a.winLifecycle.desktopWin == nil || a.winLifecycle.desktopWin.IsDestroyed())
}

func (a *app) isEmbeddedRemoteDesktopVisible() bool {
	if !a.isEmbeddedRemoteDesktop() || a.layout == nil {
		return false
	}
	st := a.remoteDesktopState()
	rp := a.paneMaps.rightPanels[st.connMeta.embeddedRPBlockID]
	if rp == nil || rp.activeSurfaceID != st.connMeta.embeddedSurfaceID {
		return false
	}
	win := a.layout.windowContainingBlock(st.connMeta.embeddedRPBlockID)
	if win == nil {
		return false
	}
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != st.connMeta.embeddedRPBlockID {
		return false
	}
	return true
}

func (a *app) isEmbeddedRemoteDesktopFocused() bool {
	if !a.isEmbeddedRemoteDesktopVisible() {
		return false
	}
	if a.agent.paletteNav.paletteOpen || a.settings.inWindowOpen {
		return false
	}
	st := a.remoteDesktopState()
	if st.pickerOpen {
		return false
	}
	win := a.layout.windowContainingBlock(st.connMeta.embeddedRPBlockID)
	return win != nil && win.FocusedBlockID == st.connMeta.embeddedRPBlockID
}

func (a *app) focusEmbeddedRemoteDesktop() {
	if !a.isEmbeddedRemoteDesktop() || a.layout == nil {
		return
	}
	st := a.remoteDesktopState()
	if win := a.layout.windowContainingBlock(st.connMeta.embeddedRPBlockID); win != nil && win.FocusedBlockID != st.connMeta.embeddedRPBlockID {
		win.FocusedBlockID = st.connMeta.embeddedRPBlockID
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
	}
}

func (a *app) detachEmbeddedRemoteDesktopTab(rpID, surfID string) {
	if a == nil || rpID == "" || surfID == "" || a.paneMaps.rightPanels == nil {
		return
	}
	rp := a.paneMaps.rightPanels[rpID]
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
		a.closeEmptyRightPanel(rpID)
	}
}

func (a *app) remoteDesktopWorkspaceAnchorBlockID() string {
	if a == nil || a.layout == nil {
		return ""
	}
	win := a.layout.activeWindow()
	if win == nil {
		return ""
	}
	if win.FocusedBlockID != "" && a.layout.Blocks[win.FocusedBlockID] != nil {
		return win.FocusedBlockID
	}
	if chat := a.primaryChatBlockInWindow(win); chat != nil {
		return chat.ID
	}
	return ""
}

func (a *app) openRemoteDesktopForBlock(blk *UIBlock) {
	anchorID := ""
	if blk != nil {
		anchorID = blk.ID
	}
	if anchorID == "" {
		anchorID = a.remoteDesktopWorkspaceAnchorBlockID()
	}
	if rec, ok := a.sessionRemoteDesktopHost(blk); ok {
		if a.isDesktopPlatform() && anchorID != "" {
			a.openRemoteDesktopHostEmbedded(rec, anchorID)
			return
		}
		a.openRemoteDesktopHostInWindow(rec, false)
		return
	}
	hosts := a.enabledRemoteHosts()
	switch len(hosts) {
	case 0:
		a.openSettingsCategory("devices")
	case 1:
		if a.isDesktopPlatform() && anchorID != "" {
			a.openRemoteDesktopHostEmbedded(hosts[0], anchorID)
			return
		}
		a.openRemoteDesktopHostInWindow(hosts[0], false)
	default:
		st := a.remoteDesktopState()
		st.connMeta.openInSettings = false
		st.connMeta.pickerTargetBlockID = anchorID
		st.pickerOpen = true
		a.invalidateAllWindows()
	}
}

func (a *app) openRemoteDesktopHost(rec kongproto.HostRecord) {
	if a.isDesktopPlatform() {
		if anchorID := a.remoteDesktopWorkspaceAnchorBlockID(); anchorID != "" {
			if a.settings.inWindowOpen {
				a.settings.inWindowOpen = false
			}
			a.openRemoteDesktopHostEmbedded(rec, anchorID)
			if a.win != nil && !a.win.IsDestroyed() {
				a.win.Show()
				a.win.Focus()
			}
			return
		}
	}
	inSettings := a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && a.winLifecycle.settingsWin.IsVisible()
	a.openRemoteDesktopHostInWindow(rec, inSettings)
}

func (a *app) openRemoteDesktopHostEmbedded(rec kongproto.HostRecord, anchorBlockID string) string {
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		a.openRemoteDesktopHostInWindow(rec, false)
		return ""
	}
	st := a.remoteDesktopState()
	if st.connMeta.embeddedRPBlockID != "" && st.connMeta.embeddedRPBlockID != rpID && st.connMeta.embeddedSurfaceID != "" {
		a.detachEmbeddedRemoteDesktopTab(st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	rp := a.ensureRightPanelPane(rpID)
	title := displayHostLabel(rec.Label)
	if title == "" {
		title = a.msg().RpSurfaceRemoteDesktop()
	}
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

	// Reuse the live stream when re-selecting the same already-open embedded host.
	if st.open && st.connMeta.embeddedRPBlockID == rpID && st.connMeta.embeddedSurfaceID == surf.ID &&
		(st.recordID == rec.ID || (rec.HostID != "" && st.hostID == rec.HostID)) &&
		(st.phase == remoteDesktopConnecting || st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
		st.pickerOpen = false
		st.connMeta.pickerTargetBlockID = ""
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
		return surf.ID
	}

	a.closeRemoteDesktopWindow()
	a.startRemoteDesktopHostSession(rec, false, rpID, surf.ID, false)
	return surf.ID
}

func (a *app) popOutRemoteDesktopToWindow() {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	prevRPID := st.connMeta.embeddedRPBlockID
	prevSurfID := st.connMeta.embeddedSurfaceID
	st.connMeta.embeddedRPBlockID = ""
	st.connMeta.embeddedSurfaceID = ""
	if prevRPID != "" && prevSurfID != "" {
		a.detachEmbeddedRemoteDesktopTab(prevRPID, prevSurfID)
	}
	_ = a.openRemoteDesktopWindow()
	a.bindRemoteDesktopLifecycle()
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
}

func (a *app) dockRemoteDesktopToRightPanel() {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	anchorID := a.remoteDesktopWorkspaceAnchorBlockID()
	if anchorID == "" {
		return
	}
	rpID := a.ensureWorkspaceRightPanelOpen(anchorID)
	if rpID == "" {
		return
	}
	if st.connMeta.embeddedRPBlockID != "" && st.connMeta.embeddedRPBlockID != rpID && st.connMeta.embeddedSurfaceID != "" {
		a.detachEmbeddedRemoteDesktopTab(st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	rp := a.ensureRightPanelPane(rpID)
	title := strings.TrimSpace(st.label)
	if title == "" {
		title = a.msg().RpSurfaceRemoteDesktop()
	}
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
	st.connMeta.embeddedRPBlockID = rpID
	st.connMeta.embeddedSurfaceID = surf.ID
	st.connMeta.openInSettings = false
	a.closeRemoteDesktopWindow()
	a.bindRemoteDesktopLifecycle()
	a.syncRemoteDesktopNativeInteraction()
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Show()
		a.win.Focus()
	}
	a.invalidateAllWindows()
}

func (a *app) openRemoteDesktopHostInWindow(rec kongproto.HostRecord, inSettings bool) {
	a.startRemoteDesktopHostSession(rec, inSettings, "", "", true)
}
