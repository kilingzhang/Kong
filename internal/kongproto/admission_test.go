package kongproto

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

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

	// Background: 2 new per second, whatever is in flight.
	for i := 0; i < 2; i++ {
		rel, _, ok := g.Admit(LaneBackground, now)
		if !ok {
			t.Fatalf("background call %d refused under the rate", i)
		}
		rel()
	}
	_, wait, ok := g.Admit(LaneBackground, now.Add(400*time.Millisecond))
	if ok {
		t.Fatal("third background call within a second admitted")
	}
	if wait != 600*time.Millisecond {
		t.Fatalf("background retry-after = %v, want 600ms", wait)
	}
	if _, _, ok := g.Admit(LaneBackground, now.Add(time.Second)); !ok {
		t.Fatal("background call refused a second after the first")
	}
}

func TestLaneGateScaleRaisesLimits(t *testing.T) {
	g := LaneGate{Scale: ReceiverLimitScale}
	now := time.Unix(1000, 0)
	for i := 0; i < 2*ReceiverLimitScale; i++ {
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
	if !g.Idle(time.Now().Add(2 * time.Second)) {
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

func TestLaneGateAcquireWaitsForTheRate(t *testing.T) {
	var g LaneGate
	start := time.Now()
	for i := 0; i < 3; i++ {
		rel, err := g.Acquire(context.Background(), LaneBackground)
		if err != nil {
			t.Fatal(err)
		}
		rel()
	}
	if el := time.Since(start); el < 900*time.Millisecond {
		t.Fatalf("three background starts took %v, want about a second", el)
	}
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
