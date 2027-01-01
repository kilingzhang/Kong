package workspace

import (
	"image/color"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// openPanel shows the panel beside a chat with tabs of these kinds, the first of
// them in front, and the user in it.
func openPanel(t *testing.T, kinds ...string) (*window, *RightPanelPane) {
	t.Helper()
	var rp *RightPanelPane
	x := openWindow(t, newFakeWorkspaceHost(), 1400, 800, false, func(x *window) {
		x.h.sessions["one"] = agentproto.Session{ID: "one", Title: "First chat"}
		x.chat().SessionID = "one"
		id := x.w.EnsureWorkspaceRightPanelOpen(x.chat().ID)
		rp = x.w.RightPanels[id]
		for i, kind := range kinds {
			n := string(rune('1' + i))
			rp.Surfaces = append(rp.Surfaces, &RightPanelSurface{ID: "tab-" + n, Kind: kind, Title: "Tab " + n, Page: "page " + n})
		}
		if len(kinds) > 0 {
			rp.ActiveSurfaceID = "tab-1"
		}
		x.w.EnsureLayout().ActiveWindow().FocusedBlockID = id
	})
	return x, rp
}

func (rp *RightPanelPane) order() (ids []string) {
	for _, it := range rp.Surfaces {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestPanelTabs(t *testing.T) {
	x, rp := openPanel(t, RPKindBrowser, RPKindBrowser, RPKindBrowser)
	tab := func(n string) ui.Point { return middle(x.box("page " + n)) }
	x.ClickAt(tab("2"))
	x.Frame()
	if rp.ActiveSurfaceID != "tab-2" {
		t.Fatalf("in front is %s", rp.ActiveSurfaceID)
	}
	if at, _ := x.AccessNamed("page 2"); !at.Selected {
		t.Error("the tab in front does not say that it is chosen")
	}
	x.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	if rp.ActiveSurfaceID != "tab-3" {
		t.Errorf("the next is %s", rp.ActiveSurfaceID)
	}
	x.Key(ui.Cmd, ui.Key1)
	if rp.ActiveSurfaceID != "tab-1" {
		t.Errorf("the first is %s", rp.ActiveSurfaceID)
	}
	// The mouse takes the first to the place of the last.
	from, to := tab("1"), tab("3")
	x.MoveTo(from)
	x.Press(from, 0)
	for i := range 10 {
		x.MoveTo(ui.Point{X: from.X + (to.X-from.X)*float32(i+1)/10, Y: from.Y})
		x.Frame()
	}
	x.Release(to)
	x.settle()
	if got := rp.order(); !slices.Equal(got, []string{"tab-2", "tab-3", "tab-1"}) {
		t.Errorf("after the drag they stand as %v", got)
	}
	// The middle button closes the one under it, on its title and beside that.
	at := tab("3")
	x.MoveTo(at)
	x.PressButton(at, 2, 1)
	x.ReleaseButton(at, 2)
	x.Frame()
	if got := rp.order(); !slices.Equal(got, []string{"tab-2", "tab-1"}) {
		t.Errorf("after the middle click they stand as %v", got)
	}
	x.press(x.h.Tx().RpTabClose() + " page 1")
	if got := len(rp.Surfaces); got != 1 {
		t.Errorf("its button left %d", got)
	}
}

// The panel lists what it can open while it shows nothing, for the arrows, Return
// and single letters.
func TestPanelListAnswersTheKeyboard(t *testing.T) {
	x, rp := openPanel(t)
	x.Key(0, ui.KeyDown)
	if rp.HighlightIdx != 1 {
		t.Fatalf("the arrow marks %d", rp.HighlightIdx)
	}
	x.Key(0, ui.KeyUp)
	x.Key(0, ui.KeyEnter)
	x.Frame()
	if len(rp.Surfaces) != 1 {
		t.Fatalf("Return opened %v", rp.order())
	}
	// Typing in a message box is no choice.
	x, rp = openPanel(t)
	x.do(func() { x.h.composerFocused = true })
	x.Key(0, ui.KeyDown)
	x.Key(0, ui.KeyEnter)
	if len(rp.Surfaces) != 0 {
		t.Fatalf("while the user writes, Return opened %v", rp.order())
	}
}

// The menu of the "+" opens beside the tabs, and a press on its button closes it
// again.
func TestPanelMenu(t *testing.T) {
	x, rp := openPanel(t, RPKindBrowser)
	plus := x.h.Tx().RpAddSurfaceTooltip()
	x.press(plus)
	if !rp.AddMenuOpen || !x.shows("Browser") {
		t.Fatalf("the menu does not open: %q", x.names())
	}
	x.press(plus)
	x.settle()
	if rp.AddMenuOpen {
		t.Fatal("its own button leaves the menu open")
	}
	x.press(plus)
	x.settle()
	x.press("Browser")
	x.settle()
	if rp.AddMenuOpen || len(rp.Surfaces) != 2 || rp.Surfaces[1].Kind != RPKindBrowser {
		t.Fatalf("open %v, tabs %v", rp.AddMenuOpen, rp.order())
	}
}

// The keys of a page in the browser work while a message is written, and not
// under something that lies over the window.
func TestBrowserKeys(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state func(h *fakeWorkspaceHost)
		want  []string
	}{
		{"writing", func(h *fakeWorkspaceHost) { h.composerFocused = true }, []string{"address", "reload"}},
		{"covered", func(h *fakeWorkspaceHost) { h.overlay = true }, nil},
		{"searching", func(h *fakeWorkspaceHost) { h.finding = true }, []string{"address", "reload", "find close"}},
	} {
		x, _ := openPanel(t, RPKindBrowser)
		x.do(func() { tc.state(x.h) })
		x.Key(ui.Cmd, ui.KeyL)
		x.Key(ui.Cmd, ui.KeyR)
		x.Key(0, ui.KeyEscape)
		if !slices.Equal(x.h.browserOps, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, x.h.browserOps, tc.want)
		}
	}
}

// A panel that is closed leaves its picture in the room that closes.
func TestClosedPanelLeavesItsPicture(t *testing.T) {
	x, _ := openPanel(t, RPKindBrowser)
	x.do(func() { x.mode = kit.MotionSnappy })
	x.settle()
	shows := func() bool {
		c := color.NRGBAModel.Convert(x.Image().At(1390, 500)).(color.NRGBA)
		return near(float32(c.R), 180) && near(float32(c.G), 170) && near(float32(c.B), 230)
	}
	if !shows() {
		t.Fatal("the page does not show")
	}
	x.do(func() { x.w.ToggleWorkspaceRightPanel(x.chat().ID) })
	x.Advance(32 * time.Millisecond)
	chat := x.box("chat one")
	if chat.W < 680 || chat.W > 1060 {
		t.Fatalf("on its way out the chat beside it is %v wide", chat.W)
	}
	if !shows() {
		t.Error("it is gone before its room has closed")
	}
	x.settle()
	if shows() {
		t.Fatal("it is still there")
	}
}

// The tab in front stays in sight as the panel gets narrower, and as its page
// gets a longer title.
func TestPanelTabInFrontStaysInSight(t *testing.T) {
	x, rp := openPanel(t, RPKindBrowser, RPKindBrowser, RPKindBrowser, RPKindBrowser, RPKindBrowser, RPKindBrowser)
	sees := func(when, name string) {
		t.Helper()
		for range 3 {
			x.Advance(200 * time.Millisecond)
			x.Frame()
		}
		add, tab := x.box(x.h.Tx().RpAddSurfaceTooltip()), x.box(name)
		if panel := rp.TabScroll; tab.W < 20 || tab.X+tab.W > add.X || panel.MaxX() > 2 && tab.X+tab.W < add.X-160 {
			t.Errorf("%s: the tab in front is at %v, the last of the room at %v", when, tab, add.X)
		}
	}
	x.ClickAt(middle(x.box("page 1")))
	x.Key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	if rp.ActiveSurfaceID != "tab-6" {
		t.Fatalf("in front is %s", rp.ActiveSurfaceID)
	}
	sees("at first", "page 6")
	x.Resize(1000, 800)
	sees("narrower", "page 6")
	x.do(func() { rp.Surfaces[5].Page = "page with a much longer title" })
	sees("with a longer title", "page with a much longer title")
}

// Of two tabs in a narrow panel the one in front keeps its name the longest,
// though its button to close takes some of the room.
func TestPanelTabInFrontKeepsItsName(t *testing.T) {
	x, rp := openPanel(t, RPKindBrowser, RPKindBrowser)
	x.do(func() { rp.Surfaces[0].Page, rp.Surfaces[1].Page = "127.0.0.1:8123", "Files" })
	x.ClickAt(middle(x.box("Files")))
	for _, width := range []float32{1000, 900, 800, 700} {
		x.Resize(width, 800)
		for range 3 {
			x.Advance(200 * time.Millisecond)
			x.Frame()
		}
		if name := x.box("Files"); name.W < 20 {
			t.Errorf("at %v the name of the tab in front is %v wide", width, name.W)
		}
	}
}
