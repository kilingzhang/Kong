//go:build darwin && !ios && !android

package hostcapsvc

import (
	"context"
	"iter"
	"testing"
	"time"

	"kong/internal/hostcap"
	"kong/internal/kongd"
)

type fakeService struct {
	hostcap.Service
	started   chan string
	stopped   chan string
	keyframes chan string
	closed    bool
}

func (f *fakeService) Capture(ctx context.Context, id string, _ hostcap.CaptureOptions) iter.Seq2[hostcap.Frame, error] {
	return func(yield func(hostcap.Frame, error) bool) {
		f.started <- id
		defer func() { f.stopped <- id }()
		if yield(hostcap.Frame{Data: []byte("frame"), Codec: hostcap.CodecJPEG, Keyframe: true}, nil) {
			<-ctx.Done()
		}
	}
}

func (f *fakeService) RequestKeyframe(_ context.Context, id string) error {
	f.keyframes <- id
	return nil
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
	opts := hostcap.CaptureOptions{Mode: hostcap.CaptureLive, Codec: hostcap.CodecJPEG, Preset: "standard"}
	sub1 := &subscriber{id: "viewer-a", frames: make(chan kongd.HostCapFrame, 1)}
	sub2 := &subscriber{id: "viewer-b", frames: make(chan kongd.HostCapFrame, 1)}
	out, err := b.subscribe(opts, sub1)
	if err != nil {
		t.Fatal(err)
	}
	id := receive(t, fake.started)
	if frame := receive(t, sub1.frames); string(frame.Data) != "frame" {
		t.Fatalf("received %q", frame.Data)
	}
	same, err := b.subscribe(opts, sub2)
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
	sub3 := &subscriber{id: "viewer-c", frames: make(chan kongd.HostCapFrame, 1)}
	other, err := b.subscribe(high, sub3)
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

func TestCaptureIteratorStopsWhenConsumerBreaks(t *testing.T) {
	fake := &fakeService{
		started: make(chan string, 1), stopped: make(chan string, 1),
	}
	b := newBackend(fake)
	t.Cleanup(func() { _ = b.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	gotFrame := false
	for _, err := range b.Capture(ctx, "viewer", kongd.HostCapCaptureOptions{Codec: kongd.HostCapCodecJPEG}) {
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
