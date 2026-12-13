package chat

import (
	"strings"
	"testing"

	"kong/locales"
	"pgregory.net/rapid"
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

func TestAgentTitleIsNormalizedAgreesWithTheFullCleanup(t *testing.T) {
	alphabet := []string{"a", "B", "中", " ", "  ", "\t", "\n", "\r\n", " ", "　", "#", "# ", "> ", "- ", "* ", "+ ", "1. ", "2) ", "`", "*", "x"}
	rapid.Check(t, func(rt *rapid.T) {
		title := strings.Join(rapid.SliceOfN(rapid.SampledFrom(alphabet), 0, 10).Draw(rt, "parts"), "")
		if agentTitleIsNormalized(title) {
			if got := joinAgentTitleLines(title); got != title {
				rt.Fatalf("agentTitleIsNormalized(%q) but the full cleanup gives %q", title, got)
			}
		}
	})
	for _, title := range []string{"Fix the login page", "**Ship** `v2` notes", "中文 标题"} {
		if !agentTitleIsNormalized(title) {
			t.Errorf("agentTitleIsNormalized(%q) = false, want true", title)
		}
	}
}
