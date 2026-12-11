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
	home = filepath.Clean(home)
	s = strings.ReplaceAll(s, home+string(filepath.Separator), "~/")
	for start := 0; ; {
		idx := strings.Index(s[start:], home)
		if idx < 0 {
			break
		}
		idx += start
		end := idx + len(home)
		if end >= len(s) || isHomePathBoundary(s[end]) {
			s = s[:idx] + "~" + s[end:]
			start = idx + 1
			continue
		}
		start = end
	}
	return s
}

// TitleShowsCwd reports whether a terminal title already exposes the working
// directory, so callers can skip a duplicate cwd chip. Shell prompt titles look
// like "user@host:~/project", "user@host:/srv/app", or "user@host:~". A bare
// directory name title does not count because it does not show the full path.
func TitleShowsCwd(title, cwd string) bool {
	title = strings.TrimSpace(title)
	cwd = strings.TrimSpace(cwd)
	if title == "" || cwd == "" {
		return false
	}
	if idx := strings.LastIndex(title, ":"); idx >= 0 && idx < len(title)-1 {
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
	return filepath.Base(title) == filepath.Base(filepath.Clean(cwd))
}

func isHomePathBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', '`', ',', '.', ':', ';', '!', '?',
		'(', ')', '[', ']', '{', '}', '<', '>', '|', '/', '\\':
		return true
	}
	return b < 0x20
}
