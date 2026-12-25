package explorer

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
)

const (
	mermaidBlockMaxHeight = 560
	mermaidMinFitScale    = 0.68
	mermaidScrollScale    = 0.78
)

type mermaidCardState struct {
	showSource bool
	cardHandle ui.Handle
	raster     mermaidCardRaster
}

type mermaidCardRaster struct {
	source        *mermaidRendered
	width, height int
	bitmap        *ui.Bitmap
}

type (
	mermaidThemeKey = previewfmt.MermaidThemeKey
	mermaidRendered = previewfmt.MermaidRendered
)

func mermaidPaletteFrom(p kit.Palette) previewfmt.MermaidPalette {
	return previewfmt.MermaidPalette{
		Canvas:         p.Canvas,
		SurfaceSubtle:  p.SurfaceSubtle,
		SurfaceRaised:  p.SurfaceRaised,
		Text:           p.Text,
		Muted:          p.Muted,
		BorderStrong:   p.BorderStrong,
		Accent:         p.Accent,
		Danger:         p.Danger,
		Info:           p.Info,
		Success:        p.Success,
		Warning:        p.Warning,
		PixelSecondary: p.PixelSecondary,
		PixelTertiary:  p.PixelTertiary,
	}
}

func mermaidDiagramBg(dark bool, p kit.Palette) ui.Color {
	return previewfmt.MermaidDiagramBg(dark, mermaidPaletteFrom(p))
}

func mermaidThemeKeyFor(dark bool, p kit.Palette, uiFont, monoFont string) mermaidThemeKey {
	return previewfmt.MermaidThemeFor(dark, mermaidPaletteFrom(p), uiFont, monoFont)
}

func renderMermaidSVG(c *ui.Context, code string, dark bool, p kit.Palette, uiFont, monoFont string) *mermaidRendered {
	return previewfmt.RenderMermaidSVG(c, code, mermaidThemeKeyFor(dark, p, uiFont, monoFont))
}

type mermaidDiagramBodyOpts struct {
	keyPrefix    string
	previewTitle string
	availW       float32
	openLightbox func()
	raster       *mermaidCardRaster
}

func (ex *Controller) renderMermaidDiagramBody(c *ui.Context, res *mermaidRendered, opts mermaidDiagramBodyOpts) {
	tx := ex.host.Tx(c)
	innerW := max(opts.availW-20, 0)
	fitScale := float32(1)
	if innerW > 0 && res.Width > innerW {
		fitScale = innerW / res.Width
	}
	fitH := res.Height * fitScale
	needsHScroll := innerW > 0 && fitScale < mermaidMinFitScale
	needsVScroll := fitH > mermaidBlockMaxHeight

	// Snap display DIPs to whole integers and rasterize into a stable cached *ui.Bitmap
	// so scrolling past subpixel offsets never triggers +/-1px SVG re-rasterization.
	rasterScale := float32(2)
	if !ex.host.IsDesktopPlatform() {
		rasterScale = 3
	}
	diagramSource := func(dispW, dispH float32) ui.ImageSource {
		pw := max(1, min(4096, int(math.Round(float64(dispW*rasterScale)))))
		ph := max(1, min(4096, int(math.Round(float64(dispH*rasterScale)))))
		raster := opts.raster
		if raster != nil && raster.source == res && raster.width == pw && raster.height == ph {
			return raster.bitmap
		}
		if bm := res.RasterizedBitmap(pw, ph); bm != nil {
			if raster != nil {
				*raster = mermaidCardRaster{source: res, width: pw, height: ph, bitmap: bm}
			}
			return bm
		}
		return res.SVG
	}

	switch {
	case needsVScroll:
		scale := float32(1)
		if innerW > 0 && res.Width > innerW {
			scale = max(mermaidScrollScale, min(float32(1), innerW/res.Width))
		}
		dispW := max(float32(1), float32(math.Round(float64(res.Width*scale))))
		dispH := max(float32(1), float32(math.Round(float64(res.Height*scale))))
		imgSrc := diagramSource(dispW, dispH)
		scroll := ui.ScrollBoth(c.Key(opts.keyPrefix + "-scroll")).
			FillWidth().MaxHeight(mermaidBlockMaxHeight).MinHeight(80)
		scroll.Children(func() {
			wrap := ui.Box(c.Key(opts.keyPrefix+"-canvas-wrap")).
				Size(dispW, dispH).Shrink(0).Margin(0, ui.Auto).
				Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn())
			wrap.Children(func() {
				ui.Image(c.Key(opts.keyPrefix+"-svg"), imgSrc).
					Size(dispW, dispH).Fit(ui.Contain).
					Role(ui.RoleImage).Label(opts.previewTitle)
			})
			if wrap.Clicked() {
				opts.openLightbox()
			}
		})
	case needsHScroll:
		scale := min(float32(1), max(mermaidScrollScale, fitScale))
		dispW := max(float32(1), float32(math.Round(float64(res.Width*scale))))
		dispH := max(float32(1), float32(math.Round(float64(res.Height*scale))))
		imgSrc := diagramSource(dispW, dispH)
		scroll := ui.ScrollHorizontal(c.Key(opts.keyPrefix+"-hscroll")).
			FillWidth().Padding(6, 10)
		scroll.Children(func() {
			wrap := ui.Box(c.Key(opts.keyPrefix+"-canvas-wrap")).
				Size(dispW, dispH).Shrink(0).
				Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn())
			wrap.Children(func() {
				ui.Image(c.Key(opts.keyPrefix+"-svg"), imgSrc).
					Size(dispW, dispH).Fit(ui.Contain).
					Role(ui.RoleImage).Label(opts.previewTitle)
			})
			if wrap.Clicked() {
				opts.openLightbox()
			}
		})
	default:
		dispW := max(float32(1), float32(math.Round(float64(res.Width*fitScale))))
		dispH := max(float32(1), float32(math.Round(float64(res.Height*fitScale))))
		if dispH > mermaidBlockMaxHeight {
			s := mermaidBlockMaxHeight / dispH
			dispW = max(float32(1), float32(math.Round(float64(dispW*s))))
			dispH = mermaidBlockMaxHeight
		}
		imgSrc := diagramSource(dispW, dispH)
		stage := ui.Column(c.Key(opts.keyPrefix+"-stage")).FillWidth().
			Padding(6, 10).AlignItems(ui.Center)
		stage.Children(func() {
			img := ui.Image(c.Key(opts.keyPrefix+"-svg"), imgSrc).
				Size(dispW, dispH).MaxWidthPercent(100).Fit(ui.Contain).
				Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn()).
				Role(ui.RoleImage).Label(opts.previewTitle)
			if img.Clicked() {
				opts.openLightbox()
			}
		})
	}
}

func (ex *Controller) renderMermaidBlock(c *ui.Context, p kit.Palette, b *markdown.CodeBlockView) {
	tx := ex.host.Tx(c)
	if b.Open {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	dark := c.Theme().Dark
	res := renderMermaidSVG(c, b.Code(), dark, p, ex.host.UIFontFamily(), ex.host.MonoFontFamily())
	if res == nil || res.SVG == nil {
		col := ui.Column(c.Key("fp-mermaid-unsupported-" + strconv.Itoa(b.Index))).FillWidth().Gap(4)
		col.Children(func() {
			ui.Text(c, tx.FilePreviewMermaidUnsupported()).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
			markdown.DefaultCodeBlock(c, b)
		})
		return
	}

	diagramBg := mermaidDiagramBg(dark, p)
	keyPrefix := "fp-mermaid-" + strconv.Itoa(b.Index)
	card := ui.Column(c.Key(keyPrefix)).FillWidth().Radius(10).
		Background(diagramBg).Border(0.5, p.Border).Clip()
	st := ui.Local(card, "mermaid-card-state", func() mermaidCardState { return mermaidCardState{} })
	var raster *mermaidCardRaster
	if st != nil {
		card.Bind(&st.cardHandle)
		raster = &st.raster
	}
	showSource := st != nil && st.showSource
	lastW := ui.Local(c.Root(), "mermaid-last-avail-w", func() float32 { return 0 })
	var availW float32
	if st != nil {
		availW = st.cardHandle.Bounds(c).W
	}
	if availW > 0 {
		*lastW = availW
	} else if *lastW > 0 {
		availW = *lastW
	} else {
		availW = ex.host.AgentChatColumnMaxWidth(ex.host.EstimatedCanvasWidth(c))
	}

	typeLabel := previewfmt.MermaidDiagramTypeLabel(res.DiagramType)
	previewTitle := "Mermaid"
	if typeLabel != "" {
		previewTitle = "Mermaid · " + typeLabel
	}
	openLightbox := func() {
		ex.host.OpenImagePreview(PictureView{
			Label: previewTitle, Src: res.SVG,
			Width:  max(1, int(math.Ceil(float64(res.Width)))),
			Height: max(1, int(math.Ceil(float64(res.Height)))),
		})
	}

	card.Children(func() {
		header := ui.Row(c.Key(keyPrefix+"-head")).FillWidth().
			Padding(5, 10).AlignItems(ui.Center).Gap(6).
			Background(p.SurfaceSubtle)
		header.Children(func() {
			kit.DiagramIcon.StandardView(c, p.Accent)
			ui.Text(c, "Mermaid").FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text.Alpha(0.84)).SingleLine().Unselectable()
			if typeLabel != "" {
				ui.Text(c, "· "+typeLabel).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine().Unselectable()
			}
			ui.Spacer(c)

			toggleLabel := tx.FilePreviewModeSource()
			if showSource {
				toggleLabel = tx.FilePreviewModeRendered()
			}
			toggleBtn := mermaidHeaderActionButton(c, keyPrefix+"-toggle", toggleLabel, toggleLabel, p, func() {
				if st != nil {
					st.showSource = !st.showSource
				}
			})
			toggleBtn.Children(func() {
				ui.Text(c, toggleLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).SingleLine().Unselectable()
			})

			if !showSource {
				zoomTip := tx.AgentImagePreviewZoomIn()
				zoomBtn := mermaidHeaderActionButton(c, keyPrefix+"-zoom", zoomTip, zoomTip, p, openLightbox)
				zoomBtn.Children(func() { kit.ZoomIcon.StandardView(c, p.Muted) })
			}

			b.CopyButton(c)
		})

		ui.Box(c).FillWidth().Height(0.5).Background(p.Border)

		if showSource {
			st.raster = mermaidCardRaster{}
			ui.Column(c.Key(keyPrefix + "-src")).FillWidth().Background(p.SurfaceSubtle).Children(func() {
				b.Body(c)
			})
			return
		}
		ex.renderMermaidDiagramBody(c, res, mermaidDiagramBodyOpts{
			keyPrefix: keyPrefix, previewTitle: previewTitle, availW: availW, openLightbox: openLightbox, raster: raster,
		})
	})
}

func mermaidHeaderActionButton(c *ui.Context, key, label, tooltip string, p kit.Palette, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).
		Padding(3, 7).Radius(5).Gap(4).AlignItems(ui.Center).
		Label(label).Tooltip(tooltip).TextColor(p.Muted)
	if btn.Pressed() {
		btn.Background(p.Pressed).TextColor(p.Text)
	} else if btn.Hovered() {
		btn.Background(p.Hover).TextColor(p.Text)
	}
	btn.OnClick(onClick)
	return btn
}
