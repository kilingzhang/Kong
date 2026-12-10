package meshconn

import (
	"context"
	"io"
	"net/netip"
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
// background flood share the link through a bottleneck, an interactive
// round trip stays within 1.5 x the path's round trip + 50 ms at p95.
func TestLinkInteractiveDuringBulkAndFlood(t *testing.T) {
	gateOnly(t)
	// An 8 Mbit/s bottleneck with a deep queue, like a relay or a home
	// router: a sender that fills the queue makes every request wait in it.
	setFaults(t, irohp2p.FaultRule{Road: "direct", DelayMs: 10, RateKbps: 8000, QueueMs: 1000})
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

// TestLinkRequestsSentTogether: 16 small requests sent together finish
// within 4 of the path's round trips, on a link in use and on one that has
// been quiet for 20 s.
func TestLinkRequestsSentTogether(t *testing.T) {
	gateOnly(t)
	setFaults(t, irohp2p.FaultRule{Road: "direct", DelayMs: 20})
	t.Cleanup(func() { setFaults(t) })
	a := newTestDevice(t)
	b := newTestDevice(t, func(c *ManagerConfig) {
		c.OnStream = func(_ Link, s Stream) {
			defer s.Close()
			// A request is the reply's size in 4 bytes, then a body.
			head := make([]byte, 4)
			if _, err := io.ReadFull(s, head); err != nil {
				return
			}
			_, _ = io.ReadAll(s)
			n := int(head[0])<<24 | int(head[1])<<16 | int(head[2])<<8 | int(head[3])
			_, _ = s.Write(make([]byte, n))
		}
	})
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitOneConnection(t, la, b.mgr.Link(a.info.EndpointID), 5*time.Second)

	exchange := func(reqSize, replySize int) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s, err := la.OpenStream(ctx, kongproto.LaneNormal)
		if err != nil {
			return err
		}
		defer s.Close()
		msg := make([]byte, reqSize)
		msg[0], msg[1], msg[2], msg[3] = byte(replySize>>24), byte(replySize>>16), byte(replySize>>8), byte(replySize)
		if _, err := s.Write(msg); err != nil {
			return err
		}
		_ = s.CloseWrite()
		got, err := io.ReadAll(s)
		if err != nil {
			return err
		}
		if len(got) != replySize {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	var rtts []time.Duration
	for range 10 {
		start := time.Now()
		if err := exchange(64, 64); err != nil {
			t.Fatalf("round trip: %v", err)
		}
		rtts = append(rtts, time.Since(start))
		time.Sleep(100 * time.Millisecond)
	}
	slices.Sort(rtts)
	pathRTT := rtts[len(rtts)/2]
	together := func() time.Duration {
		var wg sync.WaitGroup
		start := time.Now()
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := exchange(1500, 300); err != nil {
					t.Errorf("request sent together: %v", err)
				}
			}()
		}
		wg.Wait()
		return time.Since(start)
	}
	limit := 4 * pathRTT
	busy := together()
	time.Sleep(20 * time.Second)
	quiet := together()
	t.Logf("path round trip %v; 16 requests together: %v in use, %v after 20 s quiet (limit %v)", pathRTT, busy, quiet, limit)
	if busy > limit || quiet > limit {
		t.Fatalf("16 requests sent together took %v in use and %v after a quiet spell, want at most %v", busy, quiet, limit)
	}
}

// TestLinkMovesToTheLANPath: a link moves to the LAN path within 20 s of
// learning it and then never leaves it, though the tailnet measures faster.
// This machine's own LAN addresses stand in for the LAN, 3 ms slower each
// way (a machine on two home networks has two, and either is the LAN); the
// loopback address, 30 ms slower each way, for the router's public address;
// the tailnet road runs over loopback with no delay.
func TestLinkMovesToTheLANPath(t *testing.T) {
	gateOnly(t)
	a, b := newTestDevice(t), newTestDevice(t)
	lanIPs := map[string]bool{}
	withLAN := func(d *testDevice) Device {
		dev := d.device(true, true)
		for _, addr := range d.info.DirectAddrs {
			ap, err := netip.ParseAddrPort(addr)
			if err == nil && ap.Addr().Is4() && ap.Addr().IsPrivate() {
				dev.DirectAddrs = append(dev.DirectAddrs, addr)
				lanIPs[ap.Addr().String()] = true
			}
		}
		if len(lanIPs) == 0 {
			t.Skipf("no LAN address among %v", d.info.DirectAddrs)
		}
		return dev
	}
	lanA, lanB := withLAN(a), withLAN(b)
	faults := []irohp2p.FaultRule{{Road: "direct", IP: "127.0.0.1", DelayMs: 30}}
	for ip := range lanIPs {
		faults = append(faults, irohp2p.FaultRule{Road: "direct", IP: ip, DelayMs: 3})
	}
	faults = append(faults, localBridgeBlocked(lanIPs)...)
	setFaults(t, faults...)
	t.Cleanup(func() { setFaults(t) })
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitOneConnection(t, la, b.mgr.Link(a.info.EndpointID), 5*time.Second)
	isLAN := func(addr string) bool {
		ap, err := netip.ParseAddrPort(addr)
		return err == nil && lanIPs[ap.Addr().String()]
	}
	onLAN := func() bool {
		info, ok := LinkPath(la)
		return ok && info.PathKind == "lan" && isLAN(info.SelectedAddr)
	}
	if onLAN() {
		t.Fatalf("link on the LAN before it knew the address: %s", describePaths(la))
	}

	a.mgr.SetDevices([]Device{lanB})
	b.mgr.SetDevices([]Device{lanA})
	start := time.Now()
	for !onLAN() && time.Since(start) < 25*time.Second {
		echo(t, la, "probe")
		time.Sleep(250 * time.Millisecond)
	}
	took := time.Since(start)
	t.Logf("%v after learning the LAN address: %s", took, describePaths(la))
	if !onLAN() || took > 20*time.Second {
		t.Fatalf("link not on the LAN path %v after learning it: %s", took, describePaths(la))
	}
	// It stays there, though the tailnet measures faster. The event of the
	// move onto the LAN may arrive after the path shows it.
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		echo(t, la, "probe")
		if !onLAN() {
			t.Fatalf("link left the LAN path: %s", describePaths(la))
		}
		time.Sleep(500 * time.Millisecond)
	}
	for _, ev := range a.eventsOf("path_changed") {
		if ev.At.After(start) && !isLAN(ev.Addr) {
			t.Fatalf("link left the LAN path: %+v", ev)
		}
	}
	// The journal says the LAN took the link, leaving the road it was on.
	if ev := waitMove(t, a, start, time.Second, "lan"); ev.Reason != "lan" || ev.Move == nil || ev.Move.From.Path == "" || ev.Move.From.Path == "lan" {
		t.Fatalf("move onto the LAN journaled as %q %+v", ev.Reason, ev.Move)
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
