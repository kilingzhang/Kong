package streamreveal

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

var pixelTrailShader = sync.OnceValue(func() *shader.Shader {
	return shader.MustCompile(`package main

var Coarse0 vec4
var Coarse1 vec4
var Coarse2 vec4
var Coarse3 vec4
var Half0 vec4
var Half1 vec4
var Half2 vec4
var Half3 vec4
var CoarseCount float
var HalfCount float
var FullPx float
var HalfPx float
var ToneAlpha float

func inRect(p vec2, r vec4) bool {
	return r.z > r.x && r.w > r.y && p.x >= r.x && p.x < r.z && p.y >= r.y && p.y < r.w
}

func sampleCell(pos vec2, cellPx float, tone float) vec4 {
	if cellPx <= 1.0 {
		return layerAt(pos)
	}
	q := floor(pos/vec2(cellPx, cellPx)) * vec2(cellPx, cellPx)
	s0 := layerSample(q + vec2(cellPx*0.25, cellPx*0.25))
	s1 := layerSample(q + vec2(cellPx*0.75, cellPx*0.25))
	s2 := layerSample(q + vec2(cellPx*0.25, cellPx*0.75))
	s3 := layerSample(q + vec2(cellPx*0.75, cellPx*0.75))
	cov := s0.a + s1.a + s2.a + s3.a
	if cov < 0.20 {
		return vec4(0, 0, 0, 0)
	}
	rgb := (s0.rgb + s1.rgb + s2.rgb + s3.rgb) / cov
	alpha := clamp(cov*1.15, 0.38, 1.0) * tone
	return vec4(rgb*alpha, alpha)
}

func LayerEffect(pos vec2) vec4 {
	if CoarseCount > 0.5 && inRect(pos, Coarse0) {
		return sampleCell(pos, FullPx, ToneAlpha)
	}
	if CoarseCount > 1.5 && inRect(pos, Coarse1) {
		return sampleCell(pos, FullPx, ToneAlpha)
	}
	if CoarseCount > 2.5 && inRect(pos, Coarse2) {
		return sampleCell(pos, FullPx, ToneAlpha)
	}
	if CoarseCount > 3.5 && inRect(pos, Coarse3) {
		return sampleCell(pos, FullPx, ToneAlpha)
	}
	halfTone := clamp(ToneAlpha+0.25, 0.0, 1.0)
	if HalfCount > 0.5 && inRect(pos, Half0) {
		return sampleCell(pos, HalfPx, halfTone)
	}
	if HalfCount > 1.5 && inRect(pos, Half1) {
		return sampleCell(pos, HalfPx, halfTone)
	}
	if HalfCount > 2.5 && inRect(pos, Half2) {
		return sampleCell(pos, HalfPx, halfTone)
	}
	if HalfCount > 3.5 && inRect(pos, Half3) {
		return sampleCell(pos, HalfPx, halfTone)
	}
	return layerAt(pos)
}
`)
})

type pixelParticleSlot struct {
	RuneStart int
	RuneIdx   int
	Color     ui.Color
	Progress  float64
}

type pixelTrailSlot struct {
	RuneIdx int
	Tier    int // 2 = coarse (fullPx), 1 = half (halfPx)
}

type pixelTrailEffect struct {
	spans     []ui.Span
	baseFont  ui.Font
	lineH     float32
	slots     []pixelTrailSlot
	particles []pixelParticleSlot
}

func (e *pixelTrailEffect) EffectMargin() ui.Point {
	return ui.Point{X: 16, Y: 10}
}

func (e *pixelTrailEffect) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	if p == nil || content == nil {
		return
	}
	layout := shapeBlockLayout(e.spans, e.baseFont, e.lineH, box.W)
	var coarseRects, halfRects []ui.Rect
	if layout != nil {
		for _, sl := range e.slots {
			rects := layout.SelectionRects(ui.TextInputRange{Start: sl.RuneIdx, End: sl.RuneIdx + 1})
			for _, r := range rects {
				if r.W <= 0 || r.H <= 0 {
					continue
				}
				switch sl.Tier {
				case 2:
					coarseRects = appendMergedLineRect(coarseRects, r)
				case 1:
					halfRects = appendMergedLineRect(halfRects, r)
				}
			}
		}
	}

	s := pixelTrailShader()
	fx := s.Effect(shader.Options{
		MaxSampleOffset: e.EffectMargin(),
		Uniforms: map[string]any{
			"Coarse0":     rectUniformAt(coarseRects, 0),
			"Coarse1":     rectUniformAt(coarseRects, 1),
			"Coarse2":     rectUniformAt(coarseRects, 2),
			"Coarse3":     rectUniformAt(coarseRects, 3),
			"Half0":       rectUniformAt(halfRects, 0),
			"Half1":       rectUniformAt(halfRects, 1),
			"Half2":       rectUniformAt(halfRects, 2),
			"Half3":       rectUniformAt(halfRects, 3),
			"CoarseCount": float32(min(len(coarseRects), 4)),
			"HalfCount":   float32(min(len(halfRects), 4)),
			"FullPx":      pixelFullSize,
			"HalfPx":      pixelHalfSize,
			"ToneAlpha":   pixelToneAlpha,
		},
	})
	fx.PaintEffect(p, box, content, inset)

	if layout == nil || len(e.particles) == 0 {
		return
	}
	for _, pt := range e.particles {
		rects := layout.SelectionRects(ui.TextInputRange{Start: pt.RuneIdx, End: pt.RuneIdx + 1})
		if len(rects) == 0 {
			continue
		}
		sr := rects[0]
		if sr.W <= 0 || sr.H <= 0 {
			continue
		}
		prog := clamp01(pt.Progress)
		if prog >= 1 {
			continue
		}
		eased := float32(1 - (1-prog)*(1-prog))
		sz := pixelFullSize
		if prog >= 0.5 {
			sz = pixelHalfSize
		}
		col := pt.Color.Alpha(pixelToneAlpha * float32(1.0-0.35*prog))
		for k := 0; k < pixelBitsPerChar; k++ {
			h := hash2(pt.RuneStart, k+7)
			u0 := float32(h&0xFF) / 255.0
			u1 := float32((h>>8)&0xFF) / 255.0
			backBlocks := float32(2 + ((h >> 16) % 3))
			riseBlocks := float32(0.5 + float32((h>>20)%2)*0.75)
			sx := sr.X + sr.W*(0.15+0.65*u0)
			sy := sr.Y + sr.H*(0.30+0.42*u1)
			px := sx - backBlocks*pixelFullSize*eased
			py := sy - riseBlocks*pixelFullSize*eased
			// Snap particles to whole pixel-grid steps matching crisp pixel art.
			px = float32(int(px))
			py = float32(int(py))
			p.Fill(ui.Rect{X: box.X + px, Y: box.Y + py, W: sz, H: sz}, col, 0)
		}
	}
}

func appendMergedLineRect(rects []ui.Rect, r ui.Rect) []ui.Rect {
	padY := float32(1.0)
	expanded := ui.Rect{X: r.X - 1, Y: r.Y - padY, W: r.W + 2, H: r.H + 2*padY}
	if len(rects) > 0 {
		last := &rects[len(rects)-1]
		sameLine := abs32(last.Y-expanded.Y) <= 4 && abs32((last.Y+last.H)-(expanded.Y+expanded.H)) <= 4
		if sameLine {
			x0 := min(last.X, expanded.X)
			y0 := min(last.Y, expanded.Y)
			x1 := max(last.X+last.W, expanded.X+expanded.W)
			y1 := max(last.Y+last.H, expanded.Y+expanded.H)
			*last = ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			return rects
		}
	}
	return append(rects, expanded)
}

func rectUniformAt(rects []ui.Rect, idx int) []float32 {
	if idx < 0 || idx >= len(rects) {
		return []float32{0, 0, 0, 0}
	}
	r := rects[idx]
	return []float32{r.X, r.Y, r.X + r.W, r.Y + r.H}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
