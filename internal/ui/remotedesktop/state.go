package remotedesktop

import (
	"github.com/egoist/mygo/ui"
	"image"
	"kong/internal/kongproto"
	"kong/internal/remoteview"
	"sync/atomic"
	"time"
)

type rdConnTargetState struct {
	openInSettings      bool
	pickerTargetBlockID string
	embeddedRPBlockID   string
	embeddedSurfaceID   string
	barScroll           ui.ScrollState
	tlsFingerprint      string
	pairingBusy         bool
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

type rdLeaseInputState struct {
	acquiringLease       bool
	lastAutoAcquireAt    time.Time
	lastAutoRecoverAt    time.Time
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
	trackpadMode          bool
	cursorNX              float64
	cursorNY              float64
	cursorShape           string
	cursorScale           float64
	lastHoverAt           time.Time
	lastClipboard         string
	readClipboard         func() string
	writeClipboard        func(string)
	readClipboardImage    func() []byte
	writeClipboardImage   func([]byte)
	imeClient             ui.TextInputClient
	pointerLock           rdWinPointerLock
	canvasHandle          ui.Handle
	canvasPendingFocus    bool
	clipboardSyncDisabled bool
	localIME              bool
	dropHover             bool
}

type rdPopoverMenusState struct {
	// Popover, overlay & sheet states (mutually exclusive menus).
	infoMenuOpen          bool
	targetMenuOpen        bool
	clipMenuOpen          bool
	cmdMenuOpen           bool
	mobileSheetOpen       bool
	mobileToolbarExpanded bool
}

type rdUnlockModalState struct {
	unlockModalOpen bool
	unlockModalMode string // "unlock" or "configure"
	unlockModalSave bool
	unlockPassDraft string
	unlockBusy      bool
	unlockErr       string
	autoUnlocking   bool
	showDebugHUD    bool
	fnKeysOpen      bool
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
	frameDecoded         int64
	frameDrops           int64
	rttMs                int64
	rttUs                int64
	hasRTT               bool
	decodeMs             float64
	bitrateBps           float64
	shownFPS             float64
	stutters             int64
	stutterTimeline      []float64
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

type rdAppLibraryState struct {
	viewMode          string // "" (auto: PC/iPad->desktop, phone->app), "desktop", "app"
	appModeHome       bool   // true when showing App Library home in App Mode
	appModeUsed       bool   // true once any window was fitted in App Mode
	remoteApps        []kongproto.RemoteHostApp
	appsLoading       bool
	appSearch         string
	appTab            string // "running" | "all"
	appSelectedKey    string
	activeAppWindow   *kongproto.RemoteHostWindow
	appConfirmKind    string // "" | "close" | "quit"
	appConfirmKey     string // window ID or app key awaiting 2-tap confirm
	appIconCache      map[string]*ui.Bitmap
	appOrderLocked    bool                // locks running app/window order while App Library stays visible (Snug AppList.keepingOrder)
	appShownOrder     []string            // locked running app keys while library is open
	appShownWinOrder  map[string][]uint32 // locked window IDs per running app key while library is open
	appForgetGen      uint64              // incremented on optimistic close/quit/reset to discard stale in-flight refreshes
	appRefreshRunning bool                // true while App Mode background refresh/verify loop is active
	appsLoaded        bool                // true once first App Library refresh finishes (distinguishes Loading vs Empty)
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
	appStageH            float32           // exact unobstructed mobile video canvas height (excluding safe area & Home Bar)
	appQuittingPIDs      map[int]time.Time // tracks in-flight Quit requests for loading + Force Quit fallback
	appClosingWinIDs     map[uint32]time.Time
	appReplacePID        int
	appReplaceKnown      map[uint32]struct{}
	appReplaceUntil      time.Time
	appAllAZMode         bool // toggles A-Z Pinyin grouped list vs SpringBoard grid in All Apps
	appDefaultZoom       int  // Snug ZoomBook default auto-zoom steps (0..+4, default +2)
	appDefaultZoomSet    bool
	appRunningScroll     ui.ScrollState
	appAllScroll         ui.ScrollState
	pressAppScroll       bool // true when non-native fallback touch in App Mode is scrolling
	homeBarSwipeActive   bool
	homeBarSwipeStartY   float32
	desktopBroughtWinIDs map[uint32]bool // Snug Desk.brought: windows centered onto current display in Desktop Mode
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
	appShotDragHandle  rdCropHandle
	appShotDragStart   rdCropRect
	appShotDragOriginX float32
	appShotDragOriginY float32
	appShotShownRect   rdCropRect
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
	kbInput             string
	kbHandle            ui.Handle
	kbFocusBind         bool
	kbPendingFocus      bool
	panX                float64
	panY                float64
	modifiers           map[string]bool
	modLocked           map[string]bool
	modLastTap          map[string]time.Time
	modHoldStart        map[string]time.Time
	modHolding          map[string]bool
	pausedAt            time.Time
	pausedForBackground bool
	windowOff           []func()
	telemetryFlags      *atomic.Uint32
}
