// Package redact keeps secrets and user-specific paths out of logs, diagnostic
// bundles, and read-only agent inspection output. It is shared by the desktop
// app and the kong helper so both surfaces redact the same way.
package redact

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)([^\r\n]+)`),
	regexp.MustCompile(`(?i)(bearer\s+)([A-Za-z0-9._~+/=-]{8,})`),
	regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{16,})\b`),
	regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,})\b`),
	regexp.MustCompile(`\b(github_pat_[A-Za-z0-9_]{20,})\b`),
	regexp.MustCompile(`\b(xox[baprs]-[A-Za-z0-9-]{10,})\b`),
	regexp.MustCompile(`(?i)((?:api[_-]?key|secret|password|token)\s*[:=]\s*)([^\s,;]+)`),
}

// Secrets replaces credentials that commonly leak into logs or tool output.
func Secrets(s string) string {
	if s == "" {
		return s
	}
	out := s
	for _, pattern := range secretPatterns {
		if pattern.NumSubexp() >= 2 {
			out = pattern.ReplaceAllString(out, "$1<redacted>")
		} else {
			out = pattern.ReplaceAllString(out, "<redacted>")
		}
	}
	return out
}

// UserPaths replaces the current user's home directory with ~ and then
// redacts secrets. It is safe to call on already-redacted text.
func UserPaths(s string) string {
	if s == "" {
		return s
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Secrets(s)
	}
	return UserPathsForHome(s, home)
}

// UserPathsForHome is UserPaths with an explicit home directory, for callers
// that already resolved it or need deterministic tests.
func UserPathsForHome(s, home string) string {
	if s == "" {
		return s
	}
	out := s
	if home != "" {
		cleanHome := filepath.Clean(home)
		if cleanHome != "/" && cleanHome != "." {
			out = strings.ReplaceAll(out, cleanHome, "~")
			escaped := strings.ReplaceAll(url.PathEscape(cleanHome), "%2F", "/")
			if escaped != "" && escaped != cleanHome {
				out = strings.ReplaceAll(out, escaped, "~")
			}
		}
	}
	return Secrets(out)
}

// Line redacts one log line or JSON document for agent-readable output.
func Line(s string) string {
	return UserPaths(s)
}
