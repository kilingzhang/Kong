package kit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// inkView is a line that shows: where its rows start in the window, and end.
type inkView struct {
	line     int
	top, end float32
}

// view finds the lines that show in the box, which is at in in the window. A line that shows in part is given whole.
func (k *MarkdownInk) view(box ui.Element, in ui.Rect) []inkView {
	n := len(k.lines)
	look := func(i int) (inkView, bool) {
		v := inkView{line: i, top: in.Y + in.H, end: in.Y}
		from := k.plan.starts[i]
		rects := box.TextRangeRects(k.runeAt(from), k.runeAt(from+len(k.lines[i].text)))
		for _, r := range rects {
			v.top, v.end = min(v.top, r.Y), max(v.end, r.Y+r.H)
		}
		if len(rects) == 0 {
			return v, false
		}
		var whole float32
		for _, row := range k.lines[i].rows {
			whole += row.height
		}
		if v.end-v.top < whole-.5 {
			if v.top <= in.Y+.5 {
				v.top = v.end - whole
			} else {
				v.end = v.top + whole
			}
		}
		return v, true
	}
	// Those that show are side by side, near those that showed last.
	at, first := -1, inkView{}
	for d := 0; d < n && at < 0; d++ {
		for _, i := range []int{k.seen - d, k.seen + d} {
			if i < 0 || i >= n || at >= 0 {
				continue
			}
			if v, ok := look(i); ok {
				at, first = i, v
			}
		}
	}
	if at < 0 {
		return nil
	}
	k.seen = at
	out := []inkView{first}
	for i, end := at+1, first.end; i < n && end < in.Y+in.H; i++ {
		v, ok := look(i)
		if !ok {
			if k.lines[i].text != "" {
				break
			}
			v = inkView{line: i, top: end, end: end + k.plain.height}
		}
		out, end = append(out, v), v.end
	}
	for i, top := at-1, first.top; i >= 0 && top > in.Y; i-- {
		v, ok := look(i)
		if !ok {
			if k.lines[i].text != "" {
				break
			}
			v = inkView{line: i, top: top - k.plain.height, end: top}
		}
		out, top = slices.Insert(out, 0, v), v.top
	}
	return out
}

// block is where lines first to last are, of which some show.
func inkBlock(view []inkView, at lineRange, in ui.Rect) (top, end float32, ok bool) {
	top, end = in.Y-40, in.Y+in.H+40
	for _, v := range view {
		if v.line < at.first || v.line > at.last {
			continue
		}
		ok = true
		if v.line == at.first {
			top = v.top
		}
		if v.line == at.last {
			end = v.end
		}
	}
	return top, end, ok
}

// across returns where bytes from to to of a line show in row, without the room
// before the first letter.
func (k *MarkdownInk) across(box ui.Element, line, row, from, to int) (x, w float32, ok bool) {
	ln, start := k.lines[line], k.plan.starts[line]
	from, to = max(from, ln.rows[row].from), min(to, ln.rows[row].to)
	for to > from && ln.text[to-1] == ' ' {
		to--
	}
	if from >= to {
		return 0, 0, false
	}
	end := float32(0)
	for _, r := range box.TextRangeRects(k.runeAt(start+from), k.runeAt(start+to)) {
		if !ok || r.X < x {
			x = r.X
		}
		end, ok = max(end, r.X+r.W), true
	}
	for i := range ln.laid {
		if r := &ln.laid[i]; r.from == from && r.lead > 0 {
			x += r.lead
		}
	}
	return x, end - x, ok && end > x
}

// drawBehind paints what stands behind the letters.
func (k *MarkdownInk) drawBehind(c *ui.Context, p *ui.Painter, box ui.Element) {
	in := box.LayoutBounds()
	if !roughly(max(0, in.W-1), k.made.width) {
		c.Invalidate() // it was laid out for another width
	}
	k.shown = k.view(box, in)
	p.Clip(k.edge(in), 0, func() { k.behind(p, box, in, k.shown) })
}

// draw paints the letters that the box leaves out, and the markers.
func (k *MarkdownInk) draw(c *ui.Context, p *ui.Painter, box ui.Element) {
	in := box.LayoutBounds()
	ticks := k.ticks[:0:0]
	p.Clip(k.edge(in), 0, func() {
		for _, v := range k.shown {
			top := v.top
			for row := range k.lines[v.line].rows {
				k.row(p, box, v.line, row, top)
				top += k.lines[v.line].rows[row].height
			}
			if t, ok := k.mark(p, in, v); ok {
				t.x, t.y = t.x-in.X, t.y-in.Y
				ticks = append(ticks, t)
			}
		}
	})
	if !slices.Equal(ticks, k.ticks) {
		k.ticks = ticks
		c.Invalidate()
	}
	if k.astray(box, in, k.shown) {
		k.stale = true
		c.Invalidate()
	}
}

// edge is where the ink may draw.
func (k *MarkdownInk) edge(in ui.Rect) ui.Rect {
	return ui.Rect{X: in.X - k.opts.Bleed, Y: in.Y, W: in.W + 2*k.opts.Bleed, H: in.H}
}

// astray looks for lines that the box broke in other places than the ink, as a
// font could have it that only one of them knows. They show as they were typed.
func (k *MarkdownInk) astray(box ui.Element, in ui.Rect, view []inkView) bool {
	if k.made.composing || !roughly(max(0, in.W-1), k.made.width) {
		return false
	}
	found := false
	for _, v := range view {
		ln, start := k.lines[v.line], k.plan.starts[v.line]
		if v.top < in.Y || v.end > in.Y+in.H {
			continue
		}
		top := v.top
		for i := 1; i < len(ln.rows); i++ {
			top += ln.rows[i-1].height
			at := k.runeAt(start + ln.rows[i].from)
			rects := box.TextRangeRects(at, at+1)
			if len(rects) == 0 || rects[0].Y >= top-2 && roughly(rects[0].Y, top) {
				continue
			}
			if k.loose == nil {
				k.loose = map[string]bool{}
			}
			k.loose[ln.text], found = true, true
			break
		}
	}
	return found
}

// behind paints what stands behind the letters: panels of code, the bars of
// quotes, and lines.
func (k *MarkdownInk) behind(p *ui.Painter, box ui.Element, in ui.Rect, view []inkView) {
	plan, sh := k.plan, &k.shape
	th := sh.theme
	for _, code := range plan.codes {
		top, end, ok := inkBlock(view, lineRange{code.first, code.last}, in)
		if !ok {
			continue
		}
		var left float32
		if pre, ok := plan.prefixOf(code.first); ok {
			left = sh.prefixWidth(plan, pre)
		}
		// The border stays inside what the box shows.
		bleed := k.opts.Bleed - .5
		panel := ui.Rect{X: in.X + left - bleed, Y: top + .5, W: in.W - left + 2*bleed, H: end - top - 1}
		p.Fill(panel, th.CodeBlockBackground, 8)
		p.Stroke(panel, th.CodeBlockBorder, 8, 1)
	}
	for i := range plan.boxes {
		quote := &plan.boxes[i]
		if quote.item {
			continue
		}
		if top, end, ok := inkBlock(view, lineRange{quote.first, quote.last}, in); ok {
			p.Fill(ui.Rect{X: in.X + sh.quoteLeft(plan, i), Y: top + 2, W: sh.bar, H: end - top - 4}, th.QuoteBar, sh.bar/2)
		}
	}
	for _, v := range view {
		if level := k.heads[v.line]; level > 0 && th.Headings[level-1].Rule {
			p.Fill(ui.Rect{X: in.X, Y: v.end - 1, W: in.W, H: 1}, th.Rule, 0)
		}
		if at := plan.line(v.line); slices.Contains(plan.rules, v.line) && !(k.made.focused && plan.near(k.sel, at)) {
			p.Fill(ui.Rect{X: in.X, Y: (v.top+v.end)/2 - .5, W: in.W, H: 1}, th.Rule, 0)
		}
	}
	for _, chip := range plan.chips {
		k.pieces(box, view, chip, func(x, y, w, h float32) {
			high := min(h, sh.size*1.3)
			p.Fill(ui.Rect{X: x - 2.5, Y: y + (h-high)/2, W: w + 5, H: high}, th.CodeBackground, 4)
		})
	}
}

// pieces calls fn with where the words of s show, a row at a time.
func (k *MarkdownInk) pieces(box ui.Element, view []inkView, s textSpan, fn func(x, y, w, h float32)) {
	for _, v := range view {
		ln, start := k.lines[v.line], k.plan.starts[v.line]
		if s.from > start+len(ln.text) || s.to < start {
			continue
		}
		from, y := s.from-start, v.top
		if pre, ok := k.plan.prefixOf(v.line); ok {
			from = max(from, pre.to-start)
		}
		for i, row := range ln.rows {
			if x, w, ok := k.across(box, v.line, i, from, s.to-start); ok {
				fn(x, y, w, row.height)
			}
			y += row.height
		}
	}
}

// row paints the letters of a row that the box left out, and the lines through
// struck words.
func (k *MarkdownInk) row(p *ui.Painter, box ui.Element, line, row int, top float32) {
	ln, at, start := k.lines[line], k.lines[line].rows[row], k.plan.starts[line]
	for i := range ln.laid {
		r := &ln.laid[i]
		if !r.drawn || r.from >= at.to || r.to <= at.from {
			continue
		}
		rects := box.TextRangeRects(k.runeAt(start+r.from), k.runeAt(start+r.to))
		if len(rects) == 0 {
			continue
		}
		if ln.drawn[i] == nil {
			ln.drawn[i] = ui.ShapeText(ln.letters(i), r.font, 0)
		}
		color := r.color
		if color.A == 0 {
			color = k.shape.theme.Text
		}
		p.TextLayout(ln.drawn[i], rects[0].X+r.lead, top+at.base-ln.drawn[i].Lines()[0].Baseline, color)
	}
	for _, s := range k.plan.strikes {
		if x, w, ok := k.across(box, line, row, s.from-start, s.to-start); ok {
			p.Fill(ui.Rect{X: x, Y: top + at.height*.54, W: w, H: 1}, k.shape.theme.Text, 0)
		}
	}
}

// letters is what run i draws. One that starts a row is drawn with the rest of
// its letter, which stands after it.
func (ln *inkLine) letters(i int) string {
	r := ln.laid[i]
	if r.lead > 0 && i+1 < len(ln.laid) && ln.laid[i+1].gone {
		return ln.text[r.from : r.from+letterLen(ln.text[r.from:])]
	}
	return ln.text[r.from:r.to]
}

// mark paints the dot or the number of an item that starts on a line, or says
// where its check box is.
func (k *MarkdownInk) mark(p *ui.Painter, in ui.Rect, v inkView) (inkTick, bool) {
	pre, ok := k.plan.prefixOf(v.line)
	if !ok || pre.marks == 0 || len(k.lines[v.line].rows) == 0 {
		return inkTick{}, false
	}
	box := &k.plan.boxes[pre.boxes[len(pre.boxes)-1]]
	if !box.item {
		return inkTick{}, false
	}
	x, h := in.X+k.lines[v.line].indent, k.lines[v.line].rows[0].height
	if pre.tick < 0 {
		k.shape.marker(p, box, x, v.top, h)
		return inkTick{}, false
	}
	if v.top < in.Y-h/2 || v.top > in.Y+in.H-h/2 {
		return inkTick{}, false
	}
	return inkTick{
		at: pre.tick, x: x - k.shape.listRoom(box) + k.shape.size*.475, y: v.top + h/2, h: h,
		done: k.text[pre.tick] != ' ', label: strings.TrimSpace(k.text[pre.to:k.plan.line(v.line).to]),
	}, true
}

// tickBoxes builds the check boxes of the tasks that show.
func (k *MarkdownInk) tickBoxes(c *ui.Context, parent, box ui.Element) {
	if len(k.ticks) == 0 {
		return
	}
	in, out := box.LayoutBounds(), parent.LayoutBounds()
	for i, t := range k.ticks {
		if t.at >= len(k.text) || strings.IndexByte(" xX", k.text[t.at]) < 0 {
			continue // it moves as the text changes, in the next frame
		}
		reach := max(t.h, TouchReach(c, 24))
		b := ui.ButtonBase(c.Key("tick-"+strconv.Itoa(i))).Absolute().Left(in.X-out.X+t.x-reach/2).Top(in.Y-out.Y+t.y-reach/2+.5).Size(reach, reach).Center().
			KeepFocus().TabStop(false).FocusRing(false).Role(ui.RoleCheckBox).Checked(t.done).Label(t.label).
			Disabled(k.opts.Off || k.opts.Locked).DimDisabled(k.opts.Off)
		b.Children(func() { k.shape.tick(c, t.done) })
		b.OnClick(func() {
			k.ticked = t.at
			c.Invalidate()
		})
	}
}

// tick turns the check box over that was pressed.
func (k *MarkdownInk) tick(box ui.Element) {
	at := k.ticked
	k.ticked = 0
	if k.plan == nil || at >= len(k.text) {
		return
	}
	letter := "x"
	if k.text[at] != ' ' {
		letter = " "
	}
	anchor, caret := box.TextAnchorCaret()
	box.ReplaceText(k.runeAt(at), k.runeAt(at)+1, letter).SetTextSelection(anchor, caret)
}
