package room

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/locales"
)

// preview cuts text to about lines lines of perLine wide characters, so a
// long message shows its start (docs/specs/hive.md 7.2). It cuts at a line
// end, or else at a sentence end, so the start never ends in half a line,
// and reports how many sections it keeps out of sight; zero means the whole
// text fits.
func preview(text string, lines int, perLine float64) (head string, hidden int) {
	src := strings.Split(strings.TrimSpace(text), "\n")
	budget, used := float64(lines), 0.0
	perLine = max(perLine, 8)
	var out []string
	fence := false
	for i, line := range src {
		t := strings.TrimSpace(line)
		if t == "" {
			used += .5
			out = append(out, line)
			continue
		}
		cost := max(1, math.Ceil(textWidth(line)/perLine))
		if used+cost <= budget {
			if strings.HasPrefix(t, "```") {
				fence = !fence
			}
			out = append(out, line)
			used += cost
			continue
		}
		if room := budget - used; room >= 1 && !fence && !strings.HasPrefix(t, "```") {
			if part := cutLine(line, room*perLine, len(strings.Join(out, "")) == 0); part != "" {
				out = append(out, part)
			}
		}
		hidden = sections(src[i:])
		break
	}
	if hidden == 0 {
		return text, 0
	}
	if fence {
		out = append(out, "```")
	}
	head = strings.TrimRightFunc(strings.Join(out, "\n"), unicode.IsSpace)
	if head == "" {
		// Not even a line fits: show the start of the first one.
		head = cutLine(src[0], budget*perLine, true)
	}
	return head, max(1, hidden)
}

// cutLine keeps the start of line that fits in width, ending at a sentence
// end; with none it keeps nothing, unless it must, when it cuts at the width.
func cutLine(line string, width float64, must bool) string {
	end, w := 0, 0.0
	for i, r := range line {
		w += runeWidth(r)
		if w > width {
			break
		}
		if sentenceEnd(line, i, r) {
			end = i + utf8.RuneLen(r)
		}
	}
	if end == 0 {
		if !must {
			return ""
		}
		w = 0
		for i, r := range line {
			if w += runeWidth(r); w > width-1 {
				end = i
				break
			}
		}
		if end == 0 {
			return line
		}
		return closeMarks(line[:end]) + "…"
	}
	return closeMarks(line[:end])
}

// sentenceEnd reports a mark that ends a sentence: a full-width one, or an
// ASCII one followed by a space or the end, so "2.0" or "main.go" is no end.
func sentenceEnd(line string, i int, r rune) bool {
	if strings.ContainsRune("。！？；", r) {
		return true
	}
	if !strings.ContainsRune(".!?;", r) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(line[i+1:])
	return i+1 >= len(line) || next == ' ' || next == '\t'
}

// closeMarks closes the code span or bold a cut line leaves open.
func closeMarks(s string) string {
	if strings.Count(s, "`")%2 == 1 {
		s += "`"
	}
	if strings.Count(s, "**")%2 == 1 {
		s += "**"
	}
	return s
}

// sections counts the paragraphs in lines.
func sections(lines []string) int {
	n, in := 0, false
	for _, l := range lines {
		blank := strings.TrimSpace(l) == ""
		if !blank && !in {
			n++
		}
		in = !blank
	}
	return n
}

// textWidth measures s in em: a wide (CJK) character is one, others about
// half.
func textWidth(s string) float64 {
	w := 0.0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

func runeWidth(r rune) float64 {
	if r >= 0x1100 && (unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)) {
		return 1
	}
	return .55
}

// leadingMention drops the "@name" a message to one member starts with,
// since the row already names who it is for.
func leadingMention(text, name string) string {
	t := strings.TrimSpace(text)
	if name == "" || !strings.HasPrefix(t, "@"+name) {
		return text
	}
	rest := t[len(name)+1:]
	if r, _ := utf8.DecodeRuneInString(rest); r != utf8.RuneError && !isNameEnd(r) {
		return text
	}
	return strings.TrimLeft(rest, " \t,，:：")
}

func isNameEnd(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == ',' || r == '，' || r == ':' || r == '：'
}

// boldMentions sets the names after an @ in bold, outside code. A name that
// Markdown could not open bold at stays as it is.
func boldMentions(tx locales.Messages, text string, members []agentproto.RoomMember) string {
	marks := append(agentproto.RoomMentions(text, members), everyoneMarks(tx, text)...)
	if len(marks) == 0 {
		return text
	}
	slices.SortFunc(marks, func(a, b agentproto.RoomMention) int { return a.Start - b.Start })
	var b strings.Builder
	at := 0
	for _, m := range marks {
		if m.Start < at {
			continue
		}
		b.WriteString(text[at:m.Start])
		name := text[m.Start:m.End]
		if opensBold(text, m.Start) && !inCode(text[:m.Start]) {
			name = "**" + name + "**"
		}
		b.WriteString(name)
		at = m.End
	}
	return b.String() + text[at:]
}

// callsNobody takes the @ off the names in text, as in words that are quoted.
func callsNobody(tx locales.Messages, text string, members []agentproto.RoomMember) string {
	for {
		marks := append(agentproto.RoomMentions(text, members), everyoneMarks(tx, text)...)
		if len(marks) == 0 {
			return text
		}
		at := marks[0].Start
		text = text[:at] + text[at+1:]
	}
}

// opensBold reports whether ** at text[at] could open bold before an @.
func opensBold(text string, at int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:at])
	return at == 0 || unicode.IsSpace(r) || r != '*' && unicode.IsPunct(r)
}

// inCode reports whether before ends inside a code span or block.
func inCode(before string) bool {
	if strings.Count(before, "```")%2 == 1 {
		return true
	}
	line := before[strings.LastIndexByte(before, '\n')+1:]
	return strings.Count(line, "`")%2 == 1
}

// startsBlock reports Markdown whose first line is no plain paragraph, so
// nothing can stand before it on that line.
func startsBlock(text string) bool {
	t := strings.TrimSpace(text)
	for _, mark := range []string{"#", "- ", "* ", "+ ", ">", "|", "```", "~~~"} {
		if strings.HasPrefix(t, mark) {
			return true
		}
	}
	num := strings.TrimLeft(t, "0123456789")
	return num != t && (strings.HasPrefix(num, ". ") || strings.HasPrefix(num, ") "))
}

// keepLines keeps the lines of text apart where Markdown would run them
// together: every one the person broke, and else those that end in a wide
// character. Nobody breaks such text to fit a width, and the space in place of
// the break would show as a hole.
func keepLines(text string, all bool) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	lines := strings.Split(text, "\n")
	fence := false
	for i, line := range lines[:len(lines)-1] {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		next := strings.TrimSpace(lines[i+1])
		quote := strings.HasPrefix(t, ">") && strings.HasPrefix(next, ">")
		if fence || t == "" || next == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "|") || startsBlock(next) && !quote {
			continue
		}
		if last, _ := utf8.DecodeLastRuneInString(t); all || runeWidth(last) == 1 {
			lines[i] = strings.TrimRight(line, " \t\r") + "  "
		}
	}
	return strings.Join(lines, "\n")
}

// closeUp takes out the space after name in a line, which only a name in Latin
// letters needs beside Chinese.
func closeUp(line, name string) string {
	if last, _ := utf8.DecodeLastRuneInString(name); runeWidth(last) < 1 {
		return line
	}
	return strings.Replace(line, name+" ", name, 1)
}

// isWide reports text with a table or a block of code, which needs the whole
// width of the chat.
func isWide(text string) bool {
	return strings.Contains(text, "```") || strings.Contains(text, "\n|") || strings.HasPrefix(strings.TrimSpace(text), "|")
}

// everyoneWords are the names of the whole hive after an @, in any language.
func everyoneWords(tx locales.Messages) []string {
	return []string{tx.RoomCardEveryone(), "everyone", "所有人"}
}

// everyoneMarks are the places where text names the whole hive with an @.
func everyoneMarks(tx locales.Messages, text string) []agentproto.RoomMention {
	var out []agentproto.RoomMention
	for at := 0; at < len(text); at++ {
		if text[at] != '@' || !agentproto.MentionStarts(text, at) {
			continue
		}
		for _, word := range everyoneWords(tx) {
			end := at + 1 + len(word)
			if end > len(text) || !strings.EqualFold(text[at+1:end], word) {
				continue
			}
			if next, _ := utf8.DecodeRuneInString(text[end:]); end < len(text) && next < utf8.RuneSelf && (unicode.IsLetter(next) || unicode.IsDigit(next)) {
				continue
			}
			out = append(out, agentproto.RoomMention{Start: at, End: end})
			at = end - 1
			break
		}
	}
	return out
}

// namesEveryone reports whether text names the whole hive with an @.
func namesEveryone(tx locales.Messages, text string) bool { return len(everyoneMarks(tx, text)) > 0 }
