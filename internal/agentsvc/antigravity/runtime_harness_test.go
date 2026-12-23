package antigravity

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongdb"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockACPPeer struct {
	t *testing.T

	mu                sync.Mutex
	promptHandler     func(peer *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error)
	loadHandler       func(peer *mockACPPeerConn, sessionID string)
	authHandler       func(peer *mockACPPeerConn, methodID string, spec agentproto.AntigravitySpawnSpec) error
	authResult        map[string]any
	quotaResult       any
	initCapabilities  map[string]any
	models            []agyConfigChoice
	effortsByModel    map[string][]agyConfigChoice
	createdSessions   []string
	closedSessions    []string
	cancelledSessions []string
	lastInitParams    map[string]any
	lastSpawnSpec     agentproto.AntigravitySpawnSpec
	lastSessionNewReq map[string]any
	sessionNewReqs    []map[string]any
	setConfigCalls    []string
	setModelCalls     []string
	forkCalls         int
	// memory holds each conversation's prompts and answers once a test sets it;
	// forks then copy it the way agy 1.6.1 does.
	memory      map[string][]mockAgyMessage
	forkPoints  bool
	logoutCalls int
	nextSessNum atomic.Int64
}

type mockAgyMessage struct{ id, text string }

// remember answers one prompt and stores both sides.
func (p *mockACPPeer) remember(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
	var b strings.Builder
	for _, blk := range prompt {
		txt, _ := blk["text"].(string)
		b.WriteString(txt)
	}
	p.mu.Lock()
	id := fmt.Sprintf("agy-msg-%d", p.nextSessNum.Add(1))
	p.memory[sessionID] = append(p.memory[sessionID], mockAgyMessage{text: b.String()}, mockAgyMessage{id: id, text: "ok"})
	p.mu.Unlock()
	conn.sendUpdate(sessionID, map[string]any{
		"sessionUpdate": "agent_message_chunk", "messageId": id, "content": map[string]any{"type": "text", "text": "ok"},
	})
	return "end_turn", nil
}

// forkMemory copies a conversation up to the message _meta names. Like agy, it
// copies everything when _meta has another shape.
func (p *mockACPPeer) forkMemory(from, to string, params json.RawMessage) *agyRPCError {
	var req struct {
		Meta struct {
			Jetbrains struct {
				Air struct {
					Fork struct {
						MessageID string `json:"messageId"`
					} `json:"fork"`
				} `json:"air"`
			} `json:"jetbrains"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(params, &req)
	msgs, at := p.memory[from], req.Meta.Jetbrains.Air.Fork.MessageID
	if at != "" && p.forkPoints {
		i := slices.IndexFunc(msgs, func(m mockAgyMessage) bool { return m.id == at })
		if i < 0 {
			return &agyRPCError{Code: -32602, Message: "Invalid params"}
		}
		msgs = msgs[:i+1]
	}
	p.memory[to] = slices.Clone(msgs)
	return nil
}

type mockClientReply struct {
	result json.RawMessage
	rpcErr *agyRPCError
}

type mockACPPeerConn struct {
	peer      *mockACPPeer
	spec      agentproto.AntigravitySpawnSpec
	stdinR    *io.PipeReader
	stdoutW   *io.PipeWriter
	stderrW   *io.PipeWriter
	writeMu   sync.Mutex
	nextReqID atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan mockClientReply
	curModel  map[string]string
	curEffort map[string]string
	done      chan struct{}
	closeOnce sync.Once
}

func newMockACPPeer(t *testing.T) *mockACPPeer {
	t.Helper()
	return &mockACPPeer{
		t: t,
		models: []agyConfigChoice{
			{Value: "gemini-4-carbon", Name: "Gemini 4 Carbon", Description: "Frontier reasoning"},
			{Value: "claude-opus-5-5", Name: "Claude Opus 5.5", Description: "Anthropic Opus"},
		},
		effortsByModel: map[string][]agyConfigChoice{
			"gemini-4-carbon": {
				{Value: "low", Name: "Low"},
				{Value: "medium", Name: "Medium"},
				{Value: "high", Name: "High"},
			},
			"claude-opus-5-5": {},
		},
	}
}

func (p *mockACPPeer) factory() agentproto.AntigravityConnFactory {
	return func(ctx context.Context, spec agentproto.AntigravitySpawnSpec) (agentproto.AntigravityStdioPipes, error) {
		stdinR, stdinW := io.Pipe()
		stdoutR, stdoutW := io.Pipe()
		stderrR, stderrW := io.Pipe()
		p.mu.Lock()
		p.lastSpawnSpec = spec
		p.mu.Unlock()
		conn := &mockACPPeerConn{
			peer:      p,
			spec:      spec,
			stdinR:    stdinR,
			stdoutW:   stdoutW,
			stderrW:   stderrW,
			pending:   make(map[int64]chan mockClientReply),
			curModel:  make(map[string]string),
			curEffort: make(map[string]string),
			done:      make(chan struct{}),
		}
		go conn.serve(ctx)
		closePipes := func() error {
			conn.closeOnce.Do(func() {
				_ = stdinR.Close()
				_ = stdoutW.Close()
				_ = stderrW.Close()
				close(conn.done)
			})
			return nil
		}
		return agentproto.AntigravityStdioPipes{
			Stdin:         stdinW,
			Stdout:        stdoutR,
			Stderr:        stderrR,
			ServerVersion: "1.5.11-mock",
			Wait: func() error {
				<-conn.done
				return nil
			},
			Kill: closePipes,
		}, nil
	}
}

func (c *mockACPPeerConn) writeJSON(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.stdoutW.Write(append(raw, '\n'))
}

func (c *mockACPPeerConn) writeRawLine(line string) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.stdoutW.Write([]byte(line + "\n"))
}

func (c *mockACPPeerConn) sendUpdate(sessionID string, update map[string]any) {
	c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update":    update,
		},
	})
}

func (c *mockACPPeerConn) callClientEnvelope(method string, params any) (json.RawMessage, *agyRPCError, error) {
	id := c.nextReqID.Add(1) + 5000
	ch := make(chan mockClientReply, 1)
	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()
	c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	select {
	case rep := <-ch:
		return rep.result, rep.rpcErr, nil
	case <-c.done:
		return nil, nil, io.EOF
	case <-time.After(5 * time.Second):
		return nil, nil, fmt.Errorf("timed out waiting for client response to %s", method)
	}
}

func (c *mockACPPeerConn) callClient(method string, params any) (json.RawMessage, error) {
	res, rpcErr, err := c.callClientEnvelope(method, params)
	if err != nil {
		return nil, err
	}
	if rpcErr != nil {
		return nil, rpcErr
	}
	return res, nil
}

func (c *mockACPPeerConn) configOptionsFor(sessionID string) []map[string]any {
	c.peer.mu.Lock()
	models := append([]agyConfigChoice(nil), c.peer.models...)
	m := c.curModel[sessionID]
	if m == "" && len(models) > 0 {
		m = models[0].Value
	}
	effs := append([]agyConfigChoice(nil), c.peer.effortsByModel[m]...)
	eff := c.curEffort[sessionID]
	if eff == "" && len(effs) > 0 {
		eff = effs[len(effs)-1].Value
	}
	c.peer.mu.Unlock()

	opts := []map[string]any{
		{
			"id":           "model",
			"name":         "Model",
			"category":     "model",
			"type":         "select",
			"currentValue": m,
			"options":      models,
		},
	}
	if len(effs) > 0 {
		opts = append(opts, map[string]any{
			"id":           "thought_level",
			"name":         "Thinking Level",
			"category":     "thought_level",
			"type":         "select",
			"currentValue": eff,
			"options":      effs,
		})
	}
	return opts
}

func (c *mockACPPeerConn) serve(ctx context.Context) {
	defer func() {
		c.closeOnce.Do(func() {
			_ = c.stdinR.Close()
			_ = c.stdoutW.Close()
			_ = c.stderrW.Close()
			close(c.done)
		})
	}()
	sc := bufio.NewScanner(c.stdinR)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var env struct {
			ID     *int64          `json:"id,omitempty"`
			Method string          `json:"method,omitempty"`
			Params json.RawMessage `json:"params,omitempty"`
			Result json.RawMessage `json:"result,omitempty"`
			Error  *agyRPCError    `json:"error,omitempty"`
		}
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		if env.Method == "" && env.ID != nil {
			c.pendingMu.Lock()
			ch := c.pending[*env.ID]
			c.pendingMu.Unlock()
			if ch != nil {
				ch <- mockClientReply{result: env.Result, rpcErr: env.Error}
			}
			continue
		}
		go c.dispatch(ctx, env.ID, env.Method, env.Params)
	}
}

func (c *mockACPPeerConn) dispatch(_ context.Context, id *int64, method string, params json.RawMessage) {
	reply := func(res any, rpcErr *agyRPCError) {
		if id == nil {
			return
		}
		msg := map[string]any{"jsonrpc": "2.0", "id": *id}
		if rpcErr != nil {
			msg["error"] = rpcErr
		} else {
			msg["result"] = res
		}
		c.writeJSON(msg)
	}

	switch method {
	case "initialize":
		var initP map[string]any
		_ = json.Unmarshal(params, &initP)
		c.peer.mu.Lock()
		c.peer.lastInitParams = initP
		overrideCaps := c.peer.initCapabilities
		c.peer.mu.Unlock()
		caps := map[string]any{
			"loadSession": true,
			"promptCapabilities": map[string]any{
				"image":           true,
				"audio":           true,
				"embeddedContext": true,
			},
			"sessionCapabilities": map[string]any{
				"resume": map[string]any{},
				"list":   map[string]any{},
			},
			"auth": map[string]any{
				"logout": map[string]any{},
			},
		}
		for k, v := range overrideCaps {
			caps[k] = v
		}
		reply(map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": caps,
			"agentInfo": map[string]any{
				"name":    "Antigravity ACP Server",
				"version": "1.5.11-mock",
			},
			"authMethods": []map[string]any{
				{"id": "oauth-personal", "name": "Log in with Google"},
				{"id": "oauth-business", "name": "Gemini Enterprise"},
				{"id": "gemini-api-key", "name": "Use Gemini API key"},
				{"id": "agent-platform", "name": "Google Cloud"},
			},
		}, nil)

	case "authenticate":
		var p struct {
			MethodID string `json:"methodId"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		fn := c.peer.authHandler
		resObj := c.peer.authResult
		c.peer.mu.Unlock()
		if fn != nil {
			if err := fn(c, p.MethodID, c.spec); err != nil {
				reply(nil, &agyRPCError{Code: -32000, Message: err.Error()})
				return
			}
		}
		if resObj == nil {
			resObj = map[string]any{}
		}
		reply(resObj, nil)

	case "logout":
		c.peer.mu.Lock()
		c.peer.logoutCalls++
		c.peer.mu.Unlock()
		if c.spec.ACPDir != "" {
			_ = os.Remove(filepath.Join(c.spec.ACPDir, "acp_token.json"))
		}
		reply(map[string]any{}, nil)

	case "session/new":
		var rawMap map[string]any
		_ = json.Unmarshal(params, &rawMap)
		var p struct {
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(params, &p)
		sid := fmt.Sprintf("agy-thread-%d", c.peer.nextSessNum.Add(1))
		c.peer.mu.Lock()
		c.peer.lastSessionNewReq = rawMap
		c.peer.sessionNewReqs = append(c.peer.sessionNewReqs, rawMap)
		c.peer.createdSessions = append(c.peer.createdSessions, sid)
		c.curModel[sid] = "gemini-4-carbon"
		c.curEffort[sid] = "high"
		c.peer.mu.Unlock()
		if c.spec.ACPDir != "" {
			convDir := filepath.Join(c.spec.ACPDir, "conversations")
			_ = os.MkdirAll(convDir, 0700)
			_ = os.WriteFile(filepath.Join(convDir, sid+".meta"), []byte(`{"cwd":`+strconvQuote(p.Cwd)+`}`), 0600)
			_ = os.WriteFile(filepath.Join(convDir, sid+".db"), []byte("temp"), 0600)
		}
		c.sendUpdate(sid, map[string]any{
			"sessionUpdate": "available_commands_update",
			"availableCommands": []map[string]any{
				{"name": "compact", "description": "Compact context"},
				{"name": "plan", "description": "Create plan"},
			},
		})
		reply(map[string]any{
			"sessionId":     sid,
			"configOptions": c.configOptionsFor(sid),
		}, nil)

	case "session/resume", "session/load":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		if c.curModel[p.SessionID] == "" {
			c.curModel[p.SessionID] = "gemini-4-carbon"
			c.curEffort[p.SessionID] = "high"
		}
		loadFn := c.peer.loadHandler
		c.peer.mu.Unlock()
		if loadFn != nil {
			loadFn(c, p.SessionID)
		}
		reply(map[string]any{
			"sessionId":     p.SessionID,
			"configOptions": c.configOptionsFor(p.SessionID),
		}, nil)

	case "session/fork":
		sid := fmt.Sprintf("agy-fork-%d", c.peer.nextSessNum.Add(1))
		c.peer.mu.Lock()
		c.peer.forkCalls++
		if c.peer.memory != nil {
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(params, &p)
			if rpcErr := c.peer.forkMemory(p.SessionID, sid, params); rpcErr != nil {
				c.peer.mu.Unlock()
				reply(nil, rpcErr)
				return
			}
		}
		c.peer.createdSessions = append(c.peer.createdSessions, sid)
		c.curModel[sid] = "gemini-4-carbon"
		c.curEffort[sid] = "high"
		c.peer.mu.Unlock()
		reply(map[string]any{
			"sessionId":     sid,
			"configOptions": c.configOptionsFor(sid),
		}, nil)

	case "session/close":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		c.peer.closedSessions = append(c.peer.closedSessions, p.SessionID)
		c.peer.mu.Unlock()
		reply(map[string]any{}, nil)

	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		c.peer.cancelledSessions = append(c.peer.cancelledSessions, p.SessionID)
		c.peer.mu.Unlock()

	case "session/set_model":
		var p struct {
			SessionID string `json:"sessionId"`
			ModelID   string `json:"modelId"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		c.peer.setModelCalls = append(c.peer.setModelCalls, p.ModelID)
		c.curModel[p.SessionID] = p.ModelID
		c.peer.mu.Unlock()
		reply(map[string]any{
			"configOptions": c.configOptionsFor(p.SessionID),
		}, nil)

	case "session/set_config_option":
		var p struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     string `json:"value"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		c.peer.setConfigCalls = append(c.peer.setConfigCalls, p.ConfigID+"="+p.Value)
		if p.ConfigID == "model" {
			c.curModel[p.SessionID] = p.Value
		} else if p.ConfigID == "thought_level" {
			c.curEffort[p.SessionID] = p.Value
		}
		c.peer.mu.Unlock()
		reply(map[string]any{
			"configOptions": c.configOptionsFor(p.SessionID),
		}, nil)

	case "session/prompt":
		var p struct {
			SessionID string           `json:"sessionId"`
			Prompt    []map[string]any `json:"prompt"`
		}
		_ = json.Unmarshal(params, &p)
		c.peer.mu.Lock()
		fn := c.peer.promptHandler
		c.peer.mu.Unlock()
		stopReason := "end_turn"
		if fn != nil {
			sr, err := fn(c, p.SessionID, p.Prompt)
			if err != nil {
				reply(nil, &agyRPCError{Code: -32603, Message: err.Error()})
				return
			}
			if sr != "" {
				stopReason = sr
			}
		}
		reply(map[string]any{"stopReason": stopReason}, nil)

	case antigravityQuotaMethod:
		c.peer.mu.Lock()
		qr := c.peer.quotaResult
		c.peer.mu.Unlock()
		if qr == nil {
			reply(nil, &agyRPCError{Code: -32601, Message: "method not found"})
			return
		}
		reply(qr, nil)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func setupIsolatedAntigravityService(t *testing.T, peer *mockACPPeer, onEvent func(agentproto.SessionEvent)) (*agentsvc.Service, string) {
	return setupIsolatedAntigravityServiceWithIndex(t, peer, onEvent, nil)
}

func setupIsolatedAntigravityServiceWithIndex(t *testing.T, peer *mockACPPeer, onEvent func(agentproto.SessionEvent), onIndex func(agentproto.IndexSnapshot)) (*agentsvc.Service, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	binDir := t.TempDir()
	agyBin := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.11-mock\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	stateDir := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       stateDir,
		Version:        "test",
		PurePATHOnly:   true,
		OnSessionEvent: onEvent,
		OnIndexChanged: onIndex,
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	drv := NewDriver(Options{
		Service:     svc,
		ConnFactory: peer.factory(),
	})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	return svc, stateDir
}

func itemKinds(items []agentproto.TurnItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Kind
	}
	return out
}

func (m *agyMockSettledModule) ID() string { return "orchestrator" }
func (m *agyMockSettledModule) Order() int { return agentsvc.OrderOrchestrator }
func (m *agyMockSettledModule) BeforeTurnStart(_ context.Context, _ *agentproto.Session, plan *agentsvc.TurnPlan) error {
	prof := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotPlanner,
		Driver:             agentproto.DriverACP,
		ProviderInstanceID: "acp:antigravity",
		Model:              "gemini-4-carbon",
		Effort:             "high",
	}
	plan.ProfileOverride = &prof
	return nil
}
func (m *agyMockSettledModule) OnApprovalRequest(_ context.Context, _ *agentproto.Session, _ agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}
func (m *agyMockSettledModule) OnStepObserved(_ context.Context, _ *agentproto.Session, step agentsvc.StepEvent) error {
	m.mu.Lock()
	m.steps = append(m.steps, step)
	m.mu.Unlock()
	return nil
}
func (m *agyMockSettledModule) OnTurnSettled(_ context.Context, _ *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settled = append(m.settled, outcome)
	if !m.consumedOnce && m.nextAction.Kind != agentsvc.SettledLetRest {
		m.consumedOnce = true
		return m.nextAction, nil
	}
	return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
}

type stubSchedulerModule struct {
	id        string
	order     int
	settledFn func(context.Context, *agentproto.Session, agentsvc.TurnOutcome) (agentsvc.SettledAction, error)
}

func (m *stubSchedulerModule) ID() string { return m.id }
func (m *stubSchedulerModule) Order() int { return m.order }
func (m *stubSchedulerModule) BeforeTurnStart(context.Context, *agentproto.Session, *agentsvc.TurnPlan) error {
	return nil
}
func (m *stubSchedulerModule) OnApprovalRequest(context.Context, *agentproto.Session, agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}
func (m *stubSchedulerModule) OnStepObserved(context.Context, *agentproto.Session, agentsvc.StepEvent) error {
	return nil
}
func (m *stubSchedulerModule) OnTurnSettled(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	if m.settledFn != nil {
		return m.settledFn(ctx, s, outcome)
	}
	return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
}

func waitResourceCheck(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// TestAntigravityTurnObservesStepsSettlesSchedulerAndPreservesUserSelection verifies that
// dedicated Antigravity ACP turns:
//  1. Do NOT overwrite persisted UserSelection when ProfileOverride is active.
//  2. Emit StepEvents via observeStep for completed tool calls and compactions.
//  3. Invoke scheduleTurnSettled on finishAntigravityTurn so Orchestrator phase handoffs fire.

func writeMockAntigravityToken(t *testing.T, stateDir string) {
	t.Helper()
	p := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"client_id":"kong-cid","client_secret":"kong-sec","refresh_token":"kong-rtok","email":"test@example.com"}`), 0600); err != nil {
		t.Fatal(err)
	}
}

func mustAgyDriver(t *testing.T, svc *agentsvc.Service) *Driver {
	t.Helper()
	drv, ok := svc.Driver(agentsvc.DriverAntigravity)
	if !ok || drv == nil {
		t.Fatal("antigravity driver not registered")
	}
	d, ok := drv.(*Driver)
	if !ok || d == nil {
		t.Fatalf("unexpected antigravity driver type %T", drv)
	}
	return d
}

func checkBackgroundRestartFromDisk(t *testing.T, svc *agentsvc.Service, sessionID string, wantStatus string, wantContinue bool) {
	t.Helper()
	stateDir := t.TempDir()
	srcDB, err := kongdb.OpenStateDir(svc.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := srcDB.LoadAgentStore()
	_ = srcDB.Close()
	if err != nil {
		t.Fatal(err)
	}
	copyDB, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDB.SaveAgentStore(st); err != nil {
		_ = copyDB.Close()
		t.Fatal(err)
	}
	_ = copyDB.Close()
	restarted, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{Service: restarted})
	restarted.RegisterDriver(drv)
	defer func() {
		_ = drv.Close()
		_ = restarted.Close()
	}()
	got, _, ok := restarted.FindSession(sessionID)
	if !ok {
		t.Fatalf("restarted session %s missing", sessionID)
	}
	if got.Status != wantStatus {
		t.Fatalf("restarted session %s status=%q, want %q", sessionID, got.Status, wantStatus)
	}
	_ = wantContinue
}
