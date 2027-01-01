package explorer

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	csvNumberW = 38 // of the column that numbers the rows
	csvLeastW  = 52 // of a column of the file
	csvMargin  = 8
)

// csvRow is a row of the table: which of the file's it is, and where it stands.
type csvRow struct{ row, at int }

// sorted are the rows of the file as the reader ordered them. Panes share what
// was read of the file, so the rows of that stay.
func (data *csvPreviewData) sorted(by ui.SortOrder) []csvRow {
	rows := data.Rows[data.headerOffset():]
	order := make([]csvRow, len(rows))
	for i := range order {
		order[i].row = i
	}
	column, _ := strings.CutPrefix(by.Column, "c")
	if col, err := strconv.Atoi(column); err == nil && col >= 0 && col < len(data.Columns) {
		slices.SortStableFunc(order, func(a, b csvRow) int {
			if by.Descending {
				a, b = b, a
			}
			return csvCompare(data.cell(a.row, col), data.cell(b.row, col))
		})
	}
	for i := range order {
		order[i].at = i
	}
	return order
}

// cell is what the file says at column col of a row below its header.
func (data *csvPreviewData) cell(row, col int) string {
	if r := data.Rows[row+data.headerOffset()]; col < len(r) {
		return r[col]
	}
	return ""
}

// csvCompare orders numbers by their size and before words.
func csvCompare(a, b string) int {
	na, nb := csvCellNumber(a), csvCellNumber(b)
	switch {
	case na != nil && nb != nil:
		switch {
		case *na < *nb:
			return -1
		case *na > *nb:
			return 1
		}
		return 0
	case na != nil:
		return -1
	case nb != nil:
		return 1
	}
	return strings.Compare(strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b)))
}

// table shows a file of rows and columns.
func (d *preview) table() {
	p, tx, rv := d.p, d.tx, &d.fp.richView
	live.View(func() {
		data := live.Which(func() *csvPreviewData { return rv.csvData })
		if data == nil || len(data.Rows) == 0 || len(data.Columns) == 0 {
			kit.RenderFilePreviewEmptyCard(p, kit.FileTableIcon, tx.FilePreviewCSVEmpty(), "", func() {
				live.Show(func() bool { return d.ex.host.CanOpenInLocalHostShell(d.fp.serverID) }, func() {
					kit.RenderPreviewShellButton(p, "fp-open-csv-"+d.id, kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), d.openOutside)
				})
			})
			return
		}
		natural := float32(0)
		for _, col := range data.Columns {
			natural += col.Width
		}
		// The columns shrink with the pane, once it is as wide as it goes.
		room := ui.NewSignal(d.paneW())
		ui.Watch(func() float32 { return pick(kit.WorkspaceResizeMoving(), -1, d.paneW()) }, func(w, _ float32) {
			if w >= 0 {
				room.Set(w)
			}
		})
		ui.InPlaceOn(func() float32 {
			if left := room.Get() - 2*csvMargin - csvNumberW; left > 0 && left < natural {
				return left / natural
			}
			return 1
		}, func(scale float32) { d.csvTable(data, scale) })
	})
}

func (d *preview) csvTable(data *csvPreviewData, scale float32) {
	p, tx, rv, copy := d.p, d.tx, &d.fp.richView, ui.Current().WriteClipboard
	columns := []ui.TableColumn{{ID: "row", Width: csvNumberW, Fixed: true, RowHeader: true, Align: s.End}}
	for i, col := range data.Columns {
		columns = append(columns, ui.TableColumn{
			ID: "c" + strconv.Itoa(i), Title: kit.FirstNonEmptyString(col.Title, tx.FilePreviewCSVColumnName(strconv.Itoa(i+1))),
			Width: max(csvLeastW, col.Width*scale), MinWidth: csvLeastW, Align: pick(col.Numeric, s.End, s.Start), Sortable: true,
		})
	}
	order := live.Field(func() *ui.SortOrder { return &rv.csvSort })
	chosen, cells := ui.NewSet[int](), ui.NewSignal(ui.ColumnRange{})
	ui.Watch(order.Get, func(now, was ui.SortOrder) {
		if now != was {
			chosen.Clear()
		}
	})
	rows := ui.NewMemoFunc(func() []csvRow { return data.sorted(order.Get()) }, slices.Equal[[]csvRow])
	ui.Column().Key("fp-csv-wrap-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(0, csvMargin)).Children(func() {
		table := ui.Table(rows.Get, func(r csvRow) int { return r.row }, columns, func(r csvRow, col int) {
			if col == 0 {
				line(strconv.Itoa(r.at+1+data.headerOffset()), 0, d.code(kit.FontCaption), s.TextColor(p.Tertiary), s.FontFeatures("tnum"))
				return
			}
			text := line(data.cell(r.row, col-1), 0, d.code(kit.FontLabel), s.TextColor(p.Text))
			if data.Columns[col-1].Numeric {
				text.Style(s.FontFeatures("tnum"))
			}
		}).Sort(order).SelectMany(chosen).CellSelect(cells).CellsStyle(ui.CellsStyle{
			Cell: p.Accent.Alpha(0.18), CellText: p.Text, Row: p.Accent.Alpha(0.08), Stripe: p.SurfaceSubtle.Alpha(pick[float32](d.t.Dark, 0.28, 0.45)),
		}).CellMenu(func(menu *ui.Menu, r csvRow, col int) {
			if col > 0 {
				menu.Item(tx.FilePreviewCopyCell()).OnClick(func() { copy(data.cell(r.row, col-1)) })
			}
			menu.Item(tx.FilePreviewCopyRow()).OnClick(func() { copy(strings.Join(data.Rows[r.row+data.headerOffset()], "\t")) })
		}).RowLabel(func(r csvRow) string {
			for _, value := range data.Rows[r.row+data.headerOffset()] {
				if value = strings.TrimSpace(value); value != "" {
					return value
				}
			}
			return ""
		}).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
		table.Rows.TrackScroll(rv.csvScroll)
	})
}
