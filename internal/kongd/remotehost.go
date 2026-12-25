//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"iter"
	"kong/internal/kongproto"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RemoteHostManagerOptions configures the remote-host manager.
type RemoteHostManagerOptions struct {
	StateDir  string
	ServerDir string
	ServerUI  bool
	Env       kongproto.RemoteHostEnvironment
	Logger    *log.Logger
	// LocalUIVerifier authenticates the signed Kong.app UI on a Unix peer.
	LocalUIVerifier kongproto.RemoteHostLocalUIVerifier
}

// remoteHostPreset is a named quality tier from spec §13.4.
type remoteHostPreset struct {
	Name      string
	MaxWidth  int
	MaxHeight int
	FPS       int
	Codec     kongproto.RemoteHostCodec
}

var remoteHostPresets = map[string]remoteHostPreset{
	"thumbnail": {Name: "thumbnail", MaxWidth: 480, MaxHeight: 480, FPS: 2, Codec: kongproto.RemoteHostCodecJPEG},
	"snapshot":  {Name: "snapshot", MaxWidth: 2048, MaxHeight: 2048, FPS: 1, Codec: kongproto.RemoteHostCodecJPEG},
	"standard":  {Name: "standard", MaxWidth: 1920, MaxHeight: 1920, FPS: 144, Codec: kongproto.RemoteHostCodecH264},
	"high":      {Name: "high", MaxWidth: 3840, MaxHeight: 3840, FPS: 144, Codec: kongproto.RemoteHostCodecHEVC},
}

// remoteHostResolvePreset picks a tier from an explicit name or the requested mode.
func remoteHostResolvePreset(name string, mode kongproto.RemoteHostCaptureMode, codec kongproto.RemoteHostCodec) remoteHostPreset {
	if p, ok := remoteHostPresets[strings.ToLower(strings.TrimSpace(name))]; ok {
		return p
	}
	if mode == kongproto.RemoteHostCaptureSnapshot || codec == kongproto.RemoteHostCodecJPEG {
		return remoteHostPresets["snapshot"]
	}
	return remoteHostPresets["standard"]
}

// remoteHostClampCapture converts a request into the effective configuration.
func remoteHostClampCapture(preset remoteHostPreset, opts kongproto.RemoteHostCaptureOptions) kongproto.RemoteHostCaptureOptions {
	out := opts
	if out.Codec == "" {
		out.Codec = preset.Codec
	}
	if out.Codec != kongproto.RemoteHostCodecJPEG && !out.Codec.IsVideo() {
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
		out.Mode = kongproto.RemoteHostCaptureLive
	}
	if out.Quality <= 0 || out.Quality > 1 {
		out.Quality = 0.8
	}
	if out.Mode == kongproto.RemoteHostCaptureSnapshot {
		out.FPS = 1
	}
	return out
}

// remoteHostEncoderKey is the deterministic sharing key for capture and encode
// resources. Two viewers with the same key share one native pipeline.
func remoteHostEncoderKey(opts kongproto.RemoteHostCaptureOptions) string {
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

// remoteHostProtectedBundleIDs are never exposed as capture or input targets.
var remoteHostProtectedBundleIDs = map[string]struct{}{
	"com.apple.securityagent":     {},
	"com.apple.systempreferences": {},
	"com.apple.systemsettings":    {},
	"com.apple.loginwindow":       {},
	kongproto.ServerBundleID:      {},
}

var remoteHostProtectedAppNames = map[string]struct{}{
	"securityagent":      {},
	"system settings":    {},
	"system preferences": {},
	"loginwindow":        {},
}

func remoteHostProtectedTarget(bundleID, appName string) bool {
	if _, ok := remoteHostProtectedBundleIDs[strings.ToLower(strings.TrimSpace(bundleID))]; ok {
		return true
	}
	_, ok := remoteHostProtectedAppNames[strings.ToLower(strings.TrimSpace(appName))]
	return ok
}

// remoteHostUnsupportedBackend reports that no native implementation is present.
type remoteHostUnsupportedBackend struct{}

func (remoteHostUnsupportedBackend) Info(context.Context) (kongproto.RemoteHostInfo, error) {
	return kongproto.RemoteHostInfo{}, errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Displays(context.Context) ([]kongproto.RemoteHostDisplay, error) {
	return nil, errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Windows(context.Context) ([]kongproto.RemoteHostWindow, error) {
	return nil, errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Capture(context.Context, string, kongproto.RemoteHostCaptureOptions, kongproto.RemoteHostStreamLimits) iter.Seq2[kongproto.RemoteHostFrame, error] {
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		yield(kongproto.RemoteHostFrame{}, errors.New("remotehost: no native backend"))
	}
}
func (remoteHostUnsupportedBackend) RequestKeyframe(context.Context, string) error {
	return errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) SendInput(context.Context, []kongproto.RemoteHostInputEvent) error {
	return errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Close() error { return nil }

// remoteHostUnsupportedPermissions reports every host permission as unsupported
// (used on non-macOS and headless builds).
type remoteHostUnsupportedPermissions struct{}

func (remoteHostUnsupportedPermissions) Check(kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return kongproto.RemoteHostPermissionUnsupported, nil
}
func (remoteHostUnsupportedPermissions) Request(context.Context, kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return kongproto.RemoteHostPermissionUnsupported, nil
}
func (remoteHostUnsupportedPermissions) Guide(context.Context, kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return kongproto.RemoteHostPermissionUnsupported, nil
}
func (remoteHostUnsupportedPermissions) OpenSettings(kongproto.RemoteHostPermission) error {
	return errors.New("remotehost: permissions are unsupported on this platform")
}

// remoteHostNoopIndicator reports that no on-screen indicator is available.
type remoteHostNoopIndicator struct{}

func (remoteHostNoopIndicator) Show(context.Context, kongproto.RemoteHostIndicatorSummary) error {
	return errors.New("remotehost: sharing indicator unavailable")
}
func (remoteHostNoopIndicator) Update(kongproto.RemoteHostIndicatorSummary) {}
func (remoteHostNoopIndicator) Hide()                                       {}

// RemoteHostManager holds the remote-host state for one server instance.
type RemoteHostManager struct {
	stateDir  string
	serverDir string
	serverUI  bool
	env       kongproto.RemoteHostEnvironment
	logger    *log.Logger
	audit     *remoteHostAuditLog
	indState  remoteHostIndicatorState
	inputMu   sync.Mutex
	fastMove  remoteHostFastMoveState
	mu        sync.Mutex
	settings  kongproto.RemoteHostSettings
	sessions  map[string]*remoteHostSession
	encoders  map[string]*remoteHostEncoder
	leases    map[string]*remoteHostLease
	tickets   *hostStreamTicketStore
	authz     *remoteHostAuthorizer
	// leaseFile is the cross-endpoint exclusive control lock.
	leaseFile            *osFileLock
	closed               bool
	securityWatchCancel  context.CancelFunc
	pendingInputReleases []remoteHostPendingInputRelease
	virtualDisplay       remoteHostVirtualDisplay
	trustPerm            remoteHostTrustPermState
	unlockState          remoteHostUnlockState
}

// remoteHostVirtualDisplay is the one display that Kong makes for viewers. The
// system takes seconds to make or to remove it: calls orders that work, which
// runs outside mu.
type remoteHostVirtualDisplay struct {
	calls  sync.Mutex
	id     uint32 // 0 while there is none
	madeAt time.Time
}

// remoteHostFastMoveState coalesces pointer moves to the newest position so a
// slow injection (30-80ms of AX/CGEvent work) never builds a cursor backlog.
type remoteHostFastMoveState struct {
	mu       sync.Mutex
	flushing bool
	pending  *kongproto.RemoteHostInputEvent
	leaseID  string
	session  string
}

type remoteHostIndicatorState struct {
	// indicatorMu and inputMu serialize external UI / backend calls strictly
	// outside mu so AppKit main-thread dispatches and native input calls never
	// run while holding mu.
	indicatorMu sync.Mutex
	// indicatorDue is set while an update waits for its turn, which covers
	// every change until then.
	indicatorDue atomic.Bool
	// indicatorReady reports whether the local stop entry is usable.
	indicatorReady bool
	indicatorShown bool
	// indicatorKey is the last summary pushed to the UI. It is owned by
	// indicatorMu and keeps an unchanged summary from re-rendering the
	// menu-bar item on every state change.
	indicatorKey string
}

type remoteHostTrustPermState struct {
	// trustVerdict caches the code-identity check for one helper bundle.
	trustMu      sync.Mutex
	trustKey     string
	trustSelfPID int
	trustVerdict remoteHostRuntimeTrust
	// permFlowMu guards the one in-flight local permission flow per
	// permission. The flow starts at the local confirmation and lasts through
	// the system prompt, the passive recheck and any drag card, so a second
	// click can never stack a prompt or a duplicate card.
	permFlowMu  sync.Mutex
	permFlowing map[kongproto.RemoteHostPermission]bool
}

type remoteHostUnlockState struct {
	// unlockMu serializes auto-unlock attempts so concurrent viewers never
	// double-type credentials into loginwindow.
	unlockMu               sync.Mutex
	unlockLastFailAt       time.Time
	unlockLastFail         string // its Detail, repeated during the cooldown
	unlockPasswordCached   bool
	unlockPassword         string
	unlockRFBAddr          string // injectable for tests; defaults to 127.0.0.1:5900
	screenSharingChecked   time.Time
	screenSharingListening bool
}

type remoteHostPendingInputRelease struct {
	displayID uint32
	keys      []string
	buttons   []string
}
