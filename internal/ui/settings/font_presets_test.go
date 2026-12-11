package settings

import "testing"

func TestFontChoiceValue(t *testing.T) {
	cases := []struct {
		name, family, ui, mono string
	}{
		{"system default", "", "", ""},
		{"blank spaces", "  ", "", ""},
		{"shipped ui font", "PingFang SC", "PingFang SC", "__custom__"},
		{"added ui font", "LXGW WenKai", "LXGW WenKai", "__custom__"},
		{"shipped mono font", "Menlo", "__custom__", "Menlo"},
		{"added mono font", "Sarasa Mono SC", "__custom__", "Sarasa Mono SC"},
		{"font stack stays custom", "Inter, PingFang SC", "__custom__", "__custom__"},
	}
	for _, tc := range cases {
		if got := uiFontChoiceValue(tc.family); got != tc.ui {
			t.Errorf("%s: uiFontChoiceValue(%q) = %q, want %q", tc.name, tc.family, got, tc.ui)
		}
		if got := monoFontChoiceValue(tc.family); got != tc.mono {
			t.Errorf("%s: monoFontChoiceValue(%q) = %q, want %q", tc.name, tc.family, got, tc.mono)
		}
	}
}
