package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/pixelart"
)

func renderPixelLoaderKind(c *ui.Context, kind pixelart.LoaderKind, size float32, dark bool, p uiPalette, disableMotion bool) ui.Element {
	return pixelart.RenderLoader(c, kind, size, dark, toPixelArtPalette(dark, p), disableMotion)
}
