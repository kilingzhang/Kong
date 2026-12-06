//go:build !ios && !android

package swarm

import (
	"context"
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// replayHarness is one Adaptive swarm with one scoped_edit worker, shared by
// every check. Each run restarts from the worker's pristine session and an
// empty failure tracker, which is all the promotion decision reads.
type replayHarness struct {
	mod    *Module
	worker agentproto.Session
}

func newReplayHarness(t *testing.T) *replayHarness {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)
	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "replay", Mode: ModeAdaptive}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "editor", Archetype: ArchetypeScopedEdit, Brief: "fix"})
	if err != nil {
		t.Fatalf("add editor: %v", err)
	}
	worker, _, _ := host.FindSession(res.Added[0].SessionID)
	return &replayHarness{mod: mod, worker: worker}
}

// promotionStep runs steps from a fresh start and returns the index of the
// step after which the worker was hot-promoted to the embedded Orchestrator,
// or -1 if it never was.
func (h *replayHarness) promotionStep(t *rapid.T, steps []agentsvc.StepEvent) int {
	h.mod.mu.Lock()
	delete(h.mod.failureTrack, h.worker.ID)
	h.mod.mu.Unlock()
	worker := h.worker
	worker.Schedulers = h.worker.Schedulers.Clone()
	for i, step := range steps {
		if err := h.mod.OnStepObserved(context.Background(), &worker, step); err != nil {
			t.Fatalf("OnStepObserved: %v", err)
		}
		if worker.Schedulers.Orchestrator != nil && worker.Schedulers.Orchestrator.Enabled {
			return i
		}
	}
	return -1
}

// TestProp_SwarmStepReplayCountsOnce is the dedup rule behind c4bb94b4. Hosts
// may deliver the same command item more than once (stream replay, hydration).
// Inserting duplicates of already-delivered items anywhere later in the stream
// must not change whether, or after which original item, an Adaptive
// scoped_edit worker is promoted: a replayed failure is not a new failure and
// a replayed success does not reset the count again.
func TestProp_SwarmStepReplayCountsOnce(t *testing.T) {
	commands := []string{"go test ./...", "npm test", "make build", "rg needle ."}
	h := newReplayHarness(t)
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(1, 6).Draw(rt, "items")
		var unique []agentsvc.StepEvent
		for i := range n {
			code := int32(rapid.IntRange(0, 1).Draw(rt, "exit"))
			unique = append(unique, agentsvc.StepEvent{
				Kind: agentsvc.StepKindCommand, ItemID: fmt.Sprintf("item-%d", i),
				Command: rapid.SampledFrom(commands).Draw(rt, "command"), ExitCode: &code,
			})
		}
		// Replay: after each original item, re-deliver any already-seen items.
		var replayed []agentsvc.StepEvent
		origIndex := []int{}
		for i, step := range unique {
			replayed = append(replayed, step)
			origIndex = append(origIndex, i)
			for range rapid.IntRange(0, 2).Draw(rt, "dups") {
				replayed = append(replayed, unique[rapid.IntRange(0, i).Draw(rt, "dupOf")])
				origIndex = append(origIndex, i)
			}
		}
		want := h.promotionStep(rt, unique)
		got := h.promotionStep(rt, replayed)
		if got >= 0 {
			got = origIndex[got]
		}
		if got != want {
			rt.Fatalf("promotion after original item %d with replays, %d without", got, want)
		}
	})
}

// TestProp_Regression_SwarmReplayedEarlySuccessKeepsFailureCount is the shrunk
// counterexample the replay property found: a passing test run seen before
// any failure, replayed between two failures, reset the count and blocked the
// promotion the two consecutive failures had earned.
func TestProp_Regression_SwarmReplayedEarlySuccessKeepsFailureCount(t *testing.T) {
	h := newReplayHarness(t)
	pass, fail := int32(0), int32(1)
	step := func(id string, code *int32) agentsvc.StepEvent {
		return agentsvc.StepEvent{Kind: agentsvc.StepKindCommand, ItemID: id, Command: "go test ./...", ExitCode: code}
	}
	steps := []agentsvc.StepEvent{step("item-0", &pass), step("item-1", &fail), step("item-0", &pass), step("item-2", &fail)}
	rapid.Check(t, func(rt *rapid.T) {
		if got := h.promotionStep(rt, steps); got != 3 {
			rt.Fatalf("promoted after step %d, want 3 (the second failure)", got)
		}
	})
}
