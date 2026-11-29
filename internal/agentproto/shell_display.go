package agentproto

import (
	"path/filepath"
	"strings"
)

// UnwrapShellCommand strips outer login/command shell wrappers (such as
// `/bin/zsh -lc '...'` or `/bin/zsh -lc pwd`) while leaving complex shell
// invocations with extra positional arguments untouched.
func UnwrapShellCommand(cmd string) string {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return ""
	}
	tok, rest, ok := splitLeadingShellToken(trimmed)
	if !ok {
		return trimmed
	}
	if filepath.Base(tok) == "env" {
		tok, rest, ok = splitLeadingShellToken(rest)
		if !ok {
			return trimmed
		}
	}
	if !IsRecognizedShell(tok) {
		return trimmed
	}
	var arg string
	switch {
	case strings.HasPrefix(rest, "-ilc") && len(rest) > 4 && (rest[4] == ' ' || rest[4] == '\t'):
		arg = strings.TrimSpace(rest[5:])
	case strings.HasPrefix(rest, "-lc") && len(rest) > 3 && (rest[3] == ' ' || rest[3] == '\t'):
		arg = strings.TrimSpace(rest[4:])
	case strings.HasPrefix(rest, "-ic") && len(rest) > 3 && (rest[3] == ' ' || rest[3] == '\t'):
		arg = strings.TrimSpace(rest[4:])
	case strings.HasPrefix(rest, "-c") && len(rest) > 2 && (rest[2] == ' ' || rest[2] == '\t'):
		arg = strings.TrimSpace(rest[3:])
	case strings.HasPrefix(rest, "-l") && len(rest) > 2 && (rest[2] == ' ' || rest[2] == '\t'):
		afterL := strings.TrimLeft(rest[3:], " \t")
		if strings.HasPrefix(afterL, "-c") && len(afterL) > 2 && (afterL[2] == ' ' || afterL[2] == '\t') {
			arg = strings.TrimSpace(afterL[3:])
		} else {
			return trimmed
		}
	default:
		return trimmed
	}
	if arg == "" {
		return trimmed
	}
	if unquoted, ok := unquotePOSIXSingle(arg); ok {
		return strings.TrimSpace(unquoted)
	}
	if unquoted, ok := unquoteShellDouble(arg); ok {
		return strings.TrimSpace(unquoted)
	}
	if unquoted, ok := unquotePOSIXBareWord(arg); ok {
		return strings.TrimSpace(unquoted)
	}
	if unquoted, ok := unquotePOSIXWord(arg); ok {
		return strings.TrimSpace(unquoted)
	}
	return trimmed
}

func IsRecognizedShell(exe string) bool {
	switch filepath.Base(strings.TrimSpace(exe)) {
	case "zsh", "bash", "sh", "dash", "ksh":
		return true
	default:
		return false
	}
}

func splitLeadingShellToken(s string) (tok, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	if s[0] == '\'' {
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", "", false
		}
		tok = s[1 : 1+end]
		tail := s[1+end+1:]
		if tail == "" || (tail[0] != ' ' && tail[0] != '\t') {
			return "", "", false
		}
		return tok, strings.TrimLeft(tail, " \t"), true
	}
	if s[0] == '"' {
		end := strings.IndexByte(s[1:], '"')
		if end < 0 {
			return "", "", false
		}
		tok = s[1 : 1+end]
		tail := s[1+end+1:]
		if tail == "" || (tail[0] != ' ' && tail[0] != '\t') {
			return "", "", false
		}
		return tok, strings.TrimLeft(tail, " \t"), true
	}
	sp := strings.IndexAny(s, " \t")
	if sp < 0 {
		return "", "", false
	}
	return s[:sp], strings.TrimLeft(s[sp+1:], " \t"), true
}

func unquotePOSIXBareWord(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' {
			if i+1 >= len(s) || s[i+1] == '\n' || s[i+1] == '\r' {
				return "", false
			}
			b.WriteByte(s[i+1])
			i++
			continue
		}
		switch ch {
		case ' ', '\t', '\n', '\r',
			'|', '&', ';', '<', '>', '(', ')', '$', '`', '*', '?', '[', ']', '\'', '"', '#':
			return "", false
		}
		b.WriteByte(ch)
	}
	return b.String(), true
}

func unquotePOSIXSingle(s string) (string, bool) {
	if len(s) < 2 || s[0] != '\'' {
		return "", false
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		if s[i] != '\'' {
			return "", false
		}
		i++
		endRel := strings.IndexByte(s[i:], '\'')
		if endRel < 0 {
			return "", false
		}
		b.WriteString(s[i : i+endRel])
		i += endRel + 1
		if i == len(s) {
			return b.String(), true
		}
		if i+2 <= len(s) && s[i] == '\\' && s[i+1] == '\'' {
			b.WriteByte('\'')
			i += 2
			continue
		}
		return "", false
	}
	return "", false
}

func unquoteShellDouble(s string) (string, bool) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(s)-1; i++ {
		if s[i] == '\\' {
			if i+1 >= len(s)-1 {
				return "", false
			}
			next := s[i+1]
			switch next {
			case '"', '\\', '$', '`':
				b.WriteByte(next)
			default:
				b.WriteByte('\\')
				b.WriteByte(next)
			}
			i++
			continue
		}
		if s[i] == '"' {
			return "", false
		}
		b.WriteByte(s[i])
	}
	return b.String(), true
}

func unquotePOSIXWord(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		switch s[i] {
		case '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return "", false
			}
			b.WriteString(s[i+1 : i+1+end])
			i += end + 2
		case '"':
			i++
			closed := false
			for i < len(s) {
				if s[i] == '"' {
					i++
					closed = true
					break
				}
				if s[i] == '\\' {
					if i+1 >= len(s) {
						return "", false
					}
					next := s[i+1]
					switch next {
					case '"', '\\', '$', '`':
						b.WriteByte(next)
					default:
						b.WriteByte('\\')
						b.WriteByte(next)
					}
					i += 2
					continue
				}
				b.WriteByte(s[i])
				i++
			}
			if !closed {
				return "", false
			}
		case '\\':
			if i+1 >= len(s) || s[i+1] == '\n' || s[i+1] == '\r' {
				return "", false
			}
			b.WriteByte(s[i+1])
			i += 2
		case ' ', '\t', '\n', '\r',
			'|', '&', ';', '<', '>', '(', ')', '$', '`', '*', '?', '[', ']', '#':
			return "", false
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String(), true
}
