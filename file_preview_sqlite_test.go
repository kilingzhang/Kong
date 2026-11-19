package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/locales"
)

func sqliteTestDB(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/usr/bin/sqlite3"); err != nil {
		t.Skip("/usr/bin/sqlite3 unavailable")
	}
	path := filepath.Join(t.TempDir(), "preview.db")
	script := `CREATE TABLE "a empty" (id INTEGER, label TEXT);
CREATE TABLE "b weird""name" (id INTEGER PRIMARY KEY, label TEXT, missing TEXT, blank TEXT);
INSERT INTO "b weird""name" VALUES (1, 'Ada', NULL, '');
WITH RECURSIVE n(x) AS (VALUES(2) UNION ALL SELECT x+1 FROM n WHERE x<30) INSERT INTO "b weird""name" SELECT x, 'row', NULL, '' FROM n;
CREATE TABLE "c final" (value TEXT);
INSERT INTO "c final" VALUES ('last');`
	if out, err := exec.Command("/usr/bin/sqlite3", path, script).CombinedOutput(); err != nil {
		t.Fatalf("create DB: %v: %s", err, out)
	}
	return path
}

func TestSQLiteLoadPreview(t *testing.T) {
	path := sqliteTestDB(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data := loadSQLitePreview(context.Background(), path)
	if data.Err != "" {
		t.Fatal(data.Err)
	}
	if len(data.Tables) != 3 {
		t.Fatalf("tables = %+v", data.Tables)
	}
	empty, table, last := data.Tables[0], data.Tables[1], data.Tables[2]
	if empty.RowCount != 0 || len(empty.Columns) != 2 || len(empty.Rows) != 0 {
		t.Fatalf("empty = %+v", empty)
	}
	if table.Name != `b weird"name` || !strings.Contains(table.Schema, "CREATE TABLE") || table.RowCount != 30 || len(table.Rows) != 20 || len(table.Columns) != 4 {
		t.Fatalf("table = %+v", table)
	}
	if table.Rows[0][0] != "1" || table.Rows[0][1] != "Ada" || table.Rows[0][2] != "NULL" || table.Rows[0][3] != "" {
		t.Fatalf("row = %v", table.Rows[0])
	}
	if last.Rows[0][0] != "last" {
		t.Fatalf("last = %+v", last)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("read-only load changed database bytes")
	}
}

func TestSQLiteErrorsAndLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.db")
	if err := os.WriteFile(path, []byte("not a database"), 0600); err != nil {
		t.Fatal(err)
	}
	if data := loadSQLitePreview(context.Background(), path); data.Err == "" {
		t.Fatal("invalid database accepted")
	}
	missing := filepath.Join(t.TempDir(), "missing.db")
	if data := loadSQLitePreview(context.Background(), missing); data.Err == "" {
		t.Fatal("missing database accepted")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing database created: %v", err)
	}
	if got := sqlitePreviewCell(strings.Repeat("界", 500)); utf8.RuneCountInString(got) != 400 {
		t.Fatalf("cell length = %d", utf8.RuneCountInString(got))
	}
	if sqlitePreviewDisplay("") != `""` || sqlitePreviewDisplay("a\nb") != `a\nb` {
		t.Fatal("cell escaping failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if data := loadSQLitePreview(ctx, path); data.Err == "" {
		t.Fatal("cancelled load succeeded")
	}
}

func TestSQLiteRenderHeadless(t *testing.T) {
	t.Setenv("CI", "true")
	a := &app{}
	state := &sqliteUIState{}
	data := &sqlitePreviewData{Tables: []sqliteTablePreview{{Name: "users", Schema: "CREATE TABLE users (name TEXT)", Columns: []string{"name"}, Rows: [][]string{{"Ada"}}, RowCount: 1}, {Name: "empty", Schema: "CREATE TABLE empty (id INTEGER)", Columns: []string{"id"}}}}
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.renderSQLitePreviewView(c, c.Theme(), uiColors(c.Theme().Dark), tx, "sqlite-test", "test.db", data, state)
	}, 900, 600)
	tt.Frame()
	if !tt.HasText("Ada") || !tt.HasText(tx.FilePreviewSQLiteReadOnly()) {
		t.Fatalf("missing content: %v", tt.Texts())
	}
	if err := tt.Click("empty"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.Selected != 1 || !tt.HasText(tx.FilePreviewSQLiteRows(0)) {
		t.Fatalf("selection = %d: %v", state.Selected, tt.Texts())
	}
	data = &sqlitePreviewData{Err: "invalid database"}
	tt.Frame()
	if !tt.HasText("invalid database") {
		t.Fatal("missing error")
	}
	data = &sqlitePreviewData{}
	tt.Frame()
	if !tt.HasText(tx.FilePreviewSQLiteEmpty()) {
		t.Fatal("missing empty state")
	}
}

func TestSQLiteTableLimit(t *testing.T) {
	path := sqliteTestDB(t)
	var script strings.Builder
	for i := 0; i < 15; i++ {
		fmt.Fprintf(&script, "CREATE TABLE extra_%d (id INTEGER);\n", i)
	}
	if out, err := exec.Command("/usr/bin/sqlite3", path, script.String()).CombinedOutput(); err != nil {
		t.Fatalf("create tables: %v: %s", err, out)
	}
	data := loadSQLitePreview(context.Background(), path)
	if data.Err != "" || len(data.Tables) != 12 {
		t.Fatalf("limited database = %+v", data)
	}
}
