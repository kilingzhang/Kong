package kongrpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// TestLargeReplyOverASlowLossyRoad is a gate row: a 650 KB session reply
// over a road with 1 s of round trip and 30% loss arrives whole on the
// first try, between two in-process devices on real links. Before the
// request clock, such a reply was cut at its deadline and fetched again,
// every time.
func TestLargeReplyOverASlowLossyRoad(t *testing.T) {
	if os.Getenv("KONG_MESH_GATE") != "1" {
		t.Skip("runs in script/mesh-gate.sh")
	}
	reply := sessionLikeReply(650 << 10)
	var requests atomic.Int32
	a := newRoadDevice(t, nil)
	b := newRoadDevice(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		WriteReply(w, r, http.StatusOK, reply)
	}))
	a.mgr.SetDevices([]meshconn.Device{b.device()})
	b.mgr.SetDevices([]meshconn.Device{a.device()})
	la := a.mgr.Link(b.info.EndpointID)
	for end := time.Now().Add(15 * time.Second); la.State() != meshconn.LinkUp; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("link not up: %v", la.State())
		}
	}

	faults, err := irohp2p.NewFaults()
	if err != nil {
		t.Fatalf("faults: %v", err)
	}
	if err := faults.Set([]irohp2p.FaultRule{{Road: "direct", DelayMs: 500, LossPermille: 300}}); err != nil {
		t.Fatalf("set faults: %v", err)
	}
	t.Cleanup(func() { _ = faults.Set(nil) })

	c := &Client{opts: ClientOptions{Link: la, HostLabel: "studio"}}
	var got json.RawMessage
	start := time.Now()
	if err := c.Call(context.Background(), "agent.session.attach", map[string]any{"session_id": "s1"}, &got); err != nil {
		t.Fatalf("after %v: %v (%s)", time.Since(start).Round(time.Millisecond), err, describeRoad(la))
	}
	t.Logf("650 KB reply arrived in %v over %s", time.Since(start).Round(time.Millisecond), describeRoad(la))
	if !bytes.Equal(got, reply) {
		t.Fatalf("reply of %d bytes arrived as %d", len(reply), len(got))
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("the reply was fetched %d times", n)
	}
}

// sessionLikeReply is a JSON reply of about size bytes whose turns hold
// varied prose, so it compresses about as a real session does.
func sessionLikeReply(size int) []byte {
	words := strings.Fields(`the a session reply turn item tool output file read write diff line change test build
		error warning network device link road relay direct path stream request budget stall clock compress
		agent model message user assistant code function return value string number list map key index
		open close start stop wait retry move hold measure loss delay round trip bytes frame lane queue`)
	rng := mrand.New(mrand.NewPCG(1, 2))
	type item struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	var turns [][]item
	n := 0
	for n < size {
		var turn []item
		for i := 0; i < 6; i++ {
			var b strings.Builder
			for j := 0; j < 40+rng.IntN(120); j++ {
				b.WriteString(words[rng.IntN(len(words))])
				b.WriteByte(' ')
			}
			it := item{ID: fmt.Sprintf("item-%d-%d", len(turns), i), Kind: []string{"message", "tool", "diff"}[rng.IntN(3)], Text: b.String()}
			n += len(it.Text) + 48
			turn = append(turn, it)
		}
		turns = append(turns, turn)
	}
	out, _ := json.Marshal(map[string]any{"session_id": "s1", "turns": turns})
	return out
}

type roadDevice struct {
	ep   irohp2p.Endpoint
	info irohp2p.EndpointInfo
	mgr  *meshconn.Manager
}

// device is the device as others dial it: its loopback direct address only.
func (d *roadDevice) device() meshconn.Device {
	dev := meshconn.Device{Key: d.info.EndpointID}
	for _, a := range d.info.DirectAddrs {
		if _, port, err := net.SplitHostPort(a); err == nil {
			dev.DirectAddrs = []string{net.JoinHostPort("127.0.0.1", port)}
			break
		}
	}
	return dev
}

// newRoadDevice starts an in-process device whose link streams are served
// by handler.
func newRoadDevice(t *testing.T, handler http.Handler) *roadDevice {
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
	info, err := ep.Start(ctx, meshconn.EndpointConfigForLinks(irohp2p.EndpointConfig{
		SecretKeyHex:         hex.EncodeToString(key[:]),
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}))
	if err != nil {
		t.Fatalf("start endpoint: %v", err)
	}
	ln := &roadStreamListener{conns: make(chan net.Conn, 16), done: make(chan struct{})}
	d := &roadDevice{ep: ep, info: info}
	d.mgr = meshconn.NewManager(meshconn.ManagerConfig{
		Endpoint: ep,
		LocalKey: info.EndpointID,
		Hello: func() kongproto.Hello {
			return kongproto.NewHello("test", kongproto.DeviceKindComputer, []string{"agent.session.attach"})
		},
		OnStream: func(l meshconn.Link, s meshconn.Stream) {
			select {
			case ln.conns <- &meshconn.LinkConn{Stream: s, Link: l}:
			case <-ln.done:
				_ = s.Close()
			}
		},
	})
	srv := &http.Server{Handler: handler}
	if handler != nil {
		go func() { _ = srv.Serve(ln) }()
	}
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
		d.mgr.Close()
		_ = ep.Close()
	})
	return d
}

func describeRoad(l meshconn.Link) string {
	if info, ok := meshconn.LinkPath(l); ok {
		for _, p := range info.Paths {
			if p.Selected {
				return fmt.Sprintf("%s %d ms, %d‰ lost in the last 10 s", p.Kind, p.RTTMs, p.LossPermille)
			}
		}
		return fmt.Sprintf("%s %d ms", info.PathKind, info.RTTMs)
	}
	return l.State().String()
}

// roadStreamListener hands a device's link streams to its HTTP server.
type roadStreamListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *roadStreamListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *roadStreamListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *roadStreamListener) Addr() net.Addr { return &net.TCPAddr{} }
