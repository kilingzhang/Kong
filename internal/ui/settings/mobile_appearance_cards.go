package settings

import (
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// narrow reports whether the page is as narrow as a phone's.
func (s *Controller) narrow() bool {
	vp := s.host.Viewport()
	return vp.PhoneLayout || (vp.UsableW > 0 && vp.UsableW < kit.PhoneWorkspaceWidth)
}

func (s *Controller) presetThemeList() []prefs.AppTheme {
	seen := make(map[string]bool, 4)
	out := make([]prefs.AppTheme, 0, 4)
	addUnique := func(th prefs.AppTheme) bool {
		if th.ID == "" || seen[th.ID] {
			return false
		}
		seen[th.ID] = true
		out = append(out, th)
		return true
	}
	pick := func(ids []string, fallbackDark ...bool) {
		for _, id := range ids {
			if th, ok := s.host.FindTheme(id); ok && addUnique(th) {
				return
			}
		}
		for _, dark := range fallbackDark {
			for _, th := range s.host.SortedThemesForAppearance(dark) {
				if addUnique(th) {
					return
				}
			}
		}
	}
	pick([]string{"starlight-mist"}, false, true)
	pick([]string{"obsidian-dusk"}, true, false)
	pick([]string{"warm-clay", "warm-clay-light", "sand-court", "rose-draft"}, false, true)
	pick([]string{"deep-signal", "pine-night", "ink-harbor", "slate-court", "plum-study"}, true, false)
	return out
}

// themeSwatchPalette are Kong's colors as th makes them.
func themeSwatchPalette(th prefs.AppTheme) kit.Palette {
	dark := th.Appearance == "dark"
	p := kit.Colors(dark)
	bg := style.Hex(th.Source.Background)
	fg := style.Hex(th.Source.Foreground)
	accent := style.Hex(th.Source.Cursor)
	if bg.A > 0 {
		p.Canvas = ThemeCSSColor(th, "--super-bg", bg)
	}
	if fg.A > 0 {
		p.Text = ThemeCSSColor(th, "--super-text", fg)
	}
	if accent.A > 0 {
		p.Accent = ThemeCSSColor(th, "--super-accent", accent)
	}
	p.Pane = ThemeCSSColor(th, "--super-pane", p.Canvas.Mix(p.Text, .03))
	p.SurfaceRaised = ThemeCSSColor(th, "--super-raised", p.Canvas.Mix(p.Text, .06))
	p.SurfaceSubtle = ThemeCSSColor(th, "--super-sidebar", p.Canvas.Mix(p.Text, .04))
	p.Muted = ThemeCSSColor(th, "--super-text-secondary", p.Text.Mix(p.Canvas, .45))
	p.AccentContainer = ThemeCSSColor(th, "--super-accent-container", p.Accent.Mix(p.Canvas, .84))
	p.AccentOnContainer = ThemeCSSColor(th, "--super-accent-on-container", p.Accent)
	p.AccentOnSolid = ThemeCSSColor(th, "--super-accent-on-solid", style.Hex("#ffffff"))
	p.Border = ThemeCSSColor(th, "--super-border", p.Text.Alpha(.14))
	p.BorderStrong = ThemeCSSColor(th, "--super-border-strong", p.Text.Alpha(.24))
	switch th.ID {
	case "starlight-mist":
		p.PixelSecondary = style.Hex("#7c4dff")
		p.PixelTertiary = style.Hex("#2589bd")
	case "obsidian-dusk":
		p.PixelSecondary = style.Hex("#a78bfa")
		p.PixelTertiary = style.Hex("#67e8f9")
	default:
		if len(th.Source.ANSI) >= 15 {
			if dark {
				p.PixelSecondary = style.Hex(th.Source.ANSI[13]).Mix(p.Accent, 0.18)
				p.PixelTertiary = style.Hex(th.Source.ANSI[14]).Mix(p.Info, 0.22)
			} else {
				p.PixelSecondary = style.Hex(th.Source.ANSI[5]).Mix(p.Accent, 0.18)
				p.PixelTertiary = style.Hex(th.Source.ANSI[6]).Mix(p.Info, 0.25)
			}
		} else {
			p.PixelSecondary = p.Accent.Mix(p.Info, 0.50)
			p.PixelTertiary = p.Info
		}
	}
	return p
}

// presetThemes are Kong's own themes, two in a line, each shown as a small chat.
func (s *page) presetThemes(p kit.Palette, card style.Color) {
	live.From(s.presetThemeList, func(themes []prefs.AppTheme) {
		if len(themes) == 0 {
			s.themeStrip(p, card)
			return
		}
		kit.SettingsHeading(p, s.host.Tx().MobileAppearancePresetGridHeading())
		kit.SettingsCard(card, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(10)).Children(func() {
				for two := range slices.Chunk(themes, 2) {
					ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Stretch)).Children(func() {
						for _, th := range two {
							s.presetThemeCard(p, th)
						}
						if len(two) == 1 {
							ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0))
						}
					})
				}
			})
		})
	})
}

func (s *page) presetThemeCard(p kit.Palette, th prefs.AppTheme) {
	dark := th.Appearance == "dark"
	tp := themeSwatchPalette(th)
	chosen := live.Of(func() bool {
		return dark == s.TargetPreviewDark() && SelectedThemeID(s.host.Prefs().Themes, dark) == th.ID
	})
	btn := ui.ButtonBase().Key("mobile-preset-theme-"+th.ID).Group().Label(s.host.Tx().ThemesSelectLabel(th.Name)).AccessSelected(chosen).
		Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Direction(style.Vertical), style.Align(style.Stretch))
	btn.Children(func() {
		inner := ui.Column().Style(style.Width(style.Fill), style.Radius(11), style.Overflow(style.Clip), style.BorderWidth(1), style.BorderColor(tp.BorderStrong),
			hoverEdge(chosen, tp.Text.Alpha(.32)), kit.Holds(chosen, style.BorderColor(p.Accent)),
			ui.GradientFill(ui.LinearGradient{Angle: 165, From: tp.Canvas, To: tp.Pane.Mix(tp.SurfaceSubtle, 0.5)}))
		inner.Children(func() {
			themeSampleBar(dark, tp)
			themeSampleChat(tp)
			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 8, 7, 8), style.Gap(6), style.Background(tp.SurfaceSubtle), style.BorderWidth(.5, 0, 0, 0), style.BorderColor(tp.Border)).Children(func() {
				ui.Text(th.Name).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.SingleLine(true), style.Grow(1), style.MinWidth(0), style.TextColor(tp.Text),
					kit.Holds(chosen, style.FontWeight(kit.WeightStrong)))
				ui.Box().Style(style.Width(17), style.Height(17), style.Radius(8.5), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.BorderWidth(1), style.BorderColor(tp.BorderStrong),
					kit.Holds(chosen, style.Background(tp.Accent), style.BorderWidth(1.5), style.BorderColor(tp.Accent.Alpha(.35)))).Children(func() {
					ui.Show(chosen, func() { kit.CheckIcon.View(10.5, tp.AccentOnSolid) })
				})
			})
		})
		kit.ApplyInteractivePressScaleTarget(btn, inner, .98, .96, kit.MotionContextDisabled())
		chosenRing(p.Accent, chosen, 2, 12.5)
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		f := &s.host.Prefs().Interface
		if dark {
			f.Scheme, s.Window.ThemeStripMode = 2, "dark"
		} else {
			f.Scheme, s.Window.ThemeStripMode = 1, "light"
		}
		s.host.SelectTheme(th)
		s.host.PreferencesChanged()
	})
}

// themeSampleBar is the pixel sky at the top of a theme's card.
func themeSampleBar(dark bool, tp kit.Palette) {
	ui.Box().Style(style.Width(style.Fill), style.Height(18), style.Overflow(style.Clip)).Children(func() {
		kit.RenderPixelChoiceBackdrop(dark, tp)
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(0, 7), style.Gap(2.5), style.Justify(style.End)).Children(func() {
			for _, color := range []style.Color{tp.Accent, tp.PixelSecondary, tp.PixelTertiary} {
				ui.Box().Style(style.Width(3.5), style.Height(3.5), style.Radius(.75), style.Background(color))
			}
		})
	})
}

// themeSampleChat is a message and an answer in a theme's colors.
func themeSampleChat(tp kit.Palette) {
	line := func(color style.Color, width style.Attr) {
		ui.Box().Style(width, style.Height(3.5), style.Radius(1.75), style.Background(color))
	}
	ui.Column().Style(style.Width(style.Fill), style.Padding(7, 8), style.Gap(5)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
			ui.Row().Style(style.Padding(4, 7), style.Radius(7), style.Background(tp.AccentContainer), style.BorderWidth(.5), style.BorderColor(tp.Accent.Alpha(.32))).Children(func() {
				line(tp.AccentOnContainer.Alpha(.78), style.Width(34))
			})
		})
		ui.Row().Style(style.Width(style.Fill), style.Padding(5, 6), style.Gap(5), style.Radius(7), style.Background(tp.SurfaceRaised), style.BorderWidth(.75), style.BorderColor(tp.BorderStrong)).Children(func() {
			kit.RenderStatusDot(6, tp.Accent)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				line(tp.Text.Alpha(.68), style.Width(style.Fill))
				line(tp.Muted.Alpha(.45), style.Width(style.Percent(64)))
			})
		})
	})
}

// moreThemes unfolds the strip of all themes.
func (s *page) moreThemes(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	open := live.Of(func() bool { return s.Window.MoreThemes })
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		kit.SettingsExpandCustomRow("mobile-more-themes-toggle", p, tx.MobileAppearanceMoreThemes(), open, func() { s.Window.MoreThemes = !s.Window.MoreThemes }, func() {
			ui.Text(tx.MobileAppearanceMoreThemes()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
			ui.Text(live.Of(func() string {
				id := SelectedThemeID(s.host.Prefs().Themes, s.TargetPreviewDark())
				if th, ok := s.host.FindTheme(id); ok && th.Name != "" {
					return th.Name
				}
				return id
			})).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
		})
	})
	kit.Reveal("mobile-more-themes", kit.MotionContextDisabled(), open, func() {
		ui.Column().Style(style.Width(style.Fill)).Children(func() { s.themeStrip(p, card) })
	})
}
