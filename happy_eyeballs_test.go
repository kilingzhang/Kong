package main

import (
	"context"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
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
			Config:   kongd.Config{StateDir: stateDir},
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

func TestSmartFailbackRestoresPreferredRoute(t *testing.T) {
	// Route 1 is running initially; Route 0 reserves an ephemeral loopback port and stays offline during initial connect.
	dir1 := t.TempDir()
	_, ep1, fp := startIsolatedDirectTestServer(t, dir1, "127.0.0.1:0")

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
		t.Fatalf("expected failback to switch seamlessly to route 0 (%s), got connected=%v idx=%d ep=%q err=%q", ep0, snap.connected, snap.activeRouteIdx, snap.activeEndpoint, snap.lastErr)
	}
}
