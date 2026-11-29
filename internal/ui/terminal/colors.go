package terminal

import (
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

func parseHexOr(raw string, fallback ui.Color) ui.Color {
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

// ResolvedShellDark resolves effective dark-mode appearance for terminal surfaces.
func (c *Controller) ResolvedShellDark(windowDark bool) bool {
	if c == nil || c.host == nil {
		return windowDark
	}
	switch c.host.InterfacePrefs().ShellTheme {
	case "Light":
		return false
	case "Dark":
		return true
	default:
		return windowDark
	}
}

func (c *Controller) appTheme(dark bool) *Theme {
	base := platformTheme(dark)
	out := &Theme{
		Foreground: base.Foreground,
		Background: base.Background,
		Palette:    base.Palette,
	}

	rt, ok := c.host.ActiveAppTheme(dark)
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

	out.Background = parseHexOr(rt.Source.Background, out.Background)
	out.Foreground = parseHexOr(rt.Source.Foreground, out.Foreground)
	out.Cursor = parseHexOr(rt.Source.Cursor, out.Foreground)
	out.CursorText = parseHexOr(rt.Source.CursorText, out.Background)
	out.Selection = parseHexOr(rt.Source.SelectionBackground, out.Foreground.Alpha(0.28))
	out.SelectionText = parseHexOr(rt.Source.SelectionForeground, out.Foreground)

	for i := 0; i < 16; i++ {
		clr := base.Palette[i]
		if i < len(rt.Source.ANSI) && strings.TrimSpace(rt.Source.ANSI[i]) != "" {
			clr = parseHexOr(rt.Source.ANSI[i], clr)
		} else if i < len(rt.Palette) {
			clr = themeColorToUI(rt.Palette[i], clr)
		}
		out.Palette[i] = clr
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

// ResolvedThemes returns light and dark terminal themes honoring ShellTheme.
func (c *Controller) ResolvedThemes() (light, dark *Theme) {
	l := c.appTheme(false)
	d := c.appTheme(true)
	switch c.host.InterfacePrefs().ShellTheme {
	case "Light":
		return l, l
	case "Dark":
		return d, d
	default:
		return l, d
	}
}

// FontFromConfig converts TerminalPreferences into a renderer Font specification.
func FontFromConfig(tp prefs.TerminalPreferences) Font {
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
	return Font{
		Family:     strings.TrimSpace(tp.FontFamily),
		Size:       size,
		LineHeight: lineHeight,
		CellWidth:  cellWidth,
		Thicken:    tp.FontThicken,
	}
}

func (c *Controller) fontFromPrefs() Font {
	return FontFromConfig(c.host.TerminalPrefs())
}

// TransparentFromPrefs reports whether desktop terminal surfaces should use glass transparency.
func (c *Controller) TransparentFromPrefs() bool {
	if c == nil || c.host == nil {
		return false
	}
	ip := c.host.InterfacePrefs()
	return c.host.Material() == 0 && ip.GlassPanes && ip.FillProgram != "Always"
}

// ScrollbackBytesFromPrefs converts ScrollbackMB preference into bytes.
func (c *Controller) ScrollbackBytesFromPrefs() int {
	mb := c.host.TerminalPrefs().ScrollbackMB
	if mb <= 0 {
		mb = 10
	}
	return max(1, int(math.Round(mb))) << 20
}
