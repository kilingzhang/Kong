package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/remoteview"
	"kong/locales"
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
	codec     kongd.RemoteHostCodec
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
	open                bool
	openInSettings      bool
	pickerOpen          bool
	pickerTargetBlockID string
	embeddedRPBlockID   string
	embeddedSurfaceID   string
	barScroll           ui.ScrollState
	gen                 uint64

	recordID       string
	hostID         string
	tlsFingerprint string
	label          string
	endpoints      []string

	phase    remoteDesktopPhase
	detail   string
	status   kongd.RemoteHostStatus
	client   *kongd.Client
	stream   *kongd.RemoteHostStream
	newSvc   func() (remoteview.Service, error)
	svc      remoteview.Service
	audioSvc *atomic.Pointer[remoteview.Service]
	surface  remoteview.Surface
	// svcVisible mirrors the decoder's own visibility flag. It starts false
	// and drops every frame while hidden, so it is set explicitly.
	svcVisible        bool
	decoderConfigured bool
	hasDecodedFrame   bool

	displays       []kongd.RemoteHostDisplay
	displayModes   []kongd.RemoteHostDisplayMode
	displayModesID uint32
	windows        []kongd.RemoteHostWindow
	target         kongd.RemoteHostTarget

	sessionID     string
	leaseID       string
	codec         kongd.RemoteHostCodec
	quality       string
	targetFPS     int
	frameW        int
	frameH        int
	streamFPS     int
	measuredFPS   int
	transportName string
	irohPathKind  string
	jpeg          *ui.Bitmap
	preferJPEG    bool
	userViewOnly  bool

	pin  string
	code string

	busy                 bool
	acquiringLease       bool
	lastAutoAcquireAt    time.Time
	lastAutoRecoverAt    time.Time
	autoRecoverAttempts  int
	pendingInputs        [][]kongd.RemoteHostInputEvent
	pendingInputAt       time.Time
	pendingClipboardSync bool
	pairingBusy          bool
	errText              string

	pressActive  bool
	pressButton  string
	pressClicks  int
	pressTouch   bool
	pressX       float32
	pressY       float32
	lastDragX    float32
	lastDragY    float32
	pressNX      float64
	pressNY      float64
	pressAt      time.Time
	pressDragged bool
	lastTapAt    time.Time
	trackpadDrag bool
	lastClickAt  time.Time

	trackpadMode       bool
	cursorNX           float64
	cursorNY           float64
	cursorShape        string
	lastHoverAt        time.Time
	lastClipboard      string
	readClipboard      func() string
	writeClipboard     func(string)
	canvasHandle       ui.Handle
	canvasPendingFocus bool

	// Popover, overlay & sheet states (mutually exclusive menus).
	infoMenuOpen          bool
	targetMenuOpen        bool
	clipMenuOpen          bool
	cmdMenuOpen           bool
	mobileSheetOpen       bool
	mobileToolbarExpanded bool
	unlockModalOpen       bool
	unlockModalMode       string // "unlock" or "configure"
	unlockModalSave       bool
	unlockPassDraft       string
	unlockBusy            bool
	unlockErr             string
	autoUnlocking         bool
	showDebugHUD          bool
	clipboardSyncDisabled bool
	scaleActual           bool
	zoomMode              bool
	pointerLockDesired    bool
	pointerLocked         bool
	pointerLockHintUntil  time.Time
	switching             bool
	fnKeysOpen            bool
	lastCanvasW           float32
	lastCanvasH           float32
	nativeLetterLeft      float32
	nativeLetterTop       float32
	frameDecoded          int64
	frameDrops            int64
	rttMs                 int64
	rttUs                 int64
	hasRTT                bool
	decodeMs              float64
	bitrateBps            float64
	shownFPS              float64
	stutters              int64
	stutterTimeline       []float64
	audioEnabled          bool
	audioCaptured         bool
	hdrEnabled            bool
	chroma444Enabled      bool
	virtualDisplayOn      bool
	virtualDisplayID      uint32
	virtualDisplayW       int
	virtualDisplayH       int
	virtualBaseW          int
	virtualBaseH          int
	virtualResizeGen      uint64
	viewMode              string // "" (auto: PC/iPad->desktop, phone->app), "desktop", "app"
	appModeHome           bool   // true when showing App Library home in App Mode
	appModeUsed           bool   // true once any window was fitted in App Mode
	remoteApps            []kongd.RemoteHostApp
	appsLoading           bool
	appSearch             string
	appTab                string // "running" | "all"
	appSelectedKey        string
	activeAppWindow       *kongd.RemoteHostWindow
	appConfirmKind        string // "" | "close" | "quit"
	appConfirmKey         string // window ID or app key awaiting 2-tap confirm
	appIconCache          map[string]*ui.Bitmap
	appOrderLocked        bool                // locks running app/window order while App Library stays visible (Snug AppList.keepingOrder)
	appShownOrder         []string            // locked running app keys while library is open
	appShownWinOrder      map[string][]uint32 // locked window IDs per running app key while library is open
	appForgetGen          uint64              // incremented on optimistic close/quit/reset to discard stale in-flight refreshes
	appRefreshRunning     bool                // true while App Mode background refresh/verify loop is active
	appBusyLabel          string              // non-empty while opening/placing/adjusting an app window
	appBusySubtitle       string              // optional window title shown in BusyView
	appBusyStatus         string              // localized status line in BusyView ("Opening…", "Adjusting screen…")
	appBusyIconKey        string              // app icon cache key shown in BusyView
	appNoticeTitle        string              // Snug Desk.Notice banner headline shown at top of App Library
	appNoticeDetail       string              // optional NoticeBanner detail line
	appNoticeKind         string              // "" | "error" | "quit_stalled"
	appNoticePID          int                 // PID for quit_stalled Force Quit button
	appNoticeApp          string              // App name for quit_stalled Force Quit button
	activeAppZoom         int                 // current ZoomBook steps (-4..8) on activeAppWindow
	activeAppZoomable     bool                // true when activeAppWindow supports Snug ZoomBook
	activeAppWidth        int                 // required stepped virtual display width for activeAppWindow
	appOpGen              uint64              // monotonic counter serializing open/focus/return operations
	appVirtualEnsuring    bool                // true while auto-creating App Mode virtual display
	appStageW             float32             // exact unobstructed mobile video canvas width (excluding safe area)
	appStageH             float32             // exact unobstructed mobile video canvas height (excluding safe area & Home Bar)
	appQuittingPIDs       map[int]time.Time   // tracks in-flight Quit requests for loading + Force Quit fallback
	appClosingWinIDs      map[uint32]time.Time
	appReplacePID         int
	appReplaceKnown       map[uint32]struct{}
	appReplaceUntil       time.Time
	appsLoaded            bool // true once first App Library refresh finishes (distinguishes Loading vs Empty)
	appAllAZMode          bool // toggles A-Z Pinyin grouped list vs SpringBoard grid in All Apps
	appDefaultZoom        int  // Snug ZoomBook default auto-zoom steps (0..+4, default +2)
	appDefaultZoomSet     bool
	appRunningScroll      ui.ScrollState
	appAllScroll          ui.ScrollState
	pressAppScroll        bool // true when non-native fallback touch in App Mode is scrolling
	homeBarSwipeActive    bool
	homeBarSwipeStartY    float32
	desktopBroughtWinIDs  map[uint32]bool // Snug Desk.brought: windows centered onto current display in Desktop Mode
	// Snug lossless screenshot preview thumbnail (5s) + interactive 8-handle CropView state.
	appShotPNG         []byte
	appShotImg         image.Image
	appShotBmp         *ui.Bitmap
	appShotW           int
	appShotH           int
	appShotCropping    bool
	appShotNotice      string
	appShotNoticeIsErr bool
	appShotGen         uint64
	appShotCropRect    rdCropRect
	appShotDragHandle  rdCropHandle
	appShotDragStart   rdCropRect
	appShotDragOriginX float32
	appShotDragOriginY float32
	appShotShownRect   rdCropRect
	pipArmed           bool
	pipActive          bool
	cursorScale        float64
	localIME           bool
	dropHover          bool
	occluded           bool
	occlusionGen       uint64
	aspectSized        bool
	toolbarCustomOpen  bool
	quickInputLabel    string
	quickInputText     string
	lastInteraction    remoteview.InteractionState
	hasLastInteraction bool

	// Ephemeral non-blocking HUD toast (e.g. clipboard synced, 1.8s).
	toastText  string
	toastUntil time.Time

	// Mobile soft keyboard bridge.
	keyboardOpen   bool
	kbInput        string
	kbHandle       ui.Handle
	kbFocusBind    bool
	kbPendingFocus bool

	zoom float64
	panX float64
	panY float64

	modifiers    map[string]bool
	modLocked    map[string]bool
	modLastTap   map[string]time.Time
	modHoldStart map[string]time.Time
	modHolding   map[string]bool

	pausedAt            time.Time
	pausedForBackground bool
	windowOff           []func()
	telemetryFlags      *atomic.Uint32
}

const (
	rdTelemetryFlagHUDOrInfo uint32 = 1 << 0
	rdTelemetryFlagDebugHUD  uint32 = 1 << 1
)

func (st *remoteDesktopState) ensureTelemetryFlags() *atomic.Uint32 {
	if st.telemetryFlags == nil {
		st.telemetryFlags = &atomic.Uint32{}
	}
	return st.telemetryFlags
}

func (st *remoteDesktopState) syncTelemetryFlags() {
	if st.telemetryFlags == nil {
		return
	}
	var bits uint32
	if st.showDebugHUD || st.infoMenuOpen {
		bits |= rdTelemetryFlagHUDOrInfo
	}
	if st.showDebugHUD {
		bits |= rdTelemetryFlagDebugHUD
	}
	st.telemetryFlags.Store(bits)
}

func closeRemoteHostStreamAsync(stream *kongd.RemoteHostStream) {
	if stream == nil {
		return
	}
	go func() {
		_ = stream.Close()
	}()
}

func closeKongClientAsync(client *kongd.Client) {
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
	st.infoMenuOpen = false
	st.targetMenuOpen = false
	st.clipMenuOpen = false
	st.cmdMenuOpen = false
	st.mobileSheetOpen = false
}

func (st *remoteDesktopState) needsCleanup() bool {
	return st.open || st.hostID != "" || st.client != nil || st.stream != nil || st.svc != nil || st.sessionID != "" || len(st.windowOff) > 0
}

func (st *remoteDesktopState) clearVideoSurface() {
	if st.svc != nil {
		_ = st.svc.SetVisible(false)
		_ = st.svc.Reset()
	}
	st.svcVisible = false
	st.decoderConfigured = false
	st.hasDecodedFrame = false
	st.surface = nil
	st.frameW, st.frameH = 0, 0
}

// teardownLocal drops every local handle without blocking the main thread.
func (st *remoteDesktopState) teardownLocal() {
	st.teardownLocalWith(true)
}

// teardownLocalWith drops local stream/video/UI handles and optionally closes
// the client asynchronously. Passing closeClient=false lets a background
// cleanup goroutine send host release/stop RPCs before closing the client.
func (st *remoteDesktopState) teardownLocalWith(closeClient bool) {
	if st.stream != nil {
		closeRemoteHostStreamAsync(st.stream)
		st.stream = nil
	}
	if st.telemetryFlags != nil {
		st.telemetryFlags.Store(0)
	}
	if st.svc != nil {
		if st.audioSvc != nil {
			st.audioSvc.Store(nil)
		}
		_ = st.svc.SetAudioEnabled(false)
		_ = st.svc.SetVisible(false)
		_ = st.svc.Reset()
		_ = st.svc.Close()
		st.svc = nil
	}
	st.svcVisible = false
	st.decoderConfigured = false
	st.hasDecodedFrame = false
	st.surface = nil
	st.jpeg = nil
	st.frameW, st.frameH = 0, 0
	st.measuredFPS = 0
	st.frameDecoded, st.frameDrops = 0, 0
	st.rttMs = 0
	st.rttUs = 0
	st.hasRTT = false
	st.decodeMs = 0
	st.bitrateBps = 0
	st.shownFPS = 0
	st.stutters = 0
	st.stutterTimeline = nil
	st.dropHover = false
	st.occluded = false
	st.occlusionGen++
	st.aspectSized = false
	st.hasLastInteraction = false
	st.pointerLocked = false
	st.pointerLockDesired = false
	st.zoomMode = false
	if st.client != nil {
		client := st.client
		st.client = nil
		if closeClient {
			closeKongClientAsync(client)
		}
	}
	st.leaseID = ""
	st.sessionID = ""
	st.acquiringLease = false
	st.pendingInputs = nil
	st.pendingClipboardSync = false
	st.pressActive = false
	st.pressDragged = false
	st.pressAppScroll = false
	remoteDesktopDismissAppScreenshot(st)
}

func remoteDesktopPhaseForError(err error) (remoteDesktopPhase, string) {
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongd.ErrCodeRemoteHostUnsupported:
			return remoteDesktopUnsupported, apiErr.Message
		case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied:
			return remoteDesktopPermissionNeeded, apiErr.Message
		case kongd.ErrCodePermissionNeedsRestart:
			return remoteDesktopNeedsRestart, apiErr.Message
		case kongd.ErrCodeRemoteDisabled:
			return remoteDesktopRemoteDisabled, apiErr.Message
		case kongd.ErrCodeDesktopIdentityRequired, kongd.ErrCodeInvalidTicket:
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
	return &a.remoteHostsUI.desktop
}

func (a *app) remoteDesktopApply(gen uint64, fn func(*remoteDesktopState)) {
	a.postHubUIUpdate(func() {
		st := a.remoteDesktopState()
		if !st.open || st.gen != gen {
			return
		}
		fn(st)
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
	})
}

func (a *app) remoteDesktopWindow() *mygo.Window {
	if a.desktopWin != nil && !a.desktopWin.IsDestroyed() {
		return a.desktopWin
	}
	st := a.remoteDesktopState()
	if st.openInSettings && a.settingsWin != nil && !a.settingsWin.IsDestroyed() && a.settingsWin.IsVisible() {
		return a.settingsWin
	}
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() && a.settingsWin.IsVisible() {
		return a.settingsWin
	}
	return nil
}

func (a *app) enabledRemoteHosts() []kongd.HostRecord {
	var out []kongd.HostRecord
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		out = append(out, rec)
	}
	return out
}

func (a *app) sessionRemoteDesktopHost(blk *UIBlock) (kongd.HostRecord, bool) {
	if a == nil || blk == nil {
		return kongd.HostRecord{}, false
	}
	sid, _, _, _ := a.agentBlockEffectiveServerAndRoot(blk)
	sid = normalizeServerID(sid)
	if sid == "" || sid == localServerID {
		return kongd.HostRecord{}, false
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if rec.ID == sid || rec.HostID == sid {
			return rec, true
		}
	}
	return kongd.HostRecord{}, false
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
	return st.open && st.embeddedRPBlockID != "" && (a.desktopWin == nil || a.desktopWin.IsDestroyed())
}

func (a *app) isEmbeddedRemoteDesktopVisible() bool {
	if !a.isEmbeddedRemoteDesktop() || a.layout == nil {
		return false
	}
	st := a.remoteDesktopState()
	rp := a.rightPanels[st.embeddedRPBlockID]
	if rp == nil || rp.activeSurfaceID != st.embeddedSurfaceID {
		return false
	}
	win := a.layout.windowContainingBlock(st.embeddedRPBlockID)
	if win == nil {
		return false
	}
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != st.embeddedRPBlockID {
		return false
	}
	return true
}

func (a *app) isEmbeddedRemoteDesktopFocused() bool {
	if !a.isEmbeddedRemoteDesktopVisible() {
		return false
	}
	if a.agent.paletteOpen || a.settings.inWindowOpen {
		return false
	}
	st := a.remoteDesktopState()
	if st.pickerOpen {
		return false
	}
	win := a.layout.windowContainingBlock(st.embeddedRPBlockID)
	return win != nil && win.FocusedBlockID == st.embeddedRPBlockID
}

func (a *app) focusEmbeddedRemoteDesktop() {
	if !a.isEmbeddedRemoteDesktop() || a.layout == nil {
		return
	}
	st := a.remoteDesktopState()
	if win := a.layout.windowContainingBlock(st.embeddedRPBlockID); win != nil && win.FocusedBlockID != st.embeddedRPBlockID {
		win.FocusedBlockID = st.embeddedRPBlockID
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
	}
}

func (a *app) detachEmbeddedRemoteDesktopTab(rpID, surfID string) {
	if a == nil || rpID == "" || surfID == "" || a.rightPanels == nil {
		return
	}
	rp := a.rightPanels[rpID]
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
		st.openInSettings = false
		st.pickerTargetBlockID = anchorID
		st.pickerOpen = true
		a.invalidateAllWindows()
	}
}

func (a *app) openRemoteDesktopHost(rec kongd.HostRecord) {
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
	inSettings := a.settingsWin != nil && !a.settingsWin.IsDestroyed() && a.settingsWin.IsVisible()
	a.openRemoteDesktopHostInWindow(rec, inSettings)
}

func (a *app) openRemoteDesktopHostEmbedded(rec kongd.HostRecord, anchorBlockID string) string {
	rpID := a.ensureWorkspaceRightPanelOpen(anchorBlockID)
	if rpID == "" {
		a.openRemoteDesktopHostInWindow(rec, false)
		return ""
	}
	st := a.remoteDesktopState()
	if st.embeddedRPBlockID != "" && st.embeddedRPBlockID != rpID && st.embeddedSurfaceID != "" {
		a.detachEmbeddedRemoteDesktopTab(st.embeddedRPBlockID, st.embeddedSurfaceID)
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
	if st.open && st.embeddedRPBlockID == rpID && st.embeddedSurfaceID == surf.ID &&
		(st.recordID == rec.ID || (rec.HostID != "" && st.hostID == rec.HostID)) &&
		(st.phase == remoteDesktopConnecting || st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
		st.pickerOpen = false
		st.pickerTargetBlockID = ""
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
	prevRPID := st.embeddedRPBlockID
	prevSurfID := st.embeddedSurfaceID
	st.embeddedRPBlockID = ""
	st.embeddedSurfaceID = ""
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
	if st.embeddedRPBlockID != "" && st.embeddedRPBlockID != rpID && st.embeddedSurfaceID != "" {
		a.detachEmbeddedRemoteDesktopTab(st.embeddedRPBlockID, st.embeddedSurfaceID)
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
	st.embeddedRPBlockID = rpID
	st.embeddedSurfaceID = surf.ID
	st.openInSettings = false
	a.closeRemoteDesktopWindow()
	a.bindRemoteDesktopLifecycle()
	a.syncRemoteDesktopNativeInteraction()
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Show()
		a.win.Focus()
	}
	a.invalidateAllWindows()
}

func (a *app) openRemoteDesktopHostInWindow(rec kongd.HostRecord, inSettings bool) {
	a.startRemoteDesktopHostSession(rec, inSettings, "", "", true)
}

func (a *app) startRemoteDesktopHostSession(rec kongd.HostRecord, inSettings bool, embeddedRPBlockID, embeddedSurfID string, openWindow bool) {
	st := a.remoteDesktopState()
	if embeddedRPBlockID == "" && st.embeddedRPBlockID != "" && st.embeddedSurfaceID != "" {
		a.detachEmbeddedRemoteDesktopTab(st.embeddedRPBlockID, st.embeddedSurfaceID)
	}
	// Preserve the target embedded tab during reset so closeRemoteDesktopKeepWindow doesn't remove it.
	st.embeddedRPBlockID = ""
	st.embeddedSurfaceID = ""
	a.closeRemoteDesktopKeepWindow(false)
	st.open = true
	st.openInSettings = inSettings
	st.pickerOpen = false
	st.pickerTargetBlockID = ""
	st.embeddedRPBlockID = embeddedRPBlockID
	st.embeddedSurfaceID = embeddedSurfID
	st.gen++
	st.hostID = rec.HostID
	if st.hostID == "" {
		st.hostID = rec.ID
	}
	st.recordID = rec.ID
	if st.recordID == "" {
		st.recordID = st.hostID
	}
	st.tlsFingerprint = rec.TLSFingerprint
	st.label = displayHostLabel(rec.Label)
	st.endpoints = append([]string(nil), rec.Endpoints...)
	st.phase = remoteDesktopConnecting
	st.quality = rdQualityHigh
	st.targetFPS = remoteDesktopEffectiveMaxFPS(a.prefs.RemoteDesktop.MaxFPS)
	st.audioEnabled = true
	st.modifiers = map[string]bool{}
	st.modLocked = map[string]bool{}
	st.modLastTap = map[string]time.Time{}
	st.modHoldStart = map[string]time.Time{}
	st.modHolding = map[string]bool{}
	st.trackpadMode = runtime.GOOS == "ios" || !a.isDesktopPlatform()
	st.cursorNX, st.cursorNY = 0.5, 0.5
	st.zoom, st.panX, st.panY = 1, 0, 0
	st.scaleActual = false
	gen := st.gen
	if openWindow {
		// On desktop, open a dedicated native resizable & full-screenable OS window
		// just like Apple Screen Sharing / Parsec / Jump Desktop.
		_ = a.openRemoteDesktopWindow()
	}
	a.bindRemoteDesktopLifecycle()
	a.invalidateAllWindows()
	go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, a.server.cfg.StateDir)
}

// desktopEndpointsFor orders encrypted routes for the host, preferring the
// route already carrying its control connection and falling back across all
// other encrypted routes (LAN / Tailscale / Iroh P2P) if the first fails.
func (a *app) desktopEndpointsFor(rec kongd.HostRecord) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ep string) {
		ep = strings.TrimSpace(ep)
		if ep == "" || seen[ep] || !kongd.EndpointCarriesEncryption(ep) {
			return
		}
		seen[ep] = true
		out = append(out, ep)
	}
	if conn, ok := a.remoteConnSnapshot(rec.ID); ok {
		add(conn.activeEndpoint)
	}
	for _, ep := range rec.Endpoints {
		add(ep)
	}
	return out
}

func (a *app) desktopEndpointFor(rec kongd.HostRecord) string {
	eps := a.desktopEndpointsFor(rec)
	if len(eps) == 0 {
		return ""
	}
	return eps[0]
}

func (a *app) bindRemoteDesktopLifecycle() {
	st := a.remoteDesktopState()
	a.unbindRemoteDesktopLifecycle()
	w := a.remoteDesktopWindow()
	if w == nil {
		return
	}
	st.windowOff = append(st.windowOff,
		w.OnBlur(func() {
			cur := a.remoteDesktopState()
			// Release any held sticky modifiers when switching away so no key sticks.
			if cur.leaseID != "" && len(cur.modifiers) > 0 {
				releaseRemoteKeys(cur.client, cur.sessionID, cur.leaseID, cur.modifiers, cur.target.DisplayID)
			}
			// Keep desktop streams live across focus shifts (dedicated window,
			// embedded split pane, and settings dialog); only pause on hide or
			// mobile background so resizing/blurring never drops the stream.
			if !a.isDesktopPlatform() {
				a.pauseRemoteDesktop(true)
			}
		}),
		w.OnHide(func() { a.pauseRemoteDesktop(true) }),
		w.OnFocus(func() { a.resumeRemoteDesktop() }),
		w.OnShow(func() { a.resumeRemoteDesktop() }),
	)
}

func (a *app) unbindRemoteDesktopLifecycle() {
	st := a.remoteDesktopState()
	for _, off := range st.windowOff {
		if off != nil {
			off()
		}
	}
	st.windowOff = nil
}

// pauseRemoteDesktop stops pixels and input when Kong leaves the foreground or
// the desktop window is hidden, releasing control cleanly.
func (a *app) pauseRemoteDesktop(forBackground bool) {
	st := a.remoteDesktopState()
	if !st.open || st.phase != remoteDesktopStreaming {
		return
	}
	// Keep the live video stream running when iOS Picture-in-Picture is armed
	// or active so the floating PiP window stays live while switching apps.
	if forBackground && runtime.GOOS == "ios" && (st.pipActive || st.pipArmed) {
		return
	}
	if !st.pausedAt.IsZero() {
		return
	}
	st.pausedAt = time.Now()
	st.pausedForBackground = forBackground
	sessionID := st.sessionID
	leaseID := st.leaseID
	stream := st.stream
	svc := st.svc
	client := st.client
	st.stream = nil
	st.svc = nil
	st.surface = nil
	st.jpeg = nil
	st.leaseID = ""
	st.sessionID = ""
	st.phase = remoteDesktopReady
	closeRemoteHostStreamAsync(stream)
	if svc != nil {
		if st.audioSvc != nil {
			st.audioSvc.Store(nil)
		}
		_ = svc.SetAudioEnabled(false)
		_ = svc.SetVisible(false)
		_ = svc.Reset()
		_ = svc.Close()
	}
	st.svcVisible = false
	st.decoderConfigured = false
	st.hasDecodedFrame = false
	a.invalidateAllWindows()
	if client == nil || sessionID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if leaseID != "" {
			_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
				"session_id": sessionID,
				"lease_id":   leaseID,
			}, nil)
		}
		_, _ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
	}()
}

// resumeRemoteDesktop reopens the live stream whenever the occluded or
// backgrounded remote desktop window returns to the foreground.
func (a *app) resumeRemoteDesktop() {
	st := a.remoteDesktopState()
	if !st.open || st.pausedAt.IsZero() || !st.pausedForBackground {
		return
	}
	st.pausedAt = time.Time{}
	st.pausedForBackground = false
	if !st.targetValid() || st.client == nil {
		a.invalidateAllWindows()
		return
	}
	a.startRemoteDesktopTarget(st.target, false)
}

func (st *remoteDesktopState) targetValid() bool {
	switch st.target.Kind {
	case "display":
		return st.target.DisplayID != 0
	case "window":
		return st.target.WindowID != 0
	}
	return false
}

func (a *app) closeRemoteDesktop(notifyHost bool) {
	a.closeRemoteDesktopWith(notifyHost, true)
	a.closeRemoteDesktopWindow()
}

func (a *app) closeRemoteDesktopKeepWindow(notifyHost bool) {
	a.closeRemoteDesktopWith(notifyHost, true)
}

func (a *app) closeRemoteDesktopWith(notifyHost, invalidate bool) {
	st := a.remoteDesktopState()
	if !st.needsCleanup() {
		return
	}
	sessionID := st.sessionID
	leaseID := st.leaseID
	virtualDispID := st.virtualDisplayID
	restoreWins := st.appModeUsed
	client := st.client
	prevRPID := st.embeddedRPBlockID
	prevSurfID := st.embeddedSurfaceID
	shouldNotify := notifyHost && client != nil && (sessionID != "" || virtualDispID != 0 || restoreWins)
	st.pausedAt = time.Time{}
	a.unbindRemoteDesktopLifecycle()
	st.teardownLocalWith(!shouldNotify)
	st.reset()
	if prevRPID != "" && prevSurfID != "" {
		a.detachEmbeddedRemoteDesktopTab(prevRPID, prevSurfID)
	}
	if invalidate {
		a.invalidateAllWindows()
	}
	if !shouldNotify {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		defer client.Close(ctx)
		if leaseID != "" && sessionID != "" {
			_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
				"session_id": sessionID,
				"lease_id":   leaseID,
			}, nil)
		}
		if sessionID != "" {
			_, _ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
		}
		if restoreWins {
			_, _ = client.Call(ctx, "remotehost.window.restore", map[string]any{}, nil)
		}
		if virtualDispID != 0 {
			_, _ = client.Call(ctx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
		}
	}()
}

func (a *app) remoteDesktopConnectAsync(gen uint64, primaryEndpoint string, rec kongd.HostRecord, stateDir string) {
	candidates := a.desktopEndpointsFor(rec)
	if ep := strings.TrimSpace(primaryEndpoint); ep != "" && kongd.EndpointCarriesEncryption(ep) {
		filtered := []string{ep}
		for _, c := range candidates {
			if c != ep {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}
	if len(candidates) == 0 {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsEncryption
		})
		return
	}
	bearerToken := strings.TrimSpace(rec.Token)
	if bearerToken == "" {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsPairing
		})
		return
	}
	var (
		client *kongd.Client
		err    error
	)
	for i, ep := range candidates {
		p2pDial := a.hostTransportDialer(rec, ep)
		perTimeout := 12 * time.Second
		if len(candidates) > 1 && i < len(candidates)-1 && !strings.HasPrefix(ep, "p2p://") && !strings.HasPrefix(ep, "relay://") {
			// Fail fast past unreachable LAN / Tailscale candidates when fallback
			// routes exist instead of stalling startup for 12s per dead address.
			perTimeout = 2500 * time.Millisecond
		}
		dialCtx, cancelDial := context.WithTimeout(context.Background(), perTimeout)
		client, err = kongd.ConnectControl(dialCtx, kongd.ClientOptions{
			Config:         kongd.Config{StateDir: stateDir},
			Endpoint:       ep,
			HostLabel:      rec.Label,
			TLSFingerprint: rec.TLSFingerprint,
			SSHAgent:       rec.SSHAgent,
			AskpassHandler: a.sshPrompts.HandlerForHost(rec.ID, rec.Label),
			BearerToken:    bearerToken,
			P2PDial:        p2pDial,
			ClientLabel:    a.remoteClientLabel(),
			ClientKind:     "app",
			AutoStart:      false,
		})
		cancelDial()
		if err == nil {
			break
		}
		if remoteDesktopLooksUnauthorized(err) {
			break
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err != nil {
		phase, detail := remoteDesktopPhaseForError(err)
		if phase == remoteDesktopError && remoteDesktopLooksUnauthorized(err) {
			phase = remoteDesktopNeedsPairing
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	if !client.SupportsFeature(kongd.FeatureRemoteHostV1) {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopUnsupported
		})
		return
	}
	// Fetch status and displays in parallel (1 RTT instead of 2), and defer
	// expensive SCShareableContent window enumeration to the background once
	// the primary display stream is already launching.
	var (
		status    kongd.RemoteHostStatus
		statusErr error
		displays  struct {
			Displays []kongd.RemoteHostDisplay `json:"displays"`
		}
		displaysErr error
		bootWG      sync.WaitGroup
	)
	bootWG.Add(2)
	go func() {
		defer bootWG.Done()
		_, statusErr = client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	}()
	go func() {
		defer bootWG.Done()
		_, displaysErr = client.Call(ctx, "remotehost.displays", map[string]any{}, &displays)
	}()
	bootWG.Wait()
	if statusErr != nil {
		client.Close(context.Background())
		phase, detail := remoteDesktopPhaseForError(statusErr)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	if status.DesktopDeviceID == "" && !status.RemoteScreenView {
		if displaysErr != nil {
			client.Close(context.Background())
			phase, detail := remoteDesktopPhaseForError(displaysErr)
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.phase = phase
				st.detail = detail
			})
			return
		}
	} else if !status.RemoteScreenView {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopRemoteDisabled
		})
		return
	}
	if status.NeedsRestart {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsRestart
		})
		return
	}
	if status.ScreenRecording != kongd.RemoteHostPermissionGranted {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopPermissionNeeded
		})
		return
	}
	var windows struct {
		Windows []kongd.RemoteHostWindow `json:"windows"`
	}
	var defaultTarget kongd.RemoteHostTarget
	if len(displays.Displays) > 0 {
		defaultTarget = kongd.RemoteHostTarget{Kind: "display", DisplayID: displays.Displays[0].ID}
	} else {
		_, _ = client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &windows)
		if len(windows.Windows) > 0 {
			win := windows.Windows[0]
			defaultTarget = kongd.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}
		}
	}
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.client = client
		st.status = status
		st.displays = displays.Displays
		st.windows = windows.Windows
		st.phase = remoteDesktopReady
		st.detail = ""
		if status.ScreenLocked && status.AutoUnlockEnabled && status.AutoUnlockPasswordSet && !st.autoUnlocking {
			st.autoUnlocking = true
			go a.remoteDesktopAutoUnlockAsync(gen, client)
		}
		wantAppMode := !a.isDesktopPlatform() && (st.viewMode == rdViewModeApp || (st.viewMode == "" && a.remoteDesktopDefaultViewMode(nil) == rdViewModeApp))
		if wantAppMode {
			if st.viewMode == "" {
				st.viewMode = rdViewModeApp
				st.trackpadMode = false
				if st.appTab == "" {
					st.appTab = "running"
				}
				st.appModeHome = true
			}
			// In mobile App Mode, immediately create and stream the mobile-proportioned
			// virtual display (Snug ScreenPlan) instead of starting on the Mac's 16:9 monitor.
			if status.RemoteDesktopControl && status.AccessibilityReady && !st.virtualDisplayOn && !st.appVirtualEnsuring {
				if !st.targetValid() && defaultTarget.Kind != "" {
					st.target = defaultTarget
				}
				a.remoteDesktopEnsureAppModeVirtualDisplayAsync(gen)
			} else {
				if !st.targetValid() && defaultTarget.Kind != "" {
					st.target = defaultTarget
				}
				if st.targetValid() && st.stream == nil && !st.busy {
					a.startRemoteDesktopTarget(st.target, false)
				}
			}
			a.remoteDesktopOpenAppLibrary(st)
			return
		}
		if !st.targetValid() && defaultTarget.Kind != "" {
			st.target = defaultTarget
		}
		if st.targetValid() && st.stream == nil && !st.busy {
			a.startRemoteDesktopTarget(st.target, false)
		}
		if !a.isDesktopPlatform() {
			a.remoteDesktopRefreshAppLibrary()
		}
	})
	if len(displays.Displays) > 0 {
		go func() {
			wCtx, wCancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer wCancel()
			var bgWins struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			if _, wErr := client.Call(wCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &bgWins); wErr == nil {
				a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
					if st.client == client && !a.remoteDesktopIsAppMode(st) {
						st.windows = bgWins.Windows
					}
				})
			}
		}()
	}
}

func remoteDesktopLooksUnauthorized(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "401") || strings.Contains(text, "403") ||
		strings.Contains(text, "pair this client") || strings.Contains(text, "unauthorized")
}

func (a *app) pairRemoteDesktopPIN() {
	st := a.remoteDesktopState()
	if st.pairingBusy || st.pin == "" {
		return
	}
	st.pairingBusy = true
	st.errText = ""
	gen := st.gen
	recordID := st.recordID
	fingerprint := st.tlsFingerprint
	label := st.label
	pin := strings.TrimSpace(st.pin)
	endpoint := ""
	if conn, ok := a.remoteConnSnapshot(recordID); ok {
		endpoint = conn.activeEndpoint
	}
	stateDir := a.server.cfg.StateDir
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		pairedRec, err := kongd.ExchangePairingPIN(ctx, endpoint, fingerprint, pin, a.remoteClientLabel())
		var rec kongd.HostRecord
		if err == nil {
			rec = a.remoteHostRecord(recordID)
			rec.Token = pairedRec.Token
			if rec.HostID == "" {
				rec.HostID = pairedRec.HostID
			}
			if len(rec.Endpoints) == 0 {
				rec.Endpoints = []string{endpoint}
			}
			if rec.Label == "" {
				rec.Label = label
			}
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.pairingBusy = false
			if err != nil {
				st.errText = err.Error()
				return
			}
			st.pin = ""
			st.phase = remoteDesktopConnecting
		})
		if err == nil {
			go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, stateDir)
		}
	}()
}

func (a *app) pairRemoteDesktopCode() {
	st := a.remoteDesktopState()
	if st.pairingBusy || strings.TrimSpace(st.code) == "" {
		return
	}
	bundle, err := kongd.ParsePairingCode(st.code)
	if err != nil {
		st.errText = err.Error()
		a.invalidateAllWindows()
		return
	}
	st.pairingBusy = true
	st.errText = ""
	gen := st.gen
	recordID := st.recordID
	stateDir := a.server.cfg.StateDir
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		pairedRec, err := kongd.ExchangePairingBundle(ctx, bundle, a.remoteClientLabel())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.pairingBusy = false
			if err != nil {
				st.errText = err.Error()
				return
			}
			st.code = ""
			st.phase = remoteDesktopConnecting
		})
		if err == nil {
			rec := a.remoteHostRecord(recordID)
			rec.Token = pairedRec.Token
			if len(rec.Endpoints) == 0 {
				rec.Endpoints = pairedRec.Endpoints
			}
			go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, stateDir)
		}
	}()
}

func (a *app) remoteHostRecord(hostID string) kongd.HostRecord {
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.HostID == hostID || rec.ID == hostID {
			return rec
		}
	}
	return kongd.HostRecord{HostID: hostID, ID: hostID}
}

const (
	rdFPS60      = 60
	rdFPS120     = 120
	rdFPS144     = 144
	rdFPSDefault = rdFPS120
)

func remoteDesktopEffectiveMaxFPS(fps int) int {
	switch fps {
	case rdFPS60, rdFPS120, rdFPS144:
		return fps
	default:
		return rdFPSDefault
	}
}

func remoteDesktopCaptureOptionsForQuality(client *kongd.Client, target kongd.RemoteHostTarget, quality string, maxFPS int, preferJPEG bool) kongd.RemoteHostCaptureOptions {
	opts := kongd.RemoteHostCaptureOptions{Target: target}
	if preferJPEG {
		opts.Mode = kongd.RemoteHostCaptureSnapshot
		opts.Codec = kongd.RemoteHostCodecJPEG
		opts.Preset = "snapshot"
		return opts
	}
	opts.Mode = kongd.RemoteHostCaptureLive
	useHEVC := client != nil && client.SupportsFeature(kongd.FeatureRemoteHostHEVCV1)
	if useHEVC {
		opts.Codec = kongd.RemoteHostCodecHEVC
	} else {
		opts.Codec = kongd.RemoteHostCodecH264
	}
	effFPS := remoteDesktopEffectiveMaxFPS(maxFPS)
	switch quality {
	case rdQualityLow:
		opts.Preset = "standard"
		opts.MaxWidth = 1280
		opts.MaxHeight = 720
		opts.FPS = 30
	case rdQualityBalanced:
		opts.Preset = "standard"
		opts.MaxWidth = 1920
		opts.MaxHeight = 1920
		opts.FPS = effFPS
	default:
		opts.Preset = "high"
		opts.MaxWidth = 2560
		opts.MaxHeight = 2560
		opts.FPS = effFPS
	}
	return opts
}

// startRemoteDesktopTarget stops the previous capture before starting the new
// one, so switching displays or quality never leaves an orphan stream running.
func (a *app) startRemoteDesktopTarget(target kongd.RemoteHostTarget, snapshot bool) {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	hadFrame := st.phase == remoteDesktopStreaming && (st.jpeg != nil || st.surface != nil)
	closeRemoteHostStreamAsync(st.stream)
	if !hadFrame {
		if st.svc != nil {
			_ = st.svc.SetVisible(false)
			_ = st.svc.Reset()
		}
		st.svcVisible = false
		st.decoderConfigured = false
		st.hasDecodedFrame = false
		st.surface = nil
		st.jpeg = nil
		st.phase = remoteDesktopConnecting
		st.switching = false
	} else {
		// Keep the previous frame subtly dimmed underneath while switching
		// display or quality so there is never a jarring black flash.
		st.switching = true
	}
	st.stream = nil
	st.localLeaseClear()
	st.target = target
	st.busy = true
	st.detail = ""
	st.measuredFPS = 0
	preferJPEG := st.preferJPEG || snapshot
	quality := st.quality
	if quality == "" {
		quality = rdQualityHigh
		st.quality = quality
	}
	effFPS := remoteDesktopEffectiveMaxFPS(st.targetFPS)
	st.targetFPS = effFPS
	a.invalidateAllWindows()

	opts := remoteDesktopCaptureOptionsForQuality(client, target, quality, effFPS, preferJPEG)
	if opts.Mode == kongd.RemoteHostCaptureLive && target.Kind == "display" {
		// Suppress baked-in cursor in live display video so macOS uses native
		// 120Hz NSCursor / CursorOverlayLayer and iOS uses CursorOverlayLayer +
		// PointerLoupeView with zero double-cursors.
		opts.ShowCursor = false
		opts.CaptureAudio = st.audioEnabled
		opts.HDR = st.hdrEnabled
		opts.Chroma444 = st.chroma444Enabled && !st.hdrEnabled
	} else {
		opts.ShowCursor = true
	}
	st.audioCaptured = opts.CaptureAudio
	if !st.virtualDisplayOn {
		st.aspectSized = false
	}
	if st.audioSvc == nil {
		st.audioSvc = &atomic.Pointer[remoteview.Service]{}
	}
	audioSvcPtr := st.audioSvc
	telemetryFlags := st.ensureTelemetryFlags()
	st.syncTelemetryFlags()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if oldSession != "" {
			if oldLease != "" {
				_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			_, _ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
		}
		var res kongd.RemoteHostStartResult
		if _, err := client.Call(ctx, "remotehost.capture.start", opts, &res); err != nil {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.busy = false
				if !snapshot && !remoteDesktopErrorIsTerminal(err) && st.targetValid() {
					delay := st.nextAutoRecoverDelay()
					if st.surface != nil || st.jpeg != nil {
						st.switching = true
					} else {
						st.phase = remoteDesktopConnecting
					}
					st.detail = ""
					go a.remoteDesktopAutoRecoverAsync(gen, client, delay)
					return
				}
				phase, detail := remoteDesktopPhaseForError(err)
				st.switching = false
				st.phase = phase
				st.detail = detail
			})
			return
		}
		stream, err := client.DialHostStream(ctx, res.SessionID, res.Ticket)
		if err != nil {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.busy = false
				if !snapshot && !remoteDesktopErrorIsTerminal(err) && st.targetValid() {
					delay := st.nextAutoRecoverDelay()
					if st.surface != nil || st.jpeg != nil {
						st.switching = true
					} else {
						st.phase = remoteDesktopConnecting
					}
					st.detail = ""
					go a.remoteDesktopAutoRecoverAsync(gen, client, delay)
					return
				}
				st.switching = false
				st.phase = remoteDesktopError
				st.detail = err.Error()
			})
			return
		}
		stream.OnAudio(func(data []byte, ptsMicros int64) {
			if p := audioSvcPtr.Load(); p != nil && *p != nil {
				_ = (*p).DecodeAudio(data, ptsMicros)
			}
		})
		stream.OnCursorShape(func(shape string) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream == stream && st.cursorShape != shape {
					st.cursorShape = shape
				}
			})
		})
		stream.OnCursorState(func(cs kongd.RemoteHostCursorState) {
			a.postHubUIUpdate(func() {
				st := a.remoteDesktopState()
				if !st.open || st.gen != gen || st.stream != stream {
					return
				}
				shapeChanged := cs.Shape != "" && st.cursorShape != cs.Shape
				if shapeChanged {
					st.cursorShape = cs.Shape
				}
				if st.svc != nil {
					_ = st.svc.SetRemoteCursor(cs.X, cs.Y, cs.Shape, cs.Visible)
				}
				if shapeChanged {
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
				}
			})
		})
		stream.OnClipboard(func(text string) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream || st.clipboardSyncDisabled || text == "" || text == st.lastClipboard {
					return
				}
				st.lastClipboard = text
				if st.writeClipboard != nil {
					st.writeClipboard(text)
				}
				a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardPulled())
			})
		})
		stream.OnClipboardImage(func(png []byte) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream || st.clipboardSyncDisabled || len(png) == 0 || st.svc == nil {
					return
				}
				if err := st.svc.WriteClipboardImage(png); err == nil {
					a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardImagePulled())
				}
			})
		})
		stream.OnPongMicros(func(rttUs int64) {
			a.postHubUIUpdate(func() {
				st := a.remoteDesktopState()
				if !st.open || st.gen != gen || st.stream != stream || !st.showDebugHUD {
					return
				}
				rttMs := (rttUs + 500) / 1000
				if !st.hasRTT || st.rttUs != rttUs || st.rttMs != rttMs {
					st.hasRTT = true
					st.rttUs = rttUs
					st.rttMs = rttMs
					a.invalidateAllWindows()
				}
			})
		})
		stream.OnControlReleased(func(leaseID, reason string) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream {
					return
				}
				if st.leaseID != "" && (leaseID == "" || st.leaseID == leaseID) {
					st.localLeaseClear()
					// If an older server released control due to idle timeout,
					// immediately re-acquire so control is never interrupted.
					if reason != "revoked" && a.remoteDesktopCanAutoAcquire(st) && !st.acquiringLease && !st.busy {
						a.remoteDesktopAcquireControl()
					}
				}
			})
		})
		if target.Kind == "display" && target.DisplayID != 0 {
			go a.remoteDesktopFetchDisplayModes(gen, client, target.DisplayID)
		}
		initialTransport := stream.Transport()
		initialPathKind := ""
		if client != nil {
			if pi, ok := client.IrohPathInfo(); ok {
				initialPathKind = pi.PathKind
				if pi.RTTMs > 0 {
					stream.UpdateRTT(time.Duration(pi.RTTMs) * time.Millisecond)
				}
			}
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.busy = false
			st.switching = false
			st.autoRecoverAttempts = 0
			if st.svc != nil {
				_ = st.svc.Reset()
			}
			st.decoderConfigured = false
			st.hasDecodedFrame = false
			st.stream = stream
			st.sessionID = res.SessionID
			st.codec = res.Codec
			st.streamFPS = res.FPS
			if !snapshot && res.Codec.IsVideo() {
				// Mount the native video surface eagerly so AppKit/UIKit attaches
				// and lays out AVSampleBufferDisplayLayer before Frame 1 arrives.
				_ = a.ensureRemoteDesktopVideoService(st)
			}
			st.transportName = initialTransport
			st.irohPathKind = initialPathKind
			st.cursorShape = ""
			st.zoom, st.panX, st.panY = 1, 0, 0
			st.scaleActual = false
			st.phase = remoteDesktopStreaming
			st.pausedAt = time.Time{}
			st.canvasPendingFocus = true
			// Auto-acquire control like Parsec / Apple Screen Sharing when the
			// host already granted control AND Accessibility is ready, and the
			// user hasn't explicitly opted into View-Only mode.
			if !snapshot && st.target.Kind == "display" && st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.userViewOnly &&
				st.leaseID == "" && !st.busy {
				a.remoteDesktopAcquireControl()
			}
		})
		go a.remoteDesktopReadLoop(gen, client, stream, audioSvcPtr, telemetryFlags, opts.Mode == kongd.RemoteHostCaptureSnapshot)
	}()
}

func (st *remoteDesktopState) localLeaseClear() {
	st.leaseID = ""
	st.pressActive = false
	st.pressDragged = false
	st.trackpadDrag = false
	st.cursorShape = ""
}

func remoteDesktopErrorIsTerminal(err error) bool {
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied,
			kongd.ErrCodePermissionNeedsRestart, kongd.ErrCodeRemoteDisabled,
			kongd.ErrCodeDesktopIdentityRequired, kongd.ErrCodeRemoteHostUnsupported:
			return true
		}
	}
	return false
}

func (st *remoteDesktopState) nextAutoRecoverDelay() time.Duration {
	st.lastAutoRecoverAt = time.Now()
	st.autoRecoverAttempts++
	switch {
	case st.autoRecoverAttempts <= 1:
		return 350 * time.Millisecond
	case st.autoRecoverAttempts == 2:
		return 800 * time.Millisecond
	case st.autoRecoverAttempts == 3:
		return 1500 * time.Millisecond
	default:
		return 3 * time.Second
	}
}

func (a *app) remoteDesktopAutoRecoverAsync(gen uint64, client *kongd.Client, delay time.Duration) {
	if delay <= 0 {
		delay = 350 * time.Millisecond
	}
	time.Sleep(delay)
	pCtx, pCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	var probe kongd.RemoteHostStatus
	_, pErr := client.Call(pCtx, "remotehost.status", map[string]any{}, &probe)
	pCancel()
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.stream != nil || st.busy {
			return
		}
		if pErr == nil && st.client == client && st.targetValid() {
			st.status = probe
			a.startRemoteDesktopTarget(st.target, false)
			return
		}
		a.remoteDesktopRetryConnect()
	})
}

func (a *app) remoteDesktopReadLoop(gen uint64, client *kongd.Client, stream *kongd.RemoteHostStream, activeSvcPtr *atomic.Pointer[remoteview.Service], telemetryFlags *atomic.Uint32, snapshot bool) {
	loopDone := make(chan struct{})
	defer close(loopDone)
	var frameCounter atomic.Int64
	if !snapshot {
		// Periodic 1s telemetry/path refresh strictly bound to this active stream
		// so RTT ping, Iroh direct/relay upgrade, and FPS stay live even when the
		// remote screen is static (ScreenCaptureKit emits 0 frames while idle).
		// All FFI/network queries stay off the main thread, and main-thread updates
		// are posted only when a visible telemetry value actually changed.
		go func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			lastReportedFPS := -1
			lastTransport := ""
			lastPathKind := ""
			lastShownFPSInt := -1
			var lastHUDStats remoteview.FrameStats
			hasLastHUDStats := false
			pingTicks := 0
			for {
				select {
				case <-loopDone:
					return
				case <-tick.C:
					pingTicks++
					fps := int(frameCounter.Swap(0))
					var stats remoteview.FrameStats
					hasStats := false
					if activeSvcPtr != nil {
						if p := activeSvcPtr.Load(); p != nil && *p != nil {
							stats = (*p).Stats()
							hasStats = true
						}
					}
					transport := stream.Transport()
					pathKind := ""
					var reportedRTTMs int64
					if client != nil {
						if pi, ok := client.IrohPathInfo(); ok {
							pathKind = pi.PathKind
							reportedRTTMs = pi.RTTMs
							if pi.RTTMs > 0 {
								stream.UpdateRTT(time.Duration(pi.RTTMs) * time.Millisecond)
							}
						}
					}
					var flags uint32
					if telemetryFlags != nil {
						flags = telemetryFlags.Load()
					}
					hudOrInfoOpen := flags&rdTelemetryFlagHUDOrInfo != 0
					debugHUD := flags&rdTelemetryFlagDebugHUD != 0
					// Keep RTP reassembler RTT accurate even when Debug HUD is closed
					// (e.g. initial relay state or iOS/WS where Iroh RTTMs == 0).
					if debugHUD || (reportedRTTMs <= 0 && pingTicks%3 == 1) {
						go func() { _ = stream.Ping(time.Now().UnixMicro()) }()
					}

					changed := false
					if fps != lastReportedFPS {
						lastReportedFPS = fps
						changed = true
					}
					if transport != "" && transport != lastTransport {
						lastTransport = transport
						changed = true
					}
					if pathKind != "" && pathKind != lastPathKind {
						lastPathKind = pathKind
						changed = true
					}
					if hasStats {
						shownInt := int(stats.ShownFPS + 0.5)
						if shownInt != lastShownFPSInt {
							lastShownFPSInt = shownInt
							changed = true
						}
						if hudOrInfoOpen && (!hasLastHUDStats ||
							lastHUDStats.Decoded != stats.Decoded ||
							lastHUDStats.Dropped != stats.Dropped ||
							lastHUDStats.ShownFPS != stats.ShownFPS ||
							lastHUDStats.Stutters != stats.Stutters ||
							lastHUDStats.BitrateBps != stats.BitrateBps) {
							lastHUDStats = stats
							hasLastHUDStats = true
							changed = true
						}
					}
					if !changed && !debugHUD {
						continue
					}
					a.postHubUIUpdate(func() {
						st := a.remoteDesktopState()
						if !st.open || st.gen != gen || st.stream != stream {
							return
						}
						uiChanged := false
						if st.measuredFPS != fps {
							st.measuredFPS = fps
							uiChanged = true
						}
						if transport != "" && st.transportName != transport {
							st.transportName = transport
							uiChanged = true
						}
						if pathKind != "" && st.irohPathKind != pathKind {
							st.irohPathKind = pathKind
							uiChanged = true
						}
						if hasStats {
							if int(st.shownFPS+0.5) != int(stats.ShownFPS+0.5) {
								uiChanged = true
							}
							if (st.showDebugHUD || st.infoMenuOpen) &&
								(st.frameDecoded != stats.Decoded || st.frameDrops != stats.Dropped ||
									st.shownFPS != stats.ShownFPS || st.stutters != stats.Stutters ||
									st.bitrateBps != stats.BitrateBps) {
								uiChanged = true
							}
							st.frameDecoded = stats.Decoded
							st.frameDrops = stats.Dropped
							st.shownFPS = stats.ShownFPS
							st.decodeMs = stats.DecodeMs
							st.bitrateBps = stats.BitrateBps
							st.stutters = stats.Stutters
							st.stutterTimeline = stats.Timeline
						}
						if uiChanged || st.showDebugHUD {
							a.invalidateAllWindows()
						}
					})
				}
			}
		}()
	}

	// Decouple network frame reads from hardware VideoToolbox decoding via a
	// dedicated decode worker goroutine so RTP/WS reads never stall during
	// decode and decode never stalls waiting for the next network packet.
	type decodeJob struct {
		svc      remoteview.Service
		data     []byte
		keyframe bool
		pts      int64
		barrier  chan struct{}
	}
	var keyframeMisses atomic.Int32
	decodeQ := make(chan decodeJob, 18)
	decodeDone := make(chan struct{})
	go func() {
		defer close(decodeDone)
		for job := range decodeQ {
			if job.barrier != nil {
				close(job.barrier)
				continue
			}
			if job.svc == nil {
				continue
			}
			if derr := job.svc.Decode(job.data, job.keyframe, job.pts); derr != nil {
				if errors.Is(derr, remoteview.ErrKeyframeRequired) {
					misses := keyframeMisses.Add(1)
					go func() {
						_ = stream.RequestKeyframe()
						if misses >= 2 {
							_ = stream.RequestKeyframeReliable()
						}
					}()
				}
			} else {
				keyframeMisses.Store(0)
			}
		}
	}()
	defer func() {
		close(decodeQ)
		<-decodeDone
	}()
	flushDecodeQ := func() {
		ch := make(chan struct{})
		decodeQ <- decodeJob{barrier: ch}
		<-ch
	}

	var lastCodec string
	var lastW, lastH int
	var lastAVCC string
	var svcConfigured bool
	var readerDropWaitIDR bool
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream {
					return
				}
				st.stream = nil
				st.sessionID = ""
				st.measuredFPS = 0
				st.localLeaseClear()
				if snapshot && st.jpeg != nil {
					st.phase = remoteDesktopReady
					st.detail = ""
					return
				}
				if remoteDesktopErrorIsTerminal(err) {
					phase, detail := remoteDesktopPhaseForError(err)
					st.clearVideoSurface()
					st.jpeg = nil
					st.switching = false
					st.phase = phase
					st.detail = detail
					return
				}
				if !snapshot && st.targetValid() {
					delay := st.nextAutoRecoverDelay()
					if st.surface != nil || st.jpeg != nil {
						st.switching = true
					} else {
						st.phase = remoteDesktopConnecting
					}
					st.detail = ""
					go a.remoteDesktopAutoRecoverAsync(gen, client, delay)
					return
				}
				st.phase = remoteDesktopReady
				st.switching = false
				st.clearVideoSurface()
				st.jpeg = nil
				if !errors.Is(err, kongd.ErrRemoteHostStreamEnded) {
					st.detail = err.Error()
				} else {
					st.detail = ""
				}
			})
			return
		}
		frameCounter.Add(1)
		cfg := stream.Config()
		out := remoteDesktopFrame{
			codec:    frame.Codec,
			data:     frame.Data,
			keyframe: frame.Keyframe,
			pts:      frame.PTSMicros,
		}
		if frame.Codec == kongd.RemoteHostCodecJPEG {
			if img, derr := jpeg.Decode(bytes.NewReader(frame.Data)); derr == nil {
				out.bitmap = ui.NewBitmap(img)
				b := img.Bounds()
				out.bitmapW, out.bitmapH = b.Dx(), b.Dy()
			}
		} else {
			if !svcConfigured || cfg.Codec != lastCodec || cfg.Width != lastW || cfg.Height != lastH || cfg.AVCC != lastAVCC {
				out.configure = true
				out.width, out.height, out.fps = cfg.Width, cfg.Height, cfg.FPS
				out.avcc, _ = base64.StdEncoding.DecodeString(cfg.AVCC)
				if len(out.avcc) > 0 {
					lastCodec, lastW, lastH, lastAVCC = cfg.Codec, cfg.Width, cfg.Height, cfg.AVCC
				}
			}
		}

		// Fast path (60fps steady-state video): hand off immediately to the
		// dedicated decode worker goroutine so network reads and VideoToolbox
		// hardware decoding run fully overlapped with ZERO main-thread hops.
		if frame.Codec != kongd.RemoteHostCodecJPEG && !out.configure && svcConfigured && activeSvcPtr != nil {
			if p := activeSvcPtr.Load(); p != nil && *p != nil {
				svc := *p
				if readerDropWaitIDR && !out.keyframe {
					continue
				}
				if out.keyframe && readerDropWaitIDR {
					readerDropWaitIDR = false
					// Drain stale pre-IDR backlog so the fresh keyframe plays immediately.
					for {
						select {
						case old := <-decodeQ:
							if old.barrier != nil {
								close(old.barrier)
							}
						default:
							goto sendJob
						}
					}
				}
			sendJob:
				job := decodeJob{svc: svc, data: out.data, keyframe: out.keyframe, pts: out.pts}
				select {
				case decodeQ <- job:
				default:
					if out.keyframe {
						for {
							select {
							case old := <-decodeQ:
								if old.barrier != nil {
									close(old.barrier)
								}
							default:
								goto sendKFJob
							}
						}
					sendKFJob:
						decodeQ <- job
					} else {
						readerDropWaitIDR = true
						go func() { _ = stream.RequestKeyframe() }()
					}
				}
				continue
			}
		}

		// Slow path: JPEG frame, initial decoder creation, or codec/resolution reconfiguration.
		// Drain any pending fast-path decode jobs first so configureCodec never races Decode.
		flushDecodeQ()
		readerDropWaitIDR = false
		type frameApplyResult struct {
			configured bool
			decoded    bool
		}
		done := make(chan frameApplyResult, 1)
		a.runHubUIUpdate(func() {
			var res frameApplyResult
			defer func() { done <- res }()
			st := a.remoteDesktopState()
			if !st.open || st.gen != gen || st.stream != stream {
				return
			}
			if tr := stream.Transport(); tr != "" {
				st.transportName = tr
			}
			res.configured, res.decoded = a.applyRemoteDesktopFrame(st, client, stream, out)
			a.invalidateAllWindows()
		})
		res := <-done
		if res.configured && res.decoded {
			svcConfigured = true
			keyframeMisses.Store(0)
		} else if !res.decoded && frame.Codec != kongd.RemoteHostCodecJPEG {
			if keyframeMisses.Add(1) >= 2 {
				go func() { _ = stream.RequestKeyframeReliable() }()
			}
		}
	}
}

func (a *app) ensureRemoteDesktopVideoService(st *remoteDesktopState) error {
	if st.svc == nil {
		var (
			svc remoteview.Service
			err error
		)
		if st.newSvc != nil {
			svc, err = st.newSvc()
		} else {
			svc, err = remoteview.New()
		}
		if err != nil {
			return err
		}
		st.svc = svc
		if st.audioSvc == nil {
			st.audioSvc = &atomic.Pointer[remoteview.Service]{}
		}
		svcCopy := svc
		st.audioSvc.Store(&svcCopy)
		_ = svc.SetAudioEnabled(st.audioEnabled && st.phase == remoteDesktopStreaming)
		st.hasLastInteraction = false
		a.bindRemoteDesktopNativeInput(st.gen, svc)
		if surface, err := svc.Surface(); err == nil {
			st.surface = surface
		}
		a.syncRemoteDesktopNativeInteraction()
	}
	if st.surface == nil {
		if surface, err := st.svc.Surface(); err == nil {
			st.surface = surface
		}
	}
	if !st.svcVisible {
		if err := st.svc.SetVisible(true); err != nil {
			st.detail = err.Error()
		} else {
			st.svcVisible = true
		}
	}
	return nil
}

func (a *app) applyRemoteDesktopFrame(st *remoteDesktopState, client *kongd.Client, stream *kongd.RemoteHostStream, frame remoteDesktopFrame) (configuredOK bool, decodedOK bool) {
	if frame.codec == kongd.RemoteHostCodecJPEG {
		if frame.bitmap != nil {
			st.jpeg = frame.bitmap
			st.frameW, st.frameH = frame.bitmapW, frame.bitmapH
			st.hasDecodedFrame = true
			return false, true
		}
		return false, false
	}
	if err := a.ensureRemoteDesktopVideoService(st); err != nil {
		st.preferJPEG = true
		a.startRemoteDesktopTarget(st.target, false)
		return false, false
	}
	st.jpeg = nil
	if frame.configure {
		if len(frame.avcc) == 0 {
			st.decoderConfigured = false
			if stream != nil {
				go func() {
					_ = stream.RequestKeyframe()
					_ = stream.RequestKeyframeReliable()
				}()
			}
			return false, false
		}
		if err := st.svc.ConfigureCodec(string(frame.codec), frame.width, frame.height, frame.avcc); err != nil {
			st.decoderConfigured = false
			st.detail = err.Error()
			return false, false
		}
		st.decoderConfigured = true
		st.frameW, st.frameH = frame.width, frame.height
	}
	if !st.decoderConfigured {
		if stream != nil {
			go func() {
				_ = stream.RequestKeyframe()
				_ = stream.RequestKeyframeReliable()
			}()
		}
		return false, false
	}
	if err := st.svc.Decode(frame.data, frame.keyframe, frame.pts); err != nil {
		if errors.Is(err, remoteview.ErrKeyframeRequired) {
			if stream != nil {
				go func() { _ = stream.RequestKeyframe() }()
			}
			return st.decoderConfigured && st.svcVisible, false
		}
		st.detail = err.Error()
		return st.decoderConfigured && st.svcVisible, false
	}
	st.hasDecodedFrame = true
	if st.detail != "" && st.detail != "control_lease_conflict" && st.detail != "accessibility_required" && st.detail != "needs_restart" && st.detail != "window" {
		st.detail = ""
	}
	_ = client
	return st.decoderConfigured && st.svcVisible, true
}

func remoteDesktopMergeModifiers(st *remoteDesktopState, nativeMods []string) []string {
	if len(nativeMods) == 0 && len(st.modifiers) == 0 {
		return nil
	}
	out := make([]string, 0, len(nativeMods)+len(st.modifiers))
	seen := make(map[string]bool, len(nativeMods)+len(st.modifiers))
	for _, m := range nativeMods {
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.modifiers[name] && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func (a *app) remoteDesktopCanAutoAcquire(st *remoteDesktopState) bool {
	return st != nil &&
		st.open &&
		st.phase == remoteDesktopStreaming &&
		!st.userViewOnly &&
		st.target.Kind == "display" &&
		st.status.RemoteDesktopControl &&
		st.status.AccessibilityReady &&
		st.sessionID != "" &&
		st.client != nil
}

func (a *app) remoteDesktopQueuePendingInput(st *remoteDesktopState, events []kongd.RemoteHostInputEvent) bool {
	if !a.remoteDesktopCanAutoAcquire(st) {
		return false
	}
	now := time.Now()
	if len(st.pendingInputs) > 0 && now.Sub(st.pendingInputAt) > 2*time.Second {
		st.pendingInputs = st.pendingInputs[:0]
	}
	if len(events) > 0 {
		cp := append([]kongd.RemoteHostInputEvent(nil), events...)
		// Coalesce consecutive pure mouse_move updates while re-acquiring lease.
		if len(cp) == 1 && cp[0].Kind == "mouse_move" && len(st.pendingInputs) > 0 {
			last := st.pendingInputs[len(st.pendingInputs)-1]
			if len(last) == 1 && last[0].Kind == "mouse_move" {
				st.pendingInputs[len(st.pendingInputs)-1] = cp
				st.pendingInputAt = now
				goto trigger
			}
		}
		if len(st.pendingInputs) < 32 {
			st.pendingInputs = append(st.pendingInputs, cp)
			st.pendingInputAt = now
		}
	}
trigger:
	if !st.acquiringLease && !st.busy && now.Sub(st.lastAutoAcquireAt) >= 300*time.Millisecond {
		st.lastAutoAcquireAt = now
		a.remoteDesktopAcquireControl()
	}
	return true
}

func (a *app) syncRemoteDesktopNativeInteraction() {
	st := a.remoteDesktopState()
	st.syncTelemetryFlags()
	if st.svc == nil {
		return
	}
	embeddedUnfocused := a.isEmbeddedRemoteDesktop() && !a.isEmbeddedRemoteDesktopFocused()
	activelyControlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display"
	canAutoAcquire := a.remoteDesktopCanAutoAcquire(st)
	isAppMode := a.remoteDesktopIsAppMode(st)
	next := remoteview.InteractionState{
		Controlling:       activelyControlling,
		ObserveOnly:       !activelyControlling && !canAutoAcquire,
		ZoomMode:          st.zoomMode,
		PointerLock:       st.pointerLockDesired && !embeddedUnfocused && !(isAppMode && st.appModeHome),
		TrackpadMode:      st.trackpadMode,
		AppMode:           isAppMode,
		CursorShape:       st.cursorShape,
		ChromeBlocking:    st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen || st.mobileSheetOpen || st.unlockModalOpen || embeddedUnfocused || (isAppMode && st.appModeHome),
		NaturalScrolling:  true,
		LocalIME:          st.localIME,
		ShowCursorOverlay: runtime.GOOS == "ios" || !a.isDesktopPlatform() || st.leaseID == "",
		CursorScale:       remoteDesktopEffectiveCursorScale(st.cursorScale),
	}
	if st.hasLastInteraction && st.lastInteraction == next {
		return
	}
	st.lastInteraction = next
	st.hasLastInteraction = true
	_ = st.svc.SetInteraction(next)
}

func (a *app) bindRemoteDesktopNativeInput(gen uint64, svc remoteview.Service) {
	_ = svc.OnInput(func(act remoteview.InputAction) {
		st := a.remoteDesktopState()
		if !st.open || st.gen != gen || st.svc != svc {
			return
		}
		switch act.Kind {
		case "viewport":
			changed := false
			if act.Zoom >= 0.99 && absF(float32(st.zoom-act.Zoom)) > 0.005 {
				st.zoom = act.Zoom
				changed = true
			}
			if st.scaleActual != act.ScaleActual {
				st.scaleActual = act.ScaleActual
				changed = true
			}
			ll, lt := float32(act.LetterLeft), float32(act.LetterTop)
			if absF(st.nativeLetterLeft-ll) > 0.5 || absF(st.nativeLetterTop-lt) > 0.5 {
				st.nativeLetterLeft, st.nativeLetterTop = ll, lt
				changed = true
			}
			if act.ViewWidth > 0 && act.ViewHeight > 0 {
				st.lastCanvasW, st.lastCanvasH = float32(act.ViewWidth), float32(act.ViewHeight)
				if a.remoteDesktopIsAppMode(st) {
					st.appStageW, st.appStageH = float32(act.ViewWidth), float32(act.ViewHeight)
				}
				if st.virtualDisplayOn && st.virtualDisplayID != 0 && st.client != nil {
					var desiredW, desiredH int
					if a.remoteDesktopIsAppMode(st) {
						desiredW, desiredH = rdAppModeVirtualSize(act.ViewWidth, act.ViewHeight, a.phoneWorkspace)
					} else {
						desiredW, desiredH = remoteDesktopVirtualDisplayLogicalSize(act.ViewWidth, act.ViewHeight)
					}
					orientChanged := (desiredW > desiredH) != (st.virtualBaseW > st.virtualBaseH)
					baseChanged := orientChanged || absInt(desiredW-st.virtualBaseW) >= 48 || absInt(desiredH-st.virtualBaseH) >= 48
					if baseChanged {
						st.virtualBaseW, st.virtualBaseH = desiredW, desiredH
					}
					// Keep stepped-up min-width sizes intact while viewing an active wide window
					// unless the client's base viewport itself changed significantly (e.g. phone rotation).
					if (baseChanged || st.appModeHome || st.activeAppWindow == nil) &&
						(orientChanged || absInt(desiredW-st.virtualDisplayW) >= 48 || absInt(desiredH-st.virtualDisplayH) >= 48) {
						st.virtualResizeGen++
						resizeGen := st.virtualResizeGen
						refitAfter := a.remoteDesktopIsAppMode(st) && baseChanged && !st.appModeHome && st.activeAppWindow != nil
						var refitWin kongd.RemoteHostWindow
						if refitAfter {
							refitWin = *st.activeAppWindow
						}
						go func(w, h int) {
							time.Sleep(450 * time.Millisecond)
							a.remoteDesktopResizeVirtualDisplay(gen, resizeGen, w, h)
							if refitAfter {
								time.Sleep(450 * time.Millisecond)
								a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
									if cur.virtualResizeGen == resizeGen && !cur.appModeHome && cur.activeAppWindow != nil && cur.activeAppWindow.ID == refitWin.ID {
										cur.activeAppWidth = 0
										a.remoteDesktopFocusAppWindow(refitWin)
									}
								})
							}
						}(desiredW, desiredH)
					}
				}
			}
			if changed {
				a.invalidateAllWindows()
			}
		case "pip":
			if st.pipActive != act.Active {
				st.pipActive = act.Active
				a.invalidateAllWindows()
			}
		case "pointer_lock":
			if st.pointerLocked != act.Active {
				st.pointerLocked = act.Active
				if act.Active {
					until := time.Now().Add(3 * time.Second)
					st.pointerLockHintUntil = until
					go func() {
						time.Sleep(3050 * time.Millisecond)
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.pointerLockHintUntil.Equal(until) {
								cur.pointerLockHintUntil = time.Time{}
							}
						})
					}()
				} else {
					st.pointerLockHintUntil = time.Time{}
				}
				a.invalidateAllWindows()
			}
		case "keyboard":
			if st.keyboardOpen != act.Active {
				st.keyboardOpen = act.Active
				a.invalidateAllWindows()
			}
		case "occlusion":
			st.occlusionGen++
			occGen := st.occlusionGen
			if act.Active {
				st.occluded = true
				go func() {
					time.Sleep(1500 * time.Millisecond)
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.occluded && cur.occlusionGen == occGen {
							a.pauseRemoteDesktop(true)
						}
					})
				}()
			} else {
				st.occluded = false
				a.resumeRemoteDesktop()
			}
		case "aspect_size":
			if !st.aspectSized && act.ViewWidth > 0 && act.ViewHeight > 0 {
				st.aspectSized = true
				a.resizeRemoteDesktopWindowToAspect(int(act.ViewWidth), int(act.ViewHeight))
			}
		case "drop_hover":
			if st.dropHover != act.Active {
				st.dropHover = act.Active
				a.invalidateAllWindows()
			}
		case "drop_files":
			st.dropHover = false
			a.invalidateAllWindows()
			var paths []string
			if err := json.Unmarshal([]byte(act.Text), &paths); err == nil && len(paths) > 0 {
				a.remoteDesktopUploadDroppedFiles(paths)
			}
		case "dismiss_chrome":
			changed := false
			if st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen {
				st.closeMenus()
				changed = true
			}
			if st.mobileToolbarExpanded {
				st.mobileToolbarExpanded = false
				changed = true
			}
			if a.isEmbeddedRemoteDesktop() {
				a.focusEmbeddedRemoteDesktop()
			}
			if changed {
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateAllWindows()
			}
		case "app_home":
			if a.remoteDesktopIsAppMode(st) && !st.appModeHome {
				a.remoteDesktopOpenAppLibrary(st)
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateAllWindows()
			}
		case "focus_request":
			if a.isEmbeddedRemoteDesktop() {
				a.focusEmbeddedRemoteDesktop()
			}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, nil)
			}
		case "clipboard_paste":
			if !st.clipboardSyncDisabled {
				if st.leaseID == "" {
					if a.remoteDesktopQueuePendingInput(st, nil) {
						st.pendingClipboardSync = true
					}
				} else {
					a.remoteDesktopSyncClipboardToHost()
				}
			}
		case "clipboard_copy":
			if !st.clipboardSyncDisabled {
				go func() {
					time.Sleep(150 * time.Millisecond)
					a.remoteDesktopPullClipboardFromHost()
				}()
			}
		case "release_keys":
			if st.leaseID != "" && len(st.modifiers) > 0 {
				releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.modifiers, st.target.DisplayID)
			}
		case "mouse_move", "mouse_down", "mouse_up", "scroll":
			if st.target.Kind != "display" {
				return
			}
			st.cursorNX, st.cursorNY = act.X, act.Y
			if act.Kind == "mouse_down" {
				st.lastClickAt = time.Now()
			}
			ev := []kongd.RemoteHostInputEvent{{
				Kind:        act.Kind,
				DisplayID:   st.target.DisplayID,
				X:           act.X,
				Y:           act.Y,
				Button:      act.Button,
				Clicks:      act.Clicks,
				DeltaX:      act.DeltaX,
				DeltaY:      act.DeltaY,
				Modifiers:   remoteDesktopMergeModifiers(st, act.Modifiers),
				Precise:     act.Precise,
				ScrollPhase: act.ScrollPhase,
			}}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, ev)
				return
			}
			a.sendRemoteDesktopInput(ev)
			if act.Kind == "mouse_up" {
				a.remoteDesktopConsumeStickyModifiers()
			}
		case "key_down", "key_up":
			if st.target.Kind != "display" {
				return
			}
			ev := []kongd.RemoteHostInputEvent{{
				Kind:       act.Kind,
				DisplayID:  st.target.DisplayID,
				Key:        act.Key,
				HasKeyCode: act.HasKeyCode,
				KeyCode:    act.KeyCode,
				Modifiers:  remoteDesktopMergeModifiers(st, act.Modifiers),
			}}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, ev)
				return
			}
			a.sendRemoteDesktopInput(ev)
			if act.Kind == "key_up" {
				a.remoteDesktopConsumeStickyModifiers()
			}
		case "text":
			if st.target.Kind != "display" || act.Text == "" {
				return
			}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, []kongd.RemoteHostInputEvent{{
					Kind:      "text",
					DisplayID: st.target.DisplayID,
					Text:      act.Text,
				}})
				return
			}
			a.remoteDesktopDispatchVirtualText(act.Text)
		}
	})
}

func (a *app) remoteDesktopAcquireControl() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.sessionID == "" || st.busy || st.acquiringLease {
		return
	}
	if st.target.Kind != "display" {
		st.detail = "window"
		a.invalidateAllWindows()
		return
	}
	st.userViewOnly = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	st.busy = true
	st.acquiringLease = true
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			LeaseID string `json:"lease_id"`
		}
		_, err := client.Call(ctx, "remotehost.control.acquire", map[string]any{"session_id": sessionID}, &out)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.busy = false
			st.acquiringLease = false
			if err != nil {
				st.pendingInputs = nil
				st.pendingClipboardSync = false
				if apiErr, ok := err.(*kongd.APIError); ok {
					switch apiErr.Code {
					case kongd.ErrCodeControlLeaseConflict:
						st.detail = "control_lease_conflict"
					case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied:
						st.detail = "accessibility_required"
					case kongd.ErrCodePermissionNeedsRestart:
						st.detail = "needs_restart"
					default:
						st.detail = apiErr.Message
					}
				} else {
					st.detail = err.Error()
				}
				return
			}
			st.leaseID = out.LeaseID
			st.detail = ""
			st.canvasPendingFocus = true
			if st.pendingClipboardSync {
				st.pendingClipboardSync = false
				if !st.clipboardSyncDisabled {
					a.remoteDesktopSyncClipboardToHost()
				}
			}
			if len(st.pendingInputs) > 0 {
				queued := st.pendingInputs
				queuedAt := st.pendingInputAt
				st.pendingInputs = nil
				if time.Since(queuedAt) <= 2*time.Second {
					for _, batch := range queued {
						a.sendRemoteDesktopInput(batch)
					}
				}
			}
		})
	}()
}

func (a *app) remoteDesktopReleaseControl() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.sessionID == "" || st.leaseID == "" {
		return
	}
	st.userViewOnly = true
	st.pendingInputs = nil
	st.pendingClipboardSync = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	st.leaseID = ""
	st.keyboardOpen = false
	st.kbFocusBind = false
	releaseRemoteKeys(client, sessionID, leaseID, st.modifiers, st.target.DisplayID)
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
			"session_id": sessionID, "lease_id": leaseID,
		}, nil)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.detail = ""
		})
	}()
}

func remoteDesktopKeyUpName(name string) string {
	switch name {
	case "cmd":
		return "command"
	case "ctrl":
		return "control"
	}
	return name
}

func remoteDesktopReleaseEvents(mods map[string]bool, displayID uint32) []kongd.RemoteHostInputEvent {
	events := make([]kongd.RemoteHostInputEvent, 0, len(mods))
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if mods[name] {
			events = append(events, kongd.RemoteHostInputEvent{
				Kind: "key_up", DisplayID: displayID, Key: remoteDesktopKeyUpName(name),
			})
		}
	}
	return events
}

func releaseRemoteKeys(client *kongd.Client, sessionID, leaseID string, mods map[string]bool, displayID uint32) {
	events := remoteDesktopReleaseEvents(mods, displayID)
	for name := range mods {
		delete(mods, name)
	}
	if len(events) == 0 || client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.input.send", map[string]any{
			"session_id": sessionID, "lease_id": leaseID, "events": events,
		}, nil)
	}()
}

func (a *app) sendRemoteDesktopInput(events []kongd.RemoteHostInputEvent) {
	st := a.remoteDesktopState()
	if len(events) == 0 || st.leaseID == "" {
		return
	}
	stream := st.stream
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	if stream != nil {
		stream.SendInputAsync(leaseID, events)
		return
	}
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.input.send", map[string]any{
			"session_id": sessionID, "lease_id": leaseID, "events": events,
		}, nil)
	}()
}

// remoteDesktopNormalizedPoint maps a point inside the view to 0..1 on the
// shared display, removing the letterbox bars first.
func remoteDesktopNormalizedPoint(ev ui.InputEvent, view ui.Rect, frameW, frameH int) (float64, float64, bool) {
	return remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, frameW, frameH, 1, 0, 0)
}

func remoteDesktopNormalizedPointWithViewport(px, py float32, view ui.Rect, frameW, frameH int, zoom, panX, panY float64) (float64, float64, bool) {
	ux, uy := px, py
	if zoom > 1.001 && view.W > 0 && view.H > 0 {
		cx := view.W / 2
		cy := view.H / 2
		ux = float32((float64(px)-float64(cx)-panX*float64(view.W))/zoom) + cx
		uy = float32((float64(py)-float64(cy)-panY*float64(view.H))/zoom) + cy
	}
	x, y, w, h := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	nx := (ux - x) / w
	ny := (uy - y) / h
	if nx < 0 || nx > 1 || ny < 0 || ny > 1 {
		return 0, 0, false
	}
	return float64(nx), float64(ny), true
}

// remoteDesktopNormalizedPointClamped maps any pointer coordinate (even in
// letterbox margins during an active drag) into [0, 1] so drags and mouse_up
// are never dropped at screen edges.
func remoteDesktopNormalizedPointClamped(px, py float32, view ui.Rect, frameW, frameH int, zoom, panX, panY float64) (float64, float64, bool) {
	ux, uy := px, py
	if zoom > 1.001 && view.W > 0 && view.H > 0 {
		cx := view.W / 2
		cy := view.H / 2
		ux = float32((float64(px)-float64(cx)-panX*float64(view.W))/zoom) + cx
		uy = float32((float64(py)-float64(cy)-panY*float64(view.H))/zoom) + cy
	}
	x, y, w, h := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return remoteDesktopClamp01(float64((ux - x) / w)), remoteDesktopClamp01(float64((uy - y) / h)), true
}

// remoteDesktopPointToView maps normalized 0..1 display coordinates back into
// view pixel coordinates (accounting for letterbox and GPU zoom/pan) so the
// mobile virtual cursor sits on the exact target pixel.
func remoteDesktopPointToView(nx, ny float64, view ui.Rect, frameW, frameH int, zoom, panX, panY float64) (float32, float32, bool) {
	if view.W <= 0 || view.H <= 0 {
		return 0, 0, false
	}
	x, y, w, h := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	ux := x + float32(remoteDesktopClamp01(nx))*w
	uy := y + float32(remoteDesktopClamp01(ny))*h
	if zoom > 1.001 {
		cx := view.W / 2
		cy := view.H / 2
		ux = float32(float64(ux-cx)*zoom+panX*float64(view.W)) + cx
		uy = float32(float64(uy-cy)*zoom+panY*float64(view.H)) + cy
	}
	return ux, uy, true
}

func remoteDesktopUICursor(shape string) ui.Cursor {
	switch shape {
	case "pointer":
		return ui.CursorPointer
	case "text":
		return ui.CursorText
	case "crosshair":
		return ui.CursorCrosshair
	case "grab":
		return ui.CursorGrab
	case "grabbing":
		return ui.CursorGrabbing
	case "resize_ew":
		return ui.CursorResizeEW
	case "resize_ns":
		return ui.CursorResizeNS
	case "not_allowed":
		return ui.CursorNotAllowed
	default:
		return ui.CursorDefault
	}
}

func remoteDesktopClamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (a *app) remoteDesktopSetViewport(zoom, panX, panY float64) {
	st := a.remoteDesktopState()
	if zoom <= 1.01 {
		zoom, panX, panY = 1, 0, 0
	} else if zoom > 4 {
		zoom = 4
	}
	maxPan := (zoom - 1) / 2
	if maxPan < 0 {
		maxPan = 0
	}
	if panX < -maxPan {
		panX = -maxPan
	} else if panX > maxPan {
		panX = maxPan
	}
	if panY < -maxPan {
		panY = -maxPan
	} else if panY > maxPan {
		panY = maxPan
	}
	st.zoom, st.panX, st.panY = zoom, panX, panY
	if st.svc != nil {
		_ = st.svc.SetViewport(zoom, panX, panY)
	}
	if zoom <= 1.01 {
		st.scaleActual = false
	}
}

// remoteDesktopActualScale computes the zoom factor that displays the remote
// display at crisp 1:1 actual pixels relative to the current Fit-to-Window view.
func remoteDesktopActualScale(st *remoteDesktopState) float64 {
	if st == nil || st.frameW <= 0 || st.frameH <= 0 || st.lastCanvasW <= 0 || st.lastCanvasH <= 0 {
		return 1.5
	}
	_, _, fitW, fitH := remoteDesktopLetterbox(st.lastCanvasW, st.lastCanvasH, st.frameW, st.frameH)
	if fitW <= 0 || fitH <= 0 {
		return 1.5
	}
	z := float64(st.frameW) / float64(fitW)
	if z < 1.15 {
		return 1.5
	}
	if z > 4 {
		return 4
	}
	return z
}

func (a *app) remoteDesktopToggleScale() {
	st := a.remoteDesktopState()
	if st.svc != nil && st.codec.IsVideo() {
		nextActual := st.zoom <= 1.01
		st.scaleActual = nextActual
		_ = st.svc.SetScaleMode(nextActual)
		a.invalidateAllWindows()
		return
	}
	if st.zoom > 1.01 {
		st.scaleActual = false
		a.remoteDesktopSetViewport(1, 0, 0)
	} else {
		st.scaleActual = true
		a.remoteDesktopSetViewport(remoteDesktopActualScale(st), 0, 0)
	}
	a.invalidateAllWindows()
}

// remoteDesktopTapModifier implements 3-state modifier ergonomics:
// single tap -> one-shot sticky (accent circle, auto-releases after next key),
// double tap within 420ms -> locked (accent circle + white underline bar),
// tap while locked -> unlock & release.
func (a *app) remoteDesktopTapModifier(id, keyName string, now time.Time) {
	st := a.remoteDesktopState()
	if st.modifiers == nil {
		st.modifiers = map[string]bool{}
	}
	if st.modLocked == nil {
		st.modLocked = map[string]bool{}
	}
	if st.modLastTap == nil {
		st.modLastTap = map[string]time.Time{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if st.modLocked[id] {
		delete(st.modLocked, id)
		delete(st.modifiers, id)
		delete(st.modLastTap, id)
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	if st.modifiers[id] {
		if prev := st.modLastTap[id]; !prev.IsZero() && now.Sub(prev) <= 420*time.Millisecond {
			st.modLocked[id] = true
			st.modLastTap[id] = now
			return
		}
		delete(st.modifiers, id)
		delete(st.modLastTap, id)
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	st.modifiers[id] = true
	st.modLastTap[id] = now
	a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
		Kind: "key_down", DisplayID: st.target.DisplayID, Key: keyName,
		Modifiers: remoteDesktopEventModifiers(st, 0),
	}})
}

// remoteDesktopModifierPressDown handles pointer-down on a 4-state mobile
// modifier key (hold >= 300ms -> active while held, released on lift;
// quick tap -> one-shot sticky; double tap -> locked; tap while locked -> off).
func (a *app) remoteDesktopModifierPressDown(id, keyName string, now time.Time) {
	st := a.remoteDesktopState()
	if st.modifiers == nil {
		st.modifiers = map[string]bool{}
	}
	if st.modHoldStart == nil {
		st.modHoldStart = map[string]time.Time{}
	}
	if st.modHolding == nil {
		st.modHolding = map[string]bool{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	st.modHoldStart[id] = now
	if !st.modifiers[id] {
		st.modHolding[id] = true
		st.modifiers[id] = true
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "key_down", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
	} else {
		st.modHolding[id] = false
	}
}

// remoteDesktopModifierPressUp resolves pointer-up for a 4-state modifier key.
func (a *app) remoteDesktopModifierPressUp(id, keyName string, now time.Time) {
	st := a.remoteDesktopState()
	if now.IsZero() {
		now = time.Now()
	}
	started := st.modHoldStart[id]
	wasHolding := st.modHolding[id]
	delete(st.modHoldStart, id)
	delete(st.modHolding, id)
	if !started.IsZero() && now.Sub(started) >= 300*time.Millisecond {
		// Press-and-hold released: immediately lift the modifier.
		delete(st.modLocked, id)
		delete(st.modifiers, id)
		delete(st.modLastTap, id)
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	if wasHolding {
		// Quick tap from Off: key_down already sent on down; mark sticky timestamp.
		if st.modLastTap == nil {
			st.modLastTap = map[string]time.Time{}
		}
		st.modLastTap[id] = now
		return
	}
	// Quick tap while already sticky or locked: delegate to 3-state transition.
	a.remoteDesktopTapModifier(id, keyName, now)
}

// remoteDesktopConsumeStickyModifiers releases one-shot sticky modifiers after
// a key or click while preserving double-tap locked modifiers.
func (a *app) remoteDesktopConsumeStickyModifiers() {
	st := a.remoteDesktopState()
	if len(st.modifiers) == 0 {
		return
	}
	var ups []kongd.RemoteHostInputEvent
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.modifiers[name] && !st.modLocked[name] {
			delete(st.modifiers, name)
			delete(st.modLastTap, name)
			ups = append(ups, kongd.RemoteHostInputEvent{
				Kind: "key_up", DisplayID: st.target.DisplayID, Key: remoteDesktopKeyUpName(name),
			})
		}
	}
	if len(ups) > 0 {
		a.sendRemoteDesktopInput(ups)
	}
}

func (a *app) remoteDesktopShowToast(text string) {
	if text == "" {
		return
	}
	st := a.remoteDesktopState()
	st.toastText = text
	st.toastUntil = time.Now().Add(1800 * time.Millisecond)
	gen := st.gen
	until := st.toastUntil
	a.invalidateAllWindows()
	go func() {
		time.Sleep(1850 * time.Millisecond)
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.toastUntil.Equal(until) {
				cur.toastText = ""
				cur.toastUntil = time.Time{}
			}
		})
	}()
}

func (a *app) remoteDesktopSyncClipboardToHost() {
	st := a.remoteDesktopState()
	if st.stream == nil || st.leaseID == "" {
		return
	}
	stream := st.stream
	leaseID := st.leaseID
	text := ""
	if st.readClipboard != nil {
		text = st.readClipboard()
	}
	if text != "" {
		st.lastClipboard = text
		a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardSent())
		stream.SendClipboardAsync(leaseID, &text, nil)
		return
	}
	// Rich image clipboard fallback when pasteboard holds an image instead of text.
	if st.svc != nil {
		if png, err := st.svc.ReadClipboardImage(); err == nil && len(png) > 0 {
			a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardImageSent())
			stream.SendClipboardAsync(leaseID, nil, png)
		}
	}
}

func (a *app) remoteDesktopToggleAudio() {
	st := a.remoteDesktopState()
	st.audioEnabled = !st.audioEnabled
	if st.svc != nil {
		_ = st.svc.SetAudioEnabled(st.audioEnabled && st.phase == remoteDesktopStreaming)
	}
	// If audio is enabled now but the active stream didn't enable host audio capture,
	// restart the capture so ScreenCaptureKit starts streaming AAC audio.
	if st.audioEnabled && !st.audioCaptured && st.phase == remoteDesktopStreaming && st.target.Kind == "display" && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
		return
	}
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopToggleHDR() {
	st := a.remoteDesktopState()
	st.hdrEnabled = !st.hdrEnabled
	if st.hdrEnabled {
		st.chroma444Enabled = false
	}
	if st.targetValid() && st.client != nil && st.target.Kind == "display" {
		a.startRemoteDesktopTarget(st.target, false)
		return
	}
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopToggleChroma444() {
	st := a.remoteDesktopState()
	st.chroma444Enabled = !st.chroma444Enabled
	if st.chroma444Enabled {
		st.hdrEnabled = false
	}
	if st.targetValid() && st.client != nil && st.target.Kind == "display" {
		a.startRemoteDesktopTarget(st.target, false)
		return
	}
	a.invalidateAllWindows()
}

func remoteDesktopEffectiveCursorScale(scale float64) float64 {
	if scale <= 0 {
		return 1.0
	}
	if scale < 0.75 {
		return 0.75
	}
	if scale > 2.5 {
		return 2.5
	}
	return scale
}

func (a *app) remoteDesktopSetCursorScale(scale float64) {
	st := a.remoteDesktopState()
	st.cursorScale = remoteDesktopEffectiveCursorScale(scale)
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopStartPiP() {
	st := a.remoteDesktopState()
	if st.svc == nil || st.phase != remoteDesktopStreaming {
		return
	}
	st.pipArmed = true
	_ = st.svc.SetPiPEnabled(true)
	_ = st.svc.StartPiP()
	a.invalidateAllWindows()
}

// remoteDesktopVirtualDisplayLogicalSize computes an aspect-matched logical
// resolution for Kong's virtual display: long side >= 800pt, short side >= 526pt
// (even-rounded up above macOS's 525pt HiDPI threshold so 2x Retina is always
// enabled), capped cleanly within 1280pt for Desktop Mode.
func remoteDesktopVirtualDisplayLogicalSize(viewW, viewH float64) (int, int) {
	if viewW <= 0 || viewH <= 0 {
		return 1280, 800
	}
	longSide := viewW
	shortSide := viewH
	if shortSide > longSide {
		longSide, shortSide = shortSide, longSide
	}
	grow := 1.0
	if longSide < 800 {
		if g := 800.0 / longSide; g > grow {
			grow = g
		}
	}
	if shortSide < 526 {
		if g := 526.0 / shortSide; g > grow {
			grow = g
		}
	}
	w := viewW * grow
	h := viewH * grow
	maxLogical := 1280.0
	if w > maxLogical || h > maxLogical {
		shrink := maxLogical / max(w, h)
		w *= shrink
		h *= shrink
	}
	evenUp := func(v float64, minVal int) int {
		n := int(v + 0.999)
		if n%2 != 0 {
			n++
		}
		if n < minVal {
			n = minVal
		}
		return n
	}
	if viewH >= viewW {
		return evenUp(w, 526), evenUp(h, 800)
	}
	return evenUp(w, 800), evenUp(h, 526)
}

// rdAppModeVirtualSize computes the Snug ScreenFit base logical resolution for
// mobile App Mode from the exact unobstructed client viewport (viewW x viewH):
//   - Phone portrait: base width >= 540pt (Snug ScreenFit.minPhoneWidth), height >= 800pt,
//     matching the exact unobstructed aspect ratio (clamped 1.0..2.0) with guaranteed 2x HiDPI.
//   - Phone landscape: narrowest width >= 800pt with height >= 526pt (clamped aspect 0.3..1.0).
//   - Tablet / iPad: logical width / 1.24 (Snug ScreenFit.tabletScale) for comfortable touch reading.
func rdAppModeVirtualSize(viewW, viewH float64, isPhone bool) (int, int) {
	if viewW <= 0 || viewH <= 0 {
		if isPhone {
			return 540, 950
		}
		return 960, 620
	}
	portrait := viewH >= viewW
	ratio := viewH / viewW
	if portrait {
		if ratio < 1.0 {
			ratio = 1.0
		} else if ratio > 2.0 {
			ratio = 2.0
		}
	} else {
		if ratio < 0.35 {
			ratio = 0.35
		} else if ratio > 1.0 {
			ratio = 1.0
		}
	}

	const (
		minLong       = 800.0
		minShort      = 526.0 // even-rounded up above macOS 525pt HiDPI floor
		minPhonePortW = 540.0
		tabletScale   = 1.24
	)

	var baseW float64
	if isPhone && portrait {
		// Snug portrait phone: start at 540pt and step by 10pt until height >= 800pt.
		w := minPhonePortW
		for w < 1080 && (w*ratio+0.5) < minLong {
			w += 10
		}
		baseW = w
	} else {
		var minW, minH, limitW, limitH float64
		if portrait {
			minW, minH = minShort, minLong
			limitW, limitH = 1080, 2160
		} else {
			minW, minH = minLong, minShort
			limitW, limitH = 1920, 1920
		}
		threshold := minW
		if need := (minH - 0.5) / ratio; need > threshold {
			threshold = need
		}
		wanted := threshold
		if !isPhone {
			if tw := viewW / tabletScale; tw > wanted {
				wanted = tw
			}
		}
		maxWByH := limitH / ratio
		maxW := min(limitW, maxWByH)
		if wanted > maxW {
			wanted = maxW
		}
		baseW = wanted
	}

	iw := int(baseW + 0.5)
	if iw%2 != 0 {
		iw++
	}
	ih := int(float64(iw)*ratio + 0.5)
	if ih%2 != 0 {
		ih++
	}
	if portrait {
		if iw < 526 {
			iw = 526
		}
		if ih < 800 {
			ih = 800
		}
	} else {
		if iw < 800 {
			iw = 800
		}
		if ih < 526 {
			ih = 526
		}
	}
	return iw, ih
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (a *app) remoteDesktopToggleVirtualDisplay() {
	st := a.remoteDesktopState()
	if st.client == nil || st.busy {
		return
	}
	gen := st.gen
	client := st.client
	if st.virtualDisplayOn || st.virtualDisplayID != 0 {
		oldID := st.virtualDisplayID
		st.virtualDisplayOn = false
		st.virtualDisplayID = 0
		st.virtualDisplayW = 0
		st.virtualDisplayH = 0
		st.virtualBaseW = 0
		st.virtualBaseH = 0
		var fallback kongd.RemoteHostTarget
		filtered := make([]kongd.RemoteHostDisplay, 0, len(st.displays))
		for _, d := range st.displays {
			if d.ID == oldID {
				continue
			}
			filtered = append(filtered, d)
			if fallback.Kind == "" || d.IsMain {
				fallback = kongd.RemoteHostTarget{Kind: "display", DisplayID: d.ID}
			}
		}
		st.displays = filtered
		a.remoteDesktopShowToast(a.msg().RemoteDesktopToastVirtualDisplayOff())
		if fallback.Kind != "" {
			a.startRemoteDesktopTarget(fallback, false)
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			_, _ = client.Call(ctx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
		}()
		return
	}
	w, h := remoteDesktopVirtualDisplayLogicalSize(float64(st.lastCanvasW), float64(st.lastCanvasH))
	st.busy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Display kongd.RemoteHostDisplay `json:"display"`
		}
		if _, err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
			"width": w, "height": h, "hidpi": true,
		}, &out); err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.busy = false
				cur.errText = err.Error()
			})
			return
		}
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.busy = false
			cur.virtualDisplayOn = true
			cur.virtualDisplayID = out.Display.ID
			cur.virtualDisplayW = w
			cur.virtualDisplayH = h
			cur.virtualBaseW = w
			cur.virtualBaseH = h
			replaced := false
			for i := range cur.displays {
				if cur.displays[i].ID == out.Display.ID {
					cur.displays[i] = out.Display
					replaced = true
					break
				}
			}
			if !replaced {
				cur.displays = append(cur.displays, out.Display)
			}
			a.remoteDesktopShowToast(a.msg().RemoteDesktopToastVirtualDisplayOn())
			a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
		})
	}()
}

func (a *app) remoteDesktopResizeVirtualDisplay(gen, resizeGen uint64, w, h int) {
	a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.virtualDisplayOn || cur.virtualDisplayID == 0 || cur.virtualResizeGen != resizeGen || cur.client == nil || cur.busy {
			return
		}
		client := cur.client
		oldID := cur.virtualDisplayID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var out struct {
				Display kongd.RemoteHostDisplay `json:"display"`
			}
			if _, err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
				"width": w, "height": h, "hidpi": true,
			}, &out); err != nil {
				return
			}
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if !cur.virtualDisplayOn || cur.virtualResizeGen != resizeGen {
					return
				}
				cur.virtualDisplayID = out.Display.ID
				cur.virtualDisplayW = w
				cur.virtualDisplayH = h
				for i := range cur.displays {
					if cur.displays[i].ID == out.Display.ID {
						cur.displays[i] = out.Display
					}
				}
				// Hitless live resize: when the virtual display resized in-place
				// (same displayID) and our stream is already capturing it, the host's
				// SCStream.updateConfiguration + inline encoder rebuild emits a fresh
				// stream.config frame without ever disconnecting or dropping control.
				if out.Display.ID == oldID && cur.stream != nil && cur.target.Kind == "display" && cur.target.DisplayID == oldID {
					stream := cur.stream
					go func() {
						time.Sleep(120 * time.Millisecond)
						_ = stream.RequestKeyframe()
					}()
					return
				}
				a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: out.Display.ID}, false)
			})
		}()
	})
}

func (a *app) remoteDesktopFetchDisplayModes(gen uint64, client *kongd.Client, displayID uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var out struct {
		Modes []kongd.RemoteHostDisplayMode `json:"modes"`
	}
	if _, err := client.Call(ctx, "remotehost.display.modes", map[string]any{"display_id": displayID}, &out); err != nil {
		return
	}
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.target.Kind == "display" && st.target.DisplayID == displayID {
			st.displayModes = out.Modes
			st.displayModesID = displayID
		}
	})
}

func (a *app) remoteDesktopSetDisplayMode(displayID uint32, w, h int, hidpi bool) {
	st := a.remoteDesktopState()
	if st.client == nil || displayID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "remotehost.display.set_mode", map[string]any{
			"display_id": displayID, "width": w, "height": h, "hidpi": hidpi,
		}, nil); err == nil {
			a.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (a *app) remoteDesktopRestoreDisplayModes() {
	st := a.remoteDesktopState()
	if st.client == nil {
		return
	}
	client := st.client
	gen := st.gen
	displayID := st.target.DisplayID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "remotehost.display.restore_modes", map[string]any{}, nil); err == nil && displayID != 0 {
			a.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (a *app) remoteDesktopUploadDroppedFiles(paths []string) {
	st := a.remoteDesktopState()
	if st.client == nil || st.sessionID == "" || st.leaseID == "" || len(paths) == 0 {
		return
	}
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	gen := st.gen
	go func() {
		sent := 0
		for _, p := range paths {
			info, err := os.Stat(p)
			if err != nil || info.IsDir() || info.Size() > 100<<20 {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			upPath, uErr := client.UploadAttachmentBytes(ctx, filepath.Base(p), "application/octet-stream", data)
			if uErr == nil && upPath != "" {
				if _, sErr := client.Call(ctx, "remotehost.file.save_desktop", map[string]any{
					"session_id":  sessionID,
					"lease_id":    leaseID,
					"upload_path": upPath,
					"filename":    filepath.Base(p),
				}, nil); sErr == nil {
					sent++
				}
			}
			cancel()
		}
		a.remoteDesktopApply(gen, func(_ *remoteDesktopState) {
			if sent > 0 {
				a.remoteDesktopShowToast(fmt.Sprintf(a.msg().RemoteDesktopDropSent(), sent))
			} else {
				a.remoteDesktopShowToast(a.msg().RemoteDesktopDropFailed())
			}
		})
	}()
}

func (a *app) remoteDesktopPullClipboardFromHost() {
	st := a.remoteDesktopState()
	if st.stream == nil {
		return
	}
	stream := st.stream
	go func() { _ = stream.RequestClipboard() }()
}

func (a *app) remoteDesktopSendRightClickAtCursor() {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" {
		return
	}
	st.lastClickAt = time.Now()
	mods := remoteDesktopEventModifiers(st, 0)
	a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
		{Kind: "mouse_down", DisplayID: st.target.DisplayID, X: st.cursorNX, Y: st.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
		{Kind: "mouse_up", DisplayID: st.target.DisplayID, X: st.cursorNX, Y: st.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
	})
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopSendKeyTap(key string, extraMods ...string) {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || key == "" {
		return
	}
	mods := remoteDesktopEventModifiers(st, 0)
	seen := make(map[string]bool, len(mods)+len(extraMods))
	for _, m := range mods {
		seen[m] = true
	}
	for _, m := range extraMods {
		if !seen[m] {
			mods = append(mods, m)
			seen[m] = true
		}
	}
	if key == "v" && seen["cmd"] && !st.clipboardSyncDisabled {
		a.remoteDesktopSyncClipboardToHost()
	}
	a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
		{Kind: "key_down", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
		{Kind: "key_up", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
	})
	a.remoteDesktopConsumeStickyModifiers()
	if (key == "c" || key == "x") && seen["cmd"] && !st.clipboardSyncDisabled {
		go func() {
			time.Sleep(150 * time.Millisecond)
			a.remoteDesktopPullClipboardFromHost()
		}()
	}
}

func (a *app) remoteDesktopDispatchVirtualText(text string) {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || text == "" {
		return
	}
	hasSticky := st.modifiers["cmd"] || st.modifiers["ctrl"] || st.modifiers["alt"]
	if hasSticky && utf8.RuneCountInString(text) == 1 {
		r, _ := utf8.DecodeRuneInString(text)
		lower := strings.ToLower(string(r))
		if len(lower) == 1 && ((lower[0] >= 'a' && lower[0] <= 'z') || (lower[0] >= '0' && lower[0] <= '9') || strings.ContainsRune("-=[]\\;',./` ", r)) {
			key := lower
			if key == " " {
				key = "space"
			}
			a.remoteDesktopSendKeyTap(key)
			a.invalidateAllWindows()
			return
		}
	}
	a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
		Kind:      "text",
		DisplayID: st.target.DisplayID,
		Text:      text,
	}})
	a.remoteDesktopConsumeStickyModifiers()
}

func (a *app) remoteDesktopStepZoom(delta float64) {
	st := a.remoteDesktopState()
	if st.svc != nil && st.codec.IsVideo() {
		factor := 1.25
		if delta < 0 {
			factor = 0.8
		}
		_ = st.svc.StepZoom(factor)
		a.invalidateAllWindows()
		return
	}
	z := st.zoom
	if z < 1 {
		z = 1
	}
	a.remoteDesktopSetViewport(z+delta, st.panX, st.panY)
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopSetQuality(q string) {
	st := a.remoteDesktopState()
	if q == "" || st.quality == q {
		return
	}
	st.quality = q
	st.preferJPEG = false
	if st.targetValid() && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
	} else {
		a.invalidateAllWindows()
	}
}

func (a *app) remoteDesktopSetFPS(fps int) {
	norm := remoteDesktopEffectiveMaxFPS(fps)
	st := a.remoteDesktopState()
	if st.targetFPS == norm && a.prefs.RemoteDesktop.MaxFPS == norm {
		return
	}
	st.targetFPS = norm
	a.prefs.RemoteDesktop.MaxFPS = norm
	a.preferencesChanged()
	if st.quality == rdQualityLow {
		st.quality = rdQualityHigh
	}
	st.preferJPEG = false
	if st.targetValid() && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
	} else {
		a.invalidateAllWindows()
	}
}

func remoteDesktopModifierList(mods ui.Modifiers) []string {
	out := make([]string, 0, 4)
	if mods&ui.Super != 0 {
		out = append(out, "cmd")
	}
	if mods&ui.Ctrl != 0 {
		out = append(out, "ctrl")
	}
	if mods&ui.Alt != 0 {
		out = append(out, "alt")
	}
	if mods&ui.Shift != 0 {
		out = append(out, "shift")
	}
	return out
}

func remoteDesktopEventModifiers(st *remoteDesktopState, mods ui.Modifiers) []string {
	out := remoteDesktopModifierList(mods)
	seen := make(map[string]bool, len(out)+len(st.modifiers))
	for _, name := range out {
		seen[name] = true
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.modifiers[name] && !seen[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	return out
}

var remoteDesktopKeyNames = map[ui.Key]string{
	ui.KeyEnter:        "return",
	ui.KeyEscape:       "escape",
	ui.KeyBackspace:    "backspace",
	ui.KeyTab:          "tab",
	ui.KeySpace:        "space",
	ui.KeyDelete:       "delete",
	ui.KeyHome:         "home",
	ui.KeyEnd:          "end",
	ui.KeyPageUp:       "pageup",
	ui.KeyPageDown:     "pagedown",
	ui.KeyLeft:         "arrowleft",
	ui.KeyRight:        "arrowright",
	ui.KeyUp:           "arrowup",
	ui.KeyDown:         "arrowdown",
	ui.KeyF1:           "f1",
	ui.KeyF2:           "f2",
	ui.KeyF3:           "f3",
	ui.KeyF4:           "f4",
	ui.KeyF5:           "f5",
	ui.KeyF6:           "f6",
	ui.KeyF7:           "f7",
	ui.KeyF8:           "f8",
	ui.KeyF9:           "f9",
	ui.KeyF10:          "f10",
	ui.KeyF11:          "f11",
	ui.KeyF12:          "f12",
	ui.KeyMinus:        "-",
	ui.KeyEqual:        "=",
	ui.KeyBracketLeft:  "[",
	ui.KeyBracketRight: "]",
	ui.KeyBackslash:    "\\",
	ui.KeySemicolon:    ";",
	ui.KeyQuote:        "'",
	ui.KeyComma:        ",",
	ui.KeyPeriod:       ".",
	ui.KeySlash:        "/",
	ui.KeyBackquote:    "`",
}

func remoteDesktopKeyName(key ui.Key) string {
	if name, ok := remoteDesktopKeyNames[key]; ok {
		return name
	}
	if key >= ui.KeyA && key <= ui.KeyZ {
		return string(rune('a' + (key - ui.KeyA)))
	}
	if key >= ui.Key0 && key <= ui.Key9 {
		return string(rune('0' + (key - ui.Key0)))
	}
	return ""
}

// ---------------------------------------------------------------------------
// Palette & Chrome Helpers (Obsidian Dark Cinema Surface)
// ---------------------------------------------------------------------------

type rdChromePalette struct {
	stageBg      ui.Color
	barBg        ui.Color
	pillBg       ui.Color
	pillHover    ui.Color
	pillBorder   ui.Color
	popBg        ui.Color
	popBorder    ui.Color
	fgPrimary    ui.Color
	fgMuted      ui.Color
	fgFaint      ui.Color
	emerald      ui.Color
	emeraldBg    ui.Color
	emeraldRim   ui.Color
	amber        ui.Color
	info         ui.Color
	accent       ui.Color
	danger       ui.Color
	dangerBg     ui.Color
	dangerBorder ui.Color
}

func remoteDesktopChrome(p uiPalette) rdChromePalette {
	return rdChromePalette{
		stageBg:      ui.Hex("#07080C"),
		barBg:        ui.Hex("#11131B"),
		pillBg:       ui.RGBA(255, 255, 255, 0.07),
		pillHover:    ui.RGBA(255, 255, 255, 0.13),
		pillBorder:   ui.RGBA(255, 255, 255, 0.11),
		popBg:        ui.Hex("#171A24"),
		popBorder:    ui.RGBA(255, 255, 255, 0.14),
		fgPrimary:    ui.Hex("#F3F5FA"),
		fgMuted:      ui.RGBA(243, 245, 250, 0.66),
		fgFaint:      ui.RGBA(243, 245, 250, 0.42),
		emerald:      ui.Hex("#34D399"),
		emeraldBg:    ui.RGBA(52, 211, 153, 0.14),
		emeraldRim:   ui.RGBA(52, 211, 153, 0.36),
		amber:        ui.Hex("#FBBF24"),
		info:         ui.Hex("#60A5FA"),
		accent:       p.Accent,
		danger:       ui.Hex("#F87171"),
		dangerBg:     ui.RGBA(248, 113, 113, 0.14),
		dangerBorder: ui.RGBA(248, 113, 113, 0.36),
	}
}

func (a *app) remoteDesktopUseMobileStage(c *ui.Context) bool {
	// Never swap between desktop and mobile stages while resizing a desktop OS
	// window (which would unmount/remount ui.NativeView mid-resize).
	return !a.isDesktopPlatform()
}

func remoteDesktopWindowLabel(w kongd.RemoteHostWindow, fallback string) string {
	appName := strings.TrimSpace(w.AppName)
	title := strings.TrimSpace(w.Title)
	switch {
	case appName != "" && title != "" && appName != title:
		return appName + " · " + title
	case appName != "":
		return appName
	case title != "":
		return title
	default:
		return fallback
	}
}

func (a *app) remoteDesktopActiveTargetLabel(tx locales.Messages) string {
	st := a.remoteDesktopState()
	switch st.target.Kind {
	case "display":
		for _, d := range st.displays {
			if d.ID == st.target.DisplayID {
				if d.Name != "" {
					return d.Name
				}
				return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(d.ID), 10))
			}
		}
		if st.target.DisplayID != 0 {
			return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(st.target.DisplayID), 10))
		}
	case "window":
		for _, w := range st.windows {
			if w.ID == st.target.WindowID {
				return remoteDesktopWindowLabel(w, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(w.ID), 10)))
			}
		}
	}
	return tx.RemoteDesktopSwitchTarget()
}

func (a *app) remoteDesktopTelemetrySummary(tx locales.Messages) string {
	st := a.remoteDesktopState()
	var parts []string
	if st.codec != "" {
		parts = append(parts, strings.ToUpper(string(st.codec)))
	}
	if st.frameW > 0 && st.frameH > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", st.frameW, st.frameH))
	}
	fps := st.measuredFPS
	if fps <= 0 {
		fps = st.streamFPS
	}
	if fps > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", fps))
	}
	return strings.Join(parts, " · ")
}

func (a *app) remoteDesktopRouteSummary(tx locales.Messages) string {
	st := a.remoteDesktopState()
	if st.transportName == "iroh_rtp" {
		pathKind := st.irohPathKind
		if pathKind == "" && st.client != nil {
			if pi, ok := st.client.IrohPathInfo(); ok {
				pathKind = pi.PathKind
			}
		}
		switch pathKind {
		case "direct":
			return tx.RemoteDesktopRouteDirect()
		case "relay":
			return tx.RemoteDesktopRouteRelay()
		}
		// Fallback when PathKind is unavailable (e.g. headless unit tests):
		// high measured RTT (>= 120ms) indicates relay; otherwise check endpoint.
		if st.hasRTT && st.rttUs >= 120_000 {
			return tx.RemoteDesktopRouteRelay()
		}
		if conn, ok := a.remoteConnSnapshot(st.recordID); ok && strings.Contains(strings.ToLower(conn.activeEndpoint), "p2p://") {
			if conn.irohPathKind == "relay" {
				return tx.RemoteDesktopRouteRelay()
			}
			return tx.RemoteDesktopRouteDirect()
		}
		return tx.RemoteDesktopRouteRelay()
	}
	return tx.RemoteDesktopRouteWS()
}

func (a *app) remoteDesktopRetryConnect() {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	rec := a.remoteHostRecord(st.recordID)
	oldClient := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	st.client = nil
	st.pausedAt = time.Time{}
	st.pausedForBackground = false
	st.teardownLocal()
	st.gen++
	gen := st.gen
	st.phase = remoteDesktopConnecting
	st.detail = ""
	st.errText = ""
	st.busy = false
	st.switching = false
	st.autoRecoverAttempts = 0
	st.closeMenus()
	stateDir := a.server.cfg.StateDir
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
	go func() {
		if oldClient != nil {
			cCtx, cCancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
			if oldLease != "" && oldSession != "" {
				_, _ = oldClient.Call(cCtx, "remotehost.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			if oldSession != "" {
				_, _ = oldClient.Call(cCtx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
			}
			cCancel()
			oldClient.Close(context.Background())
		}
		a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, stateDir)
	}()
}

// ---------------------------------------------------------------------------
// Host Picker Dialog (for Local Sessions with Multiple Paired Macs)
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopHostPickerDialog(c *ui.Context, p uiPalette) {
	st := a.remoteDesktopState()
	if !st.pickerOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)
	hosts := a.enabledRemoteHosts()

	ui.DialogBase(c.Key("remote-desktop-picker"), &st.pickerOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(10).Clip()
		closePicker := func() {
			st.pickerOpen = false
			a.invalidateAllWindows()
		}
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 13, 14, 16, 14)
		if a.bindAdaptiveSheetGesture(c, "remote-desktop-picker", sheet, &st.pickerOpen, closePicker, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePicker)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.RemoteDesktopPickHostTitle()).Grow(1).MinWidth(0).FontSize(14).FontWeight(600).TextColor(p.Text).SingleLine()
				settingsButton(c, "rd-picker-close", p, tx.RemoteDesktopClose()).OnClick(closePicker)
			})
			rowH := a.touchControlSize(c, 42)
			ui.Scroll(c.Key("rd-picker-scroll")).FillWidth().MaxHeight(max(160, bodyMaxH)).Children(func() {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, rec := range hosts {
						hostRec := rec
						conn, _ := a.remoteConnSnapshot(hostRec.ID)
						label := displayHostLabel(hostRec.Label)
						if label == "" {
							label = hostRec.ID
						}
						sub := ""
						if conn.activeEndpoint != "" {
							sub = conn.activeEndpoint
						} else if len(hostRec.Endpoints) > 0 {
							sub = hostRec.Endpoints[0]
						}
						btn := ui.ButtonBase(c.Key("rd-pick-host-"+hostRec.ID)).
							FillWidth().MinHeight(rowH).Padding(8, 12).Radius(10).
							Background(trackColor).Border(0.5, p.Border).
							AlignItems(ui.Center).Label(label)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if btn.Hovered() {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								dotColor := p.Muted
								if conn.connected {
									dotColor = p.Success
								} else if conn.connecting {
									dotColor = p.Accent
								}
								ui.Box(c).Size(8, 8).Radius(4).Background(dotColor).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
									if sub != "" {
										ui.Text(c, sub).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
									}
								})
								wsChevronRightIcon.standardView(c, p.Muted).Shrink(0)
							})
						})
						btn.OnClick(func() {
							playTouchHapticLight(c)
							targetBlockID := st.pickerTargetBlockID
							st.pickerOpen = false
							st.pickerTargetBlockID = ""
							if a.isDesktopPlatform() {
								if targetBlockID == "" {
									targetBlockID = a.remoteDesktopWorkspaceAnchorBlockID()
								}
								if targetBlockID != "" {
									a.openRemoteDesktopHostEmbedded(hostRec, targetBlockID)
									return
								}
							}
							a.openRemoteDesktopHostInWindow(hostRec, false)
						})
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				settingsButton(c, "rd-picker-manage", p, tx.RemoteDesktopManageDevices()).MinHeight(a.touchControlSize(c, 30)).OnClick(func() {
					st.pickerOpen = false
					a.openSettingsCategory("devices")
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Dedicated Native Desktop Window View + Adaptive Dialog Entry
// ---------------------------------------------------------------------------

// remoteDesktopWindowView renders the dedicated macOS Remote Desktop window
// (Apple Screen Sharing / Parsec style: 40pt dark toolbar + edge-to-edge video).
func (a *app) remoteDesktopWindowView(c *ui.Context) {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	st.syncTelemetryFlags()
	p := a.themePalette(c.Theme().Dark, uiColors(c.Theme().Dark))
	tx := a.tx(c)
	services := c.Services()
	st.readClipboard = services.ReadClipboard
	st.writeClipboard = services.WriteClipboard
	a.remoteDesktopDesktopStage(c, p, tx, true, func() { a.closeRemoteDesktop(true) })
}

// remoteDesktopDialog renders the remote desktop viewer inside the current
// window when no dedicated OS window is used (iOS/mobile, or headless tests).
func (a *app) remoteDesktopDialog(c *ui.Context, p uiPalette) {
	st := a.remoteDesktopState()
	if !st.open {
		if st.needsCleanup() {
			a.closeRemoteDesktopWith(true, false)
		}
		return
	}
	st.syncTelemetryFlags()
	tx := a.tx(c)
	services := c.Services()
	st.readClipboard = services.ReadClipboard
	st.writeClipboard = services.WriteClipboard
	closePanel := func() { a.closeRemoteDesktop(true) }

	if a.remoteDesktopUseMobileStage(c) {
		a.remoteDesktopMobileStage(c, p, tx, closePanel)
		return
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Hex("#07080C")).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ui.Hex("#07080C")).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			a.remoteDesktopDesktopStage(c, p, tx, false, closePanel)
		})
	})
}

// ---------------------------------------------------------------------------
// 10/10 Desktop Stage: 40pt Obsidian Titlebar + Edge-to-Edge Video Canvas
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopEmbeddedStage(c *ui.Context, p uiPalette, tx locales.Messages, paneW float32, closePanel func(), popOut func()) {
	a.remoteDesktopDesktopStageMode(c, p, tx, false, true, paneW, closePanel, popOut)
}

func (a *app) remoteDesktopDesktopStage(c *ui.Context, p uiPalette, tx locales.Messages, nativeWindow bool, closePanel func()) {
	a.remoteDesktopDesktopStageMode(c, p, tx, nativeWindow, false, 0, closePanel, nil)
}

func (a *app) remoteDesktopDesktopStageMode(c *ui.Context, p uiPalette, tx locales.Messages, nativeWindow bool, embedded bool, paneW float32, closePanel func(), popOut func()) {
	st := a.remoteDesktopState()
	a.ensureRemoteDesktopDefaultViewMode(c)
	ch := remoteDesktopChrome(p)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""
	a.syncRemoteDesktopNativeInteraction()

	// Never hijack Escape while actively controlling the remote Mac.
	// In embedded split-pane mode, Escape only dismisses open popovers without tearing down the tab.
	if !controlling {
		c.OnShortcut(0, ui.KeyEscape, func() {
			if st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen {
				st.closeMenus()
				a.invalidateAllWindows()
				return
			}
			if !embedded && closePanel != nil {
				closePanel()
			}
		})
	}

	leftInset := float32(12)
	rightInset := float32(12)
	barHeight := float32(40)
	barGap := float32(7)
	compact := embedded && (paneW <= 0 || paneW < 640)
	if embedded {
		leftInset = 8
		rightInset = 8
		barHeight = 36
		barGap = 5
	} else if nativeWindow && !a.isRemoteDesktopFullScreen() {
		leftInset = 78 // Clear macOS traffic lights cleanly.
	}

	ui.Column(c.Key("rd-desktop-root")).Fill().Background(ch.stageBg).Gap(0).Children(func() {
		// 1. Single unified dark chrome bar ABOVE the video so y=0 of the
		// remote Mac's Menu Bar is 100% reachable and never occluded.
		var infoAnchor, targetAnchor, clipAnchor, cmdAnchor ui.Element
		var hasInfoAnchor, hasTargetAnchor, hasClipAnchor, hasCmdAnchor bool
		hdr := ui.Row(c.Key("rd-desktop-bar")).FillWidth().Height(barHeight).Shrink(0).
			Padding(0, rightInset, 0, leftInset).Gap(barGap).AlignItems(ui.Center).
			Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder)
		hdr.Children(func() {
			// Host & live telemetry pill (opens Connection & Quality popover).
			dotColor := ch.fgFaint
			switch {
			case controlling:
				dotColor = ch.emerald
			case st.phase == remoteDesktopStreaming:
				dotColor = ch.info
			case st.phase == remoteDesktopConnecting:
				dotColor = ch.amber
			case st.phase == remoteDesktopError || st.phase == remoteDesktopPermissionNeeded || st.phase == remoteDesktopRemoteDisabled:
				dotColor = ch.danger
			}
			hostTitle := st.label
			if hostTitle == "" {
				hostTitle = tx.RemoteDesktopTitle()
			}
			infoAnchor = ui.ButtonBase(c.Key("rd-info-btn")).
				Height(26).Padding(0, 9).Radius(13).Center().Shrink(1).MinWidth(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).
				Label(tx.RemoteDesktopConnectionInfo()).Tooltip(tx.RemoteDesktopConnectionInfo()).
				AccessSelected(st.infoMenuOpen)
			hasInfoAnchor = true
			if st.infoMenuOpen || infoAnchor.Hovered() {
				infoAnchor.Background(ch.pillHover)
			}
			hostMaxW := float32(180)
			if compact {
				hostMaxW = 104
			}
			infoAnchor.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(dotColor).Shrink(0)
					ui.Text(c, hostTitle).FontSize(12.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().MaxWidth(hostMaxW).Ellipsis("…")
					if !compact && st.phase == remoteDesktopStreaming {
						fps := st.measuredFPS
						if fps <= 0 && (st.hasDecodedFrame || st.stream == nil) {
							fps = st.streamFPS
						}
						shortMeta := ""
						if st.codec != "" && fps > 0 {
							shortMeta = fmt.Sprintf("%s %dfps", strings.ToUpper(string(st.codec)), fps)
						} else if st.codec != "" {
							shortMeta = strings.ToUpper(string(st.codec))
						} else if fps > 0 {
							shortMeta = fmt.Sprintf("%dfps", fps)
						}
						if shortMeta != "" {
							ui.Text(c, "· "+shortMeta).FontSize(11).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						}
					} else if !compact && st.phase == remoteDesktopConnecting {
						ui.Text(c, "· "+tx.RemoteDesktopConnecting()).FontSize(11).TextColor(ch.amber).SingleLine().MaxWidth(150).Ellipsis("…")
					}
					wsChevronDownIcon.standardView(c, ch.fgMuted).Shrink(0)
				})
			})
			infoAnchor.OnClick(func() {
				next := !st.infoMenuOpen
				st.closeMenus()
				st.infoMenuOpen = next
				a.invalidateAllWindows()
			})

			// Single compact Display/Window dropdown pill (never dumps 20 wrapped buttons).
			if (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) && (len(st.displays) > 0 || len(st.windows) > 0) {
				targetLbl := a.remoteDesktopActiveTargetLabel(tx)
				targetMaxW := float32(210)
				if compact {
					targetMaxW = 116
				}
				targetAnchor = ui.ButtonBase(c.Key("rd-target-btn")).
					Height(26).MaxWidth(targetMaxW).Padding(0, 9).Radius(13).Center().Shrink(1).MinWidth(0).
					Background(ch.pillBg).Border(0.5, ch.pillBorder).
					Label(tx.RemoteDesktopSwitchTarget()).Tooltip(tx.RemoteDesktopSwitchTarget()).
					AccessSelected(st.targetMenuOpen)
				hasTargetAnchor = true
				if st.targetMenuOpen || targetAnchor.Hovered() {
					targetAnchor.Background(ch.pillHover)
				}
				targetAnchor.Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						rdTargetIcon.standardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, targetLbl).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						wsChevronDownIcon.standardView(c, ch.fgMuted).Shrink(0)
					})
				})
				targetAnchor.OnClick(func() {
					next := !st.targetMenuOpen
					st.closeMenus()
					st.targetMenuOpen = next
					a.invalidateAllWindows()
				})
			}

			// Draggable middle spacer.
			spacerMinW := float32(12)
			if embedded {
				spacerMinW = 4
			}
			spacer := ui.Box(c).Grow(1).FillHeight().MinWidth(spacerMinW)
			if nativeWindow {
				spacer.DragWindow()
			}

			// Right-side clean native Screen Sharing action cluster.
			renderStreamActions := func() {
				// 1. Control / View-only status toggle pill.
				if st.target.Kind == "window" {
					ui.Box(c).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							rdEyeIcon.standardView(c, ch.fgMuted)
							ui.Text(c, tx.RemoteDesktopViewOnly()).FontSize(11.5).FontWeight(500).TextColor(ch.fgMuted).SingleLine()
						})
					})
				} else if st.leaseID != "" {
					relBtn := ui.ButtonBase(c.Key("remote-desktop-release")).
						Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
						Background(ch.emeraldBg).Border(0.5, ch.emeraldRim).
						Label(tx.RemoteDesktopRelease()).Tooltip(tx.RemoteDesktopRelease())
					if relBtn.Hovered() {
						relBtn.Background(ch.dangerBg).Border(0.5, ch.dangerBorder)
					}
					relBtn.Children(func() {
						fg := ch.emerald
						lbl := tx.RemoteDesktopControlling()
						if relBtn.Hovered() {
							fg = ch.danger
							lbl = tx.RemoteDesktopRelease()
						}
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(fg).Shrink(0)
							ui.Text(c, lbl).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
						})
					})
					relBtn.OnClick(func() { a.remoteDesktopReleaseControl() })
				} else {
					acqBtn := ui.ButtonBase(c.Key("remote-desktop-acquire")).
						Height(26).Padding(0, 11).Radius(13).Center().Shrink(0).
						Background(ch.accent).Label(tx.RemoteDesktopAcquire()).Tooltip(tx.RemoteDesktopAcquire()).
						Disabled(st.busy || st.sessionID == "")
					acqBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					acqBtn.OnClick(func() { a.remoteDesktopAcquireControl() })
				}

				// 2. Scale button (Fit <-> Actual Size 1:1 + fine zoom pill when zoomed).
				if !a.isRDToolbarItemHidden("scale") {
					if st.zoom > 1.01 {
						pct := strconv.Itoa(int(st.zoom*100 + 0.5))
						ui.Row(c).Height(26).Radius(13).Background(ch.pillBg).Border(0.5, ch.pillBorder).
							AlignItems(ui.Center).Shrink(0).Clip().Children(func() {
							zOut := ui.ButtonBase(c.Key("rd-zoom-out")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomOut()).Tooltip(tx.RemoteDesktopZoomOut())
							if zOut.Hovered() {
								zOut.Background(ch.pillHover)
							}
							zOut.Children(func() { rdZoomOutIcon.standardView(c, ch.fgPrimary) })
							zOut.OnClick(func() { a.remoteDesktopStepZoom(-0.25) })

							zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(26).Padding(0, 7).Center().
								Label(tx.RemoteDesktopResetZoom(pct)).Tooltip(tx.RemoteDesktopFitWindow())
							if zReset.Hovered() {
								zReset.Background(ch.pillHover)
							}
							zReset.Children(func() {
								ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
									rdScaleFitIcon.standardView(c, ch.fgMuted)
									ui.Text(c, pct+"%").FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
								})
							})
							zReset.OnClick(func() { a.remoteDesktopToggleScale() })

							zIn := ui.ButtonBase(c.Key("rd-zoom-in")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomIn()).Tooltip(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
							if zIn.Hovered() {
								zIn.Background(ch.pillHover)
							}
							zIn.Children(func() { rdZoomInIcon.standardView(c, ch.fgPrimary) })
							zIn.OnClick(func() { a.remoteDesktopStepZoom(0.25) })
						})
					} else {
						a.rdChromeIconBtn(c, "rd-scale-btn", ch, rdScaleActualIcon, tx.RemoteDesktopActualSize(), false, false, func() {
							a.remoteDesktopToggleScale()
						})
					}
				}

				// 2b. Zoom Mode toggle (open-screen-sharing: drag to pan, double-click Fit<->2x, wheel to zoom).
				if !a.isRDToolbarItemHidden("zoom_mode") {
					a.rdChromeIconBtn(c, "rd-zoom-mode-btn", ch, rdZoomInIcon, tx.RemoteDesktopZoomMode(), st.zoomMode, false, func() {
						st.zoomMode = !st.zoomMode
						a.syncRemoteDesktopNativeInteraction()
						a.invalidateAllWindows()
					})
				}

				// 2c. Pointer Lock toggle (macOS native CGAssociateMouseAndMouseCursorPosition + Ctrl+Option release).
				if !a.isRDToolbarItemHidden("pointer_lock") && runtime.GOOS == "darwin" && controlling && st.target.Kind == "display" {
					a.rdChromeIconBtn(c, "rd-pointer-lock-btn", ch, rdPointerLockIcon, tx.RemoteDesktopPointerLock(), st.pointerLockDesired, false, func() {
						st.pointerLockDesired = !st.pointerLockDesired
						if st.pointerLockDesired {
							st.zoomMode = false
						}
						a.syncRemoteDesktopNativeInteraction()
						a.invalidateAllWindows()
					})
				}

				// 2d. Real-time Remote System Audio toggle.
				if !a.isRDToolbarItemHidden("audio") && st.target.Kind == "display" {
					auIcon := rdAudioOffIcon
					auTip := tx.RemoteDesktopAudioOff()
					if st.audioEnabled {
						auIcon = rdAudioOnIcon
						auTip = tx.RemoteDesktopAudioOn()
					}
					a.rdChromeIconBtn(c, "rd-audio-btn", ch, auIcon, auTip, st.audioEnabled, false, func() {
						a.remoteDesktopToggleAudio()
					})
				}

				// 3. Unified Clipboard Popover button (Auto-sync toggle + Send / Receive).
				if !a.isRDToolbarItemHidden("clipboard") {
					clipAnchor = a.rdChromeIconBtn(c, "rd-clip-btn", ch, rdClipboardIcon, tx.RemoteDesktopClipboard(), st.clipMenuOpen, false, func() {
						next := !st.clipMenuOpen
						st.closeMenus()
						st.clipMenuOpen = next
						a.invalidateAllWindows()
					})
					hasClipAnchor = true
				}

				// 4. Mac Commands, IME & Quick Input Popover button (⌘).
				if !a.isRDToolbarItemHidden("commands") {
					cmdAnchor = a.rdChromeIconBtn(c, "rd-cmd-btn", ch, rdCommandIcon, tx.RemoteDesktopCommands(), st.cmdMenuOpen, false, func() {
						next := !st.cmdMenuOpen
						st.closeMenus()
						st.cmdMenuOpen = next
						a.invalidateAllWindows()
					})
					hasCmdAnchor = true
				}

				// 5. Toggleable Performance / Debug HUD (open-screen-sharing style).
				if !a.isRDToolbarItemHidden("debug") {
					a.rdChromeIconBtn(c, "rd-debug-hud-btn", ch, rdGaugeIcon, tx.RemoteDesktopDebugPanel(), st.showDebugHUD, false, func() {
						st.showDebugHUD = !st.showDebugHUD
						if st.showDebugHUD && st.stream != nil {
							s := st.stream
							go func() { _ = s.Ping(time.Now().UnixMicro()) }()
						}
						a.invalidateAllWindows()
					})
				}
			}
			if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
				if embedded {
					actScroll := ui.ScrollHorizontal(c.Key("rd-embedded-actions-scroll")).
						FillHeight().Shrink(1).MinWidth(0).Gap(barGap).AlignItems(ui.Center).
						TrackScroll(&st.barScroll).ScrollbarAxes(false, false)
					actScrollSvcs := c.Services()
					actScroll.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || st.barScroll.MaxX <= 0.5 {
							return false
						}
						ax, ay := absF(ev.DX), absF(ev.DY)
						if ay > ax && ev.DY != 0 {
							next := st.barScroll.X + ev.DY
							if next < 0 {
								next = 0
							} else if next > st.barScroll.MaxX {
								next = st.barScroll.MaxX
							}
							if next != st.barScroll.X {
								st.barScroll.X = next
								actScrollSvcs.Invalidate()
								return true
							}
						}
						return false
					})
					actScroll.Children(renderStreamActions)
				} else {
					renderStreamActions()
				}
			}

			// 6. Native Fullscreen (+ Dock back to Right Panel) when in dedicated macOS window,
			// Pop-out to separate window button when embedded in the Right Panel split pane,
			// or close button in modal dialog.
			if nativeWindow {
				if a.remoteDesktopWorkspaceAnchorBlockID() != "" {
					a.rdChromeIconBtn(c, "rd-dock-sidebar-btn", ch, wsChangesPanelIcon, tx.RemoteDesktopDockInSidebar(), false, false, func() {
						a.dockRemoteDesktopToRightPanel()
					})
				}
				fsIcon := rdFullScreenIcon
				fsTip := tx.RemoteDesktopFullScreen()
				if a.isRemoteDesktopFullScreen() {
					fsIcon = rdExitFullIcon
					fsTip = tx.RemoteDesktopExitFullScreen()
				}
				a.rdChromeIconBtn(c, "rd-fullscreen-btn", ch, fsIcon, fsTip, false, false, func() {
					a.toggleRemoteDesktopFullScreen()
				})
			} else if embedded {
				if popOut != nil {
					a.rdChromeIconBtn(c, "rd-popout-btn", ch, externalOpenIcon, tx.RemoteDesktopPopOutWindow(), false, false, popOut)
				}
			} else {
				// Close / Disconnect button only when embedded inside a dialog.
				a.rdChromeIconBtn(c, "remote-desktop-close", ch, closeIcon, tx.RemoteDesktopClose(), false, true, closePanel)
			}
		})

		// Anchored crisp dark popovers for Info/Quality, Display/Window, Clipboard, and Mac Commands.
		if hasInfoAnchor {
			a.renderDesktopInfoPopover(c, ch, tx, infoAnchor)
		}
		if hasTargetAnchor {
			a.renderDesktopTargetPopover(c, ch, tx, targetAnchor)
		}
		if hasClipAnchor {
			a.renderDesktopClipboardPopover(c, ch, tx, clipAnchor)
		}
		if hasCmdAnchor {
			a.renderDesktopCommandsPopover(c, ch, tx, cmdAnchor)
		}

		// 2. Main edge-to-edge stage (95%+ of the entire window!).
		ui.Box(c.Key("rd-desktop-stage-wrap")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.renderDesktopMainStage(c, p, ch, tx, closePanel)
			a.renderRDLockScreenBanner(c, ch, tx, 14)
		})
		a.renderRDUnlockModal(c, p, ch, tx)
	})
}

func (a *app) rdChromeIconBtn(c *ui.Context, key string, ch rdChromePalette, icon iconRef, tip string, active, dangerHover bool, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Size(28, 28).Radius(7).Center().Shrink(0).
		Label(tip).Tooltip(tip).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.pillHover).Border(0.5, ch.pillBorder)
		fg = ch.fgPrimary
	} else if btn.Pressed() {
		btn.Background(ch.pillHover)
		fg = ch.fgPrimary
	} else if btn.Hovered() {
		if dangerHover {
			btn.Background(ch.dangerBg)
			fg = ch.danger
		} else {
			btn.Background(ch.pillBg)
			fg = ch.fgPrimary
		}
	}
	btn.Children(func() { icon.standardView(c, fg) })
	btn.OnClick(onClick)
	return btn
}

func (a *app) renderDesktopInfoPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	phonePopoverOrSheet(c, "rd-info-sheet", anchor, &st.infoMenuOpen, st.label, ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			// Header & status.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(13).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					ui.Text(c, a.remoteDesktopRouteSummary(tx)).FontSize(11).TextColor(ch.fgMuted).SingleLine()
				})
				statusLbl := tx.RemoteDesktopWatching()
				statusCol := ch.info
				if st.leaseID != "" {
					statusLbl = tx.RemoteDesktopControlling()
					statusCol = ch.emerald
				}
				ui.Text(c, statusLbl).FontSize(11).FontWeight(600).TextColor(statusCol).SingleLine()
			})

			// Structured 2-column telemetry card.
			ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(9).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
				renderMetricRow := func(label, val string) {
					if val == "" {
						return
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).Grow(1).FontSize(11).TextColor(ch.fgMuted).SingleLine()
						ui.Text(c, val).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
				}
				renderMetricRow(tx.RemoteDesktopMetricRoute(), a.remoteDesktopRouteSummary(tx))
				fps := st.measuredFPS
				if fps <= 0 {
					fps = st.streamFPS
				}
				videoVal := strings.ToUpper(string(st.codec))
				if fps > 0 {
					if videoVal != "" {
						videoVal += fmt.Sprintf(" · %d fps", fps)
					} else {
						videoVal = fmt.Sprintf("%d fps", fps)
					}
				}
				renderMetricRow(tx.RemoteDesktopMetricVideo(), videoVal)
				if st.frameW > 0 && st.frameH > 0 {
					renderMetricRow(tx.RemoteDesktopMetricResolution(), fmt.Sprintf("%d × %d", st.frameW, st.frameH))
				}
			})

			// Quality tier segmented selector.
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(11).FontWeight(500).TextColor(ch.fgMuted)
				ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(9).Background(ch.pillBg).Children(func() {
					for _, q := range []struct{ id, label string }{
						{rdQualityHigh, tx.RemoteDesktopQualityHigh()},
						{rdQualityBalanced, tx.RemoteDesktopQualityBalanced()},
						{rdQualityLow, tx.RemoteDesktopQualityLow()},
					} {
						opt := q
						sel := st.quality == opt.id || (st.quality == "" && opt.id == rdQualityHigh)
						btn := ui.ButtonBase(c.Key("rd-qual-" + opt.id)).Grow(1).Height(26).Radius(6).Center().Label(opt.label).AccessSelected(sel)
						fg := ch.fgMuted
						if sel {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Hovered() {
							btn.Background(ch.pillHover)
							fg = ch.fgPrimary
						}
						btn.Children(func() {
							ui.Text(c, opt.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
						btn.OnClick(func() {
							st.infoMenuOpen = false
							a.remoteDesktopSetQuality(opt.id)
						})
					}
				})
			})

			// Frame rate cap segmented selector (60 / 120 / 144 fps).
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopFrameRateLabel()).FontSize(11).FontWeight(500).TextColor(ch.fgMuted)
				curFPS := remoteDesktopEffectiveMaxFPS(st.targetFPS)
				ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(9).Background(ch.pillBg).Children(func() {
					for _, opt := range []struct {
						fps   int
						label string
					}{
						{rdFPS60, "60 fps"},
						{rdFPS120, "120 fps"},
						{rdFPS144, "144 fps"},
					} {
						f := opt
						sel := curFPS == f.fps
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("rd-fps-%d", f.fps))).Grow(1).Height(26).Radius(6).Center().Label(f.label).AccessSelected(sel)
						fg := ch.fgMuted
						if sel {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Hovered() {
							btn.Background(ch.pillHover)
							fg = ch.fgPrimary
						}
						btn.Children(func() {
							ui.Text(c, f.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
						btn.OnClick(func() {
							st.infoMenuOpen = false
							a.remoteDesktopSetFPS(f.fps)
						})
					}
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Stream toggles: Remote Audio & 10-bit HDR.
			renderPopSwitch := func(key, label string, on bool, onToggle func()) {
				row := ui.ButtonBase(c.Key(key)).FillWidth().Height(28).Padding(0, 6).Radius(7).
					AlignItems(ui.Center).Label(label).AccessSelected(on)
				if row.Hovered() {
					row.Background(ch.pillHover)
				}
				row.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						trackCol := ch.pillBg
						knobAlign := ui.Start
						if on {
							trackCol = ch.emerald
							knobAlign = ui.End
						}
						ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
							ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
						})
					})
				})
				row.OnClick(onToggle)
			}
			if st.target.Kind == "display" {
				renderPopSwitch("rd-info-audio", tx.RemoteDesktopAudioLabel(), st.audioEnabled, func() {
					a.remoteDesktopToggleAudio()
				})
				renderPopSwitch("rd-info-hdr", tx.RemoteDesktopHDR(), st.hdrEnabled, func() {
					st.infoMenuOpen = false
					a.remoteDesktopToggleHDR()
				})
				renderPopSwitch("rd-info-chroma444", tx.RemoteDesktopChroma444(), st.chroma444Enabled, func() {
					st.infoMenuOpen = false
					a.remoteDesktopToggleChroma444()
				})
			}

			// Collapsible Customize Toolbar section.
			custBtn := ui.ButtonBase(c.Key("rd-info-customize-toggle")).FillWidth().Height(26).Padding(0, 6).Radius(7).
				AlignItems(ui.Center).Label(tx.RemoteDesktopCustomizeToolbar())
			if custBtn.Hovered() {
				custBtn.Background(ch.pillHover)
			}
			custBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					rdSlidersIcon.standardView(c, ch.fgMuted).Shrink(0)
					ui.Text(c, tx.RemoteDesktopCustomizeToolbar()).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					if st.toolbarCustomOpen {
						rdChevronUpIcon.standardView(c, ch.fgMuted)
					} else {
						rdChevronDownIcon.standardView(c, ch.fgMuted)
					}
				})
			})
			custBtn.OnClick(func() {
				st.toolbarCustomOpen = !st.toolbarCustomOpen
				a.invalidateAllWindows()
			})
			if st.toolbarCustomOpen {
				ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Radius(8).Background(ch.pillBg).Children(func() {
					for _, item := range []struct{ id, lbl string }{
						{"scale", tx.RemoteDesktopToolbarScale()},
						{"zoom_mode", tx.RemoteDesktopToolbarZoomMode()},
						{"pointer_lock", tx.RemoteDesktopToolbarPointerLock()},
						{"audio", tx.RemoteDesktopToolbarAudio()},
						{"clipboard", tx.RemoteDesktopToolbarClipboard()},
						{"commands", tx.RemoteDesktopToolbarCommands()},
						{"debug", tx.RemoteDesktopToolbarDebug()},
					} {
						it := item
						vis := !a.isRDToolbarItemHidden(it.id)
						renderPopSwitch("rd-tb-vis-"+it.id, it.lbl, vis, func() {
							a.toggleRDToolbarItemHidden(it.id)
							a.invalidateAllWindows()
						})
					}
				})
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Quick recovery actions.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "rd-info-keyframe", ch, tx.RemoteDesktopKeyframeRefresh(), st.stream == nil, func() {
					if st.stream != nil {
						stream := st.stream
						go func() { _ = stream.RequestKeyframe() }()
					}
					st.infoMenuOpen = false
				})
				a.rdPopActionBtn(c, "rd-info-reconnect", ch, tx.RemoteDesktopReconnect(), false, func() {
					st.infoMenuOpen = false
					a.remoteDesktopRetryConnect()
				})
			})
		}
		if sheet {
			ui.Scroll(c.Key("rd-info-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(10).Children(renderContent)
			})
			return
		}
		panel.Margin(6, 0, 0, 0).Width(284).Padding(12).Gap(10).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func (a *app) renderDesktopTargetPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	phonePopoverOrSheet(c, "rd-target-sheet", anchor, &st.targetMenuOpen, tx.RemoteDesktopDisplays(), ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderList := func() {
			sc := ui.Scroll(c.Key("rd-target-pop-scroll")).FillWidth()
			if sheet {
				sc.Grow(1).MinHeight(0)
			} else {
				sc.MaxHeight(350)
			}
			sc.Children(func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					if len(st.displays) > 0 {
						ui.Text(c, tx.RemoteDesktopDisplays()).Padding(2, 6).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
						if st.status.RemoteDesktopControl && st.status.AccessibilityReady {
							vdLabel := tx.RemoteDesktopVirtualDisplay()
							vdSub := ""
							if st.virtualDisplayOn {
								vdLabel = tx.RemoteDesktopVirtualDisplayOff()
								if st.virtualDisplayW > 0 && st.virtualDisplayH > 0 {
									vdSub = fmt.Sprintf("%d×%d", st.virtualDisplayW, st.virtualDisplayH)
								}
							}
							a.rdTargetRow(c, "rd-virtual-display-toggle", ch, vdLabel, vdSub, st.virtualDisplayOn, st.busy, func() {
								st.targetMenuOpen = false
								a.remoteDesktopToggleVirtualDisplay()
							})
						}
						for _, d := range st.displays {
							disp := d
							name := disp.Name
							if name == "" {
								name = tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(disp.ID), 10))
							}
							sub := ""
							if disp.Width > 0 && disp.Height > 0 {
								sub = fmt.Sprintf("%d×%d", disp.Width, disp.Height)
							}
							selected := st.target.Kind == "display" && st.target.DisplayID == disp.ID
							a.rdTargetRow(c, "remote-desktop-display-"+itoa(uint64(disp.ID)), ch, name, sub, selected, st.busy, func() {
								st.targetMenuOpen = false
								a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: disp.ID}, false)
							})
						}
					}
					if st.target.Kind == "display" && len(st.displayModes) > 0 && st.leaseID != "" {
						ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						ui.Row(c).FillWidth().Padding(2, 6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
							rst := ui.ButtonBase(c.Key("rd-res-reset")).Padding(2, 6).Radius(5).Label(tx.RemoteDesktopResolutionReset())
							if rst.Hovered() {
								rst.Background(ch.pillHover)
							}
							rst.Children(func() {
								ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(10).TextColor(ch.accent).SingleLine()
							})
							rst.OnClick(func() {
								st.targetMenuOpen = false
								a.remoteDesktopRestoreDisplayModes()
							})
						})
						for idx, m := range st.displayModes {
							mode := m
							lbl := fmt.Sprintf("%d × %d", mode.Width, mode.Height)
							sub := ""
							if mode.HiDPI {
								sub = "HiDPI"
							}
							if mode.RefreshRate > 0 {
								if sub != "" {
									sub += " · "
								}
								sub += fmt.Sprintf("%.0fHz", mode.RefreshRate)
							}
							a.rdTargetRow(c, fmt.Sprintf("rd-res-mode-%d", idx), ch, lbl, sub, mode.Current, st.busy, func() {
								st.targetMenuOpen = false
								a.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
							})
						}
					}
					if len(st.windows) > 0 {
						if len(st.displays) > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						}
						canBring := st.target.Kind == "display" && st.target.DisplayID != 0 && st.leaseID != "" && st.status.AccessibilityReady
						winHeader := tx.RemoteDesktopWindows() + " · " + tx.RemoteDesktopViewOnly()
						if canBring {
							winHeader = tx.RemoteDesktopWindows()
						}
						ui.Text(c, winHeader).Padding(2, 6).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
						for _, w := range st.windows {
							win := w
							if rdIsSystemDaemonWindow(win) || win.Width < 80 || win.Height < 60 {
								continue
							}
							name := remoteDesktopWindowLabel(win, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(win.ID), 10)))
							selected := st.target.Kind == "window" && st.target.WindowID == win.ID
							spot, spotDisp := rdWindowSpot(win, st.displays, st.target.DisplayID)
							spotLabel := rdWindowSpotLabel(tx, spot, spotDisp)
							brought := st.desktopBroughtWinIDs[win.ID]
							a.rdDesktopWindowRow(c, "remote-desktop-window-"+itoa(uint64(win.ID)), ch, tx, name, spotLabel, selected, st.busy, canBring, brought, spot == rdSpotOnThisDisplay, func() {
								st.targetMenuOpen = false
								a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
							}, func() {
								st.targetMenuOpen = false
								if brought {
									a.remoteDesktopPutBackDesktopWindow(win)
								} else {
									a.remoteDesktopBringDesktopWindow(win, st.target.DisplayID)
								}
							})
						}
					}
					if len(st.displays) == 0 && len(st.windows) == 0 {
						ui.Text(c, tx.RemoteDesktopNoTargets()).Padding(8).FontSize(12).TextColor(ch.fgMuted)
					}
				})
			})
		}
		if sheet {
			renderList()
			return
		}
		panel.Margin(6, 0, 0, 0).Width(280).MaxHeight(380).Padding(8).Gap(6).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderList)
	})
}

func (a *app) rdTargetRow(c *ui.Context, key string, ch rdChromePalette, title, subtitle string, selected, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(34).Padding(6, 8).Radius(8).
		AlignItems(ui.Center).Label(title).Disabled(disabled).AccessSelected(selected)
	if selected {
		btn.Background(ch.pillHover)
	} else if btn.Hovered() {
		btn.Background(ch.pillBg)
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(10.5).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			if selected {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald).Shrink(0)
			}
		})
	})
	btn.OnClick(onClick)
}

func (a *app) renderDesktopClipboardPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	phonePopoverOrSheet(c, "rd-clip-sheet", anchor, &st.clipMenuOpen, tx.RemoteDesktopClipboard(), ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			ui.Text(c, tx.RemoteDesktopClipboard()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)

			// Auto-sync clipboard toggle row.
			autoOn := !st.clipboardSyncDisabled
			syncRow := ui.ButtonBase(c.Key("rd-clip-auto-toggle")).FillWidth().Height(32).Padding(0, 8).Radius(8).
				AlignItems(ui.Center).Label(tx.RemoteDesktopClipboardAutoSync()).AccessSelected(autoOn)
			if syncRow.Hovered() {
				syncRow.Background(ch.pillHover)
			}
			syncRow.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopClipboardAutoSync()).Grow(1).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					trackCol := ch.pillBg
					knobAlign := ui.Start
					if autoOn {
						trackCol = ch.emerald
						knobAlign = ui.End
					}
					ui.Row(c).Size(30, 17).Padding(2).Radius(8.5).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
						ui.Box(c).Size(13, 13).Radius(6.5).Background(ui.Hex("#FFFFFF"))
					})
				})
			})
			syncRow.OnClick(func() {
				st.clipboardSyncDisabled = !st.clipboardSyncDisabled
				a.invalidateAllWindows()
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "rd-clip-send", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.clipMenuOpen = false
					a.remoteDesktopSyncClipboardToHost()
				})
				a.rdPopActionBtn(c, "rd-clip-pull", ch, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
					st.clipMenuOpen = false
					a.remoteDesktopPullClipboardFromHost()
				})
			})
		}
		if sheet {
			ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(8).Children(renderContent)
			return
		}
		panel.Margin(6, 0, 0, 0).Width(240).Padding(10).Gap(8).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func (a *app) renderDesktopCommandsPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	phonePopoverOrSheet(c, "rd-cmd-sheet", anchor, &st.cmdMenuOpen, tx.RemoteDesktopCommands(), ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			ui.Text(c, tx.RemoteDesktopCommands()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
			for _, cmd := range []struct {
				id, label, badge, key string
				mods                  []string
			}{
				{"spotlight", tx.RemoteDesktopCmdSpotlight(), "⌘Space", "space", []string{"cmd"}},
				{"switch-app", tx.RemoteDesktopCmdSwitchApp(), "⌘Tab", "tab", []string{"cmd"}},
				{"mission", tx.RemoteDesktopCmdMissionControl(), "⌃↑", "arrowup", []string{"ctrl"}},
				{"app-windows", tx.RemoteDesktopCmdAppWindows(), "⌃↓", "arrowdown", []string{"ctrl"}},
				{"show-desktop", tx.RemoteDesktopCmdShowDesktop(), "F11", "f11", nil},
				{"lock", tx.RemoteDesktopCmdLockScreen(), "⌃⌘Q", "q", []string{"ctrl", "cmd"}},
				{"force-quit", tx.RemoteDesktopCmdForceQuit(), "⌘⌥Esc", "escape", []string{"cmd", "alt"}},
			} {
				item := cmd
				row := ui.ButtonBase(c.Key("rd-cmd-"+item.id)).FillWidth().Height(28).Padding(0, 8).Radius(7).
					AlignItems(ui.Center).Disabled(!controlling).Label(item.label)
				if row.Hovered() {
					row.Background(ch.pillHover)
				}
				row.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						fg := ch.fgPrimary
						if !controlling {
							fg = ch.fgFaint
						}
						ui.Text(c, item.label).Grow(1).FontSize(12).TextColor(fg).SingleLine()
						ui.Box(c).Padding(2, 6).Radius(5).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
							ui.Text(c, item.badge).FontSize(10.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						})
					})
				})
				row.OnClick(func() {
					st.cmdMenuOpen = false
					a.remoteDesktopSendKeyTap(item.key, item.mods...)
				})
			}

			// 3-state Sticky/Locked modifiers + Esc/Tab + F1–F12.
			if controlling {
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					if st.modifiers == nil {
						st.modifiers = map[string]bool{}
					}
					for _, m := range []struct{ id, key, label string }{
						{"cmd", "command", tx.RemoteDesktopKeyCmd()},
						{"ctrl", "control", tx.RemoteDesktopKeyCtrl()},
						{"alt", "alt", tx.RemoteDesktopKeyOpt()},
						{"shift", "shift", tx.RemoteDesktopKeyShift()},
					} {
						mod := m
						active := st.modifiers[mod.id]
						locked := st.modLocked[mod.id]
						btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).Height(24).Padding(0, 8).Radius(6).Center().
							Background(ch.pillBg).Label(mod.label).AccessSelected(active)
						fg := ch.fgPrimary
						if active {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Hovered() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Column(c).AlignItems(ui.Center).Gap(1).Children(func() {
								ui.Text(c, mod.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
								if locked {
									ui.Box(c).Size(12, 1.5).Radius(1).Background(ui.Hex("#FFFFFF"))
								}
							})
						})
						btn.OnClick(func() {
							a.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
							a.invalidateAllWindows()
						})
					}
					for _, tap := range []struct{ id, key, label string }{
						{"esc", "escape", tx.RemoteDesktopKeyEsc()},
						{"tab", "tab", tx.RemoteDesktopKeyTab()},
					} {
						entry := tap
						btn := ui.ButtonBase(c.Key("remote-desktop-tap-"+entry.id)).Height(24).Padding(0, 8).Radius(6).Center().
							Background(ch.pillBg).Label(entry.label)
						if btn.Hovered() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Text(c, entry.label).FontSize(11).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(func() {
							st.cmdMenuOpen = false
							a.remoteDesktopSendKeyTap(entry.key)
						})
					}
				})

				// Compact F1–F12 function keys grid.
				ui.Text(c, tx.RemoteDesktopFunctionKeys()).Padding(2, 4, 0, 4).FontSize(10).FontWeight(600).TextColor(ch.fgFaint)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					for i := 1; i <= 12; i++ {
						fnIdx := i
						lbl := fmt.Sprintf("F%d", fnIdx)
						key := fmt.Sprintf("f%d", fnIdx)
						btn := ui.ButtonBase(c.Key("rd-cmd-fn-" + lbl)).Width(40).Height(22).Radius(5).Center().
							Background(ch.pillBg).Label(lbl)
						if btn.Hovered() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Text(c, lbl).FontSize(10.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(func() {
							st.cmdMenuOpen = false
							a.remoteDesktopSendKeyTap(key)
						})
					}
				})
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Local Input Method (IME) toggle so macOS Pinyin/Japanese candidate
			// window pops up locally and commits text to the remote Mac.
			if runtime.GOOS == "darwin" {
				imeRow := ui.ButtonBase(c.Key("rd-cmd-local-ime")).FillWidth().Height(28).Padding(0, 8).Radius(7).
					AlignItems(ui.Center).Label(tx.RemoteDesktopLocalIME()).AccessSelected(st.localIME)
				if imeRow.Hovered() {
					imeRow.Background(ch.pillHover)
				}
				imeRow.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						rdIMEIcon.standardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, tx.RemoteDesktopLocalIME()).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						trackCol := ch.pillBg
						knobAlign := ui.Start
						if st.localIME {
							trackCol = ch.emerald
							knobAlign = ui.End
						}
						ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
							ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
						})
					})
				})
				imeRow.OnClick(func() {
					st.localIME = !st.localIME
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Quick Input custom macros (1-tap typing, persisted in preferences).
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopQuickInput()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
				if len(a.prefs.RemoteDesktop.QuickInputs) == 0 {
					ui.Text(c, tx.RemoteDesktopQuickInputEmpty()).Padding(0, 4).FontSize(10.5).TextColor(ch.fgFaint)
				} else {
					for _, qi := range a.prefs.RemoteDesktop.QuickInputs {
						item := qi
						lbl := item.Label
						if lbl == "" {
							lbl = item.Text
						}
						ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
							sendBtn := ui.ButtonBase(c.Key("rd-qi-send-"+item.ID)).Grow(1).Height(26).Padding(0, 8).Radius(6).
								Background(ch.pillBg).AlignItems(ui.Center).Justify(ui.Start).Disabled(!controlling).Label(lbl)
							if sendBtn.Hovered() {
								sendBtn.Background(ch.pillHover)
							}
							sendBtn.Children(func() {
								ui.Text(c, lbl).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
							})
							sendBtn.OnClick(func() {
								st.cmdMenuOpen = false
								a.remoteDesktopDispatchVirtualText(item.Text)
							})
							delBtn := ui.ButtonBase(c.Key("rd-qi-del-"+item.ID)).Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.RemoteDesktopClose())
							if delBtn.Hovered() {
								delBtn.Background(ch.dangerBg)
							}
							delBtn.Children(func() { closeIcon.standardView(c, ch.fgMuted) })
							delBtn.OnClick(func() {
								a.removeRDQuickInput(item.ID)
								a.invalidateAllWindows()
							})
						})
					}
				}
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("rd-qi-text"), &st.quickInputText).
						Grow(1).Height(26).Padding(0, 8).Radius(6).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).
						FontSize(11).TextColor(ch.fgPrimary).PlaceholderColor(ch.fgFaint).
						Placeholder(tx.RemoteDesktopQuickInputTextPlaceholder()).
						OnSubmit(func() {
							if strings.TrimSpace(st.quickInputText) != "" {
								a.addRDQuickInput(st.quickInputLabel, st.quickInputText)
								st.quickInputLabel = ""
								st.quickInputText = ""
								a.invalidateAllWindows()
							}
						})
					addBtn := ui.ButtonBase(c.Key("rd-qi-add")).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
						Background(ch.accent).Label(tx.RemoteDesktopQuickInputAdd()).
						Disabled(strings.TrimSpace(st.quickInputText) == "")
					addBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopQuickInputAdd()).FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					addBtn.OnClick(func() {
						if strings.TrimSpace(st.quickInputText) != "" {
							a.addRDQuickInput(st.quickInputLabel, st.quickInputText)
							st.quickInputLabel = ""
							st.quickInputText = ""
							a.invalidateAllWindows()
						}
					})
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// UU-aligned Security section: Auto-Unlock, Auto-Lock on disconnect, Keep Awake.
			if st.status.RemoteDesktopControl {
				rhText := func(key string) string {
					return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
				}
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					ui.Text(c, rhText("SecuritySection")).FontSize(10.5).FontWeight(600).TextColor(ch.fgMuted)
					// 1. Auto-Unlock button (Enable -> password modal; when ON -> Password / Disable).
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rhText("AutoUnlock")).Grow(1).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						if !st.status.AutoUnlockEnabled {
							a.rdPopActionBtn(c, "rd-sec-autounlock-enable", ch, rhText("AutoUnlockEnable"), st.unlockBusy, func() {
								st.cmdMenuOpen = false
								a.remoteDesktopOpenUnlockModal("configure")
							})
						} else {
							a.rdPopActionBtn(c, "rd-sec-autounlock-pw", ch, rhText("UnlockPasswordEdit"), st.unlockBusy, func() {
								st.cmdMenuOpen = false
								a.remoteDesktopOpenUnlockModal("configure")
							})
							a.rdPopActionBtn(c, "rd-sec-autounlock-off", ch, rhText("AutoUnlockDisable"), st.unlockBusy, func() {
								off := false
								a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
							})
						}
					})
					// 2. Auto-Lock after disconnect toggle.
					autoLock := st.status.AutoLockOnDisconnect
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rhText("AutoLockOnDisconnect")).Grow(1).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						settingsSwitchKeyed(c.Key("rd-sec-autolock"), &autoLock).
							Disabled(st.unlockBusy).
							OnChange(func() {
								v := autoLock
								a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
							})
					})
					// 3. Keep Mac awake toggle.
					keepAwake := st.status.KeepAwake
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rhText("KeepAwake")).Grow(1).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						settingsSwitchKeyed(c.Key("rd-sec-keepawake"), &keepAwake).
							Disabled(st.unlockBusy).
							OnChange(func() {
								v := keepAwake
								a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{KeepAwake: &v})
							})
					})
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Clipboard push/pull + snapshot.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "remote-desktop-sync-clipboard", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.cmdMenuOpen = false
					a.remoteDesktopSyncClipboardToHost()
				})
				a.rdPopActionBtn(c, "remote-desktop-pull-clipboard", ch, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
					st.cmdMenuOpen = false
					a.remoteDesktopPullClipboardFromHost()
				})
			})
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "remote-desktop-snapshot", ch, tx.RemoteDesktopSnapshot(), st.busy, func() {
					st.cmdMenuOpen = false
					a.startRemoteDesktopTarget(st.target, true)
				})
				a.rdPopActionBtn(c, "rd-cmd-scale", ch, tx.RemoteDesktopScaleToggle(), false, func() {
					st.cmdMenuOpen = false
					a.remoteDesktopToggleScale()
				})
			})
		}
		if sheet {
			ui.Scroll(c.Key("rd-cmd-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(7).Children(renderContent)
			})
			return
		}
		panel.Margin(6, 0, 0, 0).Width(284).Padding(10).Gap(7).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func (a *app) rdPopActionBtn(c *ui.Context, key string, ch rdChromePalette, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(28).Padding(0, 8).Radius(7).Center().
		Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Hovered() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
	})
	btn.OnClick(onClick)
}

func (a *app) renderDesktopMainStage(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	switch st.phase {
	case remoteDesktopConnecting:
		a.renderRDConnectingStage(c, p, ch, tx, closePanel)
	case remoteDesktopUnsupported:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopUnsupported(), "", nil, closePanel)
	case remoteDesktopNeedsEncryption:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopNeedsEncryptionTitle(), tx.RemoteDesktopNeedsEncryptionDetail(), nil, closePanel)
	case remoteDesktopPermissionNeeded:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopPermissionDetail(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsRestart:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopNeedsRestart(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopRemoteDisabled:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopRemoteDisabledTitle(), tx.RemoteDesktopRemoteDisabledDetail(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsPairing:
		a.renderRDPairingStage(c, ch, tx)
	case remoteDesktopError:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopTitle(), st.detail, a.remoteDesktopRetryConnect, closePanel)
	default:
		a.renderRDVideoCanvas(c, p, ch, tx, false)
	}
}

func (a *app) renderRDConnectingStage(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	stageMsg := tx.RemoteDesktopStageConnecting()
	if st.client != nil {
		stageMsg = tx.RemoteDesktopStageStarting()
	}
	ui.Box(c.Key("rd-connecting-stage")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(360).FillWidth().Padding(24, 24).Gap(14).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Center).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			darkP := uiColors(true)
			renderPixelOrbitSpinner(c, 26, true, darkP, a.agentMotionDisabled(c))
			ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
				title := st.label
				if title == "" {
					title = tx.RemoteDesktopTitle()
				}
				ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
				ui.Text(c, stageMsg).FontSize(12.5).TextColor(ch.fgMuted).TextAlign(ui.Center)
			})
			ui.ButtonBase(c.Key("rd-connecting-cancel")).Height(32).Padding(0, 16).Radius(8).Center().
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.ServerCancel()).
				OnClick(closePanel).Children(func() {
				ui.Text(c, tx.ServerCancel()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
			})
		})
	})
}

func (a *app) renderRDNoticeStage(c *ui.Context, ch rdChromePalette, tx locales.Messages, title, detail string, retry, closePanel func()) {
	ui.Box(c.Key("remote-desktop-notice")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(420).FillWidth().Padding(22, 24).Gap(12).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Start).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Selectable().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(ch.fgPrimary)
			})
			if detail != "" {
				ui.Text(c, detail).FontSize(12.5).LineHeight(1.5).TextColor(ch.fgMuted)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
				if closePanel != nil {
					btn := ui.ButtonBase(c.Key("rd-notice-close")).Height(32).Padding(0, 14).Radius(8).Center().
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopClose()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					})
					btn.OnClick(closePanel)
				}
				if retry != nil {
					btn := ui.ButtonBase(c.Key("remote-desktop-retry")).Height(32).Padding(0, 16).Radius(8).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(retry)
				}
			})
		})
	})
}

func (a *app) renderRDPairingStage(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	darkP := uiColors(true)
	ui.Box(c.Key("remote-desktop-pairing")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(440).FillWidth().Padding(22, 24).Gap(12).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Start).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			ui.Text(c, tx.RemoteDesktopPairingTitle()).FontSize(14.5).FontWeight(600).TextColor(ch.fgPrimary)
			ui.Text(c, tx.RemoteDesktopPairingDetail()).FontSize(12.5).LineHeight(1.5).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "remote-desktop-pin", &st.pin, tx.RemoteDesktopPairingPIN(), tx.RemoteDesktopPairingPINPlaceholder(), 180)
				settingsPrimaryButton(c, "remote-desktop-pair-pin", darkP, tx.RemoteDesktopPairButton()).
					Disabled(st.pairingBusy).
					OnClick(func() { a.pairRemoteDesktopPIN() })
			})
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "remote-desktop-code", &st.code, tx.RemoteDesktopPairingCode(), tx.RemoteDesktopPairingCodePlaceholder(), 280)
				settingsButton(c, "remote-desktop-pair-code", darkP, tx.RemoteDesktopPairButton()).
					Disabled(st.pairingBusy).
					OnClick(func() { a.pairRemoteDesktopCode() })
			})
			if st.errText != "" {
				ui.Text(c, st.errText).FontSize(11.5).TextColor(ch.danger).Selectable()
			}
		})
	})
}

func (a *app) renderRDVideoCanvas(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, showVirtualCursor bool) {
	st := a.remoteDesktopState()
	a.syncRemoteDesktopNativeInteraction()
	surface := ui.Box(c.Key("remote-desktop-surface")).
		Bind(&st.canvasHandle).
		Grow(1).FillWidth().MinHeight(120).
		Background(ui.Hex("#000000")).Clip().
		Cursor(remoteDesktopUICursor(st.cursorShape)).
		Focusable().Label(tx.RemoteDesktopSurfaceLabel())
	if st.canvasPendingFocus && st.phase == remoteDesktopStreaming && !st.keyboardOpen {
		st.canvasPendingFocus = false
		st.canvasHandle.Focus(c)
		if st.svc != nil && st.codec.IsVideo() {
			_ = st.svc.Focus()
		}
	}
	surface.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			if a.isEmbeddedRemoteDesktop() {
				a.focusEmbeddedRemoteDesktop()
			}
			if st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen {
				st.closeMenus()
				a.invalidateAllWindows()
			}
			// Tapping the picture while the mobile overlay toolbar is open
			// dismisses it immediately and returns focus to the remote Mac.
			if showVirtualCursor && st.mobileToolbarExpanded {
				st.mobileToolbarExpanded = false
				a.invalidateAllWindows()
			}
			if !st.keyboardOpen {
				st.canvasHandle.Focus(c)
			}
			// Automatically re-acquire control when clicking the display after an
			// idle lease timeout, unless the user explicitly chose View-Only.
			if st.leaseID == "" && !st.userViewOnly && st.target.Kind == "display" &&
				st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.busy && st.sessionID != "" {
				a.remoteDesktopAcquireControl()
			}
		}
		return a.remoteDesktopInput(ev, st.canvasHandle.Bounds(c))
	})
	surface.Children(func() {
		bounds := st.canvasHandle.Bounds(c)
		if bounds.W > 0 && bounds.H > 0 {
			st.lastCanvasW, st.lastCanvasH = bounds.W, bounds.H
		}
		switch {
		case st.surface != nil && st.codec.IsVideo():
			// Embed the native open-screen-sharing RemoteSurface directly so AppKit
			// (macOS) and UIKit (iOS) receive raw pointer, scroll, magnify, touch,
			// pointer-lock, and hardware keyboard events natively, while MyGo
			// overlays rendered below sit in Covers above it.
			ui.NativeView(c, st.surface).Fill()
			if st.stream != nil && !st.hasDecodedFrame && !st.switching {
				ui.Box(c.Key("rd-awaiting-frame-overlay")).Absolute().Fill().IgnoreInput(true).Center().Children(func() {
					ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
						renderPixelOrbitSpinner(c, 22, true, uiColors(true), a.agentMotionDisabled(c))
						ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(12).TextColor(ch.fgMuted)
					})
				})
			}
		case st.jpeg != nil:
			ui.Image(c, st.jpeg).Fill().Fit(ui.Contain)
		default:
			ui.Box(c).Fill().Center().Children(func() {
				if st.phase == remoteDesktopReady && !st.busy && st.targetValid() {
					btn := ui.ButtonBase(c.Key("remote-desktop-resume")).Height(38).Padding(0, 18).Radius(19).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(func() { a.startRemoteDesktopTarget(st.target, false) })
					return
				}
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 22, true, uiColors(true), a.agentMotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(12).TextColor(ch.fgMuted)
				})
			})
		}

		// Dimmed transition overlay while switching display or quality
		// so the previous frame stays subtly visible instead of flashing black.
		if st.switching {
			ui.Box(c.Key("rd-switching-overlay")).Absolute().Fill().
				Background(ui.RGBA(0, 0, 0, 0.55)).Center().Children(func() {
				ui.Row(c).Padding(10, 16).Gap(10).Radius(14).AlignItems(ui.Center).
					Background(ui.RGBA(17, 19, 27, 0.88)).Border(0.5, ch.pillBorder).Children(func() {
					renderPixelOrbitSpinner(c, 16, true, uiColors(true), a.agentMotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopSwitching()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Note: In mobile App Mode, App Library and docked bottom Home Bar are
		// rendered cleanly at the mobile stage level (non-overlapping with video).

		// High-contrast virtual cursor reticle fallback ONLY for JPEG/headless
		// mode. Native video renders a crisp macOS vector cursor at 120Hz via
		// CursorOverlayLayer + PointerLoupeView directly in CoreAnimation.
		if showVirtualCursor && st.surface == nil && st.trackpadMode && st.leaseID != "" && st.target.Kind == "display" {
			fw, fh := st.frameW, st.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			if cx, cy, ok := remoteDesktopPointToView(st.cursorNX, st.cursorNY, bounds, fw, fh, max(1, st.zoom), st.panX, st.panY); ok {
				// Subtle tap ripple ring on click (200ms, zero idle timers).
				if !st.lastClickAt.IsZero() {
					age := time.Since(st.lastClickAt)
					if age < 200*time.Millisecond && !a.agentMotionDisabled(c) {
						tFrac := float32(age.Seconds() / 0.2)
						ringR := 10 + tFrac*14
						ui.Box(c.Key("rd-cursor-ripple")).Absolute().IgnoreInput(true).
							Left(cx-ringR).Top(cy-ringR).Size(ringR*2, ringR*2).Radius(ringR).
							Border(1.5, ch.accent.Alpha(1-tFrac))
						c.AnimationFrame()
					}
				}
				// Crisp obsidian-center + white-ring pointer indicator.
				ui.Box(c.Key("rd-virtual-cursor")).Absolute().IgnoreInput(true).
					Left(cx-7).Top(cy-7).Size(14, 14).Radius(7).
					Background(ui.RGBA(17, 19, 27, 0.85)).Border(2, ui.Hex("#FFFFFF")).
					Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.7)).Center().Children(func() {
					ui.Box(c).Size(4, 4).Radius(2).Background(ch.accent)
				})
			}
		}

		// Tactile long-press circular progress ring (fallback for JPEG/headless
		// mode; native iOS video renders PressIndicatorView directly in UIKit).
		if showVirtualCursor && st.surface == nil && st.pressActive && st.pressTouch && !st.pressDragged && !st.trackpadDrag && !st.pressAt.IsZero() {
			elapsed := time.Since(st.pressAt)
			const holdDelay = 150 * time.Millisecond
			if elapsed >= holdDelay {
				prog := float32((elapsed - holdDelay).Seconds() / (remoteDesktopLongPress - holdDelay).Seconds())
				if prog > 1 {
					prog = 1
				}
				ix, iy := st.pressX, st.pressY
				if st.trackpadMode {
					fw, fh := st.frameW, st.frameH
					if fw <= 0 || fh <= 0 {
						fw, fh = 1920, 1080
					}
					if cx, cy, ok := remoteDesktopPointToView(st.cursorNX, st.cursorNY, bounds, fw, fh, max(1, st.zoom), st.panX, st.panY); ok {
						ix, iy = cx, cy
					}
				}
				outerR := float32(22)
				innerD := 10 + prog*(outerR*2-10)
				ringAlpha := float32(0.35) + prog*0.65
				fillAlpha := float32(0.06) + prog*0.22
				ui.Box(c.Key("rd-press-indicator")).Absolute().IgnoreInput(true).
					Left(ix-outerR).Top(iy-outerR).Size(outerR*2, outerR*2).Radius(outerR).
					Background(ui.RGBA(0, 0, 0, 0.28)).Border(2.5, ui.RGBA(255, 255, 255, ringAlpha)).
					Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.45)).Center().Children(func() {
					ui.Box(c).Size(innerD, innerD).Radius(innerD / 2).Background(ui.RGBA(255, 255, 255, fillAlpha))
				})
				if prog < 1 && !a.agentMotionDisabled(c) {
					c.AnimationFrame()
				}
			} else if !a.agentMotionDisabled(c) {
				c.AnimationFrame()
			}
		}

		// In mobile Portrait Trackpad mode, gently etch the empty lower letterbox
		// region as a dedicated MacBook Trackpad zone so the user's thumb never
		// blocks the remote Mac screen.
		if showVirtualCursor && st.trackpadMode && st.leaseID != "" && st.target.Kind == "display" && !st.keyboardOpen && st.zoom <= 1.01 {
			fw, fh := st.frameW, st.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			_, ly, _, lh := remoteDesktopLetterbox(bounds.W, bounds.H, fw, fh)
			emptyBottom := bounds.H - (ly + lh)
			if bounds.H > bounds.W && emptyBottom >= 170 {
				padTop := ly + lh + 14
				padH := emptyBottom - 86
				if padH >= 96 {
					ui.Box(c.Key("rd-portrait-trackpad-zone")).Absolute().IgnoreInput(true).
						Left(16).Right(16).Top(padTop).Height(padH).Radius(18).
						Background(ui.RGBA(255, 255, 255, 0.025)).Border(0.5, ui.RGBA(255, 255, 255, 0.08)).
						Center().Padding(12).Children(func() {
						ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
							rdCursorIcon.standardView(c, ui.RGBA(243, 245, 250, 0.24))
							ui.Text(c, tx.RemoteDesktopTrackpadGuide()).FontSize(11).TextColor(ui.RGBA(243, 245, 250, 0.34)).TextAlign(ui.Center)
						})
					})
				}
			}
		}

		// Native Drag-and-Drop "Send to remote Desktop" visual overlay.
		if st.dropHover {
			ui.Box(c.Key("rd-drop-overlay")).Absolute().Fill().IgnoreInput(true).
				Padding(12).Background(ui.RGBA(12, 16, 28, 0.56)).Center().Children(func() {
				ui.Box(c).Fill().Radius(14).Border(2, ch.accent).Center().Children(func() {
					ui.Row(c).Padding(12, 20).Gap(10).Radius(16).AlignItems(ui.Center).
						Background(ui.RGBA(17, 19, 27, 0.92)).Border(1, ch.accent.Alpha(0.65)).
						Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.6)).Children(func() {
						rdDropFileIcon.standardView(c, ch.accent).Shrink(0)
						ui.Text(c, tx.RemoteDesktopDropOverlay()).FontSize(13.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
					})
				})
			})
		}

		// Toggleable monospace Performance / Debug HUD (open-screen-sharing style).
		if st.showDebugHUD && st.phase == remoteDesktopStreaming {
			a.renderRDDebugHUD(c, ch, tx, showVirtualCursor)
		}

		// Pointer Lock 3-second floating release hint (open-screen-sharing style).
		if st.pointerLocked && time.Now().Before(st.pointerLockHintUntil) {
			ui.Row(c.Key("rd-pointer-lock-hint")).Absolute().IgnoreInput(true).Top(14).Left(16).Right(16).Justify(ui.Center).Children(func() {
				ui.Box(c).Padding(7, 14).Radius(16).
					Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
					Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Text(c, platformCmdKeyText(tx.RemoteDesktopPointerLockHint(), tx.RemoteDesktopPointerLockHintCtrlAlt())).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Ephemeral non-blocking HUD toast (e.g. clipboard synced).
		if st.toastText != "" && time.Now().Before(st.toastUntil) {
			ui.Row(c.Key("rd-hud-toast-row")).Absolute().IgnoreInput(true).Bottom(18).Left(16).Right(16).Justify(ui.Center).Children(func() {
				ui.Box(c).Padding(7, 14).Radius(16).
					Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
					Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Text(c, st.toastText).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Subtle dismissible transient status banner (e.g. window read-only, accessibility needed, or lease conflict).
		if st.detail != "" {
			ui.Row(c.Key("rd-detail-banner")).Absolute().Bottom(14).Left(14).MaxWidth(520).
				Padding(6, 8, 6, 12).Gap(8).Radius(10).AlignItems(ui.Center).
				Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
				Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				ui.Text(c, a.remoteDesktopDetailText(tx)).FontSize(12).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				dis := ui.ButtonBase(c.Key("rd-detail-dismiss")).Size(20, 20).Radius(10).Center().Shrink(0).
					Label(tx.RemoteDesktopClose())
				if dis.Hovered() {
					dis.Background(ch.pillHover)
				}
				dis.Children(func() { closeIcon.standardView(c, ch.fgMuted) })
				dis.OnClick(func() {
					st.detail = ""
					a.invalidateAllWindows()
				})
			})
		}
	})
}

func formatRDBitrate(bps float64) string {
	if bps <= 0 {
		return "—"
	}
	if bps >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", bps/1_000_000)
	}
	return fmt.Sprintf("%.0f kbps", bps/1_000)
}

func (a *app) renderRDDebugHUD(c *ui.Context, ch rdChromePalette, tx locales.Messages, mobile bool) {
	st := a.remoteDesktopState()
	topOff := float32(10)
	if mobile {
		topOff = 60
	}
	route := a.remoteDesktopRouteSummary(tx)
	routeCol := ch.fgPrimary
	if st.transportName == "iroh_rtp" {
		if st.irohPathKind == "relay" || (st.hasRTT && st.rttUs >= 120_000) {
			routeCol = ch.amber
		} else {
			routeCol = ch.emerald
		}
	}
	codec := strings.ToUpper(string(st.codec))
	if codec == "" {
		codec = "—"
	}
	if st.hdrEnabled && st.codec == kongd.RemoteHostCodecHEVC {
		codec += " HDR"
	} else if st.chroma444Enabled && st.codec == kongd.RemoteHostCodecHEVC {
		codec += " 4:4:4"
	}
	res := "—"
	if st.frameW > 0 && st.frameH > 0 {
		res = fmt.Sprintf("%dx%d", st.frameW, st.frameH)
	}
	fps := int(st.shownFPS + 0.5)
	if fps <= 0 {
		fps = st.measuredFPS
	}
	if fps <= 0 {
		fps = st.streamFPS
	}
	fpsText := "—"
	fpsCol := ch.fgPrimary
	if fps > 0 {
		fpsText = fmt.Sprintf("%d fps", fps)
		if fps < 20 {
			fpsCol = ch.amber
		}
	}
	rttText := "—"
	rttCol := ch.fgPrimary
	if st.hasRTT {
		rttMsFloat := float64(st.rttUs) / 1000.0
		if rttMsFloat < 0.1 {
			rttText = "< 0.1 ms"
		} else if rttMsFloat < 10.0 {
			rttText = fmt.Sprintf("%.1f ms", rttMsFloat)
		} else {
			rttText = fmt.Sprintf("%d ms", (st.rttUs+500)/1000)
		}
		if rttMsFloat >= 100 {
			rttCol = ch.danger
		} else if rttMsFloat >= 45 {
			rttCol = ch.amber
		}
	} else if st.rttMs > 0 {
		rttText = fmt.Sprintf("%d ms", st.rttMs)
		if st.rttMs >= 100 {
			rttCol = ch.danger
		} else if st.rttMs >= 45 {
			rttCol = ch.amber
		}
	}
	decodeText := "—"
	if st.decodeMs > 0 {
		decodeText = fmt.Sprintf("%.1f ms", st.decodeMs)
	}
	bitrateText := formatRDBitrate(st.bitrateBps)
	scaleLbl := tx.RemoteDesktopFitWindow()
	if st.zoom > 1.01 {
		pct := strconv.Itoa(int(st.zoom*100 + 0.5))
		if st.scaleActual {
			scaleLbl = "1:1 · " + pct + "%"
		} else {
			scaleLbl = pct + "%"
		}
	}
	inputLbl := tx.RemoteDesktopWatching()
	inputCol := ch.info
	if st.leaseID != "" {
		inputLbl = tx.RemoteDesktopControlling()
		inputCol = ch.emerald
	}

	ui.Column(c.Key("rd-debug-hud")).Absolute().Top(topOff).Right(10).Width(232).
		Padding(8, 10).Gap(3).Radius(10).
		Background(ui.RGBA(0, 0, 0, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
		pair := func(left string, leftCol ui.Color, right string, rightCol ui.Color) {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, left).Grow(1).FontSize(11).FontFeatures("tnum").TextColor(leftCol).SingleLine().Ellipsis("…")
				ui.Text(c, right).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(rightCol).SingleLine()
			})
		}
		pair(route, routeCol, codec, ch.fgPrimary)
		pair(res, ch.fgMuted, fpsText, fpsCol)
		ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
		pair(tx.RemoteDesktopDebugRTT(), ch.fgMuted, rttText, rttCol)
		pair(tx.RemoteDesktopDebugDecode(), ch.fgMuted, decodeText, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugBitrate(), ch.fgMuted, bitrateText, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugScale(), ch.fgMuted, scaleLbl, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugInput(), ch.fgMuted, inputLbl, inputCol)
		if st.frameDecoded > 0 || st.frameDrops > 0 || st.stutters > 0 {
			dropCol := ch.fgPrimary
			if st.frameDrops > 0 {
				dropCol = ch.amber
			}
			stutterCol := ch.fgPrimary
			if st.stutters > 0 {
				stutterCol = ch.danger
			}
			pair(tx.RemoteDesktopDebugFrames(), ch.fgMuted, strconv.FormatInt(st.frameDecoded, 10), ch.fgPrimary)
			pair(tx.RemoteDesktopDebugDropped(), ch.fgMuted, strconv.FormatInt(st.frameDrops, 10), dropCol)
			pair(tx.RemoteDesktopDebugStutters(), ch.fgMuted, strconv.FormatInt(st.stutters, 10), stutterCol)
		}
		// 40-bar StutterTimeline chart (open-screen-sharing style: blue < 50ms, red >= 50ms, 50ms threshold line).
		if len(st.stutterTimeline) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Margin(3, 0, 2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
			const chartH = float32(32)
			ui.Box(c.Key("rd-stutter-chart")).FillWidth().Height(chartH).Clip().Children(func() {
				// 50ms stutter threshold hairline at 25% height (50/200ms).
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(chartH * 0.25).Height(0.5).
					Background(ui.RGBA(248, 113, 113, 0.35))
				ui.Row(c).Fill().Gap(1.5).AlignItems(ui.End).Children(func() {
					n := len(st.stutterTimeline)
					start := 0
					if n > 40 {
						start = n - 40
					}
					for i := start; i < n; i++ {
						ms := st.stutterTimeline[i]
						frac := float32(ms / 200.0)
						if frac < 0.08 {
							frac = 0.08
						}
						if frac > 1.0 {
							frac = 1.0
						}
						col := ch.info.Alpha(0.85)
						if ms >= 50.0 {
							col = ch.danger
						}
						ui.Box(c).Grow(1).Height(chartH * frac).Radius(1).Background(col)
					}
				})
			})
		}
	})
}

func (a *app) remoteDesktopDetailText(tx locales.Messages) string {
	st := a.remoteDesktopState()
	switch st.detail {
	case "control_lease_conflict":
		return tx.RemoteDesktopLeaseConflict()
	case "accessibility_required":
		return tx.RemoteDesktopAccessibilityNeeded()
	case "needs_restart":
		return tx.RemoteDesktopNeedsRestart()
	case "window":
		return tx.RemoteDesktopReadOnly()
	}
	return st.detail
}

// ---------------------------------------------------------------------------
// 10/10 Mobile Stage (open-screen-sharing Letterbox-Aware ToolbarDock Craft)
// Full-Bleed Canvas + Smart Letterbox-Docked / Pull-Handle Glass Capsule Bar
// + Virtual Cursor + Portrait Trackpad Zone + 4-Capsule Keyboard Accessory Bar
// ---------------------------------------------------------------------------

type rdMobileDockMode int

const (
	rdDockOverlay rdMobileDockMode = iota // Video fills edge-to-edge -> 34x14 chevron pull-handle
	rdDockTop                             // Generous top black letterbox (Portrait) -> dock horizontally in letterbox
	rdDockLeft                            // Generous left black pillarbox -> dock vertically in letterbox
)

func remoteDesktopMobileDockMode(viewW, viewH, safeTop, safeLeft float32, frameW, frameH int, zoom float64) (rdMobileDockMode, float32, float32) {
	if viewW <= 0 || viewH <= 0 || zoom > 1.01 {
		return rdDockOverlay, 0, 0
	}
	if frameW <= 0 || frameH <= 0 {
		frameW, frameH = 1920, 1080
	}
	lx, ly, _, _ := remoteDesktopLetterbox(viewW, viewH, frameW, frameH)
	if lx-safeLeft >= 56 {
		return rdDockLeft, lx, ly
	}
	if ly-safeTop >= 62 {
		return rdDockTop, lx, ly
	}
	return rdDockOverlay, lx, ly
}

func (a *app) remoteDesktopMobileStage(c *ui.Context, p uiPalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	a.ensureRemoteDesktopDefaultViewMode(c)
	ch := remoteDesktopChrome(p)
	top, right, bottom, left := c.SafeArea()
	imeOpen := bottom >= keyboardIMEThreshold
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""
	isAppMode := a.remoteDesktopIsAppMode(st)

	vp := a.viewport
	if vp.WindowW <= 0 || vp.WindowH <= 0 {
		vp = a.updateViewportProfile(c)
	}
	viewW, viewH := vp.WindowW, vp.WindowH
	if st.lastCanvasW > 0 && st.lastCanvasH > 0 && !isAppMode {
		viewW, viewH = st.lastCanvasW, st.lastCanvasH
	}
	// Record exact unobstructed App Mode video canvas size (between top safe area
	// and docked bottom Home Bar) BEFORE the video surface lays out so virtual
	// display creation immediately matches the exact unobstructed aspect ratio.
	if isAppMode && viewW > 0 && viewH > 0 {
		homeBarH := float32(40) + max(float32(6), bottom)
		unobW := max(float32(200), viewW-left-right)
		unobH := max(float32(240), viewH-top-homeBarH)
		st.appStageW, st.appStageH = unobW, unobH
	}
	dockMode, letterX, letterY := remoteDesktopMobileDockMode(viewW, viewH, top, left, st.frameW, st.frameH, max(1, st.zoom))
	if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
		dockMode = rdDockTop
		letterY = max(float32(96), top+80)
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ch.stageBg).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ch.stageBg).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			if !controlling {
				c.OnShortcut(0, ui.KeyEscape, closePanel)
			}

			// 1. Main full-bleed stage. On iOS with native RemoteSurface, ViewIOS.swift
			// uses keyboardLayoutGuide + liftAboveKeyboard() so the remote screen shifts
			// smoothly without squishing; non-native fallback shrinks above the keyboard.
			nativeIOSLift := runtime.GOOS == "ios" && st.surface != nil && st.codec.IsVideo()
			stageBottomPad := float32(0)
			if imeOpen && !nativeIOSLift {
				stageBottomPad = bottom
			}
			appWindowActive := isAppMode && !st.appModeHome && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady)
			ui.Box(c.Key("rd-mobile-stage-wrap")).Grow(1).FillWidth().MinHeight(0).
				Padding(0, 0, stageBottomPad, 0).Children(func() {
				ui.Column(c).Fill().Children(func() {
					// In App Mode viewing a placed window, keep the Mac app cleanly below
					// the Dynamic Island / notch and above the docked Home Bar so neither
					// the window titlebar nor bottom input bars are ever occluded.
					if appWindowActive && top > 0 {
						ui.Box(c.Key("rd-app-top-safe")).FillWidth().Height(top).Shrink(0).Background(ch.stageBg)
					}
					if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
						a.renderDesktopMainStage(c, p, ch, tx, closePanel)
					} else {
						ui.Box(c.Key("rd-mobile-canvas-slot")).Grow(1).FillWidth().MinHeight(0).
							Padding(0, right, 0, left).Children(func() {
							a.renderRDVideoCanvas(c, p, ch, tx, true)
						})
					}
					if appWindowActive && !st.keyboardOpen && !st.mobileSheetOpen && !st.appShotCropping {
						a.renderRDAppModeHomeBar(c, p, ch, tx, true)
					}

					// Hidden native iOS soft-keyboard text bridge + 4-capsule Mac accessory bar.
					if controlling && st.keyboardOpen && st.target.Kind == "display" && !nativeIOSLift {
						kbIn := ui.TextInputBase(c.Key("rd-mobile-kb-input"), &st.kbInput).
							Bind(&st.kbHandle).FocusBind(&st.kbFocusBind, true).
							FillWidth().Height(2).Padding(0).Opacity(0).
							FontSize(14).TextColor(ch.fgPrimary).
							Label(tx.RemoteDesktopKeyboardInput()).
							ReturnKey(ui.ReturnSend).
							OnPaste(func(text string) bool {
								if text != "" {
									a.remoteDesktopDispatchVirtualText(text)
								}
								return true
							}).
							OnTextKey(func(k ui.TextKey) bool {
								name := remoteDesktopKeyName(k.Key)
								if name == "" {
									return false
								}
								a.remoteDesktopSendKeyTap(name, remoteDesktopModifierList(k.Mods)...)
								return true
							}).
							OnChange(func() {
								txt := st.kbInput
								st.kbInput = ""
								if txt != "" {
									a.remoteDesktopDispatchVirtualText(txt)
								}
							}).
							OnSubmit(func() {
								a.remoteDesktopSendKeyTap("return")
							})
						_ = kbIn
						if st.kbPendingFocus {
							st.kbPendingFocus = false
							st.kbFocusBind = true
							st.kbHandle.Focus(c)
						}
						a.remoteDesktopMobileShortcutBar(c, ch, tx)
					}
				})

				// On iOS native surface, float the 4-capsule Mac accessory bar directly
				// above the keyboard without shrinking the video frame.
				if controlling && st.keyboardOpen && st.target.Kind == "display" && nativeIOSLift {
					kbBot := float32(0)
					if imeOpen {
						kbBot = bottom
					}
					ui.Box(c.Key("rd-mobile-kb-float")).Absolute().Left(0).Right(0).Bottom(kbBot).Children(func() {
						a.remoteDesktopMobileShortcutBar(c, ch, tx)
					})
				}

				// 2. Letterbox-Aware Smart Glass Capsule Toolbar (Desktop Mode only;
				// Snug App Mode keeps the screen clean and places navigation in the bottom Home Bar).
				if !st.mobileSheetOpen && !isAppMode {
					a.renderMobileSmartToolbar(c, ch, tx, dockMode, top, right, left, letterX, letterY, controlling, closePanel)
				}

				// 2a. UU-aligned non-blocking Lock Screen / Auto-Unlock banner.
				if !st.mobileSheetOpen && !st.unlockModalOpen {
					a.renderRDLockScreenBanner(c, ch, tx, max(float32(58), top+52))
				}

				// 2b. Snug App Library full-screen home overlay (covers the mobile stage cleanly
				// when in App Mode Home or while BusyView is placing/adjusting a window).
				if isAppMode && st.appModeHome && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
					a.renderRDAppLibrary(c, p, ch, tx, true)
				}

				// 2c. Snug Lossless Screenshot floating thumbnail / notice above Home Bar &
				// full-screen interactive 8-handle CropView overlay.
				if isAppMode && !st.appModeHome && !st.mobileSheetOpen && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
					a.renderRDSnugScreenshotOverlays(c, p, ch, tx, top, right, bottom, left)
				}

				// 3. Floating Ergonomic Thumb Controls (hidden while keyboard, sheet, or App Library home is up).
				if st.phase == remoteDesktopStreaming && !st.keyboardOpen && !st.mobileSheetOpen && !(isAppMode && st.appModeHome) {
					safeBot := max(float32(16), bottom+10)
					if isAppMode {
						// Clear the docked Snug Home Bar cleanly.
						safeBot = max(float32(52), bottom+46)
					}
					if st.target.Kind == "display" && st.leaseID == "" {
						// Floating primary "Take control" pill at bottom center.
						ui.Row(c).Absolute().Bottom(safeBot).Left(16).Right(16).Justify(ui.Center).Children(func() {
							acq := ui.ButtonBase(c.Key("remote-desktop-acquire")).
								Height(44).Padding(0, 22).Radius(22).Center().
								Background(ch.accent).Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).
								Label(tx.RemoteDesktopAcquire()).Disabled(st.busy || st.sessionID == "")
							acq.Children(func() {
								ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(14).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
							})
							acq.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopAcquireControl()
							})
						})
					} else if controlling && st.target.Kind == "display" {
						// Bottom-left compact zoom pill ONLY when zoomed.
						if st.zoom > 1.01 {
							pct := strconv.Itoa(int(st.zoom*100 + 0.5))
							ui.Row(c.Key("rd-mobile-zoom-pill")).Absolute().Bottom(safeBot).Left(max(12, left+12)).
								Height(40).Padding(0, 4).Radius(20).AlignItems(ui.Center).
								Background(ui.RGBA(17, 19, 27, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
								Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
								zOut := ui.ButtonBase(c.Key("rd-mobile-zoom-out")).Size(34, 34).Radius(17).Center().Label(tx.RemoteDesktopZoomOut())
								zOut.Children(func() { rdZoomOutIcon.standardView(c, ch.fgPrimary) })
								zOut.OnClick(func() { a.remoteDesktopStepZoom(-0.5) })

								zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(34).Padding(0, 6).Center().Label(tx.RemoteDesktopResetZoom(pct))
								zReset.Children(func() {
									ui.Text(c, pct+"%").FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
								})
								zReset.OnClick(func() { a.remoteDesktopToggleScale() })

								zIn := ui.ButtonBase(c.Key("rd-mobile-zoom-in")).Size(34, 34).Radius(17).Center().Label(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
								zIn.Children(func() { rdZoomInIcon.standardView(c, ch.fgPrimary) })
								zIn.OnClick(func() { a.remoteDesktopStepZoom(0.5) })
							})
						}

						// Bottom-right sleek floating thumb capsule: Desktop Mode only
						// (Snug App Mode has native single-finger scroll & long-press right-click).
						if !isAppMode {
							ui.Row(c.Key("rd-mobile-thumb-capsule")).Absolute().Bottom(safeBot).Right(max(12, right+12)).
								Height(44).Padding(4, 5).Gap(5).Radius(22).AlignItems(ui.Center).
								Background(ui.RGBA(17, 19, 27, 0.86)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
								Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
								rcBtn := ui.ButtonBase(c.Key("rd-mobile-right-click")).
									Height(36).Padding(0, 12).Radius(18).Center().KeepFocus().
									Background(ch.pillBg).Label(tx.RemoteDesktopRightClick())
								rcBtn.Children(func() {
									ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
										rdRightClickIcon.standardView(c, ch.fgPrimary)
										ui.Text(c, tx.RemoteDesktopRightClick()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
									})
								})
								rcBtn.OnClick(func() {
									playTouchHapticLight(c)
									a.remoteDesktopSendRightClickAtCursor()
								})

								// Unambiguous 2-segment mode pill: active icon is clearly highlighted.
								ui.Row(c).Height(36).Padding(2).Gap(2).Radius(18).Background(ch.pillBg).AlignItems(ui.Center).Children(func() {
									tpBtn := ui.ButtonBase(c.Key("rd-thumb-trackpad")).
										Size(34, 32).Radius(16).Center().KeepFocus().
										Label(tx.RemoteDesktopTrackpad()).AccessSelected(st.trackpadMode)
									tpFg := ch.fgMuted
									if st.trackpadMode {
										tpBtn.Background(ch.accent)
										tpFg = ui.Hex("#FFFFFF")
									}
									tpBtn.Children(func() { rdCursorIcon.standardView(c, tpFg) })
									tpBtn.OnClick(func() {
										playTouchHapticSelection(c)
										st.trackpadMode = true
										st.trackpadDrag = false
										a.invalidateAllWindows()
									})

									dirBtn := ui.ButtonBase(c.Key("rd-thumb-direct")).
										Size(34, 32).Radius(16).Center().KeepFocus().
										Label(tx.RemoteDesktopDirectTouch()).AccessSelected(!st.trackpadMode)
									dirFg := ch.fgMuted
									if !st.trackpadMode {
										dirBtn.Background(ch.accent)
										dirFg = ui.Hex("#FFFFFF")
									}
									dirBtn.Children(func() { rdTouchIcon.standardView(c, dirFg) })
									dirBtn.OnClick(func() {
										playTouchHapticSelection(c)
										st.trackpadMode = false
										st.trackpadDrag = false
										a.invalidateAllWindows()
									})
								})
							})
						}
					}
				}
			})

			// 4. Apple Control-Center Style Quick Control Sheet overlay.
			if st.mobileSheetOpen {
				a.renderMobileControlSheet(c, ch, tx, bottom)
			}

			// 5. UU-aligned Unlock / Auto-Unlock password modal.
			a.renderRDUnlockModal(c, p, ch, tx)
		})
	})
}

func (a *app) renderMobileSmartToolbar(c *ui.Context, ch rdChromePalette, tx locales.Messages, dockMode rdMobileDockMode, safeTop, safeRight, safeLeft, letterX, letterY float32, controlling bool, closePanel func()) {
	st := a.remoteDesktopState()
	glassBg := ui.RGBA(24, 27, 38, 0.84)
	glassBorder := ui.RGBA(255, 255, 255, 0.17)
	glassShadow := ui.RGBA(0, 0, 0, 0.55)

	dotColor := ch.fgFaint
	switch {
	case controlling:
		dotColor = ch.emerald
	case st.phase == remoteDesktopStreaming:
		dotColor = ch.info
	case st.phase == remoteDesktopConnecting:
		dotColor = ch.amber
	}
	hostLabel := st.label
	if hostLabel == "" {
		hostLabel = tx.RemoteDesktopTitle()
	}

	// Render one 38pt icon button inside the segmented glass capsule.
	capsuleBtn := func(key string, icon iconRef, label string, active, disabled bool, onClick func()) {
		btn := ui.ButtonBase(c.Key(key)).Size(38, 34).Radius(17).Center().Shrink(0).
			Label(label).Disabled(disabled).AccessSelected(active)
		fg := ch.fgPrimary
		if disabled {
			fg = ch.fgFaint
		} else if active {
			btn.Background(ch.accent)
			fg = ui.Hex("#FFFFFF")
		} else if btn.Pressed() {
			btn.Background(ch.pillHover)
		}
		btn.Children(func() { icon.standardView(c, fg) })
		btn.OnClick(onClick)
	}

	renderSegmentedBar := func(vertical bool) {
		// 1. Standalone Close circle button ([×]).
		cls := ui.ButtonBase(c.Key("remote-desktop-close")).Size(40, 40).Radius(20).Center().Shrink(0).
			Background(glassBg).Border(0.5, glassBorder).Shadow(0, 8, 22, 0, glassShadow).
			Label(tx.RemoteDesktopClose())
		cls.Children(func() { closeIcon.standardView(c, ch.fgPrimary) })
		cls.OnClick(closePanel)

		// 2. Unified frosted glass command capsule:
		// [Displays | Control/Observe | Scale (Fit↔1:1) | Keyboard | Clipboard]
		var capBox ui.Element
		if vertical {
			capBox = ui.Column(c.Key("rd-mobile-glass-capsule")).Padding(5, 3).Gap(4).Radius(20).
				AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).
				Shadow(0, 8, 24, 0, glassShadow)
		} else {
			capBox = ui.Row(c.Key("rd-mobile-glass-capsule")).Height(40).Padding(3, 5).Gap(3).Radius(20).
				AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).
				Shadow(0, 8, 24, 0, glassShadow)
		}
		capBox.Children(func() {
			// Displays / Target switcher (opens sheet to displays).
			if len(st.displays) > 0 || len(st.windows) > 0 {
				capsuleBtn("rd-mob-bar-displays", rdTargetIcon, tx.RemoteDesktopDisplays(), false, false, func() {
					playTouchHapticSelection(c)
					st.mobileSheetOpen = true
					a.invalidateAllWindows()
				})
			}

			// Control / Observe toggle.
			if st.target.Kind == "display" {
				obsIcon := rdEyeIcon
				obsTip := tx.RemoteDesktopViewOnly()
				obsActive := !controlling
				if controlling {
					obsTip = tx.RemoteDesktopRelease()
				} else {
					obsTip = tx.RemoteDesktopAcquire()
				}
				capsuleBtn("rd-mob-bar-mode", obsIcon, obsTip, obsActive, st.busy || st.sessionID == "", func() {
					playTouchHapticSelection(c)
					if controlling {
						a.remoteDesktopReleaseControl()
					} else {
						a.remoteDesktopAcquireControl()
					}
				})
			}

			// Fit <-> 1:1 Actual Size toggle.
			scaleIcon := rdScaleActualIcon
			scaleTip := tx.RemoteDesktopActualSize()
			if st.zoom > 1.01 {
				scaleIcon = rdScaleFitIcon
				scaleTip = tx.RemoteDesktopFitWindow()
			}
			capsuleBtn("rd-mob-bar-scale", scaleIcon, scaleTip, st.zoom > 1.01, false, func() {
				playTouchHapticSelection(c)
				a.remoteDesktopToggleScale()
			})

			// Soft keyboard toggle.
			if st.target.Kind == "display" {
				capsuleBtn("rd-mobile-keyboard", rdKeyboardIcon, tx.RemoteDesktopKeyboard(), st.keyboardOpen, !controlling, func() {
					playTouchHapticSelection(c)
					st.keyboardOpen = !st.keyboardOpen
					if st.keyboardOpen {
						st.mobileSheetOpen = false
						st.mobileToolbarExpanded = false
						if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
							_ = st.svc.SetKeyboardVisible(true)
						} else {
							st.kbPendingFocus = true
							st.kbFocusBind = true
						}
					} else {
						st.kbFocusBind = false
						if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
							_ = st.svc.SetKeyboardVisible(false)
						} else {
							a.blurFocusedInputs(c)
						}
					}
					a.invalidateAllWindows()
				})
			}

			// Quick Clipboard push/sync.
			capsuleBtn("rd-mob-bar-clip", rdClipboardIcon, tx.RemoteDesktopClipboard(), false, !controlling, func() {
				playTouchHapticLight(c)
				a.remoteDesktopSyncClipboardToHost()
			})
		})

		// 3. Standalone More / Control Sheet circle button ([⋯]).
		more := ui.ButtonBase(c.Key("rd-mobile-more")).Size(40, 40).Radius(20).Center().Shrink(0).
			Background(glassBg).Border(0.5, glassBorder).Shadow(0, 8, 22, 0, glassShadow).
			Label(tx.RemoteDesktopMoreControls()).AccessSelected(st.mobileSheetOpen)
		more.Children(func() { rdMoreIcon.standardView(c, ch.fgPrimary) })
		more.OnClick(func() {
			playTouchHapticSelection(c)
			st.mobileSheetOpen = !st.mobileSheetOpen
			a.invalidateAllWindows()
		})
	}

	switch dockMode {
	case rdDockLeft:
		// Docked vertically inside the left black letterbox — zero overlap on picture!
		dockLeft := max(float32(8), safeLeft+(letterX-safeLeft-40)/2)
		ui.Column(c.Key("rd-mobile-dock-left")).Absolute().Left(dockLeft).Top(max(12, safeTop+8)).Bottom(12).
			Justify(ui.Center).AlignItems(ui.Center).Gap(10).Children(func() {
			renderSegmentedBar(true)
		})

	case rdDockTop:
		// Docked horizontally inside the top black letterbox (iPhone Portrait!) — zero overlap on picture!
		barTop := max(float32(10), safeTop+6)
		if letterY-barTop >= 88 {
			barTop = safeTop + (letterY-safeTop-68)/2
		}
		ui.Column(c.Key("rd-mobile-dock-top")).Absolute().Top(barTop).Left(max(8, safeLeft+8)).Right(max(8, safeRight+8)).
			AlignItems(ui.Center).Gap(8).Children(func() {
			// Subtle centered host & live badge above the glass capsule bar.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotColor).Shrink(0)
				ui.Text(c, hostLabel).FontSize(12).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().MaxWidth(170).Ellipsis("…")
				if meta := a.remoteDesktopTelemetrySummary(tx); meta != "" && st.phase == remoteDesktopStreaming {
					ui.Text(c, "· "+meta).FontSize(11).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderSegmentedBar(false)
			})
		})

	default:
		// Edge-to-edge video (Landscape / Zoomed): open-screen-sharing's iconic
		// 34x14pt translucent chevron pull-handle (88x44pt hit area) at top-center!
		if !st.mobileToolbarExpanded {
			pullTop := max(float32(0), safeTop)
			ui.Row(c.Key("rd-mobile-pull-row")).Absolute().Top(pullTop).Left(0).Right(0).Justify(ui.Center).Children(func() {
				handle := ui.ButtonBase(c.Key("rd-mobile-pull-handle")).Size(88, 44).
					AlignItems(ui.Center).Justify(ui.Start).Padding(4, 0, 0, 0).
					Label(tx.RemoteDesktopExpandHUD())
				handle.Children(func() {
					ui.Row(c).Size(44, 16).Radius(8).Center().Gap(4).
						Background(ui.RGBA(20, 23, 32, 0.72)).Border(0.5, ui.RGBA(255, 255, 255, 0.20)).
						Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(dotColor)
						rdChevronDownIcon.standardView(c, ui.RGBA(255, 255, 255, 0.85))
					})
				})
				handle.OnClick(func() {
					playTouchHapticSelection(c)
					st.mobileToolbarExpanded = true
					a.invalidateAllWindows()
				})
			})
			return
		}
		// Expanded floating glass toolbar over edge-to-edge video + compact collapse chevron.
		pillTop := max(float32(8), safeTop+6)
		ui.Column(c.Key("rd-mobile-overlay-bar")).Absolute().Top(pillTop).Left(max(8, safeLeft+8)).Right(max(8, safeRight+8)).
			AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderSegmentedBar(false)
			})
			colBtn := ui.ButtonBase(c.Key("rd-mobile-toolbar-collapse")).Size(44, 18).Radius(9).Center().
				Background(ui.RGBA(20, 23, 32, 0.76)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Label(tx.RemoteDesktopCollapseHUD())
			colBtn.Children(func() { rdChevronUpIcon.standardView(c, ch.fgMuted) })
			colBtn.OnClick(func() {
				playTouchHapticSelection(c)
				st.mobileToolbarExpanded = false
				a.invalidateAllWindows()
			})
		})
	}
}

func (a *app) renderMobileControlSheet(c *ui.Context, ch rdChromePalette, tx locales.Messages, safeBottom float32) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	ui.Box(c.Key("rd-mobile-sheet-backdrop")).Absolute().Fill().
		Background(ui.RGBA(0, 0, 0, 0.45)).Justify(ui.End).AlignItems(ui.Stretch).
		OnClick(func() {
			st.mobileSheetOpen = false
			a.invalidateAllWindows()
		}).Children(func() {
		sheet := ui.Column(c.Key("rd-mobile-sheet")).FillWidth().MaxHeightPercent(78).
			Padding(12, 16, max(16, safeBottom+12), 16).Gap(14).
			Radius(22, 22, 0, 0).Background(ch.popBg).
			BorderWidth(1, 0, 0, 0).BorderColor(ch.popBorder).
			Shadow(0, -12, 36, 0, ui.RGBA(0, 0, 0, 0.6))
		// Stop backdrop tap from closing when tapping inside the sheet.
		sheet.OnClick(func() {})
		sheet.Children(func() {
			// Grabber + live telemetry header.
			ui.Box(c).FillWidth().Center().Children(func() {
				ui.Box(c).Size(36, 4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.22))
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(15).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					sub := a.remoteDesktopRouteSummary(tx)
					if meta := a.remoteDesktopTelemetrySummary(tx); meta != "" {
						sub += " · " + meta
					}
					ui.Text(c, sub).FontSize(11.5).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
				})
				cls := ui.ButtonBase(c.Key("rd-mobile-sheet-close")).Size(34, 34).Radius(17).Center().
					Background(ch.pillBg).Label(tx.RemoteDesktopClose())
				cls.Children(func() { closeIcon.standardView(c, ch.fgPrimary) })
				cls.OnClick(func() {
					st.mobileSheetOpen = false
					a.invalidateAllWindows()
				})
			})

			ui.Scroll(c.Key("rd-mobile-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					// 0. View Mode Segmented Control (Desktop | Apps — PC/iPad default Desktop, Phone default Apps).
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.RemoteDesktopViewMode()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
						ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
							isApp := a.remoteDesktopIsAppMode(st)
							a.rdMobileSegment(c, "rd-viewmode-desktop", ch, tx.RemoteDesktopViewModeDesktop(), !isApp, func() {
								a.remoteDesktopSetViewMode(rdViewModeDesktop)
								st.mobileSheetOpen = false
								a.invalidateAllWindows()
							})
							a.rdMobileSegment(c, "rd-viewmode-app", ch, tx.RemoteDesktopViewModeApp(), isApp, func() {
								a.remoteDesktopSetViewMode(rdViewModeApp)
								st.mobileSheetOpen = false
								a.invalidateAllWindows()
							})
						})
					})

					// 0b. Snug Default App Text Size (ZoomBook default steps, clears per-app overrides)
					// & quick Restore All Windows when in App Mode.
					if a.remoteDesktopIsAppMode(st) {
						curDefZoom := rdEffectiveDefaultZoom(st)
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopAppDefaultTextSize()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
								for _, step := range []int{0, 1, 2, 3, 4} {
									s := step
									lbl := "0"
									if s > 0 {
										lbl = fmt.Sprintf("+%d", s)
									}
									a.rdMobileSegment(c, fmt.Sprintf("rd-def-zoom-%d", s), ch, lbl, curDefZoom == s, func() {
										a.remoteDesktopSetDefaultZoom(s)
									})
								}
							})
						})
						if st.appModeUsed {
							a.rdMobileActionTile(c, "rd-m-app-restore-all", ch, refreshIcon, tx.RemoteDesktopAppRestoreWindows(), false, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopRestoreAppWindows(true)
							})
						}
					}

					// 1. Interaction Mode Segmented Control (Trackpad | Direct | View-only).
					if st.target.Kind == "display" {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopControlMode()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
								a.rdMobileSegment(c, "rd-mode-trackpad", ch, tx.RemoteDesktopTrackpad(), controlling && st.trackpadMode, func() {
									st.trackpadMode = true
									if st.leaseID == "" {
										a.remoteDesktopAcquireControl()
									}
									a.invalidateAllWindows()
								})
								a.rdMobileSegment(c, "rd-mode-direct", ch, tx.RemoteDesktopDirectTouch(), controlling && !st.trackpadMode, func() {
									st.trackpadMode = false
									if st.leaseID == "" {
										a.remoteDesktopAcquireControl()
									}
									a.invalidateAllWindows()
								})
								a.rdMobileSegment(c, "rd-mode-view", ch, tx.RemoteDesktopViewOnly(), st.leaseID == "", func() {
									if st.leaseID != "" {
										a.remoteDesktopReleaseControl()
									}
									a.invalidateAllWindows()
								})
							})
							hint := tx.RemoteDesktopTouchHintDirect()
							if st.trackpadMode {
								hint = tx.RemoteDesktopTouchHintTrackpad()
							}
							ui.Text(c, hint).FontSize(11).TextColor(ch.fgFaint)
						})
					}

					// 2. Quality Segmented Control.
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
						ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
							a.rdMobileSegment(c, "rd-mq-high", ch, tx.RemoteDesktopQualityHigh(), st.quality == rdQualityHigh || st.quality == "", func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetQuality(rdQualityHigh)
							})
							a.rdMobileSegment(c, "rd-mq-bal", ch, tx.RemoteDesktopQualityBalanced(), st.quality == rdQualityBalanced, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetQuality(rdQualityBalanced)
							})
							a.rdMobileSegment(c, "rd-mq-low", ch, tx.RemoteDesktopQualityLow(), st.quality == rdQualityLow, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetQuality(rdQualityLow)
							})
						})
					})

					// 2a. Frame Rate Cap Segmented Control (60 / 120 / 144 fps).
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.RemoteDesktopFrameRateLabel()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
						curFPS := remoteDesktopEffectiveMaxFPS(st.targetFPS)
						ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
							a.rdMobileSegment(c, "rd-mfps-60", ch, "60 fps", curFPS == rdFPS60, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetFPS(rdFPS60)
							})
							a.rdMobileSegment(c, "rd-mfps-120", ch, "120 fps", curFPS == rdFPS120, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetFPS(rdFPS120)
							})
							a.rdMobileSegment(c, "rd-mfps-144", ch, "144 fps", curFPS == rdFPS144, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetFPS(rdFPS144)
							})
						})
					})

					// 2b. Pointer Size Segmented Control (1x / 1.5x / 2x) for small mobile screens.
					if st.target.Kind == "display" {
						cScale := remoteDesktopEffectiveCursorScale(st.cursorScale)
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopCursorScale()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
								a.rdMobileSegment(c, "rd-mc-1x", ch, "1×", cScale < 1.25, func() {
									a.remoteDesktopSetCursorScale(1.0)
								})
								a.rdMobileSegment(c, "rd-mc-15x", ch, "1.5×", cScale >= 1.25 && cScale < 1.75, func() {
									a.remoteDesktopSetCursorScale(1.5)
								})
								a.rdMobileSegment(c, "rd-mc-2x", ch, "2×", cScale >= 1.75, func() {
									a.remoteDesktopSetCursorScale(2.0)
								})
							})
						})
					}

					// 3. Screens & Windows list.
					if len(st.displays) > 0 || len(st.windows) > 0 {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopDisplays()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							if st.status.RemoteDesktopControl && st.status.AccessibilityReady {
								vdLabel := tx.RemoteDesktopVirtualDisplay()
								vdSub := ""
								if st.virtualDisplayOn {
									vdLabel = tx.RemoteDesktopVirtualDisplayOff()
									if st.virtualDisplayW > 0 && st.virtualDisplayH > 0 {
										vdSub = fmt.Sprintf("%d×%d", st.virtualDisplayW, st.virtualDisplayH)
									}
								}
								a.rdTargetRow(c, "rd-m-virtual-display", ch, vdLabel, vdSub, st.virtualDisplayOn, st.busy, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopToggleVirtualDisplay()
								})
							}
							for _, d := range st.displays {
								disp := d
								name := disp.Name
								if name == "" {
									name = tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(disp.ID), 10))
								}
								sub := ""
								if disp.Width > 0 && disp.Height > 0 {
									sub = fmt.Sprintf("%d×%d", disp.Width, disp.Height)
								}
								selected := st.target.Kind == "display" && st.target.DisplayID == disp.ID
								a.rdTargetRow(c, "remote-desktop-display-"+itoa(uint64(disp.ID)), ch, name, sub, selected, st.busy, func() {
									st.mobileSheetOpen = false
									a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: disp.ID}, false)
								})
							}
							if len(st.windows) > 0 {
								canBring := st.target.Kind == "display" && st.target.DisplayID != 0 && controlling && st.status.AccessibilityReady
								winHeader := tx.RemoteDesktopWindows() + " · " + tx.RemoteDesktopViewOnly()
								if canBring {
									winHeader = tx.RemoteDesktopWindows()
								}
								ui.Text(c, winHeader).Margin(6, 0, 0, 0).FontSize(11).FontWeight(600).TextColor(ch.fgFaint)
								for _, w := range st.windows {
									win := w
									if rdIsSystemDaemonWindow(win) || win.Width < 80 || win.Height < 60 {
										continue
									}
									name := remoteDesktopWindowLabel(win, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(win.ID), 10)))
									selected := st.target.Kind == "window" && st.target.WindowID == win.ID
									spot, spotDisp := rdWindowSpot(win, st.displays, st.target.DisplayID)
									spotLabel := rdWindowSpotLabel(tx, spot, spotDisp)
									brought := st.desktopBroughtWinIDs[win.ID]
									a.rdDesktopWindowRow(c, "remote-desktop-window-"+itoa(uint64(win.ID)), ch, tx, name, spotLabel, selected, st.busy, canBring, brought, spot == rdSpotOnThisDisplay, func() {
										st.mobileSheetOpen = false
										a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
									}, func() {
										st.mobileSheetOpen = false
										if brought {
											a.remoteDesktopPutBackDesktopWindow(win)
										} else {
											a.remoteDesktopBringDesktopWindow(win, st.target.DisplayID)
										}
									})
								}
							}
						})
					}

					// 3b. Resolution selector when viewing a display under control.
					if st.target.Kind == "display" && len(st.displayModes) > 0 && controlling {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
								rst := ui.ButtonBase(c.Key("rd-m-res-reset")).Padding(4, 8).Radius(6).Label(tx.RemoteDesktopResolutionReset())
								rst.Children(func() {
									ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(11).TextColor(ch.accent).SingleLine()
								})
								rst.OnClick(func() {
									st.mobileSheetOpen = false
									a.remoteDesktopRestoreDisplayModes()
								})
							})
							for idx, m := range st.displayModes {
								mode := m
								lbl := fmt.Sprintf("%d × %d", mode.Width, mode.Height)
								sub := ""
								if mode.HiDPI {
									sub = "HiDPI"
								}
								a.rdTargetRow(c, fmt.Sprintf("rd-m-res-%d", idx), ch, lbl, sub, mode.Current, st.busy, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
								})
							}
						})
					}

					// 3c. Quick Input custom macros (1-tap typing).
					if len(a.prefs.RemoteDesktop.QuickInputs) > 0 && controlling {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopQuickInput()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
								for _, qi := range a.prefs.RemoteDesktop.QuickInputs {
									item := qi
									lbl := item.Label
									if lbl == "" {
										lbl = item.Text
									}
									chip := ui.ButtonBase(c.Key("rd-m-qi-"+item.ID)).Height(34).Padding(0, 12).Radius(17).
										Background(ch.pillBg).Border(0.5, ch.pillBorder).Center().Label(lbl)
									chip.Children(func() {
										ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().MaxWidth(160).Ellipsis("…")
									})
									chip.OnClick(func() {
										playTouchHapticLight(c)
										st.mobileSheetOpen = false
										a.remoteDesktopDispatchVirtualText(item.Text)
									})
								}
							})
						})
					}

					// 3b. UU-aligned Security Section (Auto-Unlock button + Auto-Lock + Keep Awake).
					if st.status.RemoteDesktopControl {
						rhText := func(key string) string {
							return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
						}
						ui.Column(c).FillWidth().Gap(8).Children(func() {
							ui.Text(c, rhText("SecuritySection")).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Column(c).FillWidth().Padding(10, 12).Gap(10).Radius(12).Background(ch.pillBg).Children(func() {
								// Auto-Unlock row (Button Enable -> password modal; when ON -> Password + Disable).
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Text(c, rhText("AutoUnlock")).FontSize(13).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
										sub := rhText("AutoUnlockDetail")
										if st.status.AutoUnlockEnabled && st.status.AutoUnlockPasswordSet {
											sub = rhText("AutoUnlockReady")
										}
										ui.Text(c, sub).FontSize(11).TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
									})
									if !st.status.AutoUnlockEnabled {
										btn := ui.ButtonBase(c.Key("rd-m-autounlock-enable")).Height(32).Padding(0, 14).Radius(8).Center().Shrink(0).
											Background(ch.accent).Label(rhText("AutoUnlockEnable")).Disabled(st.unlockBusy)
										btn.Children(func() {
											ui.Text(c, rhText("AutoUnlockEnable")).FontSize(12.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
										})
										btn.OnClick(func() {
											playTouchHapticSelection(c)
											st.mobileSheetOpen = false
											a.remoteDesktopOpenUnlockModal("configure")
										})
									} else {
										editBtn := ui.ButtonBase(c.Key("rd-m-autounlock-edit")).Height(30).Padding(0, 10).Radius(8).Center().Shrink(0).
											Background(ch.pillHover).Border(0.5, ch.pillBorder).Label(rhText("UnlockPasswordEdit")).Disabled(st.unlockBusy)
										editBtn.Children(func() {
											ui.Text(c, rhText("UnlockPasswordEdit")).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
										})
										editBtn.OnClick(func() {
											playTouchHapticSelection(c)
											st.mobileSheetOpen = false
											a.remoteDesktopOpenUnlockModal("configure")
										})
										offBtn := ui.ButtonBase(c.Key("rd-m-autounlock-off")).Height(30).Padding(0, 10).Radius(8).Center().Shrink(0).
											Background(ch.pillHover).Border(0.5, ch.pillBorder).Label(rhText("AutoUnlockDisable")).Disabled(st.unlockBusy)
										offBtn.Children(func() {
											ui.Text(c, rhText("AutoUnlockDisable")).FontSize(12).FontWeight(500).TextColor(ch.fgMuted).SingleLine()
										})
										offBtn.OnClick(func() {
											playTouchHapticSelection(c)
											off := false
											a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
										})
									}
								})
								ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
								// Auto-lock on disconnect toggle.
								autoLock := st.status.AutoLockOnDisconnect
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(c, rhText("AutoLockOnDisconnect")).Grow(1).FontSize(13).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
									settingsSwitchKeyed(c.Key("rd-m-autolock"), &autoLock).
										Disabled(st.unlockBusy).
										OnChange(func() {
											v := autoLock
											a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
										})
								})
								ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
								// Keep Mac awake toggle.
								keepAwake := st.status.KeepAwake
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(c, rhText("KeepAwake")).Grow(1).FontSize(13).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
									settingsSwitchKeyed(c.Key("rd-m-keepawake"), &keepAwake).
										Disabled(st.unlockBusy).
										OnChange(func() {
											v := keepAwake
											a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{KeepAwake: &v})
										})
								})
							})
						})
					}

					// 4. 2-Column 44pt Quick Action Tiles.
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						if st.target.Kind == "display" {
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								auIc := rdAudioOffIcon
								auLbl := tx.RemoteDesktopAudioOff()
								if st.audioEnabled {
									auIc = rdAudioOnIcon
									auLbl = tx.RemoteDesktopAudioOn()
								}
								a.rdMobileActionTile(c, "rd-m-audio", ch, auIc, auLbl, false, func() {
									a.remoteDesktopToggleAudio()
								})
								a.rdMobileActionTile(c, "rd-m-hdr", ch, rdHDRIcon, tx.RemoteDesktopHDR(), false, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopToggleHDR()
								})
							})
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								a.rdMobileActionTile(c, "rd-m-chroma444", ch, rdChroma444Icon, tx.RemoteDesktopChroma444(), false, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopToggleChroma444()
								})
								if runtime.GOOS == "ios" {
									pipLbl := tx.RemoteDesktopPiP()
									if st.pipActive {
										pipLbl = tx.RemoteDesktopPiPActive()
									}
									a.rdMobileActionTile(c, "rd-m-pip", ch, rdPiPIcon, pipLbl, st.phase != remoteDesktopStreaming, func() {
										st.mobileSheetOpen = false
										a.remoteDesktopStartPiP()
									})
								}
							})
						}
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "remote-desktop-sync-clipboard", ch, rdClipboardIcon, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSyncClipboardToHost()
							})
							a.rdMobileActionTile(c, "rd-mobile-pull-clip", ch, rdClipboardIcon, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopPullClipboardFromHost()
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "rd-m-spotlight", ch, rdCommandIcon, tx.RemoteDesktopCmdSpotlight(), !controlling, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSendKeyTap("space", "cmd")
							})
							lockLabel := tx.RemoteDesktopCmdLockScreen()
							if st.status.ScreenLocked {
								lockLabel = locales.Catalog.Format(a.effectiveLocale(c), "remoteHostUnlockNow", nil)
							}
							a.rdMobileActionTile(c, "rd-m-lock", ch, rdLockIcon, lockLabel, !controlling && !st.status.ScreenLocked, func() {
								st.mobileSheetOpen = false
								if st.status.ScreenLocked {
									a.remoteDesktopOpenUnlockModal("unlock")
								} else {
									a.remoteDesktopLockScreen()
								}
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "rd-m-zoom-mode", ch, rdZoomInIcon, tx.RemoteDesktopZoomMode(), false, func() {
								st.zoomMode = !st.zoomMode
								st.mobileSheetOpen = false
								a.syncRemoteDesktopNativeInteraction()
								a.invalidateAllWindows()
							})
							a.rdMobileActionTile(c, "rd-m-debug", ch, rdGaugeIcon, tx.RemoteDesktopDebugPanel(), false, func() {
								st.showDebugHUD = !st.showDebugHUD
								st.mobileSheetOpen = false
								a.invalidateAllWindows()
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							scaleLbl := tx.RemoteDesktopActualSize()
							scaleIc := rdScaleActualIcon
							if st.zoom > 1.01 {
								scaleLbl = tx.RemoteDesktopFitWindow()
								scaleIc = rdScaleFitIcon
							}
							a.rdMobileActionTile(c, "rd-m-scale", ch, scaleIc, scaleLbl, false, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopToggleScale()
							})
							a.rdMobileActionTile(c, "remote-desktop-snapshot", ch, rdTargetIcon, tx.RemoteDesktopSnapshot(), st.busy, func() {
								st.mobileSheetOpen = false
								a.startRemoteDesktopTarget(st.target, true)
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "rd-m-reconnect", ch, refreshIcon, tx.RemoteDesktopReconnect(), false, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopRetryConnect()
							})
						})
					})
				})
			})
		})
	})
}

func (a *app) rdMobileSegment(c *ui.Context, key string, ch rdChromePalette, label string, active bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(36).Radius(9).Center().Label(label).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.accent)
		fg = ui.Hex("#FFFFFF")
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	btn.OnClick(onClick)
}

func (a *app) rdMobileActionTile(c *ui.Context, key string, ch rdChromePalette, icon iconRef, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(44).Padding(0, 14).Radius(12).
		Background(ch.pillBg).Border(0.5, ch.pillBorder).AlignItems(ui.Center).Justify(ui.Start).
		Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Pressed() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			icon.standardView(c, fg).Shrink(0)
			ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
		})
	})
	btn.OnClick(onClick)
}

func (a *app) remoteDesktopMobileShortcutBar(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	if st.modifiers == nil {
		st.modifiers = map[string]bool{}
	}
	refocusKB := func() {
		if st.keyboardOpen {
			st.kbFocusBind = true
			st.kbHandle.Focus(c)
		}
	}
	glassBg := ui.RGBA(26, 29, 41, 0.90)
	glassBorder := ui.RGBA(255, 255, 255, 0.16)

	ui.Column(c.Key("rd-mobile-kb-wrap")).FillWidth().Shrink(0).
		Background(ui.RGBA(12, 14, 20, 0.94)).BorderWidth(0.5, 0, 0, 0).BorderColor(ch.pillBorder).
		Padding(5, 0, 5, 0).Gap(5).Children(func() {
		// Optional expandable F1–F12 glass capsule row.
		if st.fnKeysOpen {
			ui.ScrollHorizontal(c.Key("rd-mobile-fn-bar")).FillWidth().Height(36).Children(func() {
				ui.Row(c).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Height(34).Padding(2, 5).Gap(2).Radius(17).AlignItems(ui.Center).
						Background(glassBg).Border(0.5, glassBorder).Children(func() {
						for i := 1; i <= 12; i++ {
							fnIdx := i
							lbl := fmt.Sprintf("F%d", fnIdx)
							key := fmt.Sprintf("f%d", fnIdx)
							btn := ui.ButtonBase(c.Key("rd-kb-fn-"+lbl)).MinWidth(34).Height(28).Padding(0, 8).Radius(14).
								Center().Shrink(0).KeepFocus().Label(lbl)
							if btn.Pressed() {
								btn.Background(ch.pillHover)
							}
							btn.Children(func() {
								ui.Text(c, lbl).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
							})
							btn.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopSendKeyTap(key)
								refocusKB()
							})
						}
					})
				})
			})
		}

		// Main 4-group frosted glass-capsule Keyboard Accessory Bar (open-screen-sharing style).
		ui.ScrollHorizontal(c.Key("rd-mobile-kb-bar")).FillWidth().Height(44).Children(func() {
			ui.Row(c).Padding(0, 10).Gap(9).AlignItems(ui.Center).Children(func() {
				renderCapBtn := func(key, label string, minW float32, active, locked bool, onClick func()) {
					btn := ui.ButtonBase(c.Key(key)).MinWidth(minW).Height(34).Padding(0, 9).Radius(17).
						Center().Shrink(0).KeepFocus().Label(label).AccessSelected(active)
					fg := ch.fgPrimary
					if active {
						btn.Background(ch.accent)
						fg = ui.Hex("#FFFFFF")
					} else if btn.Pressed() {
						btn.Background(ch.pillHover)
					}
					btn.Children(func() {
						ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
							ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
							if locked {
								// Crisp white underline indicator bar for double-tap locked modifier!
								ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
							}
						})
					})
					btn.OnClick(onClick)
				}

				// Capsule 1: Esc + Tab + 3-state Modifiers (⌃ ⌥ ⇧ ⌘).
				ui.Row(c.Key("rd-kb-cap-mods")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					renderCapBtn("remote-desktop-tap-esc", tx.RemoteDesktopKeyEsc(), 38, false, false, func() {
						playTouchHapticLight(c)
						a.remoteDesktopSendKeyTap("escape")
						refocusKB()
					})
					renderCapBtn("remote-desktop-tap-tab", tx.RemoteDesktopKeyTab(), 36, false, false, func() {
						playTouchHapticLight(c)
						a.remoteDesktopSendKeyTap("tab")
						refocusKB()
					})
					for _, m := range []struct{ id, key, symbol string }{
						{"ctrl", "control", "⌃"},
						{"alt", "alt", "⌥"},
						{"shift", "shift", "⇧"},
						{"cmd", "command", "⌘"},
					} {
						mod := m
						active := st.modifiers[mod.id]
						locked := st.modLocked[mod.id]
						btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).MinWidth(34).Height(34).Padding(0, 9).Radius(17).
							Center().Shrink(0).KeepFocus().Label(mod.symbol).AccessSelected(active)
						fg := ch.fgPrimary
						if active {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Pressed() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
								ui.Text(c, mod.symbol).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
								if locked {
									ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
								}
							})
						})
						btn.HandleInput(func(ev ui.InputEvent) bool {
							switch ev.Kind {
							case ui.InputPointerDown:
								playTouchHapticSelection(c)
								a.remoteDesktopModifierPressDown(mod.id, mod.key, ev.Time)
								refocusKB()
								a.invalidateAllWindows()
								return true
							case ui.InputPointerUp:
								a.remoteDesktopModifierPressUp(mod.id, mod.key, ev.Time)
								refocusKB()
								a.invalidateAllWindows()
								return true
							}
							return false
						})
						// Keep OnClick wired for keyboard/accessibility/ui.Tester activation.
						btn.OnClick(func() {
							if _, pending := st.modHoldStart[mod.id]; pending {
								return
							}
							playTouchHapticSelection(c)
							a.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
							refocusKB()
							a.invalidateAllWindows()
						})
					}
				})

				// Capsule 2: Arrow keys (◀ ▲ ▼ ▶).
				ui.Row(c.Key("rd-kb-cap-arrows")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					for _, ar := range []struct{ id, lbl, key string }{
						{"left", "◀", "arrowleft"},
						{"up", "▲", "arrowup"},
						{"down", "▼", "arrowdown"},
						{"right", "▶", "arrowright"},
					} {
						arrow := ar
						renderCapBtn("rd-kb-"+arrow.id, arrow.lbl, 32, false, false, func() {
							playTouchHapticLight(c)
							a.remoteDesktopSendKeyTap(arrow.key)
							refocusKB()
						})
					}
				})

				// Capsule 3: Quick Mac shortcuts + Fn toggle.
				ui.Row(c.Key("rd-kb-cap-quick")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					for _, sc := range []struct {
						id, lbl, key string
						mods         []string
					}{
						{"cmd-space", "⌘Space", "space", []string{"cmd"}},
						{"cmd-tab", "⌘Tab", "tab", []string{"cmd"}},
						{"cmd-c", "⌘C", "c", []string{"cmd"}},
						{"cmd-v", "⌘V", "v", []string{"cmd"}},
						{"cmd-z", "⌘Z", "z", []string{"cmd"}},
						{"cmd-w", "⌘W", "w", []string{"cmd"}},
					} {
						item := sc
						renderCapBtn("rd-kb-"+item.id, item.lbl, 40, false, false, func() {
							playTouchHapticLight(c)
							a.remoteDesktopSendKeyTap(item.key, item.mods...)
							refocusKB()
						})
					}
					renderCapBtn("rd-kb-fn-toggle", "Fn", 36, st.fnKeysOpen, false, func() {
						playTouchHapticSelection(c)
						st.fnKeysOpen = !st.fnKeysOpen
						refocusKB()
						a.invalidateAllWindows()
					})
				})

				// Capsule 4: Dismiss keyboard button.
				dis := ui.ButtonBase(c.Key("rd-kb-dismiss")).Size(40, 40).Radius(20).Center().Shrink(0).
					Background(glassBg).Border(0.5, glassBorder).Label(tx.RemoteDesktopHideKeyboard())
				dis.Children(func() { rdKeyboardHideIcon.standardView(c, ch.fgPrimary) })
				dis.OnClick(func() {
					st.keyboardOpen = false
					st.fnKeysOpen = false
					st.kbFocusBind = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(false)
					} else {
						a.blurFocusedInputs(c)
					}
					a.invalidateAllWindows()
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Input Event Routing (Desktop 1:1 Pointer/Keyboard + Mobile Trackpad/Direct)
// ---------------------------------------------------------------------------

func remoteDesktopButtonName(btn int) string {
	switch btn {
	case 1:
		return "right"
	case 2:
		return "middle"
	default:
		return "left"
	}
}

func (a *app) remoteDesktopInput(ev ui.InputEvent, view ui.Rect) bool {
	st := a.remoteDesktopState()
	if st.phase != remoteDesktopStreaming || st.stream == nil {
		return false
	}
	controlling := st.leaseID != ""
	displayID := st.target.DisplayID
	zoom := st.zoom
	if zoom < 1 {
		zoom = 1
	}

	switch ev.Kind {
	case ui.InputZoom:
		if view.W <= 0 || view.H <= 0 || ev.Scale <= 0 {
			return false
		}
		nextZoom := zoom * float64(ev.Scale)
		if nextZoom < 1 {
			nextZoom = 1
		} else if nextZoom > 4 {
			nextZoom = 4
		}
		cx := float64(view.W) / 2
		cy := float64(view.H) / 2
		relX := (float64(ev.X) - cx) / float64(view.W)
		relY := (float64(ev.Y) - cy) / float64(view.H)
		ratio := nextZoom / zoom
		nextPanX := relX - (relX-st.panX)*ratio
		nextPanY := relY - (relY-st.panY)*ratio
		a.remoteDesktopSetViewport(nextZoom, nextPanX, nextPanY)
		a.invalidateAllWindows()
		return true

	case ui.InputPointerDown:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if st.trackpadMode {
			st.pressActive = true
			st.pressTouch = true
			st.pressX, st.pressY = ev.X, ev.Y
			st.lastDragX, st.lastDragY = ev.X, ev.Y
			st.pressAt = ev.Time
			st.pressDragged = false
			if !ev.Time.IsZero() && !st.lastTapAt.IsZero() && ev.Time.Sub(st.lastTapAt) <= 300*time.Millisecond {
				st.trackpadDrag = true
				st.lastClickAt = time.Now()
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "mouse_down", DisplayID: displayID,
					X: st.cursorNX, Y: st.cursorNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
				a.invalidateAllWindows()
			}
			return true
		}
		if ev.Button < 0 || ev.Button > 2 {
			return false
		}
		x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY)
		if !ok {
			return false
		}
		btn := remoteDesktopButtonName(ev.Button)
		clicks := ev.Clicks
		if clicks < 1 {
			clicks = 1
		}
		st.pressActive = true
		st.pressButton = btn
		st.pressClicks = clicks
		st.pressTouch = ev.Pointer == ui.PointerTouch
		st.pressX, st.pressY = ev.X, ev.Y
		st.lastDragX, st.lastDragY = ev.X, ev.Y
		st.pressNX, st.pressNY = x, y
		st.cursorNX, st.cursorNY = x, y
		st.pressAt = ev.Time
		st.pressDragged = false
		if !st.pressTouch {
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_down", DisplayID: displayID,
				X: x, Y: y, Button: btn, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return true

	case ui.InputPointerMove:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if st.trackpadMode {
			if !st.pressActive {
				return false
			}
			dx := float64(ev.X - st.lastDragX)
			dy := float64(ev.Y - st.lastDragY)
			st.lastDragX, st.lastDragY = ev.X, ev.Y
			if !st.pressDragged && (absF(ev.X-st.pressX) > remoteDesktopPressSlop || absF(ev.Y-st.pressY) > remoteDesktopPressSlop) {
				st.pressDragged = true
			}
			if !st.pressDragged || view.W <= 0 || view.H <= 0 {
				return true
			}
			// Gentle macOS-like acceleration curve so slow moves are pixel-accurate
			// and fast flicks cross the full Retina screen in one swipe.
			speed := absF(float32(dx)) + absF(float32(dy))
			gain := 1.25
			if speed > 14 {
				gain = 1.95
			} else if speed > 6 {
				gain = 1.55
			}
			accel := gain / zoom
			st.cursorNX = remoteDesktopClamp01(st.cursorNX + (dx/float64(view.W))*accel)
			st.cursorNY = remoteDesktopClamp01(st.cursorNY + (dy/float64(view.H))*accel)
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_move", DisplayID: displayID,
				X: st.cursorNX, Y: st.cursorNY,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			a.invalidateAllWindows()
			return true
		}
		if !st.pressActive {
			if ev.Pointer == ui.PointerTouch {
				return false
			}
			now := time.Now()
			if now.Sub(st.lastHoverAt) < 16*time.Millisecond {
				return true
			}
			x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY)
			if !ok {
				return false
			}
			st.lastHoverAt = now
			st.cursorNX, st.cursorNY = x, y
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.pressTouch {
			deltaX := ev.X - st.pressX
			deltaY := ev.Y - st.pressY
			stepDX := float64(ev.X - st.lastDragX)
			stepDY := float64(ev.Y - st.lastDragY)
			st.lastDragX, st.lastDragY = ev.X, ev.Y
			isAppTouch := a.remoteDesktopIsAppMode(st) && !st.trackpadMode
			if !st.pressDragged && (absF(deltaX) > remoteDesktopPressSlop || absF(deltaY) > remoteDesktopPressSlop) {
				st.pressDragged = true
				heldLong := !ev.Time.IsZero() && !st.pressAt.IsZero() && ev.Time.Sub(st.pressAt) >= 500*time.Millisecond
				if isAppTouch && !heldLong {
					// Snug TouchTranslator fallback: single-finger swipe in App Mode scrolls
					// smoothly at touchdown origin; holding >=0.5s before dragging selects text.
					st.pressAppScroll = true
					a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
						{Kind: "scroll", DisplayID: displayID, X: st.pressNX, Y: st.pressNY, DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "began"},
						{Kind: "scroll", DisplayID: displayID, X: st.pressNX, Y: st.pressNY, DeltaX: stepDX, DeltaY: stepDY, Precise: true, ScrollPhase: "changed"},
					})
					return true
				}
				st.pressAppScroll = false
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "mouse_down", DisplayID: displayID,
					X: st.pressNX, Y: st.pressNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
			}
			if st.pressDragged {
				if st.pressAppScroll {
					if stepDX != 0 || stepDY != 0 {
						a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
							Kind: "scroll", DisplayID: displayID,
							X: st.pressNX, Y: st.pressNY,
							DeltaX: stepDX, DeltaY: stepDY,
							Precise: true, ScrollPhase: "changed",
						}})
					}
					return true
				}
				if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
					st.cursorNX, st.cursorNY = x, y
					a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
						Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
						Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
					}})
				}
			}
			return true
		}
		if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
			st.cursorNX, st.cursorNY = x, y
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return true

	case ui.InputPointerUp:
		if !controlling || !st.pressActive {
			return false
		}
		st.pressActive = false
		if st.trackpadMode {
			if st.trackpadDrag {
				st.trackpadDrag = false
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "mouse_up", DisplayID: displayID,
					X: st.cursorNX, Y: st.cursorNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
				return true
			}
			if st.pressDragged {
				st.pressDragged = false
				return true
			}
			button := "left"
			if !ev.Time.IsZero() && ev.Time.Sub(st.pressAt) >= remoteDesktopLongPress {
				button = "right"
			}
			st.lastTapAt = ev.Time
			st.lastClickAt = time.Now()
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
				{Kind: "mouse_down", DisplayID: displayID, X: st.cursorNX, Y: st.cursorNY, Button: button, Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
				{Kind: "mouse_up", DisplayID: displayID, X: st.cursorNX, Y: st.cursorNY, Button: button, Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			})
			a.invalidateAllWindows()
			return true
		}
		if !st.pressTouch {
			x, y := st.pressNX, st.pressNY
			if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
				x, y = px, py
			}
			btn := st.pressButton
			if btn == "" {
				btn = "left"
			}
			clicks := st.pressClicks
			if clicks < 1 {
				clicks = 1
			}
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: btn, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.pressDragged {
			st.pressDragged = false
			if st.pressAppScroll {
				st.pressAppScroll = false
				a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
					Kind: "scroll", DisplayID: displayID,
					X: st.pressNX, Y: st.pressNY,
					DeltaX: 0, DeltaY: 0,
					Precise: true, ScrollPhase: "ended",
				}})
				return true
			}
			x, y := st.pressNX, st.pressNY
			if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
				x, y = px, py
			}
			a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: "left", Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		button := "left"
		longThreshold := remoteDesktopLongPress
		if a.remoteDesktopIsAppMode(st) && !st.trackpadMode {
			longThreshold = 500 * time.Millisecond
		}
		if !ev.Time.IsZero() && ev.Time.Sub(st.pressAt) >= longThreshold {
			button = "right"
		}
		clicks := st.pressClicks
		if clicks < 1 || button == "right" {
			clicks = 1
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{
			{Kind: "mouse_down", DisplayID: displayID, X: st.pressNX, Y: st.pressNY, Button: button, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			{Kind: "mouse_up", DisplayID: displayID, X: st.pressNX, Y: st.pressNY, Button: button, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
		})
		return true

	case ui.InputScroll:
		if !controlling || st.target.Kind != "display" {
			if zoom > 1.01 && view.W > 0 && view.H > 0 {
				a.remoteDesktopSetViewport(zoom, st.panX+float64(ev.DX)/float64(view.W), st.panY+float64(ev.DY)/float64(view.H))
				a.invalidateAllWindows()
				return true
			}
			return false
		}
		var x, y float64
		if st.trackpadMode {
			x, y = st.cursorNX, st.cursorNY
		} else {
			var ok bool
			x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY)
			if !ok {
				return false
			}
		}
		scale := float64(10)
		if !ev.Precise {
			scale = 40
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "scroll", DisplayID: displayID, X: x, Y: y,
			DeltaX: float64(ev.DX) * scale, DeltaY: float64(ev.DY) * scale,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		return true

	case ui.InputText:
		if !controlling || st.target.Kind != "display" || ev.Text == "" {
			return false
		}
		if ev.Mods&(ui.Super|ui.Ctrl) != 0 || st.modifiers["cmd"] || st.modifiers["ctrl"] {
			return false
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: "text", DisplayID: displayID, Text: ev.Text,
		}})
		return true

	case ui.InputKeyDown, ui.InputKeyUp:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		name := remoteDesktopKeyName(ev.Key)
		if name == "" {
			return false
		}
		mods := remoteDesktopEventModifiers(st, ev.Mods)
		hasCmd := false
		for _, m := range mods {
			if m == "cmd" {
				hasCmd = true
				break
			}
		}
		if ev.Kind == ui.InputKeyDown && hasCmd && name == "v" && !st.clipboardSyncDisabled {
			a.remoteDesktopSyncClipboardToHost()
		}
		kind := "key_down"
		if ev.Kind == ui.InputKeyUp {
			kind = "key_up"
		}
		a.sendRemoteDesktopInput([]kongd.RemoteHostInputEvent{{
			Kind: kind, DisplayID: displayID, Key: name,
			Modifiers: mods,
		}})
		if ev.Kind == ui.InputKeyUp && hasCmd && (name == "c" || name == "x") && !st.clipboardSyncDisabled {
			go func() {
				time.Sleep(150 * time.Millisecond)
				a.remoteDesktopPullClipboardFromHost()
			}()
		}
		return true
	}
	return false
}

func absF(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func itoa(v uint64) string {
	return strconv.FormatUint(v, 10)
}

// ---------------------------------------------------------------------------
// UU-Aligned Lock Screen Auto-Unlock, On-Screen Unlock Modal & Security Menu
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopOpenUnlockModal(mode string) {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	if mode == "" {
		mode = "unlock"
	}
	st.unlockModalMode = mode
	st.unlockModalOpen = true
	st.unlockModalSave = true
	st.unlockPassDraft = ""
	st.unlockErr = ""
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopAutoUnlockAsync(gen uint64, client *kongd.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var res kongd.RemoteHostUnlockResult
	_, err := client.Call(ctx, "remotehost.unlock", map[string]any{}, &res)
	var status kongd.RemoteHostStatus
	_, sErr := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.autoUnlocking = false
		if sErr == nil {
			st.status = status
		}
		if err == nil && res.Unlocked {
			st.status.ScreenLocked = false
			st.unlockErr = ""
			return
		}
		// Auto-unlock failed (e.g. password changed on the Mac): prompt user
		// right over the remote screen to enter/update the Mac login password.
		if st.status.ScreenLocked && st.status.RemoteDesktopControl {
			st.unlockModalMode = "unlock"
			st.unlockModalSave = true
			st.unlockModalOpen = true
			st.unlockPassDraft = ""
			st.unlockErr = locales.Catalog.Format(a.effectiveLocale(nil), "remoteHostUnlockFailedHint", nil)
			a.syncRemoteDesktopNativeInteraction()
		}
	})
}

func (a *app) remoteDesktopSubmitUnlockModal() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockBusy || st.unlockPassDraft == "" {
		return
	}
	gen := st.gen
	client := st.client
	mode := st.unlockModalMode
	pw := st.unlockPassDraft
	save := st.unlockModalSave
	st.unlockBusy = true
	st.unlockErr = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if mode == "configure" {
			on := true
			var status kongd.RemoteHostStatus
			_, err := client.Call(ctx, "remotehost.unlock.configure", kongd.RemoteHostUnlockConfig{
				AutoUnlockEnabled: &on,
				Password:          &pw,
			}, &status)
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.unlockBusy = false
				if err != nil {
					st.unlockErr = err.Error()
					return
				}
				st.status = status
				st.unlockModalOpen = false
				st.unlockPassDraft = ""
				st.unlockErr = ""
				a.syncRemoteDesktopNativeInteraction()
			})
			return
		}
		var res kongd.RemoteHostUnlockResult
		_, err := client.Call(ctx, "remotehost.unlock", kongd.RemoteHostUnlockRequest{
			Password: pw,
			Save:     save,
		}, &res)
		var status kongd.RemoteHostStatus
		_, sErr := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockBusy = false
			if sErr == nil {
				st.status = status
			}
			if err != nil || !res.Unlocked {
				if err != nil {
					st.unlockErr = err.Error()
				} else {
					st.unlockErr = locales.Catalog.Format(a.effectiveLocale(nil), "remoteHostUnlockFailedHint", nil)
				}
				return
			}
			st.status.ScreenLocked = false
			st.unlockModalOpen = false
			st.unlockPassDraft = ""
			st.unlockErr = ""
			a.syncRemoteDesktopNativeInteraction()
		})
	}()
}

func (a *app) remoteDesktopToggleHostSecurity(cfg kongd.RemoteHostUnlockConfig) {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockBusy {
		return
	}
	gen := st.gen
	client := st.client
	st.unlockBusy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := client.Call(ctx, "remotehost.unlock.configure", cfg, &status)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockBusy = false
			if err == nil {
				st.status = status
				if cfg.ClearPassword {
					st.unlockModalOpen = false
					st.unlockPassDraft = ""
					a.syncRemoteDesktopNativeInteraction()
				}
			}
		})
	}()
}

func (a *app) remoteDesktopLockScreen() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "remotehost.lock", map[string]any{}, nil); err != nil {
			// Fallback for older servers without remotehost.lock.
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				a.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
			})
			return
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.status.ScreenLocked = true
		})
	}()
}

func (a *app) renderRDLockScreenBanner(c *ui.Context, ch rdChromePalette, tx locales.Messages, topOffset float32) {
	st := a.remoteDesktopState()
	if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
		return
	}
	if !st.status.ScreenLocked && !st.autoUnlocking {
		return
	}
	rhText := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	ui.Row(c.Key("rd-lock-banner-row")).Absolute().Top(topOffset).Left(12).Right(12).Justify(ui.Center).Children(func() {
		ui.Row(c.Key("rd-lock-banner")).Height(38).Padding(0, 12, 0, 14).Gap(10).Radius(19).AlignItems(ui.Center).
			Background(ui.RGBA(20, 23, 32, 0.90)).Border(0.5, ui.RGBA(255, 255, 255, 0.18)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.55)).Children(func() {
			rdLockIcon.standardView(c, ch.amber).Shrink(0)
			if st.autoUnlocking {
				ui.Text(c, rhText("AutoUnlockingBanner")).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
			} else {
				ui.Text(c, rhText("ScreenLockedBanner")).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				if st.status.RemoteDesktopControl {
					btn := ui.ButtonBase(c.Key("rd-banner-unlock-btn")).Height(26).Padding(0, 12).Radius(13).Center().Shrink(0).
						Background(ch.accent).Label(rhText("UnlockNow"))
					btn.Children(func() {
						ui.Text(c, rhText("UnlockNow")).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(func() {
						playTouchHapticSelection(c)
						a.remoteDesktopOpenUnlockModal("unlock")
					})
				}
			}
		})
	})
}

func (a *app) renderRDUnlockModal(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	if !st.unlockModalOpen {
		return
	}
	rhText := func(key string) string {
		return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	closeModal := func() {
		st.unlockModalOpen = false
		st.unlockPassDraft = ""
		st.unlockErr = ""
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("rd-unlock-modal"), &st.unlockModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.42)
		shadowAlpha := float32(.36)
		borderAlpha := float32(.16)
		if t.Dark {
			scrimAlpha = .62
			shadowAlpha = .58
			borderAlpha = .20
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "rd-unlock-modal", sheet, &st.unlockModalOpen, closeModal, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		isConfig := st.unlockModalMode == "configure"
		title := rhText("UnlockModalTitle")
		desc := rhText("UnlockModalDesc")
		submitLabel := rhText("UnlockNow")
		if isConfig {
			title = rhText("AutoUnlockDialogTitle")
			desc = rhText("AutoUnlockDialogDesc")
			submitLabel = rhText("AutoUnlockConfirm")
			if st.status.AutoUnlockEnabled {
				title = rhText("UnlockPasswordEdit")
				submitLabel = rhText("UnlockPasswordSave")
			}
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeModal)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, desc).FontSize(12).TextColor(p.Muted)
			})

			ui.Column(c).FillWidth().Gap(5).Shrink(0).Children(func() {
				ui.Text(c, rhText("UnlockPassword")).FontSize(12).FontWeight(500).TextColor(p.Text)
				settingsTextField(c, "rd-unlock-password-input", &st.unlockPassDraft, rhText("UnlockPassword"), rhText("UnlockPasswordPlaceholder"), 0).
					FillWidth().Password().AutoFocus().
					OnSubmit(a.remoteDesktopSubmitUnlockModal)
			})

			if !isConfig {
				remember := st.unlockModalSave
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, rhText("UnlockRemember")).Grow(1).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…")
					settingsSwitchKeyed(c.Key("rd-unlock-remember"), &remember).
						Disabled(st.unlockBusy).
						OnChange(func() {
							st.unlockModalSave = remember
							a.invalidateAllWindows()
						})
				})
			}

			if st.unlockErr != "" {
				ui.Text(c, st.unlockErr).FontSize(11.5).TextColor(ch.danger).Selectable()
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if isConfig && st.status.AutoUnlockPasswordSet {
					settingsButton(c, "rd-unlock-clear", p, rhText("UnlockPasswordClear")).
						MinHeight(btnH).
						Disabled(st.unlockBusy).
						OnClick(func() {
							off := false
							a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{
								AutoUnlockEnabled: &off,
								ClearPassword:     true,
							})
						})
				}
				ui.Spacer(c)
				settingsButton(c, "rd-unlock-cancel", p, rhText("UnlockPasswordCancel")).
					MinHeight(btnH).
					Disabled(st.unlockBusy).
					OnClick(closeModal)
				settingsPrimaryButton(c, "rd-unlock-submit", p, submitLabel).
					MinHeight(btnH).
					Disabled(st.unlockBusy || st.unlockPassDraft == "").
					OnClick(a.remoteDesktopSubmitUnlockModal)
			})
		})
	})
}
