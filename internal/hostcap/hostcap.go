package hostcap

import (
	"context"
	"iter"

	"github.com/egoist/mygo/native"
)

//mygo:native
type Service interface {
	Info(ctx context.Context) (Info, error)
	Displays(ctx context.Context) ([]Display, error)
	Windows(ctx context.Context) ([]Window, error)
	Capture(ctx context.Context, encoderID string, opts CaptureOptions) iter.Seq2[Frame, error]
	RequestKeyframe(ctx context.Context, encoderID string) error
	SetBitrate(ctx context.Context, encoderID string, bps int) error
	VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error)
	SendInput(ctx context.Context, events []InputEvent) error
	ReleaseInput() error
	GetClipboard(ctx context.Context, lastChangeCount int64) (ClipboardSnapshot, error)
	SetClipboard(ctx context.Context, text string) error
	SetClipboardImage(ctx context.Context, png []byte) error
	CursorShape(ctx context.Context) (string, error)
	CursorState(ctx context.Context, displayID uint32) (CursorState, error)
	DisplayModes(ctx context.Context, displayID uint32) ([]DisplayMode, error)
	SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error
	RestoreDisplayModes(ctx context.Context) error
	EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (Display, error)
	DestroyVirtualDisplay(ctx context.Context) error
	Security(ctx context.Context) (SecurityState, error)
	Close() error
}

var (
	ErrPermissionRequired = native.NewError("permission_required")
	ErrPermissionDenied   = native.NewError("permission_denied")
	ErrScreenLocked       = native.NewError("screen_locked")
	ErrSecureInputActive  = native.NewError("secure_input_active")
	ErrTargetReadOnly     = native.NewError("target_read_only")
	ErrTargetNotFound     = native.NewError("target_not_found")
)
