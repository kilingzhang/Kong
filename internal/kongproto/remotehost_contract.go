package kongproto

import (
	"context"
	"errors"
	"iter"
	"time"
)

// RemoteHostBackend is the native remote-host implementation. It lives in the
// Kong Server process, which is the only macOS TCC owner for screen recording
// and accessibility. kongd never calls ScreenCaptureKit, AX or CGEvent itself.
type RemoteHostBackend interface {
	Info(ctx context.Context) (RemoteHostInfo, error)
	Displays(ctx context.Context) ([]RemoteHostDisplay, error)
	Windows(ctx context.Context) ([]RemoteHostWindow, error)
	// Capture starts an encoder that keeps to limits from its first picture on.
	Capture(ctx context.Context, encoderID string, opts RemoteHostCaptureOptions, limits RemoteHostStreamLimits) iter.Seq2[RemoteHostFrame, error]
	RequestKeyframe(ctx context.Context, encoderID string) error
	SendInput(ctx context.Context, events []RemoteHostInputEvent) error
	Close() error
}

// RemoteHostStreamLimits is what an encoder may use. Zero leaves a value open.
type RemoteHostStreamLimits struct {
	// BitrateBps is what the roads to the viewers carry.
	BitrateBps int
	// MaxFPS and Scale are what the viewers want at most: pictures per second,
	// and the part of the full size.
	MaxFPS int
	Scale  float64
	// RoadFPS and RoadScale are what BitrateBps is good for when the encoder
	// keeps to it by itself. One that is told how fine each picture may be has
	// no use for them.
	RoadFPS   int
	RoadScale float64
}

// RemoteHostStreamLimitsSetter is implemented by backends that change the
// limits of an encoder while it runs.
type RemoteHostStreamLimitsSetter interface {
	SetStreamLimits(ctx context.Context, encoderID string, limits RemoteHostStreamLimits) error
}

// RemoteHostEncoderHolder is implemented by backends whose encoder can wait.
type RemoteHostEncoderHolder interface {
	// HoldEncoder keeps the encoder from starting another picture for d; the
	// one it starts then shows the newest screen. Zero lets it go on at once.
	HoldEncoder(ctx context.Context, encoderID string, d time.Duration) error
}

// RemoteHostDiagnosticsBackend is implemented by backends that report where
// frames and input events were lost or delayed inside the native helper.
type RemoteHostDiagnosticsBackend interface {
	Diagnostics(ctx context.Context, encoderID string) (RemoteHostDiagnostics, error)
}

// RemoteHostPrivacyBackend is implemented by native hosts that support local
// curtain/screen-off privacy modes and host speaker mute while streaming.
type RemoteHostPrivacyBackend interface {
	SetPrivacyMode(ctx context.Context, mode RemoteHostPrivacyMode) (RemoteHostPrivacyState, error)
	SetHostAudioMute(ctx context.Context, muted bool) error
}

// RemoteHostPermissionChecker checks and drives macOS privacy prompts from inside
// the server process. Implementations must never prompt on a passive check.
type RemoteHostPermissionChecker interface {
	Check(p RemoteHostPermission) (RemoteHostPermissionState, error)
	Request(ctx context.Context, p RemoteHostPermission) (RemoteHostPermissionState, error)
	Guide(ctx context.Context, p RemoteHostPermission) (RemoteHostPermissionState, error)
	OpenSettings(p RemoteHostPermission) error
}

// RemoteHostIndicatorSummary is what the menu-bar sharing item shows.
type RemoteHostIndicatorSummary struct {
	Viewers     []string
	Controllers []string
}

// RemoteHostIndicator is the on-screen sharing indicator with its local stop
// action. Remote media and input are gated on it being ready.
type RemoteHostIndicator interface {
	Show(ctx context.Context, summary RemoteHostIndicatorSummary) error
	Update(summary RemoteHostIndicatorSummary)
	Hide()
}

// RemoteHostConfirmer asks the logged-in Mac user to confirm a host-level action.
// Remote callers can never satisfy it.
type RemoteHostConfirmer interface {
	ConfirmLocalAction(ctx context.Context, title, message string) (bool, error)
}

// RemoteHostEnvironment is the injectable set of host-side hooks. Tests drive it
// with a fixed clock and scripted indicator, lock and secure-input state.
type RemoteHostEnvironment struct {
	Clock        func() time.Time
	ScreenLocked func() bool
	SecureInput  func() bool
	// PasswordFor names the program that takes a password typed now, by its
	// path. open says that the one that took it last still shows its window,
	// while it checks the password and has let go of the keyboard.
	PasswordFor func() (program string, open bool)
	Indicator   RemoteHostIndicator
	Confirmer   RemoteHostConfirmer
	Backend     RemoteHostBackend
	Permissions RemoteHostPermissionChecker
}

// RemoteHostLocalUIVerifier decides whether a same-user Unix peer is the signed
// Kong.app UI. It must look at the kernel-reported process, never at anything
// the caller supplies.
type RemoteHostLocalUIVerifier interface {
	VerifyLocalUI(pid int) bool
}

// ErrRemoteHostNoLocalUI is the default verifier when none is installed.
var ErrRemoteHostNoLocalUI = errors.New("remotehost: no trusted local UI verifier")

// Now normalizes the injectable clock.
func (e *RemoteHostEnvironment) Now() time.Time {
	if e != nil && e.Clock != nil {
		return e.Clock()
	}
	return time.Now()
}

func (e *RemoteHostEnvironment) IsScreenLocked() bool {
	return e != nil && e.ScreenLocked != nil && e.ScreenLocked()
}

func (e *RemoteHostEnvironment) IsSecureInput() bool {
	return e != nil && e.SecureInput != nil && e.SecureInput()
}

// SecurityBlock reports why capture or input must stop right now.
// Neither macOS Secure Event Input nor screen lock/sleep interrupts an active
// paired remote-desktop session, so the user can always view, wake, and unlock
// their Mac remotely.
func (e *RemoteHostEnvironment) SecurityBlock() *APIError {
	return nil
}
