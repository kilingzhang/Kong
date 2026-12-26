package workbench

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown"
)

func TestLiveLinks(t *testing.T) {
	const here, gone = "kong://task/studio/i1", "kong://task/studio/i9"
	opts := &markdown.Options{CodeLink: func(text string) (string, bool) { return text, text == here }}
	for _, one := range []struct{ name, in, want string }{
		{"no link", "T-9 · studio", "T-9 · studio"},
		{"there", "See [T-1 · studio](" + here + ").", "See [T-1 · studio](" + here + ")."},
		{"gone", "See [T-9 · studio](" + gone + ").", "See T-9 · studio."},
		{"both", "[a](" + gone + ") [b](" + here + ") [c](" + gone + ")", "a [b](" + here + ") c"},
		{"looks stay", "**[the *shop* `x`](" + gone + " \"title\")** goes on", "**the *shop* `x`** goes on"},
		{"in a list and a table", "- 任务 [T-9](" + gone + ") 完成\n\n| a | b |\n| - | - |\n| [T-9](" + gone + ") | 2 |", "- 任务 T-9 完成\n\n| a | b |\n| - | - |\n| T-9 | 2 |"},
		{"by reference", "[T-9][1] is it\n\n[1]: " + gone, "T-9 is it\n\n[1]: " + gone},
		{"code stays as written", "`[T-9](" + gone + ")`\n\n```\n[T-9](" + gone + ")\n```", "`[T-9](" + gone + ")`\n\n```\n[T-9](" + gone + ")\n```"},
		{"other links stay", "[a](https://example.com) [b](/tmp/x.go)", "[a](https://example.com) [b](/tmp/x.go)"},
		{"still being written", "See [T-9 · studio](" + gone, "See [T-9 · studio](" + gone},
	} {
		if got := LiveLinks(one.in, opts); got != one.want {
			t.Errorf("%s: %q, want %q", one.name, got, one.want)
		}
	}
	if in := "[a](" + gone + ")"; LiveLinks(in, nil) != in || LiveLinks(in, &markdown.Options{}) != in {
		t.Error("where nobody knows what is there, a link stays")
	}
}

func BenchmarkLiveLinks(b *testing.B) {
	text := strings.Repeat("A line of a long answer with `code` and **more**.\n\n", 400) + "[T-9](kong://task/studio/i9)"
	opts := &markdown.Options{CodeLink: func(string) (string, bool) { return "", false }}
	for b.Loop() {
		LiveLinks(text, opts)
	}
}
