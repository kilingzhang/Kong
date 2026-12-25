package agentproto

import (
	"regexp"
	"strings"
)

// TextBox is one check box of a description.
type TextBox struct {
	Text string
	On   bool
	// Line is the line it stands on, from 0.
	Line int
	// at is where its mark, the character between the brackets, stands.
	at int
}

var boxLine = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,9}[.)])\s+\[([ xX])\]\s+(.*?)\s*$`)

// TextBoxes lists the check boxes of a Markdown text, in order. What stands in
// a code block is code.
func TextBoxes(text string) []TextBox {
	var out []TextBox
	fence := ""
	at, line := 0, -1
	for raw := range strings.SplitAfterSeq(text, "\n") {
		start := at
		at += len(raw)
		line++
		body := strings.TrimRight(raw, "\r\n")
		trimmed := strings.TrimSpace(body)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			mark := trimmed[:1]
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, mark))]
			continue
		}
		m := boxLine.FindStringSubmatchIndex(body)
		if m == nil {
			continue
		}
		out = append(out, TextBox{Text: body[m[4]:m[5]], On: body[m[2]:m[3]] != " ", Line: line, at: start + m[2]})
	}
	return out
}

// SetTextBox returns text with the mark of its box b set.
func SetTextBox(text string, b TextBox, on bool) string {
	mark := " "
	if on {
		mark = "x"
	}
	return text[:b.at] + mark + text[b.at+1:]
}

// FindTextBox finds the box with this text, the one nearest to index when
// several have it.
func FindTextBox(all []TextBox, index int, text string) (TextBox, bool) {
	best, found := TextBox{}, false
	bestGap := 0
	for i, b := range all {
		if b.Text != strings.TrimSpace(text) {
			continue
		}
		gap := i - index
		if gap < 0 {
			gap = -gap
		}
		if !found || gap < bestGap {
			best, bestGap, found = b, gap, true
		}
	}
	return best, found
}
