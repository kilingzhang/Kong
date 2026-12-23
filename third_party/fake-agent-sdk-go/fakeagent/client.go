package fakeagent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	// ErrUnsupported indicates a capability disabled in ClientConfig.Capabilities.
	ErrUnsupported = errors.New("fakeagent: capability unsupported")
	// ErrTurnBusy indicates a second StartTurn was attempted while a turn is active.
	ErrTurnBusy = errors.New("fakeagent: session turn already active")
	// ErrSessionClosed indicates the fake session has been closed.
	ErrSessionClosed = errors.New("fakeagent: session closed")
)

// ClientConfig configures the in-memory fake agent SDK capabilities, model list,
// skills, slash commands, supported runtime modes, and optional default scripted turn handler.
type ClientConfig struct {
	Capabilities          Capabilities
	Models                []ModelInfo
	Skills                []string
	SlashCommands         []SlashCommand
	SupportedRuntimeModes []string
	DefaultTurn           TurnScript
	OnChildSessionEvent   func(parent ParentSubagentMeta, sess *Session, ev Event)
	OnConfigChanged       func()
}

// Client is an in-memory multi-session fake agent runtime for deterministic tests.
type Client struct {
	mu                  sync.Mutex
	caps                Capabilities
	models              []ModelInfo
	skills              []string
	slashCmds           []SlashCommand
	runtimeModes        []string
	defaultTurn         TurnScript
	onChildSessionEvent func(parent ParentSubagentMeta, sess *Session, ev Event)
	onConfigChanged     func()
	sessions            map[string]*Session
	scriptQueue         []TurnScript
	turns               []TurnInput
	compactions         []string
	stoppedTasks        []string
	seq                 atomic.Uint64
}

// NewClient constructs an isolated in-memory fake agent SDK Client.
func NewClient(cfg ClientConfig) *Client {
	models := slices.Clone(cfg.Models)
	if len(models) == 0 {
		models = []ModelInfo{
			{
				ID:                     "fake-pro-1",
				Model:                  "fake-pro-1",
				DisplayName:            "Fake Pro 1",
				IsDefault:              true,
				DefaultEffort:          "medium",
				SupportedEfforts:       []string{"low", "medium", "high", "max"},
				ContextWindows:         []string{"200k", "1m"},
				DefaultContextWindow:   "200k",
				ServiceTiers:           []string{"default", "fast"},
				InputModalities:        []string{"text", "image", "audio", "pdf"},
				SupportsThinkingToggle: true,
				SupportsUltracode:      true,
			},
		}
	}
	return &Client{
		caps:                cfg.Capabilities,
		models:              models,
		skills:              slices.Clone(cfg.Skills),
		slashCmds:           slices.Clone(cfg.SlashCommands),
		runtimeModes:        slices.Clone(cfg.SupportedRuntimeModes),
		defaultTurn:         cfg.DefaultTurn,
		onChildSessionEvent: cfg.OnChildSessionEvent,
		onConfigChanged:     cfg.OnConfigChanged,
		sessions:            make(map[string]*Session),
	}
}

func (c *Client) notifyConfigChanged() {
	c.mu.Lock()
	cb := c.onConfigChanged
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// Capabilities returns the configured SDK capabilities.
func (c *Client) Capabilities() Capabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// SetCapabilities replaces the configured SDK capabilities.
func (c *Client) SetCapabilities(caps Capabilities) {
	c.mu.Lock()
	c.caps = caps
	c.mu.Unlock()
	c.notifyConfigChanged()
}

// Models returns a copy of the configured model catalog.
func (c *Client) Models() []ModelInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.models)
}

// SetModels replaces the configured model catalog.
func (c *Client) SetModels(models []ModelInfo) {
	c.mu.Lock()
	c.models = slices.Clone(models)
	c.mu.Unlock()
	c.notifyConfigChanged()
}

// Skills returns the configured workspace skills exposed by the fake SDK.
func (c *Client) Skills() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.skills)
}

// SetSkills replaces the configured workspace skills.
func (c *Client) SetSkills(skills []string) {
	c.mu.Lock()
	c.skills = slices.Clone(skills)
	c.mu.Unlock()
	c.notifyConfigChanged()
}

// SlashCommands returns the configured provider slash commands exposed by the fake SDK.
func (c *Client) SlashCommands() []SlashCommand {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.slashCmds)
}

// SetSlashCommands replaces the configured provider slash commands.
func (c *Client) SetSlashCommands(cmds []SlashCommand) {
	c.mu.Lock()
	c.slashCmds = slices.Clone(cmds)
	c.mu.Unlock()
	c.notifyConfigChanged()
}

// SupportedRuntimeModes returns the configured runtime modes advertised by the fake SDK.
func (c *Client) SupportedRuntimeModes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.runtimeModes)
}

// SetSupportedRuntimeModes replaces the advertised runtime modes.
func (c *Client) SetSupportedRuntimeModes(modes []string) {
	c.mu.Lock()
	c.runtimeModes = slices.Clone(modes)
	c.mu.Unlock()
	c.notifyConfigChanged()
}

// SetOnConfigChanged registers a hook invoked whenever provider capabilities, models, commands, or modes change.
func (c *Client) SetOnConfigChanged(fn func()) {
	c.mu.Lock()
	c.onConfigChanged = fn
	c.mu.Unlock()
}

// SetOnChildSessionEvent registers a hook invoked whenever any child subagent session emits an Event.
func (c *Client) SetOnChildSessionEvent(fn func(parent ParentSubagentMeta, sess *Session, ev Event)) {
	c.mu.Lock()
	c.onChildSessionEvent = fn
	c.mu.Unlock()
}

// ReconnectMCPServer validates reconnect requests for a named session MCP server.
func (c *Client) ReconnectMCPServer(_, serverName string) error {
	if strings.TrimSpace(serverName) == "" {
		return errors.New("fakeagent: mcp server name is required")
	}
	return nil
}

// AuthenticateMCPServer starts an OAuth sign-in flow for serverName when SupportsMCPOAuth is enabled.
func (c *Client) AuthenticateMCPServer(_, serverName string) (string, error) {
	if !c.Capabilities().SupportsMCPOAuth {
		return "", ErrUnsupported
	}
	name := strings.TrimSpace(serverName)
	if name == "" {
		return "", errors.New("fakeagent: mcp server name is required")
	}
	return "https://linear.app/oauth/authorize?client_id=fake-agent-sdk&server=" + url.QueryEscape(name), nil
}

// SubmitMCPOAuthCallback completes an OAuth callback for serverName when SupportsMCPOAuth is enabled.
func (c *Client) SubmitMCPOAuthCallback(_, serverName, callbackURL string) error {
	if !c.Capabilities().SupportsMCPOAuth {
		return ErrUnsupported
	}
	if strings.TrimSpace(serverName) == "" {
		return errors.New("fakeagent: mcp server name is required")
	}
	if strings.TrimSpace(callbackURL) == "" {
		return errors.New("fakeagent: callback url is required")
	}
	return nil
}

// Session looks up a live opened session by ID.
func (c *Client) Session(sessionID string) *Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[strings.TrimSpace(sessionID)]
}

// OnTurn sets the default turn script executed when no per-turn queued script is present.
func (c *Client) OnTurn(script TurnScript) {
	c.mu.Lock()
	c.defaultTurn = script
	c.mu.Unlock()
}

// EnqueueTurn appends one deterministic turn script executed by subsequent StartTurn calls in FIFO order.
func (c *Client) EnqueueTurn(script TurnScript) {
	c.mu.Lock()
	c.scriptQueue = append(c.scriptQueue, script)
	c.mu.Unlock()
}

// RecordedTurns returns all StartTurn and SteerTurn inputs received by this client.
func (c *Client) RecordedTurns() []TurnInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.turns)
}

// CompactedSessions returns the session IDs that invoked Compact.
func (c *Client) CompactedSessions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.compactions)
}

// StoppedTasks returns `"<sessionID>:<taskID>"` identifiers passed to StopTask.
func (c *Client) StoppedTasks() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.stoppedTasks)
}

func (c *Client) nextTurnScript() TurnScript {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.scriptQueue) > 0 {
		fn := c.scriptQueue[0]
		c.scriptQueue = c.scriptQueue[1:]
		return fn
	}
	return c.defaultTurn
}

func (c *Client) recordTurn(in TurnInput) {
	c.mu.Lock()
	c.turns = append(c.turns, in)
	c.mu.Unlock()
}

// RecordCompact validates capability support and records a compaction invocation for sessionID.
func (c *Client) RecordCompact(sessionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.caps.SupportsManualCompact {
		return ErrUnsupported
	}
	c.compactions = append(c.compactions, strings.TrimSpace(sessionID))
	return nil
}

// RecordStopTask validates capability support and records stopping a background task.
func (c *Client) RecordStopTask(sessionID, taskID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.caps.SupportsStopTask {
		return ErrUnsupported
	}
	c.stoppedTasks = append(c.stoppedTasks, strings.TrimSpace(sessionID)+":"+strings.TrimSpace(taskID))
	return nil
}

// StopTask records the stop operation and cancels any matching running background task on sessionID.
func (c *Client) StopTask(sessionID, taskID, reason string) error {
	trimmedID := strings.TrimSpace(taskID)
	if trimmedID != "" {
		if err := c.RecordStopTask(sessionID, trimmedID); err != nil {
			return err
		}
	} else {
		if !c.Capabilities().SupportsStopTask {
			return ErrUnsupported
		}
	}
	sess := c.Session(sessionID)
	if sess != nil {
		stoppedIDs := sess.StopBackgroundTask(trimmedID, reason)
		if trimmedID == "" {
			for _, id := range stoppedIDs {
				_ = c.RecordStopTask(sessionID, id)
			}
		}
	}
	return nil
}

// StopAllBackgroundTasks stops every active background task across all sessions.
func (c *Client) StopAllBackgroundTasks(reason string) {
	c.mu.Lock()
	sessions := make([]*Session, 0, len(c.sessions))
	for _, s := range c.sessions {
		sessions = append(sessions, s)
	}
	c.mu.Unlock()
	for _, s := range sessions {
		s.StopBackgroundTask("", reason)
	}
}

// SessionConfig configures one live fake agent session.
type SessionConfig struct {
	SessionID     string
	ThreadID      string
	Cwd           string
	RuntimeMode   string
	Model         string
	Effort        string
	DefaultTurn   TurnScript
	OnEvent       func(Event)
	OnInteraction func(ctx context.Context, req InteractionRequest) (InteractionDecision, error)
}

// Session represents one opened fake agent conversation.
type Session struct {
	client        *Client
	sessionID     string
	threadID      string
	cwd           string
	parent        *ParentSubagentMeta
	defaultTurn   TurnScript
	onEvent       func(Event)
	onInteraction func(ctx context.Context, req InteractionRequest) (InteractionDecision, error)

	mu          sync.Mutex
	runtimeMode string
	model       string
	effort      string
	closed      bool
	active      *activeTurn

	bgMu    sync.Mutex
	bgTasks map[string]*backgroundTask
}

// Parent returns metadata linking this child subagent session to its parent, or nil for root sessions.
func (s *Session) Parent() *ParentSubagentMeta {
	if s.parent == nil {
		return nil
	}
	cp := *s.parent
	return &cp
}

// OpenSession creates a new fake agent Session tied to c.
func (c *Client) OpenSession(cfg SessionConfig) *Session {
	return c.openSession(cfg, nil)
}

// OpenChildSession opens a child subagent session linked back to s and registered on c.
func (s *Session) OpenChildSession(meta ParentSubagentMeta, cfg SessionConfig) *Session {
	if strings.TrimSpace(meta.ParentSessionID) == "" {
		meta.ParentSessionID = s.sessionID
	}
	if strings.TrimSpace(cfg.Cwd) == "" {
		cfg.Cwd = s.cwd
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = s.Model()
	}
	if strings.TrimSpace(cfg.Effort) == "" {
		cfg.Effort = s.Effort()
	}
	if strings.TrimSpace(cfg.RuntimeMode) == "" {
		cfg.RuntimeMode = s.RuntimeMode()
	}
	if cfg.OnEvent == nil {
		cfg.OnEvent = s.onEvent
	}
	if cfg.OnInteraction == nil {
		cfg.OnInteraction = s.onInteraction
	}
	metaCopy := meta
	return s.client.openSession(cfg, &metaCopy)
}

func (c *Client) openSession(cfg SessionConfig, parent *ParentSubagentMeta) *Session {
	sid := strings.TrimSpace(cfg.SessionID)
	if sid == "" {
		sid = fmt.Sprintf("fake-sess-%d", c.seq.Add(1))
	}
	tid := strings.TrimSpace(cfg.ThreadID)
	if tid == "" {
		tid = fmt.Sprintf("fake-thread-%d", c.seq.Add(1))
	}
	var parentCopy *ParentSubagentMeta
	if parent != nil {
		cp := *parent
		parentCopy = &cp
	}
	sess := &Session{
		client:        c,
		sessionID:     sid,
		threadID:      tid,
		cwd:           strings.TrimSpace(cfg.Cwd),
		parent:        parentCopy,
		defaultTurn:   cfg.DefaultTurn,
		onEvent:       cfg.OnEvent,
		onInteraction: cfg.OnInteraction,
		runtimeMode:   strings.TrimSpace(cfg.RuntimeMode),
		model:         strings.TrimSpace(cfg.Model),
		effort:        strings.TrimSpace(cfg.Effort),
		bgTasks:       make(map[string]*backgroundTask),
	}
	c.mu.Lock()
	c.sessions[sid] = sess
	c.mu.Unlock()
	return sess
}

// turnSeq numbers turns across clients: a conversation may go on in another one.
var turnSeq atomic.Uint64

func (s *Session) nextSeq() uint64 { return s.client.seq.Add(1) }
func (s *Session) emit(ev Event) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
	if s.parent != nil && s.client != nil {
		s.client.mu.Lock()
		cb := s.client.onChildSessionEvent
		s.client.mu.Unlock()
		if cb != nil {
			cb(*s.parent, s, ev)
		}
	}
}

func (s *Session) markReadyOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (s *Session) SessionID() string { return s.sessionID }
func (s *Session) ThreadID() string  { return s.threadID }
func (s *Session) Cwd() string       { return s.cwd }

func (s *Session) RuntimeMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runtimeMode
}

func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *Session) Effort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effort
}

func (s *Session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed
}

// EmitCommandOutputDelta streams an incremental command output chunk on the session,
// supporting background processes that continue emitting logs after a turn finishes.
func (s *Session) EmitCommandOutputDelta(turnID, itemID, delta string) bool {
	if delta == "" {
		return false
	}
	if !s.Alive() {
		return false
	}
	s.emit(CommandOutputDeltaEvent{
		SessionID: s.sessionID,
		TurnID:    turnID,
		ItemID:    itemID,
		Delta:     delta,
	})
	return true
}

// SwitchModel updates active model/effort when supported by capabilities.
func (s *Session) SwitchModel(model, effort string) error {
	if !s.client.Capabilities().SupportsInSessionModelSwitch {
		return ErrUnsupported
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionClosed
	}
	if strings.TrimSpace(model) != "" {
		s.model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		s.effort = strings.TrimSpace(effort)
	}
	s.mu.Unlock()
	return nil
}

// Fork creates a branched fake session inheriting model/effort/cwd when supported.
func (s *Session) Fork(newThreadID, model, effort, runtimeMode string) (*Session, error) {
	if !s.client.Capabilities().SupportsNativeFork {
		return nil, ErrUnsupported
	}
	s.mu.Lock()
	m, e, rm := s.model, s.effort, s.runtimeMode
	s.mu.Unlock()
	if strings.TrimSpace(model) != "" {
		m = model
	}
	if strings.TrimSpace(effort) != "" {
		e = effort
	}
	if strings.TrimSpace(runtimeMode) != "" {
		rm = runtimeMode
	}
	return s.client.OpenSession(SessionConfig{
		ThreadID:      newThreadID,
		Cwd:           s.cwd,
		RuntimeMode:   rm,
		Model:         m,
		Effort:        e,
		OnEvent:       s.onEvent,
		OnInteraction: s.onInteraction,
	}), nil
}

// StartTurn begins a scripted turn and returns its assigned turn ID immediately.
func (s *Session) StartTurn(ctx context.Context, in TurnInput) (string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", ErrSessionClosed
	}
	if s.active != nil {
		s.mu.Unlock()
		return "", ErrTurnBusy
	}
	turnID := strings.TrimSpace(in.TurnID)
	if turnID == "" {
		turnID = fmt.Sprintf("fake-turn-%d", turnSeq.Add(1))
	}
	in.SessionID = s.sessionID
	in.TurnID = turnID
	if strings.TrimSpace(in.Model) != "" {
		s.model = strings.TrimSpace(in.Model)
	}
	if strings.TrimSpace(in.Effort) != "" {
		s.effort = strings.TrimSpace(in.Effort)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Derive the turn context from the caller so cancellation propagates into
	// scripted turns and their pending interaction gates.
	turnCtx, cancel := context.WithCancel(ctx)
	turn := &activeTurn{
		sessionID:  s.sessionID,
		turnID:     turnID,
		input:      in,
		ctx:        turnCtx,
		cancel:     cancel,
		done:       make(chan struct{}),
		steerCh:    make(chan TurnInput, 8),
		steerReady: make(chan struct{}),
		intrReady:  make(chan struct{}),
	}
	s.active = turn
	s.mu.Unlock()

	s.client.recordTurn(in)
	script := s.defaultTurn
	if script == nil {
		script = s.client.nextTurnScript()
	}
	s.emit(TurnStartedEvent{SessionID: s.sessionID, TurnID: turnID, Prompt: in.Prompt})

	go s.runTurn(turn, script)
	return turnID, nil
}

func (s *Session) runTurn(turn *activeTurn, script TurnScript) {
	ctrl := &TurnController{sess: s, turn: turn}
	defer func() {
		turn.cancel()
		s.mu.Lock()
		if s.active == turn {
			s.active = nil
		}
		s.mu.Unlock()
		close(turn.done)
	}()

	if script == nil {
		itemID := turn.turnID + "-msg-1"
		txt := "Fake response: " + strings.TrimSpace(turn.input.Prompt)
		ctrl.EmitTextDelta(itemID, "", txt)
		ctrl.CompleteText(itemID, "", txt)
		ctrl.Complete()
		return
	}

	script(turn.ctx, ctrl)
	if turn.ctx.Err() != nil {
		ctrl.CompleteInterrupted()
	} else {
		ctrl.Complete()
	}
}

// SteerTurn delivers a mid-turn follow-up message if an active turn is running and steer is supported.
func (s *Session) SteerTurn(ctx context.Context, in TurnInput) (string, bool, error) {
	if !s.client.Capabilities().SupportsNonDestructiveSteer {
		return "", false, ErrUnsupported
	}
	s.mu.Lock()
	turn := s.active
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return "", false, ErrSessionClosed
	}
	if turn == nil {
		return "", false, nil
	}
	in.SessionID = s.sessionID
	in.TurnID = turn.turnID

	turn.mu.Lock()
	if turn.completed {
		turn.mu.Unlock()
		return "", false, nil
	}
	select {
	case turn.steerCh <- in:
		turn.mu.Unlock()
		s.client.recordTurn(in)
		return turn.turnID, true, nil
	default:
		turn.mu.Unlock()
	}
	select {
	case turn.steerCh <- in:
		s.client.recordTurn(in)
		return turn.turnID, true, nil
	case <-turn.done:
		return "", false, nil
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
}

// InterruptTurn cancels the currently running scripted turn if active.
func (s *Session) InterruptTurn(turnID string) error {
	s.mu.Lock()
	turn := s.active
	s.mu.Unlock()
	if turn == nil {
		return nil
	}
	if turnID != "" && turn.turnID != turnID {
		return nil
	}
	turn.cancel()
	<-turn.done
	return nil
}

// Compact validates capability support and emits a CompactionEvent on the session.
func (s *Session) Compact(fromTokens, toTokens int64) error {
	if err := s.client.RecordCompact(s.sessionID); err != nil {
		return err
	}
	s.emit(CompactionEvent{
		SessionID:           s.sessionID,
		ItemID:              fmt.Sprintf("fake-compact-%d", s.client.seq.Add(1)),
		CompactedFromTokens: fromTokens,
		CompactedToTokens:   toTokens,
	})
	return nil
}

// WaitIdle blocks until any active turn finishes.
func (s *Session) WaitIdle(ctx context.Context) error {
	s.mu.Lock()
	turn := s.active
	s.mu.Unlock()
	if turn == nil {
		return nil
	}
	select {
	case <-turn.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitSteerReady blocks until the active scripted turn calls AwaitSteer.
func (s *Session) WaitSteerReady(ctx context.Context) error {
	s.mu.Lock()
	turn := s.active
	s.mu.Unlock()
	if turn == nil {
		return nil
	}
	select {
	case <-turn.steerReady:
		return nil
	case <-turn.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitInterruptReady blocks until the active scripted turn calls AwaitInterrupt.
func (s *Session) WaitInterruptReady(ctx context.Context) error {
	s.mu.Lock()
	turn := s.active
	s.mu.Unlock()
	if turn == nil {
		return nil
	}
	select {
	case <-turn.intrReady:
		return nil
	case <-turn.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close closes the session, stops background tasks, and cancels any active turn.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	turn := s.active
	s.mu.Unlock()

	s.client.mu.Lock()
	if s.client.sessions[s.sessionID] == s {
		delete(s.client.sessions, s.sessionID)
	}
	s.client.mu.Unlock()

	if turn != nil {
		turn.cancel()
		<-turn.done
	}
	s.StopBackgroundTask("", "Session closed.")
	return nil
}
