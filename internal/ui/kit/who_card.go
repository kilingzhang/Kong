package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// What stands in the card about an agent, from its top down.
// RenderWhoHead is the top of the card: who it is and what it is there for.
func RenderWhoHead(p Palette, look WhoLook, name, about string) {
	ui.Row().Key("who").Style(s.Width(s.Fill), s.Padding(6, 8, 4, 8), s.Gap(11), s.Align(s.Center)).Children(func() {
		RenderWhoPicture(look, WhoCardSide)
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(name).Style(s.FontSize(FontReading), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Text))
			if about != "" {
				ui.Text(about).Style(s.FontSize(FontBody), s.LineHeight(1.4), s.TextColor(p.Muted), s.MinWidth(0))
			}
		})
	})
}

// RenderWhoHint is a quiet line at the top of a card, or above a group in it.
func RenderWhoHint(p Palette, text string) {
	ui.Box().Key("hint-"+text).Style(s.Width(s.Fill), s.Padding(5, 8, 3, 8)).Children(func() {
		ui.Text(text).Style(s.FontSize(FontLabel), s.LineHeight(1.4), s.TextColor(p.Muted), s.MinWidth(0))
	})
}

// RenderWhoField is something to set in the card, with what it is above.
func RenderWhoField(p Palette, label string, content func()) {
	ui.Column().Key("field-"+label).Style(s.Width(s.Fill), s.Padding(6, 8, 4, 8), s.Gap(6)).Children(func() {
		ui.Text(label).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(p.Text))
		content()
	})
}

// RenderWhoPart is something in the card that says itself what it is.
func RenderWhoPart(key string, content func()) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(6, 8, 4, 8)).Children(content)
}

// WhoPick is one of a few short choices that stand side by side in a card. On
// tells while it is the chosen one, and Off, when given, while it cannot be.
type WhoPick struct {
	Key, Label string
	On, Off    func() bool
	Run        func()
}

// RenderWhoPicks lays short choices out, with what they are about above.
func RenderWhoPicks(p Palette, label string, picks []WhoPick) {
	RenderWhoField(p, label, func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
			for _, k := range picks {
				k.render(p)
			}
		})
	})
}

func (k WhoPick) render(p Palette) {
	h, font := float32(28), FontBody
	if UsesTouchControls() || IsPhoneWorkspace() {
		h, font = 36, FontReading
	}
	on := live.Of(k.On)
	b := ui.ButtonBase().Key(k.Key).Style(s.Height(h), s.Padding(0, 11), s.Radius(h/2), s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0), s.MaxWidth(s.Percent(100))).Label(k.Label).Role(ui.RoleRadio).Checked(on)
	b.KeepFocus()
	if k.Off != nil {
		off := live.Of(k.Off)
		b.Disabled(off).Style(s.When(func() bool { return off() && !on() }, s.Opacity(.5)))
	}
	b.Style(s.TextColor(p.Text), s.BorderWidth(1), s.BorderColor(p.BorderStrong), Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Hover)),
		s.Checked(s.TextColor(p.AccentOnContainer), s.BorderColor(p.Accent), s.Background(p.Accent.Alpha(.08))))
	ApplyHoverColorTransition(b)
	ApplyTouchPressScale(b, .96, false)
	b.Children(func() {
		ui.Text(k.Label).Style(s.FontSize(font), s.FontWeight(s.Weight(WeightRegular)), s.When(on, s.FontWeight(s.Weight(WeightStrong))), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
	})
	BindTouchClick(b, func() {
		if !on() {
			k.Run()
		}
	})
}

// WhoAct is a line of a card that does something, or is one of a choice.
type WhoAct struct {
	Key        string
	Icon       IconRef
	Label, Sub string
	// On, for one of several, tells while it is the chosen one, and Off, when
	// given, while the line cannot be pressed.
	On, Off func() bool
	Danger  bool
	Run     func()
}

// Render draws the line.
func (r WhoAct) Render(p Palette) {
	row := ui.ButtonBase().Key(r.Key).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(WorkspaceControlSize(34)), s.Padding(6, 8), s.Radius(9), s.Gap(10), s.Align(s.Center), s.Justify(s.Start)).Label(r.Label).Description(r.Sub)
	row.KeepFocus()
	if r.On != nil {
		row.Role(ui.RoleMenuItemRadio).Checked(live.Of(r.On))
	}
	if r.Off != nil {
		row.Disabled(live.Of(r.Off))
	}
	row.Style(Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)), s.Disabled(s.Opacity(.275)))
	ApplyHoverColorTransition(row)
	tone := p.Text
	if r.Danger {
		tone = p.Danger
	}
	row.Children(func() {
		if r.Icon != (IconRef{}) {
			ui.Box().Style(s.Width(26), s.Height(26), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Text.Alpha(.06))).Children(func() { r.Icon.DrawView(14, p.Text, 0, false) })
		}
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
			ui.Text(r.Label).Style(s.FontSize(FontBody), s.LineHeight(1.35), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(tone), s.MinWidth(0))
			if r.Sub != "" {
				ui.Text(r.Sub).Style(s.FontSize(FontLabel), s.LineHeight(1.35), s.TextColor(p.Muted), s.MinWidth(0))
			}
		})
		if r.On != nil {
			live.Show(r.On, func() { CheckIcon.View(13, p.Accent).Style(s.NoShrink(true)) })
		}
	})
	BindTouchClick(row, r.Run)
}
