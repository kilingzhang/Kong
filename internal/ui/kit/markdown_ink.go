package kit

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/ui/live"
)

// inkLimit and inkLines are how long a text is at most that is formatted, in
// bytes and in lines. A longer one shows as it was typed.
const inkLimit, inkLines = 24 << 10, 400

// MarkdownInk shows the Markdown in a text box formatted while it is typed, as
// a MarkdownField does, over a box that stays the one it is: a message box, with
// its keys, its undo, its input methods and the chips its owner shows in it. The
// box draws the words, large, bold or in the code font, and leaves room for what
// the ink draws around them: dots, check boxes, bars and panels. The zero value
// is ready.
type MarkdownInk struct {
	doc   *parser.Document
	text  string
	chips []InkChip
	// plan is what the text says, nil for one that shows as it was typed.
	plan *fieldPlan
	// runes is which rune of the text holds each of its bytes, and chip whether
	// the owner shows something in its place.
	runes []int32
	chip  []bool
	heads []uint8 // by line, the level of its heading
	mono  []bool  // by line, whether it is all in the code font

	shape fieldShape
	opts  MarkdownInkOpts
	box   *ui.TextAreaElement
	// sel is the selection whose marks show, in bytes. It stands still while the
	// pointer is down, so that nothing moves under it.
	sel           textSpan
	down, focused ui.Signal[bool]
	ticks         tickButtons
}

// InkChip is a piece of the text, runes Start to End, that its owner shows
// something else in place of.
type InkChip struct{ Start, End int }

// MarkdownInkOpts is how the text looks, and what the box is like.
type MarkdownInkOpts struct {
	// Theme is how the text looks once it is sent. Its size and its colors are
	// those of the box.
	Theme *markdown.Theme
	// Bleed is how far a panel of code stands out beside the text.
	Bleed float32
	// Chips are what the owner shows in the text, with ranges of its own that it
	// gives the box after Format.
	Chips func() []InkChip
	// Off says the box is disabled or read only: no check box can be pressed then.
	Off func() bool
}

// inkNow is what the marks that show follow, besides the text.
type inkNow struct {
	sel                      textSpan
	down, focused, composing bool
	text                     string
}

// Format formats value, the text of box, which was made just before in the same
// parent.
func (k *MarkdownInk) Format(box *ui.TextAreaElement, value *ui.Signal[string], o MarkdownInkOpts) {
	if o.Chips == nil {
		o.Chips = func() []InkChip { return nil }
	}
	if o.Off == nil {
		o.Off = func() bool { return false }
	}
	k.box, k.opts, k.shape = box, o, shapeField(MarkdownFieldOpts{Theme: o.Theme})
	k.down, k.focused = ui.Signal[bool]{}, ui.Signal[bool]{}
	box.OnPress(k.down.Set)
	box.OnFocus(k.focused.Set)

	now := live.Of(func() inkNow {
		k.read(value.Get(), o.Chips())
		start, end := box.TextSelection()
		at := inkNow{down: k.down.Get(), focused: k.focused.Get(), composing: box.Composing(), text: k.text}
		if at.down {
			k.sel = textSpan{min(k.sel.from, len(k.text)), min(k.sel.to, len(k.text))}
		} else if k.plan != nil {
			k.sel = textSpan{k.byteAt(start), k.byteAt(end)}
		}
		at.sel = k.sel
		return at
	})
	ui.Watch(now, func(at, _ inkNow) { k.settle(at) })
	// near tells the marks that the caret is at, a letter for each mark.
	near := ui.NewMemo(func() string {
		at := now()
		if k.plan == nil {
			return ""
		}
		out := make([]byte, len(k.plan.marks))
		for i, m := range k.plan.marks {
			if at.focused && k.plan.near(at.sel, m.of) {
				out[i] = 1
			}
		}
		return string(out)
	})
	box.TextRanges(func() []ui.TextRange {
		near := near.Get()
		k.read(value.Get(), o.Chips())
		return k.ranges(near)
	})
	box.DrawUnder(k.under)
	box.DrawOver(k.over)
	k.tickBoxes(value)
}

// Key is what a key does where a line starts with a dot or a bar, which the caret
// and Backspace take as one.
func (k *MarkdownInk) Key(key ui.TextKey) bool {
	if key.Key != ui.KeyBackspace && key.Key != ui.KeyLeft && key.Key != ui.KeyRight || key.Mods&^(ui.Shift|ui.Alt) != 0 {
		return false
	}
	// The keys may be ahead of what was formatted last.
	k.read(key.Text(), ui.Untrack(k.opts.Chips))
	if k.plan == nil {
		return false
	}
	anchor, caret := key.Selection()
	at := k.byteAt(caret)
	line := k.plan.lineOf(at)
	pre, ok := k.plan.prefixOf(line)
	if !ok {
		return false
	}
	start := k.runeAt(pre.from)
	extend := key.Mods&ui.Shift != 0
	switch {
	case key.Key == ui.KeyBackspace && anchor == caret && at == pre.to:
		// The box deletes the selection as an edit of its own, to be undone.
		key.SetSelection(start, caret)
	case key.Key == ui.KeyLeft && at == pre.to && extend:
		key.SetSelection(anchor, start)
		return true
	case key.Key == ui.KeyRight && at == pre.from && extend:
		key.SetSelection(anchor, k.runeAt(pre.to))
		return true
	case key.Key == ui.KeyLeft && key.Mods == 0 && anchor == caret && at == pre.to:
		if line > 0 {
			key.SetSelection(start-1, start-1)
		}
		return true
	}
	return false
}

func (k *MarkdownInk) runeAt(at int) int { return int(k.runes[at]) }

// byteAt is where rune i starts.
func (k *MarkdownInk) byteAt(i int) int {
	return min(sort.Search(len(k.runes), func(b int) bool { return int(k.runes[b]) >= i }), len(k.text))
}

// read works out what text says. What the owner shows in it is a word like any
// other, whatever is written there.
func (k *MarkdownInk) read(text string, chips []InkChip) {
	if k.runes != nil && k.text == text && slices.Equal(k.chips, chips) {
		return
	}
	k.text, k.chips, k.plan = text, slices.Clone(chips), nil
	if text == "" || len(text) > inkLimit || strings.Count(text, "\n") >= inkLines {
		k.runes = k.runes[:0]
		return
	}
	k.runes = slices.Grow(k.runes[:0], len(text)+1)[:len(text)+1]
	n := int32(-1)
	for i := range len(text) {
		if utf8.RuneStart(text[i]) {
			n++
		}
		k.runes[i] = n
	}
	k.runes[len(text)] = n + 1
	k.chip = slices.Grow(k.chip[:0], len(text))[:len(text)]
	clear(k.chip)
	src := text
	if len(chips) > 0 {
		b := []byte(text)
		for _, chip := range chips {
			for i := k.byteAt(chip.Start); i < k.byteAt(chip.End); i++ {
				b[i], k.chip[i] = 'x', true
			}
		}
		src = string(b)
	}
	if k.doc == nil {
		k.doc = parser.New(parser.Default)
	}
	k.doc.Set(src)
	k.plan = planMarkdown(k.doc)
	k.heads = make([]uint8, len(k.plan.starts))
	for _, h := range k.plan.headings {
		k.heads[h.line] = uint8(h.level)
	}
	k.mono = slices.Clone(k.plan.coded)
	for _, t := range k.plan.tables {
		for i := t.first; i <= t.last; i++ {
			k.mono[i] = true
		}
	}
}

// settle keeps the caret out of what stands before the text of a line.
func (k *MarkdownInk) settle(at inkNow) {
	if k.plan == nil || at.down || at.composing || at.sel.from != at.sel.to {
		return
	}
	if pre, ok := k.plan.prefixOf(k.plan.lineOf(at.sel.from)); ok && at.sel.from < pre.to {
		k.box.SetTextSelection(k.runeAt(pre.to), k.runeAt(pre.to))
		live.Changed()
	}
}

// What a byte of the text belongs to that does not look like the words.
const (
	inkHidden uint8 = iota + 1 // a mark that the caret is not at
	inkMark                    // one that it is at
	inkInChip
)

// ranges are how the box shows the text, where near tells the marks that show.
func (k *MarkdownInk) ranges(near string) []ui.TextRange {
	if k.plan == nil || len(near) != len(k.plan.marks) {
		return nil
	}
	state := make([]uint8, len(k.text))
	for i, m := range k.plan.marks {
		as := inkHidden
		if near[i] == 1 {
			as = inkMark
		}
		for b := m.from; b < m.to; b++ {
			state[b] = as
		}
	}
	for b, in := range k.chip {
		if in {
			state[b] = inkInChip
		}
	}
	var out []ui.TextRange
	for i := range k.plan.starts {
		out = k.line(i, state, out)
	}
	return out
}

// line adds how line i looks.
func (k *MarkdownInk) line(i int, state []uint8, out []ui.TextRange) []ui.TextRange {
	plan, sh, at := k.plan, &k.shape, k.plan.line(i)
	if at.from == at.to {
		return out
	}
	var base ui.TextRange
	size := sh.size
	if level := k.heads[i]; level > 0 {
		h := sh.theme.Headings[level-1]
		size = h.Size * sh.size
		base.Size, base.Weight, base.Color = size, h.Weight, h.Color
	}
	add := func(from, to int, r ui.TextRange) {
		if r != (ui.TextRange{}) {
			r.Start, r.End = k.runeAt(from), k.runeAt(to)
			out = append(out, r)
		}
	}
	// room is an empty place as wide as w in the line.
	high := (ui.Font{Family: sh.theme.Font, Size: size}).Metrics()
	room := func(w float32) ui.TextRange {
		return ui.TextRange{ObjectWidth: w, ObjectHeight: high.Ascent, ObjectDescent: high.Descent}
	}
	pos, before, shows := at.from, len(out), false
	if pre, ok := plan.prefixOf(i); ok {
		r := room(sh.prefixWidth(plan, pre))
		r.Hang = r.ObjectWidth
		add(pos, pre.to, r)
		pos, shows = pre.to, true
	}
	words, column := plan.words[i], 0
	for pos < at.to {
		to := pos + 1
		for to < at.to && state[to] == state[pos] && plan.looks[to] == plan.looks[pos] {
			to++
		}
		r, look, as := base, plan.looks[pos], state[pos]
		shows = shows || as != inkHidden
		switch {
		case as == inkInChip:
			r = ui.TextRange{}
		case as == inkHidden:
			r = ui.TextRange{Hidden: true}
		case k.mono[i]:
			for len(words) > 0 && at.from+words[0].End <= pos {
				words = words[1:]
			}
			if len(words) > 0 {
				to = min(to, at.from+words[0].End)
				r.Color = sh.colors.Tokens[words[0].Kind].Color
			}
			r.Font, r.Size, r.Weight = sh.mono.Family, sh.mono.Size, 0
		case as == inkMark:
		case look&lookCode != 0:
			r.Font, r.Size, r.Weight, r.Color = sh.mono.Family, size*sh.theme.CodeSize, 0, sh.theme.Code
		default:
			sh.dress(&r, look)
		}
		if as == inkMark {
			r.Color = sh.theme.Muted
		}
		add(pos, to, r)
		if k.mono[i] {
			// A tab ends at the next column that can be divided by four.
			for b, l := range k.text[pos:to] {
				if l == '\t' {
					stop := 4 - column%4
					add(pos+b, pos+b+1, room(float32(stop)*sh.monoSpace))
					column += stop
				} else {
					column++
				}
			}
		}
		pos = to
	}
	if !shows {
		// A line of nothing but marks keeps its place.
		out = out[:before]
		add(at.from, at.to, room(1))
	}
	return out
}

// dress gives r the look of words of the text.
func (s *fieldShape) dress(r *ui.TextRange, look uint8) {
	th := s.theme
	switch {
	case look&lookLink != 0:
		r.Color, r.Weight = th.Link, max(r.Weight, th.LinkWeight)
	case look&lookQuote != 0 && look&lookHeading == 0:
		r.Color = th.QuoteText
	}
	if look&lookBold != 0 {
		strong := th.StrongWeight
		if strong == 0 {
			strong = style.Bold
		}
		if r.Weight = max(r.Weight, strong); r.Color.A == 0 {
			r.Color = th.Strong
		}
	}
	r.Italic = look&lookItalic != 0
}
