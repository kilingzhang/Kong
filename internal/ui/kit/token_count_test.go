package kit

import "testing"

func TestParseTokenCount(t *testing.T) {
	for text, want := range map[string]int64{
		"500000": 500_000, "500,000": 500_000, "500k": 500_000, " 2 M ": 2_000_000, "1.5m": 1_500_000, "50万": 500_000, "1，200": 1200,
		"3.0M tokens": 3_000_000, "1token": 1, "0.4k": 400, "1亿": 100_000_000, "2千": 2000,
	} {
		if got, ok := ParseTokenCount(text); !ok || got != want {
			t.Errorf("%q = %d, %v, want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "k", "soon", "-5", "0", "0.1", "nan", "inf", "1e40", "5 k k", "tokens"} {
		if got, ok := ParseTokenCount(text); ok {
			t.Errorf("%q = %d, want it refused", text, got)
		}
	}
	for _, n := range []int64{999, 12_000, 500_000, 3_000_000} {
		if got, ok := ParseTokenCount(FormatCompactTokenCount(n)); !ok || got != n {
			t.Errorf("%d written and read back is %d", n, got)
		}
	}
}
