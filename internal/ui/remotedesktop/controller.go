// Active spec: docs/specs/remote-desktop-and-permissions.md
package remotedesktop

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"kong/locales"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Controller owns the interactive Remote Desktop stage, transport lifecycle, and input state.
type Controller struct {
	host         Host
	sessions     map[string]*remoteDesktopState
	sessionOrder []string
	activeKey    string
	// away is the side panel tab left behind while the screen is in its own
	// app or window.
	away rdPanelTab
	apps rdScreenApps
	// releases counts remote computers still being told of a disconnect.
	releases sync.WaitGroup
	idle     remoteDesktopState
	nextGen  uint64
	mini     rdMiniWindow
	// phoneShown is set while the phone's own screen for a computer is drawn,
	// which hides the clock.
	phoneShown, clockHidden bool
	// openRelay, when set, replaces the trip to Kong on the Mac in tests.
	openRelay func(ctx context.Context, rec kongproto.HostRecord) (net.Conn, error)
}

// New constructs a Remote Desktop feature controller backed by the given shell Host.
func New(host Host) *Controller {
	return &Controller{
		host:     host,
		sessions: make(map[string]*remoteDesktopState),
		mini: rdMiniWindow{workArea: func(r mygo.Rectangle) mygo.Rectangle {
			return mygo.Screen.DisplayMatching(r).WorkArea
		}},
	}
}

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
	// remoteDesktopNotYours: the computer does not count this device among
	// the user's devices.
	remoteDesktopNotYours
	remoteDesktopRemoteDisabled
	remoteDesktopAppleShareAuth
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
	streamGen      uint64
	leaseID        string
	codec          kongproto.RemoteHostCodec
	quality        string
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
	residency      rdResidencyState
	privacy        *rdPrivacyUIState
	apple          *rdAppleShareState
	phone          rdPhoneState
	zoom           float64
}

const (
	rdTelemetryFlagHUDOrInfo uint32 = 1 << 0
	rdTelemetryFlagDebugHUD  uint32 = 1 << 1
	rdTelemetryFlagActive    uint32 = 1 << 2
)

func (st *remoteDesktopState) ensureTelemetryFlags() *atomic.Uint32 {
	if st.softKB.telemetryFlags == nil {
		st.softKB.telemetryFlags = &atomic.Uint32{}
	}
	return st.softKB.telemetryFlags
}

func (st *remoteDesktopState) ensureAudioSvcPtr() *atomic.Pointer[remoteview.Service] {
	if st.decoder.audioSvc == nil {
		st.decoder.audioSvc = &atomic.Pointer[remoteview.Service]{}
	}
	return st.decoder.audioSvc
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
	if st.open && (st.appLib.miniMonitor.active || st.appShot.pipActive ||
		(!st.residency.parkedInBackground && !st.residency.occluded && (!st.residency.tierApplied || st.residency.tier != rdTierBackground))) {
		bits |= rdTelemetryFlagActive
	}
	st.softKB.telemetryFlags.Store(bits)
}

func (st *remoteDesktopState) clearOcclusion() {
	if st == nil {
		return
	}
	st.appShot.occlusionGen++
	st.appShot.occluded = false
	st.residency.occluded = false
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

func (st *remoteDesktopState) setParked(mode rdParkMode) {
	if st == nil {
		return
	}
	st.residency.parkMode = mode
	st.residency.parkedInBackground = mode != rdParkNone
}

func (st *remoteDesktopState) closeMenus() {
	st.menusA.infoMenuOpen = false
	st.menusA.targetMenuOpen = false
	st.menusA.clipMenuOpen = false
	st.menusA.cmdMenuOpen = false
	st.menusA.mobileSheetOpen = false
	st.phone.closePanel()
	if st.privacy != nil {
		st.privacy.menuOpen = false
	}
}

func (st *remoteDesktopState) ensurePrivacyUIState() *rdPrivacyUIState {
	if st == nil {
		return &rdPrivacyUIState{}
	}
	if st.privacy == nil {
		st.privacy = &rdPrivacyUIState{
			mode: kongproto.RemoteHostPrivacyOff,
			supportedModes: []kongproto.RemoteHostPrivacyMode{
				kongproto.RemoteHostPrivacyOff,
				kongproto.RemoteHostPrivacyCurtain,
				kongproto.RemoteHostPrivacyScreenOff,
			},
		}
	}
	return st.privacy
}

func (st *remoteDesktopState) needsCleanup() bool {
	return st.open || st.hostID != "" || st.client != nil || st.stream != nil || st.svc != nil || st.sessionID != "" || len(st.softKB.windowOff) > 0 || (st.apple != nil && st.apple.session != nil)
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
	st.decoder.videoBitmap = nil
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
	st.decoder.videoBitmap = nil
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
	st.cursorClip.pointerLock.release()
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
	st.teardownAppleShare()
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
		case kongproto.ErrCodeNotInDevices:
			return remoteDesktopNotYours, apiErr.Message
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

func (r *Controller) remoteDesktopState() *remoteDesktopState {
	if r == nil {
		return &remoteDesktopState{}
	}
	if r.activeKey != "" && r.sessions != nil {
		if st := r.sessions[r.activeKey]; st != nil {
			return st
		}
	}
	return &r.idle
}

func (r *Controller) remoteDesktopApply(gen uint64, fn func(*remoteDesktopState)) {
	r.host.PostHubUIUpdate(func() {
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen {
			return
		}
		fn(st)
		if r.isActiveSession(st) {
			r.syncRemoteDesktopNativeInteraction()
			r.invalidateRemoteDesktopWindow()
		} else {
			r.host.InvalidateAllWindows()
		}
	})
}

func (r *Controller) invalidateRemoteDesktopWindow() {
	if r.host.DeferInvalidate() {
		return
	}
	if w := r.remoteDesktopWindow(); w != nil && !w.IsDestroyed() {
		w.Invalidate()
		return
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) remoteDesktopWindow() *mygo.Window {
	if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
		return dw
	}
	st := r.remoteDesktopState()
	if sw := r.host.SettingsWindow(); st.connMeta.openInSettings && sw != nil && !sw.IsDestroyed() && sw.IsVisible() {
		return sw
	}
	if mw := r.host.MainWindow(); mw != nil && !mw.IsDestroyed() {
		return mw
	}
	if sw := r.host.SettingsWindow(); sw != nil && !sw.IsDestroyed() && sw.IsVisible() {
		return sw
	}
	return nil
}

func (r *Controller) enabledRemoteHosts() []kongproto.HostRecord {
	var out []kongproto.HostRecord
	seenID := make(map[string]bool)
	seenHostID := make(map[string]bool)
	records := r.host.RemoteHostsSnapshot()
	if ingress, ok := r.mobileIngressRemoteDesktopHost(); ok {
		if lbl := remoteDesktopRecordDisplayLabel(ingress); lbl == "" {
			for _, rec := range records {
				idMatch := ingress.ID != "" && strings.EqualFold(strings.TrimSpace(ingress.ID), strings.TrimSpace(rec.ID))
				hostMatch := ingress.HostID != "" && strings.EqualFold(strings.TrimSpace(ingress.HostID), strings.TrimSpace(rec.HostID))
				if idMatch || hostMatch {
					var cardLabel, cardHostname string
					if rec.Card != nil {
						cardLabel = rec.Card.Label
						cardHostname = rec.Card.Capabilities.Hostname
					}
					if lbl := kit.FirstDisplayHostLabel(rec.Label, cardLabel, cardHostname); lbl != "" {
						ingress.Label = lbl
						break
					}
				}
			}
		}
		out = append(out, ingress)
		if id := strings.ToLower(strings.TrimSpace(ingress.ID)); id != "" {
			seenID[id] = true
		}
		if hid := strings.ToLower(strings.TrimSpace(ingress.HostID)); hid != "" {
			seenHostID[hid] = true
		}
	}
	for _, rec := range records {
		if rec.Disabled {
			continue
		}
		if id := strings.ToLower(strings.TrimSpace(rec.ID)); id != "" && seenID[id] {
			continue
		}
		if hid := strings.ToLower(strings.TrimSpace(rec.HostID)); hid != "" && seenHostID[hid] {
			continue
		}
		out = append(out, r.enrichRemoteDesktopHostRecord(rec))
	}
	return out
}

func (r *Controller) sessionRemoteDesktopHost(blockID string) (kongproto.HostRecord, bool) {
	if r == nil || blockID == "" {
		return kongproto.HostRecord{}, false
	}
	sid := kit.NormalizeServerID(r.host.BlockServerID(blockID))
	if sid == "" || sid == kit.LocalServerID {
		return r.mobileIngressRemoteDesktopHost()
	}
	for _, rec := range r.host.RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if rec.ID == sid || rec.HostID == sid {
			return r.enrichRemoteDesktopHostRecord(rec), true
		}
	}
	return kongproto.HostRecord{}, false
}

func (r *Controller) canQuickOpenRemoteDesktop(blockID string) bool {
	if _, ok := r.sessionRemoteDesktopHost(blockID); ok {
		return true
	}
	return len(r.enabledRemoteHosts()) > 0
}

func (r *Controller) isRemoteDesktopActiveForBlock(blockID string) bool {
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		if _, a := r.screenAppFor(rec); a != nil {
			return true
		}
	}
	st := r.remoteDesktopState()
	if !st.open {
		return false
	}
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		return st.recordID == rec.ID || (rec.HostID != "" && st.hostID == rec.HostID)
	}
	return true
}

func (r *Controller) remoteDesktopTooltipForBlock(tx locales.Messages, blockID string) string {
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		lbl := remoteDesktopRecordDisplayLabel(rec)
		if lbl != "" {
			return tx.RemoteDesktopSessionHostTooltip(lbl)
		}
	}
	return tx.RemoteDesktopSessionTooltip()
}

func (r *Controller) isEmbeddedRemoteDesktop() bool {
	if r == nil {
		return false
	}
	st := r.remoteDesktopState()
	return st.open && st.connMeta.embeddedRPBlockID != "" && !r.host.HasDedicatedWindow()
}

func (r *Controller) isEmbeddedRemoteDesktopVisible() bool {
	if !r.isEmbeddedRemoteDesktop() {
		return false
	}
	st := r.remoteDesktopState()
	return r.host.IsEmbeddedTabVisible(st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
}

func (r *Controller) focusEmbeddedRemoteDesktop() {
	if !r.isEmbeddedRemoteDesktop() {
		return
	}
	st := r.remoteDesktopState()
	if r.host.FocusEmbeddedTab(st.connMeta.embeddedRPBlockID) {
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
	}
}

func (r *Controller) detachEmbeddedRemoteDesktopTab(rpID, surfID string) {
	if r == nil || rpID == "" || surfID == "" {
		return
	}
	r.host.DetachEmbeddedTab(rpID, surfID)
}

func (r *Controller) remoteDesktopWorkspaceAnchorBlockID() string {
	if r == nil {
		return ""
	}
	return r.host.WorkspaceAnchorBlockID()
}

func (r *Controller) openRemoteDesktopForBlock(blockID string) {
	anchorID := blockID
	if anchorID == "" {
		anchorID = r.remoteDesktopWorkspaceAnchorBlockID()
	}
	if r.screenInOwnWindow() {
		// Opening again from the main window shows that window; a host picked
		// by hand switches it.
		if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
			if st, _ := r.findSessionForRecord(rec); st != nil && r.isActiveSession(st) {
				r.restoreSessionVisibility(st)
				return
			}
			r.openRemoteDesktopHostInWindow(rec, false)
			return
		}
		if len(r.enabledRemoteHosts()) < 2 {
			r.restoreSessionVisibility(r.remoteDesktopState())
			return
		}
	}
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		r.openComputer(rec, anchorID)
		return
	}
	hosts := r.enabledRemoteHosts()
	switch len(hosts) {
	case 0:
		r.host.OpenSettingsCategory("devices")
	case 1:
		r.openComputer(hosts[0], anchorID)
	default:
		r.openHostPicker(anchorID, false)
	}
}

// openComputer shows rec's screen where it is, or else where it belongs: its
// own app, or the side panel of anchorID.
func (r *Controller) openComputer(rec kongproto.HostRecord, anchorID string) {
	if _, a := r.screenAppFor(rec); a != nil {
		a.app.Show()
		return
	}
	if r.host.IsDesktopPlatform() && anchorID != "" && !r.opensInOwnApp(rec) {
		r.openRemoteDesktopHostEmbedded(rec, anchorID)
		return
	}
	r.openRemoteDesktopHostInWindow(rec, false)
}

func (r *Controller) openRemoteDesktopHost(rec kongproto.HostRecord) {
	if _, a := r.screenAppFor(rec); a != nil {
		a.app.Show()
		return
	}
	if r.host.IsDesktopPlatform() && !r.screenInOwnWindow() && !r.opensInOwnApp(rec) {
		if anchorID := r.remoteDesktopWorkspaceAnchorBlockID(); anchorID != "" {
			r.host.CloseInWindowSettings()
			r.openRemoteDesktopHostEmbedded(rec, anchorID)
			if mw := r.host.MainWindow(); mw != nil && !mw.IsDestroyed() {
				mw.Show()
				mw.Focus()
			}
			return
		}
	}
	sw := r.host.SettingsWindow()
	inSettings := sw != nil && !sw.IsDestroyed() && sw.IsVisible()
	r.openRemoteDesktopHostInWindow(rec, inSettings)
}

func (r *Controller) openRemoteDesktopHostEmbedded(rec kongproto.HostRecord, anchorBlockID string) string {
	title := remoteDesktopRecordDisplayLabel(rec)
	if title == "" {
		title = r.host.Msg().RpSurfaceRemoteDesktop()
	}
	rpID, surfID, ok := r.host.EnsureEmbeddedTab(anchorBlockID, title)
	if !ok {
		r.openRemoteDesktopHostInWindow(rec, false)
		return ""
	}
	if key, a := r.screenAppFor(rec); a != nil {
		r.setAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
		r.apps.away = key
		a.app.Show()
		return surfID
	}
	if r.screenInOwnWindow() && !r.host.ScreenAppsAvailable() {
		r.setAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
		r.openRemoteDesktopHostInWindow(rec, false)
		return surfID
	}
	r.takeAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
	if existing, existKey, ok := r.reusePoolMatch(rec); ok {
		prevRP := existing.connMeta.embeddedRPBlockID
		prevSurf := existing.connMeta.embeddedSurfaceID
		if prevRP != "" && prevRP != rpID && prevSurf != "" {
			r.detachEmbeddedRemoteDesktopTab(prevRP, prevSurf)
		}
		if existing.appLib.miniMonitor.active {
			r.mini.beforeClose()
			r.exitRDFloatingPiPStateOnly(existing)
		}
		existing.connMeta.sessionKey = existKey
		existing.connMeta.embeddedRPBlockID = rpID
		existing.connMeta.embeddedSurfaceID = surfID
		existing.connMeta.pickerTargetBlockID = ""
		existing.pickerOpen = false
		existing.setParked(rdParkNone)
		if existing.phase == remoteDesktopConnecting || existing.phase == remoteDesktopStreaming || existing.phase == remoteDesktopReady {
			r.host.CloseDedicatedWindow()
			r.bindRemoteDesktopLifecycle()
			r.applySessionResidencyTier(existing)
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
			return surfID
		}
	}

	r.host.CloseDedicatedWindow()
	r.startRemoteDesktopHostSession(rec, false, rpID, surfID, false)
	return surfID
}

func (r *Controller) openRemoteDesktopHostInWindow(rec kongproto.HostRecord, inSettings bool) {
	if r.openScreenApp(rec) {
		return
	}
	r.startRemoteDesktopHostSession(rec, inSettings, "", "", true)
}

// WindowTitle returns the localized OS window title for the active Remote Desktop session.
func (r *Controller) WindowTitle() string {
	title := r.host.Msg().RemoteDesktopTitle()
	if st := r.remoteDesktopState(); r != nil {
		if label := kit.FirstDisplayHostLabel(st.label); label != "" {
			title = label + " — " + title
		}
	}
	return title
}

// WindowView renders the dedicated native OS window for Remote Desktop.
func (r *Controller) WindowView(c *ui.Context) { r.remoteDesktopWindowView(c) }

// RenderGlobalOverlays syncs native interaction and renders modal/picker dialogs when not in a dedicated window.
func (r *Controller) RenderGlobalOverlays(c *ui.Context, p kit.Palette, bothOpen, inSettingsWindow bool) {
	st := r.remoteDesktopState()
	r.phoneShown = false
	defer func() {
		// The screen of a computer has its own controls where the clock is.
		if r.phoneShown != r.clockHidden {
			r.clockHidden = r.phoneShown
			r.host.SetStatusBarHidden(r.phoneShown)
		}
	}()
	hasDedicatedWin := r.host.HasDedicatedWindow()
	isEmbedded := st.connMeta.embeddedRPBlockID != ""
	if !inSettingsWindow && st.open && isEmbedded {
		r.syncRemoteDesktopNativeInteraction()
	}
	renderDesktopHere := !bothOpen || (st.connMeta.openInSettings == inSettingsWindow)
	if renderDesktopHere {
		r.remoteDesktopHostPickerDialog(c, p)
		if !hasDedicatedWin && !isEmbedded && !st.residency.parkedInBackground {
			if st.open && st.appLib.miniMonitor.active && (!r.host.IsDesktopPlatform() || r.host.PhoneWorkspace()) {
				r.RenderMobileInThreadPiPOverlay(c, p)
			} else {
				r.remoteDesktopDialog(c, p)
			}
		}
	}
}

// RenderEmbeddedSurface renders the active Remote Desktop stream when bound to the given Right Panel tab.
func (r *Controller) RenderEmbeddedSurface(c *ui.Context, opts EmbeddedSurfaceOpts) bool {
	st := r.remoteDesktopState()
	services := c.Services()
	st.cursorClip.readClipboard = services.ReadClipboard
	st.cursorClip.writeClipboard = services.WriteClipboard
	if r.isAwayTab(opts.RightPanelID, opts.SurfaceID) {
		if label, _ := r.awayScreen(); opts.SetTitle != nil && label != "" {
			opts.SetTitle(label)
		}
		r.renderRDAwayTab(c, opts)
		return true
	}
	if !r.IsEmbeddedAt(opts.RightPanelID, opts.SurfaceID) {
		return false
	}
	if opts.SetTitle != nil {
		if label := kit.FirstDisplayHostLabel(st.label); label != "" {
			opts.SetTitle(label)
		}
	}
	if !st.residency.occluded && !st.appShot.occluded &&
		(st.residency.parkMode == rdParkEmbeddedHidden || (!st.softKB.pausedAt.IsZero() && st.softKB.pausedForBackground && st.residency.parkMode != rdParkOSBackground)) {
		st.setParked(rdParkNone)
		r.resumeRemoteDesktop()
		r.applySessionResidencyTier(st)
	}
	r.remoteDesktopEmbeddedStage(c, opts.Palette, opts.Tx, opts.ContentPaneW, opts.OnClose, opts.OnPopOut)
	return true
}

func (r *Controller) IsOpen() bool       { return r != nil && r.remoteDesktopState().open }
func (r *Controller) RecordID() string   { return r.remoteDesktopState().recordID }
func (r *Controller) IsPickerOpen() bool { return r != nil && r.remoteDesktopState().pickerOpen }
func (r *Controller) IsEmbeddedAt(rpID, surfID string) bool {
	st := r.remoteDesktopState()
	return r.IsOpen() && st.connMeta.embeddedRPBlockID == rpID && st.connMeta.embeddedSurfaceID == surfID
}
func (r *Controller) IsEmbeddedFocused() bool {
	st := r.remoteDesktopState()
	return r.isEmbeddedRemoteDesktopVisible() && !r.IsPickerOpen() && r.host.IsEmbeddedTabFocused(st.connMeta.embeddedRPBlockID)
}
func (r *Controller) CanQuickOpen(blockID string) bool { return r.canQuickOpenRemoteDesktop(blockID) }
func (r *Controller) IsActiveForBlock(blockID string) bool {
	return r.isRemoteDesktopActiveForBlock(blockID)
}
func (r *Controller) TooltipForBlock(tx locales.Messages, blockID string) string {
	return r.remoteDesktopTooltipForBlock(tx, blockID)
}
func (r *Controller) SessionHost(blockID string) (kongproto.HostRecord, bool) {
	return r.sessionRemoteDesktopHost(blockID)
}
func (r *Controller) EnabledHosts() []kongproto.HostRecord { return r.enabledRemoteHosts() }
func (r *Controller) OpenForBlock(blockID string)          { r.openRemoteDesktopForBlock(blockID) }
func (r *Controller) OpenHost(rec kongproto.HostRecord)    { r.openRemoteDesktopHost(rec) }
func (r *Controller) OpenHostEmbedded(rec kongproto.HostRecord, anchorBlockID string) string {
	return r.openRemoteDesktopHostEmbedded(rec, anchorBlockID)
}
func (r *Controller) PopOutToWindow()       { r.popOutRemoteDesktopToWindow() }
func (r *Controller) Close(notifyHost bool) { r.closeRemoteDesktop(notifyHost) }

// IsCoveringMainWindow reports whether an in-window overlay covers the main chat viewport.
func (r *Controller) IsCoveringMainWindow() bool {
	if !r.IsOpen() {
		return false
	}
	st := r.remoteDesktopState()
	if st.residency.parkedInBackground || st.appLib.miniMonitor.active {
		return false
	}
	hasDedicatedRDWin := r.host.HasDedicatedWindow()
	sw := r.host.SettingsWindow()
	inSettingsRDWin := st.connMeta.openInSettings && sw != nil && !sw.IsDestroyed()
	return !hasDedicatedRDWin && !inSettingsRDWin && st.connMeta.embeddedRPBlockID == ""
}

// EmbeddedTitle returns the live connected host label when the Right Panel tab owns this session.
func (r *Controller) EmbeddedTitle(rpID, surfID string) (string, bool) {
	var label string
	switch {
	case r.isAwayTab(rpID, surfID):
		label, _ = r.awayScreen()
	case r.IsEmbeddedAt(rpID, surfID):
		label = r.remoteDesktopState().label
	}
	label = kit.FirstDisplayHostLabel(label)
	return label, label != ""
}

// EmbeddedHostArg returns the persisted host ID/record ID when the Right Panel tab owns this session.
func (r *Controller) EmbeddedHostArg(rpID, surfID string) string {
	if r.isAwayTab(rpID, surfID) {
		_, recordID := r.awayScreen()
		return recordID
	}
	if r.IsEmbeddedAt(rpID, surfID) {
		return kit.FirstNonEmptyString(r.RecordID(), r.remoteDesktopState().hostID)
	}
	return ""
}

// OpenHostPicker opens the host picker modal for the side panel of anchorBlockID.
func (r *Controller) OpenHostPicker(anchorBlockID string) {
	r.openHostPicker(anchorBlockID, true)
}

// openHostPicker asks which computer to open. forPanel keeps the answer in the
// side panel; otherwise it opens where that computer belongs.
func (r *Controller) openHostPicker(anchorBlockID string, forPanel bool) {
	st := r.remoteDesktopState()
	st.connMeta.pickerForPanel = forPanel
	st.connMeta.openInSettings = false
	st.connMeta.pickerTargetBlockID = anchorBlockID
	st.pickerOpen = true
	r.host.InvalidateAllWindows()
}

// OnEmbeddedTabActivated resumes the remote stream and restores focus when its Right Panel tab activates.
func (r *Controller) OnEmbeddedTabActivated(rpID, surfID string) {
	st := r.remoteDesktopState()
	if !r.IsEmbeddedAt(rpID, surfID) {
		return
	}
	wasOccluded := st.residency.occluded || st.appShot.occluded
	st.clearOcclusion()
	st.setParked(rdParkNone)
	if wasOccluded {
		r.recordRDOcclusionChanged(false, "embedded_tab_activated", r.desiredSessionResidencyTier(st).String())
	}
	if !st.softKB.pausedAt.IsZero() && st.softKB.pausedForBackground {
		r.resumeRemoteDesktop()
	}
	r.applySessionResidencyTier(st)
	st.cursorClip.canvasPendingFocus = true
	if r.isActiveSession(st) && st.leaseID == "" && r.remoteDesktopCanAutoAcquire(st) && !st.leaseInput.acquiringLease && !st.busy {
		r.remoteDesktopAcquireControl()
	}
	r.syncRemoteDesktopNativeInteraction()
}

// OnEmbeddedTabDeactivated releases held sticky modifier keys and switches stream to background tier when another Right Panel tab activates.
func (r *Controller) OnEmbeddedTabDeactivated(rpID, surfID string) {
	st := r.remoteDesktopState()
	if !r.IsEmbeddedAt(rpID, surfID) {
		return
	}
	if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
		releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
	}
	st.setParked(rdParkEmbeddedHidden)
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
}

// CloseIfEmbedded closes the session when its owning Right Panel surface is destroyed.
func (r *Controller) CloseIfEmbedded(rpID, surfID string, notifyHost bool) {
	if r.isAwayTab(rpID, surfID) {
		// Only the way back closes: the window keeps the screen.
		r.away = rdPanelTab{}
		r.apps.away = ""
		return
	}
	if !r.IsEmbeddedAt(rpID, surfID) {
		return
	}
	st := r.remoteDesktopState()
	st.connMeta.embeddedRPBlockID = ""
	st.connMeta.embeddedSurfaceID = ""
	r.closeRemoteDesktop(notifyHost)
}

// PauseIfEmbedded releases held keys and downgrades the embedded stream to background residency when its Right Panel pane hides.
func (r *Controller) PauseIfEmbedded(rpID, surfID string) {
	st := r.remoteDesktopState()
	if !r.IsEmbeddedAt(rpID, surfID) {
		return
	}
	if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
		releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
	}
	st.setParked(rdParkEmbeddedHidden)
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
}
