//go:build !ios && !android

package agentsvc

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type providerServiceOwnerStub struct {
	ProviderSession
	owns bool
}

func (s providerServiceOwnerStub) OwnsProviderService() bool { return s.owns }

func TestProviderSessionOwnsService(t *testing.T) {
	cases := []struct {
		name string
		ps   ProviderSession
		want bool
	}{
		{name: "nil", ps: nil, want: false},
		{name: "non owner", ps: struct{ ProviderSession }{}, want: false},
		{name: "owner without service", ps: providerServiceOwnerStub{owns: false}, want: false},
		{name: "owner with service", ps: providerServiceOwnerStub{owns: true}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerSessionOwnsService(tc.ps); got != tc.want {
				t.Fatalf("providerSessionOwnsService = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestServiceProbeStateFromResult(t *testing.T) {
	cases := []struct {
		name  string
		pids  []int
		known bool
		want  ServiceProbeState
	}{
		{name: "found", pids: []int{42}, known: true, want: ServiceProbeFound},
		{name: "known none", pids: nil, known: true, want: ServiceProbeNone},
		{name: "unknown", pids: nil, known: false, want: ServiceProbeUnknown},
		{name: "found despite unknown reporting", pids: []int{42}, known: false, want: ServiceProbeFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := serviceProbeStateFromResult(tc.pids, tc.known); got != tc.want {
				t.Fatalf("state = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIdleServiceReaper(t *testing.T) {
	t.Run("post_probe_toctou_guard", func(t *testing.T) {
		probeEntered := make(chan struct{})
		releaseProbe := make(chan struct{})
		var canArm atomic.Bool
		canArm.Store(true)
		var closed atomic.Bool

		reaper := NewIdleServiceReaper(IdleServiceReaperConfig{
			IdleTimeout: 10 * time.Millisecond,
			CanArm:      canArm.Load,
			PID:         func() int { return 99999 },
			ServiceProbe: func(int) ServiceProbeState {
				close(probeEntered)
				<-releaseProbe
				return ServiceProbeNone
			},
			OnIdleClose: func() { closed.Store(true) },
		})
		defer reaper.Stop()

		reaper.Arm()
		select {
		case <-probeEntered:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for probe entry")
		}
		canArm.Store(false)
		close(releaseProbe)
		time.Sleep(40 * time.Millisecond)
		if closed.Load() {
			t.Fatal("OnIdleClose ran even though CanArm became false mid-probe")
		}
	})

	t.Run("stale_generation_guard", func(t *testing.T) {
		probeEntered := make(chan struct{})
		releaseProbe := make(chan struct{})
		var probeCalls atomic.Int32
		var closedCount atomic.Int32

		reaper := NewIdleServiceReaper(IdleServiceReaperConfig{
			IdleTimeout: 10 * time.Millisecond,
			PID:         func() int { return 99999 },
			ServiceProbe: func(int) ServiceProbeState {
				if probeCalls.Add(1) == 1 {
					close(probeEntered)
					<-releaseProbe
				}
				return ServiceProbeNone
			},
			OnIdleClose: func() { closedCount.Add(1) },
		})
		defer reaper.Stop()

		reaper.Arm()
		select {
		case <-probeEntered:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for first probe")
		}
		reaper.ArmAfter(50 * time.Millisecond)
		close(releaseProbe)

		time.Sleep(20 * time.Millisecond)
		if got := closedCount.Load(); got != 0 {
			t.Fatalf("stale generation closed early: closedCount=%d", got)
		}

		deadline := time.Now().Add(time.Second)
		for closedCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := closedCount.Load(); got != 1 {
			t.Fatalf("expected second-generation timer to fire once, got closedCount=%d", got)
		}
	})

	t.Run("max_pin_duration_cap", func(t *testing.T) {
		var closed atomic.Bool
		reaper := NewIdleServiceReaper(IdleServiceReaperConfig{
			IdleTimeout:           10 * time.Millisecond,
			MaxPinDuration:        30 * time.Millisecond,
			DelegatedTaskWillWake: func() bool { return true },
			PID:                   func() int { return 99999 },
			ServiceProbe:          func(int) ServiceProbeState { return ServiceProbeNone },
			OnIdleClose:           func() { closed.Store(true) },
		})
		defer reaper.Stop()

		reaper.Arm()
		deadline := time.Now().Add(time.Second)
		for !closed.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !closed.Load() {
			t.Fatal("expected MaxPinDuration cap to allow OnIdleClose")
		}
	})

	t.Run("service_pin_recheck_and_release", func(t *testing.T) {
		var probeState atomic.Int32
		probeState.Store(int32(ServiceProbeFound))
		var mu sync.Mutex
		var pins []bool
		var closed atomic.Bool

		reaper := NewIdleServiceReaper(IdleServiceReaperConfig{
			IdleTimeout:     10 * time.Millisecond,
			RecheckInterval: 15 * time.Millisecond,
			PID:             func() int { return 99999 },
			ServiceProbe: func(int) ServiceProbeState {
				return ServiceProbeState(probeState.Load())
			},
			OnServicePinned: func(pinned bool) {
				mu.Lock()
				pins = append(pins, pinned)
				mu.Unlock()
			},
			OnIdleClose: func() { closed.Store(true) },
		})
		defer reaper.Stop()

		reaper.Arm()
		sawPinnedTrue := func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(pins) > 0 && pins[0]
		}
		deadline := time.Now().Add(time.Second)
		for !sawPinnedTrue() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !sawPinnedTrue() {
			t.Fatal("expected OnServicePinned(true) when probe reported ServiceProbeFound")
		}
		if closed.Load() {
			t.Fatal("OnIdleClose ran while service was pinned")
		}

		probeState.Store(int32(ServiceProbeNone))
		deadline = time.Now().Add(time.Second)
		for !closed.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !closed.Load() {
			t.Fatal("expected OnIdleClose after probe stopped finding a service")
		}
		mu.Lock()
		lastPin := pins[len(pins)-1]
		mu.Unlock()
		if lastPin {
			t.Fatalf("expected final OnServicePinned(false), got pins=%v", pins)
		}
	})
}
