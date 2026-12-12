package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/sched/goal"

	"kong/internal/agentsvc/sched/swarm"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type mockSwitchCall struct {
	SessionID   string
	Model       string
	Effort      string
	ServiceTier string
}

type mockTurnRecord struct {
	Driver      string
	SessionID   string
	TurnID      string
	Prompt      string
	Model       string
	Effort      string
	RuntimeMode string
	MCPURL      string
	MCPToken    string
	AppendCtx   []string
	Handoff     *agentproto.HandoffBundle
	Allowed     []string
}

type scriptedTurnFn func(ctx context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string)

type scriptedMockDriver struct {
	name string

	mu            sync.Mutex
	openConfigs   []agentsvc.ProviderSessionConfig
	switchCalls   []mockSwitchCall
	turns         []mockTurnRecord
	sessions      []*scriptedMockSession
	driverClosed  bool
	onTurn        scriptedTurnFn
	turnSeq       atomic.Uint64
	threadSeq     atomic.Uint64
	openErrByMod  map[string]error
	startErrByMod map[string]error
}

func newScriptedMockDriver(name string, onTurn scriptedTurnFn) *scriptedMockDriver {
	return &scriptedMockDriver{
		name:          name,
		onTurn:        onTurn,
		openErrByMod:  make(map[string]error),
		startErrByMod: make(map[string]error),
	}
}

func (d *scriptedMockDriver) Name() string { return d.name }

func (d *scriptedMockDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	d.mu.Lock()
	if err := d.openErrByMod[cfg.Profile.Model]; err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.openConfigs = append(d.openConfigs, cfg)
	tid := strings.TrimSpace(cfg.ResumeNativeThreadID)
	if tid == "" {
		tid = fmt.Sprintf("%s-thread-%d", d.name, d.threadSeq.Add(1))
	}
	ps := &scriptedMockSession{
		driver:      d,
		cfg:         cfg,
		nativeTID:   tid,
		model:       cfg.Profile.Model,
		effort:      cfg.Profile.Effort,
		serviceTier: cfg.Profile.ServiceTier,
		mcpURL:      cfg.MCPEndpointURL,
		mcpToken:    cfg.MCPBearerToken,
		alive:       true,
	}
	d.sessions = append(d.sessions, ps)
	d.mu.Unlock()
	return ps, nil
}

func (d *scriptedMockDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}

func (d *scriptedMockDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, agentsvc.ErrUnsupportedCapability
}

func (d *scriptedMockDriver) Close() error {
	d.mu.Lock()
	d.driverClosed = true
	sessions := slices.Clone(d.sessions)
	d.mu.Unlock()
	for _, ps := range sessions {
		_ = ps.Close()
	}
	return nil
}

func (d *scriptedMockDriver) TurnRecords() []mockTurnRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.turns)
}

func (d *scriptedMockDriver) OpenConfigs() []agentsvc.ProviderSessionConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.openConfigs)
}

func (d *scriptedMockDriver) SwitchCalls() []mockSwitchCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.switchCalls)
}

func (d *scriptedMockDriver) IsClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.driverClosed
}

func (d *scriptedMockDriver) AllSessionsClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ps := range d.sessions {
		if ps.Alive() {
			return false
		}
	}
	return true
}

type scriptedMockSession struct {
	driver         *scriptedMockDriver
	cfg            agentsvc.ProviderSessionConfig
	nativeTID      string
	mu             sync.Mutex
	model          string
	effort         string
	serviceTier    string
	mcpURL         string
	mcpToken       string
	alive          bool
	interrupted    bool
	steeredPrompts []string
	interruptCount int
}

func (s *scriptedMockSession) Driver() string             { return s.driver.name }
func (s *scriptedMockSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *scriptedMockSession) ServerID() string           { return s.cfg.ServerID }
func (s *scriptedMockSession) NativeThreadID() string     { return s.nativeTID }
func (s *scriptedMockSession) Cwd() string                { return s.cfg.Cwd }
func (s *scriptedMockSession) RuntimeMode() string        { return s.cfg.RuntimeMode }

func (s *scriptedMockSession) CurrentModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *scriptedMockSession) CurrentEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effort
}

func (s *scriptedMockSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}

func (s *scriptedMockSession) MCPCredentials() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mcpURL, s.mcpToken
}

func (s *scriptedMockSession) SwitchModelInSession(_ context.Context, model, effort, serviceTier string) error {
	s.mu.Lock()
	s.model = model
	s.effort = effort
	s.serviceTier = serviceTier
	s.mu.Unlock()
	s.driver.mu.Lock()
	s.driver.switchCalls = append(s.driver.switchCalls, mockSwitchCall{
		SessionID:   s.cfg.SessionID,
		Model:       model,
		Effort:      effort,
		ServiceTier: serviceTier,
	})
	s.driver.mu.Unlock()
	return nil
}

func (s *scriptedMockSession) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	s.mcpURL = endpointURL
	s.mcpToken = bearerToken
	s.mu.Unlock()
	return nil
}

func (s *scriptedMockSession) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.driver.mu.Lock()
	if err := s.driver.startErrByMod[req.Model]; err != nil {
		s.driver.mu.Unlock()
		return "", err
	}
	s.driver.mu.Unlock()

	turnID := fmt.Sprintf("%s-turn-%d", s.driver.name, s.driver.turnSeq.Add(1))
	s.mu.Lock()
	if req.Model != "" {
		s.model = req.Model
	}
	if req.Effort != "" {
		s.effort = req.Effort
	}
	mcpURL := s.mcpURL
	mcpToken := s.mcpToken
	s.mu.Unlock()

	rec := mockTurnRecord{
		Driver:      s.driver.name,
		SessionID:   req.SessionID,
		TurnID:      turnID,
		Prompt:      req.Prompt,
		Model:       req.Model,
		Effort:      req.Effort,
		RuntimeMode: req.RuntimeMode,
		MCPURL:      mcpURL,
		MCPToken:    mcpToken,
		AppendCtx:   slices.Clone(req.AppendContext),
		Handoff:     req.Handoff,
		Allowed:     slices.Clone(req.AllowedTools),
	}
	s.driver.mu.Lock()
	s.driver.turns = append(s.driver.turns, rec)
	handler := s.driver.onTurn
	s.driver.mu.Unlock()

	go func() {
		if s.cfg.OnEvent != nil {
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "turn_started",
				SessionID: req.SessionID,
				ThreadID:  s.nativeTID,
				TurnID:    turnID,
			})
		}
		if handler != nil {
			handler(ctx, s, req, turnID)
		} else {
			s.CompleteTurn(turnID, "completed", "ok", "")
		}
	}()
	return turnID, nil
}

func (s *scriptedMockSession) CompleteTurn(turnID, status, text, errText string) {
	if s.cfg.OnEvent != nil {
		if text != "" {
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "agent_delta",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.nativeTID,
				TurnID:    turnID,
				ItemID:    turnID + "-msg",
				Delta:     text,
			})
		}
		s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.nativeTID,
			TurnID:    turnID,
			Status:    status,
			Error:     errText,
		})
	}
}

func (s *scriptedMockSession) EmitStep(step agentsvc.StepEvent) {
	if s.cfg.OnStep != nil {
		s.cfg.OnStep(step)
	}
}

func (s *scriptedMockSession) EmitDiff(diff string) {
	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_diff_updated",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.nativeTID,
			Text:      diff,
		})
	}
}

func (s *scriptedMockSession) RequestApproval(ctx context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
	if s.cfg.OnApproval == nil {
		return agentproto.RequestDecision{Action: "accept"}, nil
	}
	return s.cfg.OnApproval(ctx, req)
}

func (s *scriptedMockSession) SteerTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.mu.Lock()
	s.steeredPrompts = append(s.steeredPrompts, req.Prompt)
	s.mu.Unlock()
	return req.TurnIDHint, true, nil
}

func (s *scriptedMockSession) InterruptTurn(context.Context, string) error {
	s.mu.Lock()
	s.interrupted = true
	s.interruptCount++
	s.mu.Unlock()
	return nil
}

func (s *scriptedMockSession) SteeredPrompts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.steeredPrompts)
}

func (s *scriptedMockSession) InterruptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.interruptCount
}

func (s *scriptedMockSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return fmt.Sprintf("%s-fork-%d", s.driver.name, s.driver.threadSeq.Add(1)), nil
}

func (s *scriptedMockSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

// mockWorktreeManager provides isolated temp directories with deterministic dirty/clean tracking.
type mockWorktreeManager struct {
	baseDir string

	mu       sync.Mutex
	seq      int
	leases   map[string]agentsvc.WorktreeLease
	dirty    map[string]bool
	released []string
}

func newMockWorktreeManager(baseDir string) *mockWorktreeManager {
	return &mockWorktreeManager{
		baseDir: baseDir,
		leases:  make(map[string]agentsvc.WorktreeLease),
		dirty:   make(map[string]bool),
	}
}

func (m *mockWorktreeManager) SetDirty(leaseID string, dirty bool) {
	m.mu.Lock()
	m.dirty[leaseID] = dirty
	m.mu.Unlock()
}

func (m *mockWorktreeManager) Acquire(_ context.Context, opts agentsvc.WorktreeAcquireOptions) (agentsvc.WorktreeLease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	id := fmt.Sprintf("wt-lease-%d", m.seq)
	dir := filepath.Join(m.baseDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return agentsvc.WorktreeLease{}, err
	}
	lease := agentsvc.WorktreeLease{
		ID:          id,
		ProjectID:   opts.ProjectID,
		ProjectRoot: opts.ProjectRoot,
		SessionID:   opts.SessionID,
		MemberName:  opts.MemberName,
		Path:        dir,
		Branch:      opts.Branch,
		CreatedAt:   time.Now().UnixMilli(),
	}
	m.leases[id] = lease
	return lease, nil
}

func (m *mockWorktreeManager) Get(leaseID string) (agentsvc.WorktreeLease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[leaseID]
	return l, ok
}

func (m *mockWorktreeManager) ListByProject(projectID string) []agentsvc.WorktreeLease {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentsvc.WorktreeLease
	for _, l := range m.leases {
		if l.ProjectID == projectID {
			out = append(out, l)
		}
	}
	return out
}

func (m *mockWorktreeManager) SampleStatuses(_ context.Context, projectID string) (map[string]agentsvc.WorktreeStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]agentsvc.WorktreeStatus)
	for id, l := range m.leases {
		if l.ProjectID != projectID {
			continue
		}
		out[id] = agentsvc.WorktreeStatus{
			LeaseID: id,
			Path:    l.Path,
			Branch:  l.Branch,
			Dirty:   m.dirty[id],
		}
	}
	return out, nil
}

func (m *mockWorktreeManager) Release(_ context.Context, leaseID string, force bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.leases[leaseID]; !ok {
		return nil
	}
	if m.dirty[leaseID] && !force {
		return errors.New("worktree has uncommitted changes")
	}
	delete(m.leases, leaseID)
	m.released = append(m.released, leaseID)
	return nil
}

func (m *mockWorktreeManager) ReclaimOrphans(context.Context, map[string]bool) ([]string, error) {
	return nil, nil
}

func (m *mockWorktreeManager) ActiveLeaseIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.leases))
	for id := range m.leases {
		out = append(out, id)
	}
	return out
}

func (m *mockWorktreeManager) ReleasedLeaseIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.released)
}

// spyHookChain wraps a real HookChainRunner to prove zero hook invocations in default single-model mode.
type spyHookChain struct {
	inner         agentsvc.HookChain
	beforeCount   atomic.Int64
	approvalCount atomic.Int64
	stepCount     atomic.Int64
	settledCount  atomic.Int64
	resetCount    atomic.Int64
}

func (s *spyHookChain) Register(mod agentsvc.SchedulerModule) { s.inner.Register(mod) }
func (s *spyHookChain) Modules() []agentsvc.SchedulerModule   { return s.inner.Modules() }
func (s *spyHookChain) RunBeforeTurnStart(ctx context.Context, sess *agentproto.Session, plan *agentsvc.TurnPlan) error {
	s.beforeCount.Add(1)
	return s.inner.RunBeforeTurnStart(ctx, sess, plan)
}
func (s *spyHookChain) RunOnApprovalRequest(ctx context.Context, sess *agentproto.Session, req agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	s.approvalCount.Add(1)
	return s.inner.RunOnApprovalRequest(ctx, sess, req)
}
func (s *spyHookChain) RunOnStepObserved(ctx context.Context, sess *agentproto.Session, step agentsvc.StepEvent) error {
	s.stepCount.Add(1)
	return s.inner.RunOnStepObserved(ctx, sess, step)
}
func (s *spyHookChain) RunOnTurnSettled(ctx context.Context, sess *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	s.settledCount.Add(1)
	return s.inner.RunOnTurnSettled(ctx, sess, outcome)
}
func (s *spyHookChain) ResetSessionWatermarks(sessionID string) {
	s.resetCount.Add(1)
	s.inner.ResetSessionWatermarks(sessionID)
}
func (s *spyHookChain) ClearSessionFailover(sessionID string) {
	s.inner.ClearSessionFailover(sessionID)
}

func scrubLiveKongEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"KONG_SERVER_SOCK",
		"KONG_SERVER",
		"KONG_STATE_DIR",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"CLAUDE_CODE_MODEL_CATALOG",
	} {
		t.Setenv(k, "")
	}
}

func newTestSchedulingServer(
	t *testing.T,
	codexDrv *scriptedMockDriver,
	claudeDrv *scriptedMockDriver,
	wtMgr agentsvc.WorktreeManager,
) (*Server, string, string) {
	t.Helper()
	scrubLiveKongEnv(t)

	stateDir := t.TempDir()
	projDir := t.TempDir()
	drivers := map[string]agentsvc.ProviderDriver{}
	if codexDrv != nil {
		drivers[agentproto.DriverCodex] = codexDrv
	}
	if claudeDrv != nil {
		drivers[agentproto.DriverClaude] = claudeDrv
	}

	srv, err := NewServer(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     filepath.Join(stateDir, "s.sock"),
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		AgentDrivers:    drivers,
		WorktreeManager: wtMgr,
	}))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() {
		if srv.agent != nil {
			_ = srv.agent.Close()
		}
	})

	proj, _, err := srv.agent.AddProject("demo", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return srv, proj.ID, projDir
}

func callRPCJSON(t *testing.T, srv *Server, method string, params any, out any) *kongproto.APIError {
	t.Helper()
	var payload json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("marshal %s params: %v", method, err)
		}
		payload = b
	}
	raw, apiErr := srv.dispatchAgentMethod(context.Background(), nil, method, payload)
	if apiErr != nil {
		return apiErr
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("unmarshal %s response (%s): %v", method, string(raw), err)
		}
	}
	return nil
}

func postControlMCP(t *testing.T, endpoint, token, method string, params any) (int, map[string]any) {
	t.Helper()
	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
	}
	if params != nil {
		reqBody["params"] = params
	}
	b, _ := json.Marshal(reqBody)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var decoded map[string]any
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(bodyBytes, &decoded)
	return resp.StatusCode, decoded
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func toolNames(descs []agentproto.ToolDescriptor) []string {
	out := make([]string, len(descs))
	for i, d := range descs {
		out[i] = d.Name
	}
	return out
}

func TestSchedulingIntegration_DefaultSingleModelDirectChatAndSwitching(t *testing.T) {
	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		ps.EmitDiff("diff --git a/main.go b/main.go\n+// codex edit\n")
		ps.CompleteTurn(turnID, "completed", "codex reply for "+req.Model, "")
	})
	claudeDrv := newScriptedMockDriver(agentproto.DriverClaude, func(_ context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "claude reply for "+req.Model, "")
	})

	srv, projID, _ := newTestSchedulingServer(t, codexDrv, claudeDrv, nil)

	spy := &spyHookChain{inner: srv.agent.HookChain()}
	srv.agent.SetHookChain(spy)

	// Verify agent.profile.{list,upsert} RPCs round-trip full ExecutionProfile fields.
	var listResp struct {
		Profiles []agentproto.ExecutionProfile `json:"profiles"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.profile.list", map[string]any{}, &listResp); apiErr != nil {
		t.Fatalf("agent.profile.list: %v", apiErr)
	}
	if len(listResp.Profiles) < 5 {
		t.Fatalf("expected 5 built-in semantic slots, got %d", len(listResp.Profiles))
	}
	customProf := agentproto.ExecutionProfile{
		ID:                 "custom-auditor",
		ProviderInstanceID: "claude:audit",
		Driver:             agentproto.DriverClaude,
		Model:              "claude-opus-4-6",
		Effort:             "high",
		PreferHeteroAuthor: true,
		FailoverChain:      []string{"planner", "executor"},
	}
	var upsertResp struct {
		Profile agentproto.ExecutionProfile `json:"profile"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.profile.upsert", customProf, &upsertResp); apiErr != nil {
		t.Fatalf("agent.profile.upsert: %v", apiErr)
	}
	if !upsertResp.Profile.PreferHeteroAuthor || !slices.Equal(upsertResp.Profile.FailoverChain, []string{"planner", "executor"}) {
		t.Fatalf("upserted profile lost fields: %+v", upsertResp.Profile)
	}

	// Create default session (RuntimeMode omitted -> must normalize to "full-access").
	var createResp struct {
		Session agentproto.Session `json:"session"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.session.create", map[string]any{
		"project_id": projID,
		"model":      "gpt-5.3-codex",
		"effort":     "medium",
	}, &createResp); apiErr != nil {
		t.Fatalf("agent.session.create: %v", apiErr)
	}
	sess := createResp.Session
	if sess.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("expected default RuntimeMode=%q, got %q", agentproto.RuntimeModeFullAccess, sess.RuntimeMode)
	}
	if sess.Schedulers.Goal != nil || sess.Schedulers.Orchestrator != nil || sess.Schedulers.Swarm != nil {
		t.Fatalf("expected all schedulers nil on default session, got %+v", sess.Schedulers)
	}

	// Verify explicit workspace-write and read-only modes are preserved.
	var wsResp struct {
		Session agentproto.Session `json:"session"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.session.create", map[string]any{
		"project_id":   projID,
		"runtime_mode": agentproto.RuntimeModeWorkspaceWrite,
	}, &wsResp); apiErr != nil {
		t.Fatalf("create workspace-write session: %v", apiErr)
	}
	if wsResp.Session.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("expected workspace-write preserved, got %q", wsResp.Session.RuntimeMode)
	}

	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id":       sess.ID,
		"prompt":           "Hello direct chat",
		"model":            "gpt-5.3-codex",
		"reasoning_effort": "medium",
	}, nil); apiErr != nil {
		t.Fatalf("turn 1 start: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 1 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sess.ID)
		return ok && cur.Status == "idle" && len(codexDrv.TurnRecords()) == 1
	})

	if spy.beforeCount.Load() != 0 || spy.approvalCount.Load() != 0 || spy.stepCount.Load() != 0 || spy.settledCount.Load() != 0 {
		t.Fatalf("expected 0 hook calls in default single-model mode, got before=%d approval=%d step=%d settled=%d",
			spy.beforeCount.Load(), spy.approvalCount.Load(), spy.stepCount.Load(), spy.settledCount.Load())
	}
	visible := toolNames(srv.Scheduling().Gateway.VisibleTools(&sess))
	for _, name := range visible {
		if name == "goal_complete" || name == "plan_exit" || name == "plan_enter" || strings.HasPrefix(name, "swarm_") {
			t.Fatalf("unexpected scheduler-mode tool %q in default single-model session: %v", name, visible)
		}
	}
	if len(visible) == 0 {
		t.Fatalf("expected root session to expose baseline capability tools in default mode")
	}
	if opens := codexDrv.OpenConfigs(); len(opens) != 1 || opens[0].MCPBearerToken == "" {
		t.Fatalf("expected lazy MCP credentials attached for baseline capability tools, got %+v", opens)
	}

	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id":       sess.ID,
		"prompt":           "Switch model in place",
		"model":            "gpt-5.3-codex-spark",
		"reasoning_effort": "low",
	}, nil); apiErr != nil {
		t.Fatalf("turn 2 start: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 2 idle", func() bool {
		cur, _, ok := srv.agent.FindSession(sess.ID)
		return ok && cur.Status == "idle" && len(codexDrv.TurnRecords()) == 2
	})
	if len(codexDrv.OpenConfigs()) != 1 {
		t.Fatalf("expected zero restarts on same-vendor model switch, got %d OpenSession calls", len(codexDrv.OpenConfigs()))
	}
	if sw := codexDrv.SwitchCalls(); len(sw) != 1 || sw[0].Model != "gpt-5.3-codex-spark" || sw[0].Effort != "low" {
		t.Fatalf("expected SwitchModelInSession(gpt-5.3-codex-spark, low), got %+v", sw)
	}
	cur, _, _ := srv.agent.FindSession(sess.ID)
	if cur.UserSelection.Model != "gpt-5.3-codex-spark" || cur.UserSelection.Effort != "low" {
		t.Fatalf("expected UserSelection updated by user switch, got %+v", cur.UserSelection)
	}

	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id":       sess.ID,
		"prompt":           "Continue on Claude",
		"engine":           agentproto.EngineClaude,
		"model":            "claude-opus-4-6",
		"reasoning_effort": "high",
	}, nil); apiErr != nil {
		t.Fatalf("turn 3 start: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn 3 idle on claude", func() bool {
		cur, _, ok := srv.agent.FindSession(sess.ID)
		return ok && cur.Status == "idle" && len(claudeDrv.TurnRecords()) == 1
	})
	claudeTurns := claudeDrv.TurnRecords()
	if claudeTurns[0].Handoff == nil || claudeTurns[0].Handoff.Kind != "user_switch" || !strings.Contains(claudeTurns[0].Handoff.UnifiedDiff, "codex edit") {
		t.Fatalf("expected bounded user_switch HandoffBundle carrying codex diff, got %+v", claudeTurns[0].Handoff)
	}
	cur, _, _ = srv.agent.FindSession(sess.ID)
	if cur.ID != sess.ID || cur.UserSelection.Driver != agentproto.DriverClaude || cur.UserSelection.Model != "claude-opus-4-6" {
		t.Fatalf("expected same Session.ID and Claude UserSelection preserved, got %+v", cur.UserSelection)
	}
	if len(cur.ProviderThreads) != 2 {
		t.Fatalf("expected both codex and claude ProviderThreads recorded on Session, got %+v", cur.ProviderThreads)
	}
	if spy.beforeCount.Load() != 0 || spy.settledCount.Load() != 0 {
		t.Fatalf("default single-model switching must keep 0 hook calls, got before=%d settled=%d", spy.beforeCount.Load(), spy.settledCount.Load())
	}
}

func TestSchedulingIntegration_ThreeLayerGoalOrchestratorSwarm(t *testing.T) {
	var (
		coordTurnNum        atomic.Int32
		workerRelease       = make(chan struct{})
		verifierRelease     = make(chan struct{})
		verifierReleaseOnce sync.Once
		verifierPosted      = make(chan struct{})
		verifierPostedOnce  sync.Once
		workerStarted       = make(chan string, 2)
		verifierRan         = make(chan agentproto.Session, 1)
		coordCompleted      = make(chan struct{}, 1)
		editWakeSeen        atomic.Bool
		parkGuardBeatGoal   atomic.Bool
		coordPassthru       atomic.Bool
		coordDoneGuard      sync.Once
	)

	var srv *Server
	var coordSessID string

	claudeDrv := newScriptedMockDriver(agentproto.DriverClaude, func(ctx context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		sess, _, _ := srv.agent.FindSession(req.SessionID)
		mcpURL, mcpTok := ps.MCPCredentials()

		if sess.IsSwarmChild() && sess.Lineage.Role == agentproto.SessionRoleVerifier {
			select {
			case verifierRan <- sess:
			default:
			}

			select {
			case <-verifierRelease:
			case <-ctx.Done():
				return
			}

			_, _ = postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name":      ctrlmcp.ToolSwarmPost,
				"arguments": map[string]any{"text": "@coordinator [done] Verified edits and tests pass."},
			})
			verifierPostedOnce.Do(func() { close(verifierPosted) })
			ps.CompleteTurn(turnID, "completed", "verifier finished", "")
			return
		}

		if sess.Schedulers.Swarm != nil && sess.Schedulers.Swarm.CoordinatorPassthrough {
			coordPassthru.Store(true)
		}
		n := coordTurnNum.Add(1)
		switch n {
		case 1:

			_, addRes := postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name": ctrlmcp.ToolSwarmManage,
				"arguments": map[string]any{
					"action":    "add",
					"name":      "edit-1",
					"archetype": swarm.ArchetypeScopedEdit,
					"brief":     "Implement feature module",
				},
			})
			rawAdd, _ := json.Marshal(addRes)
			if strings.Contains(string(rawAdd), `"isError":true`) {
				ps.CompleteTurn(turnID, "failed", "", "failed to add edit-1: "+string(rawAdd))
				return
			}

			_, verRes := postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name": ctrlmcp.ToolSwarmManage,
				"arguments": map[string]any{
					"action":    "add",
					"name":      "verifier-1",
					"archetype": swarm.ArchetypeVerify,
					"author":    "edit-1",
					"brief":     "Verify edit-1 changes",
				},
			})
			rawVer, _ := json.Marshal(verRes)
			if strings.Contains(string(rawVer), `"isError":true`) {
				ps.CompleteTurn(turnID, "failed", "", "failed to add verifier-1: "+string(rawVer))
				return
			}

			ps.CompleteTurn(turnID, "completed", "delegated to workers", "")

		case 2:

			if strings.Contains(req.Prompt, "edit-1") || strings.Contains(strings.Join(req.AppendContext, "\n"), "edit-1") {
				editWakeSeen.Store(true)
			}

			verifierReleaseOnce.Do(func() { close(verifierRelease) })
			select {
			case <-verifierPosted:
			case <-ctx.Done():
				return
			}
			ps.CompleteTurn(turnID, "completed", "reviewing edit-1 before verifier report", "")

		default:

			combined := req.Prompt + "\n" + strings.Join(req.AppendContext, "\n")
			if strings.Contains(combined, "verifier-1") && strings.Contains(combined, "Verified edits and tests pass.") {
				parkGuardBeatGoal.Store(true)
			}

			_, _ = postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
				"name": ctrlmcp.ToolGoalComplete,
				"arguments": map[string]any{
					"summary":  "Swarm workers completed and verified",
					"evidence": "edit-1 + verifier-1 [done]",
				},
			})
			ps.CompleteTurn(turnID, "completed", "swarm goal done", "")
			coordDoneGuard.Do(func() { close(coordCompleted) })
		}
	})

	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(ctx context.Context, ps *scriptedMockSession, req agentsvc.ProviderTurnRequest, turnID string) {
		select {
		case workerStarted <- req.SessionID:
		default:
		}

		select {
		case <-workerRelease:
		case <-ctx.Done():
			return
		}
		mcpURL, mcpTok := ps.MCPCredentials()
		_, _ = postControlMCP(t, mcpURL, mcpTok, "tools/call", map[string]any{
			"name":      ctrlmcp.ToolSwarmPost,
			"arguments": map[string]any{"text": "@coordinator [done] Feature implemented cleanly."},
		})
		ps.CompleteTurn(turnID, "completed", "edit-1 done", "")
	})

	wtMgr := newMockWorktreeManager(t.TempDir())
	var projID string
	srv, projID, _ = newTestSchedulingServer(t, codexDrv, claudeDrv, wtMgr)

	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvErrCh := make(chan error, 1)
	go func() { srvErrCh <- srv.Run(srvCtx) }()
	t.Cleanup(func() {
		srvCancel()
		<-srvErrCh
	})
	waitForCondition(t, 3*time.Second, "kongd unix socket ready", func() bool {
		conn, err := net.DialTimeout("unix", srv.cfg.SocketPath, 100*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})

	var deltaMu sync.Mutex
	var receivedDeltas []SwarmBoardDeltaNotification
	var receivedDeltaBytes []int
	wsClient, err := kongrpc.ConnectControl(context.Background(), kongrpc.ClientOptions{
		Endpoint:    kongproto.UnixEndpoint(srv.cfg.SocketPath),
		ClientLabel: "test-swarm-ui",
		ClientKind:  "app",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "agent/swarmBoardDelta" {
				var notif SwarmBoardDeltaNotification
				if json.Unmarshal(ev.Data, &notif) == nil {
					deltaMu.Lock()
					receivedDeltas = append(receivedDeltas, notif)
					receivedDeltaBytes = append(receivedDeltaBytes, len(ev.Data))
					deltaMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	t.Cleanup(func() { wsClient.Close(context.Background()) })

	// Create root session (full-access default) & attach WebSocket subscriber.
	var createResp struct {
		Session agentproto.Session `json:"session"`
	}
	if err := wsClient.Call(context.Background(), "agent.session.create", map[string]any{
		"project_id": projID,
		"engine":     agentproto.EngineCodex,
		"model":      "gpt-5.3-codex",
		"attach":     true,
	}, &createResp); err != nil {
		t.Fatalf("ws agent.session.create: %v", err)
	}
	coordSessID = createResp.Session.ID

	if apiErr := callRPCJSON(t, srv, "agent.orchestrator.enable", map[string]any{
		"session_id": coordSessID,
	}, nil); apiErr != nil {
		t.Fatalf("enable orchestrator: %v", apiErr)
	}
	if _, err := srv.sched.Goal.SetGoal(context.Background(), coordSessID, goal.SetOptions{
		Objective: "Deliver feature via 3-layer swarm",
		MaxTurns:  10,
	}); err != nil {
		t.Fatalf("SetGoal: %v", err)
	}
	var swarmStartResp struct {
		SwarmID string                     `json:"swarm_id"`
		Session agentproto.Session         `json:"session"`
		Delta   agentproto.SwarmBoardDelta `json:"delta"`
	}
	if apiErr := callRPCJSON(t, srv, "agent.swarm.start", map[string]any{
		"session_id": coordSessID,
		"goal":       "Build and verify feature",
		"mode":       swarm.ModeAdaptive,
	}, &swarmStartResp); apiErr != nil {
		t.Fatalf("start swarm: %v", apiErr)
	}
	swarmID := swarmStartResp.SwarmID
	if !swarmStartResp.Session.Schedulers.Swarm.CoordinatorPassthrough {
		t.Fatal("expected CoordinatorPassthrough=true when Orchestrator co-enabled with Swarm")
	}

	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": coordSessID,
		"prompt":     "Decompose and coordinate feature build",
	}, nil); apiErr != nil {
		t.Fatalf("start coordinator turn: %v", apiErr)
	}

	// Wait for edit-1 worker to start running and verify verifier-1 inherited full-access + PreferHeteroAuthor (Claude).
	var editSessID string
	select {
	case editSessID = <-workerStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for edit-1 worker to start")
	}
	select {
	case verSess := <-verifierRan:
		if verSess.RuntimeMode != agentproto.RuntimeModeFullAccess {
			t.Fatalf("expected verifier to inherit full-access RuntimeMode, got %q", verSess.RuntimeMode)
		}
		if verSess.UserSelection.Driver != agentproto.DriverClaude {
			t.Fatalf("expected PreferHeteroAuthor verifier against Codex author to use Claude, got %+v", verSess.UserSelection)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for verifier-1 to run on Claude")
	}

	waitForCondition(t, 3*time.Second, "coordinator settled idle while edit-1 running", func() bool {
		cur, _, ok := srv.agent.FindSession(coordSessID)
		return ok && cur.Status == "idle"
	})
	time.Sleep(120 * time.Millisecond)
	if got := coordTurnNum.Load(); got != 1 {
		t.Fatalf("expected DeferredToSwarmWake (0-token sleep) to keep Coordinator at 1 turn while edit-1 runs, got %d turns", got)
	}
	if !coordPassthru.Load() {
		t.Fatal("expected CoordinatorPassthrough observed during Coordinator turn")
	}

	editSess, _, ok := srv.agent.FindSession(editSessID)
	if !ok {
		t.Fatal("edit-1 session not found")
	}
	if editSess.Schedulers.Orchestrator != nil {
		t.Fatal("scoped_edit worker must NOT start with Orchestrator enabled")
	}
	notifCh, _, unsubNotif := srv.Scheduling().Gateway.SubscribeNotifications(editSessID)
	defer unsubNotif()

	// Find edit-1's live mock session to emit 2 consecutive failing test steps.
	var editMockPS *scriptedMockSession
	codexDrv.mu.Lock()
	for _, ps := range codexDrv.sessions {
		if ps.cfg.SessionID == editSessID {
			editMockPS = ps
		}
	}
	codexDrv.mu.Unlock()
	if editMockPS == nil {
		t.Fatal("edit-1 mock provider session not found")
	}
	exitFail := int32(1)
	editMockPS.EmitStep(agentsvc.StepEvent{
		TurnID: "w-turn", ItemID: "w-cmd-1", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: &exitFail, StderrTail: "fail 1",
	})
	editMockPS.EmitStep(agentsvc.StepEvent{
		TurnID: "w-turn", ItemID: "w-cmd-2", Kind: agentsvc.StepKindCommand, Command: "go test ./...", ExitCode: &exitFail, StderrTail: "fail 2",
	})

	editPromoted, _, _ := srv.agent.FindSession(editSessID)
	if editPromoted.ID != editSessID {
		t.Fatalf("hot promotion must preserve same Session.ID")
	}
	if editPromoted.Schedulers.Orchestrator == nil || !editPromoted.Schedulers.Orchestrator.Enabled || editPromoted.Schedulers.Orchestrator.Phase != "plan_review" {
		t.Fatalf("expected scoped_edit hot-promoted to Orchestrator plan_review, got %+v", editPromoted.Schedulers.Orchestrator)
	}
	select {
	case msg := <-notifCh:
		if !strings.Contains(string(msg), "notifications/tools/list_changed") {
			t.Fatalf("expected notifications/tools/list_changed, got %s", string(msg))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for notifications/tools/list_changed after scoped_edit hot promotion")
	}

	editMCPURL, editMCPTok := editMockPS.MCPCredentials()
	if editMCPURL == "" || editMCPTok == "" {
		t.Fatal("edit-1 missing MCP credentials")
	}
	unauthorizedCalls := []struct {
		desc string
		tool string
		args map[string]any
	}{
		{"worker calling goal_complete", ctrlmcp.ToolGoalComplete, map[string]any{"summary": "x", "evidence": "y"}},
		{"worker killing peer it did not spawn", ctrlmcp.ToolSwarmManage, map[string]any{"action": "kill", "name": "verifier-1"}},
		{"worker setting swarm title", ctrlmcp.ToolSwarmManage, map[string]any{"action": "title", "title": "hijacked"}},
		{"worker ending swarm", ctrlmcp.ToolSwarmManage, map[string]any{"action": "end"}},
		{"worker posting to another swarm", ctrlmcp.ToolSwarmPost, map[string]any{"swarm_id": "other-swarm", "text": "spoof"}},
	}
	for _, tc := range unauthorizedCalls {
		_, body := postControlMCP(t, editMCPURL, editMCPTok, "tools/call", map[string]any{
			"name":      tc.tool,
			"arguments": tc.args,
		})
		raw, _ := json.Marshal(body)
		if !strings.Contains(string(raw), ctrlmcp.ErrCodeCapabilityDenied) {
			t.Fatalf("%s: expected capability_denied, got %s", tc.desc, string(raw))
		}
	}

	close(workerRelease)
	select {
	case <-coordCompleted:
	case <-time.After(6 * time.Second):
		t.Fatalf("timed out waiting for Coordinator wake and goal_complete after edit-1 finished")
	}
	waitForCondition(t, 3*time.Second, "coordinator goal completed & idle", func() bool {
		cur, _, ok := srv.agent.FindSession(coordSessID)
		return ok && cur.Status == "idle" && cur.Schedulers.Goal != nil && cur.Schedulers.Goal.Status == "completed"
	})
	if !editWakeSeen.Load() {
		t.Fatal("expected Coordinator Turn 2 wake after edit-1 posted @coordinator [done]")
	}
	if !parkGuardBeatGoal.Load() {
		t.Fatal("expected ParkGuard [31] to run ahead of Goal Guard [32] and deliver verifier-1's unread @coordinator mention on Turn 3")
	}
	if got := coordTurnNum.Load(); got != 3 {
		t.Fatalf("expected exactly 3 Coordinator turns (1 delegate + 1 edit-1 wake + 1 ParkGuard verifier-1 wake), got %d", got)
	}

	bigBody := strings.Repeat("A", 6*1024)
	for i := 0; i < 12; i++ {
		if _, err := srv.Scheduling().Swarm.Board().AppendMessage(swarmID, agentproto.SwarmBoardMessage{
			Sender: "edit-1",
			Text:   fmt.Sprintf("chunk-%02d %s", i, bigBody),
		}, false); err != nil {
			t.Fatalf("AppendMessage %d: %v", i, err)
		}
	}
	var cursor int64
	seenSeqs := make(map[int64]bool)
	pages := 0
	for {
		pages++
		if pages > 30 {
			t.Fatal("cursor paging exceeded expected page count")
		}
		var rawDelta json.RawMessage
		payload, _ := json.Marshal(map[string]any{
			"session_id": coordSessID,
			"after_seq":  cursor,
		})
		var apiErr *kongproto.APIError
		rawDelta, apiErr = srv.dispatchAgentMethod(context.Background(), nil, "agent.swarm.board.delta", payload)
		if apiErr != nil {
			t.Fatalf("agent.swarm.board.delta page %d: %v", pages, apiErr)
		}
		if len(rawDelta) > swarm.MaxBoardDeltaBytes {
			t.Fatalf("page %d delta frame %d bytes exceeded 32 KiB cap (%d)", pages, len(rawDelta), swarm.MaxBoardDeltaBytes)
		}
		var d agentproto.SwarmBoardDelta
		if err := json.Unmarshal(rawDelta, &d); err != nil {
			t.Fatalf("decode delta: %v", err)
		}
		for _, m := range d.Messages {
			if seenSeqs[m.Seq] {
				t.Fatalf("duplicate seq #%d across cursor pages", m.Seq)
			}
			seenSeqs[m.Seq] = true
		}
		if !d.HasMore {
			break
		}
		if d.LastSeq <= cursor {
			t.Fatalf("cursor failed to advance: prev=%d next=%d", cursor, d.LastSeq)
		}
		cursor = d.LastSeq
	}
	if pages < 2 {
		t.Fatalf("expected multi-page cursor pagination for >64 KiB board, got %d page(s)", pages)
	}
	if len(seenSeqs) < 12 {
		t.Fatalf("expected all posted messages paged cleanly, saw %d", len(seenSeqs))
	}

	deltaMu.Lock()
	nDeltas := len(receivedDeltas)
	sizes := slices.Clone(receivedDeltaBytes)
	deltaMu.Unlock()
	if nDeltas == 0 {
		t.Fatal("expected live WebSocket client to receive agent/swarmBoardDelta notifications")
	}
	for i, sz := range sizes {
		if sz > swarm.MaxBoardDeltaBytes {
			t.Fatalf("ws delta %d exceeded 32 KiB: %d bytes", i, sz)
		}
	}

	if apiErr := callRPCJSON(t, srv, "agent.swarm.stop", map[string]any{
		"session_id": coordSessID,
	}, nil); apiErr != nil {
		t.Fatalf("agent.swarm.stop: %v", apiErr)
	}
	afterStop, _, _ := srv.agent.FindSession(coordSessID)
	if afterStop.Schedulers.Swarm != nil {
		t.Fatalf("expected Swarm nil after EndCollaboration, got %+v", afterStop.Schedulers.Swarm)
	}
	if afterStop.Schedulers.Orchestrator == nil || !afterStop.Schedulers.Orchestrator.Enabled {
		t.Fatalf("expected prior Orchestrator cleanly restored on EndCollaboration, got %+v", afterStop.Schedulers.Orchestrator)
	}
	if len(wtMgr.ReleasedLeaseIDs()) == 0 {
		t.Fatal("expected clean worker worktree lease released on EndCollaboration")
	}
}

func TestSchedulingIntegration_CleanShutdownNoLeakedSocketsOrGoroutines(t *testing.T) {
	scrubLiveKongEnv(t)

	codexDrv := newScriptedMockDriver(agentproto.DriverCodex, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "done", "")
	})
	claudeDrv := newScriptedMockDriver(agentproto.DriverClaude, func(_ context.Context, ps *scriptedMockSession, _ agentsvc.ProviderTurnRequest, turnID string) {
		ps.CompleteTurn(turnID, "completed", "done", "")
	})
	wtMgr := newMockWorktreeManager(t.TempDir())

	stateDir := t.TempDir()
	projDir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     filepath.Join(stateDir, "s.sock"),
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		AgentDrivers: map[string]agentsvc.ProviderDriver{
			agentproto.DriverCodex:  codexDrv,
			agentproto.DriverClaude: claudeDrv,
		},
		WorktreeManager: wtMgr,
	}))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	proj, _, err := srv.agent.AddProject("shutdown-demo", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	cleanLease, err := wtMgr.Acquire(context.Background(), agentsvc.WorktreeAcquireOptions{
		ProjectID: proj.ID, ProjectRoot: projDir, MemberName: "clean-worker", Branch: "swarm/clean",
	})
	if err != nil {
		t.Fatalf("Acquire clean: %v", err)
	}
	dirtyLease, err := wtMgr.Acquire(context.Background(), agentsvc.WorktreeAcquireOptions{
		ProjectID: proj.ID, ProjectRoot: projDir, MemberName: "dirty-worker", Branch: "swarm/dirty",
	})
	if err != nil {
		t.Fatalf("Acquire dirty: %v", err)
	}
	wtMgr.SetDirty(dirtyLease.ID, true)

	sess, _, err := srv.agent.CreateSession(proj.ID, "shutdown-sess", "gpt-5.3-codex", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := srv.sched.Goal.SetGoal(context.Background(), sess.ID, goal.SetOptions{
		Objective: "test shutdown",
		MaxTurns:  2,
	}); err != nil {
		t.Fatalf("SetGoal: %v", err)
	}

	ep, tok, err := srv.Scheduling().Gateway.AttachSession(&agentproto.Session{
		ID:         sess.ID,
		Schedulers: agentproto.SessionSchedulers{Goal: &agentproto.GoalState{Status: "active", Objective: "test shutdown"}},
	})
	if err != nil || ep == "" || tok == "" {
		t.Fatalf("AttachSession failed: ep=%q tok=%q err=%v", ep, tok, err)
	}
	_, notifDone, _ := srv.Scheduling().Gateway.SubscribeNotifications(sess.ID)
	if status, _ := postControlMCP(t, ep, tok, "tools/list", nil); status != http.StatusOK {
		t.Fatalf("expected ctrlmcp HTTP 200 before Close, got %d", status)
	}

	if apiErr := callRPCJSON(t, srv, "agent.turn.start", map[string]any{
		"session_id": sess.ID,
		"prompt":     "hello before close",
	}, nil); apiErr != nil {
		t.Fatalf("start turn: %v", apiErr)
	}
	waitForCondition(t, 3*time.Second, "turn started on codex", func() bool {
		return len(codexDrv.TurnRecords()) >= 1
	})

	baseGoroutines := runtime.NumGoroutine()

	if err := srv.agent.Close(); err != nil {
		t.Fatalf("Service.Close: %v", err)
	}

	select {
	case <-notifDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected ctrlmcp notification subscriber closed on Service.Close()")
	}

	if active := srv.Scheduling().Gateway.TokenRegistry().ActiveHashCount(); active != 0 {
		t.Fatalf("expected 0 active Bearer tokens after Close, got %d", active)
	}
	parsed, _ := url.Parse(ep)
	if conn, dialErr := net.DialTimeout("tcp", parsed.Host, 200*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("expected ctrlmcp TCP listener %s closed after Service.Close()", parsed.Host)
	}

	if !codexDrv.IsClosed() || !claudeDrv.IsClosed() {
		t.Fatalf("expected all registered ProviderDrivers closed: codex=%v claude=%v", codexDrv.IsClosed(), claudeDrv.IsClosed())
	}
	if !codexDrv.AllSessionsClosed() || !claudeDrv.AllSessionsClosed() {
		t.Fatal("expected all live ProviderSessions closed on Service.Close()")
	}

	if !slices.Contains(wtMgr.ReleasedLeaseIDs(), cleanLease.ID) {
		t.Fatalf("expected clean worktree %s released on Close, released=%v", cleanLease.ID, wtMgr.ReleasedLeaseIDs())
	}
	if !slices.Contains(wtMgr.ActiveLeaseIDs(), dirtyLease.ID) {
		t.Fatalf("expected dirty worktree %s preserved on Close, active=%v", dirtyLease.ID, wtMgr.ActiveLeaseIDs())
	}

	waitForCondition(t, 2*time.Second, "goroutines settled after Close", func() bool {
		return runtime.NumGoroutine() <= baseGoroutines+2
	})
}

func TestMarshalBoundedSwarmBoardDeltaNotification_PopsTrailingWithoutSkippingSeq(t *testing.T) {
	chunk := strings.Repeat("Z", 7*1024)
	msgs := make([]agentproto.SwarmBoardMessage, 0, 5)
	for i := 1; i <= 5; i++ {
		msgs = append(msgs, agentproto.SwarmBoardMessage{
			Seq:    int64(i),
			Sender: "worker-1",
			Text:   fmt.Sprintf("msg-%d %s", i, chunk),
		})
	}
	delta := agentproto.SwarmBoardDelta{
		SwarmID:  "swarm-trim-1",
		LastSeq:  5,
		HasMore:  false,
		Messages: msgs,
	}

	notif, raw, ok := marshalBoundedSwarmBoardDeltaNotification("sess-coord", delta)
	if !ok {
		t.Fatal("expected marshalBoundedSwarmBoardDeltaNotification to succeed")
	}
	if len(raw) > swarm.MaxBoardDeltaBytes {
		t.Fatalf("marshaled notification exceeded 32 KiB cap: %d > %d", len(raw), swarm.MaxBoardDeltaBytes)
	}
	if len(notif.Delta.Messages) == 0 || len(notif.Delta.Messages) >= len(msgs) {
		t.Fatalf("expected trailing messages popped (preserving leading ones), got %d of %d", len(notif.Delta.Messages), len(msgs))
	}
	if !notif.Delta.HasMore {
		t.Fatal("expected HasMore=true when trailing messages were popped")
	}
	wantLastSeq := notif.Delta.Messages[len(notif.Delta.Messages)-1].Seq
	if notif.Delta.LastSeq != wantLastSeq || notif.Delta.LastSeq >= 5 {
		t.Fatalf("expected LastSeq recomputed to last retained message seq (%d < 5), got %d", wantLastSeq, notif.Delta.LastSeq)
	}

	oversized := agentproto.SwarmBoardDelta{
		SwarmID: "swarm-trim-2",
		LastSeq: 9,
		Messages: []agentproto.SwarmBoardMessage{
			{Seq: 9, Sender: "worker-1", Text: strings.Repeat("Q", swarm.MaxBoardDeltaBytes+1024)},
		},
	}
	notif2, raw2, ok2 := marshalBoundedSwarmBoardDeltaNotification("sess-coord", oversized)
	if !ok2 || len(raw2) > swarm.MaxBoardDeltaBytes {
		t.Fatalf("expected bounded fallback notification, ok=%v len=%d", ok2, len(raw2))
	}
	if len(notif2.Delta.Messages) != 0 || !notif2.Delta.HasMore || notif2.Delta.LastSeq != 0 {
		t.Fatalf("expected empty messages + HasMore=true + LastSeq=0 for oversized single message, got %+v", notif2.Delta)
	}
}
