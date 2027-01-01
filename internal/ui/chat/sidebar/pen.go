package sidebar

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// pen draws the sidebar: what its views are made with. They are made anew when
// the look of the window changes.
type pen struct {
	ctl    *Controller
	t      *ui.Theme
	p      kit.Palette
	tx     locales.Messages
	surf   kit.AgentSurfaceSpec
	tones  kit.AgentSidebarTones
	states kit.SidebarSessionColors
	glass  bool
	// phone says that the list is the first page of the phone, and touch that
	// controls are sized for fingers.
	phone, touch, still bool
}

func (ctl *Controller) pen(p kit.Palette) *pen {
	t := kit.Theme()
	return &pen{
		ctl: ctl, t: t, p: p, tx: ctl.h.Tx(), surf: ctl.h.AgentSurfaces(t, p),
		tones: kit.AgentSidebarTextTones(t, p), states: kit.SidebarSessionStatusColors(t.Dark), glass: ctl.h.Material() == 0,
		phone: ctl.h.UsesPhoneSessionRoot(), touch: kit.UsesTouchControls(), still: kit.MotionContextDisabled(),
	}
}

// Styles that many elements share.
var (
	wide   = s.Width(s.Fill)
	stays  = s.NoShrink(true)
	gives  = s.Of(s.Shrink(1), s.MinWidth(0))
	takes  = s.Of(s.Grow(1), s.Shrink(1), s.MinWidth(0))
	middle = s.Align(s.Center)
	centre = s.Of(s.Align(s.Center), s.Justify(s.Center))
	digits = s.FontFeatures("tnum")
	fills  = s.Of(s.Position(s.Absolute), s.Insets(0))
)

// line is a text of one line, cut where the room ends.
func (d *pen) line[T ui.StringValue, C s.ColorValue](text T, size float32, weight int, color C) ui.Element {
	return ui.Text(text).Style(s.FontSize(size), s.FontWeight(s.Weight(weight)), s.TextColor(color), s.SingleLine(true), s.MinWidth(0))
}

// count is a number that rolls to the next one.
func (d *pen) count[C s.ColorValue](n func() int, size float32, weight int, color C) ui.Element {
	return kit.ApplyNumericRollTransition(d.line(live.Of(func() string { return strconv.Itoa(n()) }), size, weight, color).Style(digits, stays))
}

// lit has a button fill under the pointer and while it is pressed, and what is
// written on it stand out.
func (d *pen) lit[C s.ColorValue](btn ui.Element, rest C, over s.Color) ui.Element {
	return btn.Style(s.TextColor(rest), kit.Hovered(s.Background(over), s.TextColor(d.p.Text)), s.Pressed(s.Background(d.p.Pressed), s.TextColor(d.p.Text)))
}

// tapped answers a press of a control with a tick of the phone.
func tapped(fn func()) func() {
	return func() {
		kit.PlayTouchHapticSelection()
		fn()
	}
}
