package kongproto

import (
	"strconv"
	"time"
)

// RemoteHostProtocol is the media-plane WebSocket subprotocol used by
// /api/host/stream. The control plane keeps kong.control.v1.
const RemoteHostProtocol = "kong.remotehost.v1"

// AppleShareRelayPath carries an Apple Screen Sharing session through Kong on
// the viewed Mac to that Mac's own Screen Sharing.
const AppleShareRelayPath = "/api/appleshare/relay"

// Capability features advertised in the control welcome message.
const (
	FeatureRemoteHostV1            = "remotehost_v1"
	FeatureRemoteHostPermissionsV1 = "remotehost_permissions_v1"
	FeatureRemoteHostStreamV1      = "remotehost_stream_v1"
	FeatureRemoteHostInputV1       = "remotehost_input_v1"
	FeatureRemoteHostHEVCV1        = "remotehost_hevc_v1"
	FeatureRemoteHostIrohRTPV1     = "remotehost_iroh_rtp_v1"
)

// RemoteHost-specific error codes (spec §11).
const (
	ErrCodePermissionRequired     = "permission_required"
	ErrCodePermissionDenied       = "permission_denied"
	ErrCodePermissionNeedsRestart = "permission_needs_restart"
	ErrCodeLocalActionRequired    = "local_action_required"
	ErrCodeScreenLocked           = "screen_locked"
	ErrCodeSecureInputActive      = "secure_input_active"
	ErrCodeSessionLimit           = "session_limit"
	ErrCodeRemoteDisabled         = "remote_disabled"
	ErrCodeIndicatorUnavailable   = "indicator_unavailable"
	ErrCodeInvalidTicket          = "invalid_ticket"
	ErrCodeSessionExpired         = "session_expired"
	ErrCodeTargetReadOnly         = "target_read_only"
	ErrCodeControlLeaseRequired   = "control_lease_required"
	ErrCodeControlLeaseConflict   = "control_lease_conflict"
	ErrCodeTargetNotFound         = "target_not_found"
	ErrCodePasswordWrong          = "password_wrong"
	ErrCodeRemoteHostUnsupported  = "unsupported"
)

// remoteHostErrorStatus maps a remoteHost error code to its HTTP/RPC status.
func RemoteHostErrorStatus(code string) int {
	switch code {
	case ErrCodePermissionRequired, ErrCodePermissionDenied, ErrCodeLocalActionRequired,
		ErrCodeRemoteDisabled, ErrCodeNotInDevices, ErrCodeInvalidTicket,
		ErrCodeControlLeaseRequired, ErrCodePasswordWrong:
		return 403
	case ErrCodePermissionNeedsRestart, ErrCodeScreenLocked, ErrCodeSecureInputActive,
		ErrCodeIndicatorUnavailable, ErrCodeTargetReadOnly, ErrCodeControlLeaseConflict:
		return 409
	case ErrCodeSessionLimit:
		return 429
	case ErrCodeSessionExpired:
		return 410
	case ErrCodeTargetNotFound:
		return 404
	case ErrCodeRemoteHostUnsupported:
		return 501
	default:
		return 400
	}
}

// RemoteHostAPIError builds an *APIError for a remoteHost error code.
func RemoteHostAPIError(code, message string) *APIError {
	return NewAPIError(code, RemoteHostErrorStatus(code), message)
}

// RemoteHostPermission identifies a macOS host-level privacy permission.
type RemoteHostPermission string

const (
	RemoteHostPermissionScreenRecording RemoteHostPermission = "screen_recording"
	RemoteHostPermissionAccessibility   RemoteHostPermission = "accessibility"
)

// RemoteHostPermissionState is a passively observed permission state. NotDetermined
// from permissionflow is reported as denied: macOS never tells Kong which of the
// two it is for the remote host, and both mean "not usable yet".
type RemoteHostPermissionState string

const (
	RemoteHostPermissionGranted     RemoteHostPermissionState = "granted"
	RemoteHostPermissionDenied      RemoteHostPermissionState = "denied"
	RemoteHostPermissionUnknown     RemoteHostPermissionState = "unknown"
	RemoteHostPermissionUnsupported RemoteHostPermissionState = "unsupported"
)

// RemoteHostInfo describes the helper process that owns the remote host service.
type RemoteHostInfo struct {
	Platform        string `json:"platform"`
	BundleID        string `json:"bundle_id"`
	BundlePath      string `json:"bundle_path"`
	Version         string `json:"version"`
	TeamID          string `json:"team_id"`
	CDHash          string `json:"cdhash"`
	ProcessID       int    `json:"process_id"`
	StartedAtUnix   int64  `json:"started_at_unix"`
	HardenedTrusted bool   `json:"hardened_trusted,omitempty"`
}

// RemoteHostCaptureDiagnostics counts where frames were lost between
// ScreenCaptureKit and the encoder's output. Values are cumulative since the
// helper started.
type RemoteHostCaptureDiagnostics struct {
	SCKFrames             int64  `json:"sck_frames"`
	SCKStatic             int64  `json:"sck_static"`
	SCKIncomplete         int64  `json:"sck_incomplete"`
	SCKDropped            int64  `json:"sck_dropped"`
	SCKReconfigs          int64  `json:"sck_reconfigs"`
	SCKErrors             int64  `json:"sck_errors"`
	EncSubmitted          int64  `json:"enc_submitted"`
	EncOutputs            int64  `json:"enc_outputs"`
	VTDropped             int64  `json:"vt_dropped"`
	PreIDRDropped         int64  `json:"pre_idr_dropped"`
	YieldDropped          int64  `json:"yield_dropped"`
	EncRebuilds           int64  `json:"enc_rebuilds"`
	GateWaitUsLast        int64  `json:"gate_wait_us_last"`
	GateWaitUsMax         int64  `json:"gate_wait_us_max"`
	SampleGapUsLast       int64  `json:"sample_gap_us_last"`
	SampleGapUsMax        int64  `json:"sample_gap_us_max"`
	Hardware              bool   `json:"hardware"`
	LowLatencyRateControl bool   `json:"low_latency_rate_control"`
	Codec                 string `json:"codec"`
	LastError             string `json:"last_error,omitempty"`
}

// RemoteHostInputDiagnostics aggregates synthetic input latency per stage.
type RemoteHostInputDiagnostics struct {
	Batches  int64 `json:"batches"`
	Events   int64 `json:"events"`
	Rejected int64 `json:"rejected"`

	LockUsMax  int64 `json:"lock_us_max"`
	WakeUsMax  int64 `json:"wake_us_max"`
	FocusUsMax int64 `json:"focus_us_max"`
	HitUsMax   int64 `json:"hit_us_max"`
	PostUsMax  int64 `json:"post_us_max"`
	TotalUsMax int64 `json:"total_us_max"`

	LastRejectReason string `json:"last_reject_reason,omitempty"`
}

// RemoteHostHostDiagnostics reports host conditions behind a slow capture or
// input path.
type RemoteHostHostDiagnostics struct {
	ThermalState    int     `json:"thermal_state"`
	LowPowerMode    bool    `json:"low_power_mode"`
	SwapUsedBytes   int64   `json:"swap_used_bytes"`
	CompressorBytes int64   `json:"compressor_bytes"`
	FreeBytes       int64   `json:"free_bytes"`
	Load1           float64 `json:"load1"`
	Load5           float64 `json:"load5"`
	Load15          float64 `json:"load15"`
}

// RemoteHostDiagnostics is one snapshot of the native helper's counters.
type RemoteHostDiagnostics struct {
	Capture RemoteHostCaptureDiagnostics `json:"capture"`
	Input   RemoteHostInputDiagnostics   `json:"input"`
	Host    RemoteHostHostDiagnostics    `json:"host"`
}

// RemoteHostDisplay is one shareable display.
type RemoteHostDisplay struct {
	ID     uint32  `json:"id"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	IsMain bool    `json:"is_main"`
	Name   string  `json:"name"`
}

// RemoteHostWindow is one shareable on-screen or off-Space window.
type RemoteHostWindow struct {
	ID         uint32  `json:"id"`
	PID        int     `json:"pid"`
	AppName    string  `json:"app_name"`
	BundleID   string  `json:"bundle_id"`
	Title      string  `json:"title"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	IsOnScreen bool    `json:"is_on_screen"`
	Minimized  bool    `json:"minimized,omitempty"`
	Asking     bool    `json:"asking,omitempty"`
}

// RemoteHostApp is one running or installed macOS application exposed to the
// remote desktop App Library (App Mode).
type RemoteHostApp struct {
	Name      string `json:"name"`
	BundleID  string `json:"bundle_id"`
	Path      string `json:"path"`
	Running   bool   `json:"running"`
	PID       int    `json:"pid,omitempty"`
	SearchKey string `json:"search_key,omitempty"`
	IconPNG   []byte `json:"icon_png,omitempty"`
}

// RemoteHostWindowPlacement describes the measured window geometry after focusing
// or fitting a window onto a remote display in App Mode.
type RemoteHostWindowPlacement struct {
	WindowID         uint32 `json:"window_id"`
	PID              int    `json:"pid"`
	ActualWidth      int    `json:"actual_width"`
	ActualHeight     int    `json:"actual_height"`
	AreaWidth        int    `json:"area_width,omitempty"`
	AreaHeight       int    `json:"area_height,omitempty"`
	Fitted           bool   `json:"fitted"`
	MinWidthExceeded bool   `json:"min_width_exceeded,omitempty"`
	ZoomSteps        int    `json:"zoom_steps,omitempty"`
	Zoomable         bool   `json:"zoomable,omitempty"`
}

// RemoteHostCaptureMode is snapshot or live.
type RemoteHostCaptureMode string

const (
	RemoteHostCaptureSnapshot RemoteHostCaptureMode = "snapshot"
	RemoteHostCaptureLive     RemoteHostCaptureMode = "live"
)

// RemoteHostCodec is the wire codec of a capture.
type RemoteHostCodec string

const (
	RemoteHostCodecJPEG RemoteHostCodec = "jpeg"
	RemoteHostCodecH264 RemoteHostCodec = "h264"
	RemoteHostCodecHEVC RemoteHostCodec = "hevc"
	RemoteHostCodecAAC  RemoteHostCodec = "aac"
)

// IsVideo reports whether c is a hardware-accelerated inter-frame video codec.
func (c RemoteHostCodec) IsVideo() bool {
	return c == RemoteHostCodecH264 || c == RemoteHostCodecHEVC
}

// IsAudio reports whether c is an encoded audio frame.
func (c RemoteHostCodec) IsAudio() bool {
	return c == RemoteHostCodecAAC
}

// RemoteHostTarget names what a capture session mirrors.
type RemoteHostTarget struct {
	Kind      string `json:"kind"` // "display" | "window"
	DisplayID uint32 `json:"display_id,omitempty"`
	WindowID  uint32 `json:"window_id,omitempty"`
	PID       int    `json:"pid,omitempty"`
}

// Key returns a stable, comparable identity for resource sharing.
func (t RemoteHostTarget) Key() string {
	return t.Kind + ":" + strconv.FormatUint(uint64(t.DisplayID), 10) + ":" +
		strconv.FormatUint(uint64(t.WindowID), 10) + ":" + strconv.Itoa(t.PID)
}

// RemoteHostCaptureOptions is the effective capture configuration after clamping.
type RemoteHostCaptureOptions struct {
	// Target is what to show. A display without an ID is the main one.
	Target       RemoteHostTarget      `json:"target"`
	Mode         RemoteHostCaptureMode `json:"mode,omitempty"`
	Codec        RemoteHostCodec       `json:"codec,omitempty"`
	MaxWidth     int                   `json:"max_width,omitempty"`
	MaxHeight    int                   `json:"max_height,omitempty"`
	FPS          int                   `json:"fps,omitempty"`
	Quality      float64               `json:"quality,omitempty"`
	ShowCursor   bool                  `json:"show_cursor,omitempty"`
	ExcludeKong  bool                  `json:"exclude_kong,omitempty"`
	Preset       string                `json:"preset,omitempty"`
	CaptureAudio bool                  `json:"capture_audio,omitempty"`
	HDR          bool                  `json:"hdr,omitempty"`
	Chroma444    bool                  `json:"chroma_444,omitempty"`
	// Replaces is the session this one takes the place of. The host stops it
	// once the new one has begun.
	Replaces string `json:"replaces,omitempty"`
}

// RemoteHostPipelineTiming breaks down end-to-end RemoteView glass-to-glass
// latency into 6 measurable stages (in microseconds) for HUD diagnostics.
type RemoteHostPipelineTiming struct {
	CaptureDelayUs  int64 `json:"capture_delay_us,omitempty"`
	EncodeDelayUs   int64 `json:"encode_delay_us,omitempty"`
	PacerDelayUs    int64 `json:"pacer_delay_us,omitempty"`
	AssemblyDelayUs int64 `json:"assembly_delay_us,omitempty"`
	DecodeDelayUs   int64 `json:"decode_delay_us,omitempty"`
	RenderDelayUs   int64 `json:"render_delay_us,omitempty"`
}

// RemoteHostFrame is one encoded frame produced by the native backend.
type RemoteHostFrame struct {
	Data      []byte
	Codec     RemoteHostCodec
	Keyframe  bool
	Width     int
	Height    int
	PTSMicros int64
	AVCC      []byte
	Timing    RemoteHostPipelineTiming
}

// RemoteHostClipboardSnapshot reports the host pasteboard text or PNG image when
// its change counter advances beyond the caller's last observed count.
type RemoteHostClipboardSnapshot struct {
	ChangeCount int64
	Changed     bool
	Text        string
	ImagePNG    []byte
}

// RemoteHostCursorState describes the host cursor shape and normalized position.
type RemoteHostCursorState struct {
	Shape   string  `json:"shape"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Visible bool    `json:"visible"`
}

// RemoteHostDisplayMode describes one selectable logical display mode on the host.
type RemoteHostDisplayMode struct {
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	RefreshRate float64 `json:"refresh_rate"`
	HiDPI       bool    `json:"hidpi"`
	Current     bool    `json:"current"`
}

// RemoteHostInputEvent is one synthetic input action.
type RemoteHostInputEvent struct {
	Kind        string   `json:"kind"` // mouse_move, mouse_down, mouse_up, scroll, key_down, key_up, text
	DisplayID   uint32   `json:"display_id,omitempty"`
	X           float64  `json:"x,omitempty"` // 0..1 normalized
	Y           float64  `json:"y,omitempty"`
	Button      string   `json:"button,omitempty"` // left, right, middle
	Clicks      int      `json:"clicks,omitempty"`
	DeltaX      float64  `json:"delta_x,omitempty"`
	DeltaY      float64  `json:"delta_y,omitempty"`
	Key         string   `json:"key,omitempty"`
	Modifiers   []string `json:"modifiers,omitempty"` // cmd, ctrl, alt, shift, fn
	Text        string   `json:"text,omitempty"`
	HasKeyCode  bool     `json:"has_key_code,omitempty"`
	KeyCode     int      `json:"key_code,omitempty"`     // raw macOS CGKeyCode (0..255)
	Precise     bool     `json:"precise,omitempty"`      // continuous trackpad/pixel scroll vs discrete wheel
	ScrollPhase string   `json:"scroll_phase,omitempty"` // began, changed, ended, cancelled, momentum
	Seq         uint64   `json:"seq,omitempty"`
	Repeat      bool     `json:"repeat,omitempty"`
}

// RemoteHostSessionSummary is a capture session as listed by remotehost.capture.list.
type RemoteHostSessionSummary struct {
	ID           string                `json:"id"`
	Mode         RemoteHostCaptureMode `json:"mode"`
	Target       RemoteHostTarget      `json:"target"`
	Owner        string                `json:"owner"`
	Viewers      int                   `json:"viewers"`
	Codec        RemoteHostCodec       `json:"codec"`
	Width        int                   `json:"width"`
	Height       int                   `json:"height"`
	FPS          int                   `json:"fps"`
	StartedAt    time.Time             `json:"started_at"`
	LastActivity time.Time             `json:"last_activity"`
}

// RemoteHostSettings is the local remoteHost policy stored in remotehost.json.
type RemoteHostSettings struct {
	AllowLocalScreenView bool                            `json:"allow_local_screen_view"`
	AutoUnlockEnabled    bool                            `json:"auto_unlock_enabled,omitempty"`
	AutoLockOnDisconnect bool                            `json:"auto_lock_on_disconnect,omitempty"`
	KeepAwake            bool                            `json:"keep_awake,omitempty"`
	PrivacyAutoMode      RemoteHostPrivacyMode           `json:"privacy_auto_mode,omitempty"`
	MuteHostOnRemote     bool                            `json:"mute_host_on_remote,omitempty"`
	PortForwardAllowLAN  bool                            `json:"port_forward_allow_lan,omitempty"`
	MaxSessionMinutes    int                             `json:"max_session_minutes"`
	AuditRetentionDays   int                             `json:"audit_retention_days"`
	PromptedIdentities   map[string]RemoteHostPromptInfo `json:"prompted_identities,omitempty"`
}

// RemoteHostUnlockConfig is the request payload for remotehost.unlock.configure.
type RemoteHostUnlockConfig struct {
	AutoUnlockEnabled    *bool   `json:"auto_unlock_enabled,omitempty"`
	AutoLockOnDisconnect *bool   `json:"auto_lock_on_disconnect,omitempty"`
	KeepAwake            *bool   `json:"keep_awake,omitempty"`
	Password             *string `json:"password,omitempty"`
	ClearPassword        bool    `json:"clear_password,omitempty"`
}

// RemoteHostUnlockRequest is the optional payload for remotehost.unlock.
// When Password is provided by a paired controller (or local UI), it unlocks
// immediately and, if Save is true, stores the password in the Mac's Keychain
// and enables AutoUnlockEnabled.
type RemoteHostUnlockRequest struct {
	Password string `json:"password,omitempty"`
	Save     bool   `json:"save,omitempty"`
	// Cover hides the computer's own screen before it opens, for a viewer who
	// is not at it.
	Cover bool `json:"cover,omitempty"`
}

// Why an unlock attempt left the host locked, sent in
// RemoteHostUnlockResult.Detail. Any other Detail is the host's own error text.
const (
	RemoteHostUnlockNoPassword  = "no_password"
	RemoteHostUnlockRejected    = "rejected"
	RemoteHostUnlockStillLocked = "still_locked"
)

// RemoteHostUnlockResult reports the outcome of an automatic or explicit unlock attempt.
type RemoteHostUnlockResult struct {
	Unlocked bool   `json:"unlocked"`
	Method   string `json:"method,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// RemoteHostPromptInfo records that this signed identity was already asked for a
// permission. It never proves the prompt was shown or granted.
type RemoteHostPromptInfo struct {
	ScreenRecording bool      `json:"screen_recording,omitempty"`
	Accessibility   bool      `json:"accessibility,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// RemoteHostAuditRecord is one line of remotehost-audit.jsonl. It never carries pixel
// data, input text, clipboard content, credentials, tickets or stream URLs.
type RemoteHostAuditRecord struct {
	TS            string `json:"ts"`
	Event         string `json:"event"`
	PrincipalKind string `json:"principal_kind"`
	DeviceKey     string `json:"device_key,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	Target        string `json:"target,omitempty"`
	Result        string `json:"result"`
	Detail        string `json:"detail,omitempty"`
}

// RemoteHostFrameHeader is the JSON header of one binary media frame.
type RemoteHostFrameHeader struct {
	SessionID  string  `json:"session_id"`
	FrameID    uint64  `json:"frame_id"`
	ChunkIndex int     `json:"chunk_index"`
	ChunkCount int     `json:"chunk_count"`
	PTSMicros  int64   `json:"pts_us"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	Scale      float64 `json:"scale,omitempty"`
}

// RemoteHostStatus is the state document from spec §9.1. It lives with the shared
// wire types because the mobile client reads it without linking the macOS
// host implementation.
//
//archlint:allow ARCH-STATE flat JSON-RPC remote host status wire payload
type RemoteHostStatus struct {
	Available             bool                      `json:"available"`
	Platform              string                    `json:"platform"`
	ServerBundleID        string                    `json:"server_bundle_id,omitempty"`
	ServerPath            string                    `json:"server_path,omitempty"`
	ServerPID             int                       `json:"server_pid,omitempty"`
	ServerUI              bool                      `json:"server_ui"`
	IndicatorReady        bool                      `json:"indicator_ready"`
	TeamID                string                    `json:"team_id,omitempty"`
	CDHash                string                    `json:"cdhash,omitempty"`
	SignatureMode         string                    `json:"signature_mode,omitempty"`
	Detail                string                    `json:"detail,omitempty"`
	ScreenRecording       RemoteHostPermissionState `json:"screen_recording"`
	Accessibility         RemoteHostPermissionState `json:"accessibility"`
	ScreenCaptureReady    bool                      `json:"screen_capture_ready"`
	AccessibilityReady    bool                      `json:"accessibility_ready"`
	NeedsRestart          bool                      `json:"needs_restart"`
	GuideAvailable        bool                      `json:"guide_available"`
	SecureInput           bool                      `json:"secure_input"`
	ScreenLocked          bool                      `json:"screen_locked"`
	AutoUnlockEnabled     bool                      `json:"auto_unlock_enabled"`
	AutoUnlockPasswordSet bool                      `json:"auto_unlock_password_set"`
	AutoLockOnDisconnect  bool                      `json:"auto_lock_on_disconnect"`
	KeepAwake             bool                      `json:"keep_awake"`
	PreLoginInstalled     bool                      `json:"prelogin_installed"`
	ActiveSessions        int                       `json:"active_sessions"`
	// RemoteDesktopControl reports whether the caller may view and control
	// this screen: the local app and every one of the user's devices.
	RemoteDesktopControl bool `json:"remote_desktop_control"`
}

// RemoteHostStartResult is the capture.start response.
type RemoteHostStartResult struct {
	SessionID string                `json:"session_id"`
	Ticket    string                `json:"ticket"`
	TTLSec    int                   `json:"ttl_sec"`
	StreamURL string                `json:"stream_url"`
	Codec     RemoteHostCodec       `json:"codec"`
	Width     int                   `json:"width"`
	Height    int                   `json:"height"`
	FPS       int                   `json:"fps"`
	Reused    bool                  `json:"reused"`
	Mode      RemoteHostCaptureMode `json:"mode"`
}

// RemoteHostPrivacyMode controls host screen privacy curtain / monitor off state.
type RemoteHostPrivacyMode string

const (
	RemoteHostPrivacyOff       RemoteHostPrivacyMode = "off"
	RemoteHostPrivacyCurtain   RemoteHostPrivacyMode = "curtain"
	RemoteHostPrivacyScreenOff RemoteHostPrivacyMode = "screen_off"
)

// RemoteHostReleasePrivacyEscape is why control ended when the person at the
// computer ended the privacy screen. The other side must not take control back
// by itself.
const RemoteHostReleasePrivacyEscape = "privacy_escape"

// RemoteHostPrivacyState describes active privacy mode, host speaker mute, and guard status.
type RemoteHostPrivacyState struct {
	Mode           RemoteHostPrivacyMode   `json:"mode"`
	HostMuted      bool                    `json:"host_muted"`
	GuardActive    bool                    `json:"guard_active"`
	GuardPID       int                     `json:"guard_pid,omitempty"`
	SupportedModes []RemoteHostPrivacyMode `json:"supported_modes,omitempty"`
	// Ends is what becomes of the cover after the last viewer left. An earlier
	// version says nothing here.
	Ends RemoteHostCoverEnd `json:"ends,omitempty"`
}

// RemoteHostCoverEnd is how the cover over a computer's screen ends by itself.
type RemoteHostCoverEnd string

const (
	// RemoteHostCoverLocks is a computer that locks before the cover comes off.
	RemoteHostCoverLocks RemoteHostCoverEnd = "locks"
	// RemoteHostCoverStays is one that nobody could unlock again from afar. It
	// stays covered until somebody presses Escape three times on it.
	RemoteHostCoverStays RemoteHostCoverEnd = "stays"
)

// RemoteHostPreviewInput asks for a small picture of a window, or of a whole
// display when WindowID is zero.
type RemoteHostPreviewInput struct {
	WindowID  uint32 `json:"window_id,omitempty"`
	DisplayID uint32 `json:"display_id,omitempty"`
	// Width is the most pixels the picture may be wide.
	Width int `json:"width,omitempty"`
}

type RemoteHostPreview struct {
	JPEG []byte `json:"jpeg"`
}

// RemoteHostTextFieldInput names the display RemoteHostTextField's place is on.
type RemoteHostTextFieldInput struct {
	DisplayID uint32 `json:"display_id"`
}

// RemoteHostTextField says whether typed text goes into a text field now, and
// where its next letter shows.
type RemoteHostTextField struct {
	Editable bool `json:"editable"`
	// HasSpot is set when X and Y are known: the place of the next letter, as a
	// part of the display.
	HasSpot bool    `json:"has_spot,omitempty"`
	X       float64 `json:"x,omitempty"`
	Y       float64 `json:"y,omitempty"`
}

// RemoteHostFileDropInput drops files on a place of the screen that the session
// controls. X and Y are parts of the display.
type RemoteHostFileDropInput struct {
	SessionID string   `json:"session_id"`
	LeaseID   string   `json:"lease_id"`
	Paths     []string `json:"paths"`
	X         float64  `json:"x"`
	Y         float64  `json:"y"`
}

// RemoteHostFileDrop tells what became of files dropped on a place of the
// screen: the app there, empty for the bare desktop, and whether it took them.
type RemoteHostFileDrop struct {
	App   string `json:"app,omitempty"`
	Taken bool   `json:"taken"`
}

// PortForwardSpec defines one local-to-remote TCP port forwarding rule.
type PortForwardSpec struct {
	RuleID     string `json:"rule_id"`
	LocalBind  string `json:"local_bind,omitempty"`
	TargetHost string `json:"target_host"`
	TargetPort int    `json:"target_port"`
	NodeID     string `json:"node_id,omitempty"`
}

// PortForwardTicket is a short-lived one-time tunnel authorization ticket.
type PortForwardTicket struct {
	Ticket      string `json:"ticket"`
	TargetHost  string `json:"target_host"`
	TargetPort  int    `json:"target_port"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}

// PortForwardRuleStatus reports one active TCP port forwarding listener rule.
type PortForwardRuleStatus struct {
	RuleID        string `json:"rule_id"`
	LocalAddr     string `json:"local_addr"`
	TargetHost    string `json:"target_host"`
	TargetPort    int    `json:"target_port"`
	NodeID        string `json:"node_id,omitempty"`
	ActiveStreams int    `json:"active_streams"`
	TotalStreams  uint64 `json:"total_streams"`
}

// RemoteHostStreamTelemetry carries host-side pipeline timings and congestion target state
// piggybacked optionally on stream.pong when diagnostic HUD monitoring is active.
type RemoteHostStreamTelemetry struct {
	CaptureDelayUs   int64   `json:"capture_delay_us,omitempty"`
	EncodeDelayUs    int64   `json:"encode_delay_us,omitempty"`
	PacerDelayUs     int64   `json:"pacer_delay_us,omitempty"`
	SenderLossPct    float64 `json:"sender_loss_pct,omitempty"`
	FECOverheadPct   float64 `json:"fec_overhead_pct,omitempty"`
	TargetBitrateBps int64   `json:"target_bitrate_bps,omitempty"`
	TargetFPS        int     `json:"target_fps,omitempty"`
	TargetScale      float64 `json:"target_scale,omitempty"`
	CongestionState  string  `json:"congestion_state,omitempty"`
}

// RemoteHostReceiverNetStats reports sliding-window RTP loss and FEC/NACK recovery counts.
type RemoteHostReceiverNetStats struct {
	RawLossPct        float64 `json:"raw_loss_pct"`
	EffectiveLossPct  float64 `json:"effective_loss_pct"`
	FECRecoveredPkts  uint64  `json:"fec_recovered_pkts"`
	NACKRecoveredPkts uint64  `json:"nack_recovered_pkts"`
	WindowPackets     uint64  `json:"window_packets"`
}

// RemoteHostCapabilities describes hardware video/display capabilities reported in doctor output.
type RemoteHostCapabilities struct {
	HEVC           bool `json:"supports_hevc"`
	Chroma444      bool `json:"supports_chroma_444"`
	HDR            bool `json:"supports_hdr"`
	ZeroCopy       bool `json:"supports_zero_copy"`
	VirtualDisplay bool `json:"supports_virtual_display"`
}

// RemoteHostDoctorReport is the redacted diagnostic report for remotehost.doctor and kong inspect remotehost.
type RemoteHostDoctorReport struct {
	Platform         string                  `json:"platform"`
	Backend          string                  `json:"backend"`
	Permissions      map[string]string       `json:"permissions"`
	HardwareEncoder  string                  `json:"hardware_encoder"`
	Capabilities     RemoteHostCapabilities  `json:"capabilities"`
	PrivacyModes     []RemoteHostPrivacyMode `json:"privacy_modes"`
	PortForwardReady bool                    `json:"port_forward_ready"`
	GuardHealthy     bool                    `json:"guard_healthy"`
	ActiveSessions   int                     `json:"active_sessions"`
	ActiveLeases     int                     `json:"active_leases"`
}

// RemoteHostAgentInput is one step an agent takes on this computer's screen:
// what the remote_control tool asks for, with the text of a password that the
// agent itself never has.
type RemoteHostAgentInput struct {
	// Chat and Title name the chat the agent works in, for the record and for
	// the person at the computer.
	Chat  string `json:"chat"`
	Title string `json:"title,omitempty"`
	// Action is one of agentproto's RemoteControl actions.
	Action string `json:"action"`
	// Display counts the screens from 1, the main one first. 0 is the main one.
	Display int `json:"display,omitempty"`
	// X, Y, ToX and ToY are parts of the screen, from 0 to 1.
	X         float64 `json:"x,omitempty"`
	Y         float64 `json:"y,omitempty"`
	ToX       float64 `json:"to_x,omitempty"`
	ToY       float64 `json:"to_y,omitempty"`
	Button    string  `json:"button,omitempty"`
	Times     int     `json:"times,omitempty"`
	Text      string  `json:"text,omitempty"`
	Key       string  `json:"key,omitempty"`
	Direction string  `json:"direction,omitempty"`
	Enter     bool    `json:"enter,omitempty"`
	Seconds   int     `json:"seconds,omitempty"`
	// Password is the one the user just entered for this computer. Without it
	// the saved one is used.
	Password string `json:"password,omitempty"`
}

// Why a step waits for the user's password.
const (
	RemoteHostNeedsPassword       = "password"
	RemoteHostNeedsUnlockPassword = "unlock"
	// RemoteHostNeedsProgramPassword is for a window that passes the password on
	// to the program that brought it up.
	RemoteHostNeedsProgramPassword = "program"
)

// RemoteHostAgentResult is what the screen shows after a step.
type RemoteHostAgentResult struct {
	JPEG []byte `json:"jpeg,omitempty"`
	// Width and Height are the size of the picture.
	Width    int `json:"width,omitempty"`
	Height   int `json:"height,omitempty"`
	Display  int `json:"display,omitempty"`
	Displays int `json:"displays,omitempty"`
	// Unlocked is set when the screen was locked and Kong opened it. The step
	// itself was not done then: it was chosen from another picture.
	Unlocked bool `json:"unlocked,omitempty"`
	// Needs is set when nothing was done, because the user's password for this
	// computer is not known: for a password window, or to unlock the screen.
	Needs string `json:"needs,omitempty"`
	// Refused is set with Needs when the computer turned the last one down.
	Refused bool `json:"refused,omitempty"`
}
