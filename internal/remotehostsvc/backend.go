//go:build (darwin || windows || linux) && !ios && !android

package remotehostsvc

import (
	"context"
	"errors"
	"iter"
	"strconv"
	"sync"
	"time"

	"kong/internal/remotehost"

	"github.com/egoist/mygo/native"
	"kong/internal/kongproto"
)

type backend struct {
	service remotehost.Service

	mu        sync.Mutex
	outputs   map[remotehost.CaptureOptions]*encodeOutput
	nextID    uint64
	closed    bool
	workers   sync.WaitGroup
	closeOnce sync.Once
	closeErr  error

	presence presence
}

type encodeOutput struct {
	id              string
	cancel          context.CancelFunc
	subscribers     map[*subscriber]struct{}
	terminal        error
	lastKeyframeReq time.Time
}

type subscriber struct {
	id            string
	video         chan kongproto.RemoteHostFrame
	audio         chan kongproto.RemoteHostFrame
	done          chan struct{}
	needsKeyframe bool
}

var (
	_ kongproto.RemoteHostBackend            = (*backend)(nil)
	_ kongproto.RemoteHostStreamLimitsSetter = (*backend)(nil)
	_ kongproto.RemoteHostEncoderHolder      = (*backend)(nil)
	_ kongproto.RemoteHostDiagnosticsBackend = (*backend)(nil)
	_ kongproto.RemoteHostPrivacyBackend     = (*backend)(nil)
)

func New() (kongproto.RemoteHostBackend, error) {
	service, err := newPlatformService()
	if err != nil {
		return nil, backendError(err)
	}
	return newBackend(service), nil
}

func newBackend(service remotehost.Service) *backend {
	setActiveSecurityService(service)
	return &backend{service: service, outputs: make(map[remotehost.CaptureOptions]*encodeOutput), presence: presence{since: time.Now()}}
}

func (b *backend) Info(ctx context.Context) (kongproto.RemoteHostInfo, error) {
	info, err := b.service.Info(ctx)
	return kongproto.RemoteHostInfo(info), backendError(err)
}

func (b *backend) Displays(ctx context.Context) ([]kongproto.RemoteHostDisplay, error) {
	displays, err := b.service.Displays(ctx)
	result := make([]kongproto.RemoteHostDisplay, 0, len(displays))
	for _, display := range displays {
		result = append(result, kongproto.RemoteHostDisplay(display))
	}
	return result, backendError(err)
}

func (b *backend) Windows(ctx context.Context) ([]kongproto.RemoteHostWindow, error) {
	windows, err := b.service.Windows(ctx)
	result := make([]kongproto.RemoteHostWindow, 0, len(windows))
	for _, window := range windows {
		result = append(result, kongproto.RemoteHostWindow(window))
	}
	return result, backendError(err)
}

func (b *backend) Capture(ctx context.Context, encoderID string, opts kongproto.RemoteHostCaptureOptions, limits kongproto.RemoteHostStreamLimits) iter.Seq2[kongproto.RemoteHostFrame, error] {
	options := remotehost.CaptureOptions{
		Target: remotehost.CaptureTarget(opts.Target), Mode: remotehost.CaptureMode(opts.Mode), Codec: remotehost.Codec(opts.Codec),
		MaxWidth: opts.MaxWidth, MaxHeight: opts.MaxHeight, FPS: opts.FPS, Quality: opts.Quality,
		ShowCursor: opts.ShowCursor, ExcludeKong: opts.ExcludeKong, Preset: opts.Preset,
		CaptureAudio: opts.CaptureAudio, HDR: opts.HDR, Chroma444: opts.Chroma444,
	}
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		if ctx.Err() != nil {
			return
		}
		sub := &subscriber{
			id:            encoderID,
			video:         make(chan kongproto.RemoteHostFrame, 6),
			audio:         make(chan kongproto.RemoteHostFrame, 8),
			done:          make(chan struct{}),
			needsKeyframe: true,
		}
		out, err := b.subscribe(options, remotehost.StreamLimits(limits), sub)
		if err != nil {
			yield(kongproto.RemoteHostFrame{}, err)
			return
		}
		defer b.unsubscribe(options, out, sub)
		drainRemaining := func() bool {
			for {
				select {
				case frame := <-sub.video:
					if !yield(frame, nil) {
						return false
					}
					continue
				default:
				}
				select {
				case frame := <-sub.audio:
					if !yield(frame, nil) {
						return false
					}
					continue
				default:
					return true
				}
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-sub.video:
				if ctx.Err() != nil {
					return
				}
				if !yield(frame, nil) {
					return
				}
				continue
			default:
			}
			select {
			case <-ctx.Done():
				return
			case frame := <-sub.video:
				if ctx.Err() != nil || !yield(frame, nil) {
					return
				}
			case frame := <-sub.audio:
				if ctx.Err() != nil || !yield(frame, nil) {
					return
				}
			case <-sub.done:
				if ctx.Err() != nil {
					return
				}
				if !drainRemaining() {
					return
				}
				if out.terminal != nil {
					yield(kongproto.RemoteHostFrame{}, out.terminal)
				}
				return
			}
		}
	}
}

func (b *backend) subscribe(opts remotehost.CaptureOptions, limits remotehost.StreamLimits, sub *subscriber) (*encodeOutput, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, native.ErrClosed
	}
	if out := b.outputs[opts]; out != nil {
		out.subscribers[sub] = struct{}{}
		return out, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.nextID++
	out := &encodeOutput{
		id: strconv.FormatUint(b.nextID, 10), cancel: cancel,
		subscribers: map[*subscriber]struct{}{sub: {}},
	}
	b.outputs[opts] = out
	b.workers.Add(1)
	go b.runOutput(ctx, opts, limits, out)
	return out, nil
}

func (b *backend) unsubscribe(opts remotehost.CaptureOptions, out *encodeOutput, sub *subscriber) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(out.subscribers, sub)
	if len(out.subscribers) == 0 && b.outputs[opts] == out {
		delete(b.outputs, opts)
		out.cancel()
	}
}

func (b *backend) runOutput(ctx context.Context, opts remotehost.CaptureOptions, limits remotehost.StreamLimits, out *encodeOutput) {
	defer b.workers.Done()
	defer out.cancel()
	var terminal error
	for frame, err := range b.service.Capture(ctx, out.id, opts, limits) {
		if err != nil {
			terminal = backendError(err)
			break
		}
		value := kongproto.RemoteHostFrame{
			Data: frame.Data, Codec: kongproto.RemoteHostCodec(frame.Codec), Keyframe: frame.Keyframe,
			Width: frame.Width, Height: frame.Height, PTSMicros: frame.PTSMicros, AVCC: frame.AVCC,
			Timing: kongproto.RemoteHostPipelineTiming{
				CaptureDelayUs: frame.CaptureDelayUs,
				EncodeDelayUs:  frame.EncodeDelayUs,
			},
		}
		needIDR := false
		b.mu.Lock()
		if b.outputs[opts] == out && !b.closed {
			for sub := range out.subscribers {
				if sub.offer(value) {
					needIDR = true
				}
			}
			if needIDR && time.Since(out.lastKeyframeReq) >= 250*time.Millisecond {
				out.lastKeyframeReq = time.Now()
			} else {
				needIDR = false
			}
		}
		b.mu.Unlock()
		if needIDR {
			outID := out.id
			go func() {
				kCtx, kCancel := context.WithTimeout(ctx, 2*time.Second)
				defer kCancel()
				_ = b.service.RequestKeyframe(kCtx, outID)
			}()
		}
		if opts.Mode == remotehost.CaptureSnapshot {
			break
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.outputs[opts] == out {
		delete(b.outputs, opts)
	}
	out.terminal = terminal
	for sub := range out.subscribers {
		close(sub.done)
	}
}

func (s *subscriber) offer(frame kongproto.RemoteHostFrame) (needIDR bool) {
	if frame.Codec.IsAudio() {
		select {
		case s.audio <- frame:
		default:
			select {
			case <-s.audio:
			default:
			}
			select {
			case s.audio <- frame:
			default:
			}
		}
		return false
	}
	if frame.Codec.IsVideo() {
		if s.needsKeyframe && !frame.Keyframe {
			return false
		}
		select {
		case s.video <- frame:
			s.needsKeyframe = false
			return false
		default:
			if frame.Keyframe {
				for {
					select {
					case <-s.video:
					default:
						goto pushKF
					}
				}
			pushKF:
				select {
				case s.video <- frame:
					s.needsKeyframe = false
					return false
				default:
				}
			}
			s.needsKeyframe = true
			return true
		}
	}
	select {
	case <-s.video:
	default:
	}
	select {
	case s.video <- frame:
	default:
	}
	return false
}

// nativeIDs returns the names under which the native host knows the encoders
// that serve encoderID.
func (b *backend) nativeIDs(encoderID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var ids []string
	for _, out := range b.outputs {
		for sub := range out.subscribers {
			if sub.id == encoderID {
				ids = append(ids, out.id)
				break
			}
		}
	}
	return ids
}

func (b *backend) RequestKeyframe(ctx context.Context, encoderID string) error {
	for _, id := range b.nativeIDs(encoderID) {
		if err := b.service.RequestKeyframe(ctx, id); err != nil {
			return backendError(err)
		}
	}
	return nil
}

func (b *backend) HoldEncoder(ctx context.Context, encoderID string, d time.Duration) error {
	for _, id := range b.nativeIDs(encoderID) {
		if err := b.service.Hold(ctx, id, int((d+time.Millisecond/2)/time.Millisecond)); err != nil {
			return backendError(err)
		}
	}
	return nil
}

func (b *backend) SetStreamLimits(ctx context.Context, encoderID string, limits kongproto.RemoteHostStreamLimits) error {
	for _, id := range b.nativeIDs(encoderID) {
		if err := b.service.SetStreamLimits(ctx, id, remotehost.StreamLimits(limits)); err != nil {
			return backendError(err)
		}
	}
	return nil
}

func (b *backend) SetPrivacyMode(ctx context.Context, mode kongproto.RemoteHostPrivacyMode) (kongproto.RemoteHostPrivacyState, error) {
	st, err := b.service.SetPrivacyMode(ctx, string(mode))
	if err != nil {
		return kongproto.RemoteHostPrivacyState{}, backendError(err)
	}
	modes := make([]kongproto.RemoteHostPrivacyMode, 0, len(st.SupportedModes))
	for _, m := range st.SupportedModes {
		modes = append(modes, kongproto.RemoteHostPrivacyMode(m))
	}
	return kongproto.RemoteHostPrivacyState{
		Mode:           kongproto.RemoteHostPrivacyMode(st.Mode),
		HostMuted:      st.HostMuted,
		SupportedModes: modes,
	}, nil
}

func (b *backend) SetHostAudioMute(ctx context.Context, muted bool) error {
	return backendError(b.service.SetHostAudioMute(ctx, muted))
}

func (b *backend) VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error) {
	ok, err := b.service.VerifyPeerProcess(ctx, pid, bundleID, teamID)
	return ok, backendError(err)
}

func (b *backend) SendInput(ctx context.Context, events []kongproto.RemoteHostInputEvent) error {
	input := make([]remotehost.InputEvent, 0, len(events))
	for _, event := range events {
		input = append(input, remotehost.InputEvent(event))
	}
	return b.asKong(ctx, func() error { return b.service.SendInput(ctx, input) })
}

// DropFiles drops files of this computer on a place of a display.
func (b *backend) DropFiles(ctx context.Context, paths []string, displayID uint32, x, y float64) (kongproto.RemoteHostFileDrop, error) {
	var drop remotehost.FileDrop
	err := b.asKong(ctx, func() error {
		var err error
		drop, err = b.service.DropFiles(ctx, paths, displayID, x, y)
		return err
	})
	return kongproto.RemoteHostFileDrop(drop), err
}

// TextField tells whether typed text goes into a text field now, and where on
// the display its next letter shows.
func (b *backend) TextField(ctx context.Context, displayID uint32) (kongproto.RemoteHostTextField, error) {
	field, err := b.service.TextField(ctx, displayID)
	return kongproto.RemoteHostTextField(field), backendError(err)
}

func (b *backend) ReleaseInput() error { return backendError(b.service.ReleaseInput()) }

func (b *backend) Diagnostics(ctx context.Context, encoderID string) (kongproto.RemoteHostDiagnostics, error) {
	id := encoderID
	if ids := b.nativeIDs(encoderID); len(ids) > 0 {
		id = ids[0]
	}
	diag, err := b.service.Diagnostics(ctx, id)
	if err != nil {
		return kongproto.RemoteHostDiagnostics{}, backendError(err)
	}
	return remoteHostDiagnosticsFromNative(diag), nil
}

// remoteHostDiagnosticsFromNative converts the native snapshot into the
// protocol struct. The nested native types cannot be converted directly.
func remoteHostDiagnosticsFromNative(d remotehost.Diagnostics) kongproto.RemoteHostDiagnostics {
	return kongproto.RemoteHostDiagnostics{
		Capture: kongproto.RemoteHostCaptureDiagnostics{
			SCKFrames:             d.Capture.SCKFrames,
			SCKStatic:             d.Capture.SCKStatic,
			SCKIncomplete:         d.Capture.SCKIncomplete,
			SCKDropped:            d.Capture.SCKDropped,
			SCKReconfigs:          d.Capture.SCKReconfigs,
			SCKErrors:             d.Capture.SCKErrors,
			EncSubmitted:          d.Capture.EncSubmitted,
			EncOutputs:            d.Capture.EncOutputs,
			VTDropped:             d.Capture.VTDropped,
			PreIDRDropped:         d.Capture.PreIDRDropped,
			YieldDropped:          d.Capture.YieldDropped,
			EncRebuilds:           d.Capture.EncRebuilds,
			GateWaitUsLast:        d.Capture.GateWaitUsLast,
			GateWaitUsMax:         d.Capture.GateWaitUsMax,
			SampleGapUsLast:       d.Capture.SampleGapUsLast,
			SampleGapUsMax:        d.Capture.SampleGapUsMax,
			Hardware:              d.Capture.Hardware,
			LowLatencyRateControl: d.Capture.LowLatencyRateControl,
			Codec:                 d.Capture.Codec,
			LastError:             d.Capture.LastError,
		},
		Input: kongproto.RemoteHostInputDiagnostics{
			Batches:          d.Input.Batches,
			Events:           d.Input.Events,
			Rejected:         d.Input.Rejected,
			LockUsMax:        d.Input.LockUsMax,
			WakeUsMax:        d.Input.WakeUsMax,
			FocusUsMax:       d.Input.FocusUsMax,
			HitUsMax:         d.Input.HitUsMax,
			PostUsMax:        d.Input.PostUsMax,
			TotalUsMax:       d.Input.TotalUsMax,
			LastRejectReason: d.Input.LastRejectReason,
		},
		Host: kongproto.RemoteHostHostDiagnostics{
			ThermalState:    d.Host.ThermalState,
			LowPowerMode:    d.Host.LowPowerMode,
			SwapUsedBytes:   d.Host.SwapUsedBytes,
			CompressorBytes: d.Host.CompressorBytes,
			FreeBytes:       d.Host.FreeBytes,
			Load1:           d.Host.Load1,
			Load5:           d.Host.Load5,
			Load15:          d.Host.Load15,
		},
	}
}

func (b *backend) GetClipboard(ctx context.Context, lastChangeCount int64) (kongproto.RemoteHostClipboardSnapshot, error) {
	snap, err := b.service.GetClipboard(ctx, lastChangeCount)
	return kongproto.RemoteHostClipboardSnapshot(snap), backendError(err)
}

func (b *backend) SetClipboard(ctx context.Context, text string) error {
	return backendError(b.service.SetClipboard(ctx, text))
}

func (b *backend) SetClipboardImage(ctx context.Context, png []byte) error {
	return backendError(b.service.SetClipboardImage(ctx, png))
}

func (b *backend) CursorShape(ctx context.Context) (string, error) {
	shape, err := b.service.CursorShape(ctx)
	return shape, backendError(err)
}

func (b *backend) CursorState(ctx context.Context, displayID uint32) (kongproto.RemoteHostCursorState, error) {
	st, err := b.service.CursorState(ctx, displayID)
	return kongproto.RemoteHostCursorState(st), backendError(err)
}

func (b *backend) DisplayModes(ctx context.Context, displayID uint32) ([]kongproto.RemoteHostDisplayMode, error) {
	modes, err := b.service.DisplayModes(ctx, displayID)
	out := make([]kongproto.RemoteHostDisplayMode, 0, len(modes))
	for _, m := range modes {
		out = append(out, kongproto.RemoteHostDisplayMode(m))
	}
	return out, backendError(err)
}

func (b *backend) SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error {
	return backendError(b.service.SetDisplayMode(ctx, displayID, width, height, hidpi))
}

func (b *backend) RestoreDisplayModes(ctx context.Context) error {
	return backendError(b.service.RestoreDisplayModes(ctx))
}

func (b *backend) EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (kongproto.RemoteHostDisplay, error) {
	disp, err := b.service.EnsureVirtualDisplay(ctx, width, height, hidpi)
	return kongproto.RemoteHostDisplay(disp), backendError(err)
}

func (b *backend) DestroyVirtualDisplay(ctx context.Context) error {
	return backendError(b.service.DestroyVirtualDisplay(ctx))
}

func (b *backend) Apps(ctx context.Context) ([]kongproto.RemoteHostApp, error) {
	apps, err := b.service.Apps(ctx)
	out := make([]kongproto.RemoteHostApp, 0, len(apps))
	for _, a := range apps {
		out = append(out, kongproto.RemoteHostApp(a))
	}
	return out, backendError(err)
}

func (b *backend) OpenApp(ctx context.Context, bundleID, path string) error {
	return backendError(b.service.OpenApp(ctx, bundleID, path))
}

func (b *backend) FocusWindow(ctx context.Context, pid int, windowID, displayID uint32, fit bool) (kongproto.RemoteHostWindowPlacement, error) {
	placed, err := b.service.FocusWindow(ctx, pid, windowID, displayID, fit)
	return kongproto.RemoteHostWindowPlacement(placed), backendError(err)
}

func (b *backend) WindowAction(ctx context.Context, pid int, windowID uint32, action string) error {
	return backendError(b.service.WindowAction(ctx, pid, windowID, action))
}

func (b *backend) WindowSnapshot(ctx context.Context, windowID uint32) ([]byte, error) {
	png, err := b.service.WindowSnapshot(ctx, windowID)
	return png, backendError(err)
}

func (b *backend) RestoreWindows(ctx context.Context) error {
	return backendError(b.service.RestoreWindows(ctx))
}

func (b *backend) SetStateDir(ctx context.Context, dir string) error {
	return backendError(b.service.SetStateDir(ctx, dir))
}

func (b *backend) SetKeepAwake(ctx context.Context, enabled bool) error {
	return backendError(b.service.SetKeepAwake(ctx, enabled))
}

func (b *backend) SaveUnlockPassword(ctx context.Context, account, password string) error {
	return backendError(b.service.SaveUnlockPassword(ctx, account, password))
}

func (b *backend) LoadUnlockPassword(ctx context.Context, account string) (string, error) {
	pw, err := b.service.LoadUnlockPassword(ctx, account)
	return pw, backendError(err)
}

func (b *backend) DeleteUnlockPassword(ctx context.Context, account string) error {
	return backendError(b.service.DeleteUnlockPassword(ctx, account))
}

func (b *backend) UnlockWithPassword(ctx context.Context, password string) error {
	return b.asKong(ctx, func() error { return b.service.UnlockWithPassword(ctx, password) })
}

func (b *backend) LockScreen(ctx context.Context) error {
	return backendError(b.service.LockScreen(ctx))
}

func (b *backend) Close() error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		for _, out := range b.outputs {
			out.cancel()
		}
		b.outputs = nil
		b.mu.Unlock()
		b.workers.Wait()
		clearActiveSecurityService(b.service)
		b.closeErr = backendError(b.service.Close())
	})
	return b.closeErr
}

func backendError(err error) error {
	var nativeError *native.Error
	if errors.As(err, &nativeError) {
		switch nativeError.Code {
		case kongproto.ErrCodePermissionRequired:
			return kongproto.RemoteHostAPIError(nativeError.Code, "Kong Server needs screen capture or input permission.")
		case kongproto.ErrCodePermissionDenied:
			return kongproto.RemoteHostAPIError(nativeError.Code, "Screen capture was denied.")
		case kongproto.ErrCodeScreenLocked:
			return kongproto.RemoteHostAPIError(nativeError.Code, "The interactive desktop is unavailable or locked.")
		case kongproto.ErrCodeSecureInputActive:
			return kongproto.RemoteHostAPIError(nativeError.Code, "Secure input is active.")
		case kongproto.ErrCodeTargetReadOnly:
			return kongproto.RemoteHostAPIError(nativeError.Code, "The target is protected or does not accept this action.")
		case kongproto.ErrCodeTargetNotFound:
			return kongproto.RemoteHostAPIError(nativeError.Code, "The desktop target is no longer available.")
		case kongproto.ErrCodePasswordWrong:
			return kongproto.RemoteHostAPIError(nativeError.Code, "The password is wrong.")
		}
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Native remote host is unavailable.")
	}
	return err
}
