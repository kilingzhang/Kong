package chat

import (
	"math"
	"strconv"
	"strings"
)

// FirstSingleLine is the first line of s with anything in it.
func FirstSingleLine(s string) string {
	for _, rawLine := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if trimmed == "" {
			continue
		}
		return strings.Join(strings.Fields(trimmed), " ")
	}
	return ""
}

func formatDurationSeconds(ms int64) string {
	if ms <= 0 {
		return "0"
	}
	sec := int(math.Round(float64(ms) / 1000.0))
	if sec < 1 {
		sec = 1
	}
	return strconv.Itoa(sec)
}
