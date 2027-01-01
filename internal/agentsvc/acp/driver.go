//go:build !ios && !android

package acp

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	acpSDK "github.com/kilingzhang/acp-sdk-go/acp"
	"github.com/kilingzhang/acp-sdk-go/protocol"
	"kong/internal/agentsvc"
)

var (
	_ agentsvc.ProviderDriver  = (*Driver)(nil)
	_ agentsvc.ProviderSession = (*Session)(nil)
)

// Options configures the standard ACP stdio JSON-RPC ProviderDriver covering
// agy/antigravity, kimi, grok, opencode, and pi.
type Options struct {
	Service               *agentsvc.Service
	KongExecutable        string
	ClientVersion         string
	Backends              map[string]BackendConfig
	ResolveExecutablePath func(ctx context.Context, backend string) string
	TransportFactory      TransportFactory
	StdioFactory          agentsvc.StdioPipeFactory
	ModelCatalogProvider  func(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error)
	SkillCatalogProvider  func(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	IdleTimeout           time.Duration
}

const defaultACPIdleTimeout = 30 * time.Minute

// Driver implements agentsvc.ProviderDriver over standard ACP stdio JSON-RPC 2.0.
type Driver struct {
	svc          *agentsvc.Service
	kongExe      string
	clientVer    string
	backends     map[string]BackendConfig
	resolveExe   func(ctx context.Context, backend string) string
	factory      TransportFactory
	modelCatalog func(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error)
	skillCatalog func(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error)
	idleTimeout  time.Duration
	serviceProbe func(rootPID int) agentsvc.ServiceProbeState

	mu                 sync.RWMutex
	closed             bool
	sessions           map[*Session]struct{}
	discoveredModel    map[string][]agentproto.ModelOption
	discoveredCommands map[string][]agentproto.ProviderSlashCommand
}

// NewDriver constructs an ACP ProviderDriver.
func NewDriver(opts Options) *Driver {
	backends := make(map[string]BackendConfig, len(opts.Backends))
	for k, v := range opts.Backends {
		if norm, ok := NormalizeBackend(k); ok {
			v.Backend = norm
			backends[norm] = v
		}
	}
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultACPIdleTimeout
	}
	factory := opts.TransportFactory
	if factory == nil && opts.StdioFactory != nil {
		stdioFactory := opts.StdioFactory
		factory = func(ctx context.Context, spec SpawnSpec) (StdioPipes, error) {
			pipes, err := stdioFactory(ctx, spec.ExecutablePath, spec.Args, spec.Dir, spec.Env)
			if err != nil {
				return StdioPipes{}, err
			}
			return StdioPipes{
				PID:           pipes.PID,
				Stdin:         pipes.Stdin,
				Stdout:        pipes.Stdout,
				Stderr:        pipes.Stderr,
				ServerVersion: pipes.ServerVersion,
				Wait:          pipes.Wait,
				Kill:          pipes.Kill,
			}, nil
		}
	}
	return &Driver{
		svc:                opts.Service,
		kongExe:            strings.TrimSpace(opts.KongExecutable),
		clientVer:          strings.TrimSpace(opts.ClientVersion),
		backends:           backends,
		resolveExe:         opts.ResolveExecutablePath,
		factory:            factory,
		modelCatalog:       opts.ModelCatalogProvider,
		skillCatalog:       opts.SkillCatalogProvider,
		idleTimeout:        idleTimeout,
		sessions:           make(map[*Session]struct{}),
		discoveredModel:    make(map[string][]agentproto.ModelOption),
		discoveredCommands: make(map[string][]agentproto.ProviderSlashCommand),
	}
}

// Name returns "acp".
func (d *Driver) Name() string {
	return agentproto.DriverACP
}

func (d *Driver) resolveBackendSpec(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (SpawnSpec, string, error) {
	backend, ok := NormalizeBackend(cfg.ProviderInstanceID)
	if !ok {
		backend, ok = NormalizeBackend(cfg.Profile.ProviderInstanceID)
	}
	if !ok {
		backend, ok = NormalizeBackend(cfg.Profile.Driver)
	}
	if !ok {
		backend = BackendAntigravity
	}

	base, err := DefaultBackendConfig(backend)
	if err != nil {
		return SpawnSpec{}, "", err
	}
	if modeArgs := RuntimeArgsForBackend(backend, cfg.RuntimeMode); len(modeArgs) > 0 {
		base.Args = modeArgs
	}
	hasStaticExe := false
	if override, exists := d.backends[backend]; exists {
		if strings.TrimSpace(override.ExecutablePath) != "" {
			base.ExecutablePath = strings.TrimSpace(override.ExecutablePath)
			hasStaticExe = true
		}
		if len(override.Args) > 0 {
			base.Args = append([]string(nil), override.Args...)
		}
		if len(override.Env) > 0 {
			base.Env = append([]string(nil), override.Env...)
		}
	}
	if !hasStaticExe && d.resolveExe != nil {
		if resolved := strings.TrimSpace(d.resolveExe(ctx, backend)); resolved != "" {
			base.ExecutablePath = resolved
		}
	}
	if len(cfg.ExtraEnv) > 0 {
		if len(base.Env) == 0 {
			base.Env = os.Environ()
		} else {
			base.Env = slices.Clone(base.Env)
		}
		for k, v := range cfg.ExtraEnv {
			if strings.TrimSpace(k) != "" {
				base.Env = agentsvc.ReplaceOrSetEnv(base.Env, k, v)
			}
		}
	}

	if settings := projectSettings(backend, base.Env, cfg.Project); settings != "" {
		if len(base.Env) == 0 {
			base.Env = os.Environ()
		}
		base.Env = agentsvc.ReplaceOrSetEnv(slices.Clone(base.Env), openCodeSettingsEnv, settings)
	}

	// Every program below the agent inherits this, which tells whose it is.
	if cfg.SessionID != "" {
		if len(base.Env) == 0 {
			base.Env = os.Environ()
		}
		base.Env = agentsvc.ReplaceOrSetEnv(slices.Clone(base.Env), "KONG_SESSION_ID", cfg.SessionID)
	}

	return SpawnSpec{
		Backend:        backend,
		ExecutablePath: base.ExecutablePath,
		Args:           base.Args,
		Dir:            strings.TrimSpace(cfg.Cwd),
		Env:            base.Env,
	}, backend, nil
}

// OpenSession launches an ACP stdio session and initializes, opens, or forks the native thread.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if d.svc != nil {
		if sess, proj, ok := d.svc.FindSessionByID(cfg.SessionID); ok {
			if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
				return nil, err
			}
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return nil, fmt.Errorf("acp driver closed: %w", agentsvc.ErrDriverClosed)
	}
	d.mu.RUnlock()

	spec, backend, err := d.resolveBackendSpec(ctx, cfg)
	if err != nil {
		return nil, err
	}

	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "acp:" + backend
	}
	mode := agentproto.NormalizeRuntimeMode(cfg.RuntimeMode)

	s := &Session{
		driver:                d,
		backend:               backend,
		sessionID:             cfg.SessionID,
		providerInstanceID:    instID,
		cwd:                   strings.TrimSpace(cfg.Cwd),
		runtimeMode:           mode,
		model:                 strings.TrimSpace(cfg.Profile.Model),
		effort:                strings.TrimSpace(cfg.Profile.Effort),
		serviceTier:           strings.TrimSpace(cfg.Profile.ServiceTier),
		kongTools:             toolsEndpoint{url: strings.TrimSpace(cfg.MCPEndpointURL), token: strings.TrimSpace(cfg.MCPBearerToken)},
		defaultDeveloperInstr: strings.TrimSpace(cfg.DeveloperInstructions),
		project:               cfg.Project,
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
		alive:                 true,
	}
	s.idle = s.newIdleReaper()

	startClient := func() (*acpSDK.Client, error) {
		s.mu.Lock()
		s.clientGen++
		gen := s.clientGen
		s.alive = true
		s.mu.Unlock()
		c, err := acpSDK.StartClient(ctx, acpSDK.ClientOptions{
			Spec: spec,
			WrapWait: func(pid int, wait func() error) func() error {
				return agentsvc.TrackResourceProcess(cfg.ResourceEvent, spec.Backend, cfg.SessionID, pid, wait)
			},
			ClientName:    "kong",
			ClientTitle:   "Kong",
			ClientVersion: d.clientVer,
			Factory:       d.factory,
			OnUpdate:      s.handleSessionUpdate,
			OnPermission:  s.handlePermissionRequest,
			OnElicitation: s.handleElicitationRequest,
			OnDisconnected: func(discErr error) {
				s.handleDisconnected(gen, discErr)
			},
		})
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.client = c
		s.alive = c.Alive()
		s.mu.Unlock()
		return c, nil
	}
	client, err := startClient()
	if err != nil {
		return nil, err
	}

	mcpServers := s.currentMCPServersLocked()

	rpcCtx, cancel := context.WithTimeout(ctx, protocol.DefaultRPCTimeout)
	defer cancel()

	res, err := d.openACPThread(rpcCtx, cfg, s, client, mcpServers)
	if err != nil && strings.TrimSpace(cfg.ResumeNativeThreadID) != "" && strings.TrimSpace(cfg.ForkFromNativeThreadID) == "" && !client.Alive() {
		// If session/resume or session/load kills the agent process, respawn cleanly
		// and open a fresh session rather than wedging the thread (#46058).
		freshClient, spawnErr := startClient()
		if spawnErr == nil {
			client = freshClient
			freshCfg := cfg
			freshCfg.ResumeNativeThreadID = ""
			res, err = d.openACPThread(rpcCtx, freshCfg, s, client, s.currentMCPServersLocked())
		}
	}
	if err != nil {
		return nil, err
	}
	if err := d.configureOpenedACPSession(ctx, rpcCtx, cfg, s, client, res); err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()
	s.armIdleTimer()
	return s, nil
}

func (d *Driver) openACPThread(rpcCtx context.Context, cfg agentsvc.ProviderSessionConfig, s *Session, client *acpSDK.Client, mcpServers []any) (protocol.SessionResult, error) {
	var (
		res protocol.SessionResult
		err error
	)
	switch {
	case strings.TrimSpace(cfg.ForkFromNativeThreadID) != "":
		if !client.SupportsFork() {
			_ = client.Close()
			return protocol.SessionResult{}, fmt.Errorf("ACP (%s) did not negotiate session/fork: %w", s.backend, agentsvc.ErrUnsupportedCapability)
		}
		if strings.TrimSpace(cfg.ResumeAtTurnID) != "" {
			_ = client.Close()
			return protocol.SessionResult{}, fmt.Errorf("ACP (%s) session/fork can only fork the current session head: %w", s.backend, agentsvc.ErrUnsupportedCapability)
		}
		res, err = client.ForkSession(rpcCtx, cfg.ForkFromNativeThreadID, s.cwd, mcpServers)
		if err != nil && protocol.IsMethodNotFound(err) {
			err = fmt.Errorf("ACP (%s) session/fork unsupported: %w", s.backend, agentsvc.ErrUnsupportedCapability)
		}

	case strings.TrimSpace(cfg.ResumeNativeThreadID) != "":
		res, err = client.ResumeOrLoadSession(rpcCtx, cfg.ResumeNativeThreadID, s.cwd, mcpServers)

	default:
		res, err = client.NewSession(rpcCtx, s.cwd, mcpServers)
	}
	if err != nil {
		_ = client.Close()
		return protocol.SessionResult{}, fmt.Errorf("ACP (%s) open session failed: %w", s.backend, err)
	}
	if strings.TrimSpace(res.SessionID) == "" {
		_ = client.Close()
		return protocol.SessionResult{}, fmt.Errorf("ACP (%s) returned empty sessionId", s.backend)
	}
	return res, nil
}

func (d *Driver) configureOpenedACPSession(ctx, rpcCtx context.Context, cfg agentsvc.ProviderSessionConfig, s *Session, client *acpSDK.Client, res protocol.SessionResult) error {
	reqModel := strings.TrimSpace(cfg.Profile.Model)
	reqEffort := strings.TrimSpace(cfg.Profile.Effort)

	s.mu.Lock()
	s.nativeThreadID = strings.TrimSpace(res.SessionID)
	s.applyConfigOptionsLocked(res.ConfigOptions)
	cfgIDs := protocol.ResolveConfigIDs(res.ConfigOptions)
	serverModel := cfgIDs.DefaultModel
	if serverModel == "" {
		serverModel = s.model
	}
	serverEffort := cfgIDs.DefaultEffort
	if serverEffort == "" {
		serverEffort = s.effort
	}
	var availModes []string
	if res.Modes != nil {
		s.currentMode = strings.TrimSpace(res.Modes.CurrentModeID)
		for _, m := range res.Modes.AvailableModes {
			if id := strings.TrimSpace(m.ID); id != "" {
				availModes = append(availModes, id)
			}
		}
	}
	if res.Models != nil && strings.TrimSpace(res.Models.CurrentModelID) != "" {
		serverModel = strings.TrimSpace(res.Models.CurrentModelID)
		if s.model == "" {
			s.model = serverModel
		}
	}
	s.mu.Unlock()

	if models := extractModelsFromSessionResult(res); len(models) > 0 {
		d.mu.Lock()
		d.discoveredModel[s.providerInstanceID] = models
		d.discoveredModel["acp:"+s.backend] = models
		d.mu.Unlock()
	}

	if targetMode := protocol.PickModeForRuntime(availModes, s.runtimeMode); targetMode != "" && !strings.EqualFold(targetMode, s.CurrentMode()) {
		if err := client.SetMode(rpcCtx, res.SessionID, targetMode); err == nil {
			s.mu.Lock()
			s.currentMode = targetMode
			s.mu.Unlock()
		}
	}

	needModel := reqModel != "" && reqModel != serverModel
	needEffort := reqEffort != "" && reqEffort != serverEffort
	if needModel || needEffort {
		applyModel, applyEffort := "", ""
		if needModel {
			applyModel = reqModel
		}
		if needEffort {
			applyEffort = reqEffort
		}
		if err := s.SwitchModelInSession(ctx, applyModel, applyEffort, s.serviceTier); err != nil && !protocol.IsMethodNotFound(err) {
			var rpcErr *protocol.RPCError
			if client.Alive() && errors.As(err, &rpcErr) {
				// Keep the native session usable when the agent refuses a model/option selection (#41652).
				s.emitEvent(agentproto.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  strings.TrimSpace(res.SessionID),
					Text:      fmt.Sprintf("ACP (%s) kept active model %q (%v)", s.backend, serverModel, err),
				})
				return nil
			}
			_ = s.Close()
			return err
		}
	}
	return nil
}

// ListModels returns discovered models for providerInstanceID or ErrUnsupportedCapability.
func (d *Driver) ListModels(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error) {
	if d.modelCatalog != nil {
		return d.modelCatalog(ctx, providerInstanceID)
	}
	key := strings.TrimSpace(providerInstanceID)
	d.mu.RLock()
	models := d.discoveredModel[key]
	if len(models) == 0 {
		if norm, ok := NormalizeBackend(key); ok {
			models = d.discoveredModel["acp:"+norm]
		}
	}
	d.mu.RUnlock()
	if len(models) > 0 {
		out := make([]agentproto.ModelOption, len(models))
		copy(out, models)
		return out, nil
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// ListSkills returns discovered skills for cwd or ErrUnsupportedCapability.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	if d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// Close closes all active ACP sessions managed by d.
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

// toolsEndpoint is where the agent reaches Kong's own tools.
type toolsEndpoint struct{ url, token string }

// Session implements agentsvc.ProviderSession for one ACP stdio session.
type Session struct {
	driver             *Driver
	backend            string
	client             *acpSDK.Client
	sessionID          string
	providerInstanceID string
	cwd                string
	runtimeMode        string

	onEvent               func(agentproto.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)
	delegatedTaskWillWake func() bool

	mu                    sync.Mutex
	nativeThreadID        string
	model                 string
	effort                string
	serviceTier           string
	currentMode           string
	kongTools             toolsEndpoint
	defaultDeveloperInstr string
	// project is what a project on another computer sets up.
	project                 *agentsvc.BorrowedProject
	deliveredDeveloperInstr string
	configOptions           []protocol.ConfigOption
	modelConfigID           string
	effortConfigID          string
	tierConfigID            string
	alive                   bool
	clientGen               uint64
	idle                    *agentsvc.IdleServiceReaper
	servicePinned           bool
	startingTurn            bool
	activeTurnID            string
	lastTurnID              string
	activeTurnCancel        context.CancelFunc
	activeTurnDone          chan struct{}
	itemSeq                 int64
	stream                  agentsvc.TextStreamState
	inFlightTools           map[string]inFlightACPTool
	lastContextWindow       int64
	lastUsedTokens          int64
	cumUsage                agentproto.TokenUsageSnapshot
	turnUsage               acpTurnUsage
	anchor                  acpTurnAnchor
	turnSawCompaction       bool
	bg                      acpBackgroundState
}

const acpForceKillAfter = 5 * time.Second

// acpTurnUsage is what the running turn reported through usage updates.
type acpTurnUsage struct {
	reported bool
	snap     agentproto.TokenUsageSnapshot
}

// acpTurnAnchor is where turnID stands in the agent's own conversation.
type acpTurnAnchor struct {
	turnID string
	at     agentproto.NativeAnchor
}

type acpBackgroundState struct {
	outlivingBgTools   map[string]inFlightACPTool
	carryoverSubagents map[string]struct{}
}

type inFlightACPTool struct {
	TurnID      string
	ItemKind    string
	StepKind    agentsvc.StepKind
	ToolName    string
	Command     string
	Cwd         string
	Started     bool
	StartedAtMs int64
	// Query is what one of Kong's own tools was asked to do; the step names it.
	Query string
}

func (s *Session) Driver() string { return agentproto.DriverACP }

func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }

func (s *Session) Cwd() string { return s.cwd }

func (s *Session) RuntimeMode() string { return s.runtimeMode }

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

// RunningBackgroundTaskCount reports tracked outliving background tools/subagents on s.
func (s *Session) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make(map[string]struct{}, len(s.bg.outlivingBgTools)+len(s.bg.carryoverSubagents))
	for id := range s.bg.outlivingBgTools {
		ids[id] = struct{}{}
	}
	for id := range s.bg.carryoverSubagents {
		ids[id] = struct{}{}
	}
	return len(ids)
}

// BackgroundTaskItemIDs returns the IDs of outliving background tool items on s.
func (s *Session) BackgroundTaskItemIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bg.outlivingBgTools) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.bg.outlivingBgTools))
	for id := range s.bg.outlivingBgTools {
		out = append(out, id)
	}
	return out
}

func (s *Session) CurrentMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentMode
}

func (s *Session) Alive() bool {
	s.mu.Lock()
	alive := s.alive
	client := s.client
	s.mu.Unlock()
	return alive && client != nil && client.Alive()
}

func (s *Session) newIdleReaper() *agentsvc.IdleServiceReaper {
	var timeout time.Duration
	if s.driver != nil {
		timeout = s.driver.idleTimeout
	}
	var probeFn func(int) agentsvc.ServiceProbeState
	if s.driver != nil {
		probeFn = s.driver.serviceProbe
	}
	return agentsvc.NewIdleServiceReaper(agentsvc.IdleServiceReaperConfig{
		IdleTimeout:           timeout,
		CanArm:                s.canArmIdle,
		HasProcessBoundWork:   func() bool { return s.RunningBackgroundTaskCount() > 0 },
		DelegatedTaskWillWake: s.delegatedTaskWillWake,
		PID:                   s.liveClientPID,
		ServiceProbe:          probeFn,
		OnServicePinned:       s.setServicePinned,
		OnIdleClose:           s.closeIfStillIdle,
	})
}

func (s *Session) idleReaper() *agentsvc.IdleServiceReaper {
	if s.idle == nil {
		s.idle = s.newIdleReaper()
	}
	return s.idle
}

func (s *Session) canArmIdleLocked() bool {
	return s.alive && !s.startingTurn && s.activeTurnID == "" && s.client != nil && s.driver != nil
}

func (s *Session) canArmIdle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canArmIdleLocked()
}

func (s *Session) liveClientPID() int {
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil {
		return 0
	}
	return client.PID()
}

func (s *Session) closeIfStillIdle() {
	s.mu.Lock()
	if !s.canArmIdleLocked() || len(s.bg.outlivingBgTools) > 0 || len(s.bg.carryoverSubagents) > 0 {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	_ = s.Close()
}

func (s *Session) stopIdleTimerLocked() {
	if s.idle != nil {
		s.idle.Stop()
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	reaper := s.idleReaper()
	canArm := s.canArmIdleLocked()
	s.mu.Unlock()
	if !canArm {
		reaper.Stop()
		return
	}
	reaper.Arm()
}

// OwnsProviderService reports whether the live ACP client still owns a user
// listener, so provider switches and context clears cannot kill it.
func (s *Session) OwnsProviderService() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	reaper := s.idleReaper()
	s.mu.Unlock()
	return reaper.OwnsService()
}

func (s *Session) setServicePinned(pinned bool) {
	s.mu.Lock()
	if pinned && !s.alive {
		s.mu.Unlock()
		return
	}
	if s.servicePinned == pinned {
		s.mu.Unlock()
		return
	}
	s.servicePinned = pinned
	sessionID := s.sessionID
	s.mu.Unlock()
	if s.driver != nil {
		agentsvc.SetSessionServicePinned(s.driver.svc, sessionID, pinned)
	}
}

var _ agentsvc.SlashCommandLister = (*Driver)(nil)

// ListSlashCommands returns the commands the agent last announced. An agent
// announces them once a session is open, so there are none before that.
func (d *Driver) ListSlashCommands(providerInstanceID string) []agentproto.ProviderSlashCommand {
	key := strings.TrimSpace(providerInstanceID)
	d.mu.RLock()
	cmds := d.discoveredCommands[key]
	if len(cmds) == 0 {
		if norm, ok := NormalizeBackend(key); ok {
			cmds = d.discoveredCommands["acp:"+norm]
		}
	}
	d.mu.RUnlock()
	return slices.Clone(cmds)
}

// noteCommands keeps the commands an agent announced and tells the apps when
// they changed.
func (d *Driver) noteCommands(providerInstanceID, backend string, announced []protocol.AvailableCommand) {
	cmds := make([]agentproto.ProviderSlashCommand, 0, len(announced))
	for _, cmd := range announced {
		cmds = append(cmds, agentproto.ProviderSlashCommand{
			Name:         cmd.Name,
			Description:  cmd.Description,
			ArgumentHint: cmd.InputHint,
		})
	}
	key := "acp:" + backend
	d.mu.Lock()
	changed := !slices.Equal(d.discoveredCommands[key], cmds)
	d.discoveredCommands[providerInstanceID] = cmds
	d.discoveredCommands[key] = cmds
	d.mu.Unlock()
	if changed && d.svc != nil {
		d.svc.PublishExternalProviderStatus(backend)
	}
}

func (s *Session) currentMCPServersLocked() []any {
	servers := s.projectServersLocked()
	if s.client != nil && s.client.SupportsHTTPMCP() {
		if httpSrv, ok := BuildKongHTTPMCPServer(s.kongTools.url, s.kongTools.token); ok {
			return append(servers, httpSrv)
		}
	}
	srv, ok := BuildKongMCPBridgeServer(s.driver.kongExe, s.kongTools.url, s.kongTools.token)
	if !ok {
		return servers
	}
	return append(servers, srv)
}

func (s *Session) applyConfigOptionsLocked(opts []protocol.ConfigOption) {
	if len(opts) == 0 {
		return
	}
	s.configOptions = append([]protocol.ConfigOption(nil), opts...)
	ids := protocol.ResolveConfigIDs(opts)
	if ids.ModelConfigID != "" {
		s.modelConfigID = ids.ModelConfigID
	}
	if s.model == "" && ids.DefaultModel != "" {
		s.model = ids.DefaultModel
	}
	if ids.EffortConfigID != "" {
		s.effortConfigID = ids.EffortConfigID
	}
	if s.effort == "" && ids.DefaultEffort != "" {
		s.effort = ids.DefaultEffort
	}
	if ids.ServiceTierConfigID != "" {
		s.tierConfigID = ids.ServiceTierConfigID
	}
}

// SwitchModelInSession hot-switches model and/or reasoning effort inside the live ACP session.
func (s *Session) SwitchModelInSession(ctx context.Context, model, effort, serviceTier string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return errors.New("acp session closed")
	}
	nativeID := s.nativeThreadID
	modelConfigID := s.modelConfigID
	effortConfigID := s.effortConfigID
	tierConfigID := s.tierConfigID
	client := s.client
	s.mu.Unlock()

	if trimmedModel := strings.TrimSpace(model); trimmedModel != "" {
		res, err := client.SetModel(ctx, nativeID, trimmedModel, modelConfigID)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.model = trimmedModel
		s.applyConfigOptionsLocked(res.ConfigOptions)
		if s.effortConfigID != "" {
			effortConfigID = s.effortConfigID
		}
		s.mu.Unlock()
	}

	if trimmedEffort := strings.TrimSpace(effort); trimmedEffort != "" {
		cfgID := effortConfigID
		if cfgID == "" {
			cfgID = "reasoning_effort"
		}
		res, err := client.SetConfigOption(ctx, nativeID, cfgID, trimmedEffort)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.effort = trimmedEffort
		s.applyConfigOptionsLocked(res.ConfigOptions)
		s.mu.Unlock()
	}

	if trimmedTier := strings.TrimSpace(serviceTier); trimmedTier != "" {
		if tierConfigID != "" {
			_, _ = client.SetConfigOption(ctx, nativeID, tierConfigID, trimmedTier)
		}
		s.mu.Lock()
		s.serviceTier = trimmedTier
		s.mu.Unlock()
	}
	return nil
}

// AttachMCP updates the Kong MCP bridge configuration dynamically via `session/set_mcp_servers`.
func (s *Session) AttachMCP(ctx context.Context, endpointURL, bearerToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return errors.New("acp session closed")
	}
	s.kongTools = toolsEndpoint{url: strings.TrimSpace(endpointURL), token: strings.TrimSpace(bearerToken)}
	servers := s.currentMCPServersLocked()
	nativeID := s.nativeThreadID
	client := s.client
	s.mu.Unlock()

	err := client.SetMCPServers(ctx, nativeID, servers)
	if err != nil && protocol.IsMethodNotFound(err) {
		if len(servers) > 0 {
			return agentsvc.ErrDynamicMCPNotSupported
		}
		return nil
	}
	return err
}
