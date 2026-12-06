//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestTailscaleAutoAdoptAndDiscoverHosts(t *testing.T) {
	// 1. Start a remote peer Kong server over real direct TLS.
	peerDir := t.TempDir()
	peerSrv, err := NewServer(daemonctl.Config{
		StateDir:         peerDir,
		DirectListenAddr: "127.0.0.1:0",
		AllowAnonymous:   true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer peer: %v", err)
	}
	peerCtx, peerCancel := context.WithCancel(context.Background())
	peerDone := make(chan error, 1)
	go func() { peerDone <- peerSrv.Run(peerCtx) }()
	t.Cleanup(func() { peerCancel(); <-peerDone })
	peerCli, _ := waitConnectLocal(t, peerCtx, t.TempDir(), peerSrv.cfg.Endpoint)
	defer peerCli.Close(peerCtx)
	peerStatus, err := peerCli.ServerStatus(peerCtx)
	if err != nil {
		t.Fatalf("peer ServerStatus: %v", err)
	}
	delayedPeer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-time.After(900 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(peerStatus)
	}))
	defer delayedPeer.Close()
	peerPort, ok := delayedPeer.Listener.Addr().(*net.TCPAddr)
	if !ok || peerPort.Port <= 0 {
		t.Fatalf("expected delayed peer listener port > 0, got %v", delayedPeer.Listener.Addr())
	}

	// 2. Spin up a loopback mDNS responder for a LAN host (different HostID) AND a saved host that must be filtered out.
	lanResp, err := newMDNSResponder("127.0.0.1:0")
	if err != nil {
		t.Fatalf("newMDNSResponder: %v", err)
	}
	defer lanResp.Close()
	lanResp.Update(MDNSAdvertisement{
		HostID:         "lan-only-host",
		Label:          "Mini Server",
		TLSFingerprint: peerStatus.Network.TLSFingerprint,
		Port:           8421,
		IPv4s:          []net.IP{net.IPv4(10, 0, 0, 55)},
	})

	// 3. Spin up a fake host tailscaled Unix socket with:
	//    - Self (UserID 1001, IP 100.64.0.10, CertDomain host-a.tailnet.ts.net)
	//    - Same-account online peer pointing to loopback peerSrv
	//    - Cross-account online peer (UserID 9999, must be excluded)
	//    - Same-account offline peer (Online: false, must be excluded)
	sockDir, err := os.MkdirTemp("", "k-ts-")
	if err != nil {
		t.Fatalf("MkdirTemp sockDir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "ts.sock")
	unixLn, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix tailscaled mock: %v", err)
	}
	defer unixLn.Close()

	kSelf := key.NewNode().Public()
	kPeerSame := key.NewNode().Public()
	kPeerForeign := key.NewNode().Public()
	kPeerOffline := key.NewNode().Public()

	mux := http.NewServeMux()
	mux.HandleFunc("/localapi/v0/status", func(w http.ResponseWriter, _ *http.Request) {
		st := ipnstate.Status{
			BackendState: "Running",
			HaveNodeKey:  true,
			CertDomains:  []string{"host-a.tailnet.ts.net"},
			Self: &ipnstate.PeerStatus{
				ID:           "node-self",
				PublicKey:    kSelf,
				UserID:       tailcfg.UserID(1001),
				HostName:     "host-a",
				DNSName:      "host-a.tailnet.ts.net.",
				TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.10")},
			},
			Peer: map[key.NodePublic]*ipnstate.PeerStatus{
				kPeerSame: {
					ID:           "node-peer-same",
					PublicKey:    kPeerSame,
					UserID:       tailcfg.UserID(1001),
					HostName:     "macbook-pro",
					DNSName:      "macbook-pro.tailnet.ts.net.",
					Online:       true,
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
				},
				kPeerForeign: {
					ID:           "node-peer-foreign",
					PublicKey:    kPeerForeign,
					UserID:       tailcfg.UserID(9999),
					HostName:     "colleague",
					Online:       true,
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
				},
				kPeerOffline: {
					ID:           "node-peer-offline",
					PublicKey:    kPeerOffline,
					UserID:       tailcfg.UserID(1001),
					HostName:     "sleeping-imac",
					Online:       false,
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(st)
	})
	tsdSrv := &http.Server{Handler: mux}
	go func() { _ = tsdSrv.Serve(unixLn) }()
	defer tsdSrv.Close()

	// 4. Start local Kong server with default TailscaleMode ("auto") + mocked TailscaledSocket.
	localDir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{
		StateDir:         localDir,
		TailscaledSocket: sockPath,
		DirectListenAddr: "127.0.0.1:0",
		MDNSDiscoverAddr: lanResp.Addr(),
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer local: %v", err)
	}
	tailnet := srv.transports.tailnet.(*tailnetService)
	tailnet.probePorts = []int{peerPort.Port}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	localCli, _ := waitConnectLocal(t, ctx, localDir, srv.cfg.Endpoint)
	defer localCli.Close(ctx)

	// Wait briefly for tailnet.Apply goroutine inside srv.Run to adopt mock tailscaled.
	var st kongproto.ServerStatus
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, err = localCli.ServerStatus(ctx)
		if err == nil && st.Network.State == "connected" && len(st.Network.TailscaleAddresses) >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if st.Network.ActiveTailscaleMode != "tailscaled" || st.Network.State != "connected" {
		t.Fatalf("expected auto mode to adopt running host tailscaled, got %+v", st.Network)
	}
	joinedTS := strings.Join(st.Network.TailscaleAddresses, ",")
	if !strings.Contains(joinedTS, "https://host-a.tailnet.ts.net") || !strings.Contains(joinedTS, "https://100.64.0.10:") {
		t.Fatalf("expected CertDomains and Tailscale IP direct endpoint in TailscaleAddresses, got %v", st.Network.TailscaleAddresses)
	}

	// Discover both Tailscale same-account peer AND LAN mDNS host!
	discoverStarted := time.Now()
	disc, err := localCli.DiscoverHosts(ctx)
	discoverElapsed := time.Since(discoverStarted)
	if err != nil {
		t.Fatalf("DiscoverHosts: %v", err)
	}
	if discoverElapsed < 900*time.Millisecond {
		t.Fatalf("expected discovery to wait for the delayed peer response, took %s", discoverElapsed)
	}
	if len(disc.Hosts) != 2 {
		t.Fatalf("expected 2 discovered hosts (1 tailscale + 1 lan), got %+v", disc.Hosts)
	}
	byID := make(map[string]kongproto.DiscoveredHost, len(disc.Hosts))
	for _, d := range disc.Hosts {
		byID[d.HostID] = d
	}
	if tsHost, ok := byID[peerStatus.HostID]; !ok || tsHost.Source != "tailscale" || tsHost.RequiresPairing {
		t.Fatalf("expected peerSrv via tailscale without pairing required, got %+v", byID[peerStatus.HostID])
	}
	if lanHost, ok := byID["lan-only-host"]; !ok || lanHost.Source != "lan" || !lanHost.RequiresPairing {
		t.Fatalf("expected lan-only-host via mDNS with pairing required, got %+v", byID["lan-only-host"])
	}

	// Saving the Tailscale host filters it out from subsequent DiscoverHosts results!
	if _, err := localCli.PutHost(ctx, kongproto.HostRecord{
		HostID:    peerStatus.HostID,
		Label:     "Peer Mac",
		Endpoints: []string{peerStatus.Network.LANAddresses[0]},
	}); err != nil {
		t.Fatalf("PutHost: %v", err)
	}
	disc2, err := localCli.DiscoverHosts(ctx)
	if err != nil {
		t.Fatalf("DiscoverHosts after save: %v", err)
	}
	if len(disc2.Hosts) != 1 || disc2.Hosts[0].HostID != "lan-only-host" {
		t.Fatalf("expected saved host to be filtered out, leaving only lan-only-host, got %+v", disc2.Hosts)
	}
}
