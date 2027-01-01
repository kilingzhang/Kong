package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// TestAnotherDevicesSettingsKeepThePath walks docs/specs/devices.md 3.9: a
// device page opens a category for that device under the path Devices ›
// {device} › {category}, and leaving the path returns to this device.
func TestAnotherDevicesSettingsKeepThePath(t *testing.T) {
	host := newFakeHost()
	host.desktop = true
	s := New(host)
	tx := locales.In("en")
	tt := ui.NewTester(s.RenderView, 900, 620)
	device := "title of " + devicePagePrefix + "studio"
	hasCrumbs := func(want ...string) {
		t.Helper()
		tt.Frame()
		for _, w := range want {
			if !slices.Contains(tt.Texts(), w) {
				t.Fatalf("header lacks %q: %q", w, tt.Texts())
			}
		}
	}

	s.Navigate(CategoryIndex("general"))
	s.OpenDeviceSettingsForHost("studio", "agents")
	if s.Nav.Selected != CategoryIndex("agents") || s.EffectiveSettingsTarget() != "studio" || s.Nav.ShowCategories {
		t.Fatalf("device page link opened %+v for %q", s.Nav, s.EffectiveSettingsTarget())
	}
	hasCrumbs(tx.CatDevices(), device, tx.CatAgents())
	if s.highlightedCategory() != CategoryIndex("devices") {
		t.Fatalf("sidebar highlights %d, want Devices", s.highlightedCategory())
	}

	// A page under the category stays on that device.
	s.NavigateSubpage("agent_codex")
	if s.EffectiveSettingsTarget() != "studio" {
		t.Fatalf("subpage left the device: %q", s.EffectiveSettingsTarget())
	}
	hasCrumbs(tx.CatDevices(), device, tx.CatAgents(), tx.CodexBinTitle())

	// The category's crumb keeps the device too. (The sidebar has a row
	// with the same label, so open the crumb itself.)
	crumbs := s.headerPath(tx, s.currentPage())
	if len(crumbs) != 3 || crumbs[2].key != "parent-agents" {
		t.Fatalf("crumbs = %+v", crumbs)
	}
	s.goTo(crumbs[2].to)
	if s.Nav.Subpage != "" || s.EffectiveSettingsTarget() != "studio" {
		t.Fatalf("category crumb opened %q for %q", s.Nav.Subpage, s.EffectiveSettingsTarget())
	}

	// Up from the category is the device's page, under this device's
	// Devices.
	s.navigateUp()
	if s.Nav.Selected != CategoryIndex("devices") || s.Nav.Subpage != devicePagePrefix+"studio" || s.Scope.TargetServerID != "" {
		t.Fatalf("up from the device's Agents went to %+v target %q", s.Nav, s.Scope.TargetServerID)
	}

	// Back returns to the device's Agents; the sidebar's Agents is this
	// device's.
	s.moveHistory(-1)
	if s.Nav.Selected != CategoryIndex("agents") || s.EffectiveSettingsTarget() != "studio" {
		t.Fatalf("back went to %+v for %q", s.Nav, s.EffectiveSettingsTarget())
	}
	s.Navigate(CategoryIndex("agents"))
	if s.Scope.TargetServerID != "" || s.Nav.Selected != CategoryIndex("agents") {
		t.Fatalf("sidebar Agents kept %q", s.Scope.TargetServerID)
	}
	hasCrumbs(tx.CatAgents())
	if slices.Contains(tt.Texts(), device) {
		t.Fatalf("this device's Agents names another device: %q", tt.Texts())
	}
	s.moveHistory(-1)
	if s.EffectiveSettingsTarget() != "studio" {
		t.Fatalf("back did not return to the device: %q", s.EffectiveSettingsTarget())
	}
	s.moveHistory(1)
	if s.Scope.TargetServerID != "" {
		t.Fatalf("forward kept the device: %q", s.Scope.TargetServerID)
	}

	// The device's crumb offers the devices and the current one's page.
	host.devices = []kit.DeviceSummary{
		{ServerID: kit.LocalServerID, Name: "Desk", Badge: "This Mac", Online: true},
		{ServerID: "studio", Name: "Studio", Status: "Online", Online: true},
		{ServerID: "travel", Name: "Travel", Status: "Offline"},
	}
	lines := func() (out []ui.AccessInfo) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleMenuItem || info.Role == ui.RoleMenuItemCheckBox {
				out = append(out, info)
			}
		}
		return out
	}
	offered := func() (names []string) {
		for _, line := range lines() {
			names = append(names, line.Name)
		}
		return names
	}
	choose := func(item string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(device); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if item == "" {
			return
		}
		i := slices.Index(offered(), item)
		if i < 0 {
			t.Fatalf("the menu does not offer %q: %q", item, offered())
		}
		at := lines()[i].Bounds
		tt.ClickAt(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
		tt.Frame()
	}
	s.OpenDeviceSettingsForHost("studio", "agents")
	s.NavigateSubpage("agent_codex")
	choose("")
	if want := []string{"Desk", "Studio", "Travel", tx.ChatDevicePage()}; !slices.Equal(offered(), want) {
		t.Fatalf("device menu = %q, want %q", offered(), want)
	}
	if !lines()[2].Disabled {
		t.Fatal("an offline device can be chosen")
	}
	tt.Key(0, ui.KeyEscape)

	// Switching keeps the page. This device keeps the path too, so the
	// step stays to switch back with, and Back returns to the last device.
	device = "title of " + devicePagePrefix + "studio"
	choose("Desk")
	if s.Nav.Subpage != "agent_codex" || s.EffectiveSettingsTarget() != kit.LocalServerID {
		t.Fatalf("switching to this device gave %+v for %q", s.Nav, s.EffectiveSettingsTarget())
	}
	device = "title of " + devicePagePrefix + kit.LocalServerID
	hasCrumbs(tx.CatDevices(), device, tx.CatAgents(), tx.CodexBinTitle())
	s.moveHistory(-1)
	if s.EffectiveSettingsTarget() != "studio" {
		t.Fatalf("back after switching went to %q", s.EffectiveSettingsTarget())
	}
	s.moveHistory(1)
	choose("Studio")
	if s.Nav.Subpage != "agent_codex" || s.EffectiveSettingsTarget() != "studio" {
		t.Fatalf("switching back gave %+v for %q", s.Nav, s.EffectiveSettingsTarget())
	}

	device = "title of " + devicePagePrefix + "studio"
	choose(tx.ChatDevicePage())
	if s.Nav.Subpage != devicePagePrefix+"studio" || s.Scope.TargetServerID != "" {
		t.Fatalf("device menu opened %+v target %q", s.Nav, s.Scope.TargetServerID)
	}

	// Settings opened again are this device's: a device's page gives way
	// to that device's page.
	s.OpenDeviceSettingsForHost("studio", "tools")
	s.LeaveDevicePath()
	if s.Nav.Selected != CategoryIndex("devices") || s.Nav.Subpage != devicePagePrefix+"studio" || s.Scope.TargetServerID != "" {
		t.Fatalf("reopening kept %+v target %q", s.Nav, s.Scope.TargetServerID)
	}
	s.Navigate(CategoryIndex("general"))
	s.LeaveDevicePath()
	if s.Nav.Selected != CategoryIndex("general") {
		t.Fatalf("reopening moved this device's page: %+v", s.Nav)
	}

	// This device's own page link has no path.
	s.OpenDeviceSettingsForHost(kit.LocalServerID, "tools")
	if s.Scope.TargetServerID != "" {
		t.Fatalf("this device's Tools target %q", s.Scope.TargetServerID)
	}
	hasCrumbs(tx.CatTools())
	if slices.Contains(tt.Texts(), tx.CatDevices()+" ") || s.highlightedCategory() != CategoryIndex("tools") {
		t.Fatalf("this device's Tools shows a device path")
	}
	s.OpenDeviceSettingsForHost("studio", "agents")
	s.NavigateSubpage("agent_codex")
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	saveDevicePathRender(t, tt, "settings-device-path")
}

// TestAnotherDevicesSettingsOnAPhone checks the stacked header: the back
// button names the device at the category, and the device's name stays
// under the title below it.
func TestAnotherDevicesSettingsOnAPhone(t *testing.T) {
	host := newFakeHost()
	host.motion = int(kit.MotionOff)
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	s := New(host)
	tx := locales.In("en")
	device := "title of " + devicePagePrefix + "studio"
	s.OpenInWindow()
	s.OpenDeviceSettingsForHost("studio", "agents")
	tt := ui.NewTester(func() { c := ui.Current(); s.RenderInWindow(kit.Colors(c.Theme().Dark)) }, 390, 844)
	tt.Frame()
	tt.Frame()
	if !slices.Contains(tt.Texts(), device) || !slices.Contains(tt.Texts(), tx.CatAgents()) {
		t.Fatalf("phone header lacks the device or the page: %q", tt.Texts())
	}
	if n := countText(tt.Texts(), device); n != 1 {
		t.Fatalf("phone header names the device %d times: %q", n, tt.Texts())
	}

	s.NavigateSubpage("agent_codex")
	tt.Frame()
	tt.Frame()
	if !slices.Contains(tt.Texts(), device) || !slices.Contains(tt.Texts(), tx.CodexBinTitle()) {
		t.Fatalf("phone subpage lacks the device: %q", tt.Texts())
	}
	saveDevicePathRender(t, tt, "settings-device-path-phone")

	// Back twice: the category, then the device's page.
	s.navigateUp()
	s.navigateUp()
	if s.Nav.Subpage != devicePagePrefix+"studio" || s.Nav.ShowCategories {
		t.Fatalf("phone back from the device's Agents went to %+v", s.Nav)
	}
}

func countText(texts []string, want string) int {
	n := 0
	for _, t := range texts {
		if t == want {
			n++
		}
	}
	return n
}

func saveDevicePathRender(t *testing.T, tt *ui.Tester, name string) {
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
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
