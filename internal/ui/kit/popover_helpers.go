package kit

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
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

// AnchoredPopover presents an adaptive anchored popover on desktop/tablet or a bottom sheet on phones.
func AnchoredPopover(c *ui.Context, key string, anchor ui.Element, open *bool, width float32, surf AgentSurfaceSpec, build func()) {
	AnchoredCard{Key: key, Open: open, Width: width, Surface: surf}.Show(c, anchor, build)
}

// AnchoredCard is AnchoredPopover with a say in where it goes.
type AnchoredCard struct {
	Key     string
	Open    *bool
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
func (o AnchoredCard) Show(c *ui.Context, anchor ui.Element, build func()) {
	key, surf := o.Key, o.Surface
	PhonePopoverOrSheet(c, anchor, PhonePopoverSheetOpts{Key: key, Open: o.Open, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
		if sheet {
			ui.Scroll(c.Key(key + "-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 8, 0).Gap(4).Children(build)
			})
			return
		}
		panel.Margin(6, 0, 0, 0)
		if o.End {
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd)
		}
		if o.Above > 0 {
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, o.Above, 0)
		}
		_, winH := c.Size()
		panel.Width(o.Width).Radius(12).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24)).Children(func() {
			// A card that is taller than the window scrolls.
			ui.Scroll(c.Key(key + "-scroll")).FillWidth().MaxHeight(max(160, winH-24)).Children(func() {
				ui.Column(c).FillWidth().Padding(6).Gap(3).Children(build)
			})
		})
	})
}

// ThreadDetailsRowOpts configures styling and interaction feedback for thread-details action rows.
type ThreadDetailsRowOpts struct {
	Palette       Palette
	Surface       AgentSurfaceSpec
	Active        bool
	Disabled      bool
	DisableMotion bool
	MinHeight     float32
	OnHaptic      func()
}

// StyleThreadDetailsRow applies standard thread-details row sizing, hover/pressed states, and press animation.
func StyleThreadDetailsRow(c *ui.Context, btn ui.Element, opts ThreadDetailsRowOpts) {
	minH := opts.MinHeight
	if UsesTouchControls(c) {
		minH = max(minH, 44)
	}
	btn.MinHeight(minH).Padding(6, 10).Radius(9).Gap(10).AlignItems(ui.Center)
	if opts.Disabled {
		btn.Disabled(true).Opacity(0.48)
		return
	}
	if opts.Active {
		btn.Background(opts.Surface.RowSelected)
	} else if btn.Pressed() {
		btn.Background(opts.Palette.Pressed)
	} else if TouchHover(c, btn) {
		btn.Background(opts.Surface.RowHover)
	}
	ApplyTouchPressScale(c, btn, 0.985, opts.DisableMotion)
	if btn.Clicked() && opts.OnHaptic != nil {
		opts.OnHaptic()
	}
}
