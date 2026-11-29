package main

import (
	"context"
	"fmt"
	"image/png"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestTrayMenuReflectsServerConnectionState(t *testing.T) {
	a := newApp()
	m := a.shell().TrayMenu()
	if item := m.ItemByID("tray-server-start"); item == nil || item.Click == nil {
		t.Fatal("missing tray-server-start item when disconnected")
	}

	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, PID: 4242, InstanceID: "abcdef123456"}
	m = a.shell().TrayMenu()
	if item := m.ItemByID("tray-server-stop"); item == nil || item.Click == nil {
		t.Fatal("missing tray-server-stop item when connected")
	}
	statusItem := m.ItemByID("tray-server-status")
	if statusItem == nil || statusItem.Label != "Kong Server" || statusItem.Subtitle != a.msg().TrayServerRunning() || len(statusItem.Submenu) == 0 {
		t.Fatalf("unexpected server status label: %+v", statusItem)
	}
}

func TestSettingsServerCardAndSidebarStatus(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.server.ConnLife.Adopted = true
	a.server.Status = kongproto.ServerStatus{
		Running:     true,
		PID:         9876,
		InstanceID:  "inst-1234567890",
		SocketPath:  "/tmp/kong-test.sock",
		ClientCount: 1,
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	if !tt.HasText("Running") {
		t.Fatal("missing running subtitle in Settings sidebar")
	}
	if !tt.HasText("Stop Server…") {
		t.Fatal("missing stop control in Server settings")
	}
	if err := tt.Click("Server Information"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Running Server") {
		t.Fatal("missing server version information")
	}
}

func TestAppPingSyncsWithInProcessServer(t *testing.T) {
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := daemonctl.ProbeStatus(ctx, cfg.SocketPath); err == nil && st.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	c1, boot1, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "app-1",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect 1: %v", err)
	}
	a := newApp()
	a.server.Cfg = cfg
	a.server.Client = c1
	a.server.Connected = true
	a.server.Status = boot1.ServerStatus

	a.gwMgr().DisconnectServerClient()

	c2, boot2, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "app-2",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect 2: %v", err)
	}
	defer c2.Close(ctx)
	if boot2.ServerStatus.InstanceID != boot1.ServerStatus.InstanceID {
		t.Fatalf("expected daemon instance_id %q after client reconnect, got %q", boot1.ServerStatus.InstanceID, boot2.ServerStatus.InstanceID)
	}

	cancel()
	<-done
}

func TestServerCommandsRequirePermissionAndAllowlistedAction(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	if err := a.gwMgr().ExecuteServerCommand(kongproto.ClientCommand{Action: "sidebar.toggle"}); err == nil {
		t.Fatal("command accepted without permission")
	}
	a.prefs.Server.RemoteControl = true
	for _, cmd := range []kongproto.ClientCommand{{Action: "shell.exec"}, {Action: "sidebar.toggle", Argument: "unexpected"}, {Action: "workspace.navigate", Argument: "invalid"}} {
		if err := a.gwMgr().ExecuteServerCommand(cmd); err == nil {
			t.Fatalf("unsupported command accepted: %+v", cmd)
		}
	}
	if err := a.gwMgr().ExecuteServerCommand(kongproto.ClientCommand{Action: "workspace.navigate", Argument: sectionAppearance}); err != nil {
		t.Fatal(err)
	}
	if a.section != sectionAppearance {
		t.Fatal("navigation was not applied")
	}
	if err := a.gwMgr().ExecuteServerCommand(kongproto.ClientCommand{Action: "sidebar.toggle"}); err != nil {
		t.Fatal(err)
	}
	if !a.collapsed {
		t.Fatal("sidebar action was not applied")
	}
}

func TestServerStatusRefreshPreservesUnsubmittedText(t *testing.T) {
	a := newApp()
	st := kongproto.ServerStatus{Settings: kongproto.ServerSettings{Hostname: "saved", ControlURL: "https://controlplane.tailscale.com"}}
	a.gwMgr().AcceptServerStatus(st)
	a.server.PrefsSync.Draft.Hostname = "editing"
	a.gwMgr().AcceptServerStatus(st)
	if a.server.PrefsSync.Draft.Hostname != "editing" {
		t.Fatal("periodic refresh discarded current edit")
	}
	st.Settings.Hostname = "changed-elsewhere"
	a.gwMgr().AcceptServerStatus(st)
	if a.server.PrefsSync.Draft.Hostname != "changed-elsewhere" {
		t.Fatal("external settings change was not reflected")
	}
}

func TestServerTaggedNodeDisablesAccountRestriction(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.server.PrefsSync.Draft.TailscaleEnabled = true
	a.server.PrefsSync.Draft.TailscaleMode = "tsnet"
	a.server.Status.Settings.TailscaleEnabled = true
	a.server.Status.Settings.TailscaleMode = "tsnet"
	a.server.Status.Network = kongproto.NetworkStatus{SignedIn: true, LoginName: "test@example.com", Tags: []string{"tag:server"}}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.subsystems.devices.RenderDevicesSettings(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 1500)
	if !tt.HasText("Signed in as test@example.com") {
		t.Fatal("missing actual signed-in identity")
	}
	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	control, ok := tt.AccessByRole(ui.RoleSwitch, "Limit access to your Tailscale account")
	if !ok || !control.Disabled {
		t.Fatal("tagged-node account restriction must be disabled")
	}
}

func TestServerSmallMTUWarningNamesInterfacesAndRecommendedMTU(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.server.Status.Network = kongproto.NetworkStatus{
		SmallMTUWarning:     true,
		SmallMTURequired:    1360,
		SmallMTURecommended: 1200,
		SmallMTUInterfaces:  []kongproto.SmallMTUInterface{{Name: "eth0", MTU: 1280}},
	}
	render := func() *testpreview.Tester {
		return testpreview.NewTester(t, func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() { a.subsystems.devices.RenderDevicesSettings(c, kit.Colors(false), ui.Hex("#eae6ef")) })
		}, 680, 1200)
	}
	tt := render()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, "server-small-mtu.png"))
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
	if !tt.HasText("eth0 (MTU 1280)") {
		t.Fatal("small MTU warning must name the offending interface and its MTU")
	}
	if !tt.HasText("1360 bytes") || !tt.HasText("TS_DEBUG_MTU=1200") {
		t.Fatal("small MTU warning must show the required size and suggested tunnel MTU")
	}
	a.prefs.Interface.Language = "zh-Hans"
	zh := render()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		zh.Frame()
		f, err := os.Create(filepath.Join(dir, "server-small-mtu-zh.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, zh.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if !zh.HasText("eth0 (MTU 1280)") || !zh.HasText("1360 字节") || !zh.HasText("TS_DEBUG_MTU=1200") {
		t.Fatal("small MTU warning must stay localized with the same details")
	}
}

func TestServerConfirmationCancelsOnReturnAndRunsOnlyExplicitAction(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	calls := 0
	show := func() {
		a.subsystems.devices.ConfirmModal.ConfirmOpen = true
		a.subsystems.devices.ConfirmModal.ConfirmTitle = "Stop Kong Server?"
		a.subsystems.devices.ConfirmModal.ConfirmDetail = "All clients disconnect."
		a.subsystems.devices.ConfirmModal.ConfirmLabel = "Stop Server"
		a.subsystems.devices.ConfirmModal.ConfirmAction = func() { calls++ }
	}
	show()
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill()
		a.subsystems.devices.RenderConfirmation(c, kit.Colors(false))
	}, 680, 560)
	tt.Key(0, ui.KeyEnter)
	if a.subsystems.devices.ConfirmModal.ConfirmOpen || calls != 0 {
		t.Fatal("Return must cancel without stopping server")
	}
	show()
	tt.Frame()
	if err := tt.Click("Stop Server"); err != nil {
		t.Fatal(err)
	}
	if a.subsystems.devices.ConfirmModal.ConfirmOpen || calls != 1 {
		t.Fatal("explicit action did not execute once")
	}
}

func TestServerAddressCopyShowsFeedback(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.server.Status.Network.Address = "https://kong.test.ts.net"
	a.settings.NavigateSubpage("network_advanced")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.subsystems.devices.RenderDevicesSettings(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 1500)
	if err := tt.Click("Copy"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != a.server.Status.Network.Address {
		t.Fatal("copy did not write actual remote address")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Copied"); !ok {
		t.Fatal("copy feedback missing")
	}
}

func TestServerTextFieldsCommitOnFocusLossAndKeepDirtyDraft(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	for _, field := range []struct {
		label, value string
	}{{"Preferred Hostname", "edited-host"}} {
		t.Run(field.label, func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.server.Connected = true
			a.settings.NavigateSubpage("network_advanced")
			st := kongproto.ServerStatus{Settings: kongproto.ServerSettings{TailscaleEnabled: true, TailscaleMode: "tsnet", Hostname: "saved-host", ControlURL: "https://controlplane.tailscale.com"}}
			a.gwMgr().AcceptServerStatus(st)
			tt := testpreview.NewTester(t, func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() { a.subsystems.devices.RenderDevicesSettings(c, kit.Colors(false), ui.Hex("#eae6ef")) })
			}, 680, 1700)
			focusServerTestField(t, tt, field.label)
			tt.Key(ui.Super, ui.KeyA)
			tt.Type(field.value)
			if a.server.PrefsSync.SettingsQueued {
				t.Fatal("typing submitted an operation before focus left")
			}
			updated := st
			updated.Settings.Hostname = "changed-elsewhere"
			a.gwMgr().AcceptServerStatus(updated)
			tt.Frame()
			actual := a.server.PrefsSync.Draft.Hostname
			if actual != field.value {
				t.Fatalf("status refresh overwrote field: want %q, got %q; dirty=%v", field.value, actual, a.server.PrefsSync.SettingsDirty)
			}
			tt.Key(0, ui.KeyTab)
			if !a.server.PrefsSync.SettingsQueued {
				t.Fatal("leaving edited field did not queue a commit")
			}
		})
	}
}

func TestServerFieldUnmountCommitsAndUnchangedBlurDoesNotSubmit(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.settings.NavigateSubpage("network_advanced")
	st := kongproto.ServerStatus{Settings: kongproto.ServerSettings{TailscaleEnabled: true, TailscaleMode: "tsnet", Hostname: "saved-host", ControlURL: "https://controlplane.tailscale.com"}}
	a.gwMgr().AcceptServerStatus(st)
	shown := true
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			if shown {
				a.subsystems.devices.RenderDevicesSettings(c, kit.Colors(false), ui.Hex("#eae6ef"))
			}
		})
	}, 680, 1500)
	focusServerTestField(t, tt, "Preferred Hostname")
	tt.Key(0, ui.KeyTab)
	if a.server.PrefsSync.SettingsQueued || a.server.PrefsSync.ClientQueued {
		t.Fatal("unchanged focus loss submitted settings")
	}
	focusServerTestField(t, tt, "Preferred Hostname")
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("leaving-server")
	shown = false
	tt.Frame()
	if !a.server.PrefsSync.SettingsQueued {
		t.Fatal("leaving Server page discarded an unsubmitted edit")
	}
}

func TestServerRepeatedCommitMatchesInFlightSnapshot(t *testing.T) {
	a := newApp()
	a.server.PrefsSync.Draft = kongproto.ServerSettings{Hostname: "in-flight"}
	snapshot := a.server.PrefsSync.Draft
	a.server.PrefsSync.SettingsInFlight = &snapshot
	a.gwMgr().ApplyServerSettings()
	a.gwMgr().ApplyServerSettings()
	if a.server.PrefsSync.SettingsQueued {
		t.Fatal("repeated blur queued an identical settings request")
	}
	desired := a.prefs.Server
	a.server.PrefsSync.ClientInFlight = &desired
	a.updateServerClientPreferences()
	a.updateServerClientPreferences()
	if a.server.PrefsSync.ClientQueued {
		t.Fatal("repeated blur queued an identical client request")
	}
	a.server.PrefsSync.Draft.Hostname = "newer-edit"
	a.gwMgr().ApplyServerSettings()
	if !a.server.PrefsSync.SettingsQueued {
		t.Fatal("newer edit was not queued behind in-flight request")
	}
}

func focusServerTestField(t *testing.T, tt *testpreview.Tester, label string) {
	t.Helper()
	field, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok {
		t.Fatal("missing field " + label)
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
}

func TestServerHostnameCommitsWhenWindowLosesFocus(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.settings.NavigateSubpage("network_advanced")
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{Settings: kongproto.ServerSettings{TailscaleEnabled: true, TailscaleMode: "tsnet", Hostname: "saved-host", ControlURL: "https://controlplane.tailscale.com"}})
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.subsystems.devices.RenderDevicesSettings(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 1500)
	focusServerTestField(t, tt, "Preferred Hostname")
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("window-blur")
	tt.SetFocused(false)
	if !a.server.PrefsSync.SettingsQueued {
		t.Fatal("window focus loss did not commit the edited hostname")
	}
}

func TestServerFieldWidthsAdaptToSettingsWindow(t *testing.T) {
	for _, width := range []int{760, 893} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.server.Connected = true
			a.settings.Navigate(settingsui.CategoryIndex("devices"))
			a.settings.NavigateSubpage("network_advanced")
			a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{Running: true, Version: kongproto.Version, APIRevision: kongproto.APIRevision, Settings: kongproto.ServerSettings{TailscaleEnabled: true, TailscaleMode: "tsnet", Hostname: "kong-test", ControlURL: "https://controlplane.tailscale.com"}})
			tt := testpreview.NewTester(t, a.settingsView, width, 2000)
			field, ok := tt.AccessByRole(ui.RoleTextField, "Preferred Hostname")
			if !ok {
				t.Fatal("missing field Preferred Hostname")
			}
			if field.Bounds.W < 160 || field.Bounds.X+field.Bounds.W > float32(width)-29 {
				t.Fatalf("Preferred Hostname overflows settings content: %+v", field.Bounds)
			}
			t.Logf("window=%d hostWidth=%v fieldHeight=%v rightEdge=%v", width, field.Bounds.W, field.Bounds.H, field.Bounds.X+field.Bounds.W)
		})
	}
}

func TestServerVersionPopoverCompactGeometryAndDismissal(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{Running: true, Version: "0.0.9-fixture", APIRevision: 2})
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	if err := tt.Click("Server Information"); err != nil {
		t.Fatal(err)
	}
	popup, ok := tt.AccessByRole(ui.RolePopup, "Server Information")
	if !ok {
		t.Fatal("missing version popover")
	}
	anchor, ok := tt.AccessByRole(ui.RoleButton, "Server Information")
	if !ok {
		t.Fatal("missing info anchor")
	}
	t.Logf("panel=%+v anchor=%+v", popup.Bounds, anchor.Bounds)
	if popup.Bounds.Y < 0 {
		t.Fatal("popover is clipped above window")
	}
	if popup.Bounds.W != 318 || popup.Bounds.H != 81 {
		t.Fatalf("popover bounds=%+v", popup.Bounds)
	}
	if delta := anchor.Bounds.Y - popup.Bounds.Y - popup.Bounds.H; delta < 7.5 || delta > 8.5 {
		t.Fatalf("popover is not 8 points above anchor: panel=%+v anchor=%+v", popup.Bounds, anchor.Bounds)
	}
	if delta := popup.Bounds.X + popup.Bounds.W/2 - anchor.Bounds.X - anchor.Bounds.W/2; delta < -.6 || delta > .6 {
		t.Fatal("popover is not centered over info anchor")
	}
	labels := []string{"Running Server", "After restart", "API revision"}
	var lastY float32
	for i, label := range labels {
		row, ok := tt.AccessByRole(ui.RoleText, label)
		if !ok {
			t.Fatal("missing " + label)
		}
		if row.Bounds.Y < popup.Bounds.Y || row.Bounds.Y+row.Bounds.H > popup.Bounds.Y+popup.Bounds.H {
			t.Fatal("popover row clipped")
		}
		if row.Bounds.W != 90 {
			t.Fatalf("%s label width=%v", label, row.Bounds.W)
		}
		if i > 0 {
			delta := row.Bounds.Y - lastY
			if delta < 22.5 || delta > 23.5 {
				t.Fatalf("row pitch=%v", delta)
			}
		}
		lastY = row.Bounds.Y
	}
	if !tt.HasText("0.0.9-fixture") || !tt.HasText(kongproto.Version) || !tt.HasText("2") {
		t.Fatal("actual server version values missing")
	}
	if tt.HasText("Kong Server keeps running when you close Kong.") {
		t.Fatal("unexpected footer")
	}
	tt.Key(0, ui.KeyEscape)
	if a.subsystems.devices.PairModal.InfoOpen {
		t.Fatal("Escape did not dismiss info popover")
	}
	if err := tt.Click("Server Information"); err != nil {
		t.Fatal(err)
	}
	if !a.subsystems.devices.PairModal.InfoOpen {
		t.Fatal("info button did not reopen popover")
	}
	if err := tt.Click("Server Information"); err != nil {
		t.Fatal(err)
	}
	if a.subsystems.devices.PairModal.InfoOpen {
		t.Fatal("info button did not toggle popover closed")
	}
}

func TestStoppedServerRejectsLateRunningStatus(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.ConnLife.StopRequested = true
	a.server.Connected = false
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{Running: true, PID: 1234, ClientCount: 1})
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	if a.server.Status.Running || !tt.HasText("Stopped") || !tt.HasText("Start Server") || tt.HasText("Disconnected") {
		t.Fatal("late status replaced the stopped server state")
	}
}

func TestServerErrorStaysInItsCard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Connected = true
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 1700)
	tt.Frame()
	tailscale, ok := tt.Find("Tailscale")
	if !ok {
		t.Fatalf("expected the Tailscale row, texts=%v", tt.Texts())
	}
	myDevices, ok := tt.Find("My Devices")
	if !ok {
		t.Fatalf("expected the My Devices heading, texts=%v", tt.Texts())
	}

	a.server.LastErr = "sign-in failed: network unreachable"
	a.server.LastErrScope = serverErrScopeTailscale
	tt.Frame()
	r, ok := tt.Find("sign-in failed: network unreachable")
	if !ok {
		t.Fatalf("expected the Tailscale failure to render, texts=%v", tt.Texts())
	}
	if r.Y <= tailscale.Y || r.Y >= myDevices.Y {
		t.Fatalf("expected the Tailscale error inside its card, errY=%.1f tailscaleY=%.1f myDevicesY=%.1f", r.Y, tailscale.Y, myDevices.Y)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "server-01-error-in-card.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
	if err := tt.Click(a.msg().NotifDismiss()); err != nil {
		t.Fatalf("expected a dismiss control for the server error: %v", err)
	}
	tt.Frame()
	if a.server.LastErr != "" || tt.HasText("sign-in failed: network unreachable") {
		t.Fatalf("expected dismiss to clear the server error, got %q", a.server.LastErr)
	}

	a.server.LastErr = "server start failed"
	a.server.LastErrScope = serverErrScopeServer
	tt.Frame()
	r, ok = tt.Find("server start failed")
	if !ok || r.Y >= tailscale.Y {
		t.Fatalf("expected the server error above the Tailscale heading, errY=%.1f tailscaleY=%.1f", r.Y, tailscale.Y)
	}
}

func TestTailscaleSignInSheetAndEnrollmentStates(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Connected = false
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.settings.NavigateSubpage("network_advanced")

	tt := testpreview.NewTester(t, a.settingsView, 893, 2100)
	if !tt.HasText("Waiting for Kong Server to start.") {
		t.Fatal("expected Remote Address disconnected status when server is stopped")
	}

	// Server running, signed out on default Tailscale control plane.
	a.server.Connected = true
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{
		Running: true,
		Settings: kongproto.ServerSettings{
			TailscaleEnabled: true,
			TailscaleMode:    "tsnet",
			Hostname:         "office-mac",
			Serve:            true,
			RestrictAccount:  true,
			ControlURL:       "https://controlplane.tailscale.com",
		},
	})
	tt.Frame()

	// Verify legacy AllowTailnetMembers toggle is gone and Control Server is read-only "Tailscale" on network_advanced subpage.
	if tt.HasText("Allow Other Tailnet Members") {
		t.Fatal("unexpected legacy control Allow Other Tailnet Members on Reference-aligned Server page")
	}
	if !tt.HasText("Sign in to Tailscale to start serving.") {
		t.Fatal("expected Remote Address signed-out status")
	}
	if !tt.HasText("Control Server") || !tt.HasText("Tailscale") || !tt.HasText("Choose a custom control server when signing in.") {
		t.Fatal("expected read-only Control Server row displaying Tailscale with signed-out subtitle")
	}

	// Return to Devices main page to verify Tailscale mode segmented control and open TailnetSignInSheet via "Sign In…".
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	for _, want := range []string{"Tailscale", "Auto", "Off"} {
		if !tt.HasText(want) {
			t.Fatalf("missing Tailscale Mode control text %q", want)
		}
	}
	if tt.HasText("Built-in") {
		t.Fatal("unexpected legacy Built-in segment in Tailscale Mode control")
	}

	// Open TailnetSignInSheet via "Sign In…" button and verify field validation.
	if err := tt.Click("Sign In…"); err != nil {
		t.Fatalf("click Sign In…: %v", err)
	}
	if !a.subsystems.devices.Tailscale.SignInOpen || !tt.HasText("Choose a hostname, optional tags, and a control server for this Mac.") {
		t.Fatal("expected TailnetSignInSheet to open")
	}
	a.subsystems.devices.Tailscale.SignInHostname = "-bad-host-"
	a.subsystems.devices.SubmitTailnetSignIn()
	if a.subsystems.devices.Tailscale.SignInErrKind != "hostname" {
		t.Fatalf("expected hostname validation error, got %q", a.subsystems.devices.Tailscale.SignInErrKind)
	}

	a.subsystems.devices.Tailscale.SignInHostname = "office-mac"
	a.subsystems.devices.Tailscale.SignInTags = "tag:bad_tag"
	a.subsystems.devices.SubmitTailnetSignIn()
	if a.subsystems.devices.Tailscale.SignInErrKind != "tags" {
		t.Fatalf("expected tags validation error, got %q", a.subsystems.devices.Tailscale.SignInErrKind)
	}

	// Test interactive multi-tag chip editing inside TailnetSignInSheet (auto tag: prefix, batch add, chip removal).
	a.subsystems.devices.Tailscale.SignInTags = ""
	a.subsystems.devices.Tailscale.SignInErrKind = ""
	a.subsystems.devices.Tailscale.SignInTagInput = "dev, gpu, tag:dev"
	tt.Frame()
	if err := tt.Click("Add"); err != nil {
		t.Fatalf("click Add in sign-in sheet: %v", err)
	}
	if a.subsystems.devices.Tailscale.SignInTags != "tag:dev,tag:gpu" || a.subsystems.devices.Tailscale.SignInTagInput != "" {
		t.Fatalf("expected sign-in chips tag:dev,tag:gpu with cleared input, got tags=%q input=%q", a.subsystems.devices.Tailscale.SignInTags, a.subsystems.devices.Tailscale.SignInTagInput)
	}
	if !tt.HasText("tag:dev") || !tt.HasText("tag:gpu") {
		t.Fatal("expected tag:dev and tag:gpu chips to render inside TailnetSignInSheet")
	}
	if err := tt.Click("Remove tag:gpu"); err != nil {
		t.Fatalf("click Remove tag:gpu chip: %v", err)
	}
	if a.subsystems.devices.Tailscale.SignInTags != "tag:dev" {
		t.Fatalf("expected removing chip to leave tag:dev, got %q", a.subsystems.devices.Tailscale.SignInTags)
	}

	a.subsystems.devices.Tailscale.SignInTags = "tag:dev"
	a.subsystems.devices.Tailscale.SignInControlURL = "ftp://invalid.example.com"
	a.subsystems.devices.SubmitTailnetSignIn()
	tt.Frame()
	if a.subsystems.devices.Tailscale.SignInErrKind != "control" || !tt.HasText("Use an http or https URL, like https://control.example.com.") {
		t.Fatalf("expected control server validation error banner, got %q", a.subsystems.devices.Tailscale.SignInErrKind)
	}

	// Expand "Use an auth key…" disclosure and then dismiss sheet via Cancel.
	if err := tt.Click("Use an auth key…"); err != nil {
		t.Fatalf("click Use an auth key…: %v", err)
	}
	if !a.subsystems.devices.Tailscale.SignInAuthKeyOpen || !tt.HasText("Optional pre-authentication key for unattended sign-in.") {
		t.Fatal("expected Auth Key disclosure to expand")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel on TailnetSignInSheet: %v", err)
	}
	if a.subsystems.devices.Tailscale.SignInOpen {
		t.Fatal("expected Cancel to close TailnetSignInSheet")
	}

	// Verify Ready to connect… enrollment state (Reopen + browserOpenFailed fallback + Cancel).
	var openedURLs []string
	a.subsystems.devices.Tailscale.OpenExternalURL = func(raw string) error {
		openedURLs = append(openedURLs, raw)
		return nil
	}
	a.subsystems.devices.Tailscale.PendingAuthURL = "https://hs.example.net/register/nodekey:abc"
	a.subsystems.devices.Tailscale.BrowserOpenFailed = true
	tt.Frame()
	if !tt.HasText("Ready to connect…") || !tt.HasText("Kong couldn’t open your browser. Use Reopen to try again.") {
		t.Fatal("expected Ready to connect… with browser-open fallback subtitle")
	}
	if err := tt.Click("Reopen"); err != nil {
		t.Fatalf("click Reopen: %v", err)
	}
	if len(openedURLs) != 1 || openedURLs[0] != "https://hs.example.net/register/nodekey:abc" || a.subsystems.devices.Tailscale.BrowserOpenFailed {
		t.Fatalf("expected Reopen to invoke OpenExternalURL and clear BrowserOpenFailed, got %+v", openedURLs)
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatalf("click Cancel during Ready to connect: %v", err)
	}
	if a.subsystems.devices.Tailscale.PendingAuthURL != "" {
		t.Fatal("expected Cancel to clear PendingAuthURL")
	}

	// Verify signed-in untagged state: single ACL switch updates both RestrictAccount and AllowTailnetMembers,
	// and Serve=false renders "Not serving over Tailscale."
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{
		Running: true,
		Settings: kongproto.ServerSettings{
			TailscaleEnabled:    true,
			TailscaleMode:       "tsnet",
			Hostname:            "office-mac",
			Serve:               false,
			RestrictAccount:     true,
			AllowTailnetMembers: false,
			ControlURL:          "https://hs.example.net",
		},
		Network: kongproto.NetworkStatus{
			SignedIn:  true,
			LoginName: "alice@example.com",
			DNSName:   "office-mac-1.ts.example.net",
		},
	})
	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	if !tt.HasText("Not serving over Tailscale.") {
		t.Fatal("expected Not serving over Tailscale. when Serve is disabled")
	}
	if !tt.HasText("https://hs.example.net") || !tt.HasText("Sign out and back in to change the control server.") {
		t.Fatal("expected custom Control Server URL to display read-only with signed-in subtitle")
	}
	if !tt.HasText("Tailscale assigned office-mac-1.ts.example.net for your address. The address may differ to keep it unique.") {
		t.Fatal("expected assigned-hostname notice when DNS label differs from preferred hostname")
	}

	aclSw, ok := tt.AccessByRole(ui.RoleSwitch, "Limit access to your Tailscale account")
	if !ok || aclSw.Disabled || !aclSw.Checked {
		t.Fatalf("expected enabled checked ACL switch for untagged node, got %+v (ok=%v)", aclSw, ok)
	}
	tt.ClickAt(aclSw.Bounds.X+aclSw.Bounds.W/2, aclSw.Bounds.Y+aclSw.Bounds.H/2)
	if a.server.PrefsSync.Draft.RestrictAccount || !a.server.PrefsSync.Draft.AllowTailnetMembers {
		t.Fatalf("toggling ACL switch off must set RestrictAccount=false and AllowTailnetMembers=true, got %+v", a.server.PrefsSync.Draft)
	}

	// Test multi-tag editing on the main Tailscale card (adding multiple chips, removing a chip, invalid hint, pending-sync notice).
	a.subsystems.devices.Tailscale.TagsInput = "dev, remote"
	tt.Frame()
	if err := tt.Click("Add"); err != nil {
		t.Fatalf("click Add on main card: %v", err)
	}
	if a.server.PrefsSync.Draft.AdvertiseTags != "tag:dev,tag:remote" || !tt.HasText("tag:dev") || !tt.HasText("tag:remote") {
		t.Fatalf("expected main card tags tag:dev,tag:remote, got %q", a.server.PrefsSync.Draft.AdvertiseTags)
	}
	if err := tt.Click("Remove tag:remote"); err != nil {
		t.Fatalf("click Remove tag:remote on main card: %v", err)
	}
	if a.server.PrefsSync.Draft.AdvertiseTags != "tag:dev" {
		t.Fatalf("expected removing tag:remote to leave tag:dev, got %q", a.server.PrefsSync.Draft.AdvertiseTags)
	}

	// Verify Simplified Chinese (zh-Hans) with Animation Style: Off and non-colliding Client Name label.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if tt.HasText("接入模式") || tt.HasText("允许同一 Tailnet 成员访问") {
		t.Fatal("zh-Hans view must not render legacy Tailscale mode dropdown or second ACL switch")
	}
	for _, wantZH := range []string{"通过 Tailscale 提供服务", "仅允许自己的 Tailscale 账户访问", "标签", "添加", "控制服务器", "如需更改控制服务器，请退出登录后重新登录。"} {
		if !tt.HasText(wantZH) {
			t.Fatalf("missing expected zh-Hans Reference-aligned label %q", wantZH)
		}
	}
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	if !tt.HasText("已登录 Tailscale") {
		t.Fatalf("missing expected zh-Hans Reference-aligned label %q on Devices main screen", "已登录 Tailscale")
	}
}

func TestServerPairingPopoverCentersCopyAndQR(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.server.Connected = true
	a.server.Status.Network.Address = "https://kong.test.ts.net"
	code, err := qrcode.New("kong://pair?b=test", qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	expiresAt := time.Now().Add(5 * time.Minute)
	a.subsystems.devices.PairModal.Pairing = kongproto.PairingInfo{Code: "kong://pair?b=test", PIN: "123456", ExpiresAt: expiresAt}
	a.subsystems.devices.PairModal.QR = ui.NewBitmap(code.Image(448))
	a.subsystems.devices.PairModal.PairOpen = true

	tt := testpreview.NewTester(t, a.settingsView, 893, 760)
	if _, ok := tt.AccessByRole(ui.RoleButton, "取消"); !ok {
		t.Fatal("missing pairing cancel button")
	}
	if _, ok := tt.AccessByRole(ui.RoleText, "配对新设备"); !ok {
		t.Fatalf("missing pairing modal title in %v", tt.Texts())
	}
	for _, want := range []string{"局域网 6 位配对码", "123 456", "复制配对码", "复制配对口令", "重新生成"} {
		if !tt.HasText(want) {
			t.Fatalf("missing pairing modal text %q in %v", want, tt.Texts())
		}
	}
	foundCountdown := false
	for _, txt := range tt.Texts() {
		if len(txt) > len("剩余有效时间 ") && txt[:len("剩余有效时间 ")] == "剩余有效时间 " {
			foundCountdown = true
			break
		}
	}
	if !foundCountdown {
		t.Fatalf("missing pairing countdown text in %v", tt.Texts())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "server-pair-popover.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}

	// Verify expired copy and regenerate CTA.
	a.subsystems.devices.PairModal.Pairing.ExpiresAt = time.Now().Add(-time.Second)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleText, "配对码已过期"); !ok {
		t.Fatalf("missing expired pairing text in %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "重新生成"); !ok {
		t.Fatal("missing regenerate button in expired state")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "取消"); !ok {
		t.Fatal("missing cancel button in expired state")
	}

	// Verify instant Device Paired confirmation closes cleanly on Done.
	a.subsystems.devices.PairModal.PairedConfirmClient = "iPhone"
	tt.Frame()
	if !tt.HasText("设备配对成功") {
		t.Fatalf("missing paired confirmation title in %v", tt.Texts())
	}
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("click Done on paired confirmation: %v", err)
	}
	if a.subsystems.devices.PairModal.PairOpen || a.subsystems.devices.PairModal.PairedConfirmClient != "" {
		t.Fatalf("expected Done to close pairing modal cleanly: open=%v client=%q", a.subsystems.devices.PairModal.PairOpen, a.subsystems.devices.PairModal.PairedConfirmClient)
	}
}
