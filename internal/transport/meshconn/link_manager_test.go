package meshconn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

type testDevice struct {
	ep      irohp2p.Endpoint
	info    irohp2p.EndpointInfo
	tailnet string
	mgr     *Manager

	mu     sync.Mutex
	events []LinkEvent
}

func (d *testDevice) device(direct, tailnet bool) Device {
	dev := Device{Key: d.info.EndpointID}
	if direct {
		for _, a := range d.info.DirectAddrs {
			if _, port, err := net.SplitHostPort(a); err == nil {
				dev.DirectAddrs = []string{net.JoinHostPort("127.0.0.1", port)}
				break
			}
		}
	}
	if tailnet {
		dev.TailnetAddrs = []string{d.tailnet}
	}
	return dev
}

func (d *testDevice) eventsOf(kind string) []LinkEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []LinkEvent
	for _, e := range d.events {
		if e.Event == kind {
			out = append(out, e)
		}
	}
	return out
}

// waitMove waits for the first path_changed event after since that took the
// link to one of paths, and returns it.
func waitMove(t *testing.T, d *testDevice, since time.Time, timeout time.Duration, paths ...string) LinkEvent {
	t.Helper()
	for end := time.Now().Add(timeout); ; {
		for _, ev := range d.eventsOf("path_changed") {
			if ev.At.After(since) && slices.Contains(paths, ev.Path) {
				return ev
			}
		}
		if time.Now().After(end) {
			t.Fatalf("no move to %v after %v: %+v", paths, since, d.eventsOf("path_changed"))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func setFaults(t *testing.T, rules ...irohp2p.FaultRule) {
	t.Helper()
	f, err := irohp2p.NewFaults()
	if err != nil {
		t.Fatalf("faults: %v", err)
	}
	if err := f.Set(rules); err != nil {
		t.Fatalf("set faults: %v", err)
	}
}

// extraLANBlocked returns rules that block every LAN address of this
// machine but the first, which leaves test devices one LAN road between
// them, as on a machine on one network. Rules match in order: put these
// before the others.
func extraLANBlocked(d *testDevice) []irohp2p.FaultRule {
	ips := lanIPs(d)
	var rules []irohp2p.FaultRule
	for _, ip := range ips[min(1, len(ips)):] {
		rules = append(rules, irohp2p.FaultRule{Road: "direct", IP: ip, Blocked: true})
	}
	return rules
}

// lanIPs returns this machine's LAN addresses among a test device's direct
// addresses, sorted.
func lanIPs(d *testDevice) []string {
	var ips []string
	for _, addr := range d.info.DirectAddrs {
		ap, err := netip.ParseAddrPort(addr)
		if err == nil && ap.Addr().Is4() && ap.Addr().IsPrivate() && !slices.Contains(ips, ap.Addr().String()) {
			ips = append(ips, ap.Addr().String())
		}
	}
	slices.Sort(ips)
	return ips
}

// localBridgeBlocked returns rules that block direct paths to this machine's
// private addresses that the test devices do not advertise. Both endpoints
// run on one host, so the kernel also answers them on interfaces such as a
// VM bridge; two real devices cannot reach those, and letting the selector
// settle on one would measure a road the network does not offer.
func localBridgeBlocked(advertised map[string]bool) []irohp2p.FaultRule {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var rules []irohp2p.FaultRule
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			v4 := ip.To4()
			if v4 == nil || !v4.IsPrivate() {
				continue
			}
			s := v4.String()
			if advertised[s] || seen[s] {
				continue
			}
			seen[s] = true
			rules = append(rules, irohp2p.FaultRule{Road: "direct", IP: s, Blocked: true})
		}
	}
	return rules
}

// advertisedLANs collects lanIPs into a set for localBridgeBlocked.
func advertisedLANs(d *testDevice) map[string]bool {
	out := map[string]bool{}
	for _, ip := range lanIPs(d) {
		out[ip] = true
	}
	return out
}

// waitOnLAN waits until the link is on this machine's LAN address, when it
// has one: the LAN rule moves the link there once that path has answered
// for a few seconds. The test devices dial each other at the loopback
// address, which stands in for the router's public address.
func waitOnLAN(t *testing.T, d *testDevice, l Link, within time.Duration) {
	t.Helper()
	ips := lanIPs(d)
	if len(ips) == 0 {
		return
	}
	start := time.Now()
	for time.Since(start) < within {
		if info, ok := LinkPath(l); ok {
			if ap, err := netip.ParseAddrPort(info.SelectedAddr); err == nil && slices.Contains(ips, ap.Addr().String()) {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("link not on the LAN (%v) after %v; paths: %s", ips, within, describePaths(l))
}

func newTestDevice(t *testing.T, opts ...func(*ManagerConfig)) *testDevice {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ep, err := irohp2p.NewEndpoint()
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) || strings.Contains(err.Error(), "is not built") {
			t.Skipf("irohp2p not built here: %v", err)
		}
		t.Fatal(err)
	}
	var key [32]byte
	_, _ = rand.Read(key[:])
	info, err := ep.Start(ctx, irohp2p.EndpointConfig{
		SecretKeyHex:         hex.EncodeToString(key[:]),
		ALPN:                 LinkALPN,
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		t.Fatalf("start endpoint: %v", err)
	}
	tn, err := ep.SetTailnet(ctx, irohp2p.TailnetConfig{Bind: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("tailnet: %v", err)
	}
	d := &testDevice{ep: ep, info: info, tailnet: tn.Addr}
	cfg := ManagerConfig{
		Endpoint: ep,
		LocalKey: info.EndpointID,
		OnStream: func(_ Link, s Stream) {
			defer s.Close()
			_, _ = io.Copy(s, s)
		},
		OnEvent: func(e LinkEvent) {
			d.mu.Lock()
			d.events = append(d.events, e)
			d.mu.Unlock()
		},
	}
	for _, o := range opts {
		o(&cfg)
	}
	d.mgr = NewManager(cfg)
	t.Cleanup(func() {
		d.mgr.Close()
		_ = ep.Close()
	})
	return d
}

func waitUp(t *testing.T, l Link, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if l.State() == LinkUp {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("link to %s not up after %v (state %v)", shortKey(l.Peer()), within, l.State())
}

// waitOneConnection waits until both sides of a pair that both dialed have
// kept the same connection for half a second: the two may agree on one
// before the lower key's own dial lands and takes its place.
func waitOneConnection(t *testing.T, a, b Link, within time.Duration) {
	t.Helper()
	pa, pb := a.(*peerLink), b.(*peerLink)
	var held *quicConn
	var since time.Time
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		pa.mu.Lock()
		ca := pa.conn
		pa.mu.Unlock()
		pb.mu.Lock()
		cb := pb.conn
		pb.mu.Unlock()
		agreed := ca != nil && cb != nil && !ca.closed() && !cb.closed() && ca.initiator == cb.initiator
		switch {
		case !agreed:
			held = nil
		case ca != held:
			held, since = ca, time.Now()
		case time.Since(since) >= 500*time.Millisecond:
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the two sides kept no common connection within %v", within)
}

func echo(t *testing.T, l Link, msg string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := l.OpenStream(ctx, kongproto.LaneInteractive)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer s.Close()
	if _, err := s.Write([]byte(msg)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = s.CloseWrite()
	got, err := io.ReadAll(s)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != msg {
		t.Fatalf("echo = %q, want %q", got, msg)
	}
}

func selectedPath(l Link) string {
	pl, ok := l.(*peerLink)
	if !ok {
		return ""
	}
	pl.mu.Lock()
	c := pl.conn
	pl.mu.Unlock()
	if c == nil {
		return ""
	}
	info, err := c.conn.Info()
	if err != nil {
		return ""
	}
	return info.PathKind
}

func waitPath(t *testing.T, l Link, kind string, within time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < within {
		if selectedPath(l) == kind {
			return time.Since(start)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("path not %s after %v (now %q); paths: %s", kind, within, selectedPath(l), describePaths(l))
	return 0
}

// waitAlivePath waits until the link's connection has a live path of kind,
// selected or not.
func waitAlivePath(t *testing.T, l Link, kind string, within time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < within {
		pl := l.(*peerLink)
		pl.mu.Lock()
		c := pl.conn
		pl.mu.Unlock()
		if c != nil {
			if info, err := c.conn.Info(); err == nil {
				for _, p := range info.Paths {
					if p.Kind == kind && p.Alive {
						return time.Since(start)
					}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no live %s path after %v; paths: %s", kind, within, describePaths(l))
	return 0
}

func describePaths(l Link) string {
	pl, ok := l.(*peerLink)
	if !ok {
		return ""
	}
	pl.mu.Lock()
	c := pl.conn
	pl.mu.Unlock()
	if c == nil {
		return "no connection"
	}
	info, err := c.conn.Info()
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	for _, p := range info.Paths {
		fmt.Fprintf(&b, "[%s %s rtt=%dms loss=%d‰ selected=%v alive=%v] ", p.Kind, p.Addr, p.RTTMs, p.LossPermille, p.Selected, p.Alive)
	}
	return b.String()
}

// keepBusy sends a small echo every 50 ms so loss is measured on real
// traffic, until stop is closed.
func keepBusy(l Link, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(50 * time.Millisecond):
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		s, err := l.OpenStream(ctx, kongproto.LaneNormal)
		if err == nil {
			_, _ = s.Write([]byte("x"))
			_ = s.CloseWrite()
			_, _ = io.ReadAll(s)
			_ = s.Close()
		}
		cancel()
	}
}

// dialLoops counts the goroutines dialing a device.
func dialLoops() int {
	buf := make([]byte, 1<<20)
	return strings.Count(string(buf[:runtime.Stack(buf, true)]), "(*peerLink).dialLoop(")
}

func TestLinkStopsDialingOnceRemovedOrClosed(t *testing.T) {
	// Nothing gets through, so a dial is in flight when the device is
	// removed or the manager closes: the cancelled dial must end the loop,
	// not start the next dial at once.
	setFaults(t, irohp2p.FaultRule{Road: "direct", Blocked: true})
	t.Cleanup(func() { setFaults(t) })
	a, b, c := newTestDevice(t), newTestDevice(t), newTestDevice(t)
	before := dialLoops()
	waitLoops := func(what string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for dialLoops() > before && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if n := dialLoops(); n > before {
			t.Fatalf("%d dial loops still running after %s", n-before, what)
		}
	}

	a.mgr.SetDevices([]Device{b.device(true, false)})
	time.Sleep(300 * time.Millisecond)
	a.mgr.SetDevices(nil)
	waitLoops("the device was removed")
	events := len(a.eventsOf("connecting"))
	time.Sleep(300 * time.Millisecond)
	if n := len(a.eventsOf("connecting")); n != events {
		t.Fatalf("a removed device was dialed %d more times", n-events)
	}

	c.mgr.SetDevices([]Device{b.device(true, false)})
	time.Sleep(300 * time.Millisecond)
	c.mgr.Close()
	waitLoops("the manager closed")
}

func TestLinkBothDialKeepOneConnection(t *testing.T) {
	setFaults(t)
	a, b := newTestDevice(t), newTestDevice(t)
	// Both sides register each other at once, so both dial.
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la, lb := a.mgr.Link(b.info.EndpointID), b.mgr.Link(a.info.EndpointID)
	waitUp(t, la, 10*time.Second)
	waitUp(t, lb, 10*time.Second)
	time.Sleep(500 * time.Millisecond)

	ca, cb := la.(*peerLink).conn, lb.(*peerLink).conn
	if ca == nil || cb == nil {
		t.Fatal("no connection")
	}
	lower := min(normalizeKey(a.info.EndpointID), normalizeKey(b.info.EndpointID))
	if ca.initiator != cb.initiator {
		t.Fatalf("the two sides kept different connections: %s vs %s", shortKey(ca.initiator), shortKey(cb.initiator))
	}
	if ups := len(a.eventsOf("up")) + len(b.eventsOf("up")); ups > 2 && ca.initiator != lower {
		t.Fatalf("after a simultaneous dial the kept connection was dialed by %s, want the lower key %s", shortKey(ca.initiator), shortKey(lower))
	}
	// The connection one side closes for the other's is no outage.
	if downs := append(a.eventsOf("down"), b.eventsOf("down")...); len(downs) > 0 {
		t.Fatalf("a simultaneous dial reported the link down: %+v", downs)
	}
	echo(t, la, "a to b")
	echo(t, lb, "b to a")
}

func TestLinkTailnetOnlyNetwork(t *testing.T) {
	// Direct roads are blocked; only the tailnet gets through.
	setFaults(t, irohp2p.FaultRule{Road: "direct", Blocked: true})
	t.Cleanup(func() { setFaults(t) })
	a, b := newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitPath(t, la, "tailnet", 5*time.Second)
	echo(t, la, "over the tailnet")
}

func TestLinkTailnetPathThroughOneWayACL(t *testing.T) {
	// Each side's Tailscale node refuses flows it did not open, as a node
	// does with a sender its ACL refuses (tag:dev may reach tag:remote,
	// tag:remote may not reach tag:dev). Only a dials, so a alone opens the
	// tailnet path, and b's node refuses it until b, which accepted the
	// link, knocks on a's tailnet address and so opens the flow itself.
	a, b := newTestDevice(t), newTestDevice(t)
	refusesOthers := func(addr string) irohp2p.FaultRule {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("tailnet address %q: %v", addr, err)
		}
		p, _ := strconv.Atoi(port)
		return irohp2p.FaultRule{Road: "tailnet", IP: host, Port: p, RepliesOnly: true}
	}
	setFaults(t, refusesOthers(a.tailnet), refusesOthers(b.tailnet))
	t.Cleanup(func() { setFaults(t) })
	a.mgr.SetDevices([]Device{b.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	// b learns a's roads only now, with the link up, so b never dials.
	b.mgr.SetDevices([]Device{a.device(true, true)})
	// A knock goes out at most 5 s after b learns a's tailnet address, and
	// a tries the road again every 5 s.
	took := waitAlivePath(t, la, "tailnet", 15*time.Second)
	t.Logf("the tailnet path opened %v after b registered a", took)
	if c := la.(*peerLink).conn; c == nil || c.initiator != normalizeKey(a.info.EndpointID) {
		t.Fatalf("the link is not a's dial, so b's own dial may have opened the flow")
	}
	if dials := len(b.eventsOf("connecting")); dials > 0 {
		t.Fatalf("b dialed a %d times; only a may dial in this test", dials)
	}
	echo(t, la, "a to b over the tailnet")
	echo(t, b.mgr.Link(a.info.EndpointID), "b to a over the tailnet")
}

func TestLinkPathDeathMovesWithoutDrop(t *testing.T) {
	// Direct is the faster road; the tailnet is slower but alive.
	setFaults(t, irohp2p.FaultRule{Road: "tailnet", DelayMs: 15})
	t.Cleanup(func() { setFaults(t) })
	a, b := newTestDevice(t), newTestDevice(t)
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	waitPath(t, la, "direct", 25*time.Second)
	downsBefore := len(a.eventsOf("down"))

	died := time.Now()
	setFaults(t, irohp2p.FaultRule{Road: "direct", Blocked: true}, irohp2p.FaultRule{Road: "tailnet", DelayMs: 15})
	took := waitPath(t, la, "tailnet", 6*time.Second)
	t.Logf("traffic moved to the tailnet %v after the direct road died", took)
	if la.State() != LinkUp || len(a.eventsOf("down")) != downsBefore {
		t.Fatalf("the link dropped while its path moved: state %v, downs %v", la.State(), a.eventsOf("down"))
	}
	echo(t, la, "still here")
	// The journal says the road died, and names it.
	ev := waitMove(t, a, died, 3*time.Second, "tailnet")
	if ev.Reason != "dead" || ev.Move == nil || ev.Move.HoldMs != 0 || (ev.Move.From.Path != "direct" && ev.Move.From.Path != "lan") || ev.Move.To.Path != "tailnet" {
		t.Fatalf("move off the dead road journaled as %q %+v", ev.Reason, ev.Move)
	}
}

func TestLinkLossyDirectMovesToCleanRoadAndBack(t *testing.T) {
	gateOnly(t)
	// Clean: direct about 50 ms round trip, the tailnet about 80 ms, as a
	// relay beside a good direct line. At 13% loss the direct road costs
	// about 150 ms, so the tailnet is the better road while it lasts; clean
	// again, the direct road is more than 20% cheaper and wins it back once
	// the minute that shows its losses has passed.
	a, b := newTestDevice(t), newTestDevice(t)
	// One LAN road, as on a machine on one network. On a machine on two
	// (wired and Wi-Fi) both test devices share both, every road here
	// loses at once, and the link first tries the other LAN address, which
	// looks clean on its probes alone: right for two separate networks, not
	// the road this test measures.
	oneLAN := extraLANBlocked(a)
	oneLAN = slices.Concat(oneLAN, localBridgeBlocked(advertisedLANs(a)))
	clean := slices.Concat(oneLAN, []irohp2p.FaultRule{{Road: "direct", DelayMs: 25}, {Road: "tailnet", DelayMs: 40}})
	setFaults(t, clean...)
	t.Cleanup(func() { setFaults(t) })
	a.mgr.SetDevices([]Device{b.device(true, true)})
	b.mgr.SetDevices([]Device{a.device(true, true)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	stop := make(chan struct{})
	defer close(stop)
	go keepBusy(la, stop)
	go func() {
		start := time.Now()
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
			t.Logf("%5.1fs %s", time.Since(start).Seconds(), describePaths(la))
		}
	}()
	waitPath(t, la, "direct", 30*time.Second)
	// The loss starts once the link has settled on the LAN, so the move
	// measured is the one off the lossy road, not the earlier one onto the
	// LAN.
	waitOnLAN(t, a, la, 30*time.Second)

	// The direct road starts losing 13% of its packets.
	lossy := time.Now()
	setFaults(t, slices.Concat(oneLAN, []irohp2p.FaultRule{{Road: "direct", DelayMs: 25, LossPermille: 130}, {Road: "tailnet", DelayMs: 40}})...)
	took := waitPath(t, la, "tailnet", 20*time.Second)
	t.Logf("moved off the lossy direct road after %v", took)
	// The journal says the tailnet was cheaper for the whole hold, and what
	// both roads measured: the road left losing, the road taken clean.
	ev := waitMove(t, a, lossy, 3*time.Second, "tailnet")
	t.Logf("journaled %q %+v", ev.Reason, ev.Move)
	if ev.Reason != "cheaper" || ev.Move == nil || ev.Move.HoldMs < 10_000 || ev.Move.From.LossPermille < 30 || ev.Move.To.Path != "tailnet" || ev.Move.To.RTTMs <= 0 {
		t.Fatalf("move off the lossy road journaled as %q %+v", ev.Reason, ev.Move)
	}

	recovered := time.Now()
	setFaults(t, clean...)
	back := waitPath(t, la, "direct", 90*time.Second)
	t.Logf("returned to the direct road %v after it recovered", back)
	if la.State() != LinkUp {
		t.Fatalf("link state %v", la.State())
	}
	if ev := waitMove(t, a, recovered, 3*time.Second, "lan", "direct"); ev.Reason != "cheaper" && ev.Reason != "lan" {
		t.Fatalf("return to the direct road journaled as %q %+v", ev.Reason, ev.Move)
	}
}

func TestReconnectSchedule(t *testing.T) {
	want := []time.Duration{0, time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second}
	for i, w := range want {
		if got := reconnectDelay(i); got != w {
			t.Fatalf("attempt %d waits %v, want %v", i, got, w)
		}
	}
	for i := 5; i < 50; i++ {
		if got := reconnectDelay(i); got < 48*time.Second || got > 72*time.Second {
			t.Fatalf("attempt %d waits %v, want 60 s +/- 20%%", i, got)
		}
	}
}

func TestKeepNewGlare(t *testing.T) {
	lo, hi := strings.Repeat("1", 64), strings.Repeat("f", 64)
	now := time.Now()
	mk := func(init string, at time.Time) *quicConn { return &quicConn{initiator: init, createdAt: at} }
	// Dialed at once: the lower key's connection stays, on both sides.
	if keepNew(mk(lo, now), mk(hi, now.Add(time.Second)), lo, hi) {
		t.Fatal("lower side replaced its own connection with the higher side's")
	}
	if !keepNew(mk(hi, now), mk(lo, now.Add(time.Second)), hi, lo) {
		t.Fatal("higher side kept its own connection over the lower side's")
	}
	// Long after: the newer one wins (the old one is half-open).
	if !keepNew(mk(lo, now), mk(hi, now.Add(time.Minute)), lo, hi) {
		t.Fatal("a fresh connection after a restart was refused")
	}
	// Same dialer again: the new one replaces the old.
	if !keepNew(mk(hi, now), mk(hi, now.Add(time.Second)), lo, hi) {
		t.Fatal("a redial from the same side was refused")
	}
}

func TestPathClassNamesHomeNetworkApartFromInternet(t *testing.T) {
	for _, c := range []struct{ kind, addr, want string }{
		{"direct", "192.168.1.40:7633", "lan"},
		{"direct", "10.0.0.2:4000", "lan"},
		{"direct", "[fe80::1]:4000", "lan"},
		{"direct", "[fd00::2]:4000", "lan"},
		{"direct", "127.0.0.1:4000", "lan"},
		{"direct", "[::ffff:192.168.1.40]:7633", "lan"},
		{"direct", "203.0.113.67:59388", "direct"},
		{"direct", "[2001:db8::1]:4000", "direct"},
		{"direct", "not-an-address", "direct"},
		{"tailnet", "100.101.2.3:7843", "tailnet"},
		{"relay", "https://relay.example/", "relay"},
	} {
		if got := PathClass(c.kind, c.addr); got != c.want {
			t.Errorf("PathClass(%q, %q) = %q, want %q", c.kind, c.addr, got, c.want)
		}
	}
}
