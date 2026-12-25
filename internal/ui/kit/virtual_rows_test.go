package kit

import (
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Scrolling up through rows that are not as tall as expected moves the text by
// what was scrolled, and draws only the rows around the view.
func TestVirtualChunksKeepTheReadersPlace(t *testing.T) {
	const total, step = 600, 70
	scroll := &ui.ScrollState{}
	drawn := 0
	tt := ui.NewTesterWith(func(c *ui.Context) {
		drawn = 0
		ui.Scroll(c.Key("s")).TrackScroll(scroll).Fill().Children(func() {
			RenderVirtualChunks(c, VirtualChunkOpts{
				CacheKey: "rows", KeySig: "one", Total: total, ChunkSize: 8,
				Scroll: scroll, ViewH: 400, Overscan: 200, FillWidth: true,
				EstRowH: func(int) float32 { return 30 },
				RenderRow: func(i int) {
					drawn++
					ui.Box(c.Key(fmt.Sprintf("r%d", i))).FillWidth().Height(20 + float32(i%4)*15).Children(func() {
						ui.Text(c, fmt.Sprintf("row %d", i))
					})
				},
			})
		})
	}, 400, 400, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	tt.Frame()
	scroll.Y = scroll.MaxY / 2
	for range 4 {
		tt.Frame()
	}
	places := func() map[int]float32 {
		out := map[int]float32{}
		for i := range total {
			if r, ok := tt.Find(fmt.Sprintf("row %d", i)); ok && r.Y > 0 && r.Y < 400 {
				out[i] = r.Y
			}
		}
		return out
	}
	before := places()
	for i := range 60 {
		tt.Scroll(200, 200, 0, -step)
		tt.Frame()
		now, shared := places(), 0
		for row, was := range before {
			if is, ok := now[row]; ok {
				shared++
				if d := is - was - step; math.Abs(float64(d)) > 1.5 {
					t.Fatalf("step %d: row %d moved %.1f points too far", i, row, d)
				}
			}
		}
		if shared == 0 {
			t.Fatalf("step %d: nothing of the view before is left", i)
		}
		if drawn > 80 {
			t.Fatalf("step %d: %d rows drawn", i, drawn)
		}
		before = now
	}
}
