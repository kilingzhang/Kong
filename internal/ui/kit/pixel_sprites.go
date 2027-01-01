package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
	"kong/internal/pixelart"
)

func toPixelArtPalette(dark bool, p Palette) pixelart.Palette {
	def := Colors(dark)
	primary, secondary, tertiary := PixelAccents(dark, p)
	warn := p.Warning
	if warn.A == 0 {
		warn = def.Warning
	}
	danger := p.Danger
	if danger.A == 0 {
		danger = def.Danger
	}
	success := p.Success
	if success.A == 0 {
		success = def.Success
	}
	canvas := p.Canvas
	if canvas.A == 0 {
		canvas = def.Canvas
	}
	surfaceSubtle := p.SurfaceSubtle
	if surfaceSubtle.A == 0 {
		surfaceSubtle = def.SurfaceSubtle
	}
	text := p.Text
	if text.A == 0 {
		text = def.Text
	}
	return pixelart.Palette{
		Primary:       primary,
		Secondary:     secondary,
		Tertiary:      tertiary,
		Warning:       warn,
		Danger:        danger,
		Success:       success,
		Text:          text,
		BorderStrong:  p.BorderStrong,
		Canvas:        canvas,
		SurfaceSubtle: surfaceSubtle,
	}
}

func RenderPixelKongMark(size float32, dark bool, p Palette, running func() bool, disableMotion bool) ui.Element {
	return pixelart.RenderKongMark(size, dark, toPixelArtPalette(dark, p), running, disableMotion)
}

func RenderPixelOrbitSpinner(size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return pixelart.RenderOrbitSpinner(size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func RenderSessionLoadingSprite(sessionID string, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return pixelart.RenderSessionLoader(sessionID, size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func RenderPixelPlanetBadge(size float32, dark bool, p Palette) ui.Element {
	return pixelart.RenderPlanetBadge(size, toPixelArtPalette(dark, p))
}

func RenderPixelStatusGlyph(status string, size float32, overrideCol s.Color, dark bool, p Palette, disableMotion bool) ui.Element {
	return pixelart.RenderStatusGlyph(status, size, overrideCol, dark, toPixelArtPalette(dark, p), disableMotion)
}

func RenderPixelProgressRing(key string, size float32, pct func() float32, accent s.Color, disableMotion bool) ui.Element {
	return pixelart.RenderProgressRing(key, size, pct, accent, disableMotion)
}

func RenderPixelStateDot(size float32, base, hi s.Color, busy, disableMotion bool) ui.Element {
	return pixelart.RenderStateDot(size, base, hi, busy, disableMotion)
}

func DrawPixelCornerBrackets(pt *ui.Painter, r ui.Rect, arm float32, thick float32, col s.Color) {
	pixelart.DrawCornerBrackets(pt, r, arm, thick, col)
}

func RenderPixelChoiceBackdrop(dark bool, p Palette) ui.Element {
	return pixelart.RenderChoiceBackdrop(dark, toPixelArtPalette(dark, p))
}

func RenderPixelPendingBeacon(size float32, col s.Color) ui.Element {
	return pixelart.RenderPendingBeacon(size, col)
}

func DrawTrayPixelBackgroundAndHeader(pt *ui.Painter, cardRect ui.Rect, trayBg s.Color, hdrH, rightReserve float32, dark bool, p Palette) {
	pixelart.DrawTrayBackgroundAndHeader(pt, cardRect, trayBg, hdrH, rightReserve, dark, toPixelArtPalette(dark, p))
}

func DrawHD2DGlow(pt *ui.Painter, cx, cy, r float32, c s.Color, a float32) {
	cosmos.DrawGlow(pt, cx, cy, r, c, a)
}

// CrystalRim is the edge of a panel, lighter where light falls on it and tinted
// by focus, from 0 to 1. It takes the place of the panel's shadows: under are
// those it casts.
func CrystalRim(dark, highContrast bool, p Palette, focus float32, under ...s.BoxShadow) s.Attr {
	return pixelart.CrystalRim(dark, highContrast, toPixelArtPalette(dark, p), focus, under...)
}

func DrawHD2DPixelLattice(pt *ui.Painter, r ui.Rect, pitch, alpha float32, dark bool, p Palette) {
	pixelart.DrawPixelLattice(pt, r, pitch, alpha, dark, p.Text)
}

func RenderHD2DDitherProgressBar(key string, p Palette, spec pixelart.DitherProgressBarSpec) ui.Element {
	spec.Key = key
	spec.Palette = toPixelArtPalette(spec.Dark, p)
	return pixelart.RenderDitherProgressBar(spec)
}

func HD2DMicroShakeOffset(now, at time.Time, amp float32, disableMotion bool) (dx, dy float32, active bool) {
	return pixelart.MicroShakeOffset(now, at, amp, disableMotion)
}

func DrawHD2DShockwaveBurst(pt *ui.Painter, ox, oy, raw, scale float32, dark bool, p Palette) {
	pixelart.DrawShockwaveBurst(pt, ox, oy, raw, scale, dark, toPixelArtPalette(dark, p))
}

func RenderHD2DStaggeredText(spec pixelart.StaggeredTextSpec) ui.Element {
	return pixelart.RenderStaggeredText(spec)
}
