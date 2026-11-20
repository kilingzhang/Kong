package agentsvc

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	authHandler       func(peer *mockACPPeerConn, methodID string, spec AntigravitySpawnSpec) error
	authResult        map[string]any
	initCapabilities  map[string]any
	models            []agyConfigChoice
	effortsByModel    map[string][]agyConfigChoice
	createdSessions   []string
	closedSessions    []string
	lastInitParams    map[string]any
	lastSpawnSpec     AntigravitySpawnSpec
	lastSessionNewReq map[string]any
	sessionNewReqs    []map[string]any
	setConfigCalls    []string
	setModelCalls     []string
	logoutCalls       int
	nextSessNum       atomic.Int64
}

type mockClientReply struct {
	result json.RawMessage
	rpcErr *agyRPCError
}

type mockACPPeerConn struct {
	peer      *mockACPPeer
	spec      AntigravitySpawnSpec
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

func (p *mockACPPeer) factory() AntigravityConnFactory {
	return func(ctx context.Context, spec AntigravitySpawnSpec) (AntigravityStdioPipes, error) {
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
		return AntigravityStdioPipes{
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
		c.peer.mu.Unlock()
		reply(map[string]any{
			"sessionId":     p.SessionID,
			"configOptions": c.configOptionsFor(p.SessionID),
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

func setupIsolatedAntigravityService(t *testing.T, peer *mockACPPeer, onEvent func(SessionEvent)) (*Service, string) {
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
	})
	if err != nil {
		t.Fatalf("codexsvc.New: %v", err)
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
	stKey, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method: AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyTestRuntimeKey",
	})
	if err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}
	if stKey.AuthConfig.APIKey != "" || !stKey.AuthConfig.HasAPIKey || !stKey.Account.SignedIn {
		t.Fatalf("expected redacted API key status & signed-in state, got %+v", stKey)
	}
	info, err := os.Stat(filepath.Join(stateDir, antigravityAuthConfigFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 auth config permissions, err=%v mode=%v", err, info.Mode().Perm())
	}

	// 3. Switch to OAuth Personal and run interactive loopback callback flow.
	if _, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method:      AntigravityAuthOAuthPersonal,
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
	peer.authHandler = func(conn *mockACPPeerConn, methodID string, spec AntigravitySpawnSpec) error {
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
	if stWait.AuthState.Phase != AntigravityAuthPhaseWaiting || !strings.Contains(stWait.AuthState.AuthorizationURL, "accounts.google.com") {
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
	if _, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method: AntigravityAuthGeminiAPIKey,
		APIKey: "test-runtime-key",
	}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("AgyRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineAntigravity,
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
}

func TestAntigravityStreamingInterleavingApprovalsQuestionsAndHistory(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		evMu   sync.Mutex
		events []SessionEvent
	)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, func(ev SessionEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	ctx := context.Background()

	// Configure API key auth so client starts immediately.
	if _, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method: AntigravityAuthGeminiAPIKey,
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
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Agy Runtime Test",
		Engine:          EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
		RuntimeMode:     RuntimeModeReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.EffectiveEngine() != EngineAntigravity {
		t.Fatalf("Session.EffectiveEngine() = %q, want %q", sess.EffectiveEngine(), EngineAntigravity)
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

	_, turnID, err := svc.StartTurnWithOptions(ctx, sess.ID, "Update main.go", TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	// Wait for command approval request and respond with acceptForSession.
	waitAndRespond := func(wantKind PendingRequestKind, dec RequestDecision) {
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

	waitAndRespond(PendingRequestCommandExecution, RequestDecision{Action: "acceptForSession"})
	waitAndRespond(PendingRequestUserInput, RequestDecision{
		Answers: map[string][]string{
			"interaction_001": {"Yes, proceed"},
		},
	})
	waitAndRespond(PendingRequestUserInput, RequestDecision{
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
	// user -> thought #1 -> command -> file_change -> thought #2 -> assistant (6 items, 2 separate thoughts!)
	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != turnID {
		t.Fatalf("unexpected hydrated turns: %+v", hyd.Turns)
	}
	items := hyd.Turns[0].Items
	wantKinds := []string{"user", "thought", "command", "file_change", "thought", "assistant"}
	if len(items) != len(wantKinds) {
		t.Fatalf("hydrated item kinds = %v (len %d), want %v", itemKinds(items), len(items), wantKinds)
	}
	for i, wk := range wantKinds {
		if items[i].Kind != wk {
			t.Fatalf("item[%d].Kind = %q, want %q (all=%v)", i, items[i].Kind, wk, itemKinds(items))
		}
	}
	if !strings.Contains(hyd.TurnDiff, "-	println(\"old\")") || !strings.Contains(hyd.TurnDiff, "+	println(\"new\")") {
		t.Fatalf("expected unified diff in HydrateResult.TurnDiff, got:\n%s", hyd.TurnDiff)
	}
	if hyd.TokenUsage == nil || hyd.TokenUsage.InputTokens != 4200 {
		t.Fatalf("expected token usage 4200, got %+v", hyd.TokenUsage)
	}

	// Verify SideChat creation + ForkSession + RollbackSession.
	side, _, err := svc.CreateSideChat(CreateSideChatOptions{
		ParentSessionID: sess.ID,
		Title:           "Side branch",
	})
	if err != nil {
		t.Fatalf("CreateSideChat: %v", err)
	}
	if side.EffectiveEngine() != EngineAntigravity {
		t.Fatalf("sidechat EffectiveEngine = %q, want %q", side.EffectiveEngine(), EngineAntigravity)
	}

	forked, _, err := svc.ForkSession(ctx, ForkSessionOptions{
		SessionID: sess.ID,
		Title:     "Forked Agy",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.EffectiveEngine() != EngineAntigravity {
		t.Fatalf("forked EffectiveEngine = %q, want %q", forked.EffectiveEngine(), EngineAntigravity)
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
		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Trigger quota check", TurnOptions{}); err != nil {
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
			if s.EffectiveEngine() != EngineAntigravity {
				t.Fatalf("imported session EffectiveEngine = %q, want %q", s.EffectiveEngine(), EngineAntigravity)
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

func itemKinds(items []TurnItem) []string {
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

	stBizIncomplete, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method:     AntigravityAuthOAuthBusiness,
		GCPProject: "ent-proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	if stBizIncomplete.Account.SignedIn {
		t.Fatalf("expected oauth-business without GCPLocation to stay signed out, got %+v", stBizIncomplete.Account)
	}
	stBizReady, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method:      AntigravityAuthOAuthBusiness,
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
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Parity Session",
		Engine:    EngineAntigravity,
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

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Check parity", TurnOptions{}); err != nil {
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
	cfg := AntigravitySessionMCPConfig{
		MCPOverHTTP: true,
		StdioServers: []AntigravityMCPServer{{
			Name:    "kong",
			Command: "/usr/local/bin/kong",
			Args:    []string{"mcp-bridge"},
			Env:     []AntigravityMCPKeyValue{{Name: "KONG_TOKEN", Value: "sec"}},
		}},
		HTTPServers: []AntigravityMCPServer{{
			Type:    "http",
			Name:    "kong",
			URL:     "http://127.0.0.1:41234/mcp",
			Headers: []AntigravityMCPKeyValue{{Name: "Authorization", Value: "Bearer tok"}},
		}},
		ACPServers: []AntigravityMCPServer{{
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
		AntigravityMCPProvider: func(_ context.Context, _ Session, _ Project) AntigravitySessionMCPConfig {
			return cfg
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()

	if _, err := svc.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method: AntigravityAuthGeminiAPIKey,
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
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           "Parity",
		Engine:          EngineAntigravity,
		Model:           "gemini-4-carbon",
		ReasoningEffort: "high",
		RuntimeMode:     RuntimeModeWorkspaceWrite,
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

	runTurnAndWait := func(text string, opts TurnOptions) []map[string]any {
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
	p1 := runTurnAndWait("Inspect main.go", TurnOptions{})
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
	p2 := runTurnAndWait("Second turn", TurnOptions{})
	if len(p2) != 1 || p2[0]["text"] != "Second turn" {
		t.Fatalf("Turn 2 expected bare prompt without repeated instructions, got %+v", p2)
	}

	// Turn 3: native `/` slash command bypasses all wrappers & <runtime_info> even on mode change.
	p3 := runTurnAndWait("/compact keep summary", TurnOptions{RuntimeMode: RuntimeModeReadOnly})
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
	p4 := runTurnAndWait("Check diff", TurnOptions{RuntimeMode: RuntimeModeReadOnly})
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
	p5 := runTurnAndWait("Still read-only", TurnOptions{RuntimeMode: RuntimeModeReadOnly})
	if len(p5) != 1 || p5[0]["text"] != "Still read-only" {
		t.Fatalf("Turn 5 expected deduplicated prompt after compaction consumed, got %+v", p5)
	}

	// 4. Verify Creation Mode session: uses _meta.antigravity.systemPrompt.append when advertised,
	//    and falls back to <kong_instructions> when unadvertised.
	createProj, createSess, _, err := svc.EnsureCreationSession(CreationProjectName, repoDir, "Creation Parity", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.store.UpdateSession(createSess.ID, func(st *Session) {
		st.UserSelection.Driver = DriverACP
		st.UserSelection.ProviderInstanceID = "acp:antigravity"
		st.UserSelection.Model = "gemini-4-carbon"
	})
	if err != nil {
		t.Fatal(err)
	}
	sess = createSess
	_ = createProj
	pCreateAdv := runTurnAndWait("Build feature", TurnOptions{})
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
	_, _, _ = svc.store.UpdateSession(createSess.ID, func(st *Session) {
		st.ProviderThreads = nil
		st.ActiveThreadRef = ""
		if st.SideChat != nil {
			st.SideChat.ContextDelivered = false
		}
	})
	pCreateFB := runTurnAndWait("Build fallback", TurnOptions{})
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
	spec := AntigravitySpawnSpec{
		Env:    []string{"PATH=/usr/bin:/bin"},
		TmpDir: runTmp,
	}
	captureFile, err := installAntigravityLoginBrowserShim(&spec)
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
	if !stAfter.Account.SignedIn || stAfter.AuthState.Phase != AntigravityAuthPhaseSucceeded {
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
	svcReloaded.agyConnFactory = peer.factory()
	stSwitched, err := svcReloaded.ConfigureAntigravityAuth(ctx, AntigravityAuthConfig{
		Method:      AntigravityAuthOAuthBusiness,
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

	sess := Session{ID: "sess-agy-orc"}
	proj := Project{ID: "proj-1", RootPath: t.TempDir()}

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
