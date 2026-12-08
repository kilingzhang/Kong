package remotedesktop

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func TestRemoteDesktopEndpointsAreDeviceLinkThenSSH(t *testing.T) {
	key := strings.Repeat("0a", 32)
	deviceEP := kongproto.FormatIrohP2PEndpoint(key)
	rec := kongproto.HostRecord{
		ID:    "host:mac-studio",
		Label: "Mac Studio",
		Token: "tok-secret",
		Endpoints: []string{
			"https://192.168.1.50:48800", // not a way to reach a device
			deviceEP,
			"ssh://dev@mac-studio",
		},
	}

	// A phone has no SSH: only the device link.
	if got := remoteDesktopEndpoints(rec, "", false); !slices.Equal(got, []string{deviceEP}) {
		t.Fatalf("mobile endpoints = %v, want [%s]", got, deviceEP)
	}
	// A desktop falls back to SSH after the link.
	if got, want := remoteDesktopEndpoints(rec, "", true), []string{deviceEP, "ssh://dev@mac-studio"}; !slices.Equal(got, want) {
		t.Fatalf("desktop endpoints = %v, want %v", got, want)
	}
	// A preferred SSH endpoint goes first; nothing repeats.
	if got, want := remoteDesktopEndpoints(rec, "ssh://dev@mac-studio", true), []string{"ssh://dev@mac-studio", deviceEP}; !slices.Equal(got, want) {
		t.Fatalf("preferred endpoints = %v, want %v", got, want)
	}
	// The card alone names the device link.
	cardOnly := kongproto.HostRecord{Card: &kongproto.NodeCard{Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: key}}}}
	if got := remoteDesktopEndpoints(cardOnly, "", false); !slices.Equal(got, []string{deviceEP}) {
		t.Fatalf("card-only endpoints = %v, want [%s]", got, deviceEP)
	}

	// Dialing fails at once with a typed error when there is no way in or no token.
	_, err := dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record: kongproto.HostRecord{Endpoints: []string{"https://192.168.1.50:48800"}, Token: "tok"},
	})
	if !errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		t.Fatalf("expected errRemoteDesktopNoEncryptedRoute, got %v", err)
	}
	_, err = dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record: kongproto.HostRecord{Endpoints: []string{deviceEP}},
	})
	if !errors.Is(err, errRemoteDesktopNeedsPairing) {
		t.Fatalf("expected errRemoteDesktopNeedsPairing, got %v", err)
	}
}

func TestMobileIngressRemoteDesktopHostResolution(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = false
	h.blockServers["blk-local"] = kit.LocalServerID

	deviceEP := kongproto.FormatIrohP2PEndpoint(strings.Repeat("1b", 32))
	store := gateway.NewBootstrapGatewayStore(t.TempDir()+"/gateways.json", nil)
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "gw:mac-studio",
		HostID:    "host-mac-studio",
		Label:     "Mac Studio",
		Endpoints: []string{deviceEP},
		Token:     "tok-mobile",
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
	if !ok || rec.HostID != "host-mac-studio" || rec.Token != "tok-mobile" || !slices.Equal(rec.Endpoints, []string{deviceEP}) {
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
	peerKey := strings.Repeat("2c", 32)
	cloudKey := strings.Repeat("3d", 32)
	store := gateway.NewBootstrapGatewayStore(t.TempDir()+"/gateways.json", nil)
	if err := store.Put(gateway.BootstrapGateway{
		ID:              "icloud:host-peer-mac",
		HostID:          "host-peer-mac",
		Label:           "Peer Mac",
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(peerKey)},
		IrohRelayURL:    "https://relay.example.com/",
		IrohDirectAddrs: []string{"192.168.1.60:51820"},
		Token:           "tok-icloud-peer",
		Source:          "icloud",
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	h.hosts = []kongproto.HostRecord{
		{
			ID:        "peer-id-1",
			HostID:    "host-peer-mac",
			Label:     "Peer Mac",
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(peerKey)},
			Token:     "", // redacted by remote hosts.list
		},
		{
			ID:        "peer-id-2",
			HostID:    "host-cloud-only",
			Label:     "Cloud Mac",
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(cloudKey)},
			Token:     "",
		},
	}
	h.enrichment = HostEnrichmentSnapshot{
		Store:        store,
		GatewayHosts: h.hosts,
		CloudRegistry: []CloudHostEntry{
			{
				HostID:       "host-cloud-only",
				Label:        "Cloud Mac",
				Endpoints:    []string{kongproto.FormatIrohP2PEndpoint(cloudKey)},
				IrohRelayURL: "https://relay.example.com/",
				Token:        "tok-cloud-registry",
				Card: kongproto.NodeCard{HostID: "host-cloud-only", Channels: kongproto.NodeChannelManifest{
					P2P: kongproto.P2PChannelInfo{EndpointID: cloudKey, DirectAddrs: []string{"192.168.1.61:51820"}},
				}},
			},
		},
	}
	h.blockServers["blk-peer-1"] = "peer-id-1"
	h.blockServers["blk-peer-2"] = "peer-id-2"

	rec, ok := r.SessionHost("blk-peer-1")
	if !ok || rec.ID != "peer-id-1" {
		t.Fatalf("expected SessionHost to match peer-id-1, ok=%v rec=%+v", ok, rec)
	}
	if rec.Token != "tok-icloud-peer" || rec.IrohRelayURL != "https://relay.example.com/" || !slices.Equal(rec.IrohDirectAddrs, []string{"192.168.1.60:51820"}) {
		t.Fatalf("expected bootstrapStore credentials and roads merged into peer record, got %+v", rec)
	}

	rec2, ok := r.SessionHost("blk-peer-2")
	if !ok || rec2.ID != "peer-id-2" {
		t.Fatalf("expected SessionHost to match peer-id-2, ok=%v rec=%+v", ok, rec2)
	}
	if rec2.Token != "tok-cloud-registry" || rec2.Card == nil || rec2.Card.DeviceKey() != cloudKey {
		t.Fatalf("expected cloudRegistry credentials and card merged into peer record, got %+v", rec2)
	}
}
