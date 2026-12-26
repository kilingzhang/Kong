package kit

import "github.com/egoist/mygo/ui"

// TooltipBeside shows text after anchor when the pointer rests on it, in the
// look of Element.Tooltip. In a column of buttons a tooltip over one of them
// would lie on the next.
func TooltipBeside(c *ui.Context, anchor ui.Element, text string) {
	if text == "" {
		return
	}
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		tip.AttachTo(anchor, ui.AnchorEnd, ui.AnchorStart).MarginStart(8)
		TooltipLook(c, tip)
		tip.Children(func() { ui.Text(c, text) })
	})
}
