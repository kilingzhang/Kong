package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAssistantCitationStandalone(t *testing.T) {
	marker := serializeAssistantCitation(assistantCitationTestValue())
	standalone := "Before\n" + marker + "\nAfter"
	matches := collectAssistantCitations(standalone)
	if len(matches) != 1 || !assistantCitationStandalone(standalone, matches[0]) {
		t.Fatalf("standalone citation not recognized: %#v", matches)
	}
	inline := "Before " + marker + " after"
	matches = collectAssistantCitations(inline)
	if len(matches) != 1 || assistantCitationStandalone(inline, matches[0]) {
		t.Fatalf("inline citation recognized as standalone: %#v", matches)
	}
}

func TestAssistantCitationByteRangeToRune(t *testing.T) {
	text := "日本語" + serializeAssistantCitation(assistantCitationTestValue())
	start := len("日本語")
	end := len(text)
	runeStart, runeEnd := assistantCitationByteRangeToRune(text, start, end)
	if runeStart != 3 || runeEnd != assistantCitationRuneLen(text) {
		t.Fatalf("rune range: %d..%d", runeStart, runeEnd)
	}
}

func TestAssistantCitationCardSpans(t *testing.T) {
	p := uiColors(false)
	tones := agentTones{Secondary: p.Muted}
	whole := assistantCitationCardSpans(assistantCitation{Text: "全体\nの回答"}, p, tones)
	if len(whole) != 1 || whole[0].Text != "全体 の回答" || whole[0].Background != (ui.Color{}) {
		t.Fatalf("whole response preview: %#v", whole)
	}
	partial := assistantCitationCardSpans(assistantCitation{Prefix: "前文", Text: "引用", Suffix: "，后文"}, p, tones)
	if len(partial) != 3 || partial[0].Text != "…前文" || partial[1].Text != "引用" || partial[2].Text != "，后文…" {
		t.Fatalf("excerpt and context spans: %#v", partial)
	}
	if partial[0].Background != (ui.Color{}) || partial[1].Background != p.Accent.Alpha(0.13) || partial[2].Background != (ui.Color{}) {
		t.Fatalf("only the excerpt should use the theme accent: %#v", partial)
	}
}
