package answerview

import (
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	tableCellSize   = 12.5
	tableHeaderSize = 11.5
	// tableTextMax is the widest a column of words grows before its
	// cells wrap.
	tableTextMax = 240
	// tableTextScrollMax is how wide a column of words is in a table
	// too wide for its card, which scrolls sideways: narrow enough that
	// a phone shows more than one column at a time.
	tableTextScrollMax = 172
	// tableTextMin is the narrowest a column of words gets.
	tableTextMin = 84
	// tableCellLines is how many lines a wrapping cell shows.
	tableCellLines = 3
)

// tableLayout is how a table spends its card's width: each column's
// share, and whether the table is wider than the card and scrolls.
type tableLayout struct {
	widths  []float32
	numeric []bool
	scroll  bool
}

// tableCellNumeric reports whether a cell reads as a figure: 1,234,
// -3.5%, $12, 120 ms, +4.
func tableCellNumeric(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	text = strings.TrimLeft(text, "+-−~≈<>$¥€£")
	end := len(text)
	for end > 0 {
		ch := text[end-1]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '%' || ch == ' ' {
			end--
			continue
		}
		break
	}
	if len(text)-end > 5 {
		return false
	}
	num := strings.ReplaceAll(text[:end], ",", "")
	if num == "" {
		return false
	}
	_, err := strconv.ParseFloat(num, 64)
	return err == nil
}

// tableNumericColumn reports whether most filled cells of a column
// are figures; those align at the end and never wrap.
func tableNumericColumn(rows [][]string, col int) bool {
	filled, numeric := 0, 0
	for _, row := range rows {
		if col >= len(row) || strings.TrimSpace(row[col]) == "" {
			continue
		}
		filled++
		if tableCellNumeric(row[col]) {
			numeric++
		}
	}
	return filled > 0 && numeric*4 >= filled*3
}

// longestWord is the width of the widest word of text.
func longestWord(text string, size float32) float32 {
	w := float32(0)
	for _, word := range strings.Fields(text) {
		w = max(w, textWidth(word, size))
	}
	return w
}

// planTable lays the columns out in width: each as wide as its
// content where they all fit, columns of words wrapping where they do not,
// and the whole table scrolling sideways when even that is too wide. scale
// is the text's size against the default.
func planTable(cols []genui.UITableColumn, rows [][]string, width, padX, scale float32, sortable bool) tableLayout {
	n := len(cols)
	lay := tableLayout{widths: make([]float32, n), numeric: make([]bool, n)}
	natural := make([]float32, n)
	least := make([]float32, n)
	if scale <= 0 {
		scale = 1
	}
	headSize, cellSize := tableHeaderSize*scale, tableCellSize*scale
	textMax, textMin := tableTextMax*scale, tableTextMin*scale
	// Estimates run a little short of the drawn text; the slack keeps a
	// figure from being cut by its own column.
	const slack = 1.08
	pad := 2*padX + 2
	sortRoom := float32(0)
	if sortable {
		sortRoom = 14 * scale
	}
	for j, col := range cols {
		lay.numeric[j] = tableNumericColumn(rows, j)
		head := textWidth(col.Label, headSize)*slack + sortRoom
		headWord := longestWord(col.Label, headSize)*slack + sortRoom
		cell, word := float32(0), float32(0)
		for _, row := range rows {
			if j < len(row) {
				cell = max(cell, textWidth(row[j], cellSize)*slack)
				word = max(word, longestWord(row[j], cellSize)*slack)
			}
		}
		if lay.numeric[j] {
			natural[j] = max(cell, headWord) + pad
			least[j] = natural[j]
			continue
		}
		natural[j] = min(max(cell, head), textMax) + pad
		least[j] = min(natural[j], max(textMin, min(max(word, headWord), textMax)+pad))
	}
	sumNatural, sumLeast := float32(0), float32(0)
	for j := range cols {
		sumNatural += natural[j]
		sumLeast += least[j]
	}
	switch {
	case sumNatural <= width:
		// Room to spare goes to every column alike.
		for j := range cols {
			lay.widths[j] = natural[j] * width / sumNatural
		}
	case sumLeast <= width:
		// Columns of words give up width, in proportion to what they
		// can, until the table fits.
		over, give := sumNatural-width, sumNatural-sumLeast
		for j := range cols {
			lay.widths[j] = natural[j] - (natural[j]-least[j])*over/give
		}
	default:
		lay.scroll = true
		for j := range cols {
			w := natural[j]
			if !lay.numeric[j] {
				w = max(least[j], min(w, tableTextScrollMax*scale+pad))
			}
			lay.widths[j] = w
		}
		// The pinned first column leaves most of the card to the
		// columns scrolling past it.
		if limit := max(textMin, width*0.4); !lay.numeric[0] && lay.widths[0] > limit {
			lay.widths[0] = limit
		}
	}
	return lay
}

// table is a Table as it is drawn.
type table struct {
	part
	blk  genui.UIBlock
	plan func() tableLayout
	sort *ui.Signal[tableSort]
	// shown is how many rows the card shows.
	shown int
	// scrolls tells that the table is wider than the card: its first column
	// stays while the others scroll past it.
	scrolls bool
}

func (d part) table(blk genui.UIBlock) {
	if len(blk.Columns) == 0 {
		return
	}
	// The plan reads every row, so showing them all later keeps the
	// columns where they were.
	plan := live.Memo(func() tableLayout {
		return planTable(blk.Columns, blk.Rows, max(1, d.Width()-1), d.cellPad(), d.fs(1), blk.Sortable)
	})
	shown := d.visibleRows(len(blk.Rows))
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		d.blockTitle(blk.Title)
		ui.DynamicOn(func() bool { return plan().scroll }, func(scrolls bool) {
			table{part: d, blk: blk, plan: plan, sort: kept(&d.State.sorts, d.name, tableSort{}), shown: shown, scrolls: scrolls}.frame()
		})
		if shown < len(blk.Rows) {
			d.showAll(d.Tx.AgentCardShowAllRowsFmt(len(blk.Rows)))
		}
	})
}

// cellPad is the room on each side of a cell.
func (v View) cellPad() float32 {
	if v.compact() {
		return 8
	}
	return 10
}

func (t table) frame() {
	frame := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.BorderWidth(0.5), s.BorderColor(t.Tones.CardBorder), s.Radius(8), s.Overflow(s.Clip))
	if !t.scrolls {
		frame.Children(func() { t.grid().Style(s.Width(s.Fill), s.MinWidth(0)) })
		return
	}
	pos := &ui.ScrollState{}
	hidden := func() float32 { return pos.MaxX() - pos.X() }
	frame.Children(func() {
		ui.ScrollView().TrackScroll(pos).Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			t.grid().Style(s.NoShrink(true), s.Width(func() float32 {
				w := float32(0)
				for _, col := range t.plan().widths {
					w += col
				}
				return w
			}))
		})
	})
	// Columns hidden past the edge fade it out, which tells the table
	// scrolls even where a column ends right at the edge.
	frame.DrawOver(func(p *ui.Painter, r ui.Rect) {
		const w = 28
		if hidden := hidden(); hidden > 1 {
			p.FillGradient(ui.Rect{X: r.X + r.W - w, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
				From: t.Surface.Alpha(0), To: t.Surface.Alpha(0.92 * min(1, hidden/w)), Angle: 90,
			}, 0)
		}
	})
	ui.Watch(hidden, func(_, _ float32) { frame.Repaint() })
}

func (t table) grid() ui.Element {
	return ui.Box().Style(s.Columns(func() s.TrackList {
		tracks := make([]s.Track, len(t.blk.Columns))
		for j, w := range t.plan().widths {
			if t.scrolls {
				tracks[j] = s.Fixed(w)
			} else {
				tracks[j] = s.Fr(w)
			}
		}
		return s.Tracks(tracks...)
	})).Children(func() {
		numeric := ui.Untrack(t.plan).numeric
		for j := range t.blk.Columns {
			t.head(j, t.align(j, numeric[j]))
		}
		ui.DynamicOn(t.sort.Get, func(by tableSort) {
			for r, row := range sortTableRows(t.blk, by)[:t.shown] {
				for j := range t.blk.Columns {
					val := ""
					if j < len(row) {
						val = row[j]
					}
					t.cell(r, j, val, numeric[j])
				}
			}
		})
	})
}

func (t table) align(j int, numeric bool) s.Alignment {
	switch strings.TrimSpace(t.blk.Columns[j].Align) {
	case "":
		if numeric {
			return s.End
		}
	case "end":
		return s.End
	case "center":
		return s.Center
	}
	return s.Start
}

// place is the look of a cell of column j on fill, last in the last row. The
// first column stays put while a wide table scrolls under it, on an opaque copy
// of its row's color.
func (t table) place(j int, fill s.Color, last bool) s.Attr {
	padY, line, side := float32(7), float32(0.5), float32(0)
	if t.Touch {
		padY = 9
	}
	if last {
		line = 0
	}
	stays := s.Of()
	if t.scrolls && j == 0 {
		stays, side, fill = s.Of(s.Position(s.Sticky), s.Left(0), s.ZIndex(1)), 0.5, fill.Over(t.Surface)
	}
	return s.Of(s.MinWidth(0), s.PaddingY(padY), s.PaddingX(t.cellPad), s.Background(fill), s.BorderWidth(0, side, line, 0), s.BorderColor(t.Tones.CardBorder), stays)
}

func (t table) head(j int, align s.Alignment) {
	name := t.blk.Columns[j].Label
	label := func() string {
		if by := t.sort.Get(); t.blk.Sortable && by.col == j && by.dir > 0 {
			return name + [...]string{"", " ↑", " ↓"}[by.dir]
		}
		return name
	}
	var cell ui.Element
	if t.blk.Sortable {
		cell = ui.ButtonBase().Label(label).OnClick(func() {
			t.sort.Update(func(by tableSort) tableSort { return by.next(j) })
			kit.PlayTouchHapticSelection()
		})
	} else {
		cell = ui.Column()
	}
	cell.Style(t.place(j, t.P.Text.Alpha(0.045), t.shown == 0))
	if t.blk.Sortable {
		cell.Style(s.Pressed(s.Background(t.P.Text.Alpha(0.09).Over(t.Surface))))
	}
	cell.Children(func() {
		ui.Text(label).Style(s.FontSize(t.fs(tableHeaderSize)), s.FontWeight(kit.WeightStrong), s.TextColor(t.Tones.Secondary),
			s.Width(s.Fill), s.TextAlign(align), s.MaxLines(2))
	})
}

func (t table) cell(r, j int, val string, numeric bool) {
	fill := s.Transparent
	if r%2 == 1 {
		fill = t.P.Text.Alpha(0.022)
	}
	size := t.fs(tableCellSize)
	ui.Column().Style(t.place(j, fill, r == t.shown-1)).Children(func() {
		el := ui.Text(val).Style(s.FontSize(size), s.FontFeatures("tnum"), s.TextColor(t.P.Text), s.Width(s.Fill), s.TextAlign(t.align(j, numeric)))
		if numeric {
			el.Style(s.SingleLine(true))
			t.noteCut(el, "The table value", val, size, kit.WeightRegular)
		} else {
			el.Style(s.MaxLines(tableCellLines))
		}
	})
}

func sortTableRows(blk genui.UIBlock, sortSt tableSort) [][]string {
	rows := make([][]string, len(blk.Rows))
	copy(rows, blk.Rows)
	if !blk.Sortable || sortSt.dir == 0 || sortSt.col < 0 || sortSt.col >= len(blk.Columns) {
		return rows
	}
	colIdx, desc := sortSt.col, sortSt.dir == 2
	cellAt := func(row []string) string {
		if colIdx < len(row) {
			return strings.TrimSpace(row[colIdx])
		}
		return ""
	}
	sort.SliceStable(rows, func(i, j int) bool {
		va, vb := cellAt(rows[i]), cellAt(rows[j])
		if desc {
			va, vb = vb, va
		}
		na, oka := parseSortableNumber(va)
		nb, okb := parseSortableNumber(vb)
		if oka && okb {
			return na < nb
		}
		return strings.ToLower(va) < strings.ToLower(vb)
	})
	return rows
}

// parseSortableNumber reads the figure of a cell for sorting, without its
// currency, percent sign, unit, or grouping.
func parseSortableNumber(text string) (float64, bool) {
	cleaned := strings.TrimSpace(text)
	for _, prefix := range []string{"$", "¥", "€", "£", "+"} {
		cleaned = strings.TrimPrefix(cleaned, prefix)
	}
	cleaned = strings.TrimRight(cleaned, "% abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	cleaned = strings.ReplaceAll(cleaned, ",", "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(cleaned, 64)
	return v, err == nil
}
