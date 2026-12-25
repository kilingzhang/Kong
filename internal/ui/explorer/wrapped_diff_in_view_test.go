package explorer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// A long diff draws the rows in view, with and without wrapped lines.
func TestALongDiffPreviewDrawsOnlyWhatIsInView(t *testing.T) {
	for _, wrap := range []bool{false, true} {
		ex, _ := newTestController()
		dir := t.TempDir()
		path := filepath.Join(dir, "long.go")
		if err := os.WriteFile(path, []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		tt := testpreview.NewTester(t, func(c *ui.Context) {
			ex.RenderFilePreviewBlock(c, RenderPreviewOpts{Theme: c.Theme(), Palette: kit.Colors(true), BlockID: "fp-1", PaneW: 900})
		}, 900, 700)
		ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: path, Diff: buildLargePerfDiff(100), PreferDiff: true})
		ex.previews["fp-1"].softWrap = wrap
		for frame := range 3 {
			tt.Frame()
			if n := len(tt.Texts()); n < 20 || n > 800 {
				t.Errorf("wrap %v, frame %d: %d texts drawn for 3,000 rows", wrap, frame, n)
			}
		}
	}
}
