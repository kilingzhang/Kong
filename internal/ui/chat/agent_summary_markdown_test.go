package chat

import (
	"testing"

	"kong/locales"
)

func TestNormalizeAgentTitleMarkdownSourceStripsBlockMarkers(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{name: "heading", in: "## **Ship** `v2`", want: "**Ship** `v2`"},
		{name: "quote and bullet", in: "> - **Ship** `v2`", want: "**Ship** `v2`"},
		{name: "ordered item", in: "3. **Ship** `v2`", want: "**Ship** `v2`"},
		{name: "multiple lines", in: "**Ship**\n`v2`", want: "**Ship** `v2`"},
		{name: "heading on later line", in: "**Ship** `v2`\n# Notes", want: "**Ship** `v2` Notes"},
		{name: "list on later line", in: "**Ship**\n- Notes", want: "**Ship** Notes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeAgentTitleMarkdownSource(tc.in); got != tc.want {
				t.Fatalf("normalizeAgentTitleMarkdownSource(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAgentSessionReferenceDisplayTitleCleansMarkdown(t *testing.T) {
	ref := AgentSessionReference{Title: "**Ship** `v2`"}
	if got, want := ref.displayTitle(locales.In("en")), "Ship v2"; got != want {
		t.Fatalf("displayTitle() = %q, want %q", got, want)
	}
}
