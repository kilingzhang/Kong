package remotedesktop

import (
	"github.com/egoist/mygo/ui"
	"image"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"sync/atomic"
	"time"
)

type rdConnTargetState struct {
	sessionKey          string
	openInSettings      bool
	pickerTargetBlockID string
	pickerForPanel      bool
	embeddedRPBlockID   string
	embeddedSurfaceID   string
}

type rdDecoderSurfaceState struct {
	newSvc   func() (remoteview.Service, error)
	audioSvc *atomic.Pointer[remoteview.Service]
	// svcVisible mirrors the decoder's own visibility flag. It starts false
	// and drops every frame while hidden, so it is set explicitly.
	svcVisible        bool
	decoderConfigured bool
	hasDecodedFrame   bool
	videoBitmap       *ui.Bitmap
	jpeg              *ui.Bitmap
	preferJPEG        bool
	userViewOnly      bool
	frameW            int
	frameH            int
	streamFPS         int
	measuredFPS       int
	targetFPS         int
	transportName     string
	irohPathKind      string
}

// showPixels puts img into bmp, which repaints by itself wherever it shows.
func showPixels(bmp **ui.Bitmap, img *image.RGBA) {
	if *bmp == nil {
		*bmp = ui.NewBitmap(img)
		return
	}
	(*bmp).Update(img)
}

// rdPictureLook is what a screen shows of a stream beside the picture's own
// pixels.
type rdPictureLook struct {
	video, jpeg                  *ui.Bitmap
	surface, decoded, configured bool
	w, h                         int
	phase                        remoteDesktopPhase
	detail, transport            string
	lost, preferJPEG             bool
}

func (st *remoteDesktopState) pictureLook() rdPictureLook {
	d := &st.decoder
	return rdPictureLook{
		video: d.videoBitmap, jpeg: d.jpeg, surface: st.surface != nil, decoded: d.hasDecodedFrame, configured: d.decoderConfigured,
		w: d.frameW, h: d.frameH, phase: st.phase, detail: st.detail, transport: d.transportName, lost: st.stream == nil, preferJPEG: d.preferJPEG,
	}
}

type rdLeaseInputState struct {
	acquiringLease       bool
	lastAutoAcquireAt    time.Time
	autoRecoverAttempts  int
	lastSessionID        string
	pendingInputs        [][]kongproto.RemoteHostInputEvent
	pendingInputAt       time.Time
	pendingClipboardSync bool
	pressActive          bool
	pressButton          string
	pressClicks          int
	pressTouch           bool
	pressX               float32
	pressY               float32
	lastDragX            float32
	lastDragY            float32
	pressNX              float64
	pressNY              float64
	pressAt              time.Time
	pressDragged         bool
	lastTapAt            time.Time
	trackpadDrag         bool
	lastClickAt          time.Time
}

type rdCursorClipboardState struct {
	trackpadMode        bool
	cursorNX            float64
	cursorNY            float64
	cursorShape         string
	cursorScale         float64
	lastHoverAt         time.Time
	lastClipboard       string
	readClipboard       func() string
	writeClipboard      func(string)
	readClipboardImage  func() []byte
	writeClipboardImage func([]byte)
	pointerLock         rdWinPointerLock
	// canvas is where the picture shows, in the window's points.
	canvasPendingFocus    bool
	clipboardSyncDisabled bool
	localIME              bool
	dropHover             bool
	touch                 rdTouchGestureState
}

type rdPopoverMenusState struct {
	// Popover, overlay & sheet states (mutually exclusive menus).
	infoMenuOpen    bool
	targetMenuOpen  bool
	clipMenuOpen    bool
	cmdMenuOpen     bool
	mobileSheetOpen bool
}

type rdUnlockModalState struct {
	unlockModalOpen bool
	unlockModalMode string // "unlock" or "configure"
	unlockModalSave bool
	unlockPassDraft string
	unlockBusy      bool
	unlockErr       string
	autoUnlocking   bool
	// stayLocked is set after somebody locked the computer on purpose, here or
	// there. It then waits for the user to unlock it.
	stayLocked   bool
	showDebugHUD bool
}

const (
	rdHUDModeExpanded = "expanded"
	rdHUDModeCompact  = "compact"
	rdMiniMonitorFPS  = 24
)

type rdHUDLinkTelemetry struct {
	capDelayMs        float64
	encodeDelayMs     float64
	pacerDelayMs      float64
	halfRTTMs         float64
	assemblyDelayMs   float64
	decodeRenderMs    float64
	rawLossPct        float64
	effectiveLossPct  float64
	fecRecoveredPkts  uint64
	nackRecoveredPkts uint64
	windowPackets     uint64
	senderLossPct     float64
	fecOverheadPct    float64
	targetBitrateBps  int64
	targetFPS         int
	targetScale       float64
	congestionState   string
}

type rdViewportTelemetryState struct {
	scaleActual          bool
	zoomMode             bool
	pointerLockDesired   bool
	pointerLocked        bool
	pointerLockHintUntil time.Time
	lastCanvasW          float32
	lastCanvasH          float32
	nativeLetterLeft     float32
	nativeLetterTop      float32
	hudMode              string
	streamConnectedAt    time.Time
	frameDecoded         int64
	frameDrops           int64
	rttMs                int64
	rttUs                int64
	hasRTT               bool
	decodeMs             float64
	frameLatencyMs       float64
	bitrateBps           float64
	txBytes              uint64
	rxBytes              uint64
	shownFPS             float64
	stutters             int64
	stutterTimeline      []float64
	link                 rdHUDLinkTelemetry
}

func (v *rdViewportTelemetryState) recomputeFrameLatency() {
	if v == nil {
		return
	}
	rttUs := v.rttUs
	if rttUs <= 0 && v.rttMs > 0 {
		rttUs = v.rttMs * 1000
	}
	v.link.halfRTTMs = float64(rttUs) / 2000.0
	if v.link.decodeRenderMs <= 0 && v.decodeMs > 0 {
		v.link.decodeRenderMs = v.decodeMs
	}
	v.frameLatencyMs = v.link.capDelayMs + v.link.encodeDelayMs + v.link.pacerDelayMs +
		v.link.halfRTTMs + v.link.assemblyDelayMs + v.link.decodeRenderMs
}

func (v *rdViewportTelemetryState) effectiveFrameLatencyMs() float64 {
	if v == nil {
		return 0
	}
	if v.frameLatencyMs > 0 {
		return v.frameLatencyMs
	}
	halfRTT := v.link.halfRTTMs
	if halfRTT <= 0 {
		if v.rttUs > 0 {
			halfRTT = float64(v.rttUs) / 2000.0
		} else if v.rttMs > 0 {
			halfRTT = float64(v.rttMs) / 2.0
		}
	}
	decRnd := v.link.decodeRenderMs
	if decRnd <= 0 && v.decodeMs > 0 {
		decRnd = v.decodeMs
	}
	return v.link.capDelayMs + v.link.encodeDelayMs + v.link.pacerDelayMs +
		halfRTT + v.link.assemblyDelayMs + decRnd
}

func (v *rdViewportTelemetryState) resetTelemetry() {
	if v == nil {
		return
	}
	v.streamConnectedAt = time.Time{}
	v.frameDecoded, v.frameDrops = 0, 0
	v.rttMs, v.rttUs, v.hasRTT = 0, 0, false
	v.decodeMs = 0
	v.frameLatencyMs = 0
	v.bitrateBps = 0
	v.txBytes = 0
	v.rxBytes = 0
	v.shownFPS = 0
	v.stutters = 0
	v.stutterTimeline = nil
	v.link = rdHUDLinkTelemetry{}
}

type rdMiniMonitorState struct {
	active bool
	// fromPanel is set when it was shrunk straight from the side panel.
	fromPanel        bool
	savedViewMode    string
	savedUserView    bool
	savedAppModeHome bool
	savedFPS         int
	// The controls show while the pointer is over the window, and briefly
	// after the mini monitor opens.
	pointerInside bool
	introUntil    time.Time
	controlsShown bool
}

type rdAVVirtualDisplayState struct {
	audioEnabled       bool
	audioCaptured      bool
	hdrEnabled         bool
	chroma444Enabled   bool
	virtualDisplayOn   bool
	virtualDisplayID   uint32
	virtualDisplayW    int
	virtualDisplayH    int
	virtualBaseW       int
	virtualBaseH       int
	virtualResizeGen   uint64
	virtualResizeTimer *time.Timer
	pipArmed           bool
}

type rdAppIconsPhase uint8

const (
	rdAppIconsPending rdAppIconsPhase = iota
	rdAppIconsLoading
	rdAppIconsLoaded
)

type rdAppLibraryState struct {
	viewMode         string // "" (auto: PC/iPad->desktop, phone->app), "desktop", "app"
	appModeHome      bool   // true when showing App Library home in App Mode
	appModeUsed      bool   // true once any window was fitted in App Mode
	remoteApps       []kongproto.RemoteHostApp
	appsLoading      bool
	appSearch        string
	appTab           string // "running" | "all"
	appSelectedKey   string
	activeAppWindow  *kongproto.RemoteHostWindow
	appConfirmKind   string // "" | "close" | "quit"
	appConfirmKey    string // window ID or app key awaiting 2-tap confirm
	appIconCache     map[string]*ui.Bitmap
	appIconPending   map[string]struct{}
	appOrderLocked   bool                // locks running app/window order while App Library stays visible (Snug AppList.keepingOrder)
	appShownOrder    []string            // locked running app keys while library is open
	appShownWinOrder map[string][]uint32 // locked window IDs per running app key while library is open
	appForgetGen     uint64              // incremented on optimistic close/quit/reset to discard stale in-flight refreshes
	appRefresh       *kongrpc.Scheduled  // App Mode's refresh and verify job while it runs
	appsLoaded       bool                // true once first App Library refresh finishes (distinguishes Loading vs Empty)
	iconsPhase       rdAppIconsPhase
	miniMonitor      rdMiniMonitorState
}

type rdAppStageState struct {
	appBusyLabel         string            // non-empty while opening/placing/adjusting an app window
	appBusySubtitle      string            // optional window title shown in BusyView
	appBusyStatus        string            // localized status line in BusyView ("Opening…", "Adjusting screen…")
	appBusyIconKey       string            // app icon cache key shown in BusyView
	appNoticeTitle       string            // Snug Desk.Notice banner headline shown at top of App Library
	appNoticeDetail      string            // optional NoticeBanner detail line
	appNoticeKind        string            // "" | "error" | "quit_stalled"
	appNoticePID         int               // PID for quit_stalled Force Quit button
	appNoticeApp         string            // App name for quit_stalled Force Quit button
	activeAppZoom        int               // current ZoomBook steps (-4..8) on activeAppWindow
	activeAppZoomable    bool              // true when activeAppWindow supports Snug ZoomBook
	activeAppWidth       int               // required stepped virtual display width for activeAppWindow
	appOpGen             uint64            // monotonic counter serializing open/focus/return operations
	appVirtualEnsuring   bool              // true while auto-creating App Mode virtual display
	appStageW            float32           // exact unobstructed mobile video canvas width (excluding safe area)
	appStageH            float32           // exact unobstructed mobile video canvas height (between the strip and the bar)
	appQuittingPIDs      map[int]time.Time // tracks in-flight Quit requests for loading + Force Quit fallback
	appClosingWinIDs     map[uint32]time.Time
	appReplacePID        int
	appReplaceKnown      map[uint32]struct{}
	appReplaceUntil      time.Time
	appAllAZMode         bool // toggles A-Z Pinyin grouped list vs SpringBoard grid in All Apps
	appDefaultZoom       int  // Snug ZoomBook default auto-zoom steps (0..+4, default +2)
	appDefaultZoomSet    bool
	appRunningScroll     *ui.ScrollState
	appAllScroll         *ui.ScrollState
	pressAppScroll       bool            // true when non-native fallback touch in App Mode is scrolling
	desktopBroughtWinIDs map[uint32]bool // Snug Desk.brought: windows centered onto current display in Desktop Mode
}

// scrolls returns where the list of open apps and that of all apps stand.
func (a *rdAppStageState) scrolls() (running, all *ui.ScrollState) {
	if a.appRunningScroll == nil {
		a.appRunningScroll, a.appAllScroll = ui.NewScrollState(), ui.NewScrollState()
	}
	return a.appRunningScroll, a.appAllScroll
}

func (a *rdAppStageState) toTop() {
	running, all := a.scrolls()
	running.ScrollTo(0, 0)
	all.ScrollTo(0, 0)
}

type rdAppScreenshotState struct {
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
	pipActive          bool
	occluded           bool
	occlusionGen       uint64
	aspectSized        bool
	toolbarCustomOpen  bool
}

type rdSoftKeyboardState struct {
	quickInputLabel    string
	quickInputText     string
	lastInteraction    remoteview.InteractionState
	hasLastInteraction bool
	// Ephemeral non-blocking HUD toast (e.g. clipboard synced, 1.8s).
	toastText  string
	toastUntil time.Time
	// Mobile soft keyboard bridge.
	keyboardOpen        bool
	panX                float64
	panY                float64
	modifiers           map[string]bool
	modLocked           map[string]bool
	modLastTap          map[string]time.Time
	modHoldStart        map[string]time.Time
	modHolding          map[string]bool
	modPointerHandled   map[string]bool
	pausedAt            time.Time
	pausedForBackground bool
	windowOff           []func()
	telemetryFlags      *atomic.Uint32
}

type rdResidencyTier int

const (
	rdTierActive rdResidencyTier = iota
	rdTierPiP
	rdTierBackground
)

func (t rdResidencyTier) String() string {
	switch t {
	case rdTierPiP:
		return "pip"
	case rdTierBackground:
		return "background"
	default:
		return "active"
	}
}

type rdParkMode uint8

const (
	rdParkNone rdParkMode = iota
	rdParkUser
	rdParkOSBackground
	rdParkEmbeddedHidden
	rdParkPoolSwitch
)

type rdResidencyState struct {
	tier               rdResidencyTier
	appliedTier        rdResidencyTier
	appliedFPS         int
	appliedBps         int
	appliedScale       float64
	tierApplied        bool
	parkedInBackground bool
	parkMode           rdParkMode
	occluded           bool
	closeToastShown    bool
	reconnecting       bool
	reconnectAttempt   int
	reconnectSeq       uint64
	reconnectNextAt    time.Time
	reconnectWake      chan struct{}
	attachedAt         time.Time // when the stream began that is shown now
	lastDisconnectErr  string
}

// ResidentSessionSummary describes one live or reconnecting Remote Desktop
// session held in Controller's multi-host pool for Sidebar and Tray UI.
type ResidentSessionSummary struct {
	Key              string
	HostID           string
	RecordID         string
	Label            string
	Phase            string // "live" | "reconnecting" | "connecting"
	Tier             string // "active" | "pip" | "background"
	Controlling      bool
	ReconnectAttempt int
	Active           bool
	PiP              bool
}
