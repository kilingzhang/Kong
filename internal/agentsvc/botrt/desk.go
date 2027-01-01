package botrt

import (
	"strings"
	"time"
	"unicode/utf8"
)

// What a talker's conversation begins with, in tokens, and when it ends
// (docs/specs/bot-runtime.md, sections 4.1 and 4.2).
const (
	BudgetCharacter = 2400 // character, voice, and a line for each ability
	BudgetTools     = 4000 // descriptions of its tools
	BudgetFiles     = 3000 // USER.md, IDENTITY.md, and the bot's own rules
	BudgetMemory    = 2000 // MEMORY.md and the memories that fit
	BudgetInterests = 600  // what the user cares about, a line each
	BudgetDesk      = 1500 // what is under way and what waits
	BudgetTalk      = 2500 // the summary of the last conversation and its last messages
	BudgetStart     = BudgetCharacter + BudgetTools + BudgetFiles + BudgetMemory + BudgetInterests + BudgetDesk + BudgetTalk

	// RenewAtTokens ends a conversation once a turn is over, and QuietFor ends
	// one that rested.
	RenewAtTokens = 40_000
	QuietFor      = 30 * time.Minute
	// CompactAtTokens is where the engine shortens a conversation itself. Kong
	// renews it earlier, so this is a safety net.
	CompactAtTokens = 60_000

	// LastMessages is how many messages of the last conversation the next one
	// begins with, word for word, and SummaryRunes how long its summary may be.
	LastMessages = 20
	SummaryRunes = 1500

	// GlanceRunes is how long an answer to a talker's tool may be. A longer
	// one becomes a file.
	GlanceRunes = 4000
)

// Tokens estimates how many tokens a text takes: four characters of Latin
// text make one, and every other character counts as one. It errs on the
// high side, so a budget kept here is kept at the model.
func Tokens(text string) int {
	ascii, other := 0, 0
	for _, r := range text {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+3)/4 + other
}

// Cut keeps at most limit tokens of text: its start, or with keepEnd its end,
// where the newest lines of notes are. It cuts at a line where it can.
func Cut(text string, limit int, keepEnd bool) (string, bool) {
	if Tokens(text) <= limit {
		return text, false
	}
	if limit <= 0 {
		return "", true
	}
	lines := strings.Split(text, "\n")
	var kept []string
	used := 0
	take := func(line string) bool {
		t := Tokens(line) + 1
		if used+t > limit {
			return false
		}
		used += t
		kept = append(kept, line)
		return true
	}
	if keepEnd {
		for i := len(lines) - 1; i >= 0 && take(lines[i]); i-- {
		}
		for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
			kept[i], kept[j] = kept[j], kept[i]
		}
	} else {
		for _, line := range lines {
			if !take(line) {
				break
			}
		}
	}
	if len(kept) == 0 { // one line longer than the limit
		r := []rune(text)
		n := min(len(r), limit)
		if keepEnd {
			return string(r[len(r)-n:]), true
		}
		return string(r[:n]), true
	}
	return strings.Join(kept, "\n"), true
}

// Part is one part of what a conversation is told: a title on its first
// line, and what belongs to it. A part has no blank line, since parts are
// told apart by them.
type Part struct {
	Title string
	Body  string
	// KeepEnd cuts the start of a part that is too long, not its end.
	KeepEnd bool
	// Whole leaves the part out when it does not fit, instead of cutting it.
	Whole bool
}

// Text is the part as it is told.
func (p Part) Text() string {
	body := strings.TrimSpace(collapseBlank(p.Body))
	if body == "" {
		return strings.TrimSpace(p.Title)
	}
	if strings.TrimSpace(p.Title) == "" {
		return body
	}
	return strings.TrimSpace(p.Title) + "\n" + body
}

func collapseBlank(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// Group is the parts that share one budget.
type Group struct {
	Name   string
	Budget int
	Parts  []Part
}

// cutNote says that a part was cut, in the part itself.
const cutNote = "(Cut here: this is longer than a conversation begins with. A helper can read all of it.)"

// Fit returns the parts of the groups as they are told, every group within
// its budget. Earlier parts of a group come first; one that does not fit any
// more is cut, and what has no room at all is named in one line.
func Fit(groups []Group) []string {
	var out []string
	for _, g := range groups {
		left := g.Budget
		var dropped []string
		for _, p := range g.Parts {
			text := p.Text()
			if text == "" {
				continue
			}
			need := Tokens(text)
			if need <= left {
				out = append(out, text)
				left -= need
				continue
			}
			room := left - Tokens(p.Title) - Tokens(cutNote) - 2
			if p.Whole || room < 40 {
				dropped = append(dropped, strings.TrimSpace(strings.TrimPrefix(p.Title, "## ")))
				continue
			}
			body, _ := Cut(strings.TrimSpace(collapseBlank(p.Body)), room, p.KeepEnd)
			if p.KeepEnd {
				text = strings.TrimSpace(p.Title) + "\n" + cutNote + "\n" + body
			} else {
				text = strings.TrimSpace(p.Title) + "\n" + body + "\n" + cutNote
			}
			out = append(out, text)
			left -= Tokens(text)
		}
		if len(dropped) > 0 {
			out = append(out, "Left out for room, and readable by a helper: "+strings.Join(dropped, "; "))
		}
	}
	return out
}

// TokensOf adds up the tokens of parts.
func TokensOf(parts []string) int {
	n := 0
	for _, p := range parts {
		n += Tokens(p) + 1
	}
	return n
}
