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
	prefix := sess.MergeBackPrefix
	if !strings.HasPrefix(text, prefix) {
		prefix = ""
	}
	for _, candidate := range sess.MergeBackPrefixes {
		if len(candidate) > len(prefix) && strings.HasPrefix(text, candidate) {
			prefix = candidate
		}
	}
	if sess.MergeBackPending && sess.MergeBackDigest != "" {
		pending := makeMergeBackPrefix(sess.MergeBackDigest)
		if len(pending) > len(prefix) && strings.HasPrefix(text, pending+conversationContextSeparator) {
			prefix = pending
		}
	}
	return StripMergeBackPrefix(text, prefix)
}

// sideChatInlineContext returns the side-chat prefix carried in the thread's history.
func sideChatInlineContext(sess Session) string {
	if sess.SideChatForked {
		if sess.ContextFraming != "" {
			return sess.ContextFraming
		}
		return sideChatFraming
	}
	return sess.ContextDigest
}

// StripConversationContext returns the original user message from provider history.
func StripConversationContext(text string, sess Session) string {
	if context := sideChatInlineContext(sess); context != "" {
		text = strings.TrimPrefix(text, context+conversationContextSeparator)
	}
	return StripMergeBackPrefixes(text, sess)
}
