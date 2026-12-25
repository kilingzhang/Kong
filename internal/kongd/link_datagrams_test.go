//go:build !ios && !android

package kongd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type datagramHit struct {
	kind    byte
	payload []byte
}

func collectDatagrams(hub *meshconn.DatagramHub, tag uint32) (<-chan datagramHit, func()) {
	got := make(chan datagramHit, 16)
	stop := hub.Register(tag, func(kind byte, payload []byte) {
		got <- datagramHit{kind, append([]byte(nil), payload...)}
	})
	return got, stop
}

func waitDatagram(t *testing.T, got <-chan datagramHit, kind byte, payload []byte) {
	t.Helper()
	select {
	case hit := <-got:
		if hit.kind != kind || !bytes.Equal(hit.payload, payload) {
			t.Fatalf("got datagram kind %d %q, want kind %d %q", hit.kind, hit.payload, kind, payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("datagram %q never arrived", payload)
	}
}

// Media of a host stream an app opens to another device crosses this
// server: the device's datagrams reach the app on its local link, and the
// app's reach the device, by the session's tag.
func TestHostStreamMediaBridgesAppAndPeerLink(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// The server's link to the device, and the device's end of it.
	toPeer, fromPeer := make(chan []byte, 16), make(chan []byte, 16)
	serverSide := meshconn.NewDatagramHub(newFakeAlignDgramConn(toPeer, fromPeer))
	peerSide := meshconn.NewDatagramHub(newFakeAlignDgramConn(fromPeer, toPeer))
	defer serverSide.Close()
	defer peerSide.Close()

	app := meshconn.LocalLink(cfg.SocketPath)
	defer app.Close()
	if err := meshconn.OpenLocalDatagrams(ctx, app, "client:viewer"); err != nil {
		t.Fatal(err)
	}
	appHub := meshconn.LinkDatagrams(app)
	if appHub.MaxPayloadSize() <= 0 {
		t.Fatal("the local link carries no datagrams after opening its channel")
	}

	const tag = 0xabc
	hostStream := func(clientID string) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, "/api/host/stream?session_id=s1&ticket=t1&media=iroh_rtp&tag=abc", nil)
		r.Header.Set(kongproto.HeaderClient, clientID)
		return r
	}
	query, end := srv.hostStreamMedia(hostStream("client:viewer"), serverSide)
	if v, _ := url.ParseQuery(query); v.Get("media") != "iroh_rtp" || v.Get("tag") != "abc" {
		t.Fatalf("bridged host stream lost its media request: %q", query)
	}
	appGot, stopApp := collectDatagrams(appHub, tag)
	defer stopApp()
	peerGot, stopPeer := collectDatagrams(peerSide, tag)
	defer stopPeer()

	if err := peerSide.Send(tag, kongproto.IrohDgramKindRTP, []byte("frame-1")); err != nil {
		t.Fatal(err)
	}
	waitDatagram(t, appGot, kongproto.IrohDgramKindRTP, []byte("frame-1"))
	if err := appHub.Send(tag, kongproto.IrohDgramKindInput, []byte("click")); err != nil {
		t.Fatal(err)
	}
	waitDatagram(t, peerGot, kongproto.IrohDgramKindInput, []byte("click"))

	// Once the host stream ends, its datagrams stop crossing.
	end()
	_ = peerSide.Send(tag, kongproto.IrohDgramKindRTP, []byte("late"))
	select {
	case hit := <-appGot:
		t.Fatalf("datagram %q crossed after the host stream ended", hit.payload)
	case <-time.After(200 * time.Millisecond):
	}

	// A link that is being made anew says of no datagram how large it may be.
	remade := newFakeAlignDgramConn(toPeer, fromPeer)
	remade.maxMTU = 0
	hub := meshconn.NewDatagramHub(remade)
	defer hub.Close()
	query, end = srv.hostStreamMedia(hostStream("client:viewer"), hub)
	end()
	if v, _ := url.ParseQuery(query); v.Get("media") != "iroh_rtp" {
		t.Fatalf("host stream over a link that is being made anew lost its media request: %q", query)
	}

	// An app without a channel gets its media on the stream itself.
	query, end = srv.hostStreamMedia(hostStream("client:other"), serverSide)
	end()
	if v, _ := url.ParseQuery(query); v.Has("media") || v.Has("tag") {
		t.Fatalf("host stream of an app without a channel still asks for datagrams: %q", query)
	}
}

// hijackedConn is an answer whose connection is a pipe.
type hijackedConn struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (h hijackedConn) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

// The app asks for media as soon as it hears that its channel is open, and the
// server has to know of the channel by then.
func TestDatagramChannelCountsBeforeTheAppHearsOfIt(t *testing.T) {
	s := &Server{}
	server, app := net.Pipe()
	defer app.Close()
	r := httptest.NewRequest(http.MethodPost, kongproto.LinkDatagramsPath, nil)
	r.Header.Set("Upgrade", kongproto.LinkDatagramsProtocol)
	r.Header.Set(kongproto.HeaderClient, "client:viewer")
	uid := os.Getuid()
	r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}))
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		s.handleLinkDatagrams(hijackedConn{httptest.NewRecorder(), server}, r)
	}()
	held := func() bool {
		ports := s.datagramPorts()
		ports.mu.Lock()
		defer ports.mu.Unlock()
		return ports.ports["client:viewer"] != nil
	}
	// The server is still busy with its answer when the first byte is read.
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(app, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if !held() {
		t.Fatal("the app hears of a channel the server does not know of yet")
	}
	_ = app.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the channel outlives its app")
	}
	if held() {
		t.Fatal("the server still holds the channel of an app that is gone")
	}
}

// Links close while the link service holds its own lock (shutdown, new relay
// settings, a proxy switch); telling apps about it must not wait on that
// lock.
func TestLinkServiceClosesLiveLinks(t *testing.T) {
	srvA, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	_, _, cardB := startLinkedTestServer(t, daemonctl.Config{})
	dev, ok := meshconn.DeviceFromCard(cardB)
	if !ok {
		t.Fatal("B's card introduces no device")
	}
	release := srvA.transports.links.Hold(dev)
	defer release()
	waitCond(t, 8*time.Second, "A's link to B", func() bool {
		st, ok := srvA.transports.links.Status(dev.Key)
		return ok && st.State == meshconn.LinkUp
	})
	done := make(chan struct{})
	go func() {
		srvA.transports.links.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the link service with a live link hung")
	}
}

// Only this computer's user opens a datagram channel.
func TestLinkDatagramsRequireLocalUser(t *testing.T) {
	s := &Server{}
	r, _ := http.NewRequest(http.MethodPost, kongproto.LinkDatagramsPath, nil)
	r.Header.Set("Upgrade", kongproto.LinkDatagramsProtocol)
	r.Header.Set(kongproto.HeaderClient, "client:x")
	r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Transport: "link"}))
	w := httptest.NewRecorder()
	s.handleLinkDatagrams(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("remote caller opened a datagram channel: %d", w.Code)
	}
}

// A node client reaches a device through its own server: requests carry the
// node, it has the node's features, and it follows the server's link to it.
func TestNodeClientTalksThroughItsServer(t *testing.T) {
	srv, cfg, _, _, _ := startInProcessServer(t, false, false)
	srv.RegisterMethod("remotehost.status", func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return map[string]bool{"ok": true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Its requests name the node: an unknown one cannot be reached.
	if _, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, Node: "host:nowhere"}); err == nil {
		t.Fatal("a node client to an unknown device connected")
	}

	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, Node: srv.hostID, ClientLabel: "node-client"})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)
	if err := cli.Call(ctx, "remotehost.status", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Its host stream goes out through the server's mesh proxy to the
	// node's host stream, which refuses who is not among its devices.
	if _, err := cli.StartHostStream(ctx, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display"}}); err == nil || !strings.Contains(err.Error(), kongproto.ErrCodeNotInDevices) {
		t.Fatalf("host stream did not reach the node: %v", err)
	}
	for _, f := range srv.welcomeFeatures() {
		if !cli.SupportsFeature(f) {
			t.Fatalf("node client lacks the node's feature %q", f)
		}
	}

	srv.mu.Lock()
	srv.broadcastAllLocked(kongproto.EventMeshLinkChanged, kongproto.MeshLinkStatus{NodeID: "host:elsewhere", DeviceKey: "k2", State: "up", Path: "direct", RTTMs: 5})
	srv.broadcastAllLocked(kongproto.EventMeshLinkChanged, kongproto.MeshLinkStatus{NodeID: srv.hostID, DeviceKey: "k1", State: "up", Path: "relay", RTTMs: 80})
	srv.mu.Unlock()
	waitCond(t, 3*time.Second, "the node client to follow its link", func() bool {
		pi, ok := cli.IrohPathInfo()
		return ok && pi.PathKind == "relay" && pi.RTTMs == 80
	})
	if got := cli.ResolvedTransport(); got != "relay" {
		t.Fatalf("node client transport %q, want relay", got)
	}
	srv.mu.Lock()
	srv.broadcastAllLocked(kongproto.EventMeshLinkChanged, kongproto.MeshLinkStatus{NodeID: srv.hostID, DeviceKey: "k1", State: "down"})
	srv.mu.Unlock()
	waitCond(t, 3*time.Second, "the node client to see its link down", func() bool {
		_, ok := cli.IrohPathInfo()
		return !ok
	})
}
