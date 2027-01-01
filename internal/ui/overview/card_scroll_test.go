package overview

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestOverviewCardScrollKeepsParentClick(t *testing.T) {
	clicks := 0
	scroll := ui.NewScrollState()
	view := func() {
		btn := ui.ButtonBase().Style(style.Width(style.Fill), style.Height(style.Fill)).Label("card")
		btn.OnClick(func() { clicks++ })
		btn.Children(func() {
			s := ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).TrackScroll(scroll)
			s.Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(2000)).
					IgnoreInput(true).
					Children(func() {
						ui.ButtonBase().Style(style.Width(120), style.Height(32)).Label("inner").OnClick(func() { t.Fatal("inner control took the click") })
					})
			})
		})
	}
	tt := ui.NewTester(view, 400, 400)
	tt.Frame()
	if err := tt.Click("card"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatalf("clicking a scroll child did not reach the card button: clicks=%d", clicks)
	}
	tt.Scroll(ui.Point{X: 200, Y: 200}, 0, 600)
	if scroll.Y() <= 0 {
		t.Fatalf("scroll child did not consume the wheel: %+v", scroll)
	}
	tt.Frame()
	clicks = 0
	tt.Scroll(ui.Point{X: 200, Y: 200}, 0, -300)
	tt.Frame()
	if clicks != 0 {
		t.Fatalf("wheel scrolling triggered the card click: clicks=%d", clicks)
	}
	if scroll.Y() >= 600 {
		t.Fatalf("wheel did not scroll back: %+v", scroll)
	}
}
