//go:build darwin && !ios && !android

package hostcapsvc

import (
	"context"
	"errors"
	"iter"
	"strconv"
	"sync"

	"kong/internal/hostcap"
	"kong/internal/kongd"

	"github.com/egoist/mygo/native"
)

type backend struct {
	service hostcap.Service

	mu        sync.Mutex
	outputs   map[hostcap.CaptureOptions]*encodeOutput
	nextID    uint64
	closed    bool
	workers   sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

type encodeOutput struct {
	id          string
	cancel      context.CancelFunc
	subscribers map[*subscriber]struct{}
	terminal    error
}

type subscriber struct {
	id            string
	frames        chan kongd.HostCapFrame
	needsKeyframe bool
}

var _ kongd.HostCapBackend = (*backend)(nil)

func New() (kongd.HostCapBackend, error) {
	service, err := hostcap.New()
	if err != nil {
		return nil, backendError(err)
	}
	return newBackend(service), nil
}

func newBackend(service hostcap.Service) *backend {
	return &backend{service: service, outputs: make(map[hostcap.CaptureOptions]*encodeOutput)}
}

func (b *backend) Info(ctx context.Context) (kongd.HostCapInfo, error) {
	info, err := b.service.Info(ctx)
	return kongd.HostCapInfo(info), backendError(err)
}

func (b *backend) Displays(ctx context.Context) ([]kongd.HostCapDisplay, error) {
	displays, err := b.service.Displays(ctx)
	result := make([]kongd.HostCapDisplay, 0, len(displays))
	for _, display := range displays {
		result = append(result, kongd.HostCapDisplay(display))
	}
	return result, backendError(err)
}

func (b *backend) Windows(ctx context.Context) ([]kongd.HostCapWindow, error) {
	windows, err := b.service.Windows(ctx)
	result := make([]kongd.HostCapWindow, 0, len(windows))
	for _, window := range windows {
		result = append(result, kongd.HostCapWindow(window))
	}
	return result, backendError(err)
}

func (b *backend) Capture(ctx context.Context, encoderID string, opts kongd.HostCapCaptureOptions) iter.Seq2[kongd.HostCapFrame, error] {
	options := hostcap.CaptureOptions{
		Target: hostcap.CaptureTarget(opts.Target), Mode: hostcap.CaptureMode(opts.Mode), Codec: hostcap.Codec(opts.Codec),
		MaxWidth: opts.MaxWidth, MaxHeight: opts.MaxHeight, FPS: opts.FPS, Quality: opts.Quality,
		ShowCursor: opts.ShowCursor, ExcludeKong: opts.ExcludeKong, Preset: opts.Preset,
		CaptureAudio: opts.CaptureAudio, HDR: opts.HDR, Chroma444: opts.Chroma444,
	}
	return func(yield func(kongd.HostCapFrame, error) bool) {
		if ctx.Err() != nil {
			return
		}
		sub := &subscriber{id: encoderID, frames: make(chan kongd.HostCapFrame, 32), needsKeyframe: true}
		out, err := b.subscribe(options, sub)
		if err != nil {
			yield(kongd.HostCapFrame{}, err)
			return
		}
		defer b.unsubscribe(options, out, sub)
		for {
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-sub.frames:
				if ctx.Err() != nil {
					return
				}
				if !ok {
					if out.terminal != nil {
						yield(kongd.HostCapFrame{}, out.terminal)
					}
					return
				}
				if !yield(frame, nil) {
					return
				}
			}
		}
	}
}

func (b *backend) subscribe(opts hostcap.CaptureOptions, sub *subscriber) (*encodeOutput, error) {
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
	go b.runOutput(ctx, opts, out)
	return out, nil
}

func (b *backend) unsubscribe(opts hostcap.CaptureOptions, out *encodeOutput, sub *subscriber) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(out.subscribers, sub)
	if len(out.subscribers) == 0 && b.outputs[opts] == out {
		delete(b.outputs, opts)
		out.cancel()
	}
}

func (b *backend) runOutput(ctx context.Context, opts hostcap.CaptureOptions, out *encodeOutput) {
	defer b.workers.Done()
	defer out.cancel()
	var terminal error
	for frame, err := range b.service.Capture(ctx, out.id, opts) {
		if err != nil {
			terminal = backendError(err)
			break
		}
		value := kongd.HostCapFrame{
			Data: frame.Data, Codec: kongd.HostCapCodec(frame.Codec), Keyframe: frame.Keyframe,
			Width: frame.Width, Height: frame.Height, PTSMicros: frame.PTSMicros, AVCC: frame.AVCC,
		}
		b.mu.Lock()
		if b.outputs[opts] == out && !b.closed {
			for sub := range out.subscribers {
				sub.offer(value)
			}
		}
		b.mu.Unlock()
		if opts.Mode == hostcap.CaptureSnapshot {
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
		close(sub.frames)
	}
}

func (s *subscriber) offer(frame kongd.HostCapFrame) {
	if frame.Codec.IsAudio() {
		// Reserve half of the subscriber buffer strictly for video so audio bursts
		// can never evict or drop video frames.
		if len(s.frames) >= cap(s.frames)/2 {
			return
		}
		select {
		case s.frames <- frame:
		default:
		}
		return
	}
	if frame.Codec.IsVideo() {
		if s.needsKeyframe && !frame.Keyframe {
			return
		}
		select {
		case s.frames <- frame:
			s.needsKeyframe = false
		default:
			s.needsKeyframe = true
		}
		return
	}
	select {
	case <-s.frames:
	default:
	}
	s.frames <- frame
}

func (b *backend) RequestKeyframe(ctx context.Context, encoderID string) error {
	b.mu.Lock()
	var ids []string
	for _, out := range b.outputs {
		for sub := range out.subscribers {
			if sub.id == encoderID {
				ids = append(ids, out.id)
				break
			}
		}
	}
	b.mu.Unlock()
	for _, id := range ids {
		if err := b.service.RequestKeyframe(ctx, id); err != nil {
			return backendError(err)
		}
	}
	return nil
}

func (b *backend) SetBitrate(ctx context.Context, encoderID string, bps int) error {
	b.mu.Lock()
	var ids []string
	for _, out := range b.outputs {
		for sub := range out.subscribers {
			if sub.id == encoderID {
				ids = append(ids, out.id)
				break
			}
		}
	}
	b.mu.Unlock()
	for _, id := range ids {
		if err := b.service.SetBitrate(ctx, id, bps); err != nil {
			return backendError(err)
		}
	}
	return nil
}

func (b *backend) VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error) {
	ok, err := b.service.VerifyPeerProcess(ctx, pid, bundleID, teamID)
	return ok, backendError(err)
}

func (b *backend) SendInput(ctx context.Context, events []kongd.HostCapInputEvent) error {
	input := make([]hostcap.InputEvent, 0, len(events))
	for _, event := range events {
		input = append(input, hostcap.InputEvent(event))
	}
	return backendError(b.service.SendInput(ctx, input))
}

func (b *backend) ReleaseInput() error { return backendError(b.service.ReleaseInput()) }

func (b *backend) GetClipboard(ctx context.Context, lastChangeCount int64) (kongd.HostCapClipboardSnapshot, error) {
	snap, err := b.service.GetClipboard(ctx, lastChangeCount)
	return kongd.HostCapClipboardSnapshot(snap), backendError(err)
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

func (b *backend) CursorState(ctx context.Context, displayID uint32) (kongd.HostCapCursorState, error) {
	st, err := b.service.CursorState(ctx, displayID)
	return kongd.HostCapCursorState(st), backendError(err)
}

func (b *backend) DisplayModes(ctx context.Context, displayID uint32) ([]kongd.HostCapDisplayMode, error) {
	modes, err := b.service.DisplayModes(ctx, displayID)
	out := make([]kongd.HostCapDisplayMode, 0, len(modes))
	for _, m := range modes {
		out = append(out, kongd.HostCapDisplayMode(m))
	}
	return out, backendError(err)
}

func (b *backend) SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error {
	return backendError(b.service.SetDisplayMode(ctx, displayID, width, height, hidpi))
}

func (b *backend) RestoreDisplayModes(ctx context.Context) error {
	return backendError(b.service.RestoreDisplayModes(ctx))
}

func (b *backend) EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (kongd.HostCapDisplay, error) {
	disp, err := b.service.EnsureVirtualDisplay(ctx, width, height, hidpi)
	return kongd.HostCapDisplay(disp), backendError(err)
}

func (b *backend) DestroyVirtualDisplay(ctx context.Context) error {
	return backendError(b.service.DestroyVirtualDisplay(ctx))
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
		b.closeErr = backendError(b.service.Close())
	})
	return b.closeErr
}

func backendError(err error) error {
	var nativeError *native.Error
	if errors.As(err, &nativeError) {
		switch nativeError.Code {
		case kongd.ErrCodePermissionRequired:
			return kongd.HostCapAPIError(nativeError.Code, "Kong Server needs the corresponding macOS privacy permission.")
		case kongd.ErrCodePermissionDenied:
			return kongd.HostCapAPIError(nativeError.Code, "macOS denied screen capture.")
		case kongd.ErrCodeScreenLocked:
			return kongd.HostCapAPIError(nativeError.Code, "The interactive desktop is unavailable or locked.")
		case kongd.ErrCodeSecureInputActive:
			return kongd.HostCapAPIError(nativeError.Code, "macOS secure input is active.")
		case kongd.ErrCodeTargetReadOnly:
			return kongd.HostCapAPIError(nativeError.Code, "The target is protected or does not accept this action.")
		case kongd.ErrCodeTargetNotFound:
			return kongd.HostCapAPIError(nativeError.Code, "The desktop target is no longer available.")
		}
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return kongd.HostCapAPIError(kongd.ErrCodeHostCapUnsupported, "Native host capabilities are unavailable.")
	}
	return err
}
