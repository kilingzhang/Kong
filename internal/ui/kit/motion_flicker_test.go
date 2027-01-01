package kit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestShowLoadingLateWaits checks that a loading sign stays unseen until the
// loading lasts, and that one ending sooner starts its wait anew.
func TestShowLoadingLateWaits(t *testing.T) {
	loading := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(loading.Get, func() {
			ShowLoadingLate(ui.Box().Key("wait").Style(s.Width(40), s.Height(40), s.Background(s.RGB(255, 0, 0))))
		})
	}, 100, 100)
	shows := func() bool { p := tt.Image().RGBAAt(20, 20); return p.R > 200 && p.G < 60 }
	if shows() {
		t.Fatal("the loading sign shows at once")
	}
	tt.Advance(loadingShowsAfter / 2)
	loading.Set(false)
	tt.Frame()
	loading.Set(true)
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
