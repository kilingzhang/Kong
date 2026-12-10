package agentproto

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// PreviewMarkdownBudget bounds the Markdown source of a latest-reply digest.
// Preview surfaces clamp what they show of it, so the rest of a long reply is
// never parsed for them.
const PreviewMarkdownBudget = 320

// previewMarkdownWireMaxBytes bounds the digest on the wire with room for the
// budget in four-byte runes plus the trailing ellipsis.
const previewMarkdownWireMaxBytes = 4*PreviewMarkdownBudget + 8

// PreviewMarkdownSource cuts a reply to PreviewMarkdownBudget. A cut keeps
// whole lines when the last line ends near the budget, so it does not split a
// list item or a heading from its text, and ends with an ellipsis.
func PreviewMarkdownSource(raw string) string {
	return PreviewMarkdownSourceWithBudget(raw, PreviewMarkdownBudget)
}

// PreviewMarkdownSourceWithBudget bounds Markdown source while preserving its
// inline syntax. It is used where a preview still goes through the transcript
// renderer, so stripping emphasis or code markers would lose the formatting.
func PreviewMarkdownSourceWithBudget(raw string, maxRunes int) string {
	text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n"))
	if maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	cut := cutAtRuneCount(text, maxRunes)
	if nl := strings.LastIndexByte(text[:cut], '\n'); nl > cut*3/4 {
		cut = nl
	}
	return strings.TrimRightFunc(text[:cut], unicode.IsSpace) + "…"
}

// PlainDigestText removes Markdown emphasis and code-span markers from a
// digest, so plain-text surfaces never show them as literal syntax.
func PlainDigestText(s string) string {
	s = strings.ReplaceAll(s, "**", "")
	return strings.ReplaceAll(s, "`", "")
}

// FinalAssistantReply returns the text of the last reply item in items, the
// item a transcript preview shows for a hydrated session.
func FinalAssistantReply(items []TurnItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == "assistant" && strings.TrimSpace(items[i].Text) != "" {
			return items[i].Text
		}
	}
	return ""
}

// AssistantReplyInTurns returns the text of the last reply item in turns. When
// turnID is not empty, only that turn is searched, so a digest keeps
// describing the turn it was computed from.
func AssistantReplyInTurns(turns []HydrateTurn, turnID string) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if turnID != "" && turns[i].TurnID != turnID {
			continue
		}
		if reply := FinalAssistantReply(turns[i].Items); reply != "" {
			return reply
		}
	}
	return ""
}

// cutAtRuneCount returns the byte index of the n-th rune of s, or len(s).
func cutAtRuneCount(s string, n int) int {
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}
