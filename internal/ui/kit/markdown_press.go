package kit

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// MarkdownPress notes a click on Markdown that is read, so that a MarkdownField
// opens with the caret at those words. Dragging still selects the text, and
// links, check boxes, pictures and code keep the clicks on them.
type MarkdownPress struct {
	doc    *parser.Document
	places []markdownPlace
	box    ui.Rect
	x, y   float32 // in box
	since  time.Time
	// selected says that some of the text was selected: a click lets go of it.
	down, clicked, selected bool
}

// markdownPlace is where a block showed, in the window. One that is own has
// controls.
type markdownPlace struct {
	block int
	at    ui.Rect
	own   bool
}

// Watch notes the clicks on box, whose text is drawn after it with Options.
func (p *MarkdownPress) Watch(box ui.Element) {
	p.places, p.box = p.places[:0], box.Bounds()
	box.ObserveInput(func(ev ui.InputEvent) {
		switch ev.Kind {
		case ui.InputPointerDown:
			p.down = ev.Button == 0 && ev.Clicks < 2 && ev.Mods == 0 && !p.selected
			p.x, p.y, p.since, p.clicked = ev.X, ev.Y, ev.Time, false
		case ui.InputPointerUp:
			far := max(p.x-ev.X, ev.X-p.x, p.y-ev.Y, ev.Y-p.y) > 4
			p.clicked = p.down && !ev.Canceled && !far && ev.Time.Sub(p.since) < 400*time.Millisecond
			p.down = false
		}
	})
}

// Options has the view that draws the text note where each block shows, and
// which clicks were for something in it.
func (p *MarkdownPress) Options(o *markdown.Options) {
	block, task, link, token := o.Block, o.OnTask, o.OnLink, o.OnTokenClick
	o.Block = func(c *ui.Context, doc *parser.Document, i int) bool {
		p.doc = doc
		place := markdownPlace{block: i}
		switch doc.Block(i).Kind {
		case parser.Paragraph, parser.Heading, parser.Table:
		case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock:
			place.own = true
		default:
			return block != nil && block(c, doc, i)
		}
		place.at = ui.Box(c.Key("place")).Absolute().Left(0).Right(0).Top(0).Bottom(0).PassThrough().Bounds()
		drawn := block != nil && block(c, doc, i)
		if place.own = place.own || drawn; place.at.H > 0 {
			p.places = append(p.places, place)
		}
		return drawn
	}
	if task != nil {
		o.OnTask = func(line int, on bool) {
			p.clicked = false
			task(line, on)
		}
	}
	if link != nil {
		o.OnLink = func(to string) {
			p.clicked = false
			link(to)
		}
	}
	if token != nil {
		o.OnTokenClick = func(c *ui.Context, tok markdown.InlineToken) {
			p.clicked = false
			token(c, tok)
		}
	}
}

// Clicked reports whether the text was clicked, once it is drawn as view.
func (p *MarkdownPress) Clicked(view ui.Element) bool {
	clicked := p.clicked
	p.clicked, p.selected = false, len(view.SelectedTexts()) > 0
	at := p.place()
	return clicked && (at == nil || !at.own)
}

// place is the block that was clicked, or the nearest one.
func (p *MarkdownPress) place() *markdownPlace {
	var hit *markdownPlace
	y, off := p.box.Y+p.y, float32(0)
	for i := range p.places {
		at := &p.places[i]
		if d := max(at.at.Y-y, y-at.at.Y-at.at.H, 0); hit == nil || d < off {
			hit, off = at, d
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
	// frames are those left to get there in. What is far down has its height
	// guessed at first.
	frames int
}

const landingFrames = 6

// FocusPress gives the field the keyboard, with the caret at the words of value
// that were clicked where they were read.
func (f *MarkdownField) FocusPress(value string, p *MarkdownPress) {
	y, hit := p.box.Y+p.y, p.place()
	if hit == nil || hit.block >= p.doc.Len() {
		f.FocusEnd(value)
		return
	}
	f.load(value)
	plan := f.read()
	// The view may leave out blank lines at the top, and no others.
	shown, b := p.doc.Source(), p.doc.Block(hit.block)
	top := strings.Count(value[:len(value)-len(strings.TrimLeft(value, " \t\r\n"))], "\n")
	line := func(at int) int {
		return min(top+strings.Count(shown[:min(at, len(shown))], "\n"), len(plan.starts)-1)
	}
	end := max(b.Start, b.Start+len(strings.TrimRight(shown[b.Start:max(b.Start, b.End)], "\r\n")))
	land := &fieldLanding{lines: lineRange{line(b.Start), line(end)}, x: p.box.X + p.x - hit.at.X, y: y, frames: landingFrames}
	land.part = min(max((y-hit.at.Y)/hit.at.H, 0), 1)
	f.landing, f.focusing = land, true
	at := plan.line(land.lines.first).from
	f.st.Select(at, at)
}

// land puts the caret where the press was, once the text has its layout.
func (f *MarkdownField) land(c *ui.Context, text ui.Element) {
	l := f.landing
	if l == nil {
		return
	}
	c.Invalidate()
	if l.frames--; l.frames < 0 {
		f.landing = nil
		return
	}
	plan := f.read()
	box := text.Bounds()
	first, ok1 := f.st.Rect(plan.line(l.lines.first).from)
	last, ok2 := f.st.Rect(plan.line(l.lines.last).to)
	if !ok1 || !ok2 || box.H == 0 {
		return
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
	f.st.Select(at, at)
	if caret, ok := f.st.Rect(at); ok && l.frames%3 == 1 { // what scrolled shows a frame later
		f.shift = box.Y + caret.Y + caret.H/2 - l.y
	}
}

// Shift is how far what the field stands in has to scroll for the words that
// were pressed to stay under the pointer.
func (f *MarkdownField) Shift() float32 {
	d := f.shift
	f.shift = 0
	return d
}
