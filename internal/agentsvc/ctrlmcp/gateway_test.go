//go:build !ios && !android

package ctrlmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func toolNames(tools []agentproto.ToolDescriptor) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name
	}
	return out
}

func rootSessionTools() []string {
	return []string{
		ToolRemoteExec,
		ToolRoomOpen,
		ToolTask,
		ToolFlow,
		ToolSessionList,
		ToolSessionRead,
		ToolSessionSearch,
		ToolSessionTargets,
		ToolSessionStart,
		ToolSessionSend,
		ToolSessionHandoff,
		ToolSessionUpdate,
		ToolSessionDelete,
		ToolServiceStart,
		ToolServiceStop,
		ToolServiceList,
		ToolServiceLogs,
		ToolPreviewHTML,
		ToolPreviewUI,
		ToolRenderHTML,
	}
}

func withRootSessionTools(prefix ...string) []string {
	return append(prefix, rootSessionTools()...)
}

func TestDynamicExposeToModelMatrix(t *testing.T) {
	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	// 1. Default single-model root session exposes baseline root tools only (0 mode-specific scheduler tools).
	defaultSess := &agentproto.Session{ID: "sess-default"}
	if got := toolNames(gw.VisibleTools(defaultSess)); !slices.Equal(got, rootSessionTools()) {
		t.Fatalf("default root session expected %v, got %v", rootSessionTools(), got)
	}

	// Hidden child without schedulers or thread-read gets 0 tools and skips MCP attachment.
	hiddenChild := &agentproto.Session{
		ID:               "sess-hidden-child",
		Lineage:          agentproto.SessionLineage{ParentSessionID: "sess-default", Kind: agentproto.LineageKindSubagent},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{Origin: agentproto.SubagentOriginAppOwned},
	}
	if got := toolNames(gw.VisibleTools(hiddenChild)); len(got) != 0 {
		t.Fatalf("hidden child expected 0 tools, got %v", got)
	}
	ep, tok, err := gw.AttachSession(hiddenChild)
	if err != nil || ep != "" || tok != "" {
		t.Fatalf("hidden child expected no MCP attachment, got ep=%q tok=%q err=%v", ep, tok, err)
	}
	if gw.TokenRegistry().ActiveHashCount() != 0 {
		t.Fatalf("hidden child must not mint tokens, got %d", gw.TokenRegistry().ActiveHashCount())
	}

	// 2. Goal solo (active vs paused).
	goalSolo := &agentproto.Session{
		ID: "sess-goal",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active", Objective: "finish"},
		},
	}
	if got := toolNames(gw.VisibleTools(goalSolo)); !slices.Equal(got, withRootSessionTools(ToolGoalComplete)) {
		t.Fatalf("goal solo expected %v, got %v", withRootSessionTools(ToolGoalComplete), got)
	}
	goalPaused := &agentproto.Session{
		ID: "sess-goal-paused",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "paused", Objective: "finish"},
		},
	}
	if got := toolNames(gw.VisibleTools(goalPaused)); !slices.Equal(got, rootSessionTools()) {
		t.Fatalf("paused goal expected only baseline session tools %v, got %v", rootSessionTools(), got)
	}

	// 3. Orchestrator solo: plan / plan_review -> plan_exit; execute -> plan_enter.
	for _, phase := range []string{"plan", "plan_review"} {
		orcPlan := &agentproto.Session{
			ID: "sess-orc-" + phase,
			Schedulers: agentproto.SessionSchedulers{
				Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: phase},
			},
		}
		if got := toolNames(gw.VisibleTools(orcPlan)); !slices.Equal(got, withRootSessionTools(ToolPlanExit)) {
			t.Fatalf("orchestrator %s expected %v, got %v", phase, withRootSessionTools(ToolPlanExit), got)
		}
	}
	orcExec := &agentproto.Session{
		ID: "sess-orc-exec",
		Schedulers: agentproto.SessionSchedulers{
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "execute"},
		},
	}
	if got := toolNames(gw.VisibleTools(orcExec)); !slices.Equal(got, withRootSessionTools(ToolPlanEnter)) {
		t.Fatalf("orchestrator execute expected %v, got %v", withRootSessionTools(ToolPlanEnter), got)
	}

	// 4. Goal + Orchestrator:
	//    plan / plan_review -> goal_complete + plan_exit (+ baseline session tools)
	//    execute -> ONLY plan_enter (+ baseline session tools; goal_complete hidden so Executor cannot bypass Planner!)
	for _, phase := range []string{"plan", "plan_review"} {
		goalOrcPlan := &agentproto.Session{
			ID: "sess-go-" + phase,
			Schedulers: agentproto.SessionSchedulers{
				Goal:         &agentproto.GoalState{Status: "active"},
				Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: phase},
			},
		}
		want := withRootSessionTools(ToolGoalComplete, ToolPlanExit)
		if got := toolNames(gw.VisibleTools(goalOrcPlan)); !slices.Equal(got, want) {
			t.Fatalf("goal+orc %s expected %v, got %v", phase, want, got)
		}
	}
	goalOrcExec := &agentproto.Session{
		ID: "sess-go-exec",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "execute"},
		},
	}
	if got := toolNames(gw.VisibleTools(goalOrcExec)); !slices.Equal(got, withRootSessionTools(ToolPlanEnter)) {
		t.Fatalf("goal+orc execute MUST hide goal_complete and expose %v, got %v", withRootSessionTools(ToolPlanEnter), got)
	}
}

func TestDualClockBearerTokenHashAndExpiry(t *testing.T) {
	var wallMs atomic.Int64
	var monoMs atomic.Int64
	wallMs.Store(1_700_000_000_000)
	monoMs.Store(10_000)

	gw, err := NewGateway(Options{
		TokenTTL:       10 * time.Minute,
		WallNowMs:      func() int64 { return wallMs.Load() },
		MonotonicNowMs: func() int64 { return monoMs.Load() },
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	sess := &agentproto.Session{
		ID: "sess-clock",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active"},
		},
	}
	ep, rawToken, err := gw.AttachSession(sess)
	if err != nil {
		t.Fatalf("AttachSession: %v", err)
	}
	if !strings.HasPrefix(ep, "http://127.0.0.1:") || !strings.HasSuffix(ep, "/mcp") {
		t.Fatalf("unexpected loopback endpoint: %q", ep)
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(rawToken)
	if err != nil || len(rawBytes) != 32 {
		t.Fatalf("expected 256-bit base64url token, len=%d err=%v", len(rawBytes), err)
	}

	// Verify only SHA-256 hash is stored in memory.
	wantHash := HashToken(rawToken)
	if sid, ok := gw.TokenRegistry().IsHashActive(wantHash); !ok || sid != sess.ID {
		t.Fatalf("expected hash lookup to resolve %q, got sid=%q ok=%v", sess.ID, sid, ok)
	}

	// 1. Browser Origin header must be rejected with 403 BEFORE auth.
	reqOrigin, _ := http.NewRequest(http.MethodPost, ep, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	reqOrigin.Header.Set("Origin", "https://evil.example")
	reqOrigin.Header.Set("Authorization", "Bearer "+rawToken)
	respOrigin, err := http.DefaultClient.Do(reqOrigin)
	if err != nil {
		t.Fatalf("origin request: %v", err)
	}
	_ = respOrigin.Body.Close()
	if respOrigin.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on browser Origin header, got %d", respOrigin.StatusCode)
	}

	// 2. Valid request before expiry succeeds.
	status, _ := postMCP(t, ep, rawToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if status != http.StatusOK {
		t.Fatalf("expected 200 on valid token, got %d", status)
	}

	// 3. Simulate OS sleep: wall clock advances 11 minutes while monotonic clock advances only 1 second.
	//    max(wallDelta, monoDelta) > 10m -> MUST expire!
	wallMs.Add(int64((11 * time.Minute) / time.Millisecond))
	monoMs.Add(1_000)
	status, _ = postMCP(t, ep, rawToken, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("expected 401 after wall-clock sleep jump > TTL, got %d", status)
	}

	// 4. Rolling wall clock BACKWARD must NOT resurrect an already-expired token.
	wallMs.Add(-int64((20 * time.Minute) / time.Millisecond))
	status, _ = postMCP(t, ep, rawToken, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("expected expired token to stay 401 after wall rollback, got %d", status)
	}

	// 5. Trusted TouchSession refreshes liveness; then simulate wall clock rollback while monotonic advances > TTL.
	gw.TouchSession(sess.ID)
	wallMs.Add(-int64((5 * time.Hour) / time.Millisecond))
	monoMs.Add(int64((11 * time.Minute) / time.Millisecond))
	status, _ = postMCP(t, ep, rawToken, `{"jsonrpc":"2.0","id":4,"method":"ping"}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("expected 401 when monotonic clock exceeds TTL despite wall rollback, got %d", status)
	}

	// 6. RevokeSession permanently invalidates token even after TouchSession.
	gw.TouchSession(sess.ID)
	gw.RevokeSession(sess.ID)
	status, _ = postMCP(t, ep, rawToken, `{"jsonrpc":"2.0","id":5,"method":"ping"}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("expected 401 after RevokeSession, got %d", status)
	}
}

func TestHTTPMCPProtocolSoftGateAndSSENotifications(t *testing.T) {
	var sessMu sync.RWMutex
	liveSess := &agentproto.Session{
		ID: "sess-http",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active", Objective: "ship"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "plan"},
		},
	}

	var callbackCount atomic.Int32
	gw, err := NewGateway(Options{
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			sessMu.RLock()
			defer sessMu.RUnlock()
			if sessionID == liveSess.ID {
				return liveSess, true
			}
			return nil, false
		},
		OnToolsChanged: func(sessionID string) {
			if sessionID == "sess-http" {
				callbackCount.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	if err := gw.SetToolHandler(ToolPlanEnter, func(_ context.Context, caller CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]string{
			"caller": caller.SessionID,
			"ok":     "true",
		})
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}
	if err := gw.SetToolHandler(ToolGoalComplete, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]string{"completed_by": caller.SessionID})
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}

	ep, tok, err := gw.AttachSession(liveSess)
	if err != nil {
		t.Fatalf("AttachSession: %v", err)
	}

	// 1. initialize & notifications/initialized (202 Accepted).
	status, body := postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if status != http.StatusOK || !strings.Contains(body, `"listChanged":true`) {
		t.Fatalf("initialize failed: status=%d body=%s", status, body)
	}
	status, _ = postMCP(t, ep, tok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if status != http.StatusAccepted {
		t.Fatalf("notifications/initialized expected 202, got %d", status)
	}

	// 2. Open SSE GET /mcp stream to receive notifications/tools/list_changed.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ep, nil)
	sseReq.Header.Set("Authorization", "Bearer "+tok)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE expected 200, got %d", sseResp.StatusCode)
	}

	sseLines := make(chan string, 16)
	sseDone := make(chan struct{})
	go func() {
		defer close(sseDone)
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				sseLines <- strings.TrimPrefix(line, "data: ")
			}
		}
	}()

	// 3. tools/list in plan phase: goal_complete + plan_exit.
	status, body = postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if status != http.StatusOK || !strings.Contains(body, `"goal_complete"`) || !strings.Contains(body, `"plan_exit"`) {
		t.Fatalf("tools/list in plan phase unexpected: status=%d body=%s", status, body)
	}

	// 4. Flip phase live to execute + engage soft gate ["plan_enter"].
	sessMu.Lock()
	liveSess.Schedulers.Orchestrator.Phase = "execute"
	sessMu.Unlock()
	gw.GateToolsUntil(liveSess.ID, []string{ToolPlanEnter})

	select {
	case msg := <-sseLines:
		if !strings.Contains(msg, `"notifications/tools/list_changed"`) {
			t.Fatalf("unexpected SSE payload: %s", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE notifications/tools/list_changed")
	}
	if callbackCount.Load() < 1 {
		t.Fatalf("expected OnToolsChanged callback fired, got %d", callbackCount.Load())
	}

	// 5. Verify IsToolGated: blocks bash, allows plan_enter, NEVER blocks AskUserQuestion.
	if gated, _ := gw.IsToolGated(liveSess.ID, "bash"); !gated {
		t.Fatal("expected bash to be soft-gated")
	}
	if gated, _ := gw.IsToolGated(liveSess.ID, ToolPlanEnter); gated {
		t.Fatal("expected plan_enter to be permitted by soft gate")
	}
	if gated, _ := gw.IsToolGated(liveSess.ID, "AskUserQuestion"); gated {
		t.Fatal("AskUserQuestion must NEVER be soft-gated")
	}

	// 6. tools/list now exposes ONLY plan_enter.
	status, body = postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if status != http.StatusOK || !strings.Contains(body, `"plan_enter"`) || strings.Contains(body, `"goal_complete"`) {
		t.Fatalf("tools/list in execute+soft-gate unexpected: status=%d body=%s", status, body)
	}

	// 7. Calling goal_complete in execute phase returns capability_denied over HTTP AND CallTool.
	status, body = postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"goal_complete","arguments":{"summary":"x","evidence":"y"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"isError":true`) || !strings.Contains(body, `"capability_denied"`) {
		t.Fatalf("expected capability_denied on Executor calling goal_complete, got status=%d body=%s", status, body)
	}
	if _, err := gw.CallTool(context.Background(), liveSess.ID, ToolGoalComplete, json.RawMessage(`{"summary":"x","evidence":"y"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("expected CallTool capability_denied for Executor calling goal_complete, got %v", err)
	}

	// 8. Calling another gated tool (e.g. bash) returns synchronous soft-gate refusal.
	if _, err := gw.CallTool(context.Background(), liveSess.ID, "bash", json.RawMessage(`{}`)); !IsToolGatedError(err) {
		t.Fatalf("expected CallTool tool_gated refusal for gated tool, got %v", err)
	}

	// 9. Calling allowed plan_enter succeeds via HTTP /mcp.
	status, body = postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"plan_enter","arguments":{"reason":"2 test failures"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"isError":false`) || !strings.Contains(body, `sess-http`) {
		t.Fatalf("expected plan_enter to succeed, got status=%d body=%s", status, body)
	}

	// 10. ClearToolGate lifts gate and sends another tools/list_changed notification.
	gw.ClearToolGate(liveSess.ID)
	if gated, _ := gw.IsToolGated(liveSess.ID, "bash"); gated {
		t.Fatal("expected gate cleared after ClearToolGate")
	}
	select {
	case msg := <-sseLines:
		if !strings.Contains(msg, `"notifications/tools/list_changed"`) {
			t.Fatalf("unexpected SSE payload on ClearToolGate: %s", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE notification after ClearToolGate")
	}

	// 11. RevokeSession closes SSE stream cleanly and rejects subsequent HTTP requests with 401.
	gw.RevokeSession(liveSess.ID)
	select {
	case <-sseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not close after RevokeSession")
	}
	status, _ = postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":6,"method":"tools/list"}`)
	if status != http.StatusUnauthorized {
		t.Fatalf("expected 401 after RevokeSession, got %d", status)
	}
}

func TestTargetCheckAuthorizationAndForgedIdentityRejection(t *testing.T) {
	goalSess := func(id string) *agentproto.Session {
		return &agentproto.Session{
			ID:      id,
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
			Schedulers: agentproto.SessionSchedulers{
				Goal: &agentproto.GoalState{Status: "active", Objective: "ship"},
			},
		}
	}
	aSess, bSess := goalSess("sess-a"), goalSess("sess-b")
	sessions := map[string]*agentproto.Session{aSess.ID: aSess, bSess.ID: bSess}

	gw, err := NewGateway(Options{
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			s, ok := sessions[sessionID]
			return s, ok
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	var lastCaller CallerIdentity
	if err := gw.SetToolHandler(ToolGoalComplete, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		lastCaller = caller
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}

	ep, aToken, err := gw.AttachSession(aSess)
	if err != nil {
		t.Fatalf("AttachSession a: %v", err)
	}
	if _, _, err := gw.AttachSession(bSess); err != nil {
		t.Fatalf("AttachSession b: %v", err)
	}

	// 1. A caller-self tool naming another session in its arguments -> capability_denied.
	status, body := postMCP(t, ep, aToken, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"goal_complete","arguments":{"summary":"x","evidence":"y","session_id":"sess-b"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"capability_denied"`) {
		t.Fatalf("targeting another session must be capability_denied, got status=%d body=%s", status, body)
	}
	if _, err := gw.CallTool(context.Background(), aSess.ID, ToolGoalComplete, json.RawMessage(`{"summary":"x","evidence":"y","target_session_id":"sess-b"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("target_session_id naming another session must be capability_denied, got %v", err)
	}

	// 2. Identity fields forged in JSON args are ignored: the handler sees the token's session.
	status, body = postMCP(t, ep, aToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"goal_complete","arguments":{"summary":"x","evidence":"y","caller_session_id":"sess-b","session_id":"self"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"isError":false`) {
		t.Fatalf("own call should succeed, got status=%d body=%s", status, body)
	}
	if lastCaller.SessionID != aSess.ID {
		t.Fatalf("handler received untrusted/wrong caller identity: %+v", lastCaller)
	}
}

func TestGatewayConcurrentRaceSafety(t *testing.T) {
	var phaseMu sync.RWMutex
	phase := "plan"

	gw, err := NewGateway(Options{
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			phaseMu.RLock()
			cur := phase
			phaseMu.RUnlock()
			return &agentproto.Session{
				ID: sessionID,
				Schedulers: agentproto.SessionSchedulers{
					Goal:         &agentproto.GoalState{Status: "active"},
					Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: cur},
				},
			}, true
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	if err := gw.SetToolHandler(ToolPlanExit, func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}
	if err := gw.SetToolHandler(ToolPlanEnter, func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}
	if err := gw.SetToolHandler(ToolGoalComplete, func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}

	baseSess := &agentproto.Session{
		ID: "sess-race",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "plan"},
		},
	}
	ep, tok, err := gw.AttachSession(baseSess)
	if err != nil {
		t.Fatalf("AttachSession: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if j%2 == 0 {
					phaseMu.Lock()
					phase = "execute"
					phaseMu.Unlock()
					gw.GateToolsUntil(baseSess.ID, []string{ToolPlanEnter})
				} else {
					phaseMu.Lock()
					phase = "plan"
					phaseMu.Unlock()
					gw.ClearToolGate(baseSess.ID)
				}
				_, _ = gw.CallTool(context.Background(), baseSess.ID, ToolGoalComplete, json.RawMessage(`{"summary":"s","evidence":"e"}`))
				_, _ = postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
				gw.NotifyToolsChanged(baseSess.ID)
			}
		}(i)
	}
	wg.Wait()
}

func TestCustomToolRegisterToolOverride(t *testing.T) {
	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	if err := gw.RegisterTool(ToolDecl{
		Name:        "custom_member_tool",
		Description: "Room-member-only custom control tool",
		ExposeToModel: func(sess *agentproto.Session) bool {
			return sess != nil && sess.Schedulers.Room != nil
		},
		TargetCheck: TargetCallerSelf,
	}, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]string{"session": caller.SessionID})
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	memberSess := &agentproto.Session{
		ID:      "sess-m",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember, SpawnedBySessionID: "sess-o"},
		Schedulers: agentproto.SessionSchedulers{
			Room: &agentproto.RoomBinding{RoomID: "room-9", MemberID: "m"},
		},
	}
	outsiderSess := &agentproto.Session{
		ID:      "sess-x",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active"},
		},
	}
	_, _, _ = gw.AttachSession(memberSess)
	_, _, _ = gw.AttachSession(outsiderSess)

	if _, err := gw.CallTool(context.Background(), outsiderSess.ID, "custom_member_tool", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("session the custom tool is not exposed to expected ErrCapabilityDenied, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), memberSess.ID, "custom_member_tool", json.RawMessage(`{"session_id":"sess-x"}`)); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("custom caller-self tool targeting another session expected ErrCapabilityDenied, got %v", err)
	}
	res, err := gw.CallTool(context.Background(), memberSess.ID, "custom_member_tool", nil)
	if err != nil || !strings.Contains(string(res), `"sess-m"`) {
		t.Fatalf("member calling custom tool failed: res=%s err=%v", string(res), err)
	}
}

func TestNonRootGoalCompleteRestrictions(t *testing.T) {
	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	if err := gw.SetToolHandler(ToolGoalComplete, func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("SetToolHandler: %v", err)
	}

	// Non-root child sessions (sidechat, subagent, parented child) NEVER expose or allow goal_complete.
	nonRootCases := []*agentproto.Session{
		{
			ID:      "sess-sidechat-fleeting",
			Lineage: agentproto.SessionLineage{ParentSessionID: "root-1", Kind: agentproto.LineageKindSideChatFleeting},
			Schedulers: agentproto.SessionSchedulers{
				Goal: &agentproto.GoalState{Status: "active"},
			},
		},
		{
			ID:               "sess-subagent",
			Lineage:          agentproto.SessionLineage{ParentSessionID: "root-1", Kind: agentproto.LineageKindSubagent},
			ProviderSubagent: &agentproto.ProviderSubagentMeta{Origin: agentproto.SubagentOriginAppOwned},
			Schedulers: agentproto.SessionSchedulers{
				Goal: &agentproto.GoalState{Status: "active"},
			},
		},
		{
			ID:      "sess-parented-child",
			Lineage: agentproto.SessionLineage{ParentSessionID: "root-1", Kind: agentproto.LineageKindRoot},
			Schedulers: agentproto.SessionSchedulers{
				Goal: &agentproto.GoalState{Status: "active"},
			},
		},
	}
	for _, child := range nonRootCases {
		got := toolNames(gw.VisibleTools(child))
		if slices.Contains(got, ToolGoalComplete) {
			t.Fatalf("non-root session %s must not expose goal_complete, got %v", child.ID, got)
		}
		if child.IsSideChat() {
			wantSidechat := []string{ToolTask, ToolFlow, ToolSessionList, ToolSessionRead, ToolSessionSearch}
			if !slices.Equal(got, wantSidechat) {
				t.Fatalf("sidechat session %s expected %v, got %v", child.ID, wantSidechat, got)
			}
		} else if len(got) != 0 {
			t.Fatalf("non-root session %s expected 0 tools, got %v", child.ID, got)
		}
		_, _, _ = gw.AttachSession(child)
		if _, err := gw.CallTool(context.Background(), child.ID, ToolGoalComplete, json.RawMessage(`{"summary":"x","evidence":"y"}`)); !IsCapabilityDenied(err) {
			t.Fatalf("non-root session %s calling goal_complete must be capability_denied, got %v", child.ID, err)
		}
	}
}

func TestRegisterToolPreservesBuiltInTargetCheckOnCustomExpose(t *testing.T) {
	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	builtin, ok := builtInDeclByName(ToolWorktreeStatus)
	if !ok || builtin.TargetCheck == TargetCallerSelf {
		t.Fatalf("worktree_status must be a built-in with its own target check, got %+v", builtin)
	}
	// Registering a built-in with a custom ExposeToModel and an omitted
	// (zero-value) TargetCheck MUST keep the built-in check, not downgrade to TargetCallerSelf.
	if err := gw.RegisterTool(ToolDecl{
		Name:          ToolWorktreeStatus,
		ExposeToModel: func(*agentproto.Session) bool { return true },
	}, func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}
	gw.mu.RLock()
	got := gw.tools[ToolWorktreeStatus].decl.TargetCheck
	gw.mu.RUnlock()
	if got != builtin.TargetCheck {
		t.Fatalf("custom expose downgraded the built-in target check: got %v want %v", got, builtin.TargetCheck)
	}
}

func TestAttachSessionCloseAtomicRaceSafety(t *testing.T) {
	// Regression #3: Concurrent AttachSession vs Close must NEVER leave a minted token
	// or cached session alive after Close() returns.
	for round := 0; round < 20; round++ {
		gw, err := NewGateway(Options{DisableHTTP: true})
		if err != nil {
			t.Fatalf("NewGateway: %v", err)
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				sess := &agentproto.Session{
					ID: "sess-race-close-" + string(rune('a'+idx)),
					Schedulers: agentproto.SessionSchedulers{
						Goal: &agentproto.GoalState{Status: "active"},
					},
				}
				_, _, _ = gw.AttachSession(sess)
			}(i)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = gw.Close()
		}()
		close(start)
		wg.Wait()

		if count := gw.TokenRegistry().ActiveHashCount(); count != 0 {
			t.Fatalf("round %d: expected 0 active tokens after Close(), got %d", round, count)
		}
		gw.mu.RLock()
		sessCount := len(gw.sessions)
		gw.mu.RUnlock()
		if sessCount != 0 {
			t.Fatalf("round %d: expected 0 cached sessions after Close(), got %d", round, sessCount)
		}
		if _, _, err := gw.AttachSession(&agentproto.Session{
			ID:         "sess-after-close",
			Schedulers: agentproto.SessionSchedulers{Goal: &agentproto.GoalState{Status: "active"}},
		}); err == nil {
			t.Fatalf("round %d: AttachSession after Close() must fail", round)
		}
	}
}

func TestLazyHTTPStartsOnlyOnActiveSchedulerAttach(t *testing.T) {
	gw, err := NewGateway(Options{LazyHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway(LazyHTTP): %v", err)
	}
	defer func() { _ = gw.Close() }()

	if ep := gw.EndpointURL(); ep != "" {
		t.Fatalf("expected empty EndpointURL before any active scheduler attaches, got %q", ep)
	}

	// Ineligible hidden subagent session must NOT start the HTTP listener.
	hidden := &agentproto.Session{
		ID:               "sess-hidden",
		Lineage:          agentproto.SessionLineage{ParentSessionID: "root", Kind: agentproto.LineageKindSubagent},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{Origin: agentproto.SubagentOriginAppOwned},
	}
	ep, tok, err := gw.AttachSession(hidden)
	if err != nil {
		t.Fatalf("AttachSession(hidden): %v", err)
	}
	if ep != "" || tok != "" {
		t.Fatalf("expected empty endpoint/token for ineligible hidden session, got (%q, %q)", ep, tok)
	}
	if got := gw.EndpointURL(); got != "" {
		t.Fatalf("ineligible session must not start lazy HTTP listener, got %q", got)
	}

	// Active scheduler session starts the HTTP listener lazily and serves /mcp.
	active := &agentproto.Session{
		ID: "sess-active",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active", Objective: "test"},
		},
	}
	ep, tok, err = gw.AttachSession(active)
	if err != nil {
		t.Fatalf("AttachSession(active): %v", err)
	}
	if ep == "" || tok == "" {
		t.Fatalf("expected non-empty endpoint and token for active session, got (%q, %q)", ep, tok)
	}
	status, body := postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if status != http.StatusOK || !strings.Contains(body, ToolGoalComplete) {
		t.Fatalf("expected HTTP 200 with %s, got status=%d body=%s", ToolGoalComplete, status, body)
	}
}

func TestCtrlMCPDirectToolsHeaderFiltering(t *testing.T) {
	sess := &agentproto.Session{
		ID: "sess-direct-filter",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active", Objective: "ship"},
		},
	}
	gw, err := NewGateway(Options{
		SessionLookup: func(id string) (*agentproto.Session, bool) {
			if id == sess.ID {
				cp := agentproto.CloneSession(*sess)
				return &cp, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	ep, tok, err := gw.AttachSession(sess)
	if err != nil || ep == "" || tok == "" {
		t.Fatalf("AttachSession: ep=%q tok=%q err=%v", ep, tok, err)
	}

	postList := func(hdrName, hdrVal string) []string {
		req, err := http.NewRequest(http.MethodPost, ep, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		if hdrName != "" {
			req.Header.Set(hdrName, hdrVal)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s): %v", hdrName, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("tools/list (%s) status=%d", hdrName, resp.StatusCode)
		}
		var out struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode tools/list: %v", err)
		}
		names := make([]string, 0, len(out.Result.Tools))
		for _, tl := range out.Result.Tools {
			names = append(names, tl.Name)
		}
		return names
	}

	directOnly := postList("X-Kong-Direct-Tools", "1")
	excluded := postList("X-Kong-Exclude-Direct-Tools", "1")
	if !slices.Contains(directOnly, ToolGoalComplete) || slices.Contains(directOnly, ToolSessionList) {
		t.Fatalf("unexpected direct-only tools: %v", directOnly)
	}
	if slices.Contains(excluded, ToolGoalComplete) || !slices.Contains(excluded, ToolSessionList) {
		t.Fatalf("unexpected excluded-direct tools: %v", excluded)
	}
}

func TestToolsListMarksReadToolsWithoutClientApproval(t *testing.T) {
	sess := &agentproto.Session{
		ID: "sess-readonly-hints",
		Schedulers: agentproto.SessionSchedulers{
			Goal: &agentproto.GoalState{Status: "active", Objective: "chart the revenue"},
		},
	}
	gw, err := NewGateway(Options{
		SessionLookup: func(id string) (*agentproto.Session, bool) {
			if id == sess.ID {
				cp := agentproto.CloneSession(*sess)
				return &cp, true
			}
			return nil, false
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()
	ep, tok, err := gw.AttachSession(sess)
	if err != nil || ep == "" || tok == "" {
		t.Fatalf("AttachSession: ep=%q tok=%q err=%v", ep, tok, err)
	}

	status, body := postMCP(t, ep, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d body=%s", status, body)
	}
	type toolAnnotations struct {
		ReadOnlyHint bool `json:"readOnlyHint"`
	}
	var out struct {
		Result struct {
			Tools []struct {
				Name        string           `json:"name"`
				Annotations *toolAnnotations `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	byName := make(map[string]*toolAnnotations, len(out.Result.Tools))
	for _, tool := range out.Result.Tools {
		byName[tool.Name] = tool.Annotations
	}
	renderAnnotations, ok := byName[ToolRenderHTML]
	if !ok {
		t.Fatalf("tools/list missing %s: %s", ToolRenderHTML, body)
	}
	if renderAnnotations == nil || !renderAnnotations.ReadOnlyHint {
		t.Fatalf("%s must advertise readOnlyHint so clients skip their approval prompt, got %+v", ToolRenderHTML, renderAnnotations)
	}
	if serviceAnnotations, ok := byName[ToolServiceStart]; !ok {
		t.Fatalf("tools/list missing %s: %s", ToolServiceStart, body)
	} else if serviceAnnotations != nil && serviceAnnotations.ReadOnlyHint {
		t.Fatalf("%s is a write tool and must not advertise readOnlyHint", ToolServiceStart)
	}
}

func postMCP(t *testing.T, endpoint, token, payload string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewBufferString(payload))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s): %v", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}
