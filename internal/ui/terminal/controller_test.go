package terminal

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestTerminalTouchAccessoryBar(t *testing.T) {
	if got := mobileCols(350, 8, false); got != 80 {
		t.Fatalf("expected minimum 80 cols when fit-screen disabled, got %d", got)
	}
	if got := mobileCols(350, 8, true); got != 43 {
		t.Fatalf("expected 43 cols in fit-screen mode, got %d", got)
	}
	if got := mobileCols(1200, 8, false); got != 150 {
		t.Fatalf("expected 150 cols on wide screen, got %d", got)
	}

	fh := newFakeHost()
	ctrl := New(fh)
	tx := fh.Tx()
	st := NewTouchState()
	if !st.FitScreenCols {
		t.Fatal("expected NewTouchState to default FitScreenCols=true for phone viewports")
	}
	type keyEvt struct {
		code rune
		mods vt.KeyMod
	}
	var keys []keyEvt
	var texts []string
	var pasted []string
	focusCount := 0
	dismissCount := 0

	act := touchBarActions{
		SendKey:  func(code rune, mods vt.KeyMod) { keys = append(keys, keyEvt{code: code, mods: mods}) },
		SendText: func(text string) { texts = append(texts, text) },
		Paste:    func(text string) { pasted = append(pasted, text) },
		Focus:    func() { focusCount++ },
		Dismiss:  func() { dismissCount++ },
	}
	tt := ui.NewTesterWith(func() {
		p := kit.Colors(true)
		ctrl.renderTouchAccessoryBar(p, &st, act)
	}, 390, 80, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: true})
	tt.Frame()

	// Sticky Ctrl + text input dispatches ('c', vt.ModCtrl) and clears Ctrl.
	if err := tt.Click(tx.TerminalKeyControl()); err != nil {
		t.Fatal(err)
	}
	if !st.Control {
		t.Fatal("expected sticky Ctrl active after tap")
	}
	st.dispatchTextInput("c", act.SendKey, act.SendText)
	if st.Control || len(keys) != 1 || keys[0].code != 'c' || keys[0].mods != vt.ModCtrl {
		t.Fatalf("unexpected sticky Ctrl dispatch: st=%+v keys=%+v", st, keys)
	}

	// Tap visible keys on 390pt viewport, then scroll horizontally across the accessory bar for trailing keys.
	tt.SetClipboard("ls -la")
	visibleKeys := []string{
		tx.TerminalKeyCtrlC(), tx.TerminalKeyCtrlD(),
	}
	for _, label := range visibleKeys {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
	}
	// Scroll ScrollHorizontal bar rightward (+dx) to reveal arrow/symbol/Paste/Cols/Dismiss keys.
	tt.MoveTo(ui.Point{X: 160, Y: 24})
	tt.Scroll(ui.Point{X: 160, Y: 24}, 270, 0)
	tt.Frame()
	for _, label := range []string{"↑", "↓", "←", "→", "/", "-", "|"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click scrolled key %q: %v", label, err)
		}
	}
	tt.MoveTo(ui.Point{X: 160, Y: 24})
	tt.Scroll(ui.Point{X: 160, Y: 24}, 300, 0)
	tt.Frame()
	for _, label := range []string{"~", tx.TerminalKeyPaste(), tx.TerminalKeyCols80(), tx.TerminalKeyDismissKB()} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click trailing key %q: %v", label, err)
		}
	}
	if st.FitScreenCols {
		t.Fatal("expected clicking TerminalKeyCols80 to switch FitScreenCols to false")
	}
	if err := tt.Click(tx.TerminalKeyColsFit()); err != nil {
		t.Fatalf("click toggle back %q: %v", tx.TerminalKeyColsFit(), err)
	}
	if !st.FitScreenCols {
		t.Fatal("expected clicking TerminalKeyColsFit to restore FitScreenCols to true")
	}
	// Tap pinned keyboard summon button on the right edge.
	beforeKB := focusCount
	if err := tt.Click(tx.TerminalInput()); err != nil {
		t.Fatalf("click pinned keyboard button %q: %v", tx.TerminalInput(), err)
	}
	if focusCount != beforeKB+1 {
		t.Fatalf("expected pinned keyboard button to request focus, got before=%d after=%d", beforeKB, focusCount)
	}
	if len(pasted) != 1 || pasted[0] != "ls -la" {
		t.Fatalf("expected paste action to receive clipboard text, got %+v", pasted)
	}
	if len(texts) != 4 || texts[0]+texts[1]+texts[2]+texts[3] != "/-|~" {
		t.Fatalf("expected literal symbol bar outputs '/-|~', got %v", texts)
	}
	if dismissCount != 1 {
		t.Fatalf("expected dismiss keyboard button to fire once, got %d", dismissCount)
	}
	if focusCount < len(visibleKeys) {
		t.Fatalf("expected key taps to return focus to terminal input, focusCount=%d", focusCount)
	}
}

func TestTerminalTakesAndLeavesTheKeyboard(t *testing.T) {
	ctrl := New(newFakeHost())
	v := ctrl.EnsureView("blk-ime")
	typed := ui.NewSignal("")
	tt := ui.NewTesterWith(func() {
		ui.Button("Summon").OnClick(v.RequestKeyboardFocus)
		ui.Button("Leave").KeepFocus().OnClick(func() { ctrl.BlurAllViews() })
		ui.TextInputBase(typed).Ref(&v.view).Style(s.Width(s.Fill), s.Height(20)).Label("Terminal")
	}, 390, 200, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	v.UnreadBell = true
	for range 2 {
		click("Summon")
		if !tt.Focused("Terminal") || v.UnreadBell {
			t.Fatal("the terminal did not take the keyboard")
		}
		click("Leave")
		if tt.Focused("Terminal") {
			t.Fatal("the terminal kept the keyboard")
		}
	}
	click("Summon")
	tt.Type("echo")
	if got := typed.Peek(); got != "echo" {
		t.Fatalf("typed %q", got)
	}
}

func TestMobileTerminalRowMetricsFitsEmoji(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		effLH, rowH := mobileRowMetrics("monospace", 13, 1.15)
		if effLH < 1.35 {
			t.Fatalf("expected expanded line height >= 1.35 for mobile readability, got %v", effLH)
		}
		emojiH := ui.ShapeText("Kong on \\ main[!?⇡]via 🐹 v1.27.3", s.Of(s.Font("monospace"), s.FontSize(13)), 0).Height
		if rowH < emojiH+4 {
			t.Fatalf("expected mobile rowH (%.2f) >= measured emoji prompt height (%.2f)+4", rowH, emojiH)
		}
	}, 390, 120, ui.TesterOptions{})
	tt.Frame()
}

func TestColorHelpersAndShellTheme(t *testing.T) {
	f := FontFromConfig(prefs.TerminalPreferences{FontFamily: "  Menlo  ", FontSize: 0, LineHeight: 0}, "Monaco")
	if f.Family != "Menlo, monospace" || f.Size != 13 || f.LineHeight != 1.15 || f.CellWidth != 1.0 {
		t.Fatalf("unexpected default font normalization: %+v", f)
	}
	fallback := s.Hex("#112233")
	if got := parseHexOr("", fallback); got != fallback {
		t.Fatalf("expected fallback for empty hex, got %+v", got)
	}
}

func TestHandleEventAndRemoteSessionIndex(t *testing.T) {
	fh := newFakeHost()
	fh.notifPrefs.Terminal = true
	fh.notifPrefs.Done.Enabled = true
	fh.blocks["blk-1"] = BlockMeta{BlockID: "blk-1", TerminalID: "t1"}
	ctrl := New(fh)
	v := ctrl.EnsureView("blk-1")
	v.TerminalID = "@remote1/t2"

	ctrl.HandleEvent(kongproto.Event{TerminalID: "t1", Kind: "cwd", Cwd: "/tmp/proj"})
	if fh.cwds["blk-1"] != "/tmp/proj" {
		t.Fatalf("expected cwd updated for matching block, got %q", fh.cwds["blk-1"])
	}
	ctrl.HandleEvent(kongproto.Event{TerminalID: "t1", Kind: "bell"})
	if !v.UnreadBell || len(fh.activities) != 1 || fh.activities[0].ID != "term-bell-t1" {
		t.Fatalf("expected unread bell + activity notice, unread=%v acts=%+v", v.UnreadBell, fh.activities)
	}
	fh.activities[0].OnAction()
	if fh.focusedSession != "t1" {
		t.Fatalf("expected activity callback to focus t1, got %q", fh.focusedSession)
	}

	ctrl.ApplyRemoteSessionIndex("remote1", []kongproto.SessionInfo{{ID: "@remote1/t2", Cwd: "/srv/app"}})
	if !v.HasInfo || fh.cwds["blk-1"] != "/srv/app" {
		t.Fatalf("expected remote index update to sync view info + cwd, hasInfo=%v cwd=%q", v.HasInfo, fh.cwds["blk-1"])
	}
}

// A command staged for a terminal waits for its shell, and the pane tells its
// server whether somebody can see it.
func TestTerminalPaneShowsWhatBecameOfIt(t *testing.T) {
	fh := newFakeHost()
	ctrl, tx := New(fh), fh.Tx()
	fh.blocks["blk"] = BlockMeta{BlockID: "blk", ServerID: "studio"}
	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(shown, func() {
			ctrl.RenderBlock(kit.Colors(false), func() BlockMeta { return fh.blocks["blk"] })
		})
	}, 480, 320)
	tt.Frame()
	v := ctrl.View("blk")
	if v == nil || v.shown != 1 || !strings.Contains(v.ErrMsg, "studio") || !tt.HasText(tx.TerminalErrorTitle()) {
		t.Fatalf("a computer that is not connected: %+v\n%s", v, tt.Texts())
	}
	v.ErrMsg, v.Attaching = "", true
	live.Changed()
	tt.Frame()
	if !tt.HasText(tx.TerminalConnecting()) || tt.HasText(tx.TerminalErrorTitle()) {
		t.Fatalf("while it connects: %s", tt.Texts())
	}
	v.HasInfo, v.Info = true, kongproto.SessionInfo{Exited: true, ExitCode: 3}
	live.Changed()
	tt.Frame()
	if !tt.HasText(tx.TerminalExitedWithCode("3")) || !tt.HasText(tx.TerminalRestartButton()) {
		t.Fatalf("once its shell is done: %s", tt.Texts())
	}
	shown.Set(false)
	tt.Frame()
	if v.shown != 0 {
		t.Fatalf("out of the window it is shown %d times", v.shown)
	}
}

func TestWebLinksFromAnotherMacsTerminalOpenThere(t *testing.T) {
	host := newFakeHost()
	host.blocks["term-remote"] = BlockMeta{BlockID: "term-remote", ServerID: "host:mac"}
	host.remote = map[string]bool{"term-remote": true}
	c := New(host)

	if !c.OpenLink("term-remote", "http://localhost:3000/") {
		t.Fatal("a web link from another Mac's terminal was left to this Mac's browser")
	}
	if len(host.browserOpens) != 1 || host.browserOpens[0] != [3]string{"term-remote", "host:mac", "http://localhost:3000/"} {
		t.Fatalf("opened %v", host.browserOpens)
	}

	host.blocks["term-local"] = BlockMeta{BlockID: "term-local"}
	if c.OpenLink("term-local", "https://example.com/") || len(host.browserOpens) != 1 {
		t.Fatal("a local terminal's web link no longer goes to the system browser")
	}
}

func TestFileLinksOpenOnTheTerminalsComputer(t *testing.T) {
	host := newFakeHost()
	host.blocks["term"] = BlockMeta{BlockID: "term", ServerID: "host:mac", Cwd: "/srv/site"}
	c := New(host)
	if !c.OpenLink("term", "file:///srv/site/main.go") || len(host.fileOpens) != 1 || host.fileOpens[0].ServerID != "host:mac" {
		t.Fatalf("opened %+v", host.fileOpens)
	}
}
