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
		ToolRenderUI,
		ToolPreviewHTML,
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

	// 5. Swarm Coordinator (+ Goal + optional Orchestrator passthrough).
	coordSess := &agentproto.Session{
		ID:      "sess-coord",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SwarmID: "sw-1", Role: agentproto.SessionRoleCoordinator},
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "plan"},
			Swarm:        &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "coordinator", CoordinatorPassthrough: true},
		},
	}
	coordTools := gw.VisibleTools(coordSess)
	wantCoord := withRootSessionTools(ToolGoalComplete, ToolSwarmManage, ToolSwarmPost, ToolSwarmBoard, ToolSwarmWait)
	if got := toolNames(coordTools); !slices.Equal(got, wantCoord) {
		t.Fatalf("coordinator expected %v, got %v", wantCoord, got)
	}
	for _, td := range coordTools {
		if td.Name == ToolSwarmManage {
			if !strings.Contains(string(td.InputSchema), `"title"`) || !strings.Contains(string(td.InputSchema), `"end"`) {
				t.Fatalf("coordinator swarm_manage schema must include title/end, got %s", string(td.InputSchema))
			}
		}
	}

	// 6. Swarm Worker (+ embedded Orchestrator, NEVER goal_complete even if Goal pointer were present).
	workerExec := &agentproto.Session{
		ID: "sess-worker-1",
		Lineage: agentproto.SessionLineage{
			ParentSessionID: "sess-coord",
			Kind:            agentproto.LineageKindSwarmChild,
			SwarmID:         "sw-1",
			Role:            agentproto.SessionRoleWorker,
		},
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"}, // must STILL never expose goal_complete on Worker
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "execute"},
			Swarm:        &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "worker-1"},
		},
	}
	workerTools := gw.VisibleTools(workerExec)
	wantWorker := []string{ToolPlanEnter, ToolSwarmManage, ToolSwarmPost, ToolSwarmBoard, ToolSwarmWait, ToolSessionList, ToolSessionRead, ToolSessionSearch}
	if got := toolNames(workerTools); !slices.Equal(got, wantWorker) {
		t.Fatalf("worker expected %v (never goal_complete), got %v", wantWorker, got)
	}
	for _, td := range workerTools {
		if td.Name == ToolSwarmManage {
			if strings.Contains(string(td.InputSchema), `"title"`) || strings.Contains(string(td.InputSchema), `"end"`) {
				t.Fatalf("worker swarm_manage schema must be narrowed without title/end, got %s", string(td.InputSchema))
			}
		}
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
	coordSess := &agentproto.Session{
		ID:      "sess-coord",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SwarmID: "sw-1", Role: agentproto.SessionRoleCoordinator},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "coordinator"},
		},
	}
	worker1Sess := &agentproto.Session{
		ID: "sess-w1",
		Lineage: agentproto.SessionLineage{
			ParentSessionID: "sess-coord",
			Kind:            agentproto.LineageKindSwarmChild,
			SwarmID:         "sw-1",
			Role:            agentproto.SessionRoleWorker,
		},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "w1"},
		},
	}
	killedWorkerSess := &agentproto.Session{
		ID: "sess-killed",
		Lineage: agentproto.SessionLineage{
			ParentSessionID: "sess-coord",
			Kind:            agentproto.LineageKindSwarmChild,
			SwarmID:         "sw-1",
			Role:            agentproto.SessionRoleWorker,
		},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "killed-w"},
		},
	}

	sessions := map[string]*agentproto.Session{
		coordSess.ID:        coordSess,
		worker1Sess.ID:      worker1Sess,
		killedWorkerSess.ID: killedWorkerSess,
	}
	membersByName := map[string]SwarmMemberInfo{
		"coordinator": {SwarmID: "sw-1", SessionID: "sess-coord", MemberName: "coordinator", Role: agentproto.SessionRoleCoordinator},
		"w1":          {SwarmID: "sw-1", SessionID: "sess-w1", MemberName: "w1", Role: agentproto.SessionRoleWorker, SpawnedBy: "coordinator", ParentSessionID: "sess-coord"},
		"w2":          {SwarmID: "sw-1", SessionID: "sess-w2", MemberName: "w2", Role: agentproto.SessionRoleWorker, SpawnedBy: "coordinator", ParentSessionID: "sess-coord"},
		"w1-helper":   {SwarmID: "sw-1", SessionID: "sess-w1-helper", MemberName: "w1-helper", Role: agentproto.SessionRoleWorker, SpawnedBy: "w1", ParentSessionID: "sess-w1"},
		"killed-w":    {SwarmID: "sw-1", SessionID: "sess-killed", MemberName: "killed-w", Role: agentproto.SessionRoleWorker, SpawnedBy: "coordinator", ParentSessionID: "sess-coord", Killed: true},
	}
	membersBySess := map[string]SwarmMemberInfo{}
	for _, info := range membersByName {
		membersBySess[info.SessionID] = info
	}

	gw, err := NewGateway(Options{
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			s, ok := sessions[sessionID]
			return s, ok
		},
		SwarmAuth: SwarmAuthFuncs{
			MemberFn: func(swarmID, memberName string) (SwarmMemberInfo, bool) {
				info, ok := membersByName[memberName]
				if !ok || info.SwarmID != swarmID {
					return SwarmMemberInfo{}, false
				}
				return info, true
			},
			SessionMemberFn: func(sessionID string) (SwarmMemberInfo, bool) {
				info, ok := membersBySess[sessionID]
				return info, ok
			},
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	var lastCaller CallerIdentity
	okHandler := func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		lastCaller = caller
		return json.RawMessage(`{"ok":true}`), nil
	}
	for _, tool := range []string{ToolSwarmManage, ToolSwarmPost, ToolSwarmBoard, ToolSwarmWait} {
		if err := gw.SetToolHandler(tool, okHandler); err != nil {
			t.Fatalf("SetToolHandler(%s): %v", tool, err)
		}
	}

	ep, w1Token, err := gw.AttachSession(worker1Sess)
	if err != nil {
		t.Fatalf("AttachSession w1: %v", err)
	}
	_, coordToken, err := gw.AttachSession(coordSess)
	if err != nil {
		t.Fatalf("AttachSession coord: %v", err)
	}

	// 1. Worker attempting to kill peer w2 (not created by w1) -> capability_denied.
	status, body := postMCP(t, ep, w1Token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"swarm_manage","arguments":{"action":"kill","name":"w2"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"capability_denied"`) {
		t.Fatalf("worker killing peer must be capability_denied, got status=%d body=%s", status, body)
	}

	// 2. Worker attempting to forge coordinator identity via JSON args -> MUST STILL BE capability_denied!
	status, body = postMCP(t, ep, w1Token, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"swarm_manage","arguments":{"action":"title","title":"hijacked","caller_session_id":"sess-coord","role":"coordinator","session_id":"sess-coord"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"capability_denied"`) {
		t.Fatalf("worker forging coordinator in JSON args must be capability_denied, got status=%d body=%s", status, body)
	}

	// 3. Worker attempting to kill itself -> capability_denied.
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"kill","name":"w1"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("worker killing self must be capability_denied, got %v", err)
	}

	// 4. Worker killing its OWN spawned helper (w1-helper) -> ALLOWED, and caller identity is strictly w1.
	status, body = postMCP(t, ep, w1Token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"swarm_manage","arguments":{"action":"kill","name":"w1-helper","caller_session_id":"sess-coord"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"isError":false`) {
		t.Fatalf("worker killing owned helper should succeed, got status=%d body=%s", status, body)
	}
	if lastCaller.SessionID != "sess-w1" || lastCaller.MemberName != "w1" || lastCaller.Role != agentproto.SessionRoleWorker {
		t.Fatalf("handler received untrusted/wrong caller identity: %+v", lastCaller)
	}

	// 5. Worker switching own model (omitted or self) & owned helper model -> ALLOWED; peer w2 model -> capability_denied.
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"model","model":"gpt-5.4"}`)); err != nil {
		t.Fatalf("worker switching own model (omitted name) failed: %v", err)
	}
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"model","name":"w1","model":"gpt-5.4"}`)); err != nil {
		t.Fatalf("worker switching own model (explicit name) failed: %v", err)
	}
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"model","name":"w1-helper","model":"gpt-5.4"}`)); err != nil {
		t.Fatalf("worker switching owned helper model failed: %v", err)
	}
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"model","name":"w2","model":"gpt-5.4"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("worker switching peer w2 model must be capability_denied, got %v", err)
	}

	// 6. Worker calling Coordinator-only end action -> capability_denied; Coordinator calling title/end/kill w2 -> ALLOWED.
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"end"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("worker calling end must be capability_denied, got %v", err)
	}
	status, body = postMCP(t, ep, coordToken, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"swarm_manage","arguments":{"action":"title","title":"Wave 1"}}}`)
	if status != http.StatusOK || !strings.Contains(body, `"isError":false`) {
		t.Fatalf("coordinator title action failed: status=%d body=%s", status, body)
	}
	if _, err := gw.CallTool(context.Background(), coordSess.ID, ToolSwarmManage, json.RawMessage(`{"action":"kill","name":"w2"}`)); err != nil {
		t.Fatalf("coordinator kill w2 failed: %v", err)
	}

	// 7. Cross-Swarm board write attempt -> capability_denied.
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmPost, json.RawMessage(`{"swarm_id":"sw-other","text":"leak"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("cross-swarm post must be capability_denied, got %v", err)
	}

	// 8. Killed Swarm member cannot invoke swarm_post or swarm_wait -> capability_denied.
	if _, err := gw.CallTool(context.Background(), killedWorkerSess.ID, ToolSwarmPost, json.RawMessage(`{"text":"zombie"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("killed member post must be capability_denied, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), killedWorkerSess.ID, ToolSwarmWait, json.RawMessage(`{"since":1}`)); !IsCapabilityDenied(err) {
		t.Fatalf("killed member wait must be capability_denied, got %v", err)
	}

	// 9. TargetCallerSelf forging another session_id -> capability_denied.
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmWait, json.RawMessage(`{"since":1,"session_id":"sess-coord"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("caller-self tool targeting another session must be capability_denied, got %v", err)
	}

	// 10. Alias-confusion attack (peer name + owned target_session_id) -> capability_denied.
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"kill","name":"w2","target_session_id":"sess-w1-helper"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("alias-confusion kill must be capability_denied, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), worker1Sess.ID, ToolSwarmManage, json.RawMessage(`{"action":"model","name":"w1","target":"w2"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("conflicting target names must be capability_denied, got %v", err)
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
		Name:        "custom_coord_tool",
		Description: "Coordinator-only custom control tool",
		ExposeToModel: func(sess *agentproto.Session) bool {
			return sess != nil && sess.Schedulers.Swarm != nil
		},
		TargetCheck: TargetCoordinatorOnly,
	}, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]string{"role": caller.Role})
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	workerSess := &agentproto.Session{
		ID:      "sess-w",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSwarmChild, SwarmID: "sw-9", Role: agentproto.SessionRoleWorker},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-9", MemberName: "w"},
		},
	}
	coordSess := &agentproto.Session{
		ID:      "sess-c",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SwarmID: "sw-9", Role: agentproto.SessionRoleCoordinator},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-9", MemberName: "coordinator"},
		},
	}
	_, _, _ = gw.AttachSession(workerSess)
	_, _, _ = gw.AttachSession(coordSess)

	if _, err := gw.CallTool(context.Background(), workerSess.ID, "custom_coord_tool", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("worker calling TargetCoordinatorOnly custom tool expected ErrCapabilityDenied, got %v", err)
	}
	res, err := gw.CallTool(context.Background(), coordSess.ID, "custom_coord_tool", nil)
	if err != nil || !strings.Contains(string(res), `"coordinator"`) {
		t.Fatalf("coordinator calling custom tool failed: res=%s err=%v", string(res), err)
	}
}

func TestUnboundSwarmAndNonRootGoalCompleteRestrictions(t *testing.T) {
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

	// Regression #1a: Unbound &SwarmBinding{} (empty SwarmID) must NOT expose swarm_* tools,
	// must NOT suppress orc_* tools, and must NOT bypass hiding goal_complete in execute phase.
	unboundSwarmExec := &agentproto.Session{
		ID: "sess-unbound-swarm-exec",
		Schedulers: agentproto.SessionSchedulers{
			Goal:         &agentproto.GoalState{Status: "active"},
			Orchestrator: &agentproto.OrchestratorState{Enabled: true, Phase: "execute"},
			Swarm:        &agentproto.SwarmBinding{}, // empty SwarmID
		},
	}
	if got := toolNames(gw.VisibleTools(unboundSwarmExec)); !slices.Equal(got, withRootSessionTools(ToolPlanEnter)) {
		t.Fatalf("unbound SwarmBinding in execute phase must expose %v, got %v", withRootSessionTools(ToolPlanEnter), got)
	}
	_, _, _ = gw.AttachSession(unboundSwarmExec)
	if _, err := gw.CallTool(context.Background(), unboundSwarmExec.ID, ToolGoalComplete, json.RawMessage(`{"summary":"x","evidence":"y"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("unbound SwarmBinding in execute phase must deny goal_complete, got %v", err)
	}

	// Regression #1b: Non-root child sessions (sidechat, subagent, parented child) NEVER expose or allow goal_complete.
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
			wantSidechat := []string{ToolSessionList, ToolSessionRead, ToolSessionSearch}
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
	killedSess := &agentproto.Session{
		ID:      "sess-killed-reg",
		Lineage: agentproto.SessionLineage{ParentSessionID: "root", Kind: agentproto.LineageKindSwarmChild, SwarmID: "sw-1", Role: agentproto.SessionRoleWorker},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "killed-w"},
		},
	}
	activeSess := &agentproto.Session{
		ID:      "sess-active-reg",
		Lineage: agentproto.SessionLineage{ParentSessionID: "root", Kind: agentproto.LineageKindSwarmChild, SwarmID: "sw-1", Role: agentproto.SessionRoleWorker},
		Schedulers: agentproto.SessionSchedulers{
			Swarm: &agentproto.SwarmBinding{SwarmID: "sw-1", MemberName: "active-w"},
		},
	}

	gw, err := NewGateway(Options{
		DisableHTTP: true,
		SwarmAuth: SwarmAuthFuncs{
			SessionMemberFn: func(sessionID string) (SwarmMemberInfo, bool) {
				switch sessionID {
				case killedSess.ID:
					return SwarmMemberInfo{SwarmID: "sw-1", SessionID: killedSess.ID, MemberName: "killed-w", Role: agentproto.SessionRoleWorker, Killed: true}, true
				case activeSess.ID:
					return SwarmMemberInfo{SwarmID: "sw-1", SessionID: activeSess.ID, MemberName: "active-w", Role: agentproto.SessionRoleWorker, Killed: false}, true
				default:
					return SwarmMemberInfo{}, false
				}
			},
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	// Regression #2: Registering built-in ToolSwarmPost with a custom ExposeToModel
	// and omitted (zero-value) TargetCheck MUST preserve TargetSwarmMember, not downgrade to TargetCallerSelf.
	if err := gw.RegisterTool(ToolDecl{
		Name: ToolSwarmPost,
		ExposeToModel: func(sess *agentproto.Session) bool {
			return sess != nil && sess.Schedulers.Swarm != nil
		},
	}, func(_ context.Context, _ CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"ok":true}`), nil
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	_, _, _ = gw.AttachSession(killedSess)
	_, _, _ = gw.AttachSession(activeSess)

	if _, err := gw.CallTool(context.Background(), killedSess.ID, ToolSwarmPost, json.RawMessage(`{"text":"hi"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("killed member must be rejected by preserved TargetSwarmMember, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), activeSess.ID, ToolSwarmPost, json.RawMessage(`{"swarm_id":"sw-other","text":"leak"}`)); !IsCapabilityDenied(err) {
		t.Fatalf("cross-swarm post must be rejected by preserved TargetSwarmMember, got %v", err)
	}
	if _, err := gw.CallTool(context.Background(), activeSess.ID, ToolSwarmPost, json.RawMessage(`{"text":"hello"}`)); err != nil {
		t.Fatalf("active member same-swarm post should succeed, got %v", err)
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
