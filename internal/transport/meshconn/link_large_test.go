package meshconn

import (
	"context"
	"io"
	"slices"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// quickThinRoad brings a link up on a direct road of a 20 ms round trip that
// carries kbps, as a crowded relay nearby does, with a tailnet road of 80 ms
// beside it that carries far more. Between two devices on one LAN every road
// crosses it, so the LAN addresses of this machine are blocked; the loopback
// address stands in for the router's public one. It returns the first device and
// both ends of the link, that device's first.
func quickThinRoad(t *testing.T, kbps int64) (*testDevice, Link, Link) {
	t.Helper()
	a, b := newTestDevice(t), newTestDevice(t)
	thinTheQuickRoad(t, a, kbps)
	t.Cleanup(func() { setFaults(t) })
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la, lb := a.mgr.Link(b.info.EndpointID), b.mgr.Link(a.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitUp(t, lb, 15*time.Second)
	waitOneConnection(t, la, lb, 5*time.Second)
	for _, l := range []Link{la, lb} {
		waitAlivePath(t, l, "tailnet", 15*time.Second)
		waitPath(t, l, "direct", 30*time.Second)
	}
	return a, la, lb
}

// thinTheQuickRoad has the quick road carry so many kbit/s from now on.
func thinTheQuickRoad(t *testing.T, a *testDevice, kbps int64) {
	t.Helper()
	rules := localBridgeBlocked(nil)
	for _, ip := range lanIPs(a) {
		rules = append(rules, irohp2p.FaultRule{Road: "direct", IP: ip, Blocked: true})
	}
	setFaults(t, slices.Concat(rules, []irohp2p.FaultRule{
		{Road: "direct", DelayMs: 10, RateKbps: kbps, QueueMs: 5000},
		{Road: "tailnet", DelayMs: 40},
	})...)
}

// sendFile sends size bytes, which the other device sends back as they come,
// and returns how long it took until all of them were here again.
func sendFile(t *testing.T, l Link, size int) time.Duration {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	start := time.Now()
	s, err := l.OpenStream(ctx, kongproto.LaneBulk)
	if err != nil {
		t.Fatalf("file: open: %v", err)
	}
	defer s.Close()
	go func() {
		_, _ = s.Write(make([]byte, size))
		_ = s.CloseWrite()
	}()
	if n, err := io.Copy(io.Discard, s); err != nil || n != int64(size) {
		t.Fatalf("file: %d of %d bytes came back, %v", n, size, err)
	}
	return time.Since(start)
}

// TestLinkLargeFilesLeaveTheQuickRoad: the road that is answered soonest
// carries little, a farther one much. A large file finds that one, and the next
// file knows it. What somebody waits for stays on the quick road, and no file
// holds it up.
func TestLinkLargeFilesLeaveTheQuickRoad(t *testing.T) {
	gateOnly(t)
	_, la, _ := quickThinRoad(t, 2000)
	const size = 2 << 20 // 8.4 s on the quick road
	first := sendFile(t, la, size)
	t.Logf("the first file took %v", first)
	if first > 7*time.Second {
		t.Errorf("the first file took %v: it did not find the road that carries it", first)
	}
	files := make(chan []time.Duration)
	go func() {
		var took []time.Duration
		for range 4 {
			took = append(took, sendFile(t, la, size))
		}
		files <- took
	}()
	median, p95, worst := spread(steadyRequests(t, la, 4*time.Second))
	took := <-files
	t.Logf("files took %v; requests beside them: median %v, p95 %v, longest %v; %s", took, median, p95, worst, describePaths(la))
	if slices.Max(took) > 3*time.Second {
		t.Errorf("files took up to %v beside a road that carries them in half a second", slices.Max(took))
	}
	if p95 > 250*time.Millisecond {
		t.Errorf("requests waited behind the files: median %v, p95 %v, longest %v", median, p95, worst)
	}
	if got := selectedPath(la); got != "direct" {
		t.Errorf("the link followed the files to %q", got)
	}
}

// TestLinkTakesARoadForTheScreen: pictures go as datagrams, and those take the
// link's road. A device that shows its screen gets a road that carries it, and
// the link chooses for itself again once it shows nothing.
func TestLinkTakesARoadForTheScreen(t *testing.T) {
	gateOnly(t)
	a, la, _ := quickThinRoad(t, 400)
	const needs = 1_500_000
	asked := time.Now()
	hub := LinkDatagrams(la)
	hub.CarryScreen(needs, 0)
	time.Sleep(1500 * time.Millisecond)
	if got := selectedPath(la); got != "direct" {
		t.Fatalf("the link left for %q before anybody knew its road is thin", got)
	}
	hub.CarryScreen(needs, 400_000)
	ev := waitMove(t, a, asked, 3*time.Second, "tailnet")
	if ev.Reason != "screen" {
		t.Fatalf("the move is journaled as %q %+v", ev.Reason, ev.Move)
	}
	t.Logf("the link took the roomy road %v after the quick one turned out thin", ev.At.Sub(asked)-1500*time.Millisecond)
	// It stays as long as the screen is shown, although the quick road is idle.
	for range 14 {
		hub.CarryScreen(needs, 0)
		time.Sleep(time.Second)
		if got := selectedPath(la); got != "tailnet" {
			t.Fatalf("the link went back to %q while the screen is shown", got)
		}
	}
	t.Logf("the link chose the quick road again after %v", waitPath(t, la, "direct", 60*time.Second))
}

// TestLinkLeavesAChokedRoadForTheScreen: on a road that lets next to nothing
// through nobody can find out how much that is, so nobody tells the link either. It
// notices that what goes out there is answered much later than on its other road.
func TestLinkLeavesAChokedRoadForTheScreen(t *testing.T) {
	gateOnly(t)
	a, la, lb := quickThinRoad(t, 400)
	thinTheQuickRoad(t, a, 60)
	const tag = 7
	defer LinkDatagrams(lb).Register(tag, func(byte, []byte) {})()
	hub, asked := LinkDatagrams(la), time.Now()
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for tick := 0; ; tick++ {
			_ = hub.Send(tag, 1, make([]byte, 1000)) // half of what the smallest pictures need
			if tick%10 == 0 {
				hub.CarryScreen(1_500_000, 0)
			}
			select {
			case <-stop:
				return
			case <-time.After(25 * time.Millisecond):
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
	}()
	ev := waitMove(t, a, asked, 5*time.Second, "tailnet")
	if ev.Reason != "screen" {
		t.Fatalf("the move is journaled as %q %+v", ev.Reason, ev.Move)
	}
	t.Logf("the link left the choked road after %v", ev.At.Sub(asked))
}
