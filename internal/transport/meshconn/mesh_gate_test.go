package meshconn

import (
	"context"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// gateOnly skips a test whose timing CPU load from other tests can upset.
// It runs in script/mesh-gate.sh, alone, and a failure there blocks the
// release.
func gateOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("KONG_MESH_GATE") != "1" {
		t.Skip("runs in script/mesh-gate.sh")
	}
}

// TestLinkDeathGoesDownAndComesBack: with every road dead and no traffic,
// the link is Down within 10 s, and it comes back on its own once a road
// works again.
func TestLinkDeathGoesDownAndComesBack(t *testing.T) {
	gateOnly(t)
	setFaults(t)
	t.Cleanup(func() { setFaults(t) })
	a, b := newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	echo(t, la, "before")

	seen := len(a.eventsOf("down"))
	start := time.Now()
	setFaults(t, irohp2p.FaultRule{Road: "direct", Blocked: true}, irohp2p.FaultRule{Road: "tailnet", Blocked: true})
	// The link redials at once after it goes down, so its down event, not
	// a glimpse of its state, says when.
	var down []LinkEvent
	for time.Since(start) < 12*time.Second && len(down) == 0 {
		time.Sleep(50 * time.Millisecond)
		down = a.eventsOf("down")[seen:]
	}
	if len(down) == 0 {
		t.Fatalf("link still %v 12 s after every road died", la.State())
	}
	took := down[0].At.Sub(start)
	t.Logf("link down %v after every road died (%s)", took, down[0].Reason)
	if took > 10*time.Second+500*time.Millisecond {
		t.Fatalf("link went down after %v, want 10 s", took)
	}

	setFaults(t)
	back := time.Now()
	waitUp(t, la, 20*time.Second)
	t.Logf("link back %v after the roads recovered", time.Since(back))
	echo(t, la, "after")
}

// TestLinkInteractiveDuringBulkAndFlood: while a 1 GiB transfer and a
// background flood share the link, an interactive round trip stays within
// 1.5 x the path's round trip + 50 ms at p95.
func TestLinkInteractiveDuringBulkAndFlood(t *testing.T) {
	gateOnly(t)
	setFaults(t, irohp2p.FaultRule{Road: "direct", DelayMs: 10})
	t.Cleanup(func() { setFaults(t) })
	a := newTestDevice(t)
	b := newTestDevice(t, func(c *ManagerConfig) {
		c.OnStream = func(_ Link, s Stream) {
			defer s.Close()
			head := make([]byte, 1)
			if _, err := io.ReadFull(s, head); err != nil {
				return
			}
			if head[0] == 'B' {
				_, _ = io.Copy(io.Discard, s)
				return
			}
			rest, _ := io.ReadAll(s)
			_, _ = s.Write(append(head, rest...))
		}
	})
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitOneConnection(t, la, b.mgr.Link(a.info.EndpointID), 5*time.Second)

	roundTrip := func(lane kongproto.Lane, size int) (time.Duration, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		start := time.Now()
		s, err := la.OpenStream(ctx, lane)
		if err != nil {
			return 0, err
		}
		defer s.Close()
		msg := make([]byte, size)
		msg[0] = 'i'
		if _, err := s.Write(msg); err != nil {
			return 0, err
		}
		_ = s.CloseWrite()
		got, err := io.ReadAll(s)
		if err != nil {
			return 0, err
		}
		if len(got) != size {
			return 0, io.ErrUnexpectedEOF
		}
		return time.Since(start), nil
	}
	p95 := func(samples []time.Duration) time.Duration {
		s := slices.Clone(samples)
		slices.Sort(s)
		return s[len(s)*95/100]
	}

	var idle []time.Duration
	for range 20 {
		d, err := roundTrip(kongproto.LaneInteractive, 64)
		if err != nil {
			t.Fatalf("idle round trip: %v", err)
		}
		idle = append(idle, d)
	}
	slices.Sort(idle)
	pathRTT := idle[len(idle)/2]

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bulkBytes atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { <-stop; cancel() }()
		s, err := la.OpenStream(ctx, kongproto.LaneBulk)
		if err != nil {
			return
		}
		defer s.Close()
		chunk := make([]byte, 256<<10)
		chunk[0] = 'B'
		for sent := int64(0); sent < 1<<30; sent += int64(len(chunk)) {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := s.Write(chunk); err != nil {
				return
			}
			bulkBytes.Add(int64(len(chunk)))
			chunk[0] = 0
		}
	}()
	var floods atomic.Int64
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := roundTrip(kongproto.LaneBackground, 4<<10); err == nil {
					floods.Add(1)
				}
			}
		}()
	}
	time.Sleep(time.Second)

	var loaded []time.Duration
	for range 60 {
		d, err := roundTrip(kongproto.LaneInteractive, 64)
		if err != nil {
			t.Fatalf("round trip under load: %v", err)
		}
		loaded = append(loaded, d)
		time.Sleep(50 * time.Millisecond)
	}
	close(stop)
	wg.Wait()

	got, limit := p95(loaded), pathRTT*3/2+50*time.Millisecond
	t.Logf("path round trip %v; under load p95 %v (limit %v); bulk sent %d MiB, %d background round trips",
		pathRTT, got, limit, bulkBytes.Load()>>20, floods.Load())
	if bulkBytes.Load() < 8<<20 || floods.Load() < 20 {
		t.Fatalf("the load did not run: bulk %d bytes, %d background round trips", bulkBytes.Load(), floods.Load())
	}
	if got > limit {
		t.Fatalf("interactive p95 %v under a transfer and a flood, want at most %v", got, limit)
	}
}

// TestLinkSteadyNetworkKeepsItsPath: on a steady network with two roads of
// nearly the same cost, the link changes path at most once a minute.
func TestLinkSteadyNetworkKeepsItsPath(t *testing.T) {
	gateOnly(t)
	setFaults(t, irohp2p.FaultRule{Road: "direct", DelayMs: 20}, irohp2p.FaultRule{Road: "tailnet", DelayMs: 22})
	t.Cleanup(func() { setFaults(t) })
	a, b := newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	stop := make(chan struct{})
	defer close(stop)
	go keepBusy(la, stop)
	// Let both roads be measured before counting.
	time.Sleep(15 * time.Second)
	before := len(a.eventsOf("path_changed"))
	time.Sleep(60 * time.Second)
	changes := a.eventsOf("path_changed")[before:]
	t.Logf("%d path changes in 60 s; now %s", len(changes), describePaths(la))
	if len(changes) > 1 {
		t.Fatalf("%d path changes in a minute on a steady network: %+v", len(changes), changes)
	}
}

// TestLinkAtRestOnlyKeepsAlive: with the link up and nothing to send, the
// only traffic is the path keepalive, and a device that is not registered
// is never dialed.
func TestLinkAtRestOnlyKeepsAlive(t *testing.T) {
	gateOnly(t)
	setFaults(t)
	a, b, stranger := newTestDevice(t), newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	echo(t, la, "settle")
	// Let both roads open and settle.
	time.Sleep(5 * time.Second)
	first, ok := LinkConnStats(la)
	if !ok {
		t.Fatal("no stats for the link")
	}
	const window = 10 * time.Second
	time.Sleep(window)
	last, _ := LinkConnStats(la)
	info, _ := LinkPath(la)
	paths := max(len(info.Paths), 1)
	perSecond := float64(last.SentPackets-first.SentPackets) / window.Seconds()
	t.Logf("at rest: %.1f packets/s sent over %d paths", perSecond, paths)
	// A keepalive and an acknowledgement a second on each path.
	if limit := 2.5 * float64(paths); perSecond > limit {
		t.Fatalf("a link at rest sends %.1f packets/s over %d paths, want at most %.1f", perSecond, paths, limit)
	}
	stranger.mu.Lock()
	heard := len(stranger.events)
	stranger.mu.Unlock()
	if heard != 0 || len(a.eventsOf("connecting")) > 1 {
		t.Fatalf("a device outside the registry was dialed: stranger events %d, connecting %+v", heard, a.eventsOf("connecting"))
	}
}
