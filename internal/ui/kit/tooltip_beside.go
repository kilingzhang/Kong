package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TooltipBeside shows text after anchor when the pointer rests on it, in the
// look of Element.Tooltip. In a column of buttons a tooltip over one of them
// would lie on the next.
func TooltipBeside[V ui.StringValue](anchor ui.Element, text V) {
	ui.TooltipBase(anchor, text, func(tip ui.Element) {
		TooltipLook(tip)
		tip.Children(func() { ui.Text(text) })
	})
	anchor.TooltipPlacement(ui.Placement{Side: ui.SideRight, Align: s.Start, Offset: 8})
}
