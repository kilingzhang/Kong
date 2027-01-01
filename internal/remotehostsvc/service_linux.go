//go:build linux && !android

package remotehostsvc

import (
	"context"
	"errors"
	"iter"

	"kong/internal/remotehost"
	"kong/internal/remotehost/linuxhost"
)

func newPlatformService() (remotehost.Service, error) {
	svc, err := linuxhost.New()
	if err != nil {
		return nil, err
	}
	return &linuxHostAdapter{svc: svc}, nil
}

type linuxHostAdapter struct {
	svc linuxhost.Service
}

func (l *linuxHostAdapter) Info(ctx context.Context) (remotehost.Info, error) {
	info, err := l.svc.Info(ctx)
	return remotehost.Info(info), err
}

func (l *linuxHostAdapter) Displays(ctx context.Context) ([]remotehost.Display, error) {
	displays, err := l.svc.Displays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.Display, len(displays))
	for i, d := range displays {
		out[i] = remotehost.Display(d)
	}
	return out, nil
}

func (l *linuxHostAdapter) Windows(ctx context.Context) ([]remotehost.Window, error) {
	windows, err := l.svc.Windows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.Window, len(windows))
	for i, w := range windows {
		out[i] = remotehost.Window(w)
	}
	return out, nil
}

func (l *linuxHostAdapter) Capture(ctx context.Context, encoderID string, opts remotehost.CaptureOptions, limits remotehost.StreamLimits) iter.Seq2[remotehost.Frame, error] {
	lOpts := linuxhost.CaptureOptions{
		Target:       linuxhost.CaptureTarget(opts.Target),
		Mode:         linuxhost.CaptureMode(opts.Mode),
		Codec:        linuxhost.Codec(opts.Codec),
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
		for frame, err := range l.svc.Capture(ctx, encoderID, lOpts, linuxhost.StreamLimits(limits)) {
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

func (l *linuxHostAdapter) RequestKeyframe(ctx context.Context, encoderID string) error {
	return l.svc.RequestKeyframe(ctx, encoderID)
}

func (l *linuxHostAdapter) Hold(ctx context.Context, encoderID string, ms int) error {
	return l.svc.Hold(ctx, encoderID, ms)
}

func (l *linuxHostAdapter) SetStreamLimits(ctx context.Context, encoderID string, limits remotehost.StreamLimits) error {
	return l.svc.SetStreamLimits(ctx, encoderID, linuxhost.StreamLimits(limits))
}

func (l *linuxHostAdapter) SetPrivacyMode(ctx context.Context, mode string) (remotehost.PrivacyState, error) {
	st, err := l.svc.SetPrivacyMode(ctx, mode)
	return remotehost.PrivacyState(st), err
}

func (l *linuxHostAdapter) SetHostAudioMute(ctx context.Context, muted bool) error {
	return l.svc.SetHostAudioMute(ctx, muted)
}

func (l *linuxHostAdapter) VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error) {
	return l.svc.VerifyPeerProcess(ctx, pid, bundleID, teamID)
}

func (l *linuxHostAdapter) SendInput(ctx context.Context, events []remotehost.InputEvent) error {
	in := make([]linuxhost.InputEvent, len(events))
	for i, ev := range events {
		in[i] = linuxhost.InputEvent(ev)
	}
	return l.svc.SendInput(ctx, in)
}

// Diagnostics has no Linux implementation yet; the counters stay at zero.
func (l *linuxHostAdapter) Diagnostics(context.Context, string) (remotehost.Diagnostics, error) {
	return remotehost.Diagnostics{}, nil
}

func (l *linuxHostAdapter) ReleaseInput() error {
	return l.svc.ReleaseInput()
}

func (l *linuxHostAdapter) GetClipboard(ctx context.Context, lastChangeCount int64) (remotehost.ClipboardSnapshot, error) {
	snap, err := l.svc.GetClipboard(ctx, lastChangeCount)
	return remotehost.ClipboardSnapshot(snap), err
}

func (l *linuxHostAdapter) SetClipboard(ctx context.Context, text string) error {
	return l.svc.SetClipboard(ctx, text)
}

func (l *linuxHostAdapter) SetClipboardImage(ctx context.Context, png []byte) error {
	return l.svc.SetClipboardImage(ctx, png)
}

func (l *linuxHostAdapter) CursorShape(ctx context.Context) (string, error) {
	return l.svc.CursorShape(ctx)
}

func (l *linuxHostAdapter) CursorState(ctx context.Context, displayID uint32) (remotehost.CursorState, error) {
	st, err := l.svc.CursorState(ctx, displayID)
	return remotehost.CursorState(st), err
}

func (l *linuxHostAdapter) DisplayModes(ctx context.Context, displayID uint32) ([]remotehost.DisplayMode, error) {
	modes, err := l.svc.DisplayModes(ctx, displayID)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.DisplayMode, len(modes))
	for i, m := range modes {
		out[i] = remotehost.DisplayMode(m)
	}
	return out, nil
}

func (l *linuxHostAdapter) SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error {
	return l.svc.SetDisplayMode(ctx, displayID, width, height, hidpi)
}

func (l *linuxHostAdapter) RestoreDisplayModes(ctx context.Context) error {
	return l.svc.RestoreDisplayModes(ctx)
}

func (l *linuxHostAdapter) EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (remotehost.Display, error) {
	disp, err := l.svc.EnsureVirtualDisplay(ctx, width, height, hidpi)
	return remotehost.Display(disp), err
}

func (l *linuxHostAdapter) DestroyVirtualDisplay(ctx context.Context) error {
	return l.svc.DestroyVirtualDisplay(ctx)
}

func (l *linuxHostAdapter) Apps(ctx context.Context) ([]remotehost.AppEntry, error) {
	apps, err := l.svc.Apps(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remotehost.AppEntry, len(apps))
	for i, a := range apps {
		out[i] = remotehost.AppEntry(a)
	}
	return out, nil
}

func (l *linuxHostAdapter) OpenApp(ctx context.Context, bundleID, path string) error {
	return l.svc.OpenApp(ctx, bundleID, path)
}

func (l *linuxHostAdapter) FocusWindow(ctx context.Context, pid int, windowID, displayID uint32, fit bool) (remotehost.WindowPlacement, error) {
	p, err := l.svc.FocusWindow(ctx, pid, windowID, displayID, fit)
	return remotehost.WindowPlacement(p), err
}

func (l *linuxHostAdapter) WindowAction(ctx context.Context, pid int, windowID uint32, action string) error {
	return l.svc.WindowAction(ctx, pid, windowID, action)
}

func (l *linuxHostAdapter) WindowSnapshot(ctx context.Context, windowID uint32) ([]byte, error) {
	return l.svc.WindowSnapshot(ctx, windowID)
}

func (l *linuxHostAdapter) TextField(context.Context, uint32) (remotehost.TextField, error) {
	return remotehost.TextField{}, errors.ErrUnsupported
}

func (l *linuxHostAdapter) DropFiles(context.Context, []string, uint32, float64, float64) (remotehost.FileDrop, error) {
	return remotehost.FileDrop{}, errors.ErrUnsupported
}

func (l *linuxHostAdapter) IdleSeconds(context.Context) (float64, error) {
	return 0, errors.ErrUnsupported
}

func (l *linuxHostAdapter) RestoreWindows(ctx context.Context) error {
	return l.svc.RestoreWindows(ctx)
}

func (l *linuxHostAdapter) SetStateDir(ctx context.Context, dir string) error {
	return l.svc.SetStateDir(ctx, dir)
}

func (l *linuxHostAdapter) SetKeepAwake(ctx context.Context, enabled bool) error {
	return l.svc.SetKeepAwake(ctx, enabled)
}

func (l *linuxHostAdapter) SaveUnlockPassword(ctx context.Context, account, password string) error {
	return l.svc.SaveUnlockPassword(ctx, account, password)
}

func (l *linuxHostAdapter) LoadUnlockPassword(ctx context.Context, account string) (string, error) {
	return l.svc.LoadUnlockPassword(ctx, account)
}

func (l *linuxHostAdapter) DeleteUnlockPassword(ctx context.Context, account string) error {
	return l.svc.DeleteUnlockPassword(ctx, account)
}

func (l *linuxHostAdapter) UnlockWithPassword(ctx context.Context, password string) error {
	return l.svc.UnlockWithPassword(ctx, password)
}

func (l *linuxHostAdapter) LockScreen(ctx context.Context) error {
	return l.svc.LockScreen(ctx)
}

func (l *linuxHostAdapter) Security(ctx context.Context) (remotehost.SecurityState, error) {
	st, err := l.svc.Security(ctx)
	return remotehost.SecurityState(st), err
}

func (l *linuxHostAdapter) Close() error {
	return l.svc.Close()
}
