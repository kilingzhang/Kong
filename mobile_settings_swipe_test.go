//go:build !ios && !android

package main

import (
	"os"
	"testing"
	"time"

	settingsui "kong/internal/ui/settings"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

// settingsFinger is a phone with Settings open and motion on, driven by a
// finger.
type settingsFinger struct {
	t  *testing.T
	a  *app
	tt *ui.Tester
	tx locales.Messages
}

func newSettingsFinger(t *testing.T, height int) *settingsFinger {
	t.Helper()
	a, _, _, tx := newMobileHomeTestApp(t)
	a.motion = 0
	a.prefs.Interface.Motion = 0
	tt := ui.NewTesterWith(a.view, 390, height, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	tt.SetInsets(59, 0, 34, 0)
	f := &settingsFinger{t: t, a: a, tt: tt, tx: tx}
	f.frames(2)
	return f
}

func (f *settingsFinger) frames(n int) {
	for range n {
		f.tt.Advance(16 * time.Millisecond)
		f.tt.Frame()
	}
}

func (f *settingsFinger) open(category, subpage string) {
	f.t.Helper()
	s := f.a.settingsCtrl()
	s.Navigate(settingsui.CategoryIndex(category))
	s.NavigateSubpage(subpage)
	s.OpenOnPage()
	f.frames(28)
	f.at("after opening", category, subpage)
}

func (f *settingsFinger) at(when, category, subpage string) {
	f.t.Helper()
	nav := &f.a.settings.Nav
	got := settingsui.Categories[nav.Selected].ID
	if !f.a.settings.Window.InWindowOpen || nav.ShowCategories || got != category || nav.Subpage != subpage {
		f.t.Fatalf("%s: want %s/%s, got %s/%s list=%v open=%v", when, category, subpage,
			got, nav.Subpage, nav.ShowCategories, f.a.settings.Window.InWindowOpen)
	}
}

// drag moves a finger from x, y by dx, dy and holds it there.
func (f *settingsFinger) drag(x, y, dx, dy float32) {
	f.tt.FingerDown(x, y)
	f.frames(3)
	const steps = 10
	for i := 1; i <= steps; i++ {
		f.tt.Advance(16 * time.Millisecond)
		f.tt.FingerMove(x+dx*float32(i)/steps, y+dy*float32(i)/steps)
		f.tt.Frame()
	}
}

func (f *settingsFinger) swipe(x, y, dx, dy float32) {
	f.drag(x, y, dx, dy)
	f.tt.FingerUp(x+dx, y+dy)
	f.frames(28)
}

// TestPhoneSettingsSwipeGoesBackFromEveryPage swipes to the right on every
// page of Settings, from the edge, from the middle and from the header: each
// goes where the page's Back button goes.
func TestPhoneSettingsSwipeGoesBackFromEveryPage(t *testing.T) {
	f := newSettingsFinger(t, 844)
	pages := []struct{ category, subpage, parent string }{
		{"general", "", "list"}, {"general", "shortcuts", ""}, {"general", "notifications", ""},
		{"general", "working", "notifications"}, {"general", "permissions", ""}, {"general", "updates", ""},
		{"general", "default_opener", ""}, {"general", "general_advanced", ""},
		{"appearance", "", "list"}, {"appearance", "appearance_advanced", ""},
		{"bots", "", "list"}, {"agents", "", "list"}, {"agents", "agent_codex", ""}, {"agents", "agent_ai_providers", ""},
		{"agents", "agent_profiles", ""}, {"sessions", "", "list"}, {"sessions", "archive", ""},
		{"sessions", "worktrees", ""}, {"sessions", "import_history", ""}, {"sessions", "sessions_advanced", ""},
		{"scheduled_tasks", "", "list"}, {"tools", "", "list"}, {"tools", "translation", ""},
		{"tools", "mobile_devices", ""}, {"tools", "terminal", ""}, {"devices", "", "list"}, {"devices", "network", ""},
		{"devices", "device:local", ""}, {"devices", "device:local/sharing", "device:local"},
		{"advanced", "", "list"}, {"advanced", "system_advanced", ""},
	}
	for n, page := range pages {
		for i, from := range []struct {
			name     string
			x, y, dx float32
		}{{"middle", 130, 620, 230}, {"header", 150, 80, 230}, {"edge", 6, 420, 240}, {"flick", 60, 300, 120}} {
			// Every page from the middle, one of each category from its
			// header, and one page from the rest.
			if i == 1 && page.parent != "list" || i > 1 && n > 0 {
				continue
			}
			f.open(page.category, page.subpage)
			f.swipe(from.x, from.y, from.dx, 8)
			when := page.category + "/" + page.subpage + " from the " + from.name
			if page.parent != "list" {
				f.at(when, page.category, page.parent)
			} else if !f.a.settings.Window.InWindowOpen || !f.a.settings.Nav.ShowCategories {
				t.Errorf("%s: did not go back to the list: %+v", when, f.a.settings.Nav)
			}
			if off := *(&settingsHost{a: f.a}).BackOffset(); off != (ui.Point{}) {
				t.Errorf("%s: left at %v", when, off)
			}
		}
	}

	// The list itself goes back to where Settings was opened.
	f.open("general", "")
	f.swipe(150, 500, 230, 6)
	if !f.a.settings.Window.InWindowOpen || !f.a.settings.Nav.ShowCategories {
		t.Fatalf("not on the list: %+v", f.a.settings.Nav)
	}
	f.swipe(150, 500, 230, 6)
	if f.a.settings.Window.InWindowOpen {
		t.Error("a swipe on the list did not close Settings")
	}
}

// TestPhoneSettingsSwipeLeavesOtherDragsAlone checks what a finger does on a
// Settings page besides going back.
func TestPhoneSettingsSwipeLeavesOtherDragsAlone(t *testing.T) {
	f := newSettingsFinger(t, 844)
	dir := os.Getenv("KONG_RENDER_DIR")

	slider := func(category, subpage, label string, value *float64) {
		t.Helper()
		f.open(category, subpage)
		f.a.settings.PageScroll().Y = 0
		f.frames(2)
		at, ok := f.tt.AccessByRole(ui.RoleSlider, label)
		if !ok {
			t.Fatalf("no slider %q on %s/%s", label, category, subpage)
		}
		if over := at.Bounds.Y - 500; over > 0 {
			f.a.settings.PageScroll().Y = over
			f.frames(2)
			at, _ = f.tt.AccessByRole(ui.RoleSlider, label)
		}
		b := at.Bounds
		f.drag(b.X+10, b.Y+b.H/2, b.W-20, 2)
		if off := *(&settingsHost{a: f.a}).BackOffset(); off.X != 0 {
			t.Errorf("dragging %s moved the page by %v", label, off.X)
		}
		f.tt.FingerUp(b.X+b.W-10, b.Y+b.H/2+2)
		f.frames(28)
		f.at("after dragging "+label+" right", category, subpage)
		right := *value
		at, _ = f.tt.AccessByRole(ui.RoleSlider, label)
		b = at.Bounds
		f.swipe(b.X+b.W-10, b.Y+b.H/2, -(b.W - 20), 2)
		// The interface's size moves its own slider away from the finger.
		if value != &f.a.prefs.Interface.UIScale && *value >= right {
			t.Errorf("%s: dragged right %v, then left %v", label, right, *value)
		}
	}
	prefs := &f.a.prefs
	prefs.Notifications.Sounds = true
	slider("appearance", "", f.tx.InterfaceTextSize(), &prefs.Interface.FontSize)
	slider("appearance", "appearance_advanced", f.tx.InterfaceContentWidth(), &prefs.Interface.ContentMaxWidth)
	slider("appearance", "appearance_advanced", f.tx.InterfaceScale(), &prefs.Interface.UIScale)
	prefs.Interface.UIScale = 100
	f.frames(3)
	slider("general", "notifications", f.tx.NotifSoundVolume(), &prefs.Notifications.Volume)

	// Scrolling a long page, a little sideways, stays on it.
	f.open("general", "shortcuts")
	f.swipe(150, 640, 40, -260)
	f.at("after scrolling", "general", "shortcuts")
	place := f.a.settings.PageScroll().Y
	if place < 100 {
		t.Errorf("the page did not scroll: %v", place)
	}
	// A swipe given up stays, and leaves the page where it was.
	f.drag(150, 500, 60, 2)
	f.frames(10)
	f.tt.FingerUp(210, 502)
	f.frames(28)
	f.at("after giving up", "general", "shortcuts")
	if got := f.a.settings.PageScroll().Y; got != place {
		t.Errorf("a swipe given up scrolled the page from %v to %v", place, got)
	}

	// While typing, only the edge goes back.
	f.tt.SetInsets(59, 0, 336, 0)
	f.frames(3)
	f.swipe(150, 300, 220, 2)
	f.at("while typing, from the middle", "general", "shortcuts")
	f.swipe(8, 300, 240, 2)
	f.at("while typing, from the edge", "general", "")
	f.tt.SetInsets(59, 0, 34, 0)
	f.frames(3)

	// What lies over a page keeps the page from going back.
	f.open("general", "")
	clickAccessCenter(t, f.tt, ui.RolePopUpButton, f.tx.LanguageLabel())
	f.frames(28)
	savePhoneSnapshotPNG(t, dir, "settings-swipe-sheet", f.tt)
	f.swipe(120, 700, 230, 4)
	f.at("after swiping on an open choice", "general", "")
	f.tt.ClickAt(195, 90)
	f.frames(28)
	f.open("advanced", "")
	f.a.settings.ResetConfirm.Open = true
	f.frames(28)
	savePhoneSnapshotPNG(t, dir, "settings-swipe-dialog", f.tt)
	f.swipe(120, 700, 230, 4)
	f.at("after swiping on a question", "advanced", "")
	f.a.settings.ResetConfirm.Open = false
	f.frames(28)

	// The page before shows beneath, and is there when the finger lets go.
	for _, page := range [][2]string{{"appearance", "appearance_advanced"}, {"devices", "device:local"}, {"general", ""}} {
		f.open(page[0], page[1])
		f.drag(120, 420, 170, 4)
		savePhoneSnapshotPNG(t, dir, "settings-swipe-"+page[0]+"-"+page[1], f.tt)
		f.tt.FingerUp(290, 424)
		f.frames(28)
		savePhoneSnapshotPNG(t, dir, "settings-swiped-"+page[0]+"-"+page[1], f.tt)
	}
}

// TestSettingsPagesKeepTheirPlace checks that a page opens at its top and
// that going back shows the page before as it was left.
func TestSettingsPagesKeepTheirPlace(t *testing.T) {
	f := newSettingsFinger(t, 560)
	s := f.a.settingsCtrl()
	f.open("sessions", "")
	s.PageScroll().Y = 90
	f.frames(2)
	left := s.PageScroll().Y
	if left <= 0 {
		t.Fatalf("the Sessions page does not scroll: %+v", s.PageScroll())
	}
	s.NavigateSubpage("archive")
	f.frames(28)
	if y := s.PageScroll().Y; y != 0 {
		t.Errorf("a page opened at %v, not at its top", y)
	}
	f.swipe(150, 420, 220, 2)
	f.at("after swiping back", "sessions", "")
	if y := s.PageScroll().Y; y != left {
		t.Errorf("went back to %v, left at %v", y, left)
	}
}
