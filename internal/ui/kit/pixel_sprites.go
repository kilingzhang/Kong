package kit

import (
	"time"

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

func RenderPixelKongMark(c *ui.Context, size float32, dark bool, p Palette, anyRunning, disableMotion bool) ui.Element {
	return pixelart.RenderKongMark(c, size, dark, toPixelArtPalette(dark, p), anyRunning, disableMotion)
}

func RenderPixelOrbitSpinner(c *ui.Context, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return pixelart.RenderOrbitSpinner(c, size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func RenderSessionLoadingSprite(c *ui.Context, sessionID string, size float32, dark bool, p Palette, disableMotion bool) ui.Element {
	return pixelart.RenderSessionLoader(c, sessionID, size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func RenderPixelPlanetBadge(c *ui.Context, size float32, dark bool, p Palette) ui.Element {
	return pixelart.RenderPlanetBadge(c, size, toPixelArtPalette(dark, p))
}

func RenderPixelStatusGlyph(c *ui.Context, status string, size float32, overrideCol ui.Color, dark bool, p Palette, disableMotion bool) ui.Element {
	return pixelart.RenderStatusGlyph(c, status, size, overrideCol, dark, toPixelArtPalette(dark, p), disableMotion)
}

func RenderPixelProgressRing(c *ui.Context, key string, size, pct float32, accent ui.Color, disableMotion bool) ui.Element {
	return pixelart.RenderProgressRing(c, key, size, pct, accent, disableMotion)
}

func RenderPixelStateDot(c *ui.Context, size float32, base, hi ui.Color, busy, disableMotion bool) ui.Element {
	return pixelart.RenderStateDot(c, size, base, hi, busy, disableMotion)
}

func DrawPixelCornerBrackets(pt *ui.Painter, r ui.Rect, arm float32, thick float32, col ui.Color) {
	pixelart.DrawCornerBrackets(pt, r, arm, thick, col)
}

func RenderPixelChoiceBackdrop(c *ui.Context, dark bool, p Palette) ui.Element {
	return pixelart.RenderChoiceBackdrop(c, dark, toPixelArtPalette(dark, p))
}

func RenderPixelPendingBeacon(c *ui.Context, size float32, dark bool, p Palette) ui.Element {
	return pixelart.RenderPendingBeacon(c, size, dark, toPixelArtPalette(dark, p))
}

func DrawTrayPixelBackgroundAndHeader(pt *ui.Painter, cardRect ui.Rect, trayBg ui.Color, hdrH, rightReserve float32, dark bool, p Palette) {
	pixelart.DrawTrayBackgroundAndHeader(pt, cardRect, trayBg, hdrH, rightReserve, dark, toPixelArtPalette(dark, p))
}

func DrawHD2DGlow(pt *ui.Painter, cx, cy, r float32, c ui.Color, a float32) {
	cosmos.DrawGlow(pt, cx, cy, r, c, a)
}

func ApplyHD2DCrystalRim(el ui.Element, dark, highContrast bool, p Palette, _ float32, focusStrength float32) {
	pixelart.ApplyCrystalRim(el, dark, highContrast, toPixelArtPalette(dark, p), focusStrength)
}

func DrawHD2DPixelLattice(pt *ui.Painter, r ui.Rect, pitch, alpha float32, dark bool, p Palette) {
	pixelart.DrawPixelLattice(pt, r, pitch, alpha, dark, p.Text)
}

func RenderHD2DDitherProgressBar(c *ui.Context, key string, p Palette, spec pixelart.DitherProgressBarSpec) ui.Element {
	spec.Key = key
	spec.Palette = toPixelArtPalette(spec.Dark, p)
	return pixelart.RenderDitherProgressBar(c, spec)
}

func HD2DMicroShakeOffset(now, at time.Time, amp float32, disableMotion bool) (dx, dy float32, active bool) {
	return pixelart.MicroShakeOffset(now, at, amp, disableMotion)
}

func DrawHD2DShockwaveBurst(pt *ui.Painter, ox, oy, raw, scale float32, dark bool, p Palette) {
	pixelart.DrawShockwaveBurst(pt, ox, oy, raw, scale, dark, toPixelArtPalette(dark, p))
}

func RenderHD2DStaggeredText(c *ui.Context, spec pixelart.StaggeredTextSpec) {
	pixelart.RenderStaggeredText(c, spec)
}

// RenderPixelBotAvatar draws a bot's 9x9 face from its avatar seed.
func RenderPixelBotAvatar(c *ui.Context, seed uint64, size float32, dark bool, p Palette, dimmed bool) ui.Element {
	return pixelart.RenderBotAvatar(c, seed, size, toPixelArtPalette(dark, p), dimmed)
}
