//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"slices"

	"kong/internal/agentproto"
)

// hydrateTurnsPage is how many turns opening a session sends at most. Older
// turns load in pages as the person scrolls up.
const hydrateTurnsPage = 50

// pageBytes is how large a page of turns grows before it ends, counted in
// the turns' JSON before compression. Compressed, it is a few hundred
// kilobytes: a page every road carries in seconds, so opening a session
// does not depend on one long transfer surviving. A hop that gives up on a
// slow reply, or a link that drops mid-transfer, then costs one small page
// and not the whole session. A turn larger than this goes alone, as its
// prompt and newest steps, and its earlier steps load in pages of this size.
const pageBytes = 2 << 20

// minPageSteps and maxPageSteps bound a page of one turn's steps, however
// large or small they are.
const (
	minPageSteps = 20
	maxPageSteps = 500
)

// inlineResultBytes is the longest tool result that travels with its step. A
// longer command output loads when the step is opened.
const inlineResultBytes = 4 << 10

// DeferLargeOutputs leaves the long outputs of finished commands to be loaded
// when their step is opened. They make up most of a session's history, and
// stay folded until then. The turns given are left as they are, since they
// may be cached.
func DeferLargeOutputs(turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	out := turns
	for i := range turns {
		var items []agentproto.TurnItem
		for j, it := range turns[i].Items {
			// What the person ran themselves is shown without opening it.
			mine := it.Source == "user_shell" || it.Source == "userShell"
			if it.Kind != "command" || mine || it.Status == "running" || len(it.Output) <= inlineResultBytes {
				continue
			}
			if items == nil {
				items = slices.Clone(turns[i].Items)
			}
			items[j].Output, items[j].HasDetail, items[j].DetailTruncated = "", true, true
		}
		if items == nil {
			continue
		}
		if &out[0] == &turns[0] {
			out = slices.Clone(turns)
		}
		out[i].Items = items
	}
	return out
}

// HydrateTurnsPage is the most turns opening a session sends.
func HydrateTurnsPage() int { return hydrateTurnsPage }

// HydratePageBytes is the size a page of turns ends at.
func HydratePageBytes() int { return pageBytes }

// TurnWireBytes is what a turn counts towards a page.
func TurnWireBytes(t agentproto.HydrateTurn) int {
	raw, err := json.Marshal(t)
	if err != nil {
		return 0
	}
	return len(raw)
}

// pageStart is where the page that ends with the last of turns begins: whole
// turns from the newest backwards until maxTurns turns or pageBytes bytes.
// The newest turn is always on the page, however large.
func pageStart(turns []agentproto.HydrateTurn, maxTurns int) int {
	start, size := len(turns), 0
	for start > 0 && len(turns)-start < maxTurns {
		n := TurnWireBytes(turns[start-1])
		if start < len(turns) && size+n > pageBytes {
			break
		}
		size += n
		start--
	}
	return start
}

// PageStart is pageStart for a provider that pages its own history.
func PageStart(turns []agentproto.HydrateTurn, maxTurns int) int { return pageStart(turns, maxTurns) }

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

// FitTurns returns a page's turns as they travel: long outputs left for
// later, and any turn too large for a page cut to its prompt and newest
// steps. The turns given are left as they are, since they may be cached.
func FitTurns(turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	turns = DeferLargeOutputs(turns)
	out := turns
	for i := range turns {
		t := turns[i]
		lead := promptSteps(t.Items)
		if len(t.Items)-lead <= maxPageSteps && TurnWireBytes(t) <= pageBytes {
			continue
		}
		steps := t.Items[lead:]
		start := stepsStart(steps, pageBytes)
		if start == 0 {
			continue
		}
		if &out[0] == &turns[0] {
			out = slices.Clone(turns)
		}
		out[i].Items = slices.Concat(t.Items[:lead], steps[start:])
		out[i].EarlierStepsBefore = steps[start].ID
	}
	return out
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
	t.EarlierStepsBefore = ""
	if start > 0 {
		t.EarlierStepsBefore = steps[start].ID
	}
	t.Items = steps[start:]
	return t, true
}

// pageHydrateResult keeps the latest page of a session's turns and marks
// where the earlier ones continue. The turn diff keeps the cap the live
// stream gives it.
func pageHydrateResult(res *agentproto.HydrateResult) {
	if len(res.TurnDiff) > maxTurnDiffBytes {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, maxTurnDiffBytes)
	}
	res.Turns = DeferLargeOutputs(res.Turns)
	cut := pageStart(res.Turns, hydrateTurnsPage)
	if cut == 0 {
		res.Turns = FitTurns(res.Turns)
		return
	}
	res.PreviousTurnID = res.Turns[cut-1].TurnID
	res.Turns = FitTurns(res.Turns[cut:])
	res.Truncated = true
	hasEarlier := true
	res.HasEarlierTurns = &hasEarlier
}

// PageHydrateResult keeps the latest page of a session's turns.
func PageHydrateResult(res *agentproto.HydrateResult) { pageHydrateResult(res) }
