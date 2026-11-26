package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/pixelart"
)

func toPixelArtPalette(dark bool, p uiPalette) pixelart.Palette {
	def := uiColors(dark)
	primary, secondary, tertiary := pixelAccents(dark, p)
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

func renderPixelKongMark(c *ui.Context, size float32, dark bool, p uiPalette, anyRunning, disableMotion bool) ui.Element {
	return pixelart.RenderKongMark(c, size, dark, toPixelArtPalette(dark, p), anyRunning, disableMotion)
}

func renderPixelOrbitSpinner(c *ui.Context, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return pixelart.RenderOrbitSpinner(c, size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func renderSessionLoadingSprite(c *ui.Context, sessionID string, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return pixelart.RenderSessionLoader(c, sessionID, size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func renderPixelLoaderKind(c *ui.Context, kind pixelart.LoaderKind, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return pixelart.RenderLoader(c, kind, size, dark, toPixelArtPalette(dark, p), disableMotion)
}

func renderPixelTurnGlint(c *ui.Context, size float32, prog float32, dark bool, p uiPalette) ui.Element {
	return pixelart.RenderTurnGlint(c, size, prog, dark, toPixelArtPalette(dark, p))
}

func renderPixelPlanetBadge(c *ui.Context, size float32, dark bool, p uiPalette) ui.Element {
	return pixelart.RenderPlanetBadge(c, size, toPixelArtPalette(dark, p))
}

func renderPixelStatusSprite(c *ui.Context, status string, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return pixelart.RenderStatusGlyph(c, status, size, ui.Color{}, dark, toPixelArtPalette(dark, p), disableMotion)
}

func renderPixelStatusGlyph(c *ui.Context, status string, size float32, overrideCol ui.Color, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return pixelart.RenderStatusGlyph(c, status, size, overrideCol, dark, toPixelArtPalette(dark, p), disableMotion)
}

func renderPixelProgressRing(c *ui.Context, key string, size, pct float32, accent ui.Color, disableMotion bool) ui.Element {
	return pixelart.RenderProgressRing(c, key, size, pct, accent, disableMotion)
}

func renderPixelStateDot(c *ui.Context, size float32, base, hi ui.Color, busy, disableMotion bool) ui.Element {
	return pixelart.RenderStateDot(c, size, base, hi, busy, disableMotion)
}

func drawPixelCornerBrackets(pt *ui.Painter, r ui.Rect, arm float32, thick float32, col ui.Color) {
	pixelart.DrawCornerBrackets(pt, r, arm, thick, col)
}

func renderPixelChoiceBackdrop(c *ui.Context, dark bool, p uiPalette) ui.Element {
	return pixelart.RenderChoiceBackdrop(c, dark, toPixelArtPalette(dark, p))
}

func renderPixelPendingBeacon(c *ui.Context, size float32, dark bool, p uiPalette) ui.Element {
	return pixelart.RenderPendingBeacon(c, size, dark, toPixelArtPalette(dark, p))
}

func drawTrayPixelBackgroundAndHeader(pt *ui.Painter, cardRect ui.Rect, trayBg ui.Color, hdrH, rightReserve float32, dark bool, p uiPalette) {
	pixelart.DrawTrayBackgroundAndHeader(pt, cardRect, trayBg, hdrH, rightReserve, dark, toPixelArtPalette(dark, p))
}

func drawTrayPixelStarMotes(pt *ui.Painter, r ui.Rect, dark bool, p uiPalette) {
	pixelart.DrawTrayStarMotes(pt, r, dark, toPixelArtPalette(dark, p))
}
