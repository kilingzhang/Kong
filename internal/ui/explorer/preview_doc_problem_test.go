package explorer

import (
	"image"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// TestDocumentProblemLiesOverTheDocument checks that a document that still
// shows keeps its place while a problem with it is told over it.
func TestDocumentProblemLiesOverTheDocument(t *testing.T) {
	_, h := newTestController()
	fp := newFilePreviewPane()
	fp.kind = fileKindPDF
	fp.path = "/tmp/report.pdf"
	red := s.RGB(255, 0, 0)
	tt := h.open(t, 520, 640, func(theme *ui.Theme, p kit.Palette) {
		p.Canvas = red
		h.drawPart(theme, p, fp, 520, func(d *preview) { d.document(&mygo.WebView{}) })
	})
	fine := tt.Image()

	const problem = "The file could not be read again."
	tt.set(func() { fp.richView.docErr = problem })
	told := tt.Image()
	tt.wants(problem)
	bottom := image.Rect(10, told.Rect.Max.Y-90, 510, told.Rect.Max.Y-10)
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
	tt.ClickAt(ui.Point{X: close.Bounds.X + close.Bounds.W/2, Y: close.Bounds.Y + close.Bounds.H/2})
	tt.Frame()
	if tt.HasText(problem) || fp.richView.docErr != "" {
		t.Fatal("a dismissed problem still shows")
	}
}
