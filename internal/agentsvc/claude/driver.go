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
	"kong/internal/agentsvc"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	_ agentsvc.ProviderDriver            = (*Driver)(nil)
	_ agentsvc.ProviderSession           = (*Session)(nil)
	_ agentsvc.RuntimeModeLimitsProvider = (*Driver)(nil)
)

// Options configures the persistent bidirectional Claude Code stream-json ProviderDriver.
type Options struct {
	Service                        *agentsvc.Service
	ExecutablePath                 string
	ResolveExecutablePath          func() string // Optional dynamic binary path resolver (tracks live Settings/CLI updates).
	DefaultConfigDir               string
	ResolveConfigDir               func(providerInstanceID string) string                // Optional dynamic CLAUDE_CONFIG_DIR resolver.
	ResolveConfig                  func() agentsvc.ClaudeConfig                          // Optional live ClaudeConfig resolver (AutoCompactWindow, LaunchArgs, Env).
	ResolveConfigForInstance       func(providerInstanceID string) agentsvc.ClaudeConfig // Optional per-instance ClaudeConfig resolver.
	ResolveModelCatalog            func() ([]agentsvc.ModelOption, map[string]string)    // Optional live probed models + Bedrock/Vertex wire model routes.
	ResolveModelCatalogForInstance func(providerInstanceID string) ([]agentsvc.ModelOption, map[string]string)
	ResolveProbeFingerprint        func(providerInstanceID string) string
	WaitForFirstProbe              func(ctx context.Context)
	ResolvePromptSuggestions       func() bool                            // Optional live prompt suggestion toggle.
	ResolveScopedLimitName         func() string                          // Optional probed model-scoped rate-limit bucket display name.
	ResolveScopedLimitForInstance  func(providerInstanceID string) string // Optional per-instance scoped rate-limit bucket display name.
	ConfigDirs                     map[string]string                      // Per-providerInstanceID CLAUDE_CONFIG_DIR isolation.
	InstanceEnv                    map[string]map[string]string           // Explicit per-instance env overrides (e.g. configured ANTHROPIC_*).
	BaseEnv                        []string                               // Optional base env override for deterministic tests.
	IdleTimeout                    time.Duration                          // Defaults to DefaultIdleTimeout (30m).
	BootTimeout                    time.Duration                          // Defaults to DefaultBootTimeout.
	MCPRegistrationTimeout         time.Duration                          // Defaults to DefaultMCPRegistrationTimeout.
	MCPToolTimeoutMs               int                                    // Defaults to DefaultMCPToolTimeoutMs (65m).
	InterruptGrace                 time.Duration                          // Defaults to DefaultInterruptGrace.
	ProcessFactory                 ProcessFactory                         // Optional process factory override for deterministic NDJSON replay tests.
	ModelCatalog                   []agentsvc.ModelOption                 // Optional static/discovered model list.
	SkillCatalogProvider           func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	SkillCatalogForInstance        func(ctx context.Context, providerInstanceID, cwd string) ([]agentsvc.SkillMeta, error)
	PluginDirsProvider             func(cwd string) []string // Optional read-only synthesized extension --plugin-dir provider.
	OnRateLimitEvent               func(raw json.RawMessage)
	OnRateLimitEventForInstance    func(providerInstanceID string, raw json.RawMessage)
	OnUnreadSteer                  func(sessionID string, req agentsvc.ProviderTurnRequest)
	OnResumeCompactionNever        func(providerInstanceID string)
	OnSessionTitleChanged          func(sessionID, title string)
	OnControlCancelRequest         func(sessionID, requestID string)
}

// Driver implements agentsvc.ProviderDriver for Claude Code using persistent bidirectional
// `stream-json` child processes, 2m idle exit guarded by DelegatedTaskWillWake + native background
// tasks, transparent `--resume`, `mcp_set_servers` control frames, `can_use_tool` in all modes, and clean env isolation.
type Driver struct {
	svc                     *agentsvc.Service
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

	mu                     sync.RWMutex
	closed                 bool
	sessions               map[*Session]struct{}
	discoveredModel        map[string][]agentsvc.ModelOption
	announcedAutoFallbacks map[string]bool
	announcedMCPAuth       map[string]map[string]bool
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
		svc:                     opts.Service,
		exePath:                 strings.TrimSpace(opts.ExecutablePath),
		resolveExePath:          opts.ResolveExecutablePath,
		defaultCfgDir:           strings.TrimSpace(opts.DefaultConfigDir),
		resolveCfgDir:           opts.ResolveConfigDir,
		resolveConfig:           opts.ResolveConfig,
		resolveConfigInst:       opts.ResolveConfigForInstance,
		resolveModels:           opts.ResolveModelCatalog,
		resolveModelsInst:       opts.ResolveModelCatalogForInstance,
		resolveProbeFP:          opts.ResolveProbeFingerprint,
		waitForFirstProbe:       opts.WaitForFirstProbe,
		resolvePromptSugg:       opts.ResolvePromptSuggestions,
		resolveScopedLim:        opts.ResolveScopedLimitName,
		resolveScopedLimInst:    opts.ResolveScopedLimitForInstance,
		configDirs:              cfgDirs,
		instanceEnv:             instEnv,
		baseEnv:                 opts.BaseEnv,
		idleTimeout:             idle,
		bootTimeout:             boot,
		mcpRegTimeout:           mcpReg,
		mcpTimeoutMs:            mcpMs,
		interruptWait:           intrGrace,
		factory:                 factory,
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
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		resourceEvent:         cfg.ResourceEvent,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
		mcp: claudeMCPSessionState{
			mcpEndpointURL: strings.TrimSpace(cfg.MCPEndpointURL),
			mcpBearerToken: strings.TrimSpace(cfg.MCPBearerToken),
		},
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

// RuntimeModeLimits reports Claude's supported runtime modes and per-directory mode limits.
func (d *Driver) RuntimeModeLimits(_ context.Context, instanceID, cwd string) (agentsvc.RuntimeModeLimitsResponse, error) {
	cfgDir := ResolveConfigDir(d.configDirForInstance(instanceID), d.baseEnv)
	cfg := d.currentConfigForInstance(instanceID)
	limits := ResolveRuntimeModeLimits(cfgDir, strings.TrimSpace(cwd), cfg.LaunchArgs)
	return agentsvc.RuntimeModeLimitsResponse{
		Driver:     agentsvc.EngineClaude,
		InstanceID: strings.TrimSpace(instanceID),
		Cwd:        strings.TrimSpace(cwd),
		SupportedModes: []string{
			agentsvc.RuntimeModeFullAccess,
			agentsvc.RuntimeModeAuto,
			agentsvc.RuntimeModeWorkspaceWrite,
			agentsvc.RuntimeModeReadOnly,
		},
		Limits: limits,
	}, nil
}

func (d *Driver) markAutoFallbackAnnounced(nativeThreadID string) bool {
	key := strings.TrimSpace(nativeThreadID)
	if key == "" {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.announcedAutoFallbacks == nil {
		d.announcedAutoFallbacks = make(map[string]bool)
	}
	if d.announcedAutoFallbacks[key] {
		return false
	}
	if len(d.announcedAutoFallbacks) > 1000 {
		d.announcedAutoFallbacks = make(map[string]bool)
	}
	d.announcedAutoFallbacks[key] = true
	return true
}

func normalizeMCPAuthScopeKey(instanceID, threadOrSessionID string) string {
	inst := strings.TrimSpace(instanceID)
	if inst == "" {
		inst = "default"
	}
	tid := strings.TrimSpace(threadOrSessionID)
	return inst + "\x00" + tid
}

func (d *Driver) markMCPAuthAnnounced(instanceID, threadOrSessionID, serverName string) bool {
	name := strings.TrimSpace(serverName)
	if name == "" {
		return false
	}
	scope := normalizeMCPAuthScopeKey(instanceID, threadOrSessionID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.announcedMCPAuth == nil {
		d.announcedMCPAuth = make(map[string]map[string]bool)
	}
	if len(d.announcedMCPAuth) > 512 {
		d.announcedMCPAuth = make(map[string]map[string]bool)
	}
	srvMap := d.announcedMCPAuth[scope]
	if srvMap == nil {
		srvMap = make(map[string]bool)
		d.announcedMCPAuth[scope] = srvMap
	}
	if srvMap[name] {
		return false
	}
	srvMap[name] = true
	return true
}

func (d *Driver) clearMCPAuthAnnounced(instanceID, threadOrSessionID, serverName string) {
	name := strings.TrimSpace(serverName)
	if name == "" {
		return
	}
	scope := normalizeMCPAuthScopeKey(instanceID, threadOrSessionID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if srvMap := d.announcedMCPAuth[scope]; srvMap != nil {
		delete(srvMap, name)
	}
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

	mu      sync.Mutex
	exited  bool
	exitErr error
	pending map[string]*pendingControlCall
	reqSeq  atomic.Int64
	doneCh  chan struct{}
	reqCtx  context.Context
	reqStop context.CancelFunc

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
