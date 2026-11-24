package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/locales"
)

type sqlitePreviewData struct {
	Tables []sqliteTablePreview
	Err    string
}
type sqliteTablePreview struct {
	Name, Schema string
	Columns      []string
	Rows         [][]string
	RowCount     int
	Err          string
}
type sqliteUIState struct {
	Selected int
	Scroll   ui.ScrollState
}

func loadSQLitePreview(ctx context.Context, path string) *sqlitePreviewData {
	data := &sqlitePreviewData{}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path, err := filepath.Abs(path)
	if err != nil {
		data.Err = err.Error()
		return data
	}
	sqliteBin := "/usr/bin/sqlite3"
	if p, lookErr := exec.LookPath("sqlite3"); lookErr == nil && p != "" {
		sqliteBin = p
	}
	run := func(script string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, sqliteBin, "-readonly", "-bail", path)
		hideCmdWindow(cmd)
		cmd.Stdin = strings.NewReader(".mode json\n" + script + "\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			return out, fmt.Errorf("sqlite3: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return out, nil
	}
	// Include ordered column names here so empty tables retain their column headers.
	out, err := run(`SELECT name, sql AS schema, (SELECT json_group_array(name) FROM pragma_table_info(m.name)) AS columns FROM sqlite_master AS m WHERE type='table' AND substr(name,1,7) != 'sqlite_' ORDER BY name LIMIT 12;`)
	if err != nil {
		data.Err = err.Error()
		return data
	}
	var tables []struct {
		Name    string
		Schema  string
		Columns string
	}
	if len(bytes.TrimSpace(out)) > 0 {
		if err = json.Unmarshal(out, &tables); err != nil {
			data.Err = err.Error()
			return data
		}
	}
	var script strings.Builder
	for _, table := range tables {
		entry := sqliteTablePreview{Name: table.Name, Schema: table.Schema}
		if err = json.Unmarshal([]byte(table.Columns), &entry.Columns); err != nil {
			data.Err = err.Error()
			return data
		}
		data.Tables = append(data.Tables, entry)
		quoted := `"` + strings.ReplaceAll(table.Name, `"`, `""`) + `"`
		fmt.Fprintf(&script, "SELECT count(*) AS count FROM %s;\nSELECT * FROM %s LIMIT 20;\n", quoted, quoted)
	}
	if len(data.Tables) == 0 {
		return data
	}
	out, runErr := run(script.String())
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	for i := range data.Tables {
		var counts []struct{ Count int }
		if err = dec.Decode(&counts); err != nil {
			if runErr == nil {
				runErr = err
			}
			break
		}
		if len(counts) != 1 {
			runErr = fmt.Errorf("sqlite3: missing row count for %q", data.Tables[i].Name)
			break
		}
		data.Tables[i].RowCount = counts[0].Count
		// sqlite3 emits no JSON value for a SELECT returning zero rows.
		if counts[0].Count == 0 {
			continue
		}
		var rows []map[string]any
		if err = dec.Decode(&rows); err != nil {
			if runErr == nil {
				runErr = err
			}
			break
		}
		for _, row := range rows[:min(len(rows), 20)] {
			cells := make([]string, len(data.Tables[i].Columns))
			for col, name := range data.Tables[i].Columns {
				cells[col] = sqlitePreviewCell(row[name])
			}
			data.Tables[i].Rows = append(data.Tables[i].Rows, cells)
		}
	}
	if runErr == nil {
		var extra any
		if err = dec.Decode(&extra); err != io.EOF {
			if err == nil {
				err = fmt.Errorf("sqlite3: unexpected result set")
			}
			runErr = err
		}
	}
	if runErr != nil {
		data.Err = runErr.Error()
	}
	return data
}

func sqlitePreviewCell(value any) string {
	var s string
	switch v := value.(type) {
	case nil:
		return "NULL"
	case string:
		s = v
	case json.Number:
		s = v.String()
	default:
		s = fmt.Sprint(v)
	}
	if utf8.RuneCountInString(s) > 400 {
		s = string([]rune(s)[:399]) + "…"
	}
	return s
}

func sqlitePreviewDisplay(s string) string {
	if s == "" {
		return `""`
	}
	s = strings.ReplaceAll(s, "\x00", `\0`)
	s = strings.ReplaceAll(s, "\r", `\r`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return strings.ReplaceAll(s, "\t", `\t`)
}

func (a *app) renderSQLitePreviewView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, blockID, path string, data *sqlitePreviewData, state *sqliteUIState) {
	if data != nil && data.Err != "" {
		ui.Column(c.Key("sqlite-error-"+blockID)).FillWidth().Padding(12).Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.3)).Children(func() { ui.Text(c, displayHomeText(data.Err)).TextColor(p.Danger).FontSize(12).Selectable() })
		return
	}
	if data == nil || len(data.Tables) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, fileTableIcon, tx.FilePreviewSQLiteEmpty(), "", nil)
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
			ui.Text(c, tx.FilePreviewSQLiteTables()).TextColor(p.Text).FontSize(12)
			ui.Box(c).Grow(1)
			ui.Text(c, tx.FilePreviewSQLiteReadOnly()).TextColor(p.Muted).FontSize(11)
		})
		ui.Row(c).FillWidth().Wrap().Padding(4, 12).Gap(4).Children(func() {
			for i, table := range data.Tables {
				b := ui.ButtonBase(c.Key("sqlite-table-"+blockID+"-"+strconv.Itoa(i))).Padding(4, 8).Radius(6).Label(table.Name)
				if state.Selected == i {
					b.Background(p.AccentContainer)
				} else {
					b.Background(p.SurfaceSubtle)
				}
				b.Children(func() { ui.Text(c, table.Name).FontSize(11).TextColor(p.Text).SingleLine() })
				b.OnClick(func() { state.Selected = i; state.Scroll = ui.ScrollState{}; services.Invalidate() })
			}
		})
		table := data.Tables[state.Selected]
		ui.Column(c).FillWidth().Padding(4, 12).Gap(5).Shrink(0).Children(func() {
			ui.Text(c, tx.FilePreviewSQLiteSchema()).FontSize(11).TextColor(p.Muted)
			ui.Text(c, table.Schema).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(p.Muted).
				Background(p.SurfaceSubtle).Padding(8).FillWidth().MinWidth(0)
			ui.Text(c, tx.FilePreviewSQLiteRows(table.RowCount)).FontSize(11).TextColor(p.Muted)
			if table.Err != "" {
				ui.Text(c, displayHomeText(table.Err)).TextColor(p.Danger).Background(p.Danger.Alpha(0.08)).Padding(8).Selectable()
			}
		})
		if table.Err != "" {
			return
		}
		widths := make([]float32, len(table.Columns))
		numeric := make([]bool, len(table.Columns))
		for i, name := range table.Columns {
			n := utf8.RuneCountInString(name)
			num, total := 0, 0
			for _, row := range table.Rows {
				if i < len(row) {
					value := sqlitePreviewDisplay(row[i])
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
		renderRow := func(values []string, header bool, index int) {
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
					cell := ui.Text(c, sqlitePreviewDisplay(value)).Width(widths[i]).Shrink(0).Padding(5, 8).
						Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11.5)).SingleLine().Ellipsis("…")
					if header {
						cell.FontWeight(600).TextColor(p.Muted)
					} else {
						cell.TextColor(p.Text)
						if numeric[i] {
							cell.TextAlign(ui.End).FontFeatures("tnum")
						}
					}
				}
			})
		}
		sc := ui.ScrollBoth(c.Key("sqlite-scroll-" + blockID + "-" + strconv.Itoa(state.Selected))).FillWidth().Grow(1).MinHeight(0).MinWidth(0).TrackScroll(&state.Scroll)
		sc.Children(func() {
			ui.Column(c).MinWidthPercent(100).Padding(8, 12).Children(func() {
				tableBox := ui.Column(c).FillWidth().MinWidth(0).Radius(8).Clip().Border(0.5, p.Border)
				tableBox.Children(func() {
					renderRow(table.Columns, true, 0)
					ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
					for i, row := range table.Rows {
						renderRow(row, false, i)
					}
				})
			})
		})
	})
}
