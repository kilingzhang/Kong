package kit

import (
	"kong/internal/agentproto"
	"testing"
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
	data := ParsePatchPreview(patchTestDiff)
	if len(data.Files) != 2 || data.Additions != 2 || data.Deletions != 1 {
		t.Fatalf("patch = %+v", data)
	}
	f := data.Files[0]
	if f.Status != "rename" || f.OldPath != "old.txt" || f.NewPath != "new.txt" || f.DisplayPath != "new.txt" || !f.HasHunks {
		t.Fatalf("rename = %+v", f)
	}
	if f.Rows[1].OldLine != 1 || f.Rows[2].NewLine != 1 {
		t.Fatalf("line numbers = %+v", f.Rows)
	}
	if data.Files[1].Status != "add" {
		t.Fatalf("add = %+v", data.Files[1])
	}
	deleted := ParsePatchPreview("--- a/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n")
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
		data := ParsePatchPreview(tc.raw)
		if len(data.Files) != 1 || data.Files[0].Status != tc.status || data.Files[0].DisplayPath != tc.path || data.Additions != 0 || data.Deletions != 0 {
			t.Fatalf("%q: %+v", tc.raw, data)
		}
	}
	data := ParsePatchPreview("--- a/x\n+++ b/x\n@@ -1 +1 @@\n--- text\n+++ text\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-a\n+b\n")
	if len(data.Files) != 2 || data.Additions != 2 || data.Deletions != 2 {
		t.Fatalf("plain patches = %+v", data)
	}
	if len(ParsePatchPreview("not a patch").Files) != 0 {
		t.Fatal("ordinary text parsed as patch")
	}
}

// The Codex driver renders its own turn diff from applied fileChange items in
// this layout now that turn/diff/updated is opted out.
func TestPatchParsePreviewCodexTurnDiffLayout(t *testing.T) {
	moved := ParsePatchPreview("diff --git a/old/name.go b/new/name.go\n--- a/old/name.go\n+++ b/new/name.go\n@@ -1 +1 @@\n-a\n+b\n")
	if len(moved.Files) != 1 {
		t.Fatalf("moved = %+v", moved)
	}
	f := moved.Files[0]
	if f.OldPath != "old/name.go" || f.NewPath != "new/name.go" || f.DisplayPath != "new/name.go" ||
		!f.HasHunks || f.Additions != 1 || f.Deletions != 1 {
		t.Fatalf("moved file = %+v", f)
	}

	deleted := ParsePatchPreview("diff --git a/gone.md b/gone.md\ndeleted file mode 100644\n--- a/gone.md\n+++ /dev/null\n")
	if len(deleted.Files) != 1 || deleted.Files[0].Status != "delete" || deleted.Files[0].NewPath != "" ||
		deleted.Files[0].DisplayPath != "gone.md" || deleted.Files[0].HasHunks {
		t.Fatalf("deleted without body = %+v", deleted)
	}
}

func TestPatchParseQuotedControlCharsAndAddedPatchFile(t *testing.T) {
	oldP, newP, ok := splitPatchDiffGitPair(`"a/dir name/file\t1.txt" "b/dir name/file\n2.txt"`)
	if !ok || oldP != "dir name/file\t1.txt" || newP != "dir name/file\n2.txt" {
		t.Fatalf("splitPatchDiffGitPair = (%q, %q, %v)", oldP, newP, ok)
	}

	rows, hasHunks, adds, dels := ParseFileChangeDiffRows(agentproto.FileChangeMeta{
		Path: "patches/fix.patch",
		Kind: "add",
		Diff: "--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n",
	})
	if !hasHunks || adds != 5 || dels != 0 || len(rows) != 6 || rows[1].Raw != "+--- a/x.go" {
		t.Fatalf("added .patch FileChangeDiffRows = hasHunks=%v adds=%d dels=%d rows=%+v", hasHunks, adds, dels, rows)
	}
}

func TestPatchMaxLine(t *testing.T) {
	f := ParsePatchPreview("diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -9998,3 +10010,2 @@\n ctx\n-gone\n-gone too\n").Files[0]
	if got := PatchMaxLine(f); got != 10010 {
		t.Errorf("PatchMaxLine = %d, want 10010", got)
	}
	if got := PatchMaxLine(PatchFilePreview{}); got != 0 {
		t.Errorf("empty PatchMaxLine = %d", got)
	}
}
