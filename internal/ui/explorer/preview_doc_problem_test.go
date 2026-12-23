package explorer

import (
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// TestDocumentProblemLiesOverTheDocument checks that a document that still
// shows keeps its place while a problem with it is told over it.
func TestDocumentProblemLiesOverTheDocument(t *testing.T) {
	ex, _ := newTestController()
	fp := newFilePreviewPane()
	fp.kind = fileKindPDF
	fp.path = "/tmp/report.pdf"
	fp.richView.docView = &mygo.WebView{}
	tx := locales.In("en")
	red := ui.RGB(255, 0, 0)
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		p.Canvas = red
		ex.renderFilePreviewDocPage(c, p, tx, "fp-1", fp)
	}, 520, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	fine := tt.Image()

	const problem = "The file could not be read again."
	fp.richView.docErr = problem
	tt.Frame()
	told := tt.Image()
	if path := os.Getenv("KONG_DOC_PROBLEM_PNG"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, told); err != nil {
			t.Fatal(err)
		}
	}
	if !tt.HasText(problem) {
		t.Fatalf("the problem is not told: %v", tt.Texts())
	}
	bottom := image.Rect(10, told.Rect.Max.Y-90, told.Rect.Max.X-10, told.Rect.Max.Y-10)
	for y := told.Rect.Min.Y; y < told.Rect.Max.Y; y++ {
		for x := told.Rect.Min.X; x < told.Rect.Max.X; x++ {
			if !(image.Point{X: x, Y: y}).In(bottom) && fine.RGBAAt(x, y) != told.RGBAAt(x, y) {
				t.Fatalf("the document changed at %d,%d, away from the notice", x, y)
			}
		}
	}
	close, ok := tt.AccessByRole(ui.RoleButton, "Dismiss")
	if !ok {
		t.Fatal("no way to take the notice away")
	}
	tt.ClickAt(close.Bounds.X+close.Bounds.W/2, close.Bounds.Y+close.Bounds.H/2)
	tt.Frame()
	if tt.HasText(problem) || fp.richView.docErr != "" {
		t.Fatal("a dismissed problem still shows")
	}
}
