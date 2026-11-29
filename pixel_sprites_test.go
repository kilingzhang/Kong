package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

func testPixelArtPalette(dark bool, p kit.Palette) pixelart.Palette {
	def := kit.Colors(dark)
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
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

func renderPixelLoaderKind(c *ui.Context, kind pixelart.LoaderKind, size float32, dark bool, p kit.Palette, disableMotion bool) ui.Element {
	return pixelart.RenderLoader(c, kind, size, dark, testPixelArtPalette(dark, p), disableMotion)
}
