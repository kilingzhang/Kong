package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TooltipLook gives a tip that is filled by hand the look of Element.Tooltip,
// and returns the color of its text.
func TooltipLook(tip ui.Element) s.Color {
	fill, tone := s.Palette.Inverse, s.Palette.InverseText
	if fill.A == 0 {
		fill = s.Palette.Text
	}
	if tone.A == 0 {
		tone = s.Palette.Background
	}
	tip.Style(s.MaxWidth(320), s.Padding(5, 8), s.Radius(6), s.Background(fill), s.TextColor(tone), s.FontSize(FontLabel), s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: 0, Color: s.RGBA(0, 0, 0, .2)}))
	return tone
}
