package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/pixelart"
)

// What says how something stands is drawn in the pixels of Kong's own sign
// (DESIGN.md 3.3): a ring for work, a dot for a state, a bar for a share, and
// the planet for a page that has nothing yet. Themes only change the colors.

// WaitingColor is the color of whatever waits for the user, in every view.
func WaitingColor(dark bool) s.Color { return SidebarSessionStatusColors(dark).Pending }

// ringMark fills in the colors a mark takes from the theme.
func ringMark(kind pixelart.RingKind, step, of int, col s.Color) pixelart.RingMark {
	t := Theme()
	m := pixelart.RingMark{Kind: kind, Step: step, Of: of, Color: col, Rest: Colors(t.Dark).Text.Alpha(.17), Check: s.RGB(255, 255, 255)}
	if t.Dark {
		m.Check = Colors(true).Canvas
	}
	return m
}

// RenderRingMark draws how a piece of work stands.
func RenderRingMark(kind pixelart.RingKind, size float32, col s.Color) ui.Element {
	return pixelart.RenderRingMark(size, ringMark(kind, 0, 0, col))
}

// RenderRingPart draws how much of a piece of work is done: step of of.
func RenderRingPart(step, of int, size float32, col s.Color) ui.Element {
	return pixelart.RenderRingMark(size, ringMark(pixelart.RingPart, step, of, col))
}

// RenderStatusDot draws a state as a dot of its color.
func RenderStatusDot[V s.ColorValue](size float32, col V) ui.Element {
	return pixelart.RenderDot(size, col)
}

// RenderBadgeDot draws a dot of size in the corner of something, with rim
// around it in the color of what lies behind.
func RenderBadgeDot(size, rim float32, col, behind s.Color) ui.Element {
	el := ui.Box().Style(s.Width(size+2*rim), s.Height(size+2*rim), s.NoShrink(true)).IgnoreInput(true)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		pixelart.DrawDot(pt, r, behind)
		pixelart.DrawDot(pt, ui.Rect{X: r.X + rim, Y: r.Y + rim, W: size, H: size}, col)
	})
	return el
}

// ShareBarHeight is the height of RenderShareBar.
const ShareBarHeight = float32(6)

// RenderShareBar draws how much of something is used or done, from 0 to 1,
// and follows it.
func RenderShareBar(key string, p Palette, frac func() float32, col s.Color) ui.Element {
	return RenderHD2DDitherProgressBar(key, p, pixelart.DitherProgressBarSpec{
		Height: ShareBarHeight, Frac: frac, Dark: IsDark(), OverridePrimary: col, DisableMotion: MotionContextDisabled(),
	})
}

// DrawShareBar is RenderShareBar on a painter.
func DrawShareBar(pt *ui.Painter, r ui.Rect, p Palette, frac float32, dark bool, col s.Color) {
	pal := toPixelArtPalette(dark, p).Tinted(col)
	pixelart.DrawDitherBar(pt, r, frac, dark, pal.Primary, pal.Secondary, pal.Tertiary)
}

// emptyMark is the side of the planet on a page that has nothing yet.
const emptyMark = float32(54)

// RenderEmptyMark draws the planet over the words of a page that has nothing
// yet.
func RenderEmptyMark(p Palette) ui.Element {
	return RenderPixelPlanetBadge(emptyMark, IsDark(), p)
}
