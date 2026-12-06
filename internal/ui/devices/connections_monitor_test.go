package devices

import (
	"context"
	"hash/fnv"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestConnRateTrackerAndSharedBidi(t *testing.T) {
	tr := NewConnRateTracker()
	t0 := time.Unix(1_700_000_000, 0)

	// First sample establishes baseline at zero rate without history noise.
	tx, rx := tr.Sample("k", 1000, 2000, t0)
	if tx != 0 || rx != 0 || len(tr.History("k")) != 0 {
		t.Fatalf("expected baseline (0,0) with empty history, got tx=%v rx=%v hist=%d", tx, rx, len(tr.History("k")))
	}

	// +10 KB TX and +20 KB RX over 2 seconds => 5120 B/s and 10240 B/s.
	tx, rx = tr.Sample("k", 11240, 22480, t0.Add(2*time.Second))
	if tx != 5120 || rx != 10240 {
		t.Fatalf("expected (5120, 10240), got (%v, %v)", tx, rx)
	}

	// Reconnect resets counters without negative rate or spike.
	tx, rx = tr.Sample("k", 128, 256, t0.Add(3*time.Second))
	if tx != 0 || rx != 0 {
		t.Fatalf("expected zero rate on counter reset, got (%v, %v)", tx, rx)
	}

	// 30 more samples cap history at 24 points.
	curTx, curRx := uint64(128), uint64(256)
	for i := 1; i <= 30; i++ {
		curTx += 1024
		curRx += 2048
		tr.Sample("k", curTx, curRx, t0.Add(time.Duration(3+i)*time.Second))
	}
	if got := len(tr.History("k")); got != connRateHistoryMax {
		t.Fatalf("expected history capped at %d, got %d", connRateHistoryMax, got)
	}

	// Shared bidirectional Iroh QUIC must not double-count UDP bytes.
	sharedPeer := kongrpc.MeshPeerLinkStats{
		Outbound: kongrpc.LinkDirectionStats{
			Connected:           true,
			SharedBidirectional: true,
			TxBytes:             5000,
			RxBytes:             12000,
		},
		Inbound: kongrpc.LinkDirectionStats{
			Connected:           true,
			SharedBidirectional: true,
			TxBytes:             5000,
			RxBytes:             11900,
		},
	}
	effTx, effRx, bidi := PeerEffectiveControlBytes(sharedPeer)
	if !bidi || effTx != 5000 || effRx != 12000 {
		t.Fatalf("unexpected shared bidi control bytes: tx=%d rx=%d bidi=%v", effTx, effRx, bidi)
	}

	// Separate outbound + inbound links sum additively.
	splitPeer := kongrpc.MeshPeerLinkStats{
		Outbound: kongrpc.LinkDirectionStats{Connected: true, TxBytes: 3000, RxBytes: 4000},
		Inbound:  kongrpc.LinkDirectionStats{Connected: true, TxBytes: 1500, RxBytes: 2500},
	}
	effTx, effRx, bidi = PeerEffectiveControlBytes(splitPeer)
	if bidi || effTx != 4500 || effRx != 6500 {
		t.Fatalf("unexpected split control bytes: tx=%d rx=%d bidi=%v", effTx, effRx, bidi)
	}
}

func TestConnectionsMonitorOpenCloseLifecycle(t *testing.T) {
	fh := newFakeHost()
	var calls atomic.Int32
	doneCh := make(chan struct{}, 4)
	fh.callServerNodeFn = func(_ context.Context, _, method string, _, out any) (uint64, error) {
		if method != "mesh.links.stats" {
			t.Fatalf("unexpected method %q", method)
		}
		calls.Add(1)
		if ptr, ok := out.(*kongrpc.MeshLinksStatsOutput); ok {
			ptr.IngressLabel = "Office Mac"
			ptr.Peers = []kongrpc.MeshPeerLinkStats{{
				ID:     "rec-mac",
				Label:  "Mac Studio",
				Online: true,
				Outbound: kongrpc.LinkDirectionStats{
					Connected: true, Transport: "lan", RemoteAddr: "192.168.1.40:7633", TxBytes: 2048, RxBytes: 4096,
				},
			}}
		}
		select {
		case doneCh <- struct{}{}:
		default:
		}
		return 1, nil
	}

	d := New(fh)
	d.OpenConnectionsMonitor("rec-mac")
	if !d.ConnMonitor.Open || d.ConnMonitor.FocusHostID != "rec-mac" || d.ConnMonitor.StopCh == nil {
		t.Fatalf("expected OpenConnectionsMonitor to initialize state")
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial mesh.links.stats fetch")
	}
	// Let inline apply complete.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !d.ConnMonitor.Loading && len(d.ConnMonitor.Snapshot.Peers) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(d.ConnMonitor.Snapshot.Peers) != 1 || calls.Load() == 0 {
		t.Fatalf("expected populated peer stats, peers=%d calls=%d", len(d.ConnMonitor.Snapshot.Peers), calls.Load())
	}

	d.CloseConnectionsMonitor()
	if d.ConnMonitor.Open || d.ConnMonitor.StopCh != nil {
		t.Fatalf("expected CloseConnectionsMonitor to stop polling and close state")
	}
}

func TestConnectionsMonitorHeaderKeepsRefreshButtonStable(t *testing.T) {
	fh := newFakeHost()
	fh.desktop = true
	fh.locale = "zh-Hans"
	d := New(fh)
	tx := locales.In("zh-Hans")
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Box(c).FillWidth().Background(p.Canvas).Children(func() {
			d.renderConnMonitorHeader(c, p, tx, true, func() {})
		})
	}, 800, 120)
	tt.Frame()
	idleRect, ok := tt.Find(tx.ConnMonitorRefresh())
	if !ok {
		t.Fatalf("idle refresh button missing")
	}
	tt.Move(idleRect.X+idleRect.W/2, idleRect.Y+idleRect.H/2)
	tt.Frame()
	hoverRect, ok := tt.Find(tx.ConnMonitorRefresh())
	if !ok {
		t.Fatalf("hovered refresh button missing")
	}
	hoverHash := refreshButtonPixelHash(tt, hoverRect)

	d.ConnMonitor.Loading = true
	tt.Frame()
	busyRect, ok := tt.Find(tx.ConnMonitorRefresh())
	if !ok {
		t.Fatalf("loading refresh button label changed; visible=%v", tt.Texts())
	}
	if idleRect.W != busyRect.W || hoverRect.W != busyRect.W {
		t.Fatalf("refresh button width jumped: idle=%v hover=%v loading=%v", idleRect, hoverRect, busyRect)
	}
	if busyHash := refreshButtonPixelHash(tt, busyRect); hoverHash != busyHash {
		t.Fatalf("refresh button flashed while polling under the pointer: hover=%x loading=%x", hoverHash, busyHash)
	}
}

func refreshButtonPixelHash(tt *ui.Tester, rect ui.Rect) uint64 {
	img := tt.Image()
	x0, y0 := max(0, int(rect.X)), max(0, int(rect.Y))
	x1, y1 := min(img.Bounds().Dx(), int(rect.X+rect.W)), min(img.Bounds().Dy(), int(rect.Y+rect.H))
	hash := fnv.New64a()
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			pixel := img.RGBAAt(x, y)
			_, _ = hash.Write([]byte{pixel.R, pixel.G, pixel.B, pixel.A})
		}
	}
	return hash.Sum64()
}

func TestConnectionsMonitorDialogRenderLightAndDark(t *testing.T) {
	now := time.Now()
	buildController := func(locale string) *Controller {
		fh := newFakeHost()
		fh.locale = locale
		fh.desktop = true
		fh.gatewayLabel = "Studio Host"
		fh.ingressLinkStats = &kongrpc.LinkDirectionStats{
			Connected:     true,
			Transport:     "p2p",
			PathKind:      "direct",
			RemoteAddr:    "203.0.113.30:4924",
			RelayNode:     "198.51.100.20",
			RTTMs:         12,
			TxBytes:       520 * 1024,
			RxBytes:       1840 * 1024,
			ConnectedAtMs: now.Add(-42 * time.Minute).UnixMilli(),
		}
		fh.mediaLinks = []MediaLinkInfo{{
			Key:           "rd-mac-studio",
			RecordID:      "rec-studio",
			HostID:        "host-studio",
			Label:         "Mac Studio M4",
			TransportKind: "p2p",
			PathKind:      "direct",
			RTTMs:         18,
			BitrateBps:    4_200_000,
			TxBytes:       128 * 1024,
			RxBytes:       48 * 1024 * 1024,
			Codec:         "h265",
			Width:         2560,
			Height:        1440,
			FPS:           60,
		}}

		d := New(fh)
		d.ConnMonitor.Open = true
		d.ConnMonitor.FocusHostID = "rec-linux"
		d.ConnMonitor.IngressLink = *fh.ingressLinkStats
		d.ConnMonitor.MediaLinks = fh.mediaLinks
		d.ConnMonitor.Snapshot = kongrpc.MeshLinksStatsOutput{
			SampledAtMs:  now.UnixMilli(),
			IngressLabel: "Gateway Mac",
			Peers: []kongrpc.MeshPeerLinkStats{
				{
					ID:     "rec-studio",
					HostID: "host-studio",
					Label:  "Mac Studio M4",
					Online: true,
					Outbound: kongrpc.LinkDirectionStats{
						Connected:     true,
						Transport:     "lan",
						PathKind:      "direct",
						RemoteAddr:    "192.168.1.40:7633",
						RTTMs:         4,
						TxBytes:       3_400_000,
						RxBytes:       8_900_000,
						ConnectedAtMs: now.Add(-134 * time.Minute).UnixMilli(),
					},
					Inbound: kongrpc.LinkDirectionStats{
						Connected:     true,
						Transport:     "tailscale",
						PathKind:      "relay",
						RelayNode:     "sfo",
						RTTMs:         64,
						TxBytes:       910_000,
						RxBytes:       1_240_000,
						ConnectedAtMs: now.Add(-130 * time.Minute).UnixMilli(),
					},
				},
				{
					ID:     "rec-linux",
					HostID: "host-linux",
					Label:  "Linux Build Box",
					Online: true,
					Outbound: kongrpc.LinkDirectionStats{
						Connected:           true,
						SharedBidirectional: true,
						Transport:           "p2p",
						PathKind:            "direct",
						RemoteAddr:          "203.0.113.67:50425",
						RelayNode:           "aps1-1.relay.n0.iroh.link",
						RTTMs:               26,
						CurrentMTU:          1452,
						SentPackets:         1000,
						LostPackets:         6,
						TxBytes:             1_200_000,
						RxBytes:             4_800_000,
						ConnectedAtMs:       now.Add(-55 * time.Minute).UnixMilli(),
					},
					Inbound: kongrpc.LinkDirectionStats{
						Connected:           true,
						SharedBidirectional: true,
						Transport:           "p2p",
						PathKind:            "direct",
						RemoteAddr:          "p2p://nodelinux8842",
						RTTMs:               26,
						TxBytes:             1_200_000,
						RxBytes:             4_800_000,
						ConnectedAtMs:       now.Add(-55 * time.Minute).UnixMilli(),
					},
				},
				{
					ID:     "rec-relay",
					HostID: "host-relay",
					Label:  "Cloud Relay Mac",
					Online: true,
					Outbound: kongrpc.LinkDirectionStats{
						Connected:     true,
						Transport:     "p2p",
						PathKind:      "relay",
						RelayNode:     "fra.iroh-relay.net",
						RTTMs:         178,
						TxBytes:       420_000,
						RxBytes:       980_000,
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

		rates := d.ensureConnRates()
		base := now.Add(-16 * time.Second)
		for step := 0; step <= 14; step++ {
			ts := base.Add(time.Duration(step) * time.Second)
			scale := uint64((step%5 + 1) * 48 * 1024)
			rates.Sample("ingress", uint64(step)*18*1024, uint64(step)*62*1024, ts)
			rates.Sample(peerDirRateKey("rec-studio", "out"), uint64(step)*120*1024, uint64(step)*290*1024, ts)
			rates.Sample(peerDirRateKey("rec-studio", "in"), uint64(step)*32*1024, uint64(step)*54*1024, ts)
			rates.Sample(peerTotalRateKey("rec-studio"), uint64(step)*160*1024, uint64(step)*640*1024+scale, ts)
			rates.Sample(peerDirRateKey("rec-linux", "bidi"), uint64(step)*74*1024, uint64(step)*210*1024, ts)
			rates.Sample(peerTotalRateKey("rec-linux"), uint64(step)*74*1024, uint64(step)*210*1024+scale/2, ts)
			rates.Sample(peerDirRateKey("rec-relay", "out"), uint64(step)*24*1024, uint64(step)*68*1024, ts)
			rates.Sample(peerTotalRateKey("rec-relay"), uint64(step)*24*1024, uint64(step)*68*1024, ts)
			rates.Sample(mediaRateKey(fh.mediaLinks[0]), uint64(step)*14*1024, uint64(step)*480*1024, ts)
			rates.Sample("__total__", uint64(step)*276*1024, uint64(step)*1460*1024, ts)
		}
		return d
	}

	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
		file   string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans", file: "connections-monitor-light.png"},
		{name: "dark-en", dark: true, locale: "en", file: "connections-monitor-dark.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := buildController(tc.locale)
			tx := locales.In(tc.locale)
			tt := ui.NewTesterWith(func(c *ui.Context) {
				p := kit.Colors(tc.dark)
				ui.Box(c).Fill().Background(p.Canvas).Children(func() {
					d.RenderConnectionsMonitorDialog(c, p)
				})
			}, 800, 860, ui.TesterOptions{Dark: tc.dark})
			tt.Frame()

			for _, want := range []string{
				tx.ConnMonitorTitle(),
				"Mac Studio M4",
				"203.0.113.30:4924",
				tx.ConnMonitorStandbyRelayFmt("198.51.100.20"),
				"203.0.113.67:50425",
				"MTU 1452",
				tx.ConnMonitorLossFmt("0.6"),
				tx.ConnMonitorStandbyRelayFmt("aps1-1.relay.n0.iroh.link"),
				tx.RemoteTransportLANDirect(),
				tx.RemoteTransportTailscaleDERPFmt("sfo"),
				tx.ConnMonitorDirBidirectional(),
				tx.RemoteTransportP2PRelay(),
				tx.ConnMonitorDirMedia(),
				"Offline Mini",
			} {
				if !tt.HasText(want) {
					t.Fatalf("%s missing expected text %q; visible=%v", tc.name, want, tt.Texts())
				}
			}

			if renderDir != "" {
				if err := os.MkdirAll(renderDir, 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", renderDir, err)
				}
				f, err := os.Create(filepath.Join(renderDir, tc.file))
				if err != nil {
					t.Fatalf("create png: %v", err)
				}
				if err := png.Encode(f, tt.Image()); err != nil {
					f.Close()
					t.Fatalf("encode png: %v", err)
				}
				_ = f.Close()
			}
		})
	}
}

func TestConnPeerTechItemsAndTargetSummary(t *testing.T) {
	tx := locales.In("zh-Hans")

	peer := kongrpc.MeshPeerLinkStats{
		Outbound: kongrpc.LinkDirectionStats{
			Connected:   true,
			Transport:   "p2p",
			PathKind:    "direct",
			RelayNode:   "aps1-1.relay.n0.iroh.link",
			CurrentMTU:  1452,
			SentPackets: 1000,
			LostPackets: 6,
		},
		Inbound: kongrpc.LinkDirectionStats{
			Connected:   true,
			Transport:   "tailscale",
			PathKind:    "direct",
			RelayNode:   "ap-east",
			CurrentMTU:  1452,
			SentPackets: 1000,
			LostPackets: 6,
		},
	}
	wantItems := []string{
		"MTU 1452",
		tx.ConnMonitorLossFmt("0.6"),
		tx.ConnMonitorStandbyRelayFmt("aps1-1.relay.n0.iroh.link"),
		tx.ConnMonitorStandbyDERPFmt("ap-east"),
	}
	gotItems := connPeerTechItems(tx, peer, false)
	if !slices.Equal(gotItems, wantItems) {
		t.Fatalf("connPeerTechItems mismatch:\ngot:  %v\nwant: %v", gotItems, wantItems)
	}

	sharedItems := connPeerTechItems(tx, peer, true)
	if !slices.Equal(sharedItems, wantItems[:3]) {
		t.Fatalf("shared connPeerTechItems mismatch:\ngot:  %v\nwant: %v", sharedItems, wantItems[:3])
	}

	rawID := "22780c374b03763352249af72593a716d68fcce77ec68b8b1122334455667788"
	if got := connDirectionTargetSummary(tx, kongrpc.LinkDirectionStats{Transport: "p2p", PathKind: "direct", RemoteAddr: rawID}); got != "22780c374b…667788" {
		t.Fatalf("expected compacted 64-hex EndpointID, got %q", got)
	}
	if got := connDirectionTargetSummary(tx, kongrpc.LinkDirectionStats{Transport: "p2p", PathKind: "direct", RemoteAddr: "203.0.113.67:50425"}); got != "203.0.113.67:50425" {
		t.Fatalf("expected UDP IP:Port intact, got %q", got)
	}
	if got := connDirectionTargetSummary(tx, kongrpc.LinkDirectionStats{Transport: "lan", PathKind: "direct", RemoteAddr: "https://192.168.199.169:8421"}); got != "https://192.168.199.169:8421" {
		t.Fatalf("expected LAN URL intact, got %q", got)
	}
}
