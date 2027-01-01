package textmarks

import (
	"strings"

	"github.com/egoist/mygo/style"
)

// ParseColor reads a color as people and code write one.
// Supported formats:
//   - Hex: #RRGGBB, #RRGGBBAA (and #RGB, #RGBA when allowCodeForms is true)
//   - CSS: rgb/rgba, hsl/hsla, hwb, oklch, oklab, lab, lch, color(display-p3 ...), color(srgb ...)
//   - Code-only (when allowCodeForms is true):
//   - MyGo/Kong: style.Hex("#..."), style.RGB(...), style.RGBA(...)
//   - Swift/UIKit/AppKit: Color(red: ..., green: ..., blue: ...[, opacity: ...]), UIColor(...), NSColor(...)
//   - Tailwind palette tokens: emerald-500, bg-indigo-500, text-amber-400/80, etc.
func ParseColor(raw string, allowCodeForms bool) (style.Color, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 4 {
		return style.Color{}, false
	}
	if s[0] == '#' {
		return parseHexColor(s[1:], allowCodeForms)
	}
	if open := strings.IndexByte(s, '('); open >= 3 && s[len(s)-1] == ')' {
		fn := strings.ToLower(strings.TrimSpace(s[:open]))
		body := strings.TrimSpace(s[open+1 : len(s)-1])
		if body == "" {
			return style.Color{}, false
		}
		switch fn {
		case "rgb", "rgba":
			return parseRGBColor(body)
		case "hsl", "hsla":
			return parseHSLColor(body)
		case "hwb":
			return parseHWBColor(body)
		case "oklch":
			return parseOKLCHColor(body)
		case "oklab":
			return parseOKLabColor(body)
		case "lab":
			return parseCIELabColor(body)
		case "lch":
			return parseCIELCHColor(body)
		case "color":
			if allowCodeForms && strings.TrimSpace(s[:open]) == "Color" && strings.ContainsRune(body, ':') {
				return parseSwiftColor(body)
			}
			return parseCSSColorFunc(body)
		}
		if allowCodeForms {
			switch fn {
			case "ui.hex", "style.hex", "s.hex":
				if len(body) >= 6 && ((body[0] == '"' && body[len(body)-1] == '"') || (body[0] == '\'' && body[len(body)-1] == '\'')) {
					inner := strings.TrimSpace(body[1 : len(body)-1])
					if strings.HasPrefix(inner, "#") {
						return parseHexColor(inner[1:], true)
					}
				}
			case "ui.rgb", "ui.rgba", "style.rgb", "style.rgba", "s.rgb", "s.rgba":
				return parseRGBColor(body)
			case "color.init", "uicolor", "nscolor":
				return parseSwiftColor(body)
			}
			// SwiftUI Color(red: ..., green: ..., blue: ...[, opacity: ...])
			if strings.TrimSpace(s[:open]) == "Color" {
				return parseSwiftColor(body)
			}
		}
		return style.Color{}, false
	}
	if allowCodeForms {
		return parseTailwindColor(s)
	}
	return style.Color{}, false
}

// ParseGradient parses a CSS linear-gradient(...) expression and returns
// its color stops when at least two valid color stops are present.
func ParseGradient(raw string) ([]style.Color, bool) {
	s := strings.TrimSpace(raw)
	if !hasFoldPrefix(s, "linear-gradient(") || !strings.HasSuffix(s, ")") {
		return nil, false
	}
	body := strings.TrimSpace(s[len("linear-gradient(") : len(s)-1])
	if body == "" {
		return nil, false
	}
	parts := splitTopLevelCommas(body)
	if len(parts) < 2 {
		return nil, false
	}
	startIdx := 0
	first := strings.TrimSpace(parts[0])
	if isGradientDirection(first) {
		startIdx = 1
	}
	if len(parts)-startIdx < 2 {
		return nil, false
	}
	stops := make([]style.Color, 0, len(parts)-startIdx)
	for _, part := range parts[startIdx:] {
		c, ok := parseGradientStopColor(part)
		if !ok {
			return nil, false
		}
		stops = append(stops, c)
	}
	return stops, len(stops) >= 2
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := range len(s) {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return nil
	}
	parts = append(parts, s[start:])
	return parts
}

func isGradientDirection(s string) bool {
	ls := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(ls, "to ") || strings.HasPrefix(ls, "in ") {
		return true
	}
	for _, suf := range []string{"deg", "rad", "grad", "turn"} {
		if strings.HasSuffix(ls, suf) {
			if _, ok := parseColorFloat(strings.TrimSpace(ls[:len(ls)-len(suf)])); ok {
				return true
			}
		}
	}
	return false
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isHexPrevDisallowed(b byte) bool {
	return isASCIIAlphaNum(b) || b == '_' || b == '/' || b == '&' || b == '#'
}

func isFuncPrevDisallowed(b byte) bool {
	return isASCIIAlphaNum(b) || b == '_' || b == '.' || b == '-'
}

func hasFoldPrefix(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := range len(prefix) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

func matchBalancedParen(s string, openIdx, maxLen int) int {
	limit := min(len(s), openIdx+maxLen)
	depth := 0
	for i := openIdx; i < limit; i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		case '\n':
			return -1
		}
	}
	return -1
}

// findNextColorLiteral finds the next color literal (or linear-gradient) in
// plain prose or code block text starting at from.
func findNextColorLiteral(text string, from int) (start, end int, col style.Color, grad []style.Color, ok bool) {
	for i := from; i < len(text); i++ {
		b := text[i]
		switch b {
		case '#':
			if i > 0 && isHexPrevDisallowed(text[i-1]) {
				continue
			}
			j := i + 1
			for j < len(text) && isHexDigit(text[j]) {
				j++
			}
			n := j - (i + 1)
			if (n == 6 || n == 8) && (j == len(text) || (!isASCIIAlphaNum(text[j]) && text[j] != '_')) {
				if c, parsed := parseHexColor(text[i+1:j], false); parsed {
					return i, j, c, nil, true
				}
			}
		case 'r', 'R', 'h', 'H', 'o', 'O', 'l', 'L', 'c', 'C':
			if i > 0 && isFuncPrevDisallowed(text[i-1]) {
				continue
			}
			rest := text[i:]
			if hasFoldPrefix(rest, "linear-gradient(") {
				if closeIdx := matchBalancedParen(rest, len("linear-gradient(")-1, 180); closeIdx > 0 {
					if stops, parsed := ParseGradient(rest[:closeIdx+1]); parsed {
						return i, i + closeIdx + 1, stops[0], stops, true
					}
				}
				continue
			}
			var openAt int
			switch {
			case hasFoldPrefix(rest, "rgba("):
				openAt = 4
			case hasFoldPrefix(rest, "rgb("):
				openAt = 3
			case hasFoldPrefix(rest, "hsla("):
				openAt = 4
			case hasFoldPrefix(rest, "hsl("):
				openAt = 3
			case hasFoldPrefix(rest, "hwb("):
				openAt = 3
			case hasFoldPrefix(rest, "oklch("):
				openAt = 5
			case hasFoldPrefix(rest, "oklab("):
				openAt = 5
			case hasFoldPrefix(rest, "lab("):
				openAt = 3
			case hasFoldPrefix(rest, "lch("):
				openAt = 3
			case hasFoldPrefix(rest, "color("):
				openAt = 5
			default:
				continue
			}
			if closeIdx := matchBalancedParen(rest, openAt, 64); closeIdx > openAt {
				if c, parsed := ParseColor(rest[:closeIdx+1], false); parsed {
					return i, i + closeIdx + 1, c, nil, true
				}
			}
		}
	}
	return 0, 0, style.Color{}, nil, false
}

// rgba is the color of four bytes.
func rgba(r, g, b, a uint8) style.Color {
	c := style.RGB(r, g, b)
	c.A = a
	return c
}
