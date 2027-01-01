package textmarks

import (
	"strconv"
	"strings"
	"time"
)

// parseTime reads a time with its zone, as 2026-01-02T15:04:05Z, and, from
// code, the seconds or milliseconds since 1970 of the years 2001 to 2049.
func parseTime(raw string, code bool) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 10 || len(s) > 40 {
		return time.Time{}, false
	}
	if code && isAllDigits(s) {
		v, err := strconv.ParseInt(s, 10, 64)
		switch {
		case err != nil:
		case len(s) == 10 && v >= 1_000_000_000 && v <= 2_500_000_000:
			return time.Unix(v, 0), true
		case len(s) == 13 && v >= 1_000_000_000_000 && v <= 2_500_000_000_000:
			return time.UnixMilli(v), true
		}
		return time.Time{}, false
	}
	if len(s) >= 20 && s[4] == '-' && s[7] == '-' && (s[10] == 'T' || s[10] == 't') && s[13] == ':' && s[16] == ':' {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func isAllDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// findNextTime finds the first time with its zone in text from from on.
func findNextTime(text string, from int) (start, end int, at time.Time, ok bool) {
	for i := from; i+20 <= len(text); i++ {
		if text[i] < '1' || text[i] > '2' || i > 0 && isASCIIAlphaNum(text[i-1]) {
			continue
		}
		if text[i+4] != '-' || text[i+7] != '-' || text[i+10] != 'T' && text[i+10] != 't' || text[i+13] != ':' || text[i+16] != ':' {
			continue
		}
		j := i + 19
		if text[j] == '.' {
			j++
			for j < len(text) && text[j] >= '0' && text[j] <= '9' {
				j++
			}
		}
		if j >= len(text) {
			continue
		}
		switch text[j] {
		case 'Z', 'z':
			j++
		case '+', '-':
			switch {
			case j+6 <= len(text) && text[j+3] == ':':
				j += 6
			case j+5 <= len(text) && isAllDigits(text[j+1:j+5]):
				j += 5
			default:
				continue
			}
		default:
			continue
		}
		if j < len(text) && isASCIIAlphaNum(text[j]) {
			continue
		}
		if at, ok := parseTime(text[i:j], false); ok {
			return i, j, at, true
		}
	}
	return 0, 0, time.Time{}, false
}
