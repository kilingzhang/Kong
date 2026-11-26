package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	"kong/internal/kongd"
)

func TestPlanRemoteDesktopEndpointsUsesPreDialFilterAndEncryptionPolicy(t *testing.T) {
	rec := kongd.HostRecord{
		ID:        "host:mac-studio",
		Label:     "Mac Studio",
		Token:     "tok-secret",
		RelayURL:  "https://relay.example.com/r/secret",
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
	cellular := kongd.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: false, TailscaleReady: false}
	mobileRoutes := planRemoteDesktopEndpoints(rec, "", cellular, false)
	wantMobile := []string{
		"p2p://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"relay://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	if !slices.Equal(mobileRoutes, wantMobile) {
		t.Fatalf("mobile cellular routes = %v, want %v", mobileRoutes, wantMobile)
	}

	// Desktop on LAN with Tailscale + explicit primary P2P preference: primary first, no http://, SSH allowed.
	lanAndTS := kongd.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, TailscaleReady: true}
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
		Record:   kongd.HostRecord{Endpoints: []string{"http://192.168.1.50:48800"}, Token: "tok"},
		LocalNet: lanAndTS,
	})
	if !errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		t.Fatalf("expected errRemoteDesktopNoEncryptedRoute, got %v", err)
	}
	_, err = dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record:   kongd.HostRecord{Endpoints: []string{"https://192.168.1.50:48800"}},
		LocalNet: lanAndTS,
	})
	if !errors.Is(err, errRemoteDesktopNeedsPairing) {
		t.Fatalf("expected errRemoteDesktopNeedsPairing, got %v", err)
	}
}

func TestMobileIngressRemoteDesktopHostResolution(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	store := newBootstrapGatewayStore(t.TempDir()+"/gateways.json", nil)
	if err := store.Put(BootstrapGateway{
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
