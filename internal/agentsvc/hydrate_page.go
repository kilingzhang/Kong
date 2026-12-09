//go:build !ios && !android

package agentsvc

import (
	"encoding/json"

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
// and not the whole session. Turns are never cut: a turn larger than this
// goes alone, whole.
const pageBytes = 2 << 20

// HydrateTurnsPage is the most turns opening a session sends.
func HydrateTurnsPage() int { return hydrateTurnsPage }

// pageStart is where the page that ends with the last of turns begins: whole
// turns from the newest backwards until maxTurns turns or pageBytes bytes.
// The newest turn is always on the page, however large.
func pageStart(turns []agentproto.HydrateTurn, maxTurns int) int {
	start, size := len(turns), 0
	for start > 0 && len(turns)-start < maxTurns {
		raw, err := json.Marshal(turns[start-1])
		if err != nil {
			raw = nil
		}
		if start < len(turns) && size+len(raw) > pageBytes {
			break
		}
		size += len(raw)
		start--
	}
	return start
}

// PageStart is pageStart for a provider that pages its own history.
func PageStart(turns []agentproto.HydrateTurn, maxTurns int) int { return pageStart(turns, maxTurns) }

// pageHydrateResult keeps the latest page of a session's turns, whole, and
// marks where the earlier ones continue. The turn diff keeps the cap the
// live stream gives it.
func pageHydrateResult(res *agentproto.HydrateResult) {
	if len(res.TurnDiff) > maxTurnDiffBytes {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, maxTurnDiffBytes)
	}
	cut := pageStart(res.Turns, hydrateTurnsPage)
	if cut == 0 {
		return
	}
	res.PreviousTurnID = res.Turns[cut-1].TurnID
	res.Turns = res.Turns[cut:]
	res.Truncated = true
	hasEarlier := true
	res.HasEarlierTurns = &hasEarlier
}

// PageHydrateResult keeps the latest page of a session's turns.
func PageHydrateResult(res *agentproto.HydrateResult) { pageHydrateResult(res) }
