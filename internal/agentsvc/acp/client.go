//go:build !ios && !android

package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"kong/internal/agentsvc"
)

const (
	maxJSONRPCLineBytes  = 16 * 1024 * 1024
	defaultInitTimeout   = 30 * time.Second
	defaultRPCTimeout    = 30 * time.Second
	defaultClientVersion = "0.2.12"
)

// RPCError represents a JSON-RPC 2.0 error returned by an ACP server.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("ACP error %d", e.Code)
}

func isMethodNotFound(err error) bool {
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		if rpcErr.Code == -32601 {
			return true
		}
		lower := strings.ToLower(rpcErr.Message)
		return strings.Contains(lower, "method not found") || strings.Contains(lower, "unsupported")
	}
	return false
}

// SpawnSpec describes launching an ACP stdio process.
type SpawnSpec struct {
	Backend        string
	ExecutablePath string
	Args           []string
	Dir            string
	Env            []string
}

// StdioPipes abstracts an ACP child process or an in-memory test transport.
type StdioPipes = agentsvc.AntigravityStdioPipes

// TransportFactory overrides process spawning for deterministic tests.
type TransportFactory func(ctx context.Context, spec SpawnSpec) (StdioPipes, error)

type initResult struct {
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
			Fork   map[string]any `json:"fork"`
			List   map[string]any `json:"list"`
		} `json:"sessionCapabilities"`
		MCPCapabilities struct {
			HTTP bool `json:"http"`
			SSE  bool `json:"sse"`
		} `json:"mcpCapabilities"`
		Meta map[string]any `json:"_meta"`
	} `json:"agentCapabilities"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

type configChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type configOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue string          `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

func (o configOption) choices() []configChoice {
	if len(o.Options) == 0 {
		return nil
	}
	var rawEntries []map[string]json.RawMessage
	if err := json.Unmarshal(o.Options, &rawEntries); err != nil {
		return nil
	}
	var out []configChoice
	for _, entry := range rawEntries {
		if _, hasVal := entry["value"]; hasVal {
			var c configChoice
			b, _ := json.Marshal(entry)
			if json.Unmarshal(b, &c) == nil && strings.TrimSpace(c.Value) != "" {
				out = append(out, c)
			}
			continue
		}
		if nestedRaw, hasNested := entry["options"]; hasNested {
			var nested []configChoice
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

type sessionResult struct {
	SessionID     string         `json:"sessionId"`
	ConfigOptions []configOption `json:"configOptions,omitempty"`
	Models        *struct {
		CurrentModelID  string `json:"currentModelId"`
		AvailableModels []struct {
			ModelID     string `json:"modelId"`
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
		} `json:"availableModels"`
	} `json:"models,omitempty"`
	Modes *struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"availableModes"`
	} `json:"modes,omitempty"`
}

type setConfigResult struct {
	ConfigOptions []configOption `json:"configOptions,omitempty"`
}

type promptUsage struct {
	InputTokens       int64 `json:"inputTokens,omitempty"`
	OutputTokens      int64 `json:"outputTokens,omitempty"`
	CachedReadTokens  int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64 `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int64 `json:"thoughtTokens,omitempty"`
	TotalTokens       int64 `json:"totalTokens,omitempty"`
}

type promptResult struct {
	StopReason string       `json:"stopReason"`
	Usage      *promptUsage `json:"usage,omitempty"`
}

type sessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type permissionOption struct {
	OptionID string         `json:"optionId"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

type permissionRequest struct {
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
	Options []permissionOption `json:"options"`
}

type elicitationRequest struct {
	SessionID       string          `json:"sessionId,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Message         string          `json:"message"`
	ElicitationID   string          `json:"elicitationId,omitempty"`
	URL             string          `json:"url,omitempty"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
}

type clientOptions struct {
	Spec            SpawnSpec
	ClientVersion   string
	Factory         TransportFactory
	OnSessionUpdate func(sessionNotification)
	OnPermission    func(ctx context.Context, req permissionRequest) (any, error)
	OnElicitation   func(ctx context.Context, req elicitationRequest) (any, error)
	OnDisconnected  func(err error)
}

type pendingCall struct {
	ch chan callReply
}

type callReply struct {
	result json.RawMessage
	err    error
}

type stderrBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newStderrBuffer(maxBytes int) *stderrBuffer {
	if maxBytes <= 0 {
		maxBytes = 16 * 1024
	}
	return &stderrBuffer{max: maxBytes}
}

func (b *stderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *stderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

type notifQueueItem struct {
	notif   sessionNotification
	barrier chan struct{}
}

type notifQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []notifQueueItem
	closed bool
}

func newNotifQueue() *notifQueue {
	q := &notifQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *notifQueue) Enqueue(n sessionNotification) {
	q.mu.Lock()
	if !q.closed {
		q.items = append(q.items, notifQueueItem{notif: n})
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *notifQueue) Drain() {
	done := make(chan struct{})
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.items = append(q.items, notifQueueItem{barrier: done})
	q.cond.Signal()
	q.mu.Unlock()
	<-done
}

func (q *notifQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *notifQueue) Pop() (notifQueueItem, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.cond.Wait()
	}
	if len(q.items) == 0 {
		return notifQueueItem{}, false
	}
	item := q.items[0]
	q.items = q.items[1:]
	return item, true
}

type rpcClient struct {
	spec       SpawnSpec
	pipes      StdioPipes
	stderrTail *stderrBuffer
	initRes    initResult

	writeMu sync.Mutex

	mu        sync.Mutex
	closed    bool
	closeErr  error
	nextID    atomic.Int64
	pending   map[int64]*pendingCall
	reqCtx    context.Context
	reqCancel context.CancelFunc

	notifs    *notifQueue
	notifDone chan struct{}
	doneCh    chan struct{}

	onSessionUpdate func(sessionNotification)
	onPermission    func(ctx context.Context, req permissionRequest) (any, error)
	onElicitation   func(ctx context.Context, req elicitationRequest) (any, error)
	onDisconnected  func(err error)
}

func (c *rpcClient) SupportsFork() bool {
	if c == nil {
		return false
	}
	return c.initRes.AgentCapabilities.SessionCapabilities.Fork != nil
}

func startRPCClient(ctx context.Context, opts clientOptions) (*rpcClient, error) {
	var pipes StdioPipes
	var err error
	if opts.Factory != nil {
		pipes, err = opts.Factory(ctx, opts.Spec)
	} else {
		pipes, err = spawnStdioProcessGroup(opts.Spec)
	}
	if err != nil {
		return nil, err
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	c := &rpcClient{
		spec:            opts.Spec,
		pipes:           pipes,
		stderrTail:      newStderrBuffer(16 * 1024),
		pending:         make(map[int64]*pendingCall),
		reqCtx:          reqCtx,
		reqCancel:       reqCancel,
		notifs:          newNotifQueue(),
		notifDone:       make(chan struct{}),
		doneCh:          make(chan struct{}),
		onSessionUpdate: opts.OnSessionUpdate,
		onPermission:    opts.OnPermission,
		onElicitation:   opts.OnElicitation,
		onDisconnected:  opts.OnDisconnected,
	}

	go c.runNotifLoop()
	go c.readStderrLoop()
	go c.readStdoutLoop()

	initCtx, cancel := context.WithTimeout(ctx, defaultInitTimeout)
	defer cancel()

	clientVer := strings.TrimSpace(opts.ClientVersion)
	if clientVer == "" {
		clientVer = defaultClientVersion
	}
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
		"clientInfo": map[string]any{
			"name":    "kong",
			"title":   "Kong",
			"version": clientVer,
		},
	}

	var res initResult
	if err := c.Call(initCtx, "initialize", initParams, &res); err != nil {
		stderrMsg := c.stderrTail.String()
		_ = c.Close()
		if stderrMsg != "" {
			return nil, fmt.Errorf("ACP (%s) initialize failed: %w (%s)", opts.Spec.Backend, err, firstLine(stderrMsg))
		}
		return nil, fmt.Errorf("ACP (%s) initialize failed: %w", opts.Spec.Backend, err)
	}
	c.initRes = res
	return c, nil
}

func spawnStdioProcessGroup(spec SpawnSpec) (StdioPipes, error) {
	cmd := exec.Command(spec.ExecutablePath, spec.Args...)
	if strings.TrimSpace(spec.Dir) != "" {
		cmd.Dir = spec.Dir
	}
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	} else {
		cmd.Env = os.Environ()
	}
	// Place ACP subprocesses in their own process group so teardown reaps the entire tree.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return StdioPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return StdioPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return StdioPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return StdioPipes{}, err
	}
	pid := cmd.Process.Pid
	return StdioPipes{
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   cmd.Wait,
		Kill: func() error {
			if pid <= 1 {
				return nil
			}
			// Kill the entire process group first; escalate to SIGKILL after brief grace.
			_ = syscall.Kill(-pid, syscall.SIGTERM)
			time.Sleep(100 * time.Millisecond)
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			return nil
		},
	}, nil
}

func (c *rpcClient) readStderrLoop() {
	if c.pipes.Stderr == nil {
		return
	}
	defer func() { _ = c.pipes.Stderr.Close() }()
	scanner := bufio.NewScanner(c.pipes.Stderr)
	scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
	for scanner.Scan() {
		_, _ = c.stderrTail.Write([]byte(scanner.Text() + "\n"))
	}
}

func (c *rpcClient) runNotifLoop() {
	defer close(c.notifDone)
	for {
		item, ok := c.notifs.Pop()
		if !ok {
			return
		}
		if item.barrier != nil {
			close(item.barrier)
			continue
		}
		if c.onSessionUpdate != nil {
			c.onSessionUpdate(item.notif)
		}
	}
}

func (c *rpcClient) DrainNotifications() {
	if c.notifs != nil {
		c.notifs.Drain()
	}
}

func (c *rpcClient) readStdoutLoop() {
	var exitErr error
	defer func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()

		c.notifs.Close()
		<-c.notifDone
		c.failAllPending(exitErr)
		if c.pipes.Wait != nil {
			_ = c.pipes.Wait()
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
		lineBytes, err := readBoundedLine(reader, maxJSONRPCLineBytes)
		if len(lineBytes) > 0 {
			c.handleStdoutLine(bytes.TrimSpace(lineBytes))
		}
		if err != nil {
			exitErr = err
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
				return nil, errors.New("ACP JSON-RPC message exceeded 16 MiB line limit")
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
}

func (c *rpcClient) handleStdoutLine(line []byte) {
	if len(line) == 0 || line[0] != '{' {
		return
	}
	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Method  string          `json:"method,omitempty"`
		Params  json.RawMessage `json:"params,omitempty"`
		Result  json.RawMessage `json:"result,omitempty"`
		Error   *RPCError       `json:"error,omitempty"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return
	}

	hasID := len(env.ID) > 0 && strings.TrimSpace(string(env.ID)) != "null"
	switch {
	case env.Method != "" && hasID:
		go c.handleInboundRequest(env.ID, env.Method, env.Params)
	case env.Method != "":
		if env.Method == "session/update" && len(env.Params) > 0 {
			var notif sessionNotification
			if json.Unmarshal(env.Params, &notif) == nil && notif.SessionID != "" {
				c.enqueueNotif(notif)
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
			pend.ch <- callReply{result: env.Result, err: callErr}
		}
	}
}

func (c *rpcClient) enqueueNotif(notif sessionNotification) {
	c.notifs.Enqueue(notif)
}

func (c *rpcClient) handleInboundRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "session/request_permission":
		if c.onPermission == nil {
			_ = c.writeResponse(rawID, map[string]any{
				"outcome": map[string]any{"outcome": "cancelled"},
			}, nil)
			return
		}
		var req permissionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &RPCError{Code: -32602, Message: err.Error()})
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
		var req elicitationRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &RPCError{Code: -32602, Message: err.Error()})
			return
		}
		res, err := c.onElicitation(c.reqCtx, req)
		if err != nil {
			_ = c.writeResponse(rawID, map[string]any{"action": "cancel"}, nil)
			return
		}
		_ = c.writeResponse(rawID, res, nil)

	default:
		_ = c.writeResponse(rawID, nil, &RPCError{
			Code:    -32601,
			Message: "unsupported client method: " + method,
		})
	}
}

func (c *rpcClient) writeResponse(rawID json.RawMessage, result any, rpcErr *RPCError) error {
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

func (c *rpcClient) writeJSONLine(msg any) error {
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

func (c *rpcClient) Call(ctx context.Context, method string, params any, out any) error {
	return c.callWithSentHook(ctx, method, params, out, nil)
}

func (c *rpcClient) callWithSentHook(ctx context.Context, method string, params any, out any, onSent func()) error {
	id := c.nextID.Add(1)
	pend := &pendingCall{ch: make(chan callReply, 1)}

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("ACP connection closed")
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
	if onSent != nil {
		onSent()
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

func (c *rpcClient) Notify(method string, params any) error {
	if params == nil {
		params = map[string]any{}
	}
	return c.writeJSONLine(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *rpcClient) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed
}

func (c *rpcClient) failAllPending(err error) {
	if err == nil || errors.Is(err, io.EOF) {
		stderrMsg := c.stderrTail.String()
		if stderrMsg != "" {
			err = fmt.Errorf("ACP exited: %s", firstLine(stderrMsg))
		} else {
			err = errors.New("ACP connection closed")
		}
	}
	c.mu.Lock()
	c.closed = true
	if c.closeErr == nil {
		c.closeErr = err
	}
	pending := c.pending
	c.pending = make(map[int64]*pendingCall)
	c.mu.Unlock()

	c.reqCancel()
	for _, p := range pending {
		p.ch <- callReply{err: err}
	}
}

func (c *rpcClient) Close() error {
	c.mu.Lock()
	alreadyClosed := c.closed
	c.closed = true
	if c.closeErr == nil {
		c.closeErr = errors.New("ACP client closed")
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
		case <-time.After(1 * time.Second):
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

func firstLine(s string) string {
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
