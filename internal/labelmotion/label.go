// Package labelmotion draws the one-line labels that say what is going on,
// such as "Thinking for 4s". When such a label changes, what stays the same
// stays still, digits roll and words fade over into each other, and while the
// work goes on a light runs over it.
package labelmotion

import (
	"math"
	"runtime"
	"sort"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	MorphDur        = 260 * time.Millisecond
	DigitStagger    = 30 * time.Millisecond
	ShimmerPeriod   = 2000 * time.Millisecond
	shimmerGlowBlur = float32(7.0)
)

// Style is how a label looks and whether it moves.
type Style struct {
	Color         s.Color
	Weight        s.Weight
	DisableMotion bool
	// Shimmer has a light in Highlight, with a glow in Glow, run over it.
	Shimmer         bool
	Highlight, Glow s.Color
	// Lightweight has it lit a little all over in place of the running light.
	Lightweight bool
}

func isTouchLightweight(c *ui.Context) bool {
	if runtime.GOOS == "ios" || runtime.GOOS == "android" {
		return true
	}
	pr := c.Preferences()
	return pr.Pointer == ui.PointerCoarse || pr.NoHover
}

// label is what a label moves from and how it is drawn.
type label struct {
	el     ui.Element
	style  Style
	attrs  s.Attr
	hidden ui.Reader[bool]

	text   string
	pieces []piece
	since  time.Time
	takes  time.Duration
	// width is the text's, and fitting as much of it as room holds.
	width, room float32
	fitting     string
}

// RenderMorphLabel draws a label showing text, which moves as it changes, in
// the style style tells. Both are followed.
func RenderMorphLabel(key string, text func() string, fontSize float32, style func() Style) ui.Element {
	c := ui.Current()
	l := &label{hidden: c.WindowHidden(), room: -1}
	// painted says the label is drawn by paint, over its own text, which then
	// takes its room and tells assistive technology what it says.
	moving := ui.NewSignal(false)
	painted := func() bool {
		st := style()
		return moving.Get() || st.runs(c)
	}
	l.el = ui.Text(text).Key(key).Style(
		s.FontSize(fontSize), s.FontFeatures("tnum"), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: MorphDur, Ease: MorphEase}, Width: true}),
		s.Dynamic(func() s.Attr {
			st := style()
			color := st.Color
			if st.Shimmer && !st.DisableMotion && (st.Lightweight || isTouchLightweight(c)) && st.Highlight.A > 0 {
				color = color.Mix(st.Highlight, 0.20)
			}
			if painted() {
				color = s.Transparent
			}
			if st.Weight > 0 {
				return s.Of(s.TextColor(color), s.FontWeight(st.Weight))
			}
			return s.TextColor(color)
		}))
	ui.Watch(text, func(now, before string) {
		l.text, l.room = now, -1
		if st := ui.Untrack(style); st.DisableMotion || c.Instant() {
			l.pieces = nil
			return
		}
		if l.pieces, l.takes = changePieces(before, now); l.pieces == nil {
			return
		}
		since := c.Now()
		l.since = since
		moving.Set(true)
		c.After(l.takes, func() {
			if l.since.Equal(since) {
				l.pieces = nil
				moving.Set(false)
			}
		})
	})
	l.text = ui.Untrack(text)
	ui.Effect(func() {
		l.style = style()
		l.attrs = s.Of(s.FontSize(fontSize), s.FontFeatures("tnum"), s.FontWeight(l.style.Weight))
		l.room = -1
		l.hidden.Get()
		l.el.Repaint()
	})
	l.el.DrawOver(func(p *ui.Painter, box ui.Rect) {
		if len(l.pieces) > 0 || l.style.runs(c) {
			l.paint(p, box, l.style.runs(c))
		}
	})
	return l.el
}

// runs reports whether a light runs over the label.
func (st Style) runs(c *ui.Context) bool {
	return st.Shimmer && !st.DisableMotion && !st.Lightweight && !isTouchLightweight(c) && !c.Instant()
}

// paint draws the label as it is now, and asks for its next frame.
func (l *label) paint(p *ui.Painter, box ui.Rect, lit bool) {
	draw := func(c s.Color, g glow) { l.run(p, l.fit(p, box.W), box.X, box.Y, c, g) }
	if len(l.pieces) > 0 && l.wide(p) <= box.W+0.5 || len(l.pieces) > 0 && box.W >= l.width {
		elapsed := max(0, p.Now().Sub(l.since))
		if elapsed < l.takes {
			p.AnimationFrame()
			draw = func(c s.Color, g glow) { l.change(p, box, elapsed, c, g) }
		}
	}
	band := agentShimmerBandAt(0, l.wide(p), l.style)
	if !lit || !band.active || l.hidden.Peek() {
		draw(l.style.Color, glow{})
		return
	}
	paintLit(p, box, band, l.style.Color, draw)
}

// change draws the pieces of a label changing since elapsed.
func (l *label) change(p *ui.Painter, box ui.Rect, elapsed time.Duration, c s.Color, g glow) {
	x := box.X
	for i := range l.pieces {
		pc := &l.pieces[i]
		if pc.w == 0 {
			pc.oldW, pc.w = l.advance(p, pc.old), l.advance(p, pc.new)
		}
		if pc.how == stays {
			l.run(p, pc.new, x, box.Y, c, g)
			x += pc.w
			continue
		}
		at := MorphEase(float32(elapsed-pc.delay) / float32(MorphDur))
		if at >= 0.999 {
			l.run(p, pc.new, x, box.Y, c, g)
			x += pc.w
			continue
		}
		w, oldY, newY := pc.oldW+(pc.w-pc.oldW)*at, float32(0), float32(0)
		out, in := clamp01(1-at*1.45), max(0.001, clamp01((at-0.14)/0.86))
		if pc.how == rolls {
			w, out, in = max(pc.oldW, pc.w), 1-at, at
			travel := box.H * 0.72
			oldY, newY = -travel*at, travel*(1-at)
			if pc.new < pc.old {
				oldY, newY = -oldY, -newY
			}
		}
		p.Clip(ui.Rect{X: x, Y: box.Y, W: max(1, w), H: box.H}, 0, func() {
			if out > 0.01 {
				l.run(p, pc.old, x, box.Y+oldY, c.Alpha(out), glow{g.color.Alpha(out)})
			}
			l.run(p, pc.new, x, box.Y+newY, c.Alpha(in), glow{g.color.Alpha(in)})
		})
		x += w
	}
}

// run draws text at x, y.
func (l *label) run(p *ui.Painter, text string, x, y float32, c s.Color, g glow) {
	if text == "" {
		return
	}
	layout := p.ShapeText(text, l.attrs, 0)
	if g.color.A == 0 {
		p.Text(layout, x, y, c)
		return
	}
	p.TextSpans(layout, []ui.Span{{Text: text, Style: ui.TextShadow(0, 0, shimmerGlowBlur, g.color)}}, x, y, c)
}

// advance is how far text moves what comes after it, spaces at its ends
// included.
func (l *label) advance(p *ui.Painter, text string) float32 {
	if text == "" {
		return 0
	}
	return max(0, p.ShapeText("|"+text+"|", l.attrs, 0).Width-p.ShapeText("||", l.attrs, 0).Width)
}

// wide is the width of the whole label.
func (l *label) wide(p *ui.Painter) float32 {
	if l.room < 0 {
		l.width = float32(math.Ceil(float64(p.ShapeText(l.text, l.attrs, 0).Width)))
		l.room, l.fitting = 0, ""
	}
	return l.width
}

// fit returns as much of the label as room holds, with an ellipsis when that
// is not all of it.
func (l *label) fit(p *ui.Painter, room float32) string {
	if l.wide(p) <= room+0.5 {
		return l.text
	}
	if l.fitting == "" || l.room != room {
		runes := []rune(l.text)
		n := sort.Search(len(runes), func(n int) bool {
			return p.ShapeText(string(runes[:n+1])+"…", l.attrs, 0).Width > room
		})
		l.room, l.fitting = room, string(runes[:n])+"…"
	}
	return l.fitting
}
