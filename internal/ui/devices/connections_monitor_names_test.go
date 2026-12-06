package devices

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestConnectionsMonitorUsesDisplayDeviceNames(t *testing.T) {
	fh := newFakeHost()
	fh.locale = "en"
	fh.remoteHosts = []kongproto.HostRecord{
		{
			ID:     "rec-remote",
			HostID: "hostid:remote",
			Label:  "Kong-dev-remote",
			Card: &kongproto.NodeCard{
				Label:        "Kong-dev-remote",
				Capabilities: kongproto.NodeCapabilities{Hostname: "other-host"},
			},
		},
		{
			ID:     "rec-studio",
			HostID: "hostid:studio",
			Label:  "Kong",
			Card: &kongproto.NodeCard{
				Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
			},
		},
	}
	d := New(fh)
	d.ConnMonitor.Open = true
	d.ConnMonitor.Snapshot.IngressLabel = "Kong-dev"
	fh.gatewayLabel = "Kong-dev"
	d.ConnMonitor.IngressLink = kongrpc.LinkDirectionStats{
		Connected: true,
		Transport: "lan",
		RTTMs:     3,
	}
	remotePeer := kongrpc.MeshPeerLinkStats{
		ID:     "rec-remote",
		HostID: "hostid:remote",
		Label:  "Kong-dev-remote",
		Online: true,
		Outbound: kongrpc.LinkDirectionStats{
			Connected:     true,
			Transport:     "lan",
			PathKind:      "direct",
			RemoteAddr:    "192.168.1.20:8421",
			RTTMs:         4,
			ConnectedAtMs: time.Now().Add(-time.Minute).UnixMilli(),
		},
	}
	studioPeer := kongrpc.MeshPeerLinkStats{
		ID:     "rec-studio",
		HostID: "hostid:studio",
		Label:  "Kong",
		Online: true,
		Outbound: kongrpc.LinkDirectionStats{
			Connected:     true,
			Transport:     "lan",
			PathKind:      "direct",
			RemoteAddr:    "192.168.1.21:8421",
			RTTMs:         5,
			ConnectedAtMs: time.Now().Add(-time.Minute).UnixMilli(),
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		tx := locales.In("en")
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			d.renderConnIngressCard(c, p, tx, ui.Hex("#ffffff"))
			d.renderConnPeerCard(c, p, tx, ui.Hex("#ffffff"), remotePeer, nil)
			d.renderConnPeerCard(c, p, tx, ui.Hex("#ffffff"), studioPeer, nil)
		})
	}, 620, 620)
	tt.Frame()

	if !tt.HasText("Gateway: dev") {
		t.Fatalf("ingress card did not strip the kong- prefix: %q", tt.Texts())
	}
	if _, ok := tt.Find("dev-remote"); !ok {
		t.Fatalf("peer card did not preserve -remote label with kong- stripped: %q", tt.Texts())
	}
	if _, ok := tt.Find("studio-pc"); !ok {
		t.Fatalf("peer card did not fall back from generic Kong label to hostname: %q", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(strings.ToLower(text), "kong-") {
			t.Fatalf("connections monitor still renders a raw kong- label %q", text)
		}
	}
}

func TestConnectionsMonitorOrphanMediaCardUsesDisplayDeviceNames(t *testing.T) {
	fh := newFakeHost()
	fh.locale = "en"
	d := New(fh)
	d.ensureConnRates()

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		tx := locales.In("en")
		d.renderConnOrphanMediaCard(c, p, tx, ui.Hex("#ffffff"), MediaLinkInfo{
			Key:           "rd-kong-studio",
			RecordID:      "rec-studio",
			HostID:        "host-studio",
			Label:         "Kong-Studio-remote",
			TransportKind: "p2p",
			PathKind:      "direct",
		})
	}, 620, 240)
	tt.Frame()

	for _, text := range tt.Texts() {
		if strings.Contains(strings.ToLower(text), "kong-") {
			t.Fatalf("orphan media card still renders a raw kong- label %q", text)
		}
	}
}

func TestConnDirBadgePrefersDirectPathOverStandbyRelay(t *testing.T) {
	tx := locales.In("en")
	label, relay := connDirBadge(tx, kongrpc.LinkDirectionStats{
		Connected:  true,
		Transport:  "tailscale",
		PathKind:   "direct",
		RelayNode:  "ap-east",
		RemoteAddr: "203.0.113.67:41641",
	}, nil)
	if relay {
		t.Fatalf("direct tailscale path was marked as relay: %q", label)
	}
	if label != tx.RemoteTransportTailscaleDirect() {
		t.Fatalf("badge = %q, want %q", label, tx.RemoteTransportTailscaleDirect())
	}
}

func TestSortedConnMonitorPeersKeepsStableOrderAcrossOnlineChanges(t *testing.T) {
	peers := []kongrpc.MeshPeerLinkStats{
		{ID: "rec-b", HostID: "hostid:b", Label: "Kong-Beta", Online: true},
		{ID: "rec-a", HostID: "hostid:a", Label: "Kong-Alpha", Online: false},
	}
	got := sortedConnMonitorPeers(peers, "")
	if len(got) != 2 || got[0].ID != "rec-a" || got[1].ID != "rec-b" {
		t.Fatalf("unexpected default order: %+v", got)
	}
	peers[0].Online = false
	peers[1].Online = true
	got = sortedConnMonitorPeers(peers, "")
	if len(got) != 2 || got[0].ID != "rec-a" || got[1].ID != "rec-b" {
		t.Fatalf("online changes reordered cards: %+v", got)
	}
	got = sortedConnMonitorPeers(peers, "hostid:b")
	if len(got) != 2 || got[0].ID != "rec-b" {
		t.Fatalf("focus host must stay first: %+v", got)
	}
}
