package chat

import "testing"

// Short notes are told apart without reading them through, except a table.
func TestShortNotesAreRichOnlyAsATable(t *testing.T) {
	for text, want := range map[string]bool{
		"I'm now checking how fast the other side changes its route.": false,
		"## Plan\n\n- one\n- two\n- three":                            false,
		"a | b":                                                       false,
		"| a | b |\n| --- | --- |\n| 1 | 2 |":                         true,
		"正在检查对方改变自身路由的速度有多快。":                                         false,
	} {
		if got := AgentIsRichCommentary(text); got != want {
			t.Errorf("AgentIsRichCommentary(%q) = %v, want %v", text, got, want)
		}
	}
}
