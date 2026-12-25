package agentproto

import (
	"strconv"
	"strings"
)

// CommandStepKind says what a command did, as its actions tell: "search",
// "read" or "list_files", and "command" for a mix or anything else.
func CommandStepKind(actions []CommandActionMeta) string {
	if len(actions) == 0 {
		return "command"
	}
	first := actions[0].Kind
	switch first {
	case "search":
		return first
	case "read", "list_files":
		for _, act := range actions[1:] {
			if act.Kind != "" && act.Kind != "unknown" && act.Kind != first {
				return "command"
			}
		}
		return first
	}
	return "command"
}

// FoundCount is how many lines a search matched, or how many entries a listing
// has. The closed step says it. It is 0 for any other command.
func FoundCount(actions []CommandActionMeta, output string) int {
	switch CommandStepKind(actions) {
	case "search":
		return SearchMatchCount(output)
	case "list_files":
		return ListedCount(output)
	}
	return 0
}

// SearchMatchCount counts the matches in the output of a search command.
func SearchMatchCount(output string) int {
	n := 0
	for line := range strings.Lines(output) {
		if _, _, _, ok := SearchHit(strings.TrimRight(line, "\r\n")); ok {
			n++
		}
	}
	return n
}

// ListedCount counts the entries in the output of a listing.
func ListedCount(output string) int {
	n := 0
	for line := range strings.Lines(output) {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// SearchHit reads a line of search output as a match, written as "12:code" or
// "path:12:code". file is empty when the line does not name one.
func SearchHit(raw string) (file string, number int, code string, ok bool) {
	line := strings.TrimLeft(raw, " \t")
	first := strings.IndexByte(line, ':')
	if first <= 0 {
		return "", 0, "", false
	}
	if n, ok := lineNumber(line[:first]); ok {
		return "", n, line[first+1:], true
	}
	path := line[:first]
	if first >= len(line)-2 || strings.ContainsAny(path, " \t\"'`()[]{}") || !strings.ContainsAny(path, "./") {
		return "", 0, "", false
	}
	rest := line[first+1:]
	second := strings.IndexByte(rest, ':')
	if second <= 0 {
		return "", 0, "", false
	}
	if n, ok := lineNumber(rest[:second]); ok {
		return path, n, rest[second+1:], true
	}
	return "", 0, "", false
}

func lineNumber(s string) (int, bool) {
	if s == "" || len(s) > 9 || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}
