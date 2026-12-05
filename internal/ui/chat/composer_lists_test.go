package chat

import "testing"

func TestContinueComposerMarkdownList(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		caret     int
		want      string
		wantCaret int
		wantOK    bool
	}{
		{name: "number", text: "1. check", caret: 8, want: "1. check\n2. ", wantCaret: 12, wantOK: true},
		{name: "number grows", text: "9. check", caret: 8, want: "9. check\n10. ", wantCaret: 13, wantOK: true},
		{name: "parenthesized", text: "3) check", caret: 8, want: "3) check\n4) ", wantCaret: 12, wantOK: true},
		{name: "bullet", text: "- check", caret: 7, want: "- check\n- ", wantCaret: 10, wantOK: true},
		{name: "star bullet", text: "* check", caret: 7, want: "* check\n* ", wantCaret: 10, wantOK: true},
		{name: "nested bullet", text: "  - check", caret: 9, want: "  - check\n  - ", wantCaret: 14, wantOK: true},
		{name: "task", text: "- [x] check", caret: 11, want: "- [x] check\n- [ ] ", wantCaret: 18, wantOK: true},
		{name: "quote", text: "> check", caret: 7, want: "> check\n> ", wantCaret: 10, wantOK: true},
		{name: "second line", text: "intro\n2. check", caret: 14, want: "intro\n2. check\n3. ", wantCaret: 18, wantOK: true},
		{name: "empty bullet exits", text: "intro\n- ", caret: 8, want: "intro\n", wantCaret: 6, wantOK: true},
		{name: "empty number exits", text: "1. ", caret: 3, want: "", wantCaret: 0, wantOK: true},
		{name: "empty nested outdents", text: "  - ", caret: 4, want: "- ", wantCaret: 2, wantOK: true},
		{name: "empty quote exits", text: "> ", caret: 2, want: "", wantCaret: 0, wantOK: true},
		{name: "plain line", text: "hello", caret: 5, wantOK: false},
		{name: "mid line", text: "1. check", caret: 4, wantOK: false},
		{name: "no space after marker", text: "1.check", caret: 7, wantOK: false},
		{name: "not a list", text: "1. ", caret: 0, wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, caret, ok := continueComposerMarkdownList(tc.text, tc.caret)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if got != tc.want || caret != tc.wantCaret {
				t.Fatalf("got (%q, %d), want (%q, %d)", got, caret, tc.want, tc.wantCaret)
			}
		})
	}
}

func TestAutoSpaceComposerMarker(t *testing.T) {
	tests := []struct {
		name      string
		prev      string
		prevCaret int
		text      string
		caret     int
		want      string
		wantCaret int
		wantOK    bool
	}{
		{name: "bullet", prev: "", prevCaret: 0, text: "-", caret: 1, want: "- ", wantCaret: 2, wantOK: true},
		{name: "plus bullet", prev: "", prevCaret: 0, text: "+", caret: 1, want: "+ ", wantCaret: 2, wantOK: true},
		{name: "quote", prev: "", prevCaret: 0, text: ">", caret: 1, want: "> ", wantCaret: 2, wantOK: true},
		{name: "number", prev: "1", prevCaret: 1, text: "1.", caret: 2, want: "1. ", wantCaret: 3, wantOK: true},
		{name: "growing number", prev: "12", prevCaret: 2, text: "12.", caret: 3, want: "12. ", wantCaret: 4, wantOK: true},
		{name: "parenthesized", prev: "1", prevCaret: 1, text: "1)", caret: 2, want: "1) ", wantCaret: 3, wantOK: true},
		{name: "indented", prev: "  ", prevCaret: 2, text: "  -", caret: 3, want: "  - ", wantCaret: 4, wantOK: true},
		{name: "second line", prev: "intro\n1", prevCaret: 7, text: "intro\n1.", caret: 8, want: "intro\n1. ", wantCaret: 9, wantOK: true},
		{name: "after chinese line", prev: "你好\n", prevCaret: 3, text: "你好\n-", caret: 4, want: "你好\n- ", wantCaret: 5, wantOK: true},
		{name: "already spaced", prev: "-", prevCaret: 1, text: "- ", caret: 2, wantOK: false},
		{name: "space after added space", prev: "- ", prevCaret: 2, text: "-  ", caret: 3, wantOK: false},
		{name: "mid line dash", prev: "abc", prevCaret: 3, text: "abc-", caret: 4, wantOK: false},
		{name: "dash before text", prev: "abc", prevCaret: 0, text: "-abc", caret: 1, wantOK: false},
		{name: "bare digit", prev: "", prevCaret: 0, text: "1", caret: 1, wantOK: false},
		{name: "star starts emphasis", prev: "", prevCaret: 0, text: "*", caret: 1, wantOK: false},
		{name: "second number", prev: "1. ", prevCaret: 3, text: "1. 2", caret: 4, wantOK: false},
		{name: "backspace", prev: "- ", prevCaret: 2, text: "-", caret: 1, wantOK: false},
		{name: "pasted word", prev: "", prevCaret: 0, text: "- x", caret: 3, wantOK: false},
		{name: "text after marker", prev: "1", prevCaret: 1, text: "1.x", caret: 2, wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, caret, ok := autoSpaceComposerMarker(tc.prev, tc.prevCaret, tc.text, tc.caret)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if got != tc.want || caret != tc.wantCaret {
				t.Fatalf("got (%q, %d), want (%q, %d)", got, caret, tc.want, tc.wantCaret)
			}
		})
	}
}
