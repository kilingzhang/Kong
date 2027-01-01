package kit

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// FormatCompactTokenCount formats a token count compactly (e.g., 1.2k, 12k, 1.5M).
func FormatCompactTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

// ParseTokenCount reads a number of tokens as a user writes it: 500000,
// 500,000, 500k, 1.5M, or 50 万.
func ParseTokenCount(text string) (int64, bool) {
	s := strings.ToLower(strings.NewReplacer(",", "", "，", "", " ", "", "_", "").Replace(strings.TrimSpace(text)))
	s = strings.TrimSuffix(strings.TrimSuffix(s, "tokens"), "token")
	times := 1.0
	for _, unit := range []struct {
		sign string
		is   float64
	}{{"k", 1e3}, {"千", 1e3}, {"万", 1e4}, {"m", 1e6}, {"亿", 1e8}} {
		if cut, ok := strings.CutSuffix(s, unit.sign); ok {
			s, times = cut, unit.is
			break
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if n = math.Round(n * times); err != nil || !(n >= 1 && n <= 1e15) {
		return 0, false
	}
	return int64(n), true
}

// AnchoredPopover shows a card under anchor while open holds, or on a phone a
// sheet from the bottom. build fills it each time it opens.
func AnchoredPopover(key string, anchor ui.Element, open *ui.Signal[bool], width float32, surf AgentSurfaceSpec, build func()) {
	AnchoredCard{Key: key, Open: open, Width: width, Surface: surf}.Show(anchor, build)
}

// AnchoredCard is AnchoredPopover with a say in where it goes.
type AnchoredCard struct {
	Key     string
	Open    *ui.Signal[bool]
	Width   float32
	Surface AgentSurfaceSpec
	// Above, when set, has it stand as far over the anchor where there is
	// room: what is under the anchor, as a message being written, stays in
	// view.
	Above float32
	// End lines the card up with the end of the anchor instead of its start.
	End bool
}

// Show presents the card at anchor.
func (o AnchoredCard) Show(anchor ui.Element, build func()) {
	key, surf := o.Key, o.Surface
	place := ui.Placement{Side: ui.SideBottom, Align: style.Start, Offset: 6}
	if o.End {
		place.Align = style.End
	}
	if o.Above > 0 {
		place.Side, place.Offset = ui.SideTop, o.Above
	}
	PhonePopoverOrSheet(anchor, PhonePopoverSheetOpts{Key: key, Open: o.Open, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, Place: place}, func(panel ui.Element, sheet bool) {
		if sheet {
			ui.ScrollView().Key(key+"-sheet-scroll").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 8, 0), style.Gap(4)).Children(build)
			})
			return
		}
		panel.Style(style.Width(o.Width), style.Radius(12), style.Background(surf.PopoverBg), style.BorderWidth(1), style.BorderColor(surf.PopoverBorder), style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: 0, Color: style.RGBA(0, 0, 0, 0.24)})).Children(func() {
			// A card that is taller than the window scrolls.
			room := ui.Current().Size()
			ui.ScrollView().Key(key+"-scroll").Style(style.Width(style.Fill), style.MaxHeight(func() float32 { return max(160, room.Get().Height-24) })).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Gap(3)).Children(build)
			})
		})
	})
}

// ThreadDetailsRowOpts configures styling and interaction feedback for thread-details action rows.
type ThreadDetailsRowOpts struct {
	Palette Palette
	Surface AgentSurfaceSpec
	// Active and Disabled, when given, tell while the row is the chosen one
	// and while it cannot be pressed.
	Active, Disabled func() bool
	MinHeight        float32
	OnHaptic         func()
}

// StyleThreadDetailsRow applies standard thread-details row sizing, hover/pressed states, and press animation.
func StyleThreadDetailsRow(btn ui.Element, opts ThreadDetailsRowOpts) {
	minH := opts.MinHeight
	if UsesTouchControls() {
		minH = max(minH, 44)
	}
	btn.Style(style.MinHeight(minH), style.Padding(6, 10), style.Radius(9), style.Gap(10), style.Align(style.Center),
		style.Hover(style.Background(opts.Surface.RowHover)), style.Pressed(style.Background(opts.Palette.Pressed)), style.Disabled(style.Opacity(0.24)))
	if opts.Active != nil {
		btn.Style(Holds(opts.Active, style.Background(opts.Surface.RowSelected)))
	}
	if opts.Disabled != nil {
		btn.Disabled(live.Of(opts.Disabled))
	}
	ApplyTouchPressScale(btn, 0.985, false)
	if opts.OnHaptic != nil {
		tapHaptic(btn, opts.OnHaptic)
	}
}
