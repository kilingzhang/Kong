package translate

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// sourceText draws translation-like text: CJK, Latin, Markdown punctuation,
// angle brackets, and every kind of line break, so tag look-alikes and edge
// whitespace both occur.
func sourceText() *rapid.Generator[string] {
	return rapid.StringOf(rapid.SampledFrom([]rune("ab 中文\n\r\t<>/_#*`KONGSRC")))
}

func edgeSpace() *rapid.Generator[string] {
	return rapid.StringOf(rapid.SampledFrom([]rune(" \t\r\n")))
}

// TestProp_SourceBoundaryTagsLeaveUntaggedTextUnchanged: text that does not
// carry this request's delimiter tags passes through the stripper unchanged.
// Regression for 0f73db29: the stripper must only ever remove the wrapper.
func TestProp_SourceBoundaryTagsLeaveUntaggedTextUnchanged(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		openTag, closeTag, _ := wrapTranslationSource(MaskedText{Prefix: newMarkerPrefix()})
		s := sourceText().Draw(rt, "s")
		if strings.Contains(s, openTag) || strings.Contains(s, closeTag) {
			rt.Skip("drew the request's own tag")
		}
		if got := stripSourceBoundaryTags(s, openTag, closeTag); got != s {
			rt.Fatalf("stripSourceBoundaryTags(%q) = %q, want unchanged", s, got)
		}
	})
}

// TestProp_SourceBoundaryTagsEchoRoundTrip: when a model echoes the wrapped
// source back (tags included, padded with any whitespace), stripping returns
// the source; only edge whitespace may differ, which callers trim anyway.
// Regression for 0f73db29: delimiter tags must never reach the user.
func TestProp_SourceBoundaryTagsEchoRoundTrip(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		masked := MaskedText{Prefix: newMarkerPrefix(), Text: sourceText().Draw(rt, "source")}
		openTag, closeTag, wrapped := wrapTranslationSource(masked)
		if strings.Count(wrapped, openTag) != 1 || strings.Count(wrapped, closeTag) != 1 {
			rt.Fatalf("wrapped source must hold each tag exactly once: %q", wrapped)
		}
		echoed := edgeSpace().Draw(rt, "lead") + wrapped + edgeSpace().Draw(rt, "trail")
		got := stripSourceBoundaryTags(echoed, openTag, closeTag)
		if strings.TrimSpace(got) != strings.TrimSpace(masked.Text) {
			rt.Fatalf("echo of %q stripped to %q", masked.Text, got)
		}
	})
}

// TestProp_StreamingPartialNeverShowsDelimiterTags: every streaming prefix of
// an echoed, wrapped translation is shown without any part of either delimiter
// tag, and the shown text is always a prefix of the final translation (edge
// whitespace aside), so the UI never flashes markup that later disappears.
func TestProp_StreamingPartialNeverShowsDelimiterTags(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		text := rapid.StringOf(rapid.SampledFrom([]rune("ab 中文<>/"))).Draw(rt, "translation")
		masked := MaskedText{Prefix: newMarkerPrefix(), Text: text}
		openTag, closeTag, wrapped := wrapTranslationSource(masked)
		echoed := edgeSpace().Draw(rt, "lead") + wrapped
		final := stripSourceBoundaryTags(echoed, openTag, closeTag)
		for end := 0; end <= len(echoed); end++ {
			shown := masked.RestorePartial(stripPartialSourceBoundaryTags(echoed[:end], openTag, closeTag))
			if strings.Contains(shown, "KONG_SRC") {
				rt.Fatalf("prefix %q shows a delimiter tag: %q", echoed[:end], shown)
			}
			if !strings.HasPrefix(strings.TrimSpace(final), strings.TrimSpace(shown)) {
				rt.Fatalf("prefix %q shows %q, which the final %q does not start with", echoed[:end], shown, final)
			}
		}
	})
}
