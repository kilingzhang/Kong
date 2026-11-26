package main

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/previewfmt"
)

const (
	mermaidBlockMaxHeight = 560
	mermaidMinFitScale    = 0.68
	mermaidScrollScale    = 0.78
)

type mermaidCardState struct {
	showSource bool
	cardHandle ui.Handle
}

type (
	mermaidThemeKey = previewfmt.MermaidThemeKey
	mermaidRendered = previewfmt.MermaidRendered
)

func mermaidPaletteFrom(p uiPalette) previewfmt.MermaidPalette {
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

func mermaidDiagramBg(dark bool, p uiPalette) ui.Color {
	return previewfmt.MermaidDiagramBg(dark, mermaidPaletteFrom(p))
}

func mermaidThemeKeyFor(dark bool, p uiPalette, uiFont, monoFont string) mermaidThemeKey {
	return previewfmt.MermaidThemeFor(dark, mermaidPaletteFrom(p), uiFont, monoFont)
}

func renderMermaidSVG(c *ui.Context, code string, dark bool, p uiPalette, uiFont, monoFont string) *mermaidRendered {
	return previewfmt.RenderMermaidSVG(c, code, mermaidThemeKeyFor(dark, p, uiFont, monoFont))
}

func prepareMermaidSVG(raw string, theme map[string]string) (string, error) {
	return previewfmt.PrepareMermaidSVG(raw, theme)
}
func resolveMermaidVars(svg string, theme map[string]string, post ...func(string) string) (string, error) {
	return previewfmt.ResolveMermaidVars(svg, theme, post...)
}
func resolveMermaidColorMix(value string) string { return previewfmt.ResolveMermaidColorMix(value) }
func promoteMermaidRectRadii(svg string) string  { return previewfmt.PromoteMermaidRectRadii(svg) }

func (a *app) renderMermaidBlock(c *ui.Context, p uiPalette, b *markdown.CodeBlockView) {
	tx := a.tx(c)
	if b.Open {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	dark := c.Theme().Dark
	code := b.Code()
	res := renderMermaidSVG(c, code, dark, p, a.uiFontFamily(), a.monoFontFamily())
	if res == nil || res.SVG == nil {
		col := ui.Column(c.Key("fp-mermaid-unsupported-" + strconv.Itoa(b.Index))).FillWidth().Gap(4)
		col.Children(func() {
			ui.Text(c, tx.FilePreviewMermaidUnsupported()).FontSize(10.5).TextColor(p.Tertiary).SingleLine()
			markdown.DefaultCodeBlock(c, b)
		})
		return
	}

	diagramBg := mermaidDiagramBg(dark, p)
	keyPrefix := "fp-mermaid-" + strconv.Itoa(b.Index)
	card := ui.Column(c.Key(keyPrefix)).FillWidth().Radius(10).
		Background(diagramBg).Border(0.5, p.Border).Clip()
	st := ui.Local(card, "mermaid-card-state", func() mermaidCardState { return mermaidCardState{} })
	if st != nil {
		card.Bind(&st.cardHandle)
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
		availW = a.agentChatColumnMaxWidth(a.estimatedCanvasWidth(c))
	}

	typeLabel := previewfmt.MermaidDiagramTypeLabel(res.DiagramType)
	previewTitle := "Mermaid"
	if typeLabel != "" {
		previewTitle = "Mermaid · " + typeLabel
	}
	openLightbox := func() {
		a.openImagePreview(
			previewTitle,
			res.SVG,
			max(1, int(math.Ceil(float64(res.Width)))),
			max(1, int(math.Ceil(float64(res.Height)))),
			0,
			nil,
		)
	}

	card.Children(func() {
		header := ui.Row(c.Key(keyPrefix+"-head")).FillWidth().
			Padding(5, 10).AlignItems(ui.Center).Gap(6).
			Background(p.SurfaceSubtle)
		header.Children(func() {
			diagramIcon.standardView(c, p.Accent)
			ui.Text(c, "Mermaid").FontSize(11).FontWeight(600).TextColor(p.Text.Alpha(0.84)).SingleLine().Unselectable()
			if typeLabel != "" {
				ui.Text(c, "· "+typeLabel).FontSize(10.5).TextColor(p.Tertiary).SingleLine().Unselectable()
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
				ui.Text(c, toggleLabel).FontSize(10.5).FontWeight(500).SingleLine().Unselectable()
			})

			if !showSource {
				zoomTip := tx.AgentImagePreviewZoomIn()
				zoomBtn := mermaidHeaderActionButton(c, keyPrefix+"-zoom", zoomTip, zoomTip, p, openLightbox)
				zoomBtn.Children(func() {
					zoomIcon.standardView(c, p.Muted)
				})
			}

			b.CopyButton(c)
		})

		ui.Box(c).FillWidth().Height(0.5).Background(p.Border)

		if showSource {
			ui.Column(c.Key(keyPrefix + "-src")).FillWidth().Background(p.SurfaceSubtle).Children(func() {
				b.Body(c)
			})
			return
		}

		innerW := max(availW-20, 0)
		fitScale := float32(1)
		if innerW > 0 && res.Width > innerW {
			fitScale = innerW / res.Width
		}
		fitH := res.Height * fitScale
		needsHScroll := innerW > 0 && fitScale < mermaidMinFitScale
		needsVScroll := fitH > mermaidBlockMaxHeight

		// Snap display DIPs to whole integers and rasterize into a stable
		// cached *ui.Bitmap so scrolling past subpixel offsets never triggers
		// ±1px SVG re-rasterization or MyGo's 30-frame picture cache eviction.
		rasterScale := float32(2)
		if !a.isDesktopPlatform() {
			rasterScale = 3
		}
		diagramSource := func(dispW, dispH float32) ui.ImageSource {
			pw := max(1, min(4096, int(math.Round(float64(dispW*rasterScale)))))
			ph := max(1, min(4096, int(math.Round(float64(dispH*rasterScale)))))
			if bm := res.RasterizedBitmap(pw, ph); bm != nil {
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
			scroll := ui.ScrollBoth(c.Key(keyPrefix + "-scroll")).
				FillWidth().MaxHeight(mermaidBlockMaxHeight).MinHeight(80)
			scroll.Children(func() {
				wrap := ui.Box(c.Key(keyPrefix+"-canvas-wrap")).
					Size(dispW, dispH).Shrink(0).Margin(0, ui.Auto).
					Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn())
				wrap.Children(func() {
					ui.Image(c.Key(keyPrefix+"-svg"), imgSrc).
						Size(dispW, dispH).Fit(ui.Contain).
						Role(ui.RoleImage).Label(previewTitle)
				})
				if wrap.Clicked() {
					openLightbox()
				}
			})
		case needsHScroll:
			scale := min(float32(1), max(mermaidScrollScale, fitScale))
			dispW := max(float32(1), float32(math.Round(float64(res.Width*scale))))
			dispH := max(float32(1), float32(math.Round(float64(res.Height*scale))))
			imgSrc := diagramSource(dispW, dispH)
			scroll := ui.ScrollHorizontal(c.Key(keyPrefix+"-hscroll")).
				FillWidth().Padding(6, 10)
			scroll.Children(func() {
				wrap := ui.Box(c.Key(keyPrefix+"-canvas-wrap")).
					Size(dispW, dispH).Shrink(0).
					Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn())
				wrap.Children(func() {
					ui.Image(c.Key(keyPrefix+"-svg"), imgSrc).
						Size(dispW, dispH).Fit(ui.Contain).
						Role(ui.RoleImage).Label(previewTitle)
				})
				if wrap.Clicked() {
					openLightbox()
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
			stage := ui.Column(c.Key(keyPrefix+"-stage")).FillWidth().
				Padding(6, 10).AlignItems(ui.Center)
			stage.Children(func() {
				img := ui.Image(c.Key(keyPrefix+"-svg"), imgSrc).
					Size(dispW, dispH).MaxWidthPercent(100).Fit(ui.Contain).
					Cursor(ui.CursorZoomIn).Tooltip(tx.AgentImagePreviewZoomIn()).
					Role(ui.RoleImage).Label(previewTitle)
				if img.Clicked() {
					openLightbox()
				}
			})
		}
	})
}

func mermaidHeaderActionButton(c *ui.Context, key, label, tooltip string, p uiPalette, onClick func()) ui.Element {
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

