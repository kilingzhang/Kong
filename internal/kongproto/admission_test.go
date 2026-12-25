package kongproto

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// backgroundAtOnce is how many background requests one caller may start
// together.
var backgroundAtOnce = LaneBackground.Policy().NewPerSecond * int(rateWindow/time.Second)

func TestLaneGateAdmitEnforcesConcurrencyAndRate(t *testing.T) {
	var g LaneGate
	now := time.Unix(1000, 0)

	// Interactive: 64 in flight, no start rate.
	var releases []func()
	for i := 0; i < 64; i++ {
		rel, _, ok := g.Admit(LaneInteractive, now)
		if !ok {
			t.Fatalf("interactive call %d refused under the limit", i)
		}
		releases = append(releases, rel)
	}
	if _, wait, ok := g.Admit(LaneInteractive, now); ok || wait <= 0 {
		t.Fatalf("65th interactive call: ok=%v wait=%v, want refused with a wait", ok, wait)
	}
	releases[0]()
	releases[0]() // a second release is harmless
	if _, _, ok := g.Admit(LaneInteractive, now); !ok {
		t.Fatal("interactive call refused after a slot freed")
	}

	// Background: what a device asks for when it comes back starts at once,
	// whatever is in flight, and more than that has to wait for the rate.
	for i := range backgroundAtOnce {
		rel, _, ok := g.Admit(LaneBackground, now)
		if !ok {
			t.Fatalf("background call %d refused under the rate", i)
		}
		rel()
	}
	_, wait, ok := g.Admit(LaneBackground, now.Add(400*time.Millisecond))
	if ok {
		t.Fatal("one background call too many admitted")
	}
	if wait != rateWindow-400*time.Millisecond {
		t.Fatalf("background retry-after = %v, want %v", wait, rateWindow-400*time.Millisecond)
	}
	if _, _, ok := g.Admit(LaneBackground, now.Add(rateWindow)); !ok {
		t.Fatal("background call refused when the first ones no longer count")
	}
}

func TestLaneGateScaleRaisesLimits(t *testing.T) {
	g := LaneGate{Scale: ReceiverLimitScale}
	now := time.Unix(1000, 0)
	for i := range backgroundAtOnce * ReceiverLimitScale {
		if _, _, ok := g.Admit(LaneBackground, now); !ok {
			t.Fatalf("scaled background call %d refused", i)
		}
	}
	if _, _, ok := g.Admit(LaneBackground, now); ok {
		t.Fatal("scaled gate admitted past its scaled rate")
	}
}

func TestLaneGateAcquireQueuesThenRefuses(t *testing.T) {
	var g LaneGate
	// Fill bulk's 4 slots.
	var held []func()
	for i := 0; i < 4; i++ {
		rel, err := g.Acquire(context.Background(), LaneBulk)
		if err != nil {
			t.Fatalf("bulk %d: %v", i, err)
		}
		held = append(held, rel)
	}
	// LaneQueueDepth callers wait.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	got := make(chan error, LaneQueueDepth)
	for i := 0; i < LaneQueueDepth; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := g.Acquire(ctx, LaneBulk)
			if err == nil {
				rel()
			}
			got <- err
		}()
	}
	waitFor(t, func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.lanes[LaneBulk].waiting == LaneQueueDepth
	})
	// One more is refused at once, with a retry-after.
	start := time.Now()
	_, err := g.Acquire(context.Background(), LaneBulk)
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.Code != ErrCodeOverloaded || apiErr.RetryAfterMs <= 0 {
		t.Fatalf("queue-full acquire: %v, want overloaded with retry-after", err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("queue-full acquire waited instead of refusing at once")
	}
	// Freeing the held slots lets every waiter through.
	for _, rel := range held {
		rel()
	}
	wg.Wait()
	close(got)
	for err := range got {
		if err != nil {
			t.Fatalf("queued acquire failed: %v", err)
		}
	}
	if !g.Idle(time.Now().Add(2 * rateWindow)) {
		t.Fatal("gate not idle after every request ended")
	}
}

func TestLaneGateAcquireEndsWithItsContext(t *testing.T) {
	var g LaneGate
	for i := 0; i < 4; i++ {
		if _, err := g.Acquire(context.Background(), LaneBulk); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := g.Acquire(ctx, LaneBulk); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquire past its deadline: %v", err)
	}
	g.mu.Lock()
	waiting := g.lanes[LaneBulk].waiting
	g.mu.Unlock()
	if waiting != 0 {
		t.Fatalf("waiting = %d after the waiter left", waiting)
	}
}

// A caller that keeps asking gets the rate and no more.
func TestLaneGateAcquireWaitsForTheRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g LaneGate
		start := time.Now()
		const calls = 60
		for range calls {
			rel, err := g.Acquire(context.Background(), LaneBackground)
			if err != nil {
				t.Fatal(err)
			}
			rel()
		}
		rate := LaneBackground.Policy().NewPerSecond
		want := time.Duration((calls-backgroundAtOnce)/rate) * time.Second
		if took := time.Since(start); took != want {
			t.Fatalf("%d background starts took %v, want %v", calls, took, want)
		}
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
