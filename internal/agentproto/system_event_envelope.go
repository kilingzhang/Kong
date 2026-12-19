package agentproto

import (
	"strings"
)

const (
	// TurnItemSourceSessionWake identifies a wake_when_done parent notification turn.
	TurnItemSourceSessionWake = "session_wake"
	// TurnItemSourceSessionHandoff identifies a session_handoff or background-seeded session turn.
	TurnItemSourceSessionHandoff = "session_handoff"
	// TurnItemSourceSessionMessage identifies a cross-session session_send delivery turn.
	TurnItemSourceSessionMessage = "session_message"
	// TurnItemSourceExtensionEvent identifies review feedback recorded in older transcripts by the
	// retired extension system, so history still renders it as a system notification.
	TurnItemSourceExtensionEvent = "extension_event"
	// TurnItemSourceSchedulerRelay identifies an internal Goal/Orchestrator/Swarm relay or continuation turn.
	TurnItemSourceSchedulerRelay = "scheduler_relay"
	// TurnItemSourceScriptEnded identifies the end of a command that a bot left running.
	TurnItemSourceScriptEnded = "script_ended"
	// TurnItemSourceBotRoutine identifies a bot routine run in the bot chat.
	TurnItemSourceBotRoutine = "bot_routine"
	// TurnItemSourceBotCheckIn identifies the primary bot's own look for work worth offering.
	TurnItemSourceBotCheckIn = "bot_check_in"
	// TurnItemSourceRoomWake identifies a turn a room woke: the person or another
	// member spoke to the member, or the room has work for it (docs/specs/hive.md 4.3).
	TurnItemSourceRoomWake = "room_wake"
	// TurnItemSourceBotHello identifies the hidden first turn in which a new primary bot introduces itself.
	TurnItemSourceBotHello = "bot_hello"
)

const (
	systemEventOpenTag  = "<kong_system_event>"
	systemEventCloseTag = "</kong_system_event>"
)

// SystemEventEnvelope wraps non-user automated prompts so models receive full instructions while
// Kong's live stream, history hydration, and title derivation normalize them into system notifications.
type SystemEventEnvelope struct {
	Kind            string
	Status          string
	Title           string
	SourceSessionID string
	Detail          string
	Ref             string // what the sender tracks the turn by, such as a bot routine run's ID
	Body            string
}

func sanitizeSystemEventHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

// FormatSystemEventPrompt encodes ev into the canonical <kong_system_event> prompt envelope.
func FormatSystemEventPrompt(ev SystemEventEnvelope) string {
	kind := sanitizeSystemEventHeader(ev.Kind)
	if kind == "" {
		kind = TurnItemSourceSchedulerRelay
	}
	var b strings.Builder
	b.WriteString(systemEventOpenTag)
	b.WriteByte('\n')
	b.WriteString("kind: ")
	b.WriteString(kind)
	b.WriteByte('\n')
	if status := sanitizeSystemEventHeader(ev.Status); status != "" {
		b.WriteString("status: ")
		b.WriteString(status)
		b.WriteByte('\n')
	}
	if title := sanitizeSystemEventHeader(ev.Title); title != "" {
		b.WriteString("title: ")
		b.WriteString(title)
		b.WriteByte('\n')
	}
	if srcID := sanitizeSystemEventHeader(ev.SourceSessionID); srcID != "" {
		b.WriteString("source_session_id: ")
		b.WriteString(srcID)
		b.WriteByte('\n')
	}
	if detail := sanitizeSystemEventHeader(ev.Detail); detail != "" {
		b.WriteString("detail: ")
		b.WriteString(detail)
		b.WriteByte('\n')
	}
	if ref := sanitizeSystemEventHeader(ev.Ref); ref != "" {
		b.WriteString("ref: ")
		b.WriteString(ref)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(strings.TrimSpace(ev.Body))
	b.WriteByte('\n')
	b.WriteString(systemEventCloseTag)
	return b.String()
}

// FormatSystemEventPrompts encodes one or more system event envelopes into a combined prompt.
func FormatSystemEventPrompts(evs []SystemEventEnvelope) string {
	if len(evs) == 0 {
		return ""
	}
	parts := make([]string, len(evs))
	for i, ev := range evs {
		parts[i] = FormatSystemEventPrompt(ev)
	}
	return strings.Join(parts, "\n\n")
}

// ParseSystemEventPrompts parses one or more canonical <kong_system_event> blocks as well as
// legacy single-event synthetic system prompts.
func ParseSystemEventPrompts(raw string) ([]SystemEventEnvelope, bool) {
	if evs, ok := parseSystemEventMultiStrict(raw); ok {
		return evs, true
	}
	cleaned := StripHandoffContext(raw)
	if cleaned != raw {
		if evs, ok := parseSystemEventMultiStrict(cleaned); ok {
			return evs, true
		}
	}
	if ev, ok := parseLegacyExtensionEventPrompt(cleaned); ok {
		return []SystemEventEnvelope{ev}, true
	}
	if ev, ok := parseLegacySessionWakePrompt(cleaned); ok {
		return []SystemEventEnvelope{ev}, true
	}
	if ev, ok := parseLegacySchedulerRelayPrompt(cleaned); ok {
		return []SystemEventEnvelope{ev}, true
	}
	return nil, false
}

// ParseSystemEventPrompt parses the first canonical or legacy system event envelope from raw.
func ParseSystemEventPrompt(raw string) (SystemEventEnvelope, bool) {
	evs, ok := ParseSystemEventPrompts(raw)
	if !ok || len(evs) == 0 {
		return SystemEventEnvelope{}, false
	}
	return evs[0], true
}

// IsSystemEventPrompt reports whether text is a system-injected event envelope rather than a human message.
func IsSystemEventPrompt(raw string) bool {
	_, ok := ParseSystemEventPrompts(raw)
	return ok
}

func parseSystemEventMultiStrict(raw string) ([]SystemEventEnvelope, bool) {
	rest := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if !strings.HasPrefix(rest, systemEventOpenTag+"\n") {
		return nil, false
	}
	out, ok := parseSystemEventBlocks(rest, make(map[string]bool))
	if !ok || len(out) == 0 {
		return nil, false
	}
	return out, true
}

// parseSystemEventBlocks parses rest as one or more canonical envelopes. A body may quote
// the close marker verbatim, so a candidate close is only accepted when the text after it
// is either empty or can itself be parsed as envelopes; otherwise the scan continues to
// the next close marker. failed memoizes suffixes that cannot be parsed.
func parseSystemEventBlocks(rest string, failed map[string]bool) ([]SystemEventEnvelope, bool) {
	if rest == "" {
		return nil, true
	}
	if failed[rest] {
		return nil, false
	}
	if !strings.HasPrefix(rest, systemEventOpenTag+"\n") {
		failed[rest] = true
		return nil, false
	}
	closeMarker := "\n" + systemEventCloseTag
	searchFrom := len(systemEventOpenTag) + 1
	for {
		relClose := strings.Index(rest[searchFrom:], closeMarker)
		if relClose < 0 {
			failed[rest] = true
			return nil, false
		}
		closeEnd := searchFrom + relClose + len(closeMarker)
		suffix := rest[closeEnd:]
		if suffix == "" {
			if ev, ok := parseSystemEventStrict(rest); ok {
				return []SystemEventEnvelope{ev}, true
			}
			failed[rest] = true
			return nil, false
		}
		if suffix[0] == '\n' {
			if ev, ok := parseSystemEventStrict(rest[:closeEnd]); ok {
				if tail, tailOK := parseSystemEventBlocks(strings.TrimSpace(suffix), failed); tailOK {
					return append([]SystemEventEnvelope{ev}, tail...), true
				}
			}
		}
		searchFrom = closeEnd
	}
}

func parseSystemEventStrict(raw string) (SystemEventEnvelope, bool) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	trimmed := strings.TrimSpace(norm)
	if !strings.HasPrefix(trimmed, systemEventOpenTag+"\n") {
		return SystemEventEnvelope{}, false
	}
	inner, hasClose := strings.CutSuffix(strings.TrimPrefix(trimmed, systemEventOpenTag+"\n"), "\n"+systemEventCloseTag)
	if !hasClose {
		return SystemEventEnvelope{}, false
	}
	header, body, hasSep := strings.Cut(inner, "\n\n")
	if !hasSep {
		return SystemEventEnvelope{}, false
	}
	var ev SystemEventEnvelope
	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return SystemEventEnvelope{}, false
		}
		val := strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "kind":
			ev.Kind = val
		case "status":
			ev.Status = val
		case "title":
			ev.Title = val
		case "source_session_id":
			ev.SourceSessionID = val
		case "detail":
			ev.Detail = val
		case "ref":
			ev.Ref = val
		default:
			return SystemEventEnvelope{}, false
		}
	}
	if ev.Kind == "" {
		return SystemEventEnvelope{}, false
	}
	ev.Body = strings.TrimSpace(body)
	return ev, true
}

func parseLegacyExtensionEventPrompt(raw string) (SystemEventEnvelope, bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if !strings.HasPrefix(trimmed, "<kong_extension_event ") {
		return SystemEventEnvelope{}, false
	}
	openEnd := strings.IndexByte(trimmed, '>')
	if openEnd < 0 {
		return SystemEventEnvelope{}, false
	}
	closeIdx := strings.LastIndex(trimmed, "</kong_extension_event>")
	if closeIdx <= openEnd {
		return SystemEventEnvelope{}, false
	}
	attrStr := trimmed[len("<kong_extension_event "):openEnd]
	pluginID := extractQuotedAttr(attrStr, "plugin")
	evType := extractQuotedAttr(attrStr, "type")
	inner := strings.TrimSpace(trimmed[openEnd+1 : closeIdx])

	var title string
	var bodyLines []string
	for _, line := range strings.Split(inner, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[Review feedback submitted by the user in ") && strings.HasSuffix(t, "]") {
			continue
		}
		if title == "" && strings.HasPrefix(t, "Title:") {
			title = strings.TrimSpace(strings.TrimPrefix(t, "Title:"))
			continue
		}
		bodyLines = append(bodyLines, line)
	}
	detail := pluginID
	if evType != "" {
		if detail != "" {
			detail += " · " + evType
		} else {
			detail = evType
		}
	}
	return SystemEventEnvelope{
		Kind:   TurnItemSourceExtensionEvent,
		Status: SubagentStatusCompleted,
		Title:  title,
		Detail: detail,
		Body:   strings.TrimSpace(strings.Join(bodyLines, "\n")),
	}, true
}

func extractQuotedAttr(attrs, key string) string {
	needle := key + `="`
	idx := strings.Index(attrs, needle)
	if idx < 0 {
		return ""
	}
	rest := attrs[idx+len(needle):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func parseLegacySessionWakePrompt(raw string) (SystemEventEnvelope, bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if !strings.HasPrefix(trimmed, "[session_completed]\n") {
		return SystemEventEnvelope{}, false
	}
	ev := SystemEventEnvelope{
		Kind:   TurnItemSourceSessionWake,
		Status: SubagentStatusCompleted,
	}
	var bodyLines []string
	for _, line := range strings.Split(strings.TrimPrefix(trimmed, "[session_completed]\n"), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "session_id:"):
			ev.SourceSessionID = strings.TrimSpace(strings.TrimPrefix(t, "session_id:"))
		case strings.HasPrefix(t, "title:"):
			ev.Title = strings.TrimSpace(strings.TrimPrefix(t, "title:"))
		case strings.HasPrefix(t, "status:"):
			ev.Status = strings.TrimSpace(strings.TrimPrefix(t, "status:"))
		case strings.HasPrefix(t, "summary:"):
			bodyLines = append(bodyLines, strings.TrimSpace(strings.TrimPrefix(t, "summary:")))
		case strings.HasPrefix(t, "Use session_read("):
			continue
		default:
			if t != "" {
				bodyLines = append(bodyLines, line)
			}
		}
	}
	ev.Body = strings.TrimSpace(strings.Join(bodyLines, "\n"))
	return ev, true
}

func parseLegacySchedulerRelayPrompt(raw string) (SystemEventEnvelope, bool) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	switch {
	case strings.HasPrefix(trimmed, "[swarm #"):
		end := strings.IndexByte(trimmed, ']')
		if end > 0 && end < 80 {
			header := strings.TrimSpace(trimmed[1:end])
			body := strings.TrimSpace(trimmed[end+1:])
			return SystemEventEnvelope{
				Kind:   TurnItemSourceSchedulerRelay,
				Status: SubagentStatusCompleted,
				Title:  header,
				Detail: "swarm",
				Body:   body,
			}, true
		}
	case strings.HasPrefix(trimmed, "All Swarm workers have posted [done]"):
		return SystemEventEnvelope{
			Kind:   TurnItemSourceSchedulerRelay,
			Status: SubagentStatusCompleted,
			Title:  "All Swarm workers done",
			Detail: "swarm",
			Body:   trimmed,
		}, true
	case strings.HasPrefix(trimmed, "[plan review]"):
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "[plan review]"))
		firstLine, _, _ := strings.Cut(rest, "\n")
		return SystemEventEnvelope{
			Kind:   TurnItemSourceSchedulerRelay,
			Status: SubagentStatusCompleted,
			Title:  strings.TrimSpace(firstLine),
			Detail: "orchestrator",
			Body:   rest,
		}, true
	case strings.HasPrefix(trimmed, "Continue working on the active goal ("),
		strings.HasPrefix(trimmed, "The previous turn ended due to a transient interruption ("),
		strings.HasPrefix(trimmed, "Resume working on the active goal and call goal_complete("):
		return SystemEventEnvelope{
			Kind:   TurnItemSourceSchedulerRelay,
			Status: SubagentStatusCompleted,
			Title:  "Goal continuation",
			Detail: "goal",
			Body:   trimmed,
		}, true
	}
	return SystemEventEnvelope{}, false
}
