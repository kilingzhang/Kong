//go:build !ios && !android

package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// TestSideColumnFolds folds the column of sides away and brings it back, on a
// side with a list, with the list folded too, and on a page without one.
func TestSideColumnFolds(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	a.motion = int(kit.MotionOff)
	tt.Resize(1280, 800)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	settleTasks(tt)
	button := func(name string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("no button %q: %v", name, tt.Texts())
		}
		return info.Bounds
	}
	column := func() bool {
		_, ok := tt.AccessByRole(ui.RoleTab, tx.BotsTitle())
		return ok
	}
	apart := func(what string, l, r ui.Rect) {
		t.Helper()
		if l.X+l.W > r.X {
			t.Errorf("%s: %+v and %+v overlap", what, l, r)
		}
	}
	// The mark is the first thing in the column, over the sides and in line with
	// them, and the title bar has none.
	mark := button(tx.HideSideColumn())
	first, _ := tt.AccessByRole(ui.RoleTab, tx.MobileTabSessions())
	if mark.X != first.Bounds.X || mark.W != first.Bounds.W || mark.Y < defaultTitleBarHeight || mark.Y+mark.H > first.Bounds.Y {
		t.Errorf("the mark %+v does not stand over the sides %+v", mark, first.Bounds)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ShowSideColumn()); ok {
		t.Error("the title bar has the mark beside an open column too")
	}
	// A window too low for one more icon keeps the mark in its title bar.
	tt.Resize(1280, 430)
	settleTasks(tt)
	if low := button(tx.HideSideColumn()); low.X < 74 || low.Y+low.H > defaultTitleBarHeight {
		t.Errorf("the mark of a low window is at %+v", low)
	}
	tt.Resize(1280, 800)
	settleTasks(tt)
	shotTasks(tt, "column-open")
	list := button(tx.HideSidebar())

	clickNamed(t, tt, ui.RoleButton, tx.HideSideColumn())
	settleTasks(tt)
	if column() || !prefs.DevicePreferencesFrom(a.prefs).Interface.SideColumnHidden {
		t.Fatalf("the column is still there: %v", tt.Texts())
	}
	apart("folded", button(tx.ShowSideColumn()), button(tx.HideSidebar()))
	if got := button(tx.HideSidebar()); got.X != list.X-workspace.SideColumnWidth {
		t.Errorf("the list did not move by the column: %+v, before %+v", got, list)
	}
	shotTasks(tt, "column-folded")

	clickNamed(t, tt, ui.RoleButton, tx.HideSidebar())
	settleTasks(tt)
	apart("both folded", button(tx.ShowSideColumn()), button(tx.ShowSidebar()))
	shotTasks(tt, "column-and-list-folded")
	clickNamed(t, tt, ui.RoleButton, tx.ShowSidebar())

	for _, side := range []string{kit.WindowKindTasks, kit.WindowKindSchedules, kit.WindowKindBots} {
		a.showSide(side)
		settleTasks(tt)
		if column() {
			t.Errorf("%s brought the column back", side)
		}
		b := button(tx.ShowSideColumn())
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name != tx.ShowSideColumn() && info.Bounds.W > 0 && info.Bounds.W < 400 &&
				info.Bounds.X < b.X+b.W && info.Bounds.X+info.Bounds.W > b.X && info.Bounds.Y < b.Y+b.H && info.Bounds.Y+info.Bounds.H > b.Y {
				t.Errorf("%s: %q lies on the button: %+v", side, info.Name, info.Bounds)
			}
		}
		shotTasks(tt, "column-folded-"+side)
	}

	if !a.shortcuts().Execute("client.sections.toggle") {
		t.Fatal("the shortcut does nothing")
	}
	settleTasks(tt)
	if !column() || a.prefs.Interface.SideColumnHidden {
		t.Fatal("the shortcut did not bring the column back")
	}
	a.showSide(kit.WindowKindTasks)
	settleTasks(tt)
	shotTasks(tt, "column-open-tasks")

	// The pointer at the edge slides the folded column in until a side is
	// picked or the pointer leaves.
	a.prefs.Interface.SideColumnHidden = true
	a.showSide("")
	tt.MoveTo(ui.Point{X: 600, Y: 400})
	settleTasks(tt)
	tt.MoveTo(ui.Point{X: 2, Y: 300})
	settleTasks(tt)
	if !column() || !a.prefs.Interface.SideColumnHidden {
		t.Fatal("the edge does not show the column")
	}
	shotTasks(tt, "column-peek")
	tt.MoveTo(ui.Point{X: 600, Y: 400})
	settleTasks(tt)
	if column() {
		t.Fatal("the column stays after the pointer left")
	}
	tt.MoveTo(ui.Point{X: 2, Y: 300})
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	if column() || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatal("picking a side does not put the column away")
	}
	tt.MoveTo(ui.Point{X: 600, Y: 400})
	a.prefs.Interface.SideColumnHidden = false

	// Folding slides: nothing overlaps on the way, and the button stands still.
	a.showSide("")
	a.motion = int(kit.MotionNatural)
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.HideSideColumn())
	tt.Advance(40 * time.Millisecond)
	at := button(tx.ShowSideColumn())
	for range 8 {
		tt.Advance(40 * time.Millisecond)
		if got := button(tx.ShowSideColumn()); got.X != at.X {
			t.Errorf("the button moved from %.1f to %.1f", at.X, got.X)
		}
		apart("sliding", button(tx.ShowSideColumn()), button(tx.HideSidebar()))
	}
	a.motion = int(kit.MotionOff)

	// The narrowest list, in the dark, and full screen, which has no buttons of
	// the window to stand beside.
	a.sidebarWidth = 200
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	settleTasks(tt)
	apart("narrow", button(tx.ShowSideColumn()), button(tx.HideSidebar()))
	shotTasks(tt, "column-folded-narrow-dark")
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight})
	settleTasks(tt)
	if got := button(tx.ShowSideColumn()); got.X != 8 {
		t.Errorf("full screen has the button at %.1f", got.X)
	}
	shotTasks(tt, "column-folded-full-screen")

	// A narrow window has the column in its drawer all the same.
	tt.Resize(700, 800)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	settleTasks(tt)
	a.wsCtrl().ToggleSideColumn()
	settleTasks(tt)
	if got := button("Kong"); got.Y < defaultTitleBarHeight || got.X+got.W > workspace.SideColumnWidth {
		t.Errorf("the mark in the drawer is not in the column: %+v", got)
	}
	shotTasks(tt, "column-drawer")
	if !column() {
		t.Errorf("the drawer has no column: %v", tt.Texts())
	}
}

// TestSideColumnFullScreen has the column as high as the window where the
// window's buttons leave the corner free: Kong's mark and the sides move up
// together, and the title bar starts beside them.
func TestSideColumnFullScreen(t *testing.T) {
	a, _, tt, tx := newTasksTestApp(t)
	a.motion = int(kit.MotionOff)
	tt.Resize(1280, 800)
	find := func(role ui.AccessRole, name string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(role, name)
		if !ok {
			t.Fatalf("no %q: %v", name, tt.Texts())
		}
		return info.Bounds
	}
	column := func(mark string) []ui.Rect {
		t.Helper()
		all := []ui.Rect{find(ui.RoleButton, mark)}
		for _, name := range []string{tx.MobileTabSessions(), tx.BotsTitle(), tx.IssuesTitle(), tx.FlowTitle(), tx.SidesSchedules()} {
			all = append(all, find(ui.RoleTab, name))
		}
		return all
	}
	movedUp := func(what string, window, full []ui.Rect) {
		t.Helper()
		for i, r := range window {
			r.Y -= defaultTitleBarHeight
			if full[i] != r {
				t.Errorf("%s: item %d is at %+v, want %+v", what, i, full[i], r)
			}
		}
	}
	// onePiece fails when the title bar's color or line reaches into the column.
	onePiece := func(what string) {
		t.Helper()
		img := tt.Image()
		for y := range 120 {
			if got, want := img.At(3, y), img.At(3, 400); got != want {
				t.Fatalf("%s: the column is %v at %d and %v below", what, got, y, want)
			}
		}
	}
	bar := ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32}
	tt.SetTitleBar(bar)
	settleTasks(tt)
	window := column(tx.HideSideColumn())

	tt.SetTitleBar(ui.TitleBar{})
	settleTasks(tt)
	movedUp("list open", window, column(tx.HideSideColumn()))
	onePiece("list open")
	shotTasks(tt, "corner-list-open")
	for _, side := range []string{kit.WindowKindBots, kit.WindowKindTasks, kit.WindowKindWorkflows, kit.WindowKindSchedules, ""} {
		a.showSide(side)
		settleTasks(tt)
		movedUp("side "+side, window, column(tx.HideSideColumn()))
		onePiece("side " + side)
		shotTasks(tt, "corner-side-"+side)
	}
	clickNamed(t, tt, ui.RoleButton, tx.HideSidebar())
	settleTasks(tt)
	movedUp("list folded", window, column(tx.HideSideColumn()))
	onePiece("list folded")
	if show := find(ui.RoleButton, tx.ShowSidebar()); show.X < workspace.SideColumnWidth {
		t.Errorf("the list's button %+v lies on the column", show)
	}
	tt.MoveTo(ui.Point{X: 640, Y: 600})
	shotTasks(tt, "corner-list-folded")

	// The column takes its mark along, and the one in the title bar comes under
	// the pointer when the place is free, clear of the button beside it.
	a.motion = int(kit.MotionNatural)
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.HideSideColumn())
	came := false
	for range 25 {
		tt.Advance(20 * time.Millisecond)
		if info, ok := tt.AccessByRole(ui.RoleButton, tx.ShowSideColumn()); ok {
			came = true
			if show := find(ui.RoleButton, tx.ShowSidebar()); info.Bounds.X != 8 || info.Bounds.X+info.Bounds.W > show.X {
				t.Errorf("folding: the mark is at %+v, the list's button at %+v", info.Bounds, show)
			}
		} else if came {
			t.Error("folding: the mark went away again")
		}
	}
	if !came {
		t.Fatal("nothing brings the column back")
	}
	a.motion = int(kit.MotionOff)
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleButton, tx.ShowSideColumn())
	settleTasks(tt)

	// Two apps side by side in full screen make the window narrow.
	clickNamed(t, tt, ui.RoleButton, tx.ShowSidebar())
	tt.Resize(700, 800)
	tt.SetTitleBar(bar)
	settleTasks(tt)
	a.wsCtrl().ToggleSideColumn()
	settleTasks(tt)
	window = column("Kong")
	tt.SetTitleBar(ui.TitleBar{})
	settleTasks(tt)
	movedUp("drawer", window, column("Kong"))
	onePiece("drawer")
	shotTasks(tt, "corner-drawer")
}

// TestSideColumnNames shows the name of an icon of the column beside it, where
// it hides none of the other icons, and marks the Bots while one waits.
func TestSideColumnNames(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	a.motion = int(kit.MotionOff)
	waiting := testAssistant()
	waiting.UnreadCount = 1
	seedPhoneBots(a, gw, waiting)
	tt.Frame()
	tab := func(name string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleTab, name)
		if !ok {
			t.Fatalf("no side %q: %v", name, tt.Texts())
		}
		return info.Bounds
	}
	for _, name := range []string{tx.MobileTabSessions(), tx.BotsTitle(), tx.IssuesTitle(), tx.SidesSchedules()} {
		b := tab(name)
		if b.X < 0 || b.X+b.W > workspace.SideColumnWidth || b.W < 32 || b.H < 32 {
			t.Errorf("%s does not fit the column: %+v", name, b)
		}
		tt.MoveTo(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		tip, ok := tt.AccessByRole(ui.RoleTooltip, "")
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleTooltip {
				tip, ok = info, true
			}
		}
		if !ok {
			t.Fatalf("%s does not tell its name", name)
		}
		if tip.Bounds.X < b.X+b.W {
			t.Errorf("the name of %s lies on the column: %+v, icon %+v", name, tip.Bounds, b)
		}
	}
	marked := func() bool {
		for _, info := range tt.AccessAll() {
			if info.Name == tx.BotsSideNew() {
				return true
			}
		}
		return false
	}
	if !marked() {
		t.Error("a waiting Bot leaves no mark on its side")
	}
}
