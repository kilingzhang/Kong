package devices

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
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

		if !tt.HasText(tx.ChatHostOfflineBannerFmt("dev")) {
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
			if err := tt.Click(tx.ChatDevicePage()); err != nil {
				t.Fatalf("click device page: %v", err)
			}
			if len(h.switchGatewayIDs) != 1 || h.switchGatewayIDs[0] != "icloud:hostid:game" {
				t.Fatalf("switchGatewayIDs = %v, want [icloud:hostid:game]", h.switchGatewayIDs)
			}
			if h.subpage != DevicePageSubpage(localServerID) {
				t.Fatalf("Device Page opened %q, want the computer's page", h.subpage)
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

// On a computer, an existing chat on an offline device says above the
// message box that the message waits for it, and opens its Device Page.
func TestOfflineBannerNamesTheDeviceAndOpensItsPage(t *testing.T) {
	h := newFakeHost()
	h.remoteHosts = []kongproto.HostRecord{{ID: "studio", Label: "studio-mac"}}
	d := New(h)
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, dark := range []bool{false, true} {
			tx := locales.In(lang)
			p := kit.Colors(dark)
			for state, want := range map[kongproto.NodePresenceState]string{
				"":                              tx.ChatHostOfflineBannerFmt("studio-mac"),
				kongproto.NodePresenceSleeping: tx.ChatHostSleepingBannerFmt("studio-mac"),
				kongproto.NodePresenceStopped:  tx.ChatHostStoppedBannerFmt("studio-mac"),
			} {
				h.remoteConns["studio"] = RemoteConnInfo{Record: h.remoteHosts[0], Presence: PresenceView{State: state, LastSeenMs: 1}}
				h.subpage = ""
				tt := ui.NewTester(func(c *ui.Context) {
					ui.Column(c).Fill().Background(p.Canvas).Padding(16, 16).Children(func() {
						d.RenderChatHostOfflineStrip(c, OfflineStripOpts{
							Palette: p, Tx: tx, CardBorder: p.Border, TextSecondary: p.Muted, BlockID: "b1", ServerID: "studio", ColMaxW: 720,
						})
					})
				}, 760, 90)
				tt.SetDark(dark)
				tt.Frame()
				if !slices.Contains(tt.Texts(), want) {
					t.Fatalf("%s %q: texts=%v", lang, state, tt.Texts())
				}
				if err := tt.Click(tx.ChatDevicePage()); err != nil || h.subpage != DevicePageSubpage("studio") {
					t.Fatalf("Device Page: %v, opened %q", err, h.subpage)
				}
				if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" && state == "" {
					f, err := os.Create(filepath.Join(dir, fmt.Sprintf("offline-banner-desktop-%s-%v.png", lang, dark)))
					if err != nil {
						t.Fatal(err)
					}
					_ = png.Encode(f, tt.Image())
					_ = f.Close()
				}
			}
		}
	}
}
