package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
)

// iOS may start Kong before the phone's first unlock since a restart, when
// its saved files cannot be read.
func TestStartWaitsForThePhonesFirstUnlock(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	saved := prefs.DevicePreferencesFrom(prefs.Default())
	saved.Interface.SidebarWidth = 311
	saved.LegacyMeshAdopted = true
	if err := gateway.SaveDevicePreferences(saved); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.persistSettings = true
	a.setSettingsError(errLoadPreferences, errors.New("operation not permitted"))
	before, err := os.ReadFile(gateway.ClientPreferencesPath())
	if err != nil {
		t.Fatal(err)
	}
	locked, starts, removed := true, 0, 0
	var active func()
	a.whenClientDataReadable(
		func() bool { return locked },
		func(fn func()) func() { active = fn; return func() { removed++ } },
		func() { starts++ },
	)
	a.prefs.Interface.SidebarWidth = 222
	a.persistDevicePreferences()
	active()
	if starts != 0 || a.persistSettings {
		t.Fatalf("nothing may start or be saved while locked: starts=%d saves=%v", starts, a.persistSettings)
	}
	if after, _ := os.ReadFile(gateway.ClientPreferencesPath()); string(after) != string(before) {
		t.Fatal("the settings saved before the restart were overwritten")
	}

	locked = false
	active()
	active()
	if starts != 1 || removed != 1 {
		t.Fatalf("the first opening after the unlock starts everything once: starts=%d removed=%d", starts, removed)
	}
	if a.prefs.Interface.SidebarWidth != 311 || !a.persistSettings || a.settingsErr != nil {
		t.Fatalf("the saved settings must be back: width=%v saves=%v err=%v", a.prefs.Interface.SidebarWidth, a.persistSettings, a.settingsErr)
	}
}

func TestStartIsImmediateWhenUnlocked(t *testing.T) {
	a := newApp()
	starts := 0
	a.whenClientDataReadable(func() bool { return false }, func(func()) func() {
		t.Fatal("must not wait")
		return nil
	}, func() { starts++ })
	if starts != 1 {
		t.Fatalf("starts=%d", starts)
	}
}
