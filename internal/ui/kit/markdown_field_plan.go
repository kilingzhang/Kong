package kit

import (
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// textSpan is bytes from to to of a text.
type textSpan struct{ from, to int }

func (s textSpan) touches(o textSpan) bool { return s.from <= o.to && o.from <= s.to }

// fieldMark is a mark of Markdown, as the ** around bold words. It is hidden
// until the caret is at what it belongs to.
type fieldMark struct {
	textSpan
	of textSpan
}

// The ways a character of the text can look, together.
const (
	lookBold uint8 = 1 << iota
	lookItalic
	lookLink
	lookCode
	lookQuiet
	lookHeading
	lookQuote
)

// fieldBox is a quote or an item of a list around some lines.
type fieldBox struct {
	item        bool
	first, last int
	// Of an item: what stands before its text, and its check box.
	ordered bool
	number  int
	depth   int
	task    parser.Task
	indent  int // of the lines after its first, in columns
}

// fieldPrefix is what stands before the text of a line inside quotes and lists:
// the marks and the indentation. It shows as room with bars, dots, numbers and
// check boxes in it.
type fieldPrefix struct {
	textSpan
	line  int
	boxes []int // into plan.boxes, the outermost first
	// marks is how many of the boxes, from the end, start on this line, with a
	// mark of their own.
	marks int
	// tick is where the letter of a check box stands, or -1.
	tick int
}

type fieldHeading struct{ line, level int }

// fieldCode is a block of code: its lines, and those of its fences.
type fieldCode struct {
	first, last int
	open, shut  bool // it has a line of its own that opens it, and one that ends it
	lang        string
}

type lineRange struct{ first, last int }

// fieldPlan is what a Markdown text says, line by line.
type fieldPlan struct {
	src    string
	starts []int
	looks  []uint8

	marks    []fieldMark
	boxes    []fieldBox
	prefixes []fieldPrefix // by line
	headings []fieldHeading
	codes    []fieldCode
	tables   []lineRange
	rules    []int
	chips    []textSpan
	strikes  []textSpan
	links    []fieldLink
	// words are the tokens of the lines of code.
	words map[int][]editor.Token
	coded []bool // the lines of code, with their fences
}

type fieldLink struct {
	textSpan
	dest string
}

// planMarkdown reads what doc says.
func planMarkdown(doc *parser.Document) *fieldPlan {
	src := doc.Source()
	p := &fieldPlan{src: src, starts: []int{0}, looks: make([]uint8, len(src)), words: map[int][]editor.Token{}}
	for i := range len(src) {
		if src[i] == '\n' {
			p.starts = append(p.starts, i+1)
		}
	}
	within := make([][]int, len(p.starts))
	p.coded = make([]bool, len(p.starts))
	for i := 1; i < doc.Len(); i++ {
		p.block(doc, i, within)
	}
	for line, boxes := range within {
		if len(boxes) > 0 {
			p.prefix(line, boxes)
		}
	}
	for _, code := range p.codes {
		p.color(code)
	}
	slices.SortFunc(p.marks, func(a, b fieldMark) int { return a.from - b.from })
	return p
}

func (p *fieldPlan) lineOf(at int) int {
	return sort.Search(len(p.starts), func(i int) bool { return p.starts[i] > at }) - 1
}

// line returns the bytes of a line, without its newline.
func (p *fieldPlan) line(i int) textSpan {
	if i+1 < len(p.starts) {
		return textSpan{p.starts[i], p.starts[i+1] - 1}
	}
	return textSpan{p.starts[i], len(p.src)}
}

func (p *fieldPlan) text(s textSpan) string { return p.src[s.from:s.to] }

func (p *fieldPlan) look(s textSpan, as uint8) {
	for i := max(0, s.from); i < min(s.to, len(p.looks)); i++ {
		p.looks[i] |= as
	}
}

func (p *fieldPlan) mark(s, of textSpan) {
	if s.from >= s.to || strings.Contains(p.text(s), "\n") {
		return
	}
	p.look(s, lookQuiet)
	p.marks = append(p.marks, fieldMark{s, of})
}

// lines are those a block takes.
func (p *fieldPlan) lines(b *parser.Block) lineRange {
	end := max(b.Start, b.End)
	for end > b.Start && (p.src[end-1] == '\n' || p.src[end-1] == '\r') {
		end--
	}
	return lineRange{p.lineOf(b.Start), p.lineOf(end)}
}

func (p *fieldPlan) block(doc *parser.Document, i int, within [][]int) {
	b := doc.Block(i)
	at := p.lines(b)
	put := func(box fieldBox) {
		box.first, box.last = at.first, at.last
		p.boxes = append(p.boxes, box)
		for line := at.first; line <= at.last; line++ {
			within[line] = append(within[line], len(p.boxes)-1)
		}
	}
	switch b.Kind {
	case parser.Quote:
		p.look(textSpan{b.Start, b.End}, lookQuote)
		put(fieldBox{})
	case parser.Item:
		list := doc.Block(b.Parent)
		box := fieldBox{item: true, ordered: list.Ordered, task: b.Task, number: list.Number}
		for k := range doc.Children(b.Parent) {
			if k == i {
				break
			}
			box.number++
		}
		for up := list.Parent; up > 0; up = doc.Block(up).Parent {
			if doc.Block(up).Kind == parser.Item {
				box.depth++
			}
		}
		put(box)
	case parser.Heading:
		p.heading(b, at)
		p.inlines(doc, i, lookHeading)
	case parser.Paragraph, parser.TableCell:
		p.inlines(doc, i, 0)
	case parser.ThematicBreak:
		line := p.line(at.first)
		p.rules = append(p.rules, at.first)
		p.mark(textSpan{b.Start, line.to}, line)
	case parser.CodeBlock:
		p.code(doc, i, at)
	case parser.HTMLBlock:
		p.look(textSpan{b.Start, b.End}, lookQuiet)
	case parser.Frontmatter:
		p.look(textSpan{b.Start, b.End}, lookQuiet)
		p.codes = append(p.codes, fieldCode{first: at.first, last: at.last})
	case parser.MathBlock:
		p.look(textSpan{b.Start, b.End}, lookCode)
	case parser.Table:
		// One inside a quote or a list stays as it is written.
		if b.Parent == 0 && p.line(at.first).from == b.Start {
			p.tables = append(p.tables, at)
		}
	}
}

// heading makes the lines of a heading large. Its # marks show on the line the
// caret is on.
func (p *fieldPlan) heading(b *parser.Block, at lineRange) {
	if b.Start < len(p.src) && p.src[b.Start] == '#' {
		p.headings = append(p.headings, fieldHeading{at.first, b.Level})
		end, line := b.Start, p.line(at.first)
		for end < line.to && p.src[end] == '#' {
			end++
		}
		for end < line.to && (p.src[end] == ' ' || p.src[end] == '\t') {
			end++
		}
		p.mark(textSpan{b.Start, end}, line)
		return
	}
	// A line under the text makes it a heading. One or two dashes there are the
	// start of a list or a rule that is being typed.
	under := p.line(at.last)
	if at.last == at.first || len(strings.Trim(p.text(under), " \t\r>")) < 3 {
		return
	}
	for line := at.first; line < at.last; line++ {
		p.headings = append(p.headings, fieldHeading{line, b.Level})
	}
	p.mark(under, textSpan{p.line(at.first).from, under.to})
}

func (p *fieldPlan) code(doc *parser.Document, i int, at lineRange) {
	b := doc.Block(i)
	code := fieldCode{first: at.first, last: at.last, open: b.Fenced, lang: b.Language()}
	if b.Fenced {
		code.shut = at.last > at.first && at.last-at.first-1 == doc.LineCount(i)
		of := textSpan{p.line(at.first).from, p.line(at.last).to}
		p.mark(textSpan{b.Start, p.line(at.first).to}, of)
		if code.shut {
			shut := p.line(at.last)
			from := shut.from + strings.IndexAny(p.text(shut), "`~")
			p.mark(textSpan{max(shut.from, from), shut.to}, of)
		}
	}
	p.codes = append(p.codes, code)
	for line := code.first; line <= code.last; line++ {
		p.coded[line] = true
	}
}

// content are the lines of the code itself.
func (c fieldCode) content() lineRange {
	at := lineRange{c.first, c.last}
	if c.open {
		at.first++
	}
	if c.shut {
		at.last--
	}
	return at
}

// color gives the words of a block of code the colors of its language.
func (p *fieldPlan) color(code fieldCode) {
	lang := editor.LanguageNamed(code.lang)
	at := code.content()
	var state uint64
	for i := at.first; i <= at.last; i++ {
		line := p.line(i)
		skip := 0
		if pre, ok := p.prefixOf(i); ok {
			skip = pre.to - pre.from
		}
		text := p.text(line)[skip:]
		tokens := []editor.Token{{End: len(text)}}
		if lang != nil && lang.Tokenizer != nil && len(text) < 4096 {
			tokens, state = lang.Tokenizer.Tokenize(text, state, nil)
		}
		if skip > 0 {
			for k := range tokens {
				tokens[k].End += skip
			}
			tokens = slices.Insert(tokens, 0, editor.Token{End: skip})
		}
		p.words[i] = tokens
	}
}

func (p *fieldPlan) prefixOf(line int) (*fieldPrefix, bool) {
	i, ok := slices.BinarySearchFunc(p.prefixes, line, func(f fieldPrefix, line int) int { return f.line - line })
	if !ok {
		return nil, false
	}
	return &p.prefixes[i], true
}

// prefix finds where the text of a line starts, past the marks of the quotes and
// the lists it is in.
func (p *fieldPlan) prefix(line int, boxes []int) {
	at := p.line(line)
	s, i := p.text(at), 0
	if strings.TrimSpace(s) == "" {
		return
	}
	pre := fieldPrefix{line: line, tick: -1}
	// indented goes past at most so many columns of indentation, and returns
	// how many there were.
	indented := func(most int) int {
		n := 0
		for i < len(s) && n < most && (s[i] == ' ' || s[i] == '\t') {
			n++
			if s[i] == '\t' {
				n = most
			}
			i++
		}
		return n
	}
	for _, k := range boxes {
		box, from := &p.boxes[k], i
		switch {
		case !box.item:
			indented(3)
			if i >= len(s) || s[i] != '>' {
				i = from // the line goes on with the quote without its mark
				break
			}
			i++
			indented(1)
			pre.marks++
		case line == box.first:
			n := indented(len(s))
			mark, tick := itemMark(s[i:])
			if mark == 0 {
				i = from
				break
			}
			if tick >= 0 && box.task != parser.NoTask {
				pre.tick = at.from + i + tick
			}
			box.indent = n + itemIndent(s[i:])
			i += mark
			pre.marks++
		case indented(box.indent) < box.indent:
			i = from // a line that goes on with the item from the left edge
		}
		if i == from {
			break
		}
		pre.boxes = append(pre.boxes, k)
	}
	if len(pre.boxes) == 0 {
		return
	}
	if !p.coded[line] {
		indented(len(s))
	}
	pre.textSpan = textSpan{at.from, at.from + i}
	p.prefixes = append(p.prefixes, pre)
}

// itemMark returns how long the mark of an item of a list is at the start of s,
// with the room and the check box after it, and where the letter of the check
// box is, or -1. A mark with nothing after it is still being typed.
func itemMark(s string) (n, tick int) {
	n = markLen(s)
	if n == 0 || n >= len(s) || s[n] != ' ' && s[n] != '\t' {
		return 0, -1
	}
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	box := s[n:]
	if len(box) > 3 && box[0] == '[' && box[2] == ']' && strings.IndexByte(" xX", box[1]) >= 0 && (box[3] == ' ' || box[3] == '\t') {
		return n + 4, n + 1
	}
	return n, -1
}

// markLen is the length of a dash, a star, a plus, or a number with what ends it.
func markLen(s string) int {
	if s == "" {
		return 0
	}
	if strings.IndexByte("-*+", s[0]) >= 0 {
		return 1
	}
	n := 0
	for n < len(s) && n < 9 && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	if n == 0 || n >= len(s) || s[n] != '.' && s[n] != ')' {
		return 0
	}
	return n + 1
}

// itemIndent is how far the later lines of an item are indented, which starts
// with s.
func itemIndent(s string) int {
	n := markLen(s)
	room := len(s[n:]) - len(strings.TrimLeft(s[n:], " \t"))
	if room == 0 || room > 4 {
		room = 1
	}
	return n + room
}

// inlines reads the words of a block, as says how all of them look.
func (p *fieldPlan) inlines(doc *parser.Document, i int, as uint8) {
	b := doc.Block(i)
	if as != 0 {
		p.look(textSpan{b.Start, b.End}, as)
	}
	in := doc.Inlines(i)
	for k := range in {
		el := &in[k]
		at := textSpan{el.Start, el.End}
		if at.from >= at.to || at.to > len(p.src) {
			continue
		}
		switch el.Kind {
		case parser.Text:
			p.escapes(at, el.Text)
		case parser.Code:
			n := 0
			for at.from+n < at.to && p.src[at.from+n] == '`' {
				n++
			}
			inner := textSpan{at.from + n, at.to - n}
			if n == 0 || inner.from >= inner.to {
				continue
			}
			if s := p.text(inner); len(s) > 2 && s[0] == ' ' && s[len(s)-1] == ' ' && strings.TrimSpace(s) != "" {
				inner.from++
				inner.to--
			}
			p.look(inner, lookCode)
			p.chips = append(p.chips, inner)
			p.around(at, inner)
		case parser.Emphasis:
			p.wrapped(in, k, at, lookItalic)
		case parser.Strong:
			p.wrapped(in, k, at, lookBold)
		case parser.Strikethrough:
			if inner, ok := p.wrapped(in, k, at, 0); ok {
				p.strikes = append(p.strikes, inner)
			}
		case parser.Link:
			if el.Auto {
				inner := at
				if p.src[at.from] == '<' {
					inner = textSpan{at.from + 1, at.to - 1}
					p.around(at, inner)
				}
				p.look(inner, lookLink)
				p.links = append(p.links, fieldLink{inner, el.Dest})
			} else if inner, ok := p.wrapped(in, k, at, lookLink); ok {
				p.links = append(p.links, fieldLink{inner, el.Dest})
			}
		case parser.Image:
			p.wrapped(in, k, at, lookLink)
		case parser.HTML, parser.FootnoteRef:
			p.look(at, lookQuiet)
		case parser.Math:
			p.look(at, lookCode)
		}
	}
}

// wrapped gives the words inside an element a look, and hides its marks.
func (p *fieldPlan) wrapped(in []parser.Inline, k int, at textSpan, as uint8) (textSpan, bool) {
	if in[k].Next <= k+1 {
		return textSpan{}, false // nothing is in it, so its marks are all there is
	}
	inner := textSpan{at.to, at.from}
	for c := k + 1; c < in[k].Next; c = in[c].Next {
		inner.from, inner.to = min(inner.from, in[c].Start), max(inner.to, in[c].End)
	}
	if inner.from < at.from || inner.to > at.to || inner.from >= inner.to {
		return textSpan{}, false
	}
	p.look(inner, as)
	p.around(at, inner)
	return inner, true
}

// around marks what is around the words of an element.
func (p *fieldPlan) around(at, inner textSpan) {
	p.mark(textSpan{at.from, inner.from}, at)
	p.mark(textSpan{inner.to, at.to}, at)
}

// escapes hides the backslashes that keep a sign from being a mark.
func (p *fieldPlan) escapes(at textSpan, shown string) {
	s := p.text(at)
	if s == shown || !strings.Contains(s, "\\") {
		return
	}
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\\' && strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", s[i+1]) >= 0 {
			from := at.from + i
			p.mark(textSpan{from, from + 1}, textSpan{from, from + 2})
			i++
		}
	}
}
