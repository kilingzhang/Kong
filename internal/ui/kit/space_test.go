package kit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

func TestSpaceIsKnownInTheFrameThatLaysTheBoxOut(t *testing.T) {
	var half ui.Element
	wide := false
	seen := map[bool]int{}
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			ui.Box().Style(s.Width(live.Of(func() float32 {
				if wide {
					return 300
				}
				return 100
			})), s.NoShrink(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				space := Space()
				half = ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(func() float32 { return space().Width / 2 }), s.Width(func() float32 { return space().Width / 2 }))
				live.From(func() bool { return space().Width > 400 }, func(b bool) {
					seen[b]++
					ui.Box().Style(s.Width(10), s.Height(10))
				})
			})
		})
	}, 700, 300)
	defer tt.Close()
	tt.Frame()
	if b := half.LayoutBounds(); b.X != 400 || b.W != 300 {
		t.Fatalf("half of 600 stands at %v", b)
	}
	wide = true
	tt.Frame()
	if b := half.LayoutBounds(); b.X != 500 || b.W != 200 {
		t.Fatalf("half of 400 stands at %v", b)
	}
	tt.Resize(500, 300)
	if b := half.LayoutBounds(); b.X != 400 || b.W != 100 {
		t.Fatalf("half of 200 stands at %v", b)
	}
	if seen[true] != 1 || seen[false] != 2 {
		t.Fatalf("made anew %v times", seen)
	}
	if tt.FrameRequested() {
		t.Fatal("it goes on asking for frames")
	}
}
