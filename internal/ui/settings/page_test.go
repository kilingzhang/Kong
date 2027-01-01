package settings

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// openPage is the page that is open, for a test that draws a part of it.
func (s *Controller) openPage() *page {
	at := s.currentPage()
	return &page{Controller: s, at: at, target: s.resolveTarget(at.target)}
}

// showPage draws the page that is open, without the frame around it.
func (s *Controller) showPage(p kit.Palette, card style.Color) {
	type shown struct {
		at     pageRef
		target string
	}
	ui.DynamicOn(live.Of(func() shown { pg := s.openPage(); return shown{pg.at, pg.target} }), func(shown) { s.openPage().render(p, card) })
}

// openPageTester shows the page that is open with room around it, on the ground
// it has in Settings.
func openPageTester(t *testing.T, host *fakeHost, s *Controller, width, height float32, room style.Attr, o ui.TesterOptions) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), room).Children(func() { s.showPage(p, card) })
		})
	}, width, height, o)
	t.Cleanup(tt.Close)
	tt.Frame()
	return tt
}
