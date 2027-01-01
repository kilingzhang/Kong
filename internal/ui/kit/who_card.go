package kit

import "github.com/egoist/mygo/ui"

// What stands in the card about an agent, from its top down.

// RenderWhoHead is the top of the card: who it is and what it is there for.
func RenderWhoHead(c *ui.Context, p Palette, look WhoLook, name, about string) {
	ui.Row(c.Key("who")).FillWidth().Padding(6, 8, 4, 8).Gap(11).AlignItems(ui.Center).Children(func() {
		RenderWhoPicture(c, look, WhoCardSide)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(FontReading).FontWeight(WeightStrong).TextColor(p.Text)
			if about != "" {
				ui.Text(c, about).FontSize(FontBody).LineHeight(1.4).TextColor(p.Muted).MinWidth(0)
			}
		})
	})
}

// RenderWhoHint is a quiet line at the top of a card, or above a group in it.
func RenderWhoHint(c *ui.Context, p Palette, text string) {
	ui.Box(c.Key("hint-"+text)).FillWidth().Padding(5, 8, 3, 8).Children(func() {
		ui.Text(c, text).FontSize(FontLabel).LineHeight(1.4).TextColor(p.Muted).MinWidth(0)
	})
}

// RenderWhoField is something to set in the card, with what it is above.
func RenderWhoField(c *ui.Context, p Palette, label string, content func()) {
	ui.Column(c.Key("field-"+label)).FillWidth().Padding(6, 8, 4, 8).Gap(6).Children(func() {
		ui.Text(c, label).FontSize(FontLabel).FontWeight(WeightMedium).TextColor(p.Text)
		content()
	})
}

// RenderWhoPart is something in the card that says itself what it is.
func RenderWhoPart(c *ui.Context, key string, content func()) {
	ui.Column(c.Key(key)).FillWidth().Padding(6, 8, 4, 8).Children(content)
}

// WhoPick is one of a few short choices that stand side by side in a card.
type WhoPick struct {
	Key, Label string
	On, Off    bool
	Run        func()
}

// RenderWhoPicks lays short choices out, with what they are about above.
func RenderWhoPicks(c *ui.Context, p Palette, label string, picks []WhoPick) {
	RenderWhoField(c, p, label, func() {
		ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
			for _, k := range picks {
				k.render(c, p)
			}
		})
	})
}

func (k WhoPick) render(c *ui.Context, p Palette) {
	h, font := float32(28), FontBody
	if UsesTouchControls(c) || IsPhoneWorkspace(c) {
		h, font = 36, FontReading
	}
	b := ui.ButtonBase(c.Key(k.Key)).Height(h).Padding(0, 11).Radius(h / 2).Center().MinWidth(0).MaxWidthPercent(100).Label(k.Label).Role(ui.RoleRadio).Checked(k.On).Disabled(k.Off)
	b.KeepFocus()
	tone, line, weight := p.Text, p.BorderStrong, WeightRegular
	switch {
	case k.On:
		tone, line, weight = p.AccentOnContainer, p.Accent, WeightStrong
		b.Background(p.Accent.Alpha(.08))
	case k.Off:
		b.Opacity(.5)
	case b.Pressed() || TouchHover(c, b):
		b.Background(p.Hover)
	}
	b.Border(1, line)
	ApplyHoverColorTransition(c, b)
	ApplyTouchPressScale(c, b, .96, MotionContextDisabled(c))
	b.Children(func() {
		ui.Text(c, k.Label).FontSize(font).FontWeight(weight).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
	if !k.On {
		BindTouchClickEnabled(c, b, !k.Off, k.Run)
	}
}

// WhoAct is a line of a card that does something, or is one of a choice.
type WhoAct struct {
	Key        string
	Icon       IconRef
	Label, Sub string
	// Choice marks one of several, and On the one that is chosen.
	Choice, On bool
	Off        bool
	Danger     bool
	Run        func()
}

// Render draws the line.
func (r WhoAct) Render(c *ui.Context, p Palette) {
	row := ui.ButtonBase(c.Key(r.Key)).FillWidth().MinWidth(0).MinHeight(WorkspaceControlSize(c, 34)).Padding(6, 8).Radius(9).Gap(10).
		AlignItems(ui.Center).Justify(ui.Start).Label(r.Label).Description(r.Sub).Disabled(r.Off)
	row.KeepFocus()
	if r.Choice {
		row.Role(ui.RoleMenuItemRadio).Checked(r.On)
	}
	switch {
	case r.Off:
		row.Opacity(.55)
	case row.Pressed():
		row.Background(p.Pressed)
	case TouchHover(c, row):
		row.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, row)
	tone := p.Text
	if r.Danger {
		tone = p.Danger
	}
	row.Children(func() {
		if r.Icon != (IconRef{}) {
			ui.Box(c).Size(26, 26).Radius(8).Center().Shrink(0).Background(p.Text.Alpha(.06)).Children(func() { r.Icon.DrawView(c, 14, p.Text, 0, false) })
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, r.Label).FontSize(FontBody).LineHeight(1.35).FontWeight(WeightMedium).TextColor(tone).MinWidth(0)
			if r.Sub != "" {
				ui.Text(c, r.Sub).FontSize(FontLabel).LineHeight(1.35).TextColor(p.Muted).MinWidth(0)
			}
		})
		if r.On {
			CheckIcon.View(c, 13, p.Accent).Shrink(0)
		}
	})
	BindTouchClickEnabled(c, row, !r.Off, r.Run)
}
