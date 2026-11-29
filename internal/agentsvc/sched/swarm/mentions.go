//go:build !ios && !android

package swarm

import (
	"kong/internal/agentproto"
	"slices"
	"strings"
)

// ParseMentions extracts deduplicated mention tokens (@name, @prefix, @all, @#channel) from text.
// Email-like sequences where '@' is preceded by an identifier character are ignored.
func ParseMentions(text string) []string {
	if text == "" {
		return nil
	}
	var out []string
	seen := make(map[string]bool)

	for i := 0; i < len(text); i++ {
		if text[i] != '@' {
			continue
		}
		if i > 0 && isMentionPrecursorBlocked(text[i-1]) {
			continue
		}
		j := i + 1
		if j >= len(text) {
			break
		}
		isChannel := false
		if text[j] == '#' {
			isChannel = true
			j++
		}
		start := j
		for j < len(text) && isMentionIdentChar(text[j]) {
			j++
		}
		if j == start {
			continue
		}
		ident := strings.ToLower(text[start:j])
		var tok string
		if isChannel {
			tok = "@#" + ident
		} else {
			tok = "@" + ident
		}
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
		i = j - 1
	}
	return out
}

func isMentionPrecursorBlocked(ch byte) bool {
	return isMentionIdentChar(ch) || ch == '.'
}

func isMentionIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') ||
		(ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') ||
		ch == '_' || ch == '-'
}

// HasDoneMarker reports whether text carries a canonical [done] completion marker,
// either at the start of the message or immediately following leading @mention tokens.
func HasDoneMarker(text string) bool {
	rest := strings.TrimSpace(text)
	for strings.HasPrefix(rest, "@") {
		sp := strings.IndexAny(rest, " \t\r\n")
		if sp < 0 {
			return false
		}
		rest = strings.TrimSpace(rest[sp:])
	}
	if len(rest) < len("[done]") {
		return false
	}
	if !strings.EqualFold(rest[:len("[done]")], "[done]") {
		return false
	}
	if len(rest) == len("[done]") {
		return true
	}
	next := rest[len("[done]")]
	return next == ' ' || next == '\t' || next == '\r' || next == '\n' || next == ':' || next == '-' || next == '.' || next == ','
}

// ParseScreenshots extracts ordered "Screenshot: <path> | <caption>" entries from a message's text.
func ParseScreenshots(seq int64, sender, text string, createdAtMs int64) []ScreenshotEntry {
	if text == "" {
		return nil
	}
	var entries []ScreenshotEntry
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if len(line) < len("screenshot:") {
			continue
		}
		if !strings.EqualFold(line[:len("screenshot:")], "screenshot:") {
			continue
		}
		body := strings.TrimSpace(line[len("screenshot:"):])
		if body == "" {
			continue
		}
		path := body
		caption := ""
		if pipe := strings.IndexByte(body, '|'); pipe >= 0 {
			path = strings.TrimSpace(body[:pipe])
			caption = strings.TrimSpace(body[pipe+1:])
		}
		if path == "" {
			continue
		}
		entries = append(entries, ScreenshotEntry{
			Seq:         seq,
			Sender:      sender,
			Path:        path,
			Caption:     caption,
			CreatedAtMs: createdAtMs,
		})
	}
	return entries
}

// MatchesMention reports whether any mention token in mentions addresses memberName
// (exact @name, group @prefix matching "<prefix>-*", broadcast @all, or subscribed @#channel).
func MatchesMention(mentions []string, memberName string, channels []string, plan *agentproto.SwarmPlan) bool {
	if len(mentions) == 0 {
		return false
	}
	target := strings.ToLower(strings.TrimSpace(memberName))
	if target == "" {
		return false
	}
	chanSet := make(map[string]bool, len(channels))
	for _, ch := range channels {
		c := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ch), "#"))
		if c != "" {
			chanSet[c] = true
		}
	}
	if plan != nil {
		for _, t := range plan.Tasks {
			if strings.EqualFold(strings.TrimSpace(t.Assignee), target) {
				if tid := strings.ToLower(strings.TrimSpace(t.ID)); tid != "" {
					chanSet[tid] = true
				}
			}
		}
	}

	for _, raw := range mentions {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		tok = strings.TrimPrefix(tok, "@")
		if tok == "all" {
			return true
		}
		if strings.HasPrefix(tok, "#") {
			ch := strings.TrimPrefix(tok, "#")
			if ch != "" && chanSet[ch] {
				return true
			}
			continue
		}
		if tok == target {
			return true
		}
		if strings.HasPrefix(target, tok+"-") {
			return true
		}
	}
	return false
}

// MentionsCoordinator reports whether mentions directly address the coordinator (excluding @all broadcasts).
func MentionsCoordinator(mentions []string) bool {
	for _, raw := range mentions {
		tok := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if tok == agentproto.SessionRoleCoordinator {
			return true
		}
	}
	return false
}

// NormalizeMemberName validates and canonicalizes a Swarm roster name.
func NormalizeMemberName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", ErrInvalidArgument
	}
	if name == "all" || name == "system" {
		return "", ErrInvalidArgument
	}
	for i := 0; i < len(name); i++ {
		if !isMentionIdentChar(name[i]) {
			return "", ErrInvalidArgument
		}
	}
	return name, nil
}

// NormalizeChannels canonicalizes a list of channel names without leading '#'.
func NormalizeChannels(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	for _, ch := range raw {
		norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ch), "#"))
		if norm == "" || slices.Contains(out, norm) {
			continue
		}
		out = append(out, norm)
	}
	return out
}
