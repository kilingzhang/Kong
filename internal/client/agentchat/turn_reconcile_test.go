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

func TestReconcileTurnCompletedItemsKeepsRestrictedAnswerTextless(t *testing.T) {
	restricted := agentproto.TurnItem{
		ID: "ans-1", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceAnswerHidden,
		Status: "completed", StartedAtMs: 1000, CompletedAtMs: 2500, DurationMs: 1500,
		Text: "raw answer must never reach the client model",
	}
	for _, tc := range []struct {
		name  string
		items []*RenderItem
	}{
		{
			name: "merges over the streamed answer",
			items: []*RenderItem{
				{ID: "u-1", TurnID: "t1", Kind: "user", Text: "restricted prompt", Status: "completed", Completed: true},
				{
					ID: "ans-1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Status: "running",
					Text:        "streamed answer that moderation later hid",
					Citations:   &agentproto.MemoryCitationMeta{Entries: []agentproto.MemoryCitationEntryMeta{{Path: "secret.txt", LineStart: 3}}},
					StartedAtMs: 1000,
				},
			},
		},
		{
			name:  "inserts when the streamed answer was never seen",
			items: []*RenderItem{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sv := &SessionCore{Items: tc.items}
			for _, it := range sv.Items {
				sv.IndexRenderItem(it)
			}

			ReconcileTurnCompletedItems(sv, agentproto.SessionEvent{
				Type: "turn_completed", TurnID: "t1", Status: "completed",
				TurnItems: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Text: "restricted prompt", Status: "completed"},
					restricted,
				},
			}, ReconcileTurnOpts{})

			ri := sv.LookupRenderItem("t1", "ans-1")
			if ri == nil {
				t.Fatal("restricted answer item missing")
			}
			if ri.Kind != agentproto.TurnItemKindNotification || ri.Source != agentproto.TurnItemSourceAnswerHidden {
				t.Fatalf("kind/source = %q/%q, want notification/answer_hidden", ri.Kind, ri.Source)
			}
			if ri.Text != "" || ri.Phase != "" || ri.ThoughtSummary != "" || ri.Citations != nil {
				t.Fatalf("restricted answer still carries content: %+v", ri)
			}
			if !ri.Completed || ri.Status != "completed" {
				t.Fatalf("restricted answer not settled: completed=%v status=%q", ri.Completed, ri.Status)
			}
			if ri.StartedAtMs != 1000 || ri.CompletedAtMs != 2500 || ri.DurationMs != 1500 {
				t.Fatalf("timing not kept: %+v", ri)
			}
		})
	}
}

func TestReconcileTurnCompletedItemsDropsProviderRetryNotices(t *testing.T) {
	sv := &SessionCore{
		Items: []*RenderItem{
			{ID: "u-1", TurnID: "t1", Kind: "user", Text: "fix bug", Status: "completed", Completed: true},
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}

	ReconcileTurnCompletedItems(sv, agentproto.SessionEvent{
		Type: "turn_completed", TurnID: "t1", Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "u-1", Kind: "user", Text: "fix bug", Status: "completed"},
			{
				ID: "retry-1", Kind: agentproto.TurnItemKindNotification,
				Source: agentproto.TurnItemSourceProviderRetry,
				Text:   "Reconnecting... waiting for network", Status: "failed",
			},
			{ID: "ans-1", Kind: "assistant", Text: "done", Status: "completed"},
		},
	}, ReconcileTurnOpts{})

	if got := sv.LookupRenderItem("t1", "retry-1"); got != nil {
		t.Fatalf("provider retry leaked into the timeline: %+v", got)
	}
	if len(sv.Items) != 2 {
		t.Fatalf("len(Items) = %d, want 2", len(sv.Items))
	}
	if got := sv.LookupRenderItem("t1", "ans-1"); got == nil || got.Kind != "assistant" {
		t.Fatalf("assistant item missing after retry filtering: %+v", got)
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

func TestFinalizeStaleTurnItemsForRunningSessionSettlesInactiveTurns(t *testing.T) {
	// 1. Running Claude session: stale running/background commands in failed/completed
	// Turn 1 are settled, active subagent in completed Turn 1 is preserved when
	// BackgroundTaskCount > 0, and active Turn 2 items stay running.
	claudeSess := agentproto.Session{
		ID:                  "sess-claude-run",
		Status:              "running",
		BackgroundTaskCount: 1,
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
		},
	}
	failedCmd := &RenderItem{ID: "cmd-f", TurnID: "turn-failed", Kind: "command", Status: "running", Background: true}
	completedCmd := &RenderItem{ID: "cmd-c", TurnID: "turn-done", Kind: "command", Status: "running", Background: true}
	completedSub := &RenderItem{ID: "sub-c", TurnID: "turn-done", Kind: "subagent", Status: agentproto.SubagentStatusRunning}
	activeCmd := &RenderItem{ID: "cmd-live", TurnID: "turn-2", Kind: "command", Status: "running"}
	svClaude := &SessionCore{
		Status:       "running",
		ActiveTurnID: "turn-2",
		TurnStatus: map[string]string{
			"turn-failed": "failed",
			"turn-done":   "completed",
			"turn-2":      "inProgress",
		},
		Items: []*RenderItem{failedCmd, completedCmd, completedSub, activeCmd},
	}
	svClaude.IndexRenderItem(failedCmd)
	svClaude.IndexRenderItem(completedCmd)
	svClaude.IndexRenderItem(completedSub)
	svClaude.IndexRenderItem(activeCmd)

	if !FinalizeStaleTurnItemsForSession(svClaude, claudeSess) {
		t.Fatal("expected inactive Claude turn items to be settled")
	}
	if !failedCmd.Completed || failedCmd.Background || failedCmd.Status != "completed" {
		t.Fatalf("failed Turn 1 command not settled: %+v", failedCmd)
	}
	if !completedCmd.Completed || completedCmd.Background || completedCmd.Status != "completed" {
		t.Fatalf("completed Turn 1 command not settled for Claude: %+v", completedCmd)
	}
	if completedSub.Completed || completedSub.Status != agentproto.SubagentStatusRunning {
		t.Fatalf("expected active subagent in completed Turn 1 preserved, got %+v", completedSub)
	}
	if activeCmd.Completed || activeCmd.Status != "running" {
		t.Fatalf("expected active Turn 2 command to remain running, got %+v", activeCmd)
	}

	// 2. Running Codex session (PreserveBackgroundOnIdle: true): completed Turn 1 background
	// command is preserved, while stale mcp_tool/thought in completed Turn 1 and command in
	// failed Turn 1 are settled, and active Turn 2 stays running.
	codexSess := agentproto.Session{
		ID:     "sess-codex-run",
		Status: "running",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
		},
	}
	codexBgCmd := &RenderItem{ID: "codex-bg", TurnID: "turn-done", Kind: "command", Status: "running", Background: true}
	codexMCP := &RenderItem{ID: "codex-mcp", TurnID: "turn-done", Kind: "mcp_tool", Status: "running"}
	codexThought := &RenderItem{ID: "codex-th", TurnID: "turn-done", Kind: "thought", Status: "running"}
	codexFailedCmd := &RenderItem{ID: "codex-fcmd", TurnID: "turn-failed", Kind: "command", Status: "running", Background: true}
	codexLiveCmd := &RenderItem{ID: "codex-live", TurnID: "turn-2", Kind: "command", Status: "running"}
	svCodex := &SessionCore{
		Status:       "running",
		ActiveTurnID: "turn-2",
		TurnStatus: map[string]string{
			"turn-done":   "completed",
			"turn-failed": "failed",
			"turn-2":      "inProgress",
		},
		Items: []*RenderItem{codexBgCmd, codexMCP, codexThought, codexFailedCmd, codexLiveCmd},
	}
	if !FinalizeStaleTurnItemsForSession(svCodex, codexSess) {
		t.Fatal("expected stale Codex inactive turn items settled")
	}
	if codexBgCmd.Completed || !codexBgCmd.Background || codexBgCmd.Status != "running" {
		t.Fatalf("expected Codex completed-turn background command preserved, got %+v", codexBgCmd)
	}
	if !codexMCP.Completed || !codexThought.Completed || !codexFailedCmd.Completed || codexFailedCmd.Background {
		t.Fatalf("expected Codex non-preserved/failed inactive items settled: mcp=%+v th=%+v failed=%+v", codexMCP, codexThought, codexFailedCmd)
	}
	if codexLiveCmd.Completed || codexLiveCmd.Status != "running" {
		t.Fatalf("expected Codex active Turn 2 command untouched, got %+v", codexLiveCmd)
	}

	// 3. Running session with empty ActiveTurnID: settled Turn 1 is finalized while
	// inProgress Turn 2 stays untouched.
	t1Cmd := &RenderItem{ID: "t1-cmd", TurnID: "turn-1", Kind: "command", Status: "running", Background: true}
	t2Cmd := &RenderItem{ID: "t2-cmd", TurnID: "turn-2", Kind: "command", Status: "running"}
	svEmptyActive := &SessionCore{
		Status: "running",
		TurnStatus: map[string]string{
			"turn-1": "failed",
			"turn-2": "inProgress",
		},
		Items: []*RenderItem{t1Cmd, t2Cmd},
	}
	if !FinalizeStaleTurnItemsForSession(svEmptyActive, claudeSess) {
		t.Fatal("expected settled Turn 1 finalized when ActiveTurnID is empty")
	}
	if !t1Cmd.Completed || t1Cmd.Background {
		t.Fatalf("expected Turn 1 command finalized, got %+v", t1Cmd)
	}
	if t2Cmd.Completed || t2Cmd.Status != "running" {
		t.Fatalf("expected inProgress Turn 2 command untouched when ActiveTurnID is empty, got %+v", t2Cmd)
	}
}

func TestSessionUsesModelStepBackgroundPromotionAndExplicitSync(t *testing.T) {
	claudeSess := agentproto.Session{
		ID: "s-claude",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
		},
	}
	codexSess := agentproto.Session{
		ID: "s-codex",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
		},
	}
	if SessionUsesModelStepBackgroundPromotion(claudeSess) {
		t.Fatal("Claude must not auto-promote commands on model step")
	}
	if !SessionUsesModelStepBackgroundPromotion(codexSess) {
		t.Fatal("Codex should use model-step background promotion")
	}

	cmdA := &RenderItem{ID: "cmd-a", TurnID: "t1", Kind: "command", Status: "running", Background: false}
	cmdB := &RenderItem{ID: "cmd-b", TurnID: "t1", Kind: "command", Status: "running", Background: true}
	sv := &SessionCore{Items: []*RenderItem{cmdA, cmdB}}
	sv.IndexRenderItem(cmdA)
	sv.IndexRenderItem(cmdB)

	if !SyncExplicitBackgroundCommands(sv, []string{"cmd-a"}) {
		t.Fatal("expected SyncExplicitBackgroundCommands to report change")
	}
	if !cmdA.Background || cmdB.Background {
		t.Fatalf("expected cmd-a Background=true and cmd-b Background=false, got cmdA=%v cmdB=%v", cmdA.Background, cmdB.Background)
	}
	if SyncExplicitBackgroundCommands(sv, []string{"cmd-a"}) {
		t.Fatal("idempotent explicit sync must report changed=false")
	}
	if !SyncExplicitBackgroundCommands(sv, nil) || cmdA.Background {
		t.Fatalf("expected empty activeItemIDs to clear Background on cmdA, got %v", cmdA.Background)
	}
}
