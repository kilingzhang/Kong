package workbench

import "github.com/egoist/mygo/ui"

// ComposerStyle is the card surface shared by desktop and phone composers.
type ComposerStyle struct {
	Radius      float32
	Background  ui.Color
	BorderWidth float32
	BorderColor ui.Color
	ShadowY     float32
	ShadowBlur  float32
	ShadowColor ui.Color
}

// ComposerActionStyle is the look of the send and stop buttons.
type ComposerActionStyle struct {
	Size   float32
	Radius float32

	SendBackground ui.Color
	SendPressed    ui.Color
	SendHover      ui.Color
	SendForeground ui.Color
	SendInset      bool
	SendLabel      string
	SendTooltip    string
	SendIcon       func(c *ui.Context, col ui.Color)

	StopBackground ui.Color
	StopBorder     ui.Color
	StopPressed    ui.Color
	StopHover      ui.Color
	StopForeground ui.Color
	StopLabel      string
	StopTooltip    string
	StopIcon       func(c *ui.Context, col ui.Color)
}

// ComposerActions renders the send and stop cluster.
type ComposerActions struct {
	ShowSend         bool
	Running          bool
	OnSend           func()
	OnStop           func()
	Style            ComposerActionStyle
	SendScale        float32
	SendPressedScale float32
	StopScale        float32
	StopPressedScale float32
	SendAlpha        float32
}

// Render draws the action cluster into the current context.
func (v *ComposerActions) Render(c *ui.Context) {
	s := v.Style
	if v.ShowSend {
		b := ui.ButtonBase(c.Key("composer-send")).Size(s.Size, s.Size).Radius(s.Radius).Center().Shrink(0).
			Background(s.SendBackground).Label(s.SendLabel).Tooltip(s.SendTooltip)
		if s.SendInset {
			b.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28))
		}
		if b.Pressed() {
			b.Background(s.SendPressed)
		} else if b.Hovered() {
			b.Background(s.SendHover)
		}
		scale := v.SendScale
		if b.Pressed() && v.SendPressedScale > 0 {
			scale = v.SendPressedScale
		}
		if scale > 0 && scale != 1 {
			b.Scale(scale, scale)
		}
		if v.SendAlpha > 0 && v.SendAlpha < 1 {
			b.Opacity(v.SendAlpha)
		}
		b.Children(func() {
			if s.SendIcon != nil {
				s.SendIcon(c, s.SendForeground)
			}
		})
		b.OnClick(func() {
			if v.OnSend != nil {
				v.OnSend()
			}
		})
	}
	if v.Running {
		b := ui.ButtonBase(c.Key("composer-stop")).Size(s.Size, s.Size).Radius(s.Radius).Center().Shrink(0).
			Background(s.StopBackground).Border(0.5, s.StopBorder).Label(s.StopLabel).Tooltip(s.StopTooltip)
		if b.Pressed() {
			b.Background(s.StopPressed)
		} else if b.Hovered() {
			b.Background(s.StopHover)
		}
		scale := v.StopScale
		if b.Pressed() && v.StopPressedScale > 0 {
			scale = v.StopPressedScale
		}
		if scale > 0 && scale != 1 {
			b.Scale(scale, scale)
		}
		b.Children(func() {
			if s.StopIcon != nil {
				s.StopIcon(c, s.StopForeground)
			}
		})
		b.OnClick(func() {
			if v.OnStop != nil {
				v.OnStop()
			}
		})
	}
}

// ComposerCard builds the composer's card surface. configure receives the
// card before its children, as ui.Local and drag-and-drop need.
func ComposerCard(c *ui.Context, style ComposerStyle, configure func(card ui.Element)) ui.Element {
	card := ui.Column(c).FillWidth().MinWidth(0).
		Radius(style.Radius).Clip().
		Background(style.Background).
		Border(style.BorderWidth, style.BorderColor).
		Shadow(0, style.ShadowY, style.ShadowBlur, 0, style.ShadowColor).
		Role(ui.RoleNone)
	if configure != nil {
		configure(card)
	}
	return card
}
