package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestRevealMovesWhatStandsUnderIt checks that what is under a Reveal goes down
// and comes back step by step, follows content that grows, and that content
// there from the start stands open at once.
func TestRevealMovesWhatStandsUnderIt(t *testing.T) {
	tall, still := float32(0), false
	draw := func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			var content func()
			if tall > 0 {
				content = func() { ui.Box(c).Size(20, tall) }
			}
			Reveal(c, "people", still, content)
			ui.ButtonBase(c.Key("under")).Size(20, 20).Label("under")
		})
	}
	tt := ui.NewTester(draw, 200, 200)
	at := func() float32 {
		t.Helper()
		info, ok := tt.Access("under")
		if !ok {
			t.Fatal("what stands under it is gone")
		}
		return info.Bounds.Y
	}
	goes := func(to float32) {
		t.Helper()
		from, between := at(), false
		// The content is laid out, and the next frame knows its height.
		tt.Frame()
		tt.Frame()
		for range 60 {
			tt.Advance(10 * time.Millisecond)
			y := at()
			if y < min(from, to)-3 || y > max(from, to)+3 {
				t.Fatalf("on the way from %v to %v it stands at %v", from, to, y)
			}
			between = between || y > min(from, to)+5 && y < max(from, to)-5
		}
		if y := at(); y != to || !between {
			t.Fatalf("it went from %v to %v, want %v, step by step (%v)", from, y, to, between)
		}
	}
	tt.Frame()
	tall = 60
	goes(60)
	tall = 100
	goes(100)
	tall = 0
	goes(0)

	still, tall = true, 60
	tt.Frame()
	tt.Frame()
	if y := at(); y != 60 {
		t.Fatalf("without motion it stands at %v, want 60 at once", y)
	}

	still = false
	tt = ui.NewTester(draw, 200, 200)
	tt.Frame()
	tt.Frame()
	if y := at(); y != 60 {
		t.Fatalf("content there from the start stands at %v, want 60 at once", y)
	}
}
