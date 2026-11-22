package kongd

import (
	"context"
	"errors"
	"iter"
	"time"
)

// HostCapBackend is the native host-capability implementation. It lives in the
// Kong Server process, which is the only macOS TCC owner for screen recording
// and accessibility. kongd never calls ScreenCaptureKit, AX or CGEvent itself.
type HostCapBackend interface {
	Info(ctx context.Context) (HostCapInfo, error)
	Displays(ctx context.Context) ([]HostCapDisplay, error)
	Windows(ctx context.Context) ([]HostCapWindow, error)
	Capture(ctx context.Context, encoderID string, opts HostCapCaptureOptions) iter.Seq2[HostCapFrame, error]
	RequestKeyframe(ctx context.Context, encoderID string) error
	SendInput(ctx context.Context, events []HostCapInputEvent) error
	Close() error
}

// HostCapPermissionChecker checks and drives macOS privacy prompts from inside
// the server process. Implementations must never prompt on a passive check.
type HostCapPermissionChecker interface {
	Check(p HostCapPermission) (HostCapPermissionState, error)
	Request(ctx context.Context, p HostCapPermission) (HostCapPermissionState, error)
	Guide(ctx context.Context, p HostCapPermission) (HostCapPermissionState, error)
	OpenSettings(p HostCapPermission) error
}

// HostCapIndicatorSummary is what the menu-bar sharing item shows.
type HostCapIndicatorSummary struct {
	Viewers     []string
	Controllers []string
}

// HostCapIndicator is the on-screen sharing indicator with its local stop
// action. Remote media and input are gated on it being ready.
type HostCapIndicator interface {
	Show(ctx context.Context, summary HostCapIndicatorSummary) error
	Update(summary HostCapIndicatorSummary)
	Hide()
}

// HostCapConfirmer asks the logged-in Mac user to confirm a host-level action.
// Remote callers can never satisfy it.
type HostCapConfirmer interface {
	ConfirmLocalAction(ctx context.Context, title, message string) (bool, error)
}

// HostCapEnvironment is the injectable set of host-side hooks. Tests drive it
// with a fixed clock and scripted indicator, lock and secure-input state.
type HostCapEnvironment struct {
	Clock        func() time.Time
	ScreenLocked func() bool
	SecureInput  func() bool
	Indicator    HostCapIndicator
	Confirmer    HostCapConfirmer
	Backend      HostCapBackend
	Permissions  HostCapPermissionChecker
}

// HostCapLocalUIVerifier decides whether a same-user Unix peer is the signed
// Kong.app UI. It must look at the kernel-reported process, never at anything
// the caller supplies.
type HostCapLocalUIVerifier interface {
	VerifyLocalUI(pid int) bool
}

// ErrHostCapNoLocalUI is the default verifier when none is installed.
var ErrHostCapNoLocalUI = errors.New("hostcap: no trusted local UI verifier")
