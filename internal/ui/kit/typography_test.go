package kit

import "testing"

// TestAFontIsTheChoiceThenTheSystems: every role ends in the system's own font,
// so a font the device lacks never leaves another one in its place.
func TestAFontIsTheChoiceThenTheSystems(t *testing.T) {
	for _, tc := range []struct{ got, want string }{
		{TextFont(""), ""},
		{TextFont(" Avenir Next "), "Avenir Next, system-ui"},
		{CodeFont(""), "monospace"},
		{CodeFont("monospace"), "monospace"},
		{CodeFont("SF Mono"), "SF Mono, monospace"},
		{TerminalFont("", ""), "monospace"},
		{TerminalFont("", "Menlo"), "Menlo, monospace"},
		{TerminalFont("monospace", "Menlo"), "monospace"},
		{TerminalFont("Monaco", "Menlo"), "Monaco, monospace"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}
