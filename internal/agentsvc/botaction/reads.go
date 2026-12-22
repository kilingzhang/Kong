//go:build !ios && !android

package botaction

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// lookingCommands only look, whatever they are given.
var lookingCommands = []string{"cd", "cut", "df", "id", "nl", "ps", "sw_vers", "tr", "uname", "uptime", "whoami"}

// rtkSame are the subcommands of rtk, a proxy that shortens output, that run
// the command of the same name and nothing else. Others, such as "rtk test",
// run whatever they are given.
var rtkSame = []string{"diff", "find", "gh", "git", "grep", "ls", "rg", "tree", "wc"}

// behindProxy is the command s stands for when it goes through rtk.
func behindProxy(s string) string {
	rest, ok := strings.CutPrefix(s, "rtk ")
	if !ok {
		return s
	}
	rest = strings.TrimSpace(rest)
	name, args, _ := strings.Cut(rest, " ")
	switch {
	case name == "bypass":
		return strings.TrimSpace(args)
	case name == "read":
		return "cat " + args
	case slices.Contains(rtkSame, name):
		return rest
	}
	return s
}

// plainGit is a git command without the options before its subcommand that
// leave what it does alone: the folder it runs in and paging. It returns s as
// it is when it cannot tell where the folder's name ends.
func plainGit(s string) string {
	rest, ok := strings.CutPrefix(s, "git ")
	if !ok {
		return s
	}
	for {
		rest = strings.TrimSpace(rest)
		if after, ok := strings.CutPrefix(rest, "--no-pager "); ok {
			rest = after
			continue
		}
		dir, ok := strings.CutPrefix(rest, "-C ")
		if !ok {
			return "git " + rest
		}
		dir = strings.TrimSpace(dir)
		end := strings.IndexAny(dir, " \t")
		if dir != "" && (dir[0] == '\'' || dir[0] == '"') {
			if end = strings.IndexByte(dir[1:], dir[0]); end >= 0 {
				end += 2
			}
		} else if end >= 0 && strings.ContainsAny(dir[:end], `'"\`) {
			return s
		}
		// The name ends at a space, so more quoted text cannot follow it.
		if end < 0 || end >= len(dir) || dir[end] != ' ' && dir[end] != '\t' ||
			dir[0] == '"' && strings.Contains(dir[:end], `\`) {
			return s
		}
		rest = dir[end:]
	}
}

// readsOnly reports a shell line made of commands that each only look, joined
// by pipes, "&&", "||", ";" or new lines. It says no whenever it cannot tell:
// a redirection into a file, a substitution, a group, or a job in the
// background.
func readsOnly(line string) bool {
	var segments []string
	var seg strings.Builder
	quote := byte(0)
	cut := func() {
		if s := strings.TrimSpace(seg.String()); s != "" {
			segments = append(segments, s)
		}
		seg.Reset()
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case quote == '\'':
			if ch == quote {
				quote = 0
			}
		case ch == '\\' && i+1 < len(line):
			seg.WriteByte(ch)
			i++
			ch = line[i]
		case ch == '`' || ch == '$' && i+1 < len(line) && line[i+1] == '(':
			return false
		case quote == '"':
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == '>':
			n := harmlessRedirect(line[i:])
			if n == 0 {
				return false
			}
			// Drop the stream number written before it.
			if s := seg.String(); strings.HasSuffix(s, " 1") || strings.HasSuffix(s, " 2") {
				seg.Reset()
				seg.WriteString(s[:len(s)-2])
			}
			i += n - 1
			continue
		case ch == '<' || ch == '(' || ch == ')' || ch == '{' || ch == '}':
			return false
		case ch == '&':
			if i+1 >= len(line) || line[i+1] != '&' {
				return false
			}
			i++
			cut()
			continue
		case ch == '|' || ch == ';' || ch == '\n' || ch == '\r':
			cut()
			continue
		}
		seg.WriteByte(ch)
	}
	cut()
	if quote != 0 || len(segments) == 0 {
		return false
	}
	for _, s := range segments {
		s = plainGit(behindProxy(s))
		if name, _, _ := strings.Cut(s, " "); slices.Contains(lookingCommands, name) {
			continue
		}
		_, reason, _, _ := agentproto.ClassifyApprovalRisk(agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, Command: s})
		if reason != agentproto.RiskReasonReadOnly {
			return false
		}
	}
	return true
}

// harmlessRedirect is the length of a redirection at the start of s that
// writes no file, or 0.
func harmlessRedirect(s string) int {
	for _, ok := range []string{">&1", ">&2", "> /dev/null", ">/dev/null"} {
		if strings.HasPrefix(s, ok) && (len(s) == len(ok) || strings.ContainsRune(" \t\r\n;|&", rune(s[len(ok)]))) {
			return len(ok)
		}
	}
	return 0
}
