package main

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongd"
	"kong/internal/transport/relay"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

func TestPlanRemoteDesktopEndpointsUsesPreDialFilterAndEncryptionPolicy(t *testing.T) {
	rec := kongproto.HostRecord{
		ID:       "host:mac-studio",
		Label:    "Mac Studio",
		Token:    "tok-secret",
		RelayURL: "https://relay.example.com/r/secret",
		Endpoints: []string{
			"http://192.168.1.50:48800",        // unencrypted -> must be rejected
			"https://192.168.1.50:48800",       // LAN TLS
			"https://mac.tail123.ts.net:48800", // Tailscale TLS
			"p2p://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"relay://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"ssh://dev@mac-studio",
		},
	}

	// Mobile on cellular (no LAN, no Tailscale, SSH disabled): only P2P + Relay survive Pre-Dial Filter.
	cellular := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: false, TailscaleReady: false}
	mobileRoutes := planRemoteDesktopEndpoints(rec, "", cellular, false)
	wantMobile := []string{
		"p2p://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"relay://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	if !slices.Equal(mobileRoutes, wantMobile) {
		t.Fatalf("mobile cellular routes = %v, want %v", mobileRoutes, wantMobile)
	}

	// Desktop on LAN with Tailscale + explicit primary P2P preference: primary first, no http://, SSH allowed.
	lanAndTS := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, TailscaleReady: true}
	desktopRoutes := planRemoteDesktopEndpoints(rec, wantMobile[0], lanAndTS, true)
	if len(desktopRoutes) < 4 || desktopRoutes[0] != wantMobile[0] {
		t.Fatalf("expected primary P2P first on desktop, got %v", desktopRoutes)
	}
	for _, ep := range desktopRoutes {
		if ep == "http://192.168.1.50:48800" {
			t.Fatalf("unencrypted endpoint leaked into routes: %v", desktopRoutes)
		}
	}
	if !slices.Contains(desktopRoutes, "ssh://dev@mac-studio") {
		t.Fatalf("expected ssh:// route available on desktop, got %v", desktopRoutes)
	}

	// dialRemoteDesktopControl fails fast with typed sentinel errors when unencrypted or unpaired.
	_, err := dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record:   kongproto.HostRecord{Endpoints: []string{"http://192.168.1.50:48800"}, Token: "tok"},
		LocalNet: lanAndTS,
	})
	if !errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		t.Fatalf("expected errRemoteDesktopNoEncryptedRoute, got %v", err)
	}
	_, err = dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record:   kongproto.HostRecord{Endpoints: []string{"https://192.168.1.50:48800"}},
		LocalNet: lanAndTS,
	})
	if !errors.Is(err, errRemoteDesktopNeedsPairing) {
		t.Fatalf("expected errRemoteDesktopNeedsPairing, got %v", err)
	}
}

func TestMobileIngressRemoteDesktopHostResolution(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	store := gateway.NewBootstrapGatewayStore(t.TempDir()+"/gateways.json", nil)
	if err := store.Put(gateway.BootstrapGateway{
		ID:             "gw:mac-studio",
		HostID:         "host-mac-studio",
		Label:          "Mac Studio",
		Endpoints:      []string{"https://192.168.1.50:48800"},
		TLSFingerprint: "sha256:deadbeef",
		Token:          "tok-mobile",
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	a.gw.mu.Lock()
	a.gw.bootstrapStore = store
	a.gw.activeGatewayID = "gw:mac-studio"
	a.gw.activeGatewayLabel = "Mac Studio"
	a.gw.hosts = nil
	a.gw.mu.Unlock()

	if !a.canQuickOpenRemoteDesktop(blk) {
		t.Fatal("expected single-Mac mobile client to allow quick-opening Remote Desktop for ingress gateway")
	}
	rec, ok := a.sessionRemoteDesktopHost(blk)
	if !ok || rec.HostID != "host-mac-studio" || rec.Token != "tok-mobile" {
		t.Fatalf("unexpected ingress Remote Desktop host: ok=%v rec=%+v", ok, rec)
	}
	hosts := a.enabledRemoteHosts()
	if len(hosts) != 1 || hosts[0].HostID != "host-mac-studio" {
		t.Fatalf("expected enabledRemoteHosts to include mobile ingress Mac, got %+v", hosts)
	}

	// Desktop client must never offer itself as a Remote Desktop target for local sessions.
	desktopApp, _, _, _, desktopBlk, _ := newMobileAdaptiveTestApp(t, true)
	desktopApp.gw.mu.Lock()
	desktopApp.gw.bootstrapStore = store
	desktopApp.gw.activeGatewayID = "gw:mac-studio"
	desktopApp.gw.mu.Unlock()
	if _, ok := desktopApp.sessionRemoteDesktopHost(desktopBlk); ok {
		t.Fatal("expected desktop client to exclude its own local machine from sessionRemoteDesktopHost")
	}
}

func TestEnrichRemoteDesktopHostRecordMergesBootstrapStoreCloudRegistryAndPreservesTokens(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	store := gateway.NewBootstrapGatewayStore(t.TempDir()+"/gateways.json", nil)
	if err := store.Put(gateway.BootstrapGateway{
		ID:             "icloud:host-peer-mac",
		HostID:         "host-peer-mac",
		Label:          "Peer Mac",
		Endpoints:      []string{"https://peer.tail123.ts.net:48800"},
		TLSFingerprint: "sha256:peerfp",
		Token:          "tok-icloud-peer",
		RelayURL:       "https://relay.example.com/r/peer",
		Source:         "icloud",
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	a.gw.mu.Lock()
	a.gw.bootstrapStore = store
	// Simulate redacted hosts.list entry received by iOS from the ingress gateway.
	a.gw.hosts = []kongproto.HostRecord{
		{
			ID:        "peer-id-1",
			HostID:    "host-peer-mac",
			Label:     "Peer Mac",
			Endpoints: []string{"https://peer.tail123.ts.net:48800"},
			Token:     "", // redacted by remote hosts.list
		},
		{
			ID:        "peer-id-2",
			HostID:    "host-cloud-only",
			Label:     "Cloud Mac",
			Endpoints: []string{"https://cloud.tail123.ts.net:48800"},
			Token:     "",
		},
	}
	a.gw.mu.Unlock()

	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.registry = []cloudRegistryHost{
		{
			HostID:         "host-cloud-only",
			Label:          "Cloud Mac",
			Endpoints:      []string{"https://cloud.tail123.ts.net:48800"},
			TLSFingerprint: "sha256:cloudfp",
			Token:          "tok-cloud-registry",
			RelayURL:       "https://relay.example.com/r/cloud",
		},
	}
	a.subsystems.cloudMesh.mu.Unlock()

	// Clear local index entries so peer blocks resolve to their own peer server IDs.
	a.agent.index.Projects = nil
	a.agent.index.Sessions = nil

	// Point a peer session block at peer-id-1 (redacted in a.gw.hosts) -> must enrich from bootstrapStore.
	peerBlk1 := &UIBlock{ID: "blk-peer-1", Kind: blockKindAgentChat, SessionID: qualifyServerEntityID("peer-id-1", "sess-1"), ServerID: "peer-id-1"}
	rec, ok := a.sessionRemoteDesktopHost(peerBlk1)
	if !ok || rec.ID != "peer-id-1" {
		t.Fatalf("expected sessionRemoteDesktopHost to match peer-id-1, ok=%v rec=%+v", ok, rec)
	}
	if rec.Token != "tok-icloud-peer" || rec.RelayURL != "https://relay.example.com/r/peer" || rec.TLSFingerprint != "sha256:peerfp" {
		t.Fatalf("expected bootstrapStore credentials merged into peer record, got %+v", rec)
	}

	// Peer-id-2 is not in bootstrapStore yet, but present in cloudMesh.registry -> must enrich from registry.
	peerBlk2 := &UIBlock{ID: "blk-peer-2", Kind: blockKindAgentChat, SessionID: qualifyServerEntityID("peer-id-2", "sess-2"), ServerID: "peer-id-2"}
	rec2, ok := a.sessionRemoteDesktopHost(peerBlk2)
	if !ok || rec2.ID != "peer-id-2" {
		t.Fatalf("expected sessionRemoteDesktopHost to match peer-id-2, ok=%v rec=%+v", ok, rec2)
	}
	if rec2.Token != "tok-cloud-registry" || rec2.RelayURL != "https://relay.example.com/r/cloud" {
		t.Fatalf("expected cloudMesh.registry credentials merged into peer record, got %+v", rec2)
	}
	_ = blk

	// Desktop hosts_changed broadcasts carry redacted tokens; applyHostsListOutput must preserve existing cached secrets.
	desktopApp := newApp()
	desktopApp.applyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{{
			ID:        "h-desk",
			HostID:    "host-desk-peer",
			Label:     "Desk Peer",
			Endpoints: []string{"https://10.0.0.8:48800"},
			Token:     "tok-desktop-secret",
			RelayURL:  "https://relay.example.com/r/desk",
		}},
		Hash: "h1",
	})
	desktopApp.applyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{{
			ID:        "h-desk",
			HostID:    "host-desk-peer",
			Label:     "Desk Peer",
			Endpoints: []string{"https://10.0.0.8:48800"},
			Token:     "", // redacted by broadcastHostsChanged
			RelayURL:  "",
		}},
		Hash: "h2",
	})
	snaps := desktopApp.remoteHostsSnapshot()
	if len(snaps) != 1 || snaps[0].Token != "tok-desktop-secret" || snaps[0].RelayURL != "https://relay.example.com/r/desk" {
		t.Fatalf("expected applyHostsListOutput to preserve cached secrets across redacted hosts_changed, got %+v", snaps)
	}
}

func TestDialRemoteDesktopControlStaggeredParallelRace(t *testing.T) {
	rs := relay.NewServer("race-secret", nil)
	relayHTTP := httptest.NewServer(rs.Handler())
	defer relayHTTP.Close()
	relayURL := strings.Replace(relayHTTP.URL, "http://", "kong-relay://race-secret@", 1) + "?insecure=1"
	relayCfg, err := relay.ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	dir := t.TempDir()
	srv, err := kongd.NewServer(daemonctl.Config{StateDir: dir}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(runCtx) }()
	defer func() {
		cancelRun()
		<-doneCh
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var localCli *kongrpc.Client
	var boot kongrpc.BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(context.Background())

	tok, _, err := localCli.MintPairedClient(ctx, "race-viewer")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}
	settings := boot.ServerStatus.Settings
	settings.RelayURL = relayURL
	if _, err := localCli.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings(RelayURL): %v", err)
	}
	for i := 0; i < 40; i++ {
		var st kongproto.ServerStatus
		if _, sErr := localCli.Call(ctx, "server.status", nil, &st); sErr == nil && st.Network.RelayState == "connected" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	fp := boot.ServerStatus.Network.TLSFingerprint
	hostID := boot.ServerStatus.HostID
	hungP2P := "p2p://" + strings.Repeat("a", 64)
	relayEP := kongproto.FormatRelayEndpoint(hostID)

	var hungCancelled atomic.Bool
	start := time.Now()
	rec := kongproto.HostRecord{
		ID:             hostID,
		HostID:         hostID,
		Label:          "Race Host",
		Token:          tok,
		TLSFingerprint: fp,
		RelayURL:       relayURL,
		Endpoints:      []string{hungP2P, relayEP},
	}
	cli, err := dialRemoteDesktopControl(ctx, remoteDesktopDialOptions{
		Record:          rec,
		PrimaryEndpoint: hungP2P,
		StateDir:        dir,
		LocalNet:        meshconn.LocalNetSnapshot{HasAnyNetwork: true},
		ClientLabel:     "race-test",
		P2PDialFor: func(_ kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error) {
			if ep == hungP2P {
				return func(dCtx context.Context) (meshconn.P2PDialResult, error) {
					<-dCtx.Done()
					hungCancelled.Store(true)
					return meshconn.P2PDialResult{}, dCtx.Err()
				}
			}
			return func(_ context.Context) (meshconn.P2PDialResult, error) {
				return meshconn.P2PDialResult{
					PathKind: "relay",
					RawDial: func(sCtx context.Context) (net.Conn, error) {
						return kongrpc.DialKongRelayTLS(sCtx, relayCfg, hostID, fp)
					},
				}, nil
			}
		},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("dialRemoteDesktopControl failed: %v", err)
	}
	defer cli.Close(context.Background())

	if elapsed >= 2*time.Second {
		t.Fatalf("expected staggered race to connect over fallback within <2s instead of waiting on hung primary, elapsed=%v", elapsed)
	}
	deadline := time.Now().Add(time.Second)
	for !hungCancelled.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !hungCancelled.Load() {
		t.Fatal("expected hung primary dial context to be cancelled after fallback won")
	}
}
