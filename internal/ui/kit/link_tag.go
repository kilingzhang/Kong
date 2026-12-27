package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// LinkTag is the small tag beside a name that leads to something else, such as
// the task a schedule works on. tip says it in full.
func LinkTag(c *ui.Context, key string, p Palette, icon IconRef, name, tip string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Padding(1, 6).Radius(5).Gap(4).AlignItems(ui.Center).Shrink(0).
		Label(name).Tooltip(tip).Background(p.Text.Alpha(.06))
	if TouchHover(c, b) {
		b.Background(p.Text.Alpha(.10))
	}
	b.Children(func() {
		icon.DrawView(c, 11, p.Muted, sfsymbols.Medium, true).Shrink(0)
		ui.Text(c, name).FontSize(FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine().Ellipsis("…")
	})
	return b
}
