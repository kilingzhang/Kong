package main

import "kong/internal/citation"

const (
	assistantCitationVersion           = citation.Version
	assistantCitationProtocol          = citation.Protocol
	assistantCitationHrefPrefix        = citation.HrefPrefix
	assistantCitationMaxTextLength     = citation.MaxTextLength
	assistantCitationMaxCommentLength  = citation.MaxCommentLength
	assistantCitationContextLength     = citation.ContextLength
	assistantCitationMaxIDLength       = citation.MaxIDLength
	assistantCitationMaxSafeInteger    = citation.MaxSafeInteger
	assistantCitationMaxHrefLength     = citation.MaxHrefLength
	assistantCitationProviderTag       = citation.ProviderTag
	assistantCitationProviderTagClosed = citation.ProviderTagClosed
)

type (
	assistantCitation              = citation.Citation
	assistantCitationProviderEntry = citation.ProviderEntry
)

type assistantCitationMatch struct {
	citation assistantCitation
	source   string
	start    int
	end      int
}

func assistantCitationComment(c assistantCitation) string { return citation.Comment(c) }
func assistantCitationRuneLen(s string) int               { return citation.RuneLen(s) }
func assistantCitationSelector(source string, start, end int) (assistantCitation, bool) {
	return citation.Selector(source, start, end)
}
func findAssistantCitationRange(source string, c assistantCitation) (int, int, bool) {
	return citation.FindRange(source, c)
}
func withAssistantCitationComment(c assistantCitation, comment string) assistantCitation {
	return citation.WithComment(c, comment)
}
func formatAssistantCitationHref(c assistantCitation) string { return citation.FormatHref(c) }
func parseAssistantCitationHref(href string) (assistantCitation, bool) {
	return citation.ParseHref(href)
}
func serializeAssistantCitation(c assistantCitation) string { return citation.Serialize(c) }
func assistantCitationLabel(c assistantCitation) string     { return citation.Label(c) }
func collectAssistantCitations(text string) []assistantCitationMatch {
	raw := citation.Collect(text)
	if len(raw) == 0 {
		return nil
	}
	out := make([]assistantCitationMatch, len(raw))
	for i, m := range raw {
		out[i] = assistantCitationMatch{citation: m.Citation, source: m.Source, start: m.Start, end: m.End}
	}
	return out
}
func assistantCitationsToPlainText(prompt string) string { return citation.ToPlainText(prompt) }
func expandAssistantCitationsForProvider(prompt string) string {
	return citation.ExpandForProvider(prompt)
}
func renderAssistantCitationsAsText(prompt string) string { return citation.RenderAsText(prompt) }
func restoreAssistantCitationsInPrompt(prompt string) string {
	return citation.RestoreInPrompt(prompt)
}
