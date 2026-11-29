package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

const patchTestDiff = `diff --git a/old.txt b/new.txt
similarity index 60%
rename from old.txt
rename to new.txt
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
`

func TestPatchParsePreview(t *testing.T) {
	data := parsePatchPreview(patchTestDiff)
	if len(data.Files) != 2 || data.Additions != 2 || data.Deletions != 1 {
		t.Fatalf("patch = %+v", data)
	}
	f := data.Files[0]
	if f.Status != "rename" || f.OldPath != "old.txt" || f.NewPath != "new.txt" || f.DisplayPath != "new.txt" || !f.HasHunks {
		t.Fatalf("rename = %+v", f)
	}
	if f.Rows[1].oldLine != 1 || f.Rows[2].newLine != 1 {
		t.Fatalf("line numbers = %+v", f.Rows)
	}
	if data.Files[1].Status != "add" {
		t.Fatalf("add = %+v", data.Files[1])
	}
	deleted := parsePatchPreview("--- a/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n")
	if len(deleted.Files) != 1 || deleted.Files[0].Status != "delete" || deleted.Deletions != 1 || deleted.Files[0].DisplayPath != "gone" {
		t.Fatalf("delete = %+v", deleted)
	}
}

func TestPatchMetadataAndMultiplePlainFiles(t *testing.T) {
	cases := []struct{ raw, status, path string }{
		{"diff --git a/x b/x\nBinary files a/x and b/x differ\n", "binary", "x"},
		{"diff --git a/x b/x\nGIT binary patch\nliteral 0\n", "binary", "x"},
		{"diff --git \"a/old\\tname\" \"b/new\\tname\"\nrename from \"old\\tname\"\nrename to \"new\\tname\"\n", "rename", "new\tname"},
	}
	for _, tc := range cases {
		data := parsePatchPreview(tc.raw)
		if len(data.Files) != 1 || data.Files[0].Status != tc.status || data.Files[0].DisplayPath != tc.path || data.Additions != 0 || data.Deletions != 0 {
			t.Fatalf("%q: %+v", tc.raw, data)
		}
	}
	data := parsePatchPreview("--- a/x\n+++ b/x\n@@ -1 +1 @@\n--- text\n+++ text\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-a\n+b\n")
	if len(data.Files) != 2 || data.Additions != 2 || data.Deletions != 2 {
		t.Fatalf("plain patches = %+v", data)
	}
	if len(parsePatchPreview("not a patch").Files) != 0 {
		t.Fatal("ordinary text parsed as patch")
	}
}

func TestPatchRenderHeadless(t *testing.T) {
	t.Setenv("CI", "true")
	a := &app{}
	state := &patchUIState{}
	data := parsePatchPreview(patchTestDiff)
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.renderPatchPreviewView(c, c.Theme(), kit.Colors(c.Theme().Dark), tx, "patch-test", data, state)
	}, 900, 600)
	tt.Frame()
	if !tt.HasText(tx.FilePreviewPatchLabel()) || !tt.HasText("old") && !tt.HasText("-old") {
		t.Fatalf("missing patch content: %v", tt.Texts())
	}
	if err := tt.Click("added.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.Selected != 1 || !tt.HasText("+added") {
		t.Fatalf("selection = %d, texts = %v", state.Selected, tt.Texts())
	}
	if err := tt.Click(tx.FilePreviewToggleWrap()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !state.SoftWrap {
		t.Fatal("wrap not toggled")
	}
	data = parsePatchPreview("")
	tt.Frame()
	if !tt.HasText(tx.FilePreviewPatchEmpty()) {
		t.Fatalf("missing empty state: %v", tt.Texts())
	}
}
