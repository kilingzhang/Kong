//go:build !ios && !android

package kongd

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// slowIndicator is a menu bar that is busy with something else.
type slowIndicator struct {
	fakeIndicator
	drawn chan struct{}
}

func (s *slowIndicator) Show(ctx context.Context, summary kongproto.RemoteHostIndicatorSummary) error {
	<-s.drawn
	return s.fakeIndicator.Show(ctx, summary)
}

// atOnce fails the test when fn waits for something.
func atOnce(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s had to wait", what)
	}
}

func TestPicturesAndInputDoNotWaitForTheMenuBar(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	bar := &slowIndicator{drawn: make(chan struct{})}
	env.mgr.env.Indicator = bar
	a := env.desktop(env.mgr, "dd_a")
	ctx := context.Background()

	var session, lease string
	var viewer *remoteHostViewer
	atOnce(t, "a new viewer", func() {
		session = mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}}).SessionID
		viewer = newViewer(env.mgr, session, a)
		if err := env.mgr.AttachViewer(viewer); err != nil {
			t.Error(err)
		}
	})
	atOnce(t, "taking control", func() {
		id, _, err := env.mgr.ControlAcquire(ctx, a, session)
		if err != nil {
			t.Error(err)
		}
		lease = id
	})
	atOnce(t, "a key", func() {
		if err := env.mgr.SendInput(ctx, a, session, lease, []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "a"}}); err != nil {
			t.Error(err)
		}
	})
	atOnce(t, "the pointer", func() {
		if err := env.mgr.SendInputFastMouseMove(ctx, a, session, kongproto.RemoteHostInputEvent{X: 0.5, Y: 0.5}); err != nil {
			t.Error(err)
		}
	})
	atOnce(t, "the status", func() { env.mgr.Status(a) })

	close(bar.drawn)
	names := func() (viewers, controllers, hidden int) {
		bar.mu.Lock()
		defer bar.mu.Unlock()
		return len(bar.summary.Viewers), len(bar.summary.Controllers), bar.hidden
	}
	waitCond(t, 5*time.Second, "the menu bar to name who controls the computer", func() bool {
		viewers, controllers, _ := names()
		return viewers == 1 && controllers == 1
	})
	env.mgr.DetachViewer(viewer)
	waitCond(t, 5*time.Second, "the menu bar to be empty again", func() bool {
		_, _, hidden := names()
		return hidden == 1
	})
}

// slowVirtualDisplay takes its time to remove the display, as macOS does.
type slowVirtualDisplay struct {
	*fakeVirtualDisplayBackend
	removed chan struct{}
}

func (s *slowVirtualDisplay) DestroyVirtualDisplay(ctx context.Context) error {
	<-s.removed
	return s.fakeVirtualDisplayBackend.DestroyVirtualDisplay(ctx)
}

// returningDisplays has the real display back only some looks after Kong's own
// is gone.
type returningDisplays struct {
	*fakeVirtualDisplayBackend
	looks atomic.Int32
}

func (b *returningDisplays) Displays(ctx context.Context) ([]kongproto.RemoteHostDisplay, error) {
	if b.looks.Add(1) < 4 {
		return []kongproto.RemoteHostDisplay{{ID: 9001, Name: "Kong Virtual Display"}}, nil
	}
	return b.fakeVirtualDisplayBackend.Displays(ctx)
}

func TestRemovingTheVirtualDisplayNamesWhatIsThereThen(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.mgr.env.Backend = &returningDisplays{fakeVirtualDisplayBackend: &fakeVirtualDisplayBackend{fakeRemoteHostBackend: env.backend}}
	displays, err := env.mgr.DestroyVirtualDisplay(context.Background(), env.desktop(env.mgr, "dd_a"))
	if err != nil {
		t.Fatal(err)
	}
	if len(displays) != len(env.backend.displays) || displays[0].MadeByKong() {
		t.Fatalf("displays = %+v, want the real ones", displays)
	}
}

func TestNothingWaitsForAVirtualDisplayToGo(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	vb := &slowVirtualDisplay{fakeVirtualDisplayBackend: &fakeVirtualDisplayBackend{fakeRemoteHostBackend: env.backend}, removed: make(chan struct{})}
	env.mgr.env.Backend = vb
	a := env.desktop(env.mgr, "dd_a")
	ctx := context.Background()
	if _, err := env.mgr.EnsureVirtualDisplay(ctx, a, 800, 1200, true); err != nil {
		t.Fatal(err)
	}
	env.clock.Advance(virtualDisplayGrace)
	atOnce(t, "the status", func() { env.mgr.Status(a) })
	atOnce(t, "a new stream", func() {
		mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	})

	// A display that is asked for meanwhile is a new one, and stays.
	made := make(chan error, 1)
	go func() {
		_, err := env.mgr.EnsureVirtualDisplay(ctx, a, 1200, 800, true)
		made <- err
	}()
	close(vb.removed)
	if err := <-made; err != nil {
		t.Fatal(err)
	}
	env.mgr.postStateChange()
	env.mgr.virtualDisplay.calls.Lock()
	defer env.mgr.virtualDisplay.calls.Unlock()
	vb.mu.Lock()
	defer vb.mu.Unlock()
	if vb.dispID == 0 {
		t.Fatalf("the new display was removed: made %d, removed %d", vb.ensured, vb.destroyed)
	}
}

func TestADisplayThatIsNotNamedIsTheMainOne(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display"}})
	cfg, ok := env.mgr.EncoderConfig(res.SessionID)
	displays, err := env.backend.Displays(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := kongproto.MainRemoteHostDisplay(displays, 0)
	if !ok || cfg.DisplayID == 0 || cfg.DisplayID != want.ID {
		t.Fatalf("shows display %d, want %d", cfg.DisplayID, want.ID)
	}
}

func TestAReplacedSessionDoesNotCountTowardsTheLimit(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	a := env.desktop(env.mgr, "dd_a")
	opts := kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}}
	var last string
	for range remoteHostMaxPerSubject {
		last = mustStart(t, env.mgr, a, opts).SessionID
	}
	if _, err := env.mgr.StartCapture(context.Background(), a, opts); err == nil {
		t.Fatal("one session too many began")
	}
	opts.Replaces = last
	mustStart(t, env.mgr, a, opts)
}
