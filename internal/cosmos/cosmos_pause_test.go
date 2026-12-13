package cosmos

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestPausedSkyHoldsStillWithoutFrames checks that a paused sky, as in a
// window the user is not working in, draws no frames of its own and resumes
// where it stopped instead of jumping ahead by the time it was paused.
func TestPausedSkyHoldsStillWithoutFrames(t *testing.T) {
	var st DirectorState
	paused := false
	draws := 0
	tt := ui.NewTester(func(c *ui.Context) {
		p := paused
		ui.Box(c).Fill().Draw(func(pt *ui.Painter, box ui.Rect) {
			draws++
			Draw(pt, box, Palette{}, &st, DrawOpts{SeedOverride: 7, Speed: 1, Paused: p})
		})
	}, 640, 480)
	tt.Frame()
	tt.Advance(time.Second)
	if draws < 10 {
		t.Fatalf("a live sky drew %d times in a second, want it animating", draws)
	}

	paused = true
	tt.Frame()
	elapsed := st.Elapsed()
	draws = 0
	tt.Advance(10 * time.Second)
	if draws != 0 {
		t.Fatalf("a paused sky drew %d frames in ten seconds, want none", draws)
	}
	if st.Elapsed() != elapsed {
		t.Fatalf("a paused sky advanced from %.3fs to %.3fs", elapsed, st.Elapsed())
	}

	paused = false
	tt.Frame()
	if got := st.Elapsed(); got-elapsed > 0.1 {
		t.Fatalf("resuming jumped the sky ahead by %.2fs, want it to continue where it paused", got-elapsed)
	}
	draws = 0
	tt.Advance(time.Second)
	if draws < 10 {
		t.Fatalf("a resumed sky drew %d times in a second, want it animating again", draws)
	}
}
