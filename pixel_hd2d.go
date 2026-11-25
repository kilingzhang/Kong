package main

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/cosmos"
	"kong/internal/pixelart"
)

func drawHD2DGlow(pt *ui.Painter, cx, cy, r float32, c ui.Color, a float32) {
	cosmos.DrawGlow(pt, cx, cy, r, c, a)
}

func applyHD2DCrystalRim(el ui.Element, dark, highContrast bool, p uiPalette, _ float32, focusStrength float32) {
	pixelart.ApplyCrystalRim(el, dark, highContrast, toPixelArtPalette(dark, p), focusStrength)
}

func drawHD2DPixelLattice(pt *ui.Painter, r ui.Rect, pitch, alpha float32, dark bool, p uiPalette) {
	pixelart.DrawPixelLattice(pt, r, pitch, alpha, dark, p.Text)
}

func drawHD2DDitherBar(pt *ui.Painter, r ui.Rect, frac float32, dark bool, primary, secondary, tertiary ui.Color) {
	pixelart.DrawDitherBar(pt, r, frac, dark, primary, secondary, tertiary)
}

func renderHD2DDitherProgressBar(
	c *ui.Context, key string, height, frac float32, dark bool, p uiPalette, overridePrimary ui.Color, disableMotion bool,
) ui.Element {
	return pixelart.RenderDitherProgressBar(c, key, height, frac, dark, toPixelArtPalette(dark, p), overridePrimary, disableMotion)
}

func hd2dMicroShakeOffset(now, at time.Time, amp float32, disableMotion bool) (dx, dy float32, active bool) {
	return pixelart.MicroShakeOffset(now, at, amp, disableMotion)
}

func drawHD2DShockwaveBurst(pt *ui.Painter, ox, oy, raw, scale float32, dark bool, p uiPalette) {
	pixelart.DrawShockwaveBurst(pt, ox, oy, raw, scale, dark, toPixelArtPalette(dark, p))
}

func renderHD2DStaggeredText(
	c *ui.Context, key, prevText, text string, changedAt time.Time,
	fontSize float32, weight int, col ui.Color, maxW float32, disableMotion bool,
) {
	pixelart.RenderStaggeredText(c, key, prevText, text, changedAt, fontSize, weight, col, maxW, disableMotion)
}
