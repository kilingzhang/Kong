package meshconn

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestLinkShowsWhatItsRoadCarries: a screen is sent at a rate of its own, and
// its link sees no more of the road than that. Kept busy for a moment, the road
// shows what it carries. The other device gets the pictures and nothing else,
// what somebody waits for does not get stuck behind the packets of nothing, and
// they end when they should.
func TestLinkShowsWhatItsRoadCarries(t *testing.T) {
	gateOnly(t)
	const carries = 20_000 // kbit/s
	_, la, lb := quickThinRoad(t, carries)

	const tag, picture = 7, 1000 // bytes; four in every 16 ms are 2 Mbit/s
	var sent, arrived, strange atomic.Int64
	defer LinkDatagrams(lb).Register(tag, func(kind byte, payload []byte) {
		if kind != 1 || len(payload) != picture {
			strange.Add(1)
		}
		arrived.Add(1)
	})()
	hub := LinkDatagrams(la)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(16 * time.Millisecond)
		defer tick.Stop()
		for {
			for range 4 {
				if hub.Send(tag, 1, make([]byte, picture)) == nil {
					sent.Add(1)
				}
			}
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	knows := func() int64 {
		road, ok := hub.DatagramLink()
		if !ok {
			t.Fatal("the link tells nothing of its road")
		}
		return road.Bandwidth
	}

	time.Sleep(time.Second)
	before := knows()
	took := make(chan []time.Duration)
	go func() { took <- steadyRequests(t, la, 1500*time.Millisecond) }()
	for start := time.Now(); time.Since(start) < 1500*time.Millisecond; time.Sleep(20 * time.Millisecond) {
		hub.FillRoad(100*time.Millisecond, min(2*knows(), carries*1000*3/4))
	}
	hub.FillRoad(0, 0)
	median, p95, worst := spread(<-took)
	after := knows()
	t.Logf("the link knew of %d kbit/s, and of %d once the road was full; requests: median %v, p95 %v, longest %v",
		before/1000, after/1000, median, p95, worst)
	if after < carries*1000/2 {
		t.Errorf("the link knows of %d kbit/s on a road that carries %d", after/1000, carries)
	}
	if p95 > 80*time.Millisecond {
		t.Errorf("requests waited while the road was kept busy: median %v, p95 %v, longest %v", median, p95, worst)
	}

	time.Sleep(200 * time.Millisecond)
	road, _ := hub.DatagramLink()
	pictures := sent.Load()
	time.Sleep(500 * time.Millisecond)
	later, _ := hub.DatagramLink()
	if others := int64(later.Sent-road.Sent) - (sent.Load() - pictures); others > 40 {
		t.Errorf("%d other packets left in half a second after the end", others)
	}
	close(stop)
	<-stopped
	time.Sleep(200 * time.Millisecond)
	if strange.Load() > 0 || arrived.Load() < sent.Load()*99/100 {
		t.Errorf("%d of %d pictures arrived, and %d other datagrams", arrived.Load(), sent.Load(), strange.Load())
	}
}
