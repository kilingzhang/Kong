package kit

import "github.com/egoist/mygo/ui"

// TooltipLook gives a tip that is filled by hand the look of Element.Tooltip,
// and returns the color of its text.
func TooltipLook(c *ui.Context, tip ui.Element) ui.Color {
	t := c.Theme()
	fill, tone := t.Inverse, t.InverseText
	if fill.A == 0 {
		fill = t.Text
	}
	if tone.A == 0 {
		tone = t.Background
	}
	tip.MaxWidth(320).Padding(5, 8).Radius(6).Background(fill).TextColor(tone).FontSize(FontLabel).
		Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, .2))
	return tone
}
