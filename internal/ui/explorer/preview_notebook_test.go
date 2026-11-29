package explorer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestNotebookHeadlessRender(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newTestController()
	tx := locales.In("en")
	state := &notebookUIState{}
	data := parseNotebookPreview(`{"nbformat":4,"cells":[{"cell_type":"markdown","source":"# Notebook heading"},{"cell_type":"code","source":"print(42)","outputs":[{"output_type":"stream","text":"42"}]}]}`)
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderNotebookPreviewView(c, notebookPreviewViewArgs{
			t: c.Theme(), p: kit.Colors(c.Theme().Dark), tx: tx,
			blockID: "notebook-test", serverID: kit.LocalServerID, path: "/tmp/book.ipynb", data: data, state: state,
		})
	}, 800, 700)
	tt.Frame()
	for _, text := range []string{"Notebook heading", "print(42)", "42", tx.FilePreviewNotebookMarkdown(), tx.FilePreviewNotebookCode(), tx.FilePreviewNotebookOutput(), tx.FilePreviewStatusCells(2)} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q: %v", text, tt.Texts())
		}
	}
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("Notebook heading") {
		t.Fatal("dark render missing")
	}
	data = &notebookPreviewData{}
	tt.Frame()
	if !tt.HasText(tx.FilePreviewNotebookEmpty()) {
		t.Fatalf("empty: %v", tt.Texts())
	}
}
