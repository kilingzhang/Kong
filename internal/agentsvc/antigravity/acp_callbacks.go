//go:build !ios && !android

package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"net/http"
	"strings"
	"time"
)

func (c *agyACPClient) maybeEmitAuthURL(raw string) {
	cleanURL, redir, st, ok := parseGoogleOAuthAuthorizationURL(raw)
	if !ok {
		return
	}
	c.mu.Lock()
	cb := c.onAuthURL
	if cb == nil {
		c.mu.Unlock()
		// Match T3 Code: non-interactive sessions immediately fail with sign-in required
		// rather than hanging on an unseen loopback OAuth listener.
		c.failAllPending(agySignInRequiredErr)
		go func() { _ = c.Close() }()
		return
	}
	already := c.emittedURLs[cleanURL]
	if !already {
		c.emittedURLs[cleanURL] = true
	}
	c.mu.Unlock()
	if !already {
		cb(cleanURL, redir, st)
	}
}

func (c *agyACPClient) readStderrLoop() {
	if c.pipes.Stderr == nil {
		return
	}
	defer func() { _ = c.pipes.Stderr.Close() }()
	scanner := bufio.NewScanner(c.pipes.Stderr)
	scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.Index(line, agySTDERRAuthMarker); idx >= 0 {
			c.maybeEmitAuthURL(line[idx+len(agySTDERRAuthMarker):])
			continue
		}
		if idx := strings.Index(line, agySTDOUTAuthPrefix); idx >= 0 {
			c.maybeEmitAuthURL(line[idx+len(agySTDOUTAuthPrefix):])
		}
		if c.stderrTail != nil {
			_, _ = c.stderrTail.Write([]byte(line + "\n"))
		}
	}
}

func (c *agyACPClient) runNotifLoop() {
	defer close(c.notifQueue.notifDone)
	for item := range c.notifQueue.notifCh {
		if item.syncCh != nil {
			close(item.syncCh)
			continue
		}
		if c.onSessionUpdate != nil {
			c.onSessionUpdate(item.notif)
		}
	}
}

func (c *agyACPClient) enqueueNotif(item agyNotifQueueItem) bool {
	c.notifQueue.notifMu.Lock()
	if c.notifQueue.notifClosed {
		c.notifQueue.notifMu.Unlock()
		return false
	}
	c.notifQueue.notifCh <- item
	c.notifQueue.notifMu.Unlock()
	return true
}

// FlushNotifs waits until every session/update queued before this call has been processed
// by runNotifLoop. Used to strictly fence session/load history replay and session/prompt teardown.
func (c *agyACPClient) FlushNotifs() {
	if c == nil {
		return
	}
	ch := make(chan struct{})
	if !c.enqueueNotif(agyNotifQueueItem{syncCh: ch}) {
		return
	}
	select {
	case <-ch:
	case <-c.notifQueue.notifDone:
	}
}

func (c *agyACPClient) readStdoutLoop() {
	var exitErr error
	defer func() {
		c.notifQueue.notifMu.Lock()
		c.notifQueue.notifClosed = true
		close(c.notifQueue.notifCh)
		c.notifQueue.notifMu.Unlock()
		<-c.notifQueue.notifDone
		c.failAllPending(exitErr)
		if c.pipes.Wait != nil {
			_ = c.pipes.Wait()
		}
		if c.releaseLease != nil {
			c.releaseLease()
		}
		close(c.notifQueue.doneCh)
		if c.onDisconnected != nil {
			c.onDisconnected(exitErr)
		}
	}()

	if c.pipes.Stdout == nil {
		exitErr = io.EOF
		return
	}
	reader := bufio.NewReaderSize(c.pipes.Stdout, 64*1024)
	for {
		lineBytes, err := readBoundedLine(reader, agyMaxJSONRPCLine)
		if len(lineBytes) > 0 {
			c.handleStdoutLine(bytes.TrimSpace(lineBytes))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				exitErr = io.EOF
			} else {
				exitErr = err
			}
			return
		}
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	return agentsvc.ReadBoundedLine(r, maxBytes, "antigravity ACP message")
}

func (c *agyACPClient) handleStdoutLine(line []byte) {
	if len(line) == 0 {
		return
	}
	if bytes.HasPrefix(line, []byte(agySTDOUTAuthPrefix)) {
		c.maybeEmitAuthURL(string(line[len(agySTDOUTAuthPrefix):]))
		return
	}
	if line[0] != '{' {
		if idx := bytes.Index(line, []byte(agySTDOUTAuthPrefix)); idx >= 0 {
			c.maybeEmitAuthURL(string(line[idx+len(agySTDOUTAuthPrefix):]))
		}
		return
	}
	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Method  string          `json:"method,omitempty"`
		Params  json.RawMessage `json:"params,omitempty"`
		Result  json.RawMessage `json:"result,omitempty"`
		Error   *agyRPCError    `json:"error,omitempty"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return
	}

	hasID := len(env.ID) > 0 && string(env.ID) != "null"
	switch {
	case env.Method != "" && hasID:
		go c.handleInboundRequest(env.ID, env.Method, env.Params)
	case env.Method != "":
		if env.Method == "session/update" && len(env.Params) > 0 {
			var notif agySessionNotification
			if json.Unmarshal(env.Params, &notif) == nil && notif.SessionID != "" {
				c.enqueueNotif(agyNotifQueueItem{notif: notif})
			}
		}
	case hasID:
		var numID int64
		if err := json.Unmarshal(env.ID, &numID); err != nil {
			return
		}
		c.mu.Lock()
		pend := c.pending[numID]
		delete(c.pending, numID)
		c.mu.Unlock()
		if pend != nil {
			var callErr error
			if env.Error != nil {
				callErr = env.Error
			}
			pend.ch <- agyCallReply{result: env.Result, err: callErr}
		}
	}
}

func (c *agyACPClient) handleInboundRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "session/request_permission":
		if c.onPermission == nil {
			_ = c.writeResponse(rawID, map[string]any{
				"outcome": map[string]any{"outcome": "cancelled"},
			}, nil)
			return
		}
		var req agyPermissionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &agyRPCError{Code: -32602, Message: err.Error()})
			return
		}
		res, err := c.onPermission(c.reqCtx, req)
		if err != nil {
			_ = c.writeResponse(rawID, map[string]any{
				"outcome": map[string]any{"outcome": "cancelled"},
			}, nil)
			return
		}
		_ = c.writeResponse(rawID, res, nil)

	case "elicitation/create", "session/elicitation", "_session/elicitation":
		wrapLegacy := method != "elicitation/create"
		wrapElicitation := func(val any) any {
			if wrapLegacy {
				return map[string]any{"action": val}
			}
			return val
		}
		if c.onElicitation == nil {
			_ = c.writeResponse(rawID, wrapElicitation(map[string]any{"action": "decline"}), nil)
			return
		}
		var req agyElicitationRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &agyRPCError{Code: -32602, Message: err.Error()})
			return
		}
		res, err := c.onElicitation(c.reqCtx, req)
		if err != nil {
			_ = c.writeResponse(rawID, wrapElicitation(map[string]any{"action": "cancel"}), nil)
			return
		}
		_ = c.writeResponse(rawID, wrapElicitation(res), nil)

	case "fs/read_text_file":
		if c.onReadTextFile == nil {
			_ = c.writeResponse(rawID, nil, &agyRPCError{Code: -32601, Message: "fs/read_text_file is disabled"})
			return
		}
		var req agyReadTextFileRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &agyRPCError{Code: -32602, Message: err.Error()})
			return
		}
		res, err := c.onReadTextFile(c.reqCtx, req)
		if err != nil {
			var rpcErr *agyRPCError
			if errors.As(err, &rpcErr) && rpcErr != nil {
				_ = c.writeResponse(rawID, nil, rpcErr)
			} else {
				_ = c.writeResponse(rawID, nil, &agyRPCError{Code: -32602, Message: err.Error()})
			}
			return
		}
		_ = c.writeResponse(rawID, res, nil)

	default:
		_ = c.writeResponse(rawID, nil, &agyRPCError{
			Code:    -32601,
			Message: "unsupported client method: " + method,
		})
	}
}

func (c *agyACPClient) writeResponse(rawID json.RawMessage, result any, rpcErr *agyRPCError) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
	}
	if rpcErr != nil {
		msg["error"] = rpcErr
	} else {
		msg["result"] = result
	}
	return c.writeJSONLine(msg)
}

func (c *agyACPClient) writeJSONLine(msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.pipes.Stdin == nil {
		return io.ErrClosedPipe
	}
	_, err = c.pipes.Stdin.Write(raw)
	return err
}

func (c *agyACPClient) Call(ctx context.Context, method string, params any, out any) error {
	return c.CallWithWritten(ctx, method, params, out, nil)
}

func (c *agyACPClient) CallWithWritten(ctx context.Context, method string, params any, out any, onWritten func()) error {
	id := c.nextID.Add(1)
	pend := &agyPendingCall{ch: make(chan agyCallReply, 1)}

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("antigravity ACP connection closed")
		}
		return err
	}
	c.pending[id] = pend
	c.mu.Unlock()

	if params == nil {
		params = map[string]any{}
	}
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := c.writeJSONLine(req); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	if onWritten != nil {
		onWritten()
	}

	select {
	case reply := <-pend.ch:
		if reply.err != nil {
			return reply.err
		}
		if out != nil && len(reply.result) > 0 {
			return json.Unmarshal(reply.result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *agyACPClient) Notify(method string, params any) error {
	if params == nil {
		params = map[string]any{}
	}
	return c.writeJSONLine(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

type agyAuthenticateResult struct {
	Meta *struct {
		Antigravity *struct {
			Tier *struct {
				Name string `json:"name"`
				ID   string `json:"id"`
			} `json:"tier,omitempty"`
		} `json:"antigravity,omitempty"`
	} `json:"_meta,omitempty"`
}

func (r agyAuthenticateResult) TierName() string {
	if r.Meta != nil && r.Meta.Antigravity != nil && r.Meta.Antigravity.Tier != nil {
		return strings.TrimSpace(r.Meta.Antigravity.Tier.Name)
	}
	return ""
}

func (c *agyACPClient) AuthenticateWithInfo(ctx context.Context, methodID string) (agyAuthenticateResult, error) {
	var res agyAuthenticateResult
	err := c.Call(ctx, "authenticate", map[string]any{
		"methodId": agentproto.NormalizeAntigravityAuthMethod(methodID),
	}, &res)
	return res, err
}

func (c *agyACPClient) Authenticate(ctx context.Context, methodID string) error {
	_, err := c.AuthenticateWithInfo(ctx, methodID)
	return err
}

func (c *agyACPClient) Logout(ctx context.Context) error {
	method := "logout"
	if c.isV2Wire {
		method = "auth/logout"
	}
	return c.Call(ctx, method, map[string]any{}, nil)
}

func serializeAntigravityMCPServer(srv agentproto.AntigravityMCPServer, isV2Wire bool) (map[string]any, bool) {
	name := strings.TrimSpace(srv.Name)
	if name == "" {
		return nil, false
	}
	kind := strings.ToLower(strings.TrimSpace(srv.Type))
	if kind == "" {
		switch {
		case strings.TrimSpace(srv.ServerID) != "":
			kind = "acp"
		case strings.TrimSpace(srv.URL) != "":
			kind = "http"
		default:
			kind = "stdio"
		}
	}
	out := map[string]any{"name": name}
	switch kind {
	case "acp":
		sid := strings.TrimSpace(srv.ServerID)
		if sid == "" {
			sid = name
		}
		out["type"] = "acp"
		out["serverId"] = sid
	case "http", "sse":
		u := strings.TrimSpace(srv.URL)
		if u == "" {
			return nil, false
		}
		out["type"] = kind
		out["url"] = u
		headers := make([]map[string]string, 0, len(srv.Headers))
		for _, h := range srv.Headers {
			if strings.TrimSpace(h.Name) != "" {
				headers = append(headers, map[string]string{"name": h.Name, "value": h.Value})
			}
		}
		out["headers"] = headers
	default:
		cmd := strings.TrimSpace(srv.Command)
		if cmd == "" {
			return nil, false
		}
		// Match effect-acp toV2McpServer: omit "type" on ACP v1 stdio servers, include "type":"stdio" on v2.
		if isV2Wire {
			out["type"] = "stdio"
		}
		out["command"] = cmd
		args := srv.Args
		if args == nil {
			args = []string{}
		}
		out["args"] = args
		envEntries := make([]map[string]string, 0, len(srv.Env))
		for _, e := range srv.Env {
			if strings.TrimSpace(e.Name) != "" {
				envEntries = append(envEntries, map[string]string{"name": e.Name, "value": e.Value})
			}
		}
		out["env"] = envEntries
	}
	if len(srv.Meta) > 0 {
		out["_meta"] = srv.Meta
	}
	return out, true
}

// selectAntigravitySessionMCPServers mirrors T3 Code AcpSessionRuntime.sessionMcpServers:
// 1) ACP transport if agent advertises mcpCapabilities.acp and acpServers exist
// 2) HTTP transport if agent advertises mcpCapabilities.http, MCPOverHTTP is enabled, and httpServers exist
// 3) Stdio fallback otherwise (or empty [] when no servers are configured).
func selectAntigravitySessionMCPServers(initRes agyInitResult, cfg agentproto.AntigravitySessionMCPConfig, isV2Wire bool) []map[string]any {
	var chosen []agentproto.AntigravityMCPServer
	caps := initRes.AgentCapabilities.MCPCapabilities
	switch {
	case caps.ACP && len(cfg.ACPServers) > 0:
		chosen = cfg.ACPServers
	case caps.HTTP && cfg.MCPOverHTTP && len(cfg.HTTPServers) > 0:
		chosen = cfg.HTTPServers
	default:
		chosen = cfg.StdioServers
	}
	out := make([]map[string]any, 0, len(chosen))
	for _, srv := range chosen {
		if wire, ok := serializeAntigravityMCPServer(srv, isV2Wire); ok {
			out = append(out, wire)
		}
	}
	return out
}

func (c *agyACPClient) SessionNew(ctx context.Context, cwd string, additionalDirs []string, mcpServers []map[string]any, meta map[string]any) (agySessionResult, error) {
	if mcpServers == nil {
		mcpServers = []map[string]any{}
	}
	params := map[string]any{
		"cwd":        cwd,
		"mcpServers": mcpServers,
	}
	if len(additionalDirs) > 0 {
		params["additionalDirectories"] = additionalDirs
	}
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	var res agySessionResult
	err := c.Call(ctx, "session/new", params, &res)
	return res, err
}

func (c *agyACPClient) SessionResume(ctx context.Context, sessionID, cwd string, additionalDirs []string, mcpServers []map[string]any, meta map[string]any) (agySessionResult, error) {
	if mcpServers == nil {
		mcpServers = []map[string]any{}
	}
	params := map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": mcpServers,
	}
	if len(additionalDirs) > 0 {
		params["additionalDirectories"] = additionalDirs
	}
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	method := "session/resume"
	if c.initRes.AgentCapabilities.SessionCapabilities.Resume == nil && c.initRes.AgentCapabilities.LoadSession {
		method = "session/load"
	}
	var res agySessionResult
	err := c.Call(ctx, method, params, &res)
	if res.SessionID == "" {
		res.SessionID = sessionID
	}
	return res, err
}

func isAntigravityMethodNotFound(err error) bool {
	var rpcErr *agyRPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		if rpcErr.Code == -32601 {
			return true
		}
		lower := strings.ToLower(rpcErr.Message)
		return strings.Contains(lower, "method not found") || strings.Contains(lower, "unsupported")
	}
	return false
}

func (c *agyACPClient) SupportsFork() bool {
	if c == nil {
		return false
	}
	return c.initRes.AgentCapabilities.SessionCapabilities.Fork != nil
}

func (c *agyACPClient) SessionFork(ctx context.Context, sessionID, cwd string, additionalDirs []string, mcpServers []map[string]any, meta map[string]any) (agySessionResult, error) {
	if !c.SupportsFork() {
		return agySessionResult{}, agentsvc.ErrUnsupportedCapability
	}
	if mcpServers == nil {
		mcpServers = []map[string]any{}
	}
	params := map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": mcpServers,
	}
	if len(additionalDirs) > 0 {
		params["additionalDirectories"] = additionalDirs
	}
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	var res agySessionResult
	err := c.Call(ctx, "session/fork", params, &res)
	if err != nil {
		if isAntigravityMethodNotFound(err) {
			return agySessionResult{}, agentsvc.ErrUnsupportedCapability
		}
		return agySessionResult{}, err
	}
	return res, nil
}

func (c *agyACPClient) SessionClose(ctx context.Context, sessionID string) error {
	return c.Call(ctx, "session/close", map[string]any{"sessionId": sessionID}, nil)
}

func (c *agyACPClient) SessionSetModel(ctx context.Context, sessionID, modelID string) (agySetConfigResult, error) {
	var res agySetConfigResult
	err := c.Call(ctx, "session/set_model", map[string]any{
		"sessionId": sessionID,
		"modelId":   modelID,
	}, &res)
	return res, err
}

func (c *agyACPClient) SessionSetConfigOption(ctx context.Context, sessionID, configID, value string) (agySetConfigResult, error) {
	var res agySetConfigResult
	err := c.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  configID,
		"value":     value,
	}, &res)
	return res, err
}

func (c *agyACPClient) SessionSetMode(ctx context.Context, sessionID, modeID string) error {
	return c.Call(ctx, "session/set_mode", map[string]any{
		"sessionId": sessionID,
		"modeId":    modeID,
	}, nil)
}

func (c *agyACPClient) SessionPrompt(ctx context.Context, sessionID string, blocks []map[string]any) (agyPromptResult, error) {
	return c.SessionPromptWithQueued(ctx, sessionID, blocks, nil)
}

func (c *agyACPClient) SessionPromptWithQueued(ctx context.Context, sessionID string, blocks []map[string]any, onQueued func()) (agyPromptResult, error) {
	var res agyPromptResult
	err := c.CallWithWritten(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}, &res, onQueued)
	return res, err
}

func (c *agyACPClient) SessionCancel(sessionID string) error {
	return c.Notify("session/cancel", map[string]any{"sessionId": sessionID})
}

func (c *agyACPClient) failAllPending(err error) {
	if err == nil || errors.Is(err, io.EOF) {
		stderrMsg := ""
		if c.stderrTail != nil {
			stderrMsg = strings.TrimSpace(c.stderrTail.Tail())
		}
		if stderrMsg != "" {
			err = fmt.Errorf("antigravity ACP exited: %s", firstLineText(stderrMsg))
		} else {
			err = errors.New("antigravity ACP connection closed")
		}
	}
	c.mu.Lock()
	c.closed = true
	c.closeErr = err
	pending := c.pending
	c.pending = make(map[int64]*agyPendingCall)
	c.mu.Unlock()

	c.reqCancel()
	for _, p := range pending {
		p.ch <- agyCallReply{err: err}
	}
}

func (c *agyACPClient) isClosed() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *agyACPClient) Close() error {
	c.mu.Lock()
	alreadyClosed := c.closed
	c.closed = true
	if c.closeErr == nil {
		c.closeErr = errors.New("antigravity ACP client closed")
	}
	c.mu.Unlock()

	c.reqCancel()
	c.writeMu.Lock()
	if c.pipes.Stdin != nil {
		_ = c.pipes.Stdin.Close()
	}
	c.writeMu.Unlock()

	if !alreadyClosed {
		select {
		case <-c.notifQueue.doneCh:
			return nil
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if c.pipes.Kill != nil {
		_ = c.pipes.Kill()
	}
	select {
	case <-c.notifQueue.doneCh:
	case <-time.After(2 * time.Second):
	}
	return nil
}

func firstLineText(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(ln); trimmed != "" {
			if len(trimmed) > 240 {
				return trimmed[:240] + "…"
			}
			return trimmed
		}
	}
	return ""
}

func performAntigravityLoopbackCallback(ctx context.Context, validatedURL string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Match T3 Code: send the one-shot loopback callback with no proxy, no redirect following, and no keep-alive.
	transport := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, validatedURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contact local OAuth callback listener: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("local OAuth callback returned HTTP %d", resp.StatusCode)
	}
	return nil
}
