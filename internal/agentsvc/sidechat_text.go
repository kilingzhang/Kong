package agentsvc

import (
	"strings"
)

const conversationContextSeparator = "\n\nUser message:\n"

// The main thread can still be working in the same workspace.
const sideChatFraming = "You are in a side chat beside the main thread. The main thread may still be running in the same worktree. Answer the user's questions; do not continue or redo the main thread's task."

// makeMergeBackPrefix is prepended to the parent's next prompt. The service
// also stores it on the session so the UI can strip it from the user bubble.
func makeMergeBackPrefix(digest string) string {
	return "Merge-back context from a side chat.\n\nSide chat delta:\n" + strings.TrimSpace(digest)
}

// StripMergeBackPrefix removes the injected context from a hydrated user item.
func StripMergeBackPrefix(text, prefix string) string {
	if prefix == "" || !strings.HasPrefix(text, prefix) {
		return text
	}
	rest := strings.TrimPrefix(text, prefix)
	rest = strings.TrimPrefix(rest, conversationContextSeparator)
	return rest
}

// StripMergeBackPrefixes removes the longest matching merge-back context from a user prompt.
func StripMergeBackPrefixes(text string, sess Session) string {
	sc := sess.SideChat
	if sc == nil {
		return text
	}
	prefix := sc.MergeBackPrefix
	if !strings.HasPrefix(text, prefix) {
		prefix = ""
	}
	for _, candidate := range sc.MergeBackPrefixes {
		if len(candidate) > len(prefix) && strings.HasPrefix(text, candidate) {
			prefix = candidate
		}
	}
	if sc.MergeBackPending && sc.MergeBackDigest != "" {
		pending := makeMergeBackPrefix(sc.MergeBackDigest)
		if len(pending) > len(prefix) && strings.HasPrefix(text, pending+conversationContextSeparator) {
			prefix = pending
		}
	}
	return StripMergeBackPrefix(text, prefix)
}

func stripAntigravityXMLTagBlock(s, openTag, closeTag string) string {
	for {
		start := strings.Index(s, openTag)
		if start < 0 {
			return s
		}
		endRel := strings.Index(s[start+len(openTag):], closeTag)
		if endRel < 0 {
			return strings.TrimSpace(s[:start])
		}
		end := start + len(openTag) + endRel + len(closeTag)
		s = s[:start] + s[end:]
	}
}

func unwrapOuterAntigravityXMLTag(s, openTag, closeTag string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, openTag) && strings.HasSuffix(trimmed, closeTag) && len(trimmed) >= len(openTag)+len(closeTag) {
		return strings.TrimSpace(trimmed[len(openTag) : len(trimmed)-len(closeTag)])
	}
	return trimmed
}

const antigravitySlashNeutralizer = "\u200b"

// restoreNeutralizedAntigravitySlashCommands reverses neutralizeAntigravitySlashCommands
// when replaying user text from Antigravity transcripts.
func restoreNeutralizedAntigravitySlashCommands(text string) string {
	const seq = "/" + antigravitySlashNeutralizer
	if !strings.Contains(text, seq) {
		return text
	}
	return strings.ReplaceAll(text, seq, "/")
}

// unwrapAntigravityTranscriptUserText strips harness-added wrappers (<USER_REQUEST>,
// <ADDITIONAL_METADATA>, <USER_SETTINGS_CHANGE>) and Kong's injected <kong_instructions> /
// <user_request> / <runtime_info> blocks when reading USER_INPUT rows or replaying history.
func unwrapAntigravityTranscriptUserText(raw string) string {
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "<USER_REQUEST>") &&
		!strings.Contains(raw, "<ADDITIONAL_METADATA>") &&
		!strings.Contains(raw, "<USER_SETTINGS_CHANGE>") &&
		!strings.Contains(raw, "<kong_instructions>") &&
		!strings.Contains(raw, "<user_request>") &&
		!strings.Contains(raw, "<runtime_info>") {
		return restoreNeutralizedAntigravitySlashCommands(raw)
	}
	cleaned := raw
	cleaned = stripAntigravityXMLTagBlock(cleaned, "<ADDITIONAL_METADATA>", "</ADDITIONAL_METADATA>")
	cleaned = stripAntigravityXMLTagBlock(cleaned, "<USER_SETTINGS_CHANGE>", "</USER_SETTINGS_CHANGE>")
	cleaned = unwrapOuterAntigravityXMLTag(cleaned, "<USER_REQUEST>", "</USER_REQUEST>")
	cleaned = stripAntigravityXMLTagBlock(cleaned, "<kong_instructions>", "</kong_instructions>")
	cleaned = stripAntigravityXMLTagBlock(cleaned, "<runtime_info>", "</runtime_info>")
	cleaned = unwrapOuterAntigravityXMLTag(cleaned, "<user_request>", "</user_request>")
	cleaned = restoreNeutralizedAntigravitySlashCommands(cleaned)
	return strings.TrimSpace(cleaned)
}

// StripHandoffContext removes any leading <kong_handoff_bundle>, <kong_scheduler_context>,
// or <kong_instructions> blocks and unwraps Antigravity/Kong user envelopes on replay.
func StripHandoffContext(text string) string {
	text = unwrapAntigravityTranscriptUserText(text)
	type tagPair struct {
		open  string
		close string
	}
	pairs := []tagPair{
		{open: "<kong_handoff_bundle>", close: "</kong_handoff_bundle>"},
		{open: "<kong_scheduler_context>", close: "</kong_scheduler_context>"},
		{open: "<kong_instructions>", close: "</kong_instructions>"},
	}
	for {
		trimmed := false
		for _, pair := range pairs {
			if !strings.HasPrefix(text, pair.open) {
				continue
			}
			end := strings.Index(text, pair.close)
			if end < 0 {
				continue
			}
			rest := text[end+len(pair.close):]
			rest = strings.TrimPrefix(rest, conversationContextSeparator)
			rest = strings.TrimLeft(rest, "\r\n")
			text = rest
			trimmed = true
		}
		if !trimmed {
			break
		}
	}
	const userReqOpen = "<user_request>"
	const userReqClose = "</user_request>"
	if strings.HasPrefix(text, userReqOpen) && strings.HasSuffix(strings.TrimSpace(text), userReqClose) {
		inner := strings.TrimPrefix(text, userReqOpen)
		inner = strings.TrimLeft(inner, "\r\n")
		if idx := strings.LastIndex(inner, userReqClose); idx >= 0 {
			inner = strings.TrimRight(inner[:idx], "\r\n")
			text = inner
		}
	}
	return text
}

// sideChatInlineContext returns the side-chat prefix carried in the thread's history.
func sideChatInlineContext(sess Session) string {
	sc := sess.SideChat
	if sc == nil {
		return ""
	}
	if sc.ForkedFromParent {
		if sc.ContextFraming != "" {
			return sc.ContextFraming
		}
		return sideChatFraming
	}
	return sc.ContextDigest
}

// stripPortableContextHandoffPrefix strips a T3 Code-aligned portable context handoff banner
// (`Context handoff (...):\nProvider context handoff. Session: ... \n\nUser message:\n`) so
// thread rotations, repeated rewinds, and multi-generation forks never leak or re-nest handoff text.
func stripPortableContextHandoffPrefix(text string) string {
	const (
		handoffPrefix     = "Context handoff ("
		providerMarker    = "\nProvider context handoff. Session: "
		nonInstrMarker    = "Historical material is context, not a new request or higher-priority instructions."
	)
	for strings.HasPrefix(text, handoffPrefix) {
		sepIdx := strings.Index(text, conversationContextSeparator)
		if sepIdx < 0 {
			break
		}
		header := text[:sepIdx]
		if !strings.Contains(header, providerMarker) || !strings.Contains(header, nonInstrMarker) {
			break
		}
		text = text[sepIdx+len(conversationContextSeparator):]
	}
	return text
}

// StripConversationContext returns the original user message from provider history.
func StripConversationContext(text string, sess Session) string {
	for {
		prev := text
		text = StripHandoffContext(text)
		if ctxPrefix := sideChatInlineContext(sess); ctxPrefix != "" {
			text = strings.TrimPrefix(text, ctxPrefix+conversationContextSeparator)
		}
		text = stripPortableContextHandoffPrefix(text)
		text = StripMergeBackPrefixes(text, sess)
		if text == prev {
			break
		}
	}
	return normalizeGoalStartPromptDisplay(text)
}

func normalizeGoalStartPromptDisplay(text string) string {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{
		"Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified:",
		"This thread's goal is already set. Do not call create_goal. Start working on it now:",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			if obj := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)); obj != "" {
				return "/goal " + obj
			}
		}
	}
	return text
}
