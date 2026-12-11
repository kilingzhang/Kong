package devices

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

type pairedDevicesTestHost struct{ *fakeHost }

func (*pairedDevicesTestHost) TargetSupportsRemoteDesktop(string) bool { return true }
func (*pairedDevicesTestHost) CanOpenInLocalHostShell(string) bool     { return true }

func TestPairedDevicesShowsDeviceNames(t *testing.T) {
	h := &pairedDevicesTestHost{newFakeHost()}
	h.subpage = "paired_devices"
	h.ingressClients = []kongproto.PairedClientSummary{
		{
			ID:    "shared-pairing",
			Kind:  "icloud",
			Label: "iCloud Mesh",
			ConnectedDevices: []kongproto.PairedDeviceConnection{
				{ID: "device:one", Label: "Travel iPad", Platform: "ios"},
				{ID: "device:two", Label: "Work iPhone", Platform: "ios"},
			},
		},
		{ID: "paired-phone", Label: "Kong Mobile"},
		{ID: "tailnet-mac", Kind: "tailscale", Label: "Studio Mac", RemoteExec: true},
		{ID: "auto-pc", Label: "Office PC", AutoPaired: true},
		{ID: "paired-legacy-name", Kind: "paired", Label: "iCloud Mesh"},
	}
	d := New(h)
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Padding(24).Children(func() {
			d.RenderDevicesSettings(c, p, ui.Hex("#ffffff"))
		})
		d.RenderConfirmation(c, p)
	}, 840, 420)
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "paired-devices.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(file, tester.Image()); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}

	tx := h.Msg()
	for _, title := range []string{"Travel iPad", "Work iPhone", "Studio Mac", "Office PC", tx.DevicesPairedSourceICloud(), tx.DevicesPairedSourceAuto(), tx.DevicesPairedUnnamedMobile(), tx.DevicesPairedUnnamed(), tx.RemoteHostAllowView(), tx.RemoteHostAllowControl(), tx.DevicesPairedAllowExec()} {
		if _, ok := tester.Find(title); !ok {
			t.Fatalf("missing %q in device list: %v", title, tester.Texts())
		}
	}
	for _, title := range []string{"Kong Mobile", "iCloud Mesh", "Your iCloud devices", "Reset iCloud Connections"} {
		if tester.HasText(title) {
			t.Fatalf("unexpected %q in device list: %v", title, tester.Texts())
		}
	}
	if count := pairedDeviceCount(h.ingressClients); count != 6 {
		t.Fatalf("device count = %d, want 6", count)
	}
	if err := tester.Click(tx.ServerRevoke()); err != nil {
		t.Fatal(err)
	}
	if !d.ConfirmModal.ConfirmOpen || !tester.HasText(tx.ServerRevokeConfirmDetail(tx.DevicesPairedUnnamedMobile())) {
		t.Fatalf("missing manual device revoke confirmation: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)

	h.ingressClients = h.ingressClients[:1]
	h.ingressClients[0].ConnectedDevices = nil
	tester.Frame()
	if !tester.HasText(tx.DevicesPairedEmpty()) || tester.HasText("Travel iPad") || tester.HasText("Work iPhone") {
		t.Fatalf("empty list should reflect disconnected devices: %v", tester.Texts())
	}

	h.subpage = "network_advanced"
	tester.Frame()
	if !tester.HasText(tx.ServerDeviceLink()) || tester.HasText("Local Network (LAN)") {
		t.Fatalf("advanced network settings missing: %v", tester.Texts())
	}
	for _, title := range []string{"Automatic iCloud Connections", "Reset iCloud Connections", tx.RemoteHostAllowView(), tx.RemoteHostAllowControl()} {
		if _, ok := tester.Find(title); ok {
			t.Fatalf("unexpected shared iCloud control %q: %v", title, tester.Texts())
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "network-advanced.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(file, tester.Image()); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
