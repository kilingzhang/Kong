package streamreveal

import (
	"math"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	decodeLatinRunes = "acenorsuvxz0235689=+*"
	decodeThinRunes  = "il1!:;|."
	decodeCJKRunes   = "光海夜灯塔船远风雨石门星月山水云火木金土声色影时空心手言行万千百"
)

var (
	decodeLatinSlice = []rune(decodeLatinRunes)
	decodeThinSlice  = []rune(decodeThinRunes)
	decodeCJKSlice   = []rune(decodeCJKRunes)
)

// hidden is the color of a letter the front has not come to.
var hidden = s.Transparent

// letter is a letter coming in: how far the front is past it, minus infinity
// if it has not come to it, and since when it shows.
type letter struct {
	past  float64
	at    time.Time
	start float64 // where in the text it is, in runes
}

// letterAt returns the letter from byte off of the source, and false for one
// that shows as it stays.
func (tr *Tracker) letterAt(off int) (letter, bool) {
	g, at, reached := tr.groupForByte(off)
	if math.IsInf(reached, 1) {
		return letter{}, false
	}
	l := letter{at: at, start: g.RuneStart}
	// Code within a line shows as one, on its background.
	if tr.unit == UnitLetter && !(g.InnerSize > 0 && tr.src[g.ByteStart] == '`') {
		l.start = g.glyphStart(off)
	}
	l.past = reached - l.start
	return l, true
}

// paint paints a text whose letters come from the bytes from of the source.
func (r *reveal) paint(p *ui.Painter, t *ui.TextPainting, from []int) {
	runes := t.Layout.Runes
	now := p.Now()
	look := func(fn func(i int, l letter, g *ui.GlyphLook)) func(int, *ui.GlyphLook) {
		return func(i int, g *ui.GlyphLook) {
			if i >= len(from) || i >= len(runes) {
				return
			}
			l, moves := r.tr.letterAt(from[i])
			switch {
			case !moves:
			case math.IsInf(l.past, -1):
				g.Color = hidden
			case unicode.IsSpace(runes[i]):
			default:
				fn(i, l, g)
			}
		}
	}
	cfg := r.cfg
	blurFor, riseFor, bitsFor := r.tr.effectDurations(cfg)
	switch cfg.Effect {
	case EffectBlurIn:
		t.Paint(look(func(_ int, l letter, g *ui.GlyphLook) { blurIn(l, g, now, blurFor) }))
	case EffectRise:
		t.Paint(look(func(_ int, l letter, g *ui.GlyphLook) { rise(l, g, now, riseFor) }))
	case EffectDecode:
		var slots []decodeSlot
		t.Paint(look(func(i int, l letter, g *ui.GlyphLook) {
			if l.past >= decodeTailRunes {
				return
			}
			// The letter keeps its place, so that no width jumps.
			slots = append(slots, decodeSlot{i, runes[i], l, g.Color})
			g.Color = hidden
		}))
		paintDecode(p, t, slots, cfg, now)
	case EffectPixelTrail:
		var cells []pixelLetter
		var bits []pixelBit
		t.Paint(look(func(i int, l letter, g *ui.GlyphLook) {
			if size := pixelSize(l.past); size > 0 {
				cells = append(cells, pixelLetter{i, size, g.Color})
			}
			if age := now.Sub(l.at); !l.at.IsZero() && age >= 0 && age < bitsFor {
				bits = append(bits, pixelBit{i, int(math.Round(l.start)), g.Color.Mix(accentAt(cfg, 0.35), 0.25), age.Seconds() / bitsFor.Seconds()})
			}
			if len(cells) > 0 && cells[len(cells)-1].rune == i {
				g.Color = hidden
			}
		}))
		paintPixels(p, t, cells, bits)
	default:
		t.Paint(look(func(_ int, l letter, g *ui.GlyphLook) { softEdge(l, g, cfg) }))
	}
}

func accentAt(cfg Config, t float64) s.Color {
	t = clamp01(t)
	if t < 0.45 {
		return cfg.AccentTertiary.Mix(cfg.AccentSecondary, float32(t/0.45))
	}
	return cfg.AccentSecondary.Mix(cfg.AccentPrimary, float32((t-0.45)/0.55))
}

// faded is c at alpha, of its own.
func faded(c s.Color, alpha float32) s.Color {
	if alpha <= 0 {
		return hidden
	}
	return c.Alpha(alpha)
}

// softEdge has a letter come in through the accent colors.
func softEdge(l letter, g *ui.GlyphLook, cfg Config) {
	if l.past >= softEdgeRunes*softEdgeColorSpan {
		return
	}
	o := clamp01(l.past / softEdgeRunes)
	t := clamp01(l.past / (softEdgeRunes * softEdgeColorSpan))
	tint := softEdgeTintMix * (1 - t*t)
	g.Color = faded(g.Color.Mix(accentAt(cfg, t), float32(tint)), float32(o))
}

// blurIn has a letter come into focus.
func blurIn(l letter, g *ui.GlyphLook, now time.Time, dur time.Duration) {
	age := max(now.Sub(l.at), 0)
	if l.at.IsZero() || age >= dur {
		return
	}
	u := clamp01(age.Seconds() / dur.Seconds())
	o := float32(easeOut(u))
	blur := float32(1-easeOut(clamp01(u/0.60))) * blurInMaxRadius
	c := g.Color
	if blur <= 0.08 {
		g.Color = faded(c, o)
		return
	}
	crisp := float32(clamp01((u - 0.22) / 0.55))
	g.Color = faded(c, o*crisp)
	g.Shadow, g.Blur = faded(c, o*(0.95-0.28*crisp)), blur*2
}

// rise has a letter come up from under its line.
func rise(l letter, g *ui.GlyphLook, now time.Time, dur time.Duration) {
	age := max(now.Sub(l.at), 0)
	if l.at.IsZero() || age >= dur {
		return
	}
	// In steps, so that the letters of a phrase are painted as one.
	o := float32(math.Round(easeOut(age.Seconds()/dur.Seconds())*18) / 18)
	c := g.Color
	g.Color, g.DY = faded(c, o), (1-o)*riseDist
	if blur := (1 - o) * riseBlurRadius; blur > 0.08 {
		g.Shadow, g.Blur = faded(c, o*0.72), blur*2
	}
}

type decodeSlot struct {
	rune  int
	was   rune
	at    letter
	color s.Color
}

// paintDecode draws what stands for the letters not decoded yet.
func paintDecode(p *ui.Painter, t *ui.TextPainting, slots []decodeSlot, cfg Config, now time.Time) {
	for _, sl := range slots {
		box, baseline, ok := letterBox(t, sl.rune)
		if !ok || sl.at.at.IsZero() {
			continue
		}
		step := int(max(now.Sub(sl.at.at), 0) / decodeTickDur)
		glyphs := ui.Shape(string(decodeSubstitute(sl.was, int(math.Round(sl.at.start)), step)), t.Font(sl.rune))
		var w float32
		for _, g := range glyphs {
			w += g.Advance
		}
		u := clamp01(sl.at.past / decodeTailRunes)
		col := sl.color.Mix(accentAt(cfg, u), float32(0.75*(1.0-0.4*u))).Alpha(float32(decodeStrength * (0.55 + 0.45*u)))
		p.Glyphs(glyphs, box.X+(box.W-w)*0.5, baseline, col)
	}
}

// letterBox returns the box of the letter at rune, and its baseline, in the
// window.
func letterBox(t *ui.TextPainting, rune int) (box ui.Rect, baseline float32, ok bool) {
	rects := t.Layout.Selection(rune, rune+1)
	if len(rects) == 0 || rects[0].W <= 0 || rects[0].H <= 0 {
		return ui.Rect{}, 0, false
	}
	r := rects[0]
	box = ui.Rect{X: t.X + r.X, Y: t.Y + r.Y, W: r.W, H: r.H}
	return box, t.Y + t.Layout.Lines[t.Layout.LineAt(rune)].Baseline, true
}

func isThinRune(r rune) bool {
	switch r {
	case 'i', 'j', 'l', 'f', 't', 'r', 'I', '1', '!', '.', ',', ';', ':', '\'', '’', '"', '|', '(', ')', '[', ']', '-':
		return true
	}
	return false
}

func decodeSubstitute(orig rune, start, step int) rune {
	h := hash2(start, step)
	if isCJK(orig) {
		return decodeCJKSlice[h%len(decodeCJKSlice)]
	}
	if isThinRune(orig) {
		return decodeThinSlice[h%len(decodeThinSlice)]
	}
	return decodeLatinSlice[h%len(decodeLatinSlice)]
}

func hash2(a, b int) int {
	h := uint32(a*374761393 + b*668265263)
	h = (h ^ (h >> 13)) * 1274126177
	h = h ^ (h >> 16)
	return int(h & 0x7fffffff)
}
