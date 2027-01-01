// Package remotehost bridges native macOS screen capture, input injection, and TCC checks.
// Active spec: docs/specs/remote-desktop-and-permissions.md
package remotehost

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
	Capture(ctx context.Context, encoderID string, opts CaptureOptions, limits StreamLimits) iter.Seq2[Frame, error]
	RequestKeyframe(ctx context.Context, encoderID string) error
	// Hold keeps the encoder from starting another picture for so long; the one
	// it starts then shows the newest screen. Zero lets it go on at once.
	Hold(ctx context.Context, encoderID string, ms int) error
	SetStreamLimits(ctx context.Context, encoderID string, limits StreamLimits) error
	SetPrivacyMode(ctx context.Context, mode string) (PrivacyState, error)
	SetHostAudioMute(ctx context.Context, muted bool) error
	VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error)
	SendInput(ctx context.Context, events []InputEvent) error
	// DropFiles drags files of this computer to a place of a display and lets
	// go, as a hand would with the mouse. The files stay where they are when
	// nothing there takes them.
	DropFiles(ctx context.Context, paths []string, displayID uint32, x, y float64) (FileDrop, error)
	Diagnostics(ctx context.Context, encoderID string) (Diagnostics, error)
	ReleaseInput() error
	GetClipboard(ctx context.Context, lastChangeCount int64) (ClipboardSnapshot, error)
	SetClipboard(ctx context.Context, text string) error
	SetClipboardImage(ctx context.Context, png []byte) error
	CursorShape(ctx context.Context) (string, error)
	CursorState(ctx context.Context, displayID uint32) (CursorState, error)
	// TextField tells whether typed text goes into a text field now, and where
	// on the display its next letter shows.
	TextField(ctx context.Context, displayID uint32) (TextField, error)
	// IdleSeconds is how long this computer's keyboard and pointer have been
	// quiet. Input that Kong sends may count as well.
	IdleSeconds(ctx context.Context) (float64, error)
	DisplayModes(ctx context.Context, displayID uint32) ([]DisplayMode, error)
	SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error
	RestoreDisplayModes(ctx context.Context) error
	EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (Display, error)
	DestroyVirtualDisplay(ctx context.Context) error
	Apps(ctx context.Context) ([]AppEntry, error)
	OpenApp(ctx context.Context, bundleID, path string) error
	FocusWindow(ctx context.Context, pid int, windowID, displayID uint32, fit bool) (WindowPlacement, error)
	WindowAction(ctx context.Context, pid int, windowID uint32, action string) error
	WindowSnapshot(ctx context.Context, windowID uint32) ([]byte, error)
	RestoreWindows(ctx context.Context) error
	SetStateDir(ctx context.Context, dir string) error
	SetKeepAwake(ctx context.Context, enabled bool) error
	SaveUnlockPassword(ctx context.Context, account, password string) error
	LoadUnlockPassword(ctx context.Context, account string) (string, error)
	DeleteUnlockPassword(ctx context.Context, account string) error
	UnlockWithPassword(ctx context.Context, password string) error
	LockScreen(ctx context.Context) error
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
	ErrPasswordWrong      = native.NewError("password_wrong")
)
