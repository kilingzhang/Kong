package winhost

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

// EncoderState tells what makes the pictures of a capture.
type EncoderState struct {
	Codec    Codec
	Hardware bool
	Pictures int64
	// Refused is why an NVIDIA card's own encoder was not taken. The pictures
	// come from the one that Windows offers then, and are larger.
	Refused string
}

// InputCount tells how much input Windows did not take so far.
type InputCount struct {
	Refused int64
	// Why is the reason of the last time.
	Why string
}

// ReachState tells about Kong's helper (internal/remotehost/reach).
type ReachState struct {
	// Ready is true when the helper answers.
	Ready bool
	// Needed is true while the screen shows a lock screen or Windows' question
	// about administrator rights, where nothing but the helper gets, and just
	// after a window of an administrator's program took no input.
	Needed bool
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

type SecurityState struct {
	ScreenLocked bool
	SecureInput  bool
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
