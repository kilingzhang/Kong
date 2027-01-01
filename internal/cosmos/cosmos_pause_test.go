package cosmos

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sky shows st over the whole window, and counts how often it is drawn: each
// time, it asks for its options.
func sky(st *DirectorState, draws *int, opts func() DrawOpts) {
	Show(ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)), Palette{}, st, func() DrawOpts {
		*draws++
		return opts()
	})
}

// TestPausedSkyHoldsStillWithoutFrames checks that a paused sky, as in a
// window the user is not working in, draws no frames of its own and resumes
// where it stopped instead of jumping ahead by the time it was paused.
func TestPausedSkyHoldsStillWithoutFrames(t *testing.T) {
	var st DirectorState
	paused := ui.NewSignal(false)
	draws := 0
	tt := ui.NewTester(func() {
		sky(&st, &draws, func() DrawOpts { return DrawOpts{SeedOverride: 7, Speed: 1, Paused: paused.Get()} })
	}, 640, 480)
	tt.Frame()
	tt.Advance(time.Second)
	if draws < 10 {
		t.Fatalf("a live sky drew %d times in a second, want it animating", draws)
	}

	paused.Set(true)
	tt.Advance(100 * time.Millisecond) // the frame that was asked for before
	elapsed := st.Elapsed()
	draws = 0
	tt.Advance(10 * time.Second)
	if draws != 0 {
		t.Fatalf("a paused sky drew %d frames in ten seconds, want none", draws)
	}
	if st.Elapsed() != elapsed {
		t.Fatalf("a paused sky advanced from %.3fs to %.3fs", elapsed, st.Elapsed())
	}

	paused.Set(false)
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

// TestSkyComesToRestWhenLeftAlone checks that a sky nobody touches slows down
// and stops drawing, and that a move, a word or a click wakes it where it
// stood.
func TestSkyComesToRestWhenLeftAlone(t *testing.T) {
	for name, mobile := range map[string]bool{"desktop": false, "phone": true} {
		t.Run(name, func(t *testing.T) {
			var st DirectorState
			var c *ui.Context
			draws := 0
			tt := ui.NewTester(func() {
				c = ui.Current()
				sky(&st, &draws, func() DrawOpts { return DrawOpts{SeedOverride: 7, Speed: 1, Mobile: mobile} })
			}, 640, 480)
			tt.Frame()
			st.ObserveDraft(c.Now(), 0, false)
			for range 60 {
				tt.Advance(time.Second)
			}
			draws = 0
			elapsed := st.Elapsed()
			tt.Advance(time.Minute)
			if draws != 0 || st.Elapsed() != elapsed {
				t.Fatalf("a sky left alone drew %d frames in a minute, want none", draws)
			}

			for what, touch := range map[string]func(){
				"the pointer moves": func() { st.RecordPointer(c.Now(), float32(20+st.RippleHead()), 30, true) },
				"a word is typed":   func() { st.ObserveDraft(c.Now(), st.lastDraftLen+1, mobile) },
				"the sky is hit":    func() { st.SummonStarfuryClick(c.Now(), 7, 60, 60) },
			} {
				st.pace, st.resting = 0, true
				tt.Frame()
				elapsed, draws = st.Elapsed(), 0
				touch()
				tt.Frame()
				if got := st.Elapsed() - elapsed; got > 0.1 {
					t.Fatalf("when %s the sky jumped ahead by %.2fs", what, got)
				}
				tt.Advance(2 * time.Second)
				if draws < 10 || st.Elapsed()-elapsed < 0.8 {
					t.Fatalf("when %s the sky drew %d frames in two seconds and moved %.2fs, want it awake", what, draws, st.Elapsed()-elapsed)
				}
			}
		})
	}
}
