package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/kilingzhang/acp-sdk-go/protocol"
	"github.com/kilingzhang/acp-sdk-go/transport"
)

// ClientOptions configures spawning and wiring an ACP JSON-RPC 2.0 stdio client.
type ClientOptions struct {
	Spec              transport.SpawnSpec
	Factory           transport.Factory
	WrapWait          func(pid int, wait func() error) func() error
	ClientName        string
	ClientTitle       string
	ClientVersion     string
	InitTimeout       time.Duration
	RPCTimeout        time.Duration
	OnUpdate          func(protocol.SessionUpdateEvent)
	OnRawNotification func(protocol.SessionNotification)
	OnPermission      func(ctx context.Context, req protocol.PermissionRequest) (any, error)
	OnElicitation     func(ctx context.Context, req protocol.ElicitationRequest) (any, error)
	OnDisconnected    func(err error)
	OnDecodeError     func(method string, err error)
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
		tail := b.buf[len(b.buf)-b.max:]
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
		b.buf = append([]byte(nil), tail...)
	}
	return len(p), nil
}

func (b *stderrBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

type notifQueueItem struct {
	notif   protocol.SessionNotification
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

func (q *notifQueue) Enqueue(n protocol.SessionNotification) {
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

// Client manages a persistent bidirectional ACP stdio JSON-RPC 2.0 connection.
type Client struct {
	spec       transport.SpawnSpec
	pipes      transport.StdioPipes
	stderrTail *stderrBuffer
	initRes    protocol.InitializeResult
	rpcTimeout time.Duration

	writeMu sync.Mutex

	mu        sync.Mutex
	closed    bool
	closeErr  error
	nextID    atomic.Int64
	pending   map[int64]*pendingCall
	reqCtx    context.Context
	reqCancel context.CancelFunc
	subs      map[uint64]chan protocol.SessionUpdateEvent
	subSeq    uint64

	notifs    *notifQueue
	notifDone chan struct{}
	doneCh    chan struct{}

	onUpdate          func(protocol.SessionUpdateEvent)
	onRawNotification func(protocol.SessionNotification)
	onPermission      func(ctx context.Context, req protocol.PermissionRequest) (any, error)
	onElicitation     func(ctx context.Context, req protocol.ElicitationRequest) (any, error)
	onDisconnected    func(err error)
	onDecodeError     func(method string, err error)
}

// StartClient launches spec (or uses opts.Factory) and performs the ACP `initialize` handshake.
func StartClient(ctx context.Context, opts ClientOptions) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		pipes transport.StdioPipes
		err   error
	)
	if opts.Factory != nil {
		pipes, err = opts.Factory(ctx, opts.Spec)
	} else {
		pipes, err = transport.SpawnProcessGroup(ctx, opts.Spec)
	}
	if err != nil {
		return nil, err
	}
	if opts.WrapWait != nil {
		pipes.Wait = opts.WrapWait(pipes.PID, pipes.Wait)
	}

	initTimeout := opts.InitTimeout
	if initTimeout <= 0 {
		initTimeout = protocol.DefaultInitTimeout
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = protocol.DefaultRPCTimeout
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	c := &Client{
		spec:              opts.Spec,
		pipes:             pipes,
		stderrTail:        newStderrBuffer(16 * 1024),
		rpcTimeout:        rpcTimeout,
		pending:           make(map[int64]*pendingCall),
		reqCtx:            reqCtx,
		reqCancel:         reqCancel,
		subs:              make(map[uint64]chan protocol.SessionUpdateEvent),
		notifs:            newNotifQueue(),
		notifDone:         make(chan struct{}),
		doneCh:            make(chan struct{}),
		onUpdate:          opts.OnUpdate,
		onRawNotification: opts.OnRawNotification,
		onPermission:      opts.OnPermission,
		onElicitation:     opts.OnElicitation,
		onDisconnected:    opts.OnDisconnected,
		onDecodeError:     opts.OnDecodeError,
	}

	go c.runNotifLoop()
	go c.readStderrLoop()
	go c.readStdoutLoop()

	initCtx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()

	clientName := firstNonEmpty(strings.TrimSpace(opts.ClientName), "kong")
	clientTitle := firstNonEmpty(strings.TrimSpace(opts.ClientTitle), "Kong")
	clientVer := firstNonEmpty(strings.TrimSpace(opts.ClientVersion), protocol.DefaultClientVersion)
	initParams := protocol.InitializeParams{
		ProtocolVersion: protocol.DefaultProtocolVersion,
		ClientCapabilities: map[string]any{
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
		ClientInfo: map[string]any{
			"name":    clientName,
			"title":   clientTitle,
			"version": clientVer,
		},
	}

	var res protocol.InitializeResult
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

// InitResult returns the negotiated `initialize` response.
func (c *Client) InitResult() protocol.InitializeResult {
	if c == nil {
		return protocol.InitializeResult{}
	}
	return c.initRes
}

// SupportsFork reports whether the ACP server negotiated `sessionCapabilities.fork`.
func (c *Client) SupportsFork() bool {
	return c != nil && c.initRes.AgentCapabilities.SessionCapabilities.Fork != nil
}

// SupportsHTTPMCP reports whether the ACP server negotiated `mcpCapabilities.http`.
func (c *Client) SupportsHTTPMCP() bool {
	return c != nil && c.initRes.AgentCapabilities.MCPCapabilities.HTTP
}

// PromptCapabilities returns advertised inline image/audio/embeddedContext support.
func (c *Client) PromptCapabilities() protocol.PromptCapabilities {
	if c == nil {
		return protocol.PromptCapabilities{}
	}
	return c.initRes.AgentCapabilities.PromptCapabilities
}

// Subscribe returns a buffered channel of typed `SessionUpdateEvent`s and an unsubscribe hook.
func (c *Client) Subscribe() (<-chan protocol.SessionUpdateEvent, func()) {
	ch := make(chan protocol.SessionUpdateEvent, 128)
	c.mu.Lock()
	c.subSeq++
	id := c.subSeq
	if !c.closed {
		c.subs[id] = ch
	} else {
		close(ch)
	}
	c.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			c.mu.Lock()
			if sub, ok := c.subs[id]; ok {
				delete(c.subs, id)
				close(sub)
			}
			c.mu.Unlock()
		})
	}
}

// NewSession starts a new native ACP session via `session/new`.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers []any) (protocol.SessionResult, error) {
	if mcpServers == nil {
		mcpServers = []any{}
	}
	var res protocol.SessionResult
	err := c.callRPC(ctx, "session/new", map[string]any{
		"cwd":        cwd,
		"mcpServers": mcpServers,
	}, &res)
	return res, err
}

// ResumeOrLoadSession opens an existing native session via `session/resume` (or `session/load` fallback).
func (c *Client) ResumeOrLoadSession(ctx context.Context, sessionID, cwd string, mcpServers []any) (protocol.SessionResult, error) {
	if mcpServers == nil {
		mcpServers = []any{}
	}
	method := "session/resume"
	if c.initRes.AgentCapabilities.SessionCapabilities.Resume == nil && c.initRes.AgentCapabilities.LoadSession {
		method = "session/load"
	}
	var res protocol.SessionResult
	err := c.callRPC(ctx, method, map[string]any{
		"sessionId":  strings.TrimSpace(sessionID),
		"cwd":        cwd,
		"mcpServers": mcpServers,
	}, &res)
	if err == nil && strings.TrimSpace(res.SessionID) == "" {
		res.SessionID = strings.TrimSpace(sessionID)
	}
	return res, err
}

// ForkSession invokes `session/fork` for sessionID.
func (c *Client) ForkSession(ctx context.Context, sessionID, cwd string, mcpServers []any) (protocol.SessionResult, error) {
	if mcpServers == nil {
		mcpServers = []any{}
	}
	var res protocol.SessionResult
	err := c.callRPC(ctx, "session/fork", map[string]any{
		"sessionId":  strings.TrimSpace(sessionID),
		"cwd":        cwd,
		"mcpServers": mcpServers,
	}, &res)
	return res, err
}

// SetMode switches the active ACP interaction/permission mode via `session/set_mode`.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	return c.callRPC(ctx, "session/set_mode", map[string]any{
		"sessionId": strings.TrimSpace(sessionID),
		"modeId":    strings.TrimSpace(modeID),
	}, nil)
}

// SetModel switches model via `session/set_model`, falling back to `session/set_config_option`
// when modelConfigID is non-empty and the backend returns method-not-found.
func (c *Client) SetModel(ctx context.Context, sessionID, modelID, modelConfigID string) (protocol.SetConfigResult, error) {
	var res protocol.SetConfigResult
	err := c.callRPC(ctx, "session/set_model", map[string]any{
		"sessionId": strings.TrimSpace(sessionID),
		"modelId":   strings.TrimSpace(modelID),
	}, &res)
	if err != nil && protocol.IsMethodNotFound(err) && strings.TrimSpace(modelConfigID) != "" {
		err = c.callRPC(ctx, "session/set_config_option", map[string]any{
			"sessionId": strings.TrimSpace(sessionID),
			"configId":  strings.TrimSpace(modelConfigID),
			"value":     strings.TrimSpace(modelID),
		}, &res)
	}
	return res, err
}

// SetConfigOption updates a session configuration option via `session/set_config_option`.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) (protocol.SetConfigResult, error) {
	var res protocol.SetConfigResult
	err := c.callRPC(ctx, "session/set_config_option", map[string]any{
		"sessionId": strings.TrimSpace(sessionID),
		"configId":  strings.TrimSpace(configID),
		"value":     strings.TrimSpace(value),
	}, &res)
	return res, err
}

// SetMCPServers dynamically updates MCP server bindings via `session/set_mcp_servers`.
func (c *Client) SetMCPServers(ctx context.Context, sessionID string, mcpServers []any) error {
	if mcpServers == nil {
		mcpServers = []any{}
	}
	return c.callRPC(ctx, "session/set_mcp_servers", map[string]any{
		"sessionId":  strings.TrimSpace(sessionID),
		"mcpServers": mcpServers,
	}, nil)
}

// Prompt sends `session/prompt`, invokes onSent once written to stdin, and drains queued updates
// before returning the PromptResult so callers observe all streamed deltas prior to turn completion.
func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []map[string]any, onSent func()) (protocol.PromptResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var res protocol.PromptResult
	err := c.callWithSentHook(ctx, "session/prompt", map[string]any{
		"sessionId": strings.TrimSpace(sessionID),
		"prompt":    blocks,
	}, &res, onSent)
	c.DrainNotifications()
	return res, err
}

// Cancel sends the asynchronous `session/cancel` notification for sessionID.
func (c *Client) Cancel(sessionID string) error {
	return c.Notify("session/cancel", map[string]any{
		"sessionId": strings.TrimSpace(sessionID),
	})
}

// CloseSession invokes `session/close` for sessionID.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return c.Call(ctx, "session/close", map[string]any{
		"sessionId": strings.TrimSpace(sessionID),
	}, nil)
}

func (c *Client) callRPC(ctx context.Context, method string, params any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rpcCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	return c.Call(rpcCtx, method, params, out)
}

// Call sends an outbound JSON-RPC request and awaits its response.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	return c.callWithSentHook(ctx, method, params, out, nil)
}

func (c *Client) callWithSentHook(ctx context.Context, method string, params any, out any, onSent func()) error {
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
		// A broken pipe can win the race against the child exit that explains it (#40426).
		select {
		case <-c.doneCh:
			c.mu.Lock()
			exitErr := c.closeErr
			c.mu.Unlock()
			if exitErr != nil {
				return exitErr
			}
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
		}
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

// Notify writes a one-way JSON-RPC notification without an ID.
func (c *Client) Notify(method string, params any) error {
	if params == nil {
		params = map[string]any{}
	}
	return c.writeJSONLine(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

// DrainNotifications blocks until all `session/update` notifications queued prior to the call have been dispatched.
func (c *Client) DrainNotifications() {
	if c != nil && c.notifs != nil {
		c.notifs.Drain()
	}
}

// Alive reports whether the transport connection is still open.
func (c *Client) Alive() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed
}

// PID returns the spawned child process ID, or 0 for in-memory transports.
func (c *Client) PID() int {
	if c == nil {
		return 0
	}
	return c.pipes.PID
}

// StderrTail returns recent stderr lines captured from the ACP process.
func (c *Client) StderrTail() string {
	if c == nil || c.stderrTail == nil {
		return ""
	}
	return c.stderrTail.String()
}

// Done returns a channel closed once stdout closes and pending calls fail.
func (c *Client) Done() <-chan struct{} {
	if c == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return c.doneCh
}

// Close closes stdin, cancels in-flight inbound handlers, and terminates the child process group if needed.
func (c *Client) Close() error {
	c.mu.Lock()
	alreadyClosed := c.closed
	c.closed = true
	if c.closeErr == nil {
		c.closeErr = errors.New("ACP client closed")
	}
	c.mu.Unlock()

	c.reqCancel()
	// TryLock keeps Close from deadlocking behind a writer stuck in Stdin.Write.
	// When a write is in progress we skip closing stdin and fall through to the
	// kill path, which unblocks the writer and tears the process down.
	writeLocked := c.writeMu.TryLock()
	if writeLocked {
		if c.pipes.Stdin != nil {
			_ = c.pipes.Stdin.Close()
		}
		c.writeMu.Unlock()
	}

	if !alreadyClosed {
		select {
		case <-c.doneCh:
			if writeLocked {
				return nil
			}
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

func (c *Client) readStderrLoop() {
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

func (c *Client) runNotifLoop() {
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
		if c.onRawNotification != nil {
			c.onRawNotification(item.notif)
		}
		ev, err := protocol.DecodeSessionNotification(item.notif)
		if err != nil {
			if c.onDecodeError != nil {
				c.onDecodeError("session/update", err)
			}
			continue
		}
		if c.onUpdate != nil {
			c.onUpdate(ev)
		}
		c.mu.Lock()
		for _, sub := range c.subs {
			select {
			case sub <- ev:
			default:
			}
		}
		c.mu.Unlock()
	}
}

func (c *Client) readStdoutLoop() {
	var exitErr error
	defer func() {
		if stderrMsg := c.stderrTail.String(); stderrMsg != "" {
			if exitErr != nil {
				exitErr = fmt.Errorf("%w (%s)", exitErr, firstLine(stderrMsg))
			} else {
				exitErr = fmt.Errorf("ACP process exited (%s)", firstLine(stderrMsg))
			}
		}
		c.mu.Lock()
		c.closed = true
		subs := c.subs
		c.subs = make(map[uint64]chan protocol.SessionUpdateEvent)
		c.mu.Unlock()

		c.notifs.Close()
		<-c.notifDone
		for _, sub := range subs {
			close(sub)
		}
		// Fail pending calls and announce teardown before reaping the child: Wait
		// can block behind a lingering pipe writer or the OS process reaper, and
		// callers must not stay blocked on requests that can never be answered
		// once stdout has closed.
		notifyErr, ownsCloseErr := c.failAllPending(exitErr)
		close(c.doneCh)
		if c.onDisconnected != nil {
			c.onDisconnected(notifyErr)
		}
		c.reapPipes(ownsCloseErr)
	}()

	if c.pipes.Stdout == nil {
		exitErr = io.EOF
		return
	}
	reader := bufio.NewReaderSize(c.pipes.Stdout, 64*1024)
	for {
		lineBytes, err := transport.ReadBoundedLine(reader, protocol.MaxJSONRPCLineBytes)
		if len(lineBytes) > 0 {
			c.handleStdoutLine(bytes.TrimSpace(lineBytes))
		}
		if err != nil {
			exitErr = err
			return
		}
	}
}

func (c *Client) handleStdoutLine(line []byte) {
	if len(line) == 0 || line[0] != '{' {
		return
	}
	var env struct {
		JSONRPC string             `json:"jsonrpc"`
		ID      json.RawMessage    `json:"id,omitempty"`
		Method  string             `json:"method,omitempty"`
		Params  json.RawMessage    `json:"params,omitempty"`
		Result  json.RawMessage    `json:"result,omitempty"`
		Error   *protocol.RPCError `json:"error,omitempty"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		if c.onDecodeError != nil {
			c.onDecodeError("envelope", err)
		}
		return
	}

	hasID := len(env.ID) > 0 && strings.TrimSpace(string(env.ID)) != "null"
	switch {
	case env.Method != "" && hasID:
		go c.handleInboundRequest(env.ID, env.Method, env.Params)
	case env.Method != "":
		if env.Method == "session/update" && len(env.Params) > 0 {
			var notif protocol.SessionNotification
			if err := json.Unmarshal(env.Params, &notif); err == nil && notif.SessionID != "" {
				c.notifs.Enqueue(notif)
			} else if err != nil && c.onDecodeError != nil {
				c.onDecodeError("session/update", err)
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

func (c *Client) handleInboundRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "session/request_permission":
		if c.onPermission == nil {
			_ = c.writeResponse(rawID, map[string]any{
				"outcome": map[string]any{"outcome": "cancelled"},
			}, nil)
			return
		}
		var req protocol.PermissionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &protocol.RPCError{Code: -32602, Message: err.Error()})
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
		var req protocol.ElicitationRequest
		if err := json.Unmarshal(params, &req); err != nil {
			_ = c.writeResponse(rawID, nil, &protocol.RPCError{Code: -32602, Message: err.Error()})
			return
		}
		res, err := c.onElicitation(c.reqCtx, req)
		if err != nil {
			_ = c.writeResponse(rawID, map[string]any{"action": "cancel"}, nil)
			return
		}
		_ = c.writeResponse(rawID, res, nil)

	default:
		_ = c.writeResponse(rawID, nil, &protocol.RPCError{
			Code:    -32601,
			Message: "unsupported client method: " + method,
		})
	}
}

func (c *Client) writeResponse(rawID json.RawMessage, result any, rpcErr *protocol.RPCError) error {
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

func (c *Client) writeJSONLine(msg any) error {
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

func (c *Client) failAllPending(err error) (error, bool) {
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
	ownsCloseErr := c.closeErr == nil
	if ownsCloseErr {
		c.closeErr = err
	}
	pending := c.pending
	c.pending = make(map[int64]*pendingCall)
	c.mu.Unlock()

	c.reqCancel()
	for _, p := range pending {
		p.ch <- callReply{err: err}
	}
	return err, ownsCloseErr
}

// reapPipes waits for the child process after teardown has already been
// announced. It runs in its own goroutine so a blocked Wait cannot delay
// pending calls, and records the eventual process status when it owns the
// recorded close error.
func (c *Client) reapPipes(ownsCloseErr bool) {
	if c.pipes.Wait == nil {
		return
	}
	go func() {
		waitErr := c.pipes.Wait()
		if waitErr == nil {
			return
		}
		c.mu.Lock()
		if ownsCloseErr {
			err := error(waitErr)
			if stderrMsg := c.stderrTail.String(); stderrMsg != "" {
				err = fmt.Errorf("%w (%s)", waitErr, firstLine(stderrMsg))
			}
			c.closeErr = err
		}
		c.mu.Unlock()
	}()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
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
