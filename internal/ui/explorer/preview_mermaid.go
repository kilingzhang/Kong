package explorer

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
)

const (
	// A diagram is no higher than mermaidMaxHeight, and scrolls from there on.
	mermaidMaxHeight = 560
	mermaidMinHeight = 80
	// One that has to be made smaller than mermaidLeastFit to fit in width is
	// drawn no smaller than mermaidLeastScale, and scrolls.
	mermaidLeastFit   = 0.68
	mermaidLeastScale = 0.78
	// mermaidBeside is the room beside a diagram, both sides together.
	mermaidBeside = 20
	// mermaidMostPixels is the longest side of the picture that is painted.
	mermaidMostPixels = 4096
)

type mermaidRendered = previewfmt.MermaidRendered

func mermaidThemeFor(dark bool, p kit.Palette, uiFont, monoFont string) (theme previewfmt.MermaidThemeKey, ground s.Color) {
	colors := previewfmt.MermaidPalette{
		Canvas: p.Canvas, SurfaceSubtle: p.SurfaceSubtle, SurfaceRaised: p.SurfaceRaised, Text: p.Text, Muted: p.Muted, BorderStrong: p.BorderStrong,
		Accent: p.Accent, Danger: p.Danger, Info: p.Info, Success: p.Success, Warning: p.Warning, PixelSecondary: p.PixelSecondary, PixelTertiary: p.PixelTertiary,
	}
	return previewfmt.MermaidThemeFor(dark, colors, uiFont, monoFont), previewfmt.MermaidDiagramBg(dark, colors)
}

// mermaidFit is how a diagram stands in a card: as large as it is drawn, and
// which ways it scrolls.
type mermaidFit struct {
	w, h          float32
	aside, upward bool
}

func fitMermaid(res *mermaidRendered, room float32) mermaidFit {
	room = max(0, room-mermaidBeside)
	fit := float32(1)
	if room > 0 && res.Width > room {
		fit = room / res.Width
	}
	at := mermaidFit{aside: room > 0 && fit < mermaidLeastFit, upward: res.Height*fit > mermaidMaxHeight}
	scale := fit
	if at.aside || at.upward {
		scale = max(mermaidLeastScale, fit)
	}
	whole := func(v float32) float32 { return max(1, float32(math.Round(float64(v)))) }
	at.w, at.h = whole(res.Width*scale), whole(res.Height*scale)
	return at
}

// mermaid is a card with a diagram and its source.
type mermaid struct {
	ex    *Controller
	p     kit.Palette
	res   *mermaidRendered
	title string
}

// renderMermaidBlock draws the diagram that a block of code describes.
func (ex *Controller) renderMermaidBlock(p kit.Palette, b *markdown.CodeBlockView) {
	tx, dark := ex.host.Tx(), kit.IsDark()
	theme, ground := mermaidThemeFor(dark, p, ex.host.UIFontFamily(), ex.host.MonoFontFamily())
	drawn := ui.NewMemo(func() *mermaidRendered {
		if b.Open() {
			return nil // it is still being written
		}
		return previewfmt.RenderMermaidSVG(b.Code(), theme)
	})
	ui.DynamicOn(drawn.Get, func(res *mermaidRendered) {
		if res == nil || res.SVG == nil {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Show(func() bool { return !b.Open() }, func() {
					line(tx.FilePreviewMermaidUnsupported(), kit.FontCaption, s.TextColor(p.Tertiary))
				})
				markdown.DefaultCodeBlock(b)
			})
			return
		}
		m := &mermaid{ex: ex, p: p, res: res, title: "Mermaid"}
		kind := previewfmt.MermaidDiagramTypeLabel(res.DiagramType)
		if kind != "" {
			m.title += " · " + kind
		}
		source := kit.KeptOpen("mermaid-source-" + b.Code())
		ui.Column().Style(s.Width(s.Fill), s.Radius(10), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(func() {
			space := kit.Space()
			ui.Row().Style(s.Padding(5, 10), s.Gap(6), s.Background(p.SurfaceSubtle)).Children(func() {
				kit.DiagramIcon.StandardView(p.Accent)
				line("Mermaid", kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(p.Text.Alpha(0.84))).Unselectable()
				if kind != "" {
					line("· "+kind, kit.FontCaption, s.TextColor(p.Tertiary)).Unselectable()
				}
				ui.Spacer()
				label := func() string { return pick(source.Get(), tx.FilePreviewModeRendered(), tx.FilePreviewModeSource()) }
				m.button(label, func() { source.Set(!source.Peek()) }).Children(func() {
					line(label, kit.FontCaption, s.FontWeight(kit.WeightMedium)).Unselectable()
				})
				ui.Show(func() bool { return !source.Get() }, func() {
					m.button(tx.AgentImagePreviewZoomIn, m.open).Children(func() { kit.ZoomIcon.StandardView(p.Muted) })
				})
				b.CopyButton()
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(p.Border))
			ui.Show(source, func() {
				ui.Column().Style(s.Width(s.Fill), s.Background(p.SurfaceSubtle)).Children(func() { b.Body() })
			}, func() { m.diagram(func() float32 { return space().Width }) })
		})
	})
}

func (m *mermaid) button(label func() string, click func()) ui.Element {
	return ui.ButtonBase().Label(label).Tooltip(label).Style(s.Padding(3, 7), s.Radius(5), s.Gap(4), s.TextColor(m.p.Muted),
		kit.Hovered(s.Background(m.p.Hover), s.TextColor(m.p.Text)), s.Pressed(s.Background(m.p.Pressed), s.TextColor(m.p.Text))).OnClick(click)
}

// open shows the diagram in the viewer over the window.
func (m *mermaid) open() {
	whole := func(v float32) int { return max(1, int(math.Ceil(float64(v)))) }
	m.ex.host.OpenImagePreview(PictureView{Label: m.title, Src: m.res.SVG, Width: whole(m.res.Width), Height: whole(m.res.Height)})
}

// diagram is the picture in a card as wide as room.
func (m *mermaid) diagram(room func() float32) {
	fit := ui.NewMemo(func() mermaidFit { return fitMermaid(m.res, room()) })
	picture := ui.NewMemo(func() ui.ImageSource { return m.picture(fit.Get()) })
	frame := ui.Box().Style(s.Width(s.Fill), s.Dynamic(func() s.Attr {
		switch at := fit.Get(); {
		case at.upward:
			return s.Of(s.Overflow(s.ScrollBoth), s.MinHeight(mermaidMinHeight), s.MaxHeight(mermaidMaxHeight))
		case at.aside:
			return s.Of(s.Overflow(s.ScrollX), s.Padding(6, 10))
		}
		return s.Of(s.Align(s.Center), s.Padding(6, 10))
	}))
	frame.Children(func() {
		ui.Row().Style(s.AlignSelf(s.Start), s.MinWidth(s.Percent(100)), s.Justify(s.Center)).Children(func() {
			ui.Image(picture).Fit(ui.Contain).Role(ui.RoleImage).Label(m.title).Tooltip(m.ex.host.Tx().AgentImagePreviewZoomIn()).
				Style(s.Width(func() float32 { return fit.Get().w }), s.Height(func() float32 { return fit.Get().h }), s.NoShrink(true), s.Cursor(s.CursorZoomIn)).OnClick(m.open)
		})
	})
}

// picture is the diagram painted once for the size that it shows at, so that
// scrolling past it draws no paths.
func (m *mermaid) picture(at mermaidFit) ui.ImageSource {
	sharp := pick[float32](m.ex.host.IsDesktopPlatform(), 2, 3)
	pixels := func(v float32) int { return max(1, min(mermaidMostPixels, int(math.Round(float64(v*sharp))))) }
	if painted := m.res.RasterizedBitmap(pixels(at.w), pixels(at.h)); painted != nil {
		return painted
	}
	return m.res.SVG
}
