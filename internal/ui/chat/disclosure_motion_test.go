package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDisclosureReach(t *testing.T) {
	view := ui.Rect{Y: 50, W: 800, H: 600}
	for _, tc := range []struct {
		name         string
		h, top, want float32
		view         ui.Rect
	}{
		{"a short body moves through all of itself", 300, 200, 300, view},
		{"a long one through what the view can show", 190000, 200, 600, view},
		{"and through what of it is above the view", 190000, -950, 1600, view},
		{"before the view is laid out", 190000, 0, 190000, ui.Rect{}},
	} {
		if got := disclosureReach(tc.h, tc.top, tc.view); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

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
