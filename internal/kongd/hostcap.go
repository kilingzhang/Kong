//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"iter"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HostCapManagerOptions configures the host-capability manager.
type HostCapManagerOptions struct {
	StateDir  string
	ServerDir string
	ServerUI  bool
	Env       HostCapEnvironment
	Logger    *log.Logger
	// LocalUIVerifier authenticates the signed Kong.app UI on a Unix peer.
	LocalUIVerifier HostCapLocalUIVerifier
	// DeviceLookup resolves the current desktop credential for a device ID.
	DeviceLookup func(string) (PairedClientSummary, bool)
}

// hostCapNow normalizes the injectable clock.
func (e *HostCapEnvironment) now() time.Time {
	if e != nil && e.Clock != nil {
		return e.Clock()
	}
	return time.Now()
}

func (e *HostCapEnvironment) screenLocked() bool {
	return e != nil && e.ScreenLocked != nil && e.ScreenLocked()
}

func (e *HostCapEnvironment) secureInput() bool {
	return e != nil && e.SecureInput != nil && e.SecureInput()
}

// HostCapSecurityState reports why capture or input must stop right now.
func (e *HostCapEnvironment) securityBlock() *APIError {
	if e.screenLocked() {
		return HostCapAPIError(ErrCodeScreenLocked, "The Mac is locked.")
	}
	if e.secureInput() {
		return HostCapAPIError(ErrCodeSecureInputActive, "Secure input is active on the Mac.")
	}
	return nil
}

// hostCapPreset is a named quality tier from spec §13.4.
type hostCapPreset struct {
	Name      string
	MaxWidth  int
	MaxHeight int
	FPS       int
	Codec     HostCapCodec
}

var hostCapPresets = map[string]hostCapPreset{
	"thumbnail": {Name: "thumbnail", MaxWidth: 480, MaxHeight: 480, FPS: 2, Codec: HostCapCodecJPEG},
	"snapshot":  {Name: "snapshot", MaxWidth: 2048, MaxHeight: 2048, FPS: 1, Codec: HostCapCodecJPEG},
	"standard":  {Name: "standard", MaxWidth: 1920, MaxHeight: 1920, FPS: 30, Codec: HostCapCodecH264},
	"high":      {Name: "high", MaxWidth: 2560, MaxHeight: 2560, FPS: 60, Codec: HostCapCodecHEVC},
}

// hostCapResolvePreset picks a tier from an explicit name or the requested mode.
func hostCapResolvePreset(name string, mode HostCapCaptureMode, codec HostCapCodec) hostCapPreset {
	if p, ok := hostCapPresets[strings.ToLower(strings.TrimSpace(name))]; ok {
		return p
	}
	if mode == HostCapCaptureSnapshot || codec == HostCapCodecJPEG {
		return hostCapPresets["snapshot"]
	}
	return hostCapPresets["standard"]
}

// hostCapClampCapture converts a request into the effective configuration.
func hostCapClampCapture(preset hostCapPreset, opts HostCapCaptureOptions) HostCapCaptureOptions {
	out := opts
	if out.Codec == "" {
		out.Codec = preset.Codec
	}
	if out.Codec != HostCapCodecJPEG && !out.Codec.IsVideo() {
		out.Codec = preset.Codec
	}
	if out.MaxWidth <= 0 || out.MaxWidth > preset.MaxWidth {
		out.MaxWidth = preset.MaxWidth
	}
	if out.MaxHeight <= 0 || out.MaxHeight > preset.MaxHeight {
		out.MaxHeight = preset.MaxHeight
	}
	if out.FPS <= 0 || out.FPS > preset.FPS {
		out.FPS = preset.FPS
	}
	if out.Mode == "" {
		out.Mode = HostCapCaptureLive
	}
	if out.Quality <= 0 || out.Quality > 1 {
		out.Quality = 0.8
	}
	if out.Mode == HostCapCaptureSnapshot {
		out.FPS = 1
	}
	return out
}

// hostCapEncoderKey is the deterministic sharing key for capture and encode
// resources. Two viewers with the same key share one native pipeline.
func hostCapEncoderKey(opts HostCapCaptureOptions) string {
	return strings.Join([]string{
		opts.Target.Key(),
		string(opts.Mode),
		string(opts.Codec),
		strconv.Itoa(opts.MaxWidth),
		strconv.Itoa(opts.MaxHeight),
		strconv.Itoa(opts.FPS),
		strconv.Itoa(int(opts.Quality * 1000)),
		boolDigit(opts.ShowCursor),
		boolDigit(opts.ExcludeKong),
		boolDigit(opts.CaptureAudio),
		boolDigit(opts.HDR),
		boolDigit(opts.Chroma444),
	}, "|")
}

func boolDigit(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// hostCapProtectedBundleIDs are never exposed as capture or input targets.
var hostCapProtectedBundleIDs = map[string]struct{}{
	"com.apple.securityagent":     {},
	"com.apple.systempreferences": {},
	"com.apple.systemsettings":    {},
	"com.apple.loginwindow":       {},
	ServerBundleID:                {},
}

var hostCapProtectedAppNames = map[string]struct{}{
	"securityagent":      {},
	"system settings":    {},
	"system preferences": {},
	"loginwindow":        {},
}

func hostCapProtectedTarget(bundleID, appName string) bool {
	if _, ok := hostCapProtectedBundleIDs[strings.ToLower(strings.TrimSpace(bundleID))]; ok {
		return true
	}
	_, ok := hostCapProtectedAppNames[strings.ToLower(strings.TrimSpace(appName))]
	return ok
}

// hostCapUnsupportedBackend reports that no native implementation is present.
type hostCapUnsupportedBackend struct{}

func (hostCapUnsupportedBackend) Info(context.Context) (HostCapInfo, error) {
	return HostCapInfo{}, errors.New("hostcap: no native backend")
}
func (hostCapUnsupportedBackend) Displays(context.Context) ([]HostCapDisplay, error) {
	return nil, errors.New("hostcap: no native backend")
}
func (hostCapUnsupportedBackend) Windows(context.Context) ([]HostCapWindow, error) {
	return nil, errors.New("hostcap: no native backend")
}
func (hostCapUnsupportedBackend) Capture(context.Context, string, HostCapCaptureOptions) iter.Seq2[HostCapFrame, error] {
	return func(yield func(HostCapFrame, error) bool) {
		yield(HostCapFrame{}, errors.New("hostcap: no native backend"))
	}
}
func (hostCapUnsupportedBackend) RequestKeyframe(context.Context, string) error {
	return errors.New("hostcap: no native backend")
}
func (hostCapUnsupportedBackend) SendInput(context.Context, []HostCapInputEvent) error {
	return errors.New("hostcap: no native backend")
}
func (hostCapUnsupportedBackend) Close() error { return nil }

// hostCapUnsupportedPermissions reports every host permission as unsupported
// (used on non-macOS and headless builds).
type hostCapUnsupportedPermissions struct{}

func (hostCapUnsupportedPermissions) Check(HostCapPermission) (HostCapPermissionState, error) {
	return HostCapPermissionUnsupported, nil
}
func (hostCapUnsupportedPermissions) Request(context.Context, HostCapPermission) (HostCapPermissionState, error) {
	return HostCapPermissionUnsupported, nil
}
func (hostCapUnsupportedPermissions) Guide(context.Context, HostCapPermission) (HostCapPermissionState, error) {
	return HostCapPermissionUnsupported, nil
}
func (hostCapUnsupportedPermissions) OpenSettings(HostCapPermission) error {
	return errors.New("hostcap: permissions are unsupported on this platform")
}

// hostCapNoopIndicator reports that no on-screen indicator is available.
type hostCapNoopIndicator struct{}

func (hostCapNoopIndicator) Show(context.Context, HostCapIndicatorSummary) error {
	return errors.New("hostcap: sharing indicator unavailable")
}
func (hostCapNoopIndicator) Update(HostCapIndicatorSummary) {}
func (hostCapNoopIndicator) Hide()                          {}

// HostCapManager holds the host-capability state for one server instance.
type HostCapManager struct {
	stateDir  string
	serverDir string
	serverUI  bool
	env       HostCapEnvironment
	logger    *log.Logger
	audit     *hostCapAuditLog

	// indicatorMu and inputMu serialize external UI / backend calls strictly
	// outside mu so AppKit main-thread dispatches and native input calls never
	// run while holding mu.
	indicatorMu sync.Mutex
	inputMu     sync.Mutex

	mu       sync.Mutex
	settings HostCapSettings
	sessions map[string]*hostCapSession
	encoders map[string]*hostCapEncoder
	leases   map[string]*hostCapLease
	tickets  *hostStreamTicketStore
	authz    *hostCapAuthorizer
	// leaseFile is the cross-endpoint exclusive control lock.
	leaseFile            *osFileLock
	deviceLookup         func(string) (PairedClientSummary, bool)
	closed               bool
	pendingInputReleases []hostCapPendingInputRelease
	virtualDisplayID        uint32
	virtualDisplayOwner     string
	virtualDisplayCreatedAt time.Time

	// indicatorReady reports whether the local stop entry is usable.
	indicatorReady bool
	indicatorShown bool
	// indicatorKey is the last summary pushed to the UI. It is owned by
	// indicatorMu and keeps an unchanged summary from re-rendering the
	// menu-bar item on every state change.
	indicatorKey string

	// trustVerdict caches the code-identity check for one helper bundle.
	trustMu      sync.Mutex
	trustKey     string
	trustVerdict hostCapRuntimeTrust

	// permFlowMu guards the one in-flight local permission flow per
	// permission. The flow starts at the local confirmation and lasts through
	// the system prompt, the passive recheck and any drag card, so a second
	// click can never stack a prompt or a duplicate card.
	permFlowMu  sync.Mutex
	permFlowing map[HostCapPermission]bool
}

type hostCapPendingInputRelease struct {
	displayID uint32
	keys      []string
	buttons   []string
}
