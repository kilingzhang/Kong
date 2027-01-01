package textmarks

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
)

// parseHTTPBadge returns a semantic accent color and prefix length for HTTP
// methods (e.g. "GET", "POST /api/users") and HTTP status codes (e.g. "200 OK",
// "404 Not Found", "HTTP 500") inside inline code spans.
func parseHTTPBadge(code string) (accent style.Color, prefixLen int, ok bool) {
	s := strings.TrimSpace(code)
	if s == "" || len(s) > 96 {
		return style.Color{}, 0, false
	}
	// Standalone HTTP method or "METHOD /path" / "METHOD http..."
	methodColor := func(m string) (style.Color, bool) {
		switch m {
		case "GET":
			return style.Hex("#10b981"), true
		case "POST":
			return style.Hex("#3b82f6"), true
		case "PUT", "PATCH":
			return style.Hex("#f59e0b"), true
		case "DELETE":
			return style.Hex("#ef4444"), true
		case "HEAD", "OPTIONS":
			return style.Hex("#8b5cf6"), true
		default:
			return style.Color{}, false
		}
	}
	if c, matched := methodColor(s); matched {
		return c, len(s), true
	}
	if sp := strings.IndexByte(s, ' '); sp > 0 && sp < len(s)-1 {
		head := s[:sp]
		rest := strings.TrimSpace(s[sp+1:])
		if c, matched := methodColor(head); matched && (strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://")) {
			return c, sp, true
		}
		// "HTTP 200" / "HTTP 404" / "HTTP 503"
		if head == "HTTP" {
			if status, err := strconv.Atoi(rest); err == nil && status >= 100 && status <= 599 {
				if c, matched := httpStatusColor(status); matched {
					return c, len(s), true
				}
			}
		}
		// "200 OK", "404 Not Found", "500 Internal Server Error", etc.
		if len(head) == 3 {
			if status, err := strconv.Atoi(head); err == nil && isKnownHTTPStatus(status, rest) {
				if c, matched := httpStatusColor(status); matched {
					return c, len(s), true
				}
			}
		}
	}
	return style.Color{}, 0, false
}

func httpStatusColor(code int) (style.Color, bool) {
	switch {
	case code >= 200 && code <= 299:
		return style.Hex("#10b981"), true
	case code >= 300 && code <= 399:
		return style.Hex("#0ea5e9"), true
	case code >= 400 && code <= 499:
		return style.Hex("#f59e0b"), true
	case code >= 500 && code <= 599:
		return style.Hex("#ef4444"), true
	default:
		return style.Color{}, false
	}
}

func isKnownHTTPStatus(code int, reason string) bool {
	want, ok := knownHTTPStatuses[code]
	return ok && strings.EqualFold(strings.TrimSpace(reason), want)
}

var knownHTTPStatuses = map[int]string{
	200: "OK",
	201: "Created",
	202: "Accepted",
	204: "No Content",
	206: "Partial Content",
	301: "Moved Permanently",
	302: "Found",
	304: "Not Modified",
	307: "Temporary Redirect",
	308: "Permanent Redirect",
	400: "Bad Request",
	401: "Unauthorized",
	403: "Forbidden",
	404: "Not Found",
	405: "Method Not Allowed",
	408: "Request Timeout",
	409: "Conflict",
	410: "Gone",
	413: "Payload Too Large",
	415: "Unsupported Media Type",
	422: "Unprocessable Entity",
	429: "Too Many Requests",
	500: "Internal Server Error",
	501: "Not Implemented",
	502: "Bad Gateway",
	503: "Service Unavailable",
	504: "Gateway Timeout",
}
