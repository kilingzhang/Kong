//go:build !ios && !android

package swarm

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
)

func boardText() *rapid.Generator[string] {
	return rapid.StringOf(rapid.SampledFrom([]rune("ab 需要你确认\"\\\n<>&🚀")))
}

func drawBoardDelta(rt *rapid.T) agentproto.SwarmBoardDelta {
	d := agentproto.SwarmBoardDelta{
		SwarmID: "sw-1", AfterSeq: 3, LastSeq: 9,
		NeedsYouReason: boardText().Draw(rt, "needsYou"),
	}
	if rapid.Bool().Draw(rt, "hasPlan") {
		d.Plan = &agentproto.SwarmPlan{Goal: boardText().Draw(rt, "goal")}
	}
	for i := range rapid.IntRange(0, 3).Draw(rt, "members") {
		d.Members = append(d.Members, agentproto.SwarmMemberStatus{Name: boardText().Draw(rt, "member"), DerivedStatus: "working", SessionID: string(rune('a' + i))})
	}
	for i := range rapid.IntRange(0, 3).Draw(rt, "messages") {
		d.Messages = append(d.Messages, agentproto.SwarmBoardMessage{Seq: int64(4 + i), Sender: "w", Text: boardText().Draw(rt, "text")})
	}
	d.WaitingOnCoordinator = rapid.SliceOfN(boardText(), 0, 3).Draw(rt, "waiting")
	return d
}

func deltaSize(t *rapid.T, d agentproto.SwarmBoardDelta) int {
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return len(raw)
}

// TestProp_SwarmDeltaMetadataFitsBudget is the delta-cap rule behind c4bb94b4.
// trimDeltaMetadataToBudget may only shed optional metadata, in a fixed order
// (plan, members, waiting list, then the needs-you reason, shortened at a rune
// boundary); it never touches messages or sequence numbers. Whenever the
// delta can fit at all (messages alone fit the limit), the result fits, and a
// delta that already fits is returned unchanged.
func TestProp_SwarmDeltaMetadataFitsBudget(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		orig := drawBoardDelta(rt)
		floor := orig
		floor.Plan, floor.Members, floor.WaitingOnCoordinator, floor.NeedsYouReason = nil, nil, nil, ""
		limit := rapid.IntRange(deltaSize(rt, floor)-8, deltaSize(rt, orig)+8).Draw(rt, "limit")

		got := orig
		got.Messages = slices.Clone(orig.Messages)
		trimDeltaMetadataToBudget(&got, limit)

		if deltaSize(rt, orig) <= limit {
			if deltaSize(rt, got) != deltaSize(rt, orig) || got.NeedsYouReason != orig.NeedsYouReason || len(got.Members) != len(orig.Members) {
				rt.Fatalf("a delta that already fits (%d <= %d) was changed", deltaSize(rt, orig), limit)
			}
		}
		if deltaSize(rt, floor) <= limit && deltaSize(rt, got) > limit {
			rt.Fatalf("delta is %d bytes over a %d byte limit although messages alone take %d", deltaSize(rt, got), limit, deltaSize(rt, floor))
		}
		if got.SwarmID != orig.SwarmID || got.AfterSeq != orig.AfterSeq || got.LastSeq != orig.LastSeq || !reflect.DeepEqual(got.Messages, orig.Messages) {
			rt.Fatalf("trimming touched messages or sequence numbers")
		}
		if got.NeedsYouReason != orig.NeedsYouReason {
			if got.Plan != nil || got.Members != nil || got.WaitingOnCoordinator != nil {
				rt.Fatalf("needs-you reason shortened while earlier metadata was kept")
			}
			kept := strings.TrimSuffix(got.NeedsYouReason, "...[truncated]")
			if !utf8.ValidString(got.NeedsYouReason) || !strings.HasPrefix(orig.NeedsYouReason, kept) {
				rt.Fatalf("needs-you reason %q is not a rune-aligned prefix of %q", got.NeedsYouReason, orig.NeedsYouReason)
			}
		}
		if orig.Members != nil && got.Members == nil && got.Plan != nil {
			rt.Fatalf("members dropped before the plan")
		}
		if orig.WaitingOnCoordinator != nil && got.WaitingOnCoordinator == nil && (got.Plan != nil || got.Members != nil) {
			rt.Fatalf("waiting list dropped before the plan and members")
		}
	})
}
