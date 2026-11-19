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

// StripHandoffContext removes any leading <kong_handoff_bundle> or <kong_scheduler_context>
// blocks injected before user messages on replay.
func StripHandoffContext(text string) string {
	type tagPair struct {
		open  string
		close string
	}
	pairs := []tagPair{
		{open: "<kong_handoff_bundle>", close: "</kong_handoff_bundle>"},
		{open: "<kong_scheduler_context>", close: "</kong_scheduler_context>"},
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

// StripConversationContext returns the original user message from provider history.
func StripConversationContext(text string, sess Session) string {
	text = StripHandoffContext(text)
	if ctxPrefix := sideChatInlineContext(sess); ctxPrefix != "" {
		text = strings.TrimPrefix(text, ctxPrefix+conversationContextSeparator)
	}
	return StripMergeBackPrefixes(text, sess)
}
