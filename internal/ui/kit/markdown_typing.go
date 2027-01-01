package kit

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// MarkdownTyping helps with lists and quotes in a text box: a marker typed at the
// start of a line takes the space Markdown wants, and a new line goes on with the
// list it is in. The zero value is ready.
type MarkdownTyping struct {
	// What the box held as it was built last, and where its caret was.
	text  string
	caret int
	seen  bool
	// after is where the caret goes once the box holds fixed.
	fixed string
	after int
	fix   bool
}

// listLine is the Markdown list, task, quotation or plain line the
// caret ends, split into the parts a continuation keeps.
type listLine struct {
	indent  string
	bullet  byte
	number  int
	delim   byte
	quote   bool
	task    bool
	content string
}

// continueList continues the list, task list or quotation at
// the end of the caret's line. An empty item outdents, or leaves the list at
// the top level, as a word processor's Enter does.
func continueList(text string, caret int) (string, int, bool) {
	runes := []rune(text)
	if caret < 0 || caret > len(runes) {
		return "", 0, false
	}
	lineStart := caret
	for lineStart > 0 && runes[lineStart-1] != '\n' {
		lineStart--
	}
	lineEnd := caret
	for lineEnd < len(runes) && runes[lineEnd] != '\n' {
		lineEnd++
	}
	if caret != lineEnd {
		return "", 0, false
	}
	line, ok := parseListLine(strings.TrimSuffix(string(runes[lineStart:lineEnd]), "\r"))
	if !ok {
		return "", 0, false
	}
	if strings.TrimSpace(line.content) == "" {
		if line.quote {
			return replaceLine(runes, lineStart, lineEnd, ""), lineStart, true
		}
		if indent := outdent(line.indent); indent != line.indent {
			line.indent = indent
			next := line.nextPrefix()
			return replaceLine(runes, lineStart, lineEnd, next), lineStart + len([]rune(next)), true
		}
		return replaceLine(runes, lineStart, lineEnd, ""), lineStart, true
	}
	insert := "\n" + line.nextPrefix()
	return string(runes[:caret]) + insert + string(runes[caret:]), caret + len([]rune(insert)), true
}

func replaceLine(runes []rune, start, end int, line string) string {
	return string(runes[:start]) + line + string(runes[end:])
}

func outdent(indent string) string {
	if strings.HasSuffix(indent, "\t") {
		return indent[:len(indent)-1]
	}
	if strings.HasSuffix(indent, "  ") {
		return indent[:len(indent)-2]
	}
	return ""
}

func (l listLine) nextPrefix() string {
	switch {
	case l.quote:
		return l.indent + "> "
	case l.task:
		return l.indent + string(l.bullet) + " [ ] "
	case l.bullet != 0:
		return l.indent + string(l.bullet) + " "
	default:
		return l.indent + strconv.Itoa(l.number+1) + string(l.delim) + " "
	}
}

func parseListLine(line string) (listLine, bool) {
	var out listLine
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	out.indent = line[:i]
	rest := line[i:]
	if rest == "" {
		return out, false
	}
	if rest[0] == '>' {
		j := 1
		for j < len(rest) && rest[j] == ' ' {
			j++
		}
		out.quote = true
		out.content = rest[j:]
		return out, true
	}
	if len(rest) >= 2 && isBullet(rest[0]) && rest[1] == ' ' {
		out.bullet = rest[0]
		body := rest[2:]
		switch {
		case strings.HasPrefix(body, "[ ] "):
			out.task = true
			out.content = body[4:]
		case strings.HasPrefix(body, "[x] "), strings.HasPrefix(body, "[X] "):
			out.task = true
			out.content = body[4:]
		default:
			out.content = body
		}
		return out, true
	}
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j == 0 || j+1 >= len(rest) || (rest[j] != '.' && rest[j] != ')') || rest[j+1] != ' ' {
		return out, false
	}
	n, err := strconv.Atoi(rest[:j])
	if err != nil {
		return out, false
	}
	out.number = n
	out.delim = rest[j]
	out.content = rest[j+2:]
	return out, true
}

func isBullet(b byte) bool {
	return b == '-' || b == '*' || b == '+'
}

// spaceMarker returns text with the space Markdown wants after a
// list or quotation marker typed at the start of a line: "-" becomes "- ",
// "1." becomes "1. ", and ">" becomes "> ". It compares the text before the
// key to tell typing from a deletion, so Backspace can remove the space it
// adds, and it leaves a marker alone once the line holds anything else. A star
// starts emphasis as often as a bullet, so it keeps its place.
func spaceMarker(prevText string, prevCaret int, text string, caret int) (string, int, bool) {
	runes := []rune(text)
	if caret <= 0 || caret > len(runes) || prevCaret != caret-1 {
		return "", 0, false
	}
	if caret < len(runes) && runes[caret] != '\n' {
		return "", 0, false
	}
	prev := []rune(prevText)
	if len(prev) != len(runes)-1 {
		return "", 0, false
	}
	at := caret - 1
	if string(prev) != string(runes[:at])+string(runes[at+1:]) {
		return "", 0, false
	}
	lineStart := at
	for lineStart > 0 && runes[lineStart-1] != '\n' {
		lineStart--
	}
	if !isMarkerLine(string(runes[lineStart:caret])) {
		return "", 0, false
	}
	return string(runes[:caret]) + " " + string(runes[caret:]), caret + 1, true
}

// isMarkerLine reports whether line is only the indent and the
// Markdown marker up to the caret.
func isMarkerLine(line string) bool {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	rest := line[i:]
	switch rest {
	case "-", "+", ">":
		return true
	}
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j == 0 || j != len(rest)-1 {
		return false
	}
	return rest[j] == '.' || rest[j] == ')'
}

// Space adds the space as the box is built, over value: the typed text lands there
// and the box takes it as part of the same undo step, then puts the caret after it
// on the next build, as the space is not in the box yet.
func (m *MarkdownTyping) Space(box ui.Element, value *string) {
	anchor, caret := box.TextAnchorCaret()
	if m.fix {
		if *value == m.fixed {
			box.SetTextSelection(m.after, m.after)
		}
		m.fix = false
		anchor, caret = box.TextAnchorCaret()
	}
	if m.seen && anchor == caret && *value != m.text && box.Focused() && !box.Composing() {
		if next, after, ok := spaceMarker(m.text, m.caret, *value, caret); ok {
			*value = next
			*m = MarkdownTyping{text: next, caret: after, seen: true, fixed: next, after: after, fix: true}
			return
		}
	}
	m.text, m.caret, m.seen = *value, caret, true
}

// ContinueList turns a Return that breaks the line into the next item of the list
// the caret is in, and reports whether it did.
func ContinueList(k ui.TextKey) bool {
	anchor, caret := k.Selection()
	if anchor != caret {
		return false
	}
	next, after, ok := continueList(k.Text(), caret)
	if !ok {
		return false
	}
	k.SetText(next)
	k.SetSelection(after, after)
	return true
}
