package terminal

import (
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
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
	tx := fh.Msg()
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
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(true)
		ctrl.renderTouchAccessoryBar(c, p, &st, act)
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
		tx.TerminalKeyCtrlC(), tx.TerminalKeyCtrlD(), "↑",
	}
	for _, label := range visibleKeys {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
	}
	// Scroll ScrollHorizontal bar rightward (+dx) to reveal arrow/symbol/Paste/Cols/Dismiss keys.
	tt.Move(160, 24)
	tt.Scroll(160, 24, 270, 0)
	tt.Frame()
	for _, label := range []string{"↓", "←", "→", "/", "-", "|"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click scrolled key %q: %v", label, err)
		}
	}
	tt.Move(160, 24)
	tt.Scroll(160, 24, 300, 0)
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

func TestTerminalRequestKeyboardFocusMultiFrame(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)
	v := ctrl.EnsureView("blk-ime")
	tx := fh.Msg()
	var typed string
	val := ""
	requestTap := false

	tt := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			if requestTap {
				requestTap = false
				v.RequestKeyboardFocus(c)
			}
			btn := ui.Button(c.Key("summon-kb"), "Summon")
			if btn.Clicked() {
				v.RequestKeyboardFocus(c)
			}
			ui.TextInputBase(c.Key("term-input"), &val).Bind(&v.viewHandle).FocusBind(&v.Staging.focusBind, true).
				FillWidth().Height(1).Opacity(0.01).Label(tx.TerminalInput()).
				OnChange(func() {
					typed += val
					val = ""
				})
			v.StepKeyboardFocus(c)
		})
	}, 390, 200, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.Frame()

	if err := tt.Click("Summon"); err != nil {
		t.Fatal(err)
	}
	// Frame 1 claims focus with wantShowKB active; Frame 2 re-focuses an already-focused TextInput and clears wantShowKB.
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	if !tt.Focused(tx.TerminalInput()) {
		t.Fatal("expected term-input to hold focus after RequestKeyboardFocus")
	}
	if v.Staging.wantShowKB {
		t.Fatal("expected wantShowKB to clear once term-input holds focus on Frame 2")
	}
	tt.Type("echo")
	tt.Frame()
	if typed != "echo" {
		t.Fatalf("expected typed characters to reach term-input, got %q", typed)
	}

	ctrl.BlurAllViews(nil)
	tt.Frame()
	if v.Staging.focusBind {
		t.Fatal("expected BlurAllViews to clear focusBind")
	}
	requestTap = true
	tt.Frame()
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	if !tt.Focused(tx.TerminalInput()) {
		t.Fatal("expected term-input to regain focus after BlurAllViews + RequestKeyboardFocus")
	}
}

func TestMobileTerminalRowMetricsFitsEmoji(t *testing.T) {
	tt := ui.NewTesterWith(func(c *ui.Context) {
		effLH, rowH := mobileRowMetrics(c, "monospace", 13, 1.15)
		if effLH < 1.35 {
			t.Fatalf("expected expanded line height >= 1.35 for mobile readability, got %v", effLH)
		}
		_, emojiH := c.MeasureText(0, ui.Span{Text: "Kong on \\ main[!?⇡]via 🐹 v1.27.3", Font: "monospace", Size: 13})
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
	fallback := ui.Hex("#112233")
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

func TestTerminalStepKeyboardFocusRetryCap(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)
	v := ctrl.EnsureView("blk-cap")
	steps := 0

	tt := ui.NewTesterWith(func(c *ui.Context) {
		// Intentionally render no TextInput bound to v.viewHandle so Focused(c) stays false.
		if v.PendingFocus || v.Staging.wantShowKB {
			steps++
		}
		v.StepKeyboardFocus(c)
	}, 320, 120, ui.TesterOptions{})

	v.PendingFocus = true
	for i := 0; i < 16; i++ {
		tt.Frame()
		tt.Advance(20 * time.Millisecond)
	}
	if v.Staging.wantShowKB || v.Staging.focusRetries != 0 {
		t.Fatalf("expected StepKeyboardFocus to stop retrying after cap, wantShowKB=%v retries=%d", v.Staging.wantShowKB, v.Staging.focusRetries)
	}
	if steps != 11 {
		t.Fatalf("expected 11 active StepKeyboardFocus attempts (0..10 retries), got %d", steps)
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
