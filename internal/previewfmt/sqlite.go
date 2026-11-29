package previewfmt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

type SQLiteData struct {
	Tables []SQLiteTable
	Err    string
}
type SQLiteTable struct {
	Name, Schema string
	Columns      []string
	Rows         [][]string
	RowCount     int
	Err          string
}
type SQLiteUIState struct {
	Selected int
	Scroll   ui.ScrollState
}

func LoadSQLite(ctx context.Context, path string, configureCmd func(*exec.Cmd)) *SQLiteData {
	data := &SQLiteData{}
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
		if configureCmd != nil {
			configureCmd(cmd)
		}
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
		entry := SQLiteTable{Name: table.Name, Schema: table.Schema}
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
				cells[col] = SQLiteCell(row[name])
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

func SQLiteCell(value any) string {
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

func SQLiteDisplay(s string) string {
	if s == "" {
		return `""`
	}
	s = strings.ReplaceAll(s, "\x00", `\0`)
	s = strings.ReplaceAll(s, "\r", `\r`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return strings.ReplaceAll(s, "\t", `\t`)
}
