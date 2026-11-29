//go:build !ios && !android

package antigravity

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAntigravityParityFixesWatchdogModeAndSubagentCorrelation(t *testing.T) {
	// 1. Subagent correlation matches by ToolCallID and expands 1 placeholder into N children.
	svcMem, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
	projMem, _, err := svcMem.AddProject("SubagentMatchRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessMem, _, err := svcMem.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: projMem.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	itemA := agentproto.TurnItem{
		ID:        "call_sub_A",
		Kind:      "subagent",
		Status:    "completed",
		Subagents: []agentproto.SubagentStateMeta{{Role: "Researcher"}},
	}
	itemB := agentproto.TurnItem{
		ID:        "call_sub_B",
		Kind:      "subagent",
		Status:    "completed",
		Subagents: []agentproto.SubagentStateMeta{{Role: "Auditor"}},
	}
	launches := []agentsvc.AntigravitySubagentLaunch{
		{ToolCallID: "call_sub_A", ConversationID: "conv-a-1", Role: "Researcher", Prompt: "A1"},
		{ToolCallID: "call_sub_A", ConversationID: "conv-a-2", Role: "Researcher", Prompt: "A2"},
		{ToolCallID: "call_sub_B", ConversationID: "conv-b-1", Role: "Auditor", Prompt: "B1"},
	}
	used := make(map[string]bool)
	mustAgyDriver(t, svcMem).enrichAntigravitySubagentItem(antigravitySubagentEnrichInput{
		sessionID: sessMem.ID, threadID: "thread-parent", turnID: "turn-1",
		turnStartedAtMs: time.Now().UnixMilli(), terminalStatus: "completed",
		item: &itemA, launches: launches, used: used,
	})
	mustAgyDriver(t, svcMem).enrichAntigravitySubagentItem(antigravitySubagentEnrichInput{
		sessionID: sessMem.ID, threadID: "thread-parent", turnID: "turn-1",
		turnStartedAtMs: time.Now().UnixMilli(), terminalStatus: "completed",
		item: &itemB, launches: launches, used: used,
	})
	if len(itemA.Subagents) != 2 || itemA.Subagents[0].ThreadID != "conv-a-1" || itemA.Subagents[1].ThreadID != "conv-a-2" {
		t.Fatalf("expected itemA to expand and match conv-a-1 + conv-a-2, got %+v", itemA.Subagents)
	}
	if len(itemB.Subagents) != 1 || itemB.Subagents[0].ThreadID != "conv-b-1" {
		t.Fatalf("expected itemB to match conv-b-1 without cursor drift, got %+v", itemB.Subagents)
	}

	// 2. Native mode sync: full-access -> yolo, read-only -> default via resolveAntigravityTargetMode.
	avail := []string{"default", "auto_edit", "yolo"}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeFullAccess, avail); got != "yolo" {
		t.Fatalf("full-access mode = %q, want yolo", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeWorkspaceWrite, avail); got != "auto_edit" {
		t.Fatalf("workspace-write mode = %q, want auto_edit", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeReadOnly, avail); got != "default" {
		t.Fatalf("read-only mode = %q, want default", got)
	}

	// 3. Thread ID safety accepts dots while rejecting path separators and "..".
	if !isSafeAntigravityThreadID("thread.v2-123") {
		t.Fatal("expected single dot in thread ID to be allowed")
	}
	if isSafeAntigravityThreadID("../escape") || isSafeAntigravityThreadID("a/b") {
		t.Fatal("expected path traversal thread IDs to be rejected")
	}

	// 4. Inactivity watchdog pauses while a foreground tool is open, and recycles agyClient on true timeout.
	prevTimeout := agyPromptInactivityTimeout
	prevInterval := agyPromptInactivityCheckInterval
	agyPromptInactivityTimeout = 120 * time.Millisecond
	agyPromptInactivityCheckInterval = 20 * time.Millisecond
	defer func() {
		agyPromptInactivityTimeout = prevTimeout
		agyPromptInactivityCheckInterval = prevInterval
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyWatchdogToolPauseTest",
	}); err != nil {
		t.Fatal(err)
	}

	turnNum := 0
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		turnNum++
		if turnNum == 1 {
			// Open a foreground tool and stay silent for 220ms (> 120ms timeout): must NOT time out!
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_long_fg",
				"title":         "sleep long",
				"kind":          "execute",
				"status":        "in_progress",
			})
			time.Sleep(220 * time.Millisecond)
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_long_fg",
				"status":        "completed",
				"kind":          "execute",
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Long tool completed."},
			})
			return "end_turn", nil
		}
		// Turn 2: genuinely wedged with no open tools -> must time out AND recycle agyClient.
		time.Sleep(500 * time.Millisecond)
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("WatchdogToolRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.Store().FindSession(sess.ID)
			if cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q (err=%q)", want, cur.Status, cur.LastError)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "long tool", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur1 := waitStatus("idle")
	if cur1.LastError != "" {
		t.Fatalf("expected foreground tool to pause inactivity watchdog, got error %q", cur1.LastError)
	}

	// Turn 2: wedged with no tools -> times out and recycles s.agy.rt.client to nil.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "wedged turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur2 := waitStatus("error")
	if !strings.Contains(cur2.LastError, "timed out") {
		t.Fatalf("expected inactivity timeout error, got %q", cur2.LastError)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mustAgyDriver(t, svc).agy.rt.mu.Lock()
		c := mustAgyDriver(t, svc).agy.rt.client
		mustAgyDriver(t, svc).agy.rt.mu.Unlock()
		if c == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	afterClient := mustAgyDriver(t, svc).agy.rt.client
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if afterClient != nil {
		t.Fatal("expected wedged agyClient to be recycled after inactivity timeout")
	}
}

func TestAntigravityInactivityTimeoutRecyclesClientBeforeGoalContinuation(t *testing.T) {
	prevTimeout := agyPromptInactivityTimeout
	prevInterval := agyPromptInactivityCheckInterval
	agyPromptInactivityTimeout = 120 * time.Millisecond
	agyPromptInactivityCheckInterval = 20 * time.Millisecond
	defer func() {
		agyPromptInactivityTimeout = prevTimeout
		agyPromptInactivityCheckInterval = prevInterval
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyWatchdogGoalContinueTest",
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var conns []*mockACPPeerConn
	var prompts []string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
		mu.Lock()
		conns = append(conns, c)
		turnIdx := len(conns)
		var turnText strings.Builder
		for _, b := range blocks {
			if txt, ok := b["text"].(string); ok && txt != "" {
				turnText.WriteString(txt)
			}
		}
		prompts = append(prompts, turnText.String())
		mu.Unlock()
		if turnIdx == 1 {
			// Wedge turn 1 so the inactivity watchdog cancels it.
			time.Sleep(500 * time.Millisecond)
			return "end_turn", nil
		}
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Resumed and completed."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: agentsvc.OrderGoal,
		settledFn: func(_ context.Context, _ *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
			if outcome.Status == "failed" && outcome.IsTransientFault {
				return agentsvc.SettledAction{
					Kind:          agentsvc.SettledContinueTurn,
					Tier:          agentsvc.TierStopGuard,
					GuardPriority: agentsvc.GuardPriorityGoal,
					GuardKey:      "goal",
					StateSeq:      1,
					NextPrompt:    "Resume after timeout",
				}, nil
			}
			return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
		},
	}
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(goalMod)
	svc.SetHookChain(hc)

	proj, _, err := svc.AddProject("WatchdogGoalRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "Finish archive"}
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start archive", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(conns)
		mu.Unlock()
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if n >= 2 && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cur, _, _ := svc.Store().FindSession(sess.ID)
	mu.Lock()
	gotConns := append([]*mockACPPeerConn(nil), conns...)
	gotPrompts := append([]string(nil), prompts...)
	mu.Unlock()
	if cur.Status != "idle" || cur.LastError != "" {
		t.Fatalf("expected goal continuation to complete cleanly on fresh client, got status=%q err=%q turns=%d", cur.Status, cur.LastError, len(gotConns))
	}
	if len(gotConns) < 2 {
		t.Fatalf("expected 2 turns (timed-out + auto-continued), got %d", len(gotConns))
	}
	if gotConns[0] == gotConns[1] {
		t.Fatal("expected wedged ACP client to be recycled BEFORE continuation turn started")
	}
	if len(gotPrompts) < 2 || !strings.Contains(gotPrompts[1], "Resume after timeout") {
		t.Fatalf("expected continuation prompt on turn 2, got %#v", gotPrompts)
	}
	if cur.Schedulers.Goal == nil || cur.Schedulers.Goal.Status != "active" {
		t.Fatalf("expected goal to remain active, got %+v", cur.Schedulers.Goal)
	}
}

func TestAntigravityQueuedTurnWaitsForBackgroundTaskAndDBBusyWakeup(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupDBRecheck := agyOutOfTurnWakeupDBRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 200 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 120 * time.Millisecond
	agyOutOfTurnWakeupDBRecheckInterval = 40 * time.Millisecond
	var dbBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return dbBusy.Load(), true
	}
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupDBRecheckInterval = prevWakeupDBRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyQueueBgTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	var promptsMu sync.Mutex
	var receivedPrompts []string
	turn1Gate := make(chan struct{})
	turn1Entered := make(chan struct{}, 1)

	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		var text string
		for _, blk := range prompt {
			if s, ok := blk["text"].(string); ok {
				text += s
			}
		}
		promptsMu.Lock()
		receivedPrompts = append(receivedPrompts, text)
		callIdx := len(receivedPrompts)
		promptsMu.Unlock()

		switch callIdx {
		case 1:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_q_bg_1",
				"title":         "go test ./...",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "go test ./..."},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Running tests in background."},
			})
			select {
			case turn1Entered <- struct{}{}:
			default:
			}
			<-turn1Gate
		case 2:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Handled queued follow-up."},
			})
		case 3:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_q_bg_3",
				"title":         "go build ./...",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "go build ./..."},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Building in background."},
			})
		case 4:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Handled no-wakeup queued turn."},
			})
		}
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("QueueBgRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	waitStatus := func(want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.Store().FindSession(sess.ID)
			if cur.Status == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
	}
	promptCount := func() int {
		promptsMu.Lock()
		defer promptsMu.Unlock()
		return len(receivedPrompts)
	}

	// 1. Start Turn 1, queue a follow-up while running, then let Turn 1 return end_turn with detached bg tool still running.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start bg test", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	<-turn1Entered
	enqRes, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "queued follow-up 1"})
	if err != nil || enqRes.Dispatched || len(enqRes.QueuedTurns) != 1 {
		t.Fatalf("expected queued follow-up 1 to queue, got res=%+v err=%v", enqRes, err)
	}
	close(turn1Gate)
	waitStatus("idle")

	// Wait briefly and confirm the queued turn did NOT prematurely drain while call_q_bg_1 is still running.
	time.Sleep(60 * time.Millisecond)
	if got := promptCount(); got != 1 {
		t.Fatalf("queued turn drained prematurely while finite detached background task was running: prompts=%d", got)
	}
	if q := svc.QueuedTurns(sess.ID); len(q) != 1 {
		t.Fatalf("expected 1 queued turn held while background task runs, got %d", len(q))
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected activeTurnCountForEngine(antigravity) == 1 while background task runs, got %d", got)
	}
	if cur, _, _ := svc.Store().FindSession(sess.ID); cur.HasUnread {
		t.Fatal("expected HasUnread == false while finite detached background task is still running")
	}

	// 2. Settle call_q_bg_1 while DB reports busy=true -> ActiveTurnCount, activeTurnCountForEngine,
	//    and cross-project agyClient reuse stay held even PAST agyOutOfTurnWakeupGrace!
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	origClient := mustAgyDriver(t, svc).agy.rt.client
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	dbBusy.Store(true)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_q_bg_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "OK\n", "exitCode": 0},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mustAgyDriver(t, svc).agy.rt.mu.Lock()
		detached := len(mustAgyDriver(t, svc).agy.rt.detachedTools[threadID])
		mustAgyDriver(t, svc).agy.rt.mu.Unlock()
		if detached == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(agyOutOfTurnWakeupGrace + 60*time.Millisecond)
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 past wakeup grace while conversation DB reports busy=true, got %d", got)
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected activeTurnCountForEngine(antigravity) == 1 past wakeup grace while DB reports busy=true, got %d", got)
	}
	sameClient, err := mustAgyDriver(t, svc).ensureAntigravityClient(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("ensureAntigravityClient(otherDir) during DB-busy wakeup: %v", err)
	}
	if sameClient != origClient {
		t.Fatal("expected ensureAntigravityClient not to recycle agyClient past wakeup grace while DB reports busy=true")
	}
	if got := promptCount(); got != 1 {
		t.Fatalf("queued turn drained while conversation DB still reported busy=true: prompts=%d", got)
	}

	// 3. Out-of-turn wakeup arrives and settles cleanly -> queued follow-up 1 now drains!
	dbBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Tests passed."},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if promptCount() >= 2 && len(svc.QueuedTurns(sess.ID)) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := promptCount(); got != 2 {
		t.Fatalf("expected queued follow-up 1 to drain after out-of-turn wakeup finished, got prompts=%d", got)
	}
	waitStatus("idle")

	// 4. Turn 3 starts a detached bg task, user queues AFTER end_turn while bg task is active,
	//    then bg task completes with NO out-of-turn wakeup -> queue watcher drains after wakeup grace.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start bg build", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 3: %v", err)
	}
	waitStatus("idle")
	enqRes2, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "queued during bg"})
	if err != nil || enqRes2.Dispatched || len(enqRes2.QueuedTurns) != 1 {
		t.Fatalf("expected EnqueueTurn during detached bg task to queue instead of dispatching, got res=%+v err=%v", enqRes2, err)
	}
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_q_bg_3",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "BUILT\n", "exitCode": 0},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if promptCount() >= 4 && len(svc.QueuedTurns(sess.ID)) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := promptCount(); got != 4 {
		t.Fatalf("expected queued turn to drain after wakeup grace with no out-of-turn wakeup, got prompts=%d", got)
	}
	waitStatus("idle")
}


func TestAntigravityDetachedToolSettlePromotesBusyWakeupWithoutIdleDrop(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 200 * time.Millisecond
	var dbBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return dbBusy.Load(), true
	}
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	type indexState struct {
		status string
		bg     int
		unread bool
	}
	var statesMu sync.Mutex
	var states []indexState
	var recording atomic.Bool

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityServiceWithIndex(t, peer, nil, func(snap agentproto.IndexSnapshot) {
		if !recording.Load() {
			return
		}
		for _, s := range snap.Sessions {
			statesMu.Lock()
			states = append(states, indexState{
				status: s.Status,
				bg:     s.BackgroundTaskCount,
				unread: s.HasUnread,
			})
			statesMu.Unlock()
		}
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyNoFlickerTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_bg_handoff_1",
			"title":         "go test .",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "go test ."},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Running tests in background."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("NoFlickerRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.Store().FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	recording.Store(true)
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run tests", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	waitStatus("idle")
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected BackgroundTaskCount=1 after turn 1 completed with detached tool, got %+v", idx.Sessions)
	}

	// Simulate the Antigravity DB already having the wakeup SYSTEM_MESSAGE / active PLANNER_RESPONSE
	// when tool_call_update(completed) arrives, before the first ACP output chunk of the wakeup arrives.
	dbBusy.Store(true)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_bg_handoff_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "PASS\n", "exitCode": 0},
	})

	// Must transition directly to running with BackgroundTaskCount=0 without dropping into idle+bg=0.
	waitStatus("running")
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 0 {
		t.Fatalf("expected BackgroundTaskCount=0 once promoted to running, got %+v", idx.Sessions)
	}

	statesMu.Lock()
	snapshotStates := append([]indexState(nil), states...)
	statesMu.Unlock()
	for i, st := range snapshotStates {
		if st.status != "running" && st.bg == 0 {
			t.Fatalf("observed transient non-active index state #%d during handoff (status=%q bg=%d), full=%+v", i, st.status, st.bg, snapshotStates)
		}
	}

	// Now let the wakeup emit its response and settle cleanly.
	dbBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "All tests passed."},
	})
	settled := waitStatus("idle")
	if !settled.HasUnread {
		t.Fatal("expected settled out-of-turn wakeup response to mark session unread")
	}

	// Also verify an empty out-of-turn probe (dbBusy flips back to false with zero ACP items) does not set HasUnread.
	statesMu.Lock()
	states = nil
	statesMu.Unlock()
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.HasUnread = false
	}); err != nil {
		t.Fatalf("reset HasUnread: %v", err)
	}
	dbBusy.Store(true)
	if opened := mustAgyDriver(t, svc).ensureAntigravityOutOfTurnState(threadID); opened == nil {
		t.Fatal("expected ensureAntigravityOutOfTurnState to open")
	}
	waitStatus("running")
	dbBusy.Store(false)
	settledEmpty := waitStatus("idle")
	if settledEmpty.HasUnread {
		t.Fatal("expected empty out-of-turn probe with zero items not to set HasUnread=true")
	}
}

func TestAntigravityDetachedToolSettleDelayedDBBusyNeverDropsActiveWork(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevWakeupDBRecheck := agyOutOfTurnWakeupDBRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 260 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 30 * time.Millisecond
	agyOutOfTurnWakeupDBRecheckInterval = 40 * time.Millisecond
	var dbBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		if dbBusy.Load() {
			return true, true
		}
		return false, false
	}
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnWakeupDBRecheckInterval = prevWakeupDBRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	type indexState struct {
		status        string
		bg            int
		wakeupPending bool
		turnStarted   bool
	}
	var statesMu sync.Mutex
	var states []indexState
	var recording atomic.Bool
	var watchCleared atomic.Bool
	clearedCh := make(chan struct{}, 1)

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityServiceWithIndex(t, peer, nil, func(snap agentproto.IndexSnapshot) {
		for _, s := range snap.Sessions {
			if recording.Load() {
				statesMu.Lock()
				states = append(states, indexState{
					status:        s.Status,
					bg:            s.BackgroundTaskCount,
					wakeupPending: s.BackgroundWakeupPending,
					turnStarted:   s.TurnStartedAt != nil && *s.TurnStartedAt > 0,
				})
				statesMu.Unlock()
			}
			if watchCleared.Load() && s.Status == "idle" && s.BackgroundTaskCount == 0 && !s.BackgroundWakeupPending {
				select {
				case clearedCh <- struct{}{}:
				default:
				}
			}
		}
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyDelayedWakeupTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	turnNum := 0
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		turnNum++
		peerConn = c
		threadID = sessionID
		toolID := fmt.Sprintf("call_sched_%d", turnNum)
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    toolID,
			"title":         "Run schedule",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"DurationSeconds": 15, "Prompt": "check status"},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Waiting for scheduled timer."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("DelayedWakeupRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.Store().FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	// 1. Start turn 1 with detached schedule tool; DB is NOT busy yet when tool_call_update(completed) arrives.
	recording.Store(true)
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "schedule check", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	waitStatus("idle")
	idx := svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 || idx.Sessions[0].TurnStartedAt == nil {
		t.Fatalf("expected BackgroundTaskCount=1 with TurnStartedAt after turn 1, got %+v", idx.Sessions)
	}
	turn1Start := *idx.Sessions[0].TurnStartedAt

	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_sched_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "timer fired\n", "exitCode": 0},
	})

	// BackgroundTaskCount drops to 0 immediately, while BackgroundWakeupPending keeps the session active!
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		curIdx := svc.Index()
		if len(curIdx.Sessions) == 1 && curIdx.Sessions[0].BackgroundTaskCount == 0 && curIdx.Sessions[0].BackgroundWakeupPending {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	curIdx := svc.Index()
	if len(curIdx.Sessions) != 1 || curIdx.Sessions[0].BackgroundTaskCount != 0 || !curIdx.Sessions[0].BackgroundWakeupPending {
		t.Fatalf("expected BackgroundTaskCount=0 and BackgroundWakeupPending=true before DB commits wakeup, got %+v", curIdx.Sessions)
	}
	if curIdx.Sessions[0].TurnStartedAt == nil || *curIdx.Sessions[0].TurnStartedAt != turn1Start {
		t.Fatalf("expected TurnStartedAt=%d preserved during BackgroundWakeupPending, got %+v", turn1Start, curIdx.Sessions[0].TurnStartedAt)
	}

	// Simulate Antigravity committing the wakeup SYSTEM_MESSAGE / PLANNER_RESPONSE to SQLite 40ms later
	// (still before any ACP output chunk arrives). The watcher must promote directly to running!
	time.Sleep(40 * time.Millisecond)
	dbBusy.Store(true)
	waitStatus("running")
	promotedIdx := svc.Index()
	if len(promotedIdx.Sessions) != 1 || promotedIdx.Sessions[0].Status != "running" || promotedIdx.Sessions[0].BackgroundWakeupPending {
		t.Fatalf("expected watcher to promote directly to Status=running with BackgroundWakeupPending=false, got %+v", promotedIdx.Sessions)
	}
	if promotedIdx.Sessions[0].TurnStartedAt == nil || *promotedIdx.Sessions[0].TurnStartedAt != turn1Start {
		t.Fatalf("expected TurnStartedAt=%d preserved after watcher promotion, got %+v", turn1Start, promotedIdx.Sessions[0].TurnStartedAt)
	}

	// Assert ZERO intermediate index snapshots dropped out of active work (running / bg>0 / wakeupPending).
	statesMu.Lock()
	snapshotStates := append([]indexState(nil), states...)
	statesMu.Unlock()
	for i, st := range snapshotStates {
		if st.status != "running" && st.bg == 0 && !st.wakeupPending {
			t.Fatalf("observed transient non-active index state #%d during delayed wakeup handoff: %+v (all=%+v)", i, st, snapshotStates)
		}
	}

	// Let the wakeup turn finish cleanly.
	recording.Store(false)
	dbBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Timer handled."},
	})
	waitStatus("idle")

	// 2. Silent detached tool with NO subsequent wakeup: BackgroundWakeupPending must auto-clear
	//    and emit an index update once agyOutOfTurnWakeupGrace elapses.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "silent bg", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	waitStatus("idle")
	watchCleared.Store(true)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_sched_2",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "done\n", "exitCode": 0},
	})
	select {
	case <-clearedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected silent pendingWakeup to auto-clear and broadcast index update, got %+v", svc.Index().Sessions)
	}
	finalIdx := svc.Index()
	if len(finalIdx.Sessions) != 1 || finalIdx.Sessions[0].BackgroundWakeupPending || finalIdx.Sessions[0].TurnStartedAt != nil {
		t.Fatalf("expected BackgroundWakeupPending=false and nil TurnStartedAt after grace expiry, got %+v", finalIdx.Sessions)
	}
}


