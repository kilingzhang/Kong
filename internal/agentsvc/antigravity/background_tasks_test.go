//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAntigravityBackgroundTaskDetachedAndOutOfTurnWakeup(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 200 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) { return false, false }
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var events []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		eventsMu.Lock()
		events = append(events, ev)
		eventsMu.Unlock()
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyBackgroundTaskTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	promptDone := make(chan struct{}, 1)
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Starting long command in background."},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_bg_1",
			"title":         "sleep 20 && echo BG_OK",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "sleep 20 && echo BG_OK"},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "The command is running in the background; waiting for it."},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "usage_update",
			"used":          9698,
			"size":          1048576,
		})
		select {
		case promptDone <- struct{}{}:
		default:
		}
		return "end_turn", nil
	}
	peer.mu.Unlock()

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("BgTaskRepo", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		Model:       "gemini-4-carbon",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	_, turn1ID, err := svc.StartTurnWithOptions(ctx, sess.ID, "run background build", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	var turn1StartedAt int64
	if cur, _, ok := svc.Store().FindSession(sess.ID); !ok || cur.TurnStartedAt == nil || *cur.TurnStartedAt <= 0 {
		t.Fatalf("expected non-zero TurnStartedAt after Turn 1 start, got %+v", cur.TurnStartedAt)
	} else {
		turn1StartedAt = *cur.TurnStartedAt
	}
	<-promptDone

	// Wait for Turn 1 to finish while call_bg_1 stays detached & running.
	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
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
	waitStatus("idle")

	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].TurnStartedAt == nil || *idx.Sessions[0].TurnStartedAt != turn1StartedAt {
		t.Fatalf("expected Index TurnStartedAt=%d preserved while detached bg task runs, got %+v", turn1StartedAt, idx.Sessions)
	}

	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd1.Turns) != 1 {
		t.Fatalf("HydrateSession after Turn 1 = (%d turns, %v)", len(hyd1.Turns), err)
	}
	if hyd1.Session.TurnStartedAt == nil || *hyd1.Session.TurnStartedAt != turn1StartedAt {
		t.Fatalf("expected HydrateSession TurnStartedAt=%d preserved while detached bg task runs, got %+v", turn1StartedAt, hyd1.Session.TurnStartedAt)
	}
	var bgItem *agentproto.TurnItem
	for i := range hyd1.Turns[0].Items {
		if hyd1.Turns[0].Items[i].ID == "call_bg_1" {
			bgItem = &hyd1.Turns[0].Items[i]
			break
		}
	}
	if bgItem == nil || bgItem.Status != "running" {
		t.Fatalf("expected detached background tool call_bg_1 to remain status=running after end_turn, got %+v", bgItem)
	}

	// Out-of-turn Phase 1: background tool completes and updates Turn 1 in place.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_bg_1",
		"status":        "completed",
		"title":         "sleep 20 && echo BG_OK",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "BG_OK\n", "exitCode": 0},
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
		if len(h.Turns) == 1 {
			settled := false
			for _, it := range h.Turns[0].Items {
				if it.ID == "call_bg_1" && it.Status == "completed" && it.Output == "BG_OK\n" {
					settled = true
				}
			}
			if settled {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	hAfterBG := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	foundSettledBG := false
	for _, it := range hAfterBG.Turns[0].Items {
		if it.ID == "call_bg_1" && it.Status == "completed" && it.Output == "BG_OK\n" {
			foundSettledBG = true
		}
	}
	if !foundSettledBG {
		t.Fatalf("expected call_bg_1 updated in place on Turn 1, got %+v", hAfterBG.Turns[0].Items)
	}
	// Verify detached tool completion emitted item_completed against Turn 1's ID.
	eventsMu.Lock()
	sawDetachedEvent := false
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.TurnID == turn1ID && ev.ItemID == "call_bg_1" && ev.Item != nil && ev.Item.Output == "BG_OK\n" {
			sawDetachedEvent = true
			break
		}
	}
	eventsMu.Unlock()
	if !sawDetachedEvent {
		t.Fatal("expected item_completed event for detached background tool call_bg_1 on turn 1")
	}

	// Out-of-turn Phase 2: agy wakes up the model, streams thought + follow-up command requiring permission + final reply.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_thought_chunk",
		"content":       map[string]any{"type": "text", "text": "Background finished; running follow-up command."},
	})
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "call_followup_1",
		"title":         "echo FOLLOWUP_OK",
		"kind":          "execute",
		"status":        "in_progress",
		"rawInput":      map[string]any{"CommandLine": "echo FOLLOWUP_OK"},
	})
	outSess := waitStatus("running")
	if outSess.TurnStartedAt == nil || *outSess.TurnStartedAt != turn1StartedAt {
		t.Fatalf("expected out-of-turn wakeup to preserve TurnStartedAt=%d, got %+v", turn1StartedAt, outSess.TurnStartedAt)
	}

	// Send an out-of-turn permission request; verify PendingRequest gets a non-empty continuation TurnID and keeps turn open until answered.
	permDone := make(chan json.RawMessage, 1)
	go func() {
		raw, err := peerConn.callClient("session/request_permission", map[string]any{
			"sessionId": threadID,
			"toolCall": map[string]any{
				"toolCallId": "call_followup_1",
				"title":      "echo FOLLOWUP_OK",
				"kind":       "execute",
				"status":     "pending",
				"rawInput":   map[string]any{"CommandLine": "echo FOLLOWUP_OK"},
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject_once", "name": "Deny", "kind": "reject_once"},
			},
		})
		if err == nil {
			permDone <- raw
		}
	}()

	var pendingReq agentproto.PendingRequest
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		reqs := svc.PendingRequests(sess.ID)
		if len(reqs) > 0 {
			pendingReq = reqs[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pendingReq.ID == "" {
		t.Fatal("expected out-of-turn pending permission request")
	}
	if pendingReq.TurnID == "" || pendingReq.TurnID == turn1ID {
		t.Fatalf("expected out-of-turn pending request to carry continuation turn ID, got %q (turn1=%q)", pendingReq.TurnID, turn1ID)
	}
	if err := svc.RespondRequest(ctx, sess.ID, pendingReq.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	select {
	case raw := <-permDone:
		if !strings.Contains(string(raw), "allow_once") {
			t.Fatalf("expected allow_once outcome, got %s", string(raw))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for permission reply")
	}

	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_followup_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "FOLLOWUP_OK\n", "exitCode": 0},
	})
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "BG_LONG_WAKEUP_OK"},
	})
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "usage_update",
		"used":          10236,
		"size":          1048576,
	})

	// Continuation turn must settle cleanly back to idle and persist as Turn 2 with no fake user bubble.
	finalSess := waitStatus("idle")
	if !finalSess.HasUnread {
		t.Fatal("expected settled out-of-turn wakeup to mark session unread")
	}
	for _, s := range svc.Index().Sessions {
		if s.ID == sess.ID && s.TurnStartedAt != nil {
			t.Fatalf("expected TurnStartedAt cleared, got %v", *s.TurnStartedAt)
		}
	}

	hydFinal, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession final: %v", err)
	}
	if len(hydFinal.Turns) != 2 {
		t.Fatalf("expected 2 persisted turns (Turn 1 + out-of-turn wakeup Turn 2), got %d: %+v", len(hydFinal.Turns), hydFinal.Turns)
	}
	turn2 := hydFinal.Turns[1]
	if turn2.TurnID != pendingReq.TurnID || turn2.Status != "completed" {
		t.Fatalf("unexpected Turn 2 metadata: %+v", turn2)
	}
	var sawUser, sawFollowup, sawFinalMsg bool
	for _, it := range turn2.Items {
		if it.Kind == "user" {
			sawUser = true
		}
		if it.ID == "call_followup_1" && it.Status == "completed" && it.Output == "FOLLOWUP_OK\n" {
			sawFollowup = true
		}
		if it.Kind == "assistant" && it.Text == "BG_LONG_WAKEUP_OK" {
			sawFinalMsg = true
		}
	}
	if sawUser {
		t.Fatalf("continuation turn must not invent a synthetic user item: %+v", turn2.Items)
	}
	if !sawFollowup || !sawFinalMsg {
		t.Fatalf("expected follow-up tool and final reply in Turn 2, got %+v", turn2.Items)
	}
}

func TestAntigravitySessionLoadReplayDoesNotTriggerOutOfTurnWakeup(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	defer func() { agyOutOfTurnPostAnswerSettleDelay = prevPost }()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyLoadReplayFenceTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	peer.mu.Lock()
	peer.initCapabilities = map[string]any{
		"loadSession":         true,
		"sessionCapabilities": map[string]any{"list": map[string]any{}}, // force session/load instead of session/resume
	}
	peer.loadHandler = func(c *mockACPPeerConn, sessionID string) {
		// Replay historical chunks before replying to session/load.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Historical thought replay"},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Historical answer replay"},
		})
	}
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Fresh turn reply"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("LoadReplayRepo", repoDir)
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
	// Pre-bind an existing thread ID so StartTurn calls session/load first.
	_, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", st.UserSelection.ServerID, "existing-thread-1", time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "new prompt after load", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 {
		t.Fatalf("session/load history replay must not create a spurious out-of-turn turn, got %d turns: %+v", len(hyd.Turns), hyd.Turns)
	}
}

func TestAntigravityOutOfTurnSupersededByNewUserTurn(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	agyOutOfTurnPostAnswerSettleDelay = 5 * time.Second
	agyOutOfTurnNoAnswerSettleDelay = 5 * time.Second
	agyOutOfTurnBusyRecheckInterval = 50 * time.Millisecond
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSySupersedeTest",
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
		reply := "Turn 1 reply"
		if turnNum == 2 {
			reply = "Turn 3 user reply"
		}
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": reply},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("SupersedeRepo", repoDir)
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

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "first prompt", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Trigger an out-of-turn wakeup that is still streaming when the user sends a new prompt.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Out-of-turn partial progress"},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "follow-up from user", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 2 while out-of-turn active: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 3 {
		t.Fatalf("expected 3 persisted turns (user 1, superseded out-of-turn 2, user 3), got %d: %+v", len(hyd.Turns), hyd.Turns)
	}
	if hyd.Turns[1].Items[0].Text != "Out-of-turn partial progress" {
		t.Fatalf("expected out-of-turn progress preserved in Turn 2, got %+v", hyd.Turns[1].Items)
	}
	if len(hyd.Turns[2].Items) < 2 || hyd.Turns[2].Items[1].Text != "Turn 3 user reply" {
		t.Fatalf("expected Turn 3 user reply preserved, got %+v", hyd.Turns[2].Items)
	}
}

func TestAntigravityDetachedBackgroundTaskHoldsActiveTurnCountAndClient(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 200 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 180 * time.Millisecond
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) { return false, false }
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyActiveCountBgTest",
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
		switch turnNum {
		case 1, 4:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    fmt.Sprintf("call_finite_bg_%d", turnNum),
				"title":         "go build ./...",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "go build ./..."},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Build running in background."},
			})
		case 2:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_finite_bg_2",
				"title":         "go test ./...",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "go test ./..."},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Tests running in background."},
			})
		case 3:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_daemon_bg_3",
				"title":         "npm run dev",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "npm run dev", "IsDaemon": true},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Dev server started in background."},
			})
		}
		return "end_turn", nil
	}
	peer.mu.Unlock()

	repoA := t.TempDir()
	repoB := t.TempDir()
	proj, _, err := svc.AddProject("ActiveCountRepoA", repoA)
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
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.Store().FindSession(sess.ID)
			if ok && cur.Status == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
	}

	// 1. Finite detached background task keeps ActiveTurnCount() >= 1 and prevents cross-project client recycle.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start build", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	waitStatus("idle")

	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 while finite detached background task runs, got %d", got)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	origClient := mustAgyDriver(t, svc).agy.rt.client
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if origClient == nil {
		t.Fatal("expected live agyClient")
	}
	sameClient, err := mustAgyDriver(t, svc).ensureAntigravityClient(ctx, repoB)
	if err != nil {
		t.Fatalf("ensureAntigravityClient(repoB): %v", err)
	}
	if sameClient != origClient {
		t.Fatal("expected ensureAntigravityClient(repoB) not to recycle agyClient while finite detached background task runs")
	}

	// 2. Completing the finite background task arms the post-completion wakeup grace window so ActiveTurnCount() stays 1.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_finite_bg_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "BUILD_OK\n", "exitCode": 0},
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mustAgyDriver(t, svc).agy.rt.mu.Lock()
		stillDetached := len(mustAgyDriver(t, svc).agy.rt.detachedTools[threadID])
		mustAgyDriver(t, svc).agy.rt.mu.Unlock()
		if stillDetached == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 during post-completion wakeup grace window, got %d", got)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
	sameClient2, err := mustAgyDriver(t, svc).ensureAntigravityClient(ctx, repoB)
	if err != nil {
		t.Fatalf("ensureAntigravityClient(repoB) during grace: %v", err)
	}
	if sameClient2 != origClient {
		t.Fatal("expected ensureAntigravityClient(repoB) not to recycle agyClient during wakeup grace window")
	}

	// 3. Out-of-turn wakeup opens, completes, and releases ActiveTurnCount() back to 0.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Build succeeded."},
	})
	waitStatus("running")
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 during out-of-turn wakeup, got %d", got)
	}
	waitStatus("idle")
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after out-of-turn wakeup finished, got %d", got)
	}

	// 4. If a finite background task completes with no subsequent wakeup, ActiveTurnCount() expires cleanly after grace.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start tests", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	waitStatus("idle")
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 for second detached task, got %d", got)
	}
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_finite_bg_2",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "TESTS_OK\n", "exitCode": 0},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.ActiveTurnCount() == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after wakeup grace elapsed, got %d", got)
	}
	for _, s := range svc.Index().Sessions {
		if s.ID == sess.ID && s.TurnStartedAt != nil {
			t.Fatalf("expected TurnStartedAt cleared, got %v", *s.TurnStartedAt)
		}
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "idle", false)

	// 5. An IsDaemon: true dev server detached task does NOT hold ActiveTurnCount() > 0.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start dev server", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 3: %v", err)
	}
	waitStatus("idle")
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected IsDaemon:true detached command not to hold ActiveTurnCount(), got %d", got)
	}
	if snap := svc.Index(); len(snap.Sessions) == 0 || snap.Sessions[0].BackgroundTaskCount != 0 {
		t.Fatalf("expected IsDaemon:true not to increment BackgroundTaskCount, got %+v", snap.Sessions)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "idle", false)

	// Closing the server settles its live tool handles. The unfinished session must survive that teardown.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start another build", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitStatus("idle")
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
}

func TestAntigravityDetachedBackgroundTaskLogTailAndCount(t *testing.T) {
	prevInterval := agyDetachedLogTailInterval
	prevLogsFn := inspectAntigravityBackgroundTaskLogsFn
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyDetachedLogTailInterval = 25 * time.Millisecond
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) { return false, false }

	logFile := filepath.Join(t.TempDir(), "task-164.log")
	if err := os.WriteFile(logFile, []byte("\x1b[32m==> Building iOS\x1b[0m\r\n⣾\r\n⣽\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	inspectAntigravityBackgroundTaskLogsFn = func(string, int64) (map[string]string, error) {
		return map[string]string{"call_tail_bg_1": logFile}, nil
	}
	defer func() {
		agyDetachedLogTailInterval = prevInterval
		inspectAntigravityBackgroundTaskLogsFn = prevLogsFn
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var deltaMu sync.Mutex
	var deltaBuf strings.Builder
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "command_output_delta" && ev.ItemID == "call_tail_bg_1" {
			deltaMu.Lock()
			deltaBuf.WriteString(ev.Delta)
			deltaMu.Unlock()
		}
	})
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyLogTailTest",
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
			"toolCallId":    "call_tail_bg_1",
			"title":         "./script/publish-release.sh --publish",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "./script/publish-release.sh --publish"},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Publishing in background."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("LogTailRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "publish", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.Store().FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// BackgroundTaskCount must be 1 in Index and HydrateSession.
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected BackgroundTaskCount=1 in Index, got %+v", idx.Sessions)
	}

	// Wait for first tailed log line (ANSI stripped, spinner frames filtered).
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		deltaMu.Lock()
		got := deltaBuf.String()
		deltaMu.Unlock()
		if strings.Contains(got, "==> Building iOS") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	deltaMu.Lock()
	got1 := deltaBuf.String()
	deltaMu.Unlock()
	if !strings.Contains(got1, "==> Building iOS") || strings.Contains(got1, "⣾") || strings.Contains(got1, "\x1b[") {
		t.Fatalf("unexpected tailed delta: %q", got1)
	}

	// Append a second chunk and verify incremental streaming + HydrateSession overlay.
	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("==> Uploaded TestFlight\n")
	_ = f.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		deltaMu.Lock()
		got := deltaBuf.String()
		deltaMu.Unlock()
		if strings.Contains(got, "==> Uploaded TestFlight") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hyd.Session.BackgroundTaskCount != 1 {
		t.Fatalf("expected HydrateSession BackgroundTaskCount=1, got %d", hyd.Session.BackgroundTaskCount)
	}
	var foundOut string
	for _, it := range hyd.Turns[0].Items {
		if it.ID == "call_tail_bg_1" {
			foundOut = it.Output
		}
	}
	if !strings.Contains(foundOut, "==> Uploaded TestFlight") {
		t.Fatalf("expected HydrateSession to overlay live tailed output, got %q", foundOut)
	}

	// Settling the detached tool must drop BackgroundTaskCount back to 0.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_tail_bg_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "DONE\n", "exitCode": 0},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if idx := svc.Index(); len(idx.Sessions) == 1 && idx.Sessions[0].BackgroundTaskCount == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 0 {
		t.Fatalf("expected BackgroundTaskCount=0 after detached tool settled, got %+v", idx.Sessions)
	}
	if err := svc.InterruptTurn(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "idle", false)
}

func TestAntigravityDetachedCommandStallWarnRecoveryAndHardTimeout(t *testing.T) {
	prevInterval := agyDetachedLogTailInterval
	prevBackoff := agyDetachedLogTailBackoffInterval
	prevStallPolicyFn := agyDetachedStallPolicyFn
	prevMaxDur := agyDetachedCommandMaxDuration
	prevLogsFn := inspectAntigravityBackgroundTaskLogsFn
	prevBusyFn := inspectAntigravityConversationBusyFn
	defer func() {
		agyDetachedLogTailInterval = prevInterval
		agyDetachedLogTailBackoffInterval = prevBackoff
		agyDetachedStallPolicyFn = prevStallPolicyFn
		agyDetachedCommandMaxDuration = prevMaxDur
		inspectAntigravityBackgroundTaskLogsFn = prevLogsFn
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) { return false, false }

	t.Run("stall warning, output recovery, and stall timeout auto-cancel", func(t *testing.T) {
		agyDetachedLogTailInterval = 15 * time.Millisecond
		agyDetachedLogTailBackoffInterval = 40 * time.Millisecond
		agyDetachedStallPolicyFn = func(resourcediag.SessionActivity, bool) (time.Duration, time.Duration, string) {
			return 55 * time.Millisecond, 220 * time.Millisecond, agentproto.StallKindSilentOutput
		}
		agyDetachedCommandMaxDuration = 5 * time.Second

		logFile := filepath.Join(t.TempDir(), "task-stall.log")
		if err := os.WriteFile(logFile, []byte("started\n"), 0644); err != nil {
			t.Fatal(err)
		}
		inspectAntigravityBackgroundTaskLogsFn = func(string, int64) (map[string]string, error) {
			return map[string]string{"call_stall_1": logFile}, nil
		}

		ctx := context.Background()
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyStallTest",
		}); err != nil {
			t.Fatal(err)
		}

		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_stall_1",
				"title":         "swift test",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "swift test"},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Running tests in background."},
			})
			return "end_turn", nil
		}
		peer.mu.Unlock()

		proj, _, err := svc.AddProject("StallRepo", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineAntigravity,
			Model:     "gemini-4-carbon",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "test", agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}

		// 1. Wait for stall warning (BackgroundTaskStalledSinceMs > 0).
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if idx := svc.Index(); len(idx.Sessions) == 1 && idx.Sessions[0].BackgroundTaskCount == 1 && idx.Sessions[0].BackgroundTaskStalledSinceMs > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		idx := svc.Index()
		if len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 || idx.Sessions[0].BackgroundTaskStalledSinceMs <= 0 {
			t.Fatalf("expected stalled warning state, got %+v", idx.Sessions)
		}

		// 2. Append new output -> stall warning must clear back to 0.
		f, err := os.OpenFile(logFile, os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("progress line\n")
		_ = f.Close()

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if idx = svc.Index(); len(idx.Sessions) == 1 && idx.Sessions[0].BackgroundTaskCount == 1 && idx.Sessions[0].BackgroundTaskStalledSinceMs == 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if idx.Sessions[0].BackgroundTaskStalledSinceMs != 0 {
			t.Fatalf("expected new output to clear BackgroundTaskStalledSinceMs, got %+v", idx.Sessions[0])
		}

		// 3. Stay silent past stall timeout -> must auto-cancel, mark failed, and drop BackgroundTaskCount to 0.
		deadline = time.Now().Add(3 * time.Second)
		var cancels []string
		for time.Now().Before(deadline) {
			idx = svc.Index()
			peer.mu.Lock()
			cancels = append([]string(nil), peer.cancelledSessions...)
			peer.mu.Unlock()
			if len(idx.Sessions) == 1 && idx.Sessions[0].BackgroundTaskCount == 0 && len(cancels) > 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if idx.Sessions[0].BackgroundTaskCount != 0 || idx.Sessions[0].BackgroundTaskStalledSinceMs != 0 {
			t.Fatalf("expected timed-out background command to clear counts, got %+v", idx.Sessions[0])
		}
		if len(cancels) == 0 {
			t.Fatalf("expected SessionCancel to be sent after stall timeout")
		}

		hyd, err := svc.HydrateSession(ctx, sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		var timedOutItem *agentproto.TurnItem
		for i := range hyd.Turns[0].Items {
			if hyd.Turns[0].Items[i].ID == "call_stall_1" {
				timedOutItem = &hyd.Turns[0].Items[i]
				break
			}
		}
		if timedOutItem == nil || timedOutItem.Status != "failed" || !strings.Contains(timedOutItem.Output, "timed out after") {
			t.Fatalf("expected failed item with timeout message, got %+v", timedOutItem)
		}
	})

	t.Run("hard max duration caps continuously noisy command while daemon is exempt", func(t *testing.T) {
		agyDetachedLogTailInterval = 15 * time.Millisecond
		agyDetachedLogTailBackoffInterval = 30 * time.Millisecond
		agyDetachedStallPolicyFn = func(resourcediag.SessionActivity, bool) (time.Duration, time.Duration, string) {
			return 5 * time.Second, 5 * time.Second, agentproto.StallKindSilentOutput
		}
		agyDetachedCommandMaxDuration = 120 * time.Millisecond

		logFile := filepath.Join(t.TempDir(), "task-noisy.log")
		if err := os.WriteFile(logFile, []byte("tick 0\n"), 0644); err != nil {
			t.Fatal(err)
		}
		inspectAntigravityBackgroundTaskLogsFn = func(string, int64) (map[string]string, error) {
			return map[string]string{"call_noisy_1": logFile}, nil
		}

		ctx := context.Background()
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyMaxDurTest",
		}); err != nil {
			t.Fatal(err)
		}

		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_noisy_1",
				"title":         "while true; do echo hi; done",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "while true; do echo hi; done"},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_daemon_exempt",
				"title":         "npm run dev",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "npm run dev", "IsDaemon": true},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Running tasks."},
			})
			return "end_turn", nil
		}
		peer.mu.Unlock()

		proj, _, err := svc.AddProject("MaxDurRepo", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Engine:    agentproto.EngineAntigravity,
			Model:     "gemini-4-carbon",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run", agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}

		// First wait until the turn settles and call_noisy_1 is detached (BackgroundTaskCount == 1).
		// Projected Index status stays "running" while finite background work is active.
		waitAttach := time.Now().Add(3 * time.Second)
		for time.Now().Before(waitAttach) {
			if idx := svc.Index(); len(idx.Sessions) == 1 && idx.Sessions[0].Status == "running" && idx.Sessions[0].BackgroundTaskCount == 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].Status != "running" || idx.Sessions[0].BackgroundTaskCount != 1 {
			t.Fatalf("expected Status=running and BackgroundTaskCount=1 after turn end (daemon exempt), got %+v", idx.Sessions)
		}

		// Keep writing output so stall timeout never fires; max duration must still settle call_noisy_1.
		stopWrite := make(chan struct{})
		go func() {
			tk := time.NewTicker(20 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopWrite:
					return
				case <-tk.C:
					if f, err := os.OpenFile(logFile, os.O_APPEND|os.O_WRONLY, 0644); err == nil {
						_, _ = f.WriteString("tick\n")
						_ = f.Close()
					}
				}
			}
		}()
		defer close(stopWrite)

		deadline := time.Now().Add(3 * time.Second)
		var cancels []string
		for time.Now().Before(deadline) {
			idx := svc.Index()
			peer.mu.Lock()
			cancels = append([]string(nil), peer.cancelledSessions...)
			peer.mu.Unlock()
			if len(idx.Sessions) == 1 && idx.Sessions[0].BackgroundTaskCount == 0 && len(cancels) > 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if len(cancels) == 0 {
			t.Fatalf("expected SessionCancel to be sent after max duration timeout")
		}
		hyd, err := svc.HydrateSession(ctx, sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		var noisyStatus, daemonStatus string
		for _, it := range hyd.Turns[0].Items {
			switch it.ID {
			case "call_noisy_1":
				noisyStatus = it.Status
			case "call_daemon_exempt":
				daemonStatus = it.Status
			}
		}
		if noisyStatus != "failed" {
			t.Fatalf("expected noisy finite command to time out as failed, got %q", noisyStatus)
		}
		if daemonStatus != "running" {
			t.Fatalf("expected IsDaemon:true command to remain running (exempt from timeout), got %q", daemonStatus)
		}
	})
}
