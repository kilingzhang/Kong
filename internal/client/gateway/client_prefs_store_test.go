package gateway

import (
	"os"
	"path/filepath"
	"testing"

	"kong/internal/client/prefs"
)

func TestDevicePreferencesRoundTripIsPrivateAndDeviceScoped(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))

	d := prefs.DefaultDevicePreferences()
	d.Interface.SidebarWidth = 301
	d.Interface.ShowOnLaunch = false
	d.Notifications.Position = 2
	d.Shortcuts.Recorded = map[string]string{"client.sidebar.toggle": "cmd+shift+k"}
	d.Updates.Channel = "beta"
	d.Terminal.ScrollSpeed = 2.5
	d.Developer.MetalHUD = true
	d.RemoteDesktop.MaxFPS = 120
	d.Composer.LastProjectID = "proj-1"
	if err := SaveDevicePreferences(d); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(ClientPreferencesPath())
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("client preferences must be 0600, got %o", perm)
	}
	if _, err := os.Stat(ClientPreferencesPath() + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temporary file left behind: %v", err)
	}

	got, ok := LoadDevicePreferences()
	if !ok {
		t.Fatal("expected saved device preferences to load")
	}
	if got.Interface.SidebarWidth != 301 || got.Interface.ShowOnLaunch ||
		got.Notifications.Position != 2 || got.Shortcuts.Recorded["client.sidebar.toggle"] != "cmd+shift+k" ||
		got.Updates.Channel != "beta" || got.Terminal.ScrollSpeed != 2.5 ||
		!got.Developer.MetalHUD || got.RemoteDesktop.MaxFPS != 120 || got.Composer.LastProjectID != "proj-1" {
		t.Fatalf("device preferences round trip mismatch: %+v", got)
	}
}

func TestDevicePreferencesLoadReportsMissingFile(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	if _, ok := LoadDevicePreferences(); ok {
		t.Fatal("missing client preferences must not report a loaded document")
	}
}

func TestDevicePreferencesLoadReportsCorruptFile(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	if err := os.MkdirAll(filepath.Dir(ClientPreferencesPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ClientPreferencesPath(), []byte(`{"interface":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadDevicePreferencesChecked(); ok || err == nil {
		t.Fatalf("corrupt client preferences must report an error: ok=%v err=%v", ok, err)
	}
}
