package devices

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestConnectionsMonitorCardHeightIgnoresDynamicTechItems(t *testing.T) {
	fh := newFakeHost()
	fh.locale = "en"
	d := New(fh)
	tx := locales.In("en")
	now := time.Now()

	peer := kongrpc.MeshPeerLinkStats{
		ID:     "rec-dynamic",
		Label:  "Dynamic Peer",
		Online: true,
		Outbound: kongrpc.LinkDirectionStats{
			Connected:     true,
			Transport:     "p2p",
			PathKind:      "direct",
			ConnectedAtMs: now.Add(-time.Minute).UnixMilli(),
		},
	}
	withTech := peer
	withTech.Outbound.CurrentMTU = 1452
	withTech.Outbound.SentPackets = 1000
	withTech.Outbound.LostPackets = 6
	withTech.Outbound.RelayNode = "aps1-1.relay.n0.iroh.link"

	render := func(peer kongrpc.MeshPeerLinkStats) *ui.Tester {
		tt := ui.NewTester(func(c *ui.Context) {
			p := kit.Colors(false)
			ui.Column(c).FillWidth().Gap(10).Children(func() {
				d.renderConnPeerCard(c, p, tx, ui.Hex("#ffffff"), peer, nil)
				ui.Text(c, "layout-marker").FontSize(12)
			})
		}, 620, 260)
		tt.Frame()
		return tt
	}

	plain := render(peer)
	plainMarker, ok := plain.Find("layout-marker")
	if !ok {
		t.Fatalf("plain layout marker missing")
	}
	detailed := render(withTech)
	detailedMarker, ok := detailed.Find("layout-marker")
	if !ok {
		t.Fatalf("detailed layout marker missing")
	}
	if plainMarker.Y != detailedMarker.Y {
		t.Fatalf("card height changed when tech items appeared: plain y=%v detailed y=%v", plainMarker.Y, detailedMarker.Y)
	}
}
