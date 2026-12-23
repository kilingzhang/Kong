package explorer

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/hostsys"
	"kong/internal/previewfmt"
	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type (
	sqlitePreviewData = previewfmt.SQLiteData
	sqliteUIState     = previewfmt.SQLiteUIState
)

func loadSQLitePreview(ctx context.Context, path string) *sqlitePreviewData {
	return previewfmt.LoadSQLite(ctx, path, hostsys.HideCmdWindow)
}

type sqlitePreviewViewArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tx      locales.Messages
	blockID string
	path    string
	data    *sqlitePreviewData
	state   *sqliteUIState
}

func (ex *Controller) renderSQLitePreviewView(c *ui.Context, args sqlitePreviewViewArgs) {
	p, tx, blockID, data, state :=
		args.p, args.tx, args.blockID, args.data, args.state
	if data != nil && data.Err != "" {
		ui.Column(c.Key("sqlite-error-"+blockID)).FillWidth().Padding(12).Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.3)).Children(func() {
			ui.Text(c, pathfmt.ShortenHomeInText(data.Err)).TextColor(p.Danger).FontSize(kit.FontLabel).Selectable()
		})
		return
	}
	if data == nil || len(data.Tables) == 0 {
		ex.renderEmptyCard(c, p, tx, kit.FileTableIcon, tx.FilePreviewSQLiteEmpty(), "", nil)
		return
	}
	if state == nil {
		return
	}
	if state.Selected < 0 || state.Selected >= len(data.Tables) {
		state.Selected = 0
	}
	services := c.Services()
	ui.Column(c.Key("sqlite-" + blockID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Children(func() {
			ui.Text(c, tx.FilePreviewSQLiteTables()).TextColor(p.Text).FontSize(kit.FontLabel)
			ui.Box(c).Grow(1)
			ui.Text(c, tx.FilePreviewSQLiteReadOnly()).TextColor(p.Muted).FontSize(kit.FontCaption)
		})
		ui.Row(c).FillWidth().Wrap().Padding(4, 12).Gap(4).Children(func() {
			for i, table := range data.Tables {
				b := ui.ButtonBase(c.Key("sqlite-table-"+blockID+"-"+strconv.Itoa(i))).Padding(4, 8).Radius(6).Label(table.Name)
				if state.Selected == i {
					b.Background(p.AccentContainer)
				} else {
					b.Background(p.SurfaceSubtle)
				}
				b.Children(func() { ui.Text(c, table.Name).FontSize(kit.FontCaption).TextColor(p.Text).SingleLine() })
				b.OnClick(func() { state.Selected = i; state.Scroll = ui.ScrollState{}; services.Invalidate() })
			}
		})
		table := data.Tables[state.Selected]
		ui.Column(c).FillWidth().Padding(4, 12).Gap(5).Shrink(0).Children(func() {
			ui.Text(c, tx.FilePreviewSQLiteSchema()).FontSize(kit.FontCaption).TextColor(p.Muted)
			ui.Text(c, table.Schema).Font(ex.host.MonoFontFamily()).FontSize(ex.host.ScaledCardMonoFont(kit.FontCaption)).TextColor(p.Muted).
				Background(p.SurfaceSubtle).Padding(8).FillWidth().MinWidth(0)
			ui.Text(c, tx.FilePreviewSQLiteRows(table.RowCount)).FontSize(kit.FontCaption).TextColor(p.Muted)
			if table.Err != "" {
				ui.Text(c, pathfmt.ShortenHomeInText(table.Err)).TextColor(p.Danger).Background(p.Danger.Alpha(0.08)).Padding(8).Selectable()
			}
		})
		if table.Err != "" {
			return
		}
		type sqliteColCacheKey struct{ blockID string }
		type sqliteColCache struct {
			data    *sqlitePreviewData
			sel     int
			cols    int
			rows    int
			rowH    float32
			widths  []float32
			numeric []bool
		}
		colCache := ui.Local(c.Root(), sqliteColCacheKey{blockID: blockID}, func() sqliteColCache {
			return sqliteColCache{}
		})
		if colCache.data != data || colCache.sel != state.Selected || colCache.cols != len(table.Columns) || colCache.rows != len(table.Rows) {
			widths := make([]float32, len(table.Columns))
			numeric := make([]bool, len(table.Columns))
			for i, name := range table.Columns {
				n := utf8.RuneCountInString(name)
				num, total := 0, 0
				for _, row := range table.Rows {
					if i < len(row) {
						value := previewfmt.SQLiteDisplay(row[i])
						n = max(n, utf8.RuneCountInString(value))
						if strings.TrimSpace(value) != "" {
							total++
							if _, err := strconv.ParseFloat(value, 64); err == nil {
								num++
							}
						}
					}
				}
				widths[i] = min(float32(max(n, 6))*7+16, 320)
				numeric[i] = total > 0 && num*10 >= total*9
			}
			colCache.data = data
			colCache.sel = state.Selected
			colCache.cols = len(table.Columns)
			colCache.rows = len(table.Rows)
			colCache.widths = widths
			colCache.numeric = numeric
		}
		widths := colCache.widths
		numeric := colCache.numeric
		renderRow := func(values []string, header bool, index int) ui.Element {
			row := ui.Row(c).MinWidthPercent(100).Gap(0)
			if header {
				row.Background(p.SurfaceSubtle)
			} else if index%2 == 1 {
				row.Background(p.SurfaceSubtle.Alpha(0.3))
			}
			row.Children(func() {
				for i, value := range values {
					if i >= len(widths) {
						break
					}
					if i > 0 {
						ui.Box(c).Width(0.5).Shrink(0).Background(p.Border.Alpha(0.55))
					}
					cell := ui.Text(c, previewfmt.SQLiteDisplay(value)).Width(widths[i]).Shrink(0).Padding(5, 8).
						Font(ex.host.MonoFontFamily()).FontSize(ex.host.ScaledCardMonoFont(kit.FontLabel)).SingleLine().Ellipsis("…")
					if header {
						cell.FontWeight(kit.WeightStrong).TextColor(p.Muted)
					} else {
						cell.TextColor(p.Text)
						if numeric[i] {
							cell.TextAlign(ui.End).FontFeatures("tnum")
						}
					}
				}
			})
			return row
		}
		sc := ui.ScrollBoth(c.Key("sqlite-scroll-" + blockID + "-" + strconv.Itoa(state.Selected))).FillWidth().Grow(1).MinHeight(0).MinWidth(0).TrackScroll(&state.Scroll)
		scViewH := sc.LayoutBounds().H
		rowH := colCache.rowH
		if rowH < 20 {
			rowH = max(float32(25), ex.host.ScaledCardMonoFont(kit.FontLabel)*1.4+10)
		}
		sc.Children(func() {
			kit.FillScrollViewWidth(ui.Column(c), sc).Padding(8, 12).Children(func() {
				tableBox := ui.Column(c).FillWidth().MinWidth(0).Radius(8).Clip().Border(0.5, p.Border)
				tableBox.Children(func() {
					renderRow(table.Columns, true, 0)
					ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
					firstRow, lastRow := 0, len(table.Rows)
					var topPadH, botPadH float32
					if len(table.Rows) > 40 && scViewH > 0 {
						var active bool
						firstRow, lastRow, topPadH, botPadH, active = kit.VirtualRowRange(state.Scroll.Y, scViewH, 34, rowH, 0, len(table.Rows), max(float32(220), scViewH*0.5))
						if active && firstRow == lastRow && topPadH > 0 {
							ui.Box(c.Key("sqlite-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
							return
						}
					}
					if topPadH > 0 {
						ui.Box(c.Key("sqlite-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
					}
					measured := false
					for i := firstRow; i < lastRow; i++ {
						rEl := renderRow(table.Rows[i], false, i)
						if !measured {
							if h := rEl.LayoutBounds().H; h >= 20 && h <= 64 {
								colCache.rowH = h
								measured = true
							}
						}
					}
					if botPadH > 0 {
						ui.Box(c.Key("sqlite-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
					}
				})
			})
		})
	})
}
