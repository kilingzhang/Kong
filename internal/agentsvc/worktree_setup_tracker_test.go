//go:build !ios && !android

package agentsvc

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorktreeSetupTrackerStagesCancelRetention(t *testing.T) {
	var snapshots []WorktreeSetupSnapshot
	tracker := NewWorktreeSetupTracker(func(sessionID string, snap *WorktreeSetupSnapshot) {
		if snap != nil {
			snapshots = append(snapshots, *snap)
		}
	})
	tracker.retentionDuration = 40 * time.Millisecond

	var canceled atomic.Bool
	cancelFn := func() { canceled.Store(true) }

	tracker.Begin(WorktreeSetupBeginInput{
		SessionID: "sess-1",
		Branch:    "kong/wt-abcd1234",
		BaseRef:   "main",
		Stages:    WorktreeSetupStageOrder,
		Cancel:    cancelFn,
	})

	snap := tracker.Get("sess-1")
	if snap == nil || snap.Phase != WorktreeSetupPhaseRunning || len(snap.Stages) != 5 {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}
	if snap.Sequence != 0 {
		t.Fatalf("expected initial sequence 0, got %d", snap.Sequence)
	}

	tracker.SetStageStatus("sess-1", WorktreeSetupStageFetch, WorktreeSetupStatusSkipped, "")
	tracker.SetStageStatus("sess-1", WorktreeSetupStageCheckout, WorktreeSetupStatusRunning, "")
	pct := 55
	tracker.PatchStage("sess-1", WorktreeSetupStageCheckout, WorktreeSetupStagePatch{Percent: &pct})
	tracker.SetStageStatus("sess-1", WorktreeSetupStageCheckout, WorktreeSetupStatusDone, "")

	// Append 6 tail lines — must cap at last 4.
	for i := 1; i <= 6; i++ {
		tracker.AppendTail("sess-1", WorktreeSetupStageSetupScript, "line-"+string(rune('0'+i)))
	}
	snap = tracker.Get("sess-1")
	var setupStage *WorktreeSetupStage
	for i := range snap.Stages {
		if snap.Stages[i].ID == WorktreeSetupStageSetupScript {
			setupStage = &snap.Stages[i]
		}
	}
	if setupStage == nil || len(setupStage.Tail) != 4 || setupStage.Tail[0] != "line-3" || setupStage.Tail[3] != "line-6" {
		t.Fatalf("expected last 4 tail lines [line-3..line-6], got %+v", setupStage)
	}

	// MarkUncancellable prevents late Cancel().
	tracker.MarkUncancellable("sess-1")
	if tracker.Cancel("sess-1") {
		t.Fatalf("Cancel should return false after MarkUncancellable")
	}
	if canceled.Load() {
		t.Fatalf("cancelFn must not fire after MarkUncancellable")
	}

	// Finish transitions running stages and retains snapshot until retention expires.
	tracker.SetStageStatus("sess-1", WorktreeSetupStageAgent, WorktreeSetupStatusRunning, "")
	doneSnap := tracker.Finish("sess-1", WorktreeSetupPhaseDone, "")
	if doneSnap == nil || doneSnap.Phase != WorktreeSetupPhaseDone {
		t.Fatalf("Finish returned %+v", doneSnap)
	}
	if tracker.Get("sess-1") == nil {
		t.Fatalf("snapshot should remain readable during retention window")
	}
	time.Sleep(80 * time.Millisecond)
	if tracker.Get("sess-1") != nil {
		t.Fatalf("snapshot should be purged after retention window")
	}

	// Cancel works when cancellable.
	var canceled2 atomic.Bool
	tracker.Begin(WorktreeSetupBeginInput{
		SessionID: "sess-2",
		Branch:    "kong/wt-99999999",
		BaseRef:   "main",
		Stages:    WorktreeSetupStageOrder,
		Cancel:    func() { canceled2.Store(true) },
	})
	if !tracker.Cancel("sess-2") || !canceled2.Load() {
		t.Fatalf("expected Cancel on running cancellable setup to succeed")
	}
	_ = context.Background()
}
