package kit

import (
	"strings"

	"kong/locales"
)

// CodexAuthErrorMessage maps raw Codex account errors to user-facing copy.
func CodexAuthErrorMessage(tx locales.Messages, raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case lower == "":
		return tx.CodexAccountSignInFailed()
	case strings.Contains(lower, "expired"):
		return tx.CodexAccountCodeExpired()
	case strings.Contains(lower, "timeout"),
		strings.Contains(lower, "timed out"),
		strings.Contains(lower, "deadline exceeded"):
		return tx.CodexAccountSignInTimedOut()
	case strings.Contains(lower, "unexpected codex login response"),
		strings.Contains(lower, "method not found"),
		strings.Contains(lower, "unknown method"),
		strings.Contains(lower, "unsupported"):
		return tx.CodexAccountDeviceCodeUnsupported()
	case strings.Contains(lower, "server disconnected"),
		strings.Contains(lower, "not connected"):
		return tx.ServerDisconnected()
	default:
		return tx.CodexAccountSignInFailed()
	}
}
