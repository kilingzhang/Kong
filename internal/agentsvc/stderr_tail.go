//go:build !ios && !android

package agentsvc

import (
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

const defaultStderrExcerptMaxRunes = 512

var (
	stderrErrorLineRE    = regexp.MustCompile(`(?i)^(?:[a-z]*error|fatal)(?: ?\[[^\]]+\])?:\s*\S`)
	stderrExitSummaryRE  = regexp.MustCompile(`(?i)\b(?:exit status|exit code|exited with code)\s+\d+\.?$`)
	stderrTrailingNoteRE = regexp.MustCompile(`(?i)^note:\s`)
)

// stderrTail keeps the most recent bytes a child process wrote to stderr.
// codex app-server reports warnings and fatal provider errors there, and the
// process exits before anything else captures them. The buffer is bounded so a
// chatty child can never grow the server's memory or logs without limit.
// StderrTail aliases stderrTail for driver subpackages capturing child stderr.
type StderrTail = stderrTail

type stderrTail struct {
	mu  sync.Mutex
	buf []byte
	max int
}

// NewStderrTail allocates a bounded circular stderr buffer.
func NewStderrTail(max int) *StderrTail {
	return newStderrTail(max)
}

func newStderrTail(max int) *stderrTail {
	if max <= 0 {
		max = 8192
	}
	return &stderrTail{max: max}
}

func trimLeadingUTF8Continuation(b []byte) []byte {
	i := 0
	for i < len(b) && !utf8.RuneStart(b[i]) {
		i++
	}
	return b[i:]
}

func (t *stderrTail) Write(p []byte) (int, error) {
	if t == nil {
		return len(p), nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= t.max {
		tail := trimLeadingUTF8Continuation(p[len(p)-t.max:])
		t.buf = append(t.buf[:0], tail...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	if overflow := len(t.buf) - t.max; overflow > 0 {
		tail := trimLeadingUTF8Continuation(t.buf[overflow:])
		copy(t.buf, tail)
		t.buf = t.buf[:len(tail)]
	}
	return len(p), nil
}

// Tail returns a copy of the retained UTF-8-aligned bytes.
func (t *stderrTail) Tail() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.buf) == 0 {
		return ""
	}
	return string(append([]byte(nil), trimLeadingUTF8Continuation(t.buf)...))
}

// FormatStderrExcerpt extracts the most actionable error/panic excerpt from child stderr:
// skips trailing Rust `note: run with RUST_BACKTRACE=1...` lines (#44239), includes
// preceding panic location or wrapper failure context, and truncates on UTF-8 rune
// boundaries without splitting multi-byte characters (#45705).
func FormatStderrExcerpt(tail string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = defaultStderrExcerptMaxRunes
	}
	rawLines := strings.Split(strings.ReplaceAll(tail, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		fields := strings.Fields(ln)
		if len(fields) > 0 {
			lines = append(lines, strings.Join(fields, " "))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	errorIdx := -1
	causeIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if errorIdx < 0 && stderrErrorLineRE.MatchString(lines[i]) {
			errorIdx = i
		}
		if causeIdx < 0 && !stderrTrailingNoteRE.MatchString(lines[i]) {
			causeIdx = i
		}
		if errorIdx >= 0 && causeIdx >= 0 {
			break
		}
	}
	endsWithNote := causeIdx >= 0 && causeIdx < len(lines)-1
	lineIdx := errorIdx
	if errorIdx < 0 || stderrExitSummaryRE.MatchString(lines[len(lines)-1]) {
		if endsWithNote {
			lineIdx = causeIdx
		} else {
			lineIdx = len(lines) - 1
		}
	}
	line := lines[lineIdx]
	contextLines := 0
	if stderrExitSummaryRE.MatchString(line) {
		contextLines = 2
	} else if lineIdx == causeIdx && endsWithNote {
		contextLines = 1
	}
	start := max(0, lineIdx-contextLines)
	excerpt := strings.Join(lines[start:lineIdx+1], " | ")
	runes := []rune(excerpt)
	if len(runes) <= maxRunes {
		return excerpt
	}
	keep := max(1, maxRunes-1)
	if excerpt != line {
		return "…" + string(runes[len(runes)-keep:])
	}
	return string(runes[:keep]) + "…"
}
