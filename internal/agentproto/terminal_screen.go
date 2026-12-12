package agentproto

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// maxScreenColumns bounds one retained line so an oversized cursor address
	// cannot expand the snapshot without limit.
	maxScreenColumns = 4096
	// maxPendingEscape bounds the escape prefix carried across Write calls.
	maxPendingEscape = 64
)

// TerminalOutputScreenState incrementally reduces streaming command output
// containing carriage returns (\r) or ANSI line-erase/cursor-up CSI sequences
// into a compact visible text snapshot without retaining transient progress frames.
type TerminalOutputScreenState struct {
	lines [][]rune
	row   int
	col   int
	// pending carries an escape sequence split across Write calls so chunked
	// output reduces exactly like the same bytes written at once.
	pending string
}

// NeedsTerminalScreenState reports whether s contains control characters that
// require screen-state reduction (\r or ESC).
func NeedsTerminalScreenState(s string) bool {
	return strings.IndexByte(s, '\r') >= 0 || strings.IndexByte(s, '\x1b') >= 0
}

// Write applies delta onto the virtual screen buffer.
func (st *TerminalOutputScreenState) Write(delta string) {
	if st.pending != "" {
		delta = st.pending + delta
		st.pending = ""
	}
	if delta == "" {
		return
	}
	if len(st.lines) == 0 {
		st.lines = [][]rune{nil}
	}
	for i := 0; i < len(delta); {
		b := delta[i]
		switch b {
		case '\r':
			if i+1 < len(delta) && delta[i+1] == '\n' {
				st.newline()
				i += 2
				continue
			}
			st.col = 0
			i++
		case '\n':
			st.newline()
			i++
		case '\b':
			if st.col > 0 {
				st.col--
			}
			i++
		case '\x1b':
			n, incomplete := st.consumeEscape(delta[i:])
			if incomplete {
				if len(delta)-i <= maxPendingEscape {
					st.pending = delta[i:]
					return
				}
				return
			}
			i += n
		default:
			r, size := utf8.DecodeRuneInString(delta[i:])
			if size <= 0 {
				i++
				continue
			}
			if r >= 0x20 || r == '\t' {
				st.putRune(r)
			}
			i += size
		}
	}
}

// String renders the reduced terminal screen text.
func (st *TerminalOutputScreenState) String() string {
	if st == nil || len(st.lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, line := range st.lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if len(line) > 0 {
			b.WriteString(string(line))
		}
	}
	return b.String()
}

func (st *TerminalOutputScreenState) ensureRow(row int) {
	for len(st.lines) <= row {
		st.lines = append(st.lines, nil)
	}
}

func (st *TerminalOutputScreenState) newline() {
	st.row++
	st.col = 0
	st.ensureRow(st.row)
	const maxScreenLines = 4096
	if len(st.lines) > maxScreenLines {
		drop := len(st.lines) - maxScreenLines
		st.lines = append([][]rune(nil), st.lines[drop:]...)
		st.row = max(0, st.row-drop)
	}
}

func (st *TerminalOutputScreenState) putRune(r rune) {
	if st.col >= maxScreenColumns {
		return
	}
	st.ensureRow(st.row)
	line := st.lines[st.row]
	for len(line) < st.col {
		line = append(line, ' ')
	}
	if st.col < len(line) {
		line[st.col] = r
	} else {
		line = append(line, r)
	}
	st.lines[st.row] = line
	st.col++
}

// consumeEscape reports how many bytes of seq belong to the escape sequence at
// its start. incomplete is true when seq ends in the middle of a sequence the
// caller should retry once more bytes arrive.
func (st *TerminalOutputScreenState) consumeEscape(seq string) (n int, incomplete bool) {
	if len(seq) < 2 {
		return len(seq), true
	}
	if seq[1] != '[' {
		return 2, false
	}
	end := 2
	for end < len(seq) {
		c := seq[end]
		if c >= 0x40 && c <= 0x7e {
			param := seq[2:end]
			st.handleCSI(c, param)
			return end + 1, false
		}
		end++
	}
	return len(seq), true
}

func (st *TerminalOutputScreenState) handleCSI(cmd byte, param string) {
	st.ensureRow(st.row)
	switch cmd {
	case 'K':
		n := 0
		if param != "" {
			n, _ = strconv.Atoi(param)
		}
		line := st.lines[st.row]
		switch n {
		case 0:
			if st.col < len(line) {
				st.lines[st.row] = line[:st.col]
			}
		case 1:
			limit := min(st.col+1, len(line))
			for j := 0; j < limit; j++ {
				line[j] = ' '
			}
		case 2:
			st.lines[st.row] = nil
			st.col = 0
		}
	case 'A':
		n := 1
		if param != "" {
			if parsed, err := strconv.Atoi(param); err == nil && parsed > 0 {
				n = parsed
			}
		}
		st.row = max(0, st.row-n)
		st.ensureRow(st.row)
	case 'G':
		n := 1
		if param != "" {
			if parsed, err := strconv.Atoi(param); err == nil && parsed > 0 {
				n = parsed
			}
		}
		st.col = min(n-1, maxScreenColumns)
	}
}
