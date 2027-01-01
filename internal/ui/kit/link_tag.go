package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// LinkTag is the small tag beside a name that leads to something else, such as
// the task a schedule works on. tip says it in full.
func LinkTag(key string, p Palette, icon IconRef, name, tip string) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Padding(1, 6), s.Radius(5), s.Gap(4), s.Align(s.Center), s.NoShrink(true), s.Background(p.Text.Alpha(.06)), Hovered(s.Background(p.Text.Alpha(.10)))).Label(name).Tooltip(tip)
	b.Children(func() {
		icon.DrawView(11, p.Muted, sfsymbols.Medium, true).Style(s.NoShrink(true))
		ui.Text(name).Style(s.FontSize(FontCaption), s.TextColor(p.Muted), s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"))
	})
	return b
}
