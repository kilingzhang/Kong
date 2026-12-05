package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// composerListLine is the Markdown list, task, quotation or plain line the
// caret ends, split into the parts a continuation keeps.
type composerListLine struct {
	indent  string
	bullet  byte
	number  int
	delim   byte
	quote   bool
	task    bool
	content string
}

// continueComposerMarkdownList continues the list, task list or quotation at
// the end of the caret's line. An empty item outdents, or leaves the list at
// the top level, as a word processor's Enter does.
func continueComposerMarkdownList(text string, caret int) (string, int, bool) {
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
	line, ok := parseComposerListLine(strings.TrimSuffix(string(runes[lineStart:lineEnd]), "\r"))
	if !ok {
		return "", 0, false
	}
	if strings.TrimSpace(line.content) == "" {
		if line.quote {
			return replaceComposerLine(runes, lineStart, lineEnd, ""), lineStart, true
		}
		if indent := outdentComposerIndent(line.indent); indent != line.indent {
			line.indent = indent
			next := line.nextPrefix()
			return replaceComposerLine(runes, lineStart, lineEnd, next), lineStart + len([]rune(next)), true
		}
		return replaceComposerLine(runes, lineStart, lineEnd, ""), lineStart, true
	}
	insert := "\n" + line.nextPrefix()
	return string(runes[:caret]) + insert + string(runes[caret:]), caret + len([]rune(insert)), true
}

func replaceComposerLine(runes []rune, start, end int, line string) string {
	return string(runes[:start]) + line + string(runes[end:])
}

func outdentComposerIndent(indent string) string {
	if strings.HasSuffix(indent, "\t") {
		return indent[:len(indent)-1]
	}
	if strings.HasSuffix(indent, "  ") {
		return indent[:len(indent)-2]
	}
	return ""
}

func (l composerListLine) nextPrefix() string {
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

func parseComposerListLine(line string) (composerListLine, bool) {
	var out composerListLine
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
	if len(rest) >= 2 && isComposerBullet(rest[0]) && rest[1] == ' ' {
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

func isComposerBullet(b byte) bool {
	return b == '-' || b == '*' || b == '+'
}

// autoSpaceComposerMarker returns text with the space Markdown wants after a
// list or quotation marker typed at the start of a line: "-" becomes "- ",
// "1." becomes "1. ", and ">" becomes "> ". It compares the text before the
// key to tell typing from a deletion, so Backspace can remove the space it
// adds, and it leaves a marker alone once the line holds anything else. A star
// starts emphasis as often as a bullet, so it keeps its place.
func autoSpaceComposerMarker(prevText string, prevCaret int, text string, caret int) (string, int, bool) {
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
	if !isComposerMarkerLine(string(runes[lineStart:caret])) {
		return "", 0, false
	}
	return string(runes[:caret]) + " " + string(runes[caret:]), caret + 1, true
}

// isComposerMarkerLine reports whether line is only the indent and the
// Markdown marker up to the caret.
func isComposerMarkerLine(line string) bool {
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

// autoSpaceComposerMarkerInput adds the space as the composer is built: the
// typed text lands in the bound draft and the editor takes it as part of the
// same undo step, then puts the caret after it on the next build, as the space
// is not in the editor's text yet.
func autoSpaceComposerMarkerInput(in ui.Element, pv *PaneView) {
	anchor, caret := in.TextAnchorCaret()
	state := &pv.ComposerTyping
	if state.fixSet {
		if pv.Draft == state.fixDraft {
			in.SetTextSelection(state.fixCaret, state.fixCaret)
		}
		state.fixSet = false
		anchor, caret = in.TextAnchorCaret()
	}
	if state.seen && anchor == caret && pv.Draft != state.draft && in.Focused() && !in.Composing() {
		if next, nextCaret, ok := autoSpaceComposerMarker(state.draft, state.caret, pv.Draft, caret); ok {
			pv.Draft = next
			state.fixDraft, state.fixCaret, state.fixSet = next, nextCaret, true
			state.draft, state.caret, state.seen = next, nextCaret, true
			return
		}
	}
	state.draft, state.caret, state.seen = pv.Draft, caret, true
}

// handleComposerMarkdownNewline turns Enter into a Markdown continuation when
// the key would break the line: Shift+Enter on a keyboard, plain Enter on a
// touch keyboard where the send button, not Enter, sends.
func (a *Controller) handleComposerMarkdownNewline(k ui.TextKey, fc *composerRenderCtx) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	breaksLine := k.Mods == ui.Shift
	if fc.vpFlags.touchTargets {
		breaksLine = k.Mods == 0 || k.Mods == ui.Shift
	}
	if !breaksLine {
		return false
	}
	anchor, caret := k.Selection()
	if anchor != caret {
		return false
	}
	next, nextCaret, ok := continueComposerMarkdownList(k.Text(), caret)
	if !ok {
		return false
	}
	k.SetText(next)
	k.SetSelection(nextCaret, nextCaret)
	return true
}
