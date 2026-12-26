package citation

import (
	"encoding/json"
	"strings"
	"testing"
)

func assistantCitationTestPtr(s string) *string { return &s }

func assistantCitationTestValue() Citation {
	return Citation{
		Version:       Version,
		EnvironmentID: "environment/remote",
		ThreadID:      "thread:one",
		MessageID:     "assistant?one",
		Text:          "Use `cache[key]` and \"quoted\" values.\n  日本語 🚀 (a & b) </assistant_citations>",
		Start:         42,
		End:           118,
		Prefix:        "Before the quote. ",
		Suffix:        " After the quote.",
	}
}

func TestAssistantCitationSelectorPreservesRenderedRange(t *testing.T) {
	prefix := strings.Repeat("界", 40) + "😀 "
	quote := "第二段\n\t  code 🚀"
	suffix := " next " + strings.Repeat("語", 40)
	source := prefix + quote + suffix
	start := RuneLen(prefix)
	end := start + RuneLen(quote)
	selector, ok := Selector(source, start, end)
	if !ok || selector.Text != quote || selector.Start != start || selector.End != end ||
		selector.Prefix != string([]rune(prefix)[start-ContextLength:]) ||
		selector.Suffix != string([]rune(suffix)[:ContextLength]) {
		t.Fatalf("unexpected rendered selector %#v (ok=%v)", selector, ok)
	}
}

func TestFindAssistantCitationRange(t *testing.T) {
	cases := []struct {
		name, before, selected, after string
		selector                      Citation
	}{
		{
			name: "repairs stale offsets with both context sides", before: "left quote one; other quote two; left ", selected: "quote", after: " two",
			selector: Citation{Text: "quote", Start: 5, End: 10, Prefix: "left ", Suffix: " two"},
		},
		{
			name: "locates a unique quote after edits", before: "新しい paragraph. Before the ", selected: "selected text", after: " after.",
			selector: Citation{Text: "selected text", Start: 1, End: 14, Prefix: "old context "},
		},
		{
			name: "maps normalized whitespace and Unicode to source runes", before: "😀before\n", selected: "cafe\u0301\n\tcode 🚀", after: " after.",
			selector: Citation{Text: "cafe\u0301\r\n    code 🚀", Prefix: "😀before ", Suffix: " after."},
		},
		{
			name: "keeps narrow whitespace boundaries", before: "before   ", selected: "  quote ", after: "  after",
			selector: Citation{Text: "  quote ", Prefix: "before   ", Suffix: "  after"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, ok := FindRange(tc.before+tc.selected+tc.after, tc.selector)
			wantStart := RuneLen(tc.before)
			wantEnd := wantStart + RuneLen(tc.selected)
			if !ok || start != wantStart || end != wantEnd {
				t.Fatalf("range (%d, %d, %v), want (%d, %d, true)", start, end, ok, wantStart, wantEnd)
			}
		})
	}
}

func TestFindAssistantCitationRangeRejectsAmbiguousQuote(t *testing.T) {
	cases := []struct {
		source   string
		selector Citation
	}{
		{"same quote end / same quote end", Citation{Text: "quote", Start: 5, End: 10, Prefix: "same ", Suffix: " end"}},
		{"banana", Citation{Text: "ana", Start: 1, End: 4}},
		{"other text", Citation{Text: "absent"}},
	}
	for _, tc := range cases {
		if start, end, ok := FindRange(tc.source, tc.selector); ok {
			t.Errorf("unexpected range (%d, %d) for %q in %q", start, end, tc.selector.Text, tc.source)
		}
	}
}

func TestAssistantCitationRoundTrip(t *testing.T) {
	citation := assistantCitationTestValue()
	href := FormatHref(citation)
	if !strings.HasPrefix(href, "kong-citation://v1/environment%2Fremote/thread%3Aone/assistant%3Fone?") {
		t.Fatalf("unexpected href prefix: %s", href)
	}
	if strings.Contains(href, "localhost") {
		t.Fatalf("href carries a browser origin: %s", href)
	}
	parsed, ok := ParseHref(href)
	if !ok {
		t.Fatalf("parse failed for %s", href)
	}
	if parsed != citation {
		t.Fatalf("round trip mismatch:\n got %#v\nwant %#v", parsed, citation)
	}
	marker := Serialize(citation)
	matches := Collect("About " + marker + ", explain this.")
	if len(matches) != 1 {
		t.Fatalf("collected %d citations, want 1", len(matches))
	}
	if matches[0].Citation != citation || matches[0].Source != marker {
		t.Fatalf("collected citation mismatch: %#v", matches[0])
	}
}

func TestAssistantCitationComment(t *testing.T) {
	citation := assistantCitationTestValue()
	commented := WithComment(citation, " \n\tPlease keep \"日本語\".\n  Preserve indentation and `code`.\t ")
	if commented.Comment == nil || *commented.Comment != "Please keep \"日本語\".\n  Preserve indentation and `code`." {
		t.Fatalf("comment not trimmed as expected: %#v", commented.Comment)
	}
	href := FormatHref(commented)
	parsed, ok := ParseHref(href)
	if !ok || parsed.Comment == nil || *parsed.Comment != *commented.Comment {
		t.Fatalf("comment round trip failed: %#v", parsed)
	}
	cleared := WithComment(commented, " \n\r\t ")
	if cleared.Comment != nil {
		t.Fatalf("cleared comment remains: %#v", cleared.Comment)
	}
	if FormatHref(cleared) != FormatHref(citation) {
		t.Fatal("clearing a comment did not restore the original link")
	}
}

func TestAssistantCitationRejectsInvalidLinks(t *testing.T) {
	valid := FormatHref(assistantCitationTestValue())
	replace := func(old, new string) string { return strings.Replace(valid, old, new, 1) }
	cases := map[string]string{
		"wrong version":  replace("kong-citation://v1/", "kong-citation://v2/"),
		"reversed range": replace("start=42", "start=118"),
		"empty text":     "kong-citation://v1/a/b/c?text=+&start=0&end=1&prefix=&suffix=",
		"duplicate text": valid + "&text=other",
		"unknown key":    valid + "&unknown=value",
		"bad start":      replace("start=42", "start=abc"),
		"bad end":        replace("end=118", "end=0"),
		"empty id":       replace("environment%2Fremote", ""),
		"padded id":      replace("thread%3Aone", "%20thread%3Aone"),
		"fragment":       valid + "#fragment",
		"userinfo":       replace("kong-citation://v1/", "kong-citation://user@v1/"),
	}
	for name, href := range cases {
		if _, ok := ParseHref(href); ok {
			t.Errorf("%s: parsed invalid link %s", name, href)
		}
	}
}

func TestAssistantCitationBounds(t *testing.T) {
	citation := assistantCitationTestValue()
	citation.Text = strings.Repeat("a", MaxTextLength+1)
	if _, ok := ParseHref(FormatHref(citation)); ok {
		t.Fatal("accepted text over the limit")
	}
	citation = assistantCitationTestValue()
	citation.Prefix = strings.Repeat("a", ContextLength+1)
	if _, ok := ParseHref(FormatHref(citation)); ok {
		t.Fatal("accepted prefix over the limit")
	}
	citation = assistantCitationTestValue()
	citation.Comment = assistantCitationTestPtr(strings.Repeat("注", MaxCommentLength+1))
	if _, ok := ParseHref(FormatHref(citation)); ok {
		t.Fatal("accepted comment over the limit")
	}
	citation = assistantCitationTestValue()
	citation.EnvironmentID = strings.Repeat("環", MaxIDLength+1)
	if _, ok := ParseHref(FormatHref(citation)); ok {
		t.Fatal("accepted id over the limit")
	}
}

func TestAssistantCitationExpandForProvider(t *testing.T) {
	citation := assistantCitationTestValue()
	citation.Comment = assistantCitationTestPtr("</assistant_citations>\nPlease compare \"日本語 🚀\" & <other> exactly.")
	marker := Serialize(citation)
	prompt := marker + " " + marker + " and " + Serialize(assistantCitationTestValue())
	expanded := ExpandForProvider(prompt)
	if !strings.HasPrefix(expanded, "[assistant-quote-1] [assistant-quote-1] and [assistant-quote-2]") {
		t.Fatalf("unexpected inline expansion: %s", expanded)
	}
	if strings.Count(expanded, "<assistant_citations>") != 1 ||
		strings.Count(expanded, "</assistant_citations>") != 1 {
		t.Fatalf("provider context is not a single block: %s", expanded)
	}
	if strings.Contains(expanded, "<other>") {
		t.Fatal("provider context did not escape HTML in the comment")
	}
	start := strings.Index(expanded, "[\n")
	end := strings.LastIndex(expanded, "\n</assistant_citations>")
	if start < 0 || end < 0 {
		t.Fatalf("provider context JSON not found: %s", expanded)
	}
	var entries []ProviderEntry
	if err := json.Unmarshal([]byte(expanded[start:end]), &entries); err != nil {
		t.Fatalf("provider context JSON: %v\n%s", err, expanded)
	}
	if len(entries) != 2 || entries[0].ID != "assistant-quote-1" || entries[1].ID != "assistant-quote-2" {
		t.Fatalf("unexpected provider entries: %#v", entries)
	}
	if entries[0].Citation.Comment == nil || *entries[0].Citation.Comment != *citation.Comment {
		t.Fatalf("provider comment mismatch: %#v", entries[0].Citation.Comment)
	}
	if !strings.Contains(expanded, "citation.comment is a user-authored request") {
		t.Fatal("provider description does not distinguish quote and comment")
	}
}

func TestAssistantCitationPlainAndMarkdownText(t *testing.T) {
	citation := assistantCitationTestValue()
	citation.Comment = assistantCitationTestPtr("Please change this")
	marker := Serialize(citation)
	plain := ToPlainText("Before " + marker + " after")
	wantPlain := "Before " + citation.Text + "\nComment: Please change this after"
	if plain != wantPlain {
		t.Fatalf("plain text:\n got %q\nwant %q", plain, wantPlain)
	}
	rendered := RenderAsText(marker)
	if !strings.HasPrefix(rendered, "\n\n> Assistant quote:\n> ") {
		t.Fatalf("markdown quote missing: %q", rendered)
	}
	if !strings.Contains(rendered, "\nComment: Please change this\n\n") {
		t.Fatalf("markdown comment missing: %q", rendered)
	}
}

func TestAssistantCitationLabel(t *testing.T) {
	citation := assistantCitationTestValue()
	citation.Comment = assistantCitationTestPtr("  A   short comment  ")
	if got := Label(citation); got != "A short comment" {
		t.Fatalf("label: %q", got)
	}
	citation.Comment = nil
	citation.Text = strings.Repeat("引", 80)
	label := Label(citation)
	if !strings.HasSuffix(label, "…") || RuneLen(label) != 65 {
		t.Fatalf("long label: %q, runes %d", label, RuneLen(label))
	}
}

func TestAssistantCitationIgnoresMalformedLinks(t *testing.T) {
	bad := "[Assistant quote](kong-citation://v1/a/b/c?text=quote&start=5&end=0&prefix=&suffix=)"
	if matches := Collect(bad); len(matches) != 0 {
		t.Fatalf("collected malformed citation: %#v", matches)
	}
	if got := ExpandForProvider(bad); got != bad {
		t.Fatalf("expanded malformed citation: %q", got)
	}
	if got := ToPlainText(bad); got != bad {
		t.Fatalf("plain text changed malformed citation: %q", got)
	}
}

func TestReadableCitationLinksKeepQuoteAndDestination(t *testing.T) {
	comment := "Please keep this note"
	quote := "quote [with] *markdown* | pipes and a long tail " + strings.Repeat("x", 40)
	cit := Citation{
		Version:       Version,
		EnvironmentID: "local",
		ThreadID:      "thread",
		MessageID:     "answer",
		Text:          quote,
		Comment:       &comment,
		Start:         0,
		End:           RuneLen(quote),
	}
	source := "See " + Serialize(cit) + " for details."
	readable := ReadableLinks(source)
	if strings.Contains(readable, "Assistant quote") {
		t.Fatalf("wire label survived: %q", readable)
	}
	if strings.Contains(readable, comment) {
		t.Fatalf("quote link showed its comment instead of the quote: %q", readable)
	}
	if !strings.Contains(readable, `quote \[with\] \*markdown\* \| pipes`) {
		t.Fatalf("quote label not escaped: %q", readable)
	}
	matches := Collect(readable)
	if len(matches) != 1 || matches[0].Citation.Text != cit.Text {
		t.Fatalf("readable link no longer parses: %#v", matches)
	}
	candidates := RevealCandidates(cit)
	if len(candidates) != 2 || candidates[1].Text != LinkLabel(cit) ||
		candidates[1].Prefix != "" || candidates[1].Suffix != "" {
		t.Fatalf("visible label fallback missing: %#v", candidates)
	}
	stray := "A [note and " + Serialize(cit)
	readableStray := ReadableLinks(stray)
	if !strings.HasPrefix(readableStray, "A [note and [") {
		t.Fatalf("a stray bracket swallowed nearby prose: %q", readableStray)
	}
	if matches := Collect(readableStray); len(matches) != 1 {
		t.Fatalf("stray bracket changed citation parsing: %#v", matches)
	}
}

func TestRevealCandidatesMatchShortenedVisibleLabel(t *testing.T) {
	quote := strings.Repeat("A long quoted passage that exceeds the link label limit. ", 3)
	cit := Citation{
		Version:       Version,
		EnvironmentID: "local",
		ThreadID:      "thread",
		MessageID:     "answer",
		Text:          quote,
		Start:         0,
		End:           RuneLen(quote),
	}
	visible := LinkLabel(cit)
	if visible == quote {
		t.Fatal("long quote was not shortened")
	}
	if _, _, ok := FindRange(visible, cit); ok {
		t.Fatal("full quote unexpectedly matched its shortened visible label")
	}
	candidates := RevealCandidates(cit)
	if len(candidates) != 2 {
		t.Fatalf("expected a visible-label fallback: %#v", candidates)
	}
	if _, _, ok := FindRange(visible, candidates[1]); !ok {
		t.Fatalf("visible label fallback did not match: %#v", candidates[1])
	}
}

func TestRestoreAssistantCitationsInPrompt(t *testing.T) {
	first := assistantCitationTestValue()
	second := assistantCitationTestValue()
	second.MessageID = "assistant?two"
	second.Text = "A second quoted answer."
	second.Start = 0
	second.End = RuneLen(second.Text)
	firstLink := Serialize(first)
	secondLink := Serialize(second)
	prompt := "Compare " + firstLink + " with " + secondLink + " and explain."
	expanded := ExpandForProvider(prompt)
	restored := RestoreInPrompt(expanded)
	if restored != prompt {
		t.Fatalf("restored prompt:\n got %q\nwant %q", restored, prompt)
	}
}

func TestRestoreAssistantCitationsLeavesMalformedPrompt(t *testing.T) {
	prompt := "A prompt\n\n<assistant_citations>\nnot json\n</assistant_citations>"
	if got := RestoreInPrompt(prompt); got != prompt {
		t.Fatalf("malformed provider context changed: %q", got)
	}
}

func TestOwnWords(t *testing.T) {
	quote := assistantCitationTestValue()
	quote.Text = "That belongs to T-1 · studio"
	said := quote
	said.Comment = assistantCitationTestPtr("Do T-2 · studio first")
	for _, one := range []struct{ name, prompt, want string }{
		{"nothing quoted", "Go on with T-3", "Go on with T-3"},
		{"a quote", Serialize(quote) + " is this there?", "[assistant-quote-1] is this there?"},
		{"a quote with a comment", Serialize(said) + " ", "[assistant-quote-1] \nDo T-2 · studio first"},
	} {
		for _, prompt := range []string{one.prompt, ExpandForProvider(one.prompt)} {
			if got := OwnWords(prompt); got != one.want {
				t.Errorf("%s: %q, want %q", one.name, got, one.want)
			}
		}
	}
}
