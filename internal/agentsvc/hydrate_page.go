//go:build !ios && !android

package agentsvc

import "kong/internal/agentproto"

// hydrateTurnsPage is how many turns opening a session sends. Older turns
// load in pages as the person scrolls up. Nothing is cut to fit a size:
// replies to another device are compressed, and a large one arrives slowly
// rather than not at all.
const hydrateTurnsPage = 50

// HydrateTurnsPage is the number of turns opening a session sends.
func HydrateTurnsPage() int { return hydrateTurnsPage }

// pageHydrateResult keeps the latest page of a session's turns, whole, and
// marks where the earlier ones continue. The turn diff keeps the cap the
// live stream gives it.
func pageHydrateResult(res *agentproto.HydrateResult) {
	if len(res.TurnDiff) > maxTurnDiffBytes {
		res.TurnDiff = truncateHeadTailUTF8Bytes(res.TurnDiff, maxTurnDiffBytes)
	}
	n := len(res.Turns)
	if n <= hydrateTurnsPage {
		return
	}
	cut := n - hydrateTurnsPage
	res.PreviousTurnID = res.Turns[cut-1].TurnID
	res.Turns = res.Turns[cut:]
	res.Truncated = true
	hasEarlier := true
	res.HasEarlierTurns = &hasEarlier
}

// PageHydrateResult keeps the latest page of a session's turns.
func PageHydrateResult(res *agentproto.HydrateResult) { pageHydrateResult(res) }
