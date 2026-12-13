package agentproto

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func IsRootAgentPath(agentPath string) bool {
	trimmed := strings.TrimSpace(agentPath)
	return trimmed == "/root" || trimmed == "root"
}

// FormatSubagentDisplayTitle converts a wire agentPath like "/root/shared_markup_entry"
// or fallback role/title into a readable label ("Shared Markup Entry").
func FormatSubagentDisplayTitle(agentPath, role, fallbackTitle, threadID string) string {
	if formatted := formatAgentPathSegment(agentPath); formatted != "" {
		return formatted
	}
	if cleanRole := formatSubagentTokenWords(role); cleanRole != "" && !strings.EqualFold(cleanRole, "root") {
		return cleanRole
	}
	fb := strings.TrimSpace(fallbackTitle)
	if fb != "" && !IsRootAgentPath(fb) {
		return fb
	}
	tid := strings.TrimSpace(threadID)
	if len(tid) > 6 {
		return "Agent " + tid[len(tid)-6:]
	}
	if tid != "" {
		return "Agent " + tid
	}
	return "Subagent"
}

func formatAgentPathSegment(rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || IsRootAgentPath(trimmed) {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	var nonEmpty []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}
	if len(nonEmpty) == 1 && strings.EqualFold(nonEmpty[0], "root") {
		return ""
	}
	seg := nonEmpty[len(nonEmpty)-1]
	return formatSubagentTokenWords(seg)
}

func formatSubagentTokenWords(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '_' || r == '-' || unicode.IsSpace(r)
	})
	if len(fields) == 0 {
		return ""
	}
	for i, w := range fields {
		runes := []rune(w)
		if len(runes) == 0 {
			continue
		}
		runes[0] = unicode.ToUpper(runes[0])
		fields[i] = string(runes)
	}
	return strings.Join(fields, " ")
}

// CleanSubagentResultPreview strips common markdown markers and collapses whitespace
// into a bounded preview suitable for inline subagent rows and tooltips.
func CleanSubagentResultPreview(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	joined := s
	if !previewTextIsClean(s) {
		joined = cleanPreviewText(s)
	}
	if maxRunes <= 0 {
		return joined
	}
	if utf8.RuneCountInString(joined) <= maxRunes {
		return joined
	}
	runes := []rune(joined)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
}

// previewTextIsClean reports whether cleanPreviewText would return s, a
// trimmed and nonempty text, unchanged: one single-spaced line with no block
// marker at its start and no emphasis or code markers. Most labels are
// already clean, and lists clean every label each frame.
func previewTextIsClean(s string) bool {
	if s[0] == '#' || s[0] == '>' || strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") ||
		strings.Contains(s, "**") || strings.Contains(s, "__") || strings.IndexByte(s, '`') >= 0 {
		return false
	}
	return SingleSpaced(s)
}

// SingleSpaced reports whether s reads the same with its whitespace
// collapsed, as strings.Join(strings.Fields(s), " ") collapses it: no space
// at either end, and none but single ASCII spaces between words. Text drawn
// every frame is usually in that form already, which this checks without
// allocating.
func SingleSpaced(s string) bool {
	prevSpace := true // so a leading space counts as a run
	for _, r := range s {
		space := unicode.IsSpace(r)
		if space && (r != ' ' || prevSpace) {
			return false
		}
		prevSpace = space
	}
	return !prevSpace || s == ""
}

func cleanPreviewText(s string) string {
	lines := strings.Split(s, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for strings.HasPrefix(line, "#") || strings.HasPrefix(line, ">") {
			line = strings.TrimSpace(strings.TrimLeft(line, "#>"))
		}
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			line = strings.TrimSpace(line[2:])
		}
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	joined := strings.Join(cleaned, " ")
	joined = strings.ReplaceAll(joined, "**", "")
	joined = strings.ReplaceAll(joined, "__", "")
	joined = strings.ReplaceAll(joined, "`", "")
	return strings.Join(strings.Fields(joined), " ")
}
