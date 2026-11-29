package pathfmt

import (
	"strconv"
	"strings"
)

// ParsePRReference parses "#123", "123", or GitHub PR URLs into a positive PR number.
func ParsePRReference(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if strings.HasPrefix(s, "#") {
		n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
		return n, err == nil && n > 0
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, true
	}
	if idx := strings.Index(s, "/pull/"); idx >= 0 {
		rest := s[idx+len("/pull/"):]
		for i, r := range rest {
			if r < '0' || r > '9' {
				rest = rest[:i]
				break
			}
		}
		n, err := strconv.Atoi(rest)
		return n, err == nil && n > 0
	}
	return 0, false
}
