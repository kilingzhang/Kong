//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

func genHydrateWindow(t *rapid.T, allowRunning bool) []agentproto.HydrateTurn {
	n := rapid.IntRange(1, 6).Draw(t, "turns")
	statuses := []string{"completed", "interrupted", "failed"}
	if allowRunning {
		statuses = append(statuses, "running", "inProgress")
	}
	turns := make([]agentproto.HydrateTurn, n)
	for i := range turns {
		items := make([]agentproto.TurnItem, rapid.IntRange(1, 3).Draw(t, "items"))
		for j := range items {
			items[j] = agentproto.TurnItem{ID: fmt.Sprintf("it-%d-%d", i, j), Kind: "assistant", Status: "completed"}
		}
		turns[i] = agentproto.HydrateTurn{TurnID: fmt.Sprintf("turn-%d", i), Status: rapid.SampledFrom(statuses).Draw(t, "status"), Items: items}
		if rapid.Bool().Draw(t, "truncated") {
			turns[i].ItemsTruncated = true
			turns[i].OmittedItems = rapid.IntRange(1, 4).Draw(t, "omitted")
		}
	}
	return turns
}

// fingerprintOf is what a client that holds turn exactly as served reports back.
func fingerprintOf(turn agentproto.HydrateTurn) agentproto.KnownTurnFingerprint {
	return agentproto.KnownTurnFingerprint{TurnID: turn.TurnID, Status: turn.Status, ItemCount: len(turn.Items), OmittedItems: turn.OmittedItems}
}

// fingerprintDescribes is the test's own reading of "the client already has
// this settled turn": same turn, same status, and either the same trimmed view
// or the complete turn of which the server now shows a trimmed view.
func fingerprintDescribes(kt agentproto.KnownTurnFingerprint, st agentproto.HydrateTurn) bool {
	if kt.TurnID != st.TurnID || !strings.EqualFold(kt.Status, st.Status) {
		return false
	}
	switch strings.ToLower(st.Status) {
	case "completed", "interrupted", "failed":
	default:
		return false
	}
	sameView := kt.ItemCount == len(st.Items) && kt.OmittedItems == st.OmittedItems
	fullCopy := st.ItemsTruncated && kt.OmittedItems == 0 && kt.ItemCount == len(st.Items)+st.OmittedItems
	return sameView || fullCopy
}

// TestProp_UnchangedSettledWindowHydratesToNothing covers the 14dee74b hydration
// fix: a client that reports the server's own window back, turn for turn,
// receives an empty delta, including when turns were served trimmed.
func TestProp_UnchangedSettledWindowHydratesToNothing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		window := genHydrateWindow(t, false)
		known := make([]agentproto.KnownTurnFingerprint, len(window))
		for i, turn := range window {
			known[i] = fingerprintOf(turn)
			// A client that kept the complete turn reports every item.
			if turn.ItemsTruncated && rapid.Bool().Draw(t, "clientHasFullTurn") {
				known[i].ItemCount += turn.OmittedItems
				known[i].OmittedItems = 0
			}
		}
		// The client may hold older turns the server window no longer includes.
		older := rapid.IntRange(0, 2).Draw(t, "olderKnown")
		for i := 0; i < older; i++ {
			known = append([]agentproto.KnownTurnFingerprint{{TurnID: fmt.Sprintf("older-%d", i), Status: "completed", ItemCount: 1}}, known...)
		}
		res := agentproto.HydrateResult{Turns: append([]agentproto.HydrateTurn(nil), window...)}
		TrimHydrateResultForKnownTurns(&res, known)
		if len(res.Turns) != 0 || res.IncrementalPrefixTurns != len(window) || res.PreviousTurnID != window[len(window)-1].TurnID {
			t.Fatalf("unchanged window of %d turns re-sent %d turns (prefix %d, previous %q)", len(window), len(res.Turns), res.IncrementalPrefixTurns, res.PreviousTurnID)
		}
	})
}

// TestProp_KnownTurnTrimNeverHidesAChange: whatever the client claims to hold,
// the trimmed result is the server window minus a prefix, every withheld turn is
// one the client's fingerprint truly describes, and a client holding turns the
// server no longer has gets the whole window back.
func TestProp_KnownTurnTrimNeverHidesAChange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		window := genHydrateWindow(t, true)
		// The client's view: the server's fingerprints, cut short, then perturbed.
		known := make([]agentproto.KnownTurnFingerprint, 0, len(window)+2)
		for _, turn := range window[:rapid.IntRange(0, len(window)).Draw(t, "knownTurns")] {
			known = append(known, fingerprintOf(turn))
		}
		if len(known) > 0 && rapid.Bool().Draw(t, "staleTurn") {
			kt := &known[rapid.IntRange(0, len(known)-1).Draw(t, "staleIndex")]
			switch rapid.SampledFrom([]string{"status", "count", "omitted", "id"}).Draw(t, "staleField") {
			case "status":
				kt.Status = "running"
			case "count":
				kt.ItemCount++
			case "omitted":
				kt.OmittedItems += 7
			case "id":
				kt.TurnID = "rolled-back-" + kt.TurnID
			}
		}
		extraKnown := rapid.IntRange(0, 2).Draw(t, "extraKnown")
		for i := 0; i < extraKnown; i++ {
			known = append(known, agentproto.KnownTurnFingerprint{TurnID: fmt.Sprintf("rolled-back-%d", i), Status: "completed", ItemCount: 1})
		}

		res := agentproto.HydrateResult{Turns: append([]agentproto.HydrateTurn(nil), window...)}
		TrimHydrateResultForKnownTurns(&res, known)

		m := res.IncrementalPrefixTurns
		if m < 0 || m > len(window) || !reflect.DeepEqual(append([]agentproto.HydrateTurn(nil), res.Turns...), append([]agentproto.HydrateTurn(nil), window[m:]...)) {
			t.Fatalf("result is not the server window minus a prefix: prefix %d, %d turns left of %d", m, len(res.Turns), len(window))
		}
		if m == 0 {
			if res.PreviousTurnID != "" {
				t.Fatalf("previous turn %q set without a trimmed prefix", res.PreviousTurnID)
			}
			return
		}
		if res.PreviousTurnID != window[m-1].TurnID {
			t.Fatalf("previous turn = %q, want %q", res.PreviousTurnID, window[m-1].TurnID)
		}
		start := -1
		for i := range known {
			if known[i].TurnID == window[0].TurnID {
				start = i
				break
			}
		}
		if start < 0 || start+m > len(known) {
			t.Fatalf("withheld %d turns from a client that does not hold them (known %+v)", m, known)
		}
		for i := 0; i < m; i++ {
			if !fingerprintDescribes(known[start+i], window[i]) {
				t.Fatalf("withheld turn %+v although the client reported %+v", window[i], known[start+i])
			}
		}
		// The client must end up with the server's turn order: whatever it holds right
		// after the withheld prefix has to be the turn the delta continues with.
		if start+m < len(known) {
			if m == len(window) {
				t.Fatalf("client holds turns the server no longer has, yet received an empty delta")
			}
			if known[start+m].TurnID != window[m].TurnID {
				t.Fatalf("client holds %q after the withheld prefix but the delta continues with %q", known[start+m].TurnID, window[m].TurnID)
			}
		}
	})
}

// TestProp_KnownTurnTrimAfterRollbackAndNewTurn is the shrunk counterexample of
// the property above: the client still holds a rolled-back turn where the
// server now has a new one. The reply used to be a delta that continued after
// "turn-0", which the client could not splice in behind its stale turn.
func TestProp_KnownTurnTrimAfterRollbackAndNewTurn(t *testing.T) {
	item := []agentproto.TurnItem{{ID: "it", Kind: "assistant", Status: "completed"}}
	window := []agentproto.HydrateTurn{
		{TurnID: "turn-0", Status: "completed", Items: item},
		{TurnID: "turn-1", Status: "completed", Items: item},
	}
	known := []agentproto.KnownTurnFingerprint{
		{TurnID: "turn-0", Status: "completed", ItemCount: 1},
		{TurnID: "rolled-back", Status: "completed", ItemCount: 1},
	}
	res := agentproto.HydrateResult{Turns: append([]agentproto.HydrateTurn(nil), window...)}
	TrimHydrateResultForKnownTurns(&res, known)
	if res.IncrementalPrefixTurns != 0 || res.PreviousTurnID != "" || !reflect.DeepEqual(res.Turns, window) {
		t.Fatalf("diverged client got a delta (prefix %d, previous %q, %d turns), want the full window", res.IncrementalPrefixTurns, res.PreviousTurnID, len(res.Turns))
	}
}
