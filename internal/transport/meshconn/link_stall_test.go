package meshconn

import (
	"context"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// steadyRequests sends a small request every 50 ms for a while, whether or
// not the earlier ones were answered, as a person who types and clicks does,
// and returns how long each took, in the order they were sent.
func steadyRequests(t *testing.T, l Link, during time.Duration) []time.Duration {
	t.Helper()
	const every = 50 * time.Millisecond
	took := make([]time.Duration, int(during/every))
	var wg sync.WaitGroup
	for i := range took {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			start := time.Now()
			defer func() { took[i] = time.Since(start) }()
			s, err := l.OpenStream(ctx, kongproto.LaneInteractive)
			if err != nil {
				t.Errorf("request %d: open: %v", i, err)
				return
			}
			defer s.Close()
			if _, err := s.Write(make([]byte, 200)); err != nil {
				t.Errorf("request %d: write: %v", i, err)
				return
			}
			_ = s.CloseWrite()
			if got, err := io.ReadAll(s); err != nil || len(got) != 200 {
				t.Errorf("request %d: %d bytes, %v", i, len(got), err)
			}
		}()
		time.Sleep(every)
	}
	wg.Wait()
	return took
}

func spread(took []time.Duration) (median, p95, worst time.Duration) {
	s := slices.Clone(took)
	slices.Sort(s)
	return s[len(s)/2], s[len(s)*95/100], s[len(s)-1]
}

// twoRoads brings a link up on a direct road of a 40 ms round trip, with a
// tailnet road of 60 ms beside it.
func twoRoads(t *testing.T) Link {
	t.Helper()
	setFaults(t, directRoad, spareRoad)
	t.Cleanup(func() { setFaults(t) })
	a, b := newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	lb := b.mgr.Link(a.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitUp(t, lb, 15*time.Second)
	waitOneConnection(t, la, lb, 5*time.Second)
	waitAlivePath(t, la, "tailnet", 15*time.Second)
	waitAlivePath(t, lb, "tailnet", 15*time.Second)
	waitPath(t, la, "direct", 15*time.Second)
	waitPath(t, lb, "direct", 15*time.Second)
	steadyRequests(t, la, 6*time.Second)
	return la
}

var (
	directRoad = irohp2p.FaultRule{Road: "direct", DelayMs: 20}
	spareRoad  = irohp2p.FaultRule{Road: "tailnet", DelayMs: 30}
)

// TestLinkRequestsPassASilentRoad: the road that carries the link goes
// silent while another works. Requests take that one within a few round
// trips, long before the silent road is given up.
func TestLinkRequestsPassASilentRoad(t *testing.T) {
	gateOnly(t)
	la := twoRoads(t)
	before, _, _ := spread(steadyRequests(t, la, 2*time.Second))
	setFaults(t, irohp2p.FaultRule{Road: "direct", Blocked: true}, spareRoad)
	median, p95, worst := spread(steadyRequests(t, la, 5*time.Second))
	t.Logf("round trip %v; after the road fell silent: median %v, p95 %v, longest %v; %s", before, median, p95, worst, describePaths(la))
	if median > 150*time.Millisecond || worst > 700*time.Millisecond {
		t.Fatalf("requests took %v, at most %v, beside a working road of 60 ms", median, worst)
	}
}
