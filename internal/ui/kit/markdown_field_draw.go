package kit

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	// fieldEdge and fieldEdgeRight are the room the editor leaves beside its
	// text, which the field takes back.
	fieldEdge, fieldEdgeRight = float32(8), float32(4)
	// fieldBleed is how far a panel of code stands out of the text, whose
	// letters stay in line with the rest.
	fieldBleed = float32(8)
	// fieldBar is the room beside the text for the scroll bar, and fieldFoot
	// that below the text of a field that fills its container.
	fieldBar, fieldFoot = float32(14), float32(14)
)

// fieldShape is the look of a field, measured.
type fieldShape struct {
	theme  *markdown.Theme
	colors *editor.Theme
	size   float32
	line   float32 // the height of a line, as a multiple of size
	// space and monoSpace are how wide a space is in text and in code.
	space, monoSpace float32
	mono             editor.Font
	bar              float32 // how wide the bar of a quote is
	look             fieldLook
}

// fieldLook is what the lines of a field are laid out from, to be compared.
type fieldLook struct {
	font, mono          string
	size, line          float32
	codeSize, codeLine  float32
	list                float32
	headings            [6]markdown.HeadingStyle
	text, muted, link   style.Color
	code, strong, quote style.Color
}

func shapeField(o MarkdownFieldOpts) fieldShape {
	base := markdown.DefaultTheme(Theme())
	th := *base
	if o.Theme != nil {
		th = *o.Theme
	}
	for _, v := range []struct{ to, from *float32 }{
		{&th.FontSize, &base.FontSize}, {&th.LineHeight, &base.LineHeight}, {&th.CodeSize, &base.CodeSize}, {&th.CodeLineHeight, &base.CodeLineHeight},
		{&th.ListIndent, &base.ListIndent}, {&th.QuoteBarWidth, &base.QuoteBarWidth},
	} {
		if *v.to <= 0 {
			*v.to = *v.from
		}
	}
	for _, v := range []struct{ to, from *style.Color }{
		{&th.Text, &base.Text}, {&th.Muted, &base.Muted}, {&th.Link, &base.Link}, {&th.Strong, &th.Text}, {&th.Code, &th.Text},
		{&th.QuoteText, &th.Muted}, {&th.QuoteBar, &base.QuoteBar}, {&th.Rule, &base.Rule}, {&th.Checkbox, &base.Checkbox},
		{&th.CodeBackground, &base.CodeBackground}, {&th.CodeBlockBackground, &base.CodeBlockBackground}, {&th.CodeBlockBorder, &base.CodeBlockBorder},
	} {
		if v.to.A == 0 {
			*v.to = *v.from
		}
	}
	for i := range th.Headings {
		if th.Headings[i].Size <= 0 {
			th.Headings[i] = base.Headings[i]
		}
		if th.Headings[i].Color.A == 0 {
			th.Headings[i].Color = th.Text
		}
	}
	s := fieldShape{theme: &th, size: th.FontSize, line: th.LineHeight, bar: th.QuoteBarWidth}
	if th.Font == "" {
		th.Font = "system-ui"
	}
	s.mono = editor.Font{Family: th.CodeFont, Size: th.FontSize * th.CodeSize}
	if s.mono.Family == "" {
		s.mono.Family = "monospace"
	}
	// Ten of them, as one is rounded.
	text := style.Of(style.Font(th.Font), style.FontSize(s.size))
	s.space = max(1, (ui.ShapeText(strings.Repeat(" ", 10)+".", text, 0).Width-ui.ShapeText(".", text, 0).Width)/10)
	s.monoSpace = max(1, ui.ShapeText("0000000000", style.Of(style.Font(s.mono.Family), style.FontSize(s.mono.Size)), 0).Width/10)
	s.colors = fieldTheme(&th)
	s.look = fieldLook{
		font: th.Font, mono: s.mono.Family, size: s.size, line: s.line, codeSize: th.CodeSize, codeLine: th.CodeLineHeight, list: th.ListIndent,
		headings: th.Headings, text: th.Text, muted: th.Muted, link: th.Link, code: th.Code, strong: th.Strong, quote: th.QuoteText,
	}
	return s
}

func (s *fieldShape) rowHeight() float32 { return s.size * s.line }

// Kinds of tokens that no language uses where the field shows them, for what
// the editor has no kind for.
const (
	tokenHeading    = editor.TokenHeading
	tokenBoldItalic = editor.TokenInvalid
	tokenQuiet      = editor.TokenComment
)

// nothing is a color that is not seen, and is not left out either.
var nothing = style.RGBA(1, 1, 1, 0)

func fieldTheme(th *markdown.Theme) *editor.Theme {
	out := editor.DefaultTheme(Theme())
	if th.CodeColors != nil {
		for k, st := range th.CodeColors.Tokens {
			out.Tokens[k] = editor.TokenStyle{Color: st.Color, Italic: st.Italic, Bold: st.Bold}
		}
	}
	// The field stands on what is behind it.
	out.Transparent = true
	out.Text = th.Text
	out.Cursor = style.Palette.Accent
	out.Occurrence = nothing
	set := func(k editor.TokenKind, st editor.TokenStyle) { out.Tokens[k] = st }
	set(tokenHeading, editor.TokenStyle{Color: th.Headings[0].Color})
	set(editor.TokenStrong, editor.TokenStyle{Color: th.Strong, Bold: true})
	set(editor.TokenEmphasis, editor.TokenStyle{Italic: true})
	set(tokenBoldItalic, editor.TokenStyle{Color: th.Strong, Bold: true, Italic: true})
	set(editor.TokenLink, editor.TokenStyle{Color: th.Link})
	set(editor.TokenCode, editor.TokenStyle{Color: th.Code})
	set(tokenQuiet, editor.TokenStyle{Color: th.Muted})
	return out
}

// fieldColors colors the text by what the plan says of it.
type fieldColors struct{ f *MarkdownField }

func (fieldColors) Edit(_, _ editor.Snapshot, _ []editor.Change) {}
func (fieldColors) Highlight(int, time.Duration) bool            { return true }

func (h fieldColors) Tokens(i int, text string, dst []editor.Token) ([]editor.Token, bool) {
	plan := h.f.read()
	if i >= len(plan.starts) {
		return append(dst, editor.Token{End: len(text)}), true
	}
	if words, ok := plan.words[i]; ok {
		return append(dst, words...), true
	}
	at := plan.line(i)
	for from := at.from; from < at.to; {
		to := from + 1
		for to < at.to && plan.looks[to] == plan.looks[from] {
			to++
		}
		dst = append(dst, editor.Token{End: to - at.from, Kind: lookKind(plan.looks[from])})
		from = to
	}
	return dst, true
}

func lookKind(look uint8) editor.TokenKind {
	switch {
	case look&lookQuiet != 0:
		return tokenQuiet
	case look&lookCode != 0:
		return editor.TokenCode
	case look&lookLink != 0:
		return editor.TokenLink
	case look&lookHeading != 0:
		return tokenHeading // it is as bold as a heading is already
	case look&(lookBold|lookItalic) == lookBold|lookItalic:
		return tokenBoldItalic
	case look&lookBold != 0:
		return editor.TokenStrong
	case look&lookItalic != 0:
		return editor.TokenEmphasis
	case look&lookQuote != 0:
		return tokenQuiet
	}
	return editor.TokenText
}

// apply hides the marks the caret is not at, and gives the lines their sizes.
func (f *MarkdownField) apply() {
	plan, sh := f.read(), &f.shape
	now := fieldApplied{made: true, version: f.planned, at: f.at, focused: ui.Untrack(f.Focused), off: f.st.ReadOnly}
	if f.applied == now {
		return
	}
	f.applied = now
	var out []editor.Replacement
	hide := func(s textSpan, text string) {
		if s.from < s.to {
			out = append(out, editor.Replacement{Start: s.from, End: s.to, Text: text})
		}
	}
	for i := range plan.prefixes {
		pre := &plan.prefixes[i]
		space := sh.space
		if plan.coded[pre.line] {
			space = sh.monoSpace
		}
		hide(pre.textSpan, strings.Repeat(" ", max(1, int(math.Round(float64(sh.prefixWidth(plan, pre)/space))))))
	}
	for _, m := range plan.marks {
		if !f.near(plan, m.of) {
			hide(m.textSpan, "")
		}
	}
	var blocks []editor.Block
	var styles []editor.LineStyle
	mono := editor.LineStyle{Font: sh.mono, LineHeight: sh.theme.CodeLineHeight}
	for _, t := range plan.tables {
		from, to := plan.line(t.first).from, plan.line(t.last).to
		if f.near(plan, textSpan{from, to}) {
			for line := t.first; line <= t.last; line++ {
				mono.Line = line
				styles = append(styles, mono)
			}
			continue
		}
		hide(textSpan{from, min(to+1, len(plan.src))}, "")
		source := plan.src[from:to]
		blocks = append(blocks, editor.Block{Line: t.first, Key: source, Height: float32(t.last-t.first) * sh.rowHeight() * 1.8, Interactive: true, Content: func(e ui.Element, _ editor.Block) {
			e.Style(style.Padding(sh.rowHeight()*.2, 0)).Children(func() {
				markdown.View(source, &markdown.Options{Theme: sh.theme}).Style(style.Width(style.Fill))
				f.tableDoor(source)
			})
		}})
	}
	for _, h := range plan.headings {
		st := sh.theme.Headings[h.level-1]
		styles = append(styles, editor.LineStyle{Line: h.line, Font: editor.Font{Size: st.Size * sh.size, Weight: int(st.Weight)}, LineHeight: 1.4})
	}
	for _, code := range plan.codes {
		for line := code.first; line <= code.last; line++ {
			mono.Line = line
			styles = append(styles, mono)
		}
	}
	f.st.SetReplacements(out)
	f.st.SetLineStyles(styles)
	f.st.SetBlocks(blocks)
}

// tableDoor lies over a table that is drawn. A press on a row of it shows the
// source, with the caret at the end of the row.
func (f *MarkdownField) tableDoor(source string) {
	door := ui.Box().Key("door").Style(style.Position(style.Absolute), style.Top(0), style.Right(0), style.Bottom(0), style.Left(0), style.Cursor(style.CursorText))
	y := float32(0)
	door.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			y = ev.Y
		}
	})
	door.OnClick(func() {
		if f.st.ReadOnly {
			return
		}
		// Of several tables that are alike it is the one that shows here.
		plan, at := f.read(), door.Bounds()
		top := at.Y - f.text.Bounds().Y
		table, off := lineRange{-1, -1}, float32(math.MaxFloat32)
		for _, t := range plan.tables {
			if d := AbsF(f.lineTop(t.first) - top); d < off && plan.src[plan.line(t.first).from:plan.line(t.last).to] == source {
				table, off = lineRange{t.first, t.last}, d
			}
		}
		if table.first < 0 {
			return
		}
		line, lines := table.first, table.last-table.first+1
		// The line below the head is not drawn.
		if row := int(y / max(1, at.H) * float32(lines-1)); row > 0 {
			line += min(row, lines-2) + 1
		}
		f.selectAt(plan.line(line).to)
		f.Focus()
	})
}

// near reports whether the caret is at s, or what is selected on its line is.
// Text selected over more lines shows as it reads.
func (f *MarkdownField) near(plan *fieldPlan, s textSpan) bool {
	return ui.Untrack(f.Focused) && !f.st.ReadOnly && plan.near(textSpan{min(f.at.Anchor, f.at.Head), max(f.at.Anchor, f.at.Head)}, s)
}

// near reports whether the caret or the selection at shows the marks of s.
func (p *fieldPlan) near(at, s textSpan) bool {
	if at.to > len(p.src) || !at.touches(s) {
		return false
	}
	return at.from == at.to || p.lineOf(at.from) == p.lineOf(at.to)
}

// listRoom is how far an item of a list is from the edge, and quoteRoom a quote.
func (s *fieldShape) listRoom(box *fieldBox) float32 {
	room := s.theme.ListIndent * s.size
	if box.task != parser.NoTask {
		room = max(room, s.size*1.5)
	}
	if box.ordered && box.number > 9 {
		room += s.size * .56 * float32(len(strconv.Itoa(box.number))-1)
	}
	return room
}

func (s *fieldShape) quoteRoom() float32 { return s.bar + s.size*.85 }

func (s *fieldShape) prefixWidth(plan *fieldPlan, pre *fieldPrefix) float32 {
	var w float32
	for _, k := range pre.boxes {
		w += s.boxRoom(&plan.boxes[k])
	}
	return w
}

func (s *fieldShape) boxRoom(box *fieldBox) float32 {
	if box.item {
		return s.listRoom(box)
	}
	return s.quoteRoom()
}

// quoteLeft is how far the bar of the quote in box i is from the edge.
func (s *fieldShape) quoteLeft(plan *fieldPlan, i int) float32 {
	var left float32
	if pre, ok := plan.prefixOf(plan.boxes[i].first); ok {
		for _, k := range pre.boxes {
			if k == i {
				break
			}
			left += s.boxRoom(&plan.boxes[k])
		}
	}
	return left
}

// marker draws the dot or the number of an item whose text starts at x, on a row
// from y that is h high.
func (s *fieldShape) marker(p *ui.Painter, box *fieldBox, x, y, h float32) {
	word := []string{"•", "◦", "▪"}[min(box.depth, 2)]
	if box.ordered {
		word = strconv.Itoa(box.number) + "."
	}
	// It stands on the line of the text, which can be a large one.
	l := ui.ShapeText(word, style.Of(style.Font(s.theme.Font), style.FontSize(s.size), style.LineHeight(h/s.size), style.FontFeatures("tnum")), 0)
	w := l.Width
	if box.ordered {
		x -= w + s.size*.4
	} else {
		x -= s.listRoom(box)/2 + w/2
	}
	p.Text(l, x, y, s.theme.Muted)
}

// tick draws the box of a task around x and y.
func (s *fieldShape) tick(p *ui.Painter, x, y float32, done bool) {
	size := s.size * .95
	r := ui.Rect{X: x - size/2, Y: y - size/2, W: size, H: size}
	if !done {
		p.Border(r, s.theme.Muted, 1.5, max(3, size/5))
		return
	}
	p.Fill(r, s.theme.Checkbox, max(3, size/5))
	path := &ui.Path{}
	path.MoveTo(r.X+r.W*.25, r.Y+r.H*.52)
	path.LineTo(r.X+r.W*.43, r.Y+r.H*.7)
	path.LineTo(r.X+r.W*.76, r.Y+r.H*.32)
	p.StrokePath(path, max(1.5, r.W/9), style.RGB(255, 255, 255))
}

// tickAt is where the check box of an item is whose text starts at x.
func (s *fieldShape) tickAt(box *fieldBox, x float32) float32 {
	return x - s.listRoom(box) + s.size*.475
}

// lineTop is where a line starts in the field.
func (f *MarkdownField) lineTop(line int) float32 { return float32(f.st.LineTop(line)) }

// inView are the lines that p shows of the field in r.
func (f *MarkdownField) inView(p *ui.Painter, r ui.Rect) lineRange {
	n := f.st.Buffer.LineCount()
	seen := p.Visible()
	first := sort.Search(n, func(i int) bool { return r.Y+f.lineTop(i+1) > seen.Y })
	last := sort.Search(n, func(i int) bool { return r.Y+f.lineTop(i) > seen.Y+seen.H }) - 1
	return lineRange{first, max(first, min(last, n-1))}
}

func (l lineRange) meets(o lineRange) bool { return l.first <= o.last && o.first <= l.last }

// under draws what stands behind the text: panels of code, the bars of quotes,
// dots and numbers, and lines.
func (f *MarkdownField) under(p *ui.Painter, r ui.Rect) {
	plan, sh := f.plan, &f.shape
	if plan == nil || f.planned != f.st.Buffer.Version() {
		return
	}
	th, seen := sh.theme, f.inView(p, r)
	for _, code := range plan.codes {
		if !seen.meets(lineRange{code.first, code.last}) {
			continue
		}
		var left float32
		if pre, ok := plan.prefixOf(code.first); ok {
			left = f.shape.prefixWidth(plan, pre)
		}
		top, end := f.lineTop(code.first), f.lineTop(code.last+1)
		panel := ui.Rect{X: r.X + left - fieldBleed, Y: r.Y + top, W: r.W - left + 2*fieldBleed, H: end - top}
		p.Fill(panel, th.CodeBlockBackground, 8)
		p.Border(panel, th.CodeBlockBorder, 1, 8)
	}
	for i := range plan.boxes {
		box := &plan.boxes[i]
		if box.item || !seen.meets(lineRange{box.first, box.last}) {
			continue
		}
		left := sh.quoteLeft(plan, i)
		top, end := f.lineTop(box.first), f.lineTop(box.last+1)
		p.Fill(ui.Rect{X: r.X + left, Y: r.Y + top + 2, W: sh.bar, H: end - top - 4}, th.QuoteBar, sh.bar/2)
	}
	for _, h := range plan.headings {
		if h.line >= seen.first && h.line <= seen.last && th.Headings[h.level-1].Rule {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + f.lineTop(h.line+1) + 2, W: r.W, H: 1}, th.Rule, 0)
		}
	}
	for _, line := range plan.rules {
		if line < seen.first || line > seen.last || f.near(plan, plan.line(line)) {
			continue
		}
		y := (f.lineTop(line) + f.lineTop(line+1)) / 2
		p.Fill(ui.Rect{X: r.X, Y: r.Y + y - .5, W: r.W, H: 1}, th.Rule, 0)
	}
	for _, chip := range plan.chips {
		if at := plan.lineOf(chip.from); at < seen.first || at > seen.last {
			continue
		}
		f.pieces(p, plan, chip, func(at ui.Rect) {
			h := min(at.H, sh.size*1.3)
			p.Fill(ui.Rect{X: r.X + at.X - 2.5, Y: r.Y + at.Y + (at.H-h)/2, W: at.W + 5, H: h}, th.CodeBackground, 4)
		})
	}
	f.markers(p, r, plan, seen)
}

// markers draws the dots, the numbers and the check boxes of the items of lists.
func (f *MarkdownField) markers(p *ui.Painter, r ui.Rect, plan *fieldPlan, seen lineRange) {
	from := sort.Search(len(plan.prefixes), func(i int) bool { return plan.prefixes[i].line >= seen.first })
	for i := from; i < len(plan.prefixes) && plan.prefixes[i].line <= seen.last; i++ {
		pre := &plan.prefixes[i]
		if pre.marks == 0 {
			continue
		}
		box := &plan.boxes[pre.boxes[len(pre.boxes)-1]]
		if !box.item {
			continue
		}
		at, ok := f.st.Rect(pre.to)
		if !ok {
			continue
		}
		if x := r.X + at.X - fieldEdge; pre.tick >= 0 {
			f.shape.tick(p, f.shape.tickAt(box, x), r.Y+at.Y+at.H/2, plan.src[pre.tick] != ' ')
		} else {
			f.shape.marker(p, box, x, r.Y+at.Y, at.H)
		}
	}
}

// fieldTick is a check box: the line it is on, and what it says.
type fieldTick struct {
	line  int
	done  bool
	label string
}

// tasks are the check boxes of lines first to last.
func (p *fieldPlan) tasks(first, last int) (out []fieldTick) {
	for i := range p.prefixes {
		if pre := &p.prefixes[i]; pre.tick >= 0 && pre.line >= first && pre.line <= last {
			out = append(out, fieldTick{pre.line, p.src[pre.tick] != ' ', strings.TrimSpace(p.src[pre.to:p.line(pre.line).to])})
		}
	}
	return out
}

// tickButtons are the check boxes to be pressed, by their line. They show
// nothing: they lie over the ones that are drawn with the text.
type tickButtons map[int]ui.Element

// show makes the check boxes of tasks. turn is what a press on that of a line
// does.
func (b *tickButtons) show(tasks func() []fieldTick, off func() bool, turn func(line int)) {
	all := tickButtons{}
	*b = all
	ui.For(tasks, func(t fieldTick) int { return t.line }, func(t fieldTick) {
		el := ui.ButtonBase().KeepFocus().TabStop(false).FocusRing(false).Role(ui.RoleCheckBox).Checked(t.done).Label(t.label).Disabled(off).DimDisabled(false)
		el.OnClick(func() { turn(t.line) })
		all[t.line] = el
		ui.OnCleanup(func() {
			if all[t.line] == el {
				delete(all, t.line)
			}
		})
	})
}

// tickLayer is what the check boxes lie in, over the text.
func tickLayer(key string) ui.Element {
	return ui.Box().Key(key).Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0)).PassThrough(true)
}

// tickBoxes makes the check boxes of the tasks in view.
func (f *MarkdownField) tickBoxes(off func() bool) {
	f.ticks.show(func() []fieldTick {
		f.st.Version()
		first, last := f.st.VisibleLines()
		return f.read().tasks(first-20, last+20)
	}, off, func(line int) {
		plan := f.read()
		pre, ok := plan.prefixOf(line)
		if !ok || pre.tick < 0 {
			return
		}
		text := "x"
		if plan.src[pre.tick] != ' ' {
			text = " "
		}
		f.st.Buffer.Edit(editor.Edit{Start: pre.tick, End: pre.tick + 1, Text: text})
		f.write()
	})
}

// placeTicks puts the check boxes on their lines.
func (f *MarkdownField) placeTicks() {
	plan := f.read()
	for line, b := range f.ticks {
		pre, ok := plan.prefixOf(line)
		if !ok || pre.tick < 0 {
			continue
		}
		if at, ok := f.st.Rect(pre.to); ok {
			reach := max(at.H, TouchReach(24))
			x := f.shape.tickAt(&plan.boxes[pre.boxes[len(pre.boxes)-1]], at.X-fieldEdge)
			b.Place(x-reach/2, at.Y+at.H/2-reach/2, reach, reach)
		}
	}
}

// over draws the lines through struck words, and notes how much of the field
// shows.
func (f *MarkdownField) over(p *ui.Painter, r ui.Rect) {
	if h := p.Visible().H; h != f.seen {
		f.seen = h
		ui.AfterFrame(func() { f.front.Relayout() })
	}
	plan := f.plan
	if plan == nil || f.planned != f.st.Buffer.Version() || len(plan.strikes) == 0 {
		return
	}
	seen := f.inView(p, r)
	for _, s := range plan.strikes {
		if at := plan.lineOf(s.from); at < seen.first || at > seen.last {
			continue
		}
		f.pieces(p, plan, s, func(at ui.Rect) {
			p.Fill(ui.Rect{X: r.X + at.X, Y: r.Y + at.Y + at.H*.54, W: at.W, H: 1}, f.shape.theme.Text, 0)
		})
	}
}

// pieces calls fn with the room that the words of s take on each row.
func (f *MarkdownField) pieces(p *ui.Painter, plan *fieldPlan, s textSpan, fn func(ui.Rect)) {
	for line := plan.lineOf(s.from); line <= plan.lineOf(s.to); line++ {
		at := plan.line(line)
		from, to := max(at.from, s.from), min(at.to, s.to)
		if pre, ok := plan.prefixOf(line); ok {
			from = max(from, pre.to)
		}
		for from < to {
			a, ok := f.st.Rect(from)
			b, ok2 := f.st.Rect(to)
			if !ok || !ok2 {
				break
			}
			if a.Y == b.Y {
				fn(ui.Rect{X: a.X - fieldEdge, Y: a.Y, W: b.X - a.X, H: a.H})
				break
			}
			// The row ends before the first character of the next one.
			n := sort.Search(to-from, func(i int) bool {
				at, _ := f.st.Rect(runeStart(plan.src, from+i))
				return at.Y > a.Y
			})
			next := runeStart(plan.src, from+n)
			last := runeStart(plan.src, next-1)
			if end, ok := f.st.Rect(last); ok {
				w := p.ShapeText(strings.TrimRight(plan.src[last:next], " "), style.Of(style.Font(f.shape.theme.Font), style.FontSize(f.shape.size)), 0).Width
				fn(ui.Rect{X: a.X - fieldEdge, Y: a.Y, W: end.X + w - a.X, H: a.H})
			}
			if next <= from {
				break
			}
			from = next
		}
	}
}

// runeStart returns where the character that holds byte i of s starts.
func runeStart(s string, i int) int {
	for i > 0 && i < len(s) && s[i]&0xC0 == 0x80 {
		i--
	}
	return i
}
