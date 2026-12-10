package labelmotion

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// The label paints white glyphs over a black text shadow. Red gives glyph
// coverage, and the remaining alpha gives the shadow coverage behind it.
var shimmerShader = sync.OnceValue(func() *shader.Shader {
	return shader.MustCompile(`package main

var Center float
var Sigma float
var Base vec4
var Highlight vec4
var Glow vec4

func ColorEffect(pos vec2, mask vec4) vec4 {
	d := (pos.x - Center) / Sigma
	weight := exp(-d * d)
	ink := mix(Base, Highlight, 0.95 * pow(weight, 0.82))
	glow := max(0, (weight - 0.14) / 0.86)
	inkAlpha := ink.a * mask.r
	glowAlpha := Glow.a * glow * glow * max(0, mask.a - mask.r)
	return vec4(ink.rgb * inkAlpha + Glow.rgb * glowAlpha, inkAlpha + glowAlpha)
}`)
})

type shimmerEffect struct {
	width float32
	base  ui.Color
	style Style
}

func (e shimmerEffect) EffectMargin() ui.Point {
	if e.style.Glow.A == 0 {
		return ui.Point{}
	}
	return ui.Point{X: shimmerGlowBlur, Y: shimmerGlowBlur}
}

type shimmerWidthKey struct{}

type shimmerWidthCache struct {
	text     string
	fontSize float32
	weight   int
	width    float32
}

func (e shimmerEffect) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	band := agentShimmerBandAt(p.Now(), e.width, e.style)
	shimmerShader().Effect(shader.Options{
		Uniforms: map[string]any{
			"Center":    band.bandX,
			"Sigma":     band.sigma,
			"Base":      e.base,
			"Highlight": band.highlight,
			"Glow":      band.glow,
		},
		MaxSampleOffset: e.EffectMargin(),
	}).PaintEffect(p, box, content, inset)
	p.AnimationFrame()
}

func renderAgentShimmerText(c *ui.Context, text string, fontSize float32, color ui.Color, style Style) {
	span := ui.Span{Text: text, Size: fontSize, Weight: style.Weight, Features: "tnum"}
	label := ui.RichText(c, span).TextColor(color).SingleLine().Shrink(1).MinWidth(0)
	wCache := ui.Local(label, shimmerWidthKey{}, func() shimmerWidthCache { return shimmerWidthCache{} })
	if wCache.text != text || wCache.fontSize != fontSize || wCache.weight != style.Weight {
		wCache.width, _ = c.MeasureText(0, span)
		wCache.text = text
		wCache.fontSize = fontSize
		wCache.weight = style.Weight
	}
	width := wCache.width
	if width > 460 {
		label.Ellipsis("…")
	}
	if width < 1 || c.WindowHidden() {
		return
	}
	if style.Lightweight || isTouchLightweight(c) {
		if style.Highlight.A > 0 {
			label.TextColor(color.Mix(style.Highlight, 0.20))
		}
		return
	}
	label.TextColor(ui.RGB(255, 255, 255)).Effect(shimmerEffect{width: width, base: color, style: style})
	if style.Glow.A != 0 {
		label.TextShadow(0, 0, shimmerGlowBlur, ui.RGB(0, 0, 0))
	}
}
