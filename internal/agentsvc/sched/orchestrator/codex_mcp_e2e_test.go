//go:build !ios && !android

package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/orchestrator"
)

type fakeCodexTransport struct {
	mu     sync.Mutex
	notify agentsvc.MockJSONRPCNotificationHandler
	onSend func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)
}

func (f *fakeCodexTransport) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	if f.onSend != nil {
		return f.onSend(ctx, req)
	}
	return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func (f *fakeCodexTransport) Notify(_ context.Context, _ agentsvc.MockJSONRPCNotification) error {
	return nil
}
func (f *fakeCodexTransport) OnNotify(h agentsvc.MockJSONRPCNotificationHandler) {
	f.mu.Lock()
	f.notify = h
	f.mu.Unlock()
}
func (f *fakeCodexTransport) OnRequest(_ agentsvc.MockJSONRPCRequestHandler) {}
func (f *fakeCodexTransport) Close() error                                   { return nil }

func (f *fakeCodexTransport) emitNotify(ctx context.Context, method string, params any) {
	f.mu.Lock()
	h := f.notify
	f.mu.Unlock()
	if h == nil {
		return
	}
	raw, _ := json.Marshal(params)
	h(ctx, agentsvc.MockJSONRPCNotification{Method: method, Params: raw})
}

func callRealCtrlMCP(t *testing.T, url, authHeader, method string, params any) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatalf("marshal mcp %s: %v", method, err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new http req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http post %s: %v", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mcp %s status=%d", method, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode mcp %s: %v", method, err)
	}
	if out["error"] != nil {
		t.Fatalf("mcp %s returned jsonrpc error: %+v", method, out["error"])
	}
	res, _ := out["result"].(map[string]any)
	return res
}

func extractCtrlMCPFromConfig(raw any) (url, authHeader string, ok bool) {
	cfg, _ := raw.(map[string]any)
	servers, _ := cfg["mcp_servers"].(map[string]any)
	entry, _ := servers["kong-ctrlmcp"].(map[string]any)
	if entry == nil {
		return "", "", false
	}
	u, _ := entry["url"].(string)
	hdrs, _ := entry["http_headers"].(map[string]any)
	auth, _ := hdrs["Authorization"].(string)
	return u, auth, u != "" && auth != ""
}

// TestCodexSharedPathInjectsCtrlMCPAndCompletesOrchestratorHandoff exercises the real
// startCodexTurn -> thread/start & thread/resume -> real HTTP ctrlmcp -> orc_exit_plan_mode ->
// OnTurnSettled -> phase_handoff -> Executor turn/start path end-to-end without mocking ProviderDriver.
func TestCodexSharedPathInjectsCtrlMCPAndCompletesOrchestratorHandoff(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu              sync.Mutex
		threadStarts    []map[string]any
		threadResumes   []map[string]any
		threadLifecycle []string
		turnStartModels []string
		turnStartTexts  []string
		schedEvents     []agentproto.SessionEvent
		turnSeq         int
		tr              *fakeCodexTransport
		turn2Done       = make(chan struct{})
	)

	tr = &fakeCodexTransport{}
	tr.onSend = func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var body map[string]any
		_ = json.Unmarshal(req.Params, &body)
		switch req.Method {
		case "initialize":
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"userAgent":"codex/0.170.0"}`)}, nil
		case "thread/start":
			mu.Lock()
			threadStarts = append(threadStarts, body)
			tid := fmt.Sprintf("thr-%d", len(threadStarts))
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"thread":            map[string]any{"id": tid, "preview": "", "ephemeral": false, "modelProvider": "openai", "createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"}, "cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{}, "projectId": "", "sessionId": tid},
				"model":             body["model"],
				"modelProvider":     "openai",
				"cwd":               repoDir,
				"approvalPolicy":    "never",
				"approvalsReviewer": "user",
				"sandbox":           map[string]any{"type": "dangerFullAccess"},
				"reasoningEffort":   "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/unsubscribe":
			tid, _ := body["threadId"].(string)
			mu.Lock()
			threadLifecycle = append(threadLifecycle, "unsubscribe:"+tid)
			mu.Unlock()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"status":"unsubscribed"}`)}, nil
		case "thread/resume":
			tid, _ := body["threadId"].(string)
			mu.Lock()
			threadResumes = append(threadResumes, body)
			threadLifecycle = append(threadLifecycle, "resume:"+tid)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"thread":            map[string]any{"id": body["threadId"], "preview": "", "ephemeral": false, "modelProvider": "openai", "createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"}, "cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{}, "projectId": "", "sessionId": body["threadId"]},
				"model":             body["model"],
				"modelProvider":     "openai",
				"cwd":               repoDir,
				"approvalPolicy":    "never",
				"approvalsReviewer": "user",
				"sandbox":           map[string]any{"type": "dangerFullAccess"},
				"reasoningEffort":   "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnSeq++
			curTurn := turnSeq
			tid, _ := body["threadId"].(string)
			mod, _ := body["model"].(string)
			turnStartModels = append(turnStartModels, mod)
			rawInputBytes, _ := json.Marshal(body["input"])
			turnStartTexts = append(turnStartTexts, string(rawInputBytes))
			mu.Unlock()
			turnID := fmt.Sprintf("turn-%d", curTurn)
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}}})
			go func() {
				// Simulate real Codex calling kong-ctrlmcp over HTTP on Turn 2 (the Orchestrator Planner turn).
				if curTurn == 2 {
					mu.Lock()
					ts := threadStarts[len(threadStarts)-1]
					mu.Unlock()
					ep, auth, ok := extractCtrlMCPFromConfig(ts["config"])
					if ok {
						callRealCtrlMCP(t, ep, auth, "initialize", map[string]any{"protocolVersion": "2025-03-26"})
						listRes := callRealCtrlMCP(t, ep, auth, "tools/list", map[string]any{})
						toolsRaw, _ := listRes["tools"].([]any)
						foundExit := false
						for _, item := range toolsRaw {
							if tm, _ := item.(map[string]any); tm["name"] == "orc_exit_plan_mode" {
								foundExit = true
							}
						}
						if !foundExit {
							t.Errorf("expected orc_exit_plan_mode in ctrlmcp tools/list during plan phase, got %+v", toolsRaw)
						}
						callRealCtrlMCP(t, ep, auth, "tools/call", map[string]any{
							"name": "orc_exit_plan_mode",
							"arguments": map[string]any{
								"plan": "1. Fix Codex MCP injection\n2. Verify E2E handoff",
							},
						})
					}
				} else if curTurn == 3 {
					// While Turn 3 (Executor) is actively running in PhaseExecute, tools/list MUST expose orc_enter_plan_mode!
					mu.Lock()
					trRes := threadResumes[len(threadResumes)-1]
					mu.Unlock()
					if ep3, auth3, ok3 := extractCtrlMCPFromConfig(trRes["config"]); ok3 {
						execList := callRealCtrlMCP(t, ep3, auth3, "tools/list", map[string]any{})
						execTools, _ := execList["tools"].([]any)
						foundEnter, foundExit := false, false
						for _, item := range execTools {
							if tm, _ := item.(map[string]any); tm["name"] == "orc_enter_plan_mode" {
								foundEnter = true
							} else if tm["name"] == "orc_exit_plan_mode" {
								foundExit = true
							}
						}
						if !foundEnter || foundExit {
							t.Errorf("expected execute phase tools/list to expose orc_enter_plan_mode and hide orc_exit_plan_mode, got %+v", execTools)
						}
					}
				}
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": tid,
					"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 20, "items": []any{}},
				})
				if curTurn == 3 {
					close(turn2Done)
				}
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "scheduler_event" {
				mu.Lock()
				schedEvents = append(schedEvents, ev)
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer svc.Close()

	// Seed planner & executor Codex profiles (matching user's real configuration).
	if _, _, err := svc.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotPlanner,
		ProviderInstanceID: "codex:default",
		Driver:             agentproto.DriverCodex,
		Model:              "google/models/gemini-4-carbon",
		Effort:             "high",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		ProviderInstanceID: "codex:default",
		Driver:             agentproto.DriverCodex,
		Model:              "auto/deepseek-v4.1-flash",
		Effort:             "high",
		ServiceTier:        "fast",
	}); err != nil {
		t.Fatal(err)
	}

	gw, err := ctrlmcp.NewGateway(ctrlmcp.Options{
		LazyHTTP: true,
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			sess, _, ok := svc.FindSession(sessionID)
			if !ok {
				return nil, false
			}
			return &sess, true
		},
	})
	if err != nil {
		t.Fatalf("ctrlmcp.NewGateway: %v", err)
	}
	defer gw.Close()
	svc.SetMCPGateway(gw)

	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	mgr := orchestrator.New(svc)
	hc.Register(mgr)
	svc.SetHookChain(hc)

	_ = gw.SetToolHandler(ctrlmcp.ToolOrcExitPlanMode, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := mgr.HandleExitPlanMode(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolOrcExitPlanMode, args)
		}
		return res, err
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolOrcEnterPlanMode, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := mgr.HandleEnterPlanMode(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolOrcEnterPlanMode, args)
		}
		return res, err
	})

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default single-model session: thread/start must NOT inject mcp_servers.
	plainSess, _, err := svc.CreateSession(proj.ID, "Plain", "auto/deepseek-v4.1-flash", "high")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), plainSess.ID, "hello", "", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	if _, _, hasMCP := extractCtrlMCPFromConfig(threadStarts[0]["config"]); hasMCP {
		mu.Unlock()
		t.Fatalf("expected no kong-ctrlmcp on default single-model thread/start, got %+v", threadStarts[0]["config"])
	}
	mu.Unlock()

	// 2. Orchestrator session: thread/start MUST inject kong-ctrlmcp, orc_exit_plan_mode MUST trigger
	// phase_handoff -> thread/resume (updated tools) -> Executor turn/start with executor model!
	orchSess, _, err := svc.CreateSession(proj.ID, "Orch", "auto/deepseek-v4.1-flash", "high")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Enable(&orchSess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), orchSess.ID, "Fix server permissions", "", ""); err != nil {
		t.Fatal(err)
	}

	select {
	case <-turn2Done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for Orchestrator Planner -> Executor automatic handoff turn")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(threadStarts) < 2 {
		t.Fatalf("expected >= 2 thread/start calls, got %d", len(threadStarts))
	}
	_, _, hasMCP := extractCtrlMCPFromConfig(threadStarts[1]["config"])
	if !hasMCP {
		t.Fatalf("expected kong-ctrlmcp in Orchestrator thread/start config, got %+v", threadStarts[1]["config"])
	}
	if len(threadResumes) == 0 {
		t.Fatalf("expected thread/resume on plan -> execute tools change so Codex refreshes tools/list")
	}
	unsubIdx, resumeIdx := -1, -1
	for i, ev := range threadLifecycle {
		if ev == "unsubscribe:thr-2" && unsubIdx < 0 {
			unsubIdx = i
		}
		if ev == "resume:thr-2" && resumeIdx < 0 {
			resumeIdx = i
		}
	}
	if unsubIdx < 0 || resumeIdx < 0 || unsubIdx >= resumeIdx {
		t.Fatalf("expected thread/unsubscribe before thread/resume on thr-2 tools change, got sequence %v", threadLifecycle)
	}
	if len(turnStartModels) < 3 {
		t.Fatalf("expected 3 turn/start calls (plain, planner, executor), got %v", turnStartModels)
	}
	if turnStartModels[1] != "google/models/gemini-4-carbon" {
		t.Fatalf("expected Planner turn to use gemini-4-carbon, got %q", turnStartModels[1])
	}
	if turnStartModels[2] != "auto/deepseek-v4.1-flash" {
		t.Fatalf("expected Executor turn to use deepseek-v4.1-flash, got %q", turnStartModels[2])
	}
	// Same-thread model switch MUST NOT inject duplicate <kong_handoff_bundle>, MUST deliver
	// <plan> via ThreadResume DeveloperInstructions (role: developer, dropped on compaction) strictly once,
	// and MUST keep Executor turn/start Input (role: user) free of <kong_scheduler_context> / <plan>.
	if strings.Contains(turnStartTexts[2], "kong_handoff_bundle") {
		t.Fatalf("expected NO <kong_handoff_bundle> on same-thread Codex model switch, got %s", turnStartTexts[2])
	}
	if strings.Contains(turnStartTexts[2], "<plan>") || strings.Contains(turnStartTexts[2], "<kong_scheduler_context>") {
		t.Fatalf("expected Executor turn/start user input to omit <plan>/<kong_scheduler_context>, got %s", turnStartTexts[2])
	}
	execResumeDevInstr, _ := threadResumes[0]["developerInstructions"].(string)
	if cnt := strings.Count(execResumeDevInstr, "1. Fix Codex MCP injection"); cnt != 1 {
		t.Fatalf("expected <plan> delivered strictly once via thread/resume developerInstructions, got count=%d in %q", cnt, execResumeDevInstr)
	}
	planStartDevInstr, _ := threadStarts[1]["developerInstructions"].(string)
	if !strings.Contains(planStartDevInstr, `<orchestrator_role phase="plan">`) {
		t.Fatalf("expected initial plan role delivered via thread/start developerInstructions, got %q", planStartDevInstr)
	}
	if strings.Contains(turnStartTexts[1], "<orchestrator_role") || strings.Contains(turnStartTexts[1], "<kong_scheduler_context>") {
		t.Fatalf("expected Planner turn/start user input to omit <orchestrator_role>/<kong_scheduler_context>, got %s", turnStartTexts[1])
	}
	if len(schedEvents) == 0 {
		t.Fatalf("expected scheduler_event(phase_handoff) broadcast on Planner -> Executor transition")
	}

	// 3. Mid-session enable on an already-loaded plain thread MUST trigger thread/resume with kong-ctrlmcp!
	resumesBefore := len(threadResumes)
	mu.Unlock()

	// Wait briefly for Executor Turn 3 completion processing: solo Orchestrator should settle cleanly back to plan phase without forcing a redundant review turn.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if latest, _, ok := svc.FindSession(orchSess.ID); ok && latest.Status == "idle" && latest.Schedulers.Orchestrator != nil && latest.Schedulers.Orchestrator.Phase == orchestrator.PhasePlan {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if latest, _, ok := svc.FindSession(orchSess.ID); !ok || latest.Schedulers.Orchestrator == nil || latest.Schedulers.Orchestrator.Phase != orchestrator.PhasePlan {
		t.Fatalf("expected solo Orchestrator execute completion to reset back to plan without forced review, got %+v", latest.Schedulers.Orchestrator)
	}
	mu.Lock()
	if len(turnStartModels) != 3 {
		t.Fatalf("expected zero extra forced review turn after clean solo Executor completion, got %d turns (%v)", len(turnStartModels), turnStartModels)
	}
	mu.Unlock()

	if err := mgr.Enable(&plainSess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		mu.Lock()
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), plainSess.ID, "now run with orchestrator", "", ""); err != nil {
		mu.Lock()
		t.Fatal(err)
	}
	mu.Lock()
	if len(threadResumes) <= resumesBefore {
		t.Fatalf("expected thread/resume when enabling Orchestrator on an already-loaded Codex thread")
	}
	if _, _, ok := extractCtrlMCPFromConfig(threadResumes[len(threadResumes)-1]["config"]); !ok {
		t.Fatalf("expected mid-session thread/resume to attach kong-ctrlmcp, got %+v", threadResumes[len(threadResumes)-1]["config"])
	}
	unsub1, resume1 := -1, -1
	for i, ev := range threadLifecycle {
		if ev == "unsubscribe:thr-1" && unsub1 < 0 {
			unsub1 = i
		}
		if ev == "resume:thr-1" && resume1 < 0 {
			resume1 = i
		}
	}
	if unsub1 < 0 || resume1 < 0 || unsub1 >= resume1 {
		t.Fatalf("expected thread/unsubscribe before thread/resume on mid-session enable thr-1, got sequence %v", threadLifecycle)
	}
}

func TestDefaultReviewCadence60AndBoundedHandoffCaps(t *testing.T) {
	if orchestrator.DefaultReviewCadence != 60 {
		t.Fatalf("expected DefaultReviewCadence == 60 tool steps (equivalent to Antigravity 30 LLM invocations), got %d", orchestrator.DefaultReviewCadence)
	}
	cmds := make([]agentproto.CommandSummary, 30)
	for i := range cmds {
		cmds[i] = agentproto.CommandSummary{Command: fmt.Sprintf("cmd-%d", i), ExitCode: 0}
	}
	files := make([]string, 100)
	for i := range files {
		files[i] = fmt.Sprintf("pkg/file_%d.go", i)
	}
	hb := agentsvc.BuildHandoffBundle("exec_to_review", "check results", "diff", cmds, files, nil)
	if len(hb.RecentCommands) != agentsvc.MaxHandoffRecentCommands {
		t.Fatalf("expected RecentCommands capped at %d, got %d", agentsvc.MaxHandoffRecentCommands, len(hb.RecentCommands))
	}
	// Must retain the LATEST commands (cmd-18 .. cmd-29), not the oldest!
	if hb.RecentCommands[0].Command != "cmd-18" || hb.RecentCommands[len(hb.RecentCommands)-1].Command != "cmd-29" {
		t.Fatalf("expected latest 12 commands retained, got first=%q last=%q", hb.RecentCommands[0].Command, hb.RecentCommands[len(hb.RecentCommands)-1].Command)
	}
	if len(hb.TouchedFiles) != agentsvc.MaxHandoffTouchedFiles {
		t.Fatalf("expected TouchedFiles capped at %d, got %d", agentsvc.MaxHandoffTouchedFiles, len(hb.TouchedFiles))
	}
}

type fakeCrossAgentDriver struct {
	name          string
	sampleReply   string
	mu            sync.Mutex
	wg            sync.WaitGroup
	openedConfigs []agentsvc.ProviderSessionConfig
	receivedReqs  []agentsvc.ProviderTurnRequest
}

func (d *fakeCrossAgentDriver) Name() string { return d.name }
func (d *fakeCrossAgentDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *fakeCrossAgentDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *fakeCrossAgentDriver) Close() error {
	d.wg.Wait()
	return nil
}

func (d *fakeCrossAgentDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	d.mu.Lock()
	d.openedConfigs = append(d.openedConfigs, cfg)
	idx := len(d.openedConfigs)
	d.mu.Unlock()
	tid := cfg.ResumeNativeThreadID
	if tid == "" {
		tid = fmt.Sprintf("%s-thread-%d", d.name, idx)
	}
	return &fakeCrossAgentSession{
		drv:      d,
		cfg:      cfg,
		nativeID: tid,
		alive:    true,
	}, nil
}

type fakeCrossAgentSession struct {
	drv      *fakeCrossAgentDriver
	cfg      agentsvc.ProviderSessionConfig
	nativeID string
	alive    bool
}

func (s *fakeCrossAgentSession) Driver() string             { return s.drv.name }
func (s *fakeCrossAgentSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *fakeCrossAgentSession) ServerID() string           { return s.cfg.ServerID }
func (s *fakeCrossAgentSession) NativeThreadID() string     { return s.nativeID }
func (s *fakeCrossAgentSession) Cwd() string                { return s.cfg.Cwd }
func (s *fakeCrossAgentSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *fakeCrossAgentSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *fakeCrossAgentSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *fakeCrossAgentSession) Alive() bool                { return s.alive }
func (s *fakeCrossAgentSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *fakeCrossAgentSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *fakeCrossAgentSession) SteerTurn(context.Context, agentsvc.ProviderTurnRequest) (string, bool, error) {
	return "", false, nil
}
func (s *fakeCrossAgentSession) InterruptTurn(context.Context, string) error { return nil }
func (s *fakeCrossAgentSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return s.nativeID + "-fork", nil
}
func (s *fakeCrossAgentSession) Close() error {
	s.alive = false
	return nil
}

func (s *fakeCrossAgentSession) StartTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.drv.mu.Lock()
	s.drv.receivedReqs = append(s.drv.receivedReqs, req)
	turnID := fmt.Sprintf("turn-%s-%d", s.drv.name, len(s.drv.receivedReqs))
	reply := s.drv.sampleReply
	s.drv.mu.Unlock()
	if reply == "" {
		reply = "ok from " + s.drv.name
	}
	s.drv.wg.Add(1)
	go func() {
		defer s.drv.wg.Done()
		if s.cfg.OnEvent != nil {
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "turn_started",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.nativeID,
				TurnID:    turnID,
			})
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.nativeID,
				TurnID:    turnID,
				ItemID:    turnID + "-msg",
				Item: &agentproto.TurnItem{
					ID:     turnID + "-msg",
					Kind:   "assistant",
					Text:   reply,
					Status: "completed",
				},
			})
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "turn_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.nativeID,
				TurnID:    turnID,
				Status:    "completed",
				TurnItems: []agentproto.TurnItem{
					{ID: turnID + "-msg", Kind: "assistant", Text: reply, Status: "completed"},
				},
			})
		}
	}()
	return turnID, nil
}

// TestOrchestratorCrossAgentPropagatesAgentAuthoredHandoff verifies Scenario A:
// when Planner and Executor run on DIFFERENT agent runtimes (e.g. Claude -> Codex),
// BeforeTurnStart instructs Planner to populate `handoff`, and orc_exit_plan_mode({plan, handoff})
// delivers the Planner-authored structured handoff directly into Executor's HandoffBundle!
func TestOrchestratorCrossAgentPropagatesAgentAuthoredHandoff(t *testing.T) {
	tmp := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     filepath.Join(tmp, "state"),
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer func() { _ = svc.Close() }()
	svc.SetWarmHandoffEnabled(true)

	_, _, _ = svc.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotPlanner,
		ProviderInstanceID: "claude:default",
		Driver:             agentproto.DriverClaude,
		Model:              "claude-opus-4-6",
		Effort:             "high",
	})
	_, _, _ = svc.UpsertProfile(agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		ProviderInstanceID: "codex:default",
		Driver:             agentproto.DriverCodex,
		Model:              "gpt-5.3-codex-spark",
		Effort:             "medium",
	})

	mgr := orchestrator.New(svc)
	proj, _, err := svc.AddProject("Kong", tmp)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "CrossAgentOrc", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatal(err)
	}

	var tp agentsvc.TurnPlan
	if err := mgr.BeforeTurnStart(context.Background(), &sess, &tp); err != nil {
		t.Fatal(err)
	}
	joinedCtx := strings.Join(tp.AppendContext, "\n")
	if !strings.Contains(joinedCtx, "Cross-agent handoff is active") {
		t.Fatalf("expected cross-agent handoff instruction in Planner context, got %s", joinedCtx)
	}

	agentHandoffBrief := "Goal: Add remoteHost RPC\nDecisions: Keep types in remotehost_types.go\nFiles: internal/kongd/remotehost.go (CheckPermissions)\nNext: Implement CheckPermissions and run go test ./internal/kongd"
	rawArgs, _ := json.Marshal(map[string]string{
		"plan":    "1. Add CheckPermissions\n2. Add unit test",
		"handoff": agentHandoffBrief,
	})
	if _, err := mgr.HandleExitPlanMode(context.Background(), sess.ID, rawArgs); err != nil {
		t.Fatalf("HandleExitPlanMode: %v", err)
	}
	act, err := mgr.OnTurnSettled(context.Background(), &sess, agentsvc.TurnOutcome{
		TurnID: "t-plan-cross",
		Status: "completed",
	})
	if err != nil {
		t.Fatalf("OnTurnSettled: %v", err)
	}
	if act.Handoff == nil || act.Handoff.Instruction != agentHandoffBrief {
		t.Fatalf("expected Planner-authored handoff brief in HandoffBundle.Instruction, got %+v", act.Handoff)
	}
}

// TestCrossAgentUserSwitchGeneratesWarmHandoffFromPreviousAgent verifies Scenario B:
// when a user switches agents mid-session (Codex -> Claude -> ACP), Kong asks the
// previous warm agent thread to generate a concise structured handoff summary (Codex via
// side-effect-free thread/sample; Claude via silent read-only forked/resumed session) and
// feeds that summary directly into the newly opened agent session without polluting UI events.
func TestCrossAgentUserSwitchGeneratesWarmHandoffFromPreviousAgent(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	codexHandoffSummary := "Goal: Refactor auth middleware\nStage: Completed token parser in auth.go\nVerification: TestAuthParser PASS\nNext: Wire middleware into router.go"
	claudeHandoffSummary := "Goal: Refactor auth middleware\nStage: Wired middleware in router.go\nVerification: TestRouterAuth PASS\nNext: Update API docs"

	var (
		mu          sync.Mutex
		sampleCalls int
		uiEvents    []agentproto.SessionEvent
		tr          *fakeCodexTransport
	)
	tr = &fakeCodexTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "codex-warm-1", "projectId": "p1", "sessionId": "s1",
					"preview": "", "ephemeral": false, "modelProvider": "openai",
					"createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"},
					"cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{},
				},
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "reasoningEffort": "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-c1", "status": "inProgress", "items": []any{}}})
			go func() {
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "codex-warm-1",
					"turn":     map[string]any{"id": "turn-c1", "status": "completed", "durationMs": 10, "items": []any{}},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/sample":
			mu.Lock()
			sampleCalls++
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"text": codexHandoffSummary})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "test",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			uiEvents = append(uiEvents, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer func() { _ = svc.Close() }()
	svc.SetWarmHandoffEnabled(true)

	claudeDrv := &fakeCrossAgentDriver{name: agentproto.DriverClaude, sampleReply: claudeHandoffSummary}
	acpDrv := &fakeCrossAgentDriver{name: agentproto.DriverACP, sampleReply: "done on acp"}
	defer func() {
		_ = claudeDrv.Close()
		_ = acpDrv.Close()
	}()
	svc.RegisterDriver(claudeDrv)
	svc.RegisterDriver(acpDrv)

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "SwitchTest", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1 on Codex.
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "Parse auth tokens", "", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if latest, _, ok := svc.FindSession(sess.ID); ok && latest.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Switch 1: User switches Codex -> Claude and sends Turn 2!
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Wire middleware into router", agentproto.TurnOptions{
		Engine: "claude",
		Model:  "claude-sonnet-4-6",
	}); err != nil {
		t.Fatalf("StartTurnWithOptions Codex->Claude: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if latest, _, ok := svc.FindSession(sess.ID); ok && latest.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	gotSamples := sampleCalls
	mu.Unlock()
	if gotSamples != 1 {
		t.Fatalf("expected 1 Codex thread/sample call on Codex->Claude switch, got %d", gotSamples)
	}
	claudeDrv.mu.Lock()
	if len(claudeDrv.receivedReqs) != 1 || claudeDrv.receivedReqs[0].Handoff == nil {
		claudeDrv.mu.Unlock()
		t.Fatalf("expected Claude turn to receive warm HandoffBundle, got %+v", claudeDrv.receivedReqs)
	}
	gotClaudeHandoff := *claudeDrv.receivedReqs[0].Handoff
	claudeDrv.mu.Unlock()
	if gotClaudeHandoff.Kind != "agent_switch_handoff" || gotClaudeHandoff.Instruction != codexHandoffSummary {
		t.Fatalf("expected Claude to receive Codex-authored warm handoff, got %+v", gotClaudeHandoff)
	}

	// Switch 2: User switches Claude -> ACP (kimi) and sends Turn 3!
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Update API docs", agentproto.TurnOptions{
		Engine: "kimi",
		Model:  "kimi-k2",
	}); err != nil {
		t.Fatalf("StartTurnWithOptions Claude->ACP: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if latest, _, ok := svc.FindSession(sess.ID); ok && latest.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	claudeDrv.mu.Lock()
	// Second OpenSession on claudeDrv must be the silent read-only forked handoff sampler!
	if len(claudeDrv.openedConfigs) < 2 || claudeDrv.openedConfigs[1].RuntimeMode != "read-only" || claudeDrv.openedConfigs[1].ForkFromNativeThreadID == "" {
		claudeDrv.mu.Unlock()
		t.Fatalf("expected silent read-only forked sampler on Claude, got %+v", claudeDrv.openedConfigs)
	}
	claudeDrv.mu.Unlock()

	acpDrv.mu.Lock()
	if len(acpDrv.receivedReqs) != 1 || acpDrv.receivedReqs[0].Handoff == nil {
		acpDrv.mu.Unlock()
		t.Fatalf("expected ACP turn to receive Claude-authored warm HandoffBundle, got %+v", acpDrv.receivedReqs)
	}
	gotACPHandoff := *acpDrv.receivedReqs[0].Handoff
	acpDrv.mu.Unlock()
	if gotACPHandoff.Kind != "agent_switch_handoff" || gotACPHandoff.Instruction != claudeHandoffSummary {
		t.Fatalf("expected ACP to receive Claude-authored warm handoff, got %+v", gotACPHandoff)
	}

	// Verify silent sampler emitted ZERO handoff-sample events into UI session events!
	mu.Lock()
	for _, ev := range uiEvents {
		if strings.Contains(ev.SessionID, "handoff-sample") || ev.Text == claudeHandoffSummary {
			mu.Unlock()
			t.Fatalf("expected silent handoff sampler not to leak into UI SessionEvents, got %+v", ev)
		}
	}
	mu.Unlock()
}

// TestExecuteSteerSendsImmediateHandbackDirectiveAndKeepsUIBubbleClean verifies that steering
// during Orchestrator execute phase injects an immediate [plan review due] / orc_enter_plan_mode
// directive on the wire so the Executor stops working on the superseded plan, while keeping the
// user-visible UI steer item clean.
func TestExecuteSteerSendsImmediateHandbackDirectiveAndKeepsUIBubbleClean(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu             sync.Mutex
		steeredWire    string
		steeredUIItems []agentproto.TurnItem
		tr             *fakeCodexTransport
		turnStarted    = make(chan struct{})
		releaseTurn    = make(chan struct{})
	)
	tr = &fakeCodexTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "codex-steer-1", "projectId": "p1", "sessionId": "s1",
					"preview": "", "ephemeral": false, "modelProvider": "openai",
					"createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"},
					"cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{},
				},
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "reasoningEffort": "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-exec-1", "status": "inProgress", "items": []any{}}})
			close(turnStarted)
			go func() {
				<-releaseTurn
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": "codex-steer-1",
					"turn":     map[string]any{"id": "turn-exec-1", "status": "completed", "durationMs": 10, "items": []any{}},
				})
			}()
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/steer":
			rawBytes := req.Params
			mu.Lock()
			steeredWire = string(rawBytes)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turnId": "turn-exec-1"})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	var eventOrder []string
	var softGateTurnIDs []string
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "test",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Item != nil && ev.Item.Kind == "user" && ev.Item.Phase == "steer" {
				mu.Lock()
				steeredUIItems = append(steeredUIItems, *ev.Item)
				eventOrder = append(eventOrder, "steer_user")
				mu.Unlock()
			}
			if ev.Type == "scheduler_event" && ev.SchedulerEvent != nil && ev.SchedulerEvent.EventKind == orchestrator.EventKindSoftGate {
				mu.Lock()
				eventOrder = append(eventOrder, "soft_gate")
				softGateTurnIDs = append(softGateTurnIDs, ev.TurnID)
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer func() {
		close(releaseTurn)
		_ = svc.Close()
	}()

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "SteerOrch", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}
	mgr := orchestrator.New(svc)
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mgr)
	svc.SetHookChain(hc)
	svc.RegisterUserInterjectionHandler(mgr.NotifyUserInterjection)

	if err := mgr.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Orchestrator.Phase = orchestrator.PhaseExecute
		st.Schedulers.Orchestrator.ActivePlan = "Keep both buttons"
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "Execute plan", "", ""); err != nil {
		t.Fatal(err)
	}
	<-turnStarted

	// 1) Merely queueing a follow-up while Executor runs MUST NOT trigger soft_gate yet.
	qRes, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
		SessionID: sess.ID,
		Prompt:    "等这轮结束后再问个问题",
	})
	if err != nil || qRes.Queued == nil {
		t.Fatalf("expected EnqueueTurn to queue follow-up while running, res=%+v err=%v", qRes, err)
	}
	mu.Lock()
	afterQueueEvents := append([]string(nil), eventOrder...)
	mu.Unlock()
	if len(afterQueueEvents) != 0 {
		t.Fatalf("expected zero soft_gate events while message is only queued, got %v", afterQueueEvents)
	}
	if _, _, _, err := svc.RemoveQueuedTurn(sess.ID, qRes.Queued.ID); err != nil {
		t.Fatal(err)
	}

	// 2) Explicit mid-execution steer MUST emit the steer user bubble strictly BEFORE soft_gate,
	//    and attach soft_gate to the active turn ID so it renders directly under the steer bubble.
	userFollowUp := "这里需要两个按钮吗 只要一个 授权 就够了吧"
	if _, _, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
		SessionID: sess.ID,
		Prompt:    userFollowUp,
	}); err != nil || !steered {
		t.Fatalf("expected active turn steer to succeed, steered=%v err=%v", steered, err)
	}

	mu.Lock()
	gotWire := steeredWire
	gotItems := append([]agentproto.TurnItem(nil), steeredUIItems...)
	gotOrder := append([]string(nil), eventOrder...)
	gotTurnIDs := append([]string(nil), softGateTurnIDs...)
	mu.Unlock()

	if !strings.Contains(gotWire, orchestrator.PlanReviewDueMarker) || !strings.Contains(gotWire, orchestrator.ToolEnterPlanMode) {
		t.Fatalf("expected wire steer input to include [plan review due] and orc_enter_plan_mode directive, got %s", gotWire)
	}
	if !strings.Contains(gotWire, userFollowUp) {
		t.Fatalf("expected wire steer input to include user's follow-up, got %s", gotWire)
	}
	if len(gotItems) != 1 || gotItems[0].Text != userFollowUp {
		t.Fatalf("expected UI steer item text to remain clean user prompt %q, got %+v", userFollowUp, gotItems)
	}
	if len(gotOrder) != 2 || gotOrder[0] != "steer_user" || gotOrder[1] != "soft_gate" {
		t.Fatalf("expected event order [steer_user soft_gate], got %v", gotOrder)
	}
	if len(gotTurnIDs) != 1 || gotTurnIDs[0] != "turn-exec-1" {
		t.Fatalf("expected soft_gate TurnID=turn-exec-1, got %v", gotTurnIDs)
	}
}

func TestOrchestratorPreservesTurnStartedAtAcrossHandoff(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &fakeCodexTransport{}
	var mu sync.Mutex
	turnCount := 0
	execStarted := make(chan struct{})
	releaseExec := make(chan struct{})
	execCompleted := make(chan struct{})
	nextUserStarted := make(chan struct{})
	releaseNextUser := make(chan struct{})

	var svcRef *agentsvc.Service
	var mgrRef *orchestrator.Module
	var sessID string

	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start", "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "codex-timer-1", "projectId": "p1", "sessionId": "s1",
					"preview": "", "ephemeral": false, "modelProvider": "openai",
					"createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"},
					"cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{},
				},
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "reasoningEffort": "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			turnCount++
			n := turnCount
			mu.Unlock()
			turnID := fmt.Sprintf("turn-timer-%d", n)
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}}})
			switch n {
			case 1:
				go func() {
					// Ensure wall clock advances so a reset TurnStartedAt would differ from t0.
					time.Sleep(25 * time.Millisecond)
					rawArgs, _ := json.Marshal(map[string]string{"plan": "1. Do step one"})
					if _, err := mgrRef.HandleToolCall(context.Background(), sessID, orchestrator.ToolExitPlanMode, rawArgs); err != nil {
						t.Errorf("orc_exit_plan_mode failed: %v", err)
					}
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "codex-timer-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 25, "items": []any{}},
					})
				}()
			case 2:
				go func() {
					close(execStarted)
					<-releaseExec
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "codex-timer-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 20, "items": []any{}},
					})
					close(execCompleted)
				}()
			case 3:
				go func() {
					close(nextUserStarted)
					<-releaseNextUser
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "codex-timer-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 10, "items": []any{}},
					})
				}()
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "test",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svcRef = svc
	seedCodexOrchProfiles(t, svc)
	defer func() {
		select {
		case <-releaseExec:
		default:
			close(releaseExec)
		}
		select {
		case <-releaseNextUser:
		default:
			close(releaseNextUser)
		}
		_ = svc.Close()
	}()

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "TimerOrch", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}
	sessID = sess.ID

	mgr := orchestrator.New(svc)
	mgrRef = mgr
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mgr)
	svc.SetHookChain(hc)
	if err := mgr.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatal(err)
	}

	startedSess, _, err := svc.StartTurn(context.Background(), sess.ID, "Plan and execute", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if startedSess.TurnStartedAt == nil || *startedSess.TurnStartedAt <= 0 {
		t.Fatalf("expected non-zero TurnStartedAt on initial user turn, got %+v", startedSess.TurnStartedAt)
	}
	t0 := *startedSess.TurnStartedAt

	select {
	case <-execStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for automatic executor handoff turn")
	}

	// Wait briefly for store update on executor start and assert TurnStartedAt == t0.
	deadline := time.Now().Add(2 * time.Second)
	var execTurnStartedAt int64
	for time.Now().Before(deadline) {
		cur, _, ok := svcRef.FindSession(sess.ID)
		if ok && cur.Status == "running" && cur.TurnStartedAt != nil {
			execTurnStartedAt = *cur.TurnStartedAt
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if execTurnStartedAt != t0 {
		t.Fatalf("expected executor handoff TurnStartedAt=%d (preserved from user turn), got %d", t0, execTurnStartedAt)
	}

	close(releaseExec)
	<-execCompleted

	// Wait for the relay to settle back to idle with TurnStartedAt cleared.
	deadline = time.Now().Add(2 * time.Second)
	settled := false
	for time.Now().Before(deadline) {
		cur, _, ok := svcRef.FindSession(sess.ID)
		if ok && cur.Status == "idle" && cur.TurnStartedAt == nil {
			settled = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !settled {
		t.Fatal("expected session to settle to idle with nil TurnStartedAt")
	}

	// A new user-initiated turn must start a fresh TurnStartedAt strictly > t0.
	time.Sleep(25 * time.Millisecond)
	nextSess, _, err := svc.StartTurn(context.Background(), sess.ID, "Second user request", "", "")
	if err != nil {
		t.Fatal(err)
	}
	<-nextUserStarted
	if nextSess.TurnStartedAt == nil || *nextSess.TurnStartedAt <= t0 {
		t.Fatalf("expected fresh TurnStartedAt > %d on next user turn, got %+v", t0, nextSess.TurnStartedAt)
	}
	close(releaseNextUser)
}

// TestPlannerPreservesUserRuntimeModeForDiagnosticsAndInternalSteerStaysHidden verifies:
//  1. Planner turns preserve the user's chosen RuntimeMode (e.g. full-access / dangerFullAccess)
//     so diagnostic commands like `ps` or reading logs outside repo root are never blocked or forced
//     into approval popups (matching Antigravity's tool-level edit refusal without OS read-only sandbox).
//  2. Execute turns receive <plan> strictly once.
//  3. InjectInternalSteer delivers [plan review due] via turn/steer without emitting any visible
//     user chat bubble.
func TestPlannerPreservesUserRuntimeModeForDiagnosticsAndInternalSteerStaysHidden(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu             sync.Mutex
		turnSandboxes  []string
		turnPrompts    []string
		resumeDevInstr []string
		internalSteers []string
		userUIItems    []agentproto.TurnItem
		turnSeq        int
		tr             *fakeCodexTransport
		mgrRef         *orchestrator.Module
		svcRef         *agentsvc.Service
		sessID         string
		execStarted    = make(chan struct{})
		steerReceived  = make(chan struct{}, 1)
		releaseExec    = make(chan struct{})
	)
	tr = &fakeCodexTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "codex-ro-1", "projectId": "p1", "sessionId": "s1",
					"preview": "", "ephemeral": false, "modelProvider": "openai",
					"createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"},
					"cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{},
				},
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "reasoningEffort": "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/resume":
			var rParams struct {
				DeveloperInstructions string `json:"developerInstructions"`
			}
			if raw := req.Params; len(raw) > 0 {
				_ = json.Unmarshal(raw, &rParams)
			}
			mu.Lock()
			resumeDevInstr = append(resumeDevInstr, rParams.DeveloperInstructions)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "codex-ro-1", "projectId": "p1", "sessionId": "s1",
					"preview": "", "ephemeral": false, "modelProvider": "openai",
					"createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"},
					"cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{},
				},
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "reasoningEffort": "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			var params struct {
				SandboxPolicy struct {
					Type string `json:"type"`
				} `json:"sandboxPolicy"`
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			if raw := req.Params; len(raw) > 0 {
				_ = json.Unmarshal(raw, &params)
			}
			var combined strings.Builder
			for _, in := range params.Input {
				combined.WriteString(in.Text)
			}
			mu.Lock()
			turnSeq++
			seq := turnSeq
			turnSandboxes = append(turnSandboxes, params.SandboxPolicy.Type)
			turnPrompts = append(turnPrompts, combined.String())
			mu.Unlock()

			turnID := fmt.Sprintf("turn-ro-%d", seq)
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}}})
			if seq == 1 {
				go func() {
					_, _ = mgrRef.HandleExitPlanMode(context.Background(), sessID, json.RawMessage(`{"plan":"1. Apply edit"}`))
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "codex-ro-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 10, "items": []any{}},
					})
				}()
			} else if seq == 2 {
				close(execStarted)
				go func() {
					<-releaseExec
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "codex-ro-1",
						"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 10, "items": []any{}},
					})
				}()
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/steer":
			var steerParams struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			if rawBytes := req.Params; len(rawBytes) > 0 {
				_ = json.Unmarshal(rawBytes, &steerParams)
			}
			var combined strings.Builder
			for _, in := range steerParams.Input {
				combined.WriteString(in.Text)
			}
			mu.Lock()
			internalSteers = append(internalSteers, combined.String())
			mu.Unlock()
			select {
			case steerReceived <- struct{}{}:
			default:
			}
			b, _ := json.Marshal(map[string]any{"turnId": "turn-ro-2"})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "test",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Item != nil && ev.Item.Kind == "user" {
				mu.Lock()
				userUIItems = append(userUIItems, *ev.Item)
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svcRef = svc
	seedCodexOrchProfiles(t, svc)
	defer func() {
		select {
		case <-releaseExec:
		default:
			close(releaseExec)
		}
		_ = svc.Close()
	}()

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithSandbox(proj.ID, "ReadOnlyOrch", "gpt-5.4", "high", agentproto.RuntimeModeFullAccess)
	if err != nil {
		t.Fatal(err)
	}
	sessID = sess.ID

	mgr := orchestrator.New(svc)
	mgrRef = mgr
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mgr)
	svc.SetHookChain(hc)
	if err := mgr.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "Implement feature", "", ""); err != nil {
		t.Fatal(err)
	}

	select {
	case <-execStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for execute turn")
	}

	// Wait until startCodexTurn finishes finishTurnStart + MessageCount increment so activeTurn is registered.
	readyDeadline := time.Now().Add(3 * time.Second)
	var cur agentproto.Session
	var ok bool
	for time.Now().Before(readyDeadline) {
		cur, _, ok = svcRef.FindSession(sess.ID)
		if ok && cur.Status == "running" && cur.MessageCount >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !ok || cur.MessageCount < 2 {
		t.Fatalf("timed out waiting for execute turn registration (status=%q msgCount=%d)", cur.Status, cur.MessageCount)
	}
	// Verify persisted sess.RuntimeMode stayed full-access throughout planner read-only turn.
	if cur.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("expected persisted sess.RuntimeMode=%q, got %q", agentproto.RuntimeModeFullAccess, cur.RuntimeMode)
	}

	// Inject internal steer during execute and verify wire delivery + zero visible user bubble.
	if err := svc.InjectInternalSteer(context.Background(), sess.ID, "[plan review due] 30 invocations reached."); err != nil {
		t.Fatalf("InjectInternalSteer: %v", err)
	}
	select {
	case <-steerReceived:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for internal turn/steer RPC")
	}

	close(releaseExec)

	mu.Lock()
	gotSandboxes := append([]string(nil), turnSandboxes...)
	gotPrompts := append([]string(nil), turnPrompts...)
	gotResumeDevInstr := append([]string(nil), resumeDevInstr...)
	gotSteers := append([]string(nil), internalSteers...)
	gotUIUsers := append([]agentproto.TurnItem(nil), userUIItems...)
	mu.Unlock()

	if len(gotSandboxes) < 2 {
		t.Fatalf("expected at least 2 turns (plan + execute), got %v", gotSandboxes)
	}
	if gotSandboxes[0] != "dangerFullAccess" {
		t.Fatalf("expected plan turn to preserve user sandboxPolicy=dangerFullAccess for diagnostics, got %q (all=%v)", gotSandboxes[0], gotSandboxes)
	}
	if gotSandboxes[1] != "dangerFullAccess" {
		t.Fatalf("expected execute turn sandboxPolicy=dangerFullAccess, got %q (all=%v)", gotSandboxes[1], gotSandboxes)
	}
	if strings.Contains(gotPrompts[1], "<plan>") || strings.Contains(gotPrompts[1], "<kong_scheduler_context>") {
		t.Fatalf("expected execute wire user prompt to omit <plan>/<kong_scheduler_context>, got %q", gotPrompts[1])
	}
	if len(gotResumeDevInstr) == 0 || strings.Count(gotResumeDevInstr[len(gotResumeDevInstr)-1], "<plan>") != 1 {
		t.Fatalf("expected execute thread/resume developerInstructions to contain <plan> strictly once, got %v", gotResumeDevInstr)
	}
	if len(gotSteers) != 1 || !strings.Contains(gotSteers[0], "<kong_scheduler_context>") || !strings.Contains(gotSteers[0], "[plan review due]") {
		t.Fatalf("expected 1 hidden internal steer on wire, got %v", gotSteers)
	}
	for _, it := range gotUIUsers {
		if strings.Contains(it.Text, "[plan review due]") || strings.Contains(it.Text, "<kong_scheduler_context>") {
			t.Fatalf("internal steer leaked into visible UI user item: %+v", it)
		}
	}
}

// TestOrchestratorSuppressesExpectedCodexModelResumeWarning verifies that Codex's
// "This session was recorded with model ... but is resuming with ..." advisory banner is
// suppressed while Orchestrator is active (expected dual-slot handoff), while real warnings
// and non-Orchestrator sessions remain unaffected.
func TestOrchestratorSuppressesExpectedCodexModelResumeWarning(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu       sync.Mutex
		warnings []string
		tr       *fakeCodexTransport
	)
	tr = &fakeCodexTransport{}
	tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start":
			b, _ := json.Marshal(map[string]any{
				"thread": map[string]any{
					"id": "codex-warn-1", "projectId": "p1", "sessionId": "s1",
					"preview": "", "ephemeral": false, "modelProvider": "openai",
					"createdAt": 1, "updatedAt": 1, "status": map[string]any{"type": "idle"},
					"cwd": repoDir, "cliVersion": "0.170.0", "source": "appServer", "turns": []any{},
				},
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": repoDir,
				"model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "reasoningEffort": "high",
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-warn-1", "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		default:
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "test",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "warning" {
				mu.Lock()
				warnings = append(warnings, ev.Text)
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	defer func() { _ = svc.Close() }()
	seedCodexOrchProfiles(t, svc)
	svc.SetWarmHandoffEnabled(true)

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "WarnOrch", "gpt-5.4", "high")
	if err != nil {
		t.Fatal(err)
	}
	mgr := orchestrator.New(svc)
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	hc.Register(mgr)
	svc.SetHookChain(hc)
	if err := mgr.Enable(&sess, agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "Hello", "", ""); err != nil {
		t.Fatal(err)
	}

	// Emit expected model-resume warning while Orchestrator is enabled -> must be suppressed.
	tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": "codex-warn-1",
		"message":  "This session was recorded with model `auto/deepseek-v4.1-flash` but is resuming with `gpt-6.2-astra`. Consider switching back to `auto/deepseek-v4.1-flash` as it may affect Codex performance.",
	})
	// Emit unrelated real warning -> must still surface!
	tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": "codex-warn-1",
		"message":  "approaching quota limit",
	})

	// Wait briefly for the real warning event to be delivered.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(warnings)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	gotWarnings := append([]string(nil), warnings...)
	mu.Unlock()
	if len(gotWarnings) != 1 || gotWarnings[0] != "approaching quota limit" {
		t.Fatalf("expected only real warning surfaced (model-resume banner suppressed), got %v", gotWarnings)
	}

	// Disable Orchestrator and emit the model-resume warning again -> must now surface normally.
	if err := mgr.Disable(&sess); err != nil {
		t.Fatal(err)
	}
	tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": "codex-warn-1",
		"message":  "This session was recorded with model `auto/deepseek-v4.1-flash` but is resuming with `gpt-6.2-astra`.",
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(warnings)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	gotWarnings = append([]string(nil), warnings...)
	mu.Unlock()
	if len(gotWarnings) != 2 || !strings.Contains(gotWarnings[1], "This session was recorded with model") {
		t.Fatalf("expected model-resume warning to surface when Orchestrator is disabled, got %v", gotWarnings)
	}
}

func seedCodexOrchProfiles(t *testing.T, svc *agentsvc.Service) {
	t.Helper()
	for _, slotID := range []string{agentproto.ProfileSlotPlanner, agentproto.ProfileSlotExecutor} {
		if _, _, err := svc.UpsertProfile(agentproto.ExecutionProfile{
			ID:                 slotID,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
			Model:              "gpt-5.4",
			Effort:             "high",
		}); err != nil {
			t.Fatal(err)
		}
	}
}
