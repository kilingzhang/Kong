package devices

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestRenderChatHostOfflineStripCompactStatesAndClicks(t *testing.T) {
	h := newFakeHost()
	h.desktop = false
	h.hasIngress = true
	h.gatewayLabel = "dev"
	h.localSnap = LocalServerSnapshot{}
	d := New(h)

	renderDir := os.Getenv("KONG_RENDER_DIR")
	cases := []struct {
		name   string
		dark   bool
		hasAlt bool
	}{
		{name: "offline-strip-light-two-actions.png", dark: false, hasAlt: true},
		{name: "offline-strip-light-one-action.png", dark: false, hasAlt: false},
		{name: "offline-strip-dark-two-actions.png", dark: true, hasAlt: true},
	}

	tx := locales.In("zh-Hans")
	for _, tc := range cases {
		if tc.hasAlt {
			h.altGateway = &gateway.BootstrapGateway{ID: "icloud:hostid:game", Label: "game"}
		} else {
			h.altGateway = nil
		}
		p := kit.Colors(tc.dark)
		canvas := kit.PhonePageCanvas(tc.dark, p)

		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(canvas).Padding(16, 0).Gap(10).Children(func() {
				d.RenderChatHostOfflineStrip(c, OfflineStripOpts{
					Palette:       p,
					Tx:            tx,
					CardBorder:    p.Border,
					TextSecondary: p.Muted,
					BlockID:       "b1",
					ServerID:      localServerID,
					SidePad:       14,
					ColMaxW:       362,
				})
			})
		}, 390, 160)
		tt.SetDark(tc.dark)
		tt.Frame()

		if !tt.HasText("dev 已离线") {
			t.Fatalf("%s: expected offline title, got %v", tc.name, tt.Texts())
		}

		if renderDir != "" {
			if err := os.MkdirAll(renderDir, 0o755); err != nil {
				t.Fatalf("mkdir render dir: %v", err)
			}
			outPath := filepath.Join(renderDir, tc.name)
			f, err := os.Create(outPath)
			if err != nil {
				t.Fatalf("create png: %v", err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				_ = f.Close()
				t.Fatalf("encode png: %v", err)
			}
			_ = f.Close()
		}

		if tc.name == "offline-strip-light-two-actions.png" {
			if err := tt.Click("切换到 game"); err != nil {
				t.Fatalf("click switch: %v", err)
			}
			if err := tt.Click("检查在线"); err != nil {
				t.Fatalf("click check: %v", err)
			}
			if len(h.switchGatewayIDs) != 1 || h.switchGatewayIDs[0] != "icloud:hostid:game" {
				t.Fatalf("switchGatewayIDs = %v, want [icloud:hostid:game]", h.switchGatewayIDs)
			}
			if h.mobileRetryCount != 1 {
				t.Fatalf("mobileRetryCount = %d, want 1", h.mobileRetryCount)
			}
		}
	}
}

func TestRenderChatHostOfflineStripDefersConnectingToComposerBanner(t *testing.T) {
	h := newFakeHost()
	h.desktop = false
	h.hasIngress = true
	h.gatewayLabel = "dev"
	h.localSnap = LocalServerSnapshot{Ops: LocalServerOpsFlags{Connecting: true}}
	d := New(h)

	opts := OfflineStripOpts{
		Palette:       kit.Colors(false),
		Tx:            locales.In("zh-Hans"),
		CardBorder:    kit.Colors(false).Border,
		TextSecondary: kit.Colors(false).Muted,
		BlockID:       "b1",
		ServerID:      localServerID,
		SidePad:       14,
		ColMaxW:       362,
	}

	var visible bool
	tt := ui.NewTester(func(c *ui.Context) {
		visible = d.RenderChatHostOfflineStrip(c, opts)
	}, 390, 160)
	tt.Frame()

	if visible {
		t.Fatal("connecting state must not render the host strip")
	}
	if tt.HasText("正在连接") {
		t.Fatalf("host strip repeated the composer connecting state: %v", tt.Texts())
	}
}
