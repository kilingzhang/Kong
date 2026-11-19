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

	mu              sync.Mutex
	promptHandler   func(peer *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error)
	authHandler     func(peer *mockACPPeerConn, methodID string, spec AntigravitySpawnSpec) error
	models          []agyConfigChoice
	effortsByModel  map[string][]agyConfigChoice
	createdSessions []string
	closedSessions  []string
	nextSessNum     atomic.Int64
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
	pending   map[int64]chan json.RawMessage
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
		conn := &mockACPPeerConn{
			peer:      p,
			spec:      spec,
			stdinR:    stdinR,
			stdoutW:   stdoutW,
			stderrW:   stderrW,
			pending:   make(map[int64]chan json.RawMessage),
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

func (c *mockACPPeerConn) callClient(method string, params any) (json.RawMessage, error) {
	id := c.nextReqID.Add(1) + 5000
	ch := make(chan json.RawMessage, 1)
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
	case res := <-ch:
		return res, nil
	case <-c.done:
		return nil, io.EOF
	case <-time.After(5 * time.Second):
		return nil, fmt.Errorf("timed out waiting for client response to %s", method)
	}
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
		}
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		if env.Method == "" && env.ID != nil {
			c.pendingMu.Lock()
			ch := c.pending[*env.ID]
			c.pendingMu.Unlock()
			if ch != nil {
				ch <- env.Result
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
		reply(map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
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
			},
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
		c.peer.mu.Unlock()
		if fn != nil {
			if err := fn(c, p.MethodID, c.spec); err != nil {
				reply(nil, &agyRPCError{Code: -32000, Message: err.Error()})
				return
			}
		}
		reply(map[string]any{}, nil)

	case "logout":
		if c.spec.ACPDir != "" {
			_ = os.Remove(filepath.Join(c.spec.ACPDir, "acp_token.json"))
		}
		reply(map[string]any{}, nil)

	case "session/new":
		var p struct {
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(params, &p)
		sid := fmt.Sprintf("agy-thread-%d", c.peer.nextSessNum.Add(1))
		c.peer.mu.Lock()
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

	// 1. Initial state: binary installed, signed out.
	st0 := svc.AntigravityStatus(ctx)
	if !st0.Installed || st0.Account.SignedIn {
		t.Fatalf("expected installed & signed-out initial status, got %+v", st0)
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
	mux.HandleFunc("/oauth-callback", func(w http.ResponseWriter, r *http.Request) {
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

	redirectURI := "http://" + ln.Addr().String() + "/oauth-callback"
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
			_ = os.WriteFile(filepath.Join(tokDir, "acp_token.json"), []byte(`{"access_token":"ya29.mock","expiry_date":4102444800000}`), 0600)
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
	if _, err := svc.SubmitAntigravityAuthCallback(ctx, "http://example.com/oauth-callback?code=auth-code-42&state=state-xyz-987"); err == nil {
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
