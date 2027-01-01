package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

const (
	pickerPanelFull = float32(440)
	pickerPanelEdge = float32(18)
	pickerPanelGap  = float32(6)
	// pickerPanelLeast holds what does not scroll in a picker and a row or two
	// of what does.
	pickerPanelLeast = float32(180)
)

// PickerPlace is where the panel of a picker stands: under its control, or
// above it where that has more room for it.
var PickerPlace = ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: pickerPanelGap, EdgeMargin: pickerPanelEdge - pickerPanelGap}

// StylePickerPanel gives the panel of a picker the look they share.
func StylePickerPanel(panel ui.Element, surf AgentSurfaceSpec, label string, width float32) {
	shadow := s.RGBA(15, 15, 22, 0.14)
	if IsDark() {
		shadow = s.RGBA(0, 0, 0, 0.44)
	}
	panel.Style(s.Direction(s.Vertical), s.Overflow(s.Clip), s.Width(width), s.Padding(0), s.Gap(0), s.Radius(10), s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder), s.Shadow(s.BoxShadow{X: 0, Y: 10, Blur: 28, Spread: -2, Color: shadow})).
		Label(label)
}

// PickerPanelRoom keeps a picker's panel, which stands at PickerPlace, under its
// control, where it leaves the message in view, or above it when less than
// least of it would fit there. It tells how high the panel may get.
func PickerPanelRoom(panel, anchor ui.Element, least func() float32) func() float32 {
	return pickerRoom(panel, func() pickerSpot { return pickerSpot{most: pickerHeight(anchor.LayoutBounds(), least())} })
}

// PickerPanelRoomOver does the same for a control inside a message box, and
// keeps what is being written in view: where the panel does not fit under the
// control it goes over the whole box, or stays under the control when there is
// more room, and scrolls. Where neither side has room it covers the box.
func PickerPanelRoomOver(panel, anchor, box ui.Element, least func() float32) func() float32 {
	return pickerRoom(panel, func() pickerSpot {
		at, over, least := anchor.LayoutBounds(), box.LayoutBounds(), least()
		above, below := over.Y-pickerPanelEdge, roomUnder(at)
		if below >= max(above, pickerPanelLeast) {
			least = min(least, below)
		}
		if below >= least || above < pickerPanelLeast {
			return pickerSpot{most: pickerHeight(at, least)}
		}
		return pickerSpot{most: min(pickerPanelFull, above), lift: at.Y - over.Y}
	})
}

// pickerSpot is how high a panel may get, and how much further up than its place
// it stands.
type pickerSpot struct{ most, lift float32 }

func pickerRoom(panel ui.Element, of func() pickerSpot) func() float32 {
	at := live.Of(of)
	panel.Style(s.Dynamic(func() s.Attr {
		spot := at()
		return s.Of(s.MaxHeight(spot.most), s.Y(-spot.lift))
	}))
	return func() float32 { return at().most }
}

// pickerHeight is how high a panel may get under a control at a place, or above
// it when less than least fits under it.
func pickerHeight(at ui.Rect, least float32) float32 {
	if below := roomUnder(at); below >= least {
		return min(pickerPanelFull, below)
	}
	return min(pickerPanelFull, max(least, at.Y-pickerPanelEdge))
}

func roomUnder(at ui.Rect) float32 {
	return ui.Current().Size().Get().Height - at.Y - at.H - pickerPanelEdge
}
