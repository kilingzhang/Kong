//go:build ios || android

package terminal

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestMobilePaneTerminalRowCoalescingAndTrim(t *testing.T) {
	em := vt.NewEmulator(24, 4)
	_, _ = em.WriteString("\x1b[?25lhello   \r\n") // without its cursor
	_, _ = em.WriteString("\x1b[31mred\x1b[0mblue\x1b[32mg\x1b[0m   \r\n")
	term := &PaneTerminal{vt: em}
	th := platformTheme(true)
	for i := range th.Palette {
		th.Palette[i] = terminalUIColor(ansi.BasicColor(i), th.Foreground)
	}

	row0 := term.row(0, th)
	if len(row0) != 1 || row0[0].text != "hello" {
		t.Fatalf("expected row 0 trimmed & coalesced into 1 span 'hello', got %+v", row0)
	}

	row1 := term.row(1, th)
	if len(row1) != 3 || row1[0].text != "red" || row1[1].text != "blue" || row1[2].text != "g" {
		t.Fatalf("expected row 1 coalesced into 3 styled spans [red blue g], got %+v", row1)
	}

	row2 := term.row(2, th)
	if len(row2) != 0 {
		t.Fatalf("expected all-blank row 2 trimmed to empty spans, got %+v", row2)
	}
}

func TestMobileTerminalNormalizeGlyphsAndWideSpacing(t *testing.T) {
	if got := normalizeMobileTerminalCellText("\ue0a0 \uf023 \ue0a1"); got != "ψ § L" {
		t.Fatalf("expected Menlo-safe glyphs 'ψ § L', got %q", got)
	}
	em := vt.NewEmulator(24, 2)
	_, _ = em.WriteString("[⇡] via 🐹 v1")
	term := &PaneTerminal{vt: em}
	th := platformTheme(true)
	spans := term.row(0, th)
	if len(spans) == 0 {
		t.Fatal("expected non-empty terminal row spans")
	}
	if !needsMobileTerminalWidePad("L") || !needsMobileTerminalWidePad("ψ") {
		t.Fatal("expected mapped Powerline runes L and ψ to request wide-cell trailing pad when cell.Width > 1")
	}
}

// Output draws again the rows it changed, and the grid tells its size to the
// program once it is laid out.
func TestPhoneTerminalShowsItsScreen(t *testing.T) {
	ctrl := New(newFakeHost())
	v := ctrl.EnsureView("blk")
	em := vt.NewEmulator(20, 4)
	em.SetScrollbackSize(100)
	term := &PaneTerminal{vt: em, done: make(chan struct{}), work: make(chan func(), 8), touch: NewTouchState()}
	v.Term, term.lastSize = term, kongproto.ResizeParams{}
	ctrl.host.(*fakeHost).desktopPlatform = false
	tt := ui.NewTesterWith(func() {
		ctrl.renderSurface(kit.Colors(true), v)
	}, 390, 600, ui.TesterOptions{Dark: true, Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	tt.Frame()
	if cols, rows := term.Size(); cols < 40 || rows < 20 {
		t.Fatalf("the grid is %d by %d", cols, rows)
	}
	write := func(text string) {
		term.mu.Lock()
		_, _ = em.WriteString(text)
		term.vtGen++
		term.mu.Unlock()
		term.show()
		tt.Frame()
	}
	write("$ ls\r\n\x1b[31mred\x1b[0m \x1b[7mreversed\x1b[0m \x1b[4munder\x1b[0m\r\n$ ")
	if !tt.HasText("$ ls") || !tt.HasText("red reversed under") {
		t.Fatalf("shows %q", tt.Texts())
	}
	testpreview.Save(t, "phone-terminal.png", tt)
	write(strings.Repeat("line\r\n", 60) + "last")
	if !tt.HasText("last") {
		t.Fatalf("it did not follow its end: %q", tt.Texts())
	}
	testpreview.Save(t, "phone-terminal-end.png", tt)
	term.Search("ls")
	live.Changed()
	tt.Frame()
	if !tt.HasText("$ ls") {
		t.Fatalf("the search did not go to its match: %q", tt.Texts())
	}
	testpreview.Save(t, "phone-terminal-search.png", tt)
	tt.FingerDown(ui.Point{X: 100, Y: 300})
	tt.FingerUp(ui.Point{X: 100, Y: 300})
	tt.Frame()
	if !v.view.Focused() {
		t.Fatal("a tap did not give it the keyboard")
	}
	tt.Type("x")
	if len(term.work) == 0 {
		t.Fatal("what is typed goes nowhere")
	}
}

// A terminal is given the keyboard as it is opened, before it is drawn or its
// shell runs, and takes it once it shows.
func TestNewTerminalTakesTheKeyboard(t *testing.T) {
	ctrl := New(newFakeHost())
	ctrl.MarkPendingFocus("blk", true)
	v := ctrl.EnsureView("blk")
	v.Term = &PaneTerminal{vt: vt.NewEmulator(20, 4), done: make(chan struct{}), work: make(chan func(), 8), touch: NewTouchState()}
	tt := ui.NewTester(func() {
		ctrl.RenderBlock(kit.Colors(true), func() BlockMeta { return BlockMeta{BlockID: "blk"} })
	}, 600, 400)
	tt.Frame()
	tt.Frame()
	if !v.view.Focused() || v.PendingFocus {
		t.Fatalf("it has the keyboard: %v, and still waits for it: %v", v.view.Focused(), v.PendingFocus)
	}
}
