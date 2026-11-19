package main

import (
	"os"
	"path/filepath"
	"strings"
)

// displayHomePath shortens an absolute path inside the user's home folder to
// "~/…" so long paths stay readable in the UI. Paths outside home and
// non-absolute values are returned unchanged.
func displayHomePath(p string) string {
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

// displayHomeText replaces home-folder paths embedded in free-form text, such
// as error messages and build logs, with "~". Absolute paths are matched on a
// path-name boundary so a sibling folder sharing the home name prefix is left
// alone.
func displayHomeText(s string) string {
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

func isHomePathBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', '`', ',', '.', ':', ';', '!', '?',
		'(', ')', '[', ']', '{', '}', '<', '>', '|', '/', '\\':
		return true
	}
	return b < 0x20
}
