package chat

import "testing"

func TestAgentComposerCommandToken(t *testing.T) {
	for _, tc := range []struct {
		draft     string
		start     int
		end       int
		name      string
		wantMatch bool
	}{
		{draft: "/btw xxxxxx", start: 0, end: 4, name: "btw", wantMatch: true},
		{draft: "  /goal fix it", start: 2, end: 7, name: "goal", wantMatch: true},
		{draft: "/btw\nnext line", start: 0, end: 4, name: "btw", wantMatch: true},
		{draft: "/btw", wantMatch: false},
		{draft: "/btw/foo", wantMatch: false},
		{draft: "text /btw x", wantMatch: false},
		{draft: " / ", wantMatch: false},
	} {
		start, end, name, ok := agentComposerCommandToken(tc.draft)
		if ok != tc.wantMatch || start != tc.start || end != tc.end || name != tc.name {
			t.Errorf("%q => (%d, %d, %q, %v), want (%d, %d, %q, %v)",
				tc.draft, start, end, name, ok, tc.start, tc.end, tc.name, tc.wantMatch)
		}
	}
}

func TestAgentComposerTokenChipSelection(t *testing.T) {
	chip := agentComposerTokenChip{Start: 2, End: 8}
	for _, tc := range []struct {
		anchor     int
		caret      int
		wantAnchor int
		wantCaret  int
	}{
		// Interior single caret snaps to chip end.
		{anchor: 3, caret: 3, wantAnchor: 8, wantCaret: 8},
		{anchor: 7, caret: 7, wantAnchor: 8, wantCaret: 8},
		// Boundary carets stay unchanged.
		{anchor: 2, caret: 2, wantAnchor: 2, wantCaret: 2},
		{anchor: 8, caret: 8, wantAnchor: 8, wantCaret: 8},
		// Forward range selection ending inside expands to End.
		{anchor: 0, caret: 5, wantAnchor: 0, wantCaret: 8},
		// Forward range selection starting inside expands to Start.
		{anchor: 4, caret: 10, wantAnchor: 2, wantCaret: 10},
		// Reverse range selection preserves direction while snapping outward.
		{anchor: 10, caret: 5, wantAnchor: 10, wantCaret: 2},
		{anchor: 5, caret: 0, wantAnchor: 8, wantCaret: 0},
		// Outside range stays unchanged.
		{anchor: 9, caret: 12, wantAnchor: 9, wantCaret: 12},
	} {
		gotA, gotC := chip.selection(tc.anchor, tc.caret)
		if gotA != tc.wantAnchor || gotC != tc.wantCaret {
			t.Errorf("chip.selection(%d, %d) = (%d, %d), want (%d, %d)",
				tc.anchor, tc.caret, gotA, gotC, tc.wantAnchor, tc.wantCaret)
		}
	}
}
