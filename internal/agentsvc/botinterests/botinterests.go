// Package botinterests is how Kong learns what the user cares about: what of
// their messages is kept, what a model is asked about them once a night, and
// the rules that hold whatever it answers (docs/specs/bot-initiative.md,
// section 3). This package only decides; internal/agentsvc keeps and asks.
package botinterests

import (
	"bytes"
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botmemory"
	"kong/internal/agentsvc/botrt"
)

const (
	// maxQuotes is how many quotes an interest keeps, and quotesADay how many
	// of one day are added, so that they show it over time.
	maxQuotes     = 5
	quotesADay    = 2
	maxQuoteRunes = 140
	maxDays       = 30

	// daysToCount is on how many days they have to write about something
	// before it counts as an interest. One mention is none.
	daysToCount = 2

	// What nobody wrote about for that long is forgotten, rests, or goes.
	noticedKept = 14 * 24 * time.Hour
	activeKept  = 14 * 24 * time.Hour
	restingKept = 90 * 24 * time.Hour
	goneKept    = 60 * 24 * time.Hour

	maxActive  = 40
	maxNoticed = 60
)

// Word is a message the user wrote, with the computer it was written on.
type Word struct {
	agentproto.UserWord
	Device string
}

func (w Word) at() time.Time { return time.UnixMilli(w.AtMs) }

const (
	keptHead = 700 // runes of a long message that are kept, from its start and its end
	keptTail = 500
)

var (
	codeBlock = regexp.MustCompile("(?s)```.*?(```|$)")
	mailShape = regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	urlQuery  = regexp.MustCompile(`(https?://[^\s?#]+)[?#]\S*`)
	callShape = regexp.MustCompile(`\+?\d(?:[ -]?\d){10,}`) // a phone number, longer than a date
)

// Keep is what Kong keeps of a message for the nightly step, "" when there is
// nothing to learn from it: without code, without lines that look as if they
// hold a secret, without addresses and numbers, and of a long one its start and
// its end, where people write around what they paste.
func Keep(text string) string {
	text = codeBlock.ReplaceAllString(text, " ")
	var lines []string
	for line := range strings.Lines(text) {
		line = mailShape.ReplaceAllString(strings.Join(strings.Fields(line), " "), "(address)")
		line = urlQuery.ReplaceAllString(line, "$1")
		if line == "" || botmemory.IsSecret(line) {
			continue
		}
		line = callShape.ReplaceAllString(line, "(number)")
		lines = append(lines, line)
	}
	text = strings.Join(lines, "\n")
	if !botmemory.SaysSomething(text) {
		return ""
	}
	if r := []rune(text); len(r) > keptHead+keptTail {
		text = string(r[:keptHead]) + " … " + string(r[len(r)-keptTail:])
	}
	return text
}

// Batches splits messages, oldest first, into parts a model reads at once.
func Batches(words []Word, tokens int) [][]Word {
	words = slices.Clone(words)
	slices.SortStableFunc(words, func(a, b Word) int { return cmp.Compare(a.AtMs, b.AtMs) })
	var out [][]Word
	used := 0
	for _, w := range words {
		n := botrt.Tokens(clip(w.Text, maxReadRunes)) + wordHeadTokens
		if len(out) == 0 || used+n > tokens {
			out, used = append(out, nil), 0
		}
		out[len(out)-1] = append(out[len(out)-1], w)
		used += n
	}
	return out
}

// clip shortens text to its start and its end.
func clip(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	head := limit * 2 / 3
	return string(r[:head]) + " … " + string(r[len(r)-(limit-head):])
}

// List is every interest of the user as one computer keeps it.
type List []agentproto.Interest

// subjectKey is a subject without what does not tell two apart.
func subjectKey(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return strings.ContainsRune(" \t\n.,:;!?\"'()，。：；！？“”‘’（）、-", r)
	}), "")
}

// touch marks an interest as changed now, later than it was before.
func touch(it *agentproto.Interest, now time.Time) {
	it.ChangedMs = max(now.UnixMilli(), it.ChangedMs+1)
}

// see adds what the user wrote to an interest, and reports whether it says
// something new.
func see(it *agentproto.Interest, said []Said, words []Word, zone *time.Location) bool {
	fresh := false
	for _, q := range said {
		w := words[q.Message]
		day := agentproto.InterestDay(w.at().In(zone))
		if !slices.Contains(it.Days, day) {
			it.Days = append(it.Days, day)
			fresh = true
		}
		quote := agentproto.InterestQuote{Text: quoteOf(w.Text, q.Quote), AtMs: w.AtMs, Device: w.Device, SessionID: w.SessionID, BotID: w.BotID}
		sameDay := 0
		known := slices.ContainsFunc(it.Quotes, func(x agentproto.InterestQuote) bool {
			if agentproto.InterestDay(time.UnixMilli(x.AtMs).In(zone)) == day {
				sameDay++
			}
			return x.Text == quote.Text || x.AtMs == quote.AtMs && x.SessionID == quote.SessionID
		})
		if quote.Text != "" && !known && sameDay < quotesADay {
			it.Quotes = append(it.Quotes, quote)
			fresh = true
		}
	}
	it.Quotes, it.Days = trimQuotes(it.Quotes), trimDays(it.Days)
	return fresh
}

// quoteOf is the part of a message the model pointed at, or its start when the
// message does not say that.
func quoteOf(text, quote string) string {
	text, quote = strings.Join(strings.Fields(text), " "), strings.Join(strings.Fields(quote), " ")
	quote = strings.Trim(quote, "\"“”")
	if quote == "" || !strings.Contains(text, quote) {
		quote = text
	}
	return agentproto.TruncateRunes(quote, maxQuoteRunes)
}

func trimQuotes(qs []agentproto.InterestQuote) []agentproto.InterestQuote {
	slices.SortFunc(qs, func(a, b agentproto.InterestQuote) int {
		return cmp.Or(cmp.Compare(a.AtMs, b.AtMs), strings.Compare(a.Text, b.Text), strings.Compare(a.SessionID, b.SessionID))
	})
	qs = slices.Compact(qs)
	return qs[max(0, len(qs)-maxQuotes):]
}

func trimDays(days []string) []string {
	slices.Sort(days)
	days = slices.Compact(days)
	return days[max(0, len(days)-maxDays):]
}

// Apply does what a model said about messages, as far as the rules allow, and
// returns the interests that changed or are new. l is the list Prompt showed.
func Apply(l List, changes []Change, words []Word, now time.Time, newID func() string) List {
	work := make(List, len(l))
	for i, it := range l {
		work[i] = it.Clone()
	}
	touched := map[string]bool{}
	change := func(i int) {
		touch(&work[i], now)
		touched[work[i].ID] = true
	}
	for _, c := range changes {
		switch c.Op {
		case opAdd:
			if len(c.Said) == 0 || c.Subject == "" {
				continue
			}
			botID, said := "", c.Said
			if c.Personal {
				if botID, said = botOf(c.Said, words); botID == "" {
					continue // said to no Bot, so nobody has to know it
				}
			}
			key := subjectKey(c.Subject)
			i := slices.IndexFunc(work, func(it agentproto.Interest) bool {
				return it.State != agentproto.InterestGone && it.BotID == botID && subjectKey(it.Subject) == key
			})
			if i < 0 {
				work = append(work, agentproto.Interest{
					ID: newID(), Subject: c.Subject, About: c.About, Kind: c.Kind,
					State: agentproto.InterestNoticed, BotID: botID, MadeMs: now.UnixMilli(),
				})
				i = len(work) - 1
			}
			if work[i].State != agentproto.InterestRemoved && see(&work[i], said, words, now.Location()) {
				wake(&work[i], lastOf(said, words))
				change(i)
			}
		case opSeen:
			it := &work[c.Number]
			said := c.Said
			if it.BotID != "" {
				said = slices.DeleteFunc(slices.Clone(said), func(q Said) bool { return words[q.Message].BotID != it.BotID })
			}
			if it.State == agentproto.InterestRemoved || it.State == agentproto.InterestGone || len(said) == 0 {
				continue
			}
			fresh := see(it, said, words, now.Location())
			if !c.Personal && reword(it, c) {
				fresh = true
			}
			if fresh {
				wake(it, lastOf(said, words))
				change(c.Number)
			}
		case opRest:
			it := &work[c.Number]
			at := lastOf(c.Said, words)
			if it.State != agentproto.InterestActive || at == 0 || at <= it.UserMs || at < it.LastMs() {
				continue // they said something about it since
			}
			see(it, c.Said, words, now.Location())
			it.State, it.ByUser, it.EndMs = agentproto.InterestResting, false, at
			change(c.Number)
		case opSame:
			a, b := c.Number, c.Into
			if work[a].UserMs != 0 {
				a, b = b, a // what the user touched stays
			}
			from, into := &work[a], &work[b]
			if a == b || from.UserMs != 0 || from.BotID != into.BotID || !lives(*from) || !lives(*into) {
				continue
			}
			into.Quotes = trimQuotes(append(into.Quotes, from.Quotes...))
			into.Days = trimDays(append(into.Days, from.Days...))
			into.Work = mergeWork(into.Work, from.Work)
			into.MadeMs = min(into.MadeMs, from.MadeMs)
			if from.State == agentproto.InterestActive || len(into.Days) >= daysToCount {
				wake(into, from.LastMs())
			}
			from.State, from.Quotes, from.Days, from.Work = agentproto.InterestGone, nil, nil, nil
			reword(into, c)
			change(a)
			change(b)
		}
	}
	return slices.DeleteFunc(work, func(it agentproto.Interest) bool { return !touched[it.ID] })
}

// reword gives an interest the words of a change, unless its words are the
// user's, and reports whether that changed it.
func reword(it *agentproto.Interest, c Change) (changed bool) {
	if it.Worded {
		return false
	}
	for _, f := range []struct {
		is  *string
		new string
	}{{&it.Subject, c.Subject}, {&it.About, c.About}, {&it.Kind, c.Kind}} {
		if f.new != "" && f.new != *f.is {
			*f.is, changed = f.new, true
		}
	}
	return changed
}

func lives(it agentproto.Interest) bool {
	return it.State != agentproto.InterestGone && it.State != agentproto.InterestRemoved
}

// wake makes an interest active when enough speaks for it: they wrote about it
// on several days, and after it came to rest. One the user put to rest sleeps.
func wake(it *agentproto.Interest, saidMs int64) {
	switch {
	case it.State == agentproto.InterestNoticed && len(it.Days) >= daysToCount,
		it.State == agentproto.InterestResting && !it.ByUser && saidMs > it.EndMs:
		it.State, it.EndMs = agentproto.InterestActive, 0
	}
}

func lastOf(said []Said, words []Word) int64 {
	at := int64(0)
	for _, q := range said {
		at = max(at, words[q.Message].AtMs)
	}
	return at
}

// botOf is the Bot that messages about something personal were written to,
// with the messages to it.
func botOf(said []Said, words []Word) (botID string, to []Said) {
	for _, q := range said {
		if id := words[q.Message].BotID; id != "" && (botID == "" || botID == id) {
			botID, to = id, append(to, q)
		}
	}
	return botID, to
}

// Age rests and forgets what nobody wrote about for long, and returns the
// interests that changed and the IDs of those to delete.
func Age(l List, now time.Time) (changed List, drop []string) {
	quiet := func(ms int64, d time.Duration) bool { return now.Sub(time.UnixMilli(ms)) >= d }
	set := func(it agentproto.Interest, state string) {
		it = it.Clone()
		it.State, it.EndMs = state, now.UnixMilli()
		if state == agentproto.InterestGone {
			it.Quotes, it.Days, it.Work, it.EndMs = nil, nil, nil, 0
		}
		touch(&it, now)
		changed = append(changed, it)
	}
	l = slices.Clone(l)
	slices.SortFunc(l, agentproto.CompareInterests)
	active, noticed := 0, 0
	for _, it := range l {
		switch it.State {
		case agentproto.InterestActive:
			if active++; !it.ByUser && (active > maxActive || quiet(it.LastMs(), activeKept)) {
				set(it, agentproto.InterestResting)
			}
		case agentproto.InterestNoticed:
			if noticed++; noticed > maxNoticed || quiet(it.LastMs(), noticedKept) {
				set(it, agentproto.InterestGone)
			}
		case agentproto.InterestResting:
			if !it.ByUser && quiet(max(it.EndMs, it.LastMs()), restingKept) {
				set(it, agentproto.InterestGone)
			}
		case agentproto.InterestGone:
			if quiet(it.ChangedMs, goneKept) {
				drop = append(drop, it.ID)
			}
		}
	}
	return changed, drop
}

// Merge puts two copies of an interest together, from two of the user's
// computers. The later one counts, except that what the user chose last wins
// over what Kong learned meanwhile. The order of the two does not matter.
func Merge(a, b agentproto.Interest) agentproto.Interest {
	if cmp.Or(cmp.Compare(a.ChangedMs, b.ChangedMs), cmp.Compare(a.UserMs, b.UserMs), bytes.Compare(encoded(a), encoded(b))) < 0 {
		a, b = b, a
	}
	out := a.Clone()
	if b.UserMs > a.UserMs {
		out.Subject, out.About, out.Kind, out.State = b.Subject, b.About, b.Kind, b.State
		out.ByUser, out.Worded, out.UserMs, out.EndMs = b.ByUser, b.Worded, b.UserMs, b.EndMs
	}
	if lives(out) {
		out.Quotes = trimQuotes(append(out.Quotes, b.Quotes...))
		out.Days = trimDays(append(out.Days, b.Days...))
		out.Work = mergeWork(out.Work, b.Work)
	} else {
		out.Quotes, out.Days, out.Work = nil, nil, nil
	}
	out.MadeMs = min(a.MadeMs, b.MadeMs)
	return out
}

func encoded(it agentproto.Interest) []byte {
	raw, _ := json.Marshal(it)
	return raw
}

// Same reports whether two copies say the same.
func Same(a, b agentproto.Interest) bool { return bytes.Equal(encoded(a), encoded(b)) }

// Lines is the active interests as a Bot reads them, one a line, within a
// budget: first what each is, and then more about those that come first.
func Lines(l List, botID string, tokens int) string {
	var active List
	for _, it := range l {
		if it.State == agentproto.InterestActive && it.Shown(botID) {
			active = append(active, it)
		}
	}
	slices.SortFunc(active, agentproto.CompareInterests)
	var lines []string
	used := 0
	for _, it := range active {
		line := "- " + it.Subject
		n := botrt.Tokens(line) + 1
		if used+n > tokens {
			break
		}
		used += n
		lines = append(lines, line)
	}
	for i := range lines {
		about := active[i].About
		if about == "" {
			continue
		}
		more := ": " + about
		if n := botrt.Tokens(more); used+n <= tokens {
			used += n
			lines[i] += more
		}
	}
	return strings.Join(lines, "\n")
}
