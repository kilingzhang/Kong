package kit

import "github.com/egoist/mygo/ui"

const (
	pickerPanelFull = float32(440)
	pickerPanelEdge = float32(18)
	pickerPanelGap  = float32(6)
	// pickerPanelLeast holds what does not scroll in a picker and a row or two
	// of what does.
	pickerPanelLeast = float32(180)
)

// StylePickerPanel gives the panel of a picker the look they share.
func StylePickerPanel(c *ui.Context, panel ui.Element, surf AgentSurfaceSpec, label string, width float32) {
	shadow := ui.RGBA(15, 15, 22, 0.14)
	if c.Theme().Dark {
		shadow = ui.RGBA(0, 0, 0, 0.44)
	}
	panel.Column().Clip().Width(width).Padding(0).Gap(0).Radius(10).
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).Shadow(0, 10, 28, -2, shadow).
		AttachEdgeMargin(10).Label(label)
}

// PlacePickerPanel puts a picker's panel under its control, where it leaves
// the message in view, or above it when less than least of it would fit there.
// It returns how high the panel may get.
func PlacePickerPanel(c *ui.Context, panel, anchor ui.Element, least float32) float32 {
	at := anchor.LayoutBounds()
	if below := roomUnder(c, at); below >= least {
		most := min(pickerPanelFull, below)
		panel.MaxHeight(most).Margin(pickerPanelGap, 0, 0, 0).AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart)
		return most
	}
	most := min(pickerPanelFull, max(least, at.Y-pickerPanelEdge))
	panel.MaxHeight(most).Margin(0, 0, pickerPanelGap, 0).AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart)
	return most
}

// PlacePickerPanelOver does the same for a control inside a message box, and
// keeps what is being written in view: where the panel does not fit under the
// control it goes over the whole box, or stays under the control when there is
// more room, and scrolls. Where neither side has room it covers the box.
func PlacePickerPanelOver(c *ui.Context, panel, anchor ui.Element, box ui.Rect, least float32) float32 {
	at := anchor.LayoutBounds()
	above, below := box.Y-pickerPanelEdge, roomUnder(c, at)
	if below >= max(above, pickerPanelLeast) {
		least = min(least, below)
	}
	if below >= least || above < pickerPanelLeast {
		return PlacePickerPanel(c, panel, anchor, least)
	}
	most := min(pickerPanelFull, above)
	panel.MaxHeight(most).Margin(0, 0, at.Y-box.Y+pickerPanelGap, 0).AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart)
	return most
}

func roomUnder(c *ui.Context, at ui.Rect) float32 {
	_, winH := c.Size()
	return winH - at.Y - at.H - pickerPanelEdge
}
