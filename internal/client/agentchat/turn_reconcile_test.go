package agentchat

import (
	"fmt"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

func TestReconcileTurnCompletedItemsMergesOptimisticAndInsertsMissingInOrder(t *testing.T) {
	sv := &SessionCore{
		Items: []*RenderItem{
			{ID: "opt-1", Kind: "user", Text: "fix bug", Optimistic: true, SentAtMs: 1000},
			{ID: "ans-1", TurnID: "t1", Kind: "assistant", Text: "short", Status: "running"},
		},
		PendingItemApprovals: map[string]PendingItemApproval{
			"cmd-1": {Outcome: "accepted", Attribution: "user"},
		},
	}

	seq := 0
	ev := agentproto.SessionEvent{
		TurnID: "t1",
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "u-1", Kind: "user", Text: "fix bug", Status: "completed"},
			{ID: "cmd-1", Kind: "command", Command: "go test ./...", Status: "running"},
			{ID: "ans-1", Kind: "assistant", Text: "done with detailed summary", Status: "completed"},
		},
	}
	ReconcileTurnCompletedItems(sv, ev, ReconcileTurnOpts{
		NextOptimisticID: func() string {
			seq++
			return fmt.Sprintf("evt-%d", seq)
		},
	})

	if len(sv.Items) != 3 {
		t.Fatalf("len(Items) = %d, want 3", len(sv.Items))
	}
	if sv.Items[0].ID != "u-1" || sv.Items[0].Optimistic || sv.Items[0].TurnID != "t1" {
		t.Fatalf("optimistic user not reconciled: %+v", sv.Items[0])
	}
	cmd := sv.Items[1]
	if cmd.ID != "cmd-1" || !cmd.Background || cmd.Completed {
		t.Fatalf("expected running command before assistant to be marked background, got %+v", cmd)
	}
	if cmd.ApprovalOutcome != "accepted" || cmd.HandlerAttribution != "user" {
		t.Fatalf("pending approval not attached to cmd-1: %+v", cmd)
	}
	if len(sv.PendingItemApprovals) != 0 {
		t.Fatalf("expected pending approvals consumed, got %+v", sv.PendingItemApprovals)
	}
	if sv.Items[2].ID != "ans-1" || sv.Items[2].Text != "done with detailed summary" || !sv.Items[2].Completed {
		t.Fatalf("assistant item not merged: %+v", sv.Items[2])
	}
}

func TestSettleOvertakenThoughtsAndBackgroundTools(t *testing.T) {
	now := time.UnixMilli(5000)
	sv := &SessionCore{
		ActiveTurnID: "t1",
		Items: []*RenderItem{
			{ID: "th-1", TurnID: "t1", Kind: "thought", Status: "running", StartedAtMs: 1000},
			{ID: "cmd-1", TurnID: "t1", Kind: "command", Status: "running", StartedAtMs: 2500},
			{ID: "ans-1", TurnID: "t1", Kind: "assistant", Status: "completed", Completed: true, StartedAtMs: 3200},
		},
	}

	RecomputeBackgroundRunningTools(sv)
	if !sv.Items[1].Background || !ItemBackgroundRunning(sv.Items[1]) {
		t.Fatalf("expected cmd-1 to be marked background after later assistant step: %+v", sv.Items[1])
	}

	settled := SettleOvertakenThoughts(sv, now)
	if len(settled) != 1 || settled[0].ItemID != "th-1" || settled[0].DurationMs != 1500 {
		t.Fatalf("unexpected settled thoughts: %+v", settled)
	}
	if !sv.Items[0].Completed || sv.Items[0].Status != "completed" {
		t.Fatalf("thought item not settled: %+v", sv.Items[0])
	}

	// Non-preserving idle session settles leftover background command too.
	changed := FinalizeStaleTurnItemsWithBg(sv, "idle", false)
	if !changed || !sv.Items[1].Completed || sv.Items[1].Background || sv.ActiveTurnID != "" {
		t.Fatalf("expected stale background command finalized, got changed=%v item=%+v activeTurn=%q", changed, sv.Items[1], sv.ActiveTurnID)
	}
}

func TestMarkBackgroundRunningToolsScopesCommandsAndTracksChanges(t *testing.T) {
	sv := &SessionCore{}
	newCommand := func(id, turn string) *RenderItem {
		it := &RenderItem{ID: id, TurnID: turn, Kind: "command", Status: "running"}
		sv.Items = append(sv.Items, it)
		sv.IndexRenderItem(it)
		return it
	}
	current := newCommand("cmd", "current")
	// Item IDs can repeat across turns. The index must retain both commands.
	other := newCommand("cmd", "other")
	unscoped := newCommand("unscoped", "")
	unscoped.Status = ""
	sv.UpdatePendingBackgroundCommand(unscoped)
	moved := newCommand("moved", "")
	moved.TurnID = "other"
	sv.IndexRenderItem(moved)
	settled := newCommand("settled", "current")
	MergeCompletedTurnItem(sv, agentproto.SessionEvent{TurnID: "current"}, agentproto.TurnItem{Kind: "command", Status: "completed"}, settled)
	if !MarkBackgroundRunningTools(sv, "current") || !current.Background || !unscoped.Background ||
		other.Background || moved.Background || settled.Background {
		t.Fatal("promotion must affect only matching/unscoped running commands")
	}
	if MarkBackgroundRunningTools(sv, "current") {
		t.Fatal("after promotion this turn has no work, even with commands in other turns")
	}
	if !MarkBackgroundRunningTools(sv, "") || !other.Background || !moved.Background {
		t.Fatal("a step with no turn ID should promote the remaining commands")
	}
	removed := newCommand("removed", "current")
	sv.UnindexRenderItemID(removed.TurnID, removed.ID)
	sv.Items = sv.Items[:len(sv.Items)-1]
	if MarkBackgroundRunningTools(sv, "") || removed.Background {
		t.Fatal("a removed command must no longer be a promotion candidate")
	}
}

func TestRecomputeBackgroundRunningToolsRebuildsAfterHydrate(t *testing.T) {
	prev := &RenderItem{ID: "previous", TurnID: "turn", Kind: "command", Status: "running"}
	sv := &SessionCore{Items: []*RenderItem{prev}}
	sv.IndexRenderItem(prev)
	before := &RenderItem{ID: "before", TurnID: "turn", Kind: "command", Status: "running"}
	after := &RenderItem{ID: "after", TurnID: "turn", Kind: "command", Status: "running"}
	sv.Items = []*RenderItem{before, {Kind: "thought", TurnID: "turn"}, after}
	RecomputeBackgroundRunningTools(sv)
	if !before.Background || after.Background || prev.Background {
		t.Fatal("hydrate should only promote commands before a later step in their turn")
	}
	if !MarkBackgroundRunningTools(sv, "turn") || !after.Background || prev.Background {
		t.Fatal("the next step should promote the hydrated tail, not old pointers")
	}
	if MarkBackgroundRunningTools(sv, "turn") {
		t.Fatal("all candidates have been promoted")
	}
}

func BenchmarkMarkBackgroundRunningTools(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		for _, withCommand := range []bool{false, true} {
			b.Run(fmt.Sprintf("%d/command=%t", count, withCommand), func(b *testing.B) {
				sv := &SessionCore{}
				for range count {
					sv.Items = append(sv.Items, &RenderItem{TurnID: "old", Kind: "assistant", Completed: true})
				}
				cmd := &RenderItem{ID: "cmd", TurnID: "current", Kind: "command", Status: "running"}
				if withCommand {
					sv.Items = append(sv.Items, cmd)
					sv.IndexRenderItem(cmd)
				}
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					// One new command followed by model deltas that must not re-mark it.
					if withCommand && i%32 == 0 {
						cmd.Background = false
						sv.IndexRenderItem(cmd)
					}
					MarkBackgroundRunningTools(sv, "current")
					i++
				}
			})
		}
	}
}

func TestTextPreferencePreservesComposerCitationsAndFullText(t *testing.T) {
	full := "line1\nline2\nline3\nline4"
	trunc := "line1\n…"
	if ShouldPreferIncomingText(full, trunc) {
		t.Fatal("truncated incoming text must not overwrite longer full text")
	}
	if !ShouldPreferIncomingText(trunc, full) {
		t.Fatal("full incoming text should replace shorter truncated text")
	}

	composerForm := "reply with [quote]"
	wireForm := composerForm + "\n<" + citation.ProviderTag + ">expanded</" + citation.ProviderTag + ">"
	if PreferIncomingUserText(composerForm, wireForm) {
		t.Fatal("provider wire citation form must not overwrite clean composer form")
	}
	if !PreferIncomingUserText(wireForm, composerForm) {
		t.Fatal("clean composer form should replace provider wire citation form")
	}
}
