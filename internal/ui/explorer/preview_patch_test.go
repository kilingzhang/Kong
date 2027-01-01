package explorer

import (
	"testing"

	"kong/locales"
)

func TestPatchView(t *testing.T) {
	_, h := newTestController()
	fp := h.reads("/p/change.patch", `diff --git a/old.txt b/new.txt
--- a/old.txt
+++ b/new.txt
@@ -1,2 +1,2 @@
-old
+new
 context
diff --git a/added.txt b/added.txt
new file mode 100644
--- /dev/null
+++ b/added.txt
@@ -0,0 +1 @@
+added
`)
	tx, state := locales.In("en"), &fp.richView.patchUI
	tt := h.tab(t, "fp-1", 900, 600)
	tt.wants(tx.FilePreviewPatchLabel(), "-old")
	tt.click("added.txt")
	if tt.wants("+added"); state.Selected != 1 {
		t.Fatalf("file %d shows", state.Selected)
	}
	if tt.click(tx.FilePreviewToggleWrap()); state.SoftWrap {
		t.Fatal("the lines still wrap")
	}
	tt.set(func() { h.reads("/p/change.patch", "") })
	tt.wants(tx.FilePreviewPatchEmpty())
}

// A patch deep in a long file keeps its six-digit line numbers on one line.
func TestPatchLineNumbersStayOnOneLine(t *testing.T) {
	_, h := newTestController()
	h.reads("/p/big.patch", `diff --git a/big.txt b/big.txt
--- a/big.txt
+++ b/big.txt
@@ -123456,2 +123456,2 @@
-old
+new
 context
`)
	tt := h.tab(t, "fp-1", 900, 600)
	line, ok := tt.Find(" context")
	num, okNum := tt.Find("123457")
	if !ok || !okNum || line.H == 0 {
		t.Fatalf("missing rows: %q", tt.Texts())
	}
	if num.H > line.H+1 {
		t.Errorf("a line's number is %.1f high, its text %.1f", num.H, line.H)
	}
}
