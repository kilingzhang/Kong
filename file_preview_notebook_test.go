package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/locales"
)

func notebookTestJSON(t *testing.T, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func notebookTestImage(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestNotebookParseCellsAndOutputs(t *testing.T) {
	text := notebookTestJSON(t, map[string]any{
		"nbformat": 4, "metadata": map[string]any{"kernelspec": map[string]any{"language": "python", "display_name": "Python 3"}},
		"cells": []any{
			map[string]any{"cell_type": "markdown", "source": []string{"# Analysis\n", "Hello"}},
			map[string]any{"cell_type": "code", "source": "print(42)", "outputs": []any{
				map[string]any{"output_type": "stream", "text": []string{"4", "2\n"}},
				map[string]any{"output_type": "execute_result", "data": map[string]any{"text/plain": []string{"42"}}},
				map[string]any{"output_type": "display_data", "data": map[string]any{"image/png": notebookTestImage(t)}},
				map[string]any{"output_type": "error", "ename": "ValueError", "evalue": "bad", "traceback": []string{"Traceback", "ValueError: bad"}},
				map[string]any{"output_type": "display_data", "data": map[string]any{"text/html": "<b>inert</b>"}},
			}},
			map[string]any{"cell_type": "raw", "source": "Raw content"},
		},
	})
	data := parseNotebookPreview(text)
	if data == nil || len(data.Cells) != 3 || data.Language != "python" || data.Title != "Python 3" {
		t.Fatalf("notebook: %+v", data)
	}
	if cell := data.Cells[0]; cell.Kind != "markdown" || cell.Source != "# Analysis\nHello" || cell.Index != 1 {
		t.Fatalf("markdown: %+v", cell)
	}
	outputs := data.Cells[1].Outputs
	if len(outputs) != 5 || outputs[0].Text != "42\n" || outputs[1].Text != "42" || outputs[2].Image == nil || !outputs[3].Error || outputs[3].Text != "Traceback\nValueError: bad" || outputs[4].Text != "<b>inert</b>" {
		t.Fatalf("outputs: %+v", outputs)
	}
	if w, h := ui.ImageSize(outputs[2].Image); w != 2 || h != 2 {
		t.Fatalf("image: %v × %v", w, h)
	}
	if data.Truncated {
		t.Fatal("small notebook was truncated")
	}
}

func TestNotebookLimitsAndMalformed(t *testing.T) {
	for _, s := range []string{"invalid", "null", `{"nbformat":3,"cells":[]}`} {
		if parseNotebookPreview(s) != nil {
			t.Fatalf("accepted %q", s)
		}
	}
	cells := make([]any, 201)
	for i := range cells {
		cells[i] = map[string]any{"cell_type": "raw", "source": "x"}
	}
	data := parseNotebookPreview(notebookTestJSON(t, map[string]any{"nbformat": 4, "cells": cells}))
	if len(data.Cells) != 200 || !data.Truncated {
		t.Fatalf("cell limit: %+v", data)
	}
	outputs := make([]any, 21)
	for i := range outputs {
		outputs[i] = map[string]any{"output_type": "stream", "text": "ok"}
	}
	data = parseNotebookPreview(notebookTestJSON(t, map[string]any{"nbformat": 4, "cells": []any{map[string]any{"cell_type": "code", "source": "x", "outputs": outputs}}}))
	if len(data.Cells[0].Outputs) != 20 || !data.Truncated {
		t.Fatalf("output limit: %+v", data)
	}
	data = parseNotebookPreview(notebookTestJSON(t, map[string]any{"nbformat": 4, "cells": []any{map[string]any{"cell_type": "raw", "source": strings.Repeat("中", 30000)}}}))
	if !data.Truncated || len(data.Cells[0].Source) > notebookPreviewMaxText || !utf8.ValidString(data.Cells[0].Source) {
		t.Fatal("text limit broke UTF-8 or exceeded budget")
	}
	data = parseNotebookPreview(`{"nbformat":4,"cells":[{"cell_type":"code","source":[],"outputs":[{"output_type":"display_data","data":{"image/png":"invalid base64"}},{"output_type":"error","ename":"Oops","evalue":"broken"}]}]}`)
	if len(data.Cells[0].Outputs) != 1 || data.Cells[0].Outputs[0].Text != "Oops: broken" {
		t.Fatalf("fallbacks: %+v", data)
	}
	data = parseNotebookPreview(notebookTestJSON(t, map[string]any{"nbformat": 4, "cells": []any{map[string]any{"cell_type": "code", "outputs": []any{map[string]any{"output_type": "display_data", "data": map[string]any{"image/png": strings.Repeat("A", (notebookPreviewMaxImage+1)*4/3+4)}}}}}}))
	if !data.Truncated {
		t.Fatal("oversized image not marked truncated")
	}
}

func TestNotebookHeadlessRender(t *testing.T) {
	t.Setenv("CI", "true")
	a := &app{}
	tx := locales.In("en")
	state := &notebookUIState{}
	data := parseNotebookPreview(`{"nbformat":4,"cells":[{"cell_type":"markdown","source":"# Notebook heading"},{"cell_type":"code","source":"print(42)","outputs":[{"output_type":"stream","text":"42"}]}]}`)
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.renderNotebookPreviewView(c, c.Theme(), uiColors(c.Theme().Dark), tx, "notebook-test", localServerID, "/tmp/book.ipynb", data, state)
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
