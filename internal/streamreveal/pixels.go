package streamreveal

import (
	"math"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The pixel trail shows the letters behind the front in coarse cells, which
// turn finer, then into the letters, and has bits fly off the newest.

type pixelLetter struct {
	rune  int
	size  float32 // of its cells
	color style.Color
}

type pixelBit struct {
	rune, seed int
	color      style.Color
	progress   float64
}

// pixelSize is how large the cells of a letter are that the front is past by
// so much, 0 for one that shows as it is.
func pixelSize(past float64) float32 {
	switch {
	case past < 1+pixelTailWidth:
		return pixelFullSize
	case past < pixelTailSpan:
		return pixelHalfSize
	}
	return 0
}

// paintPixels draws letters in cells, on one grid over the text, and the bits.
func paintPixels(p *ui.Painter, t *ui.TextPainting, letters []pixelLetter, bits []pixelBit) {
	for _, l := range letters {
		box, baseline, ok := letterBox(t, l.rune)
		if !ok {
			continue
		}
		tone := pixelToneAlpha
		if l.size == pixelHalfSize {
			tone = min(tone+0.25, 1)
		}
		m := maskOf(string(t.Layout.Runes[l.rune]), t.Font(l.rune))
		// The cells the letter is in, a little over its box.
		x0, x1 := cellAt(box.X-1-t.X, l.size), cellAt(box.X+box.W+1-t.X, l.size)
		y0, y1 := cellAt(box.Y-1-t.Y, l.size), cellAt(box.Y+box.H+1-t.Y, l.size)
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				cx, cy := t.X+float32(x)*l.size, t.Y+float32(y)*l.size
				var cover float32
				for _, d := range [4][2]float32{{.25, .25}, {.75, .25}, {.25, .75}, {.75, .75}} {
					cover += m.at(cx+d[0]*l.size-box.X, cy+d[1]*l.size-baseline)
				}
				if cover < 0.20 {
					continue
				}
				p.Fill(ui.Rect{X: cx, Y: cy, W: l.size, H: l.size}, l.color.Alpha(min(max(cover*1.15, 0.38), 1)*tone), 0)
			}
		}
	}
	for _, b := range bits {
		box, _, ok := letterBox(t, b.rune)
		if !ok {
			continue
		}
		prog := clamp01(b.progress)
		eased := float32(1 - (1-prog)*(1-prog))
		size := pixelFullSize
		if prog >= 0.5 {
			size = pixelHalfSize
		}
		col := b.color.Alpha(pixelToneAlpha * float32(1.0-0.35*prog))
		for k := range pixelBitsPerChar {
			h := hash2(b.seed, k+7)
			u0, u1 := float32(h&0xFF)/255, float32((h>>8)&0xFF)/255
			back, up := float32(2+((h>>16)%3)), 0.5+float32((h>>20)%2)*0.75
			x := box.X - t.X + box.W*(0.15+0.65*u0) - back*pixelFullSize*eased
			y := box.Y - t.Y + box.H*(0.30+0.42*u1) - up*pixelFullSize*eased
			// On whole steps, as pixel art is.
			p.Fill(ui.Rect{X: t.X + float32(int(x)), Y: t.Y + float32(int(y)), W: size, H: size}, col, 0)
		}
	}
}

func cellAt(v, size float32) int { return int(math.Floor(float64(v / size))) }

// mask is how a letter covers the room around its origin on the baseline.
type mask struct {
	x, y  float32 // of its corner
	w, h  int
	cover []uint8
}

type maskKey struct {
	letter string
	font   ui.Font
}

// maskScale is how many pixels of a mask there are to a DIP.
const maskScale = 2

// masks keeps those of the letters shown last.
//
//archlint:allow ARCH-GLOBAL-MAP at most 512 letter shapes, emptied when full
var masks = map[maskKey]*mask{}

func maskOf(letter string, font ui.Font) *mask {
	k := maskKey{letter, font}
	if m := masks[k]; m != nil {
		return m
	}
	if len(masks) >= 512 {
		clear(masks)
	}
	edge := font.Size * 0.5
	w, h := int(font.Size*2.5), int(font.Size*2)
	img := ui.RenderDraw(w, h, maskScale, func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, style.RGB(0, 0, 0), 0)
		p.Glyphs(ui.Shape(letter, font), edge, font.Size*1.4, style.RGB(255, 255, 255))
	})
	m := &mask{x: -edge, y: -font.Size * 1.4, w: img.Rect.Dx(), h: img.Rect.Dy()}
	m.cover = make([]uint8, m.w*m.h)
	for i := range m.cover {
		m.cover[i] = img.Pix[4*i]
	}
	masks[k] = m
	return m
}

// at returns how much of the point is covered, x and y from the origin of the
// letter.
func (m *mask) at(x, y float32) float32 {
	px, py := int((x-m.x)*maskScale), int((y-m.y)*maskScale)
	if x < m.x || y < m.y || px >= m.w || py >= m.h {
		return 0
	}
	return float32(m.cover[py*m.w+px]) / 255
}
