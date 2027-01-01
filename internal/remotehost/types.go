package remotehost

type Permission string

const (
	PermissionScreenRecording Permission = "screen_recording"
	PermissionAccessibility   Permission = "accessibility"
)

type PermissionState string

const (
	PermissionGranted     PermissionState = "granted"
	PermissionDenied      PermissionState = "denied"
	PermissionUnknown     PermissionState = "unknown"
	PermissionUnsupported PermissionState = "unsupported"
)

type Info struct {
	Platform        string
	BundleID        string
	BundlePath      string
	Version         string
	TeamID          string
	CDHash          string
	ProcessID       int
	StartedAtUnix   int64
	HardenedTrusted bool
}

type Display struct {
	ID     uint32
	Width  int
	Height int
	Scale  float64
	X      float64
	Y      float64
	IsMain bool
	Name   string
}

type Window struct {
	ID         uint32
	PID        int
	AppName    string
	BundleID   string
	Title      string
	Width      int
	Height     int
	X          float64
	Y          float64
	IsOnScreen bool
	Minimized  bool
	Asking     bool
}

type CaptureMode string

const (
	CaptureSnapshot CaptureMode = "snapshot"
	CaptureLive     CaptureMode = "live"
)

type Codec string

const (
	CodecJPEG Codec = "jpeg"
	CodecH264 Codec = "h264"
	CodecHEVC Codec = "hevc"
	CodecAAC  Codec = "aac"
)

type CaptureTarget struct {
	Kind      string
	DisplayID uint32
	WindowID  uint32
	PID       int
}

type CaptureOptions struct {
	Target       CaptureTarget
	Mode         CaptureMode
	Codec        Codec
	MaxWidth     int
	MaxHeight    int
	FPS          int
	Quality      float64
	ShowCursor   bool
	ExcludeKong  bool
	Preset       string
	CaptureAudio bool
	HDR          bool
	Chroma444    bool
}

// StreamLimits is what an encoder may use (see kongproto.RemoteHostStreamLimits).
type StreamLimits struct {
	BitrateBps int
	MaxFPS     int
	Scale      float64
	RoadFPS    int
	RoadScale  float64
}

type Frame struct {
	Data           []byte
	Codec          Codec
	Keyframe       bool
	Width          int
	Height         int
	PTSMicros      int64
	AVCC           []byte
	CaptureDelayUs int64
	EncodeDelayUs  int64
}

type PrivacyState struct {
	Mode           string
	HostMuted      bool
	SupportedModes []string
}

// SecurityState reports whether the interactive desktop is currently usable
// for capture and synthetic input.
type SecurityState struct {
	// ScreenLocked is true when the login session is off-console, still
	// logging in, or locked.
	ScreenLocked bool
	// SecureInput is true while macOS secure event input is enabled, which
	// happens while a password field is focused.
	SecureInput bool
	// PasswordFor is the program that takes a password typed now, by its path.
	// It is empty when none does, or when that is not known.
	PasswordFor string
	// PasswordOpen is true while the program that took a password last still
	// shows a window. It lets go of the keyboard while it checks one.
	PasswordOpen bool
}

type ClipboardSnapshot struct {
	ChangeCount int64
	Changed     bool
	Text        string
	ImagePNG    []byte
}

type CursorState struct {
	Shape   string
	X       float64
	Y       float64
	Visible bool
}

// TextField is the text field with the focus. X and Y are the place of its next
// letter as a part of the display, known only with HasSpot.
type TextField struct {
	Editable bool
	HasSpot  bool
	X        float64
	Y        float64
}

// FileDrop tells what became of files dropped on a place of the screen. App is
// the app there, empty for the bare desktop, and Taken says that it took them.
type FileDrop struct {
	App   string
	Taken bool
}

type DisplayMode struct {
	Width       int
	Height      int
	RefreshRate float64
	HiDPI       bool
	Current     bool
}

type InputEvent struct {
	Kind        string
	DisplayID   uint32
	X           float64
	Y           float64
	Button      string
	Clicks      int
	DeltaX      float64
	DeltaY      float64
	Key         string
	Modifiers   []string
	Text        string
	HasKeyCode  bool
	KeyCode     int
	Precise     bool
	ScrollPhase string
	Seq         uint64
	Repeat      bool
}

type AppEntry struct {
	Name      string
	BundleID  string
	Path      string
	Running   bool
	PID       int
	SearchKey string
	IconPNG   []byte
}

type WindowPlacement struct {
	WindowID         uint32
	PID              int
	ActualWidth      int
	ActualHeight     int
	AreaWidth        int
	AreaHeight       int
	Fitted           bool
	MinWidthExceeded bool
	ZoomSteps        int
	Zoomable         bool
}

// CaptureDiagnostics counts where frames were lost between ScreenCaptureKit
// and the helper's output. Values are cumulative since the helper started, so
// the server logs per-interval deltas. The field order is the Swift struct's
// declaration order, which the bridge encodes positionally.
type CaptureDiagnostics struct {
	// SCKFrames counts complete frames ScreenCaptureKit delivered.
	SCKFrames int64
	// SCKStatic counts frames skipped because no pixels changed.
	SCKStatic int64
	// SCKIncomplete counts frames whose status was not complete.
	SCKIncomplete int64
	// SCKDropped counts frames this encoder loop could not consume in time.
	SCKDropped int64
	// SCKReconfigs counts live stream configuration updates.
	SCKReconfigs int64
	// SCKErrors counts stream failures reported by ScreenCaptureKit.
	SCKErrors int64
	// EncSubmitted counts frames submitted to VideoToolbox.
	EncSubmitted int64
	// EncOutputs counts frames VideoToolbox emitted.
	EncOutputs int64
	// VTDropped counts frames VideoToolbox dropped under load.
	VTDropped int64
	// PreIDRDropped counts encoded frames discarded while awaiting a keyframe.
	PreIDRDropped int64
	// YieldDropped counts encoded frames discarded by a full output buffer.
	YieldDropped int64
	// EncRebuilds counts encoder recreations after a resolution change.
	EncRebuilds int64
	// GateWaitUsLast and GateWaitUsMax are the last and worst waits for a free
	// VideoToolbox pipeline slot.
	GateWaitUsLast int64
	GateWaitUsMax  int64
	// SampleGapUsLast and SampleGapUsMax are the last and worst gaps between
	// two frames reaching the encoder loop.
	SampleGapUsLast int64
	SampleGapUsMax  int64

	Hardware              bool
	LowLatencyRateControl bool
	Codec                 string
	LastError             string
}

// InputDiagnostics aggregates synthetic input latency per stage. A slow click
// can then be attributed to the lock, display wake, focus lookup, window hit
// test, or the CGEvent post itself.
type InputDiagnostics struct {
	Batches  int64
	Events   int64
	Rejected int64

	LockUsMax  int64
	WakeUsMax  int64
	FocusUsMax int64
	HitUsMax   int64
	PostUsMax  int64
	TotalUsMax int64

	LastRejectReason string
}

// HostDiagnostics reports host conditions that explain a slow capture or
// input path.
type HostDiagnostics struct {
	// ThermalState is ProcessInfo.ThermalState: 0 nominal, 1 fair, 2 serious,
	// 3 critical.
	ThermalState int
	LowPowerMode bool
	// SwapUsedBytes, CompressorBytes and FreeBytes describe memory pressure.
	// A machine that is swapping stalls capture and input in the kernel.
	SwapUsedBytes   int64
	CompressorBytes int64
	FreeBytes       int64
	// Load1, Load5 and Load15 are the kernel run-queue averages.
	Load1  float64
	Load5  float64
	Load15 float64
}

// Diagnostics is one snapshot of the native capture, input and host counters.
type Diagnostics struct {
	Capture CaptureDiagnostics
	Input   InputDiagnostics
	Host    HostDiagnostics
}
