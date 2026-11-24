package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongd"
)

func startIsolatedDirectTestServer(t *testing.T, stateDir, listenAddr string) (*kongd.Server, string, string) {
	t.Helper()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         stateDir,
		DirectListenAddr: listenAddr,
		AllowAnonymous:   true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer(%s): %v", listenAddr, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var boot kongd.BootstrapOutput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: stateDir},
			AutoStart: false,
		})
		if cErr == nil {
			boot = b
			c.Close(ctx)
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(boot.ServerStatus.Network.LANAddresses) == 0 || boot.ServerStatus.Network.TLSFingerprint == "" {
		t.Fatalf("expected started direct LAN endpoint & TLS fingerprint, got %+v", boot.ServerStatus.Network)
	}
	return srv, boot.ServerStatus.Network.LANAddresses[0], boot.ServerStatus.Network.TLSFingerprint
}

type delayedReadConn struct {
	net.Conn
	delay time.Duration
}

func (c *delayedReadConn) Read(p []byte) (int, error) {
	time.Sleep(c.delay)
	return c.Conn.Read(p)
}

func startDelayedTCPProxy(t *testing.T, endpoint string, delay time.Duration) string {
	t.Helper()
	targetURL, err := url.Parse(endpoint)
	if err != nil {
		t.Fatalf("parse proxy target %q: %v", endpoint, err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			client, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func() {
				defer client.Close()
				upstream, dErr := net.Dial("tcp", targetURL.Host)
				if dErr != nil {
					return
				}
				defer upstream.Close()
				go func() {
					_, _ = io.Copy(upstream, client)
				}()
				_, _ = io.Copy(client, &delayedReadConn{Conn: upstream, delay: delay})
			}()
		}
	}()
	return "https://" + ln.Addr().String()
}

func TestHappyEyeballsFastFallbackAndPerRouteErrors(t *testing.T) {
	// Route 0 accepts TCP and hangs indefinitely (simulates blackholed LAN IP).
	blackholeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	defer blackholeLn.Close()
	go func() {
		for {
			c, aErr := blackholeLn.Accept()
			if aErr != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	blackholeEP := "https://" + blackholeLn.Addr().String()

	// Route 1 is a real Kong server over pinned direct TLS.
	dir1 := t.TempDir()
	_, liveEP, fp := startIsolatedDirectTestServer(t, dir1, "127.0.0.1:0")

	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	rec := kongd.HostRecord{
		ID:             "host:he-test",
		Label:          "Studio Mac",
		Endpoints:      []string{blackholeEP, liveEP},
		TLSFingerprint: fp,
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}})

	start := time.Now()
	deadline := time.Now().Add(2 * time.Second)
	var snap serverConnState
	for time.Now().Before(deadline) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if snap.connected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !snap.connected {
		t.Fatalf("expected Happy Eyeballs fallback within 2s despite hanging route 0; snap=%+v", snap)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Happy Eyeballs took too long: %v", elapsed)
	}
	if snap.activeRouteIdx != 1 || snap.activeEndpoint != liveEP {
		t.Fatalf("expected route 1 active (%s), got idx=%d ep=%q", liveEP, snap.activeRouteIdx, snap.activeEndpoint)
	}
	if len(snap.routes) != 2 || !snap.routes[1].Active || snap.routes[0].Active {
		t.Fatalf("unexpected route states: %+v", snap.routes)
	}

	// Now verify all-routes-failed preserves every route's individual error instead of overwriting earlier ones.
	badLn1, _ := net.Listen("tcp", "127.0.0.1:0")
	badAddr1 := "https://" + badLn1.Addr().String()
	_ = badLn1.Close()
	badLn2, _ := net.Listen("tcp", "127.0.0.1:0")
	badAddr2 := "https://" + badLn2.Addr().String()
	_ = badLn2.Close()

	recFail := kongd.HostRecord{
		ID:        "host:he-fail",
		Label:     "Unreachable",
		Endpoints: []string{badAddr1, badAddr2},
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{recFail}})
	deadlineFail := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadlineFail) {
		snap, _ = a.remoteConnSnapshot(recFail.ID)
		if !snap.connecting && snap.lastErr != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(snap.routes) != 2 || snap.routes[0].LastErr == "" || snap.routes[1].LastErr == "" {
		t.Fatalf("expected per-route LastErr retained for all failed routes, got %+v", snap.routes)
	}
	if !strings.Contains(snap.lastErr, badAddr1) || !strings.Contains(snap.lastErr, badAddr2) {
		t.Fatalf("expected combined lastErr mentioning both failed routes, got %q", snap.lastErr)
	}

	// Verify pingSingleEndpointAsync updates one route's health cleanly.
	recMixed := kongd.HostRecord{
		ID:             "host:he-ping",
		Label:          "Mixed Host",
		Endpoints:      []string{badAddr1, liveEP},
		TLSFingerprint: fp,
		Disabled:       true,
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{recMixed}})
	a.pingSingleEndpointAsync(recMixed.ID, 1)
	deadlinePing := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadlinePing) {
		snap, _ = a.remoteConnSnapshot(recMixed.ID)
		if len(snap.routes) == 2 && !snap.routes[1].CheckedAt.IsZero() && !snap.routes[1].Probing {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(snap.routes) != 2 || snap.routes[1].LastErr != "" || snap.routes[1].RTTMs <= 0 {
		t.Fatalf("expected single-route ping on route 1 to succeed with RTT>0, got %+v", snap.routes)
	}
}

func TestSmartFailbackChoosesLowestRTT(t *testing.T) {
	// Route 1 is running initially; Route 0 reserves an ephemeral loopback port and stays offline during initial connect.
	dir1 := t.TempDir()
	_, ep1, fp := startIsolatedDirectTestServer(t, dir1, "127.0.0.1:0")
	ep1 = startDelayedTCPProxy(t, ep1, 50*time.Millisecond)

	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr0 := probeLn.Addr().String()
	_ = probeLn.Close()
	ep0 := "https://" + addr0

	// Share the same mesh-tls keypair in dir0 so Route 0 presents the identical pinned TLSFingerprint.
	dir0 := t.TempDir()
	cfg0, err := kongd.ResolveConfig(kongd.Config{StateDir: dir0})
	if err != nil {
		t.Fatal(err)
	}
	cfg1, err := kongd.ResolveConfig(kongd.Config{StateDir: dir1})
	if err != nil {
		t.Fatal(err)
	}
	srvDir0 := cfg0.ServerDir()
	srvDir1 := cfg1.ServerDir()
	if err := os.MkdirAll(srvDir0, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mesh-tls.crt", "mesh-tls.key"} {
		data, rErr := os.ReadFile(filepath.Join(srvDir1, name))
		if rErr != nil {
			t.Fatalf("read %s: %v", name, rErr)
		}
		if wErr := os.WriteFile(filepath.Join(srvDir0, name), data, 0600); wErr != nil {
			t.Fatalf("copy %s: %v", name, wErr)
		}
	}

	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	rec := kongd.HostRecord{
		ID:             "host:failback",
		Label:          "Studio Mac",
		Endpoints:      []string{ep0, ep1},
		TLSFingerprint: fp,
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}})

	deadline1 := time.Now().Add(3 * time.Second)
	var snap serverConnState
	for time.Now().Before(deadline1) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if snap.connected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !snap.connected || snap.activeRouteIdx != 1 || snap.activeEndpoint != ep1 {
		t.Fatalf("expected initial connection on fallback route 1 (%s), got connected=%v idx=%d ep=%q", ep1, snap.connected, snap.activeRouteIdx, snap.activeEndpoint)
	}

	// Bring Route 0 online and trigger event-driven failback!
	_, startedEP0, fp0 := startIsolatedDirectTestServer(t, dir0, addr0)
	if startedEP0 != ep0 || fp0 != fp {
		t.Fatalf("expected route 0 ep=%s fp=%s, got ep=%s fp=%s", ep0, fp, startedEP0, fp0)
	}
	a.probePreferredRoutes()

	deadline2 := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline2) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if snap.connected && snap.activeRouteIdx == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !snap.connected || snap.activeRouteIdx != 0 || snap.activeEndpoint != ep0 {
		t.Fatalf("expected failback to switch automatically to route 0 (%s), got connected=%v idx=%d ep=%q err=%q", ep0, snap.connected, snap.activeRouteIdx, snap.activeEndpoint, snap.lastErr)
	}
}

func TestAllRoutesWithdrawnDisconnectsAndRestores(t *testing.T) {
	_, endpoint, fingerprint := startIsolatedDirectTestServer(t, t.TempDir(), "127.0.0.1:0")
	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	rec := kongd.HostRecord{
		ID:             "host:withdrawn",
		Label:          "Registry Host",
		Endpoints:      []string{endpoint},
		TLSFingerprint: fingerprint,
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}})

	waitForConnection := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			snap, _ := a.remoteConnSnapshot(rec.ID)
			if snap.connected == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		snap, _ := a.remoteConnSnapshot(rec.ID)
		t.Fatalf("connection state did not become connected=%v: %+v", want, snap)
	}

	waitForConnection(true)
	withdrawn := rec
	withdrawn.Endpoints = nil
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{withdrawn}})
	waitForConnection(false)

	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}})
	waitForConnection(true)
}

func TestChangingEndpointSetClearsStaleActiveConnection(t *testing.T) {
	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	oldEndpoint := "https://old-node.tail.example.ts.net"
	newEndpoint := "https://192.168.1.20:8421"
	rec := kongd.HostRecord{
		ID:        "host:endpoint-change",
		Label:     "Peer",
		Endpoints: []string{newEndpoint},
	}
	a.hub.conns[rec.ID] = &serverConnState{
		record: kongd.HostRecord{
			ID:        rec.ID,
			Label:     rec.Label,
			Endpoints: []string{oldEndpoint},
		},
		routes:         buildInitialRouteStates([]string{oldEndpoint}, kongd.NetworkStatus{}),
		activeRouteIdx: 0,
		activeEndpoint: oldEndpoint,
		transportKind:  "tailscale",
		connected:      true,
		rttMs:          18,
		lastErr:        "",
	}

	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}})

	snap, ok := a.remoteConnSnapshot(rec.ID)
	if !ok {
		t.Fatal("expected updated connection state")
	}
	if snap.connected || snap.activeEndpoint != "" || snap.rttMs != 0 {
		t.Fatalf("stale active connection survived endpoint change: %+v", snap)
	}
	if snap.activeRouteIdx != -1 || snap.transportKind != "lan" {
		t.Fatalf("updated routes did not become active selection: %+v", snap)
	}
	if len(snap.routes) != 1 || snap.routes[0].Endpoint != newEndpoint {
		t.Fatalf("routes = %+v, want %q", snap.routes, newEndpoint)
	}
}

func TestRemoteConnectionRejectsWrongHostIdentity(t *testing.T) {
	_, endpoint, fingerprint := startIsolatedDirectTestServer(t, t.TempDir(), "127.0.0.1:0")
	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var tag atomic.Uint64
	client, _, _, err := a.connectSingleEndpoint(ctx, "host:wrong-identity", &tag, kongd.HostRecord{
		ID:             "host:wrong-identity",
		Label:          "Wrong Identity",
		HostID:         "hostid:expected-other-host",
		Endpoints:      []string{endpoint},
		TLSFingerprint: fingerprint,
	}, endpoint)
	if client != nil {
		client.Close(context.Background())
		t.Fatal("identity mismatch returned a live client")
	}
	if err == nil || !strings.Contains(err.Error(), "host identity mismatch") {
		t.Fatalf("identity mismatch error = %v", err)
	}
}

func TestRemoteConnectionRejectsCloudCredentialWithoutPinnedIdentity(t *testing.T) {
	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()

	for _, fingerprint := range []string{"", "not-a-fingerprint"} {
		t.Run(fingerprint, func(t *testing.T) {
			var tag atomic.Uint64
			client, _, _, err := a.connectSingleEndpoint(context.Background(), "host:untrusted-cloud", &tag, kongd.HostRecord{
				ID:             "host:untrusted-cloud",
				Label:          "Untrusted Cloud",
				HostID:         "hostid:peer",
				Endpoints:      []string{"https://127.0.0.1:1"},
				TLSFingerprint: fingerprint,
				Source:         "icloud",
				Token:          "must-not-be-sent",
			}, "https://127.0.0.1:1")
			if client != nil {
				client.Close(context.Background())
				t.Fatal("untrusted cloud credential returned a live client")
			}
			if err == nil || !strings.Contains(err.Error(), "requires a pinned TLS fingerprint") {
				t.Fatalf("untrusted cloud credential error = %v", err)
			}
		})
	}
}

func TestRemoteHostKeepsRetryingAndRecoversWithoutManualRetry(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	if got := remoteHostRetryDelay(1); got != 1500*time.Millisecond {
		t.Fatalf("first retry delay = %v, want 1.5s", got)
	}
	if got := remoteHostRetryDelay(3); got != 6*time.Second {
		t.Fatalf("third retry delay = %v, want 6s", got)
	}
	if got := remoteHostRetryDelay(100); got != time.Minute {
		t.Fatalf("large retry delay = %v, want one minute cap", got)
	}

	// Grab a closed loopback port so connection fails immediately (no 4s wait).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()
	deadEP := "https://" + deadAddr

	a := newApp()
	defer a.shutdownRemoteHub()

	rec := kongd.HostRecord{
		ID:        "host:retry-cap",
		HostID:    "hostid:retry-cap",
		Label:     "Offline Box",
		Endpoints: []string{deadEP},
	}

	// A previously offline host can have an arbitrarily high attempt count.
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns[rec.ID] = &serverConnState{
		record:         rec,
		activeRouteIdx: -1,
		retryAttempt:   100,
	}
	a.hub.mu.Unlock()

	a.connectRemoteHostAsync(rec.ID)

	deadline := time.Now().Add(2 * time.Second)
	var snap serverConnState
	for time.Now().Before(deadline) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if !snap.connecting && snap.retryAttempt > 100 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap.retryAttempt != 101 {
		t.Fatalf("expected retry attempt 101 after a prior 100 failures, got %d", snap.retryAttempt)
	}

	// A new live registration wakes the same host without a manual retry.
	dir := t.TempDir()
	srv, liveEP, fp := startIsolatedDirectTestServer(t, dir, "127.0.0.1:0")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, _, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:    kongd.Config{StateDir: dir},
		AutoStart: false,
	})
	if err != nil {
		t.Fatalf("connect local server for token: %v", err)
	}
	defer cli.Close(context.Background())
	tok, _, err := cli.MintPairedClient(ctx, "retry-test")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}
	_ = srv

	recLive := rec
	status, err := cli.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("server status: %v", err)
	}
	recLive.HostID = status.HostID
	recLive.Endpoints = []string{liveEP}
	recLive.TLSFingerprint = fp
	recLive.Token = tok
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{recLive}, Hash: "h2"})

	deadline2 := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline2) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if snap.connected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !snap.connected || snap.retryAttempt != 0 {
		t.Fatalf("expected automatic recovery to connect and reset retries, got connected=%v attempt=%d err=%q", snap.connected, snap.retryAttempt, snap.lastErr)
	}
}

func TestHappyEyeballsFallsBackFromDeadLANToLiveRoute(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	// Dead route 0 (closed TCP port)
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadEP := "https://" + deadLn.Addr().String()
	_ = deadLn.Close()

	// Live route 1 (direct TLS host)
	dir := t.TempDir()
	_, liveEP, fp := startIsolatedDirectTestServer(t, dir, "127.0.0.1:0")

	a := newApp()
	a.server.cfg = kongd.Config{StateDir: t.TempDir()}
	defer a.shutdownRemoteHub()
	rec := kongd.HostRecord{
		ID:             "host:he-fallback",
		Label:          "Home Mac",
		Endpoints:      []string{deadEP, liveEP},
		TLSFingerprint: fp,
		Source:         "icloud",
	}
	a.applyHostsListOutput(kongd.HostsListOutput{Hosts: []kongd.HostRecord{rec}, Hash: "fb-h1"})

	deadline := time.Now().Add(4 * time.Second)
	var snap serverConnState
	for time.Now().Before(deadline) {
		snap, _ = a.remoteConnSnapshot(rec.ID)
		if snap.connected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !snap.connected || snap.activeRouteIdx != 1 || snap.activeEndpoint != liveEP {
		t.Fatalf("expected Happy Eyeballs fallback to route 1 (%s), got connected=%v idx=%d ep=%q err=%q",
			liveEP, snap.connected, snap.activeRouteIdx, snap.activeEndpoint, snap.lastErr)
	}
}
