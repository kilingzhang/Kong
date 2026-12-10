package protocol

import (
	"encoding/json"
	"strings"
)

// isModerationDecodeError reports whether err is a native type error raised while
// decoding the moderation field of an agent message. Every other decode error,
// including one on any sibling field, stays strict.
func isModerationDecodeError(err error) bool {
	typed, ok := err.(*json.UnmarshalTypeError) //nolint:errorlint // Inspect only directly owned native errors; wrapped errors keep their identity and chain.
	if !ok {
		return false
	}
	field := strings.ToLower(typed.Field)
	return field == "moderation" || strings.HasPrefix(field, "moderation.")
}

// restrictedModeration is the state the app-server reports for an answer whose
// stored presentation instruction it cannot read: moderated, with no instruction.
// Clients present it as a hidden answer and never show the text on the wire.
func restrictedModeration() *AgentMessageModeration {
	return &AgentMessageModeration{Moderated: true}
}
