//go:build windows

package remotehostsvc

import (
	"cmp"
	"context"
	"errors"
	"iter"

	"kong/internal/remotehost"
	"kong/internal/remotehost/winhost"
)

func newPlatformService() (remotehost.Service, error) {
	svc, err := winhost.NewService()
	if err != nil {
		return nil, err
	}
	return &winHostAdapter{svc: svc}, nil
}

type winHostAdapter struct {
	svc winhost.Service
}

func (w *winHostAdapter) Info(ctx context.Context) (remotehost.Info, error) {
	info, err := w.svc.Info(ctx)
	return remotehost.Info(info), err
}

func (w *winHostAdapter) Displays(ctx context.Context) ([]remotehost.Display, error) {
	displays, err := w.svc.Displays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.Display, len(displays))
	for i, d := range displays {
		out[i] = remotehost.Display(d)
	}
	return out, nil
}

func (w *winHostAdapter) Windows(ctx context.Context) ([]remotehost.Window, error) {
	windows, err := w.svc.Windows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.Window, len(windows))
	for i, win := range windows {
		out[i] = remotehost.Window(win)
	}
	return out, nil
}

func (w *winHostAdapter) Capture(ctx context.Context, encoderID string, opts remotehost.CaptureOptions, limits remotehost.StreamLimits) iter.Seq2[remotehost.Frame, error] {
	wOpts := winhost.CaptureOptions{
		Target:       winhost.CaptureTarget(opts.Target),
		Mode:         winhost.CaptureMode(opts.Mode),
		Codec:        winhost.Codec(opts.Codec),
		MaxWidth:     opts.MaxWidth,
		MaxHeight:    opts.MaxHeight,
		FPS:          opts.FPS,
		Quality:      opts.Quality,
		ShowCursor:   opts.ShowCursor,
		ExcludeKong:  opts.ExcludeKong,
		Preset:       opts.Preset,
		CaptureAudio: opts.CaptureAudio,
		HDR:          opts.HDR,
		Chroma444:    opts.Chroma444,
	}
	return func(yield func(remotehost.Frame, error) bool) {
		for frame, err := range w.svc.Capture(ctx, encoderID, wOpts, winhost.StreamLimits(limits)) {
			if err != nil {
				yield(remotehost.Frame{}, err)
				return
			}
			converted := remotehost.Frame{
				Data:           frame.Data,
				Codec:          remotehost.Codec(frame.Codec),
				Keyframe:       frame.Keyframe,
				Width:          frame.Width,
				Height:         frame.Height,
				PTSMicros:      frame.PTSMicros,
				AVCC:           frame.AVCC,
				CaptureDelayUs: frame.CaptureDelayUs,
				EncodeDelayUs:  frame.EncodeDelayUs,
			}
			if !yield(converted, nil) {
				return
			}
		}
	}
}

func (w *winHostAdapter) RequestKeyframe(ctx context.Context, encoderID string) error {
	return w.svc.RequestKeyframe(ctx, encoderID)
}

func (w *winHostAdapter) Hold(ctx context.Context, encoderID string, ms int) error {
	return w.svc.Hold(ctx, encoderID, ms)
}

func (w *winHostAdapter) SetStreamLimits(ctx context.Context, encoderID string, limits remotehost.StreamLimits) error {
	return w.svc.SetStreamLimits(ctx, encoderID, winhost.StreamLimits(limits))
}

func (w *winHostAdapter) SetPrivacyMode(ctx context.Context, mode string) (remotehost.PrivacyState, error) {
	st, err := w.svc.SetPrivacyMode(ctx, mode)
	return remotehost.PrivacyState(st), err
}

func (w *winHostAdapter) SetHostAudioMute(ctx context.Context, muted bool) error {
	return w.svc.SetHostAudioMute(ctx, muted)
}

func (w *winHostAdapter) VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error) {
	return w.svc.VerifyPeerProcess(ctx, pid, bundleID, teamID)
}

func (w *winHostAdapter) SendInput(ctx context.Context, events []remotehost.InputEvent) error {
	in := make([]winhost.InputEvent, len(events))
	for i, ev := range events {
		in[i] = winhost.InputEvent(ev)
	}
	return w.svc.SendInput(ctx, in)
}

// Diagnostics tells which encoder makes the pictures, and how much input went
// to a window that takes none from Kong. Windows counts nothing else yet; those
// counters stay at zero.
func (w *winHostAdapter) Diagnostics(ctx context.Context, encoderID string) (remotehost.Diagnostics, error) {
	enc, err := w.svc.Encoder(ctx, encoderID)
	input, inputErr := w.svc.InputCount(ctx)
	return remotehost.Diagnostics{
		Capture: remotehost.CaptureDiagnostics{
			Codec: string(enc.Codec), Hardware: enc.Hardware, EncOutputs: enc.Pictures, LastError: enc.Refused,
		},
		Input: remotehost.InputDiagnostics{Rejected: input.Refused, LastRejectReason: input.Why},
	}, cmp.Or(err, inputErr)
}

// Reach tells whether Kong's helper answers, and whether the screen shows
// something that nothing but the helper gets at.
func (w *winHostAdapter) Reach(ctx context.Context) (ready, needed bool, err error) {
	st, err := w.svc.Reach(ctx)
	return st.Ready, st.Needed, err
}

func (w *winHostAdapter) ReleaseInput() error {
	return w.svc.ReleaseInput()
}

func (w *winHostAdapter) GetClipboard(ctx context.Context, lastChangeCount int64) (remotehost.ClipboardSnapshot, error) {
	snap, err := w.svc.GetClipboard(ctx, lastChangeCount)
	return remotehost.ClipboardSnapshot(snap), err
}

func (w *winHostAdapter) SetClipboard(ctx context.Context, text string) error {
	return w.svc.SetClipboard(ctx, text)
}

func (w *winHostAdapter) SetClipboardImage(ctx context.Context, png []byte) error {
	return w.svc.SetClipboardImage(ctx, png)
}

func (w *winHostAdapter) CursorShape(ctx context.Context) (string, error) {
	return w.svc.CursorShape(ctx)
}

func (w *winHostAdapter) CursorState(ctx context.Context, displayID uint32) (remotehost.CursorState, error) {
	st, err := w.svc.CursorState(ctx, displayID)
	return remotehost.CursorState(st), err
}

func (w *winHostAdapter) DisplayModes(ctx context.Context, displayID uint32) ([]remotehost.DisplayMode, error) {
	modes, err := w.svc.DisplayModes(ctx, displayID)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.DisplayMode, len(modes))
	for i, m := range modes {
		out[i] = remotehost.DisplayMode(m)
	}
	return out, nil
}

func (w *winHostAdapter) SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error {
	return w.svc.SetDisplayMode(ctx, displayID, width, height, hidpi)
}

func (w *winHostAdapter) RestoreDisplayModes(ctx context.Context) error {
	return w.svc.RestoreDisplayModes(ctx)
}

func (w *winHostAdapter) EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (remotehost.Display, error) {
	disp, err := w.svc.EnsureVirtualDisplay(ctx, width, height, hidpi)
	return remotehost.Display(disp), err
}

func (w *winHostAdapter) DestroyVirtualDisplay(ctx context.Context) error {
	return w.svc.DestroyVirtualDisplay(ctx)
}

func (w *winHostAdapter) Apps(ctx context.Context) ([]remotehost.AppEntry, error) {
	apps, err := w.svc.Apps(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.AppEntry, len(apps))
	for i, a := range apps {
		out[i] = remotehost.AppEntry(a)
	}
	return out, nil
}

func (w *winHostAdapter) OpenApp(ctx context.Context, bundleID, path string) error {
	return w.svc.OpenApp(ctx, bundleID, path)
}

func (w *winHostAdapter) FocusWindow(ctx context.Context, pid int, windowID, displayID uint32, fit bool) (remotehost.WindowPlacement, error) {
	p, err := w.svc.FocusWindow(ctx, pid, windowID, displayID, fit)
	return remotehost.WindowPlacement(p), err
}

func (w *winHostAdapter) WindowAction(ctx context.Context, pid int, windowID uint32, action string) error {
	return w.svc.WindowAction(ctx, pid, windowID, action)
}

func (w *winHostAdapter) WindowSnapshot(ctx context.Context, windowID uint32) ([]byte, error) {
	return w.svc.WindowSnapshot(ctx, windowID)
}

func (w *winHostAdapter) TextField(ctx context.Context, displayID uint32) (remotehost.TextField, error) {
	displays, err := w.svc.Displays(ctx)
	if err != nil {
		return remotehost.TextField{}, err
	}
	caret, ok := systemCaret()
	if !ok {
		return remotehost.TextField{}, nil
	}
	for _, d := range displays {
		if d.ID != displayID && (displayID != 0 || !d.IsMain) || d.Width <= 0 || d.Height <= 0 {
			continue
		}
		x, y := (caret.x-d.X)/float64(d.Width), (caret.y-d.Y)/float64(d.Height)
		if x >= 0 && x <= 1 && y >= 0 && y <= 1 {
			return remotehost.TextField{Editable: true, HasSpot: true, X: x, Y: y}, nil
		}
	}
	return remotehost.TextField{Editable: true}, nil
}

func (w *winHostAdapter) DropFiles(context.Context, []string, uint32, float64, float64) (remotehost.FileDrop, error) {
	return remotehost.FileDrop{}, errors.ErrUnsupported
}

func (w *winHostAdapter) IdleSeconds(context.Context) (float64, error) {
	return secondsSinceInput()
}

func (w *winHostAdapter) RestoreWindows(ctx context.Context) error {
	return w.svc.RestoreWindows(ctx)
}

func (w *winHostAdapter) SetStateDir(ctx context.Context, dir string) error {
	return w.svc.SetStateDir(ctx, dir)
}

func (w *winHostAdapter) SetKeepAwake(ctx context.Context, enabled bool) error {
	return w.svc.SetKeepAwake(ctx, enabled)
}

func (w *winHostAdapter) SaveUnlockPassword(ctx context.Context, account, password string) error {
	return w.svc.SaveUnlockPassword(ctx, account, password)
}

func (w *winHostAdapter) LoadUnlockPassword(ctx context.Context, account string) (string, error) {
	return w.svc.LoadUnlockPassword(ctx, account)
}

func (w *winHostAdapter) DeleteUnlockPassword(ctx context.Context, account string) error {
	return w.svc.DeleteUnlockPassword(ctx, account)
}

func (w *winHostAdapter) UnlockWithPassword(ctx context.Context, password string) error {
	return w.svc.UnlockWithPassword(ctx, password)
}

func (w *winHostAdapter) LockScreen(ctx context.Context) error {
	return w.svc.LockScreen(ctx)
}

func (w *winHostAdapter) Security(ctx context.Context) (remotehost.SecurityState, error) {
	st, err := w.svc.Security(ctx)
	return remotehost.SecurityState(st), err
}

func (w *winHostAdapter) Close() error {
	return w.svc.Close()
}
