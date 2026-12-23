package devices

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

type mobileCompactActionOpts struct {
	key      string
	p        kit.Palette
	label    string
	accent   bool
	danger   bool
	softFill bool
	disabled bool
	onClick  func()
}

func renderMobileCompactGhostAction(c *ui.Context, o mobileCompactActionOpts) ui.Element {
	fg := o.p.Text
	bg := ui.Color{}
	pressBg := o.p.Pressed
	hoverBg := o.p.Hover
	switch {
	case o.danger:
		fg = o.p.Danger
		if o.softFill {
			bg = o.p.Danger.Alpha(0.10)
		}
		pressBg = o.p.Danger.Alpha(0.18)
		hoverBg = o.p.Danger.Alpha(0.12)
	case o.accent:
		fg = o.p.Accent
		if o.softFill {
			bg = o.p.Accent.Alpha(0.12)
		}
		pressBg = o.p.Accent.Alpha(0.20)
		hoverBg = o.p.Accent.Alpha(0.12)
	default:
		fg = o.p.Muted
		if o.softFill {
			bg = o.p.Text.Alpha(0.06)
			fg = o.p.Text
		}
	}
	padX := float32(8)
	radius := float32(8)
	if o.softFill {
		padX = 11
		radius = 16
	}
	btn := ui.ButtonBase(c.Key(o.key)).Height(32).Padding(0, padX).Radius(radius).Center().Shrink(0).
		Label(o.label).Disabled(o.disabled)
	if btn.Pressed() {
		btn.Background(pressBg)
	} else if kit.TouchHover(c, btn) {
		btn.Background(hoverBg)
	} else if bg.A > 0 {
		btn.Background(bg)
	}
	if o.disabled {
		btn.Opacity(0.5)
	}
	kit.ApplyTouchPressScale(c, btn, 0.94, c.Preferences().ReduceMotion)
	btn.Children(func() {
		ui.Text(c, o.label).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
	})
	if o.onClick != nil {
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			o.onClick()
		})
	}
	return btn
}
