package pathfmt

import (
	"os"
	"path/filepath"
	"strings"
)

// ShortenHome shortens an absolute path inside the user's home folder to
// "~/…" so long paths stay readable in the UI. Paths outside home and
// non-absolute values are returned unchanged.
func ShortenHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	home = filepath.Clean(home)
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// ShortenHomeInText replaces home-folder paths embedded in free-form text, such
// as error messages and build logs, with "~". Absolute paths are matched on a
// path-name boundary so a sibling folder sharing the home name prefix is left
// alone.
func ShortenHomeInText(s string) string {
	if s == "" {
		return s
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s
	}
	return ReplaceHomeInText(s, home)
}

// ReplaceHomeInText is ShortenHomeInText with an explicit home directory. Text
// is matched on a path-name boundary so a longer sibling name such as
// home+".txt" or home+":8080" survives intact, while sentence punctuation that
// ends a bare home path is still replaced.
func ReplaceHomeInText(s, home string) string {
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

// crossOSPathBase returns the trailing path segment across both POSIX and Windows separators.
func crossOSPathBase(p string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(p), `/\`)
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

func isWindowsStylePath(p string) bool {
	if len(p) >= 2 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' {
		return true
	}
	return strings.HasPrefix(p, `\\`) || (!strings.HasPrefix(p, "/") && strings.ContainsRune(p, '\\'))
}

// TitleShowsCwd reports whether a terminal title already exposes the working
// directory, so callers can skip a duplicate cwd badge. Shell prompt titles look
// like "user@host:~/project", "user@host:/srv/app", or "user@host:~". A bare
// directory name title does not count because it does not show the full path.
func TitleShowsCwd(title, cwd string) bool {
	title = strings.TrimSpace(title)
	cwd = strings.TrimSpace(cwd)
	if title == "" || cwd == "" {
		return false
	}
	if idx := strings.LastIndex(title, ":"); idx >= 0 && idx < len(title)-1 {
		// Preserve "F:\..." / "F:/..." when it isn't a "user@host:..." separator;
		// for "user@host:F:\dir" or "F:\dir", after-colon still ends at "\dir".
		title = title[idx+1:]
	}
	title = strings.TrimRight(title, `/\`)
	if title == "" {
		return false
	}
	if title == "~" {
		return ShortenHome(cwd) == "~"
	}
	if !strings.ContainsAny(title, `/\`) {
		return false
	}
	tb := crossOSPathBase(title)
	cb := crossOSPathBase(cwd)
	if tb == "" || cb == "" {
		return false
	}
	if isWindowsStylePath(cwd) {
		return strings.EqualFold(tb, cb)
	}
	return tb == cb
}

// isHomePathEnd reports whether position end in s terminates a home-path match.
// Sentence punctuation only terminates the match when it is not itself followed
// by a path-name character, so "home." shortens but "home.txt" does not.
func isHomePathEnd(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	b := s[end]
	if isHardPathBoundary(b) {
		return true
	}
	switch b {
	case ',', '.', ':', ';', '!', '?':
		if end+1 >= len(s) {
			return true
		}
		next := s[end+1]
		return next < 0x20 || next == ' ' || next == '\t' || next == '\n' || next == '\r' || isHardPathBoundary(next)
	}
	return false
}

func isHardPathBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', '`',
		'(', ')', '[', ']', '{', '}', '<', '>', '|', '/', '\\':
		return true
	}
	return b < 0x20
}
