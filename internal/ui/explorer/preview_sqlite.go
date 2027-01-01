package explorer

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type (
	sqlitePreviewData = previewfmt.SQLiteData
	sqliteUIState     = previewfmt.SQLiteUIState
)

func loadSQLitePreview(ctx context.Context, path string) *sqlitePreviewData {
	return previewfmt.LoadSQLite(ctx, path)
}

// sqlite shows the tables of a database, and of the one picked how it is made
// and its first rows.
func (d *preview) sqlite() {
	p, tx, rv := d.p, d.tx, &d.fp.richView
	live.View(func() {
		data, state := live.Which(func() *sqlitePreviewData { return rv.sqliteData }), &rv.sqliteUI
		switch {
		case data != nil && data.Err != "":
			ui.Text(pathfmt.ShortenHomeInText(data.Err)).Key("sqlite-error-"+d.id).Selectable().Style(s.Width(s.Fill), s.Padding(12), s.FontSize(kit.FontLabel), s.TextColor(p.Danger),
				s.Background(p.Danger.Alpha(0.08)), s.BorderWidth(0.5), s.BorderColor(p.Danger.Alpha(0.3)))
			return
		case data == nil || len(data.Tables) == 0:
			kit.RenderFilePreviewEmptyCard(p, kit.FileTableIcon, tx.FilePreviewSQLiteEmpty(), "", nil)
			return
		}
		selected := func() int { return pick(state.Selected >= 0 && state.Selected < len(data.Tables), state.Selected, 0) }
		ui.Column().Key("sqlite-"+d.id).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Padding(8, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
				ui.Text(tx.FilePreviewSQLiteTables()).Style(s.TextColor(p.Text), s.FontSize(kit.FontLabel))
				ui.Box().Style(s.Grow(1))
				ui.Text(tx.FilePreviewSQLiteReadOnly()).Style(s.TextColor(p.Muted), s.FontSize(kit.FontCaption))
			})
			ui.Row().Style(s.Wrap(true), s.Padding(4, 12), s.Gap(4), s.NoShrink(true)).Children(func() {
				for i, table := range data.Tables {
					d.pickChip("sqlite-table-"+strconv.Itoa(i)+"-", table.Name, func() bool { return selected() == i }, func() {
						state.Selected, state.Scroll = i, new(ui.ScrollState)
					}).Children(func() { line(table.Name, kit.FontCaption, s.TextColor(p.Text)) })
				}
			})
			live.From(selected, func(i int) { d.sqliteTable(&data.Tables[i], state.Scroll) })
		})
	})
}

// pickChip is a button of a row of which one is picked.
func (d *preview) pickChip(key, name string, on func() bool, choose func()) ui.Element {
	on = live.Of(on)
	return ui.ButtonBase().Key(key+d.id).Label(name).AccessSelected(on).OnClick(choose).
		Style(s.Padding(4, 8), s.Radius(6), s.Gap(4), s.Background(d.p.SurfaceSubtle), kit.Holds(on, s.Background(d.p.AccentContainer)))
}

func (d *preview) sqliteTable(table *previewfmt.SQLiteTable, scroll *ui.ScrollState) {
	p, tx := d.p, d.tx
	ui.Column().Style(s.Padding(4, 12), s.Gap(5), s.NoShrink(true)).Children(func() {
		ui.Text(tx.FilePreviewSQLiteSchema()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
		ui.Text(table.Schema).Style(d.code(kit.FontCaption), s.TextColor(p.Muted), s.Background(p.SurfaceSubtle), s.Padding(8), s.MinWidth(0))
		ui.Text(tx.FilePreviewSQLiteRows(table.RowCount)).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
		if table.Err != "" {
			ui.Text(pathfmt.ShortenHomeInText(table.Err)).Selectable().Style(s.TextColor(p.Danger), s.Background(p.Danger.Alpha(0.08)), s.Padding(8))
		}
	})
	if table.Err != "" {
		return
	}
	columns := sqliteColumns(table)
	width := float32(2 * sqliteMargin)
	for i, col := range columns {
		width += col.width + pick[float32](i > 0, 0.5, 0)
	}
	// The names of the columns are the row above the first.
	rows := make([]int, len(table.Rows)+1)
	for i := range rows {
		rows[i] = i - 1
	}
	ui.Box().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { d.sqliteRow(table, columns, i) }).
			EstimatedRowHeight(d.ex.host.ScaledCardMonoFont(kit.FontLabel)*1.4+10).RowWidth(width).
			Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(8, 0))
		list.Key("sqlite-scroll-" + d.id).TrackScroll(scroll)
		kit.BackSwipeSideways(scroll)
	})
}

const sqliteMargin = 12

type sqliteColumn struct {
	width   float32
	numeric bool
}

// sqliteColumns are as wide as their longest value, up to a point.
func sqliteColumns(table *previewfmt.SQLiteTable) []sqliteColumn {
	columns := make([]sqliteColumn, len(table.Columns))
	for i, name := range table.Columns {
		longest, numbers, filled := utf8.RuneCountInString(name), 0, 0
		for _, row := range table.Rows {
			if i >= len(row) {
				continue
			}
			value := previewfmt.SQLiteDisplay(row[i])
			longest = max(longest, utf8.RuneCountInString(value))
			if strings.TrimSpace(value) == "" {
				continue
			}
			filled++
			if _, err := strconv.ParseFloat(value, 64); err == nil {
				numbers++
			}
		}
		columns[i] = sqliteColumn{min(float32(max(longest, 6))*7+16, 320), filled > 0 && numbers*10 >= filled*9}
	}
	return columns
}

// sqliteRow draws row i in its part of the frame around the table, or the names
// of the columns for the one before the first.
func (d *preview) sqliteRow(table *previewfmt.SQLiteTable, columns []sqliteColumn, i int) {
	p, head, last := d.p, i < 0, i == len(table.Rows)-1
	values, bg := table.Columns, p.SurfaceSubtle
	if !head {
		values, bg = table.Rows[i], s.Transparent
		if i%2 == 1 {
			bg = p.SurfaceSubtle.Alpha(0.3)
		}
	}
	top, bottom := pick[float32](head, 8, 0), pick[float32](last, 8, 0)
	ui.Box().Style(s.Width(s.Fill), s.Padding(0, sqliteMargin)).Children(func() {
		ui.Row().Style(s.Align(s.Stretch), s.Overflow(s.Clip), s.Background(bg), s.BorderColor(p.Border), s.Radius(top, top, bottom, bottom),
			s.BorderWidth(pick[float32](head, 0.5, 0), 0.5, pick[float32](head || last, 0.5, 0), 0.5)).Children(func() {
			for j, value := range values {
				if j >= len(columns) {
					break
				}
				if j > 0 {
					ui.Box().Style(s.Width(0.5), s.NoShrink(true), s.Background(p.Border.Alpha(0.55)))
				}
				cell := line(previewfmt.SQLiteDisplay(value), 0, d.code(kit.FontLabel), s.Width(columns[j].width), s.NoShrink(true), s.Padding(5, 8), s.TextColor(p.Text))
				switch {
				case head:
					cell.Style(s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted))
				case columns[j].numeric:
					cell.Style(s.TextAlign(s.End), s.FontFeatures("tnum"))
				}
			}
		})
	})
}
