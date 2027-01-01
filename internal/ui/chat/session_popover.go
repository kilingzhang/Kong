package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// sessionPopoverPlace is where the popover of a button under or in the chat
// goes: over it.
var sessionPopoverPlace = ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6, EdgeMargin: 10}

// sessionPopover gives panel the look of such a popover.
func (l look) sessionPopover(panel ui.Element, width float32) {
	shade, light := kit.MapBoolFloat(l.T.Dark, 0.34, 0.16), kit.MapBoolFloat(l.T.Dark, 0.14, 0.85)
	surf := l.surf()
	panel.Style(
		s.Direction(s.Vertical), s.Width(width), s.MaxWidth(s.Percent(94)), s.Padding(12), s.Gap(10), s.Radius(16), s.Overflow(s.Clip),
		s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder), s.Shadow(s.BoxShadow{Y: 12, Blur: 34, Color: s.RGBA(0, 0, 0, shade)}),
	).Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, s.RGBA(255, 255, 255, light), 0.45)
	})
}
