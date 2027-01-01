package kit

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// inkLimit and inkLines are how long a text is at most that is formatted, in
// bytes and in lines. A longer one shows as it was typed.
const inkLimit, inkLines = 24 << 10, 400

// inkMany is how many letters of code there are at least for the ink to tell the
// box how high it is. The box measures all of its text again at each key, and
// each of these letters costs it as much as a word.
const inkMany = 40

// inkGone is the size of letters that take no room.
const inkGone = float32(.0001)

// MarkdownInk shows the Markdown in a text box formatted while it is typed, as
// a MarkdownField does, over a box that stays the one it is: a message box, with
// its keys, its undo, its input methods and the chips its owner shows in it. The
// box gets the sizes and the weights of its words, and leaves room for what the
// ink draws: letters the box has no font for, dots, check boxes, bars and
// panels. The zero value is ready.
type MarkdownInk struct {
	doc   *parser.Document
	text  string
	chips []InkChip
	plan  *fieldPlan
	// runes is which rune of the text holds each of its bytes, and state what is
	// special about the byte.
	runes []int32
	state []uint8
	heads []uint8 // by line, the level of its heading
	mono  []bool  // by line, whether it is all in the code font

	shape fieldShape
	plain inkRow // a line of the box with a letter in it
	// sel is the selection whose marks show, in bytes. It stands still while the
	// pointer is down, so that nothing moves under it.
	sel    textSpan
	made   inkMade
	stale  bool
	lines  []*inkLine
	kept   map[string]*inkLine
	loose  map[string]bool // lines whose rows the box breaks elsewhere
	wide   map[inkLetter]float32
	ranges []ui.TextRange
	height float32 // of all of the text, or 0

	opts MarkdownInkOpts
	seen int // a line that showed last
	// shown are the lines that show, as the frame that is painted found them.
	shown []inkView
	// ticks are the check boxes that show, and ticked the one that was pressed.
	ticks  []inkTick
	ticked int
}

// InkChip is what the owner of a box shows in it instead of runes Start to End:
// something Width wide, that stands Ascent high on the line and Descent below.
type InkChip struct {
	Start, End             int
	Width, Ascent, Descent float32
}

// MarkdownInkOpts is how the text looks, and what the box is like.
type MarkdownInkOpts struct {
	// Theme is how the text looks once it is sent. Its size and its colors are
	// those of the box.
	Theme *markdown.Theme
	// LineHeight is that of the box, 0 where it has none of its own.
	LineHeight float32
	// Bleed is how far a panel of code stands out beside the text.
	Bleed float32
	Chips []InkChip
	// Lines are the least and the most lines the box is high.
	Lines [2]int
	// Off says the box is disabled, and Locked that it is read only: no check box
	// can be pressed then.
	Off, Locked bool
}

// inkMade is what the ranges of the box were worked out from, besides the text.
type inkMade struct {
	sel       textSpan
	focused   bool
	composing bool
	width     float32
	height    float32
	look      fieldLook
}

type inkLetter struct {
	r    rune
	size float32
}

// What is special about a byte of the text.
const (
	inkInChip uint8 = 1 << iota
	inkHidden
	inkMark
)

// inkRun is a piece of a line that looks one way.
type inkRun struct {
	from, to int // bytes of the line
	size     float32
	weight   int
	color    ui.Color
	// room, when positive, is how much each of its letters takes, whatever the
	// letter, up above the line and down below it. lead is the part of it that
	// stands before the first one.
	room, up, down, lead float32
	gone                 bool // it neither shows nor takes room
	given                bool // the owner of the box said how it looks
	// drawn letters are left out by the box, and drawn by the ink with font.
	drawn bool
	font  ui.Font
}

// inkRow is a row of a line that wraps: its bytes, how high it is, and where the
// letters stand in it.
type inkRow struct {
	from, to     int
	height, base float32
}

type inkLine struct {
	text   string
	indent float32
	// runs are how the line looks, and laid the same with what its rows need.
	runs, laid []inkRun
	rows       []inkRow
	// The rows after the first start further in: the one at pad by the padding of
	// a range, which the caret keeps to, and the others by a wide first letter.
	pad   int
	at    inkAt
	drawn []*ui.TextLayout // by laid
	fresh bool
}

// inkAt is what the rows of a line were made for.
type inkAt struct {
	width float32
	// caret is where the caret is, if a row starts there, and after where an
	// input method writes. They are -1 elsewhere.
	caret, after int
	loose        bool
}

type inkTick struct {
	at    int // the byte of its letter
	x, y  float32
	h     float32
	done  bool
	label string
}

// Apply formats value, the text of box, which was built just before in parent. The
// box has no padding: it would show rows in it without telling where they are.
func (k *MarkdownInk) Apply(c *ui.Context, parent, box ui.Element, value *string, o MarkdownInkOpts) {
	if k.ticked > 0 {
		k.tick(box)
	}
	text := *value
	if text == "" || len(text) > inkLimit || strings.Count(text, "\n") >= inkLines {
		*k = MarkdownInk{}
		return
	}
	k.read(text, o.Chips)
	k.opts = o
	k.settle(box)

	k.shape = shapeField(c, MarkdownFieldOpts{Theme: o.Theme})
	made := inkMade{
		sel: k.sel, focused: box.Focused(), composing: box.Composing(), height: o.LineHeight, look: k.shape.look,
		width: max(0, box.LayoutBounds().W-1), // the last column is the caret's
	}
	if made.look != k.made.look || made.height != k.made.height {
		k.kept, k.wide = nil, nil
		k.plain = inkRow{}
	}
	if k.stale || made != k.made {
		k.made, k.stale = made, false
		k.lay(c)
	}
	box.TextRanges(k.ranges...)
	if k.height > 0 && o.Lines[1] > 0 {
		box.Height(min(max(k.height, float32(o.Lines[0])*k.plain.height), float32(o.Lines[1])*k.plain.height))
	}
	k.tickBoxes(c, parent, box)
}

// Layer is where the ink draws, once Apply was called. It goes beside the box, or
// beside what clips the box, as panels of code stand out from the text. What
// stands behind the letters is below the box, whose selection and caret show over
// it, and the letters are above, so that a selection leaves them.
func (k *MarkdownInk) Layer(c *ui.Context, box ui.Element) {
	if k.plan == nil {
		return
	}
	ui.Box(c.Key("ink-behind")).Absolute().Fill().PassThrough().Disabled(k.opts.Off).ZIndex(-1).Draw(func(p *ui.Painter, _ ui.Rect) { k.drawBehind(c, p, box) })
	ui.Box(c.Key("ink")).Absolute().Fill().PassThrough().Disabled(k.opts.Off).Draw(func(p *ui.Painter, _ ui.Rect) { k.draw(c, p, box) })
}

// Key is what a key does where a line starts with a dot or a bar, which the caret
// and Backspace take as one.
func (k *MarkdownInk) Key(key ui.TextKey) bool {
	if key.Key != ui.KeyBackspace && key.Key != ui.KeyLeft && key.Key != ui.KeyRight || key.Mods&^(ui.Shift|ui.Alt) != 0 || k.plan == nil {
		return false
	}
	// The keys may be ahead of what the last frame drew.
	if text := key.Text(); text != k.text {
		if len(text) > inkLimit {
			return false
		}
		k.read(text, nil)
		k.stale = true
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
	if k.plan != nil && k.text == text && slices.Equal(k.chips, chips) {
		return
	}
	k.text, k.chips, k.stale = text, slices.Clone(chips), true
	k.runes = slices.Grow(k.runes[:0], len(text)+1)[:len(text)+1]
	n := int32(-1)
	for i := range len(text) {
		if utf8.RuneStart(text[i]) {
			n++
		}
		k.runes[i] = n
	}
	k.runes[len(text)] = n + 1
	k.state = slices.Grow(k.state[:0], len(text))[:len(text)]
	clear(k.state)
	src := text
	if len(chips) > 0 {
		b := []byte(text)
		for _, chip := range chips {
			for i := k.byteAt(chip.Start); i < k.byteAt(chip.End); i++ {
				b[i], k.state[i] = 'x', inkInChip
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
func (k *MarkdownInk) settle(box ui.Element) {
	anchor, caret := box.TextAnchorCaret()
	if box.Pressed() {
		k.sel = textSpan{min(k.sel.from, len(k.text)), min(k.sel.to, len(k.text))}
		return
	}
	a, b := k.byteAt(anchor), k.byteAt(caret)
	if a == b && !box.Composing() {
		if pre, ok := k.plan.prefixOf(k.plan.lineOf(b)); ok && b < pre.to {
			a, b = pre.to, pre.to
			box.SetTextSelection(k.runeAt(b), k.runeAt(b))
		}
	}
	k.sel = textSpan{min(a, b), max(a, b)}
}

// lay works out the ranges of the box.
func (k *MarkdownInk) lay(c *ui.Context) {
	for i := range k.state {
		k.state[i] &= inkInChip
	}
	for _, m := range k.plan.marks {
		as := inkHidden
		if k.made.focused && k.plan.near(k.sel, m.of) {
			as = inkMark
		}
		for i := m.from; i < m.to; i++ {
			k.state[i] |= as
		}
	}
	if k.plain.height == 0 {
		x := &inkLine{text: "x", runs: []inkRun{{to: 1}}}
		k.plain = k.rowsOf(x, x.runs, 0, 0)[0]
	}
	kept := make(map[string]*inkLine, len(k.plan.starts))
	k.lines, k.ranges = k.lines[:0], k.ranges[:0]
	for i := range k.plan.starts {
		ln := k.line(c, i)
		at := inkAt{width: k.made.width, caret: -1, after: -1, loose: k.loose[ln.text]}
		if from := k.plan.starts[i]; k.sel.from == k.sel.to && k.sel.from >= from && k.sel.from <= from+len(ln.text) {
			at.caret = k.sel.from - from
			if k.made.composing {
				at.after = at.caret
			}
		}
		if old := k.kept[ln.text]; old != nil && old.indent == ln.indent && slices.Equal(old.runs, ln.runs) && old.fits(at) {
			ln = old
		} else {
			k.wrap(c, ln, at)
		}
		kept[ln.text] = ln
		k.lines = append(k.lines, ln)
		k.tell(i, ln)
	}
	k.kept = kept
	k.height = 0
	if letters := k.codeLetters(); letters < inkMany || k.made.width == 0 || k.made.composing {
		return // what an input method writes is only known to the box
	}
	for _, ln := range k.lines {
		if ln.rows == nil {
			runs := ln.runs
			if runs == nil {
				runs = []inkRun{{to: len(ln.text)}}
			}
			ln.rows = k.rowsOf(ln, runs, 0, k.made.width)
		}
		for _, row := range ln.rows {
			k.height += row.height
		}
	}
}

func (k *MarkdownInk) codeLetters() (n int) {
	for _, ln := range k.lines {
		for _, r := range ln.runs {
			if r.room > 0 && r.font.Size > 0 {
				n += r.to - r.from
			}
		}
	}
	return n
}

// fits reports whether the rows of the line are those for at.
func (ln *inkLine) fits(at inkAt) bool {
	starts := func(i int) int {
		if slices.ContainsFunc(ln.rows, func(r inkRow) bool { return r.from == i && i > 0 }) {
			return i
		}
		return -1
	}
	return ln.at.width == at.width && ln.at.loose == at.loose && ln.at.after == at.after && starts(ln.at.caret) == starts(at.caret)
}

// tell gives the box the ranges of line i.
func (k *MarkdownInk) tell(i int, ln *inkLine) {
	from := k.plan.starts[i]
	for _, r := range ln.laid {
		if r.given {
			continue
		}
		t := ui.TextRange{Start: k.runeAt(from + r.from), End: k.runeAt(from + r.to), Color: r.color, Weight: r.weight, Size: r.size, Hidden: r.drawn}
		switch {
		case r.gone:
			t.Size, t.Hidden = inkGone, true
		case r.room > 0:
			t.ObjectWidth, t.ObjectHeight, t.ObjectDescent = r.room*float32(t.End-t.Start), r.up, r.down
		case t.Color.A == 0 && t.Weight == 0 && t.Size == 0 && !t.Hidden:
			continue
		}
		k.ranges = append(k.ranges, t)
	}
	if ln.pad > 0 {
		// It ends past the line, so that there is no padding at its end.
		k.ranges = append(k.ranges, ui.TextRange{Start: k.runeAt(from + ln.pad), End: k.runeAt(from+len(ln.text)) + 1, PaddingX: ln.indent})
	}
}

// line splits line i by how its letters look.
func (k *MarkdownInk) line(c *ui.Context, i int) *inkLine {
	plan, sh := k.plan, &k.shape
	at := plan.line(i)
	ln := &inkLine{text: k.text[at.from:at.to]}
	base := inkRun{}
	size := sh.size
	if level := k.heads[i]; level > 0 {
		h := sh.theme.Headings[level-1]
		size = h.Size * sh.size
		base.size, base.weight, base.color = size, h.Weight, h.Color
	}
	metrics := (ui.Font{Family: sh.theme.Font, Size: size}).Metrics()
	base.up, base.down = metrics.Ascent, metrics.Descent
	add := func(from, to int, r inkRun) {
		if from < to {
			r.from, r.to = from-at.from, to-at.from
			ln.runs = append(ln.runs, r)
		}
	}
	// place makes room for something in place of bytes from to to.
	place := func(from, to int, room, up, down float32, given bool) {
		first := from + letterLen(k.text[from:to])
		add(from, first, inkRun{room: room, up: up, down: down, given: given})
		add(first, to, inkRun{gone: true, given: given})
	}
	pos := at.from
	if pre, ok := plan.prefixOf(i); ok {
		ln.indent = sh.prefixWidth(plan, pre)
		place(pos, pre.to, ln.indent, base.up, base.down, false)
		pos = pre.to
	}
	words, word := plan.words[i], 0
	column := 0
	for pos < at.to {
		if k.state[pos]&inkInChip != 0 {
			n := k.runeAt(pos)
			chip := k.chips[slices.IndexFunc(k.chips, func(chip InkChip) bool { return chip.Start <= n && n < chip.End })]
			to := min(k.byteAt(chip.End), at.to)
			place(pos, to, chip.Width, chip.Ascent, chip.Descent, true)
			pos = to
			continue
		}
		to := pos + 1
		for to < at.to && k.state[to] == k.state[pos] && plan.looks[to] == plan.looks[pos] {
			to++
		}
		r, look := base, plan.looks[pos]
		if k.state[pos]&inkMark != 0 {
			r.color = sh.theme.Muted
		}
		switch {
		case k.state[pos]&inkHidden != 0:
			r.gone = true
			add(pos, to, r)
		case k.mono[i]:
			for word < len(words) && at.from+words[word].End <= pos {
				word++
			}
			if word < len(words) {
				to = min(to, at.from+words[word].End)
				if st := sh.colors.Tokens[words[word].Kind]; k.state[pos]&inkMark == 0 {
					r.color = st.Color
				}
			}
			column = k.code(c, pos, to, size, column, r, add)
		case look&lookCode != 0 && k.state[pos]&inkMark == 0:
			r.color = sh.theme.Code
			k.code(c, pos, to, size, 0, r, add)
		default:
			k.prose(pos, to, look, r, add)
		}
		pos = to
	}
	if len(ln.runs) > 0 && !slices.ContainsFunc(ln.runs, func(r inkRun) bool { return !r.gone }) {
		// A line of nothing but marks keeps its place.
		n := letterLen(ln.text)
		ln.runs = []inkRun{{to: n, room: 1, up: base.up, down: base.down}, {from: n, to: len(ln.text), gone: true}}
	}
	return ln
}

// prose adds words of the text.
func (k *MarkdownInk) prose(from, to int, look uint8, r inkRun, add func(from, to int, r inkRun)) {
	th := k.shape.theme
	if k.state[from]&inkMark == 0 {
		switch {
		case look&lookLink != 0:
			r.color = th.Link
			r.weight = max(r.weight, th.LinkWeight)
		case look&lookQuote != 0 && look&lookHeading == 0:
			r.color = th.QuoteText
		}
		if look&lookBold != 0 {
			strong := th.StrongWeight
			if strong == 0 {
				strong = 700
			}
			r.weight = max(r.weight, strong)
			if r.color.A == 0 {
				r.color = th.Strong
			}
		}
	}
	if look&lookItalic == 0 || k.state[from]&inkMark != 0 {
		add(from, to, r)
		return
	}
	// The box has no slanted letters. They are drawn a word at a time, in the
	// room of the upright ones.
	size := r.size
	if size == 0 {
		size = k.shape.size
	}
	slanted := r
	slanted.drawn, slanted.font = true, ui.Font{Family: th.Font, Size: size, Weight: r.weight, Italic: true}
	for from < to {
		end := from
		for end < to && k.text[end] != ' ' {
			end++
		}
		add(from, end, slanted)
		for from = end; end < to && k.text[end] == ' '; {
			end++
		}
		add(from, end, r)
		from = end
	}
}

// code adds letters in the code font, which the box has not either, and returns
// the column after them.
func (k *MarkdownInk) code(c *ui.Context, from, to int, size float32, column int, r inkRun, add func(from, to int, r inkRun)) int {
	sh := &k.shape
	font := ui.Font{Family: sh.mono.Family, Size: size * sh.theme.CodeSize}
	for _, l := range k.text[from:to] {
		if l == '\t' || l >= ' ' && l < 0x7f {
			continue
		}
		if l < ' ' || l >= 0x10000 || unicode.In(l, unicode.M, unicode.Cf) || l >= 0x590 && l < 0x900 {
			add(from, to, r) // its letters are more than one after the other
			return column + to - from
		}
	}
	if r.color.A == 0 {
		r.color = sh.theme.Text
	}
	r.font, r.size, r.weight = font, 0, 0
	for from < to {
		l, n := utf8.DecodeRuneInString(k.text[from:])
		if l == '\t' {
			stop := 4 - column%4
			blank := r
			blank.room = float32(stop) * k.letter(c, ' ', font)
			add(from, from+n, blank)
			column, from = column+stop, from+n
			continue
		}
		r.room = k.letter(c, l, font)
		end := from
		for end < to {
			l, n := utf8.DecodeRuneInString(k.text[end:])
			if l == '\t' || k.letter(c, l, font) != r.room {
				break
			}
			end, column = end+n, column+1
		}
		r.drawn = strings.TrimSpace(k.text[from:end]) != ""
		add(from, end, r)
		from = end
	}
	return column
}

// letter is how wide a letter of the code font is.
func (k *MarkdownInk) letter(c *ui.Context, l rune, font ui.Font) float32 {
	if l < 0x7f {
		l = '0'
	}
	key := inkLetter{l, font.Size}
	if w, ok := k.wide[key]; ok {
		return w
	}
	// Ten of them, as one is rounded.
	w, _ := c.MeasureText(0, ui.Span{Text: strings.Repeat(string(l), 10), Font: font.Family, Size: font.Size})
	if k.wide == nil {
		k.wide = map[inkLetter]float32{}
	}
	k.wide[key] = max(1, w/10)
	return k.wide[key]
}

// letterLen is how many bytes the first letter of s has, with what belongs to it.
func letterLen(s string) int {
	first, n := utf8.DecodeRuneInString(s)
	flag := func(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }
	joined := false
	for i := 1; n < len(s); i++ {
		r, size := utf8.DecodeRuneInString(s[n:])
		skin := r >= 0x1F3FB && r <= 0x1F3FF
		if !joined && !skin && r != 0x200D && !unicode.Is(unicode.M, r) && !(i == 1 && flag(first) && flag(r)) {
			break
		}
		joined = r == 0x200D
		n += size
	}
	return n
}

// wrap finds the rows of a line, and starts those after the first as far in as
// the text of the line.
func (k *MarkdownInk) wrap(c *ui.Context, ln *inkLine, at inkAt) {
	ln.at, ln.laid = at, ln.runs
	if at.loose {
		ln.runs, ln.laid = nil, nil
		return
	}
	draws := slices.ContainsFunc(ln.runs, func(r inkRun) bool { return r.drawn || r.room > 0 && !r.given })
	if !draws && !k.struck(ln) {
		return
	}
	ln.rows = k.rowsOf(ln, ln.runs, 0, at.width)
	ln.laid = slices.Clone(ln.runs)
	if len(ln.rows) > 1 && ln.indent > 0 && ln.indent < at.width/2 {
		ln.rows = append(ln.rows[:1], k.rowsOf(ln, ln.runs, ln.rows[1].from, at.width-ln.indent)...)
		ln.pad = ln.rows[1].from
		if slices.ContainsFunc(ln.rows[1:], func(r inkRow) bool { return r.from == at.caret }) {
			ln.pad = at.caret
		}
		for _, row := range ln.rows[1:] {
			if at.after >= 0 && row.from > at.after {
				// An input method is writing before it, and moves it on.
				if ln.pad == row.from {
					ln.pad = 0
				}
				break
			}
			if row.from != ln.pad {
				ln.push(c, row.from, k.shape.theme.Font, k.shape.size)
			}
		}
	}
	for _, row := range ln.rows[min(1, len(ln.rows)):] {
		ln.split(row.from)
	}
	ln.drawn = make([]*ui.TextLayout, len(ln.laid))
}

// struck reports whether the ink draws something else over the line.
func (k *MarkdownInk) struck(ln *inkLine) bool {
	return strings.Contains(ln.text, "~~") || strings.IndexByte(ln.text, '`') >= 0
}

// split has a run start at byte at, and returns which.
func (ln *inkLine) split(at int) int {
	i := slices.IndexFunc(ln.laid, func(r inkRun) bool { return at < r.to })
	if i < 0 || ln.laid[i].from == at {
		return i
	}
	after := ln.laid[i]
	ln.laid[i].to, after.from, after.lead = at, at, 0
	ln.laid = slices.Insert(ln.laid, i+1, after)
	return i + 1
}

// push starts the row at byte at further in, by the room its first letter takes.
func (ln *inkLine) push(c *ui.Context, at int, family string, size float32) {
	i := ln.split(at)
	if i < 0 || ln.laid[i].given {
		return
	}
	n := letterLen(ln.text[at:ln.laid[i].to])
	ln.split(at + n)
	r := &ln.laid[i]
	r.lead = ln.indent
	switch {
	case r.gone:
		r.gone, r.room = false, ln.indent
	case r.room > 0:
		r.room += ln.indent
	default:
		if !r.drawn {
			if r.size > 0 {
				size = r.size
			}
			r.drawn, r.font = true, ui.Font{Family: family, Size: size, Weight: r.weight}
		}
		w, _ := c.MeasureText(0, ui.Span{Text: ln.text[at : at+n], Font: family, Size: r.font.Size, Weight: r.weight})
		r.room, r.size, r.weight = ln.indent+w, 0, 0
		if first := utf8Len(ln.text[at:]); first < n {
			ln.split(at + first)
			ln.laid[i+1] = inkRun{from: at + first, to: at + n, gone: true}
		}
	}
	if r.up == 0 {
		m := (ui.Font{Family: family, Size: size}).Metrics()
		r.up, r.down = m.Ascent, m.Descent
	}
}

func utf8Len(s string) int { _, n := utf8.DecodeRuneInString(s); return n }

// rowsOf breaks a line from byte from on into rows, as the box does.
func (k *MarkdownInk) rowsOf(ln *inkLine, runs []inkRun, from int, width float32) []inkRow {
	var spans []ui.Span
	for _, r := range runs {
		if r.to <= from {
			continue
		}
		sp := ui.Span{Text: ln.text[max(r.from, from):r.to], Size: r.size, Weight: r.weight}
		if r.gone {
			sp.Size, sp.Weight = inkGone, 0
		} else if r.room > 0 {
			sp.ObjectWidth, sp.ObjectHeight, sp.ObjectDescent = r.room, r.up, r.down
		}
		spans = append(spans, sp)
	}
	l := ui.ShapeRichText(spans, ui.Font{Family: k.shape.theme.Font, Size: k.shape.size, LineHeight: k.opts.LineHeight}, width)
	lines := l.Lines()
	rows := make([]inkRow, 0, len(lines))
	at, unit := from, 0
	for _, line := range lines {
		row := inkRow{from: at, height: line.Rect.H, base: line.Baseline - line.Rect.Y}
		for unit < line.End && at < len(ln.text) {
			r, n := utf8.DecodeRuneInString(ln.text[at:])
			at, unit = at+n, unit+1
			if r >= 0x10000 {
				unit++
			}
		}
		row.to = at
		rows = append(rows, row)
	}
	return rows
}

// roughly compares sizes that the box may have rounded.
func roughly(a, b float32) bool { return math.Abs(float64(a-b)) < 1 }
