//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"maps"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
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
	ResolveConfigDir               func(providerInstanceID string) string                  // Optional dynamic CLAUDE_CONFIG_DIR resolver.
	ResolveConfig                  func() agentproto.ClaudeConfig                          // Optional live ClaudeConfig resolver (AutoCompactWindow, LaunchArgs, Env).
	ResolveConfigForInstance       func(providerInstanceID string) agentproto.ClaudeConfig // Optional per-instance ClaudeConfig resolver.
	ResolveModelCatalog            func() ([]agentproto.ModelOption, map[string]string)    // Optional live probed models + Bedrock/Vertex wire model routes.
	ResolveModelCatalogForInstance func(providerInstanceID string) ([]agentproto.ModelOption, map[string]string)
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
	ProcessFactory                 transport.ProcessFactory               // Optional process factory override for deterministic NDJSON replay tests.
	StdioFactory                   agentsvc.StdioPipeFactory              // Optional vendor-agnostic pipe factory for cross-driver compliance tests.
	ModelCatalog                   []agentproto.ModelOption               // Optional static/discovered model list.
	SkillCatalogProvider           func(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	SkillCatalogForInstance        func(ctx context.Context, providerInstanceID, cwd string) ([]agentproto.SkillMeta, error)
	PluginDirsProvider             func(cwd string) ([]string, error) // Optional read-only synthesized --plugin-dir provider.
	ProbeFunc                      agentproto.ClaudeProbeFunc
	OnStatusChanged                func(agentproto.ClaudeStatus)
	WaitForFirstProbeOnBoot        bool
	OnRateLimitEvent               func(raw json.RawMessage)
	OnRateLimitEventForInstance    func(providerInstanceID string, raw json.RawMessage)
	OnUnreadSteer                  func(sessionID string, req agentsvc.ProviderTurnRequest)
	OnResumeCompactionNever        func(providerInstanceID string)
	OnSessionTitleChanged          func(sessionID, title string)
	OnControlCancelRequest         func(sessionID, requestID string)
}

// Driver implements agentsvc.ProviderDriver for Claude Code using persistent bidirectional
// `stream-json` child processes, 30m idle exit guarded by DelegatedTaskWillWake + native background
// tasks, transparent `--resume`, `mcp_set_servers` control frames, `can_use_tool` in all modes, and clean env isolation.
type Driver struct {
	svc                     *agentsvc.Service
	exePath                 string
	resolveExePath          func() string
	defaultCfgDir           string
	resolveCfgDir           func(string) string
	resolveConfig           func() agentproto.ClaudeConfig
	resolveConfigInst       func(string) agentproto.ClaudeConfig
	resolveModels           func() ([]agentproto.ModelOption, map[string]string)
	resolveModelsInst       func(string) ([]agentproto.ModelOption, map[string]string)
	resolveProbeFP          func(string) string
	waitForFirstProbe       func(context.Context)
	resolvePromptSugg       func() bool
	resolveScopedLim        func() string
	resolveScopedLimInst    func(string) string
	configDirs              map[string]string
	instanceEnv             map[string]map[string]string
	baseEnv                 []string
	idleTimeout             time.Duration
	serviceProbe            func(rootPID int) agentsvc.ServiceProbeState
	bootTimeout             time.Duration
	mcpRegTimeout           time.Duration
	mcpTimeoutMs            int
	interruptWait           time.Duration
	factory                 transport.ProcessFactory
	modelCatalog            []agentproto.ModelOption
	skillCatalog            func(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	skillCatalogInst        func(ctx context.Context, providerInstanceID, cwd string) ([]agentproto.SkillMeta, error)
	pluginDirs              func(cwd string) ([]string, error)
	onRateLimitEvent        func(raw json.RawMessage)
	onRateLimitEventInst    func(providerInstanceID string, raw json.RawMessage)
	onUnreadSteer           func(sessionID string, req agentsvc.ProviderTurnRequest)
	onResumeCompactionNever func(providerInstanceID string)
	onSessionTitleChanged   func(sessionID, title string)
	onControlCancelRequest  func(sessionID, requestID string)

	mu                     sync.RWMutex
	closed                 bool
	rt                     *claudeRuntimeState
	sessions               map[*Session]struct{}
	discoveredModel        map[string][]agentproto.ModelOption
	announcedAutoFallbacks map[string]bool
	announcedMCPAuth       map[string]map[string]bool
	modelLedgers           map[string]protocol.ModelLedger
}

// NewDriver constructs a Claude Code ProviderDriver.
func NewDriver(opts Options) *Driver {
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = protocol.DefaultIdleTimeout
	}
	boot := opts.BootTimeout
	if boot <= 0 {
		boot = protocol.DefaultBootTimeout
	}
	mcpReg := opts.MCPRegistrationTimeout
	if mcpReg <= 0 {
		mcpReg = protocol.DefaultMCPRegistrationTimeout
	}
	mcpMs := opts.MCPToolTimeoutMs
	if mcpMs <= 0 {
		mcpMs = protocol.DefaultMCPToolTimeoutMs
	}
	intrGrace := opts.InterruptGrace
	if intrGrace <= 0 {
		intrGrace = protocol.DefaultInterruptGrace
	}
	factory := opts.ProcessFactory
	if factory == nil && opts.StdioFactory != nil {
		stdioFactory := opts.StdioFactory
		factory = func(ctx context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
			pipes, err := stdioFactory(ctx, spec.ExecutablePath, spec.Args, spec.Dir, spec.Env)
			if err != nil {
				return transport.ProcessPipes{}, err
			}
			return transport.ProcessPipes{
				PID:    pipes.PID,
				Stdin:  pipes.Stdin,
				Stdout: pipes.Stdout,
				Stderr: pipes.Stderr,
				Wait:   pipes.Wait,
				Kill:   pipes.Kill,
			}, nil
		}
	}
	if factory == nil {
		factory = transport.SpawnProcessGroup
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
	d := &Driver{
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
		modelCatalog:            append([]agentproto.ModelOption(nil), opts.ModelCatalog...),
		skillCatalog:            opts.SkillCatalogProvider,
		skillCatalogInst:        opts.SkillCatalogForInstance,
		pluginDirs:              opts.PluginDirsProvider,
		onRateLimitEvent:        opts.OnRateLimitEvent,
		onRateLimitEventInst:    opts.OnRateLimitEventForInstance,
		onUnreadSteer:           opts.OnUnreadSteer,
		onResumeCompactionNever: opts.OnResumeCompactionNever,
		onSessionTitleChanged:   opts.OnSessionTitleChanged,
		onControlCancelRequest:  opts.OnControlCancelRequest,
		rt:                      newClaudeRuntimeState(opts),
		sessions:                make(map[*Session]struct{}),
		discoveredModel:         make(map[string][]agentproto.ModelOption),
	}
	if d.svc != nil {
		if d.resolveExePath == nil && d.exePath == "" {
			d.resolveExePath = func() string { return d.ResolveClaudeBinaryPath(context.Background()) }
		}
		if d.resolveCfgDir == nil && d.defaultCfgDir == "" && len(d.configDirs) == 0 {
			d.resolveCfgDir = d.ResolveClaudeConfigDirForInstance
		}
		if d.resolveConfigInst == nil && d.resolveConfig == nil {
			d.resolveConfigInst = d.ClaudeConfigForInstance
		}
		if d.resolveModelsInst == nil && d.resolveModels == nil {
			d.resolveModelsInst = d.ClaudeModelCatalogAndRoutesForInstance
		}
		if d.resolveProbeFP == nil {
			d.resolveProbeFP = d.ClaudeProbeFingerprintForInstance
		}
		if d.waitForFirstProbe == nil && opts.WaitForFirstProbeOnBoot {
			d.waitForFirstProbe = d.WaitForClaudeFirstProbe
		}
		if d.resolvePromptSugg == nil {
			d.resolvePromptSugg = d.svc.PromptSuggestionsEnabled
		}
		if d.resolveScopedLimInst == nil && d.resolveScopedLim == nil {
			d.resolveScopedLimInst = d.ClaudeScopedLimitNameForInstance
		}
		if d.pluginDirs == nil {
			d.pluginDirs = d.svc.ClaudeRuntimePluginDirs
		}
		if d.onRateLimitEventInst == nil && d.onRateLimitEvent == nil {
			d.onRateLimitEventInst = d.HandleClaudeRateLimitEventForInstance
		}
		if d.onUnreadSteer == nil {
			d.onUnreadSteer = d.RequeueClaudeUnreadSteer
		}
		if d.onResumeCompactionNever == nil {
			d.onResumeCompactionNever = d.HandleClaudeResumeCompactionNever
		}
		if d.onSessionTitleChanged == nil {
			d.onSessionTitleChanged = d.HandleClaudeSessionTitleChanged
		}
		if d.onControlCancelRequest == nil {
			d.onControlCancelRequest = d.svc.DismissPendingRequest
		}
	}
	d.initClaudeRuntime()
	return d
}

// Name returns `"claude"`.
func (d *Driver) Name() string {
	return agentproto.DriverClaude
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

func (d *Driver) currentConfigForInstance(providerInstanceID string) agentproto.ClaudeConfig {
	if d.resolveConfigInst != nil {
		return d.resolveConfigInst(providerInstanceID)
	}
	if d.resolveConfig != nil {
		return d.resolveConfig()
	}
	return agentproto.ClaudeConfig{}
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
	if settings.HasLaunchSettingsModelOverride(launchSettings) {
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
			cfgDir := settings.ResolveConfigDir(d.configDirForInstance(providerInstanceID), d.baseEnv)
			if cwdFP := settings.ModelSettingsFingerprint(cfgDir, cwd, launchSettings); cwdFP != "" && cwdFP != probeFP {
				return trimmed
			}
		}
	}
	var models []agentproto.ModelOption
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
	if cat, ok := agentproto.ResolveClaudeCatalogModel(models, trimmed); ok {
		if routed := strings.TrimSpace(routes[cat.Model]); routed != "" {
			return routed
		}
	}
	return trimmed
}

func (d *Driver) envForSession(providerInstanceID, cwd string, defaultOverrides, extraOverrides map[string]string) []string {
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
	return settings.BuildCleanEnvironment(settings.EnvOptions{
		Entrypoint:       ClaudeEntrypointValue,
		ConfigDir:        cfgDir,
		Cwd:              cwd,
		ConfiguredEnv:    mergedEnv,
		DefaultOverrides: defaultOverrides,
		ExtraOverrides:   extraOverrides,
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
		return nil, fmt.Errorf("claude driver closed: %w", agentsvc.ErrDriverClosed)
	}
	d.mu.RUnlock()

	if d.svc != nil && strings.TrimSpace(cfg.SessionID) != "" {
		if sess, proj, ok := d.svc.FindSessionByID(cfg.SessionID); ok {
			if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
				return nil, err
			}
		}
	}

	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "claude:default"
	}
	mode := agentproto.NormalizeRuntimeMode(cfg.RuntimeMode)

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

	devInstr, systemPrompt, talker, neverTimesOut := strings.TrimSpace(cfg.DeveloperInstructions), "", false, false
	if d.svc != nil && strings.TrimSpace(cfg.SessionID) != "" {
		if sess, proj, ok := d.svc.FindSessionByID(cfg.SessionID); ok {
			devInstr = d.svc.ComposeSessionDeveloperInstructions(sess, proj, devInstr)
			systemPrompt = d.svc.BotCharacter(sess)
			_, talker = d.svc.TalkerSetup(sess.ID)
			neverTimesOut = d.svc.NeverTimesOut(sess.ID)
		}
	}

	s := &Session{
		driver:                d,
		sessionID:             strings.TrimSpace(cfg.SessionID),
		providerInstanceID:    instID,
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
		developerInstr:        devInstr,
		systemPrompt:          systemPrompt,
		talker:                talker,
		neverTimesOut:         neverTimesOut,
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		extraEnv:              maps.Clone(cfg.ExtraEnv),
		attachedWorkspace:     cfg.AttachedWorkspace != nil,
		project:               cfg.Project,
		kongTools:             toolNames(cfg.DynamicTools),
		resourceEvent:         cfg.ResourceEvent,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
		mcp: claudeMCPSessionState{
			mcpEndpointURL: strings.TrimSpace(cfg.MCPEndpointURL),
			mcpBearerToken: strings.TrimSpace(cfg.MCPBearerToken),
		},
	}
	s.procState.idle = s.newIdleReaper()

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
func (d *Driver) ListModels(_ context.Context, providerInstanceID string) ([]agentproto.ModelOption, error) {
	if d.resolveModelsInst != nil {
		if live, _ := d.resolveModelsInst(providerInstanceID); len(live) > 0 {
			return append([]agentproto.ModelOption(nil), live...), nil
		}
	}
	if d.resolveModels != nil {
		if live, _ := d.resolveModels(); len(live) > 0 {
			return append([]agentproto.ModelOption(nil), live...), nil
		}
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if m := d.discoveredModel[strings.TrimSpace(providerInstanceID)]; len(m) > 0 {
		return append([]agentproto.ModelOption(nil), m...), nil
	}
	if len(d.modelCatalog) > 0 {
		return append([]agentproto.ModelOption(nil), d.modelCatalog...), nil
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// ListSkills returns Claude skills discovered on host for cwd, or from an injected provider when set.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	if d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	if d.svc != nil {
		return d.ListSkillsForInstance(ctx, "", cwd)
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// RuntimeModeLimits reports Claude's supported runtime modes and per-directory mode limits.
func (d *Driver) RuntimeModeLimits(_ context.Context, instanceID, cwd string) (agentproto.RuntimeModeLimitsResponse, error) {
	cfgDir := settings.ResolveConfigDir(d.configDirForInstance(instanceID), d.baseEnv)
	cfg := d.currentConfigForInstance(instanceID)
	limits := ResolveRuntimeModeLimits(cfgDir, strings.TrimSpace(cwd), cfg.LaunchArgs)
	return agentproto.RuntimeModeLimitsResponse{
		Driver:     agentproto.EngineClaude,
		InstanceID: strings.TrimSpace(instanceID),
		Cwd:        strings.TrimSpace(cwd),
		SupportedModes: []string{
			agentproto.RuntimeModeFullAccess,
			agentproto.RuntimeModeAuto,
			agentproto.RuntimeModeWorkspaceWrite,
			agentproto.RuntimeModeReadOnly,
		},
		Limits: limits,
	}, nil
}

func (d *Driver) cloneModelLedger(nativeThreadID string) protocol.ModelLedger {
	key := strings.TrimSpace(nativeThreadID)
	if key == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	src := d.modelLedgers[key]
	if len(src) == 0 {
		return nil
	}
	cp := make(protocol.ModelLedger, len(src))
	for m, e := range src {
		cp[m] = e
	}
	return cp
}

func (d *Driver) clearUnconfirmedClaudeThread(sessionID, nativeID string) {
	if d == nil || d.svc == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(nativeID) == "" {
		return
	}
	if _, snap, err := d.svc.UpdateSessionWithIndex(sessionID, func(st *agentproto.Session) {
		st.DropProviderThreadByNativeID(nativeID)
	}); err == nil {
		d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(snap))
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID)
	if strings.TrimSpace(hist.ThreadID) == strings.TrimSpace(nativeID) {
		hist.ThreadID = ""
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID, hist)
	}
}

func (d *Driver) shouldSuppressAttachmentPromptSuggestion(sessionID, suggestion string) bool {
	if d == nil || d.svc == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	return d.svc.RepeatsAttachmentPromptSuggestion(sessionID, suggestion)
}

func (d *Driver) storeModelLedger(nativeThreadID string, ledger protocol.ModelLedger) {
	key := strings.TrimSpace(nativeThreadID)
	if key == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if ledger == nil {
		delete(d.modelLedgers, key)
		return
	}
	if d.modelLedgers == nil {
		d.modelLedgers = make(map[string]protocol.ModelLedger)
	}
	if len(d.modelLedgers) > 512 {
		d.modelLedgers = make(map[string]protocol.ModelLedger)
	}
	cp := make(protocol.ModelLedger, len(ledger))
	for m, e := range ledger {
		cp[m] = e
	}
	d.modelLedgers[key] = cp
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

// RestartRuntime implements agentsvc.RuntimeRestarter. Without force it only closes idle
// warm processes and reports deferred when any session is busy; with force it closes every
// session process so the next turn respawns with fresh settings.
func (d *Driver) RestartRuntime(force bool) (restarted bool, deferred bool) {
	d.mu.RLock()
	sessions := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		sessions = append(sessions, s)
	}
	closed := d.closed
	d.mu.RUnlock()
	if closed || len(sessions) == 0 {
		return false, false
	}
	if !force {
		for _, s := range sessions {
			s.mu.Lock()
			busy := s.hasActiveWorkLocked()
			s.mu.Unlock()
			if busy {
				return false, true
			}
		}
	}
	for _, s := range sessions {
		restartedSession, deferredSession := s.restartProcessNow(force)
		if restartedSession {
			restarted = true
		}
		if deferredSession {
			deferred = true
		}
	}
	return restarted, deferred
}

func (d *Driver) runtimePluginDirs(cwd string) []string {
	var dirs []string
	if d != nil && d.pluginDirs != nil {
		dirs, _ = d.pluginDirs(cwd)
	} else if d != nil && d.svc != nil {
		dirs, _ = d.svc.ClaudeRuntimePluginDirs(cwd)
	}
	return dirs
}

// Close terminates all active Claude sessions and their process groups.
func (d *Driver) descendantTracker() *agentsvc.DescendantTracker {
	if d == nil || d.rt == nil {
		return nil
	}
	return d.rt.descendants
}

func (d *Driver) Close() error {
	d.closeClaudeRuntime()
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
