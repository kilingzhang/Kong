package botrt

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A place is how far a reader has read a source. Kong keeps it, not the bot:
// a read begins after it, and says how much older there is
// (docs/specs/bot-runtime.md, section 6.1). A source is anything that can
// say what is newer than a mark, and there are three kinds of marks.

// Reader names who reads: a bot, or one of its routines, which has its own
// place in everything.
func Reader(botID, routineID string) string {
	if routineID != "" {
		return "bot:" + botID + "/routine:" + routineID
	}
	return "bot:" + botID
}

// Header says what an answer holds compared with the reader's place: how
// much is new, how much older there is, and when the reader last read it.
// unit names one thing of the source, such as "message".
func Header(fresh, older int, lastRead, now time.Time, unit string) string {
	units := func(n int) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", unit)
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case lastRead.IsZero() && older == 0:
		return fmt.Sprintf("You have not read this before: %s.", units(fresh))
	case lastRead.IsZero():
		return fmt.Sprintf("You have not read this before: the newest %s below; %d older, which come when you ask for them.", units(fresh), older)
	case fresh == 0:
		return fmt.Sprintf("Nothing new since you last read this, %s. %d older, which come when you ask for them.", When(lastRead, now), older)
	}
	return fmt.Sprintf("%s new; %d older, last read %s.", units(fresh), older, When(lastRead, now))
}

// When says when something was, in the words of a header.
func When(at, now time.Time) string {
	at = at.In(now.Location())
	y1, m1, d1 := now.Date()
	y2, m2, d2 := at.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		if now.Sub(at) < time.Hour {
			return Ago(now.Sub(at)) + " ago"
		}
		return "today at " + at.Format("15:04")
	case now.Sub(at) < 48*time.Hour && now.AddDate(0, 0, -1).Day() == d2:
		return "yesterday at " + at.Format("15:04")
	}
	return "on " + at.Format("2006-01-02") + " at " + at.Format("15:04")
}

// NewLines returns the lines of now that old does not have, in order: what a
// text source shows since the last look. Empty lines do not count.
func NewLines(old, now string) []string {
	had := map[string]int{}
	for _, line := range strings.Split(old, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			had[line]++
		}
	}
	var out []string
	for _, line := range strings.Split(now, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if had[line] > 0 {
			had[line]--
			continue
		}
		out = append(out, line)
	}
	return out
}

// Changed compares two looks at things that change, each a version by ID,
// and returns the IDs that are new or have another version, sorted, and
// those that are gone.
func Changed(old, now map[string]string) (changed, gone []string) {
	for id, v := range now {
		if was, ok := old[id]; !ok || was != v {
			changed = append(changed, id)
		}
	}
	for id := range old {
		if _, ok := now[id]; !ok {
			gone = append(gone, id)
		}
	}
	slices.Sort(changed)
	slices.Sort(gone)
	return changed, gone
}
