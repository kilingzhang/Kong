package pixelart

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A progress bar follows what it shows, gliding there or, where nothing moves,
// at once.
func TestProgressBarFollowsItsShare(t *testing.T) {
	for _, still := range []bool{false, true} {
		share := ui.NewSignal(float32(0))
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Width(200), s.Height(6)).Children(func() {
				RenderDitherProgressBar(DitherProgressBarSpec{Key: "bar", Height: 6, Frac: share.Get, OverridePrimary: s.Hex("#ff0000"), DisableMotion: still})
			})
		}, 200, 6)
		empty := tt.Image()
		share.Set(1)
		tt.Frame()
		soon := tt.Image()
		tt.Advance(time.Second)
		full := tt.Image()
		if imagesEqual(empty, full) {
			t.Errorf("still %v: the bar never filled", still)
		}
		if there := imagesEqual(soon, full); there != still {
			t.Errorf("still %v: full at once = %v", still, there)
		}
	}
}
