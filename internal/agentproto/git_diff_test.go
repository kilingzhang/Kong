package agentproto

import (
	"strings"
	"testing"
)

func TestGitDiffPathQuotingAndUnquoting(t *testing.T) {
	cases := []struct {
		name   string
		prefix string
		path   string
		quoted string
	}{
		{name: "plain", prefix: "a/", path: "pkg/main.go", quoted: "a/pkg/main.go"},
		{name: "space", prefix: "b/", path: "dir name/file 1.go", quoted: `"b/dir name/file 1.go"`},
		{name: "quote_backslash_tab", prefix: "a/", path: "dir\\q\"f\t1.go", quoted: `"a/dir\\q\"f\t1.go"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := QuoteGitPatchPath(tc.prefix, tc.path)
			if got != tc.quoted {
				t.Fatalf("QuoteGitPatchPath = %q, want %q", got, tc.quoted)
			}
			unq := StripGitDiffPathPrefix(got)
			if unq != tc.path {
				t.Fatalf("StripGitDiffPathPrefix(%q) = %q, want %q", got, unq, tc.path)
			}
		})
	}

	if got := StripGitDiffPathPrefix(`"a/\344\270\255\346\226\207/a\tb.go"` + "\t2026-12-10"); got != "中文/a\tb.go" {
		t.Fatalf("octal UTF-8 + tab timestamp = %q, want %q", got, "中文/a\tb.go")
	}
	if got := UnquoteGitPath(`'notes'`); got != `'notes'` {
		t.Fatalf("UnquoteGitPath modified single-quoted name: %q", got)
	}
	if got := UnquoteGitPath("`tick`"); got != "`tick`" {
		t.Fatalf("UnquoteGitPath modified backtick name: %q", got)
	}
	if got := StripGitDiffPathPrefix("/dev/null\t1970-01-01"); got != "" {
		t.Fatalf("/dev/null should strip to empty, got %q", got)
	}
}

func TestSplitDiffGitHeaderPairAndRenderBlock(t *testing.T) {
	oldP, newP, ok := SplitDiffGitHeaderPair(`"a/\344\270\255/old name.go" "b/\344\270\255/new\"name.go"`)
	if !ok || oldP != "中/old name.go" || newP != `中/new"name.go` {
		t.Fatalf("SplitDiffGitHeaderPair quoted = (%q, %q, %v)", oldP, newP, ok)
	}
	oldP, newP, ok = SplitDiffGitHeaderPair(`plain/dir/a.go "b/dir/two words.go"`)
	if !ok || oldP != "plain/dir/a.go" || newP != "dir/two words.go" {
		t.Fatalf("SplitDiffGitHeaderPair mixed = (%q, %q, %v)", oldP, newP, ok)
	}

	nested := "diff --git a/sub/f.go b/sub/f.go\n--- a/sub/f.go\n+++ b/sub/f.go\n@@ -1 +1 @@\n-old\n+new\n*** End of File\n"
	rendered := RenderUnifiedDiffBlock(FileChangeMeta{
		Path:      "sub/f \"1\".go",
		Kind:      "add",
		Additions: 1,
		Diff:      nested,
	})
	if strings.Count(rendered, "diff --git ") != 1 || !strings.Contains(rendered, "new file mode 100644\n--- /dev/null\n+++ \"b/sub/f \\\"1\\\".go\"\n@@ -1 +1 @@\n-old\n+new\n") {
		t.Fatalf("unexpected rendered diff block:\n%s", rendered)
	}
	if files, adds, dels := ParseDiffLineStats(rendered); files != 1 || adds != 1 || dels != 1 {
		t.Fatalf("ParseDiffLineStats = (%d, %d, %d), want (1, 1, 1)", files, adds, dels)
	}
	legacy := "--- a/legacy.go\n+++ b/legacy.go\n@@ -1 +1 @@\n-a\n+b\n"
	if files, adds, dels := ParseDiffLineStats(legacy); files != 1 || adds != 1 || dels != 1 {
		t.Fatalf("legacy ParseDiffLineStats = (%d, %d, %d), want (1, 1, 1)", files, adds, dels)
	}
}
