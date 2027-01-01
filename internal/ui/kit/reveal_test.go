package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestRevealMovesWhatStandsUnderIt checks that what is under a Reveal goes down
// and comes back step by step, follows content that grows, and that content
// there from the start stands open at once.
func TestRevealMovesWhatStandsUnderIt(t *testing.T) {
	tall, still := ui.NewSignal(float32(0)), false
	draw := func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			Reveal("people", still, func() bool { return tall.Get() > 0 }, func() {
				ui.Box().Style(s.Width(20), s.Dynamic(func() s.Attr { return s.Height(tall.Get()) }))
			})
			ui.ButtonBase().Key("under").Style(s.Width(20), s.Height(20)).Label("under")
		})
	}
	tt := ui.NewTester(draw, 200, 200)
	at := func() float32 {
		t.Helper()
		info, ok := tt.AccessNamed("under")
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
	tall.Set(60)
	goes(60)
	tall.Set(100)
	goes(100)
	tall.Set(0)
	goes(0)

	still = true
	tt = ui.NewTester(draw, 200, 200)
	tt.Frame()
	tall.Set(60)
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
