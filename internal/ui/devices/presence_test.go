package devices

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
		name string
		dark bool
	}{
		{name: "offline-strip-light.png", dark: false},
		{name: "offline-strip-dark.png", dark: true},
	}

	tx := locales.In("zh-Hans")
	for _, tc := range cases {
		p := kit.Colors(tc.dark)
		canvas := kit.PhonePageCanvas(tc.dark, p)

		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(canvas), s.Padding(16, 0), s.Gap(10)).Children(func() {
				d.RenderChatHostOfflineStrip(OfflineStripOpts{
					Palette:       p,
					Tx:            tx,
					CardBorder:    p.Border,
					TextSecondary: p.Muted,
					BlockID:       "b1",
					ServerID:      live.Just(localServerID),
					Width:       live.Just[float32](362),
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

		// The phone moves to another computer by itself; the strip
		// offers none (docs/specs/devices.md 3.10).
		if got := buttonNames(tt); !slices.Equal(got, []string{tx.ChatDevicePage()}) {
			t.Fatalf("%s: want Device Page as the only button, got %v", tc.name, got)
		}
		if tc.name == "offline-strip-light.png" {
			if err := tt.Click(tx.ChatDevicePage()); err != nil {
				t.Fatalf("click device page: %v", err)
			}
			if h.subpage != DevicePageSubpage(localServerID) {
				t.Fatalf("Device Page opened %q, want the computer's page", h.subpage)
			}
		}
	}
}

// A chat goes on where its agent is, but not without its files: the strip names
// the computer that has them.
func TestOfflineStripOfTheComputerWithTheFiles(t *testing.T) {
	h := newFakeHost()
	h.remoteConns = map[string]RemoteConnInfo{"pc": {}, "mac": {Connected: true}}
	d := New(h)
	tx := locales.In("en")
	tt := ui.NewTester(func() {
		d.RenderChatHostOfflineStrip(OfflineStripOpts{
			Palette: kit.Colors(false), Tx: tx, BlockID: "b1", ServerID: live.Just("mac"), FilesServerID: live.Just("pc"), Width: live.Just[float32](700),
		})
	}, 760, 160)
	tt.Frame()
	if want := tx.ChatFilesOfflineFmt(h.ServerLabel("pc")); !tt.HasText(want) {
		t.Fatalf("strip = %v, want %q", tt.Texts(), want)
	}
	if err := tt.Click(tx.ChatDevicePage()); err != nil || h.subpage != DevicePageSubpage("pc") {
		t.Fatalf("Device Page opened %q (%v)", h.subpage, err)
	}

	// A phone shows all of it, on more lines.
	text := tx.ChatFilesOfflineFmt(h.ServerLabel("pc"))
	oneLine, _ := tt.Find(text)
	h.desktop = false
	tt.Resize(390, 160)
	tt.Frame()
	if got, ok := tt.Find(text); !ok || got.H < 1.5*oneLine.H {
		t.Fatalf("the text is %v high on a phone and %v on a desktop, want more lines", got.H, oneLine.H)
	}
}

// The strip wakes a computer that can be woken, in place of its page.
func TestOfflineStripWakesTheComputer(t *testing.T) {
	h := newFakeHost()
	h.desktop = false
	h.remoteConns = map[string]RemoteConnInfo{"pc": {}}
	h.wakeable = map[string]bool{"pc": true}
	d := New(h)
	tx := locales.In("en")
	tt := ui.NewTester(func() {
		d.RenderChatHostOfflineStrip(OfflineStripOpts{Palette: kit.Colors(false), Tx: tx, BlockID: "b1", ServerID: live.Just("pc"), Width: live.Just[float32](362)})
	}, 390, 160)
	tt.Frame()
	if err := tt.Click(tx.DevicesWake()); err != nil || !slices.Equal(h.woken, []string{"pc"}) {
		t.Fatalf("Wake woke %v (%v), want pc", h.woken, err)
	}

	// Each knock on its door looks like a connection that begins. The strip
	// stays meanwhile.
	h.wakeState = gateway.WakeTrying
	for _, connecting := range []bool{false, true} {
		h.remoteConns["pc"] = RemoteConnInfo{Connecting: connecting}
		tt.Frame()
		if want := tx.ChatHostWakingBannerFmt(h.ServerLabel("pc")); !tt.HasText(want) || tt.HasText(tx.DevicesWake()) {
			t.Fatalf("connecting %v: strip = %v, want %q and no Wake", connecting, tt.Texts(), want)
		}
	}

	h.remoteConns["pc"], h.wakeState = RemoteConnInfo{}, gateway.WakeFailed
	tt.Frame()
	if want := tx.ChatHostWakeFailedBannerFmt(h.ServerLabel("pc")); !tt.HasText(want) || !tt.HasText(tx.DevicesWake()) {
		t.Fatalf("strip = %v, want %q and Wake", tt.Texts(), want)
	}
}

func TestStripOfAMessageThatWaitsForTheFiles(t *testing.T) {
	h := newFakeHost()
	h.remoteConns = map[string]RemoteConnInfo{"pc": {Connected: true}, "mac": {Connected: true}}
	d := New(h)
	tx := locales.In("en")
	wait := true
	tt := ui.NewTester(func() {
		live.View(func() {
			d.RenderChatHostOfflineStrip(OfflineStripOpts{
				Palette: kit.Colors(false), Tx: tx, BlockID: "b1", ServerID: live.Just("mac"), FilesServerID: live.Just("pc"), FilesWait: func() bool { return wait }, Width: live.Just[float32](700),
			})
		})
	}, 760, 160)
	tt.Frame()
	slow := tx.ChatFilesSlowFmt(h.ServerLabel("pc"))
	if !tt.HasText(slow) {
		t.Fatalf("strip = %v, want %q", tt.Texts(), slow)
	}

	// The message is in Kong's hands, so nobody has to send it again later.
	h.remoteConns["pc"] = RemoteConnInfo{}
	tt.Frame()
	if want := tx.ChatHostOfflineBannerFmt(h.ServerLabel("pc")); !tt.HasText(want) {
		t.Fatalf("strip = %v, want %q", tt.Texts(), want)
	}

	h.remoteConns["pc"] = RemoteConnInfo{Connected: true}
	wait = false
	tt.Frame()
	if tt.HasText(slow) {
		t.Fatalf("strip stays: %v", tt.Texts())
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
		ServerID:      live.Just(localServerID),
		Width:       live.Just[float32](362),
	}

	var visible bool
	tt := ui.NewTester(func() {
		visible = d.RenderChatHostOfflineStrip(opts)()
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
				"":                             tx.ChatHostOfflineBannerFmt("studio-mac"),
				kongproto.NodePresenceSleeping: tx.ChatHostSleepingBannerFmt("studio-mac"),
				kongproto.NodePresenceStopped:  tx.ChatHostStoppedBannerFmt("studio-mac"),
			} {
				h.remoteConns["studio"] = RemoteConnInfo{Record: h.remoteHosts[0], Presence: PresenceView{State: state, LastSeenMs: 1}}
				h.subpage = ""
				tt := ui.NewTester(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(16, 16)).Children(func() {
						d.RenderChatHostOfflineStrip(OfflineStripOpts{
							Palette: p, Tx: tx, CardBorder: p.Border, TextSecondary: p.Muted, BlockID: "b1", ServerID: live.Just("studio"), Width: live.Just[float32](720),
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

// buttonNames are the names of the buttons on screen.
func buttonNames(tt *ui.Tester) []string {
	var out []string
	for _, a := range tt.AccessAll() {
		if a.Role == ui.RoleButton {
			out = append(out, a.Name)
		}
	}
	return out
}
