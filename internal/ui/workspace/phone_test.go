package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// openPhone shows the frame on a phone, with a chat that the user opened from
// the list, and motion on.
func openPhone(t *testing.T, setup ...func(*window)) *window {
	x := openWindow(t, newFakeWorkspaceHost(), 390, 844, true, append([]func(*window){func(x *window) {
		x.mode = kit.MotionSnappy
		x.h.sessions["one"] = agentproto.Session{ID: "one", Title: "First chat"}
		x.w.NavA.PhoneOnSessionList = true
	}}, setup...)...)
	x.settle()
	return x
}

func (x *window) chat() *kit.UIBlock {
	return x.h.PrimaryChatBlockInWindow(x.w.EnsureLayout().ActiveWindow())
}

func (x *window) openChat(id string) {
	x.do(func() {
		x.chat().SessionID = id
		x.w.EnterPhoneThreadView()
	})
}

// left is how far something is from the left edge, also beneath another page, and
// false while it is not there at all.
func (x *window) left(name string) (float32, bool) {
	at, ok := x.Find(name)
	return at.X, ok
}

// panels counts the Right Panels there are.
func (x *window) panels() (n int) {
	for _, blk := range x.w.EnsureLayout().Blocks {
		if blk.Kind == kit.BlockKindRightPanel {
			n++
		}
	}
	return n
}

func TestPhonePagesSlide(t *testing.T) {
	x := openPhone(t)
	x.box("session list")
	if x.shows("chat one") {
		t.Fatal("the home shows a chat")
	}
	x.openChat("one")
	x.Advance(48 * time.Millisecond)
	if at, ok := x.left("chat one"); !ok || at <= 0 || at >= 390 {
		t.Fatalf("on its way in the chat is at %v, %v", at, ok)
	}
	x.settle()
	if at, _ := x.left("chat one"); at != 0 || x.shows("session list") {
		t.Fatalf("the chat is at %v: %q", at, x.names())
	}
	x.press(x.h.Tx().NavBack())
	x.settle()
	x.box("session list")
	if x.shows("chat one") || !x.w.NavA.PhoneOnSessionList {
		t.Fatal("the chat still shows after going back")
	}
	if x.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}

// A finger takes a chat back to the list, with the list to be seen beneath it
// all the way, and lets it go again halfway.
func TestFingerGoesBackFromAChat(t *testing.T) {
	x := openPhone(t)
	x.openChat("one")
	x.settle()
	made := x.h.made["chat one"]
	x.hold(ui.Point{X: 60, Y: 400}, ui.Point{X: 130, Y: 400})
	at, _ := x.left("chat one")
	if under, ok := x.left("session list"); at < 40 || at > 75 || !ok || under >= 0 {
		t.Fatalf("a finger 70 to the right has the chat at %v, the list at %v, %v", at, under, ok)
	}
	for range 6 { // it rests, so that no speed is left
		x.Advance(50 * time.Millisecond)
		x.FingerMove(ui.Point{X: 130, Y: 400})
	}
	x.FingerUp(ui.Point{X: 130, Y: 400})
	x.settle()
	if at, _ := x.left("chat one"); at != 0 || x.w.NavA.PhoneOnSessionList || x.shows("session list") {
		t.Fatalf("let go early the chat is at %v", at)
	}
	x.finger(ui.Point{X: 60, Y: 400}, ui.Point{X: 340, Y: 400})
	x.settle()
	if x.shows("chat one") || !x.w.NavA.PhoneOnSessionList {
		t.Fatalf("the chat still shows after the swipe: %q", x.names())
	}
	x.box("session list")
	if x.h.made["chat one"] != made {
		t.Errorf("the chat was made anew under the finger: %v", x.h.made)
	}
}

// A finger to the left takes in the workspace of the chat. A panel that was made
// for it goes again when the finger turns back.
func TestFingerTakesTheWorkspaceIn(t *testing.T) {
	x := openPhone(t)
	tx := x.h.Tx()
	x.openChat("one")
	x.settle()
	x.hold(ui.Point{X: 330, Y: 400}, ui.Point{X: 200, Y: 400})
	if x.panels() != 1 {
		t.Fatalf("no panel comes in: %v", x.w.EnsureLayout().Blocks)
	}
	for range 6 {
		x.Advance(50 * time.Millisecond)
		x.FingerMove(ui.Point{X: 326, Y: 400})
	}
	x.FingerUp(ui.Point{X: 326, Y: 400})
	x.settle()
	if x.panels() != 0 || !x.shows("chat one") {
		t.Fatalf("the finger turned back, and left the panel: %v", x.w.EnsureLayout().Blocks)
	}
	x.finger(ui.Point{X: 330, Y: 400}, ui.Point{X: 60, Y: 400})
	x.settle()
	if blk, _ := x.w.phonePanel(); blk == nil {
		t.Fatalf("the workspace did not stay: %q", x.names())
	}
	if x.shows("chat one") || !x.shows(tx.RpAddSurfaceTooltip()) && !x.shows(tx.RpOpenASurface()) {
		t.Fatalf("the workspace does not show: %q", x.names())
	}
	// And back to the chat, where nothing was left in it.
	x.finger(ui.Point{X: 60, Y: 500}, ui.Point{X: 340, Y: 500})
	x.settle()
	if at, ok := x.left("chat one"); !ok || at != 0 {
		t.Fatalf("back from the workspace: %q", x.names())
	}
	if x.panels() != 0 {
		t.Fatalf("an empty panel stays: %v", x.w.EnsureLayout().Blocks)
	}
	if x.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}

// From a Bot's chat a finger takes in its profile, which the app draws.
func TestFingerTakesAProfileIn(t *testing.T) {
	x := openPhone(t, func(x *window) { x.h.botProfile = true })
	x.do(func() {
		x.w.EnsureLayout().ShowBots()
		x.w.EnterPhoneThreadView()
	})
	x.settle()
	x.hold(ui.Point{X: 330, Y: 400}, ui.Point{X: 230, Y: 400})
	if n := len(x.h.pulledProfile); n == 0 || x.h.pulledProfile[n-1] < 60 {
		t.Fatalf("pulled = %v", x.h.pulledProfile)
	}
	x.FingerUp(ui.Point{X: 230, Y: 400})
	x.settle()
	if last := x.h.pulledProfile[len(x.h.pulledProfile)-1]; last != 390 {
		t.Fatalf("in the end it is pulled %v in", last)
	}
}

// One screen leads to another, and going back goes there.
func TestScreensLeadToOneAnother(t *testing.T) {
	x := openPhone(t)
	wl := x.w.EnsureLayout()
	task := PhoneScreen{Side: kit.WindowKindTasks, Name: "T-1"}
	run := PhoneScreen{Side: kit.WindowKindWorkflows, Name: "run"}
	x.do(func() {
		wl.ShowTasks()
		x.h.screen = task
		x.w.EnterPhoneThreadView()
	})
	x.settle()
	x.box("tasks page")
	x.do(func() {
		x.w.LedTo(task, run, func() bool {
			wl.ShowTasks()
			x.h.screen = task
			return true
		})
		wl.ShowWorkflows()
		x.h.screen = run
	})
	x.Advance(48 * time.Millisecond)
	in, ok := x.left("workflows page")
	if under, there := x.left("tasks page"); !ok || in <= 0 || in >= 390 || !there || under >= 0 {
		t.Fatalf("on its way the run is at %v, %v, the task at %v, %v", in, ok, under, there)
	}
	x.settle()
	if x.shows("tasks page") {
		t.Fatal("the task still shows under the run")
	}
	x.hold(ui.Point{X: 60, Y: 400}, ui.Point{X: 160, Y: 400})
	if _, ok := x.left("tasks page"); !ok {
		t.Fatalf("the task is not beneath the run: %q", x.names())
	}
	x.finger(ui.Point{X: 160, Y: 400}, ui.Point{X: 350, Y: 400})
	x.settle()
	x.box("tasks page")
	if x.shows("workflows page") || len(x.w.PhoneShell.Way) != 0 {
		t.Fatalf("after the swipe: %q, %v", x.names(), x.w.PhoneShell.Way)
	}
	x.finger(ui.Point{X: 60, Y: 400}, ui.Point{X: 350, Y: 400})
	x.settle()
	if !x.w.NavA.PhoneOnSessionList || x.shows("tasks page") {
		t.Fatalf("after another one: %q", x.names())
	}
}

// The tabs of the home, each with its list under the same bar.
func TestPhoneTabs(t *testing.T) {
	x := openPhone(t)
	tx := x.h.Tx()
	settings := x.box(tx.SidebarOpenSettings())
	for _, tab := range []struct{ button, shows string }{
		{tx.BotsTitle(), "bot list"}, {tx.IssuesTitle(), "task list"}, {tx.MobileTabUsage(), "usage"}, {tx.MobileTabSessions(), "session list"},
	} {
		x.press(tab.button)
		x.settle()
		list := x.box(tab.shows)
		if tab.shows == "usage" {
			continue // has the bar as a part of it
		}
		if list.Y < 59 || x.box(tx.SidebarOpenSettings()) != settings {
			t.Errorf("%s: the list is at %v, Settings at %v, was at %v", tab.button, list, x.box(tx.SidebarOpenSettings()), settings)
		}
	}
	if x.shows(tx.BotsNewBot()) {
		t.Error("the bar has no New Bot, which the dock's button is")
	}
	if x.h.made["session list"] > 3 {
		t.Errorf("made anew: %v", x.h.made)
	}
}

// The dock names its tabs as long as all names fit, and none of them otherwise.
func TestDockNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pill  float32
		needs []float32
		named bool
	}{
		{"all fit an equal share", 227, []float32{28, 32, 34, 33}, true},
		{"a long one takes from the others", 227, []float32{28, 32, 66, 33}, true},
		{"no room for the long one", 190, []float32{28, 32, 66, 33}, false},
		{"no room for any", 102, []float32{28, 32, 34, 33}, false},
	} {
		widths, named := phoneDockTabWidths(tc.pill, tc.needs)
		sum := 3 * phoneDockTabGap
		for i, w := range widths {
			sum += w
			if named && w < tc.needs[i] {
				t.Errorf("%s: tab %d has %v of the %v its name needs", tc.name, i, w, tc.needs[i])
			}
		}
		if named != tc.named || sum > tc.pill-8+.01 {
			t.Errorf("%s: named %v, %v wide together of %v", tc.name, named, sum, tc.pill-8)
		}
	}
}

// A narrow window has the list in a drawer, which a finger pulls in from the edge
// and pushes back.
func TestDrawer(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 740, 700, false, func(x *window) { x.mode = kit.MotionSnappy })
	x.settle()
	if x.shows("session list") {
		t.Fatal("the list has no room here")
	}
	x.press(x.h.Tx().ShowSidebar())
	x.settle()
	x.box("session list")
	x.Key(0, ui.KeyEscape)
	x.settle()
	if x.shows("session list") {
		t.Fatal("Escape leaves the drawer open")
	}
	made := x.h.made["chat "]
	x.do(func() { x.w.NavB.TouchInputActive = true })
	x.settle()
	if again := x.h.made["chat "]; again > made+1 {
		t.Fatalf("made anew: %v", x.h.made)
	}
	x.hold(ui.Point{X: 6, Y: 400}, ui.Point{X: 126, Y: 400})
	if at, ok := x.left("session list"); !ok || at >= 0 || at < -300 {
		t.Fatalf("under the finger the list is at %v, %v", at, ok)
	}
	x.FingerMove(ui.Point{X: 400, Y: 400})
	x.FingerUp(ui.Point{X: 400, Y: 400})
	x.settle()
	if at := x.box("session list"); at.X != SideColumnWidth || !x.w.NavA.CompactSidebarOpen {
		t.Fatalf("pulled in the list is at %v", at)
	}
	x.finger(ui.Point{X: 300, Y: 400}, ui.Point{X: 20, Y: 400})
	x.settle()
	if x.shows("session list") || x.w.NavA.CompactSidebarOpen {
		t.Fatal("the drawer stays after it was pushed back")
	}
	x.finger(ui.Point{X: 6, Y: 400}, ui.Point{X: 400, Y: 400})
	x.settle()
	x.finger(ui.Point{X: 700, Y: 400}, ui.Point{X: 700, Y: 400})
	x.settle()
	if x.shows("session list") {
		t.Fatal("a tap beside the drawer leaves it open")
	}
	if x.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}

// Crossing the width at which the list folds away keeps the chat as it is.
func TestNarrowingTheWindowKeepsTheChat(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 1000, 800, false)
	x.box("session list")
	made := x.h.made["chat "]
	x.Resize(740, 800)
	x.Frame()
	x.Frame()
	if x.shows("session list") {
		t.Fatal("the list has no room here")
	}
	if at := x.box("chat "); at.X != 0 || at.W != 740 {
		t.Fatalf("the chat is at %v", at)
	}
	x.Resize(1000, 800)
	x.Frame()
	x.Frame()
	x.box("session list")
	if x.h.made["chat "] > made+2 {
		t.Errorf("made anew: %v", x.h.made)
	}
}

// In a window as narrow as a phone a mouse takes a page back by its left edge.
func TestMouseGoesBackAtTheEdge(t *testing.T) {
	x := openWindow(t, newFakeWorkspaceHost(), 420, 760, false, func(x *window) { x.w.NavA.PhoneOnSessionList = true })
	x.openChat("one")
	x.box("chat one")
	drag := func(from, to float32) {
		x.MoveTo(ui.Point{X: from, Y: 400})
		x.Press(ui.Point{X: from, Y: 400}, 0)
		for i := range 10 {
			x.MoveTo(ui.Point{X: from + (to-from)*float32(i+1)/10, Y: 400})
		}
		x.Release(ui.Point{X: to, Y: 400})
		x.settle()
	}
	if drag(200, 400); x.w.NavA.PhoneOnSessionList {
		t.Fatal("a drag over the chat went back")
	}
	if drag(8, 380); !x.w.NavA.PhoneOnSessionList || !x.shows("session list") {
		t.Fatalf("a drag from the edge did not: %q", x.names())
	}
}
