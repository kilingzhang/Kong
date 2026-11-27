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

// RemoteHostManagerOptions configures the remote-host manager.
type RemoteHostManagerOptions struct {
	StateDir  string
	ServerDir string
	ServerUI  bool
	Env       RemoteHostEnvironment
	Logger    *log.Logger
	// LocalUIVerifier authenticates the signed Kong.app UI on a Unix peer.
	LocalUIVerifier RemoteHostLocalUIVerifier
	// DeviceLookup resolves the current desktop credential for a device ID.
	DeviceLookup func(string) (PairedClientSummary, bool)
}

// remoteHostNow normalizes the injectable clock.
func (e *RemoteHostEnvironment) now() time.Time {
	if e != nil && e.Clock != nil {
		return e.Clock()
	}
	return time.Now()
}

func (e *RemoteHostEnvironment) screenLocked() bool {
	return e != nil && e.ScreenLocked != nil && e.ScreenLocked()
}

func (e *RemoteHostEnvironment) secureInput() bool {
	return e != nil && e.SecureInput != nil && e.SecureInput()
}

// RemoteHostSecurityState reports why capture or input must stop right now.
// Neither macOS Secure Event Input nor screen lock/sleep interrupts an active
// paired remote-desktop session, so the user can always view, wake, and unlock
// their Mac remotely.
func (e *RemoteHostEnvironment) securityBlock() *APIError {
	return nil
}

// remoteHostPreset is a named quality tier from spec §13.4.
type remoteHostPreset struct {
	Name      string
	MaxWidth  int
	MaxHeight int
	FPS       int
	Codec     RemoteHostCodec
}

var remoteHostPresets = map[string]remoteHostPreset{
	"thumbnail": {Name: "thumbnail", MaxWidth: 480, MaxHeight: 480, FPS: 2, Codec: RemoteHostCodecJPEG},
	"snapshot":  {Name: "snapshot", MaxWidth: 2048, MaxHeight: 2048, FPS: 1, Codec: RemoteHostCodecJPEG},
	"standard":  {Name: "standard", MaxWidth: 1920, MaxHeight: 1920, FPS: 144, Codec: RemoteHostCodecH264},
	"high":      {Name: "high", MaxWidth: 2560, MaxHeight: 2560, FPS: 144, Codec: RemoteHostCodecHEVC},
}

// remoteHostResolvePreset picks a tier from an explicit name or the requested mode.
func remoteHostResolvePreset(name string, mode RemoteHostCaptureMode, codec RemoteHostCodec) remoteHostPreset {
	if p, ok := remoteHostPresets[strings.ToLower(strings.TrimSpace(name))]; ok {
		return p
	}
	if mode == RemoteHostCaptureSnapshot || codec == RemoteHostCodecJPEG {
		return remoteHostPresets["snapshot"]
	}
	return remoteHostPresets["standard"]
}

// remoteHostClampCapture converts a request into the effective configuration.
func remoteHostClampCapture(preset remoteHostPreset, opts RemoteHostCaptureOptions) RemoteHostCaptureOptions {
	out := opts
	if out.Codec == "" {
		out.Codec = preset.Codec
	}
	if out.Codec != RemoteHostCodecJPEG && !out.Codec.IsVideo() {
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
		out.Mode = RemoteHostCaptureLive
	}
	if out.Quality <= 0 || out.Quality > 1 {
		out.Quality = 0.8
	}
	if out.Mode == RemoteHostCaptureSnapshot {
		out.FPS = 1
	}
	return out
}

// remoteHostEncoderKey is the deterministic sharing key for capture and encode
// resources. Two viewers with the same key share one native pipeline.
func remoteHostEncoderKey(opts RemoteHostCaptureOptions) string {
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
	ServerBundleID:                {},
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

func (remoteHostUnsupportedBackend) Info(context.Context) (RemoteHostInfo, error) {
	return RemoteHostInfo{}, errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Displays(context.Context) ([]RemoteHostDisplay, error) {
	return nil, errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Windows(context.Context) ([]RemoteHostWindow, error) {
	return nil, errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Capture(context.Context, string, RemoteHostCaptureOptions) iter.Seq2[RemoteHostFrame, error] {
	return func(yield func(RemoteHostFrame, error) bool) {
		yield(RemoteHostFrame{}, errors.New("remotehost: no native backend"))
	}
}
func (remoteHostUnsupportedBackend) RequestKeyframe(context.Context, string) error {
	return errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) SendInput(context.Context, []RemoteHostInputEvent) error {
	return errors.New("remotehost: no native backend")
}
func (remoteHostUnsupportedBackend) Close() error { return nil }

// remoteHostUnsupportedPermissions reports every host permission as unsupported
// (used on non-macOS and headless builds).
type remoteHostUnsupportedPermissions struct{}

func (remoteHostUnsupportedPermissions) Check(RemoteHostPermission) (RemoteHostPermissionState, error) {
	return RemoteHostPermissionUnsupported, nil
}
func (remoteHostUnsupportedPermissions) Request(context.Context, RemoteHostPermission) (RemoteHostPermissionState, error) {
	return RemoteHostPermissionUnsupported, nil
}
func (remoteHostUnsupportedPermissions) Guide(context.Context, RemoteHostPermission) (RemoteHostPermissionState, error) {
	return RemoteHostPermissionUnsupported, nil
}
func (remoteHostUnsupportedPermissions) OpenSettings(RemoteHostPermission) error {
	return errors.New("remotehost: permissions are unsupported on this platform")
}

// remoteHostNoopIndicator reports that no on-screen indicator is available.
type remoteHostNoopIndicator struct{}

func (remoteHostNoopIndicator) Show(context.Context, RemoteHostIndicatorSummary) error {
	return errors.New("remotehost: sharing indicator unavailable")
}
func (remoteHostNoopIndicator) Update(RemoteHostIndicatorSummary) {}
func (remoteHostNoopIndicator) Hide()                             {}

// RemoteHostManager holds the remote-host state for one server instance.
type RemoteHostManager struct {
	stateDir  string
	serverDir string
	serverUI  bool
	env       RemoteHostEnvironment
	logger    *log.Logger
	audit     *remoteHostAuditLog
	indState  remoteHostIndicatorState
	inputMu   sync.Mutex
	mu        sync.Mutex
	settings  RemoteHostSettings
	sessions  map[string]*remoteHostSession
	encoders  map[string]*remoteHostEncoder
	leases    map[string]*remoteHostLease
	tickets   *hostStreamTicketStore
	authz     *remoteHostAuthorizer
	// leaseFile is the cross-endpoint exclusive control lock.
	leaseFile               *osFileLock
	deviceLookup            func(string) (PairedClientSummary, bool)
	closed                  bool
	securityWatchCancel     context.CancelFunc
	pendingInputReleases    []remoteHostPendingInputRelease
	virtualDisplayID        uint32
	virtualDisplayOwner     string
	virtualDisplayCreatedAt time.Time
	trustPerm               remoteHostTrustPermState
	unlockState             remoteHostUnlockState
}

type remoteHostIndicatorState struct {
	// indicatorMu and inputMu serialize external UI / backend calls strictly
	// outside mu so AppKit main-thread dispatches and native input calls never
	// run while holding mu.
	indicatorMu sync.Mutex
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
	permFlowing map[RemoteHostPermission]bool
}

type remoteHostUnlockState struct {
	// unlockMu serializes auto-unlock attempts so concurrent viewers never
	// double-type credentials into loginwindow.
	unlockMu               sync.Mutex
	unlockLastFailAt       time.Time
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
