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
			out = replaceHomeInText(out, cleanHome)
			escaped := strings.ReplaceAll(url.PathEscape(cleanHome), "%2F", "/")
			if escaped != "" && escaped != cleanHome {
				out = replaceHomeInText(out, escaped)
			}
		}
	}
	return Secrets(out)
}

// replaceHomeInText replaces home with ~ only at a path-name boundary, so a
// longer sibling name such as home+".txt" or home+":8080" survives intact.
// It mirrors pathfmt.ReplaceHomeInText; internal/redact must not import the
// pathfmt layer, so the boundary rule lives here too.
func replaceHomeInText(s, home string) string {
	home = filepath.Clean(strings.TrimSpace(home))
	if s == "" || home == "" || home == "/" || home == "." {
		return s
	}
	s = strings.ReplaceAll(s, home+string(filepath.Separator), "~/")
	for start := 0; ; {
		idx := strings.Index(s[start:], home)
		if idx < 0 {
			break
		}
		idx += start
		end := idx + len(home)
		if isHomePathEnd(s, end) {
			s = s[:idx] + "~" + s[end:]
			start = idx + 1
			continue
		}
		start = end
	}
	return s
}

func isHomePathEnd(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	b := s[end]
	if isPathBoundary(b) {
		return true
	}
	switch b {
	case ',', '.', ':', ';', '!', '?':
		if end+1 >= len(s) {
			return true
		}
		next := s[end+1]
		return next < 0x20 || next == ' ' || next == '\t' || next == '\n' || next == '\r' || isPathBoundary(next)
	}
	return false
}

func isPathBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', '`',
		'(', ')', '[', ']', '{', '}', '<', '>', '|', '/', '\\':
		return true
	}
	return b < 0x20
}

// Line redacts one log line or JSON document for agent-readable output.
func Line(s string) string {
	return UserPaths(s)
}
