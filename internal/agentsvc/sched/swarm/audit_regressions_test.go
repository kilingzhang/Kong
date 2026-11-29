//go:build !ios && !android

package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"testing"
	"unicode/utf8"

	"kong/internal/agentsvc"
)

func TestAuditRegression1_EndCollaborationNeverResurrectsDisabledOrchestrator(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name    string
		disable func(s *agentproto.Session)
	}{
		{
			name: "nil_orchestrator_without_before_turn_start",
			disable: func(s *agentproto.Session) {
				s.Schedulers.Orchestrator = nil
			},
		},
		{
			name: "enabled_false_without_before_turn_start",
			disable: func(s *agentproto.Session) {
				s.Schedulers.Orchestrator.Enabled = false
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := newMockSchedulerHost(t.TempDir())
			mod := New(host)
			coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
			_, _ = host.UpdateSession(coord.ID, func(s *agentproto.Session) {
				s.Schedulers.Orchestrator = &agentproto.OrchestratorState{
					Enabled:      true,
					Phase:        "execute",
					PlannerSlot:  agentproto.ProfileSlotPlanner,
					ExecutorSlot: agentproto.ProfileSlotExecutor,
					ActivePlan:   "original plan",
				}
			})

			if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "No resurrection test"}); err != nil {
				t.Fatalf("StartCollaboration: %v", err)
			}

			// User disables Orchestrator mid-swarm and immediately calls EndCollaboration (no BeforeTurnStart in between).
			_, _ = host.UpdateSession(coord.ID, tc.disable)
			if err := mod.EndCollaboration(ctx, coord.ID); err != nil {
				t.Fatalf("EndCollaboration: %v", err)
			}

			after, _, _ := host.FindSession(coord.ID)
			if after.Schedulers.Swarm != nil {
				t.Fatalf("expected Swarm binding cleared, got %+v", after.Schedulers.Swarm)
			}
			if after.Schedulers.Orchestrator != nil && after.Schedulers.Orchestrator.Enabled {
				t.Fatalf("EndCollaboration resurrected user-disabled Orchestrator: %+v", after.Schedulers.Orchestrator)
			}
		})
	}
}

func TestAuditRegression2_PeerDoneBroadcastDoesNotReopenFinishedWorker(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	swarmID, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Peer done broadcast test"})
	if err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	r1, err := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "w1", Archetype: ArchetypeResearch, Brief: "task 1"})
	if err != nil {
		t.Fatalf("add w1: %v", err)
	}
	r2, err := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "w2", Archetype: ArchetypeResearch, Brief: "task 2"})
	if err != nil {
		t.Fatalf("add w2: %v", err)
	}
	w1ID := r1.Added[0].SessionID
	w2ID := r2.Added[0].SessionID

	// Both workers read their initial briefs.
	w1Sess, _, _ := host.FindSession(w1ID)
	_ = mod.BeforeTurnStart(ctx, &w1Sess, &agentsvc.TurnPlan{})
	w2Sess, _, _ := host.FindSession(w2ID)
	_ = mod.BeforeTurnStart(ctx, &w2Sess, &agentsvc.TurnPlan{})

	// w1 finishes first, then w2 broadcasts "@all [done]".
	if _, err := mod.HandlePostMessage(ctx, w1ID, PostMessageArgs{Text: "@coordinator [done] w1 finished"}); err != nil {
		t.Fatalf("w1 done: %v", err)
	}
	if _, err := mod.HandlePostMessage(ctx, w2ID, PostMessageArgs{Text: "@all [done] w2 finished"}); err != nil {
		t.Fatalf("w2 done broadcast: %v", err)
	}

	snap, err := mod.DeriveSnapshot(swarmID)
	if err != nil {
		t.Fatalf("DeriveSnapshot: %v", err)
	}
	for _, ms := range snap.Members {
		if (ms.Name == "w1" || ms.Name == "w2") && ms.DerivedStatus != StatusDone {
			t.Fatalf("expected %s to remain %q after peer @all [done], got %q", ms.Name, StatusDone, ms.DerivedStatus)
		}
	}
	coordLive, _, _ := host.FindSession(coord.ID)
	if mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=false when all workers posted [done] including peer @all [done]")
	}

	// Non-done follow-up from coordinator MUST still reopen w1.
	if _, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@w1 please fix one follow-up"}); err != nil {
		t.Fatalf("coordinator follow-up: %v", err)
	}
	snap2, _ := mod.DeriveSnapshot(swarmID)
	for _, ms := range snap2.Members {
		if ms.Name == "w1" && ms.DerivedStatus == StatusDone {
			t.Fatal("expected non-done assignment to reopen w1 from done")
		}
	}
	if !mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=true after coordinator reopened w1 with non-done work")
	}
}

func TestAuditRegression3_MetadataOnlyDeltaCapsHugeNeedsYouReason(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	swarmID, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Oversized NeedsYouReason test"})
	if err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	hugeErr := strings.Repeat("错", 16*1024) // 48 KiB multi-byte UTF-8 (> 32 KiB cap)
	_, _ = host.UpdateSession(coord.ID, func(s *agentproto.Session) {
		s.Status = "error"
		s.LastError = hugeErr
	})

	// Metadata-only delta (afterSeq == headSeq == 0, len(pending) == 0).
	delta, err := mod.ReadBoardDelta(swarmID, 0, MaxBoardDeltaBytes)
	if err != nil {
		t.Fatalf("ReadBoardDelta: %v", err)
	}
	raw, err := json.Marshal(delta)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if len(raw) > MaxBoardDeltaBytes {
		t.Fatalf("metadata-only delta exceeded 32 KiB wire cap: %d bytes > %d", len(raw), MaxBoardDeltaBytes)
	}
	if !utf8.ValidString(delta.NeedsYouReason) {
		t.Fatal("truncated NeedsYouReason is not valid UTF-8")
	}
	if !strings.HasSuffix(delta.NeedsYouReason, "...[truncated]") {
		t.Fatalf("expected truncated NeedsYouReason suffix, got len=%d", len(delta.NeedsYouReason))
	}
}

func TestAuditRegression4_OnStepObservedDeduplicatesCommandItemID(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "ItemID dedup test", Mode: ModeAdaptive}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "editor", Archetype: ArchetypeScopedEdit, Brief: "edit",
	})
	if err != nil {
		t.Fatalf("add editor: %v", err)
	}
	wID := res.Added[0].SessionID
	wSess, _, _ := host.FindSession(wID)
	initialNotifies := host.gateway.NotifyCount(wID)

	// 1. Start event (ExitCode == nil) for cmd-1.
	_ = mod.OnStepObserved(ctx, &wSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, ItemID: "cmd-1", Command: "go test ./...",
	})
	// 2. Finish event (ExitCode == 1) for cmd-1.
	_ = mod.OnStepObserved(ctx, &wSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, ItemID: "cmd-1", Command: "go test ./...", ExitCode: int32Ptr(1),
	})
	// 3. Replayed/duplicate finish event with the exact same ItemID "cmd-1" must NOT double-count!
	_ = mod.OnStepObserved(ctx, &wSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, ItemID: "cmd-1", Command: "go test ./...", ExitCode: int32Ptr(1),
	})
	if wSess.Schedulers.Orchestrator != nil {
		t.Fatalf("duplicate ItemID prematurely hot-promoted scoped_edit worker: %+v", wSess.Schedulers.Orchestrator)
	}
	if host.gateway.NotifyCount(wID) != initialNotifies {
		t.Fatal("duplicate ItemID must not trigger NotifyToolsChanged")
	}

	// 4. Distinct second failure with ItemID "cmd-2" triggers hot promotion cleanly.
	_ = mod.OnStepObserved(ctx, &wSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, ItemID: "cmd-2", Command: "go test ./...", ExitCode: int32Ptr(1),
	})
	if wSess.Schedulers.Orchestrator == nil || !wSess.Schedulers.Orchestrator.Enabled || wSess.Schedulers.Orchestrator.Phase != "plan_review" {
		t.Fatalf("expected hot promotion on 2nd distinct ItemID failure, got %+v", wSess.Schedulers.Orchestrator)
	}
	if host.gateway.NotifyCount(wID) != initialNotifies+1 {
		t.Fatalf("expected NotifyToolsChanged count %d, got %d", initialNotifies+1, host.gateway.NotifyCount(wID))
	}
}

func TestAuditRegression5_P4WakeWatermarkRollbackAndMentionsOnlyFalseRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("transient_wake_error_rolls_back_watermark_for_retry", func(t *testing.T) {
		host := newMockSchedulerHost(t.TempDir())
		mod := New(host)
		coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		swarmID, _ := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Wake rollback test"})
		res, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: "worker-1", Archetype: ArchetypeResearch, Brief: "check",
		})
		wID := res.Added[0].SessionID
		wSess, _, _ := host.FindSession(wID)
		_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})

		// Inject a missed mention directly into board.
		_, _ = mod.Board().AppendMessage(swarmID, agentproto.SwarmBoardMessage{
			Sender: "coordinator",
			Text:   "@worker-1 retry after transient wake failure",
		}, false)
		host.ClearWakes()

		// 1st attempt: transient WakeSession error must roll back p4WakeWatermark.
		host.mu.Lock()
		host.wakeErrFn = func(sessionID, prompt string) error {
			return errors.New("transient transport error")
		}
		host.mu.Unlock()

		coordLive, _, _ := host.FindSession(coord.ID)
		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		if len(host.WakesFor(wID)) != 0 {
			t.Fatalf("expected 0 successful wakes on transient error, got %d", len(host.WakesFor(wID)))
		}

		// 2nd attempt after transient error clears: retry MUST succeed!
		host.mu.Lock()
		host.wakeErrFn = nil
		host.mu.Unlock()

		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		if len(host.WakesFor(wID)) != 1 {
			t.Fatalf("expected P4 retry to wake worker-1 after rollback, got %d wakes", len(host.WakesFor(wID)))
		}

		// 3rd attempt: now watermark holds after success, so no duplicate wake.
		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		if len(host.WakesFor(wID)) != 1 {
			t.Fatalf("expected idempotent watermark after successful wake, got %d wakes", len(host.WakesFor(wID)))
		}
	})

	t.Run("mentions_only_false_waiter_recovers_on_sleep_boundary_while_sibling_runs", func(t *testing.T) {
		host := newMockSchedulerHost(t.TempDir())
		mod := New(host)
		coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		swarmID, _ := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "mentions_only=false sleep boundary"})
		rScout, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "scout", Archetype: ArchetypeResearch, Brief: "hunt work"})
		rBusy, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "add", Name: "busy", Archetype: ArchetypeScopedEdit, Brief: "running"})
		scoutID := rScout.Added[0].SessionID
		busyID := rBusy.Added[0].SessionID

		// Keep sibling busy running throughout.
		_, _ = host.UpdateSession(busyID, func(s *agentproto.Session) { s.Status = "running" })

		// Scout reads initial messages and registers swarm_wait(mentions_only=false).
		head, _ := mod.Board().HeadSeq(swarmID)
		waitRes, err := mod.HandleWait(ctx, scoutID, WaitArgs{
			Since:        head,
			MentionsOnly: boolPtr(false),
		})
		if err != nil || !waitRes.Parked {
			t.Fatalf("expected scout to park with mentions_only=false, got (%+v, %v)", waitRes, err)
		}

		// Unaddressed post arrives at the sleep boundary (bypassing doorbell as if scout was still flipping idle).
		_, _ = mod.Board().AppendMessage(swarmID, agentproto.SwarmBoardMessage{
			Sender: "coordinator",
			Text:   "new unassigned task available on board",
		}, false)
		host.ClearWakes()

		scoutLive, _, _ := host.FindSession(scoutID)
		if err := mod.OnSessionIdle(ctx, &scoutLive, agentsvc.TurnOutcome{Status: "completed"}); err != nil {
			t.Fatalf("OnSessionIdle: %v", err)
		}
		if len(host.WakesFor(scoutID)) != 1 {
			t.Fatalf("expected P4 sleep-boundary recovery to wake mentions_only=false scout while busy sibling runs, got %d wakes", len(host.WakesFor(scoutID)))
		}
	})
}

func TestAuditRegression6_ResolveAuthorPreservesMemberProfileWhenUserSelectionEmpty(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Verifier author profile preservation"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	resAuthor, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "claude-author", Archetype: ArchetypeComplexModule, Brief: "author module",
	})
	if err != nil {
		t.Fatalf("add claude-author: %v", err)
	}
	authorID := resAuthor.Added[0].SessionID
	// Blank out live UserSelection on the author session to confirm fallback preserves persisted rec.Profile (claude).
	_, _ = host.UpdateSession(authorID, func(s *agentproto.Session) {
		s.UserSelection = agentproto.ExecutionProfile{}
	})

	resVer, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "verifier-hetero", Archetype: ArchetypeVerify, Author: "claude-author", Brief: "verify claude-author",
	})
	if err != nil {
		t.Fatalf("add verifier-hetero: %v", err)
	}
	verSess, _, _ := host.FindSession(resVer.Added[0].SessionID)
	if agentproto.VendorFamily(verSess.UserSelection) == agentproto.DriverClaude {
		t.Fatalf("expected PreferHeteroAuthor to preserve claude author profile and pick non-claude verifier, got %+v", verSess.UserSelection)
	}
}
