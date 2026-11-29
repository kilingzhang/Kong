package explorer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/previewfmt"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

type sqliteTablePreview = previewfmt.SQLiteTable

func TestSQLiteRenderHeadless(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newTestController()
	state := &sqliteUIState{}
	data := &sqlitePreviewData{Tables: []sqliteTablePreview{{Name: "users", Schema: "CREATE TABLE users (name TEXT)", Columns: []string{"name"}, Rows: [][]string{{"Ada"}}, RowCount: 1}, {Name: "empty", Schema: "CREATE TABLE empty (id INTEGER)", Columns: []string{"id"}}}}
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderSQLitePreviewView(c, sqlitePreviewViewArgs{
			t: c.Theme(), p: kit.Colors(c.Theme().Dark), tx: tx,
			blockID: "sqlite-test", path: "test.db", data: data, state: state,
		})
	}, 900, 600)
	tt.Frame()
	if !tt.HasText("Ada") || !tt.HasText(tx.FilePreviewSQLiteReadOnly()) {
		t.Fatalf("missing content: %v", tt.Texts())
	}
	testClick(t, tt, "empty")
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
