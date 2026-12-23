package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestShowLoadingLateWaits checks that a loading sign stays unseen until the
// loading lasts, and that one ending sooner starts its wait anew.
func TestShowLoadingLateWaits(t *testing.T) {
	loading := true
	tt := ui.NewTester(func(c *ui.Context) {
		if loading {
			ShowLoadingLate(c, ui.Box(c.Key("wait")).Size(40, 40).Background(ui.RGB(255, 0, 0)))
		}
	}, 100, 100)
	shows := func() bool { p := tt.Image().RGBAAt(20, 20); return p.R > 200 && p.G < 60 }
	if shows() {
		t.Fatal("the loading sign shows at once")
	}
	tt.Advance(loadingShowsAfter / 2)
	loading = false
	tt.Frame()
	loading = true
	tt.Frame()
	tt.Advance(loadingShowsAfter * 3 / 4)
	if shows() {
		t.Fatal("the wait went on from the last loading")
	}
	tt.Advance(time.Second)
	if !shows() {
		t.Fatal("the loading sign never shows")
	}
}
