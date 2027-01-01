package devices

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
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
	d.ConnMonitor.IngressLink = kongrpc.MeshLinkStats{
		Connected: true,
		Transport: "quic",
		PathKind:  "direct",
		RTTMs:     3,
	}
	remotePeer := kongrpc.MeshPeerLinkStats{
		ID:     "rec-remote",
		HostID: "hostid:remote",
		Label:  "Kong-dev-remote",
		Online: true,
		Link: kongrpc.MeshLinkStats{
			Connected:     true,
			Transport:     "quic",
			PathKind:      "direct",
			RemoteAddr:    "192.168.1.20:51820",
			RTTMs:         4,
			ConnectedAtMs: time.Now().Add(-time.Minute).UnixMilli(),
		},
	}
	studioPeer := kongrpc.MeshPeerLinkStats{
		ID:     "rec-studio",
		HostID: "hostid:studio",
		Label:  "Kong",
		Online: true,
		Link: kongrpc.MeshLinkStats{
			Connected:     true,
			Transport:     "quic",
			PathKind:      "direct",
			RemoteAddr:    "192.168.1.21:51820",
			RTTMs:         5,
			ConnectedAtMs: time.Now().Add(-time.Minute).UnixMilli(),
		},
	}

	tt := ui.NewTester(func() {
		p := kit.Colors(false)
		tx := locales.In("en")
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			d.renderConnIngressCard(p, tx, s.Hex("#ffffff"))
			d.renderConnPeerCard(p, tx, s.Hex("#ffffff"), remotePeer, nil)
			d.renderConnPeerCard(p, tx, s.Hex("#ffffff"), studioPeer, nil)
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

	tt := ui.NewTester(func() {
		p := kit.Colors(false)
		tx := locales.In("en")
		d.renderConnOrphanMediaCard(p, tx, s.Hex("#ffffff"), MediaLinkInfo{
			Key:           "rd-kong-studio",
			RecordID:      "rec-studio",
			HostID:        "host-studio",
			Label:         "Kong-Studio-remote",
			TransportKind: "quic",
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

func TestConnLinkBadgePrefersDirectPathOverStandbyRelay(t *testing.T) {
	tx := locales.In("en")
	label, relay := connLinkBadge(tx, kongrpc.MeshLinkStats{
		Connected:  true,
		Transport:  "quic",
		PathKind:   "direct",
		RelayNode:  "ap-east",
		RemoteAddr: "203.0.113.67:41641",
	})
	if relay {
		t.Fatalf("direct path was marked as relay: %q", label)
	}
	if label != tx.RemoteTransportInternetDirect() {
		t.Fatalf("badge = %q, want %q", label, tx.RemoteTransportInternetDirect())
	}
	if label, relay := connLinkBadge(tx, kongrpc.MeshLinkStats{Connected: true, Transport: "quic", PathKind: "relay"}); !relay || label != tx.RemoteTransportRelay() {
		t.Fatalf("relay path badge = %q relay=%v", label, relay)
	}
	if label, _ := connLinkBadge(tx, kongrpc.MeshLinkStats{Connected: true, Transport: "ssh"}); label != "SSH" {
		t.Fatalf("SSH connection badge = %q", label)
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
