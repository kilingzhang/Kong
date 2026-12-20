package explorer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A patch deep in a long file keeps its six-digit line numbers on one line.
func TestPatchLineNumbersStayOnOneLine(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newTestController()
	state := &patchUIState{}
	data := kit.ParsePatchPreview(`diff --git a/big.txt b/big.txt
--- a/big.txt
+++ b/big.txt
@@ -123456,2 +123456,2 @@
-old
+new
 context
`)
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderPatchPreviewView(c, c.Theme(), kit.Colors(c.Theme().Dark), tx, "patch-numbers", data, state)
	}, 900, 600)
	tt.Frame()
	line, ok := tt.Find(" context")
	if !ok {
		line, ok = tt.Find("context")
	}
	num, okNum := tt.Find("123457")
	if !ok || !okNum || line.H == 0 {
		t.Fatalf("missing rows: %q", tt.Texts())
	}
	if num.H > line.H+1 {
		t.Errorf("line number is %.1f DIPs high, a row's text %.1f", num.H, line.H)
	}
}
