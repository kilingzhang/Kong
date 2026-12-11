package citation

import (
	"encoding/json"
	"regexp"
	"strings"

	"kong/internal/promptref"
)

// promptSessionReferencePattern matches one serialized session reference. The
// body excludes angle brackets, brackets and line breaks so a malformed or
// truncated reference cannot swallow the surrounding prompt.
var promptSessionReferencePattern = regexp.MustCompile(
	regexp.QuoteMeta(promptref.SessionOpen) + `(\{[^\r\n<\[]*\})` + regexp.QuoteMeta(promptref.SessionClose),
)

// maxPromptDisplayPasses bounds the rewrite. A referenced session's stored
// title can itself embed an older serialized reference, and each pass peels
// one layer.
const maxPromptDisplayPasses = 4

// PromptDisplayText converts a raw user prompt into display-safe plain text.
// Prompts carry machine-readable references inline: session_reference tags for
// dragged sessions and kong-citation links for quoted replies and attached
// files. The composer and transcript render those as chips; labels, tooltips
// and plain-text previews must show the referenced title instead of the wire
// payload. Provider context blocks are removed for the same reason.
func PromptDisplayText(raw string) string {
	text := raw
	for range maxPromptDisplayPasses {
		next := promptDisplayPass(text)
		if next == text {
			return next
		}
		text = next
	}
	// Nesting deeper than the pass budget still must not show wire markers.
	if open := strings.Index(text, promptref.SessionOpen+"{"); open >= 0 {
		text = text[:open]
	}
	text = strings.ReplaceAll(text, promptref.SessionClose, "")
	return strings.TrimSpace(text)
}

func promptDisplayPass(raw string) string {
	text := RestoreInPrompt(raw)
	if open := strings.LastIndex(text, promptref.AssistantCitationsOpen); open >= 0 {
		text = text[:open]
	}
	rewroteReference := false
	if strings.Contains(text, promptref.SessionOpen) {
		matches := promptSessionReferencePattern.FindAllStringSubmatchIndex(text, -1)
		rewroteReference = len(matches) > 0
		var out strings.Builder
		cursor := 0
		for _, match := range matches {
			out.WriteString(text[cursor:match[0]])
			var ref struct {
				SessionID string `json:"session_id"`
				AgentType string `json:"agent_type"`
				ServerID  string `json:"server_id"`
				Title     string `json:"title"`
			}
			if err := json.Unmarshal([]byte(text[match[2]:match[3]]), &ref); err == nil &&
				ref.SessionID != "" && ref.AgentType != "" && ref.ServerID != "" {
				out.WriteString(strings.TrimSpace(ref.Title))
			}
			cursor = match[1]
		}
		out.WriteString(text[cursor:])
		text = out.String()
	}

	if matches := Collect(text); len(matches) > 0 {
		var out strings.Builder
		cursor := 0
		for _, match := range matches {
			out.WriteString(text[cursor:match.Start])
			out.WriteString(Label(match.Citation))
			cursor = match.End
		}
		out.WriteString(text[cursor:])
		text = out.String()
	}
	// Legacy titles can be cut off inside a serialized reference, which leaves
	// no closing tag for the pattern above to match. Only a pass that rewrote
	// nothing complete may treat a remaining open tag as such a title: a
	// rewritten reference can surface a nested one, whose closing tag the next
	// pass still needs.
	if !rewroteReference {
		if open := strings.Index(text, promptref.SessionOpen+"{"); open >= 0 {
			text = text[:open]
		}
		text = strings.ReplaceAll(text, promptref.SessionClose, "")
	}
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(text)
}
