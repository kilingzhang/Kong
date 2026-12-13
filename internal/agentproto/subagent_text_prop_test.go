package agentproto

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestCleanPreviewShortcutMatchesFullCleanup checks that text the shortcut
// leaves alone is text the full cleanup would return unchanged.
func TestCleanPreviewShortcutMatchesFullCleanup(t *testing.T) {
	alphabet := []string{"a", "Z", "中", " ", "  ", "\t", "\n", "\r", " ", "#", "# ", ">", "> ", "- ", "* ", "-", "*", "**", "_", "__", "`", "x"}
	rapid.Check(t, func(rt *rapid.T) {
		s := strings.TrimSpace(strings.Join(rapid.SliceOfN(rapid.SampledFrom(alphabet), 1, 10).Draw(rt, "parts"), ""))
		if s == "" || !previewTextIsClean(s) {
			return
		}
		if got := cleanPreviewText(s); got != s {
			rt.Fatalf("previewTextIsClean(%q) but the full cleanup gives %q", s, got)
		}
	})
	for _, tc := range []struct{ in, want string }{
		{"Fix the login page", "Fix the login page"},
		{"## **Ship**  `v2`\n- notes", "Ship v2 notes"},
		{"a * b", "a * b"},
	} {
		if got := CleanSubagentResultPreview(tc.in, 0); got != tc.want {
			t.Errorf("CleanSubagentResultPreview(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := CleanSubagentResultPreview("abcdefghij", 6); got != "abc..." {
		t.Errorf("bounded preview = %q, want %q", got, "abc...")
	}
}

func TestSingleSpacedMatchesCollapsingTheSpaces(t *testing.T) {
	alphabet := []string{"a", "中", " ", "  ", "\t", "\n", " ", "　", "x"}
	rapid.Check(t, func(rt *rapid.T) {
		s := strings.Join(rapid.SliceOfN(rapid.SampledFrom(alphabet), 0, 8).Draw(rt, "parts"), "")
		want := strings.Join(strings.Fields(s), " ") == s
		if got := SingleSpaced(s); got != want {
			rt.Fatalf("SingleSpaced(%q) = %v, want %v", s, got, want)
		}
	})
}
