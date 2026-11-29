//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAntigravityPromptInactivityTimeoutAndPause(t *testing.T) {
	origTimeout := agyPromptInactivityTimeout
	origInterval := agyPromptInactivityCheckInterval
	agyPromptInactivityTimeout = 140 * time.Millisecond
	agyPromptInactivityCheckInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		agyPromptInactivityTimeout = origTimeout
		agyPromptInactivityCheckInterval = origInterval
	})

	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)
	ctx := context.Background()

	mod := &agyMockSettledModule{
		nextAction: agentsvc.SettledAction{Kind: agentsvc.SettledLetRest},
	}
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mod)
	svc.SetHookChain(hc)

	proj, _, err := svc.AddProject("WatchdogRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Watchdog Session",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "plan"}
	}); err != nil {
		t.Fatal(err)
	}

	// Case 1: Silent stall triggers inactivity timeout -> failed + IsTransientFault=true.
	releaseStall := make(chan struct{})
	t.Cleanup(func() { close(releaseStall) })
	peer.promptHandler = func(_ *mockACPPeerConn, _ string, _ []map[string]any) (string, error) {
		select {
		case <-releaseStall:
		case <-time.After(3 * time.Second):
		}
		return "cancelled", nil
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Stall please", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions stall: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mod.mu.Lock()
		n := len(mod.settled)
		mod.mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mod.mu.Lock()
	if len(mod.settled) < 1 {
		mod.mu.Unlock()
		t.Fatal("expected inactivity timeout to settle turn")
	}
	stallOut := mod.settled[0]
	mod.mu.Unlock()
	if stallOut.Status != "failed" || !stallOut.IsTransientFault || !strings.Contains(stallOut.ErrorText, "timed out") {
		t.Fatalf("unexpected inactivity timeout outcome: %+v", stallOut)
	}

	// Case 2: Pending approval pauses the inactivity watchdog (> 2x timeout) and completes cleanly.
	sess2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Watchdog Approval Pause",
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}

	peer.mu.Lock()
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		if _, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "perm-pause-1",
				"title":      "Run echo ok",
				"kind":       "execute",
				"rawInput":   map[string]any{"CommandLine": "echo ok"},
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject_once", "name": "Reject", "kind": "reject_once"},
			},
		}); err != nil {
			return "", err
		}
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Approved and done."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	if _, _, err := svc.StartTurnWithOptions(ctx, sess2.ID, "Need approval", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions approval: %v", err)
	}

	// Wait for pending request to appear, hold it open longer than agyPromptInactivityTimeout, then approve.
	var reqID string
	reqDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(reqDeadline) {
		for _, r := range svc.PendingRequests(sess2.ID) {
			reqID = r.ID
			break
		}
		if reqID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("expected pending permission request for approval pause test")
	}
	time.Sleep(240 * time.Millisecond)
	if err := svc.RespondRequest(ctx, sess2.ID, reqID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}

	deadline2 := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline2) {
		cur, _, ok := svc.FindSession(sess2.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cur2, _, _ := svc.FindSession(sess2.ID)
	if cur2.Status != "idle" || cur2.LastError != "" {
		t.Fatalf("expected approval-paused turn to complete cleanly, got status=%q err=%q", cur2.Status, cur2.LastError)
	}
}

func TestAntigravityInspectOutcomePropagatesFaultFlags(t *testing.T) {
	origInspect := inspectAntigravityTurnOutcomeFn
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		return &agentsvc.AntigravityTurnErrorOutcome{
			Class:     "usage_limit",
			Code:      "QUOTA_EXHAUSTED",
			Message:   "Quota exhausted; try again later.",
			Retryable: true,
		}
	}
	t.Cleanup(func() {
		inspectAntigravityTurnOutcomeFn = origInspect
	})

	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)
	ctx := context.Background()

	mod := &agyMockSettledModule{
		nextAction: agentsvc.SettledAction{Kind: agentsvc.SettledLetRest},
	}
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mod)
	svc.SetHookChain(hc)

	proj, _, err := svc.AddProject("InspectFaultRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Inspect Fault Session",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Orchestrator = &agentproto.OrchestratorState{Enabled: true, Phase: "plan"}
	}); err != nil {
		t.Fatal(err)
	}

	peer.promptHandler = func(_ *mockACPPeerConn, _ string, _ []map[string]any) (string, error) {
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Trigger hidden quota error", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mod.mu.Lock()
		n := len(mod.settled)
		mod.mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mod.mu.Lock()
	if len(mod.settled) != 1 {
		mod.mu.Unlock()
		t.Fatalf("expected 1 settled callback, got %d", len(mod.settled))
	}
	out := mod.settled[0]
	mod.mu.Unlock()
	if out.Status != "failed" || !out.IsRateLimited || !out.IsTransientFault {
		t.Fatalf("expected failed + IsRateLimited + IsTransientFault from InspectAntigravityTurnOutcome, got %+v", out)
	}
}

func TestAntigravityContinueImmediatelyAfterServiceRestart(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	firstPrompt := make(chan struct{})
	resumedThread := make(chan string, 1)
	var promptCalls atomic.Int32
	peer.promptHandler = func(conn *mockACPPeerConn, threadID string, _ []map[string]any) (string, error) {
		if promptCalls.Add(1) == 1 {
			conn.sendUpdate(threadID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Partial reply"},
			})
			close(firstPrompt)
			<-conn.done
		}
		return "end_turn", nil
	}
	peer.loadHandler = func(_ *mockACPPeerConn, threadID string) { resumedThread <- threadID }

	project, _, err := svc.AddProject("Restart", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: project.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	started, turnID, err := svc.StartTurnWithOptions(ctx, session.ID, "Start work", agentproto.TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstPrompt:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	completed := make(chan agentproto.SessionEvent, 1)
	restarted, err := agentsvc.New(agentsvc.Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.SessionID == session.ID && ev.Type == "turn_completed" {
				completed <- ev
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	drvRestarted := NewDriver(Options{Service: restarted, ConnFactory: peer.factory()})
	restarted.RegisterDriver(drvRestarted)
	defer func() {
		_ = drvRestarted.Close()
		_ = restarted.Close()
	}()
	recovered, _, ok := restarted.FindSession(session.ID)
	if !ok || recovered.Status != "interrupted" || !recovered.InterruptedByRestart || recovered.LastError != "" {
		t.Fatalf("recovered session: status=%q restart=%v error=%q", recovered.Status, recovered.InterruptedByRestart, recovered.LastError)
	}
	_, continuedTurnID, err := restarted.StartTurnWithOptions(ctx, session.ID, "continue", agentproto.TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case threadID := <-resumedThread:
		if threadID != started.ActiveNativeThreadID() {
			t.Fatalf("resumed thread %q, want %q", threadID, started.ActiveNativeThreadID())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case ev := <-completed:
		if ev.TurnID != continuedTurnID || ev.Status != "completed" || ev.Error != "" {
			t.Fatalf("continue did not complete: %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	history := restarted.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, session.ID)
	if len(history.Turns) != 2 {
		t.Fatalf("history has %d turns, want 2", len(history.Turns))
	}
	interrupted := history.Turns[0]
	if interrupted.TurnID != turnID || interrupted.Status != "interrupted" || interrupted.ErrorMessage != "" ||
		!slices.ContainsFunc(interrupted.Items, func(item agentproto.TurnItem) bool { return item.Text == "Partial reply" }) {
		t.Fatalf("shutdown did not preserve the interrupted turn: %+v", interrupted)
	}
	if got := promptCalls.Load(); got != 2 {
		t.Fatalf("session/prompt called %d times, want 2", got)
	}
}

func TestAntigravityRestartPreservesPendingApprovalExclusion(t *testing.T) {
	peer := newMockACPPeer(t)
	approvalOpened := make(chan struct{}, 1)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "request_opened" {
			approvalOpened <- struct{}{}
		}
	})
	writeMockAntigravityToken(t, stateDir)
	peer.promptHandler = func(conn *mockACPPeerConn, threadID string, _ []map[string]any) (string, error) {
		_, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": threadID,
			"toolCall":  map[string]any{"toolCallId": "cmd", "title": "Run a command", "kind": "execute"},
			"options": []map[string]any{
				{"optionId": "allow", "kind": "allow_once"},
				{"optionId": "deny", "kind": "reject_once"},
			},
		})
		return "end_turn", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	project, _, err := svc.AddProject("Pending approval", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   project.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, session.ID, "Use a tool", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-approvalOpened:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	checkBackgroundRestartFromDisk(t, svc, session.ID, "interrupted", false)
}

func TestAntigravityAutoResumeAndBrokenThreadRecovery(t *testing.T) {
	origInspect := inspectAntigravityTurnOutcomeFn
	origBackoff := agyAutoResumeBackoff
	agyAutoResumeBackoff = 0
	t.Cleanup(func() {
		inspectAntigravityTurnOutcomeFn = origInspect
		agyAutoResumeBackoff = origBackoff
	})

	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)
	ctx := context.Background()

	proj, _, err := svc.AddProject("AutoResumeRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(sessionID string, want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.FindSession(sessionID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.FindSession(sessionID)
		t.Fatalf("timed out waiting for session %s status=%q, got status=%q err=%q", sessionID, want, cur.Status, cur.LastError)
		return cur
	}

	// Case 1: Mid-turn 401 UNAUTHENTICATED triggers one automatic "continue" prompt and succeeds cleanly.
	var promptCalls atomic.Int32
	var secondPromptText string
	var promptMu sync.Mutex
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
		n := promptCalls.Add(1)
		if n == 2 && len(blocks) > 0 {
			if txt, ok := blocks[0]["text"].(string); ok {
				promptMu.Lock()
				secondPromptText = txt
				promptMu.Unlock()
			}
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Resumed cleanly after 401."},
			})
		}
		return "end_turn", nil
	}
	var inspectCalls atomic.Int32
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		if inspectCalls.Add(1) == 1 {
			return &agentsvc.AntigravityTurnErrorOutcome{
				Class:        "provider_error",
				Code:         "UNAUTHENTICATED",
				Message:      "UNAUTHENTICATED (code 401): Request had invalid authentication credentials.",
				Retryable:    true,
				ReachedModel: true,
				ResumePrompt: "continue",
			}
		}
		return nil
	}

	sess1, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Auto Resume 401",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess1.ID, "Long task crossing OAuth refresh", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	cur1 := waitStatus(sess1.ID, "idle")
	if cur1.LastError != "" {
		t.Fatalf("expected empty LastError after auto-resume recovery, got %q", cur1.LastError)
	}
	if got := promptCalls.Load(); got != 2 {
		t.Fatalf("expected 2 session/prompt calls (initial + 1 auto-resume), got %d", got)
	}
	promptMu.Lock()
	gotSecond := secondPromptText
	promptMu.Unlock()
	if gotSecond != "continue" {
		t.Fatalf("expected second prompt text %q, got %q", "continue", gotSecond)
	}

	// Case 2: Repeated mid-turn error fails after at most 1 automatic retry (never loops).
	promptCalls.Store(0)
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		return &agentsvc.AntigravityTurnErrorOutcome{
			Class:        "provider_error",
			Code:         "UNAUTHENTICATED",
			Message:      "UNAUTHENTICATED (code 401): still failing",
			Retryable:    true,
			ReachedModel: true,
			ResumePrompt: "continue",
		}
	}
	sess2, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Auto Resume Cap",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess2.ID, "Persistent 401", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	cur2 := waitStatus(sess2.ID, "error")
	if got := promptCalls.Load(); got != 2 {
		t.Fatalf("expected auto-resume to be capped at 2 total prompt calls, got %d", got)
	}
	if cur2.LastError != "UNAUTHENTICATED (code 401): still failing" {
		t.Fatalf("unexpected LastError after exhausted auto-resume: %q", cur2.LastError)
	}

	// Case 3: INVALID_THINKING_SIGNATURE (ThreadBroken=true) clears native thread and stages portable history handoff.
	promptCalls.Store(0)
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		return &agentsvc.AntigravityTurnErrorOutcome{
			Class:        "provider_error",
			Code:         "INVALID_THINKING_SIGNATURE",
			Message:      "Antigravity's saved conversation can no longer be sent to the model. The next message starts a fresh Antigravity session with this thread's context.",
			Retryable:    true,
			ThreadBroken: true,
		}
	}
	sess3, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Broken Thread Recovery",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess3.ID, "Trigger invalid thinking signature", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	cur3 := waitStatus(sess3.ID, "error")
	if got := promptCalls.Load(); got != 1 {
		t.Fatalf("expected ThreadBroken not to inline-retry on poisoned thread, got %d calls", got)
	}
	if cur3.ActiveNativeThreadID() != "" {
		t.Fatalf("expected active native thread to be cleared on ThreadBroken, got %q", cur3.ActiveNativeThreadID())
	}
	if cur3.SideChat == nil || cur3.SideChat.ContextDelivered || strings.TrimSpace(cur3.SideChat.ContextDigest) == "" {
		t.Fatalf("expected portable history digest staged with ContextDelivered=false, got %+v", cur3.SideChat)
	}

	// Case 4: Out-of-turn wakeup hitting 401 UNAUTHENTICATED auto-resumes once with "continue" and completes cleanly.
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	agyOutOfTurnPostAnswerSettleDelay = 25 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 25 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 15 * time.Millisecond
	t.Cleanup(func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
	})

	var ootConn *mockACPPeerConn
	var ootThreadID string
	var ootPromptCalls atomic.Int32
	var ootSecondPrompt string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
		n := ootPromptCalls.Add(1)
		ootConn = c
		ootThreadID = sessionID
		if n == 2 && len(blocks) > 0 {
			if txt, ok := blocks[0]["text"].(string); ok {
				promptMu.Lock()
				ootSecondPrompt = txt
				promptMu.Unlock()
			}
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Out-of-turn resumed cleanly."},
			})
		}
		return "end_turn", nil
	}
	peer.mu.Unlock()

	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		return nil
	}
	sess4, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Out Of Turn Auto Resume 401",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess4.ID, "Initial prompt", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	waitStatus(sess4.ID, "idle")

	var ootInspectCalls atomic.Int32
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		if ootInspectCalls.Add(1) == 1 {
			return &agentsvc.AntigravityTurnErrorOutcome{
				Class:        "provider_error",
				Code:         "UNAUTHENTICATED",
				Message:      "UNAUTHENTICATED (code 401): token expired during wakeup",
				Retryable:    false,
				ReachedModel: false,
			}
		}
		return nil
	}
	// Trigger an out-of-turn wakeup notification from the mock ACP server.
	ootConn.sendUpdate(ootThreadID, map[string]any{
		"sessionUpdate": "agent_thought_chunk",
		"content":       map[string]any{"type": "text", "text": "Background command finished, continuing..."},
	})
	deadlineOOT := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadlineOOT) {
		if ootPromptCalls.Load() >= 2 {
			cur, _, ok := svc.FindSession(sess4.ID)
			if ok && cur.Status == "idle" {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	cur4, _, _ := svc.FindSession(sess4.ID)
	if cur4.Status != "idle" || cur4.LastError != "" || ootPromptCalls.Load() != 2 {
		t.Fatalf("expected out-of-turn 401 to auto-resume cleanly, got status=%q err=%q promptCalls=%d", cur4.Status, cur4.LastError, ootPromptCalls.Load())
	}
	promptMu.Lock()
	gotOOTSecond := ootSecondPrompt
	promptMu.Unlock()
	if gotOOTSecond != "continue" {
		t.Fatalf("expected out-of-turn auto-resume prompt %q, got %q", "continue", gotOOTSecond)
	}
}

func TestAntigravityMidTurnHydrateDoesNotDuplicateUserMessageOrLeakEnvelope(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	promptStarted := make(chan string, 1)
	releasePrompt := make(chan struct{})

	rawTranscriptEnvelope := "<USER_REQUEST>\n<kong_instructions>\n## Kong interaction mode: Default\n</kong_instructions>\n\n" +
		"<user_request>\n排查下 为什么每次更新Kong Server后 每次都会弹授权\n</user_request>" +
		"<runtime_info>In case you're asked: you are running in Kong.</runtime_info>\n</USER_REQUEST>\n" +
		"<ADDITIONAL_METADATA>\nThe current local time is: 2026-11-21T11:22:01+08:00.\n</ADDITIONAL_METADATA>\n" +
		"<USER_SETTINGS_CHANGE>\nThe user changed setting Model Selection.\n</USER_SETTINGS_CHANGE>"

	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyMidTurnHydrateTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		// Simulate agy writing its live brain/<threadID>/.system_generated/logs/transcript.jsonl mid-Turn 1!
		logDir := filepath.Join(c.spec.ACPDir, "brain", sessionID, ".system_generated", "logs")
		_ = os.MkdirAll(logDir, 0755)
		line, _ := json.Marshal(map[string]any{
			"step_index": 1,
			"type":       "USER_INPUT",
			"status":     "DONE",
			"created_at": time.Now().UTC().Format(time.RFC3339Nano),
			"content":    rawTranscriptEnvelope,
		})
		_ = os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), append(line, '\n'), 0644)

		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Checking launchd config."},
		})
		select {
		case promptStarted <- sessionID:
		default:
		}
		<-releasePrompt
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Done checking."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("MidTurnRepo", repoDir)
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

	wantPrompt := "排查下 为什么每次更新Kong Server后 每次都会弹授权"
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, wantPrompt, agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	var threadID string
	select {
	case threadID = <-promptStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Turn 1 prompt to start")
	}

	// 1. Mid-Turn 1 HydrateSession MUST NOT scrape transcript.jsonl or duplicate the user message!
	hydMid, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession mid-turn: %v", err)
	}
	if len(hydMid.Turns) != 1 {
		t.Fatalf("expected exactly 1 turn during active Turn 1 hydrate, got %d: %+v", len(hydMid.Turns), hydMid.Turns)
	}
	if strings.HasPrefix(hydMid.Turns[0].TurnID, threadID+"-turn-") {
		t.Fatalf("expected real live Kong turn ID, got synthetic transcript turn %q", hydMid.Turns[0].TurnID)
	}
	if len(hydMid.Turns[0].Items) == 0 || hydMid.Turns[0].Items[0].Text != wantPrompt {
		t.Fatalf("expected clean user text %q mid-turn, got %+v", wantPrompt, hydMid.Turns[0].Items)
	}
	// Disk history must remain empty while Turn 1 is still active (no mid-turn poisoning).
	if histMid := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID); len(histMid.Turns) != 0 {
		t.Fatalf("expected 0 persisted turns while Turn 1 still running, got %d", len(histMid.Turns))
	}

	// Finish Turn 1 and confirm exactly 1 clean turn persisted on disk.
	close(releasePrompt)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	hydDone, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession post-turn: %v", err)
	}
	if len(hydDone.Turns) != 1 || hydDone.Turns[0].Items[0].Text != wantPrompt {
		t.Fatalf("expected exactly 1 clean persisted turn after Turn 1 completes, got %d: %+v", len(hydDone.Turns), hydDone.Turns)
	}

	// 2. Verify StripConversationContext, StripHandoffContext, cleanAntigravityUserPreview,
	//    summarizeSideChatItem, and image-only empty unwrap all strip XML envelopes cleanly.
	if got := agentproto.UnwrapAntigravityTranscriptUserText(rawTranscriptEnvelope); got != wantPrompt {
		t.Fatalf("unwrapAntigravityTranscriptUserText = %q, want %q", got, wantPrompt)
	}
	if got := agentproto.StripConversationContext(rawTranscriptEnvelope, sess); got != wantPrompt {
		t.Fatalf("StripConversationContext = %q, want %q", got, wantPrompt)
	}
	imageOnlyEnvelope := "<USER_REQUEST>\n<kong_instructions>\n## Kong interaction mode: Default\n</kong_instructions>\n\n<user_request>\n</user_request><runtime_info>info</runtime_info>\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe user has uploaded 1 image(s):\n- /tmp/a.png\n</ADDITIONAL_METADATA>"
	if got := agentproto.UnwrapAntigravityTranscriptUserText(imageOnlyEnvelope); got != "" {
		t.Fatalf("expected empty string for image-only wrapped envelope, got %q", got)
	}

	// 3. Verify ForkSession and RollbackSession operate cleanly on unified persisted history.
	stored := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	if len(stored.Turns) != 1 {
		t.Fatalf("expected 1 persisted turn on disk, got %d", len(stored.Turns))
	}
	realTurn := stored.Turns[0]
	forkedSess, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: sess.ID, Title: "Forked Clean"})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forkHist := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, forkedSess.ID); len(forkHist.Turns) != 1 || forkHist.Turns[0].TurnID != realTurn.TurnID {
		t.Fatalf("expected forked session to inherit 1 clean turn, got %+v", forkHist.Turns)
	}
	rbHyd, err := svc.RollbackSession(ctx, forkedSess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if len(rbHyd.Turns) != 0 {
		t.Fatalf("expected rolling back 1 turn to leave 0 turns, got %+v", rbHyd.Turns)
	}
}


func TestAntigravityRollbackCountsUserTurnsAcrossOutOfTurnWakeups(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc, _ := setupIsolatedAntigravityService(t, nil, nil)
	projDir := t.TempDir()
	proj, _, err := svc.AddProject("agy-rb-cont", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Agy Rollback Continuation",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID:  sess.ID,
		TokenUsage: &agentproto.TokenUsageSnapshot{LastTurnTotalTokens: 1200},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-0",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-0", Kind: "user", Text: "First request", Status: "completed"},
					{ID: "a-0", Kind: "assistant", Text: "First reply", Status: "completed"},
				},
			},
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "u-1", Kind: "user", Text: "Second request", Status: "completed"},
					{ID: "a-1", Kind: "assistant", Text: "Running tests...", Status: "completed"},
				},
			},
			{
				TurnID: "turn-2-wakeup",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "a-2", Kind: "assistant", Text: "Tests passed.", Status: "completed"},
				},
			},
			{
				TurnID: "turn-3-wakeup",
				Status: "completed",
				Items: []agentproto.TurnItem{
					{ID: "a-3", Kind: "assistant", Text: "All done.", Status: "completed"},
				},
			},
		},
	})

	rewound, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(1): %v", err)
	}
	if len(rewound.Turns) != 1 || rewound.Turns[0].TurnID != "turn-0" {
		t.Fatalf("expected RollbackSession(1) to remove turn-1 plus its out-of-turn wakeups and leave only turn-0, got %+v", rewound.Turns)
	}
	if rewound.Session.MessageCount != 1 {
		t.Fatalf("expected MessageCount=1 after keeping turn-0, got %d", rewound.Session.MessageCount)
	}

	rewoundAll, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(1) second: %v", err)
	}
	if len(rewoundAll.Turns) != 0 || rewoundAll.Session.MessageCount != 0 || rewoundAll.TokenUsage != nil {
		t.Fatalf("expected full rewind to clear turns, MessageCount, and TokenUsage, got turns=%d msgCount=%d usage=%+v",
			len(rewoundAll.Turns), rewoundAll.Session.MessageCount, rewoundAll.TokenUsage)
	}
}


