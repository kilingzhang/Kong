package kit

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Rows in a page that scrolls as a whole are made near what shows of it, and a
// highlight glides from one run of rows to another, under their text.
func TestNearRowsAreMadeNearWhatShows(t *testing.T) {
	const high, gap = float32(30), float32(2)
	made := 0
	rows := make([]int, 600)
	for i := range rows {
		rows[i] = i
	}
	chosen, scroll := ui.NewSignal(2), ui.NewScrollState()
	red := s.RGB(255, 0, 0)
	run := func(name string, from int) {
		NearRows(func() []int { return rows }, func(i int) int { return i }, high, gap, func(i int, _ func() int) {
			made++
			ui.OnCleanup(func() { made-- })
			HoldSelection(ui.Row().Style(s.Height(high), s.Width(s.Fill)), func() {
				ui.Show(func() bool { return chosen.Get() == from+i }, func() {
					ApplySharedSelectionMatch(ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Background(red)), "chosen")
				})
				ui.Box().Style(s.Width(20), s.Height(high), s.Background(s.RGB(0, 0, 255)))
				ui.Text(fmt.Sprint(name, i))
			})
		})
	}
	tt := ui.NewTester(func() {
		ui.ScrollView().TrackScroll(scroll).Style(s.Height(400), s.Width(s.Fill)).Children(func() {
			HoldSelection(ui.Column().Style(s.NoShrink(true)), func() {
				run("a", 0)
				run("b", 1000)
			})
		})
	}, 300, 400)
	near := func() {
		t.Helper()
		if made == 0 || made > 60 {
			t.Fatalf("%d rows are made at %v", made, scroll.Y())
		}
	}
	tt.Advance(time.Second)
	near()
	total := float32(len(rows))*(high+gap) - gap
	if got := scroll.MaxY(); got != 2*total-400 {
		t.Errorf("the page scrolls by %v, want %v", got, 2*total-400)
	}
	for range 5 {
		tt.Scroll(ui.Point{X: 100, Y: 100}, 0, 1700)
		tt.Advance(time.Second)
		near()
		if at := int(scroll.Y() / (high + gap)); !tt.HasText(fmt.Sprint("a", at+3)) {
			t.Fatalf("row %d that shows is not made", at+3)
		}
	}
	scroll.ScrollTo(0, total-200)
	tt.Advance(time.Second)
	chosen.Set(596)
	tt.Advance(time.Second)
	chosen.Set(1003)
	tt.Frame()
	between := false
	for range 12 {
		tt.Advance(16 * time.Millisecond)
		img := tt.Image()
		for y := 130; y < 270; y += 5 { // it goes from 74 to 296
			r, _, b, _ := img.At(200, y).RGBA()
			between = between || r > 0xc000 && b < 0x4000
			if r, _, b, _ := img.At(5, 150).RGBA(); r > 0x4000 || b < 0x8000 {
				t.Fatal("the highlight covers what is in the rows on its way")
			}
		}
	}
	if !between {
		t.Error("the highlight did not glide from one run of rows to the other")
	}
}
