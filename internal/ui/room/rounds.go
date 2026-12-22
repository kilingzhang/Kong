package room

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
)

// foldRounds groups the conversation by what the person asked
// (docs/specs/hive.md 7.2). A round starts with the person's message to
// everybody, or with any message of theirs once the round before came to a
// conclusion, so a later round never takes an earlier conclusion or the
// person's later word into its fold. A round that came to a conclusion shows the person's message and
// the conclusion, with the members' answers and the rest of the round folded
// under it; every round before the latest such one folds into one line. A
// round with no conclusion yet shows as it goes.
func foldRounds(rows []feedRow) []feedRow {
	var rounds [][]feedRow
	concluded := false
	for i, r := range rows {
		if i == 0 || startsRound(r) || (concluded && r.kind == rowPerson) {
			rounds = append(rounds, nil)
			concluded = false
		}
		rounds[len(rounds)-1] = append(rounds[len(rounds)-1], r)
		if r.kind == rowFinished {
			concluded = true
		}
	}
	latest := -1
	for i, rd := range rounds {
		if conclusionAt(rd) >= 0 {
			latest = i
		}
	}
	out := make([]feedRow, 0, len(rows))
	for i, rd := range rounds {
		at := conclusionAt(rd)
		if at < 0 {
			out = append(out, rd...)
			continue
		}
		shown := settleRound(rd, at, i == latest)
		if i == latest || rd[0].kind != rowPerson {
			out = append(out, shown...)
			continue
		}
		fin := shown[conclusionAt(shown)]
		out = append(out, feedRow{
			kind: rowRound, seq: rd[0].seq, atMs: rd[0].atMs, author: rd[0].author,
			text: rd[0].text, summary: firstLine(fin.text), answers: fin.answers, tasks: fin.tasks, inner: shown,
		})
	}
	return out
}

// startsRound reports the person's message to everybody.
func startsRound(r feedRow) bool {
	return r.kind == rowPerson && r.to == "" && r.task == ""
}

// conclusionAt is where a round's last conclusion is, or -1.
func conclusionAt(rd []feedRow) int {
	for i := len(rd) - 1; i >= 0; i-- {
		if rd[i].kind == rowFinished {
			return i
		}
	}
	return -1
}

// settleRound is a concluded round as it shows: the person's message, then
// the conclusion carrying the answers and the rest of the round. A round that
// worked on tasks keeps all of its work together; one that only talked hands
// the members' answers to the conclusion.
func settleRound(rd []feedRow, at int, last bool) []feedRow {
	tasks := map[string]bool{}
	added := 0
	for _, r := range rd {
		if r.task != "" {
			tasks[r.task] = true
		}
		added += r.added
	}
	worked := len(tasks) > 0 || added > 0
	fin := rd[at]
	fin.answers, fin.work, fin.last, fin.tasks = nil, nil, last, max(len(tasks), added)
	var out, after []feedRow
	for i, r := range rd {
		switch {
		case i == 0 && r.kind == rowPerson:
			out = append(out, r)
		case i == at:
		case i > at:
			// What came after the conclusion stays in sight, after it.
			after = append(after, r)
		case !worked && isAnswer(r):
			fin.answers = append(fin.answers, r)
		case !worked && r.review:
			// The conclusion says who reviewed.
		default:
			fin.work = append(fin.work, r)
		}
	}
	// A talk with nothing but notes beside its answers (who joined) keeps
	// them in sight: a fold of no task and no message says nothing.
	if !worked && !hasMessage(fin.work) {
		out, fin.work = append(out, fin.work...), nil
	}
	return append(append(out, fin), after...)
}

func hasMessage(rows []feedRow) bool {
	for _, r := range rows {
		if r.kind == rowMember || r.kind == rowPerson {
			return true
		}
	}
	return false
}

// isAnswer reports a member's message to everybody or to the person.
func isAnswer(r feedRow) bool {
	return r.kind == rowMember && r.author != agentproto.RoomAuthorKong &&
		(r.to == "" || r.to == agentproto.RoomAuthorPerson)
}

// isLong reports a text that stands alone rather than grouping with the
// messages around it.
func isLong(text string) bool {
	return utf8.RuneCountInString(text) > 300 || strings.Count(strings.TrimSpace(text), "\n") > 5
}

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
