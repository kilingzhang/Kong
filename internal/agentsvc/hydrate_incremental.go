//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"slices"
	"strings"
)

func isSettledTurnStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "interrupted", "failed":
		return true
	default:
		return false
	}
}

func turnHasActiveItems(t agentproto.HydrateTurn) bool {
	for _, it := range t.Items {
		if strings.EqualFold(strings.TrimSpace(it.Status), "running") {
			return true
		}
		if it.Kind == "subagent" {
			if agentproto.IsSubagentActiveStatus(it.Status) {
				return true
			}
			for _, sub := range it.Subagents {
				if agentproto.IsSubagentActiveStatus(sub.Status) {
					return true
				}
			}
		}
	}
	return false
}

func turnOverlayVersion(t agentproto.HydrateTurn) int64 {
	var maxVer int64
	for _, it := range t.Items {
		for _, ov := range it.ExtensionOverlays {
			if ov == nil || strings.EqualFold(strings.TrimSpace(ov.Status), "translating") {
				continue
			}
			v := ov.UpdatedAtMs
			if v <= 0 {
				v = 1
			}
			if v > maxVer {
				maxVer = v
			}
		}
	}
	return maxVer
}

// TrimHydrateResultForKnownTurns removes an unchanged settled turn prefix that
// the client already holds in memory or disk cache, turning a full
// re-hydration into a turn-level incremental delta. If any rollback/revert or
// mismatch is detected, res is left untouched so the client receives the full
// authoritative window.
func TrimHydrateResultForKnownTurns(res *agentproto.HydrateResult, known []agentproto.KnownTurnFingerprint) {
	if res == nil || len(res.Turns) == 0 || len(known) == 0 {
		return
	}
	// The client may hold less than this page does. What is older loads as it
	// is asked for, so the reply begins where the client's turns do.
	if at := slices.IndexFunc(res.Turns, func(t agentproto.HydrateTurn) bool {
		return t.TurnID != "" && t.TurnID == strings.TrimSpace(known[0].TurnID)
	}); at > 0 {
		dropTurnsBefore(res, at)
	}
	firstID := strings.TrimSpace(res.Turns[0].TurnID)
	if firstID == "" {
		return
	}
	startIdx := -1
	for i := range known {
		if strings.TrimSpace(known[i].TurnID) == firstID {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return
	}

	matched := 0
	for i := 0; i < len(res.Turns) && startIdx+i < len(known); i++ {
		st := res.Turns[i]
		kt := known[startIdx+i]
		if strings.TrimSpace(st.TurnID) == "" || st.TurnID != kt.TurnID {
			break
		}
		if !isSettledTurnStatus(st.Status) || turnHasActiveItems(st) {
			break
		}
		if !strings.EqualFold(strings.TrimSpace(st.Status), strings.TrimSpace(kt.Status)) {
			break
		}
		if kt.ItemCount <= 0 {
			break
		}
		if st.WholeCount() != kt.ItemCount {
			break
		}
		if kt.OverlayVersion != nil && turnOverlayVersion(st) != *kt.OverlayVersion {
			break
		}
		matched++
	}
	if matched == 0 {
		return
	}

	// If the server has fewer turns than the client cached past the matched
	// prefix (for example after rollback/revert), send the full authoritative
	// turns so the client discards the rolled-back suffix cleanly.
	if matched == len(res.Turns) && startIdx+matched < len(known) {
		return
	}

	// The client holds a different turn right after the matched prefix: a turn the
	// server rolled back and replaced. A delta would be spliced in after the wrong
	// turn, so send the full authoritative window here as well.
	if matched < len(res.Turns) && startIdx+matched < len(known) &&
		strings.TrimSpace(known[startIdx+matched].TurnID) != strings.TrimSpace(res.Turns[matched].TurnID) {
		return
	}

	lastMatchedID := res.Turns[matched-1].TurnID
	res.IncrementalPrefixTurns = matched
	res.PreviousTurnID = lastMatchedID
	if matched == len(res.Turns) {
		res.Turns = nil
	} else {
		res.Turns = append([]agentproto.HydrateTurn(nil), res.Turns[matched:]...)
	}
}
