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
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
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
	ResolveConfigForInstance       func(providerInstanceID string) agentsvc.ClaudeConfig // Optional per-instance ClaudeConfig resolver.
	ResolveModelCatalog            func() ([]agentsvc.ModelOption, map[string]string)    // Optional live probed models + Bedrock/Vertex wire model routes.
	ResolveModelCatalogForInstance func(providerInstanceID string) ([]agentsvc.ModelOption, map[string]string)
	ResolveProbeFingerprint        func(providerInstanceID string) string
	WaitForFirstProbe              func(ctx context.Context)
	ResolvePromptSuggestions       func() bool                            // Optional live prompt suggestion toggle.
	ResolveScopedLimitName         func() string                          // Optional probed model-scoped rate-limit bucket display name.
	ResolveScopedLimitForInstance  func(providerInstanceID string) string // Optional per-instance scoped rate-limit bucket display name.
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
	SkillCatalogProvider        func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	SkillCatalogForInstance     func(ctx context.Context, providerInstanceID, cwd string) ([]agentsvc.SkillMeta, error)
	PluginDirsProvider          func(cwd string) []string // Optional read-only synthesized extension --plugin-dir provider.
	OnRateLimitEvent            func(raw json.RawMessage)
	OnRateLimitEventForInstance func(providerInstanceID string, raw json.RawMessage)
	OnUnreadSteer               func(sessionID string, req agentsvc.ProviderTurnRequest)
	OnResumeCompactionNever     func(providerInstanceID string)
	OnSessionTitleChanged       func(sessionID, title string)
	OnControlCancelRequest      func(sessionID, requestID string)
}

// Driver implements agentsvc.ProviderDriver for Claude Code using persistent bidirectional
// `stream-json` child processes, 2m idle exit guarded by DelegatedTaskWillWake + native background
// tasks, transparent `--resume`, `mcp_set_servers` control frames, `can_use_tool` in all modes, and clean env isolation.
type Driver struct {
	exePath                 string
	resolveExePath          func() string
	defaultCfgDir           string
	resolveCfgDir           func(string) string
	resolveConfig           func() agentsvc.ClaudeConfig
	resolveConfigInst       func(string) agentsvc.ClaudeConfig
	resolveModels           func() ([]agentsvc.ModelOption, map[string]string)
	resolveModelsInst       func(string) ([]agentsvc.ModelOption, map[string]string)
	resolveProbeFP          func(string) string
	waitForFirstProbe       func(context.Context)
	resolvePromptSugg       func() bool
	resolveScopedLim        func() string
	resolveScopedLimInst    func(string) string
	configDirs              map[string]string
	instanceEnv             map[string]map[string]string
	baseEnv                 []string
	idleTimeout             time.Duration
	bootTimeout             time.Duration
	mcpRegTimeout           time.Duration
	mcpTimeoutMs            int
	interruptWait           time.Duration
	factory                 ProcessFactory
	modelCatalog            []agentsvc.ModelOption
	skillCatalog            func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	skillCatalogInst        func(ctx context.Context, providerInstanceID, cwd string) ([]agentsvc.SkillMeta, error)
	pluginDirs              func(cwd string) []string
	onRateLimitEvent        func(raw json.RawMessage)
	onRateLimitEventInst    func(providerInstanceID string, raw json.RawMessage)
	onUnreadSteer           func(sessionID string, req agentsvc.ProviderTurnRequest)
	onResumeCompactionNever func(providerInstanceID string)
	onSessionTitleChanged   func(sessionID, title string)
	onControlCancelRequest  func(sessionID, requestID string)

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
		resolveConfigInst:    opts.ResolveConfigForInstance,
		resolveModels:        opts.ResolveModelCatalog,
		resolveModelsInst:    opts.ResolveModelCatalogForInstance,
		resolveProbeFP:       opts.ResolveProbeFingerprint,
		waitForFirstProbe:    opts.WaitForFirstProbe,
		resolvePromptSugg:    opts.ResolvePromptSuggestions,
		resolveScopedLim:     opts.ResolveScopedLimitName,
		resolveScopedLimInst: opts.ResolveScopedLimitForInstance,
		configDirs:        cfgDirs,
		instanceEnv:       instEnv,
		baseEnv:           opts.BaseEnv,
		idleTimeout:       idle,
		bootTimeout:       boot,
		mcpRegTimeout:     mcpReg,
		mcpTimeoutMs:      mcpMs,
		interruptWait:     intrGrace,
		factory:           factory,
		modelCatalog:            append([]agentsvc.ModelOption(nil), opts.ModelCatalog...),
		skillCatalog:            opts.SkillCatalogProvider,
		skillCatalogInst:        opts.SkillCatalogForInstance,
		pluginDirs:              opts.PluginDirsProvider,
		onRateLimitEvent:        opts.OnRateLimitEvent,
		onRateLimitEventInst:    opts.OnRateLimitEventForInstance,
		onUnreadSteer:           opts.OnUnreadSteer,
		onResumeCompactionNever: opts.OnResumeCompactionNever,
		onSessionTitleChanged:   opts.OnSessionTitleChanged,
		onControlCancelRequest:  opts.OnControlCancelRequest,
		sessions:                make(map[*Session]struct{}),
		discoveredModel:         make(map[string][]agentsvc.ModelOption),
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
	return d.routeModelIDForSession(context.Background(), "", "", nil, model)
}

func (d *Driver) routeModelIDForSession(ctx context.Context, providerInstanceID, cwd string, launchSettings map[string]any, model string) string {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return ""
	}
	if d.resolveModelsInst == nil && d.resolveModels == nil {
		return trimmed
	}
	// Honor ClaudeCodeModelRoutes safety guard: skip global probe routes if launchSettings
	// override model settings or if the turn cwd's settings fingerprint differs from the probe's.
	if HasLaunchSettingsModelOverride(launchSettings) {
		return trimmed
	}
	if d.waitForFirstProbe != nil {
		// Wait up to 2 minutes (matching T3 Code ClaudeCodeModelRoutes); WaitForClaudeFirstProbe settles on first probe or timeout.
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		d.waitForFirstProbe(waitCtx)
		cancel()
	}
	if d.resolveProbeFP != nil && strings.TrimSpace(cwd) != "" {
		if probeFP := strings.TrimSpace(d.resolveProbeFP(providerInstanceID)); probeFP != "" {
			cfgDir := ResolveConfigDir(d.configDirForInstance(providerInstanceID), d.baseEnv)
			if cwdFP := ModelSettingsFingerprint(cfgDir, cwd, launchSettings); cwdFP != "" && cwdFP != probeFP {
				return trimmed
			}
		}
	}
	var models []agentsvc.ModelOption
	var routes map[string]string
	if d.resolveModelsInst != nil {
		models, routes = d.resolveModelsInst(providerInstanceID)
	} else if d.resolveModels != nil {
		models, routes = d.resolveModels()
	}
	if routed := strings.TrimSpace(routes[trimmed]); routed != "" {
		return routed
	}
	// Resolve aliases (e.g., "opus", "claude-opus-4.6") onto their canonical catalog slug before route lookup.
	if cat, ok := agentsvc.ResolveClaudeCatalogModel(models, trimmed); ok {
		if routed := strings.TrimSpace(routes[cat.Model]); routed != "" {
			return routed
		}
	}
	return trimmed
}

func (d *Driver) envForInstance(providerInstanceID string) []string {
	return d.envForSession(providerInstanceID, "", nil)
}

func (d *Driver) envForSession(providerInstanceID, cwd string, defaultOverrides map[string]string) []string {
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
		ConfigDir:        cfgDir,
		Cwd:              cwd,
		ConfiguredEnv:    mergedEnv,
		DefaultOverrides: defaultOverrides,
		BaseEnv:          d.baseEnv,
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
	initialNativeID := resumeID
	if forkFrom != "" {
		resumeID = forkFrom
		forkMode = true
		// Leave initialNativeID empty on fork so captureInitMetadata records the NEW forked session_id
		// instead of silently keeping the parent's nativeThreadID.
		initialNativeID = ""
	}
	var alwaysThinkingCopy *bool
	if cfg.Profile.AlwaysThinking != nil {
		v := *cfg.Profile.AlwaysThinking
		alwaysThinkingCopy = &v
	}

	s := &Session{
		driver:                d,
		sessionID:             strings.TrimSpace(cfg.SessionID),
		providerInstanceID:    instID,
		serverID:              strings.TrimSpace(cfg.ServerID),
		nativeThreadID:        initialNativeID,
		resumeAtTurnID:        strings.TrimSpace(cfg.ResumeAtTurnID),
		cwd:                   strings.TrimSpace(cfg.Cwd),
		runtimeMode:           mode,
		model:                 strings.TrimSpace(cfg.Profile.Model),
		effort:                strings.TrimSpace(cfg.Profile.Effort),
		serviceTier:           strings.TrimSpace(cfg.Profile.ServiceTier),
		contextWindow:         strings.TrimSpace(cfg.Profile.ContextWindow),
		alwaysThinking:        alwaysThinkingCopy,
		ultracode:             cfg.Profile.Ultracode || strings.EqualFold(strings.TrimSpace(cfg.Profile.ServiceTier), "ultracode"),
		developerInstr:        strings.TrimSpace(cfg.DeveloperInstructions),
		mcpEndpointURL:        strings.TrimSpace(cfg.MCPEndpointURL),
		mcpBearerToken:        strings.TrimSpace(cfg.MCPBearerToken),
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		resourceEvent:         cfg.ResourceEvent,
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
	if d.resolveModelsInst != nil {
		if live, _ := d.resolveModelsInst(providerInstanceID); len(live) > 0 {
			return append([]agentsvc.ModelOption(nil), live...), nil
		}
	}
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
// RecycleIdleSessions gracefully closes idle warm Claude processes and marks busy ones
// to recycle as soon as they finish so updated extension --plugin-dir skill views take
// effect immediately on the next resumed turn.
func (d *Driver) RecycleIdleSessions() {
	d.mu.RLock()
	sessions := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.mu.RUnlock()
	for _, s := range sessions {
		s.recycleForExtensionChangeNow()
	}
}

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
	resourceEvent         func(resourcediag.Event)
	onEvent               func(agentsvc.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentsvc.RequestDecision, error)

	mu                    sync.Mutex
	proc                  *liveClaudeProcess
	closed                bool
	idleExited            bool
	idleTimer             *time.Timer
	idlePinStartedAt      time.Time
	nativeThreadID        string
	resumeAtTurnID        string
	model                 string
	effort                string
	serviceTier           string
	contextWindow         string
	alwaysThinking        *bool
	ultracode             bool
	allowedTools          []string
	disallowedTools       []string
	openedPermissionMode  string
	activePermissionMode  string
	mcpEndpointURL        string
	mcpBearerToken        string
	mcpCapabilities       map[string]bool
	procEnv               []string
	startedBinaryRealPath     string
	startedWithModel          string
	startedPinnedAlias        string
	startedContextWindow      string
	startedPluginDirs         []string
	recycleForExtensionChange bool
	emittedMessageUUIDs   map[string]struct{}
	attachmentBudget      *AttachmentBudget
	mcpElicitationGrants  map[string]map[string]any
	checkMCPSignIns       bool
	pendingCancelMap      map[string]context.CancelFunc

	turnSeq              atomic.Int64
	activeTurnID         string
	lastTurnID           string
	activeTurnDone       chan struct{}
	activePromptUUID     string
	promptEchoMode       string // "" | "acknowledged" | "early" | "result_only"
	promptStartedSeen    bool
	steersClosed         bool
	userInterrupted      bool
	wasSteered           bool
	heldResult           []byte
	steeredSegmentUsage  claudeTurnUsageAccum
	steeredLedgerUsage   LedgerDeltaUsage
	steeredLedgerValid   bool
	steeredFallbackText  string
	emittedAssistantText bool
	rejectedRateLimits   map[string]int64 // bucket -> resetsAt unix seconds
	retryBudgetErr       string
	unansweredTimer      *time.Timer
	itemSeq              int64
	curStreamKind        string
	curStreamID          string
	curStreamText        string
	curStreamStartMs     int64
	curMessageID         string
	lastThinkingMsgID    string
	lastThinkingCount    int
	lastThinkingText     string
	lastThinkingPromoted bool
	seenAssistantUUIDs   map[string]struct{}
	streamBlocks         map[int]*claudeStreamBlockState
	streamedThinking     bool
	streamedText         bool
	inFlightTools        map[string]inFlightClaudeTool
	taskTails            map[string]*activeTaskTail
	workflowStates       map[string]*WorkflowProgressState
	taskList             map[string]*claudeTaskItem
	taskListOrder        []string
	inFlightSubagents    map[string]string // taskID -> toolUseID (foreground + background subagents)
	toolUseToTaskID      map[string]string // toolUseID -> taskID (subagents + background tasks)
	foregroundTasks      map[string]bool   // taskID -> true (reconciled on turn end)
	activeBgTasks        map[string]string // taskID -> description (ONLY genuinely backgrounded commands/subagents/monitors/wakeups)
	monitorTasks         map[string]bool
	scheduledWakeups     map[string]bool
	stopTaskWaiters      map[string]chan struct{}
	announcedMCPAuth     map[string]bool // external MCP serverName -> already prompted in this session
	modelLedger          ModelLedger
	contextWindows       map[string]int64
	compactionItemID     string
	lastMsgUUID          string
	lastTurnUsage        *agentsvc.TokenUsageSnapshot
	curMsgUsage          *claudeStreamMessageUsage
	lastStepUsage        *agentsvc.TokenUsageSnapshot
	promptCacheTTLMs     int64
	turnStepCount        int
	turnHasSubagents     bool
	turnRootModels       map[string]bool
	cumUsage             agentsvc.TokenUsageSnapshot
	pendingSteers        []pendingClaudeSteer
	announcedLimits      map[string]bool
	retryBudgetTimer     *time.Timer
}

type claudeTaskItem struct {
	ID      string
	Subject string
	Status  string
}

type activeTaskTail struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type claudeStreamBlockState struct {
	blockType string // "thinking" | "text" | "tool_use"
	streamed  bool
	text      string
}

type claudeTurnUsageAccum struct {
	InputTokens     int64
	CachedTokens    int64
	OutputTokens    int64
	ReasoningTokens int64
}

type claudeStreamMessageUsage struct {
	Model                    string
	InputTokens              int64
	CacheCreationInputTokens int64
	CacheReadInputTokens     int64
	OutputTokens             int64
	ThinkingTokens           int64
	Ephemeral1hInputTokens   int64
	Ephemeral5mInputTokens   int64
}

type pendingClaudeSteer struct {
	uuid string
	req  agentsvc.ProviderTurnRequest
}

type inFlightClaudeTool struct {
	ItemKind    string
	StepKind    agentsvc.StepKind
	ToolName    string
	Command     string
	Cwd         string
	Changes     []agentsvc.FileChangeMeta
	StartedAtMs int64
	RawInput    json.RawMessage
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
	tier := strings.ToLower(strings.TrimSpace(s.serviceTier))
	fastMode := tier == "fast"
	fastModeSet := tier == "standard" || tier == "default"
	ultracode := s.ultracode || tier == "ultracode"
	contextWindow := s.contextWindow
	var alwaysThinking *bool
	if s.alwaysThinking != nil {
		v := *s.alwaysThinking
		alwaysThinking = &v
	}
	allowedTools := append([]string(nil), s.allowedTools...)
	disallowedTools := append([]string(nil), s.disallowedTools...)
	mcpURL := s.mcpEndpointURL
	mcpTok := s.mcpBearerToken
	if s.attachmentBudget == nil {
		s.attachmentBudget = NewAttachmentBudget()
	}
	s.mu.Unlock()

	defaultOverrides := map[string]string{}
	if strings.TrimSpace(resumeID) != "" {
		// Match T3 Code claudeQueryEnvironment: wait for MCP servers to connect before first resumed turn
		// (only when user has not explicitly configured MCP_CONNECTION_NONBLOCKING).
		defaultOverrides["MCP_CONNECTION_NONBLOCKING"] = "0"
	}
	env := s.driver.envForSession(s.providerInstanceID, s.cwd, defaultOverrides)
	if s.sessionID != "" {
		env = append(env, "KONG_SESSION_ID="+s.sessionID)
	}
	if s.cwd != "" {
		env = append(env, "KONG_PROJECT_ROOT="+s.cwd)
	}
	var pluginDirs []string
	if s.driver.pluginDirs != nil {
		pluginDirs = s.driver.pluginDirs(s.cwd)
	}
	cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), env)
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	promptSuggestions := s.driver.resolvePromptSugg != nil && s.driver.resolvePromptSugg()
	parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, s.cwd)
	bypassAvail := ResolveBypassAvailability(cfgDir, s.cwd, parsedExtra.settingsMap)
	openedPerm, _ := RuntimeModeToClaudePermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	exePath := s.driver.executablePath()
	binRealPath := ResolveBinaryRealPath(exePath)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.cwd, parsedExtra.settingsMap, model)
	pinnedAlias := PinnedCustomModelAlias(routedModel, cfg.CustomModels)

	// Pre-approve Kong's own built-in control MCP tools (`mcp__kong__*`) in non-bypass modes
	// when MCP is attached (matching T3 Code ClaudeAdapterV2:2756-2814).
	if mcpURL != "" && openedPerm != "bypassPermissions" {
		allowedTools = append(allowedTools, "mcp__kong__*")
	}

	autoCompactWin := cfg.AutoCompactWindow
	if autoCompactWin <= 0 {
		if settingsWin := ResolveSettingsAutoCompactWindow(cfgDir, s.cwd, routedModel, env, parsedExtra.settingsMap); settingsWin > 0 {
			autoCompactWin = settingsWin
		}
	}

	// Only pass explicit fastMode:false when the model supports fastMode so unsupported models don't reject it.
	if fastModeSet && routedModel != "" {
		if cat, ok := agentsvc.ResolveClaudeCatalogModel(agentsvc.BuiltInClaudeModels(), routedModel); ok && !cat.SupportsFast() {
			fastModeSet = false
		}
	}

	bootAttempt := func(freshSessionID string) (*liveClaudeProcess, json.RawMessage, error) {
		spec := BuildLaunchSpec(LaunchParams{
			ExecutablePath:        exePath,
			ConfigDir:             cfgDir,
			Cwd:                   s.cwd,
			Env:                   env,
			Model:                 routedModel,
			Effort:                effort,
			FastMode:              fastMode,
			FastModeSet:           fastModeSet,
			Ultracode:             ultracode,
			ContextWindow:         contextWindow,
			AlwaysThinking:        alwaysThinking,
			AutoCompactWindow:     autoCompactWin,
			PromptSuggestions:     promptSuggestions,
			LaunchArgs:            cfg.LaunchArgs,
			CustomModels:          cfg.CustomModels,
			AllowedTools:          allowedTools,
			DisallowedTools:       disallowedTools,
			PluginDirs:            pluginDirs,
			RuntimeMode:           s.runtimeMode,
			BypassAvailability:    bypassAvail,
			SessionID:             freshSessionID,
			ResumeNativeSessionID: resumeID,
			ResumeSessionAt:       resumeAt,
			ForkSession:           forkSession,
			DeveloperInstructions: s.developerInstr,
		})
		proc, err := startLiveProcess(ctx, s.spawnProcessPipes, spec, s.handleStreamLine, s.handleProcessExit)
		if err != nil {
			return nil, nil, err
		}
		initReq := map[string]any{
			"subtype":              ControlSubtypeInitialize,
			"supportedDialogKinds": []string{"resume_return"},
		}
		if promptSuggestions {
			initReq["promptSuggestions"] = true
		}
		initCtx, initCancel := context.WithTimeout(ctx, s.driver.bootTimeout)
		initResp, err := proc.sendControlRequest(initCtx, initReq)
		initCancel()
		if err != nil {
			stderrTail := proc.stderrTail.String()
			_ = proc.Close()
			if DetectClaudeRootRefusal(stderrTail) {
				return nil, nil, fmt.Errorf("claude initialize refused under root/sudo: %s", ClaudeRootRefusalMarker)
			}
			if DetectClaudeConversationMissing(stderrTail) {
				return nil, nil, fmt.Errorf("claude resume failed: %s", stderrTail)
			}
			return nil, nil, fmt.Errorf("claude initialize failed: %w", err)
		}
		if mcpURL != "" {
			if err := s.sendMCPServersControl(ctx, proc, mcpURL, mcpTok); err != nil {
				_ = proc.Close()
				return nil, nil, err
			}
		}
		return proc, initResp, nil
	}

	freshSID := ""
	if strings.TrimSpace(resumeID) == "" && !forkSession {
		freshSID = GenerateUUIDv4()
	}
	proc, initResp, err := bootAttempt(freshSID)
	// One-shot retry on boot/MCP registration timeout when starting a fresh session (#37943),
	// rotating the pre-allocated session UUID so the retry never collides with a partial start.
	if err != nil && resumeID == "" && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		if freshSID != "" {
			freshSID = GenerateUUIDv4()
		}
		proc, initResp, err = bootAttempt(freshSID)
	}
	if err != nil {
		return err
	}
	s.captureInitMetadata(initResp, forkSession)

	s.mu.Lock()
	if s.nativeThreadID == "" && freshSID != "" {
		s.nativeThreadID = freshSID
	}
	s.proc = proc
	s.procEnv = env
	s.idleExited = false
	s.idlePinStartedAt = time.Time{}
	s.openedPermissionMode = openedPerm
	if s.activePermissionMode == "" {
		s.activePermissionMode = openedPerm
	}
	// CRITICAL: clear one-shot `--resume-session-at` once applied so subsequent idle restarts
	// do not silently rewind past newly completed turns!
	if resumeAt != "" && s.resumeAtTurnID == resumeAt {
		s.resumeAtTurnID = ""
	}
	s.startedBinaryRealPath = binRealPath
	s.startedWithModel = routedModel
	s.startedPinnedAlias = pinnedAlias
	s.startedContextWindow = contextWindow
	s.startedPluginDirs = slices.Clone(pluginDirs)
	s.recycleForExtensionChange = false
	// Initialize explicit non-nil empty baseline so ComputeLedgerDelta detects backwards resets safely.
	s.modelLedger = make(ModelLedger)
	s.mu.Unlock()

	go s.checkExternalMCPAuthAsync(proc)
	return nil
}

func (s *Session) captureInitMetadata(raw json.RawMessage, forceSessionID bool) {
	if len(raw) == 0 {
		return
	}
	var parsed struct {
		SessionID    string          `json:"session_id"`
		Capabilities map[string]bool `json:"capabilities"`
		Models       []struct {
			Value       string `json:"value"`
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			Name        string `json:"name"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	s.mu.Lock()
	if sid := strings.TrimSpace(parsed.SessionID); sid != "" {
		if s.nativeThreadID == "" || forceSessionID {
			s.nativeThreadID = sid
		}
	}
	if len(parsed.Capabilities) > 0 {
		if s.mcpCapabilities == nil {
			s.mcpCapabilities = make(map[string]bool, len(parsed.Capabilities))
		}
		for k, v := range parsed.Capabilities {
			s.mcpCapabilities[k] = v
		}
	}
	s.mu.Unlock()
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
	rawResp, err := proc.sendControlRequest(mcpCtx, map[string]any{
		"subtype": ControlSubtypeMCPSetServers,
		"servers": servers,
	})
	if err != nil && isUnsupportedControlSubtypeErr(err) {
		rawResp, err = proc.sendControlRequest(mcpCtx, map[string]any{
			"subtype": ControlSubtypeSetMCPServers,
			"servers": servers,
		})
	}
	if err != nil {
		return fmt.Errorf("claude set_mcp_servers failed: %w", err)
	}
	// Inspect partial per-server errors inside a successful mcp_set_servers reply (never logging credentials).
	if len(rawResp) > 0 {
		var reply struct {
			Errors map[string]any `json:"errors"`
		}
		if json.Unmarshal(rawResp, &reply) == nil && len(reply.Errors) > 0 {
			failedNames := make([]string, 0, len(reply.Errors))
			for k := range reply.Errors {
				failedNames = append(failedNames, k)
			}
			slices.Sort(failedNames)
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  s.NativeThreadID(),
				Text:      "Claude MCP server registration reported errors for: " + strings.Join(failedNames, ", "),
			})
		}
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
	s.stopIdleTimerLocked()
	if s.closed || s.activeTurnID != "" || s.proc == nil {
		s.mu.Unlock()
		return
	}
	if s.recycleForExtensionChange && s.runningBackgroundTaskCountLocked() == 0 {
		proc := s.proc
		s.proc = nil
		s.idleExited = true
		s.idlePinStartedAt = time.Time{}
		s.recycleForExtensionChange = false
		s.mu.Unlock()
		go func() { _ = proc.Close() }()
		return
	}
	timeout := s.driver.idleTimeout
	s.idleTimer = time.AfterFunc(timeout, s.onIdleTimeout)
	s.mu.Unlock()
}

func (s *Session) recycleForExtensionChangeNow() {
	s.mu.Lock()
	if s.closed || s.proc == nil {
		s.mu.Unlock()
		return
	}
	s.recycleForExtensionChange = true
	if s.activeTurnID != "" || s.runningBackgroundTaskCountLocked() > 0 {
		s.mu.Unlock()
		return
	}
	s.stopIdleTimerLocked()
	proc := s.proc
	s.proc = nil
	s.idleExited = true
	s.idlePinStartedAt = time.Time{}
	s.recycleForExtensionChange = false
	s.mu.Unlock()
	_ = proc.Close()
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if s.closed || s.activeTurnID != "" || s.proc == nil {
		s.idleTimer = nil
		s.mu.Unlock()
		return
	}
	hasNativeBg := s.runningBackgroundTaskCountLocked() > 0
	guard := s.delegatedTaskWillWake
	pinStart := s.idlePinStartedAt
	s.mu.Unlock()

	// Guard idle exit when native Claude background tasks/subagents are running (#41174).
	if hasNativeBg {
		s.armIdleTimer()
		return
	}

	// Match t3code ProviderSessionManager's delegatedTaskWillWake guard with 4h max pin cap:
	// while a delegated child task will wake this parent session, keep the process warm and re-arm.
	if guard != nil && guard() {
		now := time.Now()
		s.mu.Lock()
		if s.idlePinStartedAt.IsZero() {
			s.idlePinStartedAt = now
			pinStart = now
		}
		s.mu.Unlock()
		if now.Sub(pinStart) < DefaultMaxIdlePinDuration {
			s.armIdleTimer()
			return
		}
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
	s.idlePinStartedAt = time.Time{}
	s.mu.Unlock()

	_ = proc.Close()
}

func (s *Session) spawnProcessPipes(ctx context.Context, spec LaunchSpec) (ProcessPipes, error) {
	pipes, err := s.driver.factory(ctx, spec)
	if err == nil {
		pipes.Wait = agentsvc.TrackResourceProcess(s.resourceEvent, agentsvc.EngineClaude, s.sessionID, pipes.PID, pipes.Wait)
	}
	return pipes, err
}

func (s *Session) handleProcessExit(proc *liveClaudeProcess, exitErr error) {
	if proc != nil && proc.pipes.PID > 0 {
		go sharedDescendantTracker.CleanupOnExit(proc.pipes.PID)
	}

	s.mu.Lock()
	if s.proc == proc {
		s.proc = nil
	}
	activeTurn := s.activeTurnID
	activeDone := s.activeTurnDone
	nativeID := s.nativeThreadID
	idleExited := s.idleExited
	closed := s.closed
	retryErr := s.retryBudgetErr
	unreadSteers := append([]pendingClaudeSteer(nil), s.pendingSteers...)
	hadBgTasks := s.runningBackgroundTaskCountLocked() > 0
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.activePromptUUID = ""
	s.promptStartedSeen = false
	s.steersClosed = true
	s.userInterrupted = false
	s.wasSteered = false
	s.heldResult = nil
	s.retryBudgetErr = ""
	s.inFlightTools = nil
	s.inFlightSubagents = nil
	s.toolUseToTaskID = nil
	s.foregroundTasks = nil
	s.activeBgTasks = nil
	s.monitorTasks = nil
	s.scheduledWakeups = nil
	s.pendingSteers = nil
	s.announcedLimits = nil
	s.rejectedRateLimits = nil
	s.streamBlocks = nil
	s.workflowStates = nil
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	s.streamedThinking = false
	s.streamedText = false
	for reqID, cancelFn := range s.pendingCancelMap {
		cancelFn()
		delete(s.pendingCancelMap, reqID)
	}
	s.mu.Unlock()

	drainDetachedTaskTails(tails)

	if hadBgTasks && activeTurn == "" {
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
		// Match T3 Code #30214: when Claude exits unexpectedly while background work was active,
		// emit a warning so the user/orchestrator knows the background work terminated with the process.
		if !closed && !idleExited {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				Text:      "Claude Code exited unexpectedly while background tasks were running; those background tasks were terminated.",
			})
		}
	}

	if activeTurn != "" {
		s.flushOpenStreamItemWithStatus(nativeID, activeTurn, "interrupted")
		status := "failed"
		errMsg := ""
		if retryErr != "" {
			errMsg = retryErr
		} else if exitErr != nil {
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
	s.mu.Lock()
	cw := s.contextWindow
	at := s.alwaysThinking
	uc := s.ultracode
	if strings.EqualFold(strings.TrimSpace(serviceTier), "ultracode") {
		uc = true
	}
	s.mu.Unlock()
	return s.SwitchSelectionInSession(ctx, model, effort, serviceTier, cw, at, uc)
}

// SwitchSelectionInSession applies model, effort, fastMode, ultracode, contextWindow, and alwaysThinking
// changes live when safe (matching T3 Code canApplyClaudeSelectionLive), or cleanly restarts the warm CLI
// when required (binary upgrade, pinned custom alias change, clearing effort to default, or permission mismatch).
func (s *Session) SwitchSelectionInSession(ctx context.Context, model, effort, serviceTier, contextWindow string, alwaysThinking *bool, ultracode bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	proc, err := s.ensureWarmProcess(ctx)
	if err != nil {
		return err
	}

	reqModel := strings.TrimSpace(model)
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, s.cwd)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.cwd, parsedExtra.settingsMap, reqModel)
	reqCW := strings.TrimSpace(contextWindow)
	wireModel := agentsvc.ApplyClaudeContextWindowSuffix(routedModel, reqCW)
	reqEffort := strings.TrimSpace(effort)
	cliEffort, _ := agentsvc.NormalizeClaudeEffortForModel(reqModel, reqEffort)
	reqTier := strings.TrimSpace(serviceTier)

	s.mu.Lock()
	prevBinReal := s.startedBinaryRealPath
	prevStartedModel := s.startedWithModel
	prevPinnedAlias := s.startedPinnedAlias
	prevEffort := s.effort
	prevCW := s.startedContextWindow
	prevOpenedPerm := s.openedPermissionMode
	hasBg := s.runningBackgroundTaskCountLocked() > 0
	activeTurn := s.activeTurnID
	s.mu.Unlock()

	cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), s.procEnv)
	bypassAvail := ResolveBypassAvailability(cfgDir, s.cwd, parsedExtra.settingsMap)
	wantPerm, _ := RuntimeModeToClaudePermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	nextPinnedAlias := PinnedCustomModelAlias(routedModel, cfg.CustomModels)
	curBinReal := ResolveBinaryRealPath(s.driver.executablePath())
	binaryUpgraded := routedModel != "" && routedModel != prevStartedModel && prevBinReal != "" && curBinReal != "" && curBinReal != prevBinReal
	pinnedChanged := routedModel != "" && nextPinnedAlias != prevPinnedAlias
	clearingEffort := prevEffort != "" && strings.EqualFold(reqEffort, "default")
	permMismatch := prevOpenedPerm != "" && wantPerm != "" && prevOpenedPerm != wantPerm
	cwChanged := reqCW != "" && reqCW != prevCW && wireModel == ""

	needsRestart := binaryUpgraded || pinnedChanged || clearingEffort || permMismatch || cwChanged
	if needsRestart {
		if hasBg {
			return errors.New("cannot restart Claude Code to apply model/settings change while background tasks are running")
		}
		if activeTurn == "" {
			s.mu.Lock()
			if reqModel != "" {
				s.model = reqModel
			}
			if reqEffort != "" {
				if strings.EqualFold(reqEffort, "default") {
					s.effort = ""
				} else {
					s.effort = reqEffort
				}
			}
			if reqTier != "" {
				s.serviceTier = reqTier
			}
			if reqCW != "" {
				s.contextWindow = reqCW
			}
			if alwaysThinking != nil {
				v := *alwaysThinking
				s.alwaysThinking = &v
			}
			s.ultracode = ultracode
			oldProc := s.proc
			s.proc = nil
			s.idleExited = true
			s.mu.Unlock()
			if oldProc != nil {
				_ = oldProc.Close()
			}
			if _, err := s.ensureWarmProcess(ctx); err != nil {
				return err
			}
			s.armIdleTimer()
			return nil
		}
	}

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()

	invalidateOnErr := func() {
		s.mu.Lock()
		s.startedWithModel = ""
		s.mu.Unlock()
	}

	if wireModel != "" {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeSetModel,
			"model":   wireModel,
		}); err != nil {
			invalidateOnErr()
			return fmt.Errorf("claude set_model failed: %w", err)
		}
	}

	flagSettings := map[string]any{}
	if cliEffort != "" {
		flagSettings["effortLevel"] = cliEffort
	}
	if reqTier != "" {
		switch strings.ToLower(reqTier) {
		case "fast":
			flagSettings["fastMode"] = true
		case "standard", "default":
			flagSettings["fastMode"] = false
		}
	}
	// Keep ultracode orthogonal to fastMode (matching T3 Code ClaudeModelCatalog withUltracodeToggle).
	if ultracode {
		flagSettings["ultracode"] = true
	} else if s.ultracode {
		flagSettings["ultracode"] = nil
	}
	if alwaysThinking != nil {
		flagSettings["alwaysThinkingEnabled"] = *alwaysThinking
	}
	if len(flagSettings) > 0 {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype":  ControlSubtypeApplyFlagSettings,
			"settings": flagSettings,
		}); err != nil {
			invalidateOnErr()
			return fmt.Errorf("claude apply_flag_settings failed: %w", err)
		}
	}

	if reqModel != "" || cliEffort != "" {
		rawReadback, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeGetSettings,
		})
		if err != nil {
			if !isUnsupportedControlSubtypeErr(err) {
				invalidateOnErr()
				return fmt.Errorf("claude get_settings readback failed: %w", err)
			}
		} else if len(rawReadback) > 0 {
			var rb settingsReadback
			if json.Unmarshal(rawReadback, &rb) == nil {
				if reqModel != "" && strings.TrimSpace(rb.Effective.Model) != "" &&
					!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), reqModel) &&
					!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), routedModel) &&
					!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), wireModel) {
					invalidateOnErr()
					return &SettingsReadbackMismatchError{
						Field:    "model",
						Expected: reqModel,
						Actual:   strings.TrimSpace(rb.Effective.Model),
					}
				}
				if cliEffort != "" && strings.TrimSpace(rb.Effective.EffortLevel) != "" &&
					!strings.EqualFold(strings.TrimSpace(rb.Effective.EffortLevel), cliEffort) {
					invalidateOnErr()
					return &SettingsReadbackMismatchError{
						Field:    "effortLevel",
						Expected: cliEffort,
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
		if strings.EqualFold(reqEffort, "default") {
			s.effort = ""
		} else {
			s.effort = reqEffort
		}
	}
	if reqTier != "" {
		s.serviceTier = reqTier
	}
	if reqCW != "" {
		s.contextWindow = reqCW
		s.startedContextWindow = reqCW
	}
	if alwaysThinking != nil {
		v := *alwaysThinking
		s.alwaysThinking = &v
	}
	s.ultracode = ultracode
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

	// Match T3 Code #38528: before reusing a warm process, check if an external `claude --resume`
	// terminal session appended unseen messages to the `.jsonl` transcript. Skip if resuming at a
	// specific message anchor or if scheduled wakeups / background work are active.
	s.mu.Lock()
	hasLiveProc := s.proc != nil && s.proc.Alive()
	existingNativeID := s.nativeThreadID
	hasBgWork := s.runningBackgroundTaskCountLocked() > 0 || len(s.scheduledWakeups) > 0
	hasResumeAnchor := s.resumeAtTurnID != ""
	var emittedCopy map[string]struct{}
	if hasLiveProc && existingNativeID != "" && !hasBgWork && !hasResumeAnchor && len(s.emittedMessageUUIDs) > 0 {
		emittedCopy = make(map[string]struct{}, len(s.emittedMessageUUIDs))
		for k := range s.emittedMessageUUIDs {
			emittedCopy[k] = struct{}{}
		}
	}
	procEnvCopy := s.procEnv
	if len(req.AllowedTools) > 0 {
		s.allowedTools = append([]string(nil), req.AllowedTools...)
	}
	if len(req.DisallowedTools) > 0 {
		s.disallowedTools = append([]string(nil), req.DisallowedTools...)
	}
	s.mu.Unlock()

	if len(emittedCopy) > 0 {
		cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), procEnvCopy)
		if agentsvc.TranscriptHasUnseenMessages(cfgDir, existingNativeID, emittedCopy) {
			s.mu.Lock()
			if s.proc != nil && s.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 {
				stale := s.proc
				s.proc = nil
				s.idleExited = true
				s.mu.Unlock()
				_ = stale.Close()
			} else {
				s.mu.Unlock()
			}
		}
	}

	if hasLiveProc && !hasBgWork {
		var wantPluginDirs []string
		if s.driver.pluginDirs != nil {
			wantPluginDirs = s.driver.pluginDirs(s.cwd)
		}
		var staleProc *liveClaudeProcess
		s.mu.Lock()
		if s.proc != nil && s.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 &&
			(s.recycleForExtensionChange || !slices.Equal(s.startedPluginDirs, wantPluginDirs)) {
			s.stopIdleTimerLocked()
			staleProc = s.proc
			s.proc = nil
			s.idleExited = true
			s.idlePinStartedAt = time.Time{}
			s.recycleForExtensionChange = false
		}
		s.mu.Unlock()
		if staleProc != nil {
			_ = staleProc.Close()
		}
	}

	proc, err := s.ensureWarmProcess(ctx)
	if err != nil {
		return "", err
	}

	// Apply per-turn model/effort/fastMode/ultracode/contextWindow/alwaysThinking hot-switch if requested.
	s.mu.Lock()
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	curCW := s.contextWindow
	curAT := s.alwaysThinking
	curUC := s.ultracode
	s.mu.Unlock()
	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	wantCW := strings.TrimSpace(req.ContextWindow)
	wantUC := req.Ultracode || strings.EqualFold(wantTier, "ultracode")
	atChanged := req.AlwaysThinking != nil && (curAT == nil || *req.AlwaysThinking != *curAT)
	if (wantModel != "" && wantModel != curModel) ||
		(wantEffort != "" && wantEffort != curEffort) ||
		(wantTier != "" && wantTier != curTier) ||
		(wantCW != "" && wantCW != curCW) ||
		atChanged ||
		(wantUC != curUC) {
		if err := s.SwitchSelectionInSession(ctx, wantModel, wantEffort, wantTier, wantCW, req.AlwaysThinking, wantUC); err != nil {
			return "", err
		}
		proc, err = s.ensureWarmProcess(ctx)
		if err != nil {
			return "", err
		}
	}

	// Read active/opened permission modes AFTER SwitchSelectionInSession (which may have restarted the process).
	s.mu.Lock()
	activePerm := s.activePermissionMode
	openedPerm := s.openedPermissionMode
	effModel := s.model
	effEffort := s.effort
	s.mu.Unlock()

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
		if permErr != nil {
			return "", fmt.Errorf("failed to restore Claude permission mode %q after plan mode: %w", openedPerm, permErr)
		}
		s.mu.Lock()
		s.activePermissionMode = openedPerm
		s.mu.Unlock()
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
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = fmt.Sprintf("claude-turn-%d", s.turnSeq.Add(1))
	}
	nativeID := s.nativeThreadID
	promptUUID := GenerateUUIDv4()
	s.activeTurnID = turnID
	s.lastTurnID = ""
	s.activeTurnDone = make(chan struct{})
	s.activePromptUUID = promptUUID
	s.promptStartedSeen = false
	s.steersClosed = false
	s.userInterrupted = false
	s.wasSteered = false
	s.heldResult = nil
	s.steeredSegmentUsage = claudeTurnUsageAccum{}
	s.steeredLedgerUsage = LedgerDeltaUsage{}
	s.steeredLedgerValid = true
	s.steeredFallbackText = ""
	s.emittedAssistantText = false
	s.rejectedRateLimits = nil
	s.retryBudgetErr = ""
	s.curStreamKind = ""
	s.curStreamID = ""
	s.curStreamText = ""
	s.curMessageID = ""
	s.lastThinkingMsgID = ""
	s.lastThinkingCount = 0
	s.lastThinkingText = ""
	s.lastThinkingPromoted = false
	s.seenAssistantUUIDs = make(map[string]struct{})
	s.streamBlocks = make(map[int]*claudeStreamBlockState)
	s.streamedThinking = false
	s.streamedText = false
	s.inFlightTools = make(map[string]inFlightClaudeTool)
	s.foregroundTasks = make(map[string]bool)
	s.workflowStates = make(map[string]*WorkflowProgressState)
	s.compactionItemID = ""
	s.turnHasSubagents = false
	s.turnRootModels = make(map[string]bool)
	budget := s.attachmentBudget
	s.mu.Unlock()

	drainDetachedTaskTails(tails)

	// Inject prompt-level effort token (e.g. `ultrathink`) using effective session model/effort,
	// never prepending onto slash commands (which would break `/compact`, `/review`, `/goal`, etc.).
	if wantModel != "" {
		effModel = wantModel
	}
	if wantEffort != "" {
		effEffort = wantEffort
	}
	injectClaudePromptEffort(&req.Prompt, effModel, effEffort)

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	if proc.pipes.PID > 0 {
		sharedDescendantTracker.MarkWorking(proc.pipes.PID)
	}

	skillTargets := s.resolveSkillTargets(ctx)
	userMsg := map[string]any{
		"type": "user",
		"uuid": promptUUID,
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudeUserContentWithBudget(req, skillTargets, budget, promptUUID),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}

	if err := proc.writeJSONLine(userMsg); err != nil {
		if budget != nil {
			budget.Refund(promptUUID)
		}
		if proc.pipes.PID > 0 {
			sharedDescendantTracker.MarkSettled(proc.pipes.PID)
		}
		s.mu.Lock()
		done := s.activeTurnDone
		s.activeTurnID = ""
		s.activeTurnDone = nil
		s.activePromptUUID = ""
		s.steersClosed = true
		s.mu.Unlock()
		if done != nil {
			close(done)
		}
		s.armIdleTimer()
		return "", err
	}
	if budget != nil {
		budget.Commit(promptUUID)
	}
	return turnID, nil
}

func injectClaudePromptEffort(prompt *string, model, effort string) {
	if prompt == nil {
		return
	}
	_, promptEff := agentsvc.NormalizeClaudeEffortForModel(model, effort)
	if promptEff == "" {
		return
	}
	trimmed := strings.TrimSpace(*prompt)
	// Never prepend prompt-level effort tokens onto slash commands (`/compact`, `/review`, `/goal`, etc.).
	if strings.HasPrefix(trimmed, "/") {
		return
	}
	if strings.HasPrefix(strings.ToLower(trimmed), promptEff) {
		return
	}
	*prompt = promptEff + "\n\n" + *prompt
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
	curCW := s.contextWindow
	curAT := s.alwaysThinking
	curUC := s.ultracode
	fgSubagents := make([]string, 0, len(s.inFlightSubagents))
	seenToolUse := make(map[string]bool)
	for taskID, toolUseID := range s.inFlightSubagents {
		// Only background genuinely foreground subagents (not already in activeBgTasks).
		if toolUseID != "" && !seenToolUse[toolUseID] {
			if _, alreadyBg := s.activeBgTasks[taskID]; !alreadyBg {
				seenToolUse[toolUseID] = true
				fgSubagents = append(fgSubagents, toolUseID)
			}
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

	// Apply live model/effort/fastMode/ultracode selection on steer if changed.
	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	wantCW := strings.TrimSpace(req.ContextWindow)
	wantUC := req.Ultracode || strings.EqualFold(wantTier, "ultracode")
	atChanged := req.AlwaysThinking != nil && (curAT == nil || *req.AlwaysThinking != *curAT)
	if (wantModel != "" && wantModel != curModel) ||
		(wantEffort != "" && wantEffort != curEffort) ||
		(wantTier != "" && wantTier != curTier) ||
		(wantCW != "" && wantCW != curCW) ||
		atChanged ||
		(wantUC != curUC) {
		_ = s.SwitchSelectionInSession(ctx, wantModel, wantEffort, wantTier, wantCW, req.AlwaysThinking, wantUC)
	}

	effModel := curModel
	if wantModel != "" {
		effModel = wantModel
	}
	effEffort := curEffort
	if wantEffort != "" {
		effEffort = wantEffort
	}
	injectClaudePromptEffort(&req.Prompt, effModel, effEffort)

	skillTargets := s.resolveSkillTargets(ctx)
	steerUUID := GenerateUUIDv4()

	// Re-check turn state and register pending steer atomically under s.mu (preventing steersClosed race).
	s.mu.Lock()
	if s.steersClosed || s.activeTurnID != activeTurn || s.proc != proc || !proc.Alive() {
		s.mu.Unlock()
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}
	budget := s.attachmentBudget
	s.wasSteered = true
	s.pendingSteers = append(s.pendingSteers, pendingClaudeSteer{uuid: steerUUID, req: req})
	s.mu.Unlock()

	userMsg := map[string]any{
		"type":     "user",
		"uuid":     steerUUID,
		"priority": "next",
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudeUserContentWithBudget(req, skillTargets, budget, steerUUID),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}
	if err := proc.writeJSONLine(userMsg); err != nil {
		if budget != nil {
			budget.Refund(steerUUID)
		}
		// Remove failed steer WITHOUT calling acknowledgeSteerUUIDs (which would re-commit the refunded budget!).
		s.removePendingSteerLockedOrUnlock(steerUUID)
		return "", false, err
	}
	return activeTurn, true, nil
}

func (s *Session) removePendingSteerLockedOrUnlock(steerUUID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.pendingSteers[:0]
	for _, st := range s.pendingSteers {
		if st.uuid != steerUUID {
			kept = append(kept, st)
		}
	}
	s.pendingSteers = kept
}

func (s *Session) resolveSkillTargets(ctx context.Context) map[string]SkillTarget {
	if strings.TrimSpace(s.cwd) == "" {
		return nil
	}
	var (
		skills []agentsvc.SkillMeta
		err    error
	)
	if s.driver.skillCatalogInst != nil {
		skills, err = s.driver.skillCatalogInst(ctx, s.providerInstanceID, s.cwd)
	} else if s.driver.skillCatalog != nil {
		skills, err = s.driver.skillCatalog(ctx, s.cwd)
	} else {
		return nil
	}
	if err != nil || len(skills) == 0 {
		return nil
	}
	out := make(map[string]SkillTarget, len(skills)*2)
	byExt := make(map[string][]agentsvc.SkillMeta)
	var extOrder []string
	for _, sk := range skills {
		if !sk.Enabled {
			continue
		}
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			continue
		}
		scope := strings.TrimSpace(sk.Scope)
		cmdName := ""
		extID := ""
		if strings.HasPrefix(strings.ToLower(scope), "extension:") {
			extID = strings.ToLower(strings.TrimSpace(scope[len("extension:"):]))
			base := name
			if extID != "" && strings.HasPrefix(strings.ToLower(base), extID+":") {
				base = strings.TrimSpace(base[len(extID)+1:])
			}
			if extID != "" && base != "" {
				cmdName = extID + ":" + base
			}
		} else if scope == "repo-agents" || scope == "user-agents" {
			if !strings.Contains(name, ":") {
				cmdName = "agents-skills:" + name
			}
		}
		target := SkillTarget{
			Path:               strings.TrimSpace(sk.Path),
			UserInvocationOnly: sk.UserInvocationOnly,
			CommandName:        cmdName,
		}
		out[name] = target
		if cmdName != "" {
			if _, exists := out[cmdName]; !exists {
				out[cmdName] = target
			}
		}
		if extID != "" {
			if _, seen := byExt[extID]; !seen {
				extOrder = append(extOrder, extID)
			}
			byExt[extID] = append(byExt[extID], sk)
		}
	}
	for _, extID := range extOrder {
		if _, exists := out[extID]; exists {
			continue
		}
		list := byExt[extID]
		chosen := list[0]
		for _, sk := range list {
			if strings.EqualFold(sk.Name, "using-"+extID) || strings.EqualFold(sk.Name, extID) {
				chosen = sk
				break
			}
		}
		if !strings.EqualFold(chosen.Name, "using-"+extID) && !strings.EqualFold(chosen.Name, extID) {
			for _, sk := range list {
				if strings.EqualFold(sk.Name, "artifacts") {
					chosen = sk
					break
				}
			}
		}
		if target, ok := out[strings.TrimSpace(chosen.Name)]; ok {
			out[extID] = target
		}
	}
	return out
}

func (s *Session) detachAllTaskTailsLocked() []*activeTaskTail {
	if len(s.taskTails) == 0 {
		return nil
	}
	seen := make(map[*activeTaskTail]bool, len(s.taskTails))
	var out []*activeTaskTail
	for id, tail := range s.taskTails {
		delete(s.taskTails, id)
		if tail != nil && !seen[tail] {
			seen[tail] = true
			out = append(out, tail)
		}
	}
	return out
}

func drainDetachedTaskTails(tails []*activeTaskTail) {
	for _, tail := range tails {
		if tail == nil {
			continue
		}
		if tail.cancel != nil {
			tail.cancel()
		}
		if tail.done != nil {
			select {
			case <-tail.done:
			case <-time.After(1 * time.Second):
			}
		}
	}
}

func (s *Session) stopTaskTail(key string) {
	if key == "" {
		return
	}
	s.mu.Lock()
	tail := s.taskTails[key]
	if tail != nil {
		for k, v := range s.taskTails {
			if v == tail {
				delete(s.taskTails, k)
			}
		}
	}
	s.mu.Unlock()
	if tail != nil {
		drainDetachedTaskTails([]*activeTaskTail{tail})
	}
}

func (s *Session) stopRetryBudgetTimerLocked() {
	if s.retryBudgetTimer != nil {
		s.retryBudgetTimer.Stop()
		s.retryBudgetTimer = nil
	}
}

func (s *Session) stopUnansweredTimerLocked() {
	if s.unansweredTimer != nil {
		s.unansweredTimer.Stop()
		s.unansweredTimer = nil
	}
}

func (s *Session) armUnansweredTimerLocked(expectedTurn string) {
	if expectedTurn == "" || s.unansweredTimer != nil {
		return
	}
	s.unansweredTimer = time.AfterFunc(DefaultRetryBudgetTimeout, func() {
		s.mu.Lock()
		if s.activeTurnID != expectedTurn {
			s.mu.Unlock()
			return
		}
		s.unansweredTimer = nil
		s.retryBudgetErr = "Claude did not respond to the request within 10 minutes."
		proc := s.proc
		s.mu.Unlock()
		if proc != nil {
			intrCtx, cancel := context.WithTimeout(context.Background(), DefaultInterruptGrace)
			_, _ = proc.sendControlRequest(intrCtx, map[string]any{"subtype": ControlSubtypeInterrupt})
			cancel()
			_ = proc.Close()
		}
	})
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
	s.userInterrupted = true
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

	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, cwd)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, cwd, parsedExtra.settingsMap, model)
	spec := BuildLaunchSpec(LaunchParams{
		ExecutablePath:        s.driver.executablePath(),
		Cwd:                   cwd,
		Env:                   s.driver.envForSession(s.providerInstanceID, cwd, map[string]string{"MCP_CONNECTION_NONBLOCKING": "0"}),
		Model:                 routedModel,
		Effort:                effort,
		CustomModels:          cfg.CustomModels,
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
	s.stopRetryBudgetTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	proc := s.proc
	s.proc = nil
	s.mu.Unlock()

	drainDetachedTaskTails(tails)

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
		State            string   `json:"state,omitempty"`
		SessionID        string   `json:"session_id,omitempty"`
		UUID             string   `json:"uuid,omitempty"`
		ParentToolUseID  string   `json:"parent_tool_use_id,omitempty"`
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
		if (head.Type == "user" || head.Type == "assistant") && strings.TrimSpace(head.ParentToolUseID) == "" {
			if s.emittedMessageUUIDs == nil {
				s.emittedMessageUUIDs = make(map[string]struct{})
			}
			s.emittedMessageUUIDs[head.UUID] = struct{}{}
		}
		s.mu.Unlock()
	}
	// Track prompt echo mode & mark steered prompts as read when Claude echoes their UUID.
	if head.Type == "user" && head.UUID != "" {
		s.mu.Lock()
		if head.UUID == s.activePromptUUID && s.promptEchoMode == "" {
			s.promptEchoMode = "early"
		}
		s.mu.Unlock()
	}
	if head.UserMessageUUID != "" || len(head.UserMessageUUIDs) > 0 {
		s.mu.Lock()
		if s.promptEchoMode == "" {
			if head.Type == "result" {
				s.promptEchoMode = "result_only"
			} else {
				s.promptEchoMode = "acknowledged"
			}
		}
		s.mu.Unlock()
	}
	if head.UserMessageUUID != "" {
		s.acknowledgeSteerUUIDs(head.UserMessageUUID)
	}
	if len(head.UserMessageUUIDs) > 0 {
		s.acknowledgeSteerUUIDs(head.UserMessageUUIDs...)
	}

	// Match T3 Code ClaudeAdapterV2: only command_lifecycle state="started" acknowledges a steer;
	// cancelled/discarded/refused removes that steer, refunds its PDF budget, and releases heldResult
	// ONLY when no other steers remain pending. Also detects completed-without-started for activePromptUUID.
	if head.Type == "command_lifecycle" {
		cmdUUID := strings.TrimSpace(head.CommandUUID)
		state := strings.ToLower(strings.TrimSpace(head.State))
		switch state {
		case "started":
			s.mu.Lock()
			if s.promptEchoMode == "" {
				s.promptEchoMode = "acknowledged"
			}
			isPrompt := cmdUUID != "" && cmdUUID == s.activePromptUUID
			if isPrompt {
				s.promptStartedSeen = true
				s.armUnansweredTimerLocked(s.activeTurnID)
			}
			held := s.heldResult
			s.heldResult = nil
			s.mu.Unlock()
			if cmdUUID != "" && !isPrompt {
				s.acknowledgeSteerUUIDs(cmdUUID)
			}
			if len(held) > 0 {
				s.absorbHeldResultSegment(held)
			}
		case "completed":
			s.mu.Lock()
			isUnstartedPrompt := cmdUUID != "" && cmdUUID == s.activePromptUUID && !s.promptStartedSeen && s.activeTurnID != ""
			turnID := s.activeTurnID
			nativeID := s.nativeThreadID
			doneCh := s.activeTurnDone
			if isUnstartedPrompt {
				s.activeTurnID = ""
				s.activeTurnDone = nil
				s.activePromptUUID = ""
				s.steersClosed = true
				s.stopRetryBudgetTimerLocked()
				s.stopUnansweredTimerLocked()
			}
			s.mu.Unlock()
			if isUnstartedPrompt {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "turn_completed",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					Status:    "failed",
					Error:     "Claude acknowledged the message but never started a turn for it.",
				})
				if doneCh != nil {
					close(doneCh)
				}
				s.armIdleTimer()
			}
		case "cancelled", "discarded", "refused":
			s.mu.Lock()
			budget := s.attachmentBudget
			var rejectedSteer *pendingClaudeSteer
			if cmdUUID != "" {
				if budget != nil {
					budget.Refund(cmdUUID)
				}
				kept := s.pendingSteers[:0]
				for _, st := range s.pendingSteers {
					if st.uuid == cmdUUID {
						cp := st
						rejectedSteer = &cp
					} else {
						kept = append(kept, st)
					}
				}
				s.pendingSteers = kept
			}
			var releaseHeld []byte
			if len(s.heldResult) > 0 && len(s.pendingSteers) == 0 {
				releaseHeld = s.heldResult
				s.heldResult = nil
			}
			s.mu.Unlock()
			if rejectedSteer != nil && s.driver.onUnreadSteer != nil {
				s.driver.onUnreadSteer(s.sessionID, rejectedSteer.req)
			}
			if len(releaseHeld) > 0 {
				s.finalizeResultFrame(releaseHeld, true)
			}
		}
		return
	}

	// Cancel unanswered watchdog on first substantive root frame.
	if strings.TrimSpace(head.ParentToolUseID) == "" &&
		(head.Type == "stream_event" || head.Type == "assistant" || head.Type == "result" || head.Type == "control_request") {
		s.mu.Lock()
		s.stopUnansweredTimerLocked()
		s.mu.Unlock()
	}

	switch head.Type {
	case "control_request":
		var env controlRequestEnvelope
		if json.Unmarshal(line, &env) == nil {
			go s.handleInboundControlRequest(env)
		}

	case "control_cancel_request":
		var cancelReq struct {
			RequestID string `json:"request_id"`
		}
		if json.Unmarshal(line, &cancelReq) == nil && strings.TrimSpace(cancelReq.RequestID) != "" {
			reqID := strings.TrimSpace(cancelReq.RequestID)
			s.mu.Lock()
			cancelFn := s.pendingCancelMap[reqID]
			delete(s.pendingCancelMap, reqID)
			s.mu.Unlock()
			if cancelFn != nil {
				cancelFn()
			}
			if s.driver.onControlCancelRequest != nil {
				s.driver.onControlCancelRequest(s.sessionID, reqID)
			}
		}

	case "conversation_reset":
		s.handleConversationReset()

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
				if turnID == "" {
					turnID = s.lastTurnID
				}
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

func (s *Session) handleConversationReset() {
	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.curMsgUsage = nil
	s.lastStepUsage = nil
	if s.attachmentBudget != nil {
		s.attachmentBudget.OnFullCompaction()
	}
	cum := s.cumUsage
	ctxWin := s.resolveContextWindowLocked(nil)
	s.mu.Unlock()
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		TokenUsage: &agentsvc.TokenUsageSnapshot{
			TotalTokens:           cum.TotalTokens,
			InputTokens:           cum.InputTokens,
			CachedInputTokens:     cum.CachedInputTokens,
			OutputTokens:          cum.OutputTokens,
			ReasoningOutputTokens: cum.ReasoningOutputTokens,
			LastInputTokens:       0,
			LastTurnTotalTokens:   0,
			ModelContextWindow:    ctxWin,
		},
	})
}

func (s *Session) absorbHeldResultSegment(held []byte) {
	var res struct {
		Result     string          `json:"result"`
		ModelUsage json.RawMessage `json:"modelUsage,omitempty"`
		Usage      *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			OutputTokensDetails      *struct {
				ThinkingTokens int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details,omitempty"`
		} `json:"usage"`
	}
	if json.Unmarshal(held, &res) != nil {
		return
	}
	curLedger, reportedWindows := ParseModelLedger(res.ModelUsage)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(reportedWindows) > 0 {
		if s.contextWindows == nil {
			s.contextWindows = make(map[string]int64, len(reportedWindows))
		}
		for m, cw := range reportedWindows {
			s.contextWindows[m] = cw
		}
	}
	ledgerDelta := ComputeLedgerDelta(s.modelLedger, curLedger)
	if curLedger != nil {
		s.modelLedger = curLedger
	}
	if ledgerDelta != nil && s.steeredLedgerValid {
		s.steeredLedgerUsage.InputTokens += ledgerDelta.InputTokens
		s.steeredLedgerUsage.OutputTokens += ledgerDelta.OutputTokens
	} else {
		s.steeredLedgerValid = false
	}
	if res.Usage != nil {
		inSeg := res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
		s.steeredSegmentUsage.InputTokens += inSeg
		s.steeredSegmentUsage.CachedTokens += res.Usage.CacheReadInputTokens
		s.steeredSegmentUsage.OutputTokens += res.Usage.OutputTokens
		if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
			s.steeredSegmentUsage.ReasoningTokens += res.Usage.OutputTokensDetails.ThinkingTokens
		}
	}
	if txt := strings.TrimSpace(res.Result); txt != "" {
		if s.steeredFallbackText != "" {
			s.steeredFallbackText += "\n\n" + txt
		} else {
			s.steeredFallbackText = txt
		}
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
			SessionID      string          `json:"session_id"`
			Model          string          `json:"model"`
			PermissionMode string          `json:"permissionMode"`
			Capabilities   map[string]bool `json:"capabilities"`
			MCPServers     []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
				Scope  string `json:"scope"`
			} `json:"mcp_servers"`
		}
		if json.Unmarshal(line, &sysInit) == nil {
			s.mu.Lock()
			if strings.TrimSpace(sysInit.SessionID) != "" {
				s.nativeThreadID = strings.TrimSpace(sysInit.SessionID)
			}
			if s.model == "" && strings.TrimSpace(sysInit.Model) != "" {
				s.model = strings.TrimSpace(sysInit.Model)
			}
			if pm := strings.TrimSpace(sysInit.PermissionMode); pm != "" {
				if s.openedPermissionMode == "" {
					s.openedPermissionMode = pm
				}
				s.activePermissionMode = pm
			}
			if len(sysInit.Capabilities) > 0 {
				if s.mcpCapabilities == nil {
					s.mcpCapabilities = make(map[string]bool, len(sysInit.Capabilities))
				}
				for k, v := range sysInit.Capabilities {
					s.mcpCapabilities[k] = v
				}
			}
			for _, srv := range sysInit.MCPServers {
				if isClaudeExternalAuthCandidate(srv.Name, srv.Scope) {
					st := strings.ToLower(strings.TrimSpace(srv.Status))
					if st == "pending" || st == "needs-auth" {
						s.checkMCPSignIns = true
					}
				}
			}
			s.mu.Unlock()
		}

	case "status":
		var st struct {
			Status         *string `json:"status"`
			CompactResult  *string `json:"compact_result"`
			CompactError   string  `json:"compact_error"`
			PermissionMode string  `json:"permissionMode"`
		}
		if json.Unmarshal(line, &st) != nil {
			return
		}
		if strings.TrimSpace(st.PermissionMode) != "" {
			s.mu.Lock()
			s.activePermissionMode = strings.TrimSpace(st.PermissionMode)
			s.mu.Unlock()
		}
		normStatus := ""
		if st.Status != nil {
			normStatus = strings.ToLower(strings.TrimSpace(*st.Status))
		}
		compactRes := ""
		hasCompactRes := st.CompactResult != nil
		if st.CompactResult != nil {
			compactRes = strings.ToLower(strings.TrimSpace(*st.CompactResult))
		}
		if normStatus == "requesting" {
			s.mu.Lock()
			s.armUnansweredTimerLocked(s.activeTurnID)
			s.mu.Unlock()
			return
		}
		if normStatus == "compacting" {
			s.mu.Lock()
			if s.compactionItemID != "" {
				s.mu.Unlock()
				return
			}
			s.itemSeq++
			itemID := fmt.Sprintf("%s-compaction-%d", turnID, s.itemSeq)
			s.compactionItemID = itemID
			if s.attachmentBudget != nil {
				s.attachmentBudget.BeginCompaction()
			}
			s.mu.Unlock()
			nowMs := time.Now().UnixMilli()
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_started",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    "running",
				Item: &agentsvc.TurnItem{
					ID:          itemID,
					Kind:        "compaction",
					Status:      "running",
					StartedAtMs: nowMs,
				},
			})
			return
		}
		// Match T3 Code ClaudeAdapterV2:11468-11469: only finalize compaction on explicit compact_result
		// OR status==null when permissionMode is NOT set (prevents permissionMode status frames from
		// spuriously failing an active compaction!).
		if hasCompactRes || (normStatus == "" && strings.TrimSpace(st.PermissionMode) == "") {
			s.mu.Lock()
			itemID := s.compactionItemID
			wasUserInterrupted := s.userInterrupted
			if itemID != "" {
				s.compactionItemID = ""
				if compactRes != "success" && s.attachmentBudget != nil {
					s.attachmentBudget.CancelCompaction()
				}
			}
			s.mu.Unlock()
			if itemID != "" {
				errTxt := strings.TrimSpace(st.CompactError)
				finalStatus := "completed"
				if compactRes == "failed" {
					if wasUserInterrupted {
						finalStatus = "interrupted"
					} else {
						finalStatus = "failed"
					}
				} else if compactRes != "success" {
					if wasUserInterrupted || errTxt == "" {
						finalStatus = "interrupted"
					} else {
						finalStatus = "failed"
					}
				}
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "item_completed",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    itemID,
					Status:    finalStatus,
					Error:     errTxt,
					Item: &agentsvc.TurnItem{
						ID:     itemID,
						Kind:   "compaction",
						Text:   errTxt,
						Status: finalStatus,
					},
				})
			}
		}

	case "conversation_reset":
		s.handleConversationReset()

	case "session_title_changed":
		var tc struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(line, &tc) == nil && strings.TrimSpace(tc.Title) != "" {
			if s.driver.onSessionTitleChanged != nil {
				s.driver.onSessionTitleChanged(s.sessionID, strings.TrimSpace(tc.Title))
			}
		}

	case "background_tasks_changed":
		var btc struct {
			Tasks []struct {
				TaskID      string `json:"task_id"`
				ID          string `json:"id"`
				TaskType    string `json:"task_type"`
				Type        string `json:"type"`
				Description string `json:"description"`
				Command     string `json:"command"`
			} `json:"tasks"`
		}
		if json.Unmarshal(line, &btc) == nil {
			s.mu.Lock()
			prevBgCount := s.runningBackgroundTaskCountLocked()
			nextBg := make(map[string]string, len(btc.Tasks))
			nextMonitors := make(map[string]bool)
			nextWakeups := make(map[string]bool)
			for _, t := range btc.Tasks {
				id := strings.TrimSpace(t.TaskID)
				if id == "" {
					id = strings.TrimSpace(t.ID)
				}
				if id == "" {
					continue
				}
				desc := strings.TrimSpace(t.Description)
				if desc == "" {
					desc = strings.TrimSpace(t.Command)
				}
				nextBg[id] = desc
				tt := strings.ToLower(strings.TrimSpace(t.TaskType))
				if tt == "" {
					tt = strings.ToLower(strings.TrimSpace(t.Type))
				}
				if strings.Contains(tt, "monitor") {
					nextMonitors[id] = true
				}
				if strings.Contains(tt, "wakeup") || strings.Contains(tt, "schedule") {
					nextWakeups[id] = true
				}
			}
			s.activeBgTasks = nextBg
			s.monitorTasks = nextMonitors
			s.scheduledWakeups = nextWakeups
			nextBgCount := s.runningBackgroundTaskCountLocked()
			s.mu.Unlock()
			if nextBgCount != prevBgCount {
				s.emitEvent(agentsvc.SessionEvent{
					Type:                "background_tasks_changed",
					SessionID:           s.sessionID,
					ThreadID:            nativeID,
					TurnID:              turnID,
					BackgroundTaskCount: nextBgCount,
				})
			}
		}

	case "informational", "model_refusal_fallback":
		var info struct {
			Message             string `json:"message"`
			Text                string `json:"text"`
			PreventContinuation bool   `json:"prevent_continuation"`
		}
		if json.Unmarshal(line, &info) == nil {
			msg := strings.TrimSpace(info.Message)
			if msg == "" {
				msg = strings.TrimSpace(info.Text)
			}
			// Suppress passive `Stop says:` hook messages unless prevent_continuation is true (T3 Code:11613-11661).
			if msg != "" && (info.PreventContinuation || !strings.HasPrefix(msg, "Stop says:")) {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					Text:      msg,
				})
			}
		}

	case "ui_panes":
		var panes struct {
			FocusRequestedID string `json:"focus_requested_id"`
		}
		if json.Unmarshal(line, &panes) == nil && strings.TrimSpace(panes.FocusRequestedID) != "" {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				Text:      "Claude requested an interactive terminal UI pane that is not supported in headless mode.",
			})
		}

	case "compact_boundary":
		var cb struct {
			CompactMetadata *struct {
				PreTokens         int64           `json:"pre_tokens"`
				PostTokens        int64           `json:"post_tokens"`
				PreservedSegment  json.RawMessage `json:"preserved_segment,omitempty"`
				PreservedMessages json.RawMessage `json:"preserved_messages,omitempty"`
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
		s.curMsgUsage = nil
		s.lastStepUsage = nil
		isPartial := cb.CompactMetadata != nil && (len(bytes.TrimSpace(cb.CompactMetadata.PreservedSegment)) > 0 || len(bytes.TrimSpace(cb.CompactMetadata.PreservedMessages)) > 0)
		if !isPartial && s.attachmentBudget != nil {
			s.attachmentBudget.OnFullCompaction()
		}
		cum := s.cumUsage
		var ctxWin *int64
		if s.model != "" && s.contextWindows[s.model] > 0 {
			w := s.contextWindows[s.model]
			ctxWin = &w
		}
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
		if cb.CompactMetadata != nil && cb.CompactMetadata.PostTokens > 0 {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "token_usage_updated",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				TokenUsage: &agentsvc.TokenUsageSnapshot{
					TotalTokens:           cum.TotalTokens,
					InputTokens:           cum.InputTokens,
					CachedInputTokens:     cum.CachedInputTokens,
					OutputTokens:          cum.OutputTokens,
					ReasoningOutputTokens: cum.ReasoningOutputTokens,
					LastInputTokens:       cb.CompactMetadata.PostTokens,
					LastTurnTotalTokens:   cb.CompactMetadata.PostTokens,
					ModelContextWindow:    ctxWin,
				},
			})
		}
		s.emitStep(agentsvc.StepEvent{
			TurnID: turnID,
			ItemID: itemID,
			Kind:   agentsvc.StepKindCompaction,
		})

	case "task_started":
		var ts struct {
			TaskID         string `json:"task_id"`
			ToolUseID      string `json:"tool_use_id"`
			SessionID      string `json:"session_id"`
			TaskType       string `json:"task_type"`
			Description    string `json:"description"`
			IsBackgrounded bool   `json:"is_backgrounded"`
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
		isSubagentTask := taskType == "local_agent" || taskType == "subagent" || taskType == "agent" || taskType == "local_workflow"
		isMonitorTask := taskType == "monitor" || strings.Contains(taskType, "monitor")
		isWakeupTask := taskType == "schedule_wakeup" || strings.Contains(taskType, "wakeup")

		s.mu.Lock()
		prevBgCount := s.runningBackgroundTaskCountLocked()
		// CRITICAL: Only record genuinely backgrounded tasks (or monitors/wakeups) in activeBgTasks so
		// foreground `local_bash` commands NEVER leak permanently when they finish via tool_result without task_notification!
		if ts.IsBackgrounded || isMonitorTask || isWakeupTask {
			if s.activeBgTasks == nil {
				s.activeBgTasks = make(map[string]string)
			}
			s.activeBgTasks[taskID] = strings.TrimSpace(ts.Description)
			if isMonitorTask {
				if s.monitorTasks == nil {
					s.monitorTasks = make(map[string]bool)
				}
				s.monitorTasks[taskID] = true
			}
			if isWakeupTask {
				if s.scheduledWakeups == nil {
					s.scheduledWakeups = make(map[string]bool)
				}
				s.scheduledWakeups[taskID] = true
			}
		} else {
			if s.foregroundTasks == nil {
				s.foregroundTasks = make(map[string]bool)
			}
			s.foregroundTasks[taskID] = true
		}
		if isSubagentTask {
			s.turnHasSubagents = true
			if toolUseID != "" {
				if s.inFlightSubagents == nil {
					s.inFlightSubagents = make(map[string]string)
				}
				s.inFlightSubagents[taskID] = toolUseID
			}
		}
		if toolUseID != "" {
			if s.toolUseToTaskID == nil {
				s.toolUseToTaskID = make(map[string]string)
			}
			s.toolUseToTaskID[toolUseID] = taskID
		}
		nextBgCount := s.runningBackgroundTaskCountLocked()
		s.mu.Unlock()
		if nextBgCount != prevBgCount {
			s.emitEvent(agentsvc.SessionEvent{
				Type:                "background_tasks_changed",
				SessionID:           s.sessionID,
				ThreadID:            nativeID,
				TurnID:              turnID,
				BackgroundTaskCount: nextBgCount,
			})
		}
		// Match T3 Code: only tail foreground `local_bash` command executions.
		isForegroundLocalBash := taskType == "local_bash" && !ts.IsBackgrounded
		if isSubagentTask || !isForegroundLocalBash {
			return
		}
		if toolUseID != "" {
			s.mu.Lock()
			procEnv := s.procEnv
			sessNative := strings.TrimSpace(ts.SessionID)
			if sessNative == "" {
				sessNative = s.nativeThreadID
			}
			if s.taskTails == nil {
				s.taskTails = make(map[string]*activeTaskTail)
			}
			if _, exists := s.taskTails[toolUseID]; exists {
				s.mu.Unlock()
				return
			}
			tailCtx, tailCancel := context.WithCancel(context.Background())
			tail := &activeTaskTail{cancel: tailCancel, done: make(chan struct{})}
			s.taskTails[toolUseID] = tail
			if taskID != "" {
				s.taskTails["task:"+taskID] = tail
			}
			s.mu.Unlock()

			root := TaskOutputRoot(procEnv, s.cwd)
			if root != "" && sessNative != "" {
				go func() {
					defer close(tail.done)
					TailTaskOutput(tailCtx, root, sessNative, taskID, func(chunk string) {
						s.emitEvent(agentsvc.SessionEvent{
							Type:      "command_output_delta",
							SessionID: s.sessionID,
							ThreadID:  sessNative,
							TurnID:    turnID,
							ItemID:    toolUseID,
							Delta:     chunk,
						})
					})
				}()
			} else {
				tailCancel()
				close(tail.done)
			}
		}

	case "task_progress":
		var tp struct {
			TaskID           string                  `json:"task_id"`
			ToolUseID        string                  `json:"tool_use_id"`
			Description      string                  `json:"description"`
			WorkflowProgress []WorkflowProgressEntry `json:"workflow_progress"`
		}
		if json.Unmarshal(line, &tp) == nil {
			itemID := strings.TrimSpace(tp.ToolUseID)
			if itemID == "" {
				itemID = strings.TrimSpace(tp.TaskID)
			}
			if itemID != "" && len(tp.WorkflowProgress) > 0 {
				s.mu.Lock()
				if s.workflowStates == nil {
					s.workflowStates = make(map[string]*WorkflowProgressState)
				}
				st := s.workflowStates[itemID]
				if st == nil {
					st = &WorkflowProgressState{}
					s.workflowStates[itemID] = st
				}
				delta := MergeWorkflowProgress(st, tp.WorkflowProgress)
				s.mu.Unlock()
				if delta != "" {
					s.emitEvent(agentsvc.SessionEvent{
						Type:      "command_output_delta",
						SessionID: s.sessionID,
						ThreadID:  nativeID,
						TurnID:    turnID,
						ItemID:    itemID,
						Delta:     delta,
					})
				}
			} else if itemID != "" && strings.TrimSpace(tp.Description) != "" {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "command_output_delta",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    itemID,
					Delta:     strings.TrimSpace(tp.Description) + "\n",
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
				prevBgCount := s.runningBackgroundTaskCountLocked()
				delete(s.inFlightSubagents, tid)
				if toolID := strings.TrimSpace(tn.ToolUseID); toolID != "" {
					delete(s.toolUseToTaskID, toolID)
				}
				for tuID, mappedTaskID := range s.toolUseToTaskID {
					if mappedTaskID == tid {
						delete(s.toolUseToTaskID, tuID)
					}
				}
				delete(s.activeBgTasks, tid)
				delete(s.foregroundTasks, tid)
				delete(s.monitorTasks, tid)
				delete(s.scheduledWakeups, tid)
				waiter := s.stopTaskWaiters[tid]
				delete(s.stopTaskWaiters, tid)
				nextBgCount := s.runningBackgroundTaskCountLocked()
				s.mu.Unlock()
				if waiter != nil {
					close(waiter)
				}
				if nextBgCount != prevBgCount {
					s.emitEvent(agentsvc.SessionEvent{
						Type:                "background_tasks_changed",
						SessionID:           s.sessionID,
						ThreadID:            nativeID,
						TurnID:              turnID,
						BackgroundTaskCount: nextBgCount,
					})
				}
			}
		}

	case "api_retry":
		var ar struct {
			Error        string `json:"error"`
			Message      string `json:"message"`
			Attempt      int    `json:"attempt"`
			MaxAttempts  int    `json:"max_attempts"`
			MaxRetries   int    `json:"max_retries"`
			RetryDelayMs int64  `json:"retry_delay_ms"`
		}
		if json.Unmarshal(line, &ar) == nil {
			msg := strings.TrimSpace(ar.Message)
			if msg == "" {
				msg = strings.TrimSpace(ar.Error)
			}
			maxAtt := ar.MaxAttempts
			if maxAtt == 0 {
				maxAtt = ar.MaxRetries
			}
			s.mu.Lock()
			if s.activeTurnID != "" && s.retryBudgetTimer == nil {
				expectedTurn := s.activeTurnID
				capturedErr := msg
				if capturedErr == "" {
					capturedErr = "Claude API retry budget (10m) exhausted."
				}
				s.retryBudgetTimer = time.AfterFunc(DefaultRetryBudgetTimeout, func() {
					s.mu.Lock()
					if s.activeTurnID != expectedTurn {
						s.mu.Unlock()
						return
					}
					s.retryBudgetErr = capturedErr
					proc := s.proc
					s.retryBudgetTimer = nil
					s.mu.Unlock()
					if proc != nil {
						intrCtx, cancel := context.WithTimeout(context.Background(), DefaultInterruptGrace)
						_, _ = proc.sendControlRequest(intrCtx, map[string]any{"subtype": ControlSubtypeInterrupt})
						cancel()
						_ = proc.Close()
					}
				})
			}
			s.mu.Unlock()
			if msg != "" {
				s.emitEvent(agentsvc.SessionEvent{
					Type:             "error",
					SessionID:        s.sessionID,
					ThreadID:         nativeID,
					TurnID:           turnID,
					Error:            msg,
					WillRetry:        true,
					RetryAttempt:     ar.Attempt,
					RetryMaxAttempts: maxAtt,
					RetryDelayMs:     ar.RetryDelayMs,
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

	reqCtx, reqCancel := context.WithCancel(proc.reqCtx)
	if env.RequestID != "" {
		s.mu.Lock()
		if s.pendingCancelMap == nil {
			s.pendingCancelMap = make(map[string]context.CancelFunc)
		}
		s.pendingCancelMap[env.RequestID] = reqCancel
		s.mu.Unlock()
		defer func() {
			reqCancel()
			s.mu.Lock()
			delete(s.pendingCancelMap, env.RequestID)
			s.mu.Unlock()
		}()
	} else {
		defer reqCancel()
	}

	switch reqHead.Subtype {
	case ControlSubtypeCanUseTool:
		var payload canUseToolPayload
		if err := json.Unmarshal(env.Request, &payload); err != nil {
			_ = proc.sendControlResponse(env.RequestID, nil, err.Error())
			return
		}
		resp := s.evaluateCanUseTool(reqCtx, turnID, payload)
		_ = proc.sendControlResponse(env.RequestID, resp, "")

	case ControlSubtypeMCPElicitation, "mcp_elicitation":
		resp := s.evaluateMCPElicitation(reqCtx, turnID, env.RequestID, env.Request)
		_ = proc.sendControlResponse(env.RequestID, resp, "")

	case ControlSubtypeUserDialog, "user_dialog":
		resp, errMsg := s.evaluateUserDialog(reqCtx, turnID, env.RequestID, env.Request)
		_ = proc.sendControlResponse(env.RequestID, resp, errMsg)

	default:
		// Hook / Stop / unknown control callbacks default to continue cleanly.
		_ = proc.sendControlResponse(env.RequestID, map[string]any{"continue": true}, "")
	}
}

func formatCommaInt64(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

func formatSessionAgeMinutes(mins int) string {
	if mins >= 60 {
		h := mins / 60
		m := mins % 60
		if m > 0 {
			return fmt.Sprintf("%dh %dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dm", mins)
}

// evaluateUserDialog handles Claude Code's `request_user_dialog` (`resume_return`) stale-session
// compaction dialog (matching T3 Code ClaudeAdapterV2 onUserDialog + claudeCompaction.ts).
func (s *Session) evaluateUserDialog(ctx context.Context, turnID, requestID string, raw json.RawMessage) (map[string]any, string) {
	var dlg struct {
		DialogKind  string `json:"dialog_kind"`
		DialogKindC string `json:"dialogKind"`
		DialogType  string `json:"dialog_type"`
		Kind        string `json:"kind"`
		TokenCount  int64  `json:"token_count"`
		IdleMinutes int    `json:"idle_minutes"`
		Message     string `json:"message"`
		Payload     *struct {
			SessionAgeMinutes int   `json:"sessionAgeMinutes"`
			EstimatedTokens   int64 `json:"estimatedTokens"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(raw, &dlg)
	kind := strings.ToLower(strings.TrimSpace(dlg.DialogKind))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(dlg.DialogKindC))
	}
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(dlg.DialogType))
	}
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(dlg.Kind))
	}
	if kind != "" && kind != "resume_return" {
		return nil, fmt.Sprintf("unsupported user dialog kind: %s", kind)
	}
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	if cfg.IdleCompactionMode == agentsvc.ClaudeIdleCompactionNever {
		return map[string]any{
			"behavior": "completed",
			"result":   "continue",
		}, ""
	}
	if s.onApproval == nil {
		return map[string]any{"behavior": "cancelled"}, ""
	}
	ageMins := dlg.IdleMinutes
	estTokens := dlg.TokenCount
	if dlg.Payload != nil {
		if dlg.Payload.SessionAgeMinutes > 0 {
			ageMins = dlg.Payload.SessionAgeMinutes
		}
		if dlg.Payload.EstimatedTokens > 0 {
			estTokens = dlg.Payload.EstimatedTokens
		}
	}
	questionText := strings.TrimSpace(dlg.Message)
	if questionText == "" {
		if estTokens > 0 && ageMins > 0 {
			questionText = fmt.Sprintf("This session has been idle for %s with ~%s tokens in context. Compact it before continuing?", formatSessionAgeMinutes(ageMins), formatCommaInt64(estTokens))
		} else {
			questionText = "This session's prompt cache has expired. Compact conversation history before continuing?"
		}
	}
	argsRaw, _ := json.Marshal(map[string]any{
		"questions": []map[string]any{{
			"header":   "Compact stale session",
			"question": questionText,
			"options": []map[string]any{
				{"label": "Compact and continue", "description": "Summarize history first, then send your message"},
				{"label": "Keep full history", "description": "Continue without compacting this time"},
				{"label": "Don't ask again", "description": "Keep full history and skip future resume compaction prompts"},
			},
		}},
	})
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      "user-dialog:" + requestID,
		TurnID:         turnID,
		ItemID:         "user-dialog:" + requestID,
		Kind:           agentsvc.PendingRequestUserInput,
		ToolName:       "AskUserQuestion",
		Cwd:            s.cwd,
		Arguments:      argsRaw,
		IsUserInput:    true,
		BypassOverride: true,
	})
	if err != nil {
		return map[string]any{"behavior": "cancelled"}, ""
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	if action == "cancel" || action == "decline" || action == "deny" {
		return map[string]any{"behavior": "cancelled"}, ""
	}
	choice := ""
	for _, vals := range dec.Answers {
		if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			choice = strings.ToLower(strings.TrimSpace(vals[0]))
			break
		}
	}
	switch {
	case strings.Contains(choice, "compact"):
		return map[string]any{"behavior": "completed", "result": "compact"}, ""
	case strings.Contains(choice, "don't ask") || strings.Contains(choice, "never"):
		if s.driver.onResumeCompactionNever != nil {
			s.driver.onResumeCompactionNever(s.providerInstanceID)
		}
		return map[string]any{"behavior": "completed", "result": "never"}, ""
	default:
		return map[string]any{"behavior": "completed", "result": "continue"}, ""
	}
}

// stripSchemaDefaults removes `"default"` ONLY from each property schema under `schema["properties"]`,
// never deleting a legitimate form property literally named `"default"` (T3 Code ClaudeAdapterV2:4778-4794).
func stripSchemaDefaults(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		if k == "properties" {
			if props, ok := v.(map[string]any); ok {
				cleanProps := make(map[string]any, len(props))
				for propName, propVal := range props {
					if propMap, okMap := propVal.(map[string]any); okMap {
						cp := make(map[string]any, len(propMap))
						for pk, pv := range propMap {
							if pk == "default" {
								continue
							}
							cp[pk] = pv
						}
						cleanProps[propName] = cp
					} else {
						cleanProps[propName] = propVal
					}
				}
				out[k] = cleanProps
				continue
			}
		}
		out[k] = v
	}
	return out
}

func buildMCPElicitationFormContent(schema map[string]any, answers map[string][]string) map[string]any {
	content := make(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	for fieldName, vals := range answers {
		if len(vals) == 0 {
			continue
		}
		rawVal := strings.TrimSpace(vals[0])
		propSchema, _ := props[fieldName].(map[string]any)
		fieldType, _ := propSchema["type"].(string)
		switch strings.ToLower(strings.TrimSpace(fieldType)) {
		case "boolean":
			content[fieldName] = strings.EqualFold(rawVal, "true") || rawVal == "1" || strings.EqualFold(rawVal, "yes")
		case "integer":
			if n, err := strconv.ParseInt(rawVal, 10, 64); err == nil {
				content[fieldName] = n
			}
		case "number":
			if f, err := strconv.ParseFloat(rawVal, 64); err == nil {
				content[fieldName] = f
			}
		case "array":
			content[fieldName] = vals
		default:
			content[fieldName] = rawVal
		}
	}
	return content
}

func (s *Session) evaluateMCPElicitation(ctx context.Context, turnID, requestID string, raw json.RawMessage) map[string]any {
	var req struct {
		ServerName         string         `json:"serverName"`
		MCPServerName      string         `json:"mcp_server_name"`
		DisplayName        string         `json:"display_name"`
		Title              string         `json:"title"`
		Description        string         `json:"description"`
		Message            string         `json:"message"`
		Mode               string         `json:"mode"`
		URL                string         `json:"url"`
		RequestedSchema    map[string]any `json:"requestedSchema"`
		RequestedSchemaSnk map[string]any `json:"requested_schema"`
	}
	if json.Unmarshal(raw, &req) != nil || s.onApproval == nil {
		return map[string]any{"action": "cancel"}
	}
	serverName := strings.TrimSpace(req.MCPServerName)
	if serverName == "" {
		serverName = strings.TrimSpace(req.ServerName)
	}
	if serverName == "" {
		serverName = strings.TrimSpace(req.DisplayName)
	}
	schema := req.RequestedSchemaSnk
	if len(schema) == 0 {
		schema = req.RequestedSchema
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		message = strings.TrimSpace(req.Description)
	}
	if message == "" {
		message = strings.TrimSpace(req.Title)
	}
	// Match T3 Code onElicitationEffect: cancel unrenderable `url` mode elicitations.
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "" && mode != "form" {
		return map[string]any{"action": "cancel"}
	}
	grantKey := serverName + "\x00" + message
	s.mu.Lock()
	if cached, ok := s.mcpElicitationGrants[grantKey]; ok {
		s.mu.Unlock()
		resp := map[string]any{"action": "accept"}
		if len(cached) > 0 {
			resp["content"] = cached
		}
		return resp
	}
	s.mu.Unlock()

	cleanSchema := stripSchemaDefaults(schema)
	normPayload, _ := json.Marshal(map[string]any{
		"serverName":      serverName,
		"message":         message,
		"mode":            "form",
		"url":             strings.TrimSpace(req.URL),
		"requestedSchema": cleanSchema,
	})

	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:      "mcp-elicitation:" + requestID,
		TurnID:         turnID,
		ItemID:         "mcp-elicitation:" + requestID,
		Kind:           agentsvc.PendingRequestMcpElicitation,
		ToolName:       serverName,
		Command:        message,
		DecisionReason: message,
		Cwd:            s.cwd,
		Arguments:      normPayload,
		BypassOverride: true,
	})
	if err != nil {
		return map[string]any{"action": "cancel"}
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	scope := strings.ToLower(strings.TrimSpace(dec.GrantScope))
	switch action {
	case "accept", "allow", "approve", "acceptforsession", "accept_for_session":
		content := buildMCPElicitationFormContent(schema, dec.Answers)
		if action == "acceptforsession" || action == "accept_for_session" || scope == "session" {
			s.mu.Lock()
			if s.mcpElicitationGrants == nil {
				s.mcpElicitationGrants = make(map[string]map[string]any)
			}
			s.mcpElicitationGrants[grantKey] = content
			s.mu.Unlock()
		}
		resp := map[string]any{"action": "accept"}
		if len(content) > 0 {
			resp["content"] = content
		}
		return resp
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
	// AskUserQuestion, explicit user `ask` rules, CLI safety checks, and HookChain soft-gates
	// ALWAYS surface through OnApproval (matching T3 Code requiresClaudeApproval).
	if s.onApproval != nil {
		reason := safetyReason
		if reason == "" {
			if t := strings.TrimSpace(payload.Title); t != "" {
				reason = t
			} else if d := strings.TrimSpace(payload.Description); d != "" {
				reason = d
			}
		}
		req := agentsvc.ApprovalRequest{
			RequestID:               payload.ToolUseID,
			TurnID:                  turnID,
			ItemID:                  payload.ToolUseID,
			Kind:                    kind,
			ToolName:                toolName,
			Command:                 commandStr,
			Cwd:                     s.cwd,
			Arguments:               payload.Input,
			IsUserInput:             isAskUser,
			BypassOverride:          activePerm == "bypassPermissions" || hasMatchedAsk,
			DecisionReason:          reason,
			SuppressAlwaysAllowRule: payload.SuppressAlwaysAllowRule,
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
		if isAskUser {
			// Map answers onto exact Claude question text keys (also tolerating legacy "q-N" IDs).
			// Always populate `answers` (even `{}`) on allow (matching T3 Code ClaudeAdapterV2:12881-12893).
			parsedQs := ParseAskUserQuestions(payload.Input)
			legacyMap := make(map[string]string, len(parsedQs))
			for idx, pq := range parsedQs {
				if pq.Question != "" {
					legacyMap["q-"+strconv.Itoa(idx+1)] = pq.Question
				}
			}
			flatAnswers := make(map[string]string, len(dec.Answers))
			for qKey, vals := range dec.Answers {
				targetKey := qKey
				if mapped, ok := legacyMap[qKey]; ok {
					targetKey = mapped
				}
				flatAnswers[targetKey] = strings.Join(vals, ", ")
			}
			updatedInput["answers"] = flatAnswers
		}
		// Strip setMode permission suggestions when not in full-access bypass mode to avoid silent mode escalation.
		stripSetMode := activePerm != "bypassPermissions"
		resp := BuildPermissionResponse(toolName, payload.ToolUseID, updatedInput, payload.effectiveSuggestions(), dec)
		if stripSetMode {
			if _, hasUpd := resp["updatedPermissions"]; hasUpd {
				resp["updatedPermissions"] = toSessionPermissionUpdatesFiltered(toolName, payload.effectiveSuggestions(), true)
			}
		}
		return resp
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
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock *struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"content_block,omitempty"`
			Message *struct {
				Model string `json:"model"`
				Usage *struct {
					InputTokens              int64 `json:"input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					CacheCreation            *struct {
						Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
						Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
					} `json:"cache_creation,omitempty"`
					OutputTokensDetails *struct {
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
	if s.streamBlocks == nil {
		s.streamBlocks = make(map[int]*claudeStreamBlockState)
	}
	s.mu.Unlock()

	switch frame.Event.Type {
	case "message_start":
		s.mu.Lock()
		s.stopRetryBudgetTimerLocked()
		s.streamBlocks = make(map[int]*claudeStreamBlockState)
		s.streamedThinking = false
		s.streamedText = false
		if frame.Event.Message != nil {
			if m := strings.TrimSpace(frame.Event.Message.Model); m != "" && !strings.EqualFold(m, "<synthetic>") {
				if s.turnRootModels == nil {
					s.turnRootModels = make(map[string]bool)
				}
				s.turnRootModels[m] = true
			}
		}
		s.mu.Unlock()
		if frame.Event.Message != nil && !strings.EqualFold(strings.TrimSpace(frame.Event.Message.Model), "<synthetic>") && frame.Event.Message.Usage != nil {
			u := frame.Event.Message.Usage
			var thinkTok, eph1h, eph5m int64
			if u.OutputTokensDetails != nil && u.OutputTokensDetails.ThinkingTokens > 0 {
				thinkTok = u.OutputTokensDetails.ThinkingTokens
			}
			if u.CacheCreation != nil {
				eph1h = u.CacheCreation.Ephemeral1hInputTokens
				eph5m = u.CacheCreation.Ephemeral5mInputTokens
			}
			s.recordClaudeStepUsage(nativeID, turnID, claudeStreamMessageUsage{
				Model:                    frame.Event.Message.Model,
				InputTokens:              u.InputTokens,
				CacheCreationInputTokens: u.CacheCreationInputTokens,
				CacheReadInputTokens:     u.CacheReadInputTokens,
				OutputTokens:             u.OutputTokens,
				ThinkingTokens:           thinkTok,
				Ephemeral1hInputTokens:   eph1h,
				Ephemeral5mInputTokens:   eph5m,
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

	case "content_block_start":
		if frame.Event.ContentBlock != nil {
			cb := frame.Event.ContentBlock
			st := &claudeStreamBlockState{blockType: cb.Type}
			s.mu.Lock()
			s.streamBlocks[frame.Event.Index] = st
			s.mu.Unlock()
			switch cb.Type {
			case "thinking":
				if cb.Thinking != "" {
					s.mu.Lock()
					s.streamedThinking = true
					st.streamed = true
					st.text = cb.Thinking
					s.mu.Unlock()
					s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", cb.Thinking)
				}
			case "text":
				if cb.Text != "" {
					s.mu.Lock()
					s.streamedText = true
					st.streamed = true
					st.text = cb.Text
					s.mu.Unlock()
					s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", cb.Text)
				}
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
				if st := s.streamBlocks[frame.Event.Index]; st != nil {
					st.streamed = true
					st.text += frame.Event.Delta.Thinking
				} else {
					s.streamBlocks[frame.Event.Index] = &claudeStreamBlockState{blockType: "thinking", streamed: true, text: frame.Event.Delta.Thinking}
				}
				s.mu.Unlock()
				s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", frame.Event.Delta.Thinking)
			}
		case "text_delta":
			if frame.Event.Delta.Text != "" {
				s.mu.Lock()
				s.streamedText = true
				if st := s.streamBlocks[frame.Event.Index]; st != nil {
					st.streamed = true
					st.text += frame.Event.Delta.Text
				} else {
					s.streamBlocks[frame.Event.Index] = &claudeStreamBlockState{blockType: "text", streamed: true, text: frame.Event.Delta.Text}
				}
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
	if u.Ephemeral1hInputTokens > 0 {
		s.promptCacheTTLMs = int64(time.Hour / time.Millisecond)
	} else if u.Ephemeral5mInputTokens > 0 {
		s.promptCacheTTLMs = int64(5 * time.Minute / time.Millisecond)
	}
	if isNewStep {
		s.turnStepCount++
	}
	var ctxWin *int64
	if w := s.contextWindows[u.Model]; w > 0 {
		v := w
		ctxWin = &v
	} else {
		ctxWin = s.resolveContextWindowLocked(nil)
	}
	stepSnap := &agentsvc.TokenUsageSnapshot{
		LastTurnTotalTokens:       inTok + outTok,
		LastInputTokens:           inTok,
		LastCachedInputTokens:     cachedTok,
		LastOutputTokens:          outTok,
		LastReasoningOutputTokens: reasonTok,
		ModelContextWindow:        ctxWin,
		PromptCacheTTLMs:          s.promptCacheTTLMs,
	}
	s.lastStepUsage = stepSnap
	cum := s.cumUsage
	cacheTTL := s.promptCacheTTLMs
	s.mu.Unlock()

	emitSnap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:               max(cum.TotalTokens, cum.TotalTokens+inTok+outTok),
		InputTokens:               cum.InputTokens + inTok,
		CachedInputTokens:         cum.CachedInputTokens + cachedTok,
		CacheCreationTokens:       max(u.CacheCreationInputTokens, 0),
		OutputTokens:              cum.OutputTokens + outTok,
		ReasoningOutputTokens:     cum.ReasoningOutputTokens + reasonTok,
		LastTurnTotalTokens:       stepSnap.LastTurnTotalTokens,
		LastInputTokens:           stepSnap.LastInputTokens,
		LastCachedInputTokens:     stepSnap.LastCachedInputTokens,
		LastOutputTokens:          stepSnap.LastOutputTokens,
		LastReasoningOutputTokens: stepSnap.LastReasoningOutputTokens,
		ModelContextWindow:        ctxWin,
		PromptCacheTTLMs:          cacheTTL,
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: emitSnap,
	})
}

// PromptCacheTTLMs returns the latest observed prompt-cache TTL (1h or 5m in ms) from Claude stream usage.
func (s *Session) PromptCacheTTLMs() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.promptCacheTTLMs
}

// resolveContextWindowLocked deterministically resolves the context window for s.model (never using
// randomized Go map iteration order), falling back to catalog fixed/selected context tokens.
func (s *Session) resolveContextWindowLocked(reportedWindows map[string]int64) *int64 {
	lookup := func(key string) int64 {
		if key == "" {
			return 0
		}
		if w := reportedWindows[key]; w > 0 {
			return w
		}
		if w := s.contextWindows[key]; w > 0 {
			return w
		}
		return 0
	}
	if w := lookup(s.model); w > 0 {
		v := w
		return &v
	}
	if w := lookup(s.startedWithModel); w > 0 {
		v := w
		return &v
	}
	// Match by canonical slug across reported/cached windows deterministically (highest matching window).
	wantCanon := agentsvc.ResolveClaudeReportedModelSlug(s.model)
	var matched int64
	for _, m := range []map[string]int64{reportedWindows, s.contextWindows} {
		for k, w := range m {
			if w <= 0 {
				continue
			}
			if wantCanon != "" && agentsvc.ResolveClaudeReportedModelSlug(k) == wantCanon {
				if w > matched {
					matched = w
				}
			}
		}
	}
	if matched > 0 {
		return &matched
	}
	// Fallback to catalog/selection context window.
	if w := agentsvc.ResolveClaudeEffectiveContextTokens(s.model, s.contextWindow); w > 0 {
		return &w
	}
	// Final deterministic fallback: largest reported window (avoids random Haiku subagent 200k overwriting 1M).
	var maxWin int64
	for _, w := range reportedWindows {
		if w > maxWin {
			maxWin = w
		}
	}
	if maxWin > 0 {
		return &maxWin
	}
	return nil
}

// Match T3 Code #41085: any `claude-<family>-<major>[-<minor>]` where major > 5 or (major == 5 && minor >= 1).
var claudeProgressThinkingModelRE = regexp.MustCompile(`(?i)claude-[a-z]+-(\d+)(?:[.-](\d{1,2}))?(?:\D|$)`)

// claudeWritesUpdatesAsThinking matches T3 Code #41085: Claude 5.1+ emits pre-tool progress lines
// as a second `thinking` block immediately preceding `tool_use`.
func claudeWritesUpdatesAsThinking(model string) bool {
	m := claudeProgressThinkingModelRE.FindStringSubmatch(strings.TrimSpace(model))
	if len(m) < 2 {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor := 0
	if len(m) >= 3 && m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major > 5 || (major == 5 && minor >= 1)
}

func (s *Session) handleAssistantFrame(line []byte) {
	var frame struct {
		UUID               string `json:"uuid,omitempty"`
		ParentToolUseID    string `json:"parent_tool_use_id,omitempty"`
		LocalCommandSource string `json:"local_command_source,omitempty"`
		LocalCommand       string `json:"local_command,omitempty"`
		Error              string `json:"error,omitempty"`
		Message            struct {
			ID    string `json:"id,omitempty"`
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
		ToolResultMeta json.RawMessage `json:"tool_result_meta,omitempty"`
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
	} else if strings.EqualFold(strings.TrimSpace(frame.Error), "rate_limit") {
		s.mu.Lock()
		if s.rejectedRateLimits == nil {
			s.rejectedRateLimits = make(map[string]int64)
		}
		if _, ok := s.rejectedRateLimits["rate_limit"]; !ok {
			s.rejectedRateLimits["rate_limit"] = 0
		}
		s.mu.Unlock()
	}

	// Route subagent assistant frames to the parent tool card's output delta instead of leaking
	// onto the root conversation timeline (matching T3 Code ClaudeAdapterV2:12237-12287).
	if parentID := strings.TrimSpace(frame.ParentToolUseID); parentID != "" {
		s.mu.Lock()
		turnID := s.activeTurnID
		nativeID := s.nativeThreadID
		s.turnHasSubagents = true
		s.mu.Unlock()
		var subLines []string
		for _, blk := range frame.Message.Content {
			switch blk.Type {
			case "tool_use":
				if strings.TrimSpace(blk.Name) != "" {
					subLines = append(subLines, fmt.Sprintf("  ▸ %s", strings.TrimSpace(blk.Name)))
				}
			case "text":
				if t := strings.TrimSpace(blk.Text); t != "" {
					subLines = append(subLines, "  "+truncateUTF8Runes(t, 200))
				}
			}
		}
		if len(subLines) > 0 {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "command_output_delta",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    parentID,
				Delta:     strings.Join(subLines, "\n") + "\n",
			})
		}
		return
	}

	// Suppress synthetic `/compact` local command echo frames (matching T3 Code ClaudeAdapterV2).
	if strings.EqualFold(strings.TrimSpace(frame.LocalCommand), "compact") ||
		strings.EqualFold(strings.TrimSpace(frame.LocalCommandSource), "compact") {
		return
	}
	isSynthetic := strings.EqualFold(strings.TrimSpace(frame.Message.Model), "<synthetic>")

	s.mu.Lock()
	if frame.UUID != "" {
		if s.seenAssistantUUIDs == nil {
			s.seenAssistantUUIDs = make(map[string]struct{})
		}
		if _, dup := s.seenAssistantUUIDs[frame.UUID]; dup {
			s.mu.Unlock()
			return
		}
		s.seenAssistantUUIDs[frame.UUID] = struct{}{}
	}
	if !isSynthetic {
		s.stopRetryBudgetTimerLocked()
		if m := strings.TrimSpace(frame.Message.Model); m != "" {
			if s.turnRootModels == nil {
				s.turnRootModels = make(map[string]bool)
			}
			s.turnRootModels[m] = true
		}
	}
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	msgID := strings.TrimSpace(frame.Message.ID)
	// Preserve streamBlocks across multi-frame assistant messages sharing the same message.id;
	// only reset per-message thinking tracking when message.id changes.
	if msgID != "" && msgID != s.lastThinkingMsgID {
		s.lastThinkingMsgID = msgID
		s.lastThinkingCount = 0
		s.lastThinkingText = ""
		s.lastThinkingPromoted = false
	}
	hadStreamedThinking := s.streamedThinking
	hadStreamedText := s.streamedText
	streamedBlocks := s.streamBlocks
	hadCurMsg := s.curMsgUsage != nil
	effModel := frame.Message.Model
	if effModel == "" {
		effModel = s.model
	}
	s.mu.Unlock()

	if !isSynthetic && frame.Message.Usage != nil {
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

	writesUpdatesAsThinking := claudeWritesUpdatesAsThinking(effModel)
	emitPromotedThinking := func(txt string) {
		clean := strings.TrimSpace(txt)
		if clean == "" {
			return
		}
		s.flushOpenStreamItem(nativeID, turnID)
		s.mu.Lock()
		s.itemSeq++
		itemID := fmt.Sprintf("%s-progress-%d", turnID, s.itemSeq)
		s.mu.Unlock()
		nowMs := time.Now().UnixMilli()
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    itemID,
			Status:    "completed",
			Item: &agentsvc.TurnItem{
				ID:            itemID,
				Kind:          "assistant",
				Phase:         "commentary",
				Text:          clean,
				Status:        "completed",
				StartedAtMs:   nowMs,
				CompletedAtMs: nowMs,
			},
		})
	}

	for blkIdx, blk := range frame.Message.Content {
		blockWasStreamed := false
		if sb := streamedBlocks[blkIdx]; sb != nil && sb.streamed {
			blockWasStreamed = true
		}
		switch blk.Type {
		case "thinking":
			s.mu.Lock()
			s.lastThinkingCount++
			s.lastThinkingText = blk.Thinking
			s.lastThinkingPromoted = false
			count := s.lastThinkingCount
			s.mu.Unlock()
			nextIsToolUse := blkIdx+1 < len(frame.Message.Content) && frame.Message.Content[blkIdx+1].Type == "tool_use"
			// Match T3 Code #41085: on Claude 5.1+, promote a 2nd+ thinking block immediately preceding
			// a tool_use as visible commentary progress even when it already streamed as thinking.
			if writesUpdatesAsThinking && count >= 2 && nextIsToolUse && strings.TrimSpace(blk.Thinking) != "" {
				s.mu.Lock()
				s.lastThinkingPromoted = true
				s.mu.Unlock()
				emitPromotedThinking(blk.Thinking)
				continue
			}
			if !blockWasStreamed && !hadStreamedThinking && blk.Thinking != "" {
				s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", blk.Thinking)
			}
			s.mu.Lock()
			s.streamedThinking = false
			s.mu.Unlock()

		case "text":
			if strings.TrimSpace(blk.Text) != "" {
				s.mu.Lock()
				s.emittedAssistantText = true
				s.mu.Unlock()
			}
			if !blockWasStreamed && !hadStreamedText && blk.Text != "" {
				s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", blk.Text)
			}
			s.mu.Lock()
			s.streamedText = false
			s.mu.Unlock()

		case "tool_use":
			// Cross-frame Claude 5.1+ promotion: Claude SDK often sends one content block per assistant
			// frame, so check if the immediately preceding thinking block of this message was 2nd+!
			if writesUpdatesAsThinking {
				s.mu.Lock()
				promoteText := ""
				if s.lastThinkingCount >= 2 && !s.lastThinkingPromoted && strings.TrimSpace(s.lastThinkingText) != "" {
					promoteText = s.lastThinkingText
					s.lastThinkingPromoted = true
				}
				s.mu.Unlock()
				if promoteText != "" {
					emitPromotedThinking(promoteText)
				}
			}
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

			nowMs := time.Now().UnixMilli()
			if strings.TrimSpace(blk.ID) != "" {
				s.mu.Lock()
				if s.inFlightTools == nil {
					s.inFlightTools = make(map[string]inFlightClaudeTool)
				}
				s.inFlightTools[blk.ID] = inFlightClaudeTool{
					ItemKind:    itemKind,
					StepKind:    stepKind,
					ToolName:    blk.Name,
					Command:     cmdStr,
					Cwd:         toolCwd,
					Changes:     changes,
					StartedAtMs: nowMs,
					RawInput:    append(json.RawMessage(nil), blk.Input...),
				}
				s.mu.Unlock()
			}

			// Suppress separate mcp_tool card for TaskCreate/TaskUpdate/TaskList; they update the cumulative
			// task checklist card upon successful tool_result (matching T3 Code ClaudeAdapterV2:5778-5889).
			lowerTool := strings.ToLower(strings.TrimSpace(blk.Name))
			if lowerTool == "taskcreate" || lowerTool == "taskupdate" || lowerTool == "tasklist" {
				continue
			}

			item := &agentsvc.TurnItem{
				ID:          blk.ID,
				Kind:        itemKind,
				ToolName:    blk.Name,
				Command:     cmdStr,
				Query:       queryStr,
				Cwd:         toolCwd,
				Changes:     changes,
				Status:      "running",
				StartedAtMs: nowMs,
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
				s.emitToolResult(nativeID, turnID, id, blk.Content, isErr, frame.ToolUseResult, frame.ToolResultMeta)
			}
		}
	}
	// Clear per-message streamed block indices after consuming the full assistant frame so a
	// subsequent non-streamed step in the same turn is never masked by an earlier step's indices.
	s.mu.Lock()
	s.streamBlocks = nil
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()
}

func extractClaudeTaskToolMarkdown(toolName string, rawInput json.RawMessage) string {
	var in struct {
		Subject string `json:"subject"`
		TaskID  string `json:"taskId"`
		Status  string `json:"status"`
	}
	if json.Unmarshal(rawInput, &in) != nil {
		return ""
	}
	label := strings.TrimSpace(in.Subject)
	if label == "" && strings.TrimSpace(in.TaskID) != "" {
		label = "Task #" + strings.TrimSpace(in.TaskID)
	}
	if label == "" {
		return ""
	}
	mark := "[ ]"
	switch strings.ToLower(strings.TrimSpace(in.Status)) {
	case "completed", "done":
		mark = "[x]"
	case "in_progress":
		mark = "[-]"
	}
	return "- " + mark + " " + label
}

func (s *Session) handleUserFrame(line []byte) {
	var frame struct {
		ParentToolUseID string `json:"parent_tool_use_id,omitempty"`
		Message         struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		ToolUseResult  json.RawMessage `json:"tool_use_result,omitempty"`
		ToolResultMeta json.RawMessage `json:"tool_result_meta,omitempty"`
	}
	if json.Unmarshal(line, &frame) != nil || len(frame.Message.Content) == 0 {
		return
	}
	if strings.TrimSpace(frame.ParentToolUseID) != "" {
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
		s.emitToolResult(nativeID, turnID, strings.TrimSpace(blk.ToolUseID), blk.Content, isErr, frame.ToolUseResult, frame.ToolResultMeta)
	}
}

func (s *Session) emitToolResult(nativeID, turnID, toolUseID string, rawContent json.RawMessage, isError bool, rawToolUseResult, rawToolResultMeta json.RawMessage) {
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

	// Cumulative TaskCreate / TaskUpdate / TaskList handling (matching T3 Code ClaudeAdapterV2:5778-5889):
	// update cumulative task list ONLY on successful tool_result and emit one unified checklist plan item.
	lowerTool := strings.ToLower(strings.TrimSpace(meta.ToolName))
	if lowerTool == "taskcreate" || lowerTool == "taskupdate" || lowerTool == "tasklist" {
		if !isError {
			if md := s.applyClaudeTaskListResult(lowerTool, meta.RawInput, rawContent, rawToolUseResult); md != "" {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "item_completed",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    "claude-task-list",
					Status:    "completed",
					Item: &agentsvc.TurnItem{
						ID:     "claude-task-list",
						Kind:   "plan",
						Text:   md,
						Status: "completed",
					},
				})
			}
		}
		return
	}

	// Attach unified diff hunks from `tool_use_result.structuredPatch` and compute line stats when absent.
	if patchDiff := ExtractStructuredPatchDiff(rawToolUseResult); patchDiff != "" && len(meta.Changes) > 0 {
		adds, dels := countUnifiedDiffLines(patchDiff)
		for i := range meta.Changes {
			if meta.Changes[i].Diff == "" {
				meta.Changes[i].Diff = patchDiff
				if meta.Changes[i].Additions == 0 && adds > 0 {
					meta.Changes[i].Additions = adds
				}
				if meta.Changes[i].Deletions == 0 && dels > 0 {
					meta.Changes[i].Deletions = dels
				}
			}
		}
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

	// CRITICAL: evaluate non_execution_kind BEFORE synthesizing exitCode=1 so user-interrupted
	// commands render as `interrupted` rather than red `failed` + `Exit 1`!
	nonExecKind := strings.ToLower(ParseToolResultNonExecutionKind(rawToolResultMeta))
	isInterrupted := nonExecKind == "user-rejected" || nonExecKind == "interrupted"

	exitCode := explicitExit
	if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil && !isInterrupted {
		code := int32(0)
		if isError {
			code = 1
		}
		exitCode = &code
	}

	failed := !isInterrupted && (isError || (exitCode != nil && *exitCode != 0))
	status := "completed"
	if isInterrupted {
		status = "interrupted"
		exitCode = nil
	} else if failed {
		status = "failed"
	}

	stderrTail := stderrText
	if stderrTail == "" && failed {
		stderrTail = output
	}
	stderrTail = agentsvc.CapUTF8BytesTail(stderrTail, agentsvc.MaxHandoffCommandTailBytes)

	nowMs := time.Now().UnixMilli()
	var durMs int64
	if meta.StartedAtMs > 0 && nowMs > meta.StartedAtMs {
		durMs = nowMs - meta.StartedAtMs
	}
	item := &agentsvc.TurnItem{
		ID:            toolUseID,
		Kind:          meta.ItemKind,
		ToolName:      meta.ToolName,
		Command:       meta.Command,
		Cwd:           meta.Cwd,
		Changes:       meta.Changes,
		Output:        output,
		ExitCode:      exitCode,
		Status:        status,
		StartedAtMs:   meta.StartedAtMs,
		CompletedAtMs: nowMs,
		DurationMs:    durMs,
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:       "item_completed",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     toolUseID,
		Status:     status,
		DurationMs: durMs,
		Item:       item,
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
	s.finalizeResultFrame(line, false)
}

func countUnifiedDiffLines(diff string) (additions, deletions int) {
	for _, ln := range strings.Split(diff, "\n") {
		if strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---") || strings.HasPrefix(ln, "@@") {
			continue
		}
		if strings.HasPrefix(ln, "+") {
			additions++
		} else if strings.HasPrefix(ln, "-") {
			deletions++
		}
	}
	return additions, deletions
}

func (s *Session) applyClaudeTaskListResult(toolLower string, rawInput, rawContent, rawToolUseResult json.RawMessage) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taskList == nil {
		s.taskList = make(map[string]*claudeTaskItem)
	}
	upsert := func(id, subject, status string) {
		id = strings.TrimSpace(id)
		subject = strings.TrimSpace(subject)
		status = strings.ToLower(strings.TrimSpace(status))
		if id == "" {
			id = fmt.Sprintf("%d", len(s.taskListOrder)+1)
		}
		if status == "deleted" {
			delete(s.taskList, id)
			return
		}
		item, exists := s.taskList[id]
		if !exists {
			item = &claudeTaskItem{ID: id}
			s.taskList[id] = item
			s.taskListOrder = append(s.taskListOrder, id)
		}
		if subject != "" {
			item.Subject = subject
		}
		if status != "" {
			item.Status = status
		} else if item.Status == "" {
			item.Status = "pending"
		}
	}

	switch toolLower {
	case "taskcreate":
		var in struct {
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		_ = json.Unmarshal(rawInput, &in)
		var res struct {
			Task *struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"task"`
		}
		_ = json.Unmarshal(rawToolUseResult, &res)
		id := ""
		subj := in.Subject
		st := in.Status
		if res.Task != nil {
			id = res.Task.ID
			if res.Task.Subject != "" {
				subj = res.Task.Subject
			}
			if res.Task.Status != "" {
				st = res.Task.Status
			}
		}
		if strings.TrimSpace(subj) != "" {
			upsert(id, subj, st)
		}
	case "taskupdate":
		var in struct {
			TaskID  string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(rawInput, &in) == nil && strings.TrimSpace(in.TaskID) != "" {
			upsert(in.TaskID, in.Subject, in.Status)
		}
	case "tasklist":
		var res struct {
			Tasks []struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"tasks"`
		}
		if json.Unmarshal(rawToolUseResult, &res) == nil && len(res.Tasks) > 0 {
			for _, t := range res.Tasks {
				upsert(t.ID, t.Subject, t.Status)
			}
		}
	}
	_ = rawContent

	var b strings.Builder
	for _, id := range s.taskListOrder {
		item := s.taskList[id]
		if item == nil {
			continue
		}
		lbl := strings.TrimSpace(item.Subject)
		if lbl == "" {
			lbl = "Task #" + item.ID
		}
		mark := "[ ]"
		switch item.Status {
		case "completed", "done":
			mark = "[x]"
		case "in_progress":
			mark = "[-]"
		}
		b.WriteString("- ")
		b.WriteString(mark)
		b.WriteByte(' ')
		b.WriteString(lbl)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func (s *Session) finalizeResultFrame(line []byte, releasingHeld bool) {
	var res struct {
		Subtype          string          `json:"subtype"` // "success" | "error_*"
		IsError          bool            `json:"is_error"`
		Result           string          `json:"result"`
		Errors           []string        `json:"errors"`
		TerminalReason   string          `json:"terminal_reason,omitempty"`
		APIErrorStatus   int             `json:"api_error_status,omitempty"`
		LocalCommand     string          `json:"local_command,omitempty"`
		NumTurns         *int            `json:"num_turns,omitempty"`
		SessionID        string          `json:"session_id"`
		UserMessageUUID  string          `json:"user_message_uuid,omitempty"`
		UserMessageUUIDs []string        `json:"user_message_uuids,omitempty"`
		ModelUsage       json.RawMessage `json:"modelUsage,omitempty"`
		Usage            *struct {
			InputTokens              *int64 `json:"input_tokens"`
			CacheCreationInputTokens int64  `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64  `json:"cache_read_input_tokens"`
			OutputTokens             *int64 `json:"output_tokens"`
			OutputTokensDetails      *struct {
				ThinkingTokens int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details,omitempty"`
		} `json:"usage"`
	}
	if json.Unmarshal(line, &res) != nil {
		return
	}

	curLedger, reportedWindows := ParseModelLedger(res.ModelUsage)
	tr := strings.ToLower(strings.TrimSpace(res.TerminalReason))

	// Ignore foreign `num_turns == 0` task-notification results when they don't match activePromptUUID.
	if res.NumTurns != nil && *res.NumTurns == 0 {
		s.mu.Lock()
		activePrompt := s.activePromptUUID
		hasActive := s.activeTurnID != ""
		s.mu.Unlock()
		if hasActive && activePrompt != "" && res.UserMessageUUID != "" && res.UserMessageUUID != activePrompt {
			return
		}
	}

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
	if ledgerDelta != nil {
		s.modelLedger = curLedger
	} else if curLedger != nil {
		// Backwards reset / corrupted ledger: re-anchor to curLedger without adding delta (never set nil!).
		s.modelLedger = curLedger
	}

	// Match T3 Code ClaudeAdapterV2: an `aborted_streaming` / `aborted_tools` result emitted when
	// Claude interrupts itself to read an active steer must NOT terminate the turn; accumulate the
	// steered segment's usage/ledger and keep streaming the steered reply!
	if !s.userInterrupted && s.wasSteered && (tr == "aborted_streaming" || tr == "aborted_tools") {
		if res.Usage != nil {
			var inRaw, outRaw int64
			if res.Usage.InputTokens != nil {
				inRaw = *res.Usage.InputTokens
			}
			if res.Usage.OutputTokens != nil {
				outRaw = *res.Usage.OutputTokens
			}
			inSeg := inRaw + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens
			s.steeredSegmentUsage.InputTokens += inSeg
			s.steeredSegmentUsage.CachedTokens += res.Usage.CacheReadInputTokens
			s.steeredSegmentUsage.OutputTokens += outRaw
			if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
				s.steeredSegmentUsage.ReasoningTokens += res.Usage.OutputTokensDetails.ThinkingTokens
			}
		}
		if ledgerDelta != nil && s.steeredLedgerValid {
			s.steeredLedgerUsage.InputTokens += ledgerDelta.InputTokens
			s.steeredLedgerUsage.OutputTokens += ledgerDelta.OutputTokens
		} else {
			s.steeredLedgerValid = false
		}
		if txt := strings.TrimSpace(res.Result); txt != "" {
			if s.steeredFallbackText != "" {
				s.steeredFallbackText += "\n\n" + txt
			} else {
				s.steeredFallbackText = txt
			}
		}
		turnID := s.activeTurnID
		nativeID := s.nativeThreadID
		s.streamedThinking = false
		s.streamedText = false
		s.streamBlocks = make(map[int]*claudeStreamBlockState)
		s.mu.Unlock()
		s.flushOpenStreamItemWithStatus(nativeID, turnID, "interrupted")
		return
	}

	// Match T3 Code #40265: when a completed result arrives while a steer is still pending and the
	// CLI supports prompt UUID echoing, hold the result until command_lifecycle resolves it.
	hasEchoedUUID := strings.TrimSpace(res.UserMessageUUID) != "" || len(res.UserMessageUUIDs) > 0
	isCleanSuccess := !res.IsError && (res.Subtype == "" || res.Subtype == "success") && (tr == "" || tr == "completed")
	if !releasingHeld && isCleanSuccess && len(s.pendingSteers) > 0 && hasEchoedUUID && len(s.heldResult) == 0 {
		s.heldResult = append([]byte(nil), line...)
		s.mu.Unlock()
		return
	}

	ctxWindow := s.resolveContextWindowLocked(reportedWindows)

	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	doneCh := s.activeTurnDone
	proc := s.proc
	priorSegUsage := s.steeredSegmentUsage
	priorLedgerUsage := s.steeredLedgerUsage
	priorLedgerValid := s.steeredLedgerValid
	priorFallbackText := s.steeredFallbackText
	emittedText := s.emittedAssistantText
	openCompactID := s.compactionItemID
	checkMCP := s.checkMCPSignIns
	echoMode := s.promptEchoMode
	cacheTTL := s.promptCacheTTLMs
	hasSubagents := s.turnHasSubagents
	var rootModels []string
	for m := range s.turnRootModels {
		rootModels = append(rootModels, m)
	}
	slices.Sort(rootModels)
	rejectedBuckets := make(map[string]int64, len(s.rejectedRateLimits))
	for k, v := range s.rejectedRateLimits {
		rejectedBuckets[k] = v
	}
	if turnID != "" {
		s.lastTurnID = turnID
	}
	s.activeTurnID = ""
	s.activeTurnDone = nil
	s.activePromptUUID = ""
	s.promptStartedSeen = false
	s.steersClosed = true
	s.userInterrupted = false
	s.wasSteered = false
	s.heldResult = nil
	s.steeredSegmentUsage = claudeTurnUsageAccum{}
	s.steeredLedgerUsage = LedgerDeltaUsage{}
	s.steeredLedgerValid = true
	s.steeredFallbackText = ""
	s.emittedAssistantText = false
	s.compactionItemID = ""
	s.rejectedRateLimits = nil
	s.inFlightTools = nil
	// Reconcile ONLY foreground subagents/tasks at turn end; preserve genuinely backgrounded tasks!
	for tid := range s.inFlightSubagents {
		if _, isBg := s.activeBgTasks[tid]; !isBg {
			delete(s.inFlightSubagents, tid)
		}
	}
	s.foregroundTasks = nil
	s.workflowStates = nil
	s.streamBlocks = nil
	s.turnHasSubagents = false
	s.turnRootModels = nil
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	s.streamedThinking = false
	s.streamedText = false
	s.mu.Unlock()

	if proc != nil && proc.pipes.PID > 0 {
		sharedDescendantTracker.MarkSettled(proc.pipes.PID)
	}
	drainDetachedTaskTails(tails)

	// Finalize any still-open compaction item if turn ended without compact_boundary.
	if openCompactID != "" {
		st := "completed"
		if res.IsError {
			st = "failed"
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "item_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    openCompactID,
			Status:    st,
			Item: &agentsvc.TurnItem{
				ID:     openCompactID,
				Kind:   "compaction",
				Status: st,
			},
		})
	}

	// Determine turn status early so cut-off streamed items get `status: "interrupted"` on non-completed turns.
	status := "completed"
	errMsg := ""
	resetAt := ""
	usageLimited := len(rejectedBuckets) > 0
	var maxBucketReset int64
	for _, ts := range rejectedBuckets {
		if ts > maxBucketReset {
			maxBucketReset = ts
		}
	}
	_, trIsError := formatClaudeErrorTerminalReason(tr, strings.TrimSpace(res.Result))
	needsErr := tr == "aborted_tools" || tr == "aborted_streaming" || trIsError ||
		res.IsError || res.APIErrorStatus == 429 || res.APIErrorStatus == 529 || res.APIErrorStatus == 403 ||
		(res.Subtype != "" && res.Subtype != "success") ||
		(usageLimited && strings.EqualFold(strings.TrimSpace(res.LocalCommand), "compact"))
	if needsErr {
		status, errMsg, resetAt = FormatTurnErrorDetailed(res.Subtype, res.Result, res.Errors, res.TerminalReason, res.APIErrorStatus, time.Now())
		if usageLimited && errMsg == "" {
			status = "failed"
			errMsg = "Claude API rate limit reached. Try again later."
		}
	}
	// Propagate latest rate_limit_event resetAt when stronger than gateway cooldown.
	if maxBucketReset > 0 {
		bucketRFC := time.Unix(maxBucketReset, 0).UTC().Format(time.RFC3339)
		if resetAt == "" {
			resetAt = bucketRFC
		} else if existingT, err := time.Parse(time.RFC3339, resetAt); err == nil && time.Unix(maxBucketReset, 0).After(existingT) {
			resetAt = bucketRFC
		}
	}
	// Detect missing conversation in result.errors too (matching T3 Code ClaudeAdapterV2:1945-1969).
	if status == "failed" {
		for _, e := range res.Errors {
			if DetectClaudeConversationMissing(e) {
				errMsg = e
				break
			}
		}
	}

	if status == "completed" {
		s.flushOpenStreamItem(nativeID, turnID)
	} else {
		s.flushOpenStreamItemWithStatus(nativeID, turnID, "interrupted")
	}

	// Emit `result.result` fallback assistant text when no assistant text blocks were emitted on a clean turn.
	if status == "completed" && !emittedText {
		fb := strings.TrimSpace(res.Result)
		if priorFallbackText != "" {
			if fb != "" {
				fb = priorFallbackText + "\n\n" + fb
			} else {
				fb = priorFallbackText
			}
		}
		if fb != "" && !strings.EqualFold(strings.TrimSpace(res.LocalCommand), "compact") {
			s.mu.Lock()
			s.itemSeq++
			itemID := fmt.Sprintf("%s-assistant-%d", turnID, s.itemSeq)
			s.mu.Unlock()
			nowMs := time.Now().UnixMilli()
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "item_completed",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				ItemID:    itemID,
				Status:    "completed",
				Item: &agentsvc.TurnItem{
					ID:            itemID,
					Kind:          "assistant",
					Text:          fb,
					Status:        "completed",
					StartedAtMs:   nowMs,
					CompletedAtMs: nowMs,
				},
			})
		}
	}

	// Handle `/rename` local command result -> sync title back to Kong.
	if strings.EqualFold(strings.TrimSpace(res.LocalCommand), "rename") && s.driver.onSessionTitleChanged != nil {
		if title := extractClaudeRenameResultTitle(res.Result); title != "" {
			s.driver.onSessionTitleChanged(s.sessionID, title)
		}
	}

	if res.Usage != nil || ledgerDelta != nil || priorSegUsage.InputTokens > 0 || priorSegUsage.OutputTokens > 0 {
		var inTok, cachedTok, cacheCreateTok, outTok, reasoningTok int64
		usageStatus := "complete"
		if res.Usage != nil {
			if res.Usage.InputTokens == nil || res.Usage.OutputTokens == nil {
				usageStatus = "partial"
			}
			var inRaw, outRaw int64
			if res.Usage.InputTokens != nil {
				inRaw = *res.Usage.InputTokens
			}
			if res.Usage.OutputTokens != nil {
				outRaw = *res.Usage.OutputTokens
			}
			cacheCreateTok = res.Usage.CacheCreationInputTokens
			inTok = inRaw + cacheCreateTok + res.Usage.CacheReadInputTokens
			cachedTok = res.Usage.CacheReadInputTokens
			outTok = outRaw
			if res.Usage.OutputTokensDetails != nil && res.Usage.OutputTokensDetails.ThinkingTokens > 0 {
				reasoningTok = res.Usage.OutputTokensDetails.ThinkingTokens
			}
		} else {
			usageStatus = "partial"
		}
		inTok += priorSegUsage.InputTokens
		cachedTok += priorSegUsage.CachedTokens
		outTok += priorSegUsage.OutputTokens
		reasoningTok += priorSegUsage.ReasoningTokens
		// Clamp thinking tokens ONCE against summed output tokens (T3 Code ClaudeTurnTokenUsage:39-48).
		reasoningTok = min(outTok, reasoningTok)

		// Include subagent + compaction work captured by process-wide modelUsage ledger delta,
		// propagating nil if any steered segment had an invalid/backwards ledger delta.
		totalIn := inTok
		totalOut := outTok
		var otherUsage *agentsvc.TokenUsagePair
		if priorLedgerValid && ledgerDelta != nil {
			combLedgerIn := priorLedgerUsage.InputTokens + ledgerDelta.InputTokens
			combLedgerOut := priorLedgerUsage.OutputTokens + ledgerDelta.OutputTokens
			if combLedgerIn > inTok || combLedgerOut > outTok {
				otherUsage = &agentsvc.TokenUsagePair{
					InputTokens:  max(0, combLedgerIn-inTok),
					OutputTokens: max(0, combLedgerOut-outTok),
				}
			}
			if combLedgerIn > totalIn {
				totalIn = combLedgerIn
			}
			if combLedgerOut > totalOut {
				totalOut = combLedgerOut
			}
		}
		turnTotal := totalIn + totalOut

		s.mu.Lock()
		s.cumUsage.InputTokens += totalIn
		s.cumUsage.CachedInputTokens += cachedTok
		s.cumUsage.CacheCreationTokens += cacheCreateTok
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
			CacheCreationTokens:       cum.CacheCreationTokens,
			OutputTokens:              cum.OutputTokens,
			ReasoningOutputTokens:     cum.ReasoningOutputTokens,
			LastTurnTotalTokens:       lastTotal,
			LastInputTokens:           lastIn,
			LastCachedInputTokens:     lastCached,
			LastOutputTokens:          lastOut,
			LastReasoningOutputTokens: lastReason,
			ModelContextWindow:        ctxWindow,
			UsageStatus:               usageStatus,
			OtherUsage:                otherUsage,
			PromptCacheTTLMs:          cacheTTL,
			LocalCommand:              strings.TrimSpace(res.LocalCommand) != "",
			HasSubagents:              hasSubagents,
			RootModels:                rootModels,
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
	budget := s.attachmentBudget
	s.mu.Unlock()

	// Match T3 Code ClaudeAdapterV2:9940-9966: on older CLIs that do NOT echo user_message_uuids
	// (`echoMode == ""`), a cleanly completed turn already consumed the steer — do NOT re-queue it!
	shouldRequeueUnread := len(unreadSteers) > 0 && (echoMode != "" || status == "interrupted" || status == "cancelled")
	if shouldRequeueUnread && budget != nil {
		for _, st := range unreadSteers {
			budget.Refund(st.uuid)
		}
	} else if !shouldRequeueUnread && budget != nil {
		for _, st := range unreadSteers {
			budget.Commit(st.uuid)
		}
	}

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_completed",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    status,
		Error:     errMsg,
		ResetAt:   resetAt,
	})
	if shouldRequeueUnread {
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
	if checkMCP && proc != nil && proc.Alive() {
		go s.checkExternalMCPAuthAsync(proc)
	}
	if doneCh != nil {
		close(doneCh)
	}
	s.armIdleTimer()
}

func extractClaudeRenameResultTitle(result string) string {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return ""
	}
	for _, prefix := range []string{"Session renamed to:", "Renamed session to:", "Session renamed to "} {
		if idx := strings.Index(trimmed, prefix); idx >= 0 {
			cand := strings.TrimSpace(trimmed[idx+len(prefix):])
			cand = strings.Trim(cand, `"'`+"`")
			if cand != "" {
				return cand
			}
		}
	}
	return ""
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, delta string) {
	s.mu.Lock()
	var preClose *agentsvc.SessionEvent
	var started *agentsvc.TurnItem
	if s.curStreamKind != itemKind {
		if ev, ok := s.closeOpenStreamLocked(nativeID, turnID, "completed"); ok {
			preClose = &ev
		}
		s.itemSeq++
		itemID := fmt.Sprintf("%s-%s-%d", turnID, itemKind, s.itemSeq)
		nowMs := time.Now().UnixMilli()
		s.curStreamKind = itemKind
		s.curStreamID = itemID
		s.curStreamText = delta
		s.curStreamStartMs = nowMs
		started = &agentsvc.TurnItem{
			ID:          itemID,
			Kind:        itemKind,
			Status:      "running",
			StartedAtMs: nowMs,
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
	s.flushOpenStreamItemWithStatus(nativeID, turnID, "completed")
}

func (s *Session) flushOpenStreamItemWithStatus(nativeID, turnID, finalStatus string) {
	s.mu.Lock()
	ev, ok := s.closeOpenStreamLocked(nativeID, turnID, finalStatus)
	s.mu.Unlock()
	if ok {
		s.emitEvent(ev)
	}
}

func (s *Session) closeOpenStreamLocked(nativeID, turnID, finalStatus string) (agentsvc.SessionEvent, bool) {
	if s.curStreamKind == "" || s.curStreamID == "" {
		return agentsvc.SessionEvent{}, false
	}
	if finalStatus == "" {
		finalStatus = "completed"
	}
	nowMs := time.Now().UnixMilli()
	var durMs int64
	if s.curStreamStartMs > 0 && nowMs > s.curStreamStartMs {
		durMs = nowMs - s.curStreamStartMs
	}
	item := &agentsvc.TurnItem{
		ID:            s.curStreamID,
		Kind:          s.curStreamKind,
		Status:        finalStatus,
		StartedAtMs:   s.curStreamStartMs,
		CompletedAtMs: nowMs,
		DurationMs:    durMs,
	}
	if s.curStreamKind == "thought" {
		item.ThoughtText = s.curStreamText
	} else {
		item.Text = s.curStreamText
		if strings.TrimSpace(s.curStreamText) != "" {
			s.emittedAssistantText = true
		}
	}
	ev := agentsvc.SessionEvent{
		Type:       "item_completed",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     s.curStreamID,
		Status:     finalStatus,
		DurationMs: durMs,
		Item:       item,
	}
	s.curStreamKind = ""
	s.curStreamID = ""
	s.curStreamText = ""
	s.curStreamStartMs = 0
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
	text, _ := buildClaudePromptTextWithOffset(req)
	return text
}

func buildClaudePromptTextWithOffset(req agentsvc.ProviderTurnRequest) (string, int) {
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
	mentionsFrom := buf.Len()
	buf.WriteString(req.Prompt)
	return buf.String(), mentionsFrom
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
		if acked[st.uuid] {
			if s.attachmentBudget != nil {
				s.attachmentBudget.Commit(st.uuid)
			}
		} else {
			kept = append(kept, st)
		}
	}
	s.pendingSteers = kept
}

func (s *Session) handleRateLimitEvent(line []byte) {
	if s.driver.onRateLimitEventInst != nil {
		s.driver.onRateLimitEventInst(s.providerInstanceID, append(json.RawMessage(nil), line...))
	} else if s.driver.onRateLimitEvent != nil {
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
	limitType := strings.TrimSpace(info.RateLimitType)
	if limitType == "" {
		limitType = "unknown"
	}
	overageAllowed := info.OverageStatus == "allowed" || info.OverageStatus == "allowed_warning" ||
		info.IsUsingOverage || info.OverageInUse
	if info.Status != "rejected" || overageAllowed {
		// Clear rejected bucket when allowed/warning/overage resumes (matching T3 Code:11066-11079).
		s.mu.Lock()
		delete(s.rejectedRateLimits, limitType)
		s.mu.Unlock()
		return
	}
	var resetsAtUnix int64
	if info.ResetsAt != nil && *info.ResetsAt > 0 {
		resetsAtUnix = int64(*info.ResetsAt)
	}
	key := fmt.Sprintf("%s:%d", limitType, resetsAtUnix)

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	if s.rejectedRateLimits == nil {
		s.rejectedRateLimits = make(map[string]int64)
	}
	s.rejectedRateLimits[limitType] = resetsAtUnix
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
	if s.driver.resolveScopedLimInst != nil {
		scopedName = s.driver.resolveScopedLimInst(s.providerInstanceID)
	} else if s.driver.resolveScopedLim != nil {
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

func isClaudeExternalAuthCandidate(name, scope string) bool {
	n := strings.TrimSpace(name)
	if n == "" || strings.EqualFold(n, "kong") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(scope), "claudeai") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(n), "claude.ai ") {
		return false
	}
	return true
}

// checkExternalMCPAuthAsync inspects external MCP servers (matching T3 Code announceMcpSignIns),
// skipping claude.ai connectors, keeping checkMCPSignIns armed while any server stays `pending`,
// and emitting a one-time `mcp_auth_required` event per server reporting `needs-auth`.
func (s *Session) checkExternalMCPAuthAsync(proc *liveClaudeProcess) {
	if proc == nil || !proc.Alive() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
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
	anyPending := false
	var toNotify []string
	for _, srv := range servers {
		if !isClaudeExternalAuthCandidate(srv.Name, srv.Scope) {
			continue
		}
		name := strings.TrimSpace(srv.Name)
		st := strings.ToLower(strings.TrimSpace(srv.Status))
		if st == "pending" {
			anyPending = true
		}
		if st == "needs-auth" && !s.announcedMCPAuth[name] {
			s.announcedMCPAuth[name] = true
			toNotify = append(toNotify, name)
		}
	}
	s.checkMCPSignIns = anyPending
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

func (s *Session) runningBackgroundTaskCountLocked() int {
	return len(s.activeBgTasks)
}

// RunningBackgroundTaskCount reports how many genuinely backgrounded commands, subagents,
// monitors, or scheduled wakeups are currently tracked on this Claude process.
func (s *Session) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runningBackgroundTaskCountLocked()
}

// HasRunningBackgroundTasks reports whether this Claude process currently has background
// agents or shell tasks running that would be terminated by a process restart.
func (s *Session) HasRunningBackgroundTasks() bool {
	return s.RunningBackgroundTaskCount() > 0
}

// StopTask sends a `stop_task` control request to cancel a single background task or subagent
// without interrupting the rest of the Claude session, awaiting task_notification confirmation
// up to 2s (matching T3 Code ClaudeAdapterV2 stopSubagent).
func (s *Session) StopTask(ctx context.Context, taskID string) error {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return errors.New("task_id is required")
	}
	s.mu.Lock()
	proc := s.proc
	nativeID := s.nativeThreadID
	if proc == nil || !proc.Alive() {
		s.mu.Unlock()
		return errors.New("claude session is not running")
	}
	// Resolve tool_use_id -> real task_id when invoked from a UI step/subagent row.
	if mapped := strings.TrimSpace(s.toolUseToTaskID[tid]); mapped != "" {
		tid = mapped
	} else {
		for knownTaskID, knownToolUseID := range s.inFlightSubagents {
			if knownToolUseID == tid {
				tid = knownTaskID
				break
			}
		}
	}
	waiter := make(chan struct{})
	if s.stopTaskWaiters == nil {
		s.stopTaskWaiters = make(map[string]chan struct{})
	}
	s.stopTaskWaiters[tid] = waiter
	s.mu.Unlock()

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeStopTask,
		"task_id": tid,
	})
	if err != nil {
		s.mu.Lock()
		if s.stopTaskWaiters[tid] == waiter {
			delete(s.stopTaskWaiters, tid)
		}
		s.mu.Unlock()
		return err
	}
	select {
	case <-waiter:
		return nil
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	s.stopTaskTail("task:" + tid)
	s.mu.Lock()
	if s.stopTaskWaiters[tid] == waiter {
		delete(s.stopTaskWaiters, tid)
	}
	prevBgCount := s.runningBackgroundTaskCountLocked()
	delete(s.activeBgTasks, tid)
	delete(s.inFlightSubagents, tid)
	for tuID, mappedTaskID := range s.toolUseToTaskID {
		if mappedTaskID == tid {
			delete(s.toolUseToTaskID, tuID)
		}
	}
	delete(s.monitorTasks, tid)
	delete(s.scheduledWakeups, tid)
	nextBgCount := s.runningBackgroundTaskCountLocked()
	s.mu.Unlock()
	if nextBgCount != prevBgCount {
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: nextBgCount,
		})
	}
	return nil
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
		AuthURL            string `json:"authUrl"`
		RequiresUserAction *bool  `json:"requiresUserAction"`
	}
	_ = json.Unmarshal(raw, &reply)
	if reply.RequiresUserAction != nil && !*reply.RequiresUserAction {
		return "", nil
	}
	return strings.TrimSpace(reply.AuthURL), nil
}

// ReconnectMCPServer asks Claude Code to reconnect an external MCP server (required after OAuth callback).
func (s *Session) ReconnectMCPServer(ctx context.Context, serverName string) error {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	_, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":    ControlSubtypeReconnectMCPServer,
		"serverName": strings.TrimSpace(serverName),
	})
	return err
}

// ReadMCPResource invokes Claude Code's MCP Apps `mcp_read_resource` control request (`ui://` resources).
func (s *Session) ReadMCPResource(ctx context.Context, serverName, uri string) (json.RawMessage, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":    ControlSubtypeMCPReadResource,
		"serverName": strings.TrimSpace(serverName),
		"uri":        strings.TrimSpace(uri),
	})
}

// CallMCPTool invokes Claude Code's MCP Apps `mcp_call` control request with `result_not_for_model: true`.
func (s *Session) CallMCPTool(ctx context.Context, serverName, toolName string, arguments map[string]any) (json.RawMessage, error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return nil, errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	return proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":              ControlSubtypeMCPCall,
		"serverName":           strings.TrimSpace(serverName),
		"toolName":             strings.TrimSpace(toolName),
		"arguments":            arguments,
		"result_not_for_model": true,
	})
}

// SubmitMCPOAuthCallback validates the pasted OAuth callback URL, skips if already connected,
// forwards the callback URL to Claude Code, and explicitly reconnects the MCP server (matching T3 Code #39921).
func (s *Session) SubmitMCPOAuthCallback(ctx context.Context, serverName, callbackURL string) error {
	name := strings.TrimSpace(serverName)
	rawURL := strings.TrimSpace(callbackURL)
	if name == "" {
		return errors.New("serverName is required")
	}
	parsed, pErr := url.Parse(rawURL)
	if pErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("callback URL must be a valid http(s) URL")
	}

	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}

	// Short-circuit if the server already connected before user submitted the callback URL.
	if statuses, stErr := s.MCPServerStatus(ctx); stErr == nil {
		for _, st := range statuses {
			if strings.EqualFold(strings.TrimSpace(st.Name), name) && strings.EqualFold(strings.TrimSpace(st.Status), "connected") {
				return nil
			}
		}
	}

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()
	if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype":     ControlSubtypeMCPOAuthCallbackURL,
		"serverName":  name,
		"callbackUrl": parsed.String(),
	}); err != nil {
		return err
	}
	// Claude CLI does not auto-reconnect after receiving a pasted OAuth callback URL.
	if reconnErr := s.ReconnectMCPServer(ctx, name); reconnErr != nil && !isUnsupportedControlSubtypeErr(reconnErr) {
		return reconnErr
	}
	return nil
}

// ListPermissionRules queries Claude Code's read-only `list_permission_rules` control request
// on the active process, decoding real CLI `{"state":{"rules":[...],"errors":[...]}}` as well
// as flat/wrapped test forms (matching T3 Code ClaudeAdapterV2:1062-1075, 2161-2173).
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
	type rawRule struct {
		Rule        string `json:"rule"`
		RuleText    string `json:"ruleContent"`
		Behavior    string `json:"behavior"`
		Source      string `json:"source"`
		ToolName    string `json:"toolName"`
		ToolNameSnk string `json:"tool_name"`
		NotInEffect bool   `json:"notInEffect"`
	}
	convertRules := func(items []rawRule) []agentsvc.ClaudePermissionRule {
		out := make([]agentsvc.ClaudePermissionRule, 0, len(items))
		for _, r := range items {
			ruleStr := strings.TrimSpace(r.Rule)
			if ruleStr == "" {
				ruleStr = strings.TrimSpace(r.RuleText)
			}
			toolName := strings.TrimSpace(r.ToolName)
			if toolName == "" {
				toolName = strings.TrimSpace(r.ToolNameSnk)
			}
			if ruleStr == "" && toolName == "" {
				continue
			}
			out = append(out, agentsvc.ClaudePermissionRule{
				Rule:        ruleStr,
				Behavior:    strings.TrimSpace(r.Behavior),
				Source:      strings.TrimSpace(r.Source),
				ToolName:    toolName,
				NotInEffect: r.NotInEffect,
			})
		}
		return out
	}

	// 1. Real Claude CLI envelope: `{"state": {"rules": [...], "errors": [...]}}`
	var stateWrapped struct {
		State *struct {
			Rules  []rawRule `json:"rules"`
			Errors []any     `json:"errors"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &stateWrapped) == nil && stateWrapped.State != nil {
		if len(stateWrapped.State.Errors) > 0 {
			return nil, fmt.Errorf("claude list_permission_rules reported %d settings error(s)", len(stateWrapped.State.Errors))
		}
		return convertRules(stateWrapped.State.Rules), nil
	}

	// 2. Direct array `[...]`
	var direct []rawRule
	if json.Unmarshal(raw, &direct) == nil && len(direct) > 0 {
		return convertRules(direct), nil
	}

	// 3. Top-level `{"rules": [...]}`
	var wrapped struct {
		Rules []rawRule `json:"rules"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		return convertRules(wrapped.Rules), nil
	}
	return nil, nil
}
