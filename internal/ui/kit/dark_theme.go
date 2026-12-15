package kit

import "github.com/egoist/mygo/ui"

// DarkThemeLike is the dark theme with the type and the measures of cur, for a
// surface that is dark in either appearance.
func DarkThemeLike(cur *ui.Theme, p Palette) *ui.Theme {
	if cur.Dark {
		return cur
	}
	t := *ui.DarkTheme()
	t.Font, t.FontSize, t.Radius, t.Spacing = cur.Font, cur.FontSize, cur.Radius, cur.Spacing
	t.Background, t.Surface, t.Border, t.Text, t.TextMuted = p.Canvas, p.Pane, p.Border, p.Text, p.Muted
	t.Accent, t.AccentHover, t.AccentPressed, t.AccentText, t.Focus = p.Accent, p.Accent, p.Accent, p.AccentOnSolid, p.Accent
	t.Selection, t.SurfaceHover, t.SurfacePressed = p.Selection, p.Hover, p.Pressed
	return &t
}
