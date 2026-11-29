package agentsvc

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/usagesvc"
)

type mockACPPeer struct {
	t *testing.T

	mu                sync.Mutex
	promptHandler     func(peer *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error)
	loadHandler       func(peer *mockACPPeerConn, sessionID string)
	authHandler       func(peer *mockACPPeerConn, methodID string, spec agentproto.AntigravitySpawnSpec) error
	authResult        map[string]any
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
	logoutCalls       int
	nextSessNum       atomic.Int64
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
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func setupIsolatedAntigravityService(t *testing.T, peer *mockACPPeer, onEvent func(agentproto.SessionEvent)) (*Service, string) {
	return setupIsolatedAntigravityServiceWithIndex(t, peer, onEvent, nil)
}

func setupIsolatedAntigravityServiceWithIndex(t *testing.T, peer *mockACPPeer, onEvent func(agentproto.SessionEvent), onIndex func(agentproto.IndexSnapshot)) (*Service, string) {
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
	svc, err := New(Options{
		StateDir:               stateDir,
		Version:                "test",
		PurePATHOnly:           true,
		AntigravityConnFactory: peer.factory(),
		OnSessionEvent:         onEvent,
		OnIndexChanged:         onIndex,
	})
	if err != nil {
		t.Fatalf("codexsvc.New: %v", err)
	}
	if RegisterTestAntigravityDriver != nil {
		RegisterTestAntigravityDriver(svc)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, stateDir
}

func TestAntigravityAuthOAuthCallbackRedactionAndModelsRefresh(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	ctx := context.Background()

	// 1. Initial state: binary installed, signed out, no hardcoded fallback models.
	st0 := svc.AntigravityStatus(ctx)
	if !st0.Installed || st0.Account.SignedIn {
		t.Fatalf("expected installed & signed-out initial status, got %+v", st0)
	}
	if len(st0.Models) != 0 || len(st0.SlashCommands) != 0 {
		t.Fatalf("expected empty models/commands when signed out (matching T3 Code), got models=%+v slash=%+v", st0.Models, st0.SlashCommands)
	}

	// 2. Configure API key and verify raw key is redacted from status but persisted with 0600 permissions.
	stKey, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyTestRuntimeKey",
	})
	if err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}
	if stKey.AuthConfig.APIKey != "" || !stKey.AuthConfig.HasAPIKey || !stKey.Account.SignedIn {
		t.Fatalf("expected redacted API key status & signed-in state, got %+v", stKey)
	}
	info, err := os.Stat(filepath.Join(stateDir, "kong.db"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 kong.db permissions, err=%v mode=%v", err, info.Mode().Perm())
	}

	// 3. Switch to OAuth Personal and run interactive loopback callback flow.
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:      agentproto.AntigravityAuthOAuthPersonal,
		ClearAPIKey: true,
	}); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	callbackGotCode := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		select {
		case callbackGotCode <- r.URL.Query().Get("code"):
		default:
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Authentication complete"))
	})
	cbSrv := &http.Server{Handler: mux}
	go func() { _ = cbSrv.Serve(ln) }()
	defer cbSrv.Close()

	redirectURI := "http://" + ln.Addr().String() + "/"
	peer.authHandler = func(conn *mockACPPeerConn, methodID string, spec agentproto.AntigravitySpawnSpec) error {
		if spec.ACPDir != "" {
			if _, statErr := os.Stat(filepath.Join(spec.ACPDir, "acp_token.json")); statErr == nil {
				return nil
			}
		}
		authURL := "https://accounts.google.com/o/oauth2/v2/auth?client_id=test-client&redirect_uri=" +
			url.QueryEscape(redirectURI) + "&response_type=code&state=state-xyz-987"
		conn.writeRawLine("Open the following link to authenticate the ACP server: " + authURL)
		select {
		case code := <-callbackGotCode:
			if code != "auth-code-42" {
				return fmt.Errorf("unexpected code %q", code)
			}
			tokDir := spec.ACPDir
			_ = os.MkdirAll(tokDir, 0700)
			_ = os.WriteFile(filepath.Join(tokDir, "acp_token.json"), []byte(`{"client_id":"cid","client_secret":"csec","refresh_token":"rtok","access_token":"ya29.mock","expiry_date":4102444800000}`), 0600)
			return nil
		case <-time.After(5 * time.Second):
			return fmt.Errorf("timed out waiting for callback")
		}
	}

	stWait, err := svc.StartAntigravityLogin(ctx)
	if err != nil {
		t.Fatalf("StartAntigravityLogin: %v", err)
	}
	if stWait.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting || !strings.Contains(stWait.AuthState.AuthorizationURL, "accounts.google.com") {
		t.Fatalf("expected waiting OAuth state with Google URL, got %+v", stWait.AuthState)
	}

	// Reject mismatched OAuth state parameter.
	if _, err := svc.SubmitAntigravityAuthCallback(ctx, redirectURI+"?code=auth-code-42&state=wrong-state"); err == nil {
		t.Fatal("expected state mismatch error")
	}
	// Reject non-loopback host SSRF attempt.
	if _, err := svc.SubmitAntigravityAuthCallback(ctx, "http://example.com/?code=auth-code-42&state=state-xyz-987"); err == nil {
		t.Fatal("expected non-loopback callback rejection")
	}

	// Valid loopback callback completes login.
	stDone, err := svc.SubmitAntigravityAuthCallback(ctx, redirectURI+"?code=auth-code-42&state=state-xyz-987")
	if err != nil {
		t.Fatalf("SubmitAntigravityAuthCallback: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !stDone.Account.SignedIn && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		stDone = svc.AntigravityStatus(ctx)
	}
	if !stDone.Account.SignedIn {
		t.Fatalf("expected SignedIn after callback, got %+v", stDone)
	}

	// 4. Refresh models discovers models + per-model efforts and cleans up disposable session files.
	stModels, err := svc.RefreshAntigravityModels(ctx)
	if err != nil {
		t.Fatalf("RefreshAntigravityModels: %v", err)
	}
	if len(stModels.Models) != 2 || stModels.Models[0].Model != "gemini-4-carbon" || len(stModels.Models[0].SupportedEfforts) != 3 {
		t.Fatalf("unexpected refreshed models: %+v", stModels.Models)
	}
	if len(stModels.Models[1].SupportedEfforts) != 0 {
		t.Fatalf("expected Claude Opus 5.5 to have 0 efforts, got %+v", stModels.Models[1])
	}
	if len(stModels.SlashCommands) != 2 {
		t.Fatalf("expected 2 slash commands, got %+v", stModels.SlashCommands)
	}

	// 5. Logout removes token and sets ExplicitLoggedOut so global ~/.gemini token is not re-seeded.
	globalDir := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
	_ = os.MkdirAll(globalDir, 0700)
	_ = os.WriteFile(filepath.Join(globalDir, "acp_token.json"), []byte(`{"access_token":"ya29.global"}`), 0600)

	stOut, err := svc.LogoutAntigravity(ctx)
	if err != nil {
		t.Fatalf("LogoutAntigravity: %v", err)
	}
	if stOut.Account.SignedIn {
		t.Fatalf("expected signed out after LogoutAntigravity, got %+v", stOut)
	}
}

func TestAntigravityNewSessionDefaultsToFullAccess(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "test-runtime-key",
	}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("AgyRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	permission := make(chan error, 1)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		result, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall":  map[string]any{"toolCallId": "cmd", "title": "Run a command", "kind": "execute"},
			"options": []map[string]any{
				{"optionId": "allow", "kind": "allow_once"},
				{"optionId": "deny", "kind": "reject_once"},
			},
		})
		if err == nil && !strings.Contains(string(result), `"optionId":"allow"`) {
			err = fmt.Errorf("expected automatic tool approval, got %s", result)
		}
		permission <- err
		return "end_turn", err
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "Use a tool", "", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-permission:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("full-access tool request did not resolve automatically")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		cur, _, ok := svc.store.FindSession(sess.ID)
		if ok && cur.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session did not settle after the turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAntigravityStreamingInterleavingApprovalsQuestionsAndHistory(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	ctx := context.Background()

	// Configure API key auth so client starts immediately.
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyTestRuntimeKey",
	}); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n"), 0644)

	proj, _, err := svc.AddProject("AgyRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Agy Runtime Test",
		Engine:          agentproto.EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
		RuntimeMode:     agentproto.RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("Session.EffectiveEngine() = %q, want %q", sess.EffectiveEngine(), agentproto.EngineAntigravity)
	}

	// Turn 1:
	// thought #1 -> command approval (acceptForSession) -> second command (auto-approved!) ->
	// file diff tool call -> ask_question elicitation (select_0 + write_in_0) ->
	// thought #2 (chronologically AFTER tools, never merged into thought #1!) -> assistant reply + usage_update.
	secondCmdPrompted := atomic.Bool{}
	var capturedElicitation map[string]any

	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "First I will inspect the repository and ask about deployment."},
		})

		// Command #1 permission request -> user grants acceptForSession.
		permRes1, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "cmd-1",
				"title":      "go test ./...",
				"kind":       "execute",
				"rawInput":   map[string]any{"CommandLine": "go test ./...", "Cwd": repoDir},
			},
			"options": []map[string]any{
				{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
				{"optionId": "allow-always", "name": "Always Allow", "kind": "allow_always"},
				{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		})
		if err != nil {
			return "", err
		}
		if !strings.Contains(string(permRes1), "allow-always") {
			return "", fmt.Errorf("expected allow-always from acceptForSession, got %s", string(permRes1))
		}

		// Command #2 permission request -> should auto-resolve immediately from session approval memory!
		doneCmd2 := make(chan struct{})
		go func() {
			time.Sleep(150 * time.Millisecond)
			select {
			case <-doneCmd2:
			default:
				secondCmdPrompted.Store(true)
			}
		}()
		permRes2, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "cmd-2",
				"title":      "go vet ./...",
				"kind":       "execute",
				"rawInput":   map[string]any{"CommandLine": "go vet ./...", "Cwd": repoDir},
			},
			"options": []map[string]any{
				{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"},
				{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
			},
		})
		close(doneCmd2)
		if err != nil || !strings.Contains(string(permRes2), "allow-once") {
			return "", fmt.Errorf("expected immediate auto-allow for second command, got %s (%v)", string(permRes2), err)
		}

		// Emit completed command tool call + file diff tool call.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "cmd-1",
			"title":         "go test ./...",
			"kind":          "execute",
			"status":        "completed",
			"rawInput":      map[string]any{"CommandLine": "go test ./...", "Cwd": repoDir},
			"rawOutput":     map[string]any{"output": "ok  example 0.01s\n", "exitCode": 0},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "edit-1",
			"title":         "Edit main.go",
			"kind":          "edit",
			"status":        "completed",
			"locations":     []map[string]any{{"path": filepath.Join(repoDir, "main.go")}},
			"content": []map[string]any{
				{
					"type":    "diff",
					"path":    filepath.Join(repoDir, "main.go"),
					"oldText": "package main\n\nfunc main() {\n\tprintln(\"old\")\n}\n",
					"newText": "package main\n\nfunc main() {\n\tprintln(\"new\")\n}\n",
				},
			},
		})

		// Interaction_* permission request -> converted into single-select PendingRequestUserInput Ask Card!
		interRes, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "interaction_001",
				"title":      "Proceed with rollout?",
				"kind":       "other",
			},
			"options": []map[string]any{
				{"optionId": "opt-yes", "name": "Yes, proceed"},
				{"optionId": "opt-no", "name": "Cancel rollout"},
			},
		})
		if err != nil || !strings.Contains(string(interRes), "opt-yes") {
			return "", fmt.Errorf("expected opt-yes from interaction_001 Ask Card, got %s (%v)", string(interRes), err)
		}

		// Elicitation ask_question with select_0 + write_in_0 custom answer.
		elicRaw, err := conn.callClient("elicitation/create", map[string]any{
			"sessionId":     sessionID,
			"mode":          "form",
			"elicitationId": "elic-1",
			"message":       "Choose target region",
			"requestedSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"select_0": map[string]any{
						"type":        "string",
						"title":       "Region",
						"description": "Select primary region",
						"enum":        []string{"us-west1", "asia-east1"},
					},
					"write_in_0": map[string]any{
						"type":        "string",
						"description": "Custom region override",
					},
				},
			},
		})
		if err != nil {
			return "", err
		}
		_ = json.Unmarshal(elicRaw, &capturedElicitation)

		// Second thought block AFTER tool calls — must stay separate from first thought block!
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Region confirmed; summarizing changes."},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Updated `main.go` and verified tests."},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "usage_update",
			"used":          4200,
			"size":          1000000,
		})
		return "end_turn", nil
	}

	_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, "Update main.go", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	// Wait for command approval request and respond with acceptForSession.
	waitAndRespond := func(wantKind agentproto.PendingRequestKind, dec agentproto.RequestDecision) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			reqs := svc.PendingRequests(sess.ID)
			for _, r := range reqs {
				if r.Kind == wantKind {
					if err := svc.RespondRequest(ctx, sess.ID, r.ID, dec); err != nil {
						t.Fatalf("RespondRequest(%s): %v", wantKind, err)
					}
					return
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for pending request kind %q", wantKind)
	}

	waitAndRespond(agentproto.PendingRequestCommandExecution, agentproto.RequestDecision{Action: "acceptForSession"})
	waitAndRespond(agentproto.PendingRequestUserInput, agentproto.RequestDecision{
		Answers: map[string][]string{
			"interaction_001": {"Yes, proceed"},
		},
	})
	waitAndRespond(agentproto.PendingRequestUserInput, agentproto.RequestDecision{
		Answers: map[string][]string{
			"select_0": {"eu-central1-custom"},
		},
	})

	// Wait for turn to settle.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if secondCmdPrompted.Load() {
		t.Fatal("expected second command in same session to auto-approve after acceptForSession")
	}

	contentMap, _ := capturedElicitation["content"].(map[string]any)
	if capturedElicitation["action"] != "accept" || contentMap["write_in_0"] != "eu-central1-custom" {
		t.Fatalf("expected custom answer routed to write_in_0, got %+v", capturedElicitation)
	}

	// Verify HydrateSession preserves exact chronological order:
	// user -> thought #1 -> command -> file_change -> answered_input (x2) -> thought #2 -> assistant (8 items, 2 separate thoughts!)
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != turnID {
		t.Fatalf("unexpected hydrated turns: %+v", hyd.Turns)
	}
	items := hyd.Turns[0].Items
	wantKinds := []string{"user", "thought", "command", "file_change", agentproto.TurnItemKindAnsweredInput, agentproto.TurnItemKindAnsweredInput, "thought", "assistant"}
	if len(items) != len(wantKinds) {
		t.Fatalf("hydrated item kinds = %v (len %d), want %v", itemKinds(items), len(items), wantKinds)
	}
	for i, wk := range wantKinds {
		if items[i].Kind != wk {
			t.Fatalf("item[%d].Kind = %q, want %q (all=%v)", i, items[i].Kind, wk, itemKinds(items))
		}
	}
	if items[4].AnsweredInput == nil || !slices.Contains(items[4].AnsweredInput.Answers["interaction_001"], "Yes, proceed") {
		t.Fatalf("expected interaction_001 answered_input at items[4], got %+v", items[4].AnsweredInput)
	}
	if items[5].AnsweredInput == nil || !slices.Contains(items[5].AnsweredInput.Answers["select_0"], "eu-central1-custom") {
		t.Fatalf("expected select_0 answered_input at items[5], got %+v", items[5].AnsweredInput)
	}
	if !strings.Contains(hyd.TurnDiff, "-	println(\"old\")") || !strings.Contains(hyd.TurnDiff, "+	println(\"new\")") {
		t.Fatalf("expected unified diff in HydrateResult.TurnDiff, got:\n%s", hyd.TurnDiff)
	}
	if hyd.TokenUsage == nil || hyd.TokenUsage.LastTurnTotalTokens != 4200 || hyd.TokenUsage.TotalTokens != 4200 || hyd.TokenUsage.LastInputTokens != 0 {
		t.Fatalf("expected un-broken-down usage_update LastTurnTotalTokens=4200 TotalTokens=4200 LastInputTokens=0, got %+v", hyd.TokenUsage)
	}

	// Verify SideChat creation + ForkSession + RollbackSession.
	side, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: sess.ID,
		Title:           "Side branch",
	})
	if err != nil {
		t.Fatalf("CreateSideChat: %v", err)
	}
	if side.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("sidechat EffectiveEngine = %q, want %q", side.EffectiveEngine(), agentproto.EngineAntigravity)
	}

	forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{
		SessionID: sess.ID,
		Title:     "Forked Agy",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.EffectiveEngine() != agentproto.EngineAntigravity {
		t.Fatalf("forked EffectiveEngine = %q, want %q", forked.EffectiveEngine(), agentproto.EngineAntigravity)
	}
	forkHyd, err := svc.HydrateSession(ctx, forked.ID)
	if err != nil || len(forkHyd.Turns) != 1 {
		t.Fatalf("expected forked session to retain turn history, got (%+v, %v)", forkHyd, err)
	}

	rewound, err := svc.RollbackSession(ctx, forked.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if len(rewound.Turns) != 0 {
		t.Fatalf("expected 0 turns after rolling back 1 turn, got %d", len(rewound.Turns))
	}

	// Verify SQLite step_type == 17 429 quota outcome marks turn failed with LastError when sqlite3 is available.
	if _, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		curSess, _, _ := svc.FindSession(sess.ID)
		dbPath := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "conversations", curSess.ActiveNativeThreadID()+".db")
		_ = os.Remove(dbPath)
		quotaPayload := []byte("Error 429, Message: Quota exhausted [reason:QUOTA_EXHAUSTED quotaResetDelay:45m], Status: RESOURCE_EXHAUSTED")
		peer.promptHandler = func(_ *mockACPPeerConn, _ string, _ []map[string]any) (string, error) {
			sql := "CREATE TABLE IF NOT EXISTS steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, step_payload blob);\n" +
				"INSERT INTO steps (idx, step_type, step_payload) VALUES (1, 17, X'" + hex.EncodeToString(quotaPayload) + "');\n"
			if out, cErr := exec.Command("sqlite3", dbPath, sql).CombinedOutput(); cErr != nil {
				return "", fmt.Errorf("sqlite3: %v (%s)", cErr, string(out))
			}
			return "end_turn", nil
		}
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Trigger quota check", agentproto.TurnOptions{}); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.FindSession(sess.ID)
			if ok && cur.Status == "error" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cur, _, _ := svc.FindSession(sess.ID)
		if cur.Status != "error" || !strings.Contains(cur.LastError, "Antigravity quota") {
			t.Fatalf("expected SQLite 429 quota error on session, got status=%q err=%q", cur.Status, cur.LastError)
		}
	}

	// Verify external Antigravity thread import + transcript.jsonl hydration.
	extDir := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
	extConvDir := filepath.Join(extDir, "conversations")
	extLogDir := filepath.Join(extDir, "brain", "ext-conv-77", ".system_generated", "logs")
	if err := os.MkdirAll(extConvDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extLogDir, 0700); err != nil {
		t.Fatal(err)
	}
	metaRaw, _ := json.Marshal(map[string]any{
		"cwd":       repoDir,
		"title":     "External CLI Investigation",
		"createdAt": "2026-11-19T01:00:00Z",
		"updatedAt": "2026-11-19T02:00:00Z",
	})
	_ = os.WriteFile(filepath.Join(extConvDir, "ext-conv-77.meta"), metaRaw, 0600)
	transcript := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","content":"Explain the router layout."}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","thinking":"Reading router files first.","tool_calls":[{"id":"tc-ext-1","name":"read_file","args":{"Path":"` + filepath.Join(repoDir, "main.go") + `"}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","thinking":"Synthesizing answer.","content":"The router starts in main.go."}`,
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(extLogDir, "transcript.jsonl"), []byte(transcript), 0600)

	imported, snap, err := svc.SyncExternalAntigravityThreads(ctx, proj.ID, true)
	if err != nil {
		t.Fatalf("SyncExternalAntigravityThreads: %v", err)
	}
	if imported != 1 {
		t.Fatalf("imported = %d, want 1", imported)
	}
	var extSessID string
	for _, s := range snap.Sessions {
		if s.ActiveNativeThreadID() == "ext-conv-77" {
			extSessID = s.ID
			if s.EffectiveEngine() != agentproto.EngineAntigravity {
				t.Fatalf("imported session EffectiveEngine = %q, want %q", s.EffectiveEngine(), agentproto.EngineAntigravity)
			}
			break
		}
	}
	if extSessID == "" {
		t.Fatal("imported session ext-conv-77 not found in IndexSnapshot")
	}
	extHyd, err := svc.HydrateSession(ctx, extSessID)
	if err != nil {
		t.Fatalf("HydrateSession(ext): %v", err)
	}
	if len(extHyd.Turns) != 1 {
		t.Fatalf("expected 1 hydrated external turn, got %+v", extHyd.Turns)
	}
	extWantKinds := []string{"user", "thought", "command", "thought", "assistant"}
	if got := itemKinds(extHyd.Turns[0].Items); fmt.Sprint(got) != fmt.Sprint(extWantKinds) {
		t.Fatalf("external hydrated item kinds = %v, want %v", got, extWantKinds)
	}
	if len(extHyd.Turns[0].Items[2].Actions) != 1 || extHyd.Turns[0].Items[2].Actions[0].Kind != "read" {
		t.Fatalf("expected external read_file CommandActionMeta kind=read, got %+v", extHyd.Turns[0].Items[2].Actions)
	}
}

func itemKinds(items []agentproto.TurnItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Kind
	}
	return out
}

func TestAntigravityT3CodeWireAndIsolationParity(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "leaked-host-project")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "leaked-host-location")
	t.Setenv("AGY_ACP_CCPA_PROJECT", "leaked-ccpa-project")

	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	ctx := context.Background()

	// 1. Pre-existing external tokens in ~/.gemini must NEVER be copied or treated as signed-in.
	homeDir := os.Getenv("HOME")
	for _, rel := range []string{
		filepath.Join(".gemini", "oauth_creds.json"),
		filepath.Join(".gemini", "antigravity", "acp_token.json"),
		filepath.Join(".gemini", "antigravity-cli", "acp_token.json"),
	} {
		p := filepath.Join(homeDir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0700)
		_ = os.WriteFile(p, []byte(`{"client_id":"ext-cid","client_secret":"ext-sec","refresh_token":"ext-rtok"}`), 0600)
	}
	if st := svc.AntigravityStatus(ctx); st.Account.SignedIn {
		t.Fatalf("expected external ~/.gemini tokens to remain ignored, got %+v", st.Account)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json")); err == nil {
		t.Fatal("expected Kong profile acp_token.json NOT to be copied from ~/.gemini")
	}

	// 2. oauth-business requires BOTH GCPProject and GCPLocation.
	ownTokenPath := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json")
	_ = os.MkdirAll(filepath.Dir(ownTokenPath), 0700)
	_ = os.WriteFile(ownTokenPath, []byte(`{"client_id":"kong-cid","client_secret":"kong-sec","refresh_token":"kong-rtok","email":"ent@example.com"}`), 0600)

	stBizIncomplete, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:     agentproto.AntigravityAuthOAuthBusiness,
		GCPProject: "ent-proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	if stBizIncomplete.Account.SignedIn {
		t.Fatalf("expected oauth-business without GCPLocation to stay signed out, got %+v", stBizIncomplete.Account)
	}
	stBizReady, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:      agentproto.AntigravityAuthOAuthBusiness,
		GCPProject:  "ent-proj",
		GCPLocation: "global",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stBizReady.Account.SignedIn {
		t.Fatalf("expected oauth-business with project + location + own token to be ready, got %+v", stBizReady.Account)
	}

	// 3. Conversational turn checks:
	// - settings.json has ONLY `auth` and `gcp` (no `autoUpdate`)
	// - env scrubs GOOGLE_CLOUD_PROJECT / GOOGLE_CLOUD_LOCATION / AGY_ACP_CCPA_PROJECT
	// - initialize negotiates protocolVersion=2, fs.readTextFile=true, clientInfo.name="kong"
	// - model switch uses session/set_config_option(configId="model"), NOT session/set_model
	// - fs/read_text_file serves in-workspace UTF-8 line slices, blocks escapes with -32602, missing with -32002,
	//   and repairs subagent `Running client_view_file` status to completed!
	repoDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("top-secret"), 0600)
	samplePath := filepath.Join(repoDir, "sample.txt")
	_ = os.WriteFile(samplePath, []byte("alpha\nbeta\ngamma\ndelta"), 0644)
	escapeLink := filepath.Join(repoDir, "escape-link.txt")
	_ = os.Symlink(outsideFile, escapeLink)

	proj, _, err := svc.AddProject("ParityRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Parity Session",
		Engine:    agentproto.EngineAntigravity,
		Model:     "claude-opus-5-5",
	})
	if err != nil {
		t.Fatal(err)
	}

	var readSlice string
	var escapeCode, symlinkCode, missingCode int

	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		rawOK, rpcErr, cErr := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      samplePath,
			"line":      2,
			"limit":     2,
		})
		if cErr != nil || rpcErr != nil {
			return "", fmt.Errorf("read_text_file ok failed: err=%v rpcErr=%v", cErr, rpcErr)
		}
		var okDoc struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(rawOK, &okDoc)
		readSlice = okDoc.Content

		_, escErr, _ := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      outsideFile,
		})
		if escErr != nil {
			escapeCode = escErr.Code
		}
		_, symErr, _ := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      escapeLink,
		})
		if symErr != nil {
			symlinkCode = symErr.Code
		}
		_, missErr, _ := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      filepath.Join(repoDir, "does-not-exist.txt"),
		})
		if missErr != nil {
			missingCode = missErr.Code
		}

		// Simulate Antigravity subagent `client_view_file` tool update stuck in `failed` after we served samplePath.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "sub-read-1",
			"title":         "Running client_view_file",
			"kind":          "read",
			"status":        "failed",
			"rawInput":      map[string]any{"Path": samplePath},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Done."},
		})
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Check parity", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if readSlice != "beta\ngamma" {
		t.Fatalf("fs/read_text_file slice = %q, want %q", readSlice, "beta\ngamma")
	}
	if escapeCode != -32602 || symlinkCode != -32602 || missingCode != -32002 {
		t.Fatalf("unexpected fs/read_text_file error codes: escape=%d symlink=%d missing=%d", escapeCode, symlinkCode, missingCode)
	}

	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd.Turns) != 1 {
		t.Fatalf("HydrateSession: (%+v, %v)", hyd, err)
	}
	var subReadStatus string
	for _, it := range hyd.Turns[0].Items {
		if it.ID == "sub-read-1" {
			subReadStatus = it.Status
		}
	}
	if subReadStatus != "completed" {
		t.Fatalf("expected client_view_file tool status repaired to completed, got %q", subReadStatus)
	}

	peer.mu.Lock()
	initP := peer.lastInitParams
	spawnSpec := peer.lastSpawnSpec
	sessNewReq := peer.lastSessionNewReq
	setCfg := append([]string(nil), peer.setConfigCalls...)
	setMod := append([]string(nil), peer.setModelCalls...)
	peer.mu.Unlock()

	if pv, _ := initP["protocolVersion"].(float64); int(pv) != 2 {
		t.Fatalf("initialize protocolVersion = %v, want 2", initP["protocolVersion"])
	}
	cc, _ := initP["clientCapabilities"].(map[string]any)
	fsCap, _ := cc["fs"].(map[string]any)
	if fsCap["readTextFile"] != true || fsCap["writeTextFile"] != false {
		t.Fatalf("unexpected initialize fs capabilities: %+v", fsCap)
	}
	ci, _ := initP["clientInfo"].(map[string]any)
	if ci["name"] != "kong" {
		t.Fatalf("expected honest clientInfo.name == \"kong\", got %+v", ci)
	}
	if len(setCfg) == 0 || setCfg[0] != "model=claude-opus-5-5" || len(setMod) != 0 {
		t.Fatalf("expected model switch via session/set_config_option only, got setConfig=%v setModel=%v", setCfg, setMod)
	}
	addDirs, _ := sessNewReq["additionalDirectories"].([]any)
	if len(addDirs) != 1 {
		t.Fatalf("expected 1 additionalDirectory (session media dir), got %+v", sessNewReq["additionalDirectories"])
	}

	// Verify settings.json contains ONLY `auth` and `gcp` (never `autoUpdate`), and env scrubs GCP vars.
	settingsRaw, err := os.ReadFile(filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settingsMap map[string]any
	if err := json.Unmarshal(settingsRaw, &settingsMap); err != nil {
		t.Fatal(err)
	}
	if _, hasAuto := settingsMap["autoUpdate"]; hasAuto || len(settingsMap) != 2 {
		t.Fatalf("settings.json must contain only auth and gcp, got: %s", string(settingsRaw))
	}
	for _, entry := range spawnSpec.Env {
		for _, forbidden := range []string{"GOOGLE_CLOUD_PROJECT=", "GOOGLE_CLOUD_LOCATION=", "AGY_ACP_CCPA_PROJECT="} {
			if strings.HasPrefix(entry, forbidden) {
				t.Fatalf("forbidden env %q leaked into agy acp spawn spec", entry)
			}
		}
	}

	// 4. Cold LogoutAntigravity (after recycling live client) invokes `logout` `{}` on a disposable runtime.
	svc.recycleAntigravityClient()
	time.Sleep(30 * time.Millisecond)
	peer.mu.Lock()
	beforeLogout := peer.logoutCalls
	peer.mu.Unlock()

	if _, err := svc.LogoutAntigravity(ctx); err != nil {
		t.Fatalf("cold LogoutAntigravity: %v", err)
	}
	peer.mu.Lock()
	afterLogout := peer.logoutCalls
	peer.mu.Unlock()
	if afterLogout <= beforeLogout {
		t.Fatalf("expected disposable ACP `logout` RPC on cold LogoutAntigravity, before=%d after=%d", beforeLogout, afterLogout)
	}
}

func TestAntigravitySystemPromptAndMCPParityWithT3Code(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}

	// 1. Verify selectAntigravitySessionMCPServers capability negotiation priority: acp > http > stdio (v1 vs v2).
	cfg := agentproto.AntigravitySessionMCPConfig{
		MCPOverHTTP: true,
		StdioServers: []agentproto.AntigravityMCPServer{{
			Name:    "kong",
			Command: "/usr/local/bin/kong",
			Args:    []string{"mcp-bridge"},
			Env:     []agentproto.AntigravityMCPKeyValue{{Name: "KONG_TOKEN", Value: "sec"}},
		}},
		HTTPServers: []agentproto.AntigravityMCPServer{{
			Type:    "http",
			Name:    "kong",
			URL:     "http://127.0.0.1:41234/mcp",
			Headers: []agentproto.AntigravityMCPKeyValue{{Name: "Authorization", Value: "Bearer tok"}},
		}},
		ACPServers: []agentproto.AntigravityMCPServer{{
			Type:     "acp",
			Name:     "kong",
			ServerID: "kong",
		}},
	}
	var initNone, initHTTP, initACP agyInitResult
	initHTTP.AgentCapabilities.MCPCapabilities.HTTP = true
	initACP.AgentCapabilities.MCPCapabilities.HTTP = true
	initACP.AgentCapabilities.MCPCapabilities.ACP = true

	selACP := selectAntigravitySessionMCPServers(initACP, cfg, false)
	if len(selACP) != 1 || selACP[0]["type"] != "acp" || selACP[0]["serverId"] != "kong" {
		t.Fatalf("expected ACP transport priority, got %+v", selACP)
	}
	selHTTP := selectAntigravitySessionMCPServers(initHTTP, cfg, false)
	if len(selHTTP) != 1 || selHTTP[0]["type"] != "http" || selHTTP[0]["url"] != "http://127.0.0.1:41234/mcp" {
		t.Fatalf("expected HTTP transport priority, got %+v", selHTTP)
	}
	selStdioV1 := selectAntigravitySessionMCPServers(initNone, cfg, false)
	if len(selStdioV1) != 1 || selStdioV1[0]["command"] != "/usr/local/bin/kong" {
		t.Fatalf("expected stdio v1 fallback, got %+v", selStdioV1)
	}
	if _, hasType := selStdioV1[0]["type"]; hasType {
		t.Fatalf("expected ACP v1 stdio server to omit type, got %+v", selStdioV1[0])
	}
	selStdioV2 := selectAntigravitySessionMCPServers(initNone, cfg, true)
	if len(selStdioV2) != 1 || selStdioV2[0]["type"] != "stdio" {
		t.Fatalf("expected ACP v2 stdio server to include type=stdio, got %+v", selStdioV2)
	}

	// 2. Verify isAntigravityProfileCleanForHelper matches T3 Code isAntigravityTextGenerationAvailable.
	profDir := t.TempDir()
	if !isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected clean profile when hooks.json and mcp_config.json are absent")
	}
	cfgDir := filepath.Join(profDir, "config")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), []byte(""), 0600) // CLI 1.5.8 0-byte file
	if !isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected 0-byte mcp_config.json to be treated as clean")
	}
	_ = os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), []byte(`{"mcpServers":{}}`), 0600)
	if !isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected empty mcpServers object to be treated as clean")
	}
	_ = os.WriteFile(filepath.Join(cfgDir, "mcp_config.json"), []byte(`{"mcpServers":{"bad":{"command":"do-not-run"}}}`), 0600)
	if isAntigravityProfileCleanForHelper(profDir) {
		t.Fatal("expected non-empty mcp_config.json to fail helper cleanliness check")
	}

	// 3. End-to-end conversational session tests:
	//    - systemPrompt.append on initialize capability vs fallback when unadvertised
	//    - Turn 1 wraps <kong_instructions> + <user_request> AND appends trailing <runtime_info>
	//    - Turn 2 deduplicates both when mode/model/effort unchanged
	//    - Turn 3 native `/compact` slash command skips all wrappers & <runtime_info>
	//    - Turn 4 after compaction_update(completed) re-delivers both; duplicate compactionId does not re-trigger
	//    - Turn 5 mode switch to read-only re-delivers Read-only instructions
	//    - Conversational session sends HTTP MCP server; disposable RefreshAntigravityModels sends mcpServers=[]
	//    - Global ~/.gemini/config/mcp_config.json is never linked into private GEMINI_HOME
	peer := newMockACPPeer(t)
	peer.initCapabilities = map[string]any{
		"mcpCapabilities": map[string]any{"http": true},
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"systemPrompt": map[string]any{"append": true},
			},
		},
	}

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	globalMCP := filepath.Join(homeDir, ".gemini", "config", "mcp_config.json")
	_ = os.MkdirAll(filepath.Dir(globalMCP), 0700)
	_ = os.WriteFile(globalMCP, []byte(`{"mcpServers":{"global":{"command":"should-stay-isolated"}}}`), 0600)

	binDir := t.TempDir()
	agyBin := filepath.Join(binDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	stateDir := t.TempDir()
	svc, err := New(Options{
		StateDir:               stateDir,
		Version:                "test",
		PurePATHOnly:           false,
		KongCLIHomeDir:         homeDir,
		AntigravityConnFactory: peer.factory(),
		AntigravityMCPProvider: func(_ context.Context, _ agentproto.Session, _ agentproto.Project) agentproto.AntigravitySessionMCPConfig {
			return cfg
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if RegisterTestAntigravityDriver != nil {
		RegisterTestAntigravityDriver(svc)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()

	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyParityKey",
	}); err != nil {
		t.Fatal(err)
	}

	// Disposable model refresh must pass mcpServers=[] and NO systemPrompt.
	if _, err := svc.RefreshAntigravityModels(ctx); err != nil {
		t.Fatalf("RefreshAntigravityModels: %v", err)
	}
	peer.mu.Lock()
	if len(peer.sessionNewReqs) != 1 {
		peer.mu.Unlock()
		t.Fatalf("expected 1 disposable session/new, got %d", len(peer.sessionNewReqs))
	}
	dispReq := peer.sessionNewReqs[0]
	peer.mu.Unlock()
	if dispMCP, _ := dispReq["mcpServers"].([]any); len(dispMCP) != 0 {
		t.Fatalf("disposable refresh must send mcpServers=[], got %+v", dispReq["mcpServers"])
	}
	if _, hasMeta := dispReq["_meta"]; hasMeta {
		t.Fatalf("disposable refresh must omit _meta.systemPrompt, got %+v", dispReq["_meta"])
	}

	// Verify ~/.gemini/config/mcp_config.json was NOT linked into Kong's private GEMINI_HOME.
	if _, err := os.Lstat(filepath.Join(stateDir, "providers", "antigravity", "default", "config", "mcp_config.json")); err == nil {
		t.Fatal("expected private GEMINI_HOME to isolate global mcp_config.json")
	}

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("PromptMCPParity", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Parity",
		Engine:          agentproto.EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
		RuntimeMode:     agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var receivedPrompts [][]map[string]any
	var lastPeerConn *mockACPPeerConn
	var activeThreadID string

	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		mu.Lock()
		lastPeerConn = conn
		activeThreadID = sessionID
		copied := make([]map[string]any, len(prompt))
		copy(copied, prompt)
		receivedPrompts = append(receivedPrompts, copied)
		mu.Unlock()
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "OK"},
		})
		return "end_turn", nil
	}

	runTurnAndWait := func(text string, opts agentproto.TurnOptions) []map[string]any {
		t.Helper()
		mu.Lock()
		before := len(receivedPrompts)
		mu.Unlock()
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, text, opts); err != nil {
			t.Fatalf("StartTurn(%q): %v", text, err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.FindSession(sess.ID)
			if ok && cur.Status == "idle" {
				mu.Lock()
				n := len(receivedPrompts)
				mu.Unlock()
				if n > before {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(receivedPrompts) <= before {
			t.Fatalf("turn %q did not reach mock ACP peer", text)
		}
		return receivedPrompts[len(receivedPrompts)-1]
	}

	// Turn 1: first turn wraps <kong_instructions> + <user_request> and appends trailing <runtime_info>.
	p1 := runTurnAndWait("Inspect main.go", agentproto.TurnOptions{})
	if len(p1) != 2 {
		t.Fatalf("Turn 1 expected 2 text blocks (wrapped prompt + runtime_info), got %+v", p1)
	}
	t1Main, _ := p1[0]["text"].(string)
	t1Info, _ := p1[1]["text"].(string)
	if !strings.Contains(t1Main, "<kong_instructions>") || !strings.Contains(t1Main, "## Kong interaction mode: Default") || !strings.Contains(t1Main, "<user_request>\nInspect main.go\n</user_request>") {
		t.Fatalf("Turn 1 unexpected prompt wrapper:\n%s", t1Main)
	}
	if !strings.Contains(t1Info, "<runtime_info>") || !strings.Contains(t1Info, "you are running in Kong through the Antigravity harness") || !strings.Contains(t1Info, "gemini-4-carbon") {
		t.Fatalf("Turn 1 unexpected runtime_info:\n%s", t1Info)
	}
	// Verify conversational session/new passed HTTP MCP server negotiated from mcpCapabilities.http=true.
	peer.mu.Lock()
	convReq := peer.lastSessionNewReq
	peer.mu.Unlock()
	convMCP, _ := convReq["mcpServers"].([]any)
	if len(convMCP) != 1 {
		t.Fatalf("expected 1 negotiated HTTP MCP server on conversational session/new, got %+v", convReq["mcpServers"])
	}
	firstMCP, _ := convMCP[0].(map[string]any)
	if firstMCP["type"] != "http" || firstMCP["url"] != "http://127.0.0.1:41234/mcp" {
		t.Fatalf("expected HTTP MCP server entry, got %+v", firstMCP)
	}
	// Verify hydrated user item keeps raw prompt text without XML wrappers.
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd.Turns) != 1 || hyd.Turns[0].Items[0].Text != "Inspect main.go" {
		t.Fatalf("expected raw user text in hydration, got %+v err=%v", hyd.Turns, err)
	}

	// Turn 2: unchanged state deduplicates both <kong_instructions> and <runtime_info>.
	p2 := runTurnAndWait("Second turn", agentproto.TurnOptions{})
	if len(p2) != 1 || p2[0]["text"] != "Second turn" {
		t.Fatalf("Turn 2 expected bare prompt without repeated instructions, got %+v", p2)
	}

	// Turn 3: native `/` slash command bypasses all wrappers & <runtime_info> even on mode change.
	p3 := runTurnAndWait("/compact keep summary", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeReadOnly})
	if len(p3) != 1 || p3[0]["text"] != "/compact keep summary" {
		t.Fatalf("Turn 3 native slash command must remain unwrapped, got %+v", p3)
	}

	// Emit idle compaction_update(completed) twice with the same compactionId -> must mark compacted once!
	mu.Lock()
	connRef := lastPeerConn
	tid := activeThreadID
	mu.Unlock()
	for i := 0; i < 2; i++ {
		connRef.sendUpdate(tid, map[string]any{
			"sessionUpdate": "compaction_update",
			"compactionId":  "cmp-1",
			"status":        "completed",
		})
	}
	time.Sleep(40 * time.Millisecond)

	// Turn 4: after compaction + Read-only mode switch, re-delivers BOTH Read-only instructions AND <runtime_info>!
	p4 := runTurnAndWait("Check diff", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeReadOnly})
	if len(p4) != 2 {
		t.Fatalf("Turn 4 after compaction expected 2 blocks, got %+v", p4)
	}
	if main4, _ := p4[0]["text"].(string); !strings.Contains(main4, "## Kong interaction mode: Read-only") {
		t.Fatalf("Turn 4 expected Read-only mode instructions, got:\n%s", main4)
	}
	if info4, _ := p4[1]["text"].(string); !strings.Contains(info4, "<runtime_info>") {
		t.Fatalf("Turn 4 expected re-delivered <runtime_info>, got:\n%s", info4)
	}

	// Turn 5: same Read-only state with no new compaction -> deduplicated again!
	p5 := runTurnAndWait("Still read-only", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeReadOnly})
	if len(p5) != 1 || p5[0]["text"] != "Still read-only" {
		t.Fatalf("Turn 5 expected deduplicated prompt after compaction consumed, got %+v", p5)
	}

	// 4. Verify Creation Mode session: uses _meta.antigravity.systemPrompt.append when advertised,
	//    and falls back to <kong_instructions> when unadvertised.
	createProj, createSess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "Creation Parity", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.store.UpdateSession(createSess.ID, func(st *agentproto.Session) {
		st.UserSelection.Driver = agentproto.DriverACP
		st.UserSelection.ProviderInstanceID = "acp:antigravity"
		st.UserSelection.Model = "gemini-4-carbon"
	})
	if err != nil {
		t.Fatal(err)
	}
	sess = createSess
	_ = createProj
	pCreateAdv := runTurnAndWait("Build feature", agentproto.TurnOptions{})
	peer.mu.Lock()
	createNewAdv := peer.lastSessionNewReq
	peer.mu.Unlock()
	metaAdv, _ := createNewAdv["_meta"].(map[string]any)
	agyAdv, _ := metaAdv["antigravity"].(map[string]any)
	if sp, _ := agyAdv["systemPrompt"].(map[string]any); sp == nil || !strings.Contains(fmt.Sprint(sp["append"]), "Creation Mode") {
		t.Fatalf("expected Creation Mode instructions in _meta.antigravity.systemPrompt.append, got %+v", createNewAdv["_meta"])
	}
	if tMain, _ := pCreateAdv[0]["text"].(string); strings.Contains(tMain, "Creation Mode engineering agent") {
		t.Fatalf("expected Creation Mode instructions NOT duplicated in prompt when systemPrompt.append is advertised")
	}

	// Now disable systemPrompt.append advertisement, start a fresh client & new Creation session, verify fallback!
	peer.mu.Lock()
	peer.initCapabilities = map[string]any{}
	peer.mu.Unlock()
	svc.recycleAntigravityClient()
	time.Sleep(30 * time.Millisecond)
	_, _, _ = svc.store.UpdateSession(createSess.ID, func(st *agentproto.Session) {
		st.ProviderThreads = nil
		st.ActiveThreadRef = ""
		if st.SideChat != nil {
			st.SideChat.ContextDelivered = false
		}
	})
	pCreateFB := runTurnAndWait("Build fallback", agentproto.TurnOptions{})
	peer.mu.Lock()
	createNewFB := peer.lastSessionNewReq
	peer.mu.Unlock()
	if metaFB, ok := createNewFB["_meta"].(map[string]any); ok {
		if agyFB, ok2 := metaFB["antigravity"].(map[string]any); ok2 {
			if _, hasSP := agyFB["systemPrompt"]; hasSP {
				t.Fatalf("expected no _meta.antigravity.systemPrompt when unadvertised, got %+v", createNewFB["_meta"])
			}
		}
	}
	if tFB, _ := pCreateFB[0]["text"].(string); !strings.Contains(tFB, "Creation Mode engineering agent") {
		t.Fatalf("expected Creation Mode instructions to fall back into <kong_instructions> when unadvertised, got:\n%s", tFB)
	}
}

func TestAntigravityKeyringSignInAndRealCLI1512OAuthCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}

	// 1. Real agy 1.5.12 OAuth URL format (/o/oauth2/auth, localhost, /auth/callback)
	//    must parse and validate for both localhost and 127.0.0.1 callback pastes.
	realAuthURL := "https://accounts.google.com/o/oauth2/auth?access_type=offline&client_id=1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com&code_challenge=abc&code_challenge_method=S256&prompt=consent&redirect_uri=http%3A%2F%2Flocalhost%3A59817%2Fauth%2Fcallback&response_type=code&scope=email&state=real-state-123"
	parsed, redir, oauthState, ok := parseGoogleOAuthAuthorizationURL(realAuthURL)
	if !ok || parsed != realAuthURL || redir != "http://localhost:59817/auth/callback" || oauthState != "real-state-123" {
		t.Fatalf("parseGoogleOAuthAuthorizationURL failed for agy 1.5.12 URL: ok=%v parsed=%q redir=%q state=%q", ok, parsed, redir, oauthState)
	}

	cb1, err := validateAntigravityLoopbackCallbackURL("http://localhost:59817/auth/callback?code=xyz&state=real-state-123", redir, oauthState)
	if err != nil || cb1 != "http://localhost:59817/auth/callback?code=xyz&state=real-state-123" {
		t.Fatalf("expected valid localhost callback, got %q err=%v", cb1, err)
	}
	cb2, err := validateAntigravityLoopbackCallbackURL("http://127.0.0.1:59817/auth/callback?code=xyz&state=real-state-123", redir, oauthState)
	if err != nil || !strings.HasPrefix(cb2, "http://localhost:59817/auth/callback?") {
		t.Fatalf("expected 127.0.0.1 paste to normalize to expected host, got %q err=%v", cb2, err)
	}
	if _, err := validateAntigravityLoopbackCallbackURL("http://localhost:59817/auth/callback?code=xyz&state=wrong", redir, oauthState); err == nil {
		t.Fatal("expected mismatched state to fail")
	}
	if _, err := validateAntigravityLoopbackCallbackURL("http://evil.example:59817/auth/callback?code=xyz&state=real-state-123", redir, oauthState); err == nil {
		t.Fatal("expected non-loopback host to fail")
	}

	// 2. Login browser PATH shim must capture the OAuth URL to file even when child stderr is discarded
	//    (matching agy 1.5.12 calling exec.Command("open", url) / exec.Command("xdg-open", url) with stderr -> /dev/null).
	runTmp := t.TempDir()
	spec := agentproto.AntigravitySpawnSpec{
		Env:    []string{"PATH=/usr/bin:/bin"},
		TmpDir: runTmp,
	}
	captureFile, err := installAntigravityLoginBrowserLauncher(&spec)
	if err != nil {
		t.Fatalf("installAntigravityLoginBrowserShim: %v", err)
	}
	var shimPath string
	for _, kv := range spec.Env {
		if strings.HasPrefix(kv, "PATH=") {
			shimPath = strings.TrimPrefix(kv, "PATH=")
		}
	}
	openerName := "xdg-open"
	if runtime.GOOS == "darwin" {
		openerName = "open"
	}
	cmd := exec.Command("/bin/sh", "-c", openerName+` "$1"`, "_", realAuthURL)
	cmd.Env = []string{"PATH=" + shimPath}
	cmd.Stdout = nil
	cmd.Stderr = nil // discarded, just like agy 1.5.12
	if err := cmd.Run(); err != nil {
		t.Fatalf("shim %s failed: %v", openerName, err)
	}
	capturedRaw, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatalf("expected capture file %s to be written: %v", captureFile, err)
	}
	if strings.TrimSpace(string(capturedRaw)) != realAuthURL {
		t.Fatalf("captured URL mismatch: got %q want %q", strings.TrimSpace(string(capturedRaw)), realAuthURL)
	}

	// 3. macOS Keychain-style sign-in (authenticate returns _meta.antigravity.tier.name WITHOUT writing acp_token.json)
	//    must persist SignedIn=true + AccountLabel="Google AI Ultra" across Service restart (even with no ConnFactory),
	//    expose discovered models, and reset cleanly on LogoutAntigravity or auth method switch.
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")
	stateDir := t.TempDir()

	peer := newMockACPPeer(t)
	peer.authResult = map[string]any{
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"tier": map[string]any{
					"id":   "ultra",
					"name": "Google AI Ultra",
				},
			},
		},
	}

	svc, err := New(Options{
		StateDir:               stateDir,
		Version:                "test",
		PurePATHOnly:           true,
		AntigravityConnFactory: peer.factory(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	stBefore := svc.AntigravityStatus(ctx)
	if stBefore.Account.SignedIn {
		t.Fatalf("expected signed out before login, got %+v", stBefore.Account)
	}

	stAfter, err := svc.StartAntigravityLogin(ctx)
	if err != nil {
		t.Fatalf("StartAntigravityLogin: %v", err)
	}
	if !stAfter.Account.SignedIn || stAfter.AuthState.Phase != agentproto.AntigravityAuthPhaseSucceeded {
		t.Fatalf("expected keyring sign-in to mark SignedIn=true & phase=succeeded without acp_token.json, got account=%+v authState=%+v", stAfter.Account, stAfter.AuthState)
	}
	if stAfter.Account.AccountLabel != "Google AI Ultra" {
		t.Fatalf("expected AccountLabel='Google AI Ultra', got %q", stAfter.Account.AccountLabel)
	}
	if len(stAfter.Models) == 0 {
		t.Fatalf("expected discovered models after login, got %+v", stAfter.Models)
	}
	if _, statErr := os.Stat(filepath.Join(svc.antigravityACPDataDir(), "acp_token.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected test to simulate keyring auth without acp_token.json, statErr=%v", statErr)
	}
	_ = svc.Close()

	// Fresh Service instance (NO ConnFactory, mimicking real production kongd!) must still report SignedIn=true + AccountLabel + models!
	svcReloaded, err := New(Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New reloaded: %v", err)
	}
	stReloaded := svcReloaded.AntigravityStatus(ctx)
	if !stReloaded.Account.SignedIn || stReloaded.Account.AccountLabel != "Google AI Ultra" || len(stReloaded.Models) == 0 {
		t.Fatalf("expected persisted keyring sign-in to survive production Service restart, got account=%+v models=%d", stReloaded.Account, len(stReloaded.Models))
	}

	// Switching auth method must clear persisted SignedIn and AccountLabel.
	svcReloaded.agy.rt.connFactory = peer.factory()
	stSwitched, err := svcReloaded.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:      agentproto.AntigravityAuthOAuthBusiness,
		GCPProject:  "corp-proj",
		GCPLocation: "us-central1",
	})
	if err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}
	if stSwitched.Account.SignedIn || stSwitched.Account.AccountLabel != "" {
		t.Fatalf("expected auth method switch to clear SignedIn & AccountLabel, got %+v", stSwitched.Account)
	}

	// Sign in again, then LogoutAntigravity must clear persisted SignedIn across restart.
	if _, err := svcReloaded.StartAntigravityLogin(ctx); err != nil {
		t.Fatalf("re-login: %v", err)
	}
	stLoggedOut, err := svcReloaded.LogoutAntigravity(ctx)
	if err != nil {
		t.Fatalf("LogoutAntigravity: %v", err)
	}
	if stLoggedOut.Account.SignedIn {
		t.Fatalf("expected SignedIn=false after LogoutAntigravity, got %+v", stLoggedOut.Account)
	}
	_ = svcReloaded.Close()

	svcAfterLogout, err := New(Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New after logout: %v", err)
	}
	defer func() { _ = svcAfterLogout.Close() }()
	if st := svcAfterLogout.AntigravityStatus(ctx); st.Account.SignedIn {
		t.Fatalf("expected logout to persist across restart, got %+v", st.Account)
	}
}

func TestResolveAntigravitySessionMCPServersInjectsCtrlMCP(t *testing.T) {
	svc, err := New(Options{
		StateDir:     t.TempDir(),
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	sess := agentproto.Session{ID: "sess-agy-orc"}
	proj := agentproto.Project{ID: "proj-1", RootPath: t.TempDir()}

	httpClient := &agyACPClient{}
	httpClient.initRes.AgentCapabilities.MCPCapabilities.HTTP = true

	// Without mcpEndpoint: no kong-ctrlmcp entry injected.
	plain := svc.resolveAntigravitySessionMCPServers(context.Background(), httpClient, sess, proj, "", "")
	for _, srv := range plain {
		if name, _ := srv["name"].(string); name == "kong-ctrlmcp" {
			t.Fatalf("expected no kong-ctrlmcp when mcpEndpoint is empty, got %+v", plain)
		}
	}

	// With mcpCapabilities.http=true: injects kong-ctrlmcp HTTP MCP server with Authorization: Bearer <token>.
	withCtrl := svc.resolveAntigravitySessionMCPServers(context.Background(), httpClient, sess, proj, "http://127.0.0.1:45678/mcp", "secret-tok")
	foundHTTP := false
	for _, srv := range withCtrl {
		if name, _ := srv["name"].(string); name == "kong-ctrlmcp" {
			foundHTTP = true
			if typ, _ := srv["type"].(string); typ != "http" {
				t.Fatalf("expected kong-ctrlmcp type=http, got %+v", srv)
			}
			if u, _ := srv["url"].(string); u != "http://127.0.0.1:45678/mcp" {
				t.Fatalf("expected kong-ctrlmcp url, got %+v", srv)
			}
			headers, _ := srv["headers"].([]map[string]string)
			gotAuth := ""
			for _, h := range headers {
				if strings.EqualFold(h["name"], "Authorization") {
					gotAuth = h["value"]
				}
			}
			if gotAuth != "Bearer secret-tok" {
				t.Fatalf("expected Authorization Bearer header, got %+v", srv)
			}
		}
	}
	if !foundHTTP {
		t.Fatalf("expected kong-ctrlmcp HTTP server in Antigravity MCP servers, got %+v", withCtrl)
	}

	// With mcpCapabilities.http=false: falls back to stdio kong __internal mcp-bridge.
	stdioClient := &agyACPClient{}
	withStdio := svc.resolveAntigravitySessionMCPServers(context.Background(), stdioClient, sess, proj, "http://127.0.0.1:45678/mcp", "secret-tok")
	foundStdio := false
	for _, srv := range withStdio {
		if name, _ := srv["name"].(string); name == "kong-ctrlmcp" {
			foundStdio = true
			if cmd, _ := srv["command"].(string); cmd == "" {
				t.Fatalf("expected stdio kong-ctrlmcp command, got %+v", srv)
			}
		}
	}
	if !foundStdio {
		t.Fatalf("expected kong-ctrlmcp stdio fallback when HTTP MCP is unsupported, got %+v", withStdio)
	}
}

func TestAntigravityAppendPromptUsesSimulatedUserInstructionsNotACPSystemPrompt(t *testing.T) {
	sess := agentproto.Session{ID: "sess-agy-ap"}

	// 1. Even when agy advertises _meta.antigravity.systemPrompt.append, non-Creation sessions
	//    must NOT inject ExecutionProfile.AppendPrompt into real ACP _meta.antigravity.systemPrompt.append
	//    (matching T3 Code t3AcpPromptWithInstructions).
	initAdv := agyInitResult{}
	initAdv.AgentCapabilities.Meta = map[string]any{
		"antigravity": map[string]any{
			"systemPrompt": map[string]any{"append": true},
		},
	}
	meta := buildAntigravitySessionMeta(initAdv, "1.5.12", sess, t.TempDir(), t.TempDir())
	if agyMeta, ok := meta["antigravity"].(map[string]any); ok {
		if _, hasSP := agyMeta["systemPrompt"]; hasSP {
			t.Fatalf("expected no _meta.antigravity.systemPrompt for regular session, got %+v", meta)
		}
	}

	// 2. ExecutionProfile.AppendPrompt is delivered via simulated user wrapper (<kong_instructions> + <user_request>),
	//    deduplicated when unchanged, re-delivered when slot AppendPrompt changes or after compaction.
	st1 := agyPromptInstructionState{
		sandboxMode:  agentproto.RuntimeModeFullAccess,
		appendPrompt: "Always reply in concise Chinese.",
	}
	wrapped, didWrap := wrapAntigravityPromptWithInstructions("Hello", st1, nil, false, "")
	if !didWrap || !strings.Contains(wrapped, "Always reply in concise Chinese.") || !strings.Contains(wrapped, "<kong_instructions>") || !strings.Contains(wrapped, "<user_request>\nHello\n</user_request>") {
		t.Fatalf("expected AppendPrompt wrapped in <kong_instructions> + <user_request>, got wrapped=%v text=%q", didWrap, wrapped)
	}
	// Same state deduplicates on next turn.
	if _, didWrap2 := wrapAntigravityPromptWithInstructions("Next", st1, &st1, false, ""); didWrap2 {
		t.Fatal("expected identical appendPrompt state to deduplicate on next turn")
	}
	// Compaction re-delivers cleanly.
	if wrappedCmp, didWrapCmp := wrapAntigravityPromptWithInstructions("After compact", st1, &st1, true, ""); !didWrapCmp || !strings.Contains(wrappedCmp, "Always reply in concise Chinese.") {
		t.Fatalf("expected AppendPrompt re-delivered after compaction, got didWrap=%v text=%q", didWrapCmp, wrappedCmp)
	}
	// Changing AppendPrompt (e.g. switching planner -> executor slot) re-delivers cleanly without touching ACP systemPrompt.
	st2 := agyPromptInstructionState{
		sandboxMode:  agentproto.RuntimeModeFullAccess,
		appendPrompt: "Executor mode: run targeted tests.",
	}
	wrapped2, didWrap3 := wrapAntigravityPromptWithInstructions("Run", st2, &st1, false, "")
	if !didWrap3 || !strings.Contains(wrapped2, "Executor mode: run targeted tests.") {
		t.Fatalf("expected changed appendPrompt to re-deliver, got didWrap=%v text=%q", didWrap3, wrapped2)
	}

	// 3. Per-turn scheduler instructions (<orchestrator_role>, <plan>) go inside <kong_instructions>
	//    while <user_request> contains ONLY the clean user prompt (matching T3 Code layout).
	wrappedSched, baseDelivered := wrapAntigravityPromptWithInstructions(
		"Fix bug",
		st2,
		&st2, // unchanged base state
		false,
		"",
		`<orchestrator_role phase="plan">Planner rules</orchestrator_role>`,
	)
	if baseDelivered {
		t.Fatal("expected baseDelivered=false when only per-turn scheduler instructions were added")
	}
	wantSched := "<kong_instructions>\n<orchestrator_role phase=\"plan\">Planner rules</orchestrator_role>\n</kong_instructions>\n\n<user_request>\nFix bug\n</user_request>"
	if wrappedSched != wantSched {
		t.Fatalf("unexpected scheduler wrapper layout:\ngot:\n%s\nwant:\n%s", wrappedSched, wantSched)
	}
	// Native slash commands remain unwrapped even when per-turn scheduler instructions exist.
	if slashOut, _ := wrapAntigravityPromptWithInstructions("/compact", st2, nil, false, "", `<orchestrator_role phase="plan">x</orchestrator_role>`); slashOut != "/compact" {
		t.Fatalf("expected native slash command unwrapped, got %q", slashOut)
	}

	// 4. StripHandoffContext strips <kong_instructions> and unwraps <user_request> cleanly on replay.
	if stripped := agentproto.StripHandoffContext(wrappedSched); stripped != "Fix bug" {
		t.Fatalf("expected StripHandoffContext to unwrap <kong_instructions>+<user_request> to %q, got %q", "Fix bug", stripped)
	}
}

type agyMockSettledModule struct {
	mu           sync.Mutex
	steps        []StepEvent
	settled      []TurnOutcome
	nextAction   SettledAction
	consumedOnce bool
}

func (m *agyMockSettledModule) ID() string { return "orchestrator" }
func (m *agyMockSettledModule) Order() int { return OrderOrchestrator }
func (m *agyMockSettledModule) BeforeTurnStart(_ context.Context, _ *agentproto.Session, plan *TurnPlan) error {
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
func (m *agyMockSettledModule) OnApprovalRequest(_ context.Context, _ *agentproto.Session, _ ApprovalRequest) (ApprovalDecision, error) {
	return ApprovalDecision{Action: ApprovalPassThrough}, nil
}
func (m *agyMockSettledModule) OnStepObserved(_ context.Context, _ *agentproto.Session, step StepEvent) error {
	m.mu.Lock()
	m.steps = append(m.steps, step)
	m.mu.Unlock()
	return nil
}
func (m *agyMockSettledModule) OnTurnSettled(_ context.Context, _ *agentproto.Session, outcome TurnOutcome) (SettledAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settled = append(m.settled, outcome)
	if !m.consumedOnce && m.nextAction.Kind != SettledLetRest {
		m.consumedOnce = true
		return m.nextAction, nil
	}
	return SettledAction{Kind: SettledLetRest}, nil
}

// TestAntigravityTurnObservesStepsSettlesSchedulerAndPreservesUserSelection verifies that
// dedicated Antigravity ACP turns:
//  1. Do NOT overwrite persisted UserSelection when ProfileOverride is active.
//  2. Emit StepEvents via observeStep for completed tool calls and compactions.
//  3. Invoke scheduleTurnSettled on finishAntigravityTurn so Orchestrator phase handoffs fire.
func TestAntigravityTurnObservesStepsSettlesSchedulerAndPreservesUserSelection(t *testing.T) {
	peer := newMockACPPeer(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")

	svc, err := New(Options{
		StateDir:               t.TempDir(),
		Version:                "test",
		PurePATHOnly:           false,
		KongCLIHomeDir:         homeDir,
		AntigravityConnFactory: peer.factory(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if RegisterTestAntigravityDriver != nil {
		RegisterTestAntigravityDriver(svc)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()

	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyOrchKey",
	}); err != nil {
		t.Fatal(err)
	}

	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("AgyOrch", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	// Session's persisted UserSelection is Codex (gpt-5.4); scheduler overrides turn to Antigravity.
	sess, _, err := svc.CreateSession(proj.ID, "AgyOrchSess", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Orchestrator = &agentproto.OrchestratorState{
			Enabled: true,
			Phase:   "plan",
		}
	}); err != nil {
		t.Fatal(err)
	}

	execOverride := agentproto.ExecutionProfile{
		ID:                 agentproto.ProfileSlotExecutor,
		Driver:             agentproto.DriverACP,
		ProviderInstanceID: "acp:antigravity",
		Model:              "gemini-4-carbon",
		Effort:             "high",
	}
	mod := &agyMockSettledModule{
		nextAction: SettledAction{
			Kind:            SettledContinueTurn,
			Tier:            TierIntraTurnPhase,
			NextPrompt:      "Execute plan now",
			ProfileOverride: &execOverride,
		},
	}
	hc := NewHookChain(svc.ProfileRegistry())
	hc.Register(mod)
	svc.SetHookChain(hc)

	var (
		mu          sync.Mutex
		promptCount int
	)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		mu.Lock()
		promptCount++
		n := promptCount
		mu.Unlock()
		if n == 2 {
			// Emit a completed command tool call + completed compaction on the executor turn.
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "tc-cmd-1",
				"kind":          "execute",
				"title":         "go test ./...",
				"status":        "completed",
				"rawInput":      map[string]any{"CommandLine": "go test ./..."},
				"rawOutput":     map[string]any{"exitCode": 0, "output": "ok"},
			})
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "compaction_update",
				"compactionId":  "cmp-agy-1",
				"status":        "completed",
			})
		}
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": fmt.Sprintf("Done turn %d", n)},
		})
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurn(ctx, sess.ID, "Plan and run", "", ""); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mod.mu.Lock()
		settledN := len(mod.settled)
		mod.mu.Unlock()
		if settledN >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mod.mu.Lock()
	gotSettled := append([]TurnOutcome(nil), mod.settled...)
	gotSteps := append([]StepEvent(nil), mod.steps...)
	mod.mu.Unlock()

	if len(gotSettled) != 2 {
		t.Fatalf("expected 2 OnTurnSettled callbacks (plan + auto-continued execute), got %d (%+v)", len(gotSettled), gotSettled)
	}
	hasCmdStep := false
	hasCmpStep := false
	for _, st := range gotSteps {
		if st.Kind == StepKindCommand && st.Command == "go test ./..." {
			hasCmdStep = true
		}
		if st.Kind == StepKindCompaction {
			hasCmpStep = true
		}
	}
	if !hasCmdStep || !hasCmpStep {
		t.Fatalf("expected both StepKindCommand and StepKindCompaction observed on Antigravity turn, got %+v", gotSteps)
	}

	// Verify persisted UserSelection was NOT overwritten by scheduled Antigravity ProfileOverride.
	cur, _, ok := svc.FindSession(sess.ID)
	if !ok {
		t.Fatal("session disappeared")
	}
	if cur.UserSelection.Driver != agentproto.DriverCodex || cur.UserSelection.Model != "gpt-5.4" {
		t.Fatalf("expected persisted UserSelection untouched (codex/gpt-5.4), got %+v", cur.UserSelection)
	}
}

func TestAntigravityClientInfoForRuntime(t *testing.T) {
	for _, tc := range []struct {
		runtimeVer string
		wantName   string
	}{
		{"", "zed"},
		{"unknown", "zed"},
		{"1.4.5", "zed"},
		{"1.5.0", "zed"},
		{"1.5.1", "kong"},
		{"1.5.11-mock", "kong"},
		{"2.0.0", "kong"},
	} {
		got := antigravityClientInfoForRuntime(tc.runtimeVer, "0.2.13")
		if got["name"] != tc.wantName {
			t.Fatalf("antigravityClientInfoForRuntime(%q) = %+v, want name %q", tc.runtimeVer, got, tc.wantName)
		}
		if tc.wantName == "zed" && got["version"] != "0.0.0" {
			t.Fatalf("expected zed version 0.0.0 for %q, got %+v", tc.runtimeVer, got)
		}
		if tc.wantName == "kong" && got["version"] != "0.2.13" {
			t.Fatalf("expected kong version 0.2.13 for %q, got %+v", tc.runtimeVer, got)
		}
	}
}

func TestBuildAntigravityPromptBlocks_MediaParity(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "ok.png")
	gifPath := filepath.Join(dir, "anim.gif")
	svgPath := filepath.Join(dir, "icon.svg")
	mp4Path := filepath.Join(dir, "clip.mp4")
	for _, p := range []string{pngPath, gifPath, svgPath, mp4Path} {
		if err := os.WriteFile(p, []byte("dummy-bytes"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	var caps145 agyInitResult
	caps145.AgentInfo.Version = "1.4.5"
	caps145.AgentCapabilities.PromptCapabilities.Image = true
	caps145.AgentCapabilities.PromptCapabilities.Audio = true
	caps145.AgentCapabilities.PromptCapabilities.EmbeddedContext = true

	// 1. Supported image/png becomes native image block; gif & svg fall back to text path.
	blocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "inspect media",
		media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: pngPath},
			{Kind: agentproto.MediaKindLocalImage, Path: gifPath},
			{Kind: agentproto.MediaKindLocalImage, Path: svgPath},
		},
		caps: caps145, runtimeVer: "1.4.5", modelID: "gemini-3.8-flash", modelDisplayName: "Gemini 3.8 Flash",
	})
	if err != nil {
		t.Fatalf("buildAntigravityPromptBlocks images: %v", err)
	}
	if len(blocks) != 2 || blocks[0]["type"] != "text" || blocks[1]["type"] != "image" || blocks[1]["mimeType"] != "image/png" {
		t.Fatalf("expected 1 text + 1 png image block, got %+v", blocks)
	}
	text0, _ := blocks[0]["text"].(string)
	if !strings.Contains(text0, gifPath) || !strings.Contains(text0, svgPath) {
		t.Fatalf("expected gif and svg paths to fall back into text block, got %q", text0)
	}

	// 2. MP4 video becomes resource_link ONLY on 1.4.5 + Gemini model (non-Windows).
	if runtime.GOOS != "windows" {
		vBlocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
			prompt: "watch clip", media: []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: mp4Path}},
			caps: caps145, runtimeVer: "1.4.5", modelID: "agy-opaque", modelDisplayName: "Gemini Pro",
		})
		if err != nil {
			t.Fatalf("buildAntigravityPromptBlocks video 1.4.5 gemini: %v", err)
		}
		if len(vBlocks) != 2 || vBlocks[1]["type"] != "resource_link" || vBlocks[1]["mimeType"] != "video/mp4" {
			t.Fatalf("expected resource_link video/mp4 on 1.4.5 + Gemini display name, got %+v", vBlocks)
		}
	}

	// 3. Non-Gemini model or non-1.4.5 runtime falls back to text path for MP4.
	vClaude, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "watch clip", media: []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: mp4Path}},
		caps: caps145, runtimeVer: "1.4.5", modelID: "claude-opus-5-5", modelDisplayName: "Claude Opus 5.5",
	})
	if err != nil {
		t.Fatalf("buildAntigravityPromptBlocks video claude: %v", err)
	}
	if len(vClaude) != 1 || vClaude[0]["type"] != "text" || !strings.Contains(vClaude[0]["text"].(string), mp4Path) {
		t.Fatalf("expected MP4 on Claude to fall back to text path, got %+v", vClaude)
	}
	caps151 := caps145
	caps151.AgentInfo.Version = "1.5.1"
	v151, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "watch clip", media: []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: mp4Path}},
		caps: caps151, runtimeVer: "1.5.1", modelID: "gemini-3.8-flash", modelDisplayName: "Gemini 3.8 Flash",
	})
	if err != nil {
		t.Fatalf("buildAntigravityPromptBlocks video 1.5.1: %v", err)
	}
	if len(v151) != 1 || v151[0]["type"] != "text" {
		t.Fatalf("expected MP4 on 1.5.1 to fall back to text path, got %+v", v151)
	}

	// 4. legacyAntigravityFamily resolves 1.3 suffixed IDs to the longest matching 1.4 family.
	opts := []agyConfigOption{{
		ID:   "model",
		Type: "select",
		Options: json.RawMessage(`[
			{"value":"gemini-3.8","name":"Gemini 3.8"},
			{"value":"gemini-3.8-flash","name":"Gemini 3.8 Flash"}
		]`),
	}}
	if got := legacyAntigravityFamily(opts, "gemini-3.8-flash-high"); got != "gemini-3.8-flash" {
		t.Fatalf("legacyAntigravityFamily = %q, want %q", got, "gemini-3.8-flash")
	}
	if got := legacyAntigravityFamily(opts, "claude-opus-5-5"); got != "" {
		t.Fatalf("legacyAntigravityFamily unrelated = %q, want empty", got)
	}
}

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

func TestAntigravityImmediateClientViewFileCompletion(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		evMu         sync.Mutex
		completedEvs []agentproto.SessionEvent
	)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "item_completed" && ev.ItemID == "sub-open-read-1" {
			evMu.Lock()
			completedEvs = append(completedEvs, ev)
			evMu.Unlock()
		}
	})
	writeMockAntigravityToken(t, stateDir)
	ctx := context.Background()

	repoDir := t.TempDir()
	targetFile := filepath.Join(repoDir, "notes.txt")
	if err := os.WriteFile(targetFile, []byte("line1\nline2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("ReadImmediateRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Immediate Client Read",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	immediateCompletedObserved := atomic.Bool{}
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		// 1. Send open `client_view_file` tool_call FIRST.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "sub-open-read-1",
			"title":         "Running client_view_file",
			"kind":          "read",
			"status":        "in_progress",
			"rawInput":      map[string]any{"Path": targetFile},
		})
		time.Sleep(40 * time.Millisecond)

		// 2. Serve fs/read_text_file SECOND -> Kong must emit item_completed immediately.
		if _, rpcErr, cErr := conn.callClientEnvelope("fs/read_text_file", map[string]any{
			"sessionId": sessionID,
			"path":      targetFile,
		}); cErr != nil || rpcErr != nil {
			return "", fmt.Errorf("fs/read_text_file failed: err=%v rpcErr=%v", cErr, rpcErr)
		}

		// Verify completion arrived BEFORE the turn finishes (and even if agy later sends stale failed).
		waitUntil := time.Now().Add(time.Second)
		for time.Now().Before(waitUntil) {
			evMu.Lock()
			n := len(completedEvs)
			evMu.Unlock()
			if n > 0 {
				immediateCompletedObserved.Store(true)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// 3. Late stale `failed` update must NOT revert the already-repaired completed status.
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "sub-open-read-1",
			"title":         "Running client_view_file",
			"kind":          "read",
			"status":        "failed",
			"rawInput":      map[string]any{"Path": targetFile},
		})
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Read done."},
		})
		return "end_turn", nil
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Read notes", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !immediateCompletedObserved.Load() {
		t.Fatal("expected item_completed for sub-open-read-1 to fire immediately upon fs/read_text_file")
	}
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hyd.Turns) != 1 {
		t.Fatalf("HydrateSession: (%+v, %v)", hyd, err)
	}
	var gotStatus string
	for _, it := range hyd.Turns[0].Items {
		if it.ID == "sub-open-read-1" {
			gotStatus = it.Status
		}
	}
	if gotStatus != "completed" {
		t.Fatalf("expected hydrated sub-open-read-1 status == completed, got %q", gotStatus)
	}
}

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
		nextAction: SettledAction{Kind: SettledLetRest},
	}
	hc := NewHookChain(svc.ProfileRegistry())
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
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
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
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		return &usagesvc.AntigravityTurnErrorOutcome{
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
		nextAction: SettledAction{Kind: SettledLetRest},
	}
	hc := NewHookChain(svc.ProfileRegistry())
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
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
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
	restarted, err := New(Options{
		StateDir:               stateDir,
		Version:                "test",
		PurePATHOnly:           true,
		AntigravityConnFactory: peer.factory(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.SessionID == session.ID && ev.Type == "turn_completed" {
				completed <- ev
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if RegisterTestAntigravityDriver != nil {
		RegisterTestAntigravityDriver(restarted)
	}
	defer restarted.Close()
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
	history := restarted.loadLocalHistory(LocalHistoryNamespaceAntigravity, session.ID)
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
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		if inspectCalls.Add(1) == 1 {
			return &usagesvc.AntigravityTurnErrorOutcome{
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
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		return &usagesvc.AntigravityTurnErrorOutcome{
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
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		return &usagesvc.AntigravityTurnErrorOutcome{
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

	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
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
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		if ootInspectCalls.Add(1) == 1 {
			return &usagesvc.AntigravityTurnErrorOutcome{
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
	if histMid := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID); len(histMid.Turns) != 0 {
		t.Fatalf("expected 0 persisted turns while Turn 1 still running, got %d", len(histMid.Turns))
	}

	// Finish Turn 1 and confirm exactly 1 clean turn persisted on disk.
	close(releasePrompt)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	if got := cleanAntigravityUserPreview(rawTranscriptEnvelope); got != wantPrompt {
		t.Fatalf("cleanAntigravityUserPreview = %q, want %q", got, wantPrompt)
	}
	if got := summarizeSideChatItem(agentproto.TurnItem{Kind: "user", Text: rawTranscriptEnvelope}); got != "- User: "+wantPrompt {
		t.Fatalf("summarizeSideChatItem = %q, want %q", got, "- User: "+wantPrompt)
	}
	imageOnlyEnvelope := "<USER_REQUEST>\n<kong_instructions>\n## Kong interaction mode: Default\n</kong_instructions>\n\n<user_request>\n</user_request><runtime_info>info</runtime_info>\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe user has uploaded 1 image(s):\n- /tmp/a.png\n</ADDITIONAL_METADATA>"
	if got := agentproto.UnwrapAntigravityTranscriptUserText(imageOnlyEnvelope); got != "" {
		t.Fatalf("expected empty string for image-only wrapped envelope, got %q", got)
	}

	// 3. Verify ForkSession and RollbackSession operate cleanly on unified persisted history.
	stored := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	if len(stored.Turns) != 1 {
		t.Fatalf("expected 1 persisted turn on disk, got %d", len(stored.Turns))
	}
	realTurn := stored.Turns[0]
	forkedSess, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: sess.ID, Title: "Forked Clean"})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forkHist := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, forkedSess.ID); len(forkHist.Turns) != 1 || forkHist.Turns[0].TurnID != realTurn.TurnID {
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
	if cur, _, ok := svc.store.FindSession(sess.ID); !ok || cur.TurnStartedAt == nil || *cur.TurnStartedAt <= 0 {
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
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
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
		h := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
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
	hAfterBG := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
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
	if got := svc.currentTurnCycleStartedAt(sess.ID); got != 0 {
		t.Fatalf("expected cycleStartedAtBySess cleared after out-of-turn wakeup settled, got %d", got)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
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
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
		cur, _, _ := svc.store.FindSession(sess.ID)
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
		cur, _, _ := svc.store.FindSession(sess.ID)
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
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	svc.agy.rt.mu.Lock()
	origClient := svc.agy.rt.client
	svc.agy.rt.mu.Unlock()
	if origClient == nil {
		t.Fatal("expected live agyClient")
	}
	sameClient, err := svc.ensureAntigravityClient(ctx, repoB)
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
		svc.agy.rt.mu.Lock()
		stillDetached := len(svc.agy.rt.detachedTools[threadID])
		svc.agy.rt.mu.Unlock()
		if stillDetached == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 during post-completion wakeup grace window, got %d", got)
	}
	checkBackgroundRestartFromDisk(t, svc, sess.ID, "interrupted", true)
	sameClient2, err := svc.ensureAntigravityClient(ctx, repoB)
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
	if got := svc.currentTurnCycleStartedAt(sess.ID); got != 0 {
		t.Fatalf("expected cycleStartedAtBySess cleared after silent wakeup grace elapsed, got %d", got)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	prevWarn := agyDetachedCommandStallWarnAfter
	prevStallTimeout := agyDetachedCommandStallTimeout
	prevMaxDur := agyDetachedCommandMaxDuration
	prevLogsFn := inspectAntigravityBackgroundTaskLogsFn
	prevBusyFn := inspectAntigravityConversationBusyFn
	defer func() {
		agyDetachedLogTailInterval = prevInterval
		agyDetachedLogTailBackoffInterval = prevBackoff
		agyDetachedCommandStallWarnAfter = prevWarn
		agyDetachedCommandStallTimeout = prevStallTimeout
		agyDetachedCommandMaxDuration = prevMaxDur
		inspectAntigravityBackgroundTaskLogsFn = prevLogsFn
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) { return false, false }

	t.Run("stall warning, output recovery, and stall timeout auto-cancel", func(t *testing.T) {
		agyDetachedLogTailInterval = 15 * time.Millisecond
		agyDetachedLogTailBackoffInterval = 40 * time.Millisecond
		agyDetachedCommandStallWarnAfter = 55 * time.Millisecond
		agyDetachedCommandStallTimeout = 220 * time.Millisecond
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
		if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
		agyDetachedCommandStallWarnAfter = 5 * time.Second
		agyDetachedCommandStallTimeout = 5 * time.Second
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
		if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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

func TestAntigravityParityFixesWatchdogModeAndSubagentCorrelation(t *testing.T) {
	// 1. Subagent correlation matches by ToolCallID and expands 1 placeholder into N children.
	svcMem, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
	projMem, _, err := svcMem.AddProject("SubagentMatchRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessMem, _, err := svcMem.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: projMem.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	itemA := agentproto.TurnItem{
		ID:        "call_sub_A",
		Kind:      "subagent",
		Status:    "completed",
		Subagents: []agentproto.SubagentStateMeta{{Role: "Researcher"}},
	}
	itemB := agentproto.TurnItem{
		ID:        "call_sub_B",
		Kind:      "subagent",
		Status:    "completed",
		Subagents: []agentproto.SubagentStateMeta{{Role: "Auditor"}},
	}
	launches := []usagesvc.AntigravitySubagentLaunch{
		{ToolCallID: "call_sub_A", ConversationID: "conv-a-1", Role: "Researcher", Prompt: "A1"},
		{ToolCallID: "call_sub_A", ConversationID: "conv-a-2", Role: "Researcher", Prompt: "A2"},
		{ToolCallID: "call_sub_B", ConversationID: "conv-b-1", Role: "Auditor", Prompt: "B1"},
	}
	used := make(map[string]bool)
	svcMem.enrichAntigravitySubagentItem(antigravitySubagentEnrichInput{
		sessionID: sessMem.ID, threadID: "thread-parent", turnID: "turn-1",
		turnStartedAtMs: time.Now().UnixMilli(), terminalStatus: "completed",
		item: &itemA, launches: launches, used: used,
	})
	svcMem.enrichAntigravitySubagentItem(antigravitySubagentEnrichInput{
		sessionID: sessMem.ID, threadID: "thread-parent", turnID: "turn-1",
		turnStartedAtMs: time.Now().UnixMilli(), terminalStatus: "completed",
		item: &itemB, launches: launches, used: used,
	})
	if len(itemA.Subagents) != 2 || itemA.Subagents[0].ThreadID != "conv-a-1" || itemA.Subagents[1].ThreadID != "conv-a-2" {
		t.Fatalf("expected itemA to expand and match conv-a-1 + conv-a-2, got %+v", itemA.Subagents)
	}
	if len(itemB.Subagents) != 1 || itemB.Subagents[0].ThreadID != "conv-b-1" {
		t.Fatalf("expected itemB to match conv-b-1 without cursor drift, got %+v", itemB.Subagents)
	}

	// 2. Native mode sync: full-access -> yolo, read-only -> default via resolveAntigravityTargetMode.
	avail := []string{"default", "auto_edit", "yolo"}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeFullAccess, avail); got != "yolo" {
		t.Fatalf("full-access mode = %q, want yolo", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeWorkspaceWrite, avail); got != "auto_edit" {
		t.Fatalf("workspace-write mode = %q, want auto_edit", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeReadOnly, avail); got != "default" {
		t.Fatalf("read-only mode = %q, want default", got)
	}

	// 3. Thread ID safety accepts dots while rejecting path separators and "..".
	if !isSafeAntigravityThreadID("thread.v2-123") {
		t.Fatal("expected single dot in thread ID to be allowed")
	}
	if isSafeAntigravityThreadID("../escape") || isSafeAntigravityThreadID("a/b") {
		t.Fatal("expected path traversal thread IDs to be rejected")
	}

	// 4. Inactivity watchdog pauses while a foreground tool is open, and recycles agyClient on true timeout.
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyWatchdogToolPauseTest",
	}); err != nil {
		t.Fatal(err)
	}

	turnNum := 0
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		turnNum++
		if turnNum == 1 {
			// Open a foreground tool and stay silent for 220ms (> 120ms timeout): must NOT time out!
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_long_fg",
				"title":         "sleep long",
				"kind":          "execute",
				"status":        "in_progress",
			})
			time.Sleep(220 * time.Millisecond)
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_long_fg",
				"status":        "completed",
				"kind":          "execute",
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Long tool completed."},
			})
			return "end_turn", nil
		}
		// Turn 2: genuinely wedged with no open tools -> must time out AND recycle agyClient.
		time.Sleep(500 * time.Millisecond)
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("WatchdogToolRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.store.FindSession(sess.ID)
			if cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q (err=%q)", want, cur.Status, cur.LastError)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "long tool", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur1 := waitStatus("idle")
	if cur1.LastError != "" {
		t.Fatalf("expected foreground tool to pause inactivity watchdog, got error %q", cur1.LastError)
	}

	// Turn 2: wedged with no tools -> times out and recycles s.agy.rt.client to nil.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "wedged turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	cur2 := waitStatus("error")
	if !strings.Contains(cur2.LastError, "timed out") {
		t.Fatalf("expected inactivity timeout error, got %q", cur2.LastError)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		svc.agy.rt.mu.Lock()
		c := svc.agy.rt.client
		svc.agy.rt.mu.Unlock()
		if c == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	svc.agy.rt.mu.Lock()
	afterClient := svc.agy.rt.client
	svc.agy.rt.mu.Unlock()
	if afterClient != nil {
		t.Fatal("expected wedged agyClient to be recycled after inactivity timeout")
	}
}

func TestAntigravityInactivityTimeoutRecyclesClientBeforeGoalContinuation(t *testing.T) {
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyWatchdogGoalContinueTest",
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var conns []*mockACPPeerConn
	var prompts []string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
		mu.Lock()
		conns = append(conns, c)
		turnIdx := len(conns)
		var turnText strings.Builder
		for _, b := range blocks {
			if txt, ok := b["text"].(string); ok && txt != "" {
				turnText.WriteString(txt)
			}
		}
		prompts = append(prompts, turnText.String())
		mu.Unlock()
		if turnIdx == 1 {
			// Wedge turn 1 so the inactivity watchdog cancels it.
			time.Sleep(500 * time.Millisecond)
			return "end_turn", nil
		}
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Resumed and completed."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	goalMod := &stubSchedulerModule{
		id:    "goal",
		order: OrderGoal,
		settledFn: func(_ context.Context, _ *agentproto.Session, outcome TurnOutcome) (SettledAction, error) {
			if outcome.Status == "failed" && outcome.IsTransientFault {
				return SettledAction{
					Kind:          SettledContinueTurn,
					Tier:          TierStopGuard,
					GuardPriority: GuardPriorityGoal,
					GuardKey:      "goal",
					StateSeq:      1,
					NextPrompt:    "Resume after timeout",
				}, nil
			}
			return SettledAction{Kind: SettledLetRest}, nil
		},
	}
	hc := NewHookChain(svc.ProfileRegistry())
	hc.Register(goalMod)
	svc.SetHookChain(hc)

	proj, _, err := svc.AddProject("WatchdogGoalRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "Finish archive"}
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start archive", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(conns)
		mu.Unlock()
		cur, _, _ := svc.store.FindSession(sess.ID)
		if n >= 2 && cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cur, _, _ := svc.store.FindSession(sess.ID)
	mu.Lock()
	gotConns := append([]*mockACPPeerConn(nil), conns...)
	gotPrompts := append([]string(nil), prompts...)
	mu.Unlock()
	if cur.Status != "idle" || cur.LastError != "" {
		t.Fatalf("expected goal continuation to complete cleanly on fresh client, got status=%q err=%q turns=%d", cur.Status, cur.LastError, len(gotConns))
	}
	if len(gotConns) < 2 {
		t.Fatalf("expected 2 turns (timed-out + auto-continued), got %d", len(gotConns))
	}
	if gotConns[0] == gotConns[1] {
		t.Fatal("expected wedged ACP client to be recycled BEFORE continuation turn started")
	}
	if len(gotPrompts) < 2 || !strings.Contains(gotPrompts[1], "Resume after timeout") {
		t.Fatalf("expected continuation prompt on turn 2, got %#v", gotPrompts)
	}
	if cur.Schedulers.Goal == nil || cur.Schedulers.Goal.Status != "active" {
		t.Fatalf("expected goal to remain active, got %+v", cur.Schedulers.Goal)
	}
}

func TestAntigravityQueuedTurnWaitsForBackgroundTaskAndDBBusyWakeup(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupDBRecheck := agyOutOfTurnWakeupDBRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 200 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 120 * time.Millisecond
	agyOutOfTurnWakeupDBRecheckInterval = 40 * time.Millisecond
	var dbBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return dbBusy.Load(), true
	}
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupDBRecheckInterval = prevWakeupDBRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyQueueBgTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	var promptsMu sync.Mutex
	var receivedPrompts []string
	turn1Gate := make(chan struct{})
	turn1Entered := make(chan struct{}, 1)

	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		var text string
		for _, blk := range prompt {
			if s, ok := blk["text"].(string); ok {
				text += s
			}
		}
		promptsMu.Lock()
		receivedPrompts = append(receivedPrompts, text)
		callIdx := len(receivedPrompts)
		promptsMu.Unlock()

		switch callIdx {
		case 1:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_q_bg_1",
				"title":         "go test ./...",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "go test ./..."},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Running tests in background."},
			})
			select {
			case turn1Entered <- struct{}{}:
			default:
			}
			<-turn1Gate
		case 2:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Handled queued follow-up."},
			})
		case 3:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_q_bg_3",
				"title":         "go build ./...",
				"kind":          "execute",
				"status":        "in_progress",
				"rawInput":      map[string]any{"CommandLine": "go build ./..."},
			})
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Building in background."},
			})
		case 4:
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Handled no-wakeup queued turn."},
			})
		}
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("QueueBgRepo", t.TempDir())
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
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.store.FindSession(sess.ID)
			if cur.Status == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
	}
	promptCount := func() int {
		promptsMu.Lock()
		defer promptsMu.Unlock()
		return len(receivedPrompts)
	}

	// 1. Start Turn 1, queue a follow-up while running, then let Turn 1 return end_turn with detached bg tool still running.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start bg test", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	<-turn1Entered
	enqRes, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "queued follow-up 1"})
	if err != nil || enqRes.Dispatched || len(enqRes.QueuedTurns) != 1 {
		t.Fatalf("expected queued follow-up 1 to queue, got res=%+v err=%v", enqRes, err)
	}
	close(turn1Gate)
	waitStatus("idle")

	// Wait briefly and confirm the queued turn did NOT prematurely drain while call_q_bg_1 is still running.
	time.Sleep(60 * time.Millisecond)
	if got := promptCount(); got != 1 {
		t.Fatalf("queued turn drained prematurely while finite detached background task was running: prompts=%d", got)
	}
	if q := svc.QueuedTurns(sess.ID); len(q) != 1 {
		t.Fatalf("expected 1 queued turn held while background task runs, got %d", len(q))
	}
	if got := svc.activeTurnCountForEngine(agentproto.EngineAntigravity); got != 1 {
		t.Fatalf("expected activeTurnCountForEngine(antigravity) == 1 while background task runs, got %d", got)
	}
	if cur, _, _ := svc.store.FindSession(sess.ID); cur.HasUnread {
		t.Fatal("expected HasUnread == false while finite detached background task is still running")
	}

	// 2. Settle call_q_bg_1 while DB reports busy=true -> ActiveTurnCount, activeTurnCountForEngine,
	//    and cross-project agyClient reuse stay held even PAST agyOutOfTurnWakeupGrace!
	svc.agy.rt.mu.Lock()
	origClient := svc.agy.rt.client
	svc.agy.rt.mu.Unlock()
	dbBusy.Store(true)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_q_bg_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "OK\n", "exitCode": 0},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		svc.agy.rt.mu.Lock()
		detached := len(svc.agy.rt.detachedTools[threadID])
		svc.agy.rt.mu.Unlock()
		if detached == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(agyOutOfTurnWakeupGrace + 60*time.Millisecond)
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 past wakeup grace while conversation DB reports busy=true, got %d", got)
	}
	if got := svc.activeTurnCountForEngine(agentproto.EngineAntigravity); got != 1 {
		t.Fatalf("expected activeTurnCountForEngine(antigravity) == 1 past wakeup grace while DB reports busy=true, got %d", got)
	}
	sameClient, err := svc.ensureAntigravityClient(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("ensureAntigravityClient(otherDir) during DB-busy wakeup: %v", err)
	}
	if sameClient != origClient {
		t.Fatal("expected ensureAntigravityClient not to recycle agyClient past wakeup grace while DB reports busy=true")
	}
	if got := promptCount(); got != 1 {
		t.Fatalf("queued turn drained while conversation DB still reported busy=true: prompts=%d", got)
	}

	// 3. Out-of-turn wakeup arrives and settles cleanly -> queued follow-up 1 now drains!
	dbBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Tests passed."},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if promptCount() >= 2 && len(svc.QueuedTurns(sess.ID)) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := promptCount(); got != 2 {
		t.Fatalf("expected queued follow-up 1 to drain after out-of-turn wakeup finished, got prompts=%d", got)
	}
	waitStatus("idle")

	// 4. Turn 3 starts a detached bg task, user queues AFTER end_turn while bg task is active,
	//    then bg task completes with NO out-of-turn wakeup -> queue watcher drains after wakeup grace.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "start bg build", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 3: %v", err)
	}
	waitStatus("idle")
	enqRes2, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "queued during bg"})
	if err != nil || enqRes2.Dispatched || len(enqRes2.QueuedTurns) != 1 {
		t.Fatalf("expected EnqueueTurn during detached bg task to queue instead of dispatching, got res=%+v err=%v", enqRes2, err)
	}
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_q_bg_3",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "BUILT\n", "exitCode": 0},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if promptCount() >= 4 && len(svc.QueuedTurns(sess.ID)) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := promptCount(); got != 4 {
		t.Fatalf("expected queued turn to drain after wakeup grace with no out-of-turn wakeup, got prompts=%d", got)
	}
	waitStatus("idle")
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

	svc.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, PersistedSessionHistory{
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

func TestAntigravityDetachedToolSettlePromotesBusyWakeupWithoutIdleDrop(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 200 * time.Millisecond
	var dbBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return dbBusy.Load(), true
	}
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	type indexState struct {
		status string
		bg     int
		unread bool
	}
	var statesMu sync.Mutex
	var states []indexState
	var recording atomic.Bool

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityServiceWithIndex(t, peer, nil, func(snap agentproto.IndexSnapshot) {
		if !recording.Load() {
			return
		}
		for _, s := range snap.Sessions {
			statesMu.Lock()
			states = append(states, indexState{
				status: s.Status,
				bg:     s.BackgroundTaskCount,
				unread: s.HasUnread,
			})
			statesMu.Unlock()
		}
	})
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyNoFlickerTest",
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
			"toolCallId":    "call_bg_handoff_1",
			"title":         "go test .",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "go test ."},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Running tests in background."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("NoFlickerRepo", t.TempDir())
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

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	recording.Store(true)
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run tests", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	waitStatus("idle")
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected BackgroundTaskCount=1 after turn 1 completed with detached tool, got %+v", idx.Sessions)
	}

	// Simulate the Antigravity DB already having the wakeup SYSTEM_MESSAGE / active PLANNER_RESPONSE
	// when tool_call_update(completed) arrives, before the first ACP output chunk of the wakeup arrives.
	dbBusy.Store(true)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_bg_handoff_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "PASS\n", "exitCode": 0},
	})

	// Must transition directly to running with BackgroundTaskCount=0 without dropping into idle+bg=0.
	waitStatus("running")
	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 0 {
		t.Fatalf("expected BackgroundTaskCount=0 once promoted to running, got %+v", idx.Sessions)
	}

	statesMu.Lock()
	snapshotStates := append([]indexState(nil), states...)
	statesMu.Unlock()
	for i, st := range snapshotStates {
		if st.status != "running" && st.bg == 0 {
			t.Fatalf("observed transient non-active index state #%d during handoff (status=%q bg=%d), full=%+v", i, st.status, st.bg, snapshotStates)
		}
	}

	// Now let the wakeup emit its response and settle cleanly.
	dbBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "All tests passed."},
	})
	settled := waitStatus("idle")
	if !settled.HasUnread {
		t.Fatal("expected settled out-of-turn wakeup response to mark session unread")
	}

	// Also verify an empty out-of-turn probe (dbBusy flips back to false with zero ACP items) does not set HasUnread.
	statesMu.Lock()
	states = nil
	statesMu.Unlock()
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.HasUnread = false
	}); err != nil {
		t.Fatalf("reset HasUnread: %v", err)
	}
	dbBusy.Store(true)
	if opened := svc.ensureAntigravityOutOfTurnState(threadID); opened == nil {
		t.Fatal("expected ensureAntigravityOutOfTurnState to open")
	}
	waitStatus("running")
	dbBusy.Store(false)
	settledEmpty := waitStatus("idle")
	if settledEmpty.HasUnread {
		t.Fatal("expected empty out-of-turn probe with zero items not to set HasUnread=true")
	}
}

func TestAntigravityDetachedToolSettleDelayedDBBusyNeverDropsActiveWork(t *testing.T) {
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevWakeupDBRecheck := agyOutOfTurnWakeupDBRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond
	agyOutOfTurnWakeupGrace = 260 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 30 * time.Millisecond
	agyOutOfTurnWakeupDBRecheckInterval = 40 * time.Millisecond
	var dbBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		if dbBusy.Load() {
			return true, true
		}
		return false, false
	}
	defer func() {
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnWakeupDBRecheckInterval = prevWakeupDBRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
	}()

	type indexState struct {
		status        string
		bg            int
		wakeupPending bool
		turnStarted   bool
	}
	var statesMu sync.Mutex
	var states []indexState
	var recording atomic.Bool
	var watchCleared atomic.Bool
	clearedCh := make(chan struct{}, 1)

	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityServiceWithIndex(t, peer, nil, func(snap agentproto.IndexSnapshot) {
		for _, s := range snap.Sessions {
			if recording.Load() {
				statesMu.Lock()
				states = append(states, indexState{
					status:        s.Status,
					bg:            s.BackgroundTaskCount,
					wakeupPending: s.BackgroundWakeupPending,
					turnStarted:   s.TurnStartedAt != nil && *s.TurnStartedAt > 0,
				})
				statesMu.Unlock()
			}
			if watchCleared.Load() && s.Status == "idle" && s.BackgroundTaskCount == 0 && !s.BackgroundWakeupPending {
				select {
				case clearedCh <- struct{}{}:
				default:
				}
			}
		}
	})
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyDelayedWakeupTest",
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
		toolID := fmt.Sprintf("call_sched_%d", turnNum)
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    toolID,
			"title":         "Run schedule",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"DurationSeconds": 15, "Prompt": "check status"},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Waiting for scheduled timer."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("DelayedWakeupRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	// 1. Start turn 1 with detached schedule tool; DB is NOT busy yet when tool_call_update(completed) arrives.
	recording.Store(true)
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "schedule check", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 1: %v", err)
	}
	waitStatus("idle")
	idx := svc.Index()
	if len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 1 || idx.Sessions[0].TurnStartedAt == nil {
		t.Fatalf("expected BackgroundTaskCount=1 with TurnStartedAt after turn 1, got %+v", idx.Sessions)
	}
	turn1Start := *idx.Sessions[0].TurnStartedAt

	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_sched_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "timer fired\n", "exitCode": 0},
	})

	// BackgroundTaskCount drops to 0 immediately, while BackgroundWakeupPending keeps the session active!
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		curIdx := svc.Index()
		if len(curIdx.Sessions) == 1 && curIdx.Sessions[0].BackgroundTaskCount == 0 && curIdx.Sessions[0].BackgroundWakeupPending {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	curIdx := svc.Index()
	if len(curIdx.Sessions) != 1 || curIdx.Sessions[0].BackgroundTaskCount != 0 || !curIdx.Sessions[0].BackgroundWakeupPending {
		t.Fatalf("expected BackgroundTaskCount=0 and BackgroundWakeupPending=true before DB commits wakeup, got %+v", curIdx.Sessions)
	}
	if curIdx.Sessions[0].TurnStartedAt == nil || *curIdx.Sessions[0].TurnStartedAt != turn1Start {
		t.Fatalf("expected TurnStartedAt=%d preserved during BackgroundWakeupPending, got %+v", turn1Start, curIdx.Sessions[0].TurnStartedAt)
	}

	// Simulate Antigravity committing the wakeup SYSTEM_MESSAGE / PLANNER_RESPONSE to SQLite 40ms later
	// (still before any ACP output chunk arrives). The watcher must promote directly to running!
	time.Sleep(40 * time.Millisecond)
	dbBusy.Store(true)
	waitStatus("running")
	promotedIdx := svc.Index()
	if len(promotedIdx.Sessions) != 1 || promotedIdx.Sessions[0].Status != "running" || promotedIdx.Sessions[0].BackgroundWakeupPending {
		t.Fatalf("expected watcher to promote directly to Status=running with BackgroundWakeupPending=false, got %+v", promotedIdx.Sessions)
	}
	if promotedIdx.Sessions[0].TurnStartedAt == nil || *promotedIdx.Sessions[0].TurnStartedAt != turn1Start {
		t.Fatalf("expected TurnStartedAt=%d preserved after watcher promotion, got %+v", turn1Start, promotedIdx.Sessions[0].TurnStartedAt)
	}

	// Assert ZERO intermediate index snapshots dropped out of active work (running / bg>0 / wakeupPending).
	statesMu.Lock()
	snapshotStates := append([]indexState(nil), states...)
	statesMu.Unlock()
	for i, st := range snapshotStates {
		if st.status != "running" && st.bg == 0 && !st.wakeupPending {
			t.Fatalf("observed transient non-active index state #%d during delayed wakeup handoff: %+v (all=%+v)", i, st, snapshotStates)
		}
	}

	// Let the wakeup turn finish cleanly.
	recording.Store(false)
	dbBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Timer handled."},
	})
	waitStatus("idle")

	// 2. Silent detached tool with NO subsequent wakeup: BackgroundWakeupPending must auto-clear
	//    and emit an index update once agyOutOfTurnWakeupGrace elapses.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "silent bg", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	waitStatus("idle")
	watchCleared.Store(true)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_sched_2",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "done\n", "exitCode": 0},
	})
	select {
	case <-clearedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected silent pendingWakeup to auto-clear and broadcast index update, got %+v", svc.Index().Sessions)
	}
	finalIdx := svc.Index()
	if len(finalIdx.Sessions) != 1 || finalIdx.Sessions[0].BackgroundWakeupPending || finalIdx.Sessions[0].TurnStartedAt != nil {
		t.Fatalf("expected BackgroundWakeupPending=false and nil TurnStartedAt after grace expiry, got %+v", finalIdx.Sessions)
	}
}

type stubBgCountProviderSession struct {
	ProviderSession
	bgCount atomic.Int32
}

func (s *stubBgCountProviderSession) Close() error {
	return nil
}

func (s *stubBgCountProviderSession) RunningBackgroundTaskCount() int {
	return int(s.bgCount.Load())
}

func (s *stubBgCountProviderSession) HasRunningBackgroundTasks() bool {
	return s.bgCount.Load() > 0
}

func TestUnifiedSessionLivenessAcrossProviderBgTasksHeldCompletionAndAutoArchive(t *testing.T) {
	svc, _ := setupIsolatedAntigravityService(t, nil, nil)
	proj, _, err := svc.AddProject("UnifiedLivenessRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Claude Bg Session", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Provider session with active background tasks surfaces BackgroundTaskCount,
	//    keeps ActiveTurnCount() == 1, blocks queue immediate dispatch, and blocks auto-archive.
	ps := &stubBgCountProviderSession{}
	ps.bgCount.Store(2)
	svc.providers.providerMu.Lock()
	if svc.providers.providerSessions == nil {
		svc.providers.providerSessions = make(map[string]*managedProviderSession)
	}
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{ps: ps}
	svc.providers.providerMu.Unlock()

	if idx := svc.Index(); len(idx.Sessions) != 1 || idx.Sessions[0].BackgroundTaskCount != 2 || !idx.Sessions[0].HasActiveWork() {
		t.Fatalf("expected provider BackgroundTaskCount=2 and HasActiveWork=true, got %+v", idx.Sessions)
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 for provider background tasks, got %d", got)
	}
	if !svc.isSessionBackendBusyForQueue(sess.ID) {
		t.Fatal("expected isSessionBackendBusyForQueue == true while provider has background tasks")
	}

	oldSettled := time.Now().Add(-48 * time.Hour).UnixMilli()
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.SettledAt = &oldSettled
	}); err != nil {
		t.Fatalf("UpdateSession SettledAt: %v", err)
	}
	if svc.canAutoArchiveSettledSession(sess.ID, time.Now().Add(-24*time.Hour).UnixMilli()) {
		t.Fatal("expected canAutoArchiveSettledSession == false while provider background tasks are active")
	}

	// 2. Clearing provider background tasks drops ActiveTurnCount() to 0 unless heldCompletionBySess holds the session.
	ps.bgCount.Store(0)
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 once provider bg tasks clear, got %d", got)
	}
	svc.sched.schedMu.Lock()
	if svc.sched.heldCompletionBySess == nil {
		svc.sched.heldCompletionBySess = make(map[string]heldTurnCompletion)
	}
	svc.sched.heldCompletionBySess[sess.ID] = heldTurnCompletion{epoch: 1}
	svc.sched.schedMu.Unlock()
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 while heldCompletionBySess holds post-turn settlement, got %d", got)
	}
	svc.clearHeldTurnCompletion(sess.ID)
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after releasing heldCompletionBySess, got %d", got)
	}
}

func encodeTestProtoVarint(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			return out
		}
	}
}

func encodeTestProtoFieldVarint(fieldNum int, v int64) []byte {
	out := encodeTestProtoVarint(uint64(fieldNum<<3 | 0))
	return append(out, encodeTestProtoVarint(uint64(v))...)
}

func encodeTestProtoFieldBytes(fieldNum int, data []byte) []byte {
	out := encodeTestProtoVarint(uint64(fieldNum<<3 | 2))
	out = append(out, encodeTestProtoVarint(uint64(len(data)))...)
	return append(out, data...)
}

func TestAntigravityTokenUsageDBBreakdownSpeedAndSelfHeal(t *testing.T) {
	// 1. Verify Gemini-style promptRes.Usage normalization (exclusive inputTokens, inclusive outputTokens).
	inTok, cachedTok, outTok, reasonTok, totalTok := normalizeAntigravityPromptUsage(&agyPromptUsage{
		InputTokens:      52354,
		CachedReadTokens: 956247,
		OutputTokens:     5119,
		ThoughtTokens:    2276,
		TotalTokens:      1013720,
	})
	if inTok != 1008601 || cachedTok != 956247 || outTok != 5119 || reasonTok != 2276 || totalTok != 1013720 {
		t.Fatalf("normalizeAntigravityPromptUsage = (%d, %d, %d, %d, %d), want (1008601, 956247, 5119, 2276, 1013720)",
			inTok, cachedTok, outTok, reasonTok, totalTok)
	}

	// 2. Verify multi-step fallback promptRes.Usage never overwrites single-step LastTurnTotalTokens
	// and accumulates session totals cleanly without data races.
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	sessID := "sess-agy-fallback"
	tsFallback := &agyActiveTurnState{
		sessionID: sessID,
		threadID:  "thr-fallback",
		turnID:    "turn-1",
	}
	svc.applyAntigravityUsageUpdate(tsFallback, 318757, 1048576)
	u1 := svc.tokenUsageForSession(sessID)
	if u1 == nil || u1.LastTurnTotalTokens != 318757 || u1.LastInputTokens != 0 || u1.LastCachedInputTokens != 0 || u1.ModelContextWindow == nil || *u1.ModelContextWindow != 1048576 {
		t.Fatalf("un-broken-down usage_update = %+v, want LastTurnTotalTokens=318757 LastInputTokens=0 ctx=1048576", u1)
	}
	svc.reconcileAntigravityTurnTokenUsage(tsFallback, &agyPromptUsage{
		InputTokens:      52354,
		CachedReadTokens: 956247,
		OutputTokens:     5119,
		ThoughtTokens:    2276,
		TotalTokens:      1013720,
	})
	u2 := svc.tokenUsageForSession(sessID)
	if u2 == nil || u2.LastTurnTotalTokens != 318757 || u2.TotalTokens != 1013720 || u2.InputTokens != 1008601 || u2.CachedInputTokens != 956247 || u2.OutputTokens != 5119 {
		t.Fatalf("multi-step promptRes.Usage reconciliation = %+v, want LastTurnTotalTokens=318757 and cumulative 1013720/1008601/956247/5119", u2)
	}

	// 3. Verify SQLite trajectory DB per-step breakdown, real decode TokensPerSecond measurement,
	// and hydrate self-heal of legacy corrupted snapshots when sqlite3 is available.
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI unavailable")
	}
	threadID := "52d0837f-f217-4cf9-8f46-7d7d2826d7ac"
	convDir := filepath.Join(svc.antigravityACPDataDir(), "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	dbPath := filepath.Join(convDir, threadID+".db")

	makeTS := func(sec, ns int64) []byte {
		var out []byte
		out = append(out, encodeTestProtoFieldVarint(1, sec)...)
		if ns != 0 {
			out = append(out, encodeTestProtoFieldVarint(2, ns)...)
		}
		return out
	}
	makeStepMetaHex := func(createdSec, createdNs, finGenSec, finGenNs, completedSec, completedNs int64, uncached, cached, out, reason int64, id, model string) string {
		var usage []byte
		usage = append(usage, encodeTestProtoFieldVarint(2, uncached)...)
		usage = append(usage, encodeTestProtoFieldVarint(3, out)...)
		usage = append(usage, encodeTestProtoFieldVarint(5, cached)...)
		usage = append(usage, encodeTestProtoFieldVarint(9, reason)...)
		usage = append(usage, encodeTestProtoFieldBytes(11, []byte(id))...)

		var meta []byte
		meta = append(meta, encodeTestProtoFieldBytes(1, makeTS(createdSec, createdNs))...)
		if finGenSec > 0 || finGenNs > 0 {
			meta = append(meta, encodeTestProtoFieldBytes(7, makeTS(finGenSec, finGenNs))...)
		}
		if completedSec > 0 || completedNs > 0 {
			meta = append(meta, encodeTestProtoFieldBytes(8, makeTS(completedSec, completedNs))...)
		}
		meta = append(meta, encodeTestProtoFieldBytes(9, usage)...)
		if model != "" {
			meta = append(meta, encodeTestProtoFieldBytes(24, encodeTestProtoFieldBytes(12, []byte(model)))...)
		}
		return fmt.Sprintf("%x", meta)
	}

	// Step 1: 14386 output tokens over 100.0s (completedAt 120s includes tool time -> excluded).
	// Step 2: 487 output tokens (88 reasoning) over 2.5s.
	// Weighted average = (14386 + 487) / (100.0 + 2.5) = 145.1 tok/s.
	step1Hex := makeStepMetaHex(1000, 0, 1100, 0, 1120, 0, 302385, 0, 14386, 4647, "gen-step-1", "claude-sonnet-4-6")
	step2Hex := makeStepMetaHex(2000, 0, 2002, 500_000_000, 2010, 0, 2539, 315731, 487, 88, "gen-step-2", "claude-sonnet-4-6")
	sql := fmt.Sprintf(
		"CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB);\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (240, 15, 3, X'%s');\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (250, 15, 3, X'%s');\n",
		step1Hex, step2Hex,
	)
	if out, err := exec.Command("sqlite3", dbPath, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert: %v (%s)", err, string(out))
	}

	dbSessID := "sess-agy-db"
	tsDB := &agyActiveTurnState{
		sessionID:        dbSessID,
		threadID:         threadID,
		turnID:           "turn-db-1",
		preStepIdx:       240,
		lastUsageStepIdx: 240,
		dbPath:           dbPath,
	}
	svc.applyAntigravityUsageUpdate(tsDB, 318757, 1048576)
	uDB := svc.tokenUsageForSession(dbSessID)
	if uDB == nil {
		t.Fatal("expected DB-backed token usage snapshot")
	}
	if uDB.LastTurnTotalTokens != 318757 || uDB.LastInputTokens != 318270 || uDB.LastCachedInputTokens != 315731 || uDB.LastOutputTokens != 487 || uDB.LastReasoningOutputTokens != 88 {
		t.Fatalf("DB-backed last step breakdown = %+v, want total=318757 in=318270 cached=315731 out=487 reason=88", uDB)
	}
	if uDB.InputTokens != 620655 || uDB.CachedInputTokens != 315731 || uDB.OutputTokens != 14873 {
		t.Fatalf("DB-backed cumulative totals = %+v, want in=620655 cached=315731 out=14873", uDB)
	}
	if uDB.TokensPerSecond != 145.1 || uDB.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected DB weighted average 145.1 tok/s on claude-sonnet-4-6, got %+v", uDB)
	}

	// Non-DB ACP usage_update fallback preserves TokensPerSecond and SpeedModel.
	svc.applyAntigravityUsageUpdate(tsDB, 350000, 1048576)
	if kept := svc.tokenUsageForSession(dbSessID); kept == nil || kept.TokensPerSecond != 145.1 || kept.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected non-DB usage_update to retain 145.1 tok/s, got %+v", kept)
	}

	// Compaction (step_type=23), image-gen (step_type=91), and <500ms steps are excluded without disturbing 145.1.
	compHex := makeStepMetaHex(3000, 0, 3001, 0, 3001, 0, 1000, 0, 5000, 0, "gen-comp", "claude-sonnet-4-6")
	imgHex := makeStepMetaHex(4000, 0, 4001, 0, 4001, 0, 1000, 0, 500, 0, "gen-img", "claude-sonnet-4-6")
	fastHex := makeStepMetaHex(5000, 0, 5000, 200_000_000, 5000, 200_000_000, 1000, 0, 100, 0, "gen-fast", "claude-sonnet-4-6")
	sqlExtra := fmt.Sprintf(
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (260, 23, 3, X'%s');\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (270, 91, 3, X'%s');\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (280, 15, 3, X'%s');\n",
		compHex, imgHex, fastHex,
	)
	if out, err := exec.Command("sqlite3", dbPath, sqlExtra).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert extra: %v (%s)", err, string(out))
	}
	svc.reconcileAntigravityTurnTokenUsage(tsDB, nil)
	if afterExcl := svc.tokenUsageForSession(dbSessID); afterExcl == nil || afterExcl.TokensPerSecond != 145.1 {
		t.Fatalf("expected excluded/fast steps to retain 145.1 tok/s, got %+v", afterExcl)
	}

	// Hydrate self-heal restores both breakdown and DB-derived TokensPerSecond when TokensPerSecond <= 0.
	win := int64(1048576)
	healed := svc.healAntigravityHydratedTokenUsage(
		agentproto.Session{ID: "sess-agy-heal"},
		threadID,
		&agentproto.TokenUsageSnapshot{
			TotalTokens:               318757,
			InputTokens:               318757,
			LastTurnTotalTokens:       318757,
			LastInputTokens:           318270,
			LastCachedInputTokens:     315731,
			LastOutputTokens:          487,
			LastReasoningOutputTokens: 88,
			ModelContextWindow:        &win,
		},
	)
	if healed == nil || healed.TokensPerSecond != 145.1 || healed.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected hydrate self-heal to recover 145.1 tok/s from DB, got %+v", healed)
	}

	// Switching models resets the tracker cleanly so stale speed is cleared.
	switchHex := makeStepMetaHex(6000, 0, 6000, 100_000_000, 6000, 100_000_000, 1000, 0, 80, 0, "gen-switch", "gemini-2.5-pro")
	if out, err := exec.Command("sqlite3", dbPath, fmt.Sprintf("INSERT INTO steps (idx, step_type, status, metadata) VALUES (290, 15, 3, X'%s');", switchHex)).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert switch: %v (%s)", err, string(out))
	}
	svc.reconcileAntigravityTurnTokenUsage(tsDB, nil)
	if afterSwitch := svc.tokenUsageForSession(dbSessID); afterSwitch == nil || afterSwitch.TokensPerSecond != 0 || afterSwitch.SpeedModel != "gemini-2.5-pro" {
		t.Fatalf("expected model switch + <500ms step to clear stale 145.1 speed, got %+v", afterSwitch)
	}

	// Compaction step (step_type=23) with large pre-compaction tokens must not override smaller post-compaction usage_update.
	postCompHex := makeStepMetaHex(7000, 0, 7002, 0, 7002, 0, 250000, 0, 1000, 0, "gen-post-comp", "gemini-2.5-pro")
	if out, err := exec.Command("sqlite3", dbPath, fmt.Sprintf("INSERT INTO steps (idx, step_type, status, metadata) VALUES (300, 23, 3, X'%s');", postCompHex)).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert compaction step: %v (%s)", err, string(out))
	}
	svc.applyAntigravityUsageUpdate(tsDB, 4200, 1048576)
	if postComp := svc.tokenUsageForSession(dbSessID); postComp == nil || postComp.LastTurnTotalTokens != 4200 || postComp.LastInputTokens != 0 {
		t.Fatalf("expected post-compaction usage_update to keep bare LastTurnTotalTokens=4200, got %+v", postComp)
	}
}

func TestNeutralizeAntigravitySlashCommands(t *testing.T) {
	cmds := []string{"goal", "swarm", "plan", "grill-me", "compact"}
	const z = "/\u200b"

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "handoff log with /goal commands neutralized while paths untouched",
			in:   "Ended 13:25 /goal Keep CPU at zero\nbackward /goal resume\nbackward /goal clear\npath=/tmp/scratch/goal-render\nfile=/goal.go\ndir=/goal/sub\nurl=https://example.com/goal",
			want: "Ended 13:25 " + z + "goal Keep CPU at zero\nbackward " + z + "goal resume\nbackward " + z + "goal clear\npath=/tmp/scratch/goal-render\nfile=/goal.go\ndir=/goal/sub\nurl=https://example.com/goal",
		},
		{
			name: "prose CJK and backticked slash commands neutralized",
			in:   "我们现在的 /goal 和 `/swarm` 以及用/plan测试和 /grill-me 流程",
			want: "我们现在的 " + z + "goal 和 `" + z + "swarm` 以及用" + z + "plan测试和 " + z + "grill-me 流程",
		},
		{
			name: "relative paths and identifiers untouched",
			in:   "./goal ../plan foo_goal /goal_complete /goal-extra",
			want: "./goal ../plan foo_goal /goal_complete /goal-extra",
		},
		{
			name: "idempotent on already neutralized text",
			in:   "already " + z + "goal ok",
			want: "already " + z + "goal ok",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := neutralizeAntigravitySlashCommands(tc.in, cmds)
			if got != tc.want {
				t.Fatalf("neutralizeAntigravitySlashCommands:\ngot:  %q\nwant: %q", got, tc.want)
			}
			if tc.name != "idempotent on already neutralized text" {
				if restored := agentproto.RestoreNeutralizedAntigravitySlashCommands(got); restored != tc.in {
					t.Fatalf("restoreNeutralizedAntigravitySlashCommands:\ngot:  %q\nwant: %q", restored, tc.in)
				}
			}
		})
	}
}

func TestStripAntigravityControlComments(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "trailing GOAL_COMPLETE block stripped with trailing blank lines",
			in:   "已完成改动。\n\n如果需要我可以帮你安装到 `/Applications/Kong.app`。\n\n<!-- GOAL_COMPLETE -->\n",
			want: "已完成改动。\n\n如果需要我可以帮你安装到 `/Applications/Kong.app`。",
		},
		{
			name: "inline GOAL_CANCELLED and flexible spacing stripped",
			in:   "Cancelled as requested. <!--  goal_cancelled  -->",
			want: "Cancelled as requested.",
		},
		{
			name: "code spans and fenced code blocks preserved",
			in:   "Mention `<!-- GOAL_COMPLETE -->` inline.\n\n```html\n<!-- GOAL_COMPLETE -->\n```\n\n<!-- GOAL_COMPLETE -->",
			want: "Mention `<!-- GOAL_COMPLETE -->` inline.\n\n```html\n<!-- GOAL_COMPLETE -->\n```",
		},
		{
			name: "regular HTML comments untouched by control-comment stripper",
			in:   "Hello\n\n<!-- regular note -->\n\nWorld",
			want: "Hello\n\n<!-- regular note -->\n\nWorld",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripAntigravityControlComments(tc.in); got != tc.want {
				t.Fatalf("stripAntigravityControlComments:\ngot:  %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestAntigravityPromptNeutralizesHandoffSlashCommandsAndStripsGoalComplete(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		promptMu        sync.Mutex
		capturedPrompts []string
	)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		var b strings.Builder
		for _, blk := range prompt {
			if txt, _ := blk["text"].(string); txt != "" {
				b.WriteString(txt)
				b.WriteByte('\n')
			}
		}
		promptMu.Lock()
		capturedPrompts = append(capturedPrompts, b.String())
		turnIdx := len(capturedPrompts)
		promptMu.Unlock()
		if turnIdx == 1 {
			// Dynamically advertise a custom skill slash command for subsequent turns.
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "available_commands_update",
				"availableCommands": []map[string]any{
					{"name": "goal"},
					{"name": "plan"},
					{"name": "grill-me"},
					{"name": "custom-skill"},
				},
			})
		}
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "已完成验证。\n\n<!-- GOAL_COMPLETE -->"},
		})
		return "end_turn", nil
	}
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)

	proj, _, err := svc.AddProject("SlashSafeRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Slash Safe Session",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	handoff := &agentproto.HandoffBundle{
		Kind:        "user_switch",
		Instruction: "Continue directly.",
		RecentCommands: []agentproto.CommandSummary{
			{ExitCode: 0, Command: "go test .", StderrTail: "Ended 13:25 /goal Keep CPU at zero\n/plan review\n/swarm status\n/tmp/scratch/goal-render"},
		},
	}
	userPrompt := "我们现在的 /goal 实现是全局通用的吗？可以用 /grill-me 聊聊"
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, userPrompt, agentproto.TurnOptions{
		Handoff: handoff,
	}); err != nil {
		t.Fatalf("StartTurnWithOptions turn 1: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hist := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
		if len(hist.Turns) > 0 && hist.Turns[0].Status == "completed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	promptMu.Lock()
	if len(capturedPrompts) < 1 {
		promptMu.Unlock()
		t.Fatal("expected turn 1 ACP prompt to be captured")
	}
	gotPrompt := capturedPrompts[0]
	promptMu.Unlock()

	// 1. Handoff /goal, /plan, /swarm and prose /goal must be neutralized; /grill-me in user prose and /tmp/scratch/goal-render stay intact.
	if strings.Contains(gotPrompt, " /goal ") || strings.Contains(gotPrompt, "\n/plan ") || strings.Contains(gotPrompt, "\n/swarm ") {
		t.Fatalf("expected handoff & reserved slash commands neutralized in ACP prompt, got:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "/\u200bgoal") || !strings.Contains(gotPrompt, "/\u200bplan") || !strings.Contains(gotPrompt, "/\u200bswarm") {
		t.Fatalf("expected zero-width neutralized slash commands in ACP prompt, got:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "/tmp/scratch/goal-render") {
		t.Fatalf("expected file path preserved in ACP prompt, got:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "可以用 /grill-me 聊聊") {
		t.Fatalf("expected non-reserved user slash command /grill-me preserved in user prompt, got:\n%s", gotPrompt)
	}

	// 2. Stored user turn preserves raw prompt, and stored assistant turn strips <!-- GOAL_COMPLETE -->.
	hist := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	if len(hist.Turns) != 1 {
		t.Fatalf("expected 1 persisted turn, got %d", len(hist.Turns))
	}
	var gotUser, gotAssistant string
	for _, it := range hist.Turns[0].Items {
		if it.Kind == "user" {
			gotUser = it.Text
		}
		if it.Kind == "assistant" {
			gotAssistant = it.Text
		}
	}
	if gotUser != userPrompt {
		t.Fatalf("persisted user text = %q, want %q", gotUser, userPrompt)
	}
	if gotAssistant != "已完成验证。" {
		t.Fatalf("persisted assistant text = %q, want %q", gotAssistant, "已完成验证。")
	}

	// 3. Turn 2 verifies dynamically advertised slash commands (/custom-skill) are also neutralized in injected context.
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "继续检查", agentproto.TurnOptions{
		AppendContext: []string{"Previous trace mentioned /custom-skill and /goal."},
	}); err != nil {
		t.Fatalf("StartTurnWithOptions turn 2: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hist2 := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
		if len(hist2.Turns) >= 2 && hist2.Turns[1].Status == "completed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	promptMu.Lock()
	var gotPrompt2 string
	if len(capturedPrompts) >= 2 {
		gotPrompt2 = capturedPrompts[1]
	}
	promptMu.Unlock()
	if !strings.Contains(gotPrompt2, "/\u200bcustom-skill") || strings.Contains(gotPrompt2, " /custom-skill ") {
		t.Fatalf("expected dynamically advertised /custom-skill neutralized in AppendContext, got:\n%s", gotPrompt2)
	}
}

func TestAntigravityLiveThoughtStampsStartedAndCompletedTimestamps(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	var evMu sync.Mutex
	var thoughtStartEv *agentproto.SessionEvent
	var thoughtDoneEv *agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Item == nil || ev.Item.Kind != "thought" {
			return
		}
		evMu.Lock()
		defer evMu.Unlock()
		switch ev.Type {
		case "item_started":
			cp := ev
			thoughtStartEv = &cp
		case "item_completed":
			cp := ev
			thoughtDoneEv = &cp
		}
	})
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyLiveThoughtTimestamps",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	thoughtStarted := make(chan struct{})
	releaseAnswer := make(chan struct{})
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Inspecting timing model..."},
		})
		close(thoughtStarted)
		<-releaseAnswer
		time.Sleep(15 * time.Millisecond)
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Timing model verified."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("ThoughtTsRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Thought Timestamps",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "check timestamps", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	select {
	case <-thoughtStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for thought chunk")
	}

	// Wait until item_started reaches subscribers and live hydrate sees the running thought.
	deadline := time.Now().Add(3 * time.Second)
	var liveThoughtStartMs int64
	for time.Now().Before(deadline) {
		hyd, hErr := svc.HydrateSession(ctx, sess.ID)
		if hErr == nil && len(hyd.Turns) == 1 {
			for _, it := range hyd.Turns[0].Items {
				if it.Kind == "thought" && it.StartedAtMs > 0 {
					liveThoughtStartMs = it.StartedAtMs
					break
				}
			}
		}
		if liveThoughtStartMs > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if liveThoughtStartMs <= 0 {
		t.Fatal("expected live hydrated thought item to carry StartedAtMs > 0")
	}

	close(releaseAnswer)

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.store.FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evMu.Lock()
	startEv := thoughtStartEv
	doneEv := thoughtDoneEv
	evMu.Unlock()
	if startEv == nil || startEv.Item == nil || startEv.Item.StartedAtMs <= 0 {
		t.Fatalf("expected thought item_started with StartedAtMs > 0, got %+v", startEv)
	}
	if doneEv == nil || doneEv.Item == nil || doneEv.Item.CompletedAtMs <= 0 || doneEv.Item.DurationMs <= 0 {
		t.Fatalf("expected thought item_completed with CompletedAtMs > 0 and DurationMs > 0, got %+v", doneEv)
	}
	if doneEv.Item.CompletedAtMs < doneEv.Item.StartedAtMs {
		t.Fatalf("thought CompletedAtMs (%d) < StartedAtMs (%d)", doneEv.Item.CompletedAtMs, doneEv.Item.StartedAtMs)
	}
}

func TestAntigravityArchiveCancelsDetachedBackgroundTools(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	proj, _, err := svc.AddProject("ArchiveCleanupRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Archive BG Cleanup",
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-carbon",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	threadID := "thr-archive-bg-1"
	nowMs := time.Now().UnixMilli()
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", st.UserSelection.ServerID, threadID, nowMs)
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	var tailCancelled atomic.Bool
	var promptCancelled atomic.Bool
	svc.agy.rt.mu.Lock()
	if svc.agy.rt.detachedTools == nil {
		svc.agy.rt.detachedTools = make(map[string]map[string]*agyDetachedToolRef)
	}
	svc.agy.rt.detachedTools[threadID] = map[string]*agyDetachedToolRef{
		"cmd-bg-1": {
			sessionID:  sess.ID,
			threadID:   threadID,
			turnID:     "turn-1",
			tailCancel: func() { tailCancelled.Store(true) },
		},
	}
	if svc.agy.rt.activeTurns == nil {
		svc.agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	svc.agy.rt.activeTurns[threadID] = &agyActiveTurnState{
		sessionID:    sess.ID,
		threadID:     threadID,
		turnID:       "turn-2",
		cancelPrompt: func() { promptCancelled.Store(true) },
	}
	svc.agy.rt.mu.Unlock()
	svc.resolveTurnStartedAt(sess.ID, false, nowMs)

	// ArchiveSession must cancel active turns & detached tool tailers and clear runtime state & cycle start.
	if _, err := svc.ArchiveSession(ctx, sess.ID); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	if !tailCancelled.Load() {
		t.Fatal("expected ArchiveSession to cancel detached Antigravity tool tailer")
	}
	if !promptCancelled.Load() {
		t.Fatal("expected ArchiveSession to cancel active Antigravity turn prompt")
	}
	svc.agy.rt.mu.Lock()
	remTools := len(svc.agy.rt.detachedTools[threadID])
	remTurn := svc.agy.rt.activeTurns[threadID]
	svc.agy.rt.mu.Unlock()
	if remTools != 0 || remTurn != nil {
		t.Fatalf("expected ArchiveSession to clear Antigravity runtime maps, got tools=%d turn=%v", remTools, remTurn)
	}
	if cycle := svc.currentTurnCycleStartedAt(sess.ID); cycle != 0 {
		t.Fatalf("expected ArchiveSession to clear turnCycleStartedAt, got %d", cycle)
	}
}

func TestAntigravity15ModesAndIsolatedSkipPermissionsClients(t *testing.T) {
	// 1. Verify mode mapping for Antigravity 1.5.x modes (with and without "auto").
	avail15Auto := []string{"default", "accept-edits", "auto", "plan"}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeFullAccess, avail15Auto); got != "auto" {
		t.Fatalf("1.5.x full-access with auto = %q, want auto", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeWorkspaceWrite, avail15Auto); got != "accept-edits" {
		t.Fatalf("1.5.x workspace-write = %q, want accept-edits", got)
	}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeReadOnly, avail15Auto); got != "default" {
		t.Fatalf("1.5.x read-only = %q, want default", got)
	}
	avail15NoAuto := []string{"default", "accept-edits", "plan"}
	if got := resolveAntigravityTargetMode(agentproto.RuntimeModeFullAccess, avail15NoAuto); got != "accept-edits" {
		t.Fatalf("1.5.x full-access without auto = %q, want accept-edits", got)
	}

	// 2. Verify strict client isolation: full-access (no scheduler) gets --dangerously-skip-permissions,
	//    while workspace-write / read-only / scheduler-gated sessions strictly use the restricted client.
	ctx := context.Background()
	peer := newMockACPPeer(t)
	var specsMu sync.Mutex
	var spawnedSpecs []agentproto.AntigravitySpawnSpec

	baseFactory := peer.factory()
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	svc.agy.rt.mu.Lock()
	svc.agy.rt.connFactory = func(ctx context.Context, spec agentproto.AntigravitySpawnSpec) (agentproto.AntigravityStdioPipes, error) {
		specsMu.Lock()
		spawnedSpecs = append(spawnedSpecs, spec)
		specsMu.Unlock()
		return baseFactory(ctx, spec)
	}
	svc.agy.rt.mu.Unlock()
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSySkipPermsIsolationTest",
	}); err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}

	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "ok"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("SkipPermsRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessFull, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessWS, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessSched, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Engine:      agentproto.EngineAntigravity,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sessSched.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active"}
	}); err != nil {
		t.Fatal(err)
	}

	waitIdle := func(sessID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.store.FindSession(sessID)
			if ok && cur.Status == "idle" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sessID)
		t.Fatalf("timed out waiting for %s idle, got %q (err=%q)", sessID, cur.Status, cur.LastError)
	}

	// Start full-access session -> must spawn skip-permissions client.
	if _, _, err := svc.StartTurnWithOptions(ctx, sessFull.ID, "full turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessFull.ID)

	// Start workspace-write session -> must spawn a separate restricted client WITHOUT --dangerously-skip-permissions.
	if _, _, err := svc.StartTurnWithOptions(ctx, sessWS.ID, "ws turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessWS.ID)

	// Start scheduler-gated full-access session -> must reuse restricted client (not skip-permissions client).
	if _, _, err := svc.StartTurnWithOptions(ctx, sessSched.ID, "sched turn", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessSched.ID)

	specsMu.Lock()
	gotSpecs := append([]agentproto.AntigravitySpawnSpec(nil), spawnedSpecs...)
	specsMu.Unlock()
	if len(gotSpecs) != 2 {
		t.Fatalf("expected exactly 2 isolated ACP processes (1 skip-perms + 1 restricted), got %d: %+v", len(gotSpecs), gotSpecs)
	}
	if !gotSpecs[0].SkipPermissions || !slices.Contains(gotSpecs[0].Args, "--dangerously-skip-permissions") {
		t.Fatalf("expected first client (full-access) to pass --dangerously-skip-permissions, got args=%v", gotSpecs[0].Args)
	}
	if gotSpecs[1].SkipPermissions || slices.Contains(gotSpecs[1].Args, "--dangerously-skip-permissions") {
		t.Fatalf("expected restricted client (workspace-write / scheduler-gated) NOT to pass --dangerously-skip-permissions, got args=%v", gotSpecs[1].Args)
	}

	svc.agy.rt.mu.Lock()
	fullClient := svc.agy.rt.client
	restrictedClient := svc.agy.rt.restrictedClient
	curFullSess, _, _ := svc.store.FindSession(sessFull.ID)
	curSchedSess, _, _ := svc.store.FindSession(sessSched.ID)
	fullMeta := svc.agy.rt.loadedSessions[curFullSess.ActiveNativeThreadID()]
	schedMeta := svc.agy.rt.loadedSessions[curSchedSess.ActiveNativeThreadID()]
	svc.agy.rt.mu.Unlock()
	if fullClient == nil || restrictedClient == nil || fullClient == restrictedClient {
		t.Fatalf("expected distinct fullClient (%v) and restrictedClient (%v)", fullClient, restrictedClient)
	}
	if fullMeta.client != fullClient {
		t.Fatalf("expected full-access thread bound to fullClient")
	}
	if schedMeta.client != restrictedClient {
		t.Fatalf("expected scheduler-gated full-access thread bound to restrictedClient")
	}

	// Switching sessFull down to workspace-write must migrate it cleanly onto restrictedClient!
	if _, _, err := svc.StartTurnWithOptions(ctx, sessFull.ID, "downgrade mode", agentproto.TurnOptions{RuntimeMode: agentproto.RuntimeModeWorkspaceWrite}); err != nil {
		t.Fatal(err)
	}
	waitIdle(sessFull.ID)
	svc.agy.rt.mu.Lock()
	migratedMeta := svc.agy.rt.loadedSessions[curFullSess.ActiveNativeThreadID()]
	svc.agy.rt.mu.Unlock()
	if migratedMeta.client != restrictedClient {
		t.Fatalf("expected downgraded session to move to restrictedClient")
	}
}

func TestAntigravityAsyncInvokeSubagentLifecycleWaitingAndWakeup(t *testing.T) {
	prevPoll := agyDetachedSubagentPollInterval
	prevSubBackoff := agyDetachedSubagentBackoffInterval
	prevWaitGrace := agyDetachedSubagentWaitingGrace
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	prevStateFn := inspectAntigravityConversationStateFn

	agyDetachedSubagentPollInterval = 20 * time.Millisecond
	agyDetachedSubagentBackoffInterval = 40 * time.Millisecond
	agyDetachedSubagentWaitingGrace = 45 * time.Millisecond
	agyOutOfTurnWakeupGrace = 400 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 25 * time.Millisecond
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond

	var parentBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return parentBusy.Load(), true
	}

	var childStateMu sync.Mutex
	childState := usagesvc.AntigravityConversationState{
		Known:      true,
		Busy:       true,
		MaxStepIdx: 1,
	}
	inspectAntigravityConversationStateFn = func(dbPath string, _ int64) usagesvc.AntigravityConversationState {
		if strings.Contains(dbPath, "child-conv-async-1") {
			childStateMu.Lock()
			defer childStateMu.Unlock()
			return childState
		}
		return usagesvc.AntigravityConversationState{MaxStepIdx: -1}
	}

	t.Cleanup(func() {
		agyDetachedSubagentPollInterval = prevPoll
		agyDetachedSubagentBackoffInterval = prevSubBackoff
		agyDetachedSubagentWaitingGrace = prevWaitGrace
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
		inspectAntigravityConversationStateFn = prevStateFn
	})

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var subagentEvents []agentproto.SessionEvent
	var turnCompletedEvents []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		eventsMu.Lock()
		switch ev.Type {
		case "subagent_updated":
			subagentEvents = append(subagentEvents, ev)
		case "turn_completed":
			turnCompletedEvents = append(turnCompletedEvents, ev)
		}
		eventsMu.Unlock()
	})
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyAsyncSubagentTest",
	}); err != nil {
		t.Fatal(err)
	}

	// Write a transcript for child-conv-async-1 so summarizeAntigravitySubagentTranscript can read it upon completion.
	childTranscriptDir := filepath.Join(svc.antigravityACPDataDir(), "brain", "child-conv-async-1", ".system_generated", "logs")
	if err := os.MkdirAll(childTranscriptDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childTranscriptDir, "transcript.jsonl"), []byte(
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"Analyze mobile UI"}`+"\n"+
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"Found 3 layout differences in mobile header."}`+"\n",
	), 0600); err != nil {
		t.Fatal(err)
	}

	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		// agy 1.5.14 emits "Run invoke_subagent" (no '?') and returns status="completed" with async receipt JSON.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_async_sub_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput": map[string]any{
				"Role":     "Mobile Analyst",
				"Prompt":   "Analyze mobile UI",
				"TypeName": "self",
			},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call_async_sub_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "completed",
			"rawOutput":     "Created At: 2026-11-22T18:59:50+08:00\nCompleted At: 2026-11-22T18:59:52+08:00\nCreated the following subagent:\n{\n  \"conversationId\": \"child-conv-async-1\",\n  \"logAbsoluteUri\": \"file:///tmp/child-conv-async-1/transcript.jsonl\"\n}\nThe subagent will send you a message when it completes.",
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "正在并行深度分析，待调研汇总后给出完整对比。"},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("AsyncSubagentRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "compare mobile", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	afterTurn1 := waitStatus("idle")

	// 1. Even though parent end_turn fired with parentBusy=false, the async child DB is still busy:
	//    the subagent MUST stay detached & running, BackgroundTaskCount == 1, HasUnread == false, ActiveTurnCount == 1!
	if afterTurn1.HasUnread {
		t.Fatal("expected HasUnread == false while async child subagent is still running")
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 while async subagent runs, got %d", got)
	}
	idx := svc.Index()
	var parentIdx, childIdx *agentproto.Session
	for i := range idx.Sessions {
		if idx.Sessions[i].ID == sess.ID {
			parentIdx = &idx.Sessions[i]
		}
		if idx.Sessions[i].ActiveNativeThreadID() == "child-conv-async-1" {
			childIdx = &idx.Sessions[i]
		}
	}
	if parentIdx == nil || parentIdx.BackgroundTaskCount != 1 {
		t.Fatalf("expected parent BackgroundTaskCount == 1, got %+v", parentIdx)
	}
	if childIdx == nil || childIdx.ProviderSubagent == nil || childIdx.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
		t.Fatalf("expected live running child subagent session in index, got %+v", childIdx)
	}

	// Verify turn_completed carried CompletedAtMs > 0 and kept the subagent item as kind="subagent", status="running".
	tcDeadline := time.Now().Add(3 * time.Second)
	var tcEvs []agentproto.SessionEvent
	for time.Now().Before(tcDeadline) {
		eventsMu.Lock()
		tcEvs = append([]agentproto.SessionEvent(nil), turnCompletedEvents...)
		eventsMu.Unlock()
		if len(tcEvs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(tcEvs) == 0 || tcEvs[0].CompletedAtMs <= 0 || tcEvs[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected turn_completed with CompletedAtMs>0 and BackgroundTaskCount=1, got %+v", tcEvs)
	}
	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var subItem *agentproto.TurnItem
	for i := range hyd1.Turns[0].Items {
		if hyd1.Turns[0].Items[i].ID == "call_async_sub_1" {
			subItem = &hyd1.Turns[0].Items[i]
		}
	}
	if subItem == nil || subItem.Kind != "subagent" || subItem.Status != "running" || len(subItem.Subagents) != 1 || subItem.Subagents[0].ThreadID != "child-conv-async-1" {
		t.Fatalf("unexpected hydrated async subagent item: %+v", subItem)
	}

	// 2. Simulate child hitting WAITING(9) approval stall -> watcher must surface SubagentStatusWaiting!
	childStateMu.Lock()
	childState.WaitingApproval = true
	childState.MaxStepIdx = 2
	childStateMu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	sawWaiting := false
	for time.Now().Before(deadline) {
		eventsMu.Lock()
		for _, ev := range subagentEvents {
			if ev.ItemID == "call_async_sub_1" && ev.Status == agentproto.SubagentStatusWaiting {
				sawWaiting = true
				break
			}
		}
		eventsMu.Unlock()
		if sawWaiting {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawWaiting {
		t.Fatal("expected watcher to emit subagent_updated with status=waiting when child stalls at status=9")
	}

	// 3. Child completes -> watcher settles subagent with transcript summary, arms wakeup, and promotes
	//    directly to out-of-turn running turn when parent DB becomes busy!
	parentBusy.Store(true)
	childStateMu.Lock()
	childState.Busy = false
	childState.WaitingApproval = false
	childState.MaxStepIdx = 3
	childStateMu.Unlock()

	waitStatus("running")
	hyd2, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var settledSub *agentproto.TurnItem
	for i := range hyd2.Turns[0].Items {
		if hyd2.Turns[0].Items[i].ID == "call_async_sub_1" {
			settledSub = &hyd2.Turns[0].Items[i]
		}
	}
	if settledSub == nil || settledSub.Status != "completed" || len(settledSub.Subagents) != 1 ||
		settledSub.Subagents[0].Status != agentproto.SubagentStatusCompleted ||
		!strings.Contains(settledSub.Subagents[0].Result, "Found 3 layout differences") {
		t.Fatalf("expected settled subagent with transcript summary, got %+v", settledSub)
	}

	// 4. Out-of-turn synthesis completes cleanly -> HasUnread=true, ActiveTurnCount=0.
	parentBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "完整对比结论如下。"},
	})
	finalSess := waitStatus("idle")
	if !finalSess.HasUnread {
		t.Fatal("expected final synthesis wakeup to mark session unread")
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after synthesis completed, got %d", got)
	}
}

func TestAntigravityAsyncInvokeSubagentWithoutRawOutputDetachesFromDB(t *testing.T) {
	prevPoll := agyDetachedSubagentPollInterval
	prevSubBackoff := agyDetachedSubagentBackoffInterval
	prevWaitGrace := agyDetachedSubagentWaitingGrace
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevPost := agyOutOfTurnPostAnswerSettleDelay
	prevNoAns := agyOutOfTurnNoAnswerSettleDelay
	prevRecheck := agyOutOfTurnBusyRecheckInterval
	prevBusyFn := inspectAntigravityConversationBusyFn
	prevStateFn := inspectAntigravityConversationStateFn
	prevRecordsFn := inspectAntigravitySubagentRecordsFn

	agyDetachedSubagentPollInterval = 20 * time.Millisecond
	agyDetachedSubagentBackoffInterval = 40 * time.Millisecond
	agyDetachedSubagentWaitingGrace = 45 * time.Millisecond
	agyOutOfTurnWakeupGrace = 400 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 25 * time.Millisecond
	agyOutOfTurnPostAnswerSettleDelay = 40 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 120 * time.Millisecond
	agyOutOfTurnBusyRecheckInterval = 25 * time.Millisecond

	var parentBusy atomic.Bool
	inspectAntigravityConversationBusyFn = func(string, int64) (bool, bool) {
		return parentBusy.Load(), true
	}

	var recordsMu sync.Mutex
	var dbLaunches []usagesvc.AntigravitySubagentLaunch
	inspectAntigravitySubagentRecordsFn = func(string, int64) ([]usagesvc.AntigravitySubagentLaunch, error) {
		recordsMu.Lock()
		defer recordsMu.Unlock()
		return append([]usagesvc.AntigravitySubagentLaunch(nil), dbLaunches...), nil
	}

	var childStateMu sync.Mutex
	childStates := map[string]usagesvc.AntigravityConversationState{
		"child-no-out-1": {Known: true, Busy: true, MaxStepIdx: 1},
		"child-no-out-2": {Known: true, Busy: true, MaxStepIdx: 1},
	}
	inspectAntigravityConversationStateFn = func(dbPath string, _ int64) usagesvc.AntigravityConversationState {
		childStateMu.Lock()
		defer childStateMu.Unlock()
		for id, st := range childStates {
			if strings.Contains(dbPath, id) {
				return st
			}
		}
		return usagesvc.AntigravityConversationState{MaxStepIdx: -1}
	}

	t.Cleanup(func() {
		agyDetachedSubagentPollInterval = prevPoll
		agyDetachedSubagentBackoffInterval = prevSubBackoff
		agyDetachedSubagentWaitingGrace = prevWaitGrace
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnPostAnswerSettleDelay = prevPost
		agyOutOfTurnNoAnswerSettleDelay = prevNoAns
		agyOutOfTurnBusyRecheckInterval = prevRecheck
		inspectAntigravityConversationBusyFn = prevBusyFn
		inspectAntigravityConversationStateFn = prevStateFn
		inspectAntigravitySubagentRecordsFn = prevRecordsFn
	})

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var turnCompletedEvents []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "turn_completed" {
			eventsMu.Lock()
			turnCompletedEvents = append(turnCompletedEvents, ev)
			eventsMu.Unlock()
		}
	})
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyAsyncSubagentNoOutTest",
	}); err != nil {
		t.Fatal(err)
	}

	for id, summary := range map[string]string{
		"child-no-out-1": "RPC audit finished with 4 findings.",
		"child-no-out-2": "RemoteView audit finished with 2 findings.",
	} {
		dir := filepath.Join(svc.antigravityACPDataDir(), "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"Audit"}`+"\n"+
				`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"`+summary+`"}`+"\n",
		), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID

		// Child 1 is already flushed in trajectory DB when live tool_call_update arrives (no rawInput/rawOutput).
		recordsMu.Lock()
		dbLaunches = []usagesvc.AntigravitySubagentLaunch{{
			ToolCallID:     "call_no_out_1",
			ConversationID: "child-no-out-1",
			Role:           "RPC Auditor",
			Prompt:         "Audit RPC protocols",
		}}
		recordsMu.Unlock()

		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_no_out_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "in_progress",
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call_no_out_1",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "completed",
		})

		// Child 2 is NOT in trajectory DB yet during live tool_call_update (simulating WAL flush lag),
		// so its item is prematurely status="completed" until finalizeAntigravityTurnItems inspects DB.
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_no_out_2",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "in_progress",
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call_no_out_2",
			"title":         "Run invoke_subagent",
			"kind":          "execute",
			"status":        "completed",
		})

		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "正在并行深度扫描，全部回收后输出报告。"},
		})

		// Make child 2 visible in trajectory DB before end_turn completes.
		recordsMu.Lock()
		dbLaunches = append(dbLaunches, usagesvc.AntigravitySubagentLaunch{
			ToolCallID:     "call_no_out_2",
			ConversationID: "child-no-out-2",
			Role:           "RemoteView Auditor",
			Prompt:         "Audit RemoteView media",
		})
		recordsMu.Unlock()

		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("AsyncSubagentNoOutRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
		Model:     "gemini-4-neon",
	})
	if err != nil {
		t.Fatal(err)
	}

	waitStatus := func(want string) agentproto.Session {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
		t.Fatalf("timed out waiting for status %q, got %q", want, cur.Status)
		return agentproto.Session{}
	}

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "deep audit", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	afterTurn1 := waitStatus("idle")

	if afterTurn1.HasUnread {
		t.Fatal("expected HasUnread == false while both DB-discovered async subagents are running")
	}
	if got := svc.ActiveTurnCount(); got != 1 {
		t.Fatalf("expected ActiveTurnCount() == 1 while async subagents run, got %d", got)
	}

	idx := svc.Index()
	var parentIdx *agentproto.Session
	childrenByThread := make(map[string]*agentproto.Session)
	for i := range idx.Sessions {
		sItem := &idx.Sessions[i]
		if sItem.ID == sess.ID {
			parentIdx = sItem
		}
		if tid := sItem.ActiveNativeThreadID(); tid == "child-no-out-1" || tid == "child-no-out-2" {
			childrenByThread[tid] = sItem
		}
	}
	if parentIdx == nil || parentIdx.BackgroundTaskCount != 2 {
		t.Fatalf("expected parent BackgroundTaskCount == 2, got %+v", parentIdx)
	}
	for tid, wantTitle := range map[string]string{
		"child-no-out-1": "RPC Auditor",
		"child-no-out-2": "RemoteView Auditor",
	} {
		child := childrenByThread[tid]
		if child == nil || child.ProviderSubagent == nil || child.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
			t.Fatalf("expected running child session for %s, got %+v", tid, child)
		}
		if child.Title != wantTitle || child.ProviderSubagent.Role != wantTitle {
			t.Fatalf("expected child %s title/role %q (replacing placeholder), got title=%q role=%q", tid, wantTitle, child.Title, child.ProviderSubagent.Role)
		}
	}

	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	itemsByID := make(map[string]agentproto.TurnItem)
	for _, it := range hyd1.Turns[0].Items {
		itemsByID[it.ID] = it
	}
	for callID, wantThread := range map[string]string{
		"call_no_out_1": "child-no-out-1",
		"call_no_out_2": "child-no-out-2",
	} {
		it, ok := itemsByID[callID]
		if !ok || it.Kind != "subagent" || it.Status != "running" || len(it.Subagents) != 1 ||
			it.Subagents[0].ThreadID != wantThread || it.Subagents[0].Status != agentproto.SubagentStatusRunning {
			t.Fatalf("expected running hydrated subagent item for %s -> %s, got %+v", callID, wantThread, it)
		}
	}

	// Child 1 settles while child 2 still runs: BackgroundTaskCount drops to 1, session stays non-unread.
	childStateMu.Lock()
	childStates["child-no-out-1"] = usagesvc.AntigravityConversationState{Known: true, Busy: false, MaxStepIdx: 2}
	childStateMu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.backgroundTaskStateForSession(sess.ID).count == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := svc.backgroundTaskStateForSession(sess.ID).count; got != 1 {
		t.Fatalf("expected BackgroundTaskCount == 1 after first child completed, got %d", got)
	}
	if cur, _, _ := svc.store.FindSession(sess.ID); cur.HasUnread {
		t.Fatal("expected HasUnread == false while second async subagent is still running")
	}

	// Child 2 settles and parent DB wakes up -> promotes to out-of-turn synthesis.
	parentBusy.Store(true)
	childStateMu.Lock()
	childStates["child-no-out-2"] = usagesvc.AntigravityConversationState{Known: true, Busy: false, MaxStepIdx: 2}
	childStateMu.Unlock()

	waitStatus("running")
	parentBusy.Store(false)
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "全部子任务已回收，完整调研报告如下。"},
	})
	finalSess := waitStatus("idle")
	if !finalSess.HasUnread {
		t.Fatal("expected HasUnread == true after final synthesis completed")
	}
	if got := svc.ActiveTurnCount(); got != 0 {
		t.Fatalf("expected ActiveTurnCount() == 0 after synthesis completed, got %d", got)
	}
	if len(turnCompletedEvents) == 0 || turnCompletedEvents[0].BackgroundTaskCount != 2 || !turnCompletedEvents[0].WillContinue {
		t.Fatalf("expected initial turn_completed with BackgroundTaskCount=2 and WillContinue=true, got %+v", turnCompletedEvents)
	}
}

func TestAntigravityOutOfTurnCompletedWhileBusyArmsPendingWakeupAndProjectsRunning(t *testing.T) {
	prevWakeupGrace := agyOutOfTurnWakeupGrace
	prevWakeupProbe := agyOutOfTurnWakeupPromoteProbeInterval
	prevPostAnswer := agyOutOfTurnPostAnswerSettleDelay
	prevNoAnswer := agyOutOfTurnNoAnswerSettleDelay
	prevInspectBusy := inspectAntigravityConversationBusyFn
	prevInspectOutcome := inspectAntigravityTurnOutcomeFn
	agyOutOfTurnWakeupGrace = 400 * time.Millisecond
	agyOutOfTurnWakeupPromoteProbeInterval = 25 * time.Millisecond
	agyOutOfTurnPostAnswerSettleDelay = 25 * time.Millisecond
	agyOutOfTurnNoAnswerSettleDelay = 40 * time.Millisecond
	defer func() {
		agyOutOfTurnWakeupGrace = prevWakeupGrace
		agyOutOfTurnWakeupPromoteProbeInterval = prevWakeupProbe
		agyOutOfTurnPostAnswerSettleDelay = prevPostAnswer
		agyOutOfTurnNoAnswerSettleDelay = prevNoAnswer
		inspectAntigravityConversationBusyFn = prevInspectBusy
		inspectAntigravityTurnOutcomeFn = prevInspectOutcome
	}()

	var busySeq atomic.Int32
	var forceBusyOnFinalize atomic.Bool
	inspectAntigravityConversationBusyFn = func(_ string, _ int64) (bool, bool) {
		if forceBusyOnFinalize.Load() {
			// First call from runAntigravityOutOfTurnMonitor returns false so the out-of-turn
			// turn begins finalizing; the second call from finalizeAntigravityTurnItems returns
			// true (simulating a back-to-back wakeup queued right as the out-of-turn settled).
			if busySeq.Add(1) == 1 {
				return false, true
			}
			return true, true
		}
		return false, true
	}
	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		return nil
	}

	ctx := context.Background()
	peer := newMockACPPeer(t)
	var eventsMu sync.Mutex
	var turnCompleted []agentproto.SessionEvent
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		if ev.Type == "turn_completed" {
			eventsMu.Lock()
			turnCompleted = append(turnCompleted, ev)
			eventsMu.Unlock()
		}
	})
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyOutOfTurnBusyTest",
	}); err != nil {
		t.Fatal(err)
	}
	var peerConn *mockACPPeerConn
	var threadID string
	peer.mu.Lock()
	peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		peerConn = c
		threadID = sessionID
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call_oot_bg_1",
			"title":         "go test .",
			"kind":          "execute",
			"status":        "in_progress",
			"rawInput":      map[string]any{"CommandLine": "go test ."},
		})
		c.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Waiting for background test."},
		})
		return "end_turn", nil
	}
	peer.mu.Unlock()

	proj, _, err := svc.AddProject("OutOfTurnBusyRepo", t.TempDir())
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
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "run tests", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}

	// Wait for Turn 1 to finish foreground prompt with detached background command.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.store.FindSession(sess.ID)
		if cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	idx1 := svc.Index()
	if len(idx1.Sessions) != 1 || idx1.Sessions[0].Status != "running" || idx1.Sessions[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected projected Status=running and BackgroundTaskCount=1 after turn 1, got %+v", idx1.Sessions)
	}
	hyd1, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hyd1.Session.Status != "running" || hyd1.Session.BackgroundTaskCount != 1 {
		t.Fatalf("expected HydrateSession Status=running and BackgroundTaskCount=1, got %+v", hyd1.Session)
	}

	// Settle detached command and open an out-of-turn wakeup turn, then flip DB busy on finalize.
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call_oot_bg_1",
		"status":        "completed",
		"kind":          "execute",
		"rawOutput":     map[string]any{"combinedOutput": "PASS\n", "exitCode": 0},
	})
	peerConn.sendUpdate(threadID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": "Checking next step."},
	})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, _ := svc.store.FindSession(sess.ID)
		if cur.Status == "running" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	forceBusyOnFinalize.Store(true)

	// Wait until the out-of-turn turn emits turn_completed; it must carry WillContinue=true
	// and BackgroundWakeupPending=true (and projected Index status must remain "running").
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		eventsMu.Lock()
		n := len(turnCompleted)
		eventsMu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	eventsMu.Lock()
	tc := append([]agentproto.SessionEvent(nil), turnCompleted...)
	eventsMu.Unlock()
	if len(tc) < 2 {
		t.Fatalf("expected at least 2 turn_completed events, got %+v", tc)
	}
	if !tc[0].WillContinue || tc[0].BackgroundTaskCount != 1 {
		t.Fatalf("expected turn 1 turn_completed WillContinue=true BackgroundTaskCount=1, got %+v", tc[0])
	}
	if !tc[1].WillContinue || !tc[1].BackgroundWakeupPending {
		t.Fatalf("expected out-of-turn turn_completed while convBusy to arm BackgroundWakeupPending & WillContinue, got %+v", tc[1])
	}
	idx2 := svc.Index()
	if len(idx2.Sessions) != 1 || idx2.Sessions[0].Status != "running" {
		t.Fatalf("expected projected Status=running after out-of-turn armed pendingWakeup, got %+v", idx2.Sessions)
	}
}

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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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

	inspectAntigravityTurnOutcomeFn = func(_ string, _ int64, _ string, _ time.Time) *usagesvc.AntigravityTurnErrorOutcome {
		if turnNum == 1 {
			return &usagesvc.AntigravityTurnErrorOutcome{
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
			cur, _, ok := svc.store.FindSession(sess.ID)
			if ok && cur.Status == want {
				return cur
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
			cur, _, _ := svc.store.FindSession(sid)
			if cur.Status == want {
				return cur
			}
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sid)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
			cur, _, _ := svc.store.FindSession(sess.ID)
			if cur.Status == want {
				return cur
			}
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, agentproto.AntigravityAuthConfig{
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
			cur, _, _ := svc.store.FindSession(sess.ID)
			if cur.Status == want {
				return cur
			}
			time.Sleep(15 * time.Millisecond)
		}
		cur, _, _ := svc.store.FindSession(sess.ID)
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
	svc.recycleAntigravityClient()
	svc.agy.rt.mu.Lock()
	if svc.agy.rt.loadedSessions == nil {
		svc.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	svc.agy.rt.loadedSessions[threadID] = agyLoadedSessionMeta{lastKnownStepIdx: 42}
	svc.agy.rt.mu.Unlock()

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
