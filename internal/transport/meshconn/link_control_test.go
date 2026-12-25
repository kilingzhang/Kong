package meshconn

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func withHello(h func() kongproto.Hello) func(*ManagerConfig) {
	return func(c *ManagerConfig) { c.Hello = h }
}

func waitState(t *testing.T, l Link, want LinkState, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if l.State() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("link to %s is %v after %v, want %v", shortKey(l.Peer()), l.State(), within, want)
}

func TestLinkHelloExchanged(t *testing.T) {
	setFaults(t)
	aHello := kongproto.NewHello("a-build", kongproto.DeviceKindComputer, []string{"x.two", "x.one"})
	bHello := kongproto.NewHello("b-build", kongproto.DeviceKindPhone, nil)
	a := newTestDevice(t, withHello(func() kongproto.Hello { return aHello }))
	b := newTestDevice(t, withHello(func() kongproto.Hello { return bHello }))
	a.mgr.SetDevices([]Device{b.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	lb := b.mgr.Link(a.info.EndpointID)
	waitUp(t, lb, 5*time.Second)

	got, ok := HelloOf(la)
	if !ok || got.Build != "b-build" || got.Kind != kongproto.DeviceKindPhone || got.Serves("x.one") {
		t.Fatalf("a sees %+v (ok=%v), want b's hello", got, ok)
	}
	got, ok = HelloOf(lb)
	if !ok || got.Build != "a-build" || !got.Serves("x.one") || !got.Serves("x.two") || got.Serves("x.three") {
		t.Fatalf("b sees %+v (ok=%v), want a's hello", got, ok)
	}
	if st, _ := a.mgr.Status(b.info.EndpointID); st.PeerBuild != "b-build" || st.PeerKind != kongproto.DeviceKindPhone || st.PeerProtocol != kongproto.MeshProtocol {
		t.Fatalf("status = %+v, want b's build, kind and protocol", st)
	}
	// The control stream is not a request stream.
	echo(t, la, "after hello")
	echo(t, lb, "and back")
}

// TestLinkRequestsFollowTheGreeting: the device that dialed uses the link
// before the other one answered its hello, a round trip earlier.
func TestLinkRequestsFollowTheGreeting(t *testing.T) {
	setFaults(t)
	answer := make(chan struct{})
	a := newTestDevice(t)
	b := newTestDevice(t, withHello(func() kongproto.Hello {
		<-answer
		return kongproto.NewHello("b-build", kongproto.DeviceKindComputer, nil)
	}))
	a.mgr.SetDevices([]Device{b.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	if h, ok := HelloOf(la); ok || len(a.eventsOf("up")) != 0 {
		t.Fatalf("a knows b as %+v (known %v) and told of %d links before b said a word", h, ok, len(a.eventsOf("up")))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := la.OpenStream(ctx, kongproto.LaneNormal)
	if err != nil {
		t.Fatalf("a request before the answer: %v", err)
	}
	defer s.Close()
	_, _ = s.Write([]byte("early"))
	_ = s.CloseWrite()
	close(answer)
	if got, err := io.ReadAll(s); err != nil || string(got) != "early" {
		t.Fatalf("the early request got %q, %v", got, err)
	}
	waitHello(t, la, "b-build")
	if n := len(a.eventsOf("up")); n != 1 {
		t.Fatalf("a told of %d links, want 1", n)
	}
}

func waitHello(t *testing.T, l Link, build string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if h, ok := HelloOf(l); ok && h.Build == build {
			return
		}
	}
	h, ok := HelloOf(l)
	t.Fatalf("hello of %s is %+v (known %v), want build %s", shortKey(l.Peer()), h, ok, build)
}

// TestLinkDialsSlowerWhileNobodyAnswers: a device that takes the connection
// and hangs up before its hello is not dialed over and over.
func TestLinkDialsSlowerWhileNobodyAnswers(t *testing.T) {
	setFaults(t)
	a, b := newTestDevice(t), newTestDevice(t)
	b.mgr.Leave(GoingAwayShutdown, 0)
	a.mgr.SetDevices([]Device{b.device(true, false)})
	time.Sleep(reconnectSchedule[0] + reconnectSchedule[1] + reconnectSchedule[2] + 500*time.Millisecond)
	st, _ := a.mgr.Status(b.info.EndpointID)
	if dials := len(a.eventsOf("connecting")); dials > 4 || st.Attempts < 3 {
		t.Fatalf("%d dials, counted as %d attempts", dials, st.Attempts)
	}
	b.mgr.Return()
	a.mgr.Kick(b.info.EndpointID)
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	echo(t, la, "answered")
}

func TestLinkProtocolMismatchNeedsUpdate(t *testing.T) {
	setFaults(t)
	var bProtocol atomic.Int32
	bProtocol.Store(kongproto.MeshProtocol + 1)
	a := newTestDevice(t)
	b := newTestDevice(t, withHello(func() kongproto.Hello {
		h := kongproto.NewHello("newer", kongproto.DeviceKindComputer, nil)
		h.Protocol = int(bProtocol.Load())
		return h
	}))
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitState(t, la, LinkUpdateRequired, 10*time.Second)
	waitState(t, b.mgr.Link(a.info.EndpointID), LinkUpdateRequired, 5*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := la.OpenStream(ctx, kongproto.LaneNormal)
	apiErr, ok := kongproto.AsAPIError(err)
	if !ok || apiErr.Code != kongproto.ErrCodeUpdateRequired || !strings.Contains(apiErr.Message, "protocol") {
		t.Fatalf("stream on a link that needs an update: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a stream on a link that needs an update waited instead of failing")
	}
	if n := len(a.eventsOf("update_required")); n != 1 {
		t.Fatalf("update_required events = %d, want 1", n)
	}
	// Nothing is attempted while nothing changes.
	dials := len(a.eventsOf("connecting"))
	time.Sleep(2 * time.Second)
	if more := len(a.eventsOf("connecting")) - dials; more > 0 {
		t.Fatalf("%d redials of a device that needs an update", more)
	}
	// Once the other device speaks this protocol, a kick links them.
	bProtocol.Store(kongproto.MeshProtocol)
	a.mgr.Kick(b.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	echo(t, la, "updated")
}

func TestLinkRestartNoticeWaitsAndResumes(t *testing.T) {
	setFaults(t)
	a := newTestDevice(t)
	var served atomic.Int32
	b := newTestDevice(t, func(c *ManagerConfig) {
		c.OnStream = func(_ Link, s Stream) {
			defer s.Close()
			data, _ := io.ReadAll(s)
			time.Sleep(800 * time.Millisecond)
			_, _ = s.Write(data)
			served.Add(1)
		}
	})
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	waitUp(t, b.mgr.Link(a.info.EndpointID), 5*time.Second)

	// A request is in flight when b announces its restart.
	inflight := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s, err := la.OpenStream(ctx, kongproto.LaneNormal)
		if err != nil {
			inflight <- err
			return
		}
		defer s.Close()
		_, _ = s.Write([]byte("in flight"))
		_ = s.CloseWrite()
		got, err := io.ReadAll(s)
		if err == nil && string(got) != "in flight" {
			err = io.ErrUnexpectedEOF
		}
		inflight <- err
	}()
	time.Sleep(200 * time.Millisecond)
	b.mgr.Leave(GoingAwayRestart, 5*time.Second)
	waitState(t, la, LinkRestarting, 5*time.Second)

	// A new request waits for b instead of failing.
	waited := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s, err := la.OpenStream(ctx, kongproto.LaneNormal)
		if err != nil {
			waited <- err
			return
		}
		defer s.Close()
		_, _ = s.Write([]byte("after restart"))
		_ = s.CloseWrite()
		got, err := io.ReadAll(s)
		if err == nil && string(got) != "after restart" {
			err = io.ErrUnexpectedEOF
		}
		waited <- err
	}()

	// b lets the request in flight finish before it goes.
	dctx, dcancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer dcancel()
	if !b.mgr.Drain(dctx) {
		t.Fatal("drain did not finish while a request was in flight")
	}
	if err := <-inflight; err != nil {
		t.Fatalf("request in flight during the restart notice: %v", err)
	}
	b.mgr.Disconnect()
	time.Sleep(500 * time.Millisecond)
	select {
	case err := <-waited:
		t.Fatalf("a request to a restarting device ended early: %v", err)
	default:
	}
	if la.State() != LinkRestarting {
		t.Fatalf("link is %v while b restarts, want restarting", la.State())
	}
	returned := time.Now()
	b.mgr.Return()
	waitUp(t, la, 5*time.Second)
	t.Logf("resumed %v after b returned", time.Since(returned))
	if err := <-waited; err != nil {
		t.Fatalf("request after the restart: %v", err)
	}
	if downs := a.eventsOf("down"); len(downs) != 0 {
		t.Fatalf("a planned restart took the link down: %+v", downs)
	}
	if len(a.eventsOf("restarting")) != 1 {
		t.Fatalf("restarting events = %d, want 1", len(a.eventsOf("restarting")))
	}
}

func TestLinkSuspendNoticeTakesLinkDown(t *testing.T) {
	setFaults(t)
	a, b := newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	waitUp(t, b.mgr.Link(a.info.EndpointID), 5*time.Second)

	b.mgr.Leave(GoingAwaySuspend, 0)
	waitState(t, la, LinkDown, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := la.OpenStream(ctx, kongproto.LaneNormal); err == nil {
		t.Fatal("a stream to a sleeping device opened")
	}
	if time.Since(start) > time.Second {
		t.Fatal("a stream to a sleeping device waited instead of failing")
	}
	downs := a.eventsOf("down")
	if len(downs) != 1 || !strings.Contains(downs[0].Reason, "suspend") {
		t.Fatalf("down events = %+v, want one naming the suspend", downs)
	}
	// When it wakes it dials back at once, and what it asks for right away
	// waits for the link.
	b.mgr.Disconnect()
	b.mgr.Return()
	echo(t, b.mgr.Link(a.info.EndpointID), "first words")
	waitUp(t, la, 10*time.Second)
	echo(t, la, "awake")
}
