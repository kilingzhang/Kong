package devices

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type mobileCompactActionOpts struct {
	key      string
	p        kit.Palette
	label    string
	accent   bool
	danger   bool
	softFill bool
	disabled func() bool
	onClick  func()
}

func renderMobileCompactGhostAction(o mobileCompactActionOpts) ui.Element {
	fg := o.p.Text
	bg := s.Color{}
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
	btn := ui.ButtonBase().Key(o.key).Style(s.Height(32), s.Padding(0, padX), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		Label(o.label).Disabled(o.disabled)
	btn.Style(s.When(live.Of(func() bool { return bg.A > 0 }), s.Background(bg)))
	btn.Style(s.Hover(s.Background(hoverBg)))
	btn.Style(s.Pressed(s.Background(pressBg)))
	btn.Style(live.Style(func() s.Attr {
		if o.disabled() {
			return s.Opacity(0.5)
		}
		return s.Of()
	}))
	kit.ApplyTouchPressScale(btn, 0.94, kit.MotionContextDisabled())
	btn.Children(func() {
		ui.Text(o.label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(fg), s.SingleLine(true))
	})
	if o.onClick != nil {
		btn.OnClick(func() {
			kit.PlayTouchHapticSelection()
			o.onClick()
		})
	}
	return btn
}
