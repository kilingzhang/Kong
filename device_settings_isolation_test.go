package main

import (
	"context"
	"io"
	"log"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// seedDeviceSettings writes a daemon node_config into kong.db before startup so
// the test never depends on the default Tailscale auto-connect path (or the network).
func seedDeviceSettings(t *testing.T, dir string, settings kongproto.ServerSettings) {
	t.Helper()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	nc := kongproto.DefaultNodeConfig(settings)
	if err := db.PutConfigJSON("node_config", 1, "", time.Now().UnixMilli(), nc); err != nil {
		t.Fatal(err)
	}
}

func startDeviceSettingsServer(t *testing.T, dir string) (*kongrpc.Client, func()) {
	t.Helper()
	srv, err := kongd.NewServer(daemonctl.Config{StateDir: dir}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer(%s): %v", dir, err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()

	connectCtx, connectCancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer connectCancel()
	var cli *kongrpc.Client
	for i := 0; i < 60; i++ {
		c, _, cErr := kongrpc.Connect(connectCtx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
		if cErr == nil {
			cli = c
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		cancel()
		<-done
		t.Fatalf("could not connect to isolated server at %s", dir)
	}

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-done
			cli.Close(context.Background())
		})
	}
	t.Cleanup(stop)
	return cli, stop
}

// Two devices keep their own server settings. Saving on device A must not
// change device B, and each device's values survive a daemon restart.
func TestServerSettingsAreIndependentPerDevice(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "device-a")
	dirB := filepath.Join(root, "device-b")
	seedDeviceSettings(t, dirA, kongproto.ServerSettings{
		LANEnabled:       true,
		P2PEnabled:       true,
		TailscaleEnabled: false,
		TailscaleMode:    "off",
		Serve:            false,
		RestrictAccount:  true,
		Hostname:         "device-a",
		RelayURL:         "kong-relay://a@relay-a.example:8443",
		ControlURL:       "https://controlplane.tailscale.com",
	})
	seedDeviceSettings(t, dirB, kongproto.ServerSettings{
		LANEnabled:       false,
		P2PEnabled:       true,
		TailscaleEnabled: false,
		TailscaleMode:    "off",
		Serve:            false,
		RestrictAccount:  true,
		Hostname:         "device-b",
		ControlURL:       "https://controlplane.tailscale.com",
	})

	cliA, stopA := startDeviceSettingsServer(t, dirA)
	cliB, _ := startDeviceSettingsServer(t, dirB)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stA, err := cliA.GetStatus(ctx)
	if err != nil {
		t.Fatalf("device A status: %v", err)
	}
	stB, err := cliB.GetStatus(ctx)
	if err != nil {
		t.Fatalf("device B status: %v", err)
	}
	if stA.Settings.Hostname != "device-a" || stA.Settings.RelayURL != "kong-relay://a@relay-a.example:8443" || !stA.Settings.LANEnabled {
		t.Fatalf("device A did not load its own settings: %+v", stA.Settings)
	}
	if stB.Settings.Hostname != "device-b" || stB.Settings.RelayURL != "" || stB.Settings.LANEnabled {
		t.Fatalf("device B did not load its own settings: %+v", stB.Settings)
	}

	// Saving on device A must not touch device B.
	settingsA := stA.Settings
	settingsA.RelayURL = "kong-relay://a2@relay-a.example:8443"
	if _, err := cliA.UpdateSettings(ctx, settingsA); err != nil {
		t.Fatalf("device A UpdateSettings: %v", err)
	}
	reloadedB, err := cliB.GetStatus(ctx)
	if err != nil {
		t.Fatalf("device B reload: %v", err)
	}
	if reloadedB.Settings.Hostname != "device-b" || reloadedB.Settings.RelayURL != "" || reloadedB.Settings.LANEnabled {
		t.Fatalf("device A save changed device B: %+v", reloadedB.Settings)
	}

	// Restarting device A's daemon keeps A's new value and still leaves B alone.
	stopA()
	cliA, _ = startDeviceSettingsServer(t, dirA)
	restartedA, err := cliA.GetStatus(ctx)
	if err != nil {
		t.Fatalf("device A status after restart: %v", err)
	}
	if restartedA.Settings.Hostname != "device-a" || restartedA.Settings.RelayURL != "kong-relay://a2@relay-a.example:8443" {
		t.Fatalf("device A settings did not survive restart: %+v", restartedA.Settings)
	}
	afterRestartB, err := cliB.GetStatus(ctx)
	if err != nil {
		t.Fatalf("device B status after A restart: %v", err)
	}
	if afterRestartB.Settings.Hostname != "device-b" || afterRestartB.Settings.RelayURL != "" || afterRestartB.Settings.LANEnabled {
		t.Fatalf("device A restart changed device B: %+v", afterRestartB.Settings)
	}
}

// Independent mesh gateways maintain isolated MeshProfiles: saving or resetting
// one gateway leaves another unpeered gateway untouched, with zero client disk files.
func TestPreferencesAreIndependentPerDevice(t *testing.T) {
	root := t.TempDir()
	pathA := filepath.Join(root, "device-a", "preferences.json")
	pathB := filepath.Join(root, "device-b", "preferences.json")
	gwA := newFakeGateway("host:device-a")
	gwB := newFakeGateway("host:device-b")

	load := func(path string, gw *FakeGateway) *app {
		t.Helper()
		t.Setenv("KONG_PREFERENCES_PATH", path)
		a := newApp()
		if err := a.loadPreferences(); err != nil {
			t.Fatalf("loadPreferences(%s): %v", path, err)
		}
		a.setTestGateway(gw)
		return a
	}

	a := load(pathA, gwA)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Notifications.Position = 2
	a.preferencesChanged()

	b := load(pathB, gwB)
	b.prefs.Interface.Language = "en"
	b.prefs.Notifications.Position = 0
	b.preferencesChanged()

	reloadedA := load(pathA, gwA)
	if reloadedA.prefs.Interface.Language != "zh-Hans" || reloadedA.prefs.Notifications.Position != 2 {
		t.Fatalf("device A preferences changed by device B: %+v", reloadedA.prefs.Interface)
	}
	reloadedB := load(pathB, gwB)
	if reloadedB.prefs.Interface.Language != "en" || reloadedB.prefs.Notifications.Position != 0 {
		t.Fatalf("device B preferences changed by device A: %+v", reloadedB.prefs.Interface)
	}

	// Resetting device A restores its own defaults only.
	resetA := load(pathA, gwA)
	resetA.resetAllSettings(time.Now())
	resetA.preferencesChanged()

	afterResetA := load(pathA, gwA)
	if afterResetA.prefs.Interface.Language != "" {
		t.Fatalf("device A was not reset: %+v", afterResetA.prefs.Interface)
	}
	afterResetB := load(pathB, gwB)
	if afterResetB.prefs.Interface.Language != "en" || afterResetB.prefs.Notifications.Position != 0 {
		t.Fatalf("device B changed when device A reset: %+v", afterResetB.prefs.Interface)
	}
}
