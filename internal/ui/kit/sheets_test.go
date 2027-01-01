package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// phoneSheetTester is a phone whose page can open a sheet with content.
func phoneSheetTester(t *testing.T, motion MotionMode, open *ui.Signal[bool], page func(sheet func()), content func()) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func() {
		InLook(func() {
			SetWorkspacePresentation(true, false, false)
			SetMotionContext(motion)
		}, func() {
			page(func() {
				p := Colors(IsDark())
				anchor := ui.ButtonBase().Style(s.Width(120), s.Height(44)).Label("Open")
				PhonePopoverOrSheet(anchor, PhonePopoverSheetOpts{Key: "sheet", Open: open, Title: "Sheet", SheetBg: p.SurfaceRaised, BorderCol: p.Border}, func(ui.Element, bool) { content() })
			})
		})
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}

// A page steps back as a sheet comes up over it, and stands as before once the
// sheet is gone, however it went.
func TestAPageStepsBackBehindASheet(t *testing.T) {
	content := func() { ui.Box().Style(s.Width(s.Fill), s.Height(220)) }
	for name, motion := range map[string]MotionMode{"moving": MotionSnappy, "still": MotionOff} {
		t.Run(name, func(t *testing.T) {
			open, there := ui.NewSignal(false), ui.NewSignal(true)
			var window *ui.Context
			tt := phoneSheetTester(t, motion, open, func(sheet func()) {
				window = ui.Current()
				ui.Show(there, sheet)
			}, content)
			settled := func(want float32, when string) {
				t.Helper()
				tt.Advance(time.Second)
				got := float32(-1)
				window.Do(func() { got = SheetsUp() })
				if got < want-.01 || got > want+.01 {
					t.Errorf("%s the sheet is up %.3f, want %.0f", when, got, want)
				}
			}
			settled(0, "at first")
			open.Set(true)
			settled(1, "opened,")
			tt.Key(0, ui.KeyEscape)
			settled(0, "after Escape")
			if open.Peek() {
				t.Error("Escape left the sheet open")
			}
			open.Set(true)
			settled(1, "opened again,")
			there.Set(false)
			settled(0, "without what opened it")
		})
	}
}

// A finger pulls a sheet away by its head, and scrolls or presses what is below
// that.
func TestASheetIsPulledAwayByItsHead(t *testing.T) {
	open := ui.NewSignal(true)
	tt := phoneSheetTester(t, MotionOff, open, func(sheet func()) { sheet() }, func() {
		ui.ButtonBase().Style(s.Width(s.Fill), s.Height(32)).Label("Head")
		ui.Column().Style(s.Width(s.Fill), s.PaddingTop(80)).Children(func() {
			ui.ButtonBase().Style(s.Width(s.Fill), s.Height(180)).Label("Body")
		})
	})
	pull := func(x, y, by float32) {
		tt.FingerDown(ui.Point{X: x, Y: y})
		for i := range 8 {
			tt.Advance(20 * time.Millisecond)
			tt.FingerMove(ui.Point{X: x, Y: y + by*float32(i+1)/8})
		}
		tt.FingerUp(ui.Point{X: x, Y: y + by})
		tt.Advance(time.Second)
	}
	at := func(label string) ui.Rect {
		t.Helper()
		b, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("the sheet has no %q: %q", label, tt.Texts())
		}
		return b.Bounds
	}
	body := at("Body")
	if pull(body.X+body.W/2, body.Y+body.H/2, 200); !open.Peek() {
		t.Fatal("a pull at its content put the sheet away")
	}
	head := at("Head")
	if pull(head.X+head.W/2, max(12, head.Y-12), 220); open.Peek() {
		t.Fatal("a pull at its head left the sheet open")
	}
}

// A dialog under a finger opens without the keyboard, also where a text field is
// the first thing in it. A tap beside the field puts it away again, and the Tab
// key of a real keyboard still gets there.
func TestASheetLeavesItsFieldAlone(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height float32
		sheet         bool
	}{{"phone", 390, 844, true}, {"tablet", 1024, 768, false}} {
		t.Run(tc.name, func(t *testing.T) {
			open := ui.NewSignal(true)
			var field ui.Element
			var panel ui.Element
			var window *ui.Context
			tt := ui.NewTesterWith(func() {
				window = ui.Current()
				InLook(func() {
					SetWorkspacePresentation(tc.sheet, false, false)
					SetMotionContext(MotionOff)
				}, func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
					Dialog(open, DialogOpts{Key: "search", Title: "Search", Width: 540, Shut: func() { open.Set(false) }}, func(el ui.Element, room DialogRoom) {
						if panel = el; room.Sheet != tc.sheet {
							t.Errorf("it is a sheet: %v", room.Sheet)
						}
						el.Children(func() {
							field = ui.TextInputBase(ui.NewSignal("")).Label("Words").Style(s.Width(s.Fill), s.Height(40))
							ui.Box().Style(s.Width(s.Fill), s.Height(120))
						})
					})
				})
			}, tc.width, tc.height, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
			t.Cleanup(tt.Close)
			writes := func(want bool, when string) {
				t.Helper()
				tt.Frame()
				var got bool
				window.Do(func() { got = field.Focused() })
				if got != want {
					t.Fatalf("%s the field has the keyboard: %v", when, got)
				}
			}
			writes(false, "at first")
			if err := tt.Click("Words"); err != nil {
				t.Fatal(err)
			}
			writes(true, "after a tap on it")
			b := panel.LayoutBounds()
			tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H - 24})
			writes(false, "after a tap beside it")
			tt.Key(0, ui.KeyTab)
			writes(true, "after Tab")
		})
	}
}
