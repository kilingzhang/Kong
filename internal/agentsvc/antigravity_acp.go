//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"time"
)

const (
	agySTDOUTAuthPrefix = "Open the following link to authenticate the ACP server:"
	agySTDERRAuthMarker = "__KONG_AGY_AUTH_URL__"
	agyMaxJSONRPCLine   = 16 * 1024 * 1024
)

type agyRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *agyRPCError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return fmt.Sprintf("ACP error %d", e.Code)
}

func isAntigravityAuthRequiredError(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *agyRPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		if rpcErr.Code == -32000 {
			return true
		}
		lower := strings.ToLower(rpcErr.Message)
		if strings.Contains(lower, "authentication required") ||
			strings.Contains(lower, "not authenticated") ||
			strings.Contains(lower, "unauthenticated") ||
			strings.Contains(lower, "sign in") {
			return true
		}
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "authentication required") ||
		strings.Contains(lower, "not authenticated") ||
		strings.Contains(lower, "oauth token")
}

type agyInitResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession        bool `json:"loadSession"`
		PromptCapabilities struct {
			Image           bool `json:"image"`
			Audio           bool `json:"audio"`
			EmbeddedContext bool `json:"embeddedContext"`
		} `json:"promptCapabilities"`
		SessionCapabilities struct {
			Resume map[string]any `json:"resume"`
			List   map[string]any `json:"list"`
		} `json:"sessionCapabilities"`
		Meta map[string]any `json:"_meta"`
	} `json:"agentCapabilities"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
	AuthMethods []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"authMethods"`
}

type agyConfigChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type agyConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue string          `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

func (o agyConfigOption) choices() []agyConfigChoice {
	if len(o.Options) == 0 {
		return nil
	}
	var rawEntries []map[string]json.RawMessage
	if err := json.Unmarshal(o.Options, &rawEntries); err != nil {
		return nil
	}
	var out []agyConfigChoice
	for _, entry := range rawEntries {
		if _, hasVal := entry["value"]; hasVal {
			var c agyConfigChoice
			b, _ := json.Marshal(entry)
			if json.Unmarshal(b, &c) == nil && strings.TrimSpace(c.Value) != "" {
				out = append(out, c)
			}
			continue
		}
		if nestedRaw, hasNested := entry["options"]; hasNested {
			var nested []agyConfigChoice
			if json.Unmarshal(nestedRaw, &nested) == nil {
				for _, c := range nested {
					if strings.TrimSpace(c.Value) != "" {
						out = append(out, c)
					}
				}
			}
		}
	}
	return out
}

type agySessionResult struct {
	SessionID     string            `json:"sessionId"`
	ConfigOptions []agyConfigOption `json:"configOptions,omitempty"`
	Modes         *struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"availableModes"`
	} `json:"modes,omitempty"`
}

type agySetConfigResult struct {
	ConfigOptions []agyConfigOption `json:"configOptions,omitempty"`
}

type agyPromptResult struct {
	StopReason string `json:"stopReason"`
}

type agySessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type agyPermissionOption struct {
	OptionID string         `json:"optionId"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

type agyPermissionRequest struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string          `json:"toolCallId"`
		Title      string          `json:"title,omitempty"`
		Kind       string          `json:"kind,omitempty"`
		Status     string          `json:"status,omitempty"`
		RawInput   json.RawMessage `json:"rawInput,omitempty"`
		Content    json.RawMessage `json:"content,omitempty"`
		Locations  []struct {
			Path string `json:"path"`
			Line *int   `json:"line,omitempty"`
		} `json:"locations,omitempty"`
	} `json:"toolCall"`
	Options []agyPermissionOption `json:"options"`
}

type agyElicitationRequest struct {
	SessionID       string          `json:"sessionId,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Message         string          `json:"message"`
	ElicitationID   string          `json:"elicitationId,omitempty"`
	URL             string          `json:"url,omitempty"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
	Meta            map[string]any  `json:"_meta,omitempty"`
}

type agyACPClientOptions struct {
	Spec            AntigravitySpawnSpec
	ClientVersion   string
	RuntimeVersion  string
	ReleaseLease    func()
	ConnFactory     AntigravityConnFactory
	OnAuthURL       func(authURL, redirectURI, state string)
	OnSessionUpdate func(agySessionNotification)
	OnPermission    func(ctx context.Context, req agyPermissionRequest) (any, error)
	OnElicitation   func(ctx context.Context, req agyElicitationRequest) (any, error)
	OnDisconnected  func(err error)
}

type agyPendingCall struct {
	ch chan agyCallReply
}

type agyCallReply struct {
	result json.RawMessage
	err    error
}

type agyACPClient struct {
	spec           AntigravitySpawnSpec
	pipes          AntigravityStdioPipes
	releaseLease   func()
	stderrTail     *stderrTail
	initRes        agyInitResult
	binaryPath     string
	runtimeVersion string

	writeMu sync.Mutex

	mu          sync.Mutex
	closed      bool
	closeErr    error
	nextID      atomic.Int64
	pending     map[int64]*agyPendingCall
	emittedURLs map[string]bool
	reqCtx      context.Context
	reqCancel   context.CancelFunc

	notifCh   chan agySessionNotification
	notifDone chan struct{}
	doneCh    chan struct{}

	onAuthURL       func(authURL, redirectURI, state string)
	onSessionUpdate func(agySessionNotification)
	onPermission    func(ctx context.Context, req agyPermissionRequest) (any, error)
	onElicitation   func(ctx context.Context, req agyElicitationRequest) (any, error)
	onDisconnected  func(err error)
}

func startAntigravityACPClient(ctx context.Context, opts agyACPClientOptions) (*agyACPClient, error) {
	var pipes AntigravityStdioPipes
	var err error
	if opts.ConnFactory != nil {
		pipes, err = opts.ConnFactory(ctx, opts.Spec)
	} else {
		pipes, err = spawnAntigravityStdioProcess(opts.Spec)
	}
	if err != nil {
		if opts.ReleaseLease != nil {
			opts.ReleaseLease()
		}
		return nil, err
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	c := &agyACPClient{
		spec:            opts.Spec,
		pipes:           pipes,
		releaseLease:    opts.ReleaseLease,
		stderrTail:      newStderrTail(16 * 1024),
		binaryPath:      opts.Spec.ExecutablePath,
		runtimeVersion:  strings.TrimSpace(opts.RuntimeVersion),
		pending:         make(map[int64]*agyPendingCall),
		emittedURLs:     make(map[string]bool),
		reqCtx:          reqCtx,
		reqCancel:       reqCancel,
		notifCh:         make(chan agySessionNotification, 512),
		notifDone:       make(chan struct{}),
		doneCh:          make(chan struct{}),
		onAuthURL:       opts.OnAuthURL,
		onSessionUpdate: opts.OnSessionUpdate,
		onPermission:    opts.OnPermission,
		onElicitation:   opts.OnElicitation,
		onDisconnected:  opts.OnDisconnected,
	}

	go c.runNotifLoop()
	go c.readStderrLoop()
	go c.readStdoutLoop()

	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	clientInfo := antigravityClientInfoForVersion(c.runtimeVersion, opts.ClientVersion)
	initParams := map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]any{
				"readTextFile":  false,
				"writeTextFile": false,
			},
			"terminal": false,
			"elicitation": map[string]any{
				"form": map[string]any{},
				"url":  map[string]any{},
			},
		},
		"clientInfo": clientInfo,
	}
	var initRes agyInitResult
	if err := c.Call(initCtx, "initialize", initParams, &initRes); err != nil {
		stderrMsg := strings.TrimSpace(c.stderrTail.Tail())
		_ = c.Close()
		if stderrMsg != "" {
			return nil, fmt.Errorf("antigravity ACP initialize failed: %w (%s)", err, firstLineText(stderrMsg))
		}
		return nil, fmt.Errorf("antigravity ACP initialize failed: %w", err)
	}
	c.initRes = initRes
	if v := normalizeAntigravityVersionString(initRes.AgentInfo.Version); v != "" {
		c.runtimeVersion = v
	} else if pipes.ServerVersion != "" {
		c.runtimeVersion = pipes.ServerVersion
	}
	return c, nil
}

func spawnAntigravityStdioProcess(spec AntigravitySpawnSpec) (AntigravityStdioPipes, error) {
	cmd := exec.Command(spec.ExecutablePath, spec.Args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	cmd.Env = spec.Env
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return AntigravityStdioPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return AntigravityStdioPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return AntigravityStdioPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return AntigravityStdioPipes{}, err
	}
	return AntigravityStdioPipes{
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   cmd.Wait,
		Kill: func() error {
			if cmd.Process != nil {
				return cmd.Process.Kill()
			}
			return nil
		},
	}, nil
}

func antigravityClientInfoForVersion(runtimeVer, clientVer string) map[string]any {
	if strings.TrimSpace(clientVer) == "" {
		clientVer = "0.2.9"
	}
	norm := normalizeAntigravityVersionString(runtimeVer)
	if norm != "" && compareSemverStrings(norm, "1.5.1") < 0 {
		return map[string]any{
			"name":    "zed",
			"version": "0.0.0",
		}
	}
	return map[string]any{
		"name":    "kong",
		"title":   "Kong",
		"version": clientVer,
	}
}

func writeAntigravityBrowserCaptureScript(tmpDir string) (string, error) {
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		p := filepath.Join(tmpDir, "kong-agy-browser.cmd")
		content := "@echo off\r\necho " + agySTDERRAuthMarker + "%~1 1>&2\r\nexit /b 0\r\n"
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			return "", err
		}
		return p, nil
	}
	p := filepath.Join(tmpDir, "kong-agy-browser.sh")
	content := "#!/bin/sh\nprintf '" + agySTDERRAuthMarker + "%s\\n' \"$1\" >&2\nexit 0\n"
	if err := os.WriteFile(p, []byte(content), 0700); err != nil {
		return "", err
	}
	return p, nil
}

func parseGoogleOAuthAuthorizationURL(raw string) (cleanURL, redirectURI, state string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "accounts.google.com") {
		return "", "", "", false
	}
	if u.Path != "/o/oauth2/v2/auth" && u.Path != "/o/oauth2/auth" {
		return "", "", "", false
	}
	q := u.Query()
	if q.Get("response_type") != "code" || strings.TrimSpace(q.Get("client_id")) == "" {
		return "", "", "", false
	}
	st := strings.TrimSpace(q.Get("state"))
	redir := strings.TrimSpace(q.Get("redirect_uri"))
	if st == "" || redir == "" {
		return "", "", "", false
	}
	ru, err := url.Parse(redir)
	if err != nil || ru.Scheme != "http" {
		return "", "", "", false
	}
	host := ru.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return "", "", "", false
	}
	if ru.Port() == "" {
		return "", "", "", false
	}
	return u.String(), redir, st, true
}

func validateAntigravityLoopbackCallbackURL(rawCallback, expectedRedirectURI, expectedState string) (string, error) {
	trimmed := strings.TrimSpace(rawCallback)
	if trimmed == "" {
		return "", errors.New("callback URL is required")
	}
	cb, err := url.Parse(trimmed)
	if err != nil || cb.Scheme != "http" {
		return "", errors.New("callback URL must start with http://127.0.0.1 or http://localhost")
	}
	cbHost := cb.Hostname()
	if cbHost != "127.0.0.1" && cbHost != "localhost" && cbHost != "::1" {
		return "", errors.New("callback URL must target the local loopback listener")
	}
	if cb.Port() == "" {
		return "", errors.New("callback URL is missing the local callback port")
	}
	q := cb.Query()
	if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
		return "", fmt.Errorf("Google OAuth returned error: %s", errParam)
	}
	if strings.TrimSpace(q.Get("code")) == "" {
		return "", errors.New("callback URL is missing the authorization code parameter")
	}
	gotState := strings.TrimSpace(q.Get("state"))
	if gotState == "" {
		return "", errors.New("callback URL is missing the OAuth state parameter")
	}
	if expectedState != "" && gotState != expectedState {
		return "", errors.New("callback URL state does not match the active sign-in flow")
	}
	if expectedRedirectURI != "" {
		if exp, pErr := url.Parse(expectedRedirectURI); pErr == nil {
			if cb.Port() != exp.Port() {
				return "", fmt.Errorf("callback URL port %s does not match active sign-in port %s", cb.Port(), exp.Port())
			}
			expPath := exp.Path
			if expPath == "" {
				expPath = "/"
			}
			cbPath := cb.Path
			if cbPath == "" {
				cbPath = "/"
			}
			if cbPath != expPath {
				return "", errors.New("callback URL path does not match the active sign-in redirect path")
			}
			// Normalize localhost -> 127.0.0.1 if the listener bound 127.0.0.1.
			cb.Host = net.JoinHostPort(exp.Hostname(), exp.Port())
		}
	}
	return cb.String(), nil
}

func (c *agyACPClient) maybeEmitAuthURL(raw string) {
	cleanURL, redir, st, ok := parseGoogleOAuthAuthorizationURL(raw)
	if !ok {
		return
	}
	c.mu.Lock()
	already := c.emittedURLs[cleanURL]
	if !already {
		c.emittedURLs[cleanURL] = true
	}
	cb := c.onAuthURL
	c.mu.Unlock()
	if !already && cb != nil {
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
	defer close(c.notifDone)
	for n := range c.notifCh {
		if c.onSessionUpdate != nil {
			c.onSessionUpdate(n)
		}
	}
}

func (c *agyACPClient) readStdoutLoop() {
	var exitErr error
	defer func() {
		close(c.notifCh)
		<-c.notifDone
		c.failAllPending(exitErr)
		if c.pipes.Wait != nil {
			_ = c.pipes.Wait()
		}
		if c.releaseLease != nil {
			c.releaseLease()
		}
		close(c.doneCh)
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
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return nil, errors.New("antigravity ACP message exceeded 16 MiB line limit")
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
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
				c.mu.Lock()
				closed := c.closed
				if !closed {
					select {
					case c.notifCh <- notif:
					default:
						// Preserve every update even under heavy bursts.
						go func(n agySessionNotification) {
							c.mu.Lock()
							if !c.closed {
								c.notifCh <- n
							}
							c.mu.Unlock()
						}(notif)
					}
				}
				c.mu.Unlock()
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

	case "elicitation/create":
		if c.onElicitation == nil {
			_ = c.writeResponse(rawID, map[string]any{"action": "decline"}, nil)
			return
		}
		var req agyElicitationRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &agyRPCError{Code: -32602, Message: err.Error()})
			return
		}
		res, err := c.onElicitation(c.reqCtx, req)
		if err != nil {
			_ = c.writeResponse(rawID, map[string]any{"action": "cancel"}, nil)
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

func (c *agyACPClient) Authenticate(ctx context.Context, methodID string) error {
	return c.Call(ctx, "authenticate", map[string]any{
		"methodId": NormalizeAntigravityAuthMethod(methodID),
	}, nil)
}

func (c *agyACPClient) Logout(ctx context.Context) error {
	return c.Call(ctx, "auth/logout", map[string]any{}, nil)
}

func (c *agyACPClient) SessionNew(ctx context.Context, cwd string, meta map[string]any) (agySessionResult, error) {
	params := map[string]any{
		"cwd":        cwd,
		"mcpServers": []any{},
	}
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	var res agySessionResult
	err := c.Call(ctx, "session/new", params, &res)
	return res, err
}

func (c *agyACPClient) SessionResume(ctx context.Context, sessionID, cwd string, meta map[string]any) (agySessionResult, error) {
	params := map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": []any{},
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

func (c *agyACPClient) SessionLoad(ctx context.Context, sessionID, cwd string, meta map[string]any) (agySessionResult, error) {
	params := map[string]any{
		"sessionId":  sessionID,
		"cwd":        cwd,
		"mcpServers": []any{},
	}
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	var res agySessionResult
	err := c.Call(ctx, "session/load", params, &res)
	if res.SessionID == "" {
		res.SessionID = sessionID
	}
	return res, err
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

func (c *agyACPClient) SessionPrompt(ctx context.Context, sessionID string, blocks []map[string]any) (agyPromptResult, error) {
	var res agyPromptResult
	err := c.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}, &res)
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
		case <-c.doneCh:
			return nil
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if c.pipes.Kill != nil {
		_ = c.pipes.Kill()
	}
	select {
	case <-c.doneCh:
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

	client := &http.Client{
		Timeout: 10 * time.Second,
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
	if resp.StatusCode >= 400 {
		return fmt.Errorf("local OAuth callback returned HTTP %d", resp.StatusCode)
	}
	return nil
}
