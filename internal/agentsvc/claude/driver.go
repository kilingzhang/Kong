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
	"slices"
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
	ExecutablePath           string
	ResolveExecutablePath    func() string                          // Optional dynamic binary path resolver (tracks live Settings/CLI updates).
	DefaultConfigDir         string
	ResolveConfigDir         func(providerInstanceID string) string // Optional dynamic CLAUDE_CONFIG_DIR resolver.
	ResolveConfig            func() agentsvc.ClaudeConfig           // Optional live ClaudeConfig resolver (AutoCompactWindow, LaunchArgs, Env).
	ResolveConfigForInstance func(providerInstanceID string) agentsvc.ClaudeConfig // Optional per-instance ClaudeConfig resolver.
	ResolveModelCatalog      func() ([]agentsvc.ModelOption, map[string]string) // Optional live probed models + Bedrock/Vertex wire model routes.
	ResolvePromptSuggestions func() bool                            // Optional live prompt suggestion toggle.
	ResolveScopedLimitName   func() string                          // Optional probed model-scoped rate-limit bucket display name.
	ConfigDirs               map[string]string                      // Per-providerInstanceID CLAUDE_CONFIG_DIR isolation.
	InstanceEnv              map[string]map[string]string           // Explicit per-instance env overrides (e.g. configured ANTHROPIC_*).
	BaseEnv                  []string                               // Optional base env override for deterministic tests.
	IdleTimeout              time.Duration                          // Defaults to DefaultIdleTimeout (30m).
	BootTimeout              time.Duration                          // Defaults to DefaultBootTimeout.
	MCPRegistrationTimeout   time.Duration                          // Defaults to DefaultMCPRegistrationTimeout.
	MCPToolTimeoutMs         int                                    // Defaults to DefaultMCPToolTimeoutMs (65m).
	InterruptGrace           time.Duration                          // Defaults to DefaultInterruptGrace.
	ProcessFactory           ProcessFactory                         // Optional process factory override for deterministic NDJSON replay tests.
	ModelCatalog             []agentsvc.ModelOption                 // Optional static/discovered model list.
	SkillCatalogProvider     func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	OnRateLimitEvent         func(raw json.RawMessage)
	OnUnreadSteer            func(sessionID string, req agentsvc.ProviderTurnRequest)
}

// Driver implements agentsvc.ProviderDriver for Claude Code using persistent bidirectional
// `stream-json` child processes, 30m idle exit guarded by DelegatedTaskWillWake, transparent
// `--resume`, `set_mcp_servers` control frames, `can_use_tool` in all modes, and clean env isolation.
type Driver struct {
	exePath           string
	resolveExePath    func() string
	defaultCfgDir     string
	resolveCfgDir     func(string) string
	resolveConfig     func() agentsvc.ClaudeConfig
	resolveConfigInst func(string) agentsvc.ClaudeConfig
	resolveModels     func() ([]agentsvc.ModelOption, map[string]string)
	resolvePromptSugg func() bool
	resolveScopedLim  func() string
	configDirs        map[string]string
	instanceEnv       map[string]map[string]string
	baseEnv           []string
	idleTimeout       time.Duration
	bootTimeout       time.Duration
	mcpRegTimeout     time.Duration
	mcpTimeoutMs      int
	interruptWait     time.Duration
	factory           ProcessFactory
	modelCatalog      []agentsvc.ModelOption
	skillCatalog      func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	onRateLimitEvent  func(raw json.RawMessage)
	onUnreadSteer     func(sessionID string, req agentsvc.ProviderTurnRequest)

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
		exePath:           strings.TrimSpace(opts.ExecutablePath),
		resolveExePath:    opts.ResolveExecutablePath,
		defaultCfgDir:     strings.TrimSpace(opts.DefaultConfigDir),
		resolveCfgDir:     opts.ResolveConfigDir,
		resolveConfig:     opts.ResolveConfig,
		resolveConfigInst: opts.ResolveConfigForInstance,
		resolveModels:     opts.ResolveModelCatalog,
		resolvePromptSugg: opts.ResolvePromptSuggestions,
		resolveScopedLim:  opts.ResolveScopedLimitName,
		configDirs:        cfgDirs,
		instanceEnv:       instEnv,
		baseEnv:           opts.BaseEnv,
		idleTimeout:       idle,
		bootTimeout:       boot,
		mcpRegTimeout:     mcpReg,
		mcpTimeoutMs:      mcpMs,
		interruptWait:     intrGrace,
		factory:           factory,
		modelCatalog:      append([]agentsvc.ModelOption(nil), opts.ModelCatalog...),
		skillCatalog:      opts.SkillCatalogProvider,
		onRateLimitEvent:  opts.OnRateLimitEvent,
		onUnreadSteer:     opts.OnUnreadSteer,
		sessions:          make(map[*Session]struct{}),
		discoveredModel:   make(map[string][]agentsvc.ModelOption),
	}
}

// Name returns `"claude"`.
func (d *Driver) Name() string {
	return agentsvc.DriverClaude
}

func (d *Driver) executablePath() string {
	if d.resolveExePath != nil {
		if resolved := strings.TrimSpace(d.resolveExePath()); resolved != "" {
			return resolved
		}
	}
	return d.exePath
}

func (d *Driver) configDirForInstance(providerInstanceID string) string {
	if d.resolveCfgDir != nil {
		if resolved := strings.TrimSpace(d.resolveCfgDir(providerInstanceID)); resolved != "" {
			return resolved
		}
	}
	cfgDir := d.defaultCfgDir
	if custom, ok := d.configDirs[providerInstanceID]; ok && strings.TrimSpace(custom) != "" {
		cfgDir = strings.TrimSpace(custom)
	}
	return cfgDir
}

func (d *Driver) currentConfigForInstance(providerInstanceID string) agentsvc.ClaudeConfig {
	if d.resolveConfigInst != nil {
		return d.resolveConfigInst(providerInstanceID)
	}
	if d.resolveConfig != nil {
		return d.resolveConfig()
	}
	return agentsvc.ClaudeConfig{}
}

func (d *Driver) routeModelID(model string) string {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || d.resolveModels == nil {
		return trimmed
	}
	_, routes := d.resolveModels()
	if routed := strings.TrimSpace(routes[trimmed]); routed != "" {
		return routed
	}
	return trimmed
}

func (d *Driver) envForInstance(providerInstanceID string) []string {
	cfgDir := d.configDirForInstance(providerInstanceID)
	cfg := d.currentConfigForInstance(providerInstanceID)
	if cfgDir == "" {
		cfgDir = strings.TrimSpace(cfg.ConfigDir)
	}
	mergedEnv := make(map[string]string, len(cfg.Env)+len(d.instanceEnv[providerInstanceID]))
	for k, v := range cfg.Env {
		mergedEnv[k] = v
	}
	for k, v := range d.instanceEnv[providerInstanceID] {
		mergedEnv[k] = v
	}
	return BuildCleanEnvironment(EnvOptions{
		ConfigDir:     cfgDir,
		ConfiguredEnv: mergedEnv,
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
	if d.resolveModels != nil {
		if live, _ := d.resolveModels(); len(live) > 0 {
			return append([]agentsvc.ModelOption(nil), live...), nil
		}
	}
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

	mu                   sync.Mutex
	proc                 *liveClaudeProcess
	closed               bool
	idleExited           bool
	idleTimer            *time.Timer
	nativeThreadID       string
	resumeAtTurnID       string
	model                string
	effort               string
	serviceTier          string
	openedPermissionMode string
	activePermissionMode string
	mcpEndpointURL       string
	mcpBearerToken       string
	procEnv              []string

	turnSeq           atomic.Int64
	activeTurnID      string
	activeTurnDone    chan struct{}
	itemSeq           int64
	curStreamKind     string
	curStreamID       string
	curStreamText     string
	streamedThinking  bool
	streamedText      bool
	inFlightTools     map[string]inFlightClaudeTool
	taskTailCancels   map[string]context.CancelFunc
	inFlightSubagents map[string]string // taskID -> toolUseID
	activeBgTasks     map[string]string // taskID -> description (commands + background subagents)
	announcedMCPAuth  map[string]bool   // external MCP serverName -> already prompted in this session
	modelLedger       ModelLedger
	contextWindows    map[string]int64
	compactionItemID  string
	lastMsgUUID       string
	lastTurnUsage     *agentsvc.TokenUsageSnapshot
	curMsgUsage       *claudeStreamMessageUsage
	lastStepUsage     *agentsvc.TokenUsageSnapshot
	turnStepCount     int
	cumUsage          agentsvc.TokenUsageSnapshot
	pendingSteers     []pendingClaudeSteer
	announcedLimits   map[string]bool
}

type claudeStreamMessageUsage struct {
	Model                    string
	InputTokens              int64
	CacheCreationInputTokens int64
	CacheReadInputTokens     int64
	OutputTokens             int64
	ThinkingTokens           int64
}

type pendingClaudeSteer struct {
	uuid string
	req  agentsvc.ProviderTurnRequest
}

type inFlightClaudeTool struct {
	ItemKind string
	StepKind agentsvc.StepKind
	ToolName string
	Command  string
	Cwd      string
	Changes  []agentsvc.FileChangeMeta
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
	fastMode := strings.EqualFold(strings.TrimSpace(s.serviceTier), "fast")
	mcpURL := s.mcpEndpointURL
	mcpTok := s.mcpBearerToken
	s.mu.Unlock()

	env := s.driver.envForInstance(s.providerInstanceID)
	cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), env)
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	promptSuggestions := s.driver.resolvePromptSugg != nil && s.driver.resolvePromptSugg()
	bypassAvail := ResolveBypassAvailability(cfgDir, s.cwd)
	openedPerm, _ := RuntimeModeToClaudePermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	spec := BuildLaunchSpec(LaunchParams{
		ExecutablePath:        s.driver.executablePath(),
		Cwd:                   s.cwd,
		Env:                   env,
		Model:                 s.driver.routeModelID(model),
		Effort:                effort,
		FastMode:              fastMode,
		AutoCompactWindow:     cfg.AutoCompactWindow,
		PromptSuggestions:     promptSuggestions,
		LaunchArgs:            cfg.LaunchArgs,
		CustomModels:          cfg.CustomModels,
		RuntimeMode:           s.runtimeMode,
		BypassAvailability:    bypassAvail,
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
	initReq := map[string]any{
		"subtype": ControlSubtypeInitialize,
	}
	if promptSuggestions {
		initReq["promptSuggestions"] = true
	}
	initCtx, initCancel := context.WithTimeout(ctx, s.driver.bootTimeout)
	initResp, err := proc.sendControlRequest(initCtx, initReq)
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
	s.procEnv = env
	s.idleExited = false
	s.openedPermissionMode = openedPerm
	if s.activePermissionMode == "" {
		s.activePermissionMode = openedPerm
	}
	s.modelLedger = nil
	s.mu.Unlock()

	go s.checkExternalMCPAuthAsync(proc)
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
	unreadSteers := append([]pendingClaudeSteer(nil), s.pendingSteers...)
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.inFlightTools = nil
	s.inFlightSubagents = nil
	s.activeBgTasks = nil
	s.pendingSteers = nil
	s.announcedLimits = nil
	s.stopAllTaskTailsLocked()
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
	if len(unreadSteers) > 0 {
		if closed || idleExited {
			var texts []string
			for _, st := range unreadSteers {
				if p := strings.TrimSpace(st.req.Prompt); p != "" {
					texts = append(texts, p)
				}
			}
			if len(texts) > 0 {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    activeTurn,
					Text:      "Claude stopped before reading your steered message: " + strings.Join(texts, " / "),
				})
			}
		} else if s.driver.onUnreadSteer != nil {
			for _, st := range unreadSteers {
				s.driver.onUnreadSteer(s.sessionID, st.req)
			}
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
	wireModel := s.driver.routeModelID(reqModel)
	reqEffort := strings.TrimSpace(effort)
	reqTier := strings.TrimSpace(serviceTier)

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()

	if wireModel != "" {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeSetModel,
			"model":   wireModel,
		}); err != nil {
			return fmt.Errorf("claude set_model failed: %w", err)
		}
	}

	flagSettings := map[string]any{}
	if reqEffort != "" {
		flagSettings["effortLevel"] = reqEffort
	}
	if reqTier != "" {
		if strings.EqualFold(reqTier, "fast") {
			flagSettings["fastMode"] = true
		} else {
			flagSettings["fastMode"] = nil
		}
	}
	if len(flagSettings) > 0 {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype":  ControlSubtypeApplyFlagSettings,
			"settings": flagSettings,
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

	// Apply per-turn model/effort/fastMode hot-switch if requested.
	s.mu.Lock()
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	activePerm := s.activePermissionMode
	openedPerm := s.openedPermissionMode
	s.mu.Unlock()
	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	if (wantModel != "" && wantModel != curModel) || (wantEffort != "" && wantEffort != curEffort) || (wantTier != "" && wantTier != curTier) {
		if err := s.SwitchModelInSession(ctx, wantModel, wantEffort, wantTier); err != nil {
			return "", err
		}
		proc, err = s.ensureWarmProcess(ctx)
		if err != nil {
			return "", err
		}
	}

	// Restore permission mode if a previous denied ExitPlanMode left Claude in plan mode.
	if activePerm == "plan" && openedPerm != "" && openedPerm != "plan" {
		ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
		_, permErr := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeSetPermissionMode,
			"mode":    openedPerm,
		})
		if permErr != nil && openedPerm == "bypassPermissions" {
			_, permErr = proc.sendControlRequest(ctlCtx, map[string]any{
				"subtype": ControlSubtypeSetPermissionMode,
				"mode":    "default",
			})
			if permErr == nil {
				openedPerm = "default"
			}
		}
		cancel()
		if permErr == nil {
			s.mu.Lock()
			s.activePermissionMode = openedPerm
			s.mu.Unlock()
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
	s.stopAllTaskTailsLocked()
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
	s.inFlightSubagents = make(map[string]string)
	s.compactionItemID = ""
	s.mu.Unlock()

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	skillTargets := s.resolveSkillTargets(ctx)
	userMsg := map[string]any{
		"type": "user",
		"uuid": GenerateUUIDv4(),
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudeUserContent(req, skillTargets),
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

// SteerTurn injects an active steering user message with priority="next" into the warm
// bidirectional stream-json process if a turn is running, moving foreground subagents to
// the background first (matching T3 Code ClaudeAdapterV2.steerTurn), or delegates to StartTurn when idle.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	activeTurn := s.activeTurnID
	proc := s.proc
	nativeID := s.nativeThreadID
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	fgSubagents := make([]string, 0, len(s.inFlightSubagents))
	for _, toolUseID := range s.inFlightSubagents {
		if toolUseID != "" {
			fgSubagents = append(fgSubagents, toolUseID)
		}
	}
	s.mu.Unlock()

	if activeTurn == "" || proc == nil || !proc.Alive() {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}

	// Move foreground subagents to background (5s cap) so the steer reaches Claude immediately.
	if len(fgSubagents) > 0 {
		bgCtx, bgCancel := context.WithTimeout(ctx, 5*time.Second)
		var wg sync.WaitGroup
		for _, toolUseID := range fgSubagents {
			wg.Add(1)
			go func(tid string) {
				defer wg.Done()
				_, _ = proc.sendControlRequest(bgCtx, map[string]any{
					"subtype":     ControlSubtypeBackgroundTasks,
					"tool_use_id": tid,
				})
			}(toolUseID)
		}
		wg.Wait()
		bgCancel()
	}

	// Apply live model/effort/fastMode selection on steer if changed.
	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	if (wantModel != "" && wantModel != curModel) || (wantEffort != "" && wantEffort != curEffort) || (wantTier != "" && wantTier != curTier) {
		_ = s.SwitchModelInSession(ctx, wantModel, wantEffort, wantTier)
	}

	// Re-check turn state in case the turn completed while backgrounding subagents.
	s.mu.Lock()
	stillActive := s.activeTurnID == activeTurn && s.proc == proc && proc.Alive()
	s.mu.Unlock()
	if !stillActive {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}

	skillTargets := s.resolveSkillTargets(ctx)
	steerUUID := GenerateUUIDv4()
	userMsg := map[string]any{
		"type":     "user",
		"uuid":     steerUUID,
		"priority": "next",
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudeUserContent(req, skillTargets),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}
	s.mu.Lock()
	s.pendingSteers = append(s.pendingSteers, pendingClaudeSteer{uuid: steerUUID, req: req})
	s.mu.Unlock()
	if err := proc.writeJSONLine(userMsg); err != nil {
		s.acknowledgeSteerUUIDs(steerUUID)
		return "", false, err
	}
	return activeTurn, true, nil
}

func (s *Session) resolveSkillTargets(ctx context.Context) map[string]SkillTarget {
	if s.driver.skillCatalog == nil || strings.TrimSpace(s.cwd) == "" {
		return nil
	}
	skills, err := s.driver.skillCatalog(ctx, s.cwd)
	if err != nil || len(skills) == 0 {
		return nil
	}
	out := make(map[string]SkillTarget, len(skills))
	for _, sk := range skills {
		if name := strings.TrimSpace(sk.Name); name != "" {
			out[name] = SkillTarget{
				Path: strings.TrimSpace(sk.Path),
			}
		}
	}
	return out
}

func (s *Session) stopAllTaskTailsLocked() {
	for id, cancel := range s.taskTailCancels {
		if cancel != nil {
			cancel()
		}
		delete(s.taskTailCancels, id)
	}
}

func (s *Session) stopTaskTail(key string) {
	if key == "" {
		return
	}
	s.mu.Lock()
	cancel := s.taskTailCancels[key]
	delete(s.taskTailCancels, key)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// RenameSession sends a `rename_session` control frame to synchronize Kong's thread title with Claude Code.
func (s *Session) RenameSession(ctx context.Context, title string) error {
	clean := strings.TrimSpace(title)
	if clean == "" {
		return nil
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctlCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeRenameSession,
		"title":   clean,
		"source":  "host",
	})
	return err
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
		ExecutablePath:        s.driver.executablePath(),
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
	s.stopAllTaskTailsLocked()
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
		Type             string   `json:"type"`
		Subtype          string   `json:"subtype,omitempty"`
		SessionID        string   `json:"session_id,omitempty"`
		UUID             string   `json:"uuid,omitempty"`
		CommandUUID      string   `json:"command_uuid,omitempty"`
		UserMessageUUID  string   `json:"user_message_uuid,omitempty"`
		UserMessageUUIDs []string `json:"user_message_uuids,omitempty"`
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
	// Mark steered prompts as read when Claude echoes their UUID or emits command_lifecycle.
	if head.UserMessageUUID != "" {
		s.acknowledgeSteerUUIDs(head.UserMessageUUID)
	}
	if len(head.UserMessageUUIDs) > 0 {
		s.acknowledgeSteerUUIDs(head.UserMessageUUIDs...)
	}
	if head.Type == "command_lifecycle" && strings.TrimSpace(head.CommandUUID) != "" {
		s.acknowledgeSteerUUIDs(head.CommandUUID)
		return
	}

	switch head.Type {
	case "control_request":
		var env controlRequestEnvelope
		if json.Unmarshal(line, &env) == nil {
			go s.handleInboundControlRequest(env)
		}

	case "system":
		s.handleSystemFrame(head.Subtype, line)

	case "rate_limit_event":
		s.handleRateLimitEvent(line)

	case "prompt_suggestion":
		var ps struct {
			Suggestion string `json:"suggestion"`
			Text       string `json:"text"`
		}
		if json.Unmarshal(line, &ps) == nil {
			txt := strings.TrimSpace(ps.Suggestion)
			if txt == "" {
				txt = strings.TrimSpace(ps.Text)
			}
			if txt != "" {
				s.mu.Lock()
				turnID := s.activeTurnID
				nativeID := s.nativeThreadID
				s.mu.Unlock()
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "prompt_suggestion",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					Text:      txt,
				})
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

func (s *Session) handleSystemFrame(subtype string, line []byte) {
	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch subtype {
	case "init":
		var sysInit struct {
			SessionID      string `json:"session_id"`
			Model          string `json:"model"`
			PermissionMode string `json:"permissionMode"`
		}
		if json.Unmarshal(line, &sysInit) == nil {
			s.mu.Lock()
			if strings.TrimSpace(sysInit.SessionID) != "" {
				s.nativeThreadID = strings.TrimSpace(sysInit.SessionID)
			}
			if s.model == "" && strings.TrimSpace(sysInit.Model) != "" {
				s.model = strings.TrimSpace(sysInit.Model)
			}
			if strings.TrimSpace(sysInit.PermissionMode) != "" {
				s.activePermissionMode = strings.TrimSpace(sysInit.PermissionMode)
			}
			s.mu.Unlock()
		}

	case "status":
		var st struct {
			Status         string `json:"status"`
			PermissionMode string `json:"permissionMode"`
		}
		if json.Unmarshal(line, &st) != nil {
			return
		}
		if strings.TrimSpace(st.PermissionMode) != "" {
			s.mu.Lock()
			s.activePermissionMode = strings.TrimSpace(st.PermissionMode)
			s.mu.Unlock()
		}
		if strings.EqualFold(strings.TrimSpace(st.Status), "compacting") {
			s.mu.Lock()
			if s.compactionItemID != "" {
				s.mu.Unlock()
				return
			}
			s.itemSeq++
			itemID := fmt.Sprintf("%s-compaction-%d", turnID, s.itemSeq)
			s.compactionItemID = itemID
			s.mu.Unlock()
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_started",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    "running",
				Item: &agentsvc.TurnItem{
					ID:     itemID,
					Kind:   "compaction",
					Status: "running",
				},
			})
		}

	case "compact_boundary":
		var cb struct {
			CompactMetadata *struct {
				PreTokens  int64 `json:"pre_tokens"`
				PostTokens int64 `json:"post_tokens"`
			} `json:"compact_metadata"`
		}
		_ = json.Unmarshal(line, &cb)
		s.mu.Lock()
		itemID := s.compactionItemID
		if itemID == "" {
			s.itemSeq++
			itemID = fmt.Sprintf("%s-compaction-%d", turnID, s.itemSeq)
		}
		s.compactionItemID = ""
		s.mu.Unlock()
		item := &agentsvc.TurnItem{
			ID:     itemID,
			Kind:   "compaction",
			Status: "completed",
		}
		if cb.CompactMetadata != nil {
			item.CompactedFromTokens = cb.CompactMetadata.PreTokens
			item.CompactedToTokens = cb.CompactMetadata.PostTokens
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Status:    "completed",
			Item:      item,
		})
		s.emitStep(agentsvc.StepEvent{
			TurnID: turnID,
			ItemID: itemID,
			Kind:   agentsvc.StepKindCompaction,
		})

	case "task_started":
		var ts struct {
			TaskID      string `json:"task_id"`
			ToolUseID   string `json:"tool_use_id"`
			TaskType    string `json:"task_type"`
			Description string `json:"description"`
		}
		if json.Unmarshal(line, &ts) != nil {
			return
		}
		taskID := strings.TrimSpace(ts.TaskID)
		toolUseID := strings.TrimSpace(ts.ToolUseID)
		taskType := strings.ToLower(strings.TrimSpace(ts.TaskType))
		if taskID == "" {
			return
		}
		s.mu.Lock()
		if s.activeBgTasks == nil {
			s.activeBgTasks = make(map[string]string)
		}
		s.activeBgTasks[taskID] = strings.TrimSpace(ts.Description)
		s.mu.Unlock()
		if taskType == "local_agent" || taskType == "subagent" || taskType == "agent" {
			if toolUseID != "" {
				s.mu.Lock()
				if s.inFlightSubagents == nil {
					s.inFlightSubagents = make(map[string]string)
				}
				s.inFlightSubagents[taskID] = toolUseID
				s.mu.Unlock()
			}
			return
		}
		// Start live task output tailing for Bash/command tasks (matching T3 Code ClaudeTaskOutputTail).
		if toolUseID != "" {
			s.mu.Lock()
			procEnv := s.procEnv
			sessNative := s.nativeThreadID
			if s.taskTailCancels == nil {
				s.taskTailCancels = make(map[string]context.CancelFunc)
			}
			if _, exists := s.taskTailCancels[toolUseID]; exists {
				s.mu.Unlock()
				return
			}
			tailCtx, tailCancel := context.WithCancel(context.Background())
			s.taskTailCancels[toolUseID] = tailCancel
			s.taskTailCancels["task:"+taskID] = tailCancel
			s.mu.Unlock()

			root := TaskOutputRoot(procEnv, s.cwd)
			if root != "" && sessNative != "" {
				go TailTaskOutput(tailCtx, root, sessNative, taskID, func(chunk string) {
					s.emitEvent(agentsvc.SessionEvent{
						Type:      "command_output_delta",
						SessionID: s.sessionID,
						ThreadID:  sessNative,
						TurnID:    turnID,
						ItemID:    toolUseID,
						Delta:     chunk,
					})
				})
			}
		}

	case "task_progress":
		var tp struct {
			TaskID           string `json:"task_id"`
			ToolUseID        string `json:"tool_use_id"`
			WorkflowProgress []struct {
				Type       string `json:"type"`
				Title      string `json:"title"`
				Label      string `json:"label"`
				State      string `json:"state"`
				PhaseTitle string `json:"phaseTitle"`
				ToolCalls  int    `json:"toolCalls"`
			} `json:"workflow_progress"`
		}
		if json.Unmarshal(line, &tp) == nil && len(tp.WorkflowProgress) > 0 {
			var lines []string
			for _, entry := range tp.WorkflowProgress {
				switch entry.Type {
				case "workflow_phase":
					if t := strings.TrimSpace(entry.Title); t != "" {
						lines = append(lines, "Phase: "+t)
					}
				case "workflow_agent":
					if lbl := strings.TrimSpace(entry.Label); lbl != "" {
						st := strings.TrimSpace(entry.State)
						if st == "" {
							st = "running"
						}
						lines = append(lines, fmt.Sprintf("- %s [%s]", lbl, st))
					}
				}
			}
			itemID := strings.TrimSpace(tp.ToolUseID)
			if itemID == "" {
				itemID = strings.TrimSpace(tp.TaskID)
			}
			if itemID != "" && len(lines) > 0 {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "command_output_delta",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    itemID,
					Delta:     strings.Join(lines, "\n") + "\n",
				})
			}
		}

	case "task_notification":
		var tn struct {
			TaskID    string `json:"task_id"`
			ToolUseID string `json:"tool_use_id"`
		}
		if json.Unmarshal(line, &tn) == nil {
			s.stopTaskTail(strings.TrimSpace(tn.ToolUseID))
			if tid := strings.TrimSpace(tn.TaskID); tid != "" {
				s.stopTaskTail("task:" + tid)
				s.mu.Lock()
				delete(s.inFlightSubagents, tid)
				delete(s.activeBgTasks, tid)
				s.mu.Unlock()
			}
		}

	case "api_retry":
		var ar struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(line, &ar) == nil {
			msg := strings.TrimSpace(ar.Message)
			if msg == "" {
				msg = strings.TrimSpace(ar.Error)
			}
			if msg != "" {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "error",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					Error:     msg,
					WillRetry: true,
				})
			}
		}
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

	case ControlSubtypeMCPElicitation:
		resp := s.evaluateMCPElicitation(proc.reqCtx, turnID, env.RequestID, env.Request)
		_ = proc.sendControlResponse(env.RequestID, resp, "")

	case ControlSubtypeUserDialog:
		// Honor resume_return dialog by continuing without stalling the session.
		_ = proc.sendControlResponse(env.RequestID, map[string]any{
			"behavior": "completed",
			"result":   "continue",
		}, "")

	default:
		// Hook / Stop / unknown control callbacks default to continue cleanly.
		_ = proc.sendControlResponse(env.RequestID, map[string]any{"continue": true}, "")
	}
}

func (s *Session) evaluateMCPElicitation(ctx context.Context, turnID, requestID string, raw json.RawMessage) map[string]any {
	var req struct {
		ServerName string `json:"serverName"`
		Message    string `json:"message"`
		Mode       string `json:"mode"`
	}
	if json.Unmarshal(raw, &req) != nil || s.onApproval == nil {
		return map[string]any{"action": "cancel"}
	}
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID: "mcp-elicitation:" + requestID,
		TurnID:    turnID,
		ItemID:    "mcp-elicitation:" + requestID,
		Kind:      agentsvc.PendingRequestMcpElicitation,
		ToolName:  req.ServerName,
		Command:   req.Message,
		Cwd:       s.cwd,
		Arguments: raw,
	})
	if err != nil {
		return map[string]any{"action": "cancel"}
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	switch action {
	case "accept", "allow", "approve", "acceptforsession":
		return map[string]any{"action": "accept"}
	case "decline", "deny", "reject":
		return map[string]any{"action": "decline"}
	default:
		return map[string]any{"action": "cancel"}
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

	// Align with T3 Code: capture proposed plan on ExitPlanMode, emit plan item, and deny so
	// Claude stops and waits for user approval instead of silently switching out of plan mode.
	if strings.EqualFold(toolName, "ExitPlanMode") {
		s.mu.Lock()
		nativeID := s.nativeThreadID
		s.activePermissionMode = "plan"
		s.mu.Unlock()
		if planMD := ParseExitPlanMode(payload.Input); planMD != "" {
			itemID := strings.TrimSpace(payload.ToolUseID)
			if itemID == "" {
				itemID = turnID + "-plan"
			}
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    "completed",
				Item: &agentsvc.TurnItem{
					ID:     itemID,
					Kind:   "plan",
					Text:   planMD,
					Status: "completed",
				},
			})
		}
		resp := map[string]any{
			"behavior": "deny",
			"message":  "The client captured your proposed plan. Stop here and wait for the user's feedback or implementation request in a later turn.",
		}
		if payload.ToolUseID != "" {
			resp["toolUseID"] = payload.ToolUseID
		}
		return resp
	}

	// Align with T3 Code: block Claude Code's dangerous-removal warnings in bypassPermissions mode
	// unless an explicit user ask-rule matched.
	s.mu.Lock()
	activePerm := s.activePermissionMode
	s.mu.Unlock()
	safetyReason := payload.effectiveDecisionReason()
	hasMatchedAsk := len(bytes.TrimSpace(payload.MatchedAskRule)) > 0 && !bytes.Equal(bytes.TrimSpace(payload.MatchedAskRule), []byte("null"))
	if strings.EqualFold(toolName, "Bash") &&
		activePerm == "bypassPermissions" &&
		!hasMatchedAsk &&
		IsDangerousRemovalDecisionReason(safetyReason) {
		resp := map[string]any{
			"behavior": "deny",
			"message":  "Claude Code's removal safety check denied this command; the user did not reject it. The command did not run. Do not bypass the check by splitting the removal, putting it in a script, or using another tool or shell. If the warning below supplies a safe rewrite, use it and let the same check evaluate it. Otherwise continue the rest of the task without the removal and tell the user what you needed to delete and why. Warning: " + safetyReason,
		}
		if payload.ToolUseID != "" {
			resp["toolUseID"] = payload.ToolUseID
		}
		return resp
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
			resp := map[string]any{
				"behavior": "deny",
				"message":  err.Error(),
			}
			if payload.ToolUseID != "" {
				resp["toolUseID"] = payload.ToolUseID
			}
			return resp
		}
		if isAskUser && len(dec.Answers) > 0 {
			flatAnswers := make(map[string]string, len(dec.Answers))
			for q, vals := range dec.Answers {
				flatAnswers[q] = strings.Join(vals, ", ")
			}
			updatedInput["answers"] = flatAnswers
		}
		return BuildPermissionResponse(toolName, payload.ToolUseID, updatedInput, payload.effectiveSuggestions(), dec)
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
		ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
		Event           struct {
			Type    string `json:"type"`
			Message *struct {
				Model string `json:"model"`
				Usage *struct {
					InputTokens              int64 `json:"input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					OutputTokensDetails      *struct {
						ThinkingTokens int64 `json:"thinking_tokens"`
					} `json:"output_tokens_details,omitempty"`
				} `json:"usage"`
			} `json:"message"`
			Usage *struct {
				InputTokens              *int64 `json:"input_tokens,omitempty"`
				CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens,omitempty"`
				CacheReadInputTokens     *int64 `json:"cache_read_input_tokens,omitempty"`
				OutputTokens             int64  `json:"output_tokens"`
				OutputTokensDetails      *struct {
					ThinkingTokens int64 `json:"thinking_tokens"`
				} `json:"output_tokens_details,omitempty"`
			} `json:"usage,omitempty"`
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
	// Ignore subagent stream events on the root text timeline (matching T3 Code).
	if strings.TrimSpace(frame.ParentToolUseID) != "" {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch frame.Event.Type {
	case "message_start":
		if frame.Event.Message != nil && frame.Event.Message.Usage != nil {
			u := frame.Event.Message.Usage
			var thinkTok int64
			if u.OutputTokensDetails != nil && u.OutputTokensDetails.ThinkingTokens > 0 {
				thinkTok = u.OutputTokensDetails.ThinkingTokens
			}
			s.recordClaudeStepUsage(nativeID, turnID, claudeStreamMessageUsage{
				Model:                    frame.Event.Message.Model,
				InputTokens:              u.InputTokens,
				CacheCreationInputTokens: u.CacheCreationInputTokens,
				CacheReadInputTokens:     u.CacheReadInputTokens,
				OutputTokens:             u.OutputTokens,
				ThinkingTokens:           thinkTok,
			}, true)
		}

	case "message_delta":
		if frame.Event.Usage != nil {
			u := frame.Event.Usage
			s.mu.Lock()
			if s.curMsgUsage != nil {
				merged := *s.curMsgUsage
				if u.InputTokens != nil {
					merged.InputTokens = *u.InputTokens
				}
				if u.CacheCreationInputTokens != nil {
					merged.CacheCreationInputTokens = *u.CacheCreationInputTokens
				}
				if u.CacheReadInputTokens != nil {
					merged.CacheReadInputTokens = *u.CacheReadInputTokens
				}
				if u.OutputTokens > merged.OutputTokens {
					merged.OutputTokens = u.OutputTokens
				}
				if u.OutputTokensDetails != nil && u.OutputTokensDetails.ThinkingTokens > merged.ThinkingTokens {
					merged.ThinkingTokens = u.OutputTokensDetails.ThinkingTokens
				}
				s.mu.Unlock()
				s.recordClaudeStepUsage(nativeID, turnID, merged, false)
			} else {
				s.mu.Unlock()
			}
		}

	case "content_block_stop":
		s.flushOpenStreamItem(nativeID, turnID)

	case "content_block_delta":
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
}

func (s *Session) recordClaudeStepUsage(nativeID, turnID string, u claudeStreamMessageUsage, isNewStep bool) {
	inTok := max(u.InputTokens, 0) + max(u.CacheCreationInputTokens, 0) + max(u.CacheReadInputTokens, 0)
	if inTok <= 0 {
		return
	}
	cachedTok := min(max(u.CacheReadInputTokens, 0), inTok)
	outTok := max(u.OutputTokens, 0)
	reasonTok := min(max(u.ThinkingTokens, 0), outTok)

	s.mu.Lock()
	cp := u
	s.curMsgUsage = &cp
	if isNewStep {
		s.turnStepCount++
	}
	var ctxWin *int64
	if w := s.contextWindows[u.Model]; w > 0 {
		v := w
		ctxWin = &v
	} else if s.model != "" && s.contextWindows[s.model] > 0 {
		v := s.contextWindows[s.model]
		ctxWin = &v
	}
	stepSnap := &agentsvc.TokenUsageSnapshot{
		LastTurnTotalTokens:       inTok + outTok,
		LastInputTokens:           inTok,
		LastCachedInputTokens:     cachedTok,
		LastOutputTokens:          outTok,
		LastReasoningOutputTokens: reasonTok,
		ModelContextWindow:        ctxWin,
	}
	s.lastStepUsage = stepSnap
	cum := s.cumUsage
	s.mu.Unlock()

	emitSnap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:               max(cum.TotalTokens, cum.TotalTokens+inTok+outTok),
		InputTokens:               cum.InputTokens + inTok,
		CachedInputTokens:         cum.CachedInputTokens + cachedTok,
		OutputTokens:              cum.OutputTokens + outTok,
		ReasoningOutputTokens:     cum.ReasoningOutputTokens + reasonTok,
		LastTurnTotalTokens:       stepSnap.LastTurnTotalTokens,
		LastInputTokens:           stepSnap.LastInputTokens,
		LastCachedInputTokens:     stepSnap.LastCachedInputTokens,
		LastOutputTokens:          stepSnap.LastOutputTokens,
		LastReasoningOutputTokens: stepSnap.LastReasoningOutputTokens,
		ModelContextWindow:        ctxWin,
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: emitSnap,
	})
}

func (s *Session) handleAssistantFrame(line []byte) {
	var frame struct {
		ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
		Message         struct {
			Model string `json:"model,omitempty"`
			Usage *struct {
				InputTokens              int64 `json:"input_tokens"`
				CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
				CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
				OutputTokens             int64 `json:"output_tokens"`
				OutputTokensDetails      *struct {
					ThinkingTokens int64 `json:"thinking_tokens"`
				} `json:"output_tokens_details,omitempty"`
			} `json:"usage,omitempty"`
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
		ToolUseResult  json.RawMessage `json:"tool_use_result,omitempty"`
		APIErrorParams *struct {
			RateLimitInfo json.RawMessage `json:"rate_limit_info,omitempty"`
		} `json:"api_error_params,omitempty"`
	}
	if json.Unmarshal(line, &frame) != nil {
		return
	}
	if frame.APIErrorParams != nil && len(frame.APIErrorParams.RateLimitInfo) > 0 {
		wrapped, _ := json.Marshal(map[string]json.RawMessage{"rate_limit_info": frame.APIErrorParams.RateLimitInfo})
		s.handleRateLimitEvent(wrapped)
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	hadStreamedThinking := s.streamedThinking
	hadStreamedText := s.streamedText
	s.streamedThinking = false
	s.streamedText = false
	hadCurMsg := s.curMsgUsage != nil
	s.mu.Unlock()

	if strings.TrimSpace(frame.ParentToolUseID) == "" && frame.Message.Usage != nil {
		u := frame.Message.Usage
		var thinkTok int64
		if u.OutputTokensDetails != nil && u.OutputTokensDetails.ThinkingTokens > 0 {
			thinkTok = u.OutputTokensDetails.ThinkingTokens
		}
		s.recordClaudeStepUsage(nativeID, turnID, claudeStreamMessageUsage{
			Model:                    frame.Message.Model,
			InputTokens:              u.InputTokens,
			CacheCreationInputTokens: u.CacheCreationInputTokens,
			CacheReadInputTokens:     u.CacheReadInputTokens,
			OutputTokens:             u.OutputTokens,
			ThinkingTokens:           thinkTok,
		}, !hadCurMsg)
	}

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
			queryStr := ""
			toolCwd := s.cwd
			var changes []agentsvc.FileChangeMeta
			switch strings.ToLower(blk.Name) {
			case "bash":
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
			case "edit", "write", "multiedit", "notebookedit":
				itemKind = "file_change"
				stepKind = agentsvc.StepKindFileChange
				changes = extractFileChangesFromClaudeTool(blk.Name, blk.Input)
			case "websearch", "webfetch":
				itemKind = "web_search"
				var inObj struct {
					Query string `json:"query"`
					URL   string `json:"url"`
				}
				if json.Unmarshal(blk.Input, &inObj) == nil {
					queryStr = strings.TrimSpace(inObj.Query)
					if queryStr == "" {
						queryStr = strings.TrimSpace(inObj.URL)
					}
				}
			case "todowrite":
				if md := extractTodosMarkdown(blk.Input); md != "" {
					s.emitEvent(agentsvc.SessionEvent{
						Type:      "item_completed",
						SessionID: s.sessionID,
						ThreadID:  nativeID,
						TurnID:    turnID,
						ItemID:    blk.ID + "-plan",
						Status:    "completed",
						Item: &agentsvc.TurnItem{
							ID:     blk.ID + "-plan",
							Kind:   "plan",
							Text:   md,
							Status: "completed",
						},
					})
				}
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
					Changes:  changes,
				}
				s.mu.Unlock()
			}

			item := &agentsvc.TurnItem{
				ID:       blk.ID,
				Kind:     itemKind,
				ToolName: blk.Name,
				Command:  cmdStr,
				Query:    queryStr,
				Cwd:      toolCwd,
				Changes:  changes,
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
				Changes:  changes,
			})

		default:
			if isClaudeToolResultBlockType(blk.Type) {
				id := strings.TrimSpace(blk.ToolUseID)
				if id == "" {
					id = strings.TrimSpace(blk.ID)
				}
				isErr := blk.IsError || isClaudeToolResultContentError(blk.Content)
				s.emitToolResult(nativeID, turnID, id, blk.Content, isErr, frame.ToolUseResult)
			}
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
		if !isClaudeToolResultBlockType(blk.Type) {
			continue
		}
		isErr := blk.IsError || isClaudeToolResultContentError(blk.Content)
		s.emitToolResult(nativeID, turnID, strings.TrimSpace(blk.ToolUseID), blk.Content, isErr, frame.ToolUseResult)
	}
}

func (s *Session) emitToolResult(nativeID, turnID, toolUseID string, rawContent json.RawMessage, isError bool, rawToolUseResult json.RawMessage) {
	if toolUseID == "" {
		return
	}
	s.stopTaskTail(toolUseID)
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
		Changes:  meta.Changes,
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
		Changes:    meta.Changes,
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
		Subtype        string          `json:"subtype"` // "success" | "error_*"
		IsError        bool            `json:"is_error"`
		Result         string          `json:"result"`
		Errors         []string        `json:"errors"`
		TerminalReason string          `json:"terminal_reason,omitempty"`
		APIErrorStatus int             `json:"api_error_status,omitempty"`
		SessionID      string          `json:"session_id"`
		ModelUsage     json.RawMessage `json:"modelUsage,omitempty"`
		Usage          *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			OutputTokensDetails      *struct {
				ThinkingTokens int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details,omitempty"`
		} `json:"usage"`
	}
	if json.Unmarshal(line, &res) != nil {
		return
	}

	curLedger, reportedWindows := ParseModelLedger(res.ModelUsage)

	s.mu.Lock()
	if sid := strings.TrimSpace(res.SessionID); sid != "" {
		s.nativeThreadID = sid
	}
	if len(reportedWindows) > 0 {
		if s.contextWindows == nil {
			s.contextWindows = make(map[string]int64, len(reportedWindows))
		}
		for m, cw := range reportedWindows {
			s.contextWindows[m] = cw
		}
	}
	ledgerDelta := ComputeLedgerDelta(s.modelLedger, curLedger)
	if ledgerDelta != nil || s.modelLedger == nil {
		s.modelLedger = curLedger
	} else {
		s.modelLedger = nil
	}
	var ctxWindow *int64
	if s.model != "" && s.contextWindows[s.model] > 0 {
		w := s.contextWindows[s.model]
		ctxWindow = &w
	} else {
		for _, w := range reportedWindows {
			if w > 0 {
				cp := w
				ctxWindow = &cp
				break
			}
		}
	}

	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	doneCh := s.activeTurnDone
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.inFlightTools = nil
	s.inFlightSubagents = nil
	s.stopAllTaskTailsLocked()
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()

	s.flushOpenStreamItem(nativeID, turnID)

	if res.Usage != nil || ledgerDelta != nil {
		var inTok, cachedTok, outTok, reasoningTok int64
		if res.Usage != nil {
			inTok = res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
			cachedTok = res.Usage.CacheReadInputTokens
			outTok = res.Usage.OutputTokens
			if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
				reasoningTok = min(outTok, res.Usage.OutputTokensDetails.ThinkingTokens)
			}
		}
		// Include subagent + compaction work captured by process-wide modelUsage ledger delta.
		totalIn := inTok
		totalOut := outTok
		if ledgerDelta != nil {
			if ledgerDelta.InputTokens > totalIn {
				totalIn = ledgerDelta.InputTokens
			}
			if ledgerDelta.OutputTokens > totalOut {
				totalOut = ledgerDelta.OutputTokens
			}
		}
		turnTotal := totalIn + totalOut

		s.mu.Lock()
		s.cumUsage.InputTokens += totalIn
		s.cumUsage.CachedInputTokens += cachedTok
		s.cumUsage.OutputTokens += totalOut
		s.cumUsage.ReasoningOutputTokens += reasoningTok
		s.cumUsage.TotalTokens += turnTotal
		cum := s.cumUsage
		stepSnap := s.lastStepUsage
		stepCount := s.turnStepCount
		s.curMsgUsage = nil
		s.lastStepUsage = nil
		s.turnStepCount = 0
		s.mu.Unlock()

		// Match T3 Code ClaudeAdapterV2: `result.usage` is turn-summed across all tool steps,
		// so keep the latest single-step context window from message_start/message_delta/assistant
		// instead of overwriting Last* with multi-step totals.
		lastIn := inTok
		lastCached := cachedTok
		lastOut := outTok
		lastReason := reasoningTok
		lastTotal := inTok + outTok
		if stepSnap != nil && stepSnap.LastInputTokens > 0 {
			lastIn = stepSnap.LastInputTokens
			lastCached = stepSnap.LastCachedInputTokens
			lastOut = stepSnap.LastOutputTokens
			lastReason = stepSnap.LastReasoningOutputTokens
			if stepCount <= 1 {
				if outTok > lastOut {
					lastOut = outTok
				}
				if reasoningTok > lastReason {
					lastReason = min(lastOut, reasoningTok)
				}
			}
			lastTotal = lastIn + lastOut
		}

		snap := &agentsvc.TokenUsageSnapshot{
			TotalTokens:               cum.TotalTokens,
			InputTokens:               cum.InputTokens,
			CachedInputTokens:         cum.CachedInputTokens,
			OutputTokens:              cum.OutputTokens,
			ReasoningOutputTokens:     cum.ReasoningOutputTokens,
			LastTurnTotalTokens:       lastTotal,
			LastInputTokens:           lastIn,
			LastCachedInputTokens:     lastCached,
			LastOutputTokens:          lastOut,
			LastReasoningOutputTokens: lastReason,
			ModelContextWindow:        ctxWindow,
		}
		s.mu.Lock()
		s.lastTurnUsage = snap
		s.mu.Unlock()
		s.emitEvent(agentsvc.SessionEvent{
			Type:       "token_usage_updated",
			SessionID:  s.sessionID,
			ThreadID:   nativeID,
			TurnID:     turnID,
			TokenUsage: snap,
		})
		s.emitStep(agentsvc.StepEvent{
			TurnID:      turnID,
			Kind:        agentsvc.StepKindTokenUsage,
			TokensDelta: turnTotal,
			TotalTokens: cum.TotalTokens,
		})
	} else {
		s.mu.Lock()
		s.curMsgUsage = nil
		s.lastStepUsage = nil
		s.turnStepCount = 0
		s.mu.Unlock()
	}

	s.mu.Lock()
	unreadSteers := append([]pendingClaudeSteer(nil), s.pendingSteers...)
	s.pendingSteers = nil
	s.announcedLimits = nil
	s.mu.Unlock()

	status := "completed"
	errMsg := ""
	tr := strings.ToLower(strings.TrimSpace(res.TerminalReason))
	needsErr := tr == "aborted_tools" || tr == "aborted_streaming" ||
		res.IsError || res.APIErrorStatus == 429 || res.APIErrorStatus == 529 ||
		(res.Subtype != "" && res.Subtype != "success")
	if !needsErr && tr != "" {
		if _, m, _ := FormatTurnErrorDetailed(res.Subtype, res.Result, res.Errors, res.TerminalReason, res.APIErrorStatus, time.Now()); m != "" && m != "claude turn failed" {
			needsErr = true
		}
	}
	if needsErr {
		status, errMsg, _ = FormatTurnErrorDetailed(res.Subtype, res.Result, res.Errors, res.TerminalReason, res.APIErrorStatus, time.Now())
	}

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errMsg,
	})
	if len(unreadSteers) > 0 {
		if status == "interrupted" || status == "cancelled" {
			var texts []string
			for _, st := range unreadSteers {
				if p := strings.TrimSpace(st.req.Prompt); p != "" {
					texts = append(texts, p)
				}
			}
			if len(texts) > 0 {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					Text:      "Claude stopped before reading your steered message: " + strings.Join(texts, " / "),
				})
			}
		} else if s.driver.onUnreadSteer != nil {
			for _, st := range unreadSteers {
				s.driver.onUnreadSteer(s.sessionID, st.req)
			}
		}
	}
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
	var ctxBlocks []string
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" && !slices.Contains(ctxBlocks, trimmed) {
			ctxBlocks = append(ctxBlocks, trimmed)
		}
	}
	if len(ctxBlocks) > 0 {
		buf.WriteString("<kong_scheduler_context>\n")
		buf.WriteString(strings.Join(ctxBlocks, "\n\n"))
		buf.WriteString("\n</kong_scheduler_context>\n\n")
	}
	buf.WriteString(req.Prompt)
	return buf.String()
}

func (s *Session) acknowledgeSteerUUIDs(uuids ...string) {
	if len(uuids) == 0 {
		return
	}
	acked := make(map[string]bool, len(uuids))
	for _, u := range uuids {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			acked[trimmed] = true
		}
	}
	if len(acked) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pendingSteers) == 0 {
		return
	}
	kept := s.pendingSteers[:0]
	for _, st := range s.pendingSteers {
		if !acked[st.uuid] {
			kept = append(kept, st)
		}
	}
	s.pendingSteers = kept
}

func (s *Session) handleRateLimitEvent(line []byte) {
	if s.driver.onRateLimitEvent != nil {
		s.driver.onRateLimitEvent(append(json.RawMessage(nil), line...))
	}
	var ev struct {
		RateLimitInfo *struct {
			Status         string   `json:"status"`
			RateLimitType  string   `json:"rateLimitType"`
			ResetsAt       *float64 `json:"resetsAt"`
			OverageStatus  string   `json:"overageStatus"`
			IsUsingOverage bool     `json:"isUsingOverage"`
			OverageInUse   bool     `json:"overageInUse"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.RateLimitInfo == nil {
		return
	}
	info := ev.RateLimitInfo
	overageAllowed := info.OverageStatus == "allowed" || info.OverageStatus == "allowed_warning" ||
		info.IsUsingOverage || info.OverageInUse
	if info.Status != "rejected" || overageAllowed {
		return
	}
	limitType := strings.TrimSpace(info.RateLimitType)
	if limitType == "" {
		limitType = "unknown"
	}
	var resetsAtUnix int64
	if info.ResetsAt != nil && *info.ResetsAt > 0 {
		resetsAtUnix = int64(*info.ResetsAt)
	}
	key := fmt.Sprintf("%s:%d", limitType, resetsAtUnix)

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	if s.announcedLimits == nil {
		s.announcedLimits = make(map[string]bool)
	}
	if s.announcedLimits[key] {
		s.mu.Unlock()
		return
	}
	s.announcedLimits[key] = true
	s.mu.Unlock()

	scopedName := ""
	if s.driver.resolveScopedLim != nil {
		scopedName = s.driver.resolveScopedLim()
	}
	notice := describeClaudeUsageLimitNotice(limitType, resetsAtUnix, scopedName, time.Now())
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "warning",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Text:      notice,
	})
}

func describeClaudeUsageLimitNotice(limitType string, resetsAtUnix int64, scopedName string, now time.Time) string {
	label := "Claude usage limit"
	switch limitType {
	case "five_hour":
		label = "Claude 5-hour session limit"
	case "seven_day":
		label = "Claude weekly limit"
	case "seven_day_overage_included":
		if strings.TrimSpace(scopedName) != "" {
			label = fmt.Sprintf("Claude weekly %s limit", strings.TrimSpace(scopedName))
		} else {
			label = "Claude weekly model limit"
		}
	}
	if resetsAtUnix > 0 {
		rem := time.Unix(resetsAtUnix, 0).Sub(now)
		if rem > time.Minute {
			hours := int(rem.Hours())
			mins := int(rem.Minutes()) % 60
			if hours >= 24 {
				days := hours / 24
				remHours := hours % 24
				return fmt.Sprintf("%s reached · resets in %dd %dh. Waiting for window to reopen (or press Stop).", label, days, remHours)
			}
			if hours > 0 {
				return fmt.Sprintf("%s reached · resets in %dh %dm. Waiting for window to reopen (or press Stop).", label, hours, mins)
			}
			return fmt.Sprintf("%s reached · resets in %dm. Waiting for window to reopen (or press Stop).", label, mins)
		}
	}
	return fmt.Sprintf("%s reached. Waiting for window to reopen (or press Stop).", label)
}

func isClaudeToolResultBlockType(blockType string) bool {
	switch strings.TrimSpace(blockType) {
	case "tool_result",
		"mcp_tool_result",
		"web_search_tool_result",
		"web_fetch_tool_result",
		"code_execution_tool_result",
		"bash_code_execution_tool_result",
		"text_editor_code_execution_tool_result",
		"advisor_tool_result",
		"tool_search_tool_result":
		return true
	default:
		return false
	}
}

func isClaudeToolResultContentError(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return false
	}
	switch obj.Type {
	case "advisor_tool_result_error",
		"bash_code_execution_tool_result_error",
		"code_execution_tool_result_error",
		"text_editor_code_execution_tool_result_error",
		"tool_search_tool_result_error",
		"web_fetch_tool_result_error",
		"web_search_tool_result_error":
		return true
	default:
		return false
	}
}

// MCPServerStatusEntry aliases agentsvc.ClaudeMCPServerStatus for backwards compatibility.
type MCPServerStatusEntry = agentsvc.ClaudeMCPServerStatus

// MCPServerStatus queries Claude Code's `mcp_server_status` control request on the active process.
func (s *Session) MCPServerStatus(ctx context.Context) ([]agentsvc.ClaudeMCPServerStatus, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	raw, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeMCPServerStatus,
	})
	if err != nil {
		return nil, err
	}
	var out []agentsvc.ClaudeMCPServerStatus
	if json.Unmarshal(raw, &out) == nil {
		return out, nil
	}
	var wrapped struct {
		Servers []agentsvc.ClaudeMCPServerStatus `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		return wrapped.Servers, nil
	}
	return nil, nil
}

// checkExternalMCPAuthAsync inspects external MCP servers right after session boot (matching T3 Code)
// and emits a one-time `mcp_auth_required` event per server that reports `needs-auth`.
func (s *Session) checkExternalMCPAuthAsync(proc *liveClaudeProcess) {
	if proc == nil || !proc.Alive() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := proc.sendControlRequest(ctx, map[string]any{
		"subtype": ControlSubtypeMCPServerStatus,
	})
	if err != nil || len(raw) == 0 {
		return
	}
	var servers []agentsvc.ClaudeMCPServerStatus
	if json.Unmarshal(raw, &servers) != nil {
		var wrapped struct {
			Servers []agentsvc.ClaudeMCPServerStatus `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &wrapped) != nil {
			return
		}
		servers = wrapped.Servers
	}
	s.mu.Lock()
	nativeID := s.nativeThreadID
	if s.announcedMCPAuth == nil {
		s.announcedMCPAuth = make(map[string]bool)
	}
	var toNotify []string
	for _, srv := range servers {
		name := strings.TrimSpace(srv.Name)
		if name == "" || strings.EqualFold(name, "kong") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(srv.Status), "needs-auth") && !s.announcedMCPAuth[name] {
			s.announcedMCPAuth[name] = true
			toNotify = append(toNotify, name)
		}
	}
	s.mu.Unlock()
	for _, name := range toNotify {
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "mcp_auth_required",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			Text:      name,
		})
	}
}

// HasRunningBackgroundTasks reports whether this Claude process currently has background
// agents or shell tasks running that would be terminated by a process restart.
func (s *Session) HasRunningBackgroundTasks() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.activeBgTasks) > 0 || len(s.inFlightSubagents) > 0
}

// StopTask sends a `stop_task` control request to cancel a single background task or subagent
// without interrupting the rest of the Claude session.
func (s *Session) StopTask(ctx context.Context, taskID string) error {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return errors.New("task_id is required")
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeStopTask,
		"task_id": tid,
	})
	if err == nil {
		s.stopTaskTail("task:" + tid)
		s.mu.Lock()
		delete(s.activeBgTasks, tid)
		delete(s.inFlightSubagents, tid)
		s.mu.Unlock()
	}
	return err
}

// AuthenticateMCPServer starts OAuth sign-in for an external MCP server configured in Claude Code.
func (s *Session) AuthenticateMCPServer(ctx context.Context, serverName string) (authURL string, err error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return "", errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	raw, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":    ControlSubtypeMCPAuthenticate,
		"serverName": strings.TrimSpace(serverName),
	})
	if err != nil {
		return "", err
	}
	var reply struct {
		AuthURL string `json:"authUrl"`
	}
	_ = json.Unmarshal(raw, &reply)
	return strings.TrimSpace(reply.AuthURL), nil
}

// SubmitMCPOAuthCallback forwards a browser OAuth callback URL to Claude Code for an external MCP server.
func (s *Session) SubmitMCPOAuthCallback(ctx context.Context, serverName, callbackURL string) error {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":     ControlSubtypeMCPOAuthCallbackURL,
		"serverName":  strings.TrimSpace(serverName),
		"callbackUrl": strings.TrimSpace(callbackURL),
	})
	return err
}

// ListPermissionRules queries Claude Code's read-only `list_permission_rules` control request
// on the active process to inspect currently effective allow/deny/ask rules.
func (s *Session) ListPermissionRules(ctx context.Context) ([]agentsvc.ClaudePermissionRule, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	raw, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeListPermissionRules,
	})
	if err != nil {
		return nil, err
	}
	var direct []agentsvc.ClaudePermissionRule
	if json.Unmarshal(raw, &direct) == nil && len(direct) > 0 {
		return direct, nil
	}
	var wrapped struct {
		Rules []struct {
			Rule     string `json:"rule"`
			RuleText string `json:"ruleContent"`
			Behavior string `json:"behavior"`
			Source   string `json:"source"`
			ToolName string `json:"toolName"`
		} `json:"rules"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		out := make([]agentsvc.ClaudePermissionRule, 0, len(wrapped.Rules))
		for _, r := range wrapped.Rules {
			ruleStr := strings.TrimSpace(r.Rule)
			if ruleStr == "" {
				ruleStr = strings.TrimSpace(r.RuleText)
			}
			if ruleStr == "" && strings.TrimSpace(r.ToolName) == "" {
				continue
			}
			out = append(out, agentsvc.ClaudePermissionRule{
				Rule:     ruleStr,
				Behavior: strings.TrimSpace(r.Behavior),
				Source:   strings.TrimSpace(r.Source),
				ToolName: strings.TrimSpace(r.ToolName),
			})
		}
		return out, nil
	}
	return nil, nil
}
