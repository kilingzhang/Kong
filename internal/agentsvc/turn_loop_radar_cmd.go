//go:build !ios && !android

package agentsvc

import (
	"path/filepath"
	"strings"
)

type loopShellToken struct {
	val              string
	wasQuoted        bool
	hasUnquotedRedir bool
}

// isLoopReadOnlyCommand reports whether rawCmd is composed solely of allowlisted
// read-only inspection or search commands without side-effecting redirections or
// command substitutions. Non-zero exits from such probes (for example rg/grep
// returning 1 on zero matches) must not trigger loop protection.
func isLoopReadOnlyCommand(rawCmd string) bool {
	trimmed := unwrapLoopShellWrapper(strings.TrimSpace(rawCmd))
	if trimmed == "" {
		return false
	}
	segments, ok := splitLoopShellSegments(trimmed)
	if !ok || len(segments) == 0 {
		return false
	}
	validated := 0
	for _, seg := range segments {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		args, segOK := parseLoopReadOnlySegmentArgs(seg)
		if !segOK {
			return false
		}
		if len(args) == 0 {
			return false
		}
		if !isAllowlistedReadOnlyCommand(args) {
			return false
		}
		validated++
	}
	return validated > 0
}

// isLoopVerificationCommand reports whether cmd executes a build, vet, lint, or
// test verification command (never matching read-only searches like rg 'go test').
func isLoopVerificationCommand(cmd string) bool {
	if isLoopReadOnlyCommand(cmd) {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(cmd))
	if low == "" {
		return false
	}
	if isVerificationCommand(low) {
		return true
	}
	for _, pat := range []string{
		"go build", "cargo check", "cargo clippy", "cargo build",
		"vitest", "jest", "golangci-lint", "eslint", "tsc ",
		"mypy", "ruff", "make test", "make check", "script/test.sh",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}

func unwrapLoopShellWrapper(s string) string {
	// Reject outer command substitution before stripping double-quoted wrappers
	// such as `zsh -lc "echo '$(go test)'"`.
	if hasUnquotedOuterSubstitution(s) {
		return s
	}
	toks, ok := tokenizeLoopShellSegment(s)
	if !ok || len(toks) != 3 {
		return s
	}
	shell := strings.ToLower(filepath.Base(toks[0].val))
	if shell != "sh" && shell != "bash" && shell != "zsh" {
		return s
	}
	if toks[1].val != "-c" && toks[1].val != "-lc" && toks[1].val != "-cl" {
		return s
	}
	if !toks[2].wasQuoted {
		return s
	}
	return strings.TrimSpace(toks[2].val)
}

func hasUnquotedOuterSubstitution(s string) bool {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if inDouble {
			if ch == '"' {
				inDouble = false
				continue
			}
			if ch == '`' || (ch == '$' && i+1 < len(s) && s[i+1] == '(') {
				return true
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			return true
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				return true
			}
		}
	}
	return false
}

func splitLoopShellSegments(cmd string) ([]string, bool) {
	var (
		segments []string
		buf      strings.Builder
		inSingle bool
		inDouble bool
		escaped  bool
	)
	flush := func() {
		segments = append(segments, buf.String())
		buf.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			buf.WriteByte(ch)
			continue
		}
		if escaped {
			escaped = false
			buf.WriteByte(ch)
			continue
		}
		if ch == '\\' {
			escaped = true
			buf.WriteByte(ch)
			continue
		}
		if inDouble {
			if ch == '"' {
				inDouble = false
			} else if ch == '`' || (ch == '$' && i+1 < len(cmd) && cmd[i+1] == '(') {
				return nil, false
			}
			buf.WriteByte(ch)
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
			buf.WriteByte(ch)
		case '"':
			inDouble = true
			buf.WriteByte(ch)
		case '`':
			return nil, false
		case '$':
			if i+1 < len(cmd) && cmd[i+1] == '(' {
				return nil, false
			}
			buf.WriteByte(ch)
		case ';', '\n':
			flush()
		case '|':
			if i+1 < len(cmd) && (cmd[i+1] == '|' || cmd[i+1] == '&') {
				i++
			}
			flush()
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				i++
				flush()
				continue
			}
			if i > 0 && cmd[i-1] == '>' {
				buf.WriteByte(ch)
				continue
			}
			return nil, false
		default:
			buf.WriteByte(ch)
		}
	}
	if inSingle || inDouble || escaped {
		return nil, false
	}
	if buf.Len() > 0 {
		flush()
	}
	return segments, true
}

func tokenizeLoopShellSegment(seg string) ([]loopShellToken, bool) {
	var tokens []loopShellToken
	n := len(seg)
	i := 0
	for i < n {
		for i < n && (seg[i] == ' ' || seg[i] == '\t' || seg[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		var (
			buf              strings.Builder
			inSingle         bool
			inDouble         bool
			escaped          bool
			wasQuoted        bool
			hasUnquotedRedir bool
		)
		for i < n {
			ch := seg[i]
			if inSingle {
				if ch == '\'' {
					inSingle = false
				} else {
					buf.WriteByte(ch)
				}
				i++
				continue
			}
			if escaped {
				escaped = false
				buf.WriteByte(ch)
				i++
				continue
			}
			if ch == '\\' {
				escaped = true
				i++
				continue
			}
			if inDouble {
				if ch == '"' {
					inDouble = false
				} else {
					buf.WriteByte(ch)
				}
				i++
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\r' {
				break
			}
			switch ch {
			case '\'':
				inSingle = true
				wasQuoted = true
			case '"':
				inDouble = true
				wasQuoted = true
			case '>', '<':
				hasUnquotedRedir = true
				buf.WriteByte(ch)
			default:
				buf.WriteByte(ch)
			}
			i++
		}
		if inSingle || inDouble || escaped {
			return nil, false
		}
		tokens = append(tokens, loopShellToken{
			val:              buf.String(),
			wasQuoted:        wasQuoted,
			hasUnquotedRedir: hasUnquotedRedir,
		})
	}
	return tokens, true
}

func parseLoopReadOnlySegmentArgs(seg string) ([]string, bool) {
	toks, ok := tokenizeLoopShellSegment(seg)
	if !ok {
		return nil, false
	}
	args := make([]string, 0, len(toks))
	seenCmd := false
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok.hasUnquotedRedir {
			switch tok.val {
			case "2>&1", "1>&2", ">&2", "2>/dev/null", ">/dev/null", "1>/dev/null":
				continue
			case "2>", ">", "1>":
				if i+1 < len(toks) && !toks[i+1].hasUnquotedRedir && toks[i+1].val == "/dev/null" {
					i++
					continue
				}
				return nil, false
			default:
				return nil, false
			}
		}
		if !seenCmd && !tok.wasQuoted && isShellEnvAssignment(tok.val) {
			continue
		}
		seenCmd = true
		args = append(args, tok.val)
	}
	return args, true
}

func isShellEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}

func isAllowlistedReadOnlyCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	head := strings.ToLower(filepath.Base(args[0]))
	switch head {
	case "cd", "pwd", "echo", "printf", "true", "false",
		"ls", "cat", "head", "tail", "wc", "stat", "du", "df", "file",
		"which", "type", "basename", "dirname", "realpath", "readlink",
		"rg", "grep", "egrep", "fgrep", "ag",
		"diff", "cmp", "comm", "sort", "uniq", "cut", "tr", "jq",
		"test", "[", "[[", "tree", "fd":
		return true
	case "sed":
		return isReadOnlySedArgs(args[1:])
	case "find":
		return isReadOnlyFindArgs(args[1:])
	case "command":
		return isReadOnlyCommandLookupArgs(args[1:])
	case "git":
		return isReadOnlyGitArgs(args[1:])
	default:
		return false
	}
}

func isReadOnlySedArgs(args []string) bool {
	for _, a := range args {
		if a == "-i" || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return false
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a[1:], "i") {
			return false
		}
	}
	return true
}

func isReadOnlyFindArgs(args []string) bool {
	for _, a := range args {
		switch a {
		case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls":
			return false
		}
	}
	return true
}

func isReadOnlyCommandLookupArgs(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if !strings.HasPrefix(a, "-") {
			return false
		}
		if a == "-v" || a == "-V" || (!strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "vV")) {
			return true
		}
	}
	return false
}

func isReadOnlyGitArgs(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env":
			i++
			continue
		case "--no-pager", "--paginate", "-P", "-p", "--bare",
			"--literal-pathspecs", "--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs",
			"--no-replace-objects", "--no-optional-locks":
			continue
		}
		if strings.HasPrefix(a, "--") && strings.Contains(a, "=") {
			continue
		}
		if strings.HasPrefix(a, "-C") || strings.HasPrefix(a, "-c") {
			continue
		}
		if strings.HasPrefix(a, "-") {
			return false
		}
		switch strings.ToLower(a) {
		case "status", "diff", "log", "show", "grep", "ls-files", "rev-parse",
			"blame", "cat-file", "ls-tree", "merge-base", "symbolic-ref",
			"shortlog", "describe", "check-ignore", "rev-list":
			return true
		default:
			return false
		}
	}
	return false
}

// splitAndChainSegments splits a shell command on unquoted && operators while
// respecting single quotes, double quotes, and backslash escapes. Commands using
// ||, ;, newlines, or background & return ok=false so callers do not treat
// fallback operators (such as `go test || true`) as passing verification.
func splitAndChainSegments(cmd string) ([]string, bool) {
	var (
		segments []string
		buf      strings.Builder
		inSingle bool
		inDouble bool
		escaped  bool
	)
	flush := func() {
		if seg := strings.TrimSpace(buf.String()); seg != "" {
			segments = append(segments, seg)
		}
		buf.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			buf.WriteByte(ch)
			continue
		}
		if escaped {
			escaped = false
			buf.WriteByte(ch)
			continue
		}
		if ch == '\\' {
			escaped = true
			buf.WriteByte(ch)
			continue
		}
		if inDouble {
			if ch == '"' {
				inDouble = false
			}
			buf.WriteByte(ch)
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
			buf.WriteByte(ch)
		case '"':
			inDouble = true
			buf.WriteByte(ch)
		case ';', '\n':
			return nil, false
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				return nil, false
			}
			buf.WriteByte(ch)
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				i++
				flush()
				continue
			}
			if i > 0 && cmd[i-1] == '>' {
				buf.WriteByte(ch)
				continue
			}
			return nil, false
		default:
			buf.WriteByte(ch)
		}
	}
	if inSingle || inDouble || escaped {
		return nil, false
	}
	flush()
	return segments, len(segments) > 0
}

func canonicalCommandSegmentKey(rawSeg string) string {
	seg := unwrapLoopShellWrapper(strings.TrimSpace(rawSeg))
	if seg == "" || isLoopReadOnlyCommand(seg) {
		return ""
	}
	toks, ok := tokenizeLoopShellSegment(seg)
	if !ok {
		return strings.Join(strings.Fields(strings.ToLower(seg)), " ")
	}
	parts := make([]string, 0, len(toks))
	seenCmd := false
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok.hasUnquotedRedir {
			switch tok.val {
			case "2>&1", "1>&2", ">&2", "2>/dev/null", ">/dev/null", "1>/dev/null":
				continue
			case "2>", ">", "1>":
				if i+1 < len(toks) && !toks[i+1].hasUnquotedRedir && toks[i+1].val == "/dev/null" {
					i++
					continue
				}
			}
		}
		if !seenCmd && !tok.wasQuoted && isShellEnvAssignment(tok.val) {
			continue
		}
		seenCmd = true
		parts = append(parts, tok.val)
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func canonicalVerificationKey(rawSeg string) string {
	key := canonicalCommandSegmentKey(rawSeg)
	if key != "" && isVerificationCommand(key) {
		return key
	}
	return ""
}
