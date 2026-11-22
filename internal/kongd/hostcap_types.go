package kongd

import (
	"strconv"
	"time"
)

// HostCapProtocol is the media-plane WebSocket subprotocol used by
// /api/host/stream. The control plane keeps kong.control.v1.
const HostCapProtocol = "kong.hostcap.v1"

// Capability features advertised in the control welcome message.
const (
	FeatureHostCapV1            = "hostcap_v1"
	FeatureHostCapPermissionsV1 = "hostcap_permissions_v1"
	FeatureHostCapStreamV1      = "hostcap_stream_v1"
	FeatureHostCapInputV1       = "hostcap_input_v1"
	FeatureHostCapHEVCV1        = "hostcap_hevc_v1"
	FeatureHostCapIrohRTPV1     = "hostcap_iroh_rtp_v1"
)

// HostCapFeatures is the full set advertised when a hostcap backend is present.
func HostCapFeatures() []string {
	return []string{
		FeatureHostCapV1,
		FeatureHostCapPermissionsV1,
		FeatureHostCapStreamV1,
		FeatureHostCapInputV1,
		FeatureHostCapHEVCV1,
		FeatureHostCapIrohRTPV1,
	}
}

// Hostcap-specific error codes (spec §11).
const (
	ErrCodePermissionRequired      = "permission_required"
	ErrCodePermissionDenied        = "permission_denied"
	ErrCodePermissionNeedsRestart  = "permission_needs_restart"
	ErrCodeLocalActionRequired     = "local_action_required"
	ErrCodeScreenLocked            = "screen_locked"
	ErrCodeSecureInputActive       = "secure_input_active"
	ErrCodeSessionLimit            = "session_limit"
	ErrCodeRemoteDisabled          = "remote_disabled"
	ErrCodeDesktopIdentityRequired = "desktop_identity_required"
	ErrCodeIndicatorUnavailable    = "indicator_unavailable"
	ErrCodeInvalidTicket           = "invalid_ticket"
	ErrCodeSessionExpired          = "session_expired"
	ErrCodeTargetReadOnly          = "target_read_only"
	ErrCodeControlLeaseRequired    = "control_lease_required"
	ErrCodeControlLeaseConflict    = "control_lease_conflict"
	ErrCodeTargetNotFound          = "target_not_found"
	ErrCodeHostCapUnsupported      = "unsupported"
)

// hostCapErrorStatus maps a hostcap error code to its HTTP/RPC status.
func hostCapErrorStatus(code string) int {
	switch code {
	case ErrCodePermissionRequired, ErrCodePermissionDenied, ErrCodeLocalActionRequired,
		ErrCodeRemoteDisabled, ErrCodeDesktopIdentityRequired, ErrCodeInvalidTicket,
		ErrCodeControlLeaseRequired:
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
	case ErrCodeHostCapUnsupported:
		return 501
	default:
		return 400
	}
}

// HostCapAPIError builds an *APIError for a hostcap error code.
func HostCapAPIError(code, message string) *APIError {
	return NewAPIError(code, hostCapErrorStatus(code), message)
}

// HostCapPermission identifies a macOS host-level privacy permission.
type HostCapPermission string

const (
	HostCapPermissionScreenRecording HostCapPermission = "screen_recording"
	HostCapPermissionAccessibility   HostCapPermission = "accessibility"
)

// HostCapPermissionState is a passively observed permission state. NotDetermined
// from permissionflow is reported as denied: macOS never tells Kong which of the
// two it is for the host capabilities, and both mean "not usable yet".
type HostCapPermissionState string

const (
	HostCapPermissionGranted     HostCapPermissionState = "granted"
	HostCapPermissionDenied      HostCapPermissionState = "denied"
	HostCapPermissionUnknown     HostCapPermissionState = "unknown"
	HostCapPermissionUnsupported HostCapPermissionState = "unsupported"
)

// HostCapInfo describes the helper process that owns the host capabilities.
type HostCapInfo struct {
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

// HostCapDisplay is one shareable display.
type HostCapDisplay struct {
	ID     uint32  `json:"id"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	IsMain bool    `json:"is_main"`
	Name   string  `json:"name"`
}

// HostCapWindow is one shareable on-screen window.
type HostCapWindow struct {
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
}

// HostCapCaptureMode is snapshot or live.
type HostCapCaptureMode string

const (
	HostCapCaptureSnapshot HostCapCaptureMode = "snapshot"
	HostCapCaptureLive     HostCapCaptureMode = "live"
)

// HostCapCodec is the wire codec of a capture.
type HostCapCodec string

const (
	HostCapCodecJPEG HostCapCodec = "jpeg"
	HostCapCodecH264 HostCapCodec = "h264"
	HostCapCodecHEVC HostCapCodec = "hevc"
	HostCapCodecAAC  HostCapCodec = "aac"
)

// IsVideo reports whether c is a hardware-accelerated inter-frame video codec.
func (c HostCapCodec) IsVideo() bool {
	return c == HostCapCodecH264 || c == HostCapCodecHEVC
}

// IsAudio reports whether c is an encoded audio frame.
func (c HostCapCodec) IsAudio() bool {
	return c == HostCapCodecAAC
}

// HostCapTarget names what a capture session mirrors.
type HostCapTarget struct {
	Kind      string `json:"kind"` // "display" | "window"
	DisplayID uint32 `json:"display_id,omitempty"`
	WindowID  uint32 `json:"window_id,omitempty"`
	PID       int    `json:"pid,omitempty"`
}

// Key returns a stable, comparable identity for resource sharing.
func (t HostCapTarget) Key() string {
	return t.Kind + ":" + strconv.FormatUint(uint64(t.DisplayID), 10) + ":" +
		strconv.FormatUint(uint64(t.WindowID), 10) + ":" + strconv.Itoa(t.PID)
}

// HostCapCaptureOptions is the effective capture configuration after clamping.
type HostCapCaptureOptions struct {
	Target       HostCapTarget      `json:"target"`
	Mode         HostCapCaptureMode `json:"mode,omitempty"`
	Codec        HostCapCodec       `json:"codec,omitempty"`
	MaxWidth     int                `json:"max_width,omitempty"`
	MaxHeight    int                `json:"max_height,omitempty"`
	FPS          int                `json:"fps,omitempty"`
	Quality      float64            `json:"quality,omitempty"`
	ShowCursor   bool               `json:"show_cursor,omitempty"`
	ExcludeKong  bool               `json:"exclude_kong,omitempty"`
	Preset       string             `json:"preset,omitempty"`
	CaptureAudio bool               `json:"capture_audio,omitempty"`
	HDR          bool               `json:"hdr,omitempty"`
	Chroma444    bool               `json:"chroma_444,omitempty"`
}

// HostCapFrame is one encoded frame produced by the native backend.
type HostCapFrame struct {
	Data      []byte
	Codec     HostCapCodec
	Keyframe  bool
	Width     int
	Height    int
	PTSMicros int64
	AVCC      []byte
}

// HostCapClipboardSnapshot reports the host pasteboard text or PNG image when
// its change counter advances beyond the caller's last observed count.
type HostCapClipboardSnapshot struct {
	ChangeCount int64
	Changed     bool
	Text        string
	ImagePNG    []byte
}

// HostCapCursorState describes the host cursor shape and normalized position.
type HostCapCursorState struct {
	Shape   string  `json:"shape"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Visible bool    `json:"visible"`
}

// HostCapDisplayMode describes one selectable logical display mode on the host.
type HostCapDisplayMode struct {
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	RefreshRate float64 `json:"refresh_rate"`
	HiDPI       bool    `json:"hidpi"`
	Current     bool    `json:"current"`
}

// HostCapInputEvent is one synthetic input action.
type HostCapInputEvent struct {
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
}

// HostCapSessionSummary is a capture session as listed by hostcap.capture.list.
type HostCapSessionSummary struct {
	ID           string             `json:"id"`
	Mode         HostCapCaptureMode `json:"mode"`
	Target       HostCapTarget      `json:"target"`
	Owner        string             `json:"owner"`
	Viewers      int                `json:"viewers"`
	Codec        HostCapCodec       `json:"codec"`
	Width        int                `json:"width"`
	Height       int                `json:"height"`
	FPS          int                `json:"fps"`
	StartedAt    time.Time          `json:"started_at"`
	LastActivity time.Time          `json:"last_activity"`
}

// HostCapSettings is the local hostcap policy stored in hostcap.json.
type HostCapSettings struct {
	AllowLocalScreenView bool                         `json:"allow_local_screen_view"`
	MaxSessionMinutes    int                          `json:"max_session_minutes"`
	AuditRetentionDays   int                          `json:"audit_retention_days"`
	PromptedIdentities   map[string]HostCapPromptInfo `json:"prompted_identities,omitempty"`
}

// HostCapPromptInfo records that this signed identity was already asked for a
// permission. It never proves the prompt was shown or granted.
type HostCapPromptInfo struct {
	ScreenRecording bool      `json:"screen_recording,omitempty"`
	Accessibility   bool      `json:"accessibility,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// HostCapAuditRecord is one line of hostcap-audit.jsonl. It never carries pixel
// data, input text, clipboard content, credentials, tickets or stream URLs.
type HostCapAuditRecord struct {
	TS              string `json:"ts"`
	Event           string `json:"event"`
	PrincipalKind   string `json:"principal_kind"`
	DesktopDeviceID string `json:"desktop_device_id,omitempty"`
	ToolSessionID   string `json:"tool_session_id,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	Target          string `json:"target,omitempty"`
	Result          string `json:"result"`
	Detail          string `json:"detail,omitempty"`
}

// HostCapFrameHeader is the JSON header of one binary media frame.
type HostCapFrameHeader struct {
	SessionID  string  `json:"session_id"`
	FrameID    uint64  `json:"frame_id"`
	ChunkIndex int     `json:"chunk_index"`
	ChunkCount int     `json:"chunk_count"`
	PTSMicros  int64   `json:"pts_us"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	Scale      float64 `json:"scale,omitempty"`
}

// HostCapStatus is the state document from spec §9.1. It lives with the shared
// wire types because the mobile client reads it without linking the macOS
// host implementation.
type HostCapStatus struct {
	Available            bool                   `json:"available"`
	Platform             string                 `json:"platform"`
	ServerBundleID       string                 `json:"server_bundle_id,omitempty"`
	ServerPath           string                 `json:"server_path,omitempty"`
	ServerPID            int                    `json:"server_pid,omitempty"`
	ServerUI             bool                   `json:"server_ui"`
	IndicatorReady       bool                   `json:"indicator_ready"`
	TeamID               string                 `json:"team_id,omitempty"`
	CDHash               string                 `json:"cdhash,omitempty"`
	SignatureMode        string                 `json:"signature_mode,omitempty"`
	Detail               string                 `json:"detail,omitempty"`
	ScreenRecording      HostCapPermissionState `json:"screen_recording"`
	Accessibility        HostCapPermissionState `json:"accessibility"`
	ScreenCaptureReady   bool                   `json:"screen_capture_ready"`
	AccessibilityReady   bool                   `json:"accessibility_ready"`
	NeedsRestart         bool                   `json:"needs_restart"`
	GuideAvailable       bool                   `json:"guide_available"`
	SecureInput          bool                   `json:"secure_input"`
	ScreenLocked         bool                   `json:"screen_locked"`
	ActiveSessions       int                    `json:"active_sessions"`
	DesktopDeviceID      string                 `json:"desktop_device_id,omitempty"`
	RemoteScreenView     bool                   `json:"remote_screen_view"`
	RemoteDesktopControl bool                   `json:"remote_desktop_control"`
}

// HostCapStartResult is the capture.start response.
type HostCapStartResult struct {
	SessionID string             `json:"session_id"`
	Ticket    string             `json:"ticket"`
	TTLSec    int                `json:"ttl_sec"`
	StreamURL string             `json:"stream_url"`
	Codec     HostCapCodec       `json:"codec"`
	Width     int                `json:"width"`
	Height    int                `json:"height"`
	FPS       int                `json:"fps"`
	Reused    bool               `json:"reused"`
	Mode      HostCapCaptureMode `json:"mode"`
}
