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
// startCodexTurn -> thread/start & thread/resume -> real HTTP ctrlmcp -> plan_exit ->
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
							if tm, _ := item.(map[string]any); tm["name"] == "plan_exit" {
								foundExit = true
							}
						}
						if !foundExit {
							t.Errorf("expected plan_exit in ctrlmcp tools/list during plan phase, got %+v", toolsRaw)
						}
						callRealCtrlMCP(t, ep, auth, "tools/call", map[string]any{
							"name": "plan_exit",
							"arguments": map[string]any{
								"plan": "1. Fix Codex MCP injection\n2. Verify E2E handoff",
							},
						})
					}
				} else if curTurn == 3 {

					mu.Lock()
					trRes := threadResumes[len(threadResumes)-1]
					mu.Unlock()
					if ep3, auth3, ok3 := extractCtrlMCPFromConfig(trRes["config"]); ok3 {
						execList := callRealCtrlMCP(t, ep3, auth3, "tools/list", map[string]any{})
						execTools, _ := execList["tools"].([]any)
						foundEnter, foundExit := false, false
						for _, item := range execTools {
							if tm, _ := item.(map[string]any); tm["name"] == "plan_enter" {
								foundEnter = true
							} else if tm["name"] == "plan_exit" {
								foundExit = true
							}
						}
						if !foundEnter || foundExit {
							t.Errorf("expected execute phase tools/list to expose plan_enter and hide plan_exit, got %+v", execTools)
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

	_ = gw.SetToolHandler(ctrlmcp.ToolPlanExit, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := mgr.HandleExitPlanMode(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolPlanExit, args)
		}
		return res, err
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolPlanEnter, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := mgr.HandleEnterPlanMode(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolPlanEnter, args)
		}
		return res, err
	})

	proj, _, err := svc.AddProject("Kong", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	plainSess, _, err := svc.CreateSession(proj.ID, "Plain", "auto/deepseek-v4.1-flash", "high")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), plainSess.ID, "hello", "", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	if _, _, hasMCP := extractCtrlMCPFromConfig(threadStarts[0]["config"]); !hasMCP {
		mu.Unlock()
		t.Fatalf("expected kong-ctrlmcp on default root thread/start for baseline session/schedule tools, got %+v", threadStarts[0]["config"])
	}
	mu.Unlock()
	for _, td := range gw.VisibleTools(&plainSess) {
		if td.Name == ctrlmcp.ToolPlanExit || td.Name == ctrlmcp.ToolPlanEnter {
			t.Fatalf("plain session should not expose orchestrator tool %s", td.Name)
		}
	}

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

	resumesBefore := len(threadResumes)
	mu.Unlock()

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
// BeforeTurnStart instructs Planner to populate `handoff`, and plan_exit({plan, handoff})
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
