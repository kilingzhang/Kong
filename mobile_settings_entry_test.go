//go:build !ios && !android

package main

import (
	"os"
	"strings"
	"testing"

	"kong/internal/kongproto"
	settingsui "kong/internal/ui/settings"

	"github.com/egoist/mygo/ui"
)

// TestPhoneReachesDevicesFromSettings checks the way to the user's computers
// on a phone: the gear opens the list of settings, Devices is in it, and
// Network and a device's page open as asked without changing what the gear
// opens next.
func TestPhoneReachesDevicesFromSettings(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{{
			ID:        "mac-studio",
			HostID:    "host:mac-studio",
			Label:     "Mac Studio",
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("5a", 32))},
		}},
	})
	tt.Frame()

	listShown := func() bool {
		_, ok := tt.AccessByRole(ui.RoleTabList, tx.SettingsCategoriesLabel())
		return ok
	}
	closeSettings := func() {
		a.settings.Window.InWindowOpen = false
		tt.Frame()
	}
	openSettings := func(when string) {
		t.Helper()
		clickAccessCenter(t, tt, ui.RoleButton, tx.SidebarOpenSettings())
		tt.Frame()
		if !a.settings.Window.InWindowOpen || !listShown() {
			t.Fatalf("%s: the gear did not open the list of settings: nav=%+v texts=%q", when, a.settings.Nav, tt.Texts())
		}
	}

	openSettings("first")
	if !tt.HasText(tx.CatDevices()) {
		t.Fatalf("the list of settings has no Devices; texts=%q", tt.Texts())
	}
	closeSettings()

	a.subsystems.devices.OpenNetworkPage()
	tt.Frame()
	if listShown() || a.settings.Nav.Subpage != "network" || !tt.HasText(tx.DevicesNetworkTitle()) {
		t.Fatalf("Network did not open: list=%v nav=%+v texts=%q", listShown(), a.settings.Nav, tt.Texts())
	}
	closeSettings()
	openSettings("after Network")
	closeSettings()

	a.subsystems.devices.OpenDevicePage("mac-studio")
	tt.Frame()
	if listShown() || !strings.HasSuffix(a.settings.Nav.Subpage, "mac-studio") {
		t.Fatalf("the device page did not open: list=%v nav=%+v", listShown(), a.settings.Nav)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-device-page", tt)
	closeSettings()
	openSettings("after a device page")
}

// TestPhoneOpensTheSettingsPageAskedFor checks the links that open one page
// of Settings: on a phone each lands on its page, not on the list.
func TestPhoneOpensTheSettingsPageAskedFor(t *testing.T) {
	a, _, tt, tx := newMobileHomeTestApp(t)
	tt.Frame()
	for _, link := range []struct {
		name     string
		open     func()
		category string
		subpage  string
	}{
		{"devices", a.showDevicesSettings, "devices", ""},
		{"category", func() { a.settingsCtrl().OpenSettingsCategory("agents") }, "agents", ""},
		{"diagnostics", (&shortcutsHost{a: a}).OpenDiagnosticsSettings, "advanced", ""},
		{"shortcuts", (&shortcutsHost{a: a}).OpenShortcutsSettings, "general", "shortcuts"},
		{"typography", (&sidebarHost{a: a}).OpenAppearanceTypographySettings, "appearance", "appearance_advanced"},
		{"updates", func() {
			(&shellHost{a: a}).NavigateToUpdateSettings()
			(&shellHost{a: a}).OpenSettingsOnPage()
		}, "general", "updates"},
		{"translation", func() { (&explorerHost{a: a}).OpenTranslationSettings("") }, "tools", "translation"},
		{"translation providers", func() {
			(&translationHost{a: a}).OpenDeviceSettingsSubpage("", "agents", "agent_ai_providers")
		}, "agents", "agent_ai_providers"},
		{"simulators", func() { (&simDeviceHost{a: a}).OpenMobileDevicesOn("") }, "tools", "mobile_devices"},
		{"scheduled tasks", (&sidebarHost{a: a}).OpenScheduledTasks, "scheduled_tasks", ""},
	} {
		link.open()
		tt.Frame()
		nav := a.settings.Nav
		if _, list := tt.AccessByRole(ui.RoleTabList, tx.SettingsCategoriesLabel()); list || !a.settings.Window.InWindowOpen ||
			nav.Selected != settingsui.CategoryIndex(link.category) || nav.Subpage != link.subpage {
			t.Errorf("%s opened the wrong page: list=%v nav=%+v", link.name, list, nav)
		}
		savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "phone-link-"+link.name, tt)
		a.settings.Window.InWindowOpen = false
		tt.Frame()
	}
}
