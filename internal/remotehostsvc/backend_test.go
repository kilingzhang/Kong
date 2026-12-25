//go:build (darwin || windows) && !ios && !android

package remotehostsvc

import (
	"context"
	"fmt"
	"iter"
	"strconv"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/remotehost"
)

type fakeService struct {
	remotehost.Service
	started   chan string
	stopped   chan string
	keyframes chan string
	holds     chan string
	limits    remotehost.StreamLimits // what the last encoder started with
	closed    bool
}

func (f *fakeService) Capture(ctx context.Context, id string, _ remotehost.CaptureOptions, limits remotehost.StreamLimits) iter.Seq2[remotehost.Frame, error] {
	return func(yield func(remotehost.Frame, error) bool) {
		f.limits = limits
		f.started <- id
		defer func() { f.stopped <- id }()
		if yield(remotehost.Frame{Data: []byte("frame"), Codec: remotehost.CodecJPEG, Keyframe: true}, nil) {
			<-ctx.Done()
		}
	}
}

func (f *fakeService) RequestKeyframe(_ context.Context, id string) error {
	f.keyframes <- id
	return nil
}

func (f *fakeService) Hold(_ context.Context, id string, ms int) error {
	f.holds <- fmt.Sprintf("%s for %d ms", id, ms)
	return nil
}

func (f *fakeService) Diagnostics(_ context.Context, id string) (remotehost.Diagnostics, error) {
	frames, err := strconv.ParseInt(id, 10, 64)
	return remotehost.Diagnostics{Capture: remotehost.CaptureDiagnostics{SCKFrames: frames}}, err
}

func (f *fakeService) Close() error {
	f.closed = true
	return nil
}

func TestEncoderRefcounts(t *testing.T) {
	fake := &fakeService{
		started: make(chan string, 3), stopped: make(chan string, 3), keyframes: make(chan string, 3),
	}
	b := newBackend(fake)
	t.Cleanup(func() { _ = b.Close() })
	ctx := t.Context()
	opts := remotehost.CaptureOptions{Mode: remotehost.CaptureLive, Codec: remotehost.CodecJPEG, Preset: "standard"}
	sub1 := &subscriber{id: "viewer-a", video: make(chan kongproto.RemoteHostFrame, 1), done: make(chan struct{})}
	sub2 := &subscriber{id: "viewer-b", video: make(chan kongproto.RemoteHostFrame, 1), done: make(chan struct{})}
	limits := remotehost.StreamLimits{BitrateBps: 1_500_000, MaxFPS: 60, Scale: 1, RoadFPS: 45, RoadScale: 0.75}
	out, err := b.subscribe(opts, limits, sub1)
	if err != nil {
		t.Fatal(err)
	}
	id := receive(t, fake.started)
	if fake.limits != limits {
		t.Fatalf("the encoder started with %+v, want %+v", fake.limits, limits)
	}
	if frame := receive(t, sub1.video); string(frame.Data) != "frame" {
		t.Fatalf("received %q", frame.Data)
	}
	same, err := b.subscribe(opts, limits, sub2)
	if err != nil || same != out {
		t.Fatalf("second subscription created a new encoder: %v", err)
	}
	if err := b.RequestKeyframe(ctx, "viewer-b"); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, fake.keyframes); got != id {
		t.Fatalf("requested keyframe on %q, want %q", got, id)
	}
	high := opts
	high.Preset = "high"
	sub3 := &subscriber{id: "viewer-c", video: make(chan kongproto.RemoteHostFrame, 1), done: make(chan struct{})}
	other, err := b.subscribe(high, limits, sub3)
	if err != nil || other == out {
		t.Fatalf("distinct preset did not create an encoder: %v", err)
	}
	otherID := receive(t, fake.started)
	if otherID == id {
		t.Fatal("distinct preset shares the native encoder ID")
	}
	b.unsubscribe(opts, out, sub1)
	b.mu.Lock()
	stillUsingOut := b.outputs[opts] == out && len(out.subscribers) == 1
	b.mu.Unlock()
	if !stillUsingOut {
		t.Fatal("first detachment removed the shared encoder")
	}
	b.unsubscribe(opts, out, sub2)
	if got := receive(t, fake.stopped); got != id {
		t.Fatalf("stopped encoder %q, want %q", got, id)
	}
	if err := b.Close(); err != nil || !fake.closed {
		t.Fatalf("close did not close native service: %v", err)
	}
	if got := receive(t, fake.stopped); got != otherID {
		t.Fatalf("close stopped encoder %q, want %q", got, otherID)
	}
}

// The native host knows its encoders by names of its own.
func TestCallsReachTheEncoderOfAViewer(t *testing.T) {
	fake := &fakeService{
		started: make(chan string, 2), stopped: make(chan string, 2), holds: make(chan string, 2),
	}
	b := newBackend(fake)
	t.Cleanup(func() { _ = b.Close() })
	ctx := t.Context()
	var ids []string
	for i, preset := range []string{"standard", "high"} {
		sub := &subscriber{id: fmt.Sprintf("viewer-%d", i), video: make(chan kongproto.RemoteHostFrame, 1), done: make(chan struct{})}
		if _, err := b.subscribe(remotehost.CaptureOptions{Mode: remotehost.CaptureLive, Codec: remotehost.CodecJPEG, Preset: preset}, remotehost.StreamLimits{}, sub); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, receive(t, fake.started))
	}
	for i, id := range ids {
		viewer := fmt.Sprintf("viewer-%d", i)
		if err := b.HoldEncoder(ctx, viewer, 12_600*time.Microsecond); err != nil {
			t.Fatal(err)
		}
		if got, want := receive(t, fake.holds), id+" for 13 ms"; got != want {
			t.Errorf("held %q, want %q", got, want)
		}
		diag, err := b.Diagnostics(ctx, viewer)
		if err != nil {
			t.Fatal(err)
		}
		if got := strconv.FormatInt(diag.Capture.SCKFrames, 10); got != id {
			t.Errorf("diagnostics of encoder %s, want %s", got, id)
		}
	}
	if err := b.HoldEncoder(ctx, "nobody", time.Second); err != nil || len(fake.holds) != 0 {
		t.Errorf("a hold for nobody reached %d encoders: %v", len(fake.holds), err)
	}
}

func TestCaptureIteratorStopsWhenConsumerBreaks(t *testing.T) {
	fake := &fakeService{
		started: make(chan string, 1), stopped: make(chan string, 1),
	}
	b := newBackend(fake)
	t.Cleanup(func() { _ = b.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	gotFrame := false
	for _, err := range b.Capture(ctx, "viewer", kongproto.RemoteHostCaptureOptions{Codec: kongproto.RemoteHostCodecJPEG}, kongproto.RemoteHostStreamLimits{}) {
		if err != nil {
			t.Fatal(err)
		}
		gotFrame = true
		break
	}
	if !gotFrame || receive(t, fake.started) != receive(t, fake.stopped) {
		t.Fatal("ending iteration did not stop native capture")
	}
}

func receive[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for encoder activity")
		var zero T
		return zero
	}
}

type burstVideoService struct {
	remotehost.Service
	keyframes chan string
}

func (f *burstVideoService) Capture(ctx context.Context, _ string, _ remotehost.CaptureOptions, _ remotehost.StreamLimits) iter.Seq2[remotehost.Frame, error] {
	return func(yield func(remotehost.Frame, error) bool) {
		if !yield(remotehost.Frame{Data: []byte("idr"), Codec: remotehost.CodecHEVC, Keyframe: true}, nil) {
			return
		}
		// Emit 2 P-frames while subscriber's 1-slot buffer is still full -> triggers overflow!
		_ = yield(remotehost.Frame{Data: []byte("p1"), Codec: remotehost.CodecHEVC, Keyframe: false}, nil)
		<-ctx.Done()
	}
}

func (f *burstVideoService) RequestKeyframe(_ context.Context, id string) error {
	select {
	case f.keyframes <- id:
	default:
	}
	return nil
}

func (f *burstVideoService) Close() error { return nil }

func TestVideoSubscriberOverflowRequestsKeyframe(t *testing.T) {
	svc := &burstVideoService{keyframes: make(chan string, 4)}
	b := newBackend(svc)
	t.Cleanup(func() { _ = b.Close() })

	opts := remotehost.CaptureOptions{Mode: remotehost.CaptureLive, Codec: remotehost.CodecHEVC, Preset: "high"}
	// 1-slot channel that we intentionally do not drain so the 2nd frame overflows.
	sub := &subscriber{id: "slow-viewer", video: make(chan kongproto.RemoteHostFrame, 1), done: make(chan struct{}), needsKeyframe: true}
	out, err := b.subscribe(opts, remotehost.StreamLimits{}, sub)
	if err != nil {
		t.Fatal(err)
	}
	if gotID := receive(t, svc.keyframes); gotID != out.id {
		t.Fatalf("expected overflow to request keyframe on %q, got %q", out.id, gotID)
	}
}
