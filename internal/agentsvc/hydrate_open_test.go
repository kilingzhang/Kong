package agentsvc

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// openTurns makes turns first..last whose reply is size bytes long.
func openTurns(first, last, size int) []agentproto.HydrateTurn {
	var turns []agentproto.HydrateTurn
	for i := first; i <= last; i++ {
		id := fmt.Sprintf("t%d", i)
		turns = append(turns, agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: []agentproto.TurnItem{
			{ID: id + "-prompt", Kind: "user", Status: "completed", Text: "Go on"},
			{ID: id + "-answer", Kind: "assistant", Status: "completed", Text: strings.Repeat("x", size)},
		}})
	}
	return turns
}

func knownOf(turns []agentproto.HydrateTurn) []agentproto.KnownTurnFingerprint {
	var known []agentproto.KnownTurnFingerprint
	for _, t := range turns {
		known = append(known, agentproto.KnownTurnFingerprint{TurnID: t.TurnID, Status: t.Status, ItemCount: t.WholeCount()})
	}
	return known
}

// open answers a client that holds known, from a page of turns.
func open(turns []agentproto.HydrateTurn, known []agentproto.KnownTurnFingerprint) agentproto.HydrateResult {
	res := agentproto.HydrateResult{Turns: slices.Clone(turns)}
	TrimHydrateResultForKnownTurns(&res, known)
	openPage(&res, known)
	return res
}

func sentTurns(res agentproto.HydrateResult) string {
	var ids []string
	for _, t := range res.Turns {
		ids = append(ids, t.TurnID)
	}
	return strings.Join(ids, " ")
}

func TestOpeningSendsTheNewestTurns(t *testing.T) {
	turns := openTurns(1, 30, 50<<10)
	res := open(turns, nil)
	if got := sentTurns(res); got != "t26 t27 t28 t29 t30" {
		t.Fatalf("opened with %q, want the five that fit %d KB", got, openingBytes>>10)
	}
	if res.PreviousTurnID != "t25" || !res.Truncated || res.HasEarlierTurns == nil || !*res.HasEarlierTurns {
		t.Fatalf("previous %q truncated %v: the older turns are not marked", res.PreviousTurnID, res.Truncated)
	}
	short := open(turns[:3], nil)
	if got := sentTurns(short); got != "t1 t2 t3" || short.Truncated {
		t.Fatalf("a short chat opened with %q truncated %v", got, short.Truncated)
	}
}

// A client that opened with the newest turns holds no more than those. What
// is older than its own must not make the server send everything again.
func TestOpeningAgainSendsWhatIsNew(t *testing.T) {
	turns := openTurns(1, 40, 10<<10)
	held := knownOf(turns[30:35]) // t31 to t35
	res := open(turns, held)
	if got := sentTurns(res); got != "t36 t37 t38 t39 t40" || res.IncrementalPrefixTurns != 5 || res.PreviousTurnID != "t35" {
		t.Fatalf("sent %q after %d known turns, previous %q", got, res.IncrementalPrefixTurns, res.PreviousTurnID)
	}
	res = open(turns, knownOf(turns[30:]))
	if len(res.Turns) != 0 || res.IncrementalPrefixTurns != 10 {
		t.Fatalf("sent %q to a client that holds it all", sentTurns(res))
	}
}

// With much to catch up on, the newest turns come first and alone. The client
// lets go of its older copy, since what is between is missing.
func TestOpeningFarBehindSendsTheNewestTurns(t *testing.T) {
	turns := openTurns(1, 40, 40<<10)
	res := open(turns, knownOf(turns[:5]))
	if got := sentTurns(res); got != "t35 t36 t37 t38 t39 t40" || res.IncrementalPrefixTurns != 0 || res.PreviousTurnID != "t34" {
		t.Fatalf("sent %q after %d known turns, previous %q", got, res.IncrementalPrefixTurns, res.PreviousTurnID)
	}
}

// The client keeps its own copy of any turn before the ones it gets. So one
// that changed is never left out while it can tell the client so.
func TestOpeningSendsAChangedTurn(t *testing.T) {
	turns := openTurns(1, 12, 60<<10)
	known := knownOf(turns)
	known[1].ItemCount = 1 // t2 got an item since
	res := open(turns, known)
	if got := sentTurns(res); !strings.HasPrefix(got, "t2 ") || !strings.HasSuffix(got, " t12") || res.IncrementalPrefixTurns != 1 {
		t.Fatalf("sent %q after %d known turns, want all from t2", got, res.IncrementalPrefixTurns)
	}
}

// A newest turn too large for the page comes as its prompt and newest steps,
// and a client that holds it in part need not get it again.
func TestOpeningALargeTurn(t *testing.T) {
	turn := agentproto.HydrateTurn{TurnID: "big", Status: "completed", Items: []agentproto.TurnItem{{ID: "prompt", Kind: "user"}}}
	for i := range 2000 {
		turn.Items = append(turn.Items, agentproto.TurnItem{ID: fmt.Sprintf("s%d", i), Kind: "command", Status: "completed", Command: strings.Repeat("c", 200)})
	}
	res := open([]agentproto.HydrateTurn{turn}, nil)
	got := res.Turns[0]
	if got.Items[0].ID != "prompt" || got.Items[len(got.Items)-1].ID != "s1999" || got.EarlierStepsBefore != got.Items[1].ID || got.ItemCount != 2001 {
		t.Fatalf("got %d of %d items before %q", len(got.Items), got.ItemCount, got.EarlierStepsBefore)
	}
	if size := turnWireBytes(got); size > openingBytes+8<<10 {
		t.Fatalf("the turn is %d bytes", size)
	}
	again := open([]agentproto.HydrateTurn{turn}, knownOf(res.Turns))
	if len(again.Turns) != 0 || again.IncrementalPrefixTurns != 1 {
		t.Fatalf("sent %q again to a client that holds its newest steps", sentTurns(again))
	}
}

// client keeps a chat's turns the way the app does: what comes replaces what
// it holds, and turns held before the first one that comes stay when the
// reply joins them.
type openClient struct{ turns []agentproto.HydrateTurn }

func (c *openClient) apply(res agentproto.HydrateResult) {
	if len(res.Turns) == 0 {
		return
	}
	sent := make(map[string]bool, len(res.Turns))
	for _, t := range res.Turns {
		sent[t.TurnID] = true
	}
	older, overlap := []agentproto.HydrateTurn{}, false
	for _, t := range c.turns {
		if sent[t.TurnID] {
			overlap = t.TurnID == res.Turns[0].TurnID
			break
		}
		older = append(older, t)
	}
	if !overlap && (len(older) == 0 || older[len(older)-1].TurnID != res.PreviousTurnID) {
		older = nil
	}
	c.turns = append(older, res.Turns...)
}

// Whatever a chat went through while a client was away, the client holds an
// unbroken end of it after opening, every turn as it is now.
func TestOpeningLeavesNoGapAndNothingStale(t *testing.T) {
	for seed := range uint64(500) {
		rng := rand.New(rand.NewPCG(seed, 7))
		next := 0
		add := func(turns []agentproto.HydrateTurn, n int) []agentproto.HydrateTurn {
			for range n {
				next++
				turns = append(turns, openTurns(next, next, rng.IntN(120<<10))...)
			}
			return turns
		}
		chat := add(nil, 1+rng.IntN(20))
		client := &openClient{}
		for step := range 6 {
			page := chat[max(0, len(chat)-hydrateTurnsPage):]
			client.apply(open(page, knownOf(client.turns)))
			if len(client.turns) == 0 || len(client.turns) > len(chat) {
				t.Fatalf("seed %d step %d: the client holds %d of %d turns", seed, step, len(client.turns), len(chat))
			}
			end := chat[len(chat)-len(client.turns):]
			for i := range end {
				if end[i].TurnID != client.turns[i].TurnID || end[i].WholeCount() != client.turns[i].WholeCount() {
					t.Fatalf("seed %d step %d: turn %d is %s with %d items, the chat has %s with %d", seed, step, i,
						client.turns[i].TurnID, client.turns[i].WholeCount(), end[i].TurnID, end[i].WholeCount())
				}
			}
			switch rng.IntN(4) {
			case 0: // the last message and more are taken back
				chat = slices.Clone(chat[:1+rng.IntN(len(chat))])
			case 1: // a turn gets another item
				chat = slices.Clone(chat)
				at := rng.IntN(len(chat))
				chat[at].Items = append(slices.Clone(chat[at].Items), agentproto.TurnItem{ID: fmt.Sprintf("late-%d", step), Kind: "notification", Status: "completed"})
			}
			chat = add(slices.Clone(chat), rng.IntN(8))
		}
	}
}

// A page whose turns show little text, however much work they hold, goes on
// until it fills a window.
func TestAnOpeningPageFillsAWindow(t *testing.T) {
	page := func(answer string) int {
		var turns []agentproto.HydrateTurn
		for i := range 20 {
			items := []agentproto.TurnItem{{ID: "q", Kind: "user", Text: "Go on"}}
			for n := range 200 {
				items = append(items, agentproto.TurnItem{ID: fmt.Sprintf("s%d", n), Kind: "command", Status: "completed", Command: strings.Repeat("x", 400)})
			}
			items = append(items, agentproto.TurnItem{ID: "a", Kind: "assistant", Text: answer})
			turns = append(turns, agentproto.HydrateTurn{TurnID: fmt.Sprintf("t%d", i), Status: "completed", Items: items})
		}
		res := agentproto.HydrateResult{Turns: turns}
		openPage(&res, nil)
		size := 0
		for _, turn := range res.Turns {
			size += turnWireBytes(turn)
		}
		if size > joiningBytes {
			t.Errorf("a page of %d bytes", size)
		}
		return len(res.Turns)
	}
	if full, sparse := page(strings.Repeat("A line of an answer.\n", 80)), page("Done."); full != 2 || sparse != 5 {
		t.Errorf("%d turns with long answers and %d with short ones, want 2 and 5", full, sparse)
	}
}
