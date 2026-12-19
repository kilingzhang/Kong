//go:build !ios && !android

package kongd

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// linkedTestConfig turns on the device link on local addresses only: no
// relay, no discovery.
func linkedTestConfig(cfg daemonctl.Config) daemonctl.Config {
	cfg.IrohP2PEnabled = true
	cfg.IrohDisableDefaultRelay = true
	cfg.IrohDisableDiscovery = true
	return cfg
}

// deviceEndpoint is the endpoint a host record reaches the device on.
func deviceEndpoint(card kongproto.NodeCard) string {
	return kongproto.FormatIrohP2PEndpoint(card.DeviceKey())
}

func linkHandlerServer(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()
	key := testDeviceKey(0x4c)
	srv.devicesList().add(key, "Laptop", "macos", kongproto.DeviceAddedNearby)
	return deviceLinkServer(t, srv, key)
}

// deviceLinkServer serves srv's link handler over plain HTTP to a client
// standing in for the device with key on a LAN link, whether or not that
// device is one of the user's devices.
func deviceLinkServer(t *testing.T, srv *Server, key string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return srv.linkPrincipal(kongproto.Principal{Transport: "link", Path: "lan", Display: "lan", RemoteAddr: "p2p://" + key}, key), nil
	}))
	t.Cleanup(ts.Close)
	return ts
}

// startLinkedTestServer runs a test server whose device link is up (see
// linkedTestConfig) and returns its card. It skips the test on a machine
// with no local address to link on.
func startLinkedTestServer(t *testing.T, extra daemonctl.Config) (*Server, string, kongproto.NodeCard) {
	t.Helper()
	extra.DisableMCPHTTP = true
	srv, _, dir := startPhase1TestServer(t, linkedTestConfig(extra))
	return srv, dir, waitLinkedCard(t, srv)
}

// waitLinkedCard waits for a running server's device link and returns its
// card, skipping the test on a machine with no local address to link on.
func waitLinkedCard(t *testing.T, srv *Server) kongproto.NodeCard {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		card := srv.currentNodeCardLocked()
		srv.mu.Unlock()
		if card.DeviceKey() != "" && len(card.Channels.P2P.DirectAddrs) > 0 {
			return card
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Skip("no device link with a local address on this machine")
	return kongproto.NodeCard{}
}
