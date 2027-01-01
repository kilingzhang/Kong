package toolcards

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// copies adds the button that copies text, if there is any.
func copies(actions []CardAction, tip, text string) []CardAction {
	if strings.TrimSpace(text) == "" {
		return actions
	}
	return append(actions, CardAction{Tooltip: tip, Copy: live.Just(text)})
}

// corner draws the buttons of a card in its top right corner, while the pointer is
// on it or always for a finger.
func (c card) corner(prep CardPrep) {
	switch {
	case len(prep.Actions) == 0:
	case prep.Sections:
		live.Show(func() bool { return !c.opened() }, func() { c.buttons(prep) })
	default:
		c.buttons(prep)
	}
}

func (c card) buttons(prep CardPrep) {
	touch := kit.UsesTouchControls()
	shown := func() bool { return touch || c.over() || c.st.copied.Get() }
	row := ui.Row().Style(s.Padding(1), s.Gap(1), s.Radius(6), s.Position(s.Absolute), s.Top(3), s.ZIndex(5),
		s.Background(c.ct.FloatBg), s.BorderWidth(.5), s.BorderColor(c.ct.Sep),
		s.Right(func() float32 {
			// Beside the scroll bar where there is one.
			if (prep.ScrollAlways || c.opened()) && c.st.scroll.MaxY() > 2 {
				return 10
			}
			return 4
		}),
		s.Opacity(func() float32 { return kit.BoolToFloat(shown()) }))
	if !touch {
		row.Style(s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(kit.IsDark(), .10, .05))}))
	}
	if !kit.MotionContextDisabled() {
		row.Style(s.Y(func() float32 { return 2 * (1 - kit.BoolToFloat(shown())) }),
			ui.Animate(&ui.Transition{Animation: kit.Sharing(kit.MotionMicroAnim(kit.MotionContextMode())), Opacity: true, Pose: true}))
	}
	row.Children(func() {
		for _, act := range prep.Actions {
			if act.Copy != nil {
				c.copyButton(act.Tooltip, act.Copy)
				continue
			}
			c.button(act.Label, act.Tooltip, func() {
				kit.PlayTouchHapticSelection()
				act.Open()
			}, func() { kit.ExternalOpenIcon.StandardView(s.Color{}) })
		}
	})
}

// copyButton copies what text tells, and shows a check mark for a moment.
func (c card) copyButton(tip string, text func() string) {
	c.button(tip, tip, func() { c.st.copy(text()) }, func() {
		kit.SwappingIcon(c.st.copied.Get, func() { kit.CopyIcon.StandardView(s.Color{}) }, func() { kit.CopiedIcon.StandardView(c.P.Success) })
	})
}

func (c card) button(label, tip string, press, icon func()) {
	size := float32(22)
	if kit.UsesTouchControls() {
		size = 36
	}
	btn := ui.ButtonBase().Label(label).Tooltip(tip).OnClick(press).Style(s.Width(size), s.Height(size), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.TextColor(c.Tones.Secondary), kit.Hovered(s.Background(c.P.Hover), s.TextColor(c.P.Text)), s.Pressed(s.Background(c.P.Pressed), s.TextColor(c.P.Text)))
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, .90, kit.MotionContextDisabled())
	btn.Children(icon)
}
