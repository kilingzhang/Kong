//go:build !ios && !android

package kongd

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// blockingReleaseBackend records the order of native input calls and blocks
// ReleaseInput until the test lets it finish.
type blockingReleaseBackend struct {
	*fakeRemoteHostBackend
	started chan struct{}
	unblock chan struct{}
	once    sync.Once

	mu    sync.Mutex
	order []string
}

func (b *blockingReleaseBackend) ReleaseInput() error {
	b.once.Do(func() { close(b.started) })
	<-b.unblock
	b.mu.Lock()
	b.order = append(b.order, "release")
	b.mu.Unlock()
	return nil
}

func (b *blockingReleaseBackend) SendInput(ctx context.Context, events []RemoteHostInputEvent) error {
	b.mu.Lock()
	b.order = append(b.order, "input")
	b.mu.Unlock()
	return b.fakeRemoteHostBackend.SendInput(ctx, events)
}

func (b *blockingReleaseBackend) calls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.order...)
}

func (b *blockingReleaseBackend) resetCalls() {
	b.mu.Lock()
	b.order = nil
	b.mu.Unlock()
}

func TestRemoteHostNextLeaseWaitsForPreviousNativeRelease(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	backend := &blockingReleaseBackend{
		fakeRemoteHostBackend: env.backend,
		started:            make(chan struct{}),
		unblock:            make(chan struct{}),
	}
	env.mgr.env.Backend = backend

	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{
		{Kind: "key_down", Key: "a"},
	}); err != nil {
		t.Fatal(err)
	}
	backend.resetCalls()

	releaseDone := make(chan struct{})
	go func() {
		defer close(releaseDone)
		_ = env.mgr.ControlRelease(a, res.SessionID, leaseID)
	}()
	select {
	case <-backend.started:
	case <-time.After(2 * time.Second):
		t.Fatal("native ReleaseInput was never called")
	}

	acquired := make(chan string, 1)
	go func() {
		id, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
		if err != nil {
			acquired <- "error: " + err.Error()
			return
		}
		acquired <- id
	}()
	select {
	case got := <-acquired:
		t.Fatalf("the next lease was granted before the previous release finished: %s", got)
	case <-time.After(100 * time.Millisecond):
	}

	close(backend.unblock)
	<-releaseDone
	var nextLease string
	select {
	case nextLease = <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("the next lease was not granted after the release finished")
	}
	if !strings.HasPrefix(nextLease, "lease_") {
		t.Fatalf("next lease = %q", nextLease)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, nextLease, []RemoteHostInputEvent{
		{Kind: "key_down", Key: "b"},
	}); err != nil {
		t.Fatal(err)
	}
	order := backend.calls()
	if len(order) != 2 || order[0] != "release" || order[1] != "input" {
		t.Fatalf("native input order = %v, want [release input]", order)
	}
}

func TestRemoteHostRawKeyCodeAndPreciseScrollInput(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_raw", "Mac", true, true)
	a := env.desktop(env.mgr, "dd_raw")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{
		{Kind: "key_down", HasKeyCode: true, KeyCode: 55, Modifiers: []string{"cmd"}},
		{Kind: "key_down", HasKeyCode: true, KeyCode: 49, Modifiers: []string{"cmd"}},
		{Kind: "key_up", HasKeyCode: true, KeyCode: 49, Modifiers: []string{"cmd"}},
		{Kind: "scroll", X: 0.5, Y: 0.5, DeltaY: -12, Precise: true, ScrollPhase: "changed"},
	}); err != nil {
		t.Fatalf("SendInput raw keycode + precise scroll failed: %v", err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{
		{Kind: "key_down", HasKeyCode: true, KeyCode: 300},
	}); err == nil {
		t.Fatal("expected out-of-range KeyCode to be rejected")
	}
	// Release lease with keycode 55 still held; fallback release must emit key_up with HasKeyCode=true, KeyCode=55.
	env.backend.mu.Lock()
	env.backend.inputs = nil
	env.backend.mu.Unlock()
	if err := env.mgr.ControlRelease(a, res.SessionID, leaseID); err != nil {
		t.Fatal(err)
	}
	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	foundRelease := false
	for _, ev := range env.backend.inputs {
		if ev.Kind == "key_up" && ev.HasKeyCode && ev.KeyCode == 55 {
			foundRelease = true
		}
	}
	if !foundRelease {
		t.Fatalf("expected raw key_code 55 release on lease end, got %+v", env.backend.inputs)
	}
}
