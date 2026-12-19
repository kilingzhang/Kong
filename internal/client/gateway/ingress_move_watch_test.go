package gateway

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// newWatchedIngress is an ingress whose computer may stay out of reach for
// wait before the phone looks for another.
func newWatchedIngress(wait time.Duration) *mobileIngress {
	m := newMobileIngress(nil, nil, BootstrapGateway{ID: "studio"}, func(context.Context) string { return "" })
	m.moveAfter, m.moveWait = wait, wait
	return m
}

// waitFor polls cond for up to a second.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// The phone looks for another computer only after its own has been out of
// reach for the wait, never while it is reachable, and looks again on a
// doubling wait while none answers (docs/specs/devices.md 3.10).
func TestWatchMoveWaitsWhileOutOfReach(t *testing.T) {
	m := newWatchedIngress(40 * time.Millisecond)
	defer m.stop()
	var looks atomic.Int32
	moved := make(chan struct{})
	answer := atomic.Bool{}
	go func() {
		m.watchMove(func() bool {
			looks.Add(1)
			return answer.Load()
		})
		close(moved)
	}()

	m.markReachable(true)
	time.Sleep(100 * time.Millisecond)
	if n := looks.Load(); n != 0 {
		t.Fatalf("looked %d times while the computer was reachable", n)
	}

	m.markReachable(false)
	time.Sleep(20 * time.Millisecond)
	if n := looks.Load(); n != 0 {
		t.Fatalf("looked %d times before the wait was over", n)
	}
	waitFor(t, "the first look", func() bool { return looks.Load() == 1 })
	m.mu.Lock()
	wait := m.moveWait
	m.mu.Unlock()
	if wait != 80*time.Millisecond {
		t.Fatalf("after a look that found none, the wait is %v, want it doubled to 80ms", wait)
	}

	// Back in reach, it stops looking; a kick restarts the wait.
	m.markReachable(true)
	m.kick()
	time.Sleep(150 * time.Millisecond)
	if n := looks.Load(); n != 1 {
		t.Fatalf("looked %d times, want no more once reachable", n)
	}
	m.mu.Lock()
	wait = m.moveWait
	m.mu.Unlock()
	if wait != 40*time.Millisecond {
		t.Fatalf("a kick left the wait at %v, want 40ms again", wait)
	}

	// Out of reach again, a look that moves the phone ends the watch.
	answer.Store(true)
	m.markReachable(false)
	select {
	case <-moved:
	case <-time.After(time.Second):
		t.Fatal("the watch did not end after the phone moved")
	}
	if n := looks.Load(); n != 2 {
		t.Fatalf("looked %d times, want 2", n)
	}
}

// Choosing Automatic again while the computer is out of reach looks for
// another at once.
func TestLookNowSkipsTheWait(t *testing.T) {
	m := newWatchedIngress(time.Hour)
	defer m.stop()
	looked := make(chan struct{}, 1)
	go m.watchMove(func() bool {
		looked <- struct{}{}
		return true
	})
	m.markReachable(false)
	select {
	case <-looked:
		t.Fatal("looked before the hour")
	case <-time.After(50 * time.Millisecond):
	}
	m.lookNow()
	select {
	case <-looked:
	case <-time.After(time.Second):
		t.Fatal("Automatic did not look for another computer at once")
	}
}
