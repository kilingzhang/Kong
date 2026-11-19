//go:build !ios && !android

package claude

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

	"kong/internal/agentsvc"
)

var (
	_ agentsvc.ProviderDriver  = (*Driver)(nil)
	_ agentsvc.ProviderSession = (*Session)(nil)
)

// Options configures the persistent bidirectional Claude Code stream-json ProviderDriver.
type Options struct {
	ExecutablePath          string
	DefaultConfigDir        string
	ConfigDirs              map[string]string            // Per-providerInstanceID CLAUDE_CONFIG_DIR isolation.
	InstanceEnv             map[string]map[string]string // Explicit per-instance env overrides (e.g. configured ANTHROPIC_*).
	BaseEnv                 []string                     // Optional base env override for deterministic tests.
	IdleTimeout             time.Duration                // Defaults to DefaultIdleTimeout (30m).
	BootTimeout             time.Duration                // Defaults to DefaultBootTimeout.
	MCPRegistrationTimeout  time.Duration                // Defaults to DefaultMCPRegistrationTimeout.
	MCPToolTimeoutMs        int                          // Defaults to DefaultMCPToolTimeoutMs (65m).
	InterruptGrace          time.Duration                // Defaults to DefaultInterruptGrace.
	ProcessFactory          ProcessFactory               // Optional process factory override for deterministic NDJSON replay tests.
	ModelCatalog            []agentsvc.ModelOption       // Optional static/discovered model list.
	SkillCatalogProvider    func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
}

// Driver implements agentsvc.ProviderDriver for Claude Code using persistent bidirectional
// `stream-json` child processes, 30m idle exit guarded by DelegatedTaskWillWake, transparent
// `--resume`, `set_mcp_servers` control frames, `can_use_tool` in all modes, and clean env isolation.
type Driver struct {
	exePath       string
	defaultCfgDir string
	configDirs    map[string]string
	instanceEnv   map[string]map[string]string
	baseEnv       []string
	idleTimeout   time.Duration
	bootTimeout   time.Duration
	mcpRegTimeout time.Duration
	mcpTimeoutMs  int
	interruptWait time.Duration
	factory       ProcessFactory
	modelCatalog  []agentsvc.ModelOption
	skillCatalog  func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)

	mu              sync.RWMutex
	closed          bool
	sessions        map[*Session]struct{}
	discoveredModel map[string][]agentsvc.ModelOption
}

// NewDriver constructs a Claude Code ProviderDriver.
func NewDriver(opts Options) *Driver {
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	boot := opts.BootTimeout
	if boot <= 0 {
		boot = DefaultBootTimeout
	}
	mcpReg := opts.MCPRegistrationTimeout
	if mcpReg <= 0 {
		mcpReg = DefaultMCPRegistrationTimeout
	}
	mcpMs := opts.MCPToolTimeoutMs
	if mcpMs <= 0 {
		mcpMs = DefaultMCPToolTimeoutMs
	}
	intrGrace := opts.InterruptGrace
	if intrGrace <= 0 {
		intrGrace = DefaultInterruptGrace
	}
	factory := opts.ProcessFactory
	if factory == nil {
		factory = SpawnProcessGroup
	}
	cfgDirs := make(map[string]string, len(opts.ConfigDirs))
	for k, v := range opts.ConfigDirs {
		cfgDirs[k] = v
	}
	instEnv := make(map[string]map[string]string, len(opts.InstanceEnv))
	for k, m := range opts.InstanceEnv {
		cp := make(map[string]string, len(m))
		for ek, ev := range m {
			cp[ek] = ev
		}
		instEnv[k] = cp
	}
	return &Driver{
		exePath:         strings.TrimSpace(opts.ExecutablePath),
		defaultCfgDir:   strings.TrimSpace(opts.DefaultConfigDir),
		configDirs:      cfgDirs,
		instanceEnv:     instEnv,
		baseEnv:         opts.BaseEnv,
		idleTimeout:     idle,
		bootTimeout:     boot,
		mcpRegTimeout:   mcpReg,
		mcpTimeoutMs:    mcpMs,
		interruptWait:   intrGrace,
		factory:         factory,
		modelCatalog:    append([]agentsvc.ModelOption(nil), opts.ModelCatalog...),
		skillCatalog:    opts.SkillCatalogProvider,
		sessions:        make(map[*Session]struct{}),
		discoveredModel: make(map[string][]agentsvc.ModelOption),
	}
}

// Name returns `"claude"`.
func (d *Driver) Name() string {
	return agentsvc.DriverClaude
}

func (d *Driver) envForInstance(providerInstanceID string) []string {
	cfgDir := d.defaultCfgDir
	if custom, ok := d.configDirs[providerInstanceID]; ok && strings.TrimSpace(custom) != "" {
		cfgDir = strings.TrimSpace(custom)
	}
	return BuildCleanEnvironment(EnvOptions{
		ConfigDir:     cfgDir,
		ConfiguredEnv: d.instanceEnv[providerInstanceID],
		BaseEnv:       d.baseEnv,
	})
}

// OpenSession launches a warm bidirectional Claude CLI process (or resumes/forks one),
// completes `initialize`, registers MCP over stdin (`set_mcp_servers` with Bearer token and 65m timeout),
// and arms the 30-minute idle exit timer guarded by cfg.DelegatedTaskWillWake.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return nil, errors.New("claude driver closed")
	}
	d.mu.RUnlock()

	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "claude:default"
	}
	mode := agentsvc.NormalizeRuntimeMode(cfg.RuntimeMode)

	resumeID := strings.TrimSpace(cfg.ResumeNativeThreadID)
	forkFrom := strings.TrimSpace(cfg.ForkFromNativeThreadID)
	forkMode := false
	if forkFrom != "" {
		resumeID = forkFrom
		forkMode = true
	}

	s := &Session{
		driver:                d,
		sessionID:             strings.TrimSpace(cfg.SessionID),
		providerInstanceID:    instID,
		serverID:              strings.TrimSpace(cfg.ServerID),
		nativeThreadID:        resumeID,
		resumeAtTurnID:        strings.TrimSpace(cfg.ResumeAtTurnID),
		cwd:                   strings.TrimSpace(cfg.Cwd),
		runtimeMode:           mode,
		model:                 strings.TrimSpace(cfg.Profile.Model),
		effort:                strings.TrimSpace(cfg.Profile.Effort),
		serviceTier:           strings.TrimSpace(cfg.Profile.ServiceTier),
		developerInstr:        strings.TrimSpace(cfg.DeveloperInstructions),
		mcpEndpointURL:        strings.TrimSpace(cfg.MCPEndpointURL),
		mcpBearerToken:        strings.TrimSpace(cfg.MCPBearerToken),
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
	}

	if err := s.startProcess(ctx, resumeID, s.resumeAtTurnID, forkMode); err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()

	s.armIdleTimer()
	return s, nil
}

// ListModels returns discovered/configured Claude models, or agentsvc.ErrUnsupportedCapability if unavailable.
func (d *Driver) ListModels(_ context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if m := d.discoveredModel[strings.TrimSpace(providerInstanceID)]; len(m) > 0 {
		return append([]agentsvc.ModelOption(nil), m...), nil
	}
	if len(d.modelCatalog) > 0 {
		return append([]agentsvc.ModelOption(nil), d.modelCatalog...), nil
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// ListSkills returns Claude skills from an injected provider, or agentsvc.ErrUnsupportedCapability if unavailable.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error) {
	if d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// Close terminates all active Claude sessions and their process groups.
func (d *Driver) Close() error {
	d.mu.Lock()
	d.closed = true
	sessions := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.sessions = make(map[*Session]struct{})
	d.mu.Unlock()

	var firstErr error
	for _, s := range sessions {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type pendingControlCall struct {
	ch chan controlCallReply
}

type controlCallReply struct {
	response json.RawMessage
	err      error
}

type liveClaudeProcess struct {
	pipes      ProcessPipes
	stderrTail *ringTailBuffer

	writeMu sync.Mutex

	mu       sync.Mutex
	exited   bool
	exitErr  error
	pending  map[string]*pendingControlCall
	reqSeq   atomic.Int64
	doneCh   chan struct{}
	reqCtx   context.Context
	reqStop  context.CancelFunc

	onLine func(line []byte)
	onExit func(proc *liveClaudeProcess, err error)
}

func startLiveProcess(
	ctx context.Context,
	factory ProcessFactory,
	spec LaunchSpec,
	onLine func([]byte),
	onExit func(*liveClaudeProcess, error),
) (*liveClaudeProcess, error) {
	pipes, err := factory(ctx, spec)
	if err != nil {
		return nil, err
	}
	reqCtx, reqStop := context.WithCancel(context.Background())
	p := &liveClaudeProcess{
		pipes:      pipes,
		stderrTail: newRingTailBuffer(8 * 1024),
		pending:    make(map[string]*pendingControlCall),
		doneCh:     make(chan struct{}),
		reqCtx:     reqCtx,
		reqStop:    reqStop,
		onLine:     onLine,
		onExit:     onExit,
	}
	go p.readStderrLoop()
	go p.readStdoutLoop()
	return p, nil
}

func (p *liveClaudeProcess) Alive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.exited
}

func (p *liveClaudeProcess) readStderrLoop() {
	if p.pipes.Stderr == nil {
		return
	}
	defer func() { _ = p.pipes.Stderr.Close() }()
	sc := bufio.NewScanner(p.pipes.Stderr)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		_, _ = p.stderrTail.Write([]byte(sc.Text() + "\n"))
	}
}

func (p *liveClaudeProcess) readStdoutLoop() {
	var exitErr error
	defer func() {
		if p.pipes.Wait != nil {
			if wErr := p.pipes.Wait(); wErr != nil && exitErr == nil {
				exitErr = wErr
			}
		}
		p.failAllPending(exitErr)
		close(p.doneCh)
		if p.onExit != nil {
			p.onExit(p, exitErr)
		}
	}()

	if p.pipes.Stdout == nil {
		exitErr = io.EOF
		return
	}
	reader := bufio.NewReaderSize(p.pipes.Stdout, 64*1024)
	for {
		lineBytes, err := readBoundedNDJSONLine(reader, maxStreamJSONLineBytes)
		trimmed := bytes.TrimSpace(lineBytes)
		if len(trimmed) > 0 {
			p.dispatchStdoutLine(trimmed)
		}
		if err != nil {
			exitErr = err
			return
		}
	}
}

func (p *liveClaudeProcess) dispatchStdoutLine(line []byte) {
	if line[0] != '{' {
		return
	}
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}
	if head.Type == "control_response" {
		var env controlResponseEnvelope
		if json.Unmarshal(line, &env) == nil && env.Response.RequestID != "" {
			p.mu.Lock()
			pend := p.pending[env.Response.RequestID]
			delete(p.pending, env.Response.RequestID)
			p.mu.Unlock()
			if pend != nil {
				if env.Response.Subtype == "error" {
					msg := strings.TrimSpace(env.Response.Error)
					if msg == "" {
						msg = "claude control request failed"
					}
					pend.ch <- controlCallReply{err: errors.New(msg)}
				} else {
					pend.ch <- controlCallReply{response: env.Response.Response}
				}
			}
			return
		}
	}
	if p.onLine != nil {
		p.onLine(line)
	}
}

func (p *liveClaudeProcess) writeJSONLine(msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.pipes.Stdin == nil {
		return io.ErrClosedPipe
	}
	_, err = p.pipes.Stdin.Write(raw)
	return err
}

func (p *liveClaudeProcess) sendControlRequest(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	reqID := fmt.Sprintf("kong-ctl-%d", p.reqSeq.Add(1))
	pend := &pendingControlCall{ch: make(chan controlCallReply, 1)}

	p.mu.Lock()
	if p.exited {
		err := p.exitErr
		p.mu.Unlock()
		if err == nil {
			err = errors.New("claude process exited")
		}
		return nil, err
	}
	p.pending[reqID] = pend
	p.mu.Unlock()

	err := p.writeJSONLine(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    request,
	})
	if err != nil {
		p.mu.Lock()
		delete(p.pending, reqID)
		p.mu.Unlock()
		return nil, err
	}

	select {
	case rep := <-pend.ch:
		return rep.response, rep.err
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, reqID)
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (p *liveClaudeProcess) sendControlResponse(requestID string, response any, errMsg string) error {
	payload := map[string]any{
		"request_id": requestID,
	}
	if errMsg != "" {
		payload["subtype"] = "error"
		payload["error"] = errMsg
	} else {
		payload["subtype"] = "success"
		payload["response"] = response
	}
	return p.writeJSONLine(map[string]any{
		"type":     "control_response",
		"response": payload,
	})
}

func (p *liveClaudeProcess) failAllPending(err error) {
	if err == nil || errors.Is(err, io.EOF) {
		tail := p.stderrTail.String()
		if tail != "" {
			err = fmt.Errorf("claude process exited: %s", tail)
		} else {
			err = errors.New("claude process exited")
		}
	}
	p.mu.Lock()
	p.exited = true
	if p.exitErr == nil {
		p.exitErr = err
	}
	pending := p.pending
	p.pending = make(map[string]*pendingControlCall)
	p.mu.Unlock()

	p.reqStop()
	for _, pend := range pending {
		pend.ch <- controlCallReply{err: err}
	}
}

func (p *liveClaudeProcess) Close() error {
	p.mu.Lock()
	alreadyExited := p.exited
	p.mu.Unlock()

	p.reqStop()
	p.writeMu.Lock()
	if p.pipes.Stdin != nil {
		_ = p.pipes.Stdin.Close()
	}
	p.writeMu.Unlock()

	if !alreadyExited {
		select {
		case <-p.doneCh:
			if p.pipes.Kill != nil {
				_ = p.pipes.Kill()
			}
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
	if p.pipes.Kill != nil {
		_ = p.pipes.Kill()
	}
	select {
	case <-p.doneCh:
	case <-time.After(2 * time.Second):
	}
	return nil
}

// Session implements agentsvc.ProviderSession for one Claude Code conversation.
type Session struct {
	driver                *Driver
	sessionID             string
	providerInstanceID    string
	serverID              string
	cwd                   string
	runtimeMode           string
	developerInstr        string
	delegatedTaskWillWake func() bool
	onEvent               func(agentsvc.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentsvc.RequestDecision, error)

	mu             sync.Mutex
	proc           *liveClaudeProcess
	closed         bool
	idleExited     bool
	idleTimer      *time.Timer
	nativeThreadID string
	resumeAtTurnID string
	model          string
	effort         string
	serviceTier    string
	mcpEndpointURL string
	mcpBearerToken string

	turnSeq          atomic.Int64
	activeTurnID     string
	activeTurnDone   chan struct{}
	itemSeq          int64
	curStreamKind    string
	curStreamID      string
	curStreamText    string
	streamedThinking bool
	streamedText     bool
	inFlightTools    map[string]inFlightClaudeTool
	lastMsgUUID      string
}

type inFlightClaudeTool struct {
	ItemKind string
	StepKind agentsvc.StepKind
	ToolName string
	Command  string
	Cwd      string
}

func (s *Session) Driver() string             { return agentsvc.DriverClaude }
func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }
func (s *Session) ServerID() string           { return s.serverID }
func (s *Session) Cwd() string                { return s.cwd }
func (s *Session) RuntimeMode() string        { return s.runtimeMode }

func (s *Session) NativeThreadID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nativeThreadID
}

func (s *Session) CurrentModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *Session) CurrentEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effort
}

// Alive reports whether the warm underlying Claude CLI child process is currently running.
// After a 30m idle exit, Alive returns false (confirming zero resident idle processes) while
// subsequent StartTurn or SwitchModelInSession calls transparently relaunch with `--resume`.
func (s *Session) Alive() bool {
	s.mu.Lock()
	proc := s.proc
	closed := s.closed
	s.mu.Unlock()
	return !closed && proc != nil && proc.Alive()
}

// SetResumeSessionAt sets the rewind/resume anchor UUID used on the next transparent `--resume`.
func (s *Session) SetResumeSessionAt(messageUUID string) {
	s.mu.Lock()
	s.resumeAtTurnID = strings.TrimSpace(messageUUID)
	s.mu.Unlock()
}

func (s *Session) startProcess(ctx context.Context, resumeID, resumeAt string, forkSession bool) error {
	s.mu.Lock()
	model := s.model
	effort := s.effort
	mcpURL := s.mcpEndpointURL
	mcpTok := s.mcpBearerToken
	s.mu.Unlock()

	spec := BuildLaunchSpec(LaunchParams{
		ExecutablePath:        s.driver.exePath,
		Cwd:                   s.cwd,
		Env:                   s.driver.envForInstance(s.providerInstanceID),
		Model:                 model,
		Effort:                effort,
		RuntimeMode:           s.runtimeMode,
		ResumeNativeSessionID: resumeID,
		ResumeSessionAt:       resumeAt,
		ForkSession:           forkSession,
		DeveloperInstructions: s.developerInstr,
	})

	proc, err := startLiveProcess(ctx, s.driver.factory, spec, s.handleStreamLine, s.handleProcessExit)
	if err != nil {
		return err
	}

	// 1. Handshake `initialize` with startup boot timeout.
	initCtx, initCancel := context.WithTimeout(ctx, s.driver.bootTimeout)
	initResp, err := proc.sendControlRequest(initCtx, map[string]any{
		"subtype": ControlSubtypeInitialize,
	})
	initCancel()
	if err != nil {
		_ = proc.Close()
		return fmt.Errorf("claude initialize failed: %w", err)
	}
	s.captureInitMetadata(initResp)

	// 2. Register Kong MCP server over stdin via set_mcp_servers / mcp_set_servers
	// with Bearer Authorization header and 65m tool timeout (never in argv or env).
	if mcpURL != "" {
		if err := s.sendMCPServersControl(ctx, proc, mcpURL, mcpTok); err != nil {
			_ = proc.Close()
			return err
		}
	}

	s.mu.Lock()
	s.proc = proc
	s.idleExited = false
	s.mu.Unlock()
	return nil
}

func (s *Session) captureInitMetadata(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var parsed struct {
		SessionID string `json:"session_id"`
		Models    []struct {
			Value       string `json:"value"`
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			Name        string `json:"name"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	if sid := strings.TrimSpace(parsed.SessionID); sid != "" {
		s.mu.Lock()
		if s.nativeThreadID == "" {
			s.nativeThreadID = sid
		}
		s.mu.Unlock()
	}
	if len(parsed.Models) > 0 {
		models := make([]agentsvc.ModelOption, 0, len(parsed.Models))
		for _, m := range parsed.Models {
			id := strings.TrimSpace(m.Value)
			if id == "" {
				id = strings.TrimSpace(m.ID)
			}
			if id == "" {
				continue
			}
			name := strings.TrimSpace(m.DisplayName)
			if name == "" {
				name = strings.TrimSpace(m.Name)
			}
			if name == "" {
				name = id
			}
			models = append(models, agentsvc.ModelOption{
				ID:          id,
				Model:       id,
				DisplayName: name,
			})
		}
		if len(models) > 0 {
			s.driver.mu.Lock()
			s.driver.discoveredModel[s.providerInstanceID] = models
			s.driver.mu.Unlock()
		}
	}
}

func (s *Session) sendMCPServersControl(ctx context.Context, proc *liveClaudeProcess, endpointURL, bearerToken string) error {
	serverCfg := map[string]any{
		"type":    "http",
		"url":     strings.TrimSpace(endpointURL),
		"timeout": s.driver.mcpTimeoutMs,
	}
	if auth := formatBearerHeader(bearerToken); auth != "" {
		serverCfg["headers"] = map[string]string{
			"Authorization": auth,
		}
	}
	servers := map[string]any{
		"kong": serverCfg,
	}

	mcpCtx, cancel := context.WithTimeout(ctx, s.driver.mcpRegTimeout)
	defer cancel()

	// Send `mcp_set_servers` (real Claude Code CLI wire subtype); fall back to `set_mcp_servers` if rejected as unsupported.
	_, err := proc.sendControlRequest(mcpCtx, map[string]any{
		"subtype": ControlSubtypeMCPSetServers,
		"servers": servers,
	})
	if err != nil && isUnsupportedControlSubtypeErr(err) {
		_, err = proc.sendControlRequest(mcpCtx, map[string]any{
			"subtype": ControlSubtypeSetMCPServers,
			"servers": servers,
		})
	}
	if err != nil {
		return fmt.Errorf("claude set_mcp_servers failed: %w", err)
	}
	return nil
}

func (s *Session) ensureWarmProcess(ctx context.Context) (*liveClaudeProcess, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("claude session closed")
	}
	if s.proc != nil && s.proc.Alive() {
		proc := s.proc
		s.mu.Unlock()
		return proc, nil
	}
	resumeID := s.nativeThreadID
	resumeAt := s.resumeAtTurnID
	s.mu.Unlock()

	// Transparent `--resume <nativeSessionId>` (plus `--resume-session-at` when set) after 30m idle exit.
	if err := s.startProcess(ctx, resumeID, resumeAt, false); err != nil {
		return nil, err
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	return proc, nil
}

func (s *Session) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleTimerLocked()
	if s.closed || s.activeTurnID != "" || s.proc == nil {
		return
	}
	timeout := s.driver.idleTimeout
	s.idleTimer = time.AfterFunc(timeout, s.onIdleTimeout)
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if s.closed || s.activeTurnID != "" || s.proc == nil {
		s.idleTimer = nil
		s.mu.Unlock()
		return
	}
	guard := s.delegatedTaskWillWake
	s.mu.Unlock()

	// Match t3code ProviderSessionManager's delegatedTaskWillWake guard:
	// while a delegated child task will wake this parent session, keep the process warm and re-arm.
	if guard != nil && guard() {
		s.armIdleTimer()
		return
	}

	s.mu.Lock()
	if s.closed || s.activeTurnID != "" || s.proc == nil {
		s.mu.Unlock()
		return
	}
	proc := s.proc
	s.proc = nil
	s.idleExited = true
	s.idleTimer = nil
	s.mu.Unlock()

	_ = proc.Close()
}

func (s *Session) handleProcessExit(proc *liveClaudeProcess, exitErr error) {
	s.mu.Lock()
	if s.proc == proc {
		s.proc = nil
	}
	activeTurn := s.activeTurnID
	activeDone := s.activeTurnDone
	nativeID := s.nativeThreadID
	idleExited := s.idleExited
	closed := s.closed
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.inFlightTools = nil
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()

	if activeTurn != "" {
		s.flushOpenStreamItem(nativeID, activeTurn)
		status := "failed"
		errMsg := ""
		if exitErr != nil {
			errMsg = exitErr.Error()
		}
		if closed || idleExited {
			status = "interrupted"
			errMsg = ""
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "turn_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    activeTurn,
			Status:    status,
			Error:     errMsg,
		})
		if activeDone != nil {
			close(activeDone)
		}
	}
}

// SwitchModelInSession performs a zero-restart hot switch inside the live Claude process
// via `set_model`, `apply_flag_settings({effortLevel})`, and `get_settings` readback verification.
func (s *Session) SwitchModelInSession(ctx context.Context, model, effort, serviceTier string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	proc, err := s.ensureWarmProcess(ctx)
	if err != nil {
		return err
	}

	reqModel := strings.TrimSpace(model)
	reqEffort := strings.TrimSpace(effort)
	reqTier := strings.TrimSpace(serviceTier)

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()

	if reqModel != "" {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeSetModel,
			"model":   reqModel,
		}); err != nil {
			return fmt.Errorf("claude set_model failed: %w", err)
		}
	}

	if reqEffort != "" {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeApplyFlagSettings,
			"settings": map[string]any{
				"effortLevel": reqEffort,
			},
		}); err != nil {
			return fmt.Errorf("claude apply_flag_settings failed: %w", err)
		}
	}

	if reqModel != "" || reqEffort != "" {
		rawReadback, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeGetSettings,
		})
		if err != nil {
			if !isUnsupportedControlSubtypeErr(err) {
				return fmt.Errorf("claude get_settings readback failed: %w", err)
			}
		} else if len(rawReadback) > 0 {
			var rb settingsReadback
			if json.Unmarshal(rawReadback, &rb) == nil {
				if reqModel != "" && strings.TrimSpace(rb.Effective.Model) != "" &&
					!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), reqModel) {
					return &SettingsReadbackMismatchError{
						Field:    "model",
						Expected: reqModel,
						Actual:   strings.TrimSpace(rb.Effective.Model),
					}
				}
				if reqEffort != "" && strings.TrimSpace(rb.Effective.EffortLevel) != "" &&
					!strings.EqualFold(strings.TrimSpace(rb.Effective.EffortLevel), reqEffort) {
					return &SettingsReadbackMismatchError{
						Field:    "effortLevel",
						Expected: reqEffort,
						Actual:   strings.TrimSpace(rb.Effective.EffortLevel),
					}
				}
			}
		}
	}

	s.mu.Lock()
	if reqModel != "" {
		s.model = reqModel
	}
	if reqEffort != "" {
		s.effort = reqEffort
	}
	if reqTier != "" {
		s.serviceTier = reqTier
	}
	s.mu.Unlock()
	s.armIdleTimer()
	return nil
}

// AttachMCP sends a `set_mcp_servers` control frame with `Authorization: Bearer <token>` and
// 65m tool timeout over stdin to the warm Claude process.
func (s *Session) AttachMCP(ctx context.Context, endpointURL, bearerToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ep := strings.TrimSpace(endpointURL)
	tok := strings.TrimSpace(bearerToken)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("claude session closed")
	}
	s.mcpEndpointURL = ep
	s.mcpBearerToken = tok
	proc := s.proc
	s.mu.Unlock()

	if proc == nil || !proc.Alive() || ep == "" {
		return nil
	}
	return s.sendMCPServersControl(ctx, proc, ep, tok)
}

// StartTurn writes a user prompt frame to the warm persistent Claude CLI process (transparently
// relaunching with `--resume <nativeSessionId>` if previously closed on 30m idle timeout) and
// streams events asynchronously until the `result` frame completes the turn.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	proc, err := s.ensureWarmProcess(ctx)
	if err != nil {
		return "", err
	}

	// Apply per-turn model/effort hot-switch if requested.
	s.mu.Lock()
	curModel := s.model
	curEffort := s.effort
	s.mu.Unlock()
	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	if (wantModel != "" && wantModel != curModel) || (wantEffort != "" && wantEffort != curEffort) {
		if err := s.SwitchModelInSession(ctx, wantModel, wantEffort, req.ServiceTier); err != nil {
			return "", err
		}
		proc, err = s.ensureWarmProcess(ctx)
		if err != nil {
			return "", err
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("claude session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("claude session already has an active turn")
	}
	s.stopIdleTimerLocked()
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = fmt.Sprintf("claude-turn-%d", s.turnSeq.Add(1))
	}
	nativeID := s.nativeThreadID
	s.activeTurnID = turnID
	s.activeTurnDone = make(chan struct{})
	s.curStreamKind = ""
	s.curStreamID = ""
	s.curStreamText = ""
	s.streamedThinking = false
	s.streamedText = false
	s.inFlightTools = make(map[string]inFlightClaudeTool)
	s.mu.Unlock()

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	userMsg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudePromptText(req),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}

	if err := proc.writeJSONLine(userMsg); err != nil {
		s.mu.Lock()
		done := s.activeTurnDone
		s.activeTurnID = ""
		s.activeTurnDone = nil
		s.mu.Unlock()
		if done != nil {
			close(done)
		}
		s.armIdleTimer()
		return "", err
	}
	return turnID, nil
}

// SteerTurn injects an active steering user message into the warm bidirectional stream-json
// process if a turn is running, or delegates to StartTurn when idle.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.mu.Lock()
	activeTurn := s.activeTurnID
	proc := s.proc
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	if activeTurn == "" || proc == nil || !proc.Alive() {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}

	userMsg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudePromptText(req),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}
	if err := proc.writeJSONLine(userMsg); err != nil {
		return "", false, err
	}
	return activeTurn, true, nil
}

// InterruptTurn sends a `control_request` interrupt frame to Claude; if the turn does not
// settle within the interrupt grace period, tears down the entire dedicated process group tree.
func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	proc := s.proc
	doneCh := s.activeTurnDone
	s.mu.Unlock()

	if proc == nil || !proc.Alive() {
		return nil
	}

	intrCtx, cancel := context.WithTimeout(ctx, s.driver.interruptWait)
	defer cancel()
	_, intrErr := proc.sendControlRequest(intrCtx, map[string]any{
		"subtype": ControlSubtypeInterrupt,
	})

	if doneCh != nil {
		select {
		case <-doneCh:
			return intrErr
		case <-time.After(s.driver.interruptWait):
			// Full process-group teardown when interrupt does not settle gracefully.
			_ = proc.Close()
		case <-ctx.Done():
			_ = proc.Close()
			return ctx.Err()
		}
	} else if intrErr != nil {
		_ = proc.Close()
	}
	return intrErr
}

// ForkSession branches an existing native Claude session using `--resume <sourceID> --fork-session`
// (plus `--resume-session-at` when LastTurnID is specified) and returns the new native session ID.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	srcID := strings.TrimSpace(opts.SourceNativeThreadID)
	if srcID == "" {
		srcID = s.nativeThreadID
	}
	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = s.cwd
	}
	model := strings.TrimSpace(opts.Model)
	if model == "" {
		model = s.model
	}
	effort := strings.TrimSpace(opts.Effort)
	if effort == "" {
		effort = s.effort
	}
	mode := strings.TrimSpace(opts.RuntimeMode)
	if mode == "" {
		mode = s.runtimeMode
	}
	s.mu.Unlock()

	if srcID == "" {
		return "", errors.New("claude forkSession requires a source native session ID")
	}

	spec := BuildLaunchSpec(LaunchParams{
		ExecutablePath:        s.driver.exePath,
		Cwd:                   cwd,
		Env:                   s.driver.envForInstance(s.providerInstanceID),
		Model:                 model,
		Effort:                effort,
		RuntimeMode:           mode,
		ResumeNativeSessionID: srcID,
		ResumeSessionAt:       strings.TrimSpace(opts.LastTurnID),
		ForkSession:           true,
	})

	forkedIDCh := make(chan string, 1)
	proc, err := startLiveProcess(ctx, s.driver.factory, spec, func(line []byte) {
		var frame struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(line, &frame) == nil && frame.SessionID != "" {
			select {
			case forkedIDCh <- strings.TrimSpace(frame.SessionID):
			default:
			}
		}
	}, nil)
	if err != nil {
		return "", err
	}
	defer proc.Close()

	initCtx, cancel := context.WithTimeout(ctx, s.driver.bootTimeout)
	defer cancel()
	resp, err := proc.sendControlRequest(initCtx, map[string]any{
		"subtype": ControlSubtypeInitialize,
	})
	if err != nil {
		return "", fmt.Errorf("claude forkSession initialize failed: %w", err)
	}
	var initParsed struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(resp, &initParsed) == nil && strings.TrimSpace(initParsed.SessionID) != "" {
		return strings.TrimSpace(initParsed.SessionID), nil
	}
	select {
	case sid := <-forkedIDCh:
		return sid, nil
	case <-time.After(2 * time.Second):
		return "", errors.New("claude forkSession did not emit forked session_id")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Close permanently closes the session, cancels the idle timer, and tears down the full process group.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.stopIdleTimerLocked()
	proc := s.proc
	s.proc = nil
	s.mu.Unlock()

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	if proc != nil {
		return proc.Close()
	}
	return nil
}

func (s *Session) handleStreamLine(line []byte) {
	var head struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype,omitempty"`
		SessionID string `json:"session_id,omitempty"`
		UUID      string `json:"uuid,omitempty"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}

	if sid := strings.TrimSpace(head.SessionID); sid != "" {
		s.mu.Lock()
		if s.nativeThreadID == "" || head.Type == "system" {
			s.nativeThreadID = sid
		}
		s.mu.Unlock()
	}
	if head.UUID != "" {
		s.mu.Lock()
		s.lastMsgUUID = head.UUID
		s.mu.Unlock()
	}

	switch head.Type {
	case "control_request":
		var env controlRequestEnvelope
		if json.Unmarshal(line, &env) == nil {
			go s.handleInboundControlRequest(env)
		}

	case "system":
		// `system:init` updates session_id and model metadata if emitted.
		if head.Subtype == "init" {
			var sysInit struct {
				SessionID string `json:"session_id"`
				Model     string `json:"model"`
			}
			if json.Unmarshal(line, &sysInit) == nil {
				s.mu.Lock()
				if strings.TrimSpace(sysInit.SessionID) != "" {
					s.nativeThreadID = strings.TrimSpace(sysInit.SessionID)
				}
				if s.model == "" && strings.TrimSpace(sysInit.Model) != "" {
					s.model = strings.TrimSpace(sysInit.Model)
				}
				s.mu.Unlock()
			}
		}

	case "stream_event":
		s.handleStreamEvent(line)

	case "assistant":
		s.handleAssistantFrame(line)

	case "user":
		s.handleUserFrame(line)

	case "result":
		s.handleResultFrame(line)
	}
}

func (s *Session) handleInboundControlRequest(env controlRequestEnvelope) {
	s.mu.Lock()
	proc := s.proc
	turnID := s.activeTurnID
	s.mu.Unlock()
	if proc == nil {
		return
	}

	var reqHead struct {
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(env.Request, &reqHead) != nil {
		_ = proc.sendControlResponse(env.RequestID, nil, "invalid control_request payload")
		return
	}

	switch reqHead.Subtype {
	case ControlSubtypeCanUseTool:
		var payload canUseToolPayload
		if err := json.Unmarshal(env.Request, &payload); err != nil {
			_ = proc.sendControlResponse(env.RequestID, nil, err.Error())
			return
		}
		resp := s.evaluateCanUseTool(proc.reqCtx, turnID, payload)
		_ = proc.sendControlResponse(env.RequestID, resp, "")

	default:
		// Hook / Stop / unknown control callbacks default to continue cleanly.
		_ = proc.sendControlResponse(env.RequestID, map[string]any{"continue": true}, "")
	}
}

func (s *Session) evaluateCanUseTool(ctx context.Context, turnID string, payload canUseToolPayload) map[string]any {
	toolName := strings.TrimSpace(payload.ToolName)
	isAskUser := strings.EqualFold(toolName, "AskUserQuestion")

	var updatedInput map[string]any
	if len(payload.Input) > 0 {
		_ = json.Unmarshal(payload.Input, &updatedInput)
	}
	if updatedInput == nil {
		updatedInput = map[string]any{}
	}

	kind := agentsvc.PendingRequestCommandExecution
	commandStr := ""
	switch strings.ToLower(toolName) {
	case "askuserquestion":
		kind = agentsvc.PendingRequestUserInput
	case "edit", "write", "multiedit", "notebookedit":
		kind = agentsvc.PendingRequestFileChange
	case "bash":
		kind = agentsvc.PendingRequestCommandExecution
		if cmd, ok := updatedInput["command"].(string); ok {
			commandStr = cmd
		}
	default:
		if strings.HasPrefix(toolName, "mcp__") {
			kind = agentsvc.PendingRequestDynamicToolCall
		}
	}

	// `can_use_tool` is installed in ALL modes (including full-access/bypassPermissions) so
	// AskUserQuestion ALWAYS surfaces through OnApproval, and HookChain soft-gates can deny tools synchronously.
	if s.onApproval != nil {
		req := agentsvc.ApprovalRequest{
			RequestID:   payload.ToolUseID,
			TurnID:      turnID,
			ItemID:      payload.ToolUseID,
			Kind:        kind,
			ToolName:    toolName,
			Command:     commandStr,
			Cwd:         s.cwd,
			Arguments:   payload.Input,
			IsUserInput: isAskUser,
		}
		dec, err := s.onApproval(ctx, req)
		if err != nil {
			return map[string]any{
				"behavior": "deny",
				"message":  err.Error(),
			}
		}
		action := strings.ToLower(strings.TrimSpace(dec.Action))
		if action == "deny" || action == "decline" || action == "reject" || action == "cancel" {
			return map[string]any{
				"behavior": "deny",
				"message":  "Tool execution denied by user or scheduler gate.",
			}
		}
		if isAskUser && len(dec.Answers) > 0 {
			flatAnswers := make(map[string]string, len(dec.Answers))
			for q, vals := range dec.Answers {
				flatAnswers[q] = strings.Join(vals, ", ")
			}
			updatedInput["answers"] = flatAnswers
		}
		return map[string]any{
			"behavior":     "allow",
			"updatedInput": updatedInput,
		}
	}

	if isAskUser {
		return map[string]any{
			"behavior": "deny",
			"message":  "No interactive user input handler is attached for AskUserQuestion.",
		}
	}
	if s.runtimeMode == agentsvc.RuntimeModeFullAccess {
		return map[string]any{
			"behavior":     "allow",
			"updatedInput": updatedInput,
		}
	}
	return map[string]any{
		"behavior": "deny",
		"message":  "No approval handler configured for restricted runtime mode.",
	}
}

func (s *Session) handleStreamEvent(line []byte) {
	var frame struct {
		Event struct {
			Type  string `json:"type"`
			Delta struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		} `json:"event"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return
	}
	if frame.Event.Type != "content_block_delta" {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch frame.Event.Delta.Type {
	case "thinking_delta":
		if frame.Event.Delta.Thinking != "" {
			s.mu.Lock()
			s.streamedThinking = true
			s.mu.Unlock()
			s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", frame.Event.Delta.Thinking)
		}
	case "text_delta":
		if frame.Event.Delta.Text != "" {
			s.mu.Lock()
			s.streamedText = true
			s.mu.Unlock()
			s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", frame.Event.Delta.Text)
		}
	}
}

func (s *Session) handleAssistantFrame(line []byte) {
	var frame struct {
		Message struct {
			Content []struct {
				Type      string          `json:"type"`
				ID        string          `json:"id,omitempty"`
				ToolUseID string          `json:"tool_use_id,omitempty"`
				Name      string          `json:"name,omitempty"`
				Input     json.RawMessage `json:"input,omitempty"`
				Content   json.RawMessage `json:"content,omitempty"`
				IsError   bool            `json:"is_error,omitempty"`
				Text      string          `json:"text,omitempty"`
				Thinking  string          `json:"thinking,omitempty"`
			} `json:"content"`
		} `json:"message"`
		ToolUseResult json.RawMessage `json:"tool_use_result,omitempty"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	hadStreamedThinking := s.streamedThinking
	hadStreamedText := s.streamedText
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()

	for _, blk := range frame.Message.Content {
		switch blk.Type {
		case "thinking":
			if !hadStreamedThinking && blk.Thinking != "" {
				s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", blk.Thinking)
			}

		case "text":
			if !hadStreamedText && blk.Text != "" {
				s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", blk.Text)
			}

		case "tool_use":
			s.flushOpenStreamItem(nativeID, turnID)
			itemKind := "mcp_tool"
			stepKind := agentsvc.StepKindToolCall
			cmdStr := ""
			toolCwd := s.cwd
			if strings.EqualFold(blk.Name, "Bash") {
				itemKind = "command"
				stepKind = agentsvc.StepKindCommand
				var inObj struct {
					Command string `json:"command"`
					Cwd     string `json:"cwd"`
				}
				if json.Unmarshal(blk.Input, &inObj) == nil {
					cmdStr = inObj.Command
					if strings.TrimSpace(inObj.Cwd) != "" {
						toolCwd = strings.TrimSpace(inObj.Cwd)
					}
				}
			} else if strings.EqualFold(blk.Name, "Edit") || strings.EqualFold(blk.Name, "Write") ||
				strings.EqualFold(blk.Name, "MultiEdit") || strings.EqualFold(blk.Name, "NotebookEdit") {
				itemKind = "file_change"
				stepKind = agentsvc.StepKindFileChange
			}

			if strings.TrimSpace(blk.ID) != "" {
				s.mu.Lock()
				if s.inFlightTools == nil {
					s.inFlightTools = make(map[string]inFlightClaudeTool)
				}
				s.inFlightTools[blk.ID] = inFlightClaudeTool{
					ItemKind: itemKind,
					StepKind: stepKind,
					ToolName: blk.Name,
					Command:  cmdStr,
					Cwd:      toolCwd,
				}
				s.mu.Unlock()
			}

			item := &agentsvc.TurnItem{
				ID:       blk.ID,
				Kind:     itemKind,
				ToolName: blk.Name,
				Command:  cmdStr,
				Cwd:      toolCwd,
				Status:   "running",
			}
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_started",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    blk.ID,
				Status:    "running",
				Item:      item,
			})
			s.emitStep(agentsvc.StepEvent{
				TurnID:   turnID,
				ItemID:   blk.ID,
				Kind:     stepKind,
				ToolName: blk.Name,
				Command:  cmdStr,
				Cwd:      toolCwd,
			})

		case "tool_result", "mcp_tool_result":
			id := strings.TrimSpace(blk.ToolUseID)
			if id == "" {
				id = strings.TrimSpace(blk.ID)
			}
			s.emitToolResult(nativeID, turnID, id, blk.Content, blk.IsError, frame.ToolUseResult)
		}
	}
}

func (s *Session) handleUserFrame(line []byte) {
	var frame struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		ToolUseResult json.RawMessage `json:"tool_use_result,omitempty"`
	}
	if json.Unmarshal(line, &frame) != nil || len(frame.Message.Content) == 0 {
		return
	}
	trimmed := bytes.TrimSpace(frame.Message.Content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return
	}

	var blocks []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	if json.Unmarshal(trimmed, &blocks) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()

	for _, blk := range blocks {
		if blk.Type != "tool_result" && blk.Type != "mcp_tool_result" {
			continue
		}
		s.emitToolResult(nativeID, turnID, strings.TrimSpace(blk.ToolUseID), blk.Content, blk.IsError, frame.ToolUseResult)
	}
}

func (s *Session) emitToolResult(nativeID, turnID, toolUseID string, rawContent json.RawMessage, isError bool, rawToolUseResult json.RawMessage) {
	if toolUseID == "" {
		return
	}
	s.flushOpenStreamItem(nativeID, turnID)

	s.mu.Lock()
	meta, hasMeta := s.inFlightTools[toolUseID]
	delete(s.inFlightTools, toolUseID)
	s.mu.Unlock()

	if !hasMeta {
		meta = inFlightClaudeTool{
			ItemKind: "mcp_tool",
			StepKind: agentsvc.StepKindToolCall,
			Cwd:      s.cwd,
		}
	}
	if meta.Cwd == "" {
		meta.Cwd = s.cwd
	}

	contentText := extractClaudeToolContent(rawContent)
	stdoutText, stderrText, explicitExit := parseClaudeToolUseResult(rawToolUseResult)

	output := contentText
	if output == "" {
		switch {
		case stdoutText != "" && stderrText != "":
			output = stdoutText + "\n" + stderrText
		case stdoutText != "":
			output = stdoutText
		case stderrText != "":
			output = stderrText
		}
	}

	exitCode := explicitExit
	if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil {
		code := int32(0)
		if isError {
			code = 1
		}
		exitCode = &code
	}

	failed := isError || (exitCode != nil && *exitCode != 0)
	status := "completed"
	if failed {
		status = "failed"
	}

	stderrTail := stderrText
	if stderrTail == "" && failed {
		stderrTail = output
	}
	stderrTail = agentsvc.CapUTF8BytesTail(stderrTail, agentsvc.MaxHandoffCommandTailBytes)

	item := &agentsvc.TurnItem{
		ID:       toolUseID,
		Kind:     meta.ItemKind,
		ToolName: meta.ToolName,
		Command:  meta.Command,
		Cwd:      meta.Cwd,
		Output:   output,
		ExitCode: exitCode,
		Status:   status,
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    toolUseID,
		Status:    status,
		Item:      item,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:     turnID,
		ItemID:     toolUseID,
		Kind:       meta.StepKind,
		ToolName:   meta.ToolName,
		Command:    meta.Command,
		Cwd:        meta.Cwd,
		ExitCode:   exitCode,
		StderrTail: stderrTail,
		Output:     output,
	})
}

func extractClaudeToolContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if p.Text != "" {
					lines = append(lines, p.Text)
				}
			}
			return strings.Join(lines, "\n")
		}
	}
	return string(trimmed)
}

func parseClaudeToolUseResult(raw json.RawMessage) (stdout, stderr string, exitCode *int32) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", nil
	}
	var obj struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode *int32 `json:"exitCode"`
		ExitSnk  *int32 `json:"exit_code"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", "", nil
	}
	ec := obj.ExitCode
	if ec == nil {
		ec = obj.ExitSnk
	}
	return obj.Stdout, obj.Stderr, ec
}

func (s *Session) handleResultFrame(line []byte) {
	var res struct {
		Subtype   string   `json:"subtype"` // "success" | "error_*"
		IsError   bool     `json:"is_error"`
		Result    string   `json:"result"`
		Errors    []string `json:"errors"`
		SessionID string   `json:"session_id"`
		Usage     *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(line, &res) != nil {
		return
	}

	s.mu.Lock()
	if sid := strings.TrimSpace(res.SessionID); sid != "" {
		s.nativeThreadID = sid
	}
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	doneCh := s.activeTurnDone
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.inFlightTools = nil
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()

	s.flushOpenStreamItem(nativeID, turnID)

	if res.Usage != nil {
		inTok := res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
		outTok := res.Usage.OutputTokens
		total := inTok + outTok
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "token_usage_updated",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			TokenUsage: &agentsvc.TokenUsageSnapshot{
				TotalTokens:       total,
				InputTokens:       inTok,
				CachedInputTokens: res.Usage.CacheReadInputTokens,
				OutputTokens:      outTok,
			},
		})
		s.emitStep(agentsvc.StepEvent{
			TurnID:      turnID,
			Kind:        agentsvc.StepKindTokenUsage,
			TokensDelta: total,
			TotalTokens: total,
		})
	}

	status := "completed"
	errMsg := ""
	if res.IsError || (res.Subtype != "" && res.Subtype != "success") {
		if strings.Contains(strings.ToLower(res.Subtype), "interrupt") {
			status = "interrupted"
		} else {
			status = "failed"
			if len(res.Errors) > 0 {
				errMsg = strings.Join(res.Errors, "; ")
			} else if strings.TrimSpace(res.Result) != "" {
				errMsg = strings.TrimSpace(res.Result)
			} else {
				errMsg = "claude turn failed: " + res.Subtype
			}
		}
	}

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errMsg,
	})
	if doneCh != nil {
		close(doneCh)
	}
	s.armIdleTimer()
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, delta string) {
	s.mu.Lock()
	var preClose *agentsvc.SessionEvent
	var started *agentsvc.TurnItem
	if s.curStreamKind != itemKind {
		if ev, ok := s.closeOpenStreamLocked(nativeID, turnID); ok {
			preClose = &ev
		}
		s.itemSeq++
		itemID := fmt.Sprintf("%s-%s-%d", turnID, itemKind, s.itemSeq)
		s.curStreamKind = itemKind
		s.curStreamID = itemID
		s.curStreamText = delta
		started = &agentsvc.TurnItem{
			ID:     itemID,
			Kind:   itemKind,
			Status: "running",
		}
	} else {
		s.curStreamText += delta
	}
	curID := s.curStreamID
	s.mu.Unlock()

	if preClose != nil {
		s.emitEvent(*preClose)
	}
	if started != nil {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_started",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    curID,
			Status:    itemKind,
			Item:      started,
		})
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      deltaType,
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    curID,
		Status:    itemKind,
		Delta:     delta,
	})
}

func (s *Session) flushOpenStreamItem(nativeID, turnID string) {
	s.mu.Lock()
	ev, ok := s.closeOpenStreamLocked(nativeID, turnID)
	s.mu.Unlock()
	if ok {
		s.emitEvent(ev)
	}
}

func (s *Session) closeOpenStreamLocked(nativeID, turnID string) (agentsvc.SessionEvent, bool) {
	if s.curStreamKind == "" || s.curStreamID == "" {
		return agentsvc.SessionEvent{}, false
	}
	item := &agentsvc.TurnItem{
		ID:     s.curStreamID,
		Kind:   s.curStreamKind,
		Status: "completed",
	}
	if s.curStreamKind == "thought" {
		item.ThoughtText = s.curStreamText
	} else {
		item.Text = s.curStreamText
	}
	ev := agentsvc.SessionEvent{
		Type:      "item_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    s.curStreamID,
		Status:    "completed",
		Item:      item,
	}
	s.curStreamKind = ""
	s.curStreamID = ""
	s.curStreamText = ""
	return ev, true
}

func (s *Session) emitEvent(ev agentsvc.SessionEvent) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *Session) emitStep(step agentsvc.StepEvent) {
	if s.onStep != nil {
		s.onStep(step)
	}
}

func buildClaudePromptText(req agentsvc.ProviderTurnRequest) string {
	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" {
			buf.WriteString(trimmed)
			buf.WriteString("\n\n")
		}
	}
	buf.WriteString(req.Prompt)
	return buf.String()
}
