package shell

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/ui/textmarks"
)

// trayItem is a row that the pointer and the arrow keys choose.
type trayItem struct {
	key    string
	label  func() string
	height float32
	// off says that nothing can be done with it now: never when nil.
	off func() bool
	// ends says that a line stands below it, as it is the last of its group.
	ends bool
	do   func()
	// draw makes its content. An item without it draws itself, and has no mark.
	draw func(row trayRow)
}

func (it trayItem) isOff() bool { return it.off != nil && it.off() }

// trayRow is a row as its content sees it.
type trayRow struct {
	el   ui.Element
	p    kit.Palette
	mark trayMark
	// chosen is how much of the mark is on it, from 0 to 1, and ink and faint are
	// the colors of its text, which follow that.
	chosen     func() float32
	ink, faint func() s.Color
}

// trayMark is the color of the mark, and of text on it.
type trayMark struct{ bg, fg, muted s.Color }

// trayRows are rows with one mark, which goes from row to row with the pointer
// and the arrow keys.
type trayRows struct {
	p     kit.Palette
	mark  trayMark
	items []trayItem
	// over hears which item the pointer came to, and "" as it left one.
	over func(key string)

	els        []ui.Element
	pressed    []*ui.Animated
	at, shown  *ui.Animated // the item that the mark is on, and how much it shows
	repaint    func()
	glide, dim ui.Animation
}

// newTrayRows makes the rows of col. marked is the item with the mark, -1 for
// none.
func newTrayRows(col ui.Element, p kit.Palette, items []trayItem, marked func() int, over func(key string)) *trayRows {
	r := &trayRows{
		p: p, mark: trayMarkColors(kit.IsDark(), p), items: items, over: over,
		els: make([]ui.Element, len(items)), pressed: make([]*ui.Animated, len(items)),
		glide: ui.Animation{Duration: 90 * time.Millisecond, Ease: kit.MotionEaseOut},
		dim:   ui.Animation{Duration: 85 * time.Millisecond, Ease: kit.MotionEaseOut},
	}
	switch kit.MotionContextMode() {
	case kit.MotionNatural:
		r.glide = ui.Animation{Spring: ui.SpringOptions{Duration: 135 * time.Millisecond}}
	case kit.MotionOverdrive:
		r.glide = ui.Animation{Spring: ui.SpringOptions{Duration: 115 * time.Millisecond, Bounce: 0.12}}
	}
	r.at, r.shown = ui.NewAnimated(0, r.glide), ui.NewAnimated(0, r.dim)
	still, last := kit.MotionContextDisabled(), -1
	ui.Watch(live.Of(marked), func(now, _ int) {
		switch {
		case now < 0:
		case !still && traySameGroup(items, last, now):
			r.at.Set(float32(now))
		default:
			r.at.Jump(float32(now))
		}
		if shown := kit.MapBoolFloat(now < 0, 0, 1); still {
			r.shown.Jump(shown)
		} else {
			r.shown.Set(shown)
		}
		last = now
	})
	col.Draw(r.drawMark)
	r.repaint = func() { col.Repaint() }
	ui.Watch(func() [2]float32 { return [2]float32{r.at.Get(), r.shown.Get()} }, func(_, _ [2]float32) { col.Repaint() })
	return r
}

// row shows item i, and the line below it.
func (r *trayRows) row(i int) {
	it := r.items[i]
	el := ui.ButtonBase().Key(it.key).Label(live.Of(it.label)).Disabled(live.Of(it.isOff)).
		Style(s.Height(it.height), s.Width(s.Fill), s.NoShrink(true), s.Radius(trayRowRadius), s.Padding(0, 9), s.Justify(s.Start)).
		OnHover(func(in bool) {
			switch {
			case !in:
				r.over("")
			case !it.isOff():
				r.over(it.key)
			}
		}).
		OnClick(it.do)
	r.els[i], r.pressed[i] = el, r.press(el)
	chosen := func() float32 {
		away := float32(math.Abs(float64(r.at.Get() - float32(i))))
		return max(0, min(1, (0.65-away)/0.40)) * r.shown.Get()
	}
	el.Children(func() {
		it.draw(trayRow{
			el: el, p: r.p, mark: r.mark, chosen: chosen,
			ink:   func() s.Color { return r.p.Text.Mix(r.mark.fg, chosen()) },
			faint: func() s.Color { return r.p.Muted.Mix(r.mark.muted, chosen()) },
		})
	})
	if it.ends {
		trayDivider(r.p)
	}
}

// press has a row shrink a little while it is pressed, and tells how much of it.
func (r *trayRows) press(el ui.Element) *ui.Animated {
	mode, still := kit.MotionContextMode(), kit.MotionContextDisabled()
	down := ui.NewAnimated(0, kit.MotionPressReleaseAnim(mode))
	el.OnPress(func(on bool) {
		switch {
		case still:
			down.Jump(kit.BoolToFloat(on))
		case on:
			down.Animate(1, kit.MotionPressDownAnim(mode))
		default:
			down.Animate(0, kit.MotionPressReleaseAnim(mode))
		}
	})
	el.Style(s.Scale(func() float32 { return 1 - trayPressDepth*down.Get() }))
	ui.Watch(down.Get, func(_, _ float32) { r.repaint() })
	return down
}

// drawMark draws the mark under the row it is on, or between two on its way.
func (r *trayRows) drawMark(pt *ui.Painter, _ ui.Rect) {
	shown, at := r.shown.Peek(), max(0, min(r.at.Peek(), float32(len(r.items)-1)))
	if shown <= 0.005 {
		return
	}
	i := int(at)
	j, part := min(i+1, len(r.items)-1), at-float32(i)
	if part == 0 {
		j = i
	}
	if !r.els[i].Valid() || !r.els[j].Valid() {
		return
	}
	a, b := r.els[i].LayoutBounds(), r.els[j].LayoutBounds()
	between := func(a, b float32) float32 { return a + (b-a)*part }
	box := ui.Rect{X: between(a.X, b.X), Y: between(a.Y, b.Y), W: between(a.W, b.W), H: between(a.H, b.H)}
	down := between(r.pressed[i].Peek(), r.pressed[j].Peek())
	dx, dy := box.W*trayPressDepth*down/2, box.H*trayPressDepth*down/2
	shade := s.Hex("#000000")
	if kit.IsDark() {
		shade = s.Hex("#ffffff")
	}
	pt.Fill(ui.Rect{X: box.X + dx, Y: box.Y + dy, W: box.W - 2*dx, H: box.H - 2*dy}, r.mark.bg.Mix(shade, 0.08*down).Alpha(shown), trayRowRadius)
}

// trayPressDepth is how much smaller a row gets while it is pressed.
const trayPressDepth = 0.014

// traySameGroup says whether the mark can glide from one item to another: no
// line lies between them, and they are near.
func traySameGroup(items []trayItem, a, b int) bool {
	if a > b {
		a, b = b, a
	}
	if a < 0 || b >= len(items) || b-a > 2 {
		return false
	}
	for _, it := range items[a:b] {
		if it.ends {
			return false
		}
	}
	return true
}

// trayNext is the item that an arrow key goes to from item at, past those with
// which nothing can be done.
func trayNext(items []trayItem, at, step int) int {
	n := len(items)
	if at < 0 || at >= n {
		at = 0
	}
	for i := 1; i <= n; i++ {
		if next := ((at+step*i)%n + n) % n; !items[next].isOff() {
			return next
		}
	}
	return at
}

// trayFirst is the first item with which something can be done.
func trayFirst(items []trayItem) int { return trayNext(items, len(items)-1, 1) }

// trayWords is a row of a label, and of a shortcut at its end.
func trayWords(row trayRow, label func() string, shortcut string, ink func() s.Color) {
	row.el.Style(s.Gap(8))
	ui.Text(live.Of(label)).Style(s.FontSize(kit.FontBody), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(ink))
	if shortcut != "" {
		ui.Text(shortcut).Style(s.FontSize(kit.FontLabel), s.SingleLine(true), s.NoShrink(true), s.TextColor(row.faint))
	}
}

// trayDivider is the line between two groups. It lets a translucent window
// through.
func trayDivider(p kit.Palette) {
	dark, contrast, vibrant := kit.IsDark(), kit.HighContrast(), ui.Current().Vibrancy()
	ui.Box().Style(s.Height(1), s.NoShrink(true), s.Margin(4, 9), s.Background(func() s.Color {
		switch {
		case contrast:
			return p.BorderStrong
		case !vibrant.Get():
			return p.Border
		case dark:
			return s.RGBA(255, 255, 255, 0.11)
		}
		return p.Text.Alpha(0.085)
	}))
}

// trayMarkColors are the colors of the selection, made so that text on it is
// easy to read.
func trayMarkColors(dark bool, p kit.Palette) trayMark {
	white, ink := s.Hex("#ffffff"), s.Hex("#0d1117")
	m := trayMark{bg: p.Selection, fg: p.SelectionForeground}
	switch {
	case dark:
		m.fg = white
		if textmarks.ContrastRatio(white, m.bg) < 4.6 {
			m.bg = m.bg.Mix(s.Hex("#000000"), 0.24)
		}
	case textmarks.ContrastRatio(m.fg, m.bg) < 3.2:
		m.fg = ink
		if textmarks.ContrastRatio(white, m.bg) >= textmarks.ContrastRatio(ink, m.bg) {
			m.fg = white
		}
	}
	m.muted = m.fg.Alpha(0.78)
	return m
}
