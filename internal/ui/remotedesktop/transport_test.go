package remotedesktop

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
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
	r, h := newTestController(t)
	h.desktop = false
	h.blockServers["blk-local"] = kit.LocalServerID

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
	h.ingress = IngressHostSnapshot{
		Store:       store,
		ActiveID:    "gw:mac-studio",
		ActiveLabel: "Mac Studio",
	}

	if !r.CanQuickOpen("blk-local") {
		t.Fatal("expected single-Mac mobile client to allow quick-opening Remote Desktop for ingress gateway")
	}
	rec, ok := r.SessionHost("blk-local")
	if !ok || rec.HostID != "host-mac-studio" || rec.Token != "tok-mobile" {
		t.Fatalf("unexpected ingress Remote Desktop host: ok=%v rec=%+v", ok, rec)
	}
	hosts := r.EnabledHosts()
	if len(hosts) != 1 || hosts[0].HostID != "host-mac-studio" {
		t.Fatalf("expected EnabledHosts to include mobile ingress Mac, got %+v", hosts)
	}

	// Desktop client must never offer itself as a Remote Desktop target for local sessions.
	h.desktop = true
	if _, ok := r.SessionHost("blk-local"); ok {
		t.Fatal("expected desktop client to exclude its own local machine from SessionHost")
	}
}

func TestEnrichRemoteDesktopHostRecordMergesBootstrapStoreCloudRegistryAndPreservesTokens(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = false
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
	h.hosts = []kongproto.HostRecord{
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
	h.enrichment = HostEnrichmentSnapshot{
		Store:        store,
		GatewayHosts: h.hosts,
		CloudRegistry: []CloudHostEntry{
			{
				HostID:         "host-cloud-only",
				Label:          "Cloud Mac",
				Endpoints:      []string{"https://cloud.tail123.ts.net:48800"},
				TLSFingerprint: "sha256:cloudfp",
				Token:          "tok-cloud-registry",
				RelayURL:       "https://relay.example.com/r/cloud",
			},
		},
	}
	h.blockServers["blk-peer-1"] = "peer-id-1"
	h.blockServers["blk-peer-2"] = "peer-id-2"

	rec, ok := r.SessionHost("blk-peer-1")
	if !ok || rec.ID != "peer-id-1" {
		t.Fatalf("expected SessionHost to match peer-id-1, ok=%v rec=%+v", ok, rec)
	}
	if rec.Token != "tok-icloud-peer" || rec.RelayURL != "https://relay.example.com/r/peer" || rec.TLSFingerprint != "sha256:peerfp" {
		t.Fatalf("expected bootstrapStore credentials merged into peer record, got %+v", rec)
	}

	rec2, ok := r.SessionHost("blk-peer-2")
	if !ok || rec2.ID != "peer-id-2" {
		t.Fatalf("expected SessionHost to match peer-id-2, ok=%v rec=%+v", ok, rec2)
	}
	if rec2.Token != "tok-cloud-registry" || rec2.RelayURL != "https://relay.example.com/r/cloud" {
		t.Fatalf("expected cloudRegistry credentials merged into peer record, got %+v", rec2)
	}
}

func TestDialRemoteDesktopControlStaggeredParallelRace(t *testing.T) {
	mockAddr, _ := startMockControlWSServer(t)
	hostID := strings.Repeat("a", 64)
	hungP2P := "p2p://" + hostID
	relayEP := kongproto.FormatRelayEndpoint(hostID)

	var hungCancelled atomic.Bool
	start := time.Now()
	rec := kongproto.HostRecord{
		ID:        hostID,
		HostID:    hostID,
		Label:     "Race Host",
		Token:     "tok-race",
		RelayURL:  "https://relay.example.com/r/race",
		Endpoints: []string{hungP2P, relayEP},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cli, err := dialRemoteDesktopControl(ctx, remoteDesktopDialOptions{
		Record:          rec,
		PrimaryEndpoint: hungP2P,
		StateDir:        t.TempDir(),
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
						return (&net.Dialer{}).DialContext(sCtx, "tcp", mockAddr)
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

func TestPlanRemoteDesktopEndpointsRespectsFixedRoutePolicy(t *testing.T) {
	p2pID := strings.Repeat("b", 64)
	p2pEP := "p2p://" + p2pID
	tsEP := "https://100.64.0.3:8421"
	relayEP := kongproto.FormatRelayEndpoint(p2pID)

	rec := kongproto.HostRecord{
		ID:        "host:dev-remote",
		HostID:    p2pID,
		Label:     "dev-remote",
		Token:     "tok-secret",
		RelayURL:  "https://relay.example.com/r/secret",
		Endpoints: []string{tsEP, p2pEP, relayEP},
		RoutePolicy: kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: kongproto.HostRouteChannelP2P,
		},
	}
	snap := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, TailscaleReady: true}

	// Stale primaryEndpoint on tailscale must be excluded when RoutePolicy fixes P2P.
	routes := planRemoteDesktopEndpoints(rec, tsEP, snap, true)
	if !slices.Equal(routes, []string{p2pEP}) {
		t.Fatalf("fixed P2P routes with stale primary = %v, want [%s]", routes, p2pEP)
	}

	// Pinned channel unavailable locally must return empty without falling back to other channels.
	lanFixed := rec
	lanFixed.RoutePolicy = kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelLAN}
	lanFixed.Endpoints = []string{"https://192.168.1.50:8421", tsEP, p2pEP}
	noLANSnap := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: false, TailscaleReady: true}
	if got := planRemoteDesktopEndpoints(lanFixed, tsEP, noLANSnap, true); len(got) != 0 {
		t.Fatalf("expected no fallback routes when pinned LAN is unavailable, got %v", got)
	}

	_, err := dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record:          lanFixed,
		PrimaryEndpoint: tsEP,
		LocalNet:        noLANSnap,
		AllowSSH:        true,
	})
	if !errors.Is(err, errRemoteDesktopPinnedRouteUnavailable) {
		t.Fatalf("expected errRemoteDesktopPinnedRouteUnavailable, got %v", err)
	}
	if errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		t.Fatalf("pinned route unavailability must stay recoverable, got %v", err)
	}
}

func TestRemoteDesktopHostRecordPreservesAndInheritsPolicies(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = false

	store := gateway.NewBootstrapGatewayStore(t.TempDir()+"/gateways.json", nil)
	fixedP2P := kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelP2P}
	relayOnly := kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeRelayOnly, RelayURL: "https://relay.example:7842"}
	if err := store.Put(gateway.BootstrapGateway{
		ID:             "gw:dev-remote",
		HostID:         "host-dev-remote",
		Label:          "dev-remote",
		Endpoints:      []string{"https://100.64.0.3:8421"},
		TLSFingerprint: "sha256:fp",
		Token:          "tok-mobile",
		RoutePolicy:    fixedP2P,
		P2PPolicy:      relayOnly,
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	h.ingress = IngressHostSnapshot{
		Store:    store,
		ActiveID: "gw:dev-remote",
	}
	h.enrichment = HostEnrichmentSnapshot{Store: store}

	ingressRec, ok := r.mobileIngressRemoteDesktopHost()
	if !ok {
		t.Fatal("expected mobileIngressRemoteDesktopHost to find active gateway")
	}
	if ingressRec.RoutePolicy != fixedP2P || ingressRec.P2PPolicy != relayOnly {
		t.Fatalf("mobileIngressRemoteDesktopHost dropped policies: route=%+v p2p=%+v", ingressRec.RoutePolicy, ingressRec.P2PPolicy)
	}

	// Unset policies inherit from store, while an explicit Auto policy is preserved.
	unsetEnriched := r.enrichRemoteDesktopHostRecord(kongproto.HostRecord{ID: "gw:dev-remote", HostID: "host-dev-remote"})
	if unsetEnriched.RoutePolicy != fixedP2P || unsetEnriched.P2PPolicy != relayOnly {
		t.Fatalf("expected unset policies inherited from store: route=%+v p2p=%+v", unsetEnriched.RoutePolicy, unsetEnriched.P2PPolicy)
	}

	explicitAuto := kongproto.HostRecord{
		ID:          "gw:dev-remote",
		HostID:      "host-dev-remote",
		RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto},
		P2PPolicy:   kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto},
	}
	autoEnriched := r.enrichRemoteDesktopHostRecord(explicitAuto)
	if autoEnriched.RoutePolicy.Mode != kongproto.HostRouteModeAuto || autoEnriched.P2PPolicy.Mode != kongproto.HostP2PRouteModeAuto {
		t.Fatalf("explicit Auto policy was clobbered by stored fixed policy: route=%+v p2p=%+v", autoEnriched.RoutePolicy, autoEnriched.P2PPolicy)
	}
}
