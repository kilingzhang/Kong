package workbench

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// ComposerStyle is the card surface shared by desktop and phone composers.
type ComposerStyle struct {
	Radius      float32
	Background  s.Color
	BorderWidth float32
	BorderColor s.Color
	Shadow      s.BoxShadow
}

// ComposerActionStyle is the look of the send and stop buttons.
type ComposerActionStyle struct {
	Size   float32
	Radius float32

	SendBackground s.Color
	SendPressed    s.Color
	SendHover      s.Color
	SendForeground s.Color
	SendInset      bool
	SendLabel      func() string
	SendTooltip    func() string
	SendIcon       func(col s.Color)

	StopBackground s.Color
	StopBorder     s.Color
	StopPressed    s.Color
	StopHover      s.Color
	StopForeground s.Color
	StopLabel      string
	StopTooltip    string
	StopIcon       func(col s.Color)
}

// ComposerActions renders the send and stop cluster of an agent at work.
type ComposerActions struct {
	ShowSend func() bool
	OnSend   func()
	OnStop   func()
	Style    ComposerActionStyle
}

const (
	sendPressedScale = 0.94
	stopPressedScale = 0.96
)

// Render draws the cluster. Send comes in softly as there is something to send,
// and both give way under the pointer.
func (v *ComposerActions) Render() {
	look := v.Style
	live.Show(v.ShowSend, func() {
		b := actionButton("composer-send", look, sendPressedScale, s.Background(look.SendBackground),
			s.Background(look.SendHover), s.Background(look.SendPressed)).
			Label(look.SendLabel).Tooltip(look.SendTooltip).OnClick(v.OnSend)
		if look.SendInset {
			b.Style(s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.28), Inset: true}))
		}
		if !kit.MotionContextDisabled() {
			b.Style(s.Enter(s.Opacity(0.72), s.Scale(0.94)))
		}
		b.Children(func() { look.SendIcon(look.SendForeground) })
	})
	actionButton("composer-stop", look, stopPressedScale,
		s.Of(s.Background(look.StopBackground), s.BorderWidth(0.5), s.BorderColor(look.StopBorder)),
		s.Background(look.StopHover), s.Background(look.StopPressed)).
		Label(look.StopLabel).Tooltip(look.StopTooltip).OnClick(v.OnStop).
		Children(func() { look.StopIcon(look.StopForeground) })
}

// actionButton is a round button of the cluster, which shrinks to scale while
// it is pressed unless nothing moves.
func actionButton(key string, look ComposerActionStyle, scale float32, rest, hover, pressed s.Attr) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Width(look.Size), s.Height(look.Size), s.Radius(look.Radius),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), rest)
	if kit.MotionContextDisabled() {
		return b.Style(s.Hover(hover), s.Pressed(pressed))
	}
	return b.Style(s.Hover(hover), s.Pressed(pressed, s.Scale(scale)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.PixelEaseOut}, Pose: true, Opacity: true}))
}

// ComposerCard builds the composer's card surface. configure receives the
// card before its children, as drag and drop needs it.
func ComposerCard(style ComposerStyle, configure func(card ui.Element)) ui.Element {
	card := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(style.Radius), s.Overflow(s.Clip),
		s.Background(style.Background), s.BorderWidth(style.BorderWidth), s.BorderColor(style.BorderColor),
		s.Shadow(style.Shadow)).
		Role(ui.RoleNone)
	if configure != nil {
		configure(card)
	}
	return card
}
