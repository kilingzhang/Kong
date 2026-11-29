package main

import (
	"kong/internal/client/prefs"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func (a *app) activeAppTheme(dark bool) (prefs.AppTheme, bool) {
	if a.themeEditorOpen() && a.settings.ThemeEditor.Preview && (a.settings.ThemeEditor.Draft.Appearance == "dark") == dark {
		return a.settings.ThemeEditor.Draft, true
	}
	return a.findTheme(settingsui.SelectedThemeID(a.prefs.Themes, dark))
}

func parseTerminalHexOr(raw string, fallback ui.Color) ui.Color {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	c := ui.Hex(raw)
	if c.A == 0 {
		return fallback
	}
	return c
}

func themeColorToUI(tc prefs.ThemeColor, fallback ui.Color) ui.Color {
	if tc.ColorSpace == "" && tc.Alpha == 0 && tc.Red == 0 && tc.Green == 0 && tc.Blue == 0 {
		return fallback
	}
	clampByte := func(v float64) uint8 {
		n := math.Round(v * 255)
		if n < 0 {
			return 0
		}
		if n > 255 {
			return 255
		}
		return uint8(n)
	}
	alpha := float32(tc.Alpha)
	if alpha <= 0 {
		alpha = 1
	} else if alpha > 1 {
		alpha = 1
	}
	return ui.RGBA(clampByte(tc.Red), clampByte(tc.Green), clampByte(tc.Blue), alpha)
}

func contrastTextColor(bg ui.Color) ui.Color {
	luma := 0.2126*float64(bg.R)/255 + 0.7152*float64(bg.G)/255 + 0.0722*float64(bg.B)/255
	if luma > 0.52 {
		return ui.Hex("#111318")
	}
	return ui.Hex("#ffffff")
}

func (a *app) resolvedShellDark(windowDark bool) bool {
	switch a.prefs.Interface.ShellTheme {
	case "Light":
		return false
	case "Dark":
		return true
	default:
		return windowDark
	}
}

func (a *app) appTerminalTheme(dark bool) *paneTerminalTheme {
	base := platformTerminalTheme(dark)
	out := &paneTerminalTheme{
		Foreground: base.Foreground,
		Background: base.Background,
		Palette:    base.Palette,
	}

	rt, ok := a.activeAppTheme(dark)
	if !ok {
		p := kit.Colors(dark)
		out.Foreground = p.Text
		out.Background = p.Canvas
		out.Cursor = p.Accent
		out.CursorText = contrastTextColor(p.Accent)
		out.Selection = p.Accent.Alpha(0.32)
		out.SelectionText = p.Text
		out.Search = ui.Hex("#ffe082")
		out.SearchText = ui.Hex("#111318")
		out.SearchSelected = p.Accent
		out.SearchSelectedText = contrastTextColor(p.Accent)
		return out
	}

	out.Background = parseTerminalHexOr(rt.Source.Background, out.Background)
	out.Foreground = parseTerminalHexOr(rt.Source.Foreground, out.Foreground)
	out.Cursor = parseTerminalHexOr(rt.Source.Cursor, out.Foreground)
	out.CursorText = parseTerminalHexOr(rt.Source.CursorText, out.Background)
	out.Selection = parseTerminalHexOr(rt.Source.SelectionBackground, out.Foreground.Alpha(0.28))
	out.SelectionText = parseTerminalHexOr(rt.Source.SelectionForeground, out.Foreground)

	for i := 0; i < 16; i++ {
		c := base.Palette[i]
		if i < len(rt.Source.ANSI) && strings.TrimSpace(rt.Source.ANSI[i]) != "" {
			c = parseTerminalHexOr(rt.Source.ANSI[i], c)
		} else if i < len(rt.Palette) {
			c = themeColorToUI(rt.Palette[i], c)
		}
		out.Palette[i] = c
	}

	accent := out.Cursor
	if accent.A == 0 {
		accent = out.Foreground
	}
	out.Search = ui.Hex("#ffe082")
	if dark {
		out.Search = ui.Hex("#f5c451")
	}
	out.SearchText = ui.Hex("#111318")
	out.SearchSelected = accent
	out.SearchSelectedText = contrastTextColor(accent)
	return out
}

func (a *app) resolvedTerminalThemes() (light, dark *paneTerminalTheme) {
	l := a.appTerminalTheme(false)
	d := a.appTerminalTheme(true)
	switch a.prefs.Interface.ShellTheme {
	case "Light":
		return l, l
	case "Dark":
		return d, d
	default:
		return l, d
	}
}

func terminalFontFromConfig(tp prefs.TerminalPreferences) paneTerminalFont {
	size := float32(tp.FontSize)
	if size <= 0 {
		size = 13
	}
	lineHeight := float32(tp.LineHeight)
	if lineHeight <= 0 {
		lineHeight = 1.15
	}
	cellWidth := float32(tp.CellWidth)
	if cellWidth <= 0 {
		cellWidth = 1.0
	}
	return paneTerminalFont{
		Family:     strings.TrimSpace(tp.FontFamily),
		Size:       size,
		LineHeight: lineHeight,
		CellWidth:  cellWidth,
		Thicken:    tp.FontThicken,
	}
}

func (a *app) terminalFontFromPrefs() paneTerminalFont {
	return terminalFontFromConfig(a.prefs.Terminal)
}

func (a *app) terminalTransparentFromPrefs() bool {
	return a.material == 0 && a.prefs.Interface.GlassPanes && a.prefs.Interface.FillProgram != "Always"
}

func (a *app) terminalScrollbackBytesFromPrefs() int {
	mb := a.prefs.Terminal.ScrollbackMB
	if mb <= 0 {
		mb = 10
	}
	return max(1, int(math.Round(mb))) << 20
}
