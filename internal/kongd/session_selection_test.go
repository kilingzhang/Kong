//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
)

func TestSessionSelectionRPCAndRoundTripCrossEngineSwitch(t *testing.T) {
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "codex reply: "+req.Prompt, "")
	})
	claudeDrv := newScriptedMockDriver(agentproto.DriverClaude, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "claude reply: "+req.Prompt, "")
	})

	srv, projID, _ := newTestSchedulingServer(t, codexDrv, claudeDrv, nil)

	// 1. Create empty Codex session and verify agent.session.set_selection works in place.
	var createResp struct {
		Session agentproto.Session `json:"session"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.session.create", map[string]any{
		"project_id": projID,
		"engine":     agentproto.EngineCodex,
		"model":      "gpt-5.4",
	}, &createResp); apiErr != nil {
		t.Fatalf("create session: %v", apiErr)
	}
	sessID := createResp.Session.ID

	var selResp struct {
		Session agentproto.Session `json:"session"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.session.set_selection", map[string]any{
		"session_id":       sessID,
		"engine":           agentproto.EngineCodex,
		"model":            "gpt-5.4-mini",
		"reasoning_effort": "high",
	}, &selResp); apiErr != nil {
		t.Fatalf("agent.session.set_selection: %v", apiErr)
	}
	if selResp.Session.UserSelection.Model != "gpt-5.4-mini" || selResp.Session.UserSelection.Effort != "high" {
		t.Fatalf("expected updated selection, got %+v", selResp.Session.UserSelection)
	}

	realTurns := func(drv *scriptedMockDriver) []mockTurnRecord {
		var out []mockTurnRecord
		for _, rec := range drv.TurnRecords() {
			if !strings.HasSuffix(rec.SessionID, ":handoff-sample") {
				out = append(out, rec)
			}
		}
		return out
	}
	realOpens := func(drv *scriptedMockDriver) []agentsvc.ProviderSessionConfig {
		var out []agentsvc.ProviderSessionConfig
		for _, cfg := range drv.OpenConfigs() {
			if !strings.HasSuffix(cfg.SessionID, ":handoff-sample") {
				out = append(out, cfg)
			}
		}
		return out
	}

	// 2. Turn 1 on Codex.
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "first turn on codex",
	}, nil); apiErr != nil {
		t.Fatalf("turn 1: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 1 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(realTurns(codexDrv)) == 1
	})
	cur, _, _ := srv.agent.FindSession(sessID)
	codexNativeID := cur.NativeThreadIDForEngine(agentproto.EngineCodex)
	if codexNativeID == "" {
		t.Fatalf("expected codex native thread bound, got %+v", cur.ProviderThreads)
	}

	// 3. Turn 2 switches to Claude with default model (empty) -> must NOT leak Codex model "gpt-5.4-mini"!
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "second turn on claude",
		"engine":     agentproto.EngineClaude,
	}, nil); apiErr != nil {
		t.Fatalf("turn 2: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 2 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(realTurns(claudeDrv)) == 1
	})
	if claudeTurns := realTurns(claudeDrv); claudeTurns[0].Model == "gpt-5.4-mini" || claudeTurns[0].Effort == "high" {
		t.Fatalf("cross-engine switch leaked previous engine model/effort into Claude: %+v", claudeTurns[0])
	}

	// 4. Turn 3 switches BACK to Codex -> reuses original Codex NativeThreadID on the SAME Session.ID!
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "third turn back on codex",
		"engine":     agentproto.EngineCodex,
		"model":      "gpt-5.4",
	}, nil); apiErr != nil {
		t.Fatalf("turn 3: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 3 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(realTurns(codexDrv)) == 2
	})
	codexOpens := realOpens(codexDrv)
	if len(codexOpens) < 2 || codexOpens[1].ResumeNativeThreadID != codexNativeID {
		t.Fatalf("expected returning to Codex to resume original native thread %q, got opens=%+v", codexNativeID, codexOpens)
	}
	// Cache-stability invariant: Codex pt-1 was opened with 0 MCP tools on Turn 1, so returning
	// to pt-1 on Turn 3 MUST NOT mutate its MCP tool schema by injecting kong_thread_read, while
	// brand-new Claude pt-2 gets kong_thread_read from Turn 1 of pt-2 and keeps it on Turn 4.
	if len(codexOpens[0].DynamicTools) != 0 || len(codexOpens[1].DynamicTools) != 0 || codexOpens[1].MCPEndpointURL != "" {
		t.Fatalf("expected Codex pt-1 tool schema to stay invariant (0 MCP tools) across Turn 1 and Turn 3, got open0=%+v open1=%+v", codexOpens[0].DynamicTools, codexOpens[1].DynamicTools)
	}
	claudeOpens := realOpens(claudeDrv)
	if len(claudeOpens) != 1 || len(claudeOpens[0].DynamicTools) != 1 || claudeOpens[0].DynamicTools[0].Name != "kong_thread_read" {
		t.Fatalf("expected brand-new Claude pt-2 to attach kong_thread_read from its first turn, got %+v", claudeOpens)
	}
	codexTurns := realTurns(codexDrv)
	if codexTurns[1].Handoff == nil {
		t.Fatalf("expected handoff on return to Codex, got nil")
	}
	if codexTurns[1].Handoff.Kind != "agent_switch_handoff" && codexTurns[1].Handoff.Kind != "user_switch" {
		t.Fatalf("unexpected handoff kind on return to Codex: %+v", codexTurns[1].Handoff)
	}
	if strings.Contains(codexTurns[1].Handoff.Instruction, "kong_thread_read") {
		t.Fatalf("expected delta handoff to Codex pt-1 (no kong_thread_read tool) to omit kong_thread_read hint, got %q", codexTurns[1].Handoff.Instruction)
	}
	// Turn 4 switches BACK to Claude pt-2 -> keeps the exact same [kong_thread_read] tool schema.
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "fourth turn back on claude",
		"engine":     agentproto.EngineClaude,
	}, nil); apiErr != nil {
		t.Fatalf("turn 4: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 4 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(realTurns(claudeDrv)) == 2
	})
	claudeOpens = realOpens(claudeDrv)
	if len(claudeOpens) < 2 || len(claudeOpens[1].DynamicTools) != 1 || claudeOpens[1].DynamicTools[0].Name != "kong_thread_read" {
		t.Fatalf("expected returning to Claude pt-2 to preserve exact [kong_thread_read] tool schema, got %+v", claudeOpens)
	}
	cur, _, _ = srv.agent.FindSession(sessID)
	if cur.ID != sessID || cur.EffectiveEngine() != agentproto.EngineClaude || len(cur.ProviderThreads) != 2 {
		t.Fatalf("expected same session with 2 provider threads on Claude, got id=%q eng=%q threads=%+v", cur.ID, cur.EffectiveEngine(), cur.ProviderThreads)
	}
	if cur.ProviderThreads[0].ThreadReadToolAttached || !cur.ProviderThreads[1].ThreadReadToolAttached {
		t.Fatalf("expected per-thread ThreadReadToolAttached=[false,true], got %+v", cur.ProviderThreads)
	}
	// Verify default cross-engine switch used zero-latency deterministic handoff (ZERO :handoff-sample LLM calls!).
	for _, rec := range codexDrv.TurnRecords() {
		if strings.HasSuffix(rec.SessionID, ":handoff-sample") {
			t.Fatalf("expected zero warm LLM handoff-sample calls by default, got %+v", rec)
		}
	}
	for _, rec := range claudeDrv.TurnRecords() {
		if strings.HasSuffix(rec.SessionID, ":handoff-sample") {
			t.Fatalf("expected zero warm LLM handoff-sample calls by default, got %+v", rec)
		}
	}
}

func TestCrossEngineSwitchDefersHandoffPastSlashCommandAndEmitsNotice(t *testing.T) {
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "codex reply: "+req.Prompt, "")
	})
	claudeDrv := newScriptedMockDriver(agentproto.DriverClaude, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "claude reply: "+req.Prompt, "")
	})

	srv, projID, _ := newTestSchedulingServer(t, codexDrv, claudeDrv, nil)

	var createResp struct {
		Session agentproto.Session `json:"session"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.session.create", map[string]any{
		"project_id": projID,
		"engine":     agentproto.EngineCodex,
		"model":      "gpt-5.4",
	}, &createResp); apiErr != nil {
		t.Fatalf("create session: %v", apiErr)
	}
	sessID := createResp.Session.ID

	// Turn 1 on Codex.
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "Design token verification",
	}, nil); apiErr != nil {
		t.Fatalf("turn 1: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 1 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(codexDrv.TurnRecords()) == 1
	})

	// Turn 2 switches to Claude with a native slash command (/compact):
	// handoff must be deferred (Handoff == nil on slash command), PendingHandoff stored,
	// and a provider_switch timeline event recorded.
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "/compact",
		"engine":     agentproto.EngineClaude,
		"model":      "claude-sonnet-4-6",
	}, nil); apiErr != nil {
		t.Fatalf("turn 2 slash switch: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 2 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(claudeDrv.TurnRecords()) == 1
	})
	claudeTurns := claudeDrv.TurnRecords()
	if claudeTurns[0].Handoff != nil {
		t.Fatalf("expected Handoff deferred past native slash command, got %+v", claudeTurns[0].Handoff)
	}
	cur, _, _ := srv.agent.FindSession(sessID)
	if cur.PendingHandoff == nil || cur.PendingHandoff.ToEngine != agentproto.EngineClaude {
		t.Fatalf("expected PendingHandoff recorded for deferred slash handoff, got %+v", cur.PendingHandoff)
	}

	// Turn 3 sends a regular message on Claude -> deferred handoff is delivered now and PendingHandoff cleared!
	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "Now implement verifyToken",
		"engine":     agentproto.EngineClaude,
		"model":      "claude-sonnet-4-6",
	}, nil); apiErr != nil {
		t.Fatalf("turn 3 regular follow-up: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 3 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && len(claudeDrv.TurnRecords()) == 2
	})
	claudeTurns = claudeDrv.TurnRecords()
	if claudeTurns[1].Handoff == nil || claudeTurns[1].Handoff.Kind != "user_switch" {
		t.Fatalf("expected deferred user_switch HandoffBundle delivered on turn 3, got %+v", claudeTurns[1].Handoff)
	}
	cur, _, _ = srv.agent.FindSession(sessID)
	if cur.PendingHandoff != nil {
		t.Fatalf("expected PendingHandoff cleared after delivery, got %+v", cur.PendingHandoff)
	}

	// Hydrate must include the persisted provider_switch timeline card!
	hyd, err := srv.agent.HydrateSession(context.Background(), sessID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	foundSwitchCard := false
	for _, trn := range hyd.Turns {
		for _, it := range trn.Items {
			if it.Kind == "scheduler_event" && it.SchedulerEvent != nil && it.SchedulerEvent.EventKind == agentproto.EventKindProviderSwitch {
				if it.SchedulerEvent.FromPhase == agentproto.EngineCodex && it.SchedulerEvent.ToPhase == agentproto.EngineClaude {
					foundSwitchCard = true
				}
			}
		}
	}
	if !foundSwitchCard {
		t.Fatalf("expected persisted provider_switch timeline card in HydrateSession, turns=%+v", hyd.Turns)
	}
}

func TestOrchestratorCrossEngineToolSchemaInvariantAcrossCycles(t *testing.T) {
	var (
		plannerTurnNum  atomic.Int32
		executorTurnNum atomic.Int32
		mu              sync.Mutex
		plannerLists    [][]string
		executorLists   [][]string
		seenTokens      []string
	)
	fetchTools := func(ps *scriptedMockSession) ([]string, error) {
		mcpURL, mcpTok := ps.MCPCredentials()
		mu.Lock()
		if mcpTok != "" && !slices.Contains(seenTokens, mcpTok) {
			seenTokens = append(seenTokens, mcpTok)
		}
		mu.Unlock()
		status, body := postControlMCP(t, mcpURL, mcpTok, "tools/list", nil)
		if status != http.StatusOK {
			t.Errorf("tools/list HTTP %d", status)
			return nil, nil
		}
		raw, _ := json.Marshal(body)
		var parsed struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		_ = json.Unmarshal(raw, &parsed)
		names := make([]string, 0, len(parsed.Result.Tools))
		for _, tool := range parsed.Result.Tools {
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		return names, nil
	}

	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		n := plannerTurnNum.Add(1)
		names, _ := fetchTools(ps)
		mu.Lock()
		plannerLists = append(plannerLists, names)
		mu.Unlock()
		mcpURL, mcpTok := ps.MCPCredentials()
		switch n {
		case 1:
			_, _ = postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name":      ctrlmcp.ToolOrcExitPlanMode,
				"arguments": map[string]any{"plan": "Step 1: implement cache check"},
			})
			ps.CompleteTurn(turnID, "completed", "plan v1 approved", "")
		case 2:
			_, _ = postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name":      ctrlmcp.ToolOrcExitPlanMode,
				"arguments": map[string]any{"plan": "Step 2: verify cache invariant"},
			})
			ps.CompleteTurn(turnID, "completed", "plan v2 approved", "")
		default:
			ps.CompleteTurn(turnID, "completed", "done", "")
		}
	})
	claudeDrv := newScriptedMockDriver(agentproto.DriverClaude, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		n := executorTurnNum.Add(1)
		names, _ := fetchTools(ps)
		mu.Lock()
		executorLists = append(executorLists, names)
		mu.Unlock()
		mcpURL, mcpTok := ps.MCPCredentials()
		switch n {
		case 1:
			_, _ = postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name":      ctrlmcp.ToolOrcEnterPlanMode,
				"arguments": map[string]any{"reason": "step 1 done, ready for review"},
			})
			ps.CompleteTurn(turnID, "completed", "exec 1 handback", "")
		default:
			ps.CompleteTurn(turnID, "completed", "exec 2 finished", "")
		}
	})

	srv, projID, _ := newTestSchedulingServer(t, codexDrv, claudeDrv, nil)
	if _, _, err := srv.agent.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotPlanner,
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: "codex:default",
		Model:              "gpt-5.4",
	}); err != nil {
		t.Fatalf("upsert planner profile: %v", err)
	}
	if _, _, err := srv.agent.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-sonnet-4-6",
	}); err != nil {
		t.Fatalf("upsert executor profile: %v", err)
	}

	var createResp struct {
		Session agentproto.Session `json:"session"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.session.create", map[string]any{
		"project_id": projID,
		"engine":     agentproto.EngineCodex,
		"model":      "gpt-5.4",
	}, &createResp); apiErr != nil {
		t.Fatalf("create session: %v", apiErr)
	}
	sessID := createResp.Session.ID

	if apiErr := callRPCJSON(t, srv, "agent.orchestrator.enable", map[string]any{
		"session_id":    sessID,
		"planner_slot":  agentproto.ProfileSlotPlanner,
		"executor_slot": agentproto.ProfileSlotExecutor,
	}, nil); apiErr != nil {
		t.Fatalf("enable orchestrator: %v", apiErr)
	}

	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "Implement feature with planner/executor orchestration",
	}, nil); apiErr != nil {
		t.Fatalf("start orchestrated turn: %v", apiErr)
	}

	waitForCondition(t, 5*time.Second, "2 planner + 2 executor turns settled", func() bool {
		cur, _, ok := srv.agent.FindSession(sessID)
		return ok && cur.Status == "idle" && plannerTurnNum.Load() >= 2 && executorTurnNum.Load() >= 2
	})

	mu.Lock()
	defer mu.Unlock()
	if len(plannerLists) < 2 || len(executorLists) < 2 {
		t.Fatalf("expected >=2 planner and >=2 executor tool snapshots, got planner=%v executor=%v", plannerLists, executorLists)
	}
	for i, got := range plannerLists {
		if !slices.Contains(got, ctrlmcp.ToolOrcExitPlanMode) || slices.Contains(got, ctrlmcp.ToolThreadRead) {
			t.Fatalf("planner turn %d unexpected tools/list: %v", i+1, got)
		}
		if i > 0 && !slices.Equal(got, plannerLists[0]) {
			t.Fatalf("planner turn %d tools/list mutated (cache-busting): got %v, want %v", i+1, got, plannerLists[0])
		}
	}
	for i, got := range executorLists {
		if !slices.Contains(got, ctrlmcp.ToolOrcEnterPlanMode) || slices.Contains(got, ctrlmcp.ToolThreadRead) {
			t.Fatalf("executor turn %d unexpected tools/list: %v", i+1, got)
		}
		if i > 0 && !slices.Equal(got, executorLists[0]) {
			t.Fatalf("executor turn %d tools/list mutated (cache-busting): got %v, want %v", i+1, got, executorLists[0])
		}
	}
	if len(seenTokens) != 1 {
		t.Fatalf("expected single reused MCP Bearer token across cross-engine Planner <-> Executor cycles, got %d distinct tokens", len(seenTokens))
	}
}
