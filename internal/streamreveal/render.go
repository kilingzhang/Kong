package streamreveal

import (
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// Reply is a Markdown view whose text comes in as it is written.
type Reply struct {
	*markdown.ViewElement
	r *reveal
}

// Revealed reports whether the view shows all of its text, with nothing still
// coming in. What reads it follows it.
func (r Reply) Revealed() bool { return r.r.settled.Get() }

// ComingIn reports whether text is still being written or coming in.
func (r Reply) ComingIn() bool { return r.r.writing.Get() || !r.r.settled.Get() }

// reveal is how much of a text a view shows, and what of it still moves.
type reveal struct {
	c   *ui.Context
	cfg Config
	tr  Tracker

	src       string
	streaming bool
	// held is what the view has of the text: up to where it is laid out.
	held     *ui.Signal[string]
	whole    *ui.Signal[bool] // held is all of it, and written
	writing  *ui.Signal[bool]
	settled  *ui.Signal[bool]
	cancel   func()
	loop     *ui.FrameLoop
	stepping bool // a frame to come moves the text on
	// fresh says the text was not painted since the last step: the frame that
	// step was in may still be to paint.
	fresh bool
	// painted says the end of the text was painted since the last step, code
	// that it is code.
	painted, code bool
	// built counts the steps, for the tests.
	built int
}

// Options are how RenderWith shows a text.
type Options struct {
	Markdown *markdown.Options
	// Written has the text of a view that opens on a reply half written stand
	// there at once: only what comes after it types itself in.
	Written bool
	// Config is how text comes in, that of the app's settings if nil.
	Config func() Config
}

// RenderMarkdown shows src as Markdown, its text coming in as the settings
// say while streaming tells it is being written, and until all of it came in.
func RenderMarkdown(src func() string, opts *markdown.Options, streaming func() bool) Reply {
	return RenderWith(src, streaming, Options{Markdown: opts})
}

// RenderWith is RenderMarkdown with more to say.
//
// The view is the same whether its text is still coming or came long ago: a
// reply that ends goes on in place, with what its blocks keep, as the cards
// and tables they drew.
func RenderWith(src func() string, streaming func() bool, o Options) Reply {
	c := ui.Current()
	cfg := o.Config
	if cfg == nil {
		cfg = chosen
	}
	r := &reveal{
		c: c, held: ui.NewSignal(""), whole: ui.NewSignal(false),
		writing: ui.NewSignal(false), settled: ui.NewSignal(true),
	}
	opts := &markdown.Options{}
	if o.Markdown != nil {
		CopyMarkdownOptions(opts, o.Markdown)
	}
	still := opts.Reveal != nil && opts.Reveal.Fade < 0
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	opts.Text = r.follow
	type input struct {
		src       string
		streaming bool
		cfg       Config
	}
	r.loop = ui.OnFrame(r.frame)
	first := true
	ui.Watch(func() input {
		in := input{src(), streaming(), normalizeConfig(c, cfg())}
		in.cfg.DisableMotion = in.cfg.DisableMotion || still
		return in
	}, func(in, _ input) {
		r.src, r.streaming, r.cfg = in.src, in.streaming, in.cfg
		if first && o.Written {
			r.tr.Show(r.source(), r.streaming, c.Now(), r.cfg)
		}
		first = false
		r.step()
	})
	ui.OnCleanup(func() {
		if r.cancel != nil {
			r.cancel()
		}
	})
	return Reply{markdown.Stream(r.held, r.whole, opts), r}
}

// source is the text so far, without what is not decided yet.
func (r *reveal) source() string {
	if r.streaming {
		return holdOpen(r.src)
	}
	return r.src
}

// step takes in what arrived, moves the front on and lays out what it reaches
// next. It runs as the text changes, and as the front needs more laid out.
func (r *reveal) step() {
	r.built++
	r.stepping = false
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	now, src, tr := r.c.Now(), r.source(), &r.tr
	r.writing.Set(r.streaming)
	if !r.cfg.enabled() || !r.streaming && !tr.startedStreaming {
		if r.streaming {
			// Motion coming back reveals only what comes after this.
			tr.Show(src, true, now, r.cfg)
			src = holdTail(src)
		}
		tr.settled = true
		r.show(src, !r.streaming, true)
		return
	}
	tr.Advance(src, r.streaming, now, r.cfg)
	held, whole := src, !r.streaming
	if tr.Revealing() {
		tr.layAhead(r.painted, r.code)
		end := min(tr.laidByteEnd(), len(src))
		held, whole = src[:end], !r.streaming && end == len(src)
	}
	if !whole {
		held = holdTail(held)
	}
	r.painted, r.code, r.fresh = false, false, true
	r.show(held, whole, !tr.Revealing())
	tr.wait = 0
	if tr.Active() {
		// Painting the end of the text asks for the next step itself.
		tr.wait = tr.nextBuild(len(held))
		r.later(tr.wait)
	}
}

func (r *reveal) show(held string, whole, settled bool) {
	r.held.Set(held)
	r.whole.Set(whole)
	r.settled.Set(settled)
}

// later has the text go on after d, unless painting it has it go on before.
func (r *reveal) later(d time.Duration) {
	if d <= revealStep {
		r.next()
		return
	}
	lastBuilt.Store(time.Now().UnixNano())
	r.cancel = r.c.After(d, r.step)
}

// next has the next frame go on with the text. It announces no change of the
// app's state, as nothing else follows from it.
func (r *reveal) next() {
	r.stepping = true
	r.loop.Start()
}

// frame runs in the frame after next.
func (r *reveal) frame(ui.Frame) bool {
	switch {
	case !r.stepping:
	case r.fresh:
		r.fresh = false
	case r.painted && r.tr.Active() && !r.tr.needsMore():
		// What paints the end of the text goes on with it, and asks for more.
		r.stepping = false
		r.tr.wait = unpaintedStep
		r.later(unpaintedStep)
	default:
		r.step()
	}
	return r.stepping
}

// lastBuilt is what LastBuilt returns, in nanoseconds since 1970.
var lastBuilt atomic.Int64

// LastBuilt returns when a text last went on by itself for a while: its end is
// painted as it comes in, or it is in a row of a table, which comes in whole.
// More of the text may be taken in a little later.
func LastBuilt() time.Time { return time.Unix(0, lastBuilt.Load()) }

// follow paints a text of the view as it comes in.
func (r *reveal) follow(t *markdown.TextView) {
	t.DrawObject = func(p *ui.Painter, src int, draw func()) {
		// An icon or a formula comes with the front.
		if _, _, reached := r.tr.groupForByte(src); r.tr.Active() && math.IsInf(reached, -1) {
			p.AnimationFrameRate(tailRate)
			return
		}
		draw()
	}
	var from []int
	t.DrawText(func(p *ui.Painter, tp *ui.TextPainting) {
		tr := &r.tr
		start, end := t.Range()
		last := end >= len(strings.TrimRight(r.held.Peek(), " \t\n"))
		if t.Kind == parser.TableCell || !tr.Active() || end <= tr.activeByteStart(p.Now(), r.cfg) {
			tp.Paint(nil)
			if last && tr.Active() {
				r.painted = false
				r.next()
			}
			return
		}
		if start >= tr.laidByteEnd() {
			return
		}
		if last {
			r.painted, r.code = true, t.Kind == parser.CodeBlock
		}
		if tr.paintStep(p.Now(), r.cfg) {
			r.next()
		}
		from = t.Sources(from[:0])
		if t.Kind == parser.CodeBlock {
			// Code comes in letter by letter, as a terminal writes it.
			shown := tr.shownByteEnd()
			tp.Paint(func(rune int, g *ui.GlyphLook) {
				if rune < len(from) && from[rune] >= shown {
					g.Color = hidden
				}
			})
		} else {
			r.paint(p, tp, from)
		}
		if tr.Active() {
			p.AnimationFrameRate(tailRate)
		} else {
			r.next()
		}
	})
}

// View renders finished Markdown as the view itself, for a caller that binds
// to the view's own selection.
func View(src string, opts *markdown.Options) *markdown.ViewElement {
	return markdown.View(src, opts)
}

// CopyMarkdownOptions sets what dst shows to what src does. Options cannot be
// copied as a value: it holds the images it loaded.
func CopyMarkdownOptions(dst, src *markdown.Options) {
	if dst == nil || src == nil {
		return
	}
	dst.Theme = src.Theme
	dst.Extensions = src.Extensions
	dst.PreserveLineBreaks = src.PreserveLineBreaks
	dst.OnLink = src.OnLink
	dst.LinkMenu = src.LinkMenu
	dst.Menu = src.Menu
	dst.Preview = src.Preview
	dst.LinkIcon = src.LinkIcon
	dst.LinkColor = src.LinkColor
	dst.OnTask = src.OnTask
	dst.Resolve = src.Resolve
	dst.CodeLink = src.CodeLink
	dst.Find = src.Find
	dst.FindCode = src.FindCode
	dst.FindCodeLine = src.FindCodeLine
	dst.FindRev = src.FindRev
	dst.Anchor = src.Anchor
	dst.AnchorBlock = src.AnchorBlock
	dst.LoadImage = src.LoadImage
	dst.CodeBlock = src.CodeBlock
	dst.Code = src.Code
	dst.WrapCode = src.WrapCode
	dst.Math = src.Math
	dst.InlineMath = src.InlineMath
	dst.HTML = src.HTML
	dst.Block = src.Block
	dst.Around = src.Around
	dst.Reveal = src.Reveal
	dst.Text = src.Text
	dst.ShareSelection = src.ShareSelection
}

// groupForByte returns the group laid out at byteOff, when it was revealed and
// how far the front reached for it: not at all, minus infinity, for one that is
// still unseen.
func (tr *Tracker) groupForByte(byteOff int) (revealGroup, time.Time, float64) {
	n := min(max(tr.visibleGroups, tr.laid), len(tr.groups))
	if n == 0 {
		return revealGroup{}, time.Time{}, math.Inf(1)
	}
	idx := sort.Search(n, func(i int) bool {
		return tr.groups[i].ByteEnd > byteOff
	})
	if idx >= n {
		idx = n - 1
	}
	return tr.groups[idx], tr.revealAt[idx], tr.reached[idx]
}
