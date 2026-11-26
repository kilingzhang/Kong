//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"testing"
)

func TestMultiEngineSessionHydrationAndDelete(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// Bind 3 distinct engines on the same Session (Antigravity, Claude, OpenCode ACP).
	updated, _, err := svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverACP, "acp:antigravity", "", "agy-thr-1", 1000)
		st.BindProviderThread(DriverClaude, "claude:default", "", "claude-thr-1", 2000)
		st.BindProviderThread(DriverACP, "acp:opencode", "", "oc-thr-1", 4000)
		st.UserSelection = NormalizeExecutionProfile(ExecutionProfile{
			Driver:             DriverACP,
			ProviderInstanceID: "acp:opencode",
			Model:              "opencode/zen",
		})
		st.MessageCount = 4
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	if got := updated.NativeThreadIDForEngine(EngineAntigravity); got != "agy-thr-1" {
		t.Fatalf("NativeThreadIDForEngine(antigravity) = %q, want agy-thr-1", got)
	}
	if got := updated.NativeThreadIDForEngine(EngineClaude); got != "claude-thr-1" {
		t.Fatalf("NativeThreadIDForEngine(claude) = %q, want claude-thr-1", got)
	}
	if got := updated.NativeThreadIDForEngine(EngineOpenCode); got != "oc-thr-1" {
		t.Fatalf("NativeThreadIDForEngine(opencode) = %q, want oc-thr-1", got)
	}
	if got := updated.NativeThreadIDForEngine(EngineCodex); got != "" {
		t.Fatalf("NativeThreadIDForEngine(codex) = %q, want empty", got)
	}

	// Persist interleaved turns across the 3 engine history stores.
	svc.saveLocalHistory(localHistoryNamespaceAntigravity, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-1-agy",
				Status:      "completed",
				StartedAtMs: 1000,
				Items: []TurnItem{
					{ID: "u1", Kind: "user", Text: "First prompt on Antigravity", StartedAtMs: 1000},
					{ID: "a1", Kind: "assistant", Text: "Antigravity answer 1", StartedAtMs: 1050},
				},
			},
			{
				TurnID:      "turn-3-agy",
				Status:      "completed",
				StartedAtMs: 3000,
				Items: []TurnItem{
					{ID: "u3", Kind: "user", Text: "Back to Antigravity", StartedAtMs: 3000},
					{ID: "a3", Kind: "assistant", Text: "Antigravity answer 3", StartedAtMs: 3050},
				},
			},
		},
	})
	svc.saveLocalHistory(localHistoryNamespaceClaude, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-2-claude",
				Status:      "completed",
				StartedAtMs: 2000,
				Items: []TurnItem{
					{ID: "u2", Kind: "user", Text: "Second prompt on Claude", StartedAtMs: 2000},
					{ID: "a2", Kind: "assistant", Text: "Claude answer 2", StartedAtMs: 2050},
				},
			},
		},
	})
	svc.saveLocalHistory(localHistoryNamespaceACP, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "oc-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-4-oc",
				Status:      "completed",
				StartedAtMs: 4000,
				Items: []TurnItem{
					{ID: "u4", Kind: "user", Text: "Fourth prompt on OpenCode", StartedAtMs: 4000},
					{ID: "a4", Kind: "assistant", Text: "OpenCode answer 4", StartedAtMs: 4050},
				},
			},
		},
	})

	hydrated, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	wantOrder := []string{"turn-1-agy", "turn-2-claude", "turn-3-agy", "turn-4-oc"}
	if len(hydrated.Turns) != len(wantOrder) {
		t.Fatalf("HydrateSession turns = %d, want %d: %+v", len(hydrated.Turns), len(wantOrder), hydrated.Turns)
	}
	for i, wantID := range wantOrder {
		if hydrated.Turns[i].TurnID != wantID {
			t.Fatalf("HydrateSession turn[%d] = %q, want %q", i, hydrated.Turns[i].TurnID, wantID)
		}
	}

	// Single-turn lookup must also find turns from earlier engines.
	foundTurn, ok, err := svc.loadSingleHydratedTurn(context.Background(), updated, proj, "turn-2-claude", "a2", 0, 0)
	if err != nil || !ok || foundTurn.TurnID != "turn-2-claude" {
		t.Fatalf("loadSingleHydratedTurn(turn-2-claude) = (%+v, %v, %v), want found", foundTurn, ok, err)
	}

	// ReadThreadHistory reads across all engines, while NeedsThreadReadTool stays pinned per thread
	// (false for threads opened without kong_thread_read, true once opened with it).
	if updated.NeedsThreadReadTool() {
		t.Fatal("expected NeedsThreadReadTool()=false when active thread was bound without kong_thread_read")
	}
	wantTR := true
	updated.OpeningThreadReadTool = &wantTR
	if !updated.NeedsThreadReadTool() {
		t.Fatal("expected NeedsThreadReadTool()=true when OpeningThreadReadTool is true")
	}
	updated.OpeningThreadReadTool = nil
	updated.ProviderThreads[len(updated.ProviderThreads)-1].ThreadReadToolAttached = true
	if !updated.NeedsThreadReadTool() {
		t.Fatal("expected NeedsThreadReadTool()=true when active thread has ThreadReadToolAttached=true")
	}
	readRes, err := svc.ReadThreadHistory(context.Background(), sess.ID, ThreadReadRequest{
		ThreadID: sess.ID,
		View:     "messages",
	})
	if err != nil {
		t.Fatalf("ReadThreadHistory: %v", err)
	}
	if readRes.Thread.TurnCount != 4 || len(readRes.Items) < 8 {
		t.Fatalf("expected ReadThreadHistory across all 4 multi-engine turns (8 messages), got turns=%d items=%d", readRes.Thread.TurnCount, len(readRes.Items))
	}

	// Deleting the multi-engine session cleans up ALL engines' history rows in kong.db.
	if _, err := svc.DeleteSession(context.Background(), sess.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	cleanKey := validSessionHistoryKey(sess.ID)
	for _, engine := range []string{"antigravity", "claude", "acp"} {
		_, _, exists, qErr := svc.db.GetEngineSessionState(engine, cleanKey)
		if qErr != nil || exists {
			t.Fatalf("expected %s history row for %q removed on DeleteSession, exists=%v err=%v", engine, cleanKey, exists, qErr)
		}
	}
}

func TestCrossAgentFallbackHandoffIncludesPortableHistoryAndDeltaOnReturn(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverACP, "acp:antigravity", "", "agy-thr-1", 1000)
		st.MessageCount = 1
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.saveLocalHistory(localHistoryNamespaceAntigravity, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-1",
				Status:      "completed",
				StartedAtMs: 1000,
				Items: []TurnItem{
					{ID: "u1", Kind: "user", Text: "Let us design the widget API", StartedAtMs: 1000},
					{ID: "a1", Kind: "assistant", Text: "Agreed, let us use a streaming endpoint", StartedAtMs: 1050},
				},
			},
		},
	})

	// 1. First switch Antigravity -> Claude (no warm runtime available): fallback carries full_thread_summary!
	claudeProfile := NormalizeExecutionProfile(ExecutionProfile{Driver: DriverClaude, ProviderInstanceID: "claude:default", Model: "claude-opus-4-6"})
	decisionToClaude := svc.switcher.Evaluate(sess, LiveSessionSnapshot{}, TargetTurnConfig{Profile: claudeProfile, Cwd: workspace})
	if decisionToClaude.Kind != TransitionCreateWithHandoff || decisionToClaude.ResumeNativeThreadID != "" {
		t.Fatalf("expected fresh create_with_handoff to Claude, got %+v", decisionToClaude)
	}
	hbToClaude := svc.buildWarmOrFallbackHandoffForSwitch(context.Background(), sess, proj, workspace, "Continue on Claude", TurnOptions{}, decisionToClaude)
	if hbToClaude.Kind != "user_switch" {
		t.Fatalf("handoff kind = %q, want user_switch", hbToClaude.Kind)
	}
	if !strings.Contains(hbToClaude.Instruction, "full_thread_summary") ||
		!strings.Contains(hbToClaude.Instruction, "Let us design the widget API") ||
		!strings.Contains(hbToClaude.Instruction, "streaming endpoint") {
		t.Fatalf("expected fallback handoff instruction to contain portable full conversation history, got:\n%s", hbToClaude.Instruction)
	}

	// 2. Claude completes turn 2, then user switches BACK to Antigravity -> delta_since_target_last_seen!
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverClaude, "claude:default", "", "claude-thr-2", 2000)
		st.UserSelection = claudeProfile
		st.MessageCount = 2
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.saveLocalHistory(localHistoryNamespaceClaude, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-2",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-2",
				Status:      "completed",
				StartedAtMs: 2000,
				Items: []TurnItem{
					{ID: "u2", Kind: "user", Text: "Claude write the auth middleware", StartedAtMs: 2000},
					{ID: "a2", Kind: "assistant", Text: "Auth middleware added in auth.go", StartedAtMs: 2050},
				},
			},
		},
	})

	agyProfile := NormalizeExecutionProfile(ExecutionProfile{Driver: DriverACP, ProviderInstanceID: "acp:antigravity", Model: "gemini-4-neon"})
	decisionBackAgy := svc.switcher.Evaluate(sess, LiveSessionSnapshot{}, TargetTurnConfig{Profile: agyProfile, Cwd: workspace})
	if decisionBackAgy.Kind != TransitionCreateWithHandoff || decisionBackAgy.ResumeNativeThreadID != "agy-thr-1" {
		t.Fatalf("expected return to Antigravity with ResumeNativeThreadID=agy-thr-1, got %+v", decisionBackAgy)
	}
	hbBackAgy := svc.buildWarmOrFallbackHandoffForSwitch(context.Background(), sess, proj, workspace, "Review auth.go", TurnOptions{}, decisionBackAgy)
	if !strings.Contains(hbBackAgy.Instruction, "delta_since_target_last_seen") {
		t.Fatalf("expected delta_since_target_last_seen when returning to Antigravity, got:\n%s", hbBackAgy.Instruction)
	}
	if !strings.Contains(hbBackAgy.Instruction, "Auth middleware added in auth.go") {
		t.Fatalf("expected delta handoff to include Claude's turn 2, got:\n%s", hbBackAgy.Instruction)
	}
	if strings.Contains(hbBackAgy.Instruction, "Let us design the widget API") {
		t.Fatalf("expected delta handoff NOT to replay Antigravity's own turn 1, got:\n%s", hbBackAgy.Instruction)
	}
}

func TestSetSessionSelectionPersistenceAndGuards(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineCodex,
		Model:     "gpt-5.4",
		ReasoningEffort: "medium",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// 1. Untouched empty session allows engine + model + effort update in place (same Session.ID).
	updated, _, err := svc.SetSessionSelection(sess.ID, EngineClaude, "claude-opus-4-6", "high", "")
	if err != nil {
		t.Fatalf("SetSessionSelection on empty session: %v", err)
	}
	if updated.ID != sess.ID || updated.EffectiveEngine() != EngineClaude || updated.UserSelection.Model != "claude-opus-4-6" || updated.UserSelection.Effort != "high" {
		t.Fatalf("unexpected empty-session selection: %+v", updated.UserSelection)
	}

	// 2. Started session: same-engine model/effort persists immediately.
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverClaude, "claude:default", "", "claude-thr-1", 1000)
		st.MessageCount = 1
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	updated, _, err = svc.SetSessionSelection(sess.ID, EngineClaude, "claude-sonnet-4-6", "low", "default")
	if err != nil {
		t.Fatalf("SetSessionSelection same-engine on started session: %v", err)
	}
	if updated.UserSelection.Model != "claude-sonnet-4-6" || updated.UserSelection.Effort != "low" {
		t.Fatalf("expected same-engine selection persisted, got %+v", updated.UserSelection)
	}

	// 3. Started session: cross-engine SetSessionSelection is rejected (must apply on next sent turn).
	if _, _, err := svc.SetSessionSelection(sess.ID, EngineCodex, "gpt-5.4", "high", ""); err == nil {
		t.Fatal("expected error for cross-engine SetSessionSelection on started session")
	}
	cur, _, ok := svc.FindSession(sess.ID)
	if !ok || cur.EffectiveEngine() != EngineClaude || cur.UserSelection.Model != "claude-sonnet-4-6" {
		t.Fatalf("started session must remain untouched after rejected cross-engine set, got %+v", cur.UserSelection)
	}

	// 4. Queued cross-engine turn cannot be steered into an active turn of the old engine.
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.Status = "running"
	})
	if err != nil {
		t.Fatalf("mark running: %v", err)
	}
	enqRes, err := svc.EnqueueTurn(context.Background(), StartTurnOptions{
		SessionID: sess.ID,
		Prompt:    "run this on codex next",
		Engine:    EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil || enqRes.Queued == nil {
		t.Fatalf("EnqueueTurn cross-engine: res=%+v err=%v", enqRes, err)
	}
	if _, steerErr := svc.SteerQueuedTurn(context.Background(), sess.ID, enqRes.Queued.ID); steerErr == nil || !strings.Contains(steerErr.Error(), "cross-engine") {
		t.Fatalf("expected SteerQueuedTurn to reject cross-engine queued turn while busy, got err=%v", steerErr)
	}
}

func TestMultiEngineCoordinatedRevertAndRollback(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", workspace)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	_, _, err = svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverACP, "acp:antigravity", "", "agy-thr-1", 1000)
		st.BindProviderThread(DriverClaude, "claude:default", "", "claude-thr-1", 2000)
		st.BindProviderThread(DriverACP, "acp:opencode", "", "oc-thr-1", 4000)
		st.UserSelection = NormalizeExecutionProfile(ExecutionProfile{
			Driver:             DriverACP,
			ProviderInstanceID: "acp:opencode",
		})
		st.MessageCount = 4
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	svc.saveLocalHistory(localHistoryNamespaceAntigravity, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-1-agy",
				Status:      "completed",
				StartedAtMs: 1000,
				Items:       []TurnItem{{ID: "u1", Kind: "user", Text: "Turn 1", StartedAtMs: 1000}},
			},
			{
				TurnID:      "turn-3-agy",
				Status:      "completed",
				StartedAtMs: 3000,
				Items:       []TurnItem{{ID: "u3", Kind: "user", Text: "Turn 3", StartedAtMs: 3000}},
			},
		},
	})
	svc.saveLocalHistory(localHistoryNamespaceClaude, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "claude-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-2-claude",
				Status:      "completed",
				StartedAtMs: 2000,
				Items:       []TurnItem{{ID: "u2", Kind: "user", Text: "Turn 2", StartedAtMs: 2000}},
			},
		},
	})
	svc.saveLocalHistory(localHistoryNamespaceACP, sess.ID, persistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "oc-thr-1",
		Turns: []HydrateTurn{
			{
				TurnID:      "turn-4-oc",
				Status:      "completed",
				StartedAtMs: 4000,
				Items:       []TurnItem{{ID: "u4", Kind: "user", Text: "Turn 4", StartedAtMs: 4000}},
			},
		},
	})
	svc.EmitSchedulerEvent(sess.ID, SchedulerEventMeta{
		Module:       "switch",
		EventKind:    EventKindProviderSwitch,
		ReasonCode:   "full_thread_summary",
		FromPhase:    EngineAntigravity,
		ToPhase:      EngineClaude,
		TargetTurnID: "turn-2-claude",
		CreatedAtMs:  1999,
	})
	svc.EmitSchedulerEvent(sess.ID, SchedulerEventMeta{
		Module:       "switch",
		EventKind:    EventKindProviderSwitch,
		ReasonCode:   "full_thread_summary",
		FromPhase:    EngineAntigravity,
		ToPhase:      EngineOpenCode,
		TargetTurnID: "turn-4-oc",
		CreatedAtMs:  3999,
	})

	// 1. Rollback 1 turn -> drops turn-4-oc and its provider_switch card, keeping turns 1..3.
	rbRes, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(1): %v", err)
	}
	wantAfterRB := []string{"turn-1-agy", "turn-2-claude", "turn-3-agy"}
	if len(rbRes.Turns) != len(wantAfterRB) {
		t.Fatalf("turns after Rollback(1) = %d, want %d: %+v", len(rbRes.Turns), len(wantAfterRB), rbRes.Turns)
	}
	for i, want := range wantAfterRB {
		if rbRes.Turns[i].TurnID != want {
			t.Fatalf("rbRes.Turns[%d] = %q, want %q", i, rbRes.Turns[i].TurnID, want)
		}
	}
	if len(svc.loadLocalHistory(localHistoryNamespaceACP, sess.ID).Turns) != 0 {
		t.Fatalf("expected OpenCode ACP turns cleared after rollback")
	}

	// 2. Revert before turn-2-claude -> atomically trims BOTH turn-2-claude AND turn-3-agy across engines!
	revRes, err := svc.RevertSession(context.Background(), sess.ID, "turn-2-claude")
	if err != nil {
		t.Fatalf("RevertSession(turn-2-claude): %v", err)
	}
	if len(revRes.Turns) != 1 || revRes.Turns[0].TurnID != "turn-1-agy" {
		t.Fatalf("expected only turn-1-agy after cross-engine revert, got %+v", revRes.Turns)
	}
	if len(svc.loadLocalHistory(localHistoryNamespaceClaude, sess.ID).Turns) != 0 {
		t.Fatalf("expected Claude turns trimmed after cross-engine revert")
	}
	if agyTurns := svc.loadLocalHistory(localHistoryNamespaceAntigravity, sess.ID).Turns; len(agyTurns) != 1 || agyTurns[0].TurnID != "turn-1-agy" {
		t.Fatalf("expected Antigravity turns trimmed to [turn-1-agy], got %+v", agyTurns)
	}
	if evs := svc.loadPersistedSchedulerEvents(sess.ID); len(evs) != 0 {
		t.Fatalf("expected persisted provider_switch events after revert boundary pruned, got %+v", evs)
	}
}

func TestSharedMCPAttachmentPerThreadAndDynamicMCPChange(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Record MCP attachment on Codex thread pt-1, then on another thread pt-2 in the same session.
	svc.recordSharedMCPAttachment("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "orc_exit_plan_mode")
	svc.recordSharedMCPAttachment("sess-1", "agy-thr-2", "http://127.0.0.1:9999/mcp", "tok-1", "orc_enter_plan_mode")

	// Returning to codex-thr-1 with identical endpoint/token/toolsSig must stay attached (0 redundant unsubscribe).
	if !svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "orc_exit_plan_mode") {
		t.Fatal("expected codex-thr-1 to remain attached when endpoint/token/toolsSig are unchanged")
	}

	// Dynamic MCP change (toolsSig changed, e.g. goal_complete added) MUST report not current so thread/unsubscribe runs!
	if svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "goal_complete,orc_exit_plan_mode") {
		t.Fatal("expected isSharedMCPAttached=false when dynamic MCP toolsSig changed")
	}

	// Endpoint or token change MUST also report not current.
	if svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-2", "orc_exit_plan_mode") {
		t.Fatal("expected isSharedMCPAttached=false when MCP token changed")
	}

	// Clearing session attachments drops both threads and cached session token.
	svc.clearSharedMCPAttachment("sess-1")
	if svc.isSharedMCPAttached("sess-1", "codex-thr-1", "http://127.0.0.1:9999/mcp", "tok-1", "orc_exit_plan_mode") {
		t.Fatal("expected isSharedMCPAttached=false after clearSharedMCPAttachment")
	}
	if ep, tok, ok := svc.liveAttachedMCP("sess-1"); ok || ep != "" || tok != "" {
		t.Fatalf("expected liveAttachedMCP cleared, got (%q, %q, %v)", ep, tok, ok)
	}
}
