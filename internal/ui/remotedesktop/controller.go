// Active spec: docs/specs/remote-desktop-and-permissions.md
package remotedesktop

import (
	"context"
	"errors"
	"image"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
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
	// cardAt is how far the user moved the small card of a phone.
	cardAt *ui.Signal[ui.Point]
	// clockHidden is set while the phone's own screen for a computer shows.
	clockHidden bool
	// openRelay, when set, replaces the trip to Kong on the Mac in tests.
	openRelay func(ctx context.Context, rec kongproto.HostRecord) (net.Conn, error)
}

// New constructs a Remote Desktop feature controller backed by the given shell Host.
func New(host Host) *Controller {
	return &Controller{
		host:     host,
		sessions: make(map[string]*remoteDesktopState),
		cardAt:   ui.NewSignal(ui.Point{}),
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
	picture   *image.RGBA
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
	// A view may still be scrolled by these.
	running, all := st.appStage.appRunningScroll, st.appStage.appAllScroll
	*st = remoteDesktopState{gen: st.gen + 1}
	st.appStage.appRunningScroll, st.appStage.appAllScroll = running, all
	st.appStage.toTop()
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

// remoteDesktopApplyPicture is remoteDesktopApply for what comes with every
// picture: the rest of the window only looks again when more than the pixels
// changed.
func (r *Controller) remoteDesktopApplyPicture(gen uint64, fn func(*remoteDesktopState)) {
	r.host.PostHubUIUpdate(func() {
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen {
			return
		}
		before := st.pictureLook()
		fn(st)
		if st.pictureLook() == before {
			return
		}
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
	})
}

func (r *Controller) invalidateRemoteDesktopWindow() {
	if r.host.DeferInvalidate() {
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

// WindowTitle returns the localized OS window title for the active Remote Desktop session.
func (r *Controller) WindowTitle() string {
	title := r.host.Tx().RemoteDesktopTitle()
	if st := r.remoteDesktopState(); r != nil {
		if label := kit.FirstDisplayHostLabel(st.label); label != "" {
			title = label + " — " + title
		}
	}
	return title
}

// WindowView shows the computer in its own window.
func (r *Controller) WindowView() {
	r.eachScreen(func(st *remoteDesktopState) bool { return st.open }, func(st *remoteDesktopState) {
		r.renderRDDesktop(rdDesktopStageArgs{tx: r.host.Tx(), st: st, nativeWindow: true, closePanel: func() { r.closeRemoteDesktop(true) }})
	})
}

// eachScreen shows the computer the user is on while shows holds. Another
// computer's screen is made anew, so that nothing of this one stays on it.
func (r *Controller) eachScreen(shows func(st *remoteDesktopState) bool, screen func(st *remoteDesktopState)) {
	c := ui.Current()
	ui.DynamicOn(live.Of(func() *remoteDesktopState {
		if st := r.remoteDesktopState(); shows(st) {
			return st
		}
		return nil
	}), func(st *remoteDesktopState) {
		if st == nil {
			return
		}
		live.Sync(func() {
			st.syncTelemetryFlags()
			bindRemoteDesktopClipboardServices(st, c)
		})
		live.View(func() { screen(st) })
	})
}

// coversWindow reports whether the computer's screen, once open, lies over this
// window: it has no window and no panel of its own, and was not put away.
func (r *Controller) coversWindow() bool {
	st := r.remoteDesktopState()
	return !r.host.HasDedicatedWindow() && st.connMeta.embeddedRPBlockID == "" && !st.residency.parkedInBackground
}

// floatsInChat reports whether st is a small picture over the chats.
func (r *Controller) floatsInChat(st *remoteDesktopState) bool {
	return st.appLib.miniMonitor.active && (!r.host.IsDesktopPlatform() || r.host.PhoneWorkspace())
}

// RenderGlobalOverlays shows what lies over a window of Kong: the picker, and a
// computer that has no place of its own. With both the main window and Settings
// open, bothOpen, they are in the one they were asked for in.
func (r *Controller) RenderGlobalOverlays(p kit.Palette, bothOpen func() bool, inSettingsWindow bool) {
	here := live.Of(func() bool {
		return !bothOpen() || r.remoteDesktopState().connMeta.openInSettings == inSettingsWindow
	})
	live.Sync(func() {
		st := r.remoteDesktopState()
		if !inSettingsWindow && st.open && st.connMeta.embeddedRPBlockID != "" {
			r.syncRemoteDesktopNativeInteraction()
		}
		over := here() && r.coversWindow()
		if over && !st.open && st.needsCleanup() {
			r.closeRemoteDesktopWith(true, false)
		}
		// The screen of a computer has its own controls where the clock is.
		if hidden := over && st.open && !r.floatsInChat(st) && r.remoteDesktopUseMobileStage(); hidden != r.clockHidden {
			r.clockHidden = hidden
			r.host.SetStatusBarHidden(hidden)
		}
	})
	live.Show(here, func() {
		r.renderRDHostPicker(p)
		r.eachScreen(func(st *remoteDesktopState) bool { return st.open && r.coversWindow() }, func(st *remoteDesktopState) {
			live.Show(func() bool { return r.floatsInChat(st) }, func() { r.renderRDCard(p, st) }, func() { r.remoteDesktopDialog(st) })
		})
	})
}

// rdPanelShows is what a tab of the side panel has of a computer.
type rdPanelShows int

const (
	rdPanelNothing rdPanelShows = iota
	// rdPanelAway: the screen is in its own app or window for now.
	rdPanelAway
	rdPanelScreen
)

func (r *Controller) panelShows(rpID, surfID string) rdPanelShows {
	switch {
	case r.isAwayTab(rpID, surfID):
		return rdPanelAway
	case r.IsEmbeddedAt(rpID, surfID):
		return rdPanelScreen
	}
	return rdPanelNothing
}

// RenderEmbeddedSurface shows the computer in a tab of the side panel, and
// reports whether the tab is a computer's. It belongs in a View.
func (r *Controller) RenderEmbeddedSurface(opts EmbeddedSurfaceOpts) bool {
	live.Else(&opts.ContentPaneW, 0)
	shows := func() rdPanelShows { return r.panelShows(opts.RightPanelID, opts.SurfaceID) }
	live.Sync(func() { r.followPanelTab(opts, shows()) })
	switch live.Read(shows) {
	case rdPanelAway:
		r.renderRDAwayTab(opts)
	case rdPanelScreen:
		r.eachScreen(func(*remoteDesktopState) bool { return shows() == rdPanelScreen }, func(st *remoteDesktopState) {
			r.remoteDesktopEmbeddedStage(rdDesktopStageArgs{tx: opts.Tx, st: st, paneW: opts.ContentPaneW, closePanel: opts.OnClose, popOut: opts.OnPopOut})
		})
	default:
		return false
	}
	return true
}

// followPanelTab names the tab after its computer and, as the tab shows, has
// the picture go on that waited while it was hidden.
func (r *Controller) followPanelTab(opts EmbeddedSurfaceOpts, shows rdPanelShows) {
	st, label := r.remoteDesktopState(), ""
	switch shows {
	case rdPanelAway:
		label, _ = r.awayScreen()
	case rdPanelScreen:
		label = kit.FirstDisplayHostLabel(st.label)
	}
	if opts.SetTitle != nil && label != "" {
		opts.SetTitle(label)
	}
	if shows != rdPanelScreen || st.residency.occluded || st.appShot.occluded {
		return
	}
	paused := !st.softKB.pausedAt.IsZero() && st.softKB.pausedForBackground && st.residency.parkMode != rdParkOSBackground
	if st.residency.parkMode == rdParkEmbeddedHidden || paused {
		st.setParked(rdParkNone)
		r.resumeRemoteDesktop()
		r.applySessionResidencyTier(st)
	}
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
