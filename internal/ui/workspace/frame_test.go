package workspace

import (
	"math"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// twoChats has the window show a chat beside another.
func twoChats(x *window) (first, second *kit.UIBlock) {
	wl := x.w.EnsureLayout()
	first = x.h.PrimaryChatBlockInWindow(wl.ActiveWindow())
	first.SessionID = "one"
	x.h.sessions["one"] = agentproto.Session{ID: "one", Title: "First chat"}
	x.h.sessions["two"] = agentproto.Session{ID: "two", Title: "Second chat"}
	id := wl.SplitBlockWithPercent(first.ID, "horizontal", kit.BlockKindAgentChat, 50)
	second = wl.Blocks[id]
	second.SessionID = "two"
	return first, second
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1.5 }

// settle lets everything that moves come to rest.
func (x *window) settle() {
	x.Advance(3 * time.Second)
	x.Frame()
}

func TestPanesShareTheWindow(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false, func(x *window) { x.h.sessions["one"] = agentproto.Session{ID: "one"} })
	all := x.box("chat ")
	if !near(all.X, 328) || !near(all.X+all.W, 1200) {
		t.Fatalf("one pane has the window beside the list, stands at %v", all)
	}
	x.do(func() { twoChats(x) })
	a, b := x.box("chat one"), x.box("chat two")
	if !near(a.X, all.X) || !near(b.X+b.W, 1200) || !near(a.X+a.W+1, b.X) || !near(a.W, b.W) {
		t.Fatalf("two panes stand at %v and %v", a, b)
	}
	made := x.h.made["chat one"]
	x.do(func() { x.w.ToggleSidebar() })
	if a = x.box("chat one"); !near(a.X, 48) {
		t.Fatalf("without the list the first pane starts at %v", a)
	}
	x.do(func() { x.h.sideHidden = true })
	if a = x.box("chat one"); a.X != 0 {
		t.Fatalf("without the column the first pane starts at %v", a)
	}
	// A pane has the window to itself, and gives it back.
	win := x.w.EnsureLayout().ActiveWindow()
	x.do(func() { win.ZoomedBlockID = win.FocusedBlockID })
	if x.shows("chat one") || !near(x.box("chat two").W, 1200) || x.shows(x.h.Tx().WorkspacePaneResize()) {
		t.Fatalf("one pane alone: %q", x.names())
	}
	x.do(func() { win.ZoomedBlockID = "" })
	x.box("chat one")
	if x.h.made["chat two"] != 1 || made != 1 {
		t.Errorf("the chats were made anew: %v", x.h.made)
	}
}

// A pane slides in beside the others, and one that closes leaves its picture as
// its room closes.
func TestPanesComeAndGo(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false, func(x *window) { x.mode = kit.MotionSnappy })
	var second *kit.UIBlock
	x.do(func() { x.h.PrimaryChatBlockInWindow(x.w.EnsureLayout().ActiveWindow()).SessionID = "one" })
	x.settle()
	full := x.box("chat one").W
	x.do(func() { _, second = twoChats(x) })
	x.Advance(64 * time.Millisecond)
	if a := x.box("chat one"); a.W >= full-4 || a.W <= full/2+4 {
		t.Fatalf("on its way the first pane is %v wide of %v", a.W, full)
	}
	x.settle()
	if a := x.box("chat one"); !near(a.W, (full-1)/2) {
		t.Fatalf("in the end the first pane is %v wide of %v", a.W, full)
	}
	made := x.h.made["chat one"]
	x.do(func() { x.w.CloseBlockInWindow(x.w.EnsureLayout().ActiveWindow(), second.ID) })
	x.Advance(64 * time.Millisecond)
	if a := x.box("chat one"); a.W <= full/2+4 || a.W >= full-4 {
		t.Fatalf("on its way back the first pane is %v wide of %v", a.W, full)
	}
	if x.shows("chat two") {
		t.Fatal("a closed pane can still be used")
	}
	x.settle()
	if a := x.box("chat one"); !near(a.W, full) || x.h.made["chat one"] != made {
		t.Fatalf("alone again it is %v wide of %v, made %v", a.W, full, x.h.made)
	}
	if x.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}

func splitOf(x *window) *kit.SplitNode {
	layer, _ := tiledPanes(x.w.EnsureLayout().ActiveWindow())
	return layer.Layout
}

// The line between two panes follows the pointer, also past where it may go,
// and nothing below it hears the pointer meanwhile.
func TestDividerFollowsThePointer(t *testing.T) {
	wv := &ui.TestWebView{}
	h := newFakeWorkspaceHost()
	h.web = map[string]ui.NativeWebView{"two": wv}
	x := openWindow(t, h, 1200, 800, false, func(x *window) { x.h.collapsed, x.h.sideHidden = true, true })
	x.do(func() { twoChats(x) })
	node := splitOf(x)
	divider := func() float32 { b := x.box(x.h.Tx().WorkspacePaneResize()); return b.X + b.W/2 }
	page := ui.Point{X: 900, Y: 400}
	if got := x.WebViewAt(page); got != wv {
		t.Fatalf("a page is where it shows: %v", got)
	}
	start := divider()
	x.MoveTo(ui.Point{X: start, Y: 400})
	x.Press(ui.Point{X: start, Y: 400}, 0)
	if x.WebViewAt(page) != nil {
		t.Fatal("a page under the pointer hears a drag that began outside it")
	}
	to := func(px, want float32) {
		t.Helper()
		x.MoveTo(ui.Point{X: px, Y: 400})
		if !near(divider(), want) {
			t.Fatalf("the line at %v, the pointer at %v, want %v", divider(), px, want)
		}
	}
	to(start+200, start+200)
	to(1180, 0.85*1199)
	to(1100, 0.85*1199)
	to(700, 700)
	x.Release(ui.Point{X: 700, Y: 400})
	x.Frame()
	if x.WebViewAt(page) != wv {
		t.Fatal("the page stays covered after the drag")
	}
	if x.Tester.ClickCount(ui.Point{X: 700, Y: 400}, 2); node.Percent != 50 {
		t.Fatalf("a double click gives %v%%", node.Percent)
	}
	x.Frame()
	x.Key(0, ui.KeyRight)
	if want := 50 + 24/float32(1199)*100; !near(node.Percent*10, want*10) {
		t.Fatalf("an arrow key moved it to %v%%, want %v%%", node.Percent, want)
	}
	x.settle()
	if x.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}

// A finger takes hold of a divider from further away than a mouse does.
func TestDividerIsWiderForAFinger(t *testing.T) {
	for _, finger := range []bool{true, false} {
		x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false, func(x *window) { x.w.NavB.TouchInputActive = finger })
		x.do(func() { twoChats(x) })
		b := x.box("chat two")
		if got := x.box(x.h.Tx().WorkspacePaneResize()).W; got != map[bool]float32{true: 24, false: 8}[finger] {
			t.Errorf("finger %v: the grip is %v wide", finger, got)
		}
		at := ui.Point{X: b.X - 9, Y: 400}
		if finger {
			x.finger(at, ui.Point{X: at.X + 60, Y: at.Y})
		} else {
			x.Press(at, 0)
			x.MoveTo(ui.Point{X: at.X + 60, Y: at.Y})
			x.Release(ui.Point{X: at.X + 60, Y: at.Y})
			x.Frame()
		}
		if moved := x.box("chat two").X - b.X; finger != near(moved, 60) {
			t.Errorf("finger %v: 9 points beside the line it moved by %v", finger, moved)
		}
	}
}

func TestFloatingWindow(t *testing.T) {
	wv := &ui.TestWebView{}
	h := newFakeWorkspaceHost()
	h.web = map[string]ui.NativeWebView{"one": wv}
	x := openWindow(t, h, 1200, 800, false, func(x *window) { x.h.collapsed, x.h.sideHidden = true, true })
	tx := x.h.Tx()
	x.do(func() {
		_, second := twoChats(x)
		id := x.w.FloatBlockToNewLayer(x.w.EnsureLayout(), second)
		x.w.EnsureLayout().Blocks[id].SessionID = "two"
		x.w.CloseBlockInWindow(x.w.EnsureLayout().ActiveWindow(), second.ID)
	})
	win := x.w.EnsureLayout().ActiveWindow()
	fl := win.Layers[1]
	fl.Bounds = [4]float32{0.1, 0.1, 0.4, 0.4}
	x.do(func() {})
	if a := x.box("chat one"); !near(a.W, 1200) {
		t.Fatalf("the pane under it is %v", a)
	}
	b := x.box("chat two")
	at := ui.Point{X: b.X + 60, Y: b.Y - 16}
	x.MoveTo(at)
	x.Press(at, 0)
	if x.WebViewAt(ui.Point{X: 900, Y: 700}) != nil || x.Cursor() != s.CursorGrabbing {
		t.Fatalf("while it is held the page below hears the pointer, or the cursor is %v", x.Cursor())
	}
	x.MoveTo(ui.Point{X: at.X + 240, Y: at.Y + 160})
	if now := x.box("chat two"); !near(now.X, b.X+240) || !near(now.Y, b.Y+160) {
		t.Fatalf("it went from %v to %v", b, now)
	}
	x.MoveTo(ui.Point{X: at.X + 2000, Y: at.Y})
	if !near(fl.Bounds[0]*100, 60) || !near(fl.Bounds[1]*100, 10) {
		t.Fatalf("it left the window: %v", fl.Bounds)
	}
	x.Release(ui.Point{X: at.X + 2000, Y: at.Y})
	x.Frame()
	if x.WebViewAt(ui.Point{X: 900, Y: 700}) != wv {
		t.Fatal("the page below stays covered")
	}
	b = x.box("chat two")
	x.MoveTo(ui.Point{X: b.X + 60, Y: b.Y + 60})
	x.Frame()
	x.press(tx.LayoutMinimize())
	if x.shows("chat two") || !fl.Minimized {
		t.Fatal("it still shows after it was put away")
	}
	x.press(tx.LayoutRestoreFloat("Second chat"))
	x.box("chat two")
	x.MoveTo(ui.Point{X: b.X + 60, Y: b.Y + 60})
	x.Frame()
	x.press(tx.LayoutClosePane())
	if x.shows("chat two") || len(win.Layers) != 1 {
		t.Fatal("it still shows after it was closed")
	}
}

// In a window without room for two panes the panel slides over the chat, and
// goes with Escape, a press beside it, or a swipe.
func TestPanelSlidesOverTheChat(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 860, 700, false, func(x *window) { x.mode = kit.MotionSnappy })
	tx := x.h.Tx()
	open := func() {
		t.Helper()
		x.do(func() {
			x.w.EnsureWorkspaceRightPanelOpen(x.h.PrimaryChatBlockInWindow(x.w.EnsureLayout().ActiveWindow()).ID)
		})
		x.settle()
		if !x.shows(tx.RpAddSurfaceTooltip()) {
			t.Fatalf("the panel does not show: %q", x.names())
		}
	}
	gone := func(by string) {
		t.Helper()
		x.settle()
		if x.shows(tx.RpAddSurfaceTooltip()) {
			t.Fatalf("%s left the panel open", by)
		}
	}
	chat := x.box("chat ")
	open()
	if now := x.box("chat "); now != chat {
		t.Fatalf("the chat went from %v to %v", chat, now)
	}
	x.Key(0, ui.KeyEscape)
	gone("Escape")
	open()
	x.ClickAt(ui.Point{X: 340, Y: 400})
	gone("a press beside it")
	open()
	x.do(func() { x.w.NavB.TouchInputActive = true })
	x.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	x.settle()
	x.finger(ui.Point{X: 420, Y: 500}, ui.Point{X: 800, Y: 500})
	gone("a swipe")
	if x.h.made["chat "] > 3 {
		t.Errorf("the chat was made anew: %v", x.h.made)
	}
	if x.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}

// finger draws a finger over the window.
func (x *window) finger(from, to ui.Point) {
	x.hold(from, to)
	x.FingerUp(to)
	x.Frame()
}

// hold is a finger that is still down.
func (x *window) hold(from, to ui.Point) {
	x.FingerDown(from)
	for i := range 10 {
		u := float32(i+1) / 10
		x.Advance(16 * time.Millisecond)
		x.FingerMove(ui.Point{X: from.X + (to.X-from.X)*u, Y: from.Y + (to.Y-from.Y)*u})
	}
	x.Frame()
}

// The buttons of the sidebar, the column's own, and the line between the list and
// the content.
func TestListFoldsAndResizes(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false)
	tx := x.h.Tx()
	x.press(tx.HideSidebar())
	if !x.h.collapsed || x.shows("session list") {
		t.Fatal("the button does not fold the list")
	}
	x.press(tx.ShowSidebar())
	grip := x.box(tx.ResizeSidebar())
	list := x.box("session list")
	mid := middle(grip)
	x.Press(mid, 0)
	x.MoveTo(ui.Point{X: mid.X + 40, Y: mid.Y})
	x.Release(ui.Point{X: mid.X + 40, Y: mid.Y})
	x.Frame()
	if now := x.box("session list"); !near(now.W, list.W+40) || !near(x.box("chat ").X, 48+list.W+40) {
		t.Fatalf("the list went from %v to %v", list, now)
	}
	x.Press(ui.Point{X: mid.X + 40, Y: mid.Y}, 0)
	x.MoveTo(ui.Point{X: 1100, Y: mid.Y})
	x.Release(ui.Point{X: 1100, Y: mid.Y})
	if x.h.sidebarWidth != sidebarMost {
		t.Fatalf("the list may be %v wide", x.h.sidebarWidth)
	}
	x.Frame()
	x.Key(0, ui.KeyLeft)
	if x.h.sidebarWidth >= sidebarMost {
		t.Fatal("an arrow key does not move the line")
	}
	if x.h.made["session list"] != 2 || x.h.made["chat "] != 1 {
		t.Errorf("made anew: %v", x.h.made)
	}
}

// The column of sides turns the app, and marks the Bots that have something for
// the user from the other sides.
func TestSideColumn(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false)
	tx := x.h.Tx()
	if x.shows(tx.BotsSideNew()) {
		t.Fatal("no Bot waits yet")
	}
	x.do(func() { x.h.waiting = 1 })
	x.box(tx.BotsSideNew())
	x.press(tx.MobileTabSessions())
	if len(x.h.sides) != 0 {
		t.Fatalf("the side the user is on turns to %v", x.h.sides)
	}
	x.press(tx.BotsTitle())
	x.press(tx.IssuesTitle())
	if !slices.Equal(x.h.sides, []string{kit.WindowKindBots, kit.WindowKindTasks}) {
		t.Fatalf("sides = %v", x.h.sides)
	}
}

// A page has the window to itself beside the column.
func TestPageOfASide(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false)
	for name, show := range map[string]func(wl *kit.WorkspaceLayout){
		"tasks page":     func(wl *kit.WorkspaceLayout) { wl.ShowTasks() },
		"workflows page": func(wl *kit.WorkspaceLayout) { wl.ShowWorkflows() },
		"schedules page": func(wl *kit.WorkspaceLayout) { wl.ShowSchedules() },
	} {
		x.do(func() { show(x.w.EnsureLayout()) })
		if b := x.box(name); !near(b.X, 48) || !near(b.W, 1152) || x.shows("session list") {
			t.Errorf("%s stands at %v: %q", name, b, x.names())
		}
	}
	x.do(func() { x.w.EnsureLayout().ShowSessions() })
	x.box("session list")
	x.box("chat ")
}

// The folded column of sides comes out at the window's edge, and goes once the
// pointer leaves it or a side was picked.
func TestFoldedColumnPeeksOut(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false, func(x *window) { x.h.sideHidden = true })
	tx := x.h.Tx()
	x.MoveTo(ui.Point{X: 500, Y: 400})
	if x.shows(tx.BotsTitle()) {
		t.Fatal("the column is folded")
	}
	list := x.box("session list")
	for _, at := range []float32{60, 2, 3} {
		x.MoveTo(ui.Point{X: at, Y: 400})
	}
	x.settle()
	if !x.shows(tx.BotsTitle()) || x.box("session list") != list {
		t.Fatalf("at the edge: %q", x.names())
	}
	x.MoveTo(ui.Point{X: 500, Y: 400})
	x.settle()
	if x.shows(tx.BotsTitle()) {
		t.Fatal("it stays after the pointer has left")
	}
	x.MoveTo(ui.Point{X: 2, Y: 400})
	x.settle()
	x.press(tx.IssuesTitle())
	x.do(func() { x.w.EnsureLayout().ShowTasks() })
	x.settle()
	if len(x.h.sides) != 1 || x.shows(tx.BotsTitle()) {
		t.Fatalf("after a side was picked: %v, %q", x.h.sides, x.names())
	}
}

// Two fingers on a trackpad fold the list away and bring it back, but not while
// they move something that scrolls sideways.
func TestTrackpadFoldsTheList(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1200, 800, false)
	swipe := func(dx, dy float32) {
		at := ui.Point{X: 800, Y: 400}
		x.MoveTo(at)
		for i := range 10 {
			phase := ui.ScrollMoved
			if i == 0 {
				phase = ui.ScrollBegan
			}
			x.SendScroll(at, ui.ScrollEvent{DX: dx / 10, DY: dy / 10, Precise: true, Phase: phase})
		}
		x.SendScroll(at, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded})
		x.Frame()
	}
	swipe(20, 300)
	if x.h.collapsed {
		t.Fatal("scrolling down folded the list")
	}
	swipe(120, 5)
	if !x.h.collapsed {
		t.Fatal("two fingers to the left leave the list")
	}
	swipe(120, 5)
	if !x.h.collapsed {
		t.Fatal("two more to the left brought it back")
	}
	swipe(-120, 5)
	if x.h.collapsed {
		t.Fatal("two fingers to the right leave the list folded")
	}
}
