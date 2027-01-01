package explorer

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/previewfmt"
	"kong/locales"
)

func TestSQLiteView(t *testing.T) {
	_, h := newTestController()
	fp := newFilePreviewPane()
	rv := &fp.richView
	rv.sqliteUI.Scroll = new(ui.ScrollState)
	rv.sqliteData = &sqlitePreviewData{Tables: []previewfmt.SQLiteTable{
		{Name: "users", Schema: "CREATE TABLE users (name TEXT)", Columns: []string{"name"}, Rows: [][]string{{"Ada"}}, RowCount: 1},
		{Name: "empty", Schema: "CREATE TABLE empty (id INTEGER)", Columns: []string{"id"}},
	}}
	tx := locales.In("en")
	tt := h.part(t, fp, 900, 600, (*preview).sqlite)
	tt.wants("Ada", tx.FilePreviewSQLiteReadOnly())
	tt.click("empty")
	if rv.sqliteUI.Selected != 1 {
		t.Fatalf("table %d shows", rv.sqliteUI.Selected)
	}
	tt.wants(tx.FilePreviewSQLiteRows(0))
	tt.set(func() { rv.sqliteData = &sqlitePreviewData{Err: "invalid database"} })
	tt.wants("invalid database")
	tt.set(func() { rv.sqliteData = &sqlitePreviewData{} })
	tt.wants(tx.FilePreviewSQLiteEmpty())
}
