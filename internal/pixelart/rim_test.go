package pixelart

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestRimLeavesThePanelItsShadow: the light inside the edge of a panel does not
// take the place of the shadow that the panel casts.
func TestRimLeavesThePanelItsShadow(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, contrast := range []bool{false, true} {
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(30), s.Background(s.Hex("#808080"))).Children(func() {
					ui.Box().Style(s.Width(100), s.Height(40), s.Background(s.Hex("#808080")),
						CrystalRim(dark, contrast, Palette{}, .5, s.BoxShadow{Y: 6, Blur: 12, Color: s.RGBA(0, 0, 0, .5)}))
				})
			}, 160, 120)
			if r, _, _, _ := tt.Image().At(80, 74).RGBA(); r>>8 > 0x70 {
				t.Errorf("dark %v, high contrast %v: no shadow under the panel, its ground is %#x", dark, contrast, r>>8)
			}
		}
	}
}
