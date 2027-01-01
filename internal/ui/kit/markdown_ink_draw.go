package kit

import "github.com/egoist/mygo/ui"

// lines is where lines first to last of the text are in r, the place of the box,
// and whether some of them show.
func (k *MarkdownInk) lines(r ui.Rect, first, last int) (ui.Rect, bool) {
	at, end := k.box.LineRect(first), k.box.LineRect(last)
	at.H = end.Y + end.H - at.Y
	if at.H <= 0 || at.Y > r.H || at.Y+at.H < 0 {
		return at, false
	}
	at.X, at.Y = at.X+r.X, at.Y+r.Y
	return at, true
}

// pieces calls fn with where the words of s show, a row at a time.
func (k *MarkdownInk) pieces(r ui.Rect, s textSpan, fn func(at ui.Rect)) {
	if _, ok := k.lines(r, k.plan.lineOf(s.from), k.plan.lineOf(s.to)); !ok {
		return
	}
	for _, at := range k.box.RangeRects(k.runeAt(s.from), k.runeAt(s.to)) {
		if at.W > .5 {
			at.X, at.Y = at.X+r.X, at.Y+r.Y
			fn(at)
		}
	}
}

// under paints what stands behind the letters: panels of code, the bars of
// quotes, and lines.
func (k *MarkdownInk) under(p *ui.Painter, r ui.Rect) {
	plan, sh := k.plan, &k.shape
	if plan == nil {
		return
	}
	th, bleed := sh.theme, k.opts.Bleed
	p.Clip(ui.Rect{X: r.X - bleed, Y: r.Y, W: r.W + 2*bleed, H: r.H}, 0, func() {
		for _, code := range plan.codes {
			at, ok := k.lines(r, code.first, code.last)
			if !ok {
				continue
			}
			var left float32
			if pre, ok := plan.prefixOf(code.first); ok {
				left = sh.prefixWidth(plan, pre)
			}
			// The border stays inside what the box shows.
			panel := ui.Rect{X: at.X + left - bleed + .5, Y: at.Y + .5, W: at.W - left + 2*bleed - 1, H: at.H - 1}
			p.Fill(panel, th.CodeBlockBackground, 8)
			p.Border(panel, th.CodeBlockBorder, 1, 8)
		}
		for i := range plan.boxes {
			quote := &plan.boxes[i]
			if quote.item {
				continue
			}
			if at, ok := k.lines(r, quote.first, quote.last); ok {
				p.Fill(ui.Rect{X: at.X + sh.quoteLeft(plan, i), Y: at.Y + 2, W: sh.bar, H: at.H - 4}, th.QuoteBar, sh.bar/2)
			}
		}
		for _, h := range plan.headings {
			if at, ok := k.lines(r, h.line, h.line); ok && th.Headings[h.level-1].Rule {
				p.Fill(ui.Rect{X: at.X, Y: at.Y + at.H - 1, W: at.W, H: 1}, th.Rule, 0)
			}
		}
		for _, line := range plan.rules {
			if at, ok := k.lines(r, line, line); ok && !(k.focused.Peek() && plan.near(k.sel, plan.line(line))) {
				p.Fill(ui.Rect{X: at.X, Y: at.Y + at.H/2 - .5, W: at.W, H: 1}, th.Rule, 0)
			}
		}
		for _, chip := range plan.chips {
			k.pieces(r, chip, func(at ui.Rect) {
				high := min(at.H, sh.size*1.3)
				p.Fill(ui.Rect{X: at.X - 2.5, Y: at.Y + (at.H-high)/2, W: at.W + 5, H: high}, th.CodeBackground, 4)
			})
		}
	})
}

// over paints the dots, the numbers and the check boxes of lists, and the lines
// through struck words.
func (k *MarkdownInk) over(p *ui.Painter, r ui.Rect) {
	if k.plan == nil {
		return
	}
	p.Clip(r, 0, func() {
		for i := range k.plan.prefixes {
			pre := &k.plan.prefixes[i]
			if pre.marks == 0 {
				continue
			}
			box := &k.plan.boxes[pre.boxes[len(pre.boxes)-1]]
			if !box.item {
				continue
			}
			k.pieces(r, pre.textSpan, func(at ui.Rect) {
				if x := at.X + at.W; pre.tick >= 0 {
					k.shape.tick(p, k.shape.tickAt(box, x), at.Y+at.H/2, k.text[pre.tick] != ' ')
				} else {
					k.shape.marker(p, box, x, at.Y, at.H)
				}
			})
		}
		for _, s := range k.plan.strikes {
			k.pieces(r, s, func(at ui.Rect) {
				p.Fill(ui.Rect{X: at.X, Y: at.Y + at.H*.54, W: at.W, H: 1}, k.shape.theme.Text, 0)
			})
		}
	})
}

// inkFront keeps the check boxes of an ink where it draws them.
type inkFront struct {
	*MarkdownInk
	el *ui.Element
}

func (inkFront) ContentSize() (w, h float32) { return 0, 0 }

func (k inkFront) Place(_, _ float32) {
	in, out := k.box.LayoutBounds(), k.el.LayoutBounds()
	for line, b := range k.ticks {
		var at ui.Rect
		if k.plan != nil {
			if pre, ok := k.plan.prefixOf(line); ok && pre.tick >= 0 {
				box := &k.plan.boxes[pre.boxes[len(pre.boxes)-1]]
				k.pieces(ui.Rect{X: in.X - out.X, Y: in.Y - out.Y, H: in.H}, pre.textSpan, func(r ui.Rect) {
					reach := max(r.H, TouchReach(24))
					at = ui.Rect{X: k.shape.tickAt(box, r.X+r.W) - reach/2, Y: r.Y + r.H/2 - reach/2, W: reach, H: reach}
				})
			}
		}
		b.Place(at.X, at.Y, at.W, at.H)
	}
}

// tickBoxes makes the check boxes of the tasks, to be pressed. They are drawn
// with the text.
func (k *MarkdownInk) tickBoxes(value *ui.Signal[string]) {
	tasks := func() []fieldTick {
		k.read(value.Get(), k.opts.Chips())
		if k.plan == nil {
			return nil
		}
		return k.plan.tasks(0, len(k.plan.starts))
	}
	el := new(ui.Element)
	*el = tickLayer("ticks").Placer(inkFront{k, el}).Children(func() {
		k.ticks.show(tasks, k.opts.Off, func(line int) {
			pre, ok := k.plan.prefixOf(line)
			if !ok || pre.tick < 0 {
				return
			}
			letter := "x"
			if k.text[pre.tick] != ' ' {
				letter = " "
			}
			start, end := k.box.TextSelection()
			at := k.runeAt(pre.tick)
			k.box.ReplaceText(at, at+1, letter).SetTextSelection(start, end)
		})
	})
	// They follow the text as it is laid out and scrolled.
	moved := k.box.TrackLines()
	ui.Effect(func() {
		moved.Get()
		el.Relayout()
	})
}
