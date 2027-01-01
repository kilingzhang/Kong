package chat

import (
	"strings"
	"unicode/utf8"
)

func agentIsMarkdownTableSeparatorLine(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	inner := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
	cells := strings.Split(inner, "|")
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		s := strings.TrimSpace(cell)
		if s == "" {
			return false
		}
		dashes := 0
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '-':
				dashes++
			case ':':
			default:
				return false
			}
		}
		if dashes == 0 {
			return false
		}
	}
	return true
}

func agentIsMarkdownListLine(line string) bool {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:]) != ""
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits >= 1 && digits <= 9 && digits+1 < len(line) && (line[digits] == '.' || line[digits] == ')') && (line[digits+1] == ' ' || line[digits+1] == '\t') {
		return strings.TrimSpace(line[digits+2:]) != ""
	}
	return false
}

func agentIsMarkdownHeadingLine(line string) bool {
	hashes := 0
	for hashes < len(line) && line[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 || hashes >= len(line) {
		return false
	}
	if line[hashes] != ' ' && line[hashes] != '\t' {
		return false
	}
	return strings.TrimSpace(line[hashes:]) != ""
}

// AgentIsRichCommentary classifies whether an intermediate commentary update is
// a standalone structured report (Markdown table, headed section, multi-item or
// multi-paragraph report, or long prose) that should remain visible inline even
// after newer short progress notes arrive in Minimal Streaming Mode.
func AgentIsRichCommentary(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	// Most notes are a line or two, and a long turn has thousands of them. No
	// letter weighs more than its bytes, so these can meet no rule below.
	if len(trimmed) < 300 && strings.IndexByte(trimmed, '|') < 0 {
		return false
	}
	charLen := utf8.RuneCountInString(trimmed)
	weightedLen := 0
	for _, r := range trimmed {
		if r >= 0x2E80 {
			weightedLen += 2
		} else {
			weightedLen++
		}
	}
	if charLen >= 900 || weightedLen >= 900 {
		return true
	}
	lines := strings.Split(trimmed, "\n")
	inFence := false
	hasFence := false
	hasHeading := false
	hasPipeRow := false
	hasTableSep := false
	listItems := 0
	paragraphs := 0
	inParagraph := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			hasFence = true
			if !inParagraph {
				paragraphs++
				inParagraph = true
			}
			continue
		}
		if inFence {
			continue
		}
		if line == "" {
			inParagraph = false
			continue
		}
		if !inParagraph {
			paragraphs++
			inParagraph = true
		}
		if agentIsMarkdownHeadingLine(line) {
			hasHeading = true
		}
		if strings.Count(line, "|") >= 2 {
			if agentIsMarkdownTableSeparatorLine(line) {
				hasTableSep = true
			} else {
				hasPipeRow = true
			}
		}
		if agentIsMarkdownListLine(line) {
			listItems++
		}
	}
	if hasPipeRow && hasTableSep {
		return true
	}
	if hasHeading && (charLen >= 300 || weightedLen >= 300) {
		return true
	}
	if charLen >= 450 || weightedLen >= 450 {
		if hasFence || listItems >= 3 || paragraphs >= 2 {
			return true
		}
	}
	return false
}
