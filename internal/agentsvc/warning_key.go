package agentsvc

import (
	"strings"
)

// sessionWarningKey collapses warnings that are refreshed with different
// numbers. The instruction-budget warning reports the current combined byte
// count on every turn, so treating each count as a new warning would make a
// dismissed notice reappear on the next message.
func sessionWarningKey(msg string) string {
	clean := strings.TrimSpace(msg)
	if strings.Contains(clean, "user instructions") &&
		strings.Contains(clean, "project_doc_max_bytes") {
		return "codex.project_doc_max_bytes"
	}
	return clean
}

// SessionWarningKey exposes the stable identity used to dismiss a warning
// class without matching volatile numbers such as the current byte count.
func SessionWarningKey(msg string) string {
	return sessionWarningKey(msg)
}
