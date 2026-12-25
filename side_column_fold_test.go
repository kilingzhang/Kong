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
	tt.SetSize(1280, 800)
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
	apart("open", button(tx.HideSideColumn()), button(tx.HideSidebar()))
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
	tt.Move(600, 400)
	settleTasks(tt)
	tt.Move(2, 300)
	settleTasks(tt)
	if !column() || !a.prefs.Interface.SideColumnHidden {
		t.Fatal("the edge does not show the column")
	}
	shotTasks(tt, "column-peek")
	tt.Move(600, 400)
	settleTasks(tt)
	if column() {
		t.Fatal("the column stays after the pointer left")
	}
	tt.Move(2, 300)
	settleTasks(tt)
	clickNamed(t, tt, ui.RoleTab, tx.IssuesTitle())
	settleTasks(tt)
	if column() || !a.wsCtrl().EnsureLayout().InTasks() {
		t.Fatal("picking a side does not put the column away")
	}
	tt.Move(600, 400)
	a.prefs.Interface.SideColumnHidden = false

	// Folding slides: nothing overlaps on the way, and the button stands still.
	a.showSide("")
	a.motion = int(kit.MotionNatural)
	settleTasks(tt)
	at := button(tx.HideSideColumn())
	clickNamed(t, tt, ui.RoleButton, tx.HideSideColumn())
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
	tt.SetSize(700, 800)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	settleTasks(tt)
	a.wsCtrl().ToggleSideColumn()
	settleTasks(tt)
	if got := button("Kong"); got.X < 74 {
		t.Errorf("the name in the drawer lies under the window's buttons: %+v", got)
	}
	shotTasks(tt, "column-drawer")
	if !column() {
		t.Errorf("the drawer has no column: %v", tt.Texts())
	}
}
