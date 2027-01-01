package kit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestKeepLines(t *testing.T) {
	got := KeepLines("One\ntwo\n\n- three\n- four\n```\na\nb\n```\n## five\nsix\n(seven)", nil)
	if want := "One  \ntwo\n\n- three\n- four\n```\na\nb\n```\n## five\nsix  \n(seven)"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// TestMarkdownTextReadsAsItWasWritten draws a text with lines of its own and a
// picture, which is not fetched.
func TestMarkdownTextReadsAsItWasWritten(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(400)).Children(func() {
			MarkdownText("one\ntwo\n\n![a map](https://example.com/map.png)", nil).Style(s.Width(s.Fill))
		})
	}, 400, 300)
	tt.Frame()
	if tt.HasText("one two") || !tt.HasText("a map") {
		t.Errorf("it reads %q", tt.Texts())
	}
}
