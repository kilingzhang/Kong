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
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// A device on the user's tailnet joins the user's devices by itself: the
// server swaps cards with it (waiting for a slow answer), adds it to the list
// and keeps a record to reach it by, while a device of another person and an
// offline one stay out. Discovery then offers only what is not saved yet.
func TestTailnetDevicesJoinByThemselves(t *testing.T) {
	// 1. A tailnet device whose introduction service answers slowly with its
	// card. Every tailnet address this test's server dials lands here.
	peerKey := strings.Repeat("6b", 32)
	peerCard := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:peer-mac",
		Label:    "Peer Mac",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: peerKey}},
	}
	var askedBy atomic.Value
	delayedPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tailnetIntroCardPath || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var caller kongproto.NodeCard
		if err := json.NewDecoder(r.Body).Decode(&caller); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		askedBy.Store(caller.HostID)
		select {
		case <-time.After(900 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(peerCard)
	}))
	defer delayedPeer.Close()
	peerAddr := delayedPeer.Listener.Addr().String()

	// 2. Spin up a loopback mDNS responder for a LAN host (different HostID) AND a saved host that must be filtered out.
	lanResp, err := newMDNSResponder("127.0.0.1:0")
	if err != nil {
		t.Fatalf("newMDNSResponder: %v", err)
	}
	defer lanResp.Close()
	lanResp.Update(MDNSAdvertisement{
		HostID:         "lan-only-host",
		Label:          "Mini Server",
		IrohEndpointID: strings.Repeat("7c", 32),
		Port:           51820,
		IPv4s:          []net.IP{net.IPv4(10, 0, 0, 55)},
	})

	// 3. Spin up a fake host tailscaled Unix socket with:
	//    - Self (UserID 1001, IP 100.64.0.10, CertDomain host-a.tailnet.ts.net)
	//    - Same-account online peer (its introduction service is delayedPeer)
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
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.20")},
				},
				kPeerForeign: {
					ID:           "node-peer-foreign",
					PublicKey:    kPeerForeign,
					UserID:       tailcfg.UserID(9999),
					HostName:     "colleague",
					Online:       true,
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.21")},
				},
				kPeerOffline: {
					ID:           "node-peer-offline",
					PublicKey:    kPeerOffline,
					UserID:       tailcfg.UserID(1001),
					HostName:     "sleeping-imac",
					Online:       false,
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.22")},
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
		MDNSDiscoverAddr: lanResp.Addr(),
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer local: %v", err)
	}
	tailnet := srv.transports.tailnet.(*tailnetService)
	tailnet.introClient = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, peerAddr)
		},
	}}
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
		if err == nil && st.Network.State == "connected" && len(st.Network.TailscaleAddresses) >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if st.Network.ActiveTailscaleMode != "tailscaled" || st.Network.State != "connected" {
		t.Fatalf("expected auto mode to adopt running host tailscaled, got %+v", st.Network)
	}
	if len(st.Network.TailscaleAddresses) != 1 || st.Network.TailscaleAddresses[0] != "100.64.0.10:7843" {
		t.Fatalf("expected the tailnet road on the Tailscale IP, got %v", st.Network.TailscaleAddresses)
	}

	// The background sync swaps cards with the slow peer and adds it.
	waitFor(t, 20*time.Second, "the tailnet peer joins the devices", func() bool {
		e, member := srv.devicesList().member(peerKey)
		return member && e.AddedVia == kongproto.DeviceAddedTailscale && hostRecordFor(srv, peerCard.HostID) != ""
	})
	if got, _ := askedBy.Load().(string); got != st.HostID {
		t.Fatalf("the card sent to the peer named %q, want this server (%q)", got, st.HostID)
	}
	if devices := srv.devicesList().snapshot().Devices; len(devices) != 2 {
		t.Fatalf("devices = %+v, want this one and the tailnet peer only", devices)
	}

	// Discovery offers the LAN host; the tailnet peer is saved already. A
	// starved machine can lose the mDNS answer inside one pass, so retry
	// within a bounded budget.
	var disc kongproto.HostsDiscoverOutput
	discoverDeadline := time.Now().Add(20 * time.Second)
	for {
		disc, err = localCli.DiscoverHosts(ctx)
		if err == nil && len(disc.Hosts) == 1 {
			break
		}
		if time.Now().After(discoverDeadline) {
			if err != nil {
				t.Fatalf("DiscoverHosts: %v", err)
			}
			t.Fatalf("expected only the LAN host, got %+v", disc.Hosts)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if lanHost := disc.Hosts[0]; lanHost.HostID != "lan-only-host" || lanHost.Source != "lan" {
		t.Fatalf("expected lan-only-host via mDNS, got %+v", lanHost)
	}
}
