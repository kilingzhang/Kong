package kit

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/pixelart"
)

// What says how something stands is drawn in the pixels of Kong's own sign
// (DESIGN.md 3.3): a ring for work, a dot for a state, a bar for a share, and
// the planet for a page that has nothing yet. Themes only change the colors.

// WaitingColor is the color of whatever waits for the user, in every view.
func WaitingColor(dark bool) ui.Color { return SidebarSessionStatusColors(dark).Pending }

// ringMark fills in the colors a mark takes from the theme.
func ringMark(c *ui.Context, kind pixelart.RingKind, step, of int, col ui.Color) pixelart.RingMark {
	t := c.Theme()
	m := pixelart.RingMark{Kind: kind, Step: step, Of: of, Color: col, Rest: Colors(t.Dark).Text.Alpha(.17), Check: ui.RGB(255, 255, 255)}
	if t.Dark {
		m.Check = Colors(true).Canvas
	}
	return m
}

// RenderRingMark draws how a piece of work stands.
func RenderRingMark(c *ui.Context, kind pixelart.RingKind, size float32, col ui.Color) ui.Element {
	return pixelart.RenderRingMark(c, size, ringMark(c, kind, 0, 0, col))
}

// RenderRingPart draws how much of a piece of work is done: step of of.
func RenderRingPart(c *ui.Context, step, of int, size float32, col ui.Color) ui.Element {
	return pixelart.RenderRingMark(c, size, ringMark(c, pixelart.RingPart, step, of, col))
}

// RenderStatusDot draws a state as a dot of its color.
func RenderStatusDot(c *ui.Context, size float32, col ui.Color) ui.Element {
	return pixelart.RenderDot(c, size, col)
}

// RenderBadgeDot draws a dot of size in the corner of something, with rim
// around it in the color of what lies behind.
func RenderBadgeDot(c *ui.Context, size, rim float32, col, behind ui.Color) ui.Element {
	el := ui.Box(c).Size(size+2*rim, size+2*rim).Shrink(0).IgnoreInput(true)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		pixelart.DrawDot(pt, r, behind)
		pixelart.DrawDot(pt, ui.Rect{X: r.X + rim, Y: r.Y + rim, W: size, H: size}, col)
	})
	return el
}

// ShareBarHeight is the height of RenderShareBar.
const ShareBarHeight = float32(6)

// RenderShareBar draws how much of something is used or done, from 0 to 1.
func RenderShareBar(c *ui.Context, key string, p Palette, frac float32, col ui.Color) ui.Element {
	return RenderHD2DDitherProgressBar(c, key, p, pixelart.DitherProgressBarSpec{
		Height: ShareBarHeight, Frac: frac, Dark: c.Theme().Dark, OverridePrimary: col, DisableMotion: MotionContextDisabled(c),
	})
}

// DrawShareBar is RenderShareBar on a painter.
func DrawShareBar(pt *ui.Painter, r ui.Rect, p Palette, frac float32, dark bool, col ui.Color) {
	pal := toPixelArtPalette(dark, p).Tinted(col)
	pixelart.DrawDitherBar(pt, r, frac, dark, pal.Primary, pal.Secondary, pal.Tertiary)
}

// emptyMark is the side of the planet on a page that has nothing yet.
const emptyMark = float32(54)

// RenderEmptyMark draws the planet over the words of a page that has nothing
// yet.
func RenderEmptyMark(c *ui.Context, p Palette) ui.Element {
	return RenderPixelPlanetBadge(c, emptyMark, c.Theme().Dark, p)
}
