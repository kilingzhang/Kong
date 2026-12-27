//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
)

var _ agentsvc.MCPGateway = (*Gateway)(nil)

// Options configures a ctrlmcp Gateway instance.
type Options struct {
	// ListenAddr specifies the loopback TCP listen address for the HTTP /mcp server.
	// Defaults to "127.0.0.1:0" when empty.
	ListenAddr string
	// TokenTTL configures the dual-clock liveness window for issued Bearer tokens.
	// Defaults to DefaultTokenTTL (24h).
	TokenTTL time.Duration
	// WallNowMs and MonotonicNowMs optionally override the dual-clock sources for deterministic tests.
	WallNowMs      func() int64
	MonotonicNowMs func() int64
	// SessionLookup resolves the latest live Session snapshot by session ID (e.g. Service.FindSession).
	// When nil or not found, Gateway falls back to the snapshot captured at AttachSession/UpdateSession.
	SessionLookup func(sessionID string) (*agentproto.Session, bool)
	// WithAuthLock optionally wraps lock-held authorization revalidation with a caller-supplied lock
	// (such as a session mutex) before handler execution.
	WithAuthLock func(sessionID string, fn func() error) error
	// OnToolsChanged is invoked whenever NotifyToolsChanged fires for a session.
	OnToolsChanged func(sessionID string)
	// WorktreeEligible reports whether a session should expose worktree_status / worktree_handoff.
	WorktreeEligible func(sess *agentproto.Session) bool
	// DeviceEligible reports whether a session should expose device_list / device_open / device_screenshot / device_close.
	DeviceEligible func(sess *agentproto.Session) bool
	// DisableHTTP skips binding the loopback HTTP /mcp server (useful for in-process-only tests).
	DisableHTTP bool
	// LazyHTTP defers binding the loopback HTTP /mcp listener until the first non-default AttachSession call,
	// so default single-model sessions open zero extra sockets and incur zero idle listeners.
	LazyHTTP bool
}

type registeredTool struct {
	decl    ToolDecl
	handler ToolHandler
}

type toolGateState struct {
	allowedSet  map[string]bool
	allowedList []string
}

type notificationSub struct {
	ch     chan []byte
	doneCh chan struct{}
	once   sync.Once
}

func (s *notificationSub) close() {
	s.once.Do(func() {
		close(s.doneCh)
	})
}

// Gateway implements agentsvc.MCPGateway with a single loopback HTTP /mcp JSON-RPC 2.0 server
// (Bearer SHA-256 token auth + SSE notifications/tools/list_changed) and an in-process fast path
// (VisibleTools / CallTool) for Codex RegisterDynamicTool.
type Gateway struct {
	tokens            *TokenRegistry
	sessionLookup     func(sessionID string) (*agentproto.Session, bool)
	withAuthLock      func(sessionID string, fn func() error) error
	onToolsChanged    func(sessionID string)
	worktreeEligible  func(sess *agentproto.Session) bool
	deviceEligible    func(sess *agentproto.Session) bool
	attachedForwarder func(ctx context.Context, caller CallerIdentity, name string, args json.RawMessage) (json.RawMessage, error)
	ownerForwarder    func(ctx context.Context, sessionID, tool string, args json.RawMessage) (json.RawMessage, error)
	paths             ToolPaths
	botCheck          BotToolCheck
	botWrap           BotToolWrap

	mu          sync.RWMutex
	tools       map[string]*registeredTool
	toolOrder   []string
	sessions    map[string]*agentproto.Session
	gates       map[string]*toolGateState
	subscribers map[string]map[*notificationSub]struct{}
	closed      bool

	listenAddr  string
	disableHTTP bool
	lazyHTTP    bool
	endpointURL string
	listener    net.Listener
	httpServer  *http.Server
	serveDone   chan struct{}
}

// NewGateway constructs a ctrlmcp Gateway pre-seeded with the 7 built-in control tool policies
// and starts its loopback HTTP /mcp server on 127.0.0.1:0 unless opts.DisableHTTP or opts.LazyHTTP is true.
func NewGateway(opts Options) (*Gateway, error) {
	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	g := &Gateway{
		tokens:           NewTokenRegistry(opts.TokenTTL, opts.WallNowMs, opts.MonotonicNowMs),
		sessionLookup:    opts.SessionLookup,
		withAuthLock:     opts.WithAuthLock,
		onToolsChanged:   opts.OnToolsChanged,
		worktreeEligible: opts.WorktreeEligible,
		deviceEligible:   opts.DeviceEligible,
		tools:            make(map[string]*registeredTool),
		sessions:         make(map[string]*agentproto.Session),
		gates:            make(map[string]*toolGateState),
		subscribers:      make(map[string]map[*notificationSub]struct{}),
		listenAddr:       listenAddr,
		disableHTTP:      opts.DisableHTTP,
		lazyHTTP:         opts.LazyHTTP,
	}

	for _, decl := range BuiltInToolDecls() {
		if opts.WorktreeEligible != nil {
			eligibleFn := opts.WorktreeEligible
			switch decl.Name {
			case ToolWorktreeStatus:
				decl.ExposeToModel = eligibleFn
			case ToolWorktreeHandoff:
				decl.ExposeToModel = func(sess *agentproto.Session) bool {
					return sess != nil && strings.TrimSpace(sess.WorktreePath) == "" && eligibleFn(sess)
				}
			}
		}
		if isDeviceToolName(decl.Name) {
			decl.ExposeToModel = func(sess *agentproto.Session) bool {
				return g.isDeviceEligible(sess)
			}
		}
		if decl.Name == ToolSessionUpdate {
			decl.ResolveRisk = func(sess *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
				return resolveSessionUpdateRiskWithLookup(sess, args, g.resolveLiveSession)
			}
		}
		decl = normalizeToolDecl(decl)
		g.tools[decl.Name] = &registeredTool{decl: decl}
		g.toolOrder = append(g.toolOrder, decl.Name)
	}

	if !opts.DisableHTTP && !opts.LazyHTTP {
		if err := g.startHTTPServerLocked(); err != nil {
			return nil, err
		}
	}

	return g, nil
}

func (g *Gateway) startHTTPServerLocked() error {
	if g.disableHTTP || g.httpServer != nil {
		return nil
	}
	ln, err := net.Listen("tcp", g.listenAddr)
	if err != nil {
		return fmt.Errorf("ctrlmcp listen %s: %w", g.listenAddr, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", g.handleMCP)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	g.listener = ln
	g.httpServer = srv
	g.endpointURL = fmt.Sprintf("http://%s/mcp", ln.Addr().String())
	g.serveDone = make(chan struct{})
	go func() {
		defer close(g.serveDone)
		_ = srv.Serve(ln)
	}()
	return nil
}

// EndpointURL returns the loopback HTTP /mcp URL (e.g. "http://127.0.0.1:<port>/mcp"),
// or "" if HTTP serving was disabled or has not yet started lazily.
func (g *Gateway) EndpointURL() string {
	g.mu.RLock()
	ep := g.endpointURL
	g.mu.RUnlock()
	return ep
}

// TokenRegistry exposes the underlying SHA-256 hash-only dual-clock TokenRegistry.
func (g *Gateway) TokenRegistry() *TokenRegistry {
	return g.tokens
}

// SetSessionLookup updates the live session lookup callback used during tools/list and lock-held tools/call.
func (g *Gateway) SetSessionLookup(fn func(sessionID string) (*agentproto.Session, bool)) {
	g.mu.Lock()
	g.sessionLookup = fn
	g.mu.Unlock()
}

// SetOnToolsChanged updates the callback invoked on NotifyToolsChanged.
func (g *Gateway) SetOnToolsChanged(fn func(sessionID string)) {
	g.mu.Lock()
	g.onToolsChanged = fn
	g.mu.Unlock()
}

// RegisterTool registers or updates a dynamically scoped control tool and its handler.
// If decl.Name matches a built-in control tool and policy callbacks or schema are omitted,
// the canonical built-in policy defaults are preserved automatically.
func (g *Gateway) RegisterTool(decl ToolDecl, handler ToolHandler) error {
	name := strings.TrimSpace(decl.Name)
	if name == "" {
		return errors.New("tool name is required")
	}
	decl.Name = name

	if builtin, ok := builtInDeclByName(name); ok {
		if decl.Domain == "" {
			decl.Domain = builtin.Domain
		}
		if decl.Action == "" {
			decl.Action = builtin.Action
		}
		if !decl.Risk.IsValid() {
			decl.Risk = builtin.Risk
		}
		if !decl.CLIExposed {
			decl.CLIExposed = builtin.CLIExposed
		}
		if decl.Description == "" {
			decl.Description = builtin.Description
		}
		if len(decl.InputSchema) == 0 {
			decl.InputSchema = builtin.InputSchema
		}
		if decl.ExposeToModel == nil {
			decl.ExposeToModel = builtin.ExposeToModel
		}
		if decl.TargetCheck == TargetCallerSelf && builtin.TargetCheck != TargetCallerSelf {
			decl.TargetCheck = builtin.TargetCheck
		}
		if decl.ResolveRisk == nil {
			decl.ResolveRisk = builtin.ResolveRisk
		}
		if !decl.NoEnginePrompt {
			decl.NoEnginePrompt = builtin.NoEnginePrompt
		}
		if !decl.NoBotCheck {
			decl.NoBotCheck = builtin.NoBotCheck
		}
	}
	decl = normalizeToolDecl(decl)

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.tools[name]; !exists {
		g.toolOrder = append(g.toolOrder, name)
	}
	g.tools[name] = &registeredTool{
		decl:    decl,
		handler: handler,
	}
	return nil
}

// SetToolHandler attaches or replaces the execution handler for an already-registered tool.
func (g *Gateway) SetToolHandler(name string, handler ToolHandler) error {
	key := strings.TrimSpace(name)
	if key == "" {
		return errors.New("tool name is required")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.tools[key]
	if !ok {
		return &GatewayError{
			Code:    ErrCodeToolNotFound,
			Message: fmt.Sprintf("tool %q is not registered", key),
			Tool:    key,
		}
	}
	entry.handler = handler
	return nil
}

// AttachSession binds sess to the gateway and returns (endpointURL, bearerToken, nil).
// For default single-model sessions (all three SessionSchedulers pointers nil), AttachSession
// returns ("", "", nil) with zero token minted so no MCP server is attached.
// SetDeviceEligible updates the dynamic predicate controlling whether device_* tools are exposed.
func (g *Gateway) SetDeviceEligible(fn func(sess *agentproto.Session) bool) {
	g.mu.Lock()
	g.deviceEligible = fn
	sids := make([]string, 0, len(g.sessions))
	for sid := range g.sessions {
		sids = append(sids, sid)
	}
	g.mu.Unlock()
	if fn != nil {
		for _, sid := range sids {
			g.NotifyToolsChanged(sid)
		}
	}
}

// BotToolCheck looks at a bot's call of a tool before it runs, and may wait
// for the user. An error says why the call must not run.
type BotToolCheck func(ctx context.Context, sessionID, tool string, risk agentproto.CapabilityRisk, args json.RawMessage) error

// BotToolWrap runs a tool for a session of a bot. Every tool call of a bot
// passes it, on every engine: it may change what the tool is asked, so a
// read begins where the bot last stopped, and it adds to the answer what is
// new and what the user did about it (docs/specs/bot-runtime.md, section 6).
type BotToolWrap func(ctx context.Context, sessionID, tool string, args json.RawMessage, run func(json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error)

// SetBotToolWrap installs what every tool call of a bot runs through.
func (g *Gateway) SetBotToolWrap(fn BotToolWrap) {
	g.mu.Lock()
	g.botWrap = fn
	g.mu.Unlock()
}

// SetBotToolCheck installs the check of the calls of bots.
func (g *Gateway) SetBotToolCheck(fn BotToolCheck) {
	g.mu.Lock()
	g.botCheck = fn
	g.mu.Unlock()
}

func isDeviceToolName(name string) bool {
	switch name {
	case ToolDeviceList, ToolDeviceOpen, ToolDeviceScreenshot, ToolDeviceClose:
		return true
	default:
		return false
	}
}

func (g *Gateway) isDeviceEligible(sess *agentproto.Session) bool {
	if g == nil || sess == nil || sess.IsSideChat() {
		return false
	}
	g.mu.RLock()
	fn := g.deviceEligible
	g.mu.RUnlock()
	if fn == nil {
		return false
	}
	return fn(sess)
}

func (g *Gateway) isWorktreeEligible(sess *agentproto.Session) bool {
	if g == nil || sess == nil || g.worktreeEligible == nil {
		return false
	}
	return g.worktreeEligible(sess)
}

func (g *Gateway) hasAnyToolsForSession(sess *agentproto.Session) bool {
	if sess == nil {
		return false
	}
	if hasControlOrHistoryTools(sess) || g.isWorktreeEligible(sess) || g.isDeviceEligible(sess) {
		return true
	}
	g.mu.RLock()
	decls := make([]ToolDecl, 0, len(g.tools))
	for _, entry := range g.tools {
		if entry != nil {
			decls = append(decls, entry.decl)
		}
	}
	g.mu.RUnlock()
	for _, decl := range decls {
		if decl.ExposeToModel != nil && decl.ExposeToModel(sess) {
			return true
		}
	}
	return false
}

func (g *Gateway) AttachSession(sess *agentproto.Session) (string, string, error) {
	if sess == nil || strings.TrimSpace(sess.ID) == "" {
		return "", "", errors.New("valid session with non-empty ID is required")
	}
	if !g.hasAnyToolsForSession(sess) {
		return "", "", nil
	}

	sid := strings.TrimSpace(sess.ID)
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return "", "", errors.New("ctrlmcp gateway is closed")
	}
	if !g.disableHTTP && g.httpServer == nil {
		if err := g.startHTTPServerLocked(); err != nil {
			g.mu.Unlock()
			return "", "", err
		}
	}
	rawToken, _, err := g.tokens.Issue(sid)
	if err != nil {
		g.mu.Unlock()
		return "", "", err
	}
	g.sessions[sid] = cloneSession(sess)
	endpoint := g.endpointURL
	g.mu.Unlock()

	return endpoint, rawToken, nil
}

// UpdateSessionSnapshot updates the cached session state snapshot stored in the gateway
// and emits notifications/tools/list_changed for sess.ID.
func (g *Gateway) UpdateSessionSnapshot(sess *agentproto.Session) {
	if sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	sid := strings.TrimSpace(sess.ID)
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.sessions[sid] = cloneSession(sess)
	g.mu.Unlock()
	g.NotifyToolsChanged(sid)
}

// TouchSession refreshes dual-clock token liveness for an active session turn.
func (g *Gateway) TouchSession(sessionID string) {
	g.tokens.TouchSession(sessionID)
}

// TouchToken verifies rawToken is still active for sessionID, refreshes its dual-clock liveness,
// and updates the cached session snapshot without revoking the token or forcing MCP reconnects.
func (g *Gateway) TouchToken(sessionID, rawToken string, sess *agentproto.Session) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || strings.TrimSpace(rawToken) == "" {
		return false
	}
	resolvedSID, _, ok := g.tokens.Resolve(rawToken)
	if !ok || resolvedSID != sid {
		return false
	}
	g.tokens.TouchSession(sid)
	g.mu.Lock()
	if !g.closed && sess != nil {
		g.sessions[sid] = cloneSession(sess)
	}
	closed := g.closed
	g.mu.Unlock()
	return !closed
}

// RevokeSession invalidates all Bearer tokens, clears cached snapshots and soft gates,
// and closes any active SSE notification streams for sessionID.
func (g *Gateway) RevokeSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}

	g.mu.Lock()
	g.tokens.RevokeSession(sid)
	delete(g.sessions, sid)
	delete(g.gates, sid)
	subs := g.subscribers[sid]
	delete(g.subscribers, sid)
	g.mu.Unlock()

	for sub := range subs {
		sub.close()
	}
}

// VisibleTools evaluates the live dynamic tool list for sess, applying ExposeToModel rules,
// role-narrowed schemas, and any active GateToolsUntil soft gate.
// Returns nil/empty for default single-model sessions (all three SessionSchedulers pointers nil).
func (g *Gateway) VisibleTools(sess *agentproto.Session) []agentproto.ToolDescriptor {
	if sess == nil || !g.hasAnyToolsForSession(sess) {
		return nil
	}
	sid := strings.TrimSpace(sess.ID)

	g.mu.RLock()
	order := slices.Clone(g.toolOrder)
	decls := make([]ToolDecl, 0, len(order))
	for _, name := range order {
		if entry := g.tools[name]; entry != nil {
			decls = append(decls, entry.decl)
		}
	}
	gate := g.gates[sid]
	g.mu.RUnlock()

	out := make([]agentproto.ToolDescriptor, 0, len(decls))
	for _, decl := range decls {
		if !decl.offered(sess) {
			continue
		}
		if gate != nil && !gate.allows(decl.Name) {
			continue
		}
		desc := decl.Description
		schema := decl.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out = append(out, agentproto.ToolDescriptor{
			Name:        decl.Name,
			Description: desc,
			InputSchema: slices.Clone(schema),
		})
	}
	return out
}

// GateToolsUntil activates a synchronous soft gate for sessionID restricting tool exposure
// and execution strictly to allowedTools, and broadcasts notifications/tools/list_changed.
func (g *Gateway) GateToolsUntil(sessionID string, allowedTools []string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	allowedSet := make(map[string]bool, len(allowedTools))
	allowedList := make([]string, 0, len(allowedTools))
	for _, raw := range allowedTools {
		name := strings.TrimSpace(raw)
		if name == "" || allowedSet[name] {
			continue
		}
		allowedSet[name] = true
		allowedList = append(allowedList, name)
	}
	sort.Strings(allowedList)

	g.mu.Lock()
	if len(allowedList) == 0 {
		delete(g.gates, sid)
	} else {
		g.gates[sid] = &toolGateState{
			allowedSet:  allowedSet,
			allowedList: allowedList,
		}
	}
	g.mu.Unlock()

	g.NotifyToolsChanged(sid)
}

// ClearToolGate lifts any active soft gate for sessionID and broadcasts notifications/tools/list_changed.
func (g *Gateway) ClearToolGate(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	g.mu.Lock()
	delete(g.gates, sid)
	g.mu.Unlock()

	g.NotifyToolsChanged(sid)
}

// IsToolGated reports whether toolName is currently refused by an active GateToolsUntil soft gate.
// AskUserQuestion is never gated.
func (g *Gateway) IsToolGated(sessionID, toolName string) (bool, string) {
	sid := strings.TrimSpace(sessionID)
	name := strings.TrimSpace(toolName)
	if sid == "" || name == "" || strings.EqualFold(name, "AskUserQuestion") {
		return false, ""
	}
	g.mu.RLock()
	gate := g.gates[sid]
	g.mu.RUnlock()
	return gate.check(name)
}

func (gs *toolGateState) allows(toolName string) bool {
	if gs == nil {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(toolName), "AskUserQuestion") {
		return true
	}
	return gs.allowedSet[strings.TrimSpace(toolName)]
}

func (gs *toolGateState) check(toolName string) (bool, string) {
	if gs == nil || gs.allows(toolName) {
		return false, ""
	}
	return true, fmt.Sprintf("soft gate active: only [%s] permitted until handoff completes", strings.Join(gs.allowedList, ", "))
}

// SubscribeNotifications subscribes to raw JSON-RPC 2.0 server notifications (such as
// notifications/tools/list_changed) emitted for sessionID.
func (g *Gateway) SubscribeNotifications(sessionID string) (ch <-chan []byte, done <-chan struct{}, unsubscribe func()) {
	sid := strings.TrimSpace(sessionID)
	sub := &notificationSub{
		ch:     make(chan []byte, 16),
		doneCh: make(chan struct{}),
	}
	g.mu.Lock()
	if g.closed || sid == "" {
		sub.close()
	} else {
		if g.subscribers[sid] == nil {
			g.subscribers[sid] = make(map[*notificationSub]struct{})
		}
		g.subscribers[sid][sub] = struct{}{}
	}
	g.mu.Unlock()

	unsub := func() {
		g.mu.Lock()
		if set := g.subscribers[sid]; set != nil {
			delete(set, sub)
			if len(set) == 0 {
				delete(g.subscribers, sid)
			}
		}
		g.mu.Unlock()
		sub.close()
	}
	return sub.ch, sub.doneCh, unsub
}

var toolsListChangedNotification = []byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`)

// NotifyToolsChanged emits MCP notifications/tools/list_changed to all connected SSE streams,
// in-process subscribers, and the optional OnToolsChanged callback for sessionID.
func (g *Gateway) NotifyToolsChanged(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}

	g.mu.RLock()
	var subs []*notificationSub
	for sub := range g.subscribers[sid] {
		subs = append(subs, sub)
	}
	cb := g.onToolsChanged
	g.mu.RUnlock()

	for _, sub := range subs {
		select {
		case <-sub.doneCh:
		case sub.ch <- toolsListChangedNotification:
		default:
		}
	}
	if cb != nil {
		cb(sid)
	}
}

// CallTool executes an in-process control tool call (Codex RegisterDynamicTool fast path)
// through the exact same authorization, exposure, soft-gate, and TargetCheck pipeline as HTTP /mcp.
func (g *Gateway) CallTool(ctx context.Context, callerSessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	return g.executeToolCall(ctx, callerSessionID, nil, toolName, args)
}

// ReadForBot runs a tool's handler for a session on Kong's own behalf,
// whatever the session's role offers: a bot's glance reads through the
// handlers of its helpers' tools. Kong's own code names the tool and what it
// is asked; no model reaches this.
func (g *Gateway) ReadForBot(ctx context.Context, sessionID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	g.mu.RLock()
	entry := g.tools[toolName]
	g.mu.RUnlock()
	if entry == nil || entry.handler == nil {
		return nil, &GatewayError{Code: ErrCodeToolNotFound, Message: fmt.Sprintf("tool %q is not registered", toolName), Tool: toolName}
	}
	return entry.handler(ctx, buildCallerIdentity(sessionID), args)
}

// CheckSessionCapabilityAccess applies the session-domain read/write policy to
// a caller that reaches a tool handler outside CallTool, such as a
// session-bound InvokeCapability call from the stdio MCP bridge.
func CheckSessionCapabilityAccess(toolName string, risk agentproto.CapabilityRisk, sess *agentproto.Session, args json.RawMessage) error {
	return checkSessionCapabilityAccess(toolName, risk, sess, args)
}

func (g *Gateway) executeToolCall(
	ctx context.Context,
	callerSessionID string,
	tokenHash *([32]byte),
	toolName string,
	args json.RawMessage,
) (json.RawMessage, error) {
	sid := strings.TrimSpace(callerSessionID)
	name := strings.TrimSpace(toolName)
	if sid == "" {
		return nil, capabilityDenied(name, "caller session identity is required")
	}
	if name == "" {
		return nil, &GatewayError{
			Code:    ErrCodeToolNotFound,
			Message: "tool name is required",
		}
	}

	var (
		handler  ToolHandler
		caller   CallerIdentity
		botCheck BotToolCheck // set when the call is a bot's
		botWrap  BotToolWrap  // set when the call is a bot's
		risk     agentproto.CapabilityRisk
	)

	revalidate := func() error {
		g.mu.RLock()
		lookup := g.sessionLookup
		g.mu.RUnlock()

		var externalSess *agentproto.Session
		if lookup != nil {
			if s, ok := lookup(sid); ok && s != nil {
				externalSess = cloneSession(s)
			}
		}

		g.mu.RLock()
		if g.closed {
			g.mu.RUnlock()
			return &GatewayError{
				Code:    ErrCodeUnauthorized,
				Message: "gateway is closed",
				Tool:    name,
			}
		}
		if tokenHash != nil {
			resolvedSID, active := g.tokens.IsHashActive(*tokenHash)
			if !active || resolvedSID != sid {
				g.mu.RUnlock()
				return &GatewayError{
					Code:    ErrCodeUnauthorized,
					Message: "bearer credential was revoked or expired",
					Tool:    name,
				}
			}
		}
		liveSess := externalSess
		if liveSess == nil {
			if cached := g.sessions[sid]; cached != nil {
				liveSess = cloneSession(cached)
			}
		}
		if liveSess == nil {
			g.mu.RUnlock()
			return capabilityDenied(name, "caller session not found or inactive")
		}
		entry, exists := g.tools[name]
		gate := g.gates[sid]
		botCheck, botWrap = nil, nil
		if liveSess.BotID != "" {
			botCheck, botWrap = g.botCheck, g.botWrap
		}
		var decl ToolDecl
		if exists && entry != nil {
			decl = entry.decl
			handler = entry.handler
		}
		g.mu.RUnlock()

		// 1. Check policy exposure first so unauthorized role/phase calls always return capability_denied.
		if exists {
			if !g.hasAnyToolsForSession(liveSess) {
				return capabilityDenied(name, "control tools are unavailable in default single-model mode")
			}
			if !decl.offered(liveSess) {
				return capabilityDenied(name, fmt.Sprintf("tool %q is not exposed in the caller's current role or phase", name))
			}
		}

		// 2. Check synchronous soft gate (GateToolsUntil).
		if gated, reason := gate.check(name); gated {
			return &GatewayError{
				Code:    ErrCodeToolGated,
				Message: reason,
				Tool:    name,
			}
		}

		// 3. Unknown tool fails cleanly when not soft-gated.
		if !exists {
			return &GatewayError{
				Code:    ErrCodeToolNotFound,
				Message: fmt.Sprintf("tool %q is not registered", name),
				Tool:    name,
			}
		}

		// 4. Derive caller identity STRICTLY from the authenticated session (never JSON args)
		//    and validate TargetCheck against the live session state.
		caller = buildCallerIdentity(sid)
		effectiveCheck := decl.TargetCheck
		effectiveRisk := agentproto.NormalizeCapabilityRisk(decl.Risk)
		if decl.ResolveRisk != nil {
			effectiveRisk = agentproto.NormalizeCapabilityRisk(decl.ResolveRisk(liveSess, args))
		}
		if err := checkTargetAccess(effectiveCheck, name, effectiveRisk, caller, liveSess, args); err != nil {
			return err
		}
		risk = effectiveRisk
		if decl.NoBotCheck {
			botCheck = nil
		}

		if there, checkedThere := g.runsElsewhere(liveSess, decl, name); there != nil {
			handler = there
			if checkedThere {
				botCheck = nil
			}
		}

		if handler == nil {
			return &GatewayError{
				Code:    ErrCodeHandlerNotRegistered,
				Message: fmt.Sprintf("tool %q has no handler registered", name),
				Tool:    name,
			}
		}
		return nil
	}

	g.mu.RLock()
	authLock, paths := g.withAuthLock, g.paths
	g.mu.RUnlock()

	check := func() error {
		if authLock != nil {
			return authLock(sid, revalidate)
		}
		return revalidate()
	}
	if err := check(); err != nil {
		return nil, err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	shownArgs := args
	if paths != nil {
		shownArgs = paths.ShownToolCall(sid, args)
	}
	if botCheck != nil {
		if err := botCheck(ctx, sid, name, risk, shownArgs); err != nil {
			return nil, capabilityDenied(name, err.Error())
		}
		// The user may have taken a while, and the session may be gone.
		if err := check(); err != nil {
			return nil, err
		}
	}
	run := toolRun(ctx, name, handler, caller, paths)
	if botWrap != nil {
		return botWrap(ctx, sid, name, args, run)
	}
	return run(args)
}

// toolRun is a checked tool call ready to run: the handler with its caller,
// with the paths of a session that works in a borrowed folder translated on
// the way in and out.
func toolRun(ctx context.Context, name string, handler ToolHandler, caller CallerIdentity, paths ToolPaths) func(json.RawMessage) (json.RawMessage, error) {
	return func(args json.RawMessage) (json.RawMessage, error) {
		if paths == nil || worksInMount(name) {
			return handler(ctx, caller, args)
		}
		result, err := handler(ctx, caller, paths.ShownToolCall(caller.SessionID, args))
		return paths.GivenToolResult(caller.SessionID, result), err
	}
}

func (g *Gateway) resolveLiveSession(sessionID string) (*agentproto.Session, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, false
	}
	g.mu.RLock()
	lookup := g.sessionLookup
	g.mu.RUnlock()

	if lookup != nil {
		if sess, ok := lookup(sid); ok && sess != nil {
			return cloneSession(sess), true
		}
	}
	g.mu.RLock()
	cached := g.sessions[sid]
	var cloned *agentproto.Session
	if cached != nil {
		cloned = cloneSession(cached)
	}
	g.mu.RUnlock()
	return cloned, cloned != nil
}

// Close shuts down the loopback HTTP server, terminates active SSE streams, and revokes all tokens.
func (g *Gateway) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	g.tokens.RevokeAll()
	g.sessions = make(map[string]*agentproto.Session)
	g.gates = make(map[string]*toolGateState)
	allSubs := g.subscribers
	g.subscribers = make(map[string]map[*notificationSub]struct{})
	srv := g.httpServer
	done := g.serveDone
	g.mu.Unlock()

	for _, subs := range allSubs {
		for sub := range subs {
			sub.close()
		}
	}

	var shutdownErr error
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		shutdownErr = srv.Shutdown(ctx)
		if done != nil {
			<-done
		}
	}
	return shutdownErr
}

func cloneSession(s *agentproto.Session) *agentproto.Session {
	if s == nil {
		return nil
	}
	cp := *s
	cp.UserSelection = s.UserSelection.Clone()
	cp.Schedulers = s.Schedulers.Clone()
	cp.SideChat = s.SideChat.Clone()
	cp.ProviderSubagent = s.ProviderSubagent.Clone()
	cp.ProviderThreads = slices.Clone(s.ProviderThreads)
	cp.EarlierThreads = slices.Clone(s.EarlierThreads)
	if s.PendingHandoff != nil {
		ph := *s.PendingHandoff
		cp.PendingHandoff = &ph
	}
	if s.OpeningThreadReadTool != nil {
		v := *s.OpeningThreadReadTool
		cp.OpeningThreadReadTool = &v
	}
	return &cp
}
