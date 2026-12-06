package devices

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
)

func policyTestHostRecord() kongproto.HostRecord {
	return kongproto.HostRecord{
		ID:        "host:policy-peer",
		Label:     "Policy Peer",
		Endpoints: []string{"https://192.168.1.9:8421", "ssh://dev@192.168.1.9:22"},
		Source:    "user",
	}
}

func policyTestConn(rec kongproto.HostRecord) RemoteConnInfo {
	return RemoteConnInfo{
		Record:    rec,
		Connected: true,
		ChannelStatuses: []meshconn.ChannelStatus{
			{Channel: meshconn.ChannelLAN, Enabled: true, Eligible: true, RTTMs: 4},
			{Channel: meshconn.ChannelP2P, Enabled: true, Eligible: true, RTTMs: 18},
			{Channel: meshconn.ChannelTailscale, Enabled: false},
		},
	}
}

func TestRemoteRoutePolicyChannelsAreOrderedAndDeduped(t *testing.T) {
	rec := policyTestHostRecord()
	got := remoteRoutePolicyChannels(rec, policyTestConn(rec))
	want := []string{
		kongproto.HostRouteChannelLAN,
		kongproto.HostRouteChannelTailscale,
		kongproto.HostRouteChannelP2P,
		kongproto.HostRouteChannelSSH,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("remoteRoutePolicyChannels = %v, want %v", got, want)
	}
}

func TestRemoteRoutePolicyButtonRendersAutoAndFixedState(t *testing.T) {
	h := newFakeHost()
	rec := policyTestHostRecord()
	h.remoteHosts = []kongproto.HostRecord{rec}
	h.remoteConns[rec.ID] = policyTestConn(rec)
	d := New(h)
	tx := h.Msg()

	render := func(c *ui.Context, hostRec kongproto.HostRecord, conn RemoteConnInfo) {
		ui.Column(c).FillWidth().Children(func() {
			d.renderRemoteHostRoutes(c, kit.Colors(false), ui.Hex("#ffffff"), hostRec, conn)
		})
	}
	tt := ui.NewTester(func(c *ui.Context) {
		render(c, rec, policyTestConn(rec))
	}, 560, 700)
	tt.Frame()
	if !tt.HasText(tx.RemoteRoutePolicyAuto()) {
		t.Fatalf("expected Auto route pill, got %v", tt.Texts())
	}

	// Opening the picker exposes both Auto and the fixed-route list.
	if err := tt.Click(tx.RemoteRoutePolicyAuto()); err != nil {
		t.Fatalf("open route policy picker: %v", err)
	}
	tt.Frame()
	if !tt.HasText(tx.RemoteRoutePolicyFixedHint()) {
		t.Fatalf("expected fixed-route hint in picker, got %v", tt.Texts())
	}
	if !tt.HasText(remoteRoutePolicyChannelLabel(tx, kongproto.HostRouteChannelP2P)) {
		t.Fatalf("expected P2P choice in picker, got %v", tt.Texts())
	}

	fixed := rec
	fixed.RoutePolicy = kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelP2P}
	fixed.P2PPolicy = kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeRelayOnly}
	ttFixed := ui.NewTester(func(c *ui.Context) {
		render(c, fixed, policyTestConn(fixed))
	}, 560, 700)
	ttFixed.Frame()
	if !ttFixed.HasText(tx.RemoteRoutePolicyFixedFmt(remoteRoutePolicyChannelLabel(tx, kongproto.HostRouteChannelP2P))) {
		t.Fatalf("expected fixed P2P pill, got %v", ttFixed.Texts())
	}
}

func TestRemoteP2PRelayOptionsUseConcreteNames(t *testing.T) {
	h := newFakeHost()
	rec := policyTestHostRecord()
	rec.IrohRelayURL = "https://aps1-1.relay.n0.iroh.link/"
	h.remoteHosts = []kongproto.HostRecord{rec}
	h.remoteConns[rec.ID] = policyTestConn(rec)
	h.prefs.Network.IrohRelays = []kongproto.CustomIrohRelay{{
		ID:      "relay-office",
		Name:    "Office Relay",
		URL:     "https://relay.example:7842/",
		Enabled: true,
	}}
	d := New(h)
	tx := h.Msg()

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			d.renderRemoteHostRoutes(c, kit.Colors(false), ui.Hex("#ffffff"), rec, policyTestConn(rec))
		})
	}, 560, 1400)
	tt.Frame()
	if err := tt.Click(tx.RemoteRoutePolicyAuto()); err != nil {
		t.Fatalf("open route policy picker: %v", err)
	}
	tt.Frame()
	for _, want := range []string{
		tx.RemoteP2PPolicyAuto(),
		"aps1-1.relay.n0.iroh.link",
		"Office Relay",
		tx.RemoteP2PRelayPeerDetail(),
		tx.RemoteP2PRelayNeedsPeer(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in relay picker, got %v", want, tt.Texts())
		}
	}
	d.setRemoteHostP2PPolicy(rec, kongproto.HostP2PPolicy{
		Mode:     kongproto.HostP2PRouteModeRelayOnly,
		RelayURL: "https://relay.example:7842/",
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	last := h.savedP2PPolicies[len(h.savedP2PPolicies)-1]
	if !last.RelayOnly() || last.RelayURL != "https://relay.example:7842/" {
		t.Fatalf("saved P2P = %+v", last)
	}
}

func TestSetRemoteHostPoliciesSavesThroughHost(t *testing.T) {
	h := newFakeHost()
	rec := policyTestHostRecord()
	h.remoteHosts = []kongproto.HostRecord{rec}
	d := New(h)

	d.setRemoteHostRoutePolicy(rec, kongproto.HostRoutePolicy{
		Mode:    kongproto.HostRouteModeFixed,
		Channel: kongproto.HostRouteChannelRelay,
	})
	d.setRemoteHostP2PPolicy(rec, kongproto.HostP2PPolicy{
		Mode:     kongproto.HostP2PRouteModeRelayOnly,
		RelayURL: "https://relay-a.example:7842/",
	})

	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.savedRoutePolicies) == 0 || len(h.savedP2PPolicies) == 0 {
		t.Fatalf("saved route=%v p2p=%v", h.savedRoutePolicies, h.savedP2PPolicies)
	}
	lastRoute := h.savedRoutePolicies[len(h.savedRoutePolicies)-1]
	if lastRoute.FixedChannel() != kongproto.HostRouteChannelRelay {
		t.Fatalf("saved route = %+v", lastRoute)
	}
	lastP2P := h.savedP2PPolicies[len(h.savedP2PPolicies)-1]
	if !lastP2P.RelayOnly() || lastP2P.RelayURL != "https://relay-a.example:7842/" {
		t.Fatalf("saved P2P = %+v", lastP2P)
	}
}

func TestRemoteHostRecordForPeerMatchesIDAndHostID(t *testing.T) {
	h := newFakeHost()
	rec := policyTestHostRecord()
	rec.HostID = "hostid:peer-77"
	h.remoteHosts = []kongproto.HostRecord{rec}
	d := New(h)

	if _, ok := d.remoteHostRecordForPeer(kongrpc.MeshPeerLinkStats{ID: "other"}); ok {
		t.Fatalf("unexpected match for an unrelated peer")
	}
	if got, ok := d.remoteHostRecordForPeer(kongrpc.MeshPeerLinkStats{ID: rec.ID}); !ok || got.ID != rec.ID {
		t.Fatalf("peer ID match = %+v ok=%v", got, ok)
	}
	if got, ok := d.remoteHostRecordForPeer(kongrpc.MeshPeerLinkStats{HostID: rec.HostID}); !ok || got.HostID != rec.HostID {
		t.Fatalf("peer HostID match = %+v ok=%v", got, ok)
	}
}
