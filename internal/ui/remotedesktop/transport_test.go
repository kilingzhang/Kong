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
		Endpoints: []string{
			"https://192.168.1.50:48800", // not a way to reach a device
			deviceEP,
			"ssh://dev@mac-studio",
		},
	}

	// A phone reaches the computer on its device link only.
	if got := remoteDesktopEndpoints(rec, ""); !slices.Equal(got, []string{deviceEP}) {
		t.Fatalf("mobile endpoints = %v, want [%s]", got, deviceEP)
	}
	// A preferred endpoint goes first; nothing repeats.
	if got := remoteDesktopEndpoints(rec, deviceEP); !slices.Equal(got, []string{deviceEP}) {
		t.Fatalf("preferred endpoints = %v, want [%s]", got, deviceEP)
	}
	// The card alone names the device link.
	cardOnly := kongproto.HostRecord{Card: &kongproto.NodeCard{Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: key}}}}
	if got := remoteDesktopEndpoints(cardOnly, ""); !slices.Equal(got, []string{deviceEP}) {
		t.Fatalf("card-only endpoints = %v, want [%s]", got, deviceEP)
	}

	// Dialing fails at once with a typed error when there is no way in.
	_, err := dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record: kongproto.HostRecord{Endpoints: []string{"https://192.168.1.50:48800"}},
	})
	if !errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		t.Fatalf("expected errRemoteDesktopNoEncryptedRoute, got %v", err)
	}
}

// A computer that does not count this device among the user's devices
// shows that, with no pairing step, and the session does not keep retrying.
func TestRemoteDesktopNotYoursIsItsOwnState(t *testing.T) {
	notYours := &kongproto.APIError{Code: kongproto.ErrCodeNotInDevices, Message: "game isn't one of your devices yet."}
	if phase, _ := remoteDesktopPhaseForError(notYours); phase != remoteDesktopNotYours {
		t.Fatalf("phase = %v, want remoteDesktopNotYours", phase)
	}
	if !remoteDesktopIsNotYours(notYours) || !remoteDesktopLooksPermanentError(notYours) {
		t.Fatal("a not_in_devices refusal must be final")
	}
	for _, code := range []string{kongproto.ErrCodeRemoteDisabled, kongproto.ErrCodeInvalidTicket, kongproto.ErrCodePermissionRequired} {
		if remoteDesktopIsNotYours(&kongproto.APIError{Code: code}) {
			t.Fatalf("code %q is not a membership refusal", code)
		}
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
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	h.ingress = IngressHostSnapshot{
		Store:       store,
		ActiveID:    "gw:mac-studio",
		ActiveLabel: "Mac Studio",
	}

	for _, sid := range []string{kit.LocalServerID, "gw:mac-studio", "host-mac-studio"} {
		if target, ok := r.HostForServer(sid); !ok || target.HostID != "host-mac-studio" || !slices.Equal(target.Endpoints, []string{deviceEP}) {
			t.Fatalf("phone browser target for %q = %+v, found %v", sid, target, ok)
		}
	}
	if !r.CanQuickOpen("blk-local") {
		t.Fatal("expected single-Mac mobile client to allow quick-opening Remote Desktop for ingress gateway")
	}
	rec, ok := r.SessionHost("blk-local")
	if !ok || rec.HostID != "host-mac-studio" || !slices.Equal(rec.Endpoints, []string{deviceEP}) {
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

func TestEnrichRemoteDesktopHostRecordMergesBootstrapStoreAndCloudRegistry(t *testing.T) {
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
		IrohRelayURLs:   []string{"https://relay.example.com/"},
		IrohDirectAddrs: []string{"192.168.1.60:51820"},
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
		},
		{
			ID:        "peer-id-2",
			HostID:    "host-cloud-only",
			Label:     "Cloud Mac",
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(cloudKey)},
		},
	}
	h.enrichment = HostEnrichmentSnapshot{
		Store:        store,
		GatewayHosts: h.hosts,
		CloudRegistry: []CloudHostEntry{
			{
				HostID:        "host-cloud-only",
				Label:         "Cloud Mac",
				Endpoints:     []string{kongproto.FormatIrohP2PEndpoint(cloudKey)},
				IrohRelayURLs: []string{"https://relay.example.com/"},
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
	if !slices.Equal(rec.IrohRelayURLs, []string{"https://relay.example.com/"}) || !slices.Equal(rec.IrohDirectAddrs, []string{"192.168.1.60:51820"}) {
		t.Fatalf("expected bootstrapStore roads merged into peer record, got %+v", rec)
	}

	rec2, ok := r.SessionHost("blk-peer-2")
	if !ok || rec2.ID != "peer-id-2" {
		t.Fatalf("expected SessionHost to match peer-id-2, ok=%v rec=%+v", ok, rec2)
	}
	if rec2.Card == nil || rec2.Card.DeviceKey() != cloudKey {
		t.Fatalf("expected cloudRegistry card merged into peer record, got %+v", rec2)
	}
}
