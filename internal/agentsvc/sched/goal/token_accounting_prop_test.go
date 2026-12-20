//go:build !ios && !android

package goal

import (
	"context"
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// TestProp_GoalTokensChargeEachTurnExactlyOnce is the rule behind 511378dc.
// Engines report a turn's token usage in mixed shapes: an exact delta, the
// cumulative total, or both, with totals repeated freely. The turn outcome then
// reports the final total, and settlement can be replayed (deferral to a room,
// re-evaluation). Whatever the mix, the goal is charged exactly the true usage:
//   - after every observation the charge never exceeds what was used so far,
//     and it never decreases;
//   - after settling (any number of times) tokens equal the sum of every
//     turn's final total, and time the sum of every turn's duration.
func TestProp_GoalTokensChargeEachTurnExactlyOnce(t *testing.T) {
	ctx := context.Background()
	rapid.Check(t, func(rt *rapid.T) {
		host := newMockHost()
		mod := New(host)
		sess := newRootSession("s-token-prop")
		sess.Schedulers.Goal = &agentproto.GoalState{Status: StatusActive, Objective: "Obj"}
		host.putSession(sess)
		used := func() int64 { return host.getSession(sess.ID).Schedulers.Goal.UsedTokens }

		var charged, seconds int64 // true usage of every finished turn
		turns := rapid.IntRange(1, 4).Draw(rt, "turns")
		for turn := range turns {
			turnID := fmt.Sprintf("t%d", turn)
			cur := host.getSession(sess.ID)
			if err := mod.BeforeTurnStart(ctx, &cur, &agentsvc.TurnPlan{}); err != nil {
				rt.Fatalf("BeforeTurnStart: %v", err)
			}
			var total int64 // the engine's true cumulative usage for this turn
			last := used()
			steps := rapid.IntRange(0, 8).Draw(rt, "steps")
			for range steps {
				delta := rapid.Int64Range(0, 3000).Draw(rt, "delta")
				total += delta
				step := agentsvc.StepEvent{TurnID: turnID, Kind: agentsvc.StepKindTokenUsage}
				switch rapid.IntRange(0, 2).Draw(rt, "shape") {
				case 0:
					step.TokensDelta = delta
				case 1:
					step.TotalTokens = total
				default:
					step.TokensDelta, step.TotalTokens = delta, total
				}
				cur = host.getSession(sess.ID)
				_ = mod.OnStepObserved(ctx, &cur, step)
				now := used()
				if now > charged+total {
					rt.Fatalf("turn %s: charged %d after observing %d used (%d before this turn)", turnID, now, total, charged)
				}
				if now < last {
					rt.Fatalf("turn %s: charge went down from %d to %d", turnID, last, now)
				}
				last = now
			}
			total += rapid.Int64Range(0, 3000).Draw(rt, "unreported")
			durationMs := rapid.Int64Range(0, 20_000).Draw(rt, "durationMs")
			outcome := agentsvc.TurnOutcome{TurnID: turnID, Status: "completed", TokensUsed: total, DurationMs: durationMs}
			for range rapid.IntRange(1, 3).Draw(rt, "settles") {
				cur = host.getSession(sess.ID)
				if _, err := mod.OnTurnSettled(ctx, &cur, outcome); err != nil {
					rt.Fatalf("OnTurnSettled: %v", err)
				}
			}
			charged += total
			seconds += durationMs / 1000
			if got := used(); got != charged {
				rt.Fatalf("after turn %s: UsedTokens = %d, want %d", turnID, got, charged)
			}
			if got := host.getSession(sess.ID).Schedulers.Goal.TimeUsedSeconds; got != seconds {
				rt.Fatalf("after turn %s: TimeUsedSeconds = %d, want %d", turnID, got, seconds)
			}
		}
	})
}
