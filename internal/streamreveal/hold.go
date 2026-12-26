package streamreveal

import "strings"

// Text still coming in ends anywhere, and Markdown read up to there may be
// something else than it turns out to be. What is not decided yet waits, so
// that nothing shows as one thing first and as another after.

// holdTail leaves out the end of src while it may be read as something else
// with the text that follows: a line of marks alone, the opening line of a
// code block, a table row not written to its end, or a table's header whose
// rule has not come. A row comes in whole, as each letter of one would move
// all the columns.
func holdTail(src string) string {
	line := strings.LastIndexByte(src, '\n') + 1
	if undecidedLine(src[line:]) {
		return src[:line]
	}
	if tableLine(src[line:]) {
		src = src[:line]
	} else if line < len(src) {
		return src
	}
	// The table lines before it: a header alone waits for its rule.
	first, lines := len(src), 0
	for first > 0 && lines < 2 {
		prev := strings.LastIndexByte(src[:first-1], '\n') + 1
		if !tableLine(src[prev:first]) {
			break
		}
		first, lines = prev, lines+1
	}
	if lines == 1 {
		return src[:first]
	}
	return src
}

// tableLine reports whether line starts as a row of a table.
func tableLine(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " "), "|")
}

// fenceLine reports whether line starts with the marks that open or close a
// code block.
func fenceLine(line string) bool {
	s := strings.TrimLeft(line, " \t>")
	return strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~")
}

// undecidedLine reports whether line, not ended yet, holds marks alone, as
// the dash of a list item, which under a paragraph makes it a heading, or the
// opening of a code block, whose language is not written yet.
func undecidedLine(line string) bool {
	s := strings.Trim(line, " \t>")
	if s == "" {
		return false
	}
	if fenceLine(s) {
		return true
	}
	if strings.Trim(s, "-=*_#+`~") == "" {
		return true
	}
	item := strings.TrimLeft(s, "0123456789")
	if n := len(s) - len(item); n > 0 && n <= 9 {
		if item == "" || item == "." || item == ")" {
			return true
		}
	} else if s[0] == '-' || s[0] == '*' || s[0] == '+' {
		// The box of a task.
		switch strings.TrimLeft(s[1:], " ") {
		case "[", "[x", "[X", "[]", "[ ]", "[x]", "[X]":
			return true
		}
	}
	return false
}

// longestHeld is how many bytes of a link or code still being written wait
// for its end.
const longestHeld = 400

// holdOpen leaves out a link or code within a line at the end of src that is
// not written to its end: the link would show without its icon first, and the
// code take its look, of a file's link or a color, only with its last letter.
func holdOpen(src string) string {
	line := strings.LastIndexByte(src, '\n') + 1
	for at := max(line, len(src)-longestHeld); at < len(src); {
		k := strings.IndexAny(src[at:], "[`")
		if k < 0 {
			break
		}
		at += k
		_, _, end, ok := wholeAt(src, at)
		switch {
		case ok && end == 0:
			if at > line && src[at-1] == '!' {
				at--
			}
			return src[:at]
		case ok:
			at = end
		default:
			at++
		}
	}
	return src
}

// wholeAt reads the link or the code within a line at i of src: where its text
// starts, how many bytes that is, and where all of it ends, 0 while it may
// still become one with the text that follows.
func wholeAt(src string, i int) (text, size, end int, ok bool) {
	switch src[i] {
	case '[':
		size, end, ok = linkAt(src, i)
		return i + 1, size, end, ok
	case '`':
		if i > 0 && src[i-1] == '`' {
			return 0, 0, 0, false
		}
		n := 1
		for i+n < len(src) && src[i+n] == '`' {
			n++
		}
		text = i + n
		if n >= 3 && strings.TrimSpace(src[strings.LastIndexByte(src[:i], '\n')+1:i]) == "" {
			return 0, 0, 0, false // a code block
		}
		for k := text; k < len(src); {
			switch src[k] {
			case '\n':
				return 0, 0, 0, false
			case '`':
				from := k
				for k < len(src) && src[k] == '`' {
					k++
				}
				if k-from == n {
					return text, from - text, k, true
				}
			default:
				k++
			}
		}
		return text, 0, 0, true
	}
	return 0, 0, 0, false
}

// linkAt reads the link [label](address) at i of src and returns the bytes of
// its label and where it ends: 0 while it may still become one with the text
// that follows.
func linkAt(src string, i int) (label, end int, ok bool) {
	if src[i] != '[' {
		return 0, 0, false
	}
	k, depth := i+1, 1
	for ; k < len(src) && depth > 0; k++ {
		switch src[k] {
		case '\n':
			return 0, 0, false
		case '\\':
			k++
		case '[':
			depth++
		case ']':
			depth--
		}
	}
	if depth > 0 || k >= len(src) {
		return 0, 0, true
	}
	label = k - 1 - (i + 1)
	if src[k] != '(' || label == 0 {
		return 0, 0, false
	}
	for k, depth = k+1, 1; k < len(src); k++ {
		switch src[k] {
		case '\n':
			return 0, 0, false
		case '\\':
			k++
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return label, k + 1, true
			}
		}
	}
	return label, 0, true
}
