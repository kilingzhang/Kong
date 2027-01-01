package kit

import (
	"image/png"
	"os"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestBusyButtonKeepsItsWidth checks that a button that starts its work does
// not push aside what stands next to it.
func TestBusyButtonKeepsItsWidth(t *testing.T) {
	busy := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		p := Colors(c.Theme().Dark)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.ButtonBase().Key("save").Style(s.Height(26), s.Padding(0, 10), s.Gap(5), s.Align(s.Center), s.Justify(s.Center)).Label("Save").Children(func() {
				label := ui.Text("Save").Style(s.FontSize(12), s.SingleLine(true))
				SpinnerOverLabel(label, 12, p, busy.Get)
			})
		})
	}, 200, 60)
	tt.Frame()
	idle, ok := tt.AccessByRole(ui.RoleButton, "Save")
	if !ok {
		t.Fatal("no button")
	}
	before := tt.Image()
	busy.Set(true)
	tt.Frame()
	working, ok := tt.AccessByRole(ui.RoleButton, "Save")
	if !ok || working.Bounds != idle.Bounds {
		t.Fatalf("the busy button is at %v, was at %v", working.Bounds, idle.Bounds)
	}
	same := true
	for i, v := range tt.Image().Pix {
		same = same && before.Pix[i] == v
	}
	if same {
		t.Fatal("the button does not show that it is busy")
	}
}

// TestLongProblemStaysInsideNarrowContent checks that a long message on a
// phone wraps next to its buttons instead of pushing them out of view.
func TestLongProblemStaysInsideNarrowContent(t *testing.T) {
	const width, height = 340, 240
	for _, dark := range []bool{false, true} {
		tt := ui.NewTesterWith(func() {
			ui.Box().Key("page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(Colors(dark).Canvas)).Children(func() {
				ProblemOver{
					Key:     "problem",
					Message: "Studio could not reach dashboard.internal.example.com: the site did not answer in time, so the page may be out of date.",
					Action:  "Retry", OnAction: func() {}, Dismiss: "Dismiss", OnDismiss: func() {},
				}.Render()
			})
		}, width, height, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
		tt.Frame()
		if dir := os.Getenv("KONG_PROBLEM_DIR"); dir != "" {
			f, err := os.Create(dir + map[bool]string{false: "/long-light.png", true: "/long-dark.png"}[dark])
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"Retry", "Dismiss"} {
			b, ok := tt.AccessByRole(ui.RoleButton, name)
			if !ok || b.Bounds.X < 12 || b.Bounds.X+b.Bounds.W > width-12 || b.Bounds.Y+b.Bounds.H > height-12 {
				t.Fatalf("%s at %v, want it inside %dx%d", name, b.Bounds, width, height)
			}
		}
	}
}
