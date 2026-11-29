package main

import (
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestRemoteHostStatusDotShowsLatencyAndPings(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	a := newApp()
	a.prefs.Interface.Language = "en"
	host := kongproto.HostRecord{ID: "remote-mac", Label: "remote-mac", Endpoints: []string{"https://remote-mac.ts.test"}}
	a.gw.Hosts = []kongproto.HostRecord{host}
	a.gw.Nodes["remote-mac"] = &meshNodeState{ServerConnState: serverConnState{
		Record:         host,
		Connected:      true,
		Gen:            1,
		RttMs:          567,
		ActiveEndpoint: "https://remote-mac.ts.test",
		TransportKind:  "tailscale",
	}}

	view := func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column(c).FillWidth().Padding(20, 16).Children(func() {
			a.subsystems.devices.RenderRemoteHostsSettings(c, p, card)
		})
	}
	tt := testpreview.NewTester(t, view, 900, 480)
	tt.Frame()

	if !tt.HasText("567 ms") {
		t.Fatalf("expected latency text next to the status dot, got %v", tt.Texts())
	}
	if tt.HasText("Connected") {
		t.Fatalf("status dot should replace the Connected label, got %v", tt.Texts())
	}
	dot, ok := tt.AccessByRole(ui.RoleButton, "remote-mac · Ping and refresh latency")
	if !ok {
		t.Fatalf("missing ping dot button, got %v", tt.Texts())
	}
	if dot.Bounds.W < 16 || dot.Bounds.H < 16 {
		t.Fatalf("ping dot hit target too small: %+v", dot.Bounds)
	}
	if err := tt.Click("remote-mac · Ping and refresh latency"); err != nil {
		t.Fatalf("click ping dot: %v", err)
	}
	assertDotColor(t, tt, dot.Bounds, kit.Colors(false).Success)

	saveSnapshot(t, tt, "remote-hosts-status-dot")

	tt.SetDark(true)
	tt.Frame()
	darkDot, ok := tt.AccessByRole(ui.RoleButton, "remote-mac · Ping and refresh latency")
	if !ok {
		t.Fatalf("missing ping dot button in dark theme, got %v", tt.Texts())
	}
	assertDotColor(t, tt, darkDot.Bounds, kit.Colors(true).Success)
	saveSnapshot(t, tt, "remote-hosts-status-dot-dark")
	tt.SetDark(false)

	// A host that drops offline without auth failure turns the dot neutral muted
	// and suppresses the red error row beneath the host card.
	a.gw.Nodes["remote-mac"].Connected = false
	a.gw.Nodes["remote-mac"].LastErr = "connection refused"
	tt.Frame()
	if !tt.HasText("Offline") {
		t.Fatalf("expected Offline label for a disconnected host, got %v", tt.Texts())
	}
	if tt.HasText("connection refused") {
		t.Fatalf("expected non-auth offline host to hide red error row, got %v", tt.Texts())
	}
	offlineDot, ok := tt.AccessByRole(ui.RoleButton, "remote-mac · "+a.msg().RemoteRetry())
	if !ok {
		t.Fatalf("missing reconnect dot button, got %v", tt.Texts())
	}
	assertDotColor(t, tt, offlineDot.Bounds, kit.Colors(false).Muted)
	saveSnapshot(t, tt, "remote-hosts-status-dot-offline")

	// Auth failure turns the dot red and shows the error message.
	a.gw.Nodes["remote-mac"].AuthFailed = true
	a.gw.Nodes["remote-mac"].LastErr = "HTTP 401 unauthorized"
	tt.Frame()
	if !tt.HasText("HTTP 401 unauthorized") {
		t.Fatalf("expected auth error message visible under auth-failed host, got %v", tt.Texts())
	}
	assertDotColor(t, tt, offlineDot.Bounds, kit.Colors(false).Danger)
	saveSnapshot(t, tt, "remote-hosts-status-dot-auth-failed")
}

func assertDotColor(t *testing.T, tt *testpreview.Tester, bounds ui.Rect, want ui.Color) {
	t.Helper()
	got := tt.Image().RGBAAt(int(bounds.X+bounds.W/2), int(bounds.Y+bounds.H/2))
	if got != (color.RGBA{R: want.R, G: want.G, B: want.B, A: 255}) {
		t.Fatalf("status dot color = %+v, want %+v", got, want)
	}
}

func saveSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
