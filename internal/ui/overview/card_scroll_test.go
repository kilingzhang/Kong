package overview

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestOverviewCardScrollKeepsParentClick(t *testing.T) {
	clicks := 0
	var scroll ui.ScrollState
	view := func(c *ui.Context) {
		btn := ui.ButtonBase(c).Fill().Label("card")
		btn.OnClick(func() { clicks++ })
		btn.Children(func() {
			s := ui.Scroll(c).Fill().TrackScroll(&scroll)
			s.Children(func() {
				ui.Column(c).FillWidth().Height(2000).
					IgnoreInput(true).
					Children(func() {
						ui.ButtonBase(c).Size(120, 32).Label("inner").OnClick(func() { t.Fatal("inner control took the click") })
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
	tt.Scroll(200, 200, 0, 600)
	if scroll.Y <= 0 {
		t.Fatalf("scroll child did not consume the wheel: %+v", scroll)
	}
	tt.Frame()
	clicks = 0
	tt.Scroll(200, 200, 0, -300)
	tt.Frame()
	if clicks != 0 {
		t.Fatalf("wheel scrolling triggered the card click: clicks=%d", clicks)
	}
	if scroll.Y >= 600 {
		t.Fatalf("wheel did not scroll back: %+v", scroll)
	}
}
