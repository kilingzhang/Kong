package botinterests

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// What Bots do about an interest of their own accord. The list carries it to
// every computer of the user, so that no two Bots work on the same thing and
// each knows what was tried and how it was taken
// (docs/specs/bot-initiative.md, section 4.2).

const (
	// maxWork is how many pieces of work an interest remembers.
	maxWork = 6
	// claimKept is how long a piece of work keeps an interest from other Bots
	// without a sign of life, after the time its next step was to begin. A
	// computer that is gone for good keeps nothing.
	claimKept = 3 * 24 * time.Hour
	// tryAgain is how long an interest is left alone after a piece of work that
	// the user did not say anything good about.
	tryAgain = 7 * 24 * time.Hour
	// leftToRest is how many results in a row may stay unopened before the
	// interest rests.
	leftToRest = 2
)

func mergeWork(a, b []agentproto.InterestWork) []agentproto.InterestWork {
	var out []agentproto.InterestWork
	for _, w := range slices.Concat(a, b) {
		i := slices.IndexFunc(out, func(x agentproto.InterestWork) bool { return x.ID == w.ID })
		switch {
		case i < 0:
			out = append(out, w)
		case newerWork(w, out[i]):
			out[i] = w
		}
	}
	slices.SortFunc(out, func(a, b agentproto.InterestWork) int {
		return cmp.Or(cmp.Compare(a.MadeMs, b.MadeMs), strings.Compare(a.ID, b.ID))
	})
	return out[max(0, len(out)-maxWork):]
}

func newerWork(a, b agentproto.InterestWork) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return cmp.Or(cmp.Compare(a.ChangedMs, b.ChangedMs), bytes.Compare(x, y)) > 0
}

// PutWork puts a piece of work into the interest it is for and returns the
// interest as it is then. That one may have become part of another since, so it
// is looked for by the work first. ok is false when there is none.
func PutWork(l List, interestID string, w agentproto.InterestWork) (it agentproto.Interest, ok bool) {
	i := slices.IndexFunc(l, func(x agentproto.Interest) bool {
		return lives(x) && slices.ContainsFunc(x.Work, func(have agentproto.InterestWork) bool { return have.ID == w.ID })
	})
	if i < 0 {
		i = slices.IndexFunc(l, func(x agentproto.Interest) bool { return x.ID == interestID && lives(x) })
	}
	if i < 0 {
		return agentproto.Interest{}, false
	}
	it = l[i].Clone()
	for _, have := range it.Work {
		if have.ID == w.ID {
			w.ChangedMs = max(w.ChangedMs, have.ChangedMs+1)
		}
	}
	it.Work = mergeWork(it.Work, []agentproto.InterestWork{w})
	return it, true
}

// Taken is the piece of work that keeps an interest from every other Bot: of
// those that go on, the one that began first. Two computers that took the same
// interest at the same moment agree on it once they hear of each other.
func Taken(it agentproto.Interest, now time.Time) (agentproto.InterestWork, bool) {
	for _, w := range it.Work { // oldest first
		if agentproto.OwnWorkGoesOn(w.State) && now.Sub(time.UnixMilli(max(w.ChangedMs, w.UntilMs))) < claimKept {
			return w, true
		}
	}
	return agentproto.InterestWork{}, false
}

// ToTakeFurther is the interests a Bot may begin new work for, the one the
// user wrote about last first: nobody works on them, and what was tried before
// was either welcome or is some time ago.
func ToTakeFurther(l List, botID string, now time.Time) List {
	var out List
	for _, it := range l {
		if it.State != agentproto.InterestActive || !it.Shown(botID) {
			continue
		}
		if _, taken := Taken(it, now); taken {
			continue
		}
		if len(it.Work) > 0 && !again(it, it.Work[len(it.Work)-1], now) {
			continue
		}
		out = append(out, it)
	}
	slices.SortFunc(out, agentproto.CompareInterests)
	return out
}

// again reports whether an interest may be taken further after its last piece
// of work: once the user wrote about it since, at once when they welcomed
// that, and after a while when they said nothing about it.
func again(it agentproto.Interest, last agentproto.InterestWork, now time.Time) bool {
	if it.LastMs() > last.EndMs {
		return true
	}
	switch last.How {
	case agentproto.BotTakenUseful, agentproto.BotTakenAnswered, agentproto.BotTakenActed:
		return true
	case agentproto.BotTakenUnneeded:
		return false
	}
	return now.Sub(time.UnixMilli(last.EndMs)) >= tryAgain
}

// RestAfter rests an interest when the user did not need what came of the work
// on it, or left two results in a row unopened. It wakes as any other does,
// when they write about it again. One the user put on the list themselves
// stays as they set it.
func RestAfter(it agentproto.Interest, now time.Time) (agentproto.Interest, bool) {
	if it.State != agentproto.InterestActive || it.ByUser || len(it.Work) == 0 {
		return it, false
	}
	last := it.Work[len(it.Work)-1]
	if it.LastMs() > last.EndMs {
		return it, false // they wrote about it since
	}
	left := 0
	for _, w := range slices.Backward(it.Work) {
		if w.How != agentproto.BotTakenLeft && w.How != agentproto.BotTakenPutAway {
			break
		}
		left++
	}
	if last.How != agentproto.BotTakenUnneeded && left < leftToRest {
		return it, false
	}
	it = it.Clone()
	it.State, it.EndMs = agentproto.InterestResting, now.UnixMilli()
	touch(&it, now)
	return it, true
}

// Mark tells apart lists a Bot was asked about: it changes when there is
// something new to choose from, or when the user took a result in some way.
func Mark(l List) string {
	h := fnv.New64a()
	for _, it := range l {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00", it.ID, it.Subject, it.About, it.LastMs())
		for _, w := range it.Work {
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00", w.ID, w.State, w.How)
		}
	}
	return fmt.Sprintf("%d-%x", len(l), h.Sum64())
}
