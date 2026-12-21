package chat

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
)

const (
	nativeTableCellSize   = 12.5
	nativeTableHeaderSize = 11.5
	// nativeTableTextMax is the widest a column of words grows before its
	// cells wrap.
	nativeTableTextMax = 240
	// nativeTableTextScrollMax is how wide a column of words is in a table
	// too wide for its card, which scrolls sideways: narrow enough that
	// a phone shows more than one column at a time.
	nativeTableTextScrollMax = 172
	// nativeTableTextMin is the narrowest a column of words gets.
	nativeTableTextMin = 84
	// nativeTableCellLines is how many lines a wrapping cell shows.
	nativeTableCellLines = 3
)

// nativeTableLayout is how a table spends its card's width: each column's
// share, and whether the table is wider than the card and scrolls.
type nativeTableLayout struct {
	widths  []float32
	numeric []bool
	scroll  bool
}

// nativeTableCellNumeric reports whether a cell reads as a figure: 1,234,
// -3.5%, $12, 120 ms, +4.
func nativeTableCellNumeric(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	s = strings.TrimLeft(s, "+-−~≈<>$¥€£")
	end := len(s)
	for end > 0 {
		ch := s[end-1]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '%' || ch == ' ' {
			end--
			continue
		}
		break
	}
	if len(s)-end > 5 {
		return false
	}
	num := strings.ReplaceAll(s[:end], ",", "")
	if num == "" {
		return false
	}
	_, err := strconv.ParseFloat(num, 64)
	return err == nil
}

// nativeTableNumericColumn reports whether most filled cells of a column
// are figures; those align at the end and never wrap.
func nativeTableNumericColumn(rows [][]string, col int) bool {
	filled, numeric := 0, 0
	for _, row := range rows {
		if col >= len(row) || strings.TrimSpace(row[col]) == "" {
			continue
		}
		filled++
		if nativeTableCellNumeric(row[col]) {
			numeric++
		}
	}
	return filled > 0 && numeric*4 >= filled*3
}

// nativeLongestWord is the width of the widest word of s.
func nativeLongestWord(s string, size float32) float32 {
	w := float32(0)
	for _, word := range strings.Fields(s) {
		w = max(w, nativeTextWidth(word, size))
	}
	return w
}

// planNativeTable lays the columns out in width: each as wide as its
// content where they all fit, columns of words wrapping where they do not,
// and the whole table scrolling sideways when even that is too wide. scale
// is the text's size against the default.
func planNativeTable(cols []genui.UITableColumn, rows [][]string, width, padX, scale float32, sortable bool) nativeTableLayout {
	n := len(cols)
	lay := nativeTableLayout{widths: make([]float32, n), numeric: make([]bool, n)}
	natural := make([]float32, n)
	least := make([]float32, n)
	if scale <= 0 {
		scale = 1
	}
	headSize, cellSize := nativeTableHeaderSize*scale, nativeTableCellSize*scale
	textMax, textMin := nativeTableTextMax*scale, nativeTableTextMin*scale
	// Estimates run a little short of the drawn text; the slack keeps a
	// figure from being cut by its own column.
	const slack = 1.08
	pad := 2*padX + 2
	sortRoom := float32(0)
	if sortable {
		sortRoom = 14 * scale
	}
	for j, col := range cols {
		lay.numeric[j] = nativeTableNumericColumn(rows, j)
		head := nativeTextWidth(col.Label, headSize)*slack + sortRoom
		headWord := nativeLongestWord(col.Label, headSize)*slack + sortRoom
		cell, word := float32(0), float32(0)
		for _, row := range rows {
			if j < len(row) {
				cell = max(cell, nativeTextWidth(row[j], cellSize)*slack)
				word = max(word, nativeLongestWord(row[j], cellSize)*slack)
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
				w = max(least[j], min(w, nativeTableTextScrollMax*scale+pad))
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

func (a *Controller) renderNativeTableBlock(c *ui.Context, ctx nativeRenderCtx, keys nativeBlockKeys, blk genui.UIBlock) {
	if len(blk.Columns) == 0 {
		return
	}
	sortSt := ctx.State.tableSort(keys.State)
	rows := sortNativeTableRows(blk, sortSt)
	shown := nativeVisibleRows(ctx, len(rows))
	padX, padY := float32(10), float32(7)
	if ctx.compact() {
		padX = 8
	}
	if ctx.Touch {
		padY = 9
	}
	// The plan reads every row, so showing them all later keeps the
	// columns where they were.
	lay := planNativeTable(blk.Columns, blk.Rows, max(1, ctx.Width-1), padX, ctx.fs(1), blk.Sortable)
	tracks := make([]ui.Track, len(lay.widths))
	for j, w := range lay.widths {
		if lay.scroll {
			tracks[j] = ui.Fixed(w)
		} else {
			tracks[j] = ui.Fr(w)
		}
	}
	headerBg := ctx.P.Text.Alpha(0.045)
	zebra := ctx.P.Text.Alpha(0.022)
	align := func(j int) ui.Align {
		if a := strings.TrimSpace(blk.Columns[j].Align); a != "" {
			return tableAlign(a)
		}
		if lay.numeric[j] {
			return ui.End
		}
		return ui.Start
	}
	// cell places one cell; the first column stays put while a wide table
	// scrolls under it, on an opaque copy of its row's color.
	cell := func(el ui.Element, j int, bg ui.Color, last bool) ui.Element {
		el = el.MinWidth(0).Padding(padY, padX).Background(bg)
		if !last {
			el = el.BorderWidth(0, 0, 0.5, 0).BorderColor(ctx.Tones.CardBorder)
		}
		if lay.scroll && j == 0 {
			bottom := float32(0.5)
			if last {
				bottom = 0
			}
			el = el.Sticky().Left(0).Background(bg.Over(ctx.Surface)).
				BorderWidth(0, 0.5, bottom, 0).BorderColor(ctx.Tones.CardBorder)
		}
		return el
	}
	grid := func() {
		ui.Grid(c.Key(keys.el("-grid"))).FillWidth().MinWidth(0).ColumnTracks(tracks...).Children(func() {
			for j, col := range blk.Columns {
				label := col.Label
				if blk.Sortable && sortSt.col == j {
					switch sortSt.dir {
					case 1:
						label += " ↑"
					case 2:
						label += " ↓"
					}
				}
				key := fmt.Sprintf("%s-h-%d", keys.Elem, j)
				var head ui.Element
				if blk.Sortable {
					btn := ui.ButtonBase(c.Key(key)).Label(label)
					head = cell(btn, j, headerBg, shown == 0)
					if btn.Pressed() {
						head.Background(ctx.P.Text.Alpha(0.09).Over(ctx.Surface))
					}
					j := j
					btn.OnClick(func() {
						ctx.State.cycleTableSort(keys.State, j)
						a.Host.TouchHapticSelection(c)
						a.Host.InvalidateAllWindows()
					})
				} else {
					head = cell(ui.Column(c.Key(key)), j, headerBg, shown == 0)
				}
				head.Children(func() {
					ui.Text(c, label).FontSize(ctx.fs(nativeTableHeaderSize)).FontWeight(600).TextColor(ctx.Tones.Secondary).
						FillWidth().TextAlign(align(j)).MaxLines(2).Ellipsis("…")
				})
			}
			for r, row := range rows[:shown] {
				bg := ui.Color{}
				if r%2 == 1 {
					bg = zebra
				}
				for j := range blk.Columns {
					val := ""
					if j < len(row) {
						val = row[j]
					}
					cell(ui.Column(c.Key(fmt.Sprintf("%s-c-%d-%d", keys.Elem, r, j))), j, bg, r == shown-1).Children(func() {
						txt := ui.Text(c, val).FontSize(ctx.fs(nativeTableCellSize)).FontFeatures("tnum").TextColor(ctx.P.Text).
							FillWidth().TextAlign(align(j))
						if lay.numeric[j] {
							txt.SingleLine().Ellipsis("…")
						} else {
							txt.MaxLines(nativeTableCellLines).Ellipsis("…")
						}
					})
				}
			}
		})
	}
	ui.Column(c.Key(keys.el("-table"))).FillWidth().MinWidth(0).Gap(8).Children(func() {
		renderNativeBlockTitle(c, ctx, blk.Title)
		frame := ui.Column(c.Key(keys.el("-tbl"))).FillWidth().MinWidth(0).
			Border(0.5, ctx.Tones.CardBorder).Radius(8).Clip()
		frame.Children(func() {
			if !lay.scroll {
				grid()
				return
			}
			scr := ui.ScrollHorizontal(c.Key(keys.el("-tbl-scroll"))).FillWidth().MinWidth(0)
			pos := ui.Local(scr, "pos", func() ui.ScrollState { return ui.ScrollState{} })
			scr.TrackScroll(pos).Children(grid)
			// Columns hidden past the edge fade it out, which tells the
			// table scrolls even where a column ends right at the edge.
			fade := ctx.Surface
			frame.DrawOver(func(p *ui.Painter, r ui.Rect) {
				hidden := pos.MaxX - pos.X
				if hidden <= 1 {
					return
				}
				const w = 28
				p.FillGradient(ui.Rect{X: r.X + r.W - w, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
					From: fade.Alpha(0), To: fade.Alpha(0.92 * min(1, hidden/w)), Angle: 90,
				}, 0)
			})
		})
		if shown < len(rows) {
			a.renderNativeShowAll(c, ctx, keys.el("-all"), ctx.Tx.AgentCardShowAllRowsFmt(len(rows)))
		}
	})
}

func sortNativeTableRows(blk genui.UIBlock, sortSt agentTableSortState) [][]string {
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

func tableAlign(align string) ui.Align {
	switch align {
	case "end":
		return ui.End
	case "center":
		return ui.Center
	default:
		return ui.Start
	}
}

// parseSortableNumber reads the figure of a cell for sorting, without its
// currency, percent sign, unit, or grouping.
func parseSortableNumber(s string) (float64, bool) {
	cleaned := strings.TrimSpace(s)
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
