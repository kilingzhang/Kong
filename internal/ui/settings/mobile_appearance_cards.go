package settings

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

type mobileMoreThemesOpenKey struct{}

func (s *Controller) usesMobileAppearanceGrid(c *ui.Context) bool {
	vp := s.host.Viewport()
	return vp.PhoneLayout || (vp.UsableW > 0 && vp.UsableW < kit.PhoneWorkspaceWidth)
}

func (s *Controller) resolveMobilePresetThemes() []prefs.AppTheme {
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

type swatchPaletteSlotKey struct {
	id         string
	appearance string
}

type swatchPaletteEntry struct {
	bg      string
	fg      string
	cursor  string
	palette kit.Palette
}

func themeSwatchPalette(c *ui.Context, th prefs.AppTheme) kit.Palette {
	if c == nil || !c.Root().Valid() {
		return computeThemeSwatchPalette(th)
	}
	entry := ui.Local(c.Root(), swatchPaletteSlotKey{id: th.ID, appearance: th.Appearance}, func() swatchPaletteEntry {
		return swatchPaletteEntry{}
	})
	if entry.bg != th.Source.Background || entry.fg != th.Source.Foreground || entry.cursor != th.Source.Cursor || entry.palette.Canvas.A == 0 {
		entry.bg = th.Source.Background
		entry.fg = th.Source.Foreground
		entry.cursor = th.Source.Cursor
		entry.palette = computeThemeSwatchPalette(th)
	}
	return entry.palette
}

func computeThemeSwatchPalette(th prefs.AppTheme) kit.Palette {
	dark := th.Appearance == "dark"
	p := kit.Colors(dark)
	bg := ui.Hex(th.Source.Background)
	fg := ui.Hex(th.Source.Foreground)
	accent := ui.Hex(th.Source.Cursor)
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
	p.AccentOnSolid = ThemeCSSColor(th, "--super-accent-on-solid", ui.Hex("#ffffff"))
	p.Border = ThemeCSSColor(th, "--super-border", p.Text.Alpha(.14))
	p.BorderStrong = ThemeCSSColor(th, "--super-border-strong", p.Text.Alpha(.24))
	switch th.ID {
	case "starlight-mist":
		p.PixelSecondary = ui.Hex("#7c4dff")
		p.PixelTertiary = ui.Hex("#2589bd")
	case "obsidian-dusk":
		p.PixelSecondary = ui.Hex("#a78bfa")
		p.PixelTertiary = ui.Hex("#67e8f9")
	default:
		if len(th.Source.ANSI) >= 15 {
			if dark {
				p.PixelSecondary = ui.Hex(th.Source.ANSI[13]).Mix(p.Accent, 0.18)
				p.PixelTertiary = ui.Hex(th.Source.ANSI[14]).Mix(p.Info, 0.22)
			} else {
				p.PixelSecondary = ui.Hex(th.Source.ANSI[5]).Mix(p.Accent, 0.18)
				p.PixelTertiary = ui.Hex(th.Source.ANSI[6]).Mix(p.Info, 0.25)
			}
		} else {
			p.PixelSecondary = p.Accent.Mix(p.Info, 0.50)
			p.PixelTertiary = p.Info
		}
	}
	return p
}

func (s *Controller) renderMobilePresetThemeGrid(c *ui.Context, p kit.Palette, card ui.Color) {
	themes := s.resolveMobilePresetThemes()
	if len(themes) == 0 {
		s.themesSingleStripSection(c, p, card)
		return
	}
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	activeDark := s.TargetPreviewDark(c)
	selectedID := SelectedThemeID(prefDoc.Themes, activeDark)

	kit.SettingsHeading(c, p, tx.MobileAppearancePresetGridHeading())
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("mobile-preset-theme-grid")).FillWidth().Padding(10, 0).Gap(10).Children(func() {
			for i := 0; i < len(themes); i += 2 {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Stretch).Children(func() {
					for col := 0; col < 2; col++ {
						idx := i + col
						if idx >= len(themes) {
							ui.Box(c).Grow(1).Basis(0).MinWidth(0)
							continue
						}
						th := themes[idx]
						selected := (th.Appearance == "dark") == activeDark && selectedID == th.ID
						s.renderMobilePresetThemeCard(c, p, th, selected)
					}
				})
			}
		})
	})
}

func (s *Controller) renderMobilePresetThemeCard(c *ui.Context, p kit.Palette, th prefs.AppTheme, selected bool) {
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	f := &prefDoc.Interface
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	thDark := th.Appearance == "dark"
	tp := themeSwatchPalette(c, th)

	btn := ui.ButtonBase(c.Key("mobile-preset-theme-" + th.ID)).
		Grow(1).Basis(0).MinWidth(0).Column().AlignItems(ui.Stretch).
		Label(tx.ThemesSelectLabel(th.Name)).AccessSelected(selected)
	var ringProg float32
	if s.host.MotionDisabled(c) {
		ringProg = btn.Jump("sel-ring", kit.BoolToFloat(selected))
	} else {
		ringProg = btn.AnimateTo("sel-ring", kit.BoolToFloat(selected), kit.MotionControlAnim(kit.MotionMode(*mMotion)))
	}
	if ringProg > 0.01 {
		rp := max(float32(0), min(float32(1), ringProg))
		btn.DrawOver(func(painter *ui.Painter, r ui.Rect) {
			pad := 2.0 + 1.5*(1-rp)
			r = ui.Rect{X: r.X - pad, Y: r.Y - pad, W: r.W + pad*2, H: r.H + pad*2}
			painter.Stroke(r, p.Accent.Alpha(rp), 12.5, 2)
		})
	}

	borderCol := tp.BorderStrong
	if selected {
		borderCol = p.Accent
	} else if btn.Hovered() {
		borderCol = tp.Text.Alpha(0.32)
	}
	bgGrad := ui.LinearGradient{Angle: 165, From: tp.Canvas, To: tp.Pane.Mix(tp.SurfaceSubtle, 0.5)}
	var inner ui.Element
	btn.Children(func() {
		inner = ui.Column(c).FillWidth().Radius(11).Clip().Border(1, borderCol).LinearGradient(bgGrad)
		inner.Children(func() {
			// Mini Cosmic Pixel preview bar
			ui.Box(c).FillWidth().Height(18).Clip().Children(func() {
				kit.RenderPixelChoiceBackdrop(c, thDark, tp)
				ui.Row(c).Fill().Padding(0, 7).Gap(2.5).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					ui.Box(c).Size(3.5, 3.5).Radius(0.75).Background(tp.Accent)
					ui.Box(c).Size(3.5, 3.5).Radius(0.75).Background(tp.PixelSecondary)
					ui.Box(c).Size(3.5, 3.5).Radius(0.75).Background(tp.PixelTertiary)
				})
			})
			// Simulated conversation bubbles
			ui.Column(c).FillWidth().Padding(7, 8).Gap(5).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
					ui.Row(c).Padding(4, 7).Radius(7).
						Background(tp.AccentContainer).Border(0.5, tp.Accent.Alpha(0.32)).
						Children(func() {
							ui.Box(c).Size(34, 3.5).Radius(1.75).Background(tp.AccentOnContainer.Alpha(0.78))
						})
				})
				ui.Row(c).FillWidth().Padding(5, 6).Gap(5).Radius(7).AlignItems(ui.Center).
					Background(tp.SurfaceRaised).Border(0.75, tp.BorderStrong).
					Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Shrink(0).Background(tp.Accent)
						ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
							ui.Box(c).FillWidth().Height(3.5).Radius(1.75).Background(tp.Text.Alpha(0.68))
							ui.Box(c).WidthPercent(64).Height(3.5).Radius(1.75).Background(tp.Muted.Alpha(0.45))
						})
					})
			})
			// Swatch title + active checkmark ring
			ui.Row(c).FillWidth().Padding(6, 8, 7, 8).Gap(6).AlignItems(ui.Center).
				Background(tp.SurfaceSubtle).BorderWidth(0.5, 0, 0, 0).BorderColor(tp.Border).
				Children(func() {
					lbl := ui.Text(c, th.Name).FontSize(kit.FontLabel).SingleLine().Ellipsis("…").
						Grow(1).MinWidth(0).TextColor(tp.Text)
					if selected {
						lbl.FontWeight(kit.WeightStrong)
					} else {
						lbl.FontWeight(kit.WeightMedium)
					}
					badge := ui.Box(c).Size(17, 17).Radius(8.5).Center().Shrink(0)
					if selected {
						badge.Background(tp.Accent).Border(1.5, tp.Accent.Alpha(0.35)).Children(func() {
							kit.CheckIcon.View(c, 10.5, tp.AccentOnSolid)
						})
					} else {
						badge.Border(1, tp.BorderStrong)
					}
				})
		})
	})
	if inner.Valid() {
		kit.ApplyInteractivePressScaleTarget(c, btn, inner, 0.98, 0.96, s.host.MotionDisabled(c))
	}
	btn.OnClick(func() {
		s.host.TouchHapticSelection(c)
		if thDark {
			f.Scheme = 2
			s.Window.ThemeStripMode = "dark"
		} else {
			f.Scheme = 1
			s.Window.ThemeStripMode = "light"
		}
		s.host.SelectTheme(th)
		s.host.PreferencesChanged()
	})
}

func (s *Controller) renderMobileMoreThemesSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	moreOpen := ui.Local(c.Root(), mobileMoreThemesOpenKey{}, func() bool { return false })
	activeID := SelectedThemeID(prefDoc.Themes, s.TargetPreviewDark(c))
	activeName := activeID
	if th, ok := s.host.FindTheme(activeID); ok && th.Name != "" {
		activeName = th.Name
	}

	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		row := ui.ButtonBase(c.Key("mobile-more-themes-toggle")).
			Label(tx.MobileAppearanceMoreThemes()).
			Expanded(*moreOpen).
			AlignSelf(ui.Stretch).
			MinHeight(max(kit.Metrics(false).SettingsRowHeight, 44)).
			Margin(3, -10).Padding(6, 10).Radius(8).Gap(10).
			AlignItems(ui.Center).Justify(ui.Start)
		if row.Pressed() {
			row.Background(p.Pressed)
		} else if kit.TouchHover(c, row) {
			row.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, row, 0.985, s.host.MotionDisabled(c))
		chevDeg := float32(0)
		if *moreOpen {
			chevDeg = 90
		}
		if !s.host.MotionDisabled(c) {
			chevDeg = row.AnimateTo("mobile-more-themes-chev", chevDeg, kit.MotionMicroAnim(kit.MotionContextMode(c)))
		}
		row.Children(func() {
			ui.Text(c, tx.MobileAppearanceMoreThemes()).FontSize(kit.FontBody).TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(c, activeName).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
			kit.RenderDisclosureChevron(c, 16, 1, chevDeg, p.Muted)
		})
		row.OnClick(func() {
			s.host.TouchHapticSelection(c)
			*moreOpen = !*moreOpen
		})
	})
	if *moreOpen {
		body := ui.Column(c.Key("mobile-more-themes-body")).FillWidth()
		kit.ApplyCollapseTransition(c, body)
		body.Children(func() {
			s.themesSingleStripSection(c, p, card)
		})
	}
}
