//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
)

// hydrateTurnsPage is how many turns a session's latest page holds at most.
// Older turns load in pages of their own.
const hydrateTurnsPage = 50

// pageBytes is how large a page of turns grows before it ends, counted in
// the turns' JSON before compression. Compressed, it is a few hundred
// kilobytes: a page every road carries in seconds. A hop that gives up on a
// slow reply, or a link that drops mid-transfer, then costs one small page
// and not the whole session. A turn larger than this goes alone, as its
// prompt and newest steps, and its earlier steps load in pages of this size.
const pageBytes = 2 << 20

// olderBytes is where a page of older turns ends. The app asks for the next one
// while screens of this one are still to come, so several small pages scroll as
// well as one large page, and the first is there sooner.
const olderBytes = 512 << 10

// openingBytes is where the page ends that a chat opens with. It is a few
// screens of the newest turns, some 60 KB compressed, so a chat shows within
// a moment on any road and the app loads what is older right behind it.
const openingBytes = 256 << 10

// joiningBytes is how much goes out after the turns a client holds. With more
// than that to catch up on, it gets the opening page like any other client. It
// is also how far a page goes on that shows less than a window of text.
const joiningBytes = 2 * openingBytes

// minPageSteps and maxPageSteps bound a page of one turn's steps, however
// large or small they are.
const (
	minPageSteps = 20
	maxPageSteps = 500
)

// A window shows about windowLines lines of text, of lineRunes characters
// each. A turn takes turnLines of them besides its text, and a long prompt
// folds to promptLines.
const (
	windowLines = 60
	lineRunes   = 90
	turnLines   = 5
	promptLines = 6
)

// HydrateTurnsPage is the most turns a session's latest page holds.
func HydrateTurnsPage() int { return hydrateTurnsPage }

// PageEnd finds where a page of turns ends that fills from the newest
// backwards. The zero value never ends.
type PageEnd struct {
	bytes  int // what the page holds at most
	sparse int // the same while it shows less than a window of text

	size, lines int // what it holds and shows so far
}

// FullPage ends the latest page of a chat that is read as a whole.
func FullPage() PageEnd { return PageEnd{bytes: pageBytes} }

// OlderPage ends a page of older turns.
func OlderPage() PageEnd { return PageEnd{bytes: olderBytes} }

// OpeningPage ends the page a chat opens with.
func OpeningPage() PageEnd { return PageEnd{bytes: openingBytes, sparse: joiningBytes} }

// Joining ends the same page when it joins the turns a client holds.
func (e PageEnd) Joining() PageEnd {
	e.bytes = max(e.bytes, e.sparse)
	return e
}

// Takes counts t towards the page, or reports that the page ends before it.
// The newest turn is always on the page, which cuts it to fit.
func (e *PageEnd) Takes(t agentproto.HydrateTurn) bool {
	if e.bytes == 0 {
		return true
	}
	n := turnWireBytes(t)
	if e.size == 0 {
		n = min(n, e.bytes)
	} else if size := e.size + n; size > e.bytes && (size > e.sparse || e.lines >= windowLines) {
		return false
	}
	e.size += n
	e.lines += shownLines(t)
	return true
}

// turnWireBytes is what a turn counts towards a page.
func turnWireBytes(t agentproto.HydrateTurn) int {
	raw, err := json.Marshal(t)
	if err != nil {
		return 0
	}
	return len(raw)
}

// shownLines estimates how much text a turn shows before anyone opens its
// steps: its prompts and the last thing the agent said to each.
func shownLines(t agentproto.HydrateTurn) int {
	n, answer := turnLines, 0
	for _, it := range t.Items {
		switch it.Kind {
		case "user":
			n += answer + min(textLines(it.Text), promptLines)
			answer = 0
		case "assistant":
			answer = textLines(it.Text)
		}
	}
	return n + answer
}

func textLines(text string) int {
	n := 0
	for line := range strings.Lines(text) {
		n += 1 + utf8.RuneCountInString(line)/lineRunes
	}
	return n
}

// pageStart is where the page that ends with the last of turns begins: whole
// turns from the newest backwards until maxTurns turns or the page's end.
func pageStart(turns []agentproto.HydrateTurn, maxTurns int, end PageEnd) int {
	start := len(turns)
	for start > 0 && len(turns)-start < maxTurns && end.Takes(turns[start-1]) {
		start--
	}
	return start
}

// namesPage reports whether the page of steps before it can be asked for by
// naming it. Cards Kong adds to a turn may not be there when that turn is
// read on its own.
func namesPage(it agentproto.TurnItem) bool {
	switch it.Kind {
	case "scheduler_event", "compaction", "answered_input", "notification", "subagent":
		return false
	}
	return it.ID != ""
}

// stepsStart is where the page of steps ending with the last of items begins.
// It never begins at a step the next page could not name.
func stepsStart(items []agentproto.TurnItem, budget int) int {
	start, size := len(items), 0
	for start > 0 {
		raw, err := json.Marshal(items[start-1])
		if err == nil {
			size += len(raw)
		}
		n := len(items) - start
		if (size > budget && n >= minPageSteps || n >= maxPageSteps) && namesPage(items[start]) {
			break
		}
		start--
	}
	return start
}

// promptSteps counts the prompts a turn opens with.
func promptSteps(items []agentproto.TurnItem) int {
	n := 0
	for n < len(items) && items[n].Kind == "user" {
		n++
	}
	return n
}

// fitTurns cuts every turn larger than limit to its prompt and newest steps.
// The turns given are left as they are, since they may be cached.
func fitTurns(turns []agentproto.HydrateTurn, limit int) []agentproto.HydrateTurn {
	out := turns
	for i := range turns {
		t := turns[i]
		lead := promptSteps(t.Items)
		if len(t.Items)-lead <= maxPageSteps && turnWireBytes(t) <= limit {
			continue
		}
		steps := t.Items[lead:]
		start := stepsStart(steps, limit)
		if start == 0 {
			continue
		}
		if &out[0] == &turns[0] {
			out = slices.Clone(turns)
		}
		out[i].ItemCount = t.WholeCount()
		out[i].Items = slices.Concat(t.Items[:lead], steps[start:])
		out[i].EarlierStepsBefore = steps[start].ID
	}
	return out
}

// olderPage is the page of older turns that ends with the last of turns: its
// steps closed and a turn too large for a page cut to its newest ones. more
// reports turns before it.
func olderPage(turns []agentproto.HydrateTurn, maxTurns int) (page []agentproto.HydrateTurn, more bool) {
	from := max(0, len(turns)-maxTurns)
	page = FoldTurns(turns[from:])
	start := pageStart(page, maxTurns, OlderPage())
	return fitTurns(page[start:], pageBytes), from+start > 0
}

// CutOlderPage is olderPage for a provider that pages its own history.
func CutOlderPage(turns []agentproto.HydrateTurn, maxTurns int) ([]agentproto.HydrateTurn, bool) {
	return olderPage(turns, maxTurns)
}

// pageSteps is the page of t's steps before the one named beforeItemID.
func pageSteps(t agentproto.HydrateTurn, beforeItemID string) (agentproto.HydrateTurn, bool) {
	lead := promptSteps(t.Items)
	end := slices.IndexFunc(t.Items, func(it agentproto.TurnItem) bool { return it.ID == beforeItemID })
	if end < lead {
		return agentproto.HydrateTurn{}, false
	}
	steps := t.Items[lead:end]
	start := stepsStart(steps, pageBytes)
	t.ItemCount, t.EarlierStepsBefore = t.WholeCount(), ""
	if start > 0 {
		t.EarlierStepsBefore = steps[start].ID
	}
	t.Items = steps[start:]
	return t, true
}

// pageHydrateResult keeps the latest page of a session's turns, with their
// steps closed, and marks where the earlier ones continue. The turn diff keeps
// the cap the live stream gives it.
func pageHydrateResult(res *agentproto.HydrateResult) {
	if len(res.TurnDiff) > maxTurnDiffBytes {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, maxTurnDiffBytes)
	}
	res.Turns = FoldTurns(res.Turns)
	if start := pageStart(res.Turns, hydrateTurnsPage, FullPage()); start > 0 {
		dropTurnsBefore(res, start)
	}
	res.Turns = fitTurns(res.Turns, pageBytes)
}

// openPage keeps of an opened chat's turns what shows at once: the newest,
// which the client follows with what is older. Turns that join the ones the
// client holds all stay, unless they are many.
func openPage(res *agentproto.HydrateResult, known []agentproto.KnownTurnFingerprint) {
	start := pageStart(res.Turns, hydrateTurnsPage, OpeningPage())
	// A turn the client holds goes out again because it changed. The client
	// would keep its own copy of one left out.
	changed := 0
	for i, t := range res.Turns {
		if slices.ContainsFunc(known, func(k agentproto.KnownTurnFingerprint) bool { return k.TurnID == t.TurnID }) {
			changed = i + 1
		}
	}
	joins := res.IncrementalPrefixTurns > 0 && pageStart(res.Turns, hydrateTurnsPage, OpeningPage().Joining()) == 0
	if start > changed && !joins {
		res.IncrementalPrefixTurns = 0
		dropTurnsBefore(res, start)
	}
	res.Turns = fitTurns(res.Turns, openingBytes)
}

// dropTurnsBefore leaves out the first n turns, which load as older ones.
func dropTurnsBefore(res *agentproto.HydrateResult, n int) {
	res.PreviousTurnID = res.Turns[n-1].TurnID
	res.Turns = res.Turns[n:]
	res.Truncated = true
	hasEarlier := true
	res.HasEarlierTurns = &hasEarlier
}

// PageHydrateResult keeps the latest page of a session's turns.
func PageHydrateResult(res *agentproto.HydrateResult) { pageHydrateResult(res) }
