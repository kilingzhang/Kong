//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/portfwd"
)

// laneConn notes the priority its stream was given last.
type laneConn struct {
	net.Conn
	priority *atomic.Int64
}

func (c laneConn) SetPriority(p int) error {
	c.priority.Store(int64(p))
	return nil
}

// A click overtakes an upload on the way to the other computer only if the
// server in between sends both on in the lane they came in. It used to open every
// stream in the same one.
func TestForwardedStreamsKeepTheirLane(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{})
	other := httptest.NewServer(&testrpc.Server{Other: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "page")
	})})
	defer other.Close()
	var priority atomic.Int64
	cli, err := kongrpc.ConnectControl(t.Context(), kongrpc.ClientOptions{CustomDial: func(ctx context.Context) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", other.Listener.Addr().String())
		priority.Store(int64(meshconn.LaneFrom(ctx).Policy().Priority))
		return laneConn{conn, &priority}, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())
	hub := srv.transports.peerHub
	hub.mu.Lock()
	hub.peers["host:other"] = &peerEntry{client: cli, online: true}
	hub.mu.Unlock()
	defer func() {
		hub.mu.Lock()
		delete(hub.peers, "host:other")
		hub.mu.Unlock()
	}()

	uid := os.Getuid()
	here := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.handleMeshNodeProxyHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, here)))
	}))
	defer app.Close()
	for _, tt := range []struct {
		path, upgrade string
		size          int
		lane          kongproto.Lane
	}{
		{"/api/host/stream", "websocket", 0, kongproto.LaneInteractive},
		{"/api/data", "websocket", 0, kongproto.LaneInteractive},
		{portfwd.BrowsePath, "", 0, kongproto.LaneBulk},
		// These two come on the stream the one before leaves behind.
		{"/api/node/loopback/3000/", "", 0, kongproto.LaneNormal},
		{"/api/portfwd/tunnel", "", 0, kongproto.LaneBulk},
		// A question about a file is small, a file may not be.
		{"/api/fs/download", "", 0, kongproto.LaneNormal},
		{"/api/fs/upload", "", 1 << 20, kongproto.LaneBulk},
	} {
		priority.Store(-1)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, app.URL+"/api/mesh/node/host:other"+tt.path, bytes.NewReader(make([]byte, tt.size)))
		if err != nil {
			t.Fatal(err)
		}
		if tt.upgrade != "" {
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", tt.upgrade)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tt.path, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if got, want := priority.Load(), int64(tt.lane.Policy().Priority); got != want {
			t.Errorf("%s went on at priority %d, want %d (%s)", tt.path, got, want, tt.lane)
		}
	}
}
