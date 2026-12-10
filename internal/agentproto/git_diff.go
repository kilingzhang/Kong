package agentproto

import (
	"fmt"
	"strings"
)

// QuoteGitPatchPath formats prefix+path with git C-style quoting whenever path
// contains spaces, quotes, backslashes, or ASCII control characters.
func QuoteGitPatchPath(prefix, path string) string {
	needsQuote := false
	for i := 0; i < len(path); i++ {
		b := path[i]
		if b <= 0x20 || b == 0x7f || b == '"' || b == '\\' {
			needsQuote = true
			break
		}
	}
	raw := prefix + path
	if !needsQuote {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw) + 8)
	b.WriteByte('"')
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch ch {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\v':
			b.WriteString(`\v`)
		default:
			if ch < 0x20 || ch == 0x7f {
				fmt.Fprintf(&b, `\%03o`, ch)
			} else {
				b.WriteByte(ch)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// UnquoteGitPath decodes a git C-quoted double-quoted path (including octal UTF-8
// byte escapes such as "\344\270\255"). Unquoted inputs are returned unchanged.
func UnquoteGitPath(raw string) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return raw
	}
	inner := raw[1 : len(raw)-1]
	out := make([]byte, 0, len(inner))
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if ch != '\\' {
			out = append(out, ch)
			continue
		}
		i++
		if i >= len(inner) {
			return raw
		}
		esc := inner[i]
		switch esc {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '"', '\\':
			out = append(out, esc)
		default:
			if esc < '0' || esc > '7' {
				return raw
			}
			val := int(esc - '0')
			for digits := 1; digits < 3 && i+1 < len(inner); digits++ {
				next := inner[i+1]
				if next < '0' || next > '7' {
					break
				}
				val = val*8 + int(next-'0')
				i++
			}
			if val > 255 {
				return raw
			}
			out = append(out, byte(val))
		}
	}
	return string(out)
}

func findGitQuotedEnd(s string) int {
	if !strings.HasPrefix(s, `"`) {
		return -1
	}
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			return i + 1
		}
	}
	return -1
}

// StripGitDiffPathPrefix removes an optional header timestamp suffix, unquotes a
// git C-quoted path, maps /dev/null to "", and strips leading "a/" or "b/".
func StripGitDiffPathPrefix(raw string) string {
	s := raw
	if end := findGitQuotedEnd(s); end > 0 {
		s = s[:end]
	} else if head, _, hasTab := strings.Cut(s, "\t"); hasTab {
		s = head
	}
	s = UnquoteGitPath(s)
	if s == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(s, "a/") || strings.HasPrefix(s, "b/") {
		s = s[2:]
	}
	return s
}

// SplitDiffGitHeaderPair parses the "<old> <new>" remainder after "diff --git ".
func SplitDiffGitHeaderPair(pair string) (oldPath, newPath string, ok bool) {
	if endOld := findGitQuotedEnd(pair); endOld > 0 && endOld < len(pair) && pair[endOld] == ' ' {
		return StripGitDiffPathPrefix(pair[:endOld]), StripGitDiffPathPrefix(pair[endOld+1:]), true
	}
	sep := strings.LastIndex(pair, ` "b/`)
	if sep < 0 {
		sep = strings.LastIndex(pair, " b/")
	}
	if sep < 0 {
		return "", "", false
	}
	return StripGitDiffPathPrefix(pair[:sep]), StripGitDiffPathPrefix(pair[sep+1:]), true
}

// ExtractUnifiedDiffHunkLines drops pre-existing file headers and streaming
// markers so callers can emit canonical git diff headers without nesting.
func ExtractUnifiedDiffHunkLines(diff string) []string {
	norm := strings.ReplaceAll(strings.ReplaceAll(diff, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out := make([]string, 0, len(lines))
	inHunk := false
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
			out = append(out, line)
		case !inHunk:
		case strings.TrimSpace(line) == "*** End of File":
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
		default:
			out = append(out, line)
		}
	}
	return out
}

// RenderUnifiedDiffBlock renders one applied file change as a canonical git
// unified diff block with C-quoted paths.
func RenderUnifiedDiffBlock(ch FileChangeMeta) string {
	oldPath := ch.Path
	newPath := ch.Path
	left := QuoteGitPatchPath("a/", oldPath)
	right := QuoteGitPatchPath("b/", newPath)
	switch ch.Kind {
	case "add":
		left = "/dev/null"
	case "delete":
		right = "/dev/null"
	default:
		if ch.MovePath != "" {
			newPath = ch.MovePath
			right = QuoteGitPatchPath("b/", newPath)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "diff --git %s %s\n", QuoteGitPatchPath("a/", oldPath), QuoteGitPatchPath("b/", newPath))
	switch ch.Kind {
	case "add":
		b.WriteString("new file mode 100644\n")
	case "delete":
		b.WriteString("deleted file mode 100644\n")
	}
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", left, right)
	for _, line := range ExtractUnifiedDiffHunkLines(ch.Diff) {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
