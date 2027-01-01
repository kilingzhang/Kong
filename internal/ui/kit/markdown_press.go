package kit

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// MarkdownPress finds the words that a click on Markdown that is read was for, so
// that a MarkdownField opens with the caret there. Dragging still selects the
// text, and links, check boxes, pictures and code keep the clicks on them.
type MarkdownPress struct {
	doc    *parser.Document
	places []markdownPlace
	box    ui.Element
	view   ui.Element
	scroll *ui.ScrollState
	x, y   float32 // in box
	since  time.Time
	// down is a press that can become a click, and taken one that something in
	// the text took.
	down, taken bool
}

// markdownPlace is where a block shows. One that is own has controls.
type markdownPlace struct {
	block int
	at    ui.Element
	own   bool
}

// Watch has clicked run for a click on the words that view draws in box. scroll,
// if any, is what they scroll in: a tap that stops it is no click. view is made
// with Options.
func (p *MarkdownPress) Watch(box, view ui.Element, scroll *ui.ScrollState, clicked func()) {
	p.box, p.view, p.scroll = box, view, scroll
	box.ObserveInput(func(ev ui.InputEvent) {
		c := ui.Current()
		switch ev.Kind {
		case ui.InputPointerDown:
			// A click with some of the text selected lets go of it.
			p.down = ev.Button == 0 && ev.Clicks < 2 && ev.Mods == 0 && len(view.SelectedTexts()) == 0 && !(scroll != nil && scroll.Active())
			p.x, p.y, p.since = ev.X, ev.Y, c.Now()
		case ui.InputPointerUp:
			far := max(p.x-ev.X, ev.X-p.x, p.y-ev.Y, ev.Y-p.y) > 4
			click := p.down && !ev.Canceled && !far && c.Now().Sub(p.since) < 400*time.Millisecond
			if p.down = false; !click {
				return
			}
			// What the press is for in the text hears of it first.
			p.taken = false
			c.Post(func() {
				if at := p.place(); !p.taken && (at == nil || !at.own) {
					clicked()
				}
			})
		}
	})
}

// Options has the view that draws the text note where each block shows, and
// which clicks were for something in it.
func (p *MarkdownPress) Options(o *markdown.Options) {
	p.places = nil
	block, task, link := o.Block, o.OnTask, o.OnLink
	o.Block = func(doc *parser.Document, i int) bool {
		p.doc = doc
		place := markdownPlace{block: i}
		switch doc.Block(i).Kind {
		case parser.Paragraph, parser.Heading, parser.Table:
		case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock:
			place.own = true
		default:
			return block != nil && block(doc, i)
		}
		place.at = ui.Box().Key("place").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0)).PassThrough(true)
		drawn := block != nil && block(doc, i)
		place.own = place.own || drawn
		p.places = append(p.places, place)
		return drawn
	}
	if task != nil {
		o.OnTask = func(line int, on bool) {
			p.taken = true
			task(line, on)
		}
	}
	o.OnLink = func(to string) bool {
		p.taken = true
		return link != nil && link(to)
	}
}

// place is the block that was clicked, or the nearest one.
func (p *MarkdownPress) place() *markdownPlace {
	var hit *markdownPlace
	y, off := p.box.Bounds().Y+p.y, float32(0)
	for i := range p.places {
		at := p.places[i].at.Bounds()
		if at.H == 0 { // it does not show any more
			continue
		}
		if d := max(at.Y-y, y-at.Y-at.H, 0); hit == nil || d < off {
			hit, off = &p.places[i], d
		}
	}
	return hit
}

// fieldLanding is the press that a field opened with, until the caret is there.
type fieldLanding struct {
	lines lineRange
	// x is from the left of the text, part how far down the lines it is, and y
	// where it was in the window.
	x, part, y float32
	scroll     *ui.ScrollState
	// top is where the field starts in what scrolls. The state of the scroll is
	// behind while it is on its way.
	top float32
	// frames are those left to get there in. What is far down has its height
	// guessed at first.
	frames int
}

const landingFrames = 6

// FocusPress gives the field the keyboard, with the caret at the words of value
// that were clicked where they were read. What the text scrolls in goes along, so
// that they stay under the pointer.
func (f *MarkdownField) FocusPress(value string, p *MarkdownPress) {
	hit := p.place()
	if hit == nil || hit.block >= p.doc.Len() {
		f.FocusEnd(value)
		return
	}
	box, at := p.box.Bounds(), hit.at.Bounds()
	y := box.Y + p.y
	f.load(value)
	plan := f.read()
	// The view may leave out blank lines at the top, and no others.
	shown, b := p.doc.Source(), p.doc.Block(hit.block)
	top := strings.Count(value[:len(value)-len(strings.TrimLeft(value, " \t\r\n"))], "\n")
	line := func(at int) int {
		return min(top+strings.Count(shown[:min(at, len(shown))], "\n"), len(plan.starts)-1)
	}
	end := max(b.Start, b.Start+len(strings.TrimRight(shown[b.Start:max(b.Start, b.End)], "\r\n")))
	land := &fieldLanding{lines: lineRange{line(b.Start), line(end)}, x: box.X + p.x - at.X, y: y, scroll: p.scroll, frames: landingFrames}
	land.part = min(max((y-at.Y)/at.H, 0), 1)
	f.selectAt(plan.line(land.lines.first).from)
	f.landing = land
	f.Focus()
}

// land puts the caret where the press was, once the text has its layout, and
// reports whether it takes another frame.
func (f *MarkdownField) land() bool {
	l := f.landing
	if l == nil {
		return false
	}
	if l.frames--; l.frames < 0 {
		f.landing = nil
		return false
	}
	plan, box := f.read(), f.text.Bounds()
	first, ok1 := f.st.Rect(plan.line(l.lines.first).from)
	last, ok2 := f.st.Rect(plan.line(l.lines.last).to)
	if !ok1 || !ok2 || box.H == 0 {
		return true
	}
	if l.frames == landingFrames-1 && l.scroll != nil {
		l.top = box.Y + l.scroll.Y()
	}
	y := first.Y + l.part*(last.Y+last.H-first.Y)
	y = min(max(y, first.Y+1), last.Y+last.H-1)
	x := fieldEdge + l.x
	if pre, ok := plan.prefixOf(l.lines.first); ok {
		x += f.shape.prefixWidth(plan, pre)
	}
	at := plan.line(l.lines.first).from
	for x = min(x, box.W-1); x > 0; x -= 3 { // past the end of a row there is no text
		if off, ok := f.st.OffsetAt(ui.Point{X: x, Y: y}); ok {
			at = off
			break
		}
	}
	f.selectAt(at)
	if caret, ok := f.st.Rect(at); ok && l.scroll != nil && l.frames%2 == 1 { // what scrolled shows a frame later
		if by := box.Y + caret.Y + caret.H/2 - l.y; AbsF(by) >= 1 {
			l.scroll.ScrollTo(l.scroll.X(), l.top+caret.Y+caret.H/2-l.y)
		}
	}
	return true
}
