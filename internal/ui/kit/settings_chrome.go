package kit

import "github.com/egoist/mygo/ui"

type SettingsHistoryBtnOpts struct {
	Key           string
	Label         string
	Icon          IconRef
	Disabled      bool
	Action        func()
	Palette       Palette
	DisableMotion bool
}

func SettingsHistoryButton(c *ui.Context, opts SettingsHistoryBtnOpts) {
	key, label, icon, disabled, action, p, disableMotion :=
		opts.Key, opts.Label, opts.Icon, opts.Disabled, opts.Action, opts.Palette, opts.DisableMotion
	b := ui.ButtonBase(c.Key(key)).Size(27, 26).Shrink(0).Center().Radius(6).Label(label).Disabled(disabled)
	if b.Hovered() && !disabled {
		b.Background(p.Hover)
	}
	pressTarget := float32(1)
	if b.Pressed() && !disabled {
		b.Background(p.Pressed)
		pressTarget = 0.94
	}
	var pressScale float32 = 1
	if disableMotion {
		pressScale = b.Jump("pill-press", pressTarget)
	} else {
		pressScale = b.AnimateTo("pill-press", pressTarget, PillPressAnim)
	}
	if pressScale != 1 {
		b.Scale(pressScale, pressScale)
	}
	color := p.Text
	if disabled {
		color = p.Muted.Alpha(.45)
	}
	b.Children(func() { icon.StandardView(c, color) })
	b.OnClick(action)
}

func SettingsCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.075)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	ui.Column(c).FillWidth().Radius(13).Background(color).Border(1, border).Padding(2, 16).Children(body)
}

func SettingsBleedCard(c *ui.Context, color ui.Color, body func()) {
	t := c.Theme()
	border := t.Text.Alpha(.075)
	if t.Dark {
		border = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		border = t.Border
	}
	ui.Column(c).FillWidth().Radius(13).Clip().Background(color).Border(1, border).Padding(2, 0).Children(body)
}

func SettingsCardGap(c *ui.Context) {
	ui.Box(c).Height(13)
}

func SettingsRow(c *ui.Context, p Palette, title, detail string, control func()) {
	row := ui.Row(c).MinHeight(Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center)
	labelMinW := float32(0)
	if IsPhoneWorkspace(c) {
		row.Wrap().GapX(16).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text)
			if detail != "" {
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			}
		})
		if control != nil {
			control()
		}
	})
}

func SettingsRule(c *ui.Context, p Palette) {
	color := p.Text.Alpha(.075)
	if c.Preferences().HighContrast {
		color = p.Border
	}
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(color)
}

func SettingsHeading(c *ui.Context, p Palette, title string, first ...bool) {
	m := Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Text(c, title).FontSize(13).TextColor(p.Text).FontWeight(600).Margin(top, 0, m.SettingsHeadingGap, 0)
}

func SettingsHeadingRow(c *ui.Context, p Palette, title string, trailing func(), first ...bool) {
	m := Metrics(false)
	top := m.SettingsHeadingTop
	if len(first) > 0 && first[0] {
		top = 0
	}
	ui.Row(c).FillWidth().Margin(top, 0, m.SettingsHeadingGap, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(13).TextColor(p.Text).FontWeight(600)
		if trailing != nil {
			trailing()
		}
	})
}

func SettingsFootnote(c *ui.Context, p Palette, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(p.Muted).Margin(8, 0, 0, 0)
}

func SettingsTagBadge(c *ui.Context, p Palette, label string, monoFont ...string) {
	t := c.Theme()
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
		Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
		txt := ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
		if len(monoFont) > 0 && monoFont[0] != "" {
			txt.Font(monoFont[0])
		}
	})
}

func SettingsDisclosureCustomRow(c *ui.Context, key string, p Palette, label string, onClick func(), body func()) {
	minH := Metrics(false).SettingsRowHeight
	if UsesTouchControls(c) {
		minH = max(minH, 48)
	}
	// Inset hover pill inside SettingsCard (Padding(2, 16), Radius(13)):
	// Margin(3, -10) without FillWidth lets Column stretch expand symmetrically
	// to 6px from the card edges, keeping 3px clearance from SettingsRule
	// hairlines, concentric 8px corners, and exact text/control alignment.
	row := ui.ButtonBase(c.Key(key)).Label(label).AlignSelf(ui.Stretch).MinHeight(minH-6).
		Margin(3, -10).Padding(6, 10).Radius(8).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if TouchHover(c, row) {
		row.Background(p.Hover)
	}
	ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
	row.Children(func() {
		body()
		ForwardIcon.StandardView(c, p.Muted)
	})
	row.OnClick(func() {
		PlayTouchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func SettingsDrillRow(c *ui.Context, key string, p Palette, title, detail, summary string, onClick func()) {
	SettingsDisclosureCustomRow(c, key, p, title, onClick, func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…")
			if detail != "" {
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			}
		})
		if summary != "" {
			ui.Text(c, summary).FontSize(12).TextColor(p.Muted).SingleLine().Shrink(0)
		}
	})
}

func SettingsUnavailable(c *ui.Context, label string) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := SettingsSurfacesFor(t)
	h := WorkspaceControlSize(c, 26)
	padX := float32(12)
	r := float32(7)
	fontSize := float32(12)
	if UsesTouchControls(c) {
		h = max(h, 38)
		padX = 14
		r = 9
		fontSize = 13.5
	}
	b := ui.ButtonBase(c).Label(label).Height(h).MinWidth(104).Padding(0, padX).Radius(r).Center().Shrink(0).
		Background(trackColor).Border(1, t.Text.Alpha(.09)).Disabled(true)
	b.Children(func() {
		ui.Text(c, label).FontSize(fontSize).SingleLine().TextColor(t.Text.Alpha(.45))
	})
}
