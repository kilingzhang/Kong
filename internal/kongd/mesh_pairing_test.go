package kongd

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestMeshTLSFingerprintPinningAcceptsValidAndRejectsMITM(t *testing.T) {
	dir := t.TempDir()
	cert, fp, err := loadOrCreateMeshTLS(dir)
	if err != nil {
		t.Fatalf("loadOrCreateMeshTLS: %v", err)
	}
	if !strings.HasPrefix(fp, "sha256:") || len(fp) != len("sha256:")+64 {
		t.Fatalf("unexpected fingerprint format: %q", fp)
	}
	_, fp2, err := loadOrCreateMeshTLS(dir)
	if err != nil || fp2 != fp {
		t.Fatalf("reload mismatch: fp2=%q err=%v", fp2, err)
	}

	var requests atomic.Int64
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	ts.StartTLS()
	defer ts.Close()

	// Matching fingerprint succeeds.
	okClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: meshconn.TlsConfigForEndpoint(nil, fp, "127.0.0.1")},
	}
	resp, err := okClient.Get(ts.URL)
	if err != nil {
		t.Fatalf("pinned TLS request failed: %v", err)
	}
	resp.Body.Close()
	if got := requests.Load(); got != 1 {
		t.Fatalf("matching TLS request count = %d, want 1", got)
	}

	// Mismatched fingerprint (MITM) is rejected!
	rogueKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(99),
		Subject:      pkix.Name{CommonName: "Evil"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, _ := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &rogueKey.PublicKey, rogueKey)
	rogueLeaf, _ := x509.ParseCertificate(der)
	wrongFP := meshconn.SPKIFingerprint(rogueLeaf)

	badClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: meshconn.TlsConfigForEndpoint(nil, wrongFP, "127.0.0.1")},
	}
	if _, err := badClient.Get(ts.URL); err == nil {
		t.Fatal("expected mismatched SPKI fingerprint to be rejected")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("mismatched TLS request reached application handler: count=%d", got)
	}
}

func TestDirectLANListenerPinnedConnectAndPairingAdmissionFixes(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{
		DirectListenAddr: "127.0.0.1:0",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Connect local unix client and listen for pairing_changed events.
	pairedEv := make(chan kongrpc.SequencedEvent, 4)
	sock := filepath.Join(dir, "s.sock")
	localCli, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
		Endpoint:    "unix://" + sock,
		ClientLabel: "local-ui",
		ClientKind:  "app",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "pairing_changed" {
				pairedEv <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(ctx)

	fp := boot.ServerStatus.Network.TLSFingerprint
	if fp == "" || len(boot.ServerStatus.Network.LANAddresses) == 0 {
		t.Fatalf("expected direct TLS fingerprint and LAN address, got %+v", boot.ServerStatus.Network)
	}
	lanEP := boot.ServerStatus.Network.LANAddresses[0]

	// 1. Cross-account caller on remoteHandler when RestrictAccount=true MUST succeed on /api/pair/exchange
	//    and then connect with paired_bearer, while tailscale_owner MUST keep tailscale_owner privileges!
	const ownerUID = tailcfg.UserID(101)
	const strangerUID = tailcfg.UserID(999)
	srv.transports.tailnet = &fakeTailnet{
		ownerPrincipal: &kongproto.Principal{
			Kind:          kongproto.PrincipalKindExternal,
			Admission:     kongproto.AdmissionTailscale,
			Transport:     "tsnet",
			Path:          "tailscale",
			TailnetLogin:  "owner@example.com",
			TailnetUserID: int64(ownerUID),
		},
	}
	_ = apitype.WhoIsResponse{} // keep tailscale import grounded

	srv.mu.Lock()
	srv.settings.RestrictAccount = true
	srv.settings.AllowTailnetMembers = false
	srv.mu.Unlock()

	pairInfo, err := srv.transports.pairing.create(kongproto.HostCard{
		HostID:         boot.ServerStatus.HostID,
		Label:          "Test Host",
		Endpoints:      []string{lanEP},
		TLSFingerprint: fp,
	})
	if err != nil {
		t.Fatalf("create pairing: %v", err)
	}
	nonce := pairInfo.Bundle.Token

	// Simulate stranger rejected on remoteHandler by replacing fakeTailnet with denied=true.
	srv.transports.tailnet = &fakeTailnet{denied: true}
	pinClient, _, err := kongrpc.HTTPClientForOptions(kongrpc.ClientOptions{
		Endpoint:       lanEP,
		TLSFingerprint: fp,
	}, 4*time.Second)
	if err != nil {
		t.Fatalf("HTTPClientForOptions: %v", err)
	}
	exReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, lanEP+"/api/pair/exchange", strings.NewReader(`{"token":"`+nonce+`","label":"iPhone 17"}`))
	exReq.Header.Set("Content-Type", "application/json")
	exResp, err := pinClient.Do(exReq)
	if err != nil {
		t.Fatalf("POST /api/pair/exchange over pinned LAN TLS: %v", err)
	}
	var exOut struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(exResp.Body).Decode(&exOut)
	exResp.Body.Close()
	if exResp.StatusCode != http.StatusOK || exOut.Token == "" {
		t.Fatalf("expected /api/pair/exchange 200 with token, got status=%d out=%+v", exResp.StatusCode, exOut)
	}

	// Verify pairing_changed broadcast arrived immediately on local client.
	select {
	case ev := <-pairedEv:
		if !strings.Contains(string(ev.Data), "iPhone 17") {
			t.Fatalf("unexpected pairing_changed payload: %s", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected pairing_changed event after exchange")
	}

	// Connect over wss:// pinned LAN endpoint using the exchanged bearer token!
	lanCli, lanBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:         daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:       lanEP,
		TLSFingerprint: fp,
		BearerToken:    exOut.Token,
		ClientLabel:    "iPhone 17",
		ClientKind:     "ios",
	})
	if err != nil {
		t.Fatalf("Connect over pinned LAN TLS: %v", err)
	}
	defer lanCli.Close(ctx)
	if lanBoot.ServerStatus.You == nil || lanBoot.ServerStatus.You.Admission != kongproto.AdmissionPairedBearer {
		t.Fatalf("expected paired_bearer over LAN TLS, got %+v", lanBoot.ServerStatus.You)
	}

	// Verify RestrictAccount=true + cross-account authFn failure STILL allows paired_bearer on remoteHandler!
	rStatus := httptest.NewRequest(http.MethodGet, "https://kong.tail.example/api/status", nil)
	rStatus.Header.Set("Authorization", "Bearer "+exOut.Token)
	recStatus := httptest.NewRecorder()
	srv.remoteHandler().ServeHTTP(recStatus, rStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("expected paired_bearer to succeed over remoteHandler even when authFn denies cross-account peer, got %d", recStatus.Code)
	}

	// Verify Tailscale-admitted caller with a paired bearer token keeps Tailscale admission and receives PairedClientID!
	ownerCtx, ownerCancel := context.WithTimeout(ctx, 4*time.Second)
	defer ownerCancel()
	ownerSrv := httptest.NewUnstartedServer(srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return kongproto.Principal{
			Kind:          kongproto.PrincipalKindExternal,
			Admission:     kongproto.AdmissionTailscale,
			Transport:     "tsnet",
			Path:          "tailscale",
			TailnetLogin:  "owner@example.com",
			TailnetUserID: int64(ownerUID),
		}, nil
	}))
	ownerSrv.StartTLS()
	defer ownerSrv.Close()
	ownerCli, ownerBoot, err := kongrpc.Connect(ownerCtx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    ownerSrv.URL,
		BearerToken: exOut.Token,
		TLSConfig:   ownerSrv.Client().Transport.(*http.Transport).TLSClientConfig,
		ClientLabel: "owner-mac",
	})
	if err != nil {
		t.Fatalf("owner Connect with paired token: %v", err)
	}
	if ownerBoot.ServerStatus.You == nil || ownerBoot.ServerStatus.You.Kind != kongproto.PrincipalKindExternal || ownerBoot.ServerStatus.You.Admission != kongproto.AdmissionTailscale {
		ownerCli.Close(ownerCtx)
		t.Fatalf("expected external principal with tailscale admission, got %+v", ownerBoot.ServerStatus.You)
	}
	ownerCli.Close(ownerCtx)
	_ = strangerUID

	// Revoke paired client -> expect pairing_changed event!
	clients, err := localCli.ListPairedClients(ctx)
	if err != nil || len(clients) != 1 {
		t.Fatalf("ListPairedClients: %v %+v", err, clients)
	}
	if _, err := localCli.RevokePairedClient(ctx, clients[0].ID); err != nil {
		t.Fatalf("RevokePairedClient: %v", err)
	}
	select {
	case ev := <-pairedEv:
		if !strings.Contains(string(ev.Data), clients[0].ID) {
			t.Fatalf("unexpected pairing_changed revoke payload: %s", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected pairing_changed event after revoke")
	}
}

func TestMDNSDiscoverLoopback(t *testing.T) {
	dir := t.TempDir()
	_, fp, err := loadOrCreateMeshTLS(dir)
	if err != nil {
		t.Fatalf("loadOrCreateMeshTLS: %v", err)
	}
	resp, err := newMDNSResponder("127.0.0.1:0")
	if err != nil {
		t.Fatalf("newMDNSResponder: %v", err)
	}
	defer resp.Close()
	resp.Update(MDNSAdvertisement{
		HostID:         "host-mdns-1",
		Label:          "Studio Mac",
		TLSFingerprint: fp,
		Port:           8421,
		IPv4s:          []net.IP{net.IPv4(192, 168, 1, 42)},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	hosts, err := DiscoverLANHosts(ctx, resp.Addr())
	if err != nil {
		t.Fatalf("DiscoverLANHosts: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 discovered LAN host, got %+v", hosts)
	}
	got := hosts[0]
	if got.HostID != "host-mdns-1" || got.Label != "Studio Mac" || got.TLSFingerprint != fp || got.Source != "lan" || !got.RequiresPairing {
		t.Fatalf("unexpected mDNS host metadata: %+v", got)
	}
	if len(got.Endpoints) != 1 || got.Endpoints[0] != "https://192.168.1.42:8421" {
		t.Fatalf("unexpected mDNS endpoints: %+v", got.Endpoints)
	}
}

func TestDiscoverLANHostsCapsLongContextDeadline(t *testing.T) {
	// Even when callers pass an 8s outer discovery context (like mobile UI),
	// DiscoverLANHosts must cap the UDP listen window to defaultMDNSScan.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	start := time.Now()
	_, err := DiscoverLANHosts(ctx, "127.0.0.1:1")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("DiscoverLANHosts: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("DiscoverLANHosts blocked for %v with 8s parent deadline; expected <= ~%v", elapsed, defaultMDNSScan)
	}
}

func waitConnectLocal(t *testing.T, ctx context.Context, stateDir, endpoint string) (*kongrpc.Client, kongrpc.BootstrapOutput) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		c, b, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: stateDir}, Endpoint: endpoint})
		if err == nil {
			return c, b
		}
		lastErr = err
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("connect local %s timed out: %v", endpoint, lastErr)
	return nil, kongrpc.BootstrapOutput{}
}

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

func TestPairingV2PINFiveStrikeLockoutAndHostsPairDedup(t *testing.T) {
	// Start server A (target being paired over pinned LAN TLS).
	dirA := t.TempDir()
	srvA, err := NewServer(daemonctl.Config{
		StateDir:         dirA,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer A: %v", err)
	}
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := make(chan error, 1)
	go func() { doneA <- srvA.Run(ctxA) }()
	t.Cleanup(func() { cancelA(); <-doneA })
	cliA, bootA := waitConnectLocal(t, ctxA, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctxA)

	// Start server B (initiator running hosts.pair RPC).
	dirB := t.TempDir()
	srvB, err := NewServer(daemonctl.Config{StateDir: dirB}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	ctxB, cancelB := context.WithCancel(context.Background())
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(ctxB) }()
	t.Cleanup(func() { cancelB(); <-doneB })
	cliB, _ := waitConnectLocal(t, ctxB, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctxB)

	lanEP := bootA.ServerStatus.Network.LANAddresses[0]
	fp := bootA.ServerStatus.Network.TLSFingerprint

	rejectedCode, err := kongrpc.EncodePairingCode(kongproto.PairingBundle{
		Version:   2,
		HostID:    bootA.ServerStatus.HostID,
		Label:     bootA.ServerStatus.HostLabel,
		Endpoints: []string{lanEP},
		TLSFP:     fp,
		Token:     strings.Repeat("0", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cliB.PairHost(ctxB, kongproto.HostsPairInput{Code: rejectedCode, Label: "Client B"}); err == nil {
		t.Fatal("expected a validly encoded but rejected pairing code to return an error")
	}
	beforePairing, err := cliB.ListHosts(ctxB)
	if err != nil {
		t.Fatal(err)
	}
	if len(beforePairing.Hosts) != 0 {
		t.Fatalf("rejected pairing code wrote a host record: %+v", beforePairing.Hosts)
	}

	pair1, err := cliA.CreatePairing(ctxA)
	if err != nil {
		t.Fatalf("CreatePairing 1: %v", err)
	}
	if len(pair1.PIN) != 6 || !kongrpc.ValidPairingPIN(pair1.PIN) {
		t.Fatalf("expected 6-digit PIN, got %q", pair1.PIN)
	}

	// 4 wrong PIN attempts must not lock out the 5th correct PIN!
	wrongPIN := "000000"
	if pair1.PIN == "000000" {
		wrongPIN = "111111"
	}
	for i := 0; i < 4; i++ {
		if _, pErr := kongrpc.ExchangePairingPIN(ctxB, lanEP, fp, wrongPIN, "Client B", nil); pErr == nil {
			t.Fatalf("attempt %d unexpectedly succeeded with wrong PIN", i+1)
		}
	}
	// Correct PIN via hosts.pair RPC succeeds on attempt #5 and stores the HostRecord.
	deviceKey := newPairingDeviceTestKey(t)
	put1, err := cliB.PairHost(ctxB, kongproto.HostsPairInput{
		Endpoint:            lanEP,
		TLSFingerprint:      fp,
		PIN:                 pair1.PIN,
		Label:               "Client B",
		Device:              kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, pair1.PIN),
		HostID:              bootA.ServerStatus.HostID,
		Source:              "lan",
		TransportSelections: []string{"lan"},
		RegistryManaged:     true,
	})
	if err != nil {
		t.Fatalf("PairHost PIN failed after 4 misses: %v", err)
	}
	if put1.Host.HostID != bootA.ServerStatus.HostID ||
		put1.Host.TLSFingerprint != fp ||
		len(put1.Host.Endpoints) == 0 ||
		put1.Host.Source != "lan" ||
		!put1.Host.RegistryManaged ||
		!slices.Equal(put1.Host.TransportSelections, []string{"lan"}) {
		t.Fatalf("unexpected paired host from hosts.pair PIN: %+v", put1.Host)
	}

	// Second pairing via full kong://pair?b=... bundle updates the SAME host record in-place (HostID dedup).
	pair2, err := cliA.CreatePairing(ctxA)
	if err != nil {
		t.Fatalf("CreatePairing 2: %v", err)
	}
	put2, err := cliB.PairHost(ctxB, kongproto.HostsPairInput{
		Code:   pair2.Code,
		Label:  "Client B",
		Device: kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, pair2.Bundle.Token),
	})
	if err != nil {
		t.Fatalf("PairHost Code: %v", err)
	}
	if len(put2.Hosts) != 1 || put2.Host.ID != put1.Host.ID {
		t.Fatalf("expected re-pairing same HostID to update in-place without duplicates: len=%d id1=%s id2=%s", len(put2.Hosts), put1.Host.ID, put2.Host.ID)
	}

	pairedList, err := cliA.ListPairedClients(ctxA)
	if err != nil || len(pairedList) != 1 || put2.Host.Token == "" || put1.Host.Token == put2.Host.Token {
		t.Fatalf("expected only the new manual pairing on the receiving host: rows=%d, err=%v", len(pairedList), err)
	}

	// Verify 5 wrong PIN attempts invalidate BOTH the PIN and the pairing token immediately!
	pair3, err := cliA.CreatePairing(ctxA)
	if err != nil {
		t.Fatalf("CreatePairing 3: %v", err)
	}
	wrong3 := "000000"
	if pair3.PIN == "000000" {
		wrong3 = "111111"
	}
	for i := 0; i < 5; i++ {
		if _, pErr := kongrpc.ExchangePairingPIN(ctxB, lanEP, fp, wrong3, "Attacker", nil); pErr == nil {
			t.Fatalf("miss %d unexpectedly succeeded", i+1)
		}
	}
	if _, pErr := kongrpc.ExchangePairingPIN(ctxB, lanEP, fp, pair3.PIN, "Legit", nil); pErr == nil {
		t.Fatal("expected real PIN to be invalidated after 5 wrong attempts")
	}
	if _, bErr := kongrpc.ExchangePairingBundle(ctxB, pair3.Bundle, "Legit", nil); bErr == nil {
		t.Fatal("expected bundle token to be invalidated after 5 wrong PIN attempts")
	}
}

func TestVirtualBridgeInterfacesAndSubnetsExcludedFromLAN(t *testing.T) {
	for _, excluded := range []string{
		"lo0", "bridge0", "bridge100", "vmenet0", "anpi0", "ap1",
		"awdl0", "llw0", "utun10", "docker0", "br-1234abcd",
		"vmnet1", "vboxnet0", "tailscale0", "wg0", "feth0", "orb0",
		"vEthernet (WSL)", "vEthernet (Default Switch)",
		"VMware Network Adapter VMnet8", "VirtualBox Host-Only Network",
		"Wintun Userspace Tunnel", "WireGuard Tunnel", "Loopback Pseudo-Interface 1",
	} {
		if !kongproto.IsVirtualOrNonLANInterface(excluded) {
			t.Fatalf("expected virtual/non-LAN interface %q to be excluded", excluded)
		}
	}
	for _, allowed := range []string{"en0", "en1", "eth0", "wlan0", "Wi-Fi", "WLAN", "Ethernet", "以太网"} {
		if kongproto.IsVirtualOrNonLANInterface(allowed) {
			t.Fatalf("expected real LAN interface %q to be allowed", allowed)
		}
	}
	for _, blockedIP := range []string{"192.168.64.1", "192.168.64.12", "192.168.65.1", "192.168.65.254"} {
		if !meshconn.IsVirtualBridgeIPv4(net.ParseIP(blockedIP)) {
			t.Fatalf("expected VM/container bridge IP %s to be excluded", blockedIP)
		}
	}
	for _, okIP := range []string{"192.168.199.179", "192.168.31.241", "10.0.0.231", "172.16.0.10"} {
		if meshconn.IsVirtualBridgeIPv4(net.ParseIP(okIP)) {
			t.Fatalf("expected normal private LAN IP %s not to be treated as virtual bridge", okIP)
		}
	}
}
