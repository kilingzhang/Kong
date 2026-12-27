package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
)

// Options configures a reusable Claude Code CLI Client.
type Options struct {
	ExecutablePath string
	ConfigDir      string
	CommandEnv     map[string]string
	ControlTimeout time.Duration
	StartTimeout   time.Duration
	Handlers       Handlers
	ProcessFactory transport.ProcessFactory
}

// Handlers receives streaming events, permission prompts, interactive dialogs,
// control cancellations, and process exit notifications from a running Session.
type Handlers struct {
	OnEvent          func(ev protocol.Event)
	OnFrame          func(line []byte)
	OnCanUseTool     func(ctx context.Context, req protocol.CanUseToolRequest) map[string]any
	OnElicitation    func(ctx context.Context, requestID string, req protocol.MCPElicitationRequest) map[string]any
	OnUserDialog     func(ctx context.Context, requestID string, req protocol.UserDialogRequest) (map[string]any, error)
	OnControlCancel  func(requestID string)
	OnControlRequest func(ctx context.Context, req protocol.ControlRequestEnvelope) (map[string]any, error)
	OnExit           func(err error)
	OnSessionExit    func(session *Session, err error)
}

// SessionConfig configures launching a Claude Code CLI session via Client.
type SessionConfig struct {
	Cwd                   string
	Model                 string
	Effort                string
	ContextWindow         string
	FastMode              bool
	FastModeSet           bool
	Ultracode             bool
	AlwaysThinking        *bool
	AutoCompactWindow     int64
	RuntimeMode           string
	AllowedTools          []string
	DisallowedTools       []string
	NoBuiltinTools        bool
	AdditionalDirs        []string
	PluginDirs            []string
	DeveloperInstructions string
	SessionID             string
	ResumeSessionID       string
	ResumeSessionAt       string
	ForkSession           bool
	LaunchArgs            string
	Env                   map[string]string
	PromptSuggestions     bool
	BootTimeout           time.Duration
	ControlTimeout        time.Duration
	Handlers              *Handlers
}

// SpecSessionOptions starts a Session directly from a pre-built transport.LaunchSpec.
type SpecSessionOptions struct {
	Spec                 transport.LaunchSpec
	SessionID            string
	RequestPrefix        string
	PromptSuggestions    bool
	SupportedDialogKinds []string
	// Hooks are callback hooks by event, as the `initialize` request has them.
	// The CLI calls them with a `hook_callback` request (OnControlRequest).
	Hooks          map[string]any
	ControlTimeout time.Duration
	StartTimeout   time.Duration
	Handlers       Handlers
	ProcessFactory transport.ProcessFactory
}

// TurnResult summarizes the outcome of one prompt turn executed via Session.RunTurn or Client.Run.
type TurnResult struct {
	SessionID      string
	Text           string
	Subtype        string
	IsError        bool
	Errors         []string
	TerminalReason string
	APIErrorStatus int
	Usage          *protocol.ResultFrameUsage
	ModelUsage     json.RawMessage
}

// Client manages launching and forking Claude Code CLI sessions.
type Client struct {
	opts Options
}

// NewClient constructs a Client with the given defaults.
type turnOutcome struct {
	result *TurnResult
	err    error
}

type turnWaiter struct {
	text   strings.Builder
	doneCh chan turnOutcome
}

// NewClient constructs a Client with the given options.
func NewClient(opts Options) *Client {
	return &Client{opts: opts}
}

// Session wraps a running Claude Code CLI NDJSON process (`stream-json` mode).
type Session struct {
	mu               sync.Mutex
	conn             *transport.Conn
	sessionID        string
	nativeID         string
	initInfo         *protocol.SystemInitFrame
	ctrlTimeout      time.Duration
	handlers         Handlers
	waiter           *turnWaiter
	pendingCancelMap map[string]context.CancelFunc
	subscribers      []*EventStream
	closed           bool
}

func mergeHandlers(base Handlers, override *Handlers) Handlers {
	h := base
	if override == nil {
		return h
	}
	if override.OnEvent != nil {
		h.OnEvent = override.OnEvent
	}
	if override.OnFrame != nil {
		h.OnFrame = override.OnFrame
	}
	if override.OnCanUseTool != nil {
		h.OnCanUseTool = override.OnCanUseTool
	}
	if override.OnElicitation != nil {
		h.OnElicitation = override.OnElicitation
	}
	if override.OnUserDialog != nil {
		h.OnUserDialog = override.OnUserDialog
	}
	if override.OnControlCancel != nil {
		h.OnControlCancel = override.OnControlCancel
	}
	if override.OnControlRequest != nil {
		h.OnControlRequest = override.OnControlRequest
	}
	if override.OnExit != nil {
		h.OnExit = override.OnExit
	}
	if override.OnSessionExit != nil {
		h.OnSessionExit = override.OnSessionExit
	}
	return h
}

// OpenSession resolves the CLI executable, prepares the launch spec, spawns the CLI process,
// and completes the `initialize` control handshake.
func (c *Client) OpenSession(ctx context.Context, cfg SessionConfig) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	env := make(map[string]string)
	for k, v := range c.opts.CommandEnv {
		env[k] = v
	}
	for k, v := range cfg.Env {
		env[k] = v
	}

	execPath := strings.TrimSpace(c.opts.ExecutablePath)
	if execPath == "" {
		execPath = settings.ResolveExecutablePath("")
		if execPath == "" && c.opts.ProcessFactory == nil {
			return nil, errors.New("claude CLI executable not found in PATH")
		}
		if execPath == "" {
			execPath = "claude"
		}
	}

	envSlice := settings.BuildCleanEnvironment(settings.EnvOptions{
		ConfigDir:     c.opts.ConfigDir,
		Cwd:           cfg.Cwd,
		ConfiguredEnv: env,
	})

	spec := settings.BuildLaunchSpec(settings.LaunchParams{
		ExecutablePath:        execPath,
		ConfigDir:             c.opts.ConfigDir,
		Cwd:                   cfg.Cwd,
		Env:                   envSlice,
		Model:                 cfg.Model,
		Effort:                cfg.Effort,
		ContextWindow:         cfg.ContextWindow,
		FastMode:              cfg.FastMode,
		FastModeSet:           cfg.FastModeSet,
		Ultracode:             cfg.Ultracode,
		AlwaysThinking:        cfg.AlwaysThinking,
		AutoCompactWindow:     cfg.AutoCompactWindow,
		PromptSuggestions:     cfg.PromptSuggestions,
		LaunchArgs:            cfg.LaunchArgs,
		RuntimeMode:           cfg.RuntimeMode,
		AllowedTools:          cfg.AllowedTools,
		DisallowedTools:       cfg.DisallowedTools,
		NoBuiltinTools:        cfg.NoBuiltinTools,
		AdditionalDirs:        cfg.AdditionalDirs,
		PluginDirs:            cfg.PluginDirs,
		SessionID:             cfg.SessionID,
		ResumeNativeSessionID: cfg.ResumeSessionID,
		ResumeSessionAt:       cfg.ResumeSessionAt,
		ForkSession:           cfg.ForkSession,
		DeveloperInstructions: cfg.DeveloperInstructions,
	})

	ctrlTimeout := cfg.ControlTimeout
	if ctrlTimeout <= 0 {
		ctrlTimeout = c.opts.ControlTimeout
	}
	startTimeout := cfg.BootTimeout
	if startTimeout <= 0 {
		startTimeout = c.opts.StartTimeout
	}

	return StartSessionWithSpec(ctx, SpecSessionOptions{
		Spec:              spec,
		SessionID:         cfg.SessionID,
		PromptSuggestions: cfg.PromptSuggestions,
		ControlTimeout:    ctrlTimeout,
		StartTimeout:      startTimeout,
		Handlers:          mergeHandlers(c.opts.Handlers, cfg.Handlers),
		ProcessFactory:    c.opts.ProcessFactory,
	})
}

// StartSessionWithSpec launches a Session using a pre-built transport.LaunchSpec and completes
// the `initialize` control handshake.
func StartSessionWithSpec(ctx context.Context, opts SpecSessionOptions) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctrlTimeout := opts.ControlTimeout
	if ctrlTimeout <= 0 {
		ctrlTimeout = protocol.DefaultControlTimeout
	}
	startTimeout := opts.StartTimeout
	if startTimeout <= 0 {
		startTimeout = protocol.DefaultBootTimeout
	}

	sess := &Session{
		sessionID:        strings.TrimSpace(opts.SessionID),
		ctrlTimeout:      ctrlTimeout,
		handlers:         opts.Handlers,
		pendingCancelMap: make(map[string]context.CancelFunc),
	}

	bootCtx, cancelBoot := context.WithTimeout(ctx, startTimeout)
	defer cancelBoot()

	conn, err := transport.Start(bootCtx, opts.ProcessFactory, opts.Spec, transport.Options{
		RequestPrefix: opts.RequestPrefix,
		OnLine:        sess.handleLine,
		OnExit: func(_ *transport.Conn, exitErr error) {
			sess.handleExit(exitErr)
		},
	})
	if err != nil {
		return nil, err
	}
	sess.conn = conn

	initReq := map[string]any{
		"subtype": protocol.ControlSubtypeInitialize,
	}
	if len(opts.SupportedDialogKinds) > 0 {
		initReq["supportedDialogKinds"] = append([]string(nil), opts.SupportedDialogKinds...)
	} else if opts.Handlers.OnUserDialog != nil {
		initReq["supportedDialogKinds"] = []string{"resume_return"}
	}
	if opts.PromptSuggestions {
		initReq["promptSuggestions"] = true
	}
	if len(opts.Hooks) > 0 {
		initReq["hooks"] = opts.Hooks
	}
	initCtx, cancelInit := context.WithTimeout(ctx, startTimeout)
	defer cancelInit()
	initRaw, initErr := conn.SendControlRequest(initCtx, initReq)
	if initErr != nil {
		stderrTail := conn.StderrTail()
		_ = sess.Close()
		if protocol.DetectRootRefusal(stderrTail) {
			return nil, fmt.Errorf("claude initialize refused under root/sudo: %s", protocol.RootRefusalMarker)
		}
		if protocol.DetectConversationMissing(stderrTail) {
			return nil, fmt.Errorf("claude resume failed: %s", stderrTail)
		}
		return nil, fmt.Errorf("claude initialize failed: %w", initErr)
	}
	sess.applyInitPayload(initRaw)
	if sess.NativeSessionID() == "" && sess.sessionID != "" {
		sess.mu.Lock()
		if sess.nativeID == "" {
			sess.nativeID = sess.sessionID
		}
		sess.mu.Unlock()
	}
	return sess, nil
}

// Run opens a fresh session for one prompt, runs it to completion, and closes the process.
func (c *Client) Run(ctx context.Context, cfg SessionConfig, prompt string) (*TurnResult, error) {
	sess, err := c.OpenSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()
	return sess.RunTurn(ctx, prompt)
}

// ForkSession opens a new session branched from sourceSessionID (`--fork-session --resume <id>`).
func (c *Client) ForkSession(ctx context.Context, sourceSessionID string, cfg SessionConfig) (*Session, error) {
	if strings.TrimSpace(sourceSessionID) == "" {
		return nil, errors.New("sourceSessionID is required")
	}
	cfg.ResumeSessionID = strings.TrimSpace(sourceSessionID)
	cfg.ForkSession = true
	return c.OpenSession(ctx, cfg)
}

// ForkSessionWithSpec spawns a short-lived `--fork-session` process from spec, performs the
// `initialize` handshake to retrieve the newly forked native session ID, and closes it cleanly.
func ForkSessionWithSpec(ctx context.Context, spec transport.LaunchSpec, opts SpecSessionOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	startTimeout := opts.StartTimeout
	if startTimeout <= 0 {
		startTimeout = protocol.DefaultBootTimeout
	}
	forkCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()

	forkedIDCh := make(chan string, 1)
	conn, err := transport.Start(forkCtx, opts.ProcessFactory, spec, transport.Options{
		RequestPrefix: opts.RequestPrefix,
		OnLine: func(line []byte) {
			var frame struct {
				SessionID string `json:"session_id"`
			}
			if json.Unmarshal(line, &frame) == nil && strings.TrimSpace(frame.SessionID) != "" {
				select {
				case forkedIDCh <- strings.TrimSpace(frame.SessionID):
				default:
				}
			}
		},
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()

	initRaw, initErr := conn.SendControlRequest(forkCtx, map[string]any{
		"subtype": protocol.ControlSubtypeInitialize,
	})
	if initErr != nil {
		return "", fmt.Errorf("claude fork initialize failed: %w", initErr)
	}
	var initPayload struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(initRaw, &initPayload) == nil && strings.TrimSpace(initPayload.SessionID) != "" {
		return strings.TrimSpace(initPayload.SessionID), nil
	}
	select {
	case sid := <-forkedIDCh:
		return sid, nil
	case <-time.After(2 * time.Second):
		return "", errors.New("claude fork initialize did not return forked session_id")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// PID returns the OS process ID of the running CLI subprocess, or 0 if not active.
func (s *Session) PID() int {
	if s == nil || s.conn == nil {
		return 0
	}
	return s.conn.PID()
}

// StderrTail returns trailing captured CLI stderr output for error diagnostics.
func (s *Session) StderrTail() string {
	if s == nil || s.conn == nil {
		return ""
	}
	return s.conn.StderrTail()
}

// SessionID returns the logical or native session identifier bound to this Session.
func (s *Session) SessionID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nativeID != "" {
		return s.nativeID
	}
	return s.sessionID
}

// NativeSessionID returns the CLI's native session identifier learned from `initialize` or `system`.
func (s *Session) NativeSessionID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nativeID
}

// InitInfo returns the parsed `SystemInitFrame` received on boot or init frames.
func (s *Session) InitInfo() *protocol.SystemInitFrame {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.initInfo
}

// Conn exposes the underlying NDJSON transport connection.
func (s *Session) Conn() *transport.Conn {
	if s == nil {
		return nil
	}
	return s.conn
}

// Alive reports whether the CLI subprocess is still alive.
func (s *Session) Alive() bool {
	if s == nil || s.conn == nil {
		return false
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	return !closed && s.conn.Alive()
}

// SendUserMessage writes a raw NDJSON `user` frame onto stdin with optional uuid, session_id, and priority.
func (s *Session) SendUserMessage(uuid, sessionID, priority string, content any) error {
	if s == nil || s.conn == nil {
		return errors.New("claude session is not running")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = s.SessionID()
	}
	payload := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
		"parent_tool_use_id": nil,
	}
	if u := strings.TrimSpace(uuid); u != "" {
		payload["uuid"] = u
	}
	if sid != "" {
		payload["session_id"] = sid
	}
	if p := strings.TrimSpace(priority); p != "" {
		payload["priority"] = p
	}
	return s.conn.WriteJSON(payload)
}

// SendPrompt writes a plain-text `user` frame to start a turn asynchronously.
func (s *Session) SendPrompt(prompt string) error {
	return s.SendUserMessage(protocol.GenerateUUIDv4(), s.SessionID(), "", prompt)
}

// SendUserContent writes a multi-block or string `user` content payload with an explicit UUID.
func (s *Session) SendUserContent(uuid string, content any) error {
	if strings.TrimSpace(uuid) == "" {
		uuid = protocol.GenerateUUIDv4()
	}
	return s.SendUserMessage(uuid, s.SessionID(), "", content)
}

// Steer sends a high-priority mid-turn `user` message (`priority: "next"`) onto stdin.
func (s *Session) Steer(prompt string) error {
	return s.SendUserMessage(protocol.GenerateUUIDv4(), s.SessionID(), "next", prompt)
}

// RunTurn sends a plain-text prompt and waits for its terminal `result` frame.
func (s *Session) RunTurn(ctx context.Context, prompt string) (*TurnResult, error) {
	return s.RunTurnContent(ctx, prompt)
}

// RunTurnContent sends string or structured content blocks and waits for the terminal `result` frame.
func (s *Session) RunTurnContent(ctx context.Context, content any) (*TurnResult, error) {
	if s == nil || s.conn == nil {
		return nil, errors.New("claude session is not running")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	w := &turnWaiter{doneCh: make(chan turnOutcome, 1)}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("claude session is closed")
	}
	if s.waiter != nil {
		s.mu.Unlock()
		return nil, errors.New("another RunTurn call is already in flight on this session")
	}
	s.waiter = w
	s.mu.Unlock()

	if err := s.SendUserContent(protocol.GenerateUUIDv4(), content); err != nil {
		s.mu.Lock()
		if s.waiter == w {
			s.waiter = nil
		}
		s.mu.Unlock()
		return nil, err
	}

	select {
	case out := <-w.doneCh:
		return out.result, out.err
	case <-ctx.Done():
		s.mu.Lock()
		if s.waiter == w {
			s.waiter = nil
		}
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Close terminates the underlying CLI subprocess and releases subscriber streams.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for id, cancelFn := range s.pendingCancelMap {
		cancelFn()
		delete(s.pendingCancelMap, id)
	}
	conn := s.conn
	s.mu.Unlock()

	if conn != nil {
		return conn.Close()
	}
	return nil
}
