package devices

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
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
		Link: kongrpc.MeshLinkStats{
			Connected:     true,
			Transport:     "quic",
			PathKind:      "direct",
			ConnectedAtMs: now.Add(-time.Minute).UnixMilli(),
		},
	}
	withTech := peer
	withTech.Link.CurrentMTU = 1452
	withTech.Link.SentPackets = 1000
	withTech.Link.LostPackets = 6
	withTech.Link.RelayNode = "aps1-1.relay.n0.iroh.link"

	render := func(peer kongrpc.MeshPeerLinkStats) *ui.Tester {
		tt := ui.NewTester(func() {
			p := kit.Colors(false)
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				d.renderConnPeerCard(p, tx, s.Hex("#ffffff"), peer, nil)
				ui.Text("layout-marker").Style(s.FontSize(12))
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

func TestConnectionsMonitorScrollbarStaysOutsideCards(t *testing.T) {
	now := time.Now()
	fh := newFakeHost()
	fh.locale = "zh-Hans"
	fh.desktop = true
	fh.gatewayLabel = "kong-dev"
	fh.ingressLinkStats = &kongrpc.MeshLinkStats{
		Connected:     true,
		Transport:     "local",
		RTTMs:         1,
		TxBytes:       122 * 1024,
		RxBytes:       33 * 1024 * 1024,
		ConnectedAtMs: now.Add(-21 * time.Minute).UnixMilli(),
	}

	d := New(fh)
	d.ConnMonitor.Open = true
	d.ConnMonitor.IngressLink = *fh.ingressLinkStats
	d.ConnMonitor.Snapshot = kongrpc.MeshLinksStatsOutput{
		SampledAtMs:  now.UnixMilli(),
		IngressLabel: "kong-dev",
		Peers: []kongrpc.MeshPeerLinkStats{
			{
				ID:     "rec-magic",
				HostID: "host-magic",
				Label:  "kong-build-pc",
				Online: true,
				Link: kongrpc.MeshLinkStats{
					Connected:     true,
					Transport:     "quic",
					PathKind:      "direct",
					RemoteAddr:    "192.168.199.169:51820",
					RelayNode:     "ap-east",
					RTTMs:         1,
					TxBytes:       301 * 1024,
					RxBytes:       21 * 1024,
					ConnectedAtMs: now.Add(-45 * time.Minute).UnixMilli(),
				},
			},
			{
				ID:     "rec-remote",
				HostID: "host-remote",
				Label:  "kong-dev-remote",
				Online: true,
				Link: kongrpc.MeshLinkStats{
					Connected:     true,
					Transport:     "quic",
					PathKind:      "tailnet",
					RemoteAddr:    "100.64.0.20:7843",
					RTTMs:         73,
					TxBytes:       3 * 1024,
					RxBytes:       10 * 1024,
					ConnectedAtMs: now.Add(-1 * time.Minute).UnixMilli(),
				},
			},
			{
				ID:     "rec-game",
				HostID: "host-game",
				Label:  "kong-game",
				Online: true,
				Link: kongrpc.MeshLinkStats{
					Connected:     true,
					Transport:     "quic",
					PathKind:      "relay",
					RelayNode:     "relay.kong.example",
					RTTMs:         62,
					TxBytes:       24 * 1024,
					RxBytes:       164 * 1024,
					ConnectedAtMs: now.Add(-12 * time.Minute).UnixMilli(),
				},
			},
			{
				ID:        "rec-offline",
				HostID:    "host-offline",
				Label:     "Offline Mini",
				Online:    false,
				LastError: "connection refused",
			},
		},
	}

	tx := locales.In("zh-Hans")
	tt := ui.NewTesterWith(func() {
		p := kit.Colors(false)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			d.RenderConnectionsMonitorDialog(p)
		})
	}, 800, 860, ui.TesterOptions{Dark: false})
	tt.SetPreferences(ui.Preferences{AlwaysShowScrollbars: true, TextScale: 1})
	tt.Frame()

	doneRect, ok := tt.Find(tx.DevicesDone())
	if !ok {
		t.Fatalf("done button missing; texts=%v", tt.Texts())
	}
	uptimeRect, ok := tt.Find("21m")
	if !ok {
		t.Fatalf("ingress uptime missing; texts=%v", tt.Texts())
	}
	headerRight := doneRect.X + doneRect.W
	if gap := headerRight - (uptimeRect.X + uptimeRect.W); gap < 10 {
		t.Fatalf("expected >=10dp padding inside card right edge before header right edge, got %v (done=%v uptime=%v)", gap, doneRect, uptimeRect)
	}

	// Verify the visible scrollbar thumb renders strictly inside the outer right gutter
	// (with clear separation outside cardRight) rather than inside cards.
	img := tt.Image()
	bgRef := img.RGBAAt(int(headerRight)+2, int(doneRect.Y)+4)
	scanY := int(uptimeRect.Y) + 80
	for x := int(headerRight) + 2; x <= int(headerRight)+4 && x < img.Bounds().Dx(); x++ {
		if got := img.RGBAAt(x, scanY); got != bgRef {
			t.Fatalf("expected clear gutter gap at x=%d y=%d outside cardRight=%v, got %+v vs bg %+v", x, scanY, headerRight, got, bgRef)
		}
	}
	thumbMinX, thumbMaxX := -1, -1
	for x := int(headerRight) + 2; x < int(headerRight)+17 && x < img.Bounds().Dx(); x++ {
		if img.RGBAAt(x, scanY) != bgRef {
			if thumbMinX < 0 {
				thumbMinX = x
			}
			thumbMaxX = x
		}
	}
	if thumbMinX < 0 || thumbMaxX-thumbMinX+1 < 4 {
		t.Fatalf("expected visible scrollbar thumb at y=%d in outer gutter x>%v, got range %d..%d", scanY, headerRight, thumbMinX, thumbMaxX)
	}
	if thumbMinX < int(headerRight)+5 {
		t.Fatalf("scrollbar thumb too close to card edge: thumbX=%d..%d cardRight=%v", thumbMinX, thumbMaxX, headerRight)
	}

	if renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", renderDir, err)
		}
		f, err := os.Create(filepath.Join(renderDir, "connections-monitor-scrollbar-light.png"))
		if err != nil {
			t.Fatalf("create png: %v", err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatalf("encode png: %v", err)
		}
		_ = f.Close()
	}
}
