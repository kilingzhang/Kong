//go:build !ios && !android

package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"testing"

	"kong/internal/agentsvc"
)

func int32Ptr(v int32) *int32 { return &v }
func boolPtr(v bool) *bool    { return &v }

func TestModuleIdentityAndDefaultSingleModelNoOp(t *testing.T) {
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	if mod.ID() != ModuleID {
		t.Fatalf("ID() = %q, want %q", mod.ID(), ModuleID)
	}
	if mod.Order() != agentsvc.OrderSwarm {
		t.Fatalf("Order() = %d, want %d", mod.Order(), agentsvc.OrderSwarm)
	}

	root := host.AddRootSession("sess-default", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	plan := &agentsvc.TurnPlan{}
	if err := mod.BeforeTurnStart(context.Background(), &root, plan); err != nil {
		t.Fatalf("BeforeTurnStart: %v", err)
	}
	if plan.ProfileOverride != nil || len(plan.AppendContext) != 0 {
		t.Fatalf("expected zero mutations for default session, got %+v", plan)
	}
	if err := mod.OnStepObserved(context.Background(), &root, agentsvc.StepEvent{
		Kind:     agentsvc.StepKindCommand,
		Command:  "go test ./...",
		ExitCode: int32Ptr(1),
	}); err != nil {
		t.Fatalf("OnStepObserved: %v", err)
	}
	action, err := mod.OnTurnSettled(context.Background(), &root, agentsvc.TurnOutcome{Status: "completed"})
	if err != nil || action.Kind != agentsvc.SettledLetRest {
		t.Fatalf("OnTurnSettled = (%+v, %v), want SettledLetRest", action, err)
	}
	if mod.HasPendingWork(&root) {
		t.Fatal("expected HasPendingWork=false for non-swarm session")
	}
	if err := mod.OnSessionIdle(context.Background(), &root, agentsvc.TurnOutcome{Status: "completed"}); err != nil {
		t.Fatalf("OnSessionIdle: %v", err)
	}
}

func TestCoordinatorPassthroughAndEndCollaborationRestore(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	// Pre-enable Orchestrator on Coordinator before starting Swarm.
	_, err := host.UpdateSession(coord.ID, func(s *agentproto.Session) {
		s.Schedulers.Orchestrator = &agentproto.OrchestratorState{
			Enabled:      true,
			Phase:        "execute",
			PlannerSlot:  agentproto.ProfileSlotPlanner,
			ExecutorSlot: agentproto.ProfileSlotExecutor,
			ActivePlan:   "keep this active plan",
		}
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	swarmID, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{
		Goal: "Deliver Wave 1",
		Mode: ModeAdaptive,
	})
	if err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	coordLive, _, _ := host.FindSession(coord.ID)
	if coordLive.Schedulers.Swarm == nil || !coordLive.Schedulers.Swarm.CoordinatorPassthrough || !coordLive.Schedulers.Swarm.PriorOrchestratorOn {
		t.Fatalf("expected CoordinatorPassthrough and PriorOrchestratorOn enabled, got %+v", coordLive.Schedulers.Swarm)
	}

	// BeforeTurnStart must resolve planner slot directly into TurnPlan.ProfileOverride and inject unread context.
	_, _ = mod.Board().AppendMessage(swarmID, agentproto.SwarmBoardMessage{
		Sender: "system",
		Text:   "board initialized",
	}, false)
	plan := &agentsvc.TurnPlan{}
	if err := mod.BeforeTurnStart(ctx, &coordLive, plan); err != nil {
		t.Fatalf("BeforeTurnStart: %v", err)
	}
	if plan.ProfileOverride == nil || plan.ProfileOverride.ID != agentproto.ProfileSlotPlanner {
		t.Fatalf("expected ProfileOverride to resolve planner slot, got %+v", plan.ProfileOverride)
	}
	if len(plan.AppendContext) == 0 || !strings.Contains(plan.AppendContext[0], "Deliver Wave 1") || !strings.Contains(plan.AppendContext[0], "board initialized") {
		t.Fatalf("expected swarm role brief + unread slice in AppendContext, got %v", plan.AppendContext)
	}
	if coordLive.Schedulers.Swarm.LastReadSeq != 1 {
		t.Fatalf("expected LastReadSeq advanced to 1, got %d", coordLive.Schedulers.Swarm.LastReadSeq)
	}

	// Add two scoped_edit workers: one with clean worktree, one with dirty worktree.
	resClean, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "clean-worker", Archetype: ArchetypeScopedEdit, Brief: "clean task",
	})
	if err != nil {
		t.Fatalf("add clean-worker: %v", err)
	}
	resDirty, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "dirty-worker", Archetype: ArchetypeScopedEdit, Brief: "dirty task",
	})
	if err != nil {
		t.Fatalf("add dirty-worker: %v", err)
	}
	cleanLease := resClean.Added[0].WorktreeLeaseID
	dirtyLease := resDirty.Added[0].WorktreeLeaseID
	if cleanLease == "" || dirtyLease == "" {
		t.Fatalf("expected worktree leases for scoped_edit workers, got clean=%q dirty=%q", cleanLease, dirtyLease)
	}
	host.worktrees.SetDirty(dirtyLease, true)

	// EndCollaboration must stop workers, release clean worktree, preserve dirty worktree,
	// clear Swarm binding, and restore prior Orchestrator state cleanly.
	if err := mod.EndCollaboration(ctx, coord.ID); err != nil {
		t.Fatalf("EndCollaboration: %v", err)
	}
	if !host.worktrees.IsReleased(cleanLease) {
		t.Fatalf("expected clean worktree %s to be released", cleanLease)
	}
	if host.worktrees.IsReleased(dirtyLease) {
		t.Fatalf("expected dirty worktree %s to be preserved", dirtyLease)
	}

	afterCoord, _, _ := host.FindSession(coord.ID)
	if afterCoord.Schedulers.Swarm != nil {
		t.Fatalf("expected Swarm binding cleared, got %+v", afterCoord.Schedulers.Swarm)
	}
	if afterCoord.Schedulers.Orchestrator == nil || !afterCoord.Schedulers.Orchestrator.Enabled ||
		afterCoord.Schedulers.Orchestrator.Phase != "execute" ||
		afterCoord.Schedulers.Orchestrator.ActivePlan != "keep this active plan" {
		t.Fatalf("expected prior Orchestrator state restored cleanly, got %+v", afterCoord.Schedulers.Orchestrator)
	}
	if host.gateway.NotifyCount(coord.ID) < 2 {
		t.Fatalf("expected NotifyToolsChanged called on start and end, got %d", host.gateway.NotifyCount(coord.ID))
	}
}

func TestAdaptiveFourArchetypesAndPreferHeteroAuthor(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{
		Goal: "Adaptive archetypes test",
		Mode: ModeAdaptive,
	}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	// 1. research -> researcher profile + workspace inherit (no worktree lease) + no Orchestrator.
	resResearch, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "scout", Archetype: ArchetypeResearch, Brief: "inspect logs",
	})
	if err != nil {
		t.Fatalf("add research: %v", err)
	}
	scoutSess, _, _ := host.FindSession(resResearch.Added[0].SessionID)
	if scoutSess.UserSelection.ID != agentproto.ProfileSlotResearcher {
		t.Fatalf("research profile = %q, want researcher", scoutSess.UserSelection.ID)
	}
	if scoutSess.WorktreeLeaseID != "" {
		t.Fatalf("research must inherit workspace (empty WorktreeLeaseID), got %q", scoutSess.WorktreeLeaseID)
	}
	if scoutSess.Schedulers.Orchestrator != nil {
		t.Fatalf("research must be single-phase, got Orchestrator=%+v", scoutSess.Schedulers.Orchestrator)
	}

	// 2. scoped_edit -> direct executor profile + isolated worktree lease + no initial Orchestrator.
	resEdit, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "coder-codex", Archetype: ArchetypeScopedEdit, Brief: "fix parser",
	})
	if err != nil {
		t.Fatalf("add scoped_edit: %v", err)
	}
	editSess, _, _ := host.FindSession(resEdit.Added[0].SessionID)
	if editSess.UserSelection.ID != agentproto.ProfileSlotExecutor {
		t.Fatalf("scoped_edit profile = %q, want executor", editSess.UserSelection.ID)
	}
	if editSess.WorktreeLeaseID == "" {
		t.Fatal("scoped_edit must acquire an isolated worktree lease")
	}
	if editSess.Schedulers.Orchestrator != nil {
		t.Fatalf("scoped_edit must start without Orchestrator, got %+v", editSess.Schedulers.Orchestrator)
	}

	// 3. complex_module -> embedded Orchestrator (plan <-> execute) + isolated worktree lease.
	resComplex, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "arch-mod", Archetype: ArchetypeComplexModule, Brief: "refactor scheduler",
	})
	if err != nil {
		t.Fatalf("add complex_module: %v", err)
	}
	complexSess, _, _ := host.FindSession(resComplex.Added[0].SessionID)
	if complexSess.WorktreeLeaseID == "" {
		t.Fatal("complex_module must acquire an isolated worktree lease")
	}
	if complexSess.Schedulers.Orchestrator == nil || !complexSess.Schedulers.Orchestrator.Enabled || complexSess.Schedulers.Orchestrator.Phase != "plan" {
		t.Fatalf("complex_module must embed enabled Orchestrator at phase=plan, got %+v", complexSess.Schedulers.Orchestrator)
	}

	// Seed diff on coder-codex so verifier receives a bounded to_verifier handoff bundle.
	host.mu.Lock()
	host.diffs[editSess.ID] = "diff --git a/a.go b/a.go\n+hello\n"
	host.files[editSess.ID] = []string{"a.go"}
	host.mu.Unlock()

	// 4a. verify against Codex author (coder-codex) -> Claude verifier (different vendor) + inherited full-access.
	resVer1, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "verifier-1", Archetype: ArchetypeVerify, Author: "coder-codex", Brief: "verify parser",
	})
	if err != nil {
		t.Fatalf("add verifier-1: %v", err)
	}
	ver1Sess, _, _ := host.FindSession(resVer1.Added[0].SessionID)
	if agentproto.VendorFamily(ver1Sess.UserSelection) == agentproto.VendorFamily(editSess.UserSelection) {
		t.Fatalf("expected hetero verifier vendor != author vendor (%s), got %s",
			agentproto.VendorFamily(editSess.UserSelection), agentproto.VendorFamily(ver1Sess.UserSelection))
	}
	if ver1Sess.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("expected verifier to inherit full-access RuntimeMode, got %q", ver1Sess.RuntimeMode)
	}
	if ver1Sess.WorktreeLeaseID != "" {
		t.Fatalf("verifier should inherit workspace by default, got lease %q", ver1Sess.WorktreeLeaseID)
	}
	ver1Wakes := host.WakesFor(ver1Sess.ID)
	if len(ver1Wakes) != 1 || ver1Wakes[0].Handoff == nil || ver1Wakes[0].Handoff.Kind != "to_verifier" {
		t.Fatalf("expected to_verifier HandoffBundle on verifier wake, got %+v", ver1Wakes)
	}

	// 4b. verify against Claude author (arch-mod runs planner=claude) -> PreferHeteroAuthor flips verifier to Codex!
	resVer2, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "verifier-2", Archetype: ArchetypeVerify, Author: "arch-mod", Brief: "verify arch-mod",
	})
	if err != nil {
		t.Fatalf("add verifier-2: %v", err)
	}
	ver2Sess, _, _ := host.FindSession(resVer2.Added[0].SessionID)
	if agentproto.VendorFamily(ver2Sess.UserSelection) == agentproto.VendorFamily(complexSess.UserSelection) {
		t.Fatalf("expected PreferHeteroAuthor to switch verifier away from claude author, got %s",
			agentproto.VendorFamily(ver2Sess.UserSelection))
	}
}

func TestStrictModeSingleProfileNoOrchestratorNoHotPromotion(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coordProf := agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "high", "")
	coord := host.AddRootSession("sess-coord", coordProf)
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{
		Goal: "Strict mode run",
		Mode: ModeStrict,
	}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	for _, tc := range []struct {
		name      string
		archetype string
	}{
		{"r1", ArchetypeResearch},
		{"e1", ArchetypeScopedEdit},
		{"c1", ArchetypeComplexModule},
		{"v1", ArchetypeVerify},
	} {
		res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: tc.name, Archetype: tc.archetype, Brief: "work",
		})
		if err != nil {
			t.Fatalf("add %s: %v", tc.name, err)
		}
		sess, _, _ := host.FindSession(res.Added[0].SessionID)
		if sess.UserSelection.Driver != coordProf.Driver || sess.UserSelection.Model != coordProf.Model {
			t.Fatalf("strict mode %s profile = %+v, want Coordinator %+v", tc.name, sess.UserSelection, coordProf)
		}
		if sess.Schedulers.Orchestrator != nil {
			t.Fatalf("strict mode %s must not embed Orchestrator, got %+v", tc.name, sess.Schedulers.Orchestrator)
		}
	}

	// Verify 2+ verification failures on scoped_edit in Strict mode NEVER trigger hot promotion.
	members, _ := mod.Board().Members(host.sessions[coord.ID].Schedulers.Swarm.SwarmID)
	var editSess agentproto.Session
	for _, m := range members {
		if m.Name == "e1" {
			editSess, _, _ = host.FindSession(m.SessionID)
		}
	}
	beforeNotifies := host.gateway.NotifyCount(editSess.ID)
	for i := 0; i < 3; i++ {
		if err := mod.OnStepObserved(ctx, &editSess, agentsvc.StepEvent{
			Kind:     agentsvc.StepKindCommand,
			Command:  "go test ./...",
			ExitCode: int32Ptr(1),
		}); err != nil {
			t.Fatalf("OnStepObserved: %v", err)
		}
	}
	if editSess.Schedulers.Orchestrator != nil {
		t.Fatalf("strict mode must never hot-promote scoped_edit, got %+v", editSess.Schedulers.Orchestrator)
	}
	if host.gateway.NotifyCount(editSess.ID) != beforeNotifies {
		t.Fatal("strict mode must not trigger NotifyToolsChanged on failures")
	}
}

func TestScopedEditTwoFailureInMemoryHotPromotion(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	swarmID, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Hot promotion test", Mode: ModeAdaptive})
	if err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "editor", Archetype: ArchetypeScopedEdit, Brief: "fix bug",
	})
	if err != nil {
		t.Fatalf("add editor: %v", err)
	}
	origID := res.Added[0].SessionID
	childSess, _, _ := host.FindSession(origID)
	initialNotifies := host.gateway.NotifyCount(origID)

	// 1st failure: allows self-correction, no promotion.
	if err := mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1),
	}); err != nil {
		t.Fatalf("fail 1: %v", err)
	}
	if childSess.Schedulers.Orchestrator != nil {
		t.Fatal("must not promote after only 1 failure")
	}

	// Passing verification resets consecutive failure counter.
	if err := mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(0),
	}); err != nil {
		t.Fatalf("pass reset: %v", err)
	}

	// 1st failure after reset + benign rg exit 1 + benign git status exit 0 -> still count 1.
	_ = mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1),
	})
	_ = mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "rg nonexistent .", ExitCode: int32Ptr(1),
	})
	_ = mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "git status", ExitCode: int32Ptr(0),
	})
	if childSess.Schedulers.Orchestrator != nil {
		t.Fatal("must not promote on single failure + benign grep probe")
	}

	// 2nd consecutive verification failure -> hot promotion in memory!
	if err := mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1), StderrTail: "FAIL pkg",
	}); err != nil {
		t.Fatalf("fail 2: %v", err)
	}

	if childSess.ID != origID {
		t.Fatalf("session ID changed across hot promotion: %q != %q", childSess.ID, origID)
	}
	if childSess.Schedulers.Orchestrator == nil || !childSess.Schedulers.Orchestrator.Enabled || childSess.Schedulers.Orchestrator.Phase != "plan_review" {
		t.Fatalf("expected Orchestrator{Enabled:true, Phase:plan_review}, got %+v", childSess.Schedulers.Orchestrator)
	}
	persisted, _, _ := host.FindSession(origID)
	if persisted.Schedulers.Orchestrator == nil || !persisted.Schedulers.Orchestrator.Enabled || persisted.Schedulers.Orchestrator.Phase != "plan_review" {
		t.Fatalf("expected persisted Orchestrator hot promotion, got %+v", persisted.Schedulers.Orchestrator)
	}
	if host.gateway.NotifyCount(origID) != initialNotifies+1 {
		t.Fatalf("expected NotifyToolsChanged called once on hot promotion, got %d vs %d", host.gateway.NotifyCount(origID), initialNotifies+1)
	}

	// Snapshot must reflect OrcPromoted=true.
	snap, err := mod.DeriveSnapshot(swarmID)
	if err != nil {
		t.Fatalf("DeriveSnapshot: %v", err)
	}
	foundPromoted := false
	for _, ms := range snap.Members {
		if ms.Name == "editor" && ms.OrcPromoted {
			foundPromoted = true
		}
	}
	if !foundPromoted {
		t.Fatalf("expected DerivedSnapshot to mark editor OrcPromoted=true, got %+v", snap.Members)
	}

	// 3rd failure after promotion must not re-fire NotifyToolsChanged.
	_ = mod.OnStepObserved(ctx, &childSess, agentsvc.StepEvent{
		Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: int32Ptr(1),
	})
	if host.gateway.NotifyCount(origID) != initialNotifies+1 {
		t.Fatal("must not re-notify after already promoted")
	}
}

func TestParkGuardIdempotencyAndUnreadMentions(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "ParkGuard test"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "worker-1", Archetype: ArchetypeResearch, Brief: "initial task",
	})
	if err != nil {
		t.Fatalf("add worker-1: %v", err)
	}
	wID := res.Added[0].SessionID

	// Simulate worker-1 reading the initial brief (#1) during BeforeTurnStart.
	wSess, _, _ := host.FindSession(wID)
	if err := mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{}); err != nil {
		t.Fatalf("BeforeTurnStart: %v", err)
	}
	if wSess.Schedulers.Swarm.LastReadSeq != 1 {
		t.Fatalf("expected LastReadSeq=1, got %d", wSess.Schedulers.Swarm.LastReadSeq)
	}

	// Mark worker-1 running while Coordinator posts #2 @worker-1.
	_, _ = host.UpdateSession(wID, func(s *agentproto.Session) { s.Status = "running" })
	postRes, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@worker-1 check edge case"})
	if err != nil {
		t.Fatalf("HandlePostMessage: %v", err)
	}
	if len(postRes.Woken) != 0 {
		t.Fatalf("did not expect doorbell wake while worker-1 is running, got %v", postRes.Woken)
	}

	// 1st OnTurnSettled: ParkGuard [31] must block parking once for #2.
	act, err := mod.OnTurnSettled(ctx, &wSess, agentsvc.TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("OnTurnSettled 1: %v", err)
	}
	if act.Kind != agentsvc.SettledContinueTurn || act.Tier != agentsvc.TierStopGuard || act.GuardPriority != agentsvc.GuardPrioritySwarmPark || act.StateSeq != 2 {
		t.Fatalf("unexpected ParkGuard action: %+v", act)
	}
	if wSess.Schedulers.Swarm.LastParkBlockedSeq != 2 {
		t.Fatalf("expected LastParkBlockedSeq=2, got %d", wSess.Schedulers.Swarm.LastParkBlockedSeq)
	}

	// 2nd OnTurnSettled for the exact same seq #2: idempotent -> SettledLetRest!
	act2, err := mod.OnTurnSettled(ctx, &wSess, agentsvc.TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("OnTurnSettled 2: %v", err)
	}
	if act2.Kind != agentsvc.SettledLetRest {
		t.Fatalf("expected idempotent SettledLetRest on repeat #2, got %+v", act2)
	}

	// New mention #3 arrives, but worker calls swarm_read_board before settling -> no false block!
	_, err = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@worker-1 one more check"})
	if err != nil {
		t.Fatalf("post #3: %v", err)
	}
	readRes, err := mod.HandleReadBoard(ctx, wID, ReadBoardArgs{Since: 1})
	if err != nil {
		t.Fatalf("HandleReadBoard: %v", err)
	}
	if readRes.LastReadSeq != 3 {
		t.Fatalf("expected LastReadSeq=3 after read, got %d", readRes.LastReadSeq)
	}
	act3, err := mod.OnTurnSettled(ctx, &wSess, agentsvc.TurnOutcome{Status: "completed"})
	if err != nil {
		t.Fatalf("OnTurnSettled 3: %v", err)
	}
	if act3.Kind != agentsvc.SettledLetRest {
		t.Fatalf("expected SettledLetRest after reading #3, got %+v", act3)
	}

	// Interrupted turns must never be force-continued even with unread mentions.
	_, _ = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@worker-1 unread #4"})
	actInt, err := mod.OnTurnSettled(ctx, &wSess, agentsvc.TurnOutcome{Status: "interrupted"})
	if err != nil || actInt.Kind != agentsvc.SettledLetRest {
		t.Fatalf("expected interrupted turn to rest, got (%+v, %v)", actInt, err)
	}
}

func TestHasPendingWorkForGoalGuardDeferredToSwarmWake(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Goal + Swarm zero-token sleep"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	coordLive, _, _ := host.FindSession(coord.ID)

	// No workers spawned yet -> no pending work.
	if mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=false before spawning workers")
	}

	// Spawn worker-1 -> brief #1 is unread in flight -> HasPendingWork=true.
	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "worker-1", Archetype: ArchetypeScopedEdit, Brief: "implement feature",
	})
	if err != nil {
		t.Fatalf("add worker-1: %v", err)
	}
	wID := res.Added[0].SessionID
	if !mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=true while worker has unread brief in flight")
	}

	// Worker reads brief and runs -> HasPendingWork=true.
	wSess, _, _ := host.FindSession(wID)
	_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})
	_, _ = host.UpdateSession(wID, func(s *agentproto.Session) { s.Status = "running" })
	if !mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=true while worker is running")
	}

	// Worker escalates to coordinator and goes idle -> HasPendingWork=false (Coordinator should wake!).
	_, _ = mod.HandlePostMessage(ctx, wID, PostMessageArgs{Text: "@coordinator blocked on API schema"})
	_, _ = host.UpdateSession(wID, func(s *agentproto.Session) { s.Status = "idle" })
	if mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=false when worker escalated to coordinator and went idle")
	}

	// Coordinator replies @worker-1 -> unread work in flight again -> HasPendingWork=true.
	_, _ = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@worker-1 use v2 schema"})
	if !mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=true after coordinator dispatched follow-up to worker")
	}

	// Worker completes with [done] and settles -> HasPendingWork=false (Goal Guard wakes Coordinator!).
	wSess, _, _ = host.FindSession(wID)
	_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})
	_, _ = mod.HandlePostMessage(ctx, wID, PostMessageArgs{Text: "@coordinator [done] feature implemented and tested"})
	_, _ = host.UpdateSession(wID, func(s *agentproto.Session) { s.Status = "idle" })
	if mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=false once all workers posted [done]")
	}
}

func TestHasPendingWorkCountsIdleMemberBackgroundWork(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	swarmID, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Background work keeps coordinator awake"})
	if err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	res, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "worker-1", Archetype: ArchetypeScopedEdit, Brief: "implement feature",
	})
	if err != nil {
		t.Fatalf("add worker-1: %v", err)
	}
	wID := res.Added[0].SessionID
	head, err := mod.board.HeadSeq(swarmID)
	if err != nil {
		t.Fatalf("HeadSeq: %v", err)
	}
	// The worker is idle with no unread board work; only background work remains.
	if _, err := host.UpdateSession(wID, func(s *agentproto.Session) {
		s.Status = "idle"
		if s.Schedulers.Swarm != nil {
			s.Schedulers.Swarm.LastReadSeq = head
		}
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	coordLive, _, _ := host.FindSession(coord.ID)
	if mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=false for an idle worker without background work")
	}

	host.SetSessionActiveWork(wID, true)
	if !mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=true while an idle worker finishes background work")
	}
	derived, err := mod.DeriveSnapshot(swarmID)
	if err != nil {
		t.Fatalf("DeriveSnapshot: %v", err)
	}
	workerStatus := ""
	for _, member := range derived.Members {
		if strings.EqualFold(member.Name, "worker-1") {
			workerStatus = member.DerivedStatus
		}
	}
	if workerStatus != StatusWorking {
		t.Fatalf("worker derived status = %q, want %q while background work runs", workerStatus, StatusWorking)
	}

	host.SetSessionActiveWork(wID, false)
	if mod.HasPendingWork(&coordLive) {
		t.Fatal("expected HasPendingWork=false after background work clears")
	}
}

func TestP4ZeroTokenDeadlockDetector(t *testing.T) {
	ctx := context.Background()

	t.Run("wakes_missed_mention_and_is_idempotent", func(t *testing.T) {
		host := newMockSchedulerHost(t.TempDir())
		mod := New(host)
		coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		swarmID, _ := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Deadlock wake test"})
		res, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: "worker-1", Archetype: ArchetypeResearch, Brief: "investigate",
		})
		wID := res.Added[0].SessionID
		wSess, _, _ := host.FindSession(wID)
		_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})

		// Inject a missed mention directly into board (simulating dropped doorbell).
		_, _ = mod.Board().AppendMessage(swarmID, agentproto.SwarmBoardMessage{
			Sender: "coordinator",
			Text:   "@worker-1 missed follow-up",
		}, false)
		host.ClearWakes()

		coordLive, _, _ := host.FindSession(coord.ID)
		if err := mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"}); err != nil {
			t.Fatalf("OnSessionIdle: %v", err)
		}
		if len(host.WakesFor(wID)) != 1 {
			t.Fatalf("expected P4 to wake worker-1 once, got %d wakes", len(host.WakesFor(wID)))
		}
		// Repeat OnSessionIdle with same state must not spam duplicate wakes.
		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		if len(host.WakesFor(wID)) != 1 {
			t.Fatalf("expected P4 wake idempotency, got %d wakes", len(host.WakesFor(wID)))
		}
	})

	t.Run("wakes_coordinator_when_workers_done_without_mention", func(t *testing.T) {
		host := newMockSchedulerHost(t.TempDir())
		mod := New(host)
		coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		_, _ = mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Unmentioned done test"})
		res, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: "worker-1", Archetype: ArchetypeResearch, Brief: "check",
		})
		wID := res.Added[0].SessionID
		wSess, _, _ := host.FindSession(wID)
		_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})

		// Worker posts [done] WITHOUT @coordinator!
		_, _ = mod.HandlePostMessage(ctx, wID, PostMessageArgs{Text: "[done] finished check"})
		host.ClearWakes()

		if err := mod.OnSessionIdle(ctx, &wSess, agentsvc.TurnOutcome{Status: "completed"}); err != nil {
			t.Fatalf("OnSessionIdle: %v", err)
		}
		if len(host.WakesFor(coord.ID)) != 1 {
			t.Fatalf("expected P4 to wake coordinator on unmentioned worker [done], got %d", len(host.WakesFor(coord.ID)))
		}
	})

	t.Run("emits_needs_you_on_crashed_sibling_zero_llm_tokens", func(t *testing.T) {
		host := newMockSchedulerHost(t.TempDir())
		mod := New(host)
		coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		swarmID, _ := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Crash alert test"})
		res, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: "worker-1", Archetype: ArchetypeScopedEdit, Brief: "edit",
		})
		wID := res.Added[0].SessionID
		wSess, _, _ := host.FindSession(wID)
		_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})
		coordLive, _, _ := host.FindSession(coord.ID)
		_ = mod.BeforeTurnStart(ctx, &coordLive, &agentsvc.TurnPlan{})

		// Worker crashes with error while Coordinator is idle without [done].
		_, _ = host.UpdateSession(wID, func(s *agentproto.Session) {
			s.Status = "error"
			s.LastError = "process OOM killed"
		})
		host.ClearWakes()

		if err := mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"}); err != nil {
			t.Fatalf("OnSessionIdle: %v", err)
		}
		// Must NOT spend LLM tokens waking anyone; must emit Needs you alert card!
		if len(host.WakesFor(coord.ID)) != 0 || len(host.WakesFor(wID)) != 0 {
			t.Fatalf("expected zero LLM wakeups on crashed sibling, got coord=%d worker=%d",
				len(host.WakesFor(coord.ID)), len(host.WakesFor(wID)))
		}
		events := host.EventsFor(coord.ID)
		hasNeedsYou := false
		for _, ev := range events {
			if ev.EventKind == "needs_you" && strings.Contains(ev.Detail, "process OOM killed") {
				hasNeedsYou = true
			}
		}
		if !hasNeedsYou {
			t.Fatalf("expected needs_you SchedulerEventMeta with crash detail, got %+v", events)
		}
		snap, _ := mod.DeriveSnapshot(swarmID)
		if !strings.Contains(snap.NeedsYouReason, "worker-1") {
			t.Fatalf("expected NeedsYouReason in derived snapshot, got %q", snap.NeedsYouReason)
		}
	})

	t.Run("silent_deadlock_emits_needs_you_and_active_or_done_swarms_noop", func(t *testing.T) {
		host := newMockSchedulerHost(t.TempDir())
		mod := New(host)
		coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
		swarmID, _ := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Silent stall test"})
		res, _ := mod.HandleManage(ctx, coord.ID, ManageArgs{
			Action: "add", Name: "worker-1", Archetype: ArchetypeResearch, Brief: "check",
		})
		wID := res.Added[0].SessionID
		wSess, _, _ := host.FindSession(wID)
		_ = mod.BeforeTurnStart(ctx, &wSess, &agentsvc.TurnPlan{})
		coordLive, _, _ := host.FindSession(coord.ID)
		_ = mod.BeforeTurnStart(ctx, &coordLive, &agentsvc.TurnPlan{})

		// While worker-1 is running, P4 must do nothing.
		_, _ = host.UpdateSession(wID, func(s *agentproto.Session) { s.Status = "running" })
		host.ClearWakes()
		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		if len(host.EventsFor(coord.ID)) > 1 { // only swarm_started
			t.Fatalf("did not expect P4 alert while worker is running: %+v", host.EventsFor(coord.ID))
		}

		// Both idle, all messages read, neither posted [done] -> silent deadlock -> Needs you!
		_, _ = host.UpdateSession(wID, func(s *agentproto.Session) { s.Status = "idle" })
		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		snap, _ := mod.DeriveSnapshot(swarmID)
		if !strings.Contains(snap.NeedsYouReason, "deadlock") {
			t.Fatalf("expected silent deadlock NeedsYouReason, got %q", snap.NeedsYouReason)
		}

		// Once both post [done], P4 emits no new alerts or wakes.
		_, _ = mod.HandlePostMessage(ctx, wID, PostMessageArgs{Text: "@coordinator [done] finished"})
		_, _ = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "[done] all complete"})
		eventsBefore := len(host.EventsFor(coord.ID))
		host.ClearWakes()
		_ = mod.OnSessionIdle(ctx, &coordLive, agentsvc.TurnOutcome{Status: "completed"})
		if len(host.EventsFor(coord.ID)) != eventsBefore || len(host.WakesFor(coord.ID)) != 0 {
			t.Fatalf("expected no P4 actions after all [done]")
		}
	})
}

func TestToolDescriptorsReadSeqsAndMidSwarmOrchestratorDisable(t *testing.T) {
	// Verify all ToolDescriptor JSON schemas are valid JSON.
	descs := ToolDescriptors()
	if len(descs) != 4 {
		t.Fatalf("expected 4 tool descriptors, got %d", len(descs))
	}
	for _, d := range descs {
		if !json.Valid(d.InputSchema) {
			t.Fatalf("tool %s has invalid JSON schema: %s", d.Name, string(d.InputSchema))
		}
	}

	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)
	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	_, _ = host.UpdateSession(coord.ID, func(s *agentproto.Session) {
		s.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "plan"}
	})
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Mid-swarm toggle test"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	// User disables Orchestrator mid-swarm -> BeforeTurnStart clears passthrough and EndCollaboration respects it.
	_, _ = host.UpdateSession(coord.ID, func(s *agentproto.Session) {
		s.Schedulers.Orchestrator = nil
	})
	coordLive, _, _ := host.FindSession(coord.ID)
	plan := &agentsvc.TurnPlan{}
	_ = mod.BeforeTurnStart(ctx, &coordLive, plan)
	if coordLive.Schedulers.Swarm.CoordinatorPassthrough || plan.ProfileOverride != nil {
		t.Fatalf("expected CoordinatorPassthrough cleared after user disabled Orchestrator, got binding=%+v plan=%+v", coordLive.Schedulers.Swarm, plan)
	}

	// Verify swarm_read_board with explicit seqs does not skip unread intermediate seqs.
	_, _ = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "msg 1"})
	_, _ = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "msg 2"})
	_, _ = mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "msg 3"})
	resSeqs, err := mod.HandleReadBoard(ctx, coord.ID, ReadBoardArgs{Seqs: []int64{1, 3}})
	if err != nil {
		t.Fatalf("HandleReadBoard seqs: %v", err)
	}
	if len(resSeqs.Messages) != 2 || resSeqs.Messages[0].Seq != 1 || resSeqs.Messages[1].Seq != 3 {
		t.Fatalf("unexpected seqs read: %+v", resSeqs.Messages)
	}
	if resSeqs.LastReadSeq != 0 {
		t.Fatalf("expected cherry-picked seqs read not to advance LastReadSeq past #2, got %d", resSeqs.LastReadSeq)
	}

	if err := mod.EndCollaboration(ctx, coord.ID); err != nil {
		t.Fatalf("EndCollaboration: %v", err)
	}
	after, _, _ := host.FindSession(coord.ID)
	if after.Schedulers.Orchestrator != nil {
		t.Fatalf("expected EndCollaboration not to resurrect user-disabled Orchestrator, got %+v", after.Schedulers.Orchestrator)
	}
}

func TestStrictOwnershipAndCapabilityDenied(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	outsider := host.AddRootSession("sess-outsider", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.HandleToolCall(ctx, outsider.ID, ToolSwarmReadBoard, json.RawMessage(`{}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected outsider read_board capability_denied, got %v", err)
	}

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{Goal: "Ownership test"}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}
	resA, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "worker-a", Archetype: ArchetypeResearch, Brief: "task a",
	})
	if err != nil {
		t.Fatalf("add worker-a: %v", err)
	}
	resB, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "worker-b", Archetype: ArchetypeResearch, Brief: "task b",
	})
	if err != nil {
		t.Fatalf("add worker-b: %v", err)
	}
	wAID := resA.Added[0].SessionID
	wBID := resB.Added[0].SessionID

	// worker-a spawns its own helper.
	resHelper, err := mod.HandleManage(ctx, wAID, ManageArgs{
		Action: "add", Name: "helper-a", Archetype: ArchetypeResearch, Brief: "subtask",
	})
	if err != nil {
		t.Fatalf("worker-a add helper-a: %v", err)
	}
	helperID := resHelper.Added[0].SessionID

	// Unauthorized worker-b calls MUST all fail with ErrCapabilityDenied ("capability_denied").
	deniedCases := []struct {
		label string
		args  ManageArgs
	}{
		{"kill_peer", ManageArgs{Action: "kill", Name: "worker-a"}},
		{"kill_other_helper", ManageArgs{Action: "kill", Name: "helper-a"}},
		{"kill_coordinator", ManageArgs{Action: "kill", Name: "coordinator"}},
		{"model_peer", ManageArgs{Action: "model", Name: "worker-a", Model: "gpt-5.4"}},
		{"model_coordinator", ManageArgs{Action: "model", Name: "coordinator", Model: "gpt-5.4"}},
		{"title_worker", ManageArgs{Action: "title", Title: "hijacked"}},
		{"end_worker", ManageArgs{Action: "end"}},
		{"plan_worker", ManageArgs{Action: "plan", Plan: &agentproto.SwarmPlan{Goal: "hijack"}}},
		{"mode_worker", ManageArgs{Action: "mode", Mode: ModeStrict}},
	}
	for _, tc := range deniedCases {
		raw, _ := json.Marshal(tc.args)
		_, err := mod.HandleToolCall(ctx, wBID, ToolSwarmManage, raw)
		if !errors.Is(err, ErrCapabilityDenied) || !strings.Contains(err.Error(), "capability_denied") {
			t.Errorf("%s: expected capability_denied, got %v", tc.label, err)
		}
	}

	// Authorized worker-a calls: switch own model, switch own helper model, kill own helper.
	if _, err := mod.HandleManage(ctx, wAID, ManageArgs{Action: "model", Model: "claude-sonnet-4-6"}); err != nil {
		t.Fatalf("worker-a switch own model: %v", err)
	}
	if _, err := mod.HandleManage(ctx, wAID, ManageArgs{Action: "model", Name: "helper-a", Model: "claude-haiku-4-5"}); err != nil {
		t.Fatalf("worker-a switch helper-a model: %v", err)
	}
	if _, err := mod.HandleManage(ctx, wAID, ManageArgs{Action: "kill", Name: "helper-a"}); err != nil {
		t.Fatalf("worker-a kill helper-a: %v", err)
	}

	// Killed helper must be rejected from all tools with capability_denied.
	if _, err := mod.HandlePostMessage(ctx, helperID, PostMessageArgs{Text: "ghost post"}); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected killed member post capability_denied, got %v", err)
	}

	// Coordinator retains full title, mode, kill, and end authority.
	if _, err := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "title", Title: "Updated Goal"}); err != nil {
		t.Fatalf("coordinator title: %v", err)
	}
	if _, err := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "kill", Name: "worker-b"}); err != nil {
		t.Fatalf("coordinator kill worker-b: %v", err)
	}
	if _, err := mod.HandleManage(ctx, coord.ID, ManageArgs{Action: "end"}); err != nil {
		t.Fatalf("coordinator end: %v", err)
	}
}

func TestDoorbellWakeupsPrefixAllChannelAndWait(t *testing.T) {
	ctx := context.Background()
	host := newMockSchedulerHost(t.TempDir())
	mod := New(host)

	coord := host.AddRootSession("sess-coord", agentproto.NewUserSelectionProfile("codex", "gpt-5.3-codex", "medium", ""))
	if _, err := mod.StartCollaboration(ctx, coord.ID, StartOptions{
		Goal: "Mention routing test",
		Threads: []agentproto.SwarmThreadMeta{
			{Name: "backend", Description: "Go daemon work"},
		},
	}); err != nil {
		t.Fatalf("StartCollaboration: %v", err)
	}

	// Spawn sharded group worker-1, worker-2 subscribed to #backend, plus standalone scout.
	resGroup, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action:    "add",
		Name:      "worker",
		Archetype: ArchetypeResearch,
		Tasks:     []string{"slice 1", "slice 2"},
		Channels:  []string{"backend"},
		Brief:     "handle slice",
	})
	if err != nil {
		t.Fatalf("add group: %v", err)
	}
	if len(resGroup.Added) != 2 || resGroup.Added[0].Name != "worker-1" || resGroup.Added[1].Name != "worker-2" {
		t.Fatalf("unexpected sharded group: %+v", resGroup.Added)
	}
	resScout, err := mod.HandleManage(ctx, coord.ID, ManageArgs{
		Action: "add", Name: "scout", Archetype: ArchetypeResearch, Brief: "observe",
	})
	if err != nil {
		t.Fatalf("add scout: %v", err)
	}
	scoutID := resScout.Added[0].SessionID
	w1ID := resGroup.Added[0].SessionID

	// Test @prefix wakeup (@worker -> worker-1 & worker-2, not scout).
	host.ClearWakes()
	post1, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@worker sync status"})
	if err != nil {
		t.Fatalf("post @worker: %v", err)
	}
	if len(post1.Woken) != 2 {
		t.Fatalf("expected @worker to wake 2 members, got %v", post1.Woken)
	}

	// Test @#channel wakeup (@#backend -> worker-1 & worker-2, not scout).
	host.ClearWakes()
	post2, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@#backend schema updated"})
	if err != nil {
		t.Fatalf("post @#backend: %v", err)
	}
	if len(post2.Woken) != 2 {
		t.Fatalf("expected @#backend to wake 2 backend members, got %v", post2.Woken)
	}

	// Test @all wakeup (wakes all 3 workers, not coordinator sender).
	host.ClearWakes()
	post3, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "@all freeze edits"})
	if err != nil {
		t.Fatalf("post @all: %v", err)
	}
	if len(post3.Woken) != 3 {
		t.Fatalf("expected @all to wake 3 workers, got %v", post3.Woken)
	}

	// Test swarm_wait: if unread messages already exist after since, returns immediately without parking.
	waitImmediate, err := mod.HandleWait(ctx, w1ID, WaitArgs{Since: post1.Message.Seq - 1})
	if err != nil {
		t.Fatalf("HandleWait immediate: %v", err)
	}
	if waitImmediate.Parked || len(waitImmediate.Messages) == 0 {
		t.Fatalf("expected immediate unread return without parking, got %+v", waitImmediate)
	}

	// Test swarm_wait with mentions_only=false: parks when caught up, then wakes on unaddressed post.
	waitPark, err := mod.HandleWait(ctx, scoutID, WaitArgs{
		Since:        post3.Message.Seq,
		MentionsOnly: boolPtr(false),
	})
	if err != nil || !waitPark.Parked {
		t.Fatalf("expected scout to park cleanly, got (%+v, %v)", waitPark, err)
	}
	host.ClearWakes()
	postUnaddressed, err := mod.HandlePostMessage(ctx, coord.ID, PostMessageArgs{Text: "unaddressed status note"})
	if err != nil {
		t.Fatalf("post unaddressed: %v", err)
	}
	if len(postUnaddressed.Woken) != 1 || postUnaddressed.Woken[0] != "scout" {
		t.Fatalf("expected mentions_only=false waiter scout to wake on unaddressed post, got %v", postUnaddressed.Woken)
	}
}
