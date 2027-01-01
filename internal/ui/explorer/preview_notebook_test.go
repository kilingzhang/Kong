package explorer

import (
	"testing"

	"kong/locales"
)

func TestNotebookView(t *testing.T) {
	_, h := newTestController()
	tx := locales.In("en")
	fp := h.reads("/tmp/book.ipynb", `{"nbformat":4,"cells":[{"cell_type":"markdown","source":"# Notebook heading"},{"cell_type":"code","source":"print(42)","outputs":[{"output_type":"stream","text":"42"}]}]}`)
	tt := h.tab(t, "fp-1", 800, 700)
	tt.wants("Notebook heading", "print(42)", "42", tx.FilePreviewNotebookMarkdown(), tx.FilePreviewNotebookCode(), tx.FilePreviewNotebookOutput(), tx.FilePreviewStatusCells(2))
	tt.SetDark(true)
	tt.Frame()
	tt.wants("Notebook heading")
	tt.set(func() { fp.richView.notebookData = &notebookPreviewData{} })
	tt.wants(tx.FilePreviewNotebookEmpty())
}
