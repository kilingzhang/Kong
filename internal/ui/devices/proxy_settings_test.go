package devices

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func snapshotDeviceProxyCard(t *testing.T, tt *ui.Tester, state string) {
	t.Helper()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(filepath.Join(dir, "devices-proxy-"+state+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeviceProxySettingsCardModesAndManualSave(t *testing.T) {
	host := newFakeHost()
	host.locale = "zh-Hans"
	host.localSnap.Status.Proxy = &kongproto.ProxyStatus{
		Mode:     kongproto.ProxyModeSystem,
		Active:   true,
		Source:   "system",
		ProxyURL: "http://127.0.0.1:7890",
	}
	// The proxy lives under Devices › Network.
	host.subpage = networkPage
	ctrl := New(host)
	tx := host.Tx()

	tt := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.ScrollView().Key("dev-proxy-test-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ctrl.showSettings(p, card)
		})
	}, 720, 1600)
	tt.Frame()

	if !tt.HasText(tx.ProxySettingsTitle()) || !tt.HasText(tx.ProxyStatusEnabled()) || !tt.HasText(tx.ProxyStatusUsingFmt("http://127.0.0.1:7890")) {
		t.Fatalf("missing system proxy card or active badge: %v", tt.Texts())
	}
	snapshotDeviceProxyCard(t, tt, "system-enabled")

	// Switch to No Proxy mode.
	btn, ok := tt.AccessByRole(ui.RolePopUpButton, tx.ProxySettingsTitle())
	if !ok {
		t.Fatalf("proxy mode select not found: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
	snapshotDeviceProxyCard(t, tt, "dropdown-open")
	optOff, ok := tt.AccessByRole(ui.RoleListItem, tx.ProxyModeOff())
	if !ok {
		t.Fatalf("proxy off option not found")
	}
	tt.ClickAt(ui.Point{X: optOff.Bounds.X + optOff.Bounds.W/2, Y: optOff.Bounds.Y + optOff.Bounds.H/2})
	if len(host.savedProxies) != 1 || host.savedProxies[0].Mode != kongproto.ProxyModeOff {
		t.Fatalf("expected off mode saved, got %+v", host.savedProxies)
	}

	// Switch to Manual mode and verify manual URL & Bypass fields appear.
	host.localSnap.Status.Proxy = &kongproto.ProxyStatus{Mode: kongproto.ProxyModeManual}
	nc, _ := host.NodeConfigFor(localServerID)
	nc.Proxy = kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeManual, URL: "http://127.0.0.1:8080"}
	host.nodeConfigs[localServerID] = nc
	tt.Frame()

	if !tt.HasText(tx.ProxyManualURLLabel()) || !tt.HasText(tx.ProxyManualNoProxyLabel()) {
		t.Fatalf("manual proxy fields not visible: %v", tt.Texts())
	}
	snapshotDeviceProxyCard(t, tt, "manual-mode")
}
