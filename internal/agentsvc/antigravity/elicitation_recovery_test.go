//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseAntigravityElicitationQuestionsFoldsSingleUnderscoreOtherAndTitle(t *testing.T) {
	rawSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"q0": {
				"type": "string",
				"title": "PC 端反馈与崩溃上报的接收通道倾向哪种方案?",
				"enum": ["(Recommended) 方案 B", "方案 A"]
			},
			"q0_other": {
				"type": "string",
				"description": "Optional free-form answer to: PC 端反馈与崩溃上报的接收通道倾向哪种方案?"
			},
			"q1": {
				"type": "array",
				"items": {
					"type": "string",
					"enum": ["日志脱敏", "自动附带版本"]
				}
			},
			"q1_other": {
				"type": "string",
				"description": "Optional free-form answer to: 需要附带哪些诊断信息?"
			}
		},
		"required": ["q0"]
	}`)

	qs, buildContent, ok := parseAntigravityElicitationQuestions(rawSchema, "The agent has 2 questions.")
	if !ok {
		t.Fatal("expected parseAntigravityElicitationQuestions to succeed")
	}
	if len(qs) != 2 {
		t.Fatalf("expected 2 folded questions, got %d: %+v", len(qs), qs)
	}
	if qs[0].ID != "q0" || !qs[0].IsOther || qs[0].IsMultiSelect {
		t.Fatalf("unexpected q0 metadata: %+v", qs[0])
	}
	if qs[0].Question != "PC 端反馈与崩溃上报的接收通道倾向哪种方案?" {
		t.Fatalf("q0.Question = %q, want title text instead of generic envelope message", qs[0].Question)
	}
	if qs[1].ID != "q1" || !qs[1].IsOther || !qs[1].IsMultiSelect {
		t.Fatalf("unexpected q1 metadata: %+v", qs[1])
	}
	if qs[1].Question != "需要附带哪些诊断信息?" {
		t.Fatalf("q1.Question = %q, want companion question text fallback", qs[1].Question)
	}

	// Selecting a preset option for q0 must not emit q0_other; custom text for q1 routes to q1_other.
	content, err := buildContent(map[string][]string{
		"q0": {"(Recommended) 方案 B"},
		"q1": {"日志脱敏", "附带最近 50 行错误日志"},
	})
	if err != nil {
		t.Fatalf("buildContent(selected + multi+other): %v", err)
	}
	if content["q0"] != "(Recommended) 方案 B" {
		t.Fatalf("content[q0] = %#v, want preset choice", content["q0"])
	}
	if _, exists := content["q0_other"]; exists {
		t.Fatalf("did not expect q0_other when preset option was selected: %+v", content)
	}
	q1Vals, _ := content["q1"].([]string)
	if len(q1Vals) != 1 || q1Vals[0] != "日志脱敏" {
		t.Fatalf("content[q1] = %#v, want [日志脱敏]", content["q1"])
	}
	if content["q1_other"] != "附带最近 50 行错误日志" {
		t.Fatalf("content[q1_other] = %#v, want custom text", content["q1_other"])
	}

	// Custom-only answer on q0 routes to q0_other without failing required check on q0.
	customContent, err := buildContent(map[string][]string{
		"q0": {"自建 Worker 中转"},
	})
	if err != nil {
		t.Fatalf("buildContent(custom q0): %v", err)
	}
	if _, exists := customContent["q0"]; exists {
		t.Fatalf("did not expect q0 when custom answer was provided: %+v", customContent)
	}
	if customContent["q0_other"] != "自建 Worker 中转" {
		t.Fatalf("content[q0_other] = %#v, want custom answer", customContent["q0_other"])
	}
}

func TestParseAntigravityElicitationQuestionsNumericOrderAndLegacyCompanions(t *testing.T) {
	// Lexicographically ordered JSON keys (as emitted by Go map marshaling) must sort q2 before q10.
	rawSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"q0": {"type": "string", "title": "Zero", "enum": ["a"]},
			"q0_other": {"type": "string"},
			"q1": {"type": "string", "title": "One", "enum": ["b"]},
			"q10": {"type": "string", "title": "Ten", "enum": ["k"]},
			"q10_other": {"type": "string"},
			"q2": {"type": "string", "title": "Two", "enum": ["c"]}
		}
	}`)
	qs, _, ok := parseAntigravityElicitationQuestions(rawSchema, "The agent has 4 questions.")
	if !ok {
		t.Fatal("expected parseAntigravityElicitationQuestions to succeed")
	}
	gotIDs := make([]string, 0, len(qs))
	for _, q := range qs {
		gotIDs = append(gotIDs, q.ID)
	}
	wantIDs := []string{"q0", "q1", "q2", "q10"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("question order = %v, want %v", gotIDs, wantIDs)
	}
	if !qs[0].IsOther || qs[1].IsOther || qs[2].IsOther || !qs[3].IsOther {
		t.Fatalf("unexpected IsOther flags: %+v", qs)
	}

	// Description still takes precedence over title, and __other stays supported.
	legacySchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"region": {"type": "string", "title": "Region", "description": "Pick primary region", "enum": ["us", "eu"]},
			"region__other": {"type": "string"}
		}
	}`)
	lqs, lbuild, ok := parseAntigravityElicitationQuestions(legacySchema, "Fallback")
	if !ok || len(lqs) != 1 || lqs[0].Question != "Pick primary region" || !lqs[0].IsOther {
		t.Fatalf("unexpected legacy parse result: ok=%v qs=%+v", ok, lqs)
	}
	lcontent, err := lbuild(map[string][]string{"region": {"ap-east1"}})
	if err != nil || lcontent["region__other"] != "ap-east1" {
		t.Fatalf("expected region__other routing, got content=%+v err=%v", lcontent, err)
	}
}

func TestAntigravityBackgroundTaskPreservedAcrossTurnErrorAndDBTaskDetails(t *testing.T) {
	prevOutcomeFn := inspectAntigravityTurnOutcomeFn
	prevRunningBgFn := inspectAntigravityRunningBackgroundToolsFn
	prevBusyFn := inspectAntigravityConversationBusyFn
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	agyOutOfTurnWakeupGrace = 100 * time.Millisecond
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) { return false, false }
	defer func() {
		inspectAntigravityTurnOutcomeFn = prevOutcomeFn
		inspectAntigravityRunningBackgroundToolsFn = prevRunningBgFn
		inspectAntigravityConversationBusyFn = prevBusyFn
		agyOutOfTurnWakeupGrace = prevWakeupGrace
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
		APIKey: "AIzaSyBgPreservedAcrossError",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	turnNum := 0
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		turnNum++
		if turnNum == 1 {
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_bg_err_1",
				"title":         "./script/test.sh",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "./script/test.sh"},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Running full test suite."},
			})
			return "end_turn", nil
		}
		// Turn 2: background command spawned with NO subsequent model step; DB task_details confirms it is active.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_bg_notext_2",
			"title":         "sleep 30",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "sleep 30"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *agentsvc.AntigravityTurnErrorOutcome {
		if turnNum == 1 {
			return &agentsvc.AntigravityTurnErrorOutcome{
				Class:   "provider_error",
				Message: "A response attempt was discarded because it contained an improperly formatted function call.",
			}
		}
		return nil
	}
	inspectAntigravityRunningBackgroundToolsFn = func(_ string, _ int64) map[string]bool {
		if turnNum == 2 {
			return map[string]bool{"call_bg_notext_2": true}
		}
		return nil
	}

	proj, _, err := svc.AddProject("BgErrRepo", t.TempDir())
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

	// 1. Start Turn 1, which fails via inspected DB error while call_bg_err_1 is already running in background.
	_, turn1ID, err := svc.StartTurnWithOptions(ctx, sess.ID, "run tests", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurnWithOptions(1): %v", err)
	}
	waitStatus("error")

	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected BackgroundTaskCount=1 preserved across non-cancelled turn error, got %+v", idx.Sessions)
	}
	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd1.Turns) != 1 {
		t.Fatalf("HydrateSession(1) = (%d turns, %v)", len(hyd1.Turns), err)
	}
	if hyd1.Session.BackgroundTaskCount != 1 {
		t.Fatalf("expected hydrated BackgroundTaskCount=1, got %d", hyd1.Session.BackgroundTaskCount)
	}
	var bgItem1 *agentproto.TurnItem
	for i := range hyd1.Turns[0].Items {
		if hyd1.Turns[0].Items[i].ID == "call_bg_err_1" {
			bgItem1 = &hyd1.Turns[0].Items[i]
			break
		}
	}
	if bgItem1 == nil || bgItem1.Status != "running" {
		t.Fatalf("expected call_bg_err_1 to remain status=running after mid-turn error, got %+v", bgItem1)
	}
	eventsMu.Lock()
	sawTurn1Completed := false
	for _, ev := range events {
		if ev.Type == "turn_completed" && ev.TurnID == turn1ID {
			sawTurn1Completed = true
			if !ev.WillContinue || ev.BackgroundTaskCount != 1 {
				t.Fatalf("expected turn_completed to report WillContinue=true BackgroundTaskCount=1, got %+v", ev)
			}
		}
	}
	eventsMu.Unlock()
	if !sawTurn1Completed {
		t.Fatal("expected turn_completed event for Turn 1")
	}

	// Complete call_bg_err_1 out of turn and confirm Turn 1 updates in place.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_bg_err_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "TESTS_PASS\n", "exitCode": 0},
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if idx := svc.Index(); len(idx.Sessions) == 1 && idx.Sessions[0].BackgroundTaskCount == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 0 {
		t.Fatalf("expected BackgroundTaskCount=0 after call_bg_err_1 completed, got %+v", idx.Sessions)
	}

	// 2. Turn 2 spawns call_bg_notext_2 with no trailing model step, confirmed running via DB task_details.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start silent bg", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions(2): %v", err)
	}
	waitStatus("idle")
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected BackgroundTaskCount=1 via DB running task_details fallback, got %+v", idx.Sessions)
	}
}

func TestAntigravityInactivityTimeoutDoesNotRecycleSharedClientWithOtherActiveTurn(t *testing.T) {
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
		APIKey: "AIzaSySharedClientIsolationTest",
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var connA1, connB, connA2 *mockACPPeerConn
	sessionATurned := 0
	bDoneCh := make(chan struct{})
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
		var text string
		for _, b := range blocks {
			if s, ok := b["text"].(string); ok {
				text += s
			}
		}
		if strings.Contains(text, "session-B") {
			mu.Lock()
			connB = c
			mu.Unlock()
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_b_work",
				"title":         "working",
				"kind":          "execute",
				"status":        "in_progress",
			})
			time.Sleep(320 * time.Millisecond)
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_b_work",
				"status":        "completed",
				"kind":          "execute",
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Session B finished cleanly."},
			})
			close(bDoneCh)
			return "end_turn", nil
		}
		mu.Lock()
		sessionATurned++
		turnIdx := sessionATurned
		if turnIdx == 1 {
			connA1 = c
		} else {
			connA2 = c
		}
		mu.Unlock()
		if turnIdx == 1 {
			// Wedge session A until the inactivity watchdog cancels it while B is still running.
			time.Sleep(600 * time.Millisecond)
			return "end_turn", nil
		}
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Session A resumed cleanly."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("SharedClientRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	sessB, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sessB.ID, "session-B work", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sessA.ID, "session-A wedge", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	waitStatus := func(sid, want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.Store().FindSession(sid)
			if cur.Status == want {
				return cur
			}
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sid)
		t.Fatalf("session %s timed out waiting for status %q, got %q (err=%q)", sid, want, cur.Status, cur.LastError)
		return agentproto.Session{}
	}

	curA1 := waitStatus(sessA.ID, "error")
	if !strings.Contains(curA1.LastError, "timed out") {
		t.Fatalf("expected session A inactivity timeout, got %q", curA1.LastError)
	}
	curB := waitStatus(sessB.ID, "idle")
	if curB.LastError != "" {
		t.Fatalf("expected session B to survive session A timeout without error, got %q", curB.LastError)
	}
	<-bDoneCh

	// Follow-up turn on session A should resume cleanly on the still-healthy shared ACP client.
	if _, _, err := svc.StartTurnWithOptions(ctx, sessA.ID, "session-A retry", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	curA2 := waitStatus(sessA.ID, "idle")
	if curA2.LastError != "" {
		t.Fatalf("expected session A retry to succeed, got %q", curA2.LastError)
	}
	mu.Lock()
	defer mu.Unlock()
	if connA1 == nil || connB == nil || connA2 == nil {
		t.Fatalf("expected non-nil connections: connA1=%v connB=%v connA2=%v", connA1, connB, connA2)
	}
	if connA1 != connB || connA2 != connB {
		t.Fatalf("expected shared client to stay alive across single-session timeout (connA1=%p connB=%p connA2=%p)", connA1, connB, connA2)
	}
}

func TestAntigravityInTurnBackgroundCommandPausesInactivityWatchdog(t *testing.T) {
	prevTimeout := agyPromptInactivityTimeout
	prevInterval := agyPromptInactivityCheckInterval
	prevMaxDur := agyDetachedCommandMaxDuration
	agyPromptInactivityTimeout = 120 * time.Millisecond
	agyPromptInactivityCheckInterval = 20 * time.Millisecond
	agyDetachedCommandMaxDuration = 10 * time.Second
	defer func() {
		agyPromptInactivityTimeout = prevTimeout
		agyPromptInactivityCheckInterval = prevInterval
		agyDetachedCommandMaxDuration = prevMaxDur
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyBgCommandWatchdogTest",
	}); err != nil {
		t.Fatal(err)
	}

	turnNum := 0
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		turnNum++
		if turnNum == 1 {
			// Non-daemon background command followed by an assistant waiting message while
			// session/prompt stays open past agyPromptInactivityTimeout: must NOT time out.
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_bg_download",
				"title":         "curl large archive",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "curl -O release.zip"},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Waiting for background download to finish."},
			})
			time.Sleep(260 * time.Millisecond)
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_bg_download",
				"status":        "completed",
				"kind":          "execute",
			})
			return "end_turn", nil
		}
		// Daemon command followed by an assistant message while session/prompt wedges: MUST time out.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_bg_daemon",
			"title":         "dev server",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "npm run dev", "IsDaemon": true},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Started dev server."},
		})
		time.Sleep(500 * time.Millisecond)
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("BgWatchdogRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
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
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q (err=%q)", want, cur.Status, cur.LastError)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "download archive", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur1 := waitStatus("idle")
	if cur1.LastError != "" {
		t.Fatalf("expected non-daemon in-turn background command to pause inactivity watchdog, got %q", cur1.LastError)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start daemon", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur2 := waitStatus("error")
	if !strings.Contains(cur2.LastError, "timed out") {
		t.Fatalf("expected wedged prompt with only daemon command to time out, got %q", cur2.LastError)
	}
}

func TestAntigravityGhostLoadedSessionMetaForcesResumeAfterClientDisconnect(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyGhostLoadedSessionTest",
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var conn1 *mockACPPeerConn
	resumedOnConn := make(map[*mockACPPeerConn]int)
	forceEvictOnce := true
	peer.mu.Lock()
	peer.loadHandler = func(c *mockACPPeerConn, _ string) {
		mu.Lock()
		resumedOnConn[c]++
		mu.Unlock()
	}
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		mu.Lock()
		if conn1 == nil {
			conn1 = c
		}
		isConn2 := c != conn1
		resumed := resumedOnConn[c]
		mu.Unlock()
		if isConn2 && resumed == 0 {
			return "", &agyRPCError{Code: -32000, Message: "Session not found: " + sessionID}
		}
		if isConn2 && resumed == 1 {
			mu.Lock()
			doEvict := forceEvictOnce
			if doEvict {
				forceEvictOnce = false
			}
			mu.Unlock()
			if doEvict {
				// Simulate server-side session eviction on Turn 2 after resume so Turn 3
				// verifies that Session not found evicts loadedSessions[threadID].
				return "", &agyRPCError{Code: -32000, Message: "Session not found: " + sessionID}
			}
		}
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "ok"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("GhostLoadedRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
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
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.Store().FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q (err=%q)", want, cur.Status, cur.LastError)
		return agentproto.Session{}
	}

	// Turn 1 establishes threadID on conn 1.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "turn 1", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur1 := waitStatus("idle")
	threadID := cur1.ActiveNativeThreadID()
	if threadID == "" {
		t.Fatal("expected threadID after turn 1")
	}

	// Recycle client (simulating ACP disconnect) and write a ghost loadedSessions entry with client == nil
	// (the exact state left behind by recordAntigravityTurnDetachedAndWakeup / interruptAntigravityTurn).
	mustAgyDriver(t, svc).recycleAntigravityClient()
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	if mustAgyDriver(t, svc).agy.rt.loadedSessions == nil {
		mustAgyDriver(t, svc).agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	mustAgyDriver(t, svc).agy.rt.loadedSessions[threadID] = agyLoadedSessionMeta{lastKnownStepIdx: 42}
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()

	// Turn 2 must NOT treat client == nil as loadedOnTarget; it must call session/resume on conn 2.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "turn 2", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur2 := waitStatus("error")
	if !strings.Contains(cur2.LastError, "Session not found") {
		t.Fatalf("expected simulated server-side eviction error on turn 2 after resume, got %q", cur2.LastError)
	}

	// Turn 3 must recover automatically because Session not found evicted loadedSessions[threadID].
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "turn 3", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur3 := waitStatus("idle")
	if cur3.LastError != "" {
		t.Fatalf("expected turn 3 to re-resume and succeed after Session not found eviction, got %q", cur3.LastError)
	}
	mu.Lock()
	totalResumes := 0
	for c, n := range resumedOnConn {
		if c != conn1 {
			totalResumes += n
		}
	}
	mu.Unlock()
	if totalResumes != 2 {
		t.Fatalf("expected 2 session/resume calls on conn 2 (ghost meta + post-Session-not-found recovery), got %d", totalResumes)
	}
}

