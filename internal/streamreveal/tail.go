package streamreveal

import (
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Most effects change how the newest letters look, not where they stand. Those
// letters are laid out a moment before they show, unseen, and painted over
// their place as they come in: a frame that only paints costs a small part of
// one that builds the whole window, and a reply streams for minutes. The window
// is built when more text arrives, or when the front reaches the end of what is
// laid out.

const (
	// tailRate is how many times a second the letters coming in are painted.
	// At 30 a reply visibly stuttered: a piece of text that arrives between two
	// steps moves the next one, and the gaps went from one refresh to three. The
	// shimmer of a working chat paints at the same rate, in the same frames.
	tailRate = 60
	// revealStep is how long after a frame the next step is due where a step
	// builds the window: in code and tables, and for the effects that move
	// letters. Short of a sixtieth of a second, for the frame to make the
	// refresh at that mark, and past one of a 120 Hz display.
	revealStep = 12 * time.Millisecond
	// unpaintedStep is when a reply that nothing paints, as one scrolled out of
	// view, goes on.
	unpaintedStep = 250 * time.Millisecond
	// aheadSec is how far ahead of the front text is laid out: a little more
	// than the time between two builds that take in what arrived.
	aheadSec = 0.25
)

// paintsTail reports whether effect only changes how letters look.
func paintsTail(effect string) bool {
	return effect == EffectSoftEdge || effect == EffectBlurIn || effect == EffectDecode
}

// layAhead lays out what the front reaches next, up to the end of the line: a
// new line may start a block of another kind. Code goes on until its closing
// marks, so there the next line is laid out too, and the one after it as the
// front comes to that: the view scrolls a line at a time. What was laid out
// stays.
func (tr *Tracker) layAhead(ahead, code bool) {
	newLine := func(g revealGroup) bool { return g.Space && strings.ContainsRune(g.Text, '\n') }
	tr.laid, tr.nextLine = max(tr.laid, tr.visibleGroups), 0
	if i := slices.IndexFunc(tr.groups[tr.visibleGroups:tr.laid], newLine); i >= 0 {
		tr.nextLine = tr.visibleGroups + i + 1
	}
	for reach := tr.shown + max(tr.rate, defaultBaseCPS)*aheadSec; ahead && tr.laid < len(tr.groups); tr.laid++ {
		g := tr.groups[tr.laid]
		if g.RuneStart > reach {
			return
		}
		if newLine(g) {
			if !code || tr.nextLine > 0 || fenceLine(tr.src[g.ByteEnd:]) {
				return
			}
			tr.nextLine = tr.laid + 1
		}
	}
}

// laidByteEnd is where the text that is laid out ends.
func (tr *Tracker) laidByteEnd() int {
	switch {
	case tr.laid <= tr.visibleGroups:
		return tr.shownByteEnd()
	case tr.laid >= len(tr.groups):
		return len(tr.src)
	}
	return tr.groups[tr.laid-1].ByteEnd
}

// paintStep moves the front on in a frame that only paints, within what is laid
// out, and reports whether the window has to be built for it to go on.
func (tr *Tracker) paintStep(now time.Time, cfg Config) bool {
	if tr.settled || !now.After(tr.lastTick) {
		return false
	}
	tr.painted = true
	tr.move(now, cfg, tr.laid)
	return tr.settled || tr.visibleGroups >= tr.laid && tr.laid < len(tr.groups) ||
		tr.nextLine > 0 && tr.visibleGroups >= tr.nextLine
}

// paintCode has the code at the end of the text painted as it comes in, from
// where the front is as the window is built.
func (tr *Tracker) paintCode(c *ui.Context, reveal *markdown.Reveal, cfg Config) bool {
	painter, ok := any(reveal).(codePainter)
	if !ok || !paintsTail(cfg.Effect) {
		return false
	}
	painter.PaintCodeUpTo(tr.shownByteEnd(), func(pt *ui.Painter) int {
		if tr.paintStep(pt.Now(), cfg) {
			c.Invalidate()
		}
		if tr.Active() {
			pt.AnimationFrameRate(tailRate)
		}
		return tr.shownByteEnd()
	})
	return true
}

// codePainter is a Reveal that can show code up to where the front is as it
// paints. The MyGo that go.mod names has none yet, so there each step in code
// builds the window.
type codePainter interface {
	PaintCodeUpTo(from int, front func(pt *ui.Painter) int)
}

// nextBuild is when text whose end nothing paints is built again: at the next
// step, but in a row of a table, which comes in whole, only as the front comes
// to its end. held is how much of the text shows.
func (tr *Tracker) nextBuild(held int) time.Duration {
	at := tr.shownByteEnd()
	if held >= at || !tableLine(tr.src[held:]) {
		return revealStep
	}
	end := strings.IndexByte(tr.src[at:], '\n')
	if end < 0 {
		return unpaintedStep // the text that ends it builds the window
	}
	row := sort.Search(len(tr.groups), func(i int) bool { return tr.groups[i].ByteEnd > at+end })
	if row == len(tr.groups) {
		return unpaintedStep
	}
	d := time.Duration((tr.groups[row].RuneEnd - tr.shown) / max(tr.rate, 1) * float64(time.Second))
	return min(max(d, revealStep), unpaintedStep)
}

// renderTailBlock lays out runs unseen and paints them over it as the front
// comes to them.
func renderTailBlock(c *ui.Context, bs resolvedBlockStyle, runs []styledInlineRun, tr *Tracker, cfg Config) ui.Element {
	hidden := make([]ui.Span, 0, len(runs))
	for _, r := range runs {
		hidden = append(hidden, r.toSpan(safeSpanColor(r.Color, 0), ui.Color{}, ui.TextShadow{}))
	}
	font := ui.Font{Family: bs.Font, Size: bs.BodySize}
	return ui.RichText(c, hidden...).DrawOver(func(pt *ui.Painter, box ui.Rect) {
		now := pt.Now()
		if tr.paintStep(now, cfg) {
			c.Invalidate()
		}
		var spans []ui.Span
		var slots []decodeSlot
		switch cfg.Effect {
		case EffectBlurIn:
			spans = blurInSpans(runs, tr, cfg, now)
		case EffectDecode:
			spans, slots = decodeSpans(runs, tr, cfg, now)
		default:
			spans = softEdgeSpans(runs, tr, cfg, now)
		}
		if layout := shapeBlockLayout(spans, font, bs.LineHeight, box.W); layout != nil {
			// Letters without a color, those still unseen, take none.
			pt.TextLayout(layout, box.X, box.Y, ui.Color{})
			paintObjects(pt, box, layout, runs, tr)
			paintDecodeSlots(pt, box, layout, slots, cfg, now)
		}
		if tr.Active() {
			pt.AnimationFrameRate(tailRate)
		}
	})
}

// paintObjects draws the icons and formulas of runs the front has come to.
func paintObjects(pt *ui.Painter, box ui.Rect, layout *ui.TextLayout, runs []styledInlineRun, tr *Tracker) {
	var objects []*markdown.InlineObject
	for _, r := range runs {
		if r.Object == nil {
			continue
		}
		o := r.Object
		if _, _, reached := tr.groupForByte(r.StartByte); math.IsInf(reached, -1) {
			o = nil
		}
		for range utf8.RuneCountInString(r.Text) {
			objects = append(objects, o)
		}
	}
	if len(objects) == 0 {
		return
	}
	for i, at := range layout.Objects() {
		if i < len(objects) && objects[i] != nil && objects[i].Draw != nil {
			objects[i].Draw(pt, ui.Rect{X: box.X + at.Rect.X, Y: box.Y + at.Rect.Y, W: at.Rect.W, H: at.Rect.H})
		}
	}
}
