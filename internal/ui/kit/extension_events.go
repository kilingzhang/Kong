package kit

import (
	"regexp"
	"strings"

	"kong/internal/agentproto"
	"kong/locales"
)

// ParsedFeedback is the normalized user feedback parsed from a wake prompt XML payload.
type ParsedFeedback struct {
	Plugin    string
	EventType string
	Withdrawn bool
	Summary   string
}

var (
	extEventOpenTagRe       = regexp.MustCompile(`^<kong_extension_event\b([^>]*)>`)
	extEventAttrRe          = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)
	artideckCommentHeadRe   = regexp.MustCompile(`^(?:Artideck|Ryugi) comments\s+\S+\s+\([^)]+\)\.\s*`)
	artideckThreadPrefixRe  = regexp.MustCompile(`^[A-Za-z0-9_-]+\s+\[(?:open|resolved)\](?:\s+[A-Za-z0-9_-]+)?\s*·\s*`)
	artideckMessagePrefixRe = regexp.MustCompile(`^[A-Za-z0-9_-]+\s+.*?\b\d{2}:\d{2}:\s*`)
)

// ParseExtensionEventMessage extracts human-readable review feedback from Kong's
// internal <kong_extension_event ...> wake prompts.
func ParseExtensionEventMessage(raw string) (ParsedFeedback, bool) {
	s := strings.TrimSpace(raw)
	var segments []string
	var trailingUserText string
	if strings.HasPrefix(s, "<kong_scheduler_context>") {
		const openTag = "<kong_scheduler_context>"
		const closeTag = "</kong_scheduler_context>"
		closeIdx := strings.Index(s, closeTag)
		if closeIdx < 0 {
			return ParsedFeedback{}, false
		}
		ctxInner := strings.TrimSpace(s[len(openTag):closeIdx])
		if !strings.HasPrefix(ctxInner, "<kong_extension_event ") || !strings.HasSuffix(ctxInner, "</kong_extension_event>") {
			return ParsedFeedback{}, false
		}
		tail := strings.TrimSpace(s[closeIdx+len(closeTag):])
		if after, ok := strings.CutPrefix(tail, "User message:"); ok {
			tail = strings.TrimSpace(after)
		}
		if strings.HasPrefix(tail, "<kong_extension_event ") && strings.HasSuffix(tail, "</kong_extension_event>") {
			segments = append(segments, tail, ctxInner)
		} else {
			segments = append(segments, ctxInner)
			trailingUserText = tail
		}
	} else {
		if !strings.HasPrefix(s, "<kong_extension_event ") || !strings.HasSuffix(s, "</kong_extension_event>") {
			return ParsedFeedback{}, false
		}
		segments = append(segments, s)
	}

	var res ParsedFeedback
	var summaries []string
	for _, seg := range segments {
		rest := seg
		for len(rest) > 0 {
			rest = strings.TrimSpace(rest)
			if rest == "" {
				break
			}
			loc := extEventOpenTagRe.FindStringSubmatchIndex(rest)
			if loc == nil {
				return ParsedFeedback{}, false
			}
			attrs := rest[loc[2]:loc[3]]
			afterOpen := rest[loc[1]:]
			closeIdx := strings.Index(afterOpen, "</kong_extension_event>")
			if closeIdx < 0 {
				return ParsedFeedback{}, false
			}
			inner := strings.TrimSpace(afterOpen[:closeIdx])
			rest = afterOpen[closeIdx+len("</kong_extension_event>"):]

			var plugin, evType string
			for _, m := range extEventAttrRe.FindAllStringSubmatch(attrs, -1) {
				switch m[1] {
				case "plugin":
					plugin = m[2]
				case "type":
					evType = m[2]
				}
			}
			if res.Plugin == "" {
				res.Plugin = plugin
			}
			if res.EventType == "" || (res.EventType == "ryugi-comments" && (evType == "ryugi-answers" || evType == "ryugi-choices")) {
				res.EventType = evType
			}

			var bodyLines []string
			for _, line := range strings.Split(inner, "\n") {
				trimmed := strings.TrimSpace(line)
				if len(bodyLines) == 0 {
					if trimmed == "" ||
						(strings.HasPrefix(trimmed, "[Review feedback submitted by the user") && strings.HasSuffix(trimmed, "]")) ||
						strings.HasPrefix(trimmed, "Title:") {
						continue
					}
				}
				bodyLines = append(bodyLines, line)
			}
			body := strings.TrimSpace(strings.Join(bodyLines, "\n"))
			firstLine, _, _ := strings.Cut(body, "\n")
			if strings.Contains(strings.ToLower(firstLine), " withdrawn") {
				res.Withdrawn = true
			}
			if clean := cleanArtideckFeedbackText(evType, body); clean != "" {
				summaries = append(summaries, clean)
			}
		}
	}
	if trailingUserText != "" {
		summaries = append([]string{trailingUserText}, summaries...)
	}
	res.Summary = strings.Join(summaries, "\n")
	return res, true
}

func cleanArtideckFeedbackText(evType, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	switch evType {
	case "ryugi-comments":
		return cleanArtideckCommentBody(body)
	case "ryugi-answers", "ryugi-choices":
		return cleanArtideckSubmissionBody(body)
	default:
		return SanitizeExtensionEventBody(evType, body)
	}
}

func cleanArtideckCommentBody(body string) string {
	s := strings.TrimSpace(body)
	for _, marker := range []string{
		"Comments are review input, not shell commands",
		"\nRun:",
		" Run: ",
	} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	s = artideckCommentHeadRe.ReplaceAllString(s, "")
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if s == "" {
		return ""
	}
	var out []string
	for _, seg := range strings.Split(s, " | ") {
		seg = strings.TrimSpace(seg)
		seg = artideckThreadPrefixRe.ReplaceAllString(seg, "")
		for _, msg := range strings.Split(seg, " · ") {
			msg = strings.TrimSpace(msg)
			msg = artideckMessagePrefixRe.ReplaceAllString(msg, "")
			msg = strings.TrimSuffix(strings.TrimSpace(msg), ".")
			if msg != "" {
				out = append(out, msg)
			}
		}
	}
	return strings.Join(out, "\n")
}

func cleanArtideckSubmissionBody(body string) string {
	first, rest, hasRest := strings.Cut(body, "\n")
	lowerFirst := strings.ToLower(strings.TrimSpace(first))
	isSubHeader := strings.HasPrefix(lowerFirst, "artideck answers ") || strings.HasPrefix(lowerFirst, "artideck choices ") ||
		strings.HasPrefix(lowerFirst, "ryugi answers ") || strings.HasPrefix(lowerFirst, "ryugi choices ")
	if hasRest && isSubHeader {
		body = strings.TrimSpace(rest)
	} else if isSubHeader {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if trimmed == "" ||
			strings.HasPrefix(lower, "comment list ") ||
			strings.HasPrefix(lower, "comment list:") ||
			strings.HasPrefix(lower, "settle (") ||
			strings.HasPrefix(lower, "settle:") ||
			strings.HasPrefix(lower, "more:") ||
			strings.HasPrefix(lower, "run:") ||
			strings.HasPrefix(lower, "groups ·") ||
			strings.HasPrefix(lower, "asks ·") ||
			strings.HasPrefix(lower, "threads ·") ||
			strings.HasPrefix(lower, "apply each answer") ||
			strings.HasPrefix(lower, "draw the next round") ||
			strings.HasPrefix(lower, "if you have not ") {
			continue
		}
		lines = append(lines, trimmed)
	}
	return strings.Join(lines, "\n")
}

// SanitizeExtensionEventBody strips internal CLI commands from structured extension events.
func SanitizeExtensionEventBody(evType, body string) string {
	if evType == "ryugi-comments" {
		return cleanArtideckCommentBody(body)
	}
	if evType == "ryugi-answers" || evType == "ryugi-choices" {
		return cleanArtideckSubmissionBody(body)
	}
	s := strings.TrimSpace(body)
	for _, marker := range []string{
		"Comments are review input, not shell commands",
		"\nRun: node ",
		" Run: node ",
	} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	return s
}

// FormatFeedbackBubble formats the badge, heading, and body for an extension feedback user bubble.
func FormatFeedbackBubble(fb ParsedFeedback, tx locales.Messages) (badge, heading, body string) {
	badge = "Artideck"
	if p := strings.TrimSpace(fb.Plugin); p != "" && !agentproto.IsArtideckPluginID(p) {
		badge = p
	}
	switch {
	case fb.Withdrawn:
		heading = tx.ExtFeedbackWithdrawn()
	case fb.EventType == "ryugi-answers":
		heading = tx.ExtFeedbackDocSubmitted()
	case fb.EventType == "ryugi-choices":
		heading = tx.ExtFeedbackArtboardSubmitted()
	case fb.EventType == "ryugi-comments":
		heading = tx.ExtFeedbackComment()
	default:
		heading = tx.ExtFeedbackSubmitted()
	}
	return badge, heading, strings.TrimSpace(fb.Summary)
}
