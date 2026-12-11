//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeWireContentTruncatesOnRuneBoundary(t *testing.T) {
	raw := strings.Repeat("a", wireTraceMaxContentBytes-2) + "中" + "tail"
	content, rawBytes, truncated := sanitizeWireContent(raw)
	if !truncated {
		t.Fatal("expected oversized content to be truncated")
	}
	if rawBytes != len(raw) {
		t.Fatalf("raw byte count = %d, want %d", rawBytes, len(raw))
	}
	if !utf8.ValidString(content) {
		t.Fatalf("truncated content is not valid UTF-8: %q", content)
	}
	if strings.Contains(content, "中") {
		t.Fatalf("partial multibyte rune should be dropped, got suffix %q", content[len(content)-80:])
	}
	if !strings.Contains(content, "... [truncated for inspector display; full size ") {
		t.Fatalf("missing truncation marker: %q", content)
	}
}

func TestFormatWireTokensCompactShort(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1_000, "1K"},
		{1_500, "1.5K"},
		{48_000, "48K"},
		{196_000, "196K"},
		{999_499, "999K"},
		{999_500, "1M"},
		{999_999, "1M"},
		{1_000_000, "1M"},
		{1_500_000, "1.5M"},
		{999_500_000, "1B"},
		{1_000_000_000, "1B"},
		{1_500_000_000, "1.5B"},
		{-48_000, "-48K"},
	}
	for _, tc := range cases {
		if got := formatWireTokensCompactShort(tc.in); got != tc.want {
			t.Errorf("formatWireTokensCompactShort(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
