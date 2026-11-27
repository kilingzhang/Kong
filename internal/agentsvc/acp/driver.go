//go:build !ios && !android

package acp

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	_ agentsvc.ProviderDriver  = (*Driver)(nil)
	_ agentsvc.ProviderSession = (*Session)(nil)
)

// Options configures the standard ACP stdio JSON-RPC ProviderDriver covering
// agy/antigravity, kimi, grok, opencode, and pi.
type Options struct {
	// Service optionally backs local history hydration and session forking through HistoryProvider / SessionForkDriver.
	Service *agentsvc.Service
	// KongExecutable overrides the path to the `kong` binary used for `kong __internal mcp-bridge`.
	KongExecutable string
	ClientVersion  string
	// Backends optionally overrides executable path, args, or env per backend slug.
	Backends map[string]BackendConfig
	// ResolveExecutablePath dynamically resolves a managed/custom executable path for an ACP backend
	// (e.g. from Service.ResolveExternalCLIBinaryPath) when no static Backends override is set.
	ResolveExecutablePath func(ctx context.Context, backend string) string
	// TransportFactory overrides subprocess spawning in unit tests.
	TransportFactory TransportFactory
	// ModelCatalogProvider optionally supplies discovered models for an ACP backend instance.
	// If nil or returning ErrUnsupportedCapability, Driver.ListModels returns agentsvc.ErrUnsupportedCapability.
	ModelCatalogProvider func(ctx context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error)
	// SkillCatalogProvider optionally supplies discovered skills for cwd.
	// If nil or returning ErrUnsupportedCapability, Driver.ListSkills returns agentsvc.ErrUnsupportedCapability.
	SkillCatalogProvider func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	// IdleTimeout overrides the idle subprocess reaping timeout (default 30m, matching T3 Code).
	IdleTimeout time.Duration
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
	modelCatalog func(ctx context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error)
	skillCatalog func(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error)
	idleTimeout  time.Duration

	mu                 sync.RWMutex
	closed             bool
	sessions           map[*Session]struct{}
	discoveredModel    map[string][]agentsvc.ModelOption
	discoveredCommands map[string][]string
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
	return &Driver{
		svc:                opts.Service,
		kongExe:            strings.TrimSpace(opts.KongExecutable),
		clientVer:          strings.TrimSpace(opts.ClientVersion),
		backends:           backends,
		resolveExe:         opts.ResolveExecutablePath,
		factory:            opts.TransportFactory,
		modelCatalog:       opts.ModelCatalogProvider,
		skillCatalog:       opts.SkillCatalogProvider,
		idleTimeout:        idleTimeout,
		sessions:           make(map[*Session]struct{}),
		discoveredModel:    make(map[string][]agentsvc.ModelOption),
		discoveredCommands: make(map[string][]string),
	}
}

// Name returns `"acp"`.
func (d *Driver) Name() string {
	return agentsvc.DriverACP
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

	return SpawnSpec{
		Backend:        backend,
		ExecutablePath: base.ExecutablePath,
		Args:           base.Args,
		Dir:            strings.TrimSpace(cfg.Cwd),
		Env:            base.Env,
	}, backend, nil
}

// OpenSession launches an ACP stdio session for agy, kimi, grok, opencode, or pi,
// attaches Kong's MCP endpoint via `kong __internal mcp-bridge` when configured, and
// opens, resumes, or forks the native ACP session.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return nil, errors.New("acp driver closed")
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
	mode := agentsvc.NormalizeRuntimeMode(cfg.RuntimeMode)

	s := &Session{
		driver:                d,
		backend:               backend,
		sessionID:             cfg.SessionID,
		providerInstanceID:    instID,
		serverID:              strings.TrimSpace(cfg.ServerID),
		cwd:                   strings.TrimSpace(cfg.Cwd),
		runtimeMode:           mode,
		model:                 strings.TrimSpace(cfg.Profile.Model),
		effort:                strings.TrimSpace(cfg.Profile.Effort),
		serviceTier:           strings.TrimSpace(cfg.Profile.ServiceTier),
		mcpEndpointURL:        strings.TrimSpace(cfg.MCPEndpointURL),
		mcpBearerToken:        strings.TrimSpace(cfg.MCPBearerToken),
		defaultDeveloperInstr: strings.TrimSpace(cfg.DeveloperInstructions),
		delegatedTaskWillWake: cfg.DelegatedTaskWillWake,
		onEvent:               cfg.OnEvent,
		onStep:                cfg.OnStep,
		onApproval:            cfg.OnApproval,
		alive:                 true,
	}

	client, err := startRPCClient(ctx, clientOptions{
		Spec:            spec,
		SessionID:       cfg.SessionID,
		ResourceEvent:   cfg.ResourceEvent,
		ClientVersion:   d.clientVer,
		Factory:         d.factory,
		OnSessionUpdate: s.handleSessionUpdate,
		OnPermission:    s.handlePermissionRequest,
		OnElicitation:   s.handleElicitationRequest,
		OnDisconnected:  s.handleDisconnected,
	})
	if err != nil {
		return nil, err
	}
	s.client = client

	mcpServers := s.currentMCPServersLocked()

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	res, err := d.openACPThread(rpcCtx, cfg, s, client, mcpServers)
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

func (d *Driver) openACPThread(rpcCtx context.Context, cfg agentsvc.ProviderSessionConfig, s *Session, client *rpcClient, mcpServers []any) (sessionResult, error) {
	var res sessionResult
	var err error
	switch {
	case strings.TrimSpace(cfg.ForkFromNativeThreadID) != "":
		if !client.SupportsFork() {
			_ = client.Close()
			return sessionResult{}, fmt.Errorf("ACP (%s) did not negotiate session/fork: %w", s.backend, agentsvc.ErrUnsupportedCapability)
		}
		if strings.TrimSpace(cfg.ResumeAtTurnID) != "" {
			_ = client.Close()
			return sessionResult{}, fmt.Errorf("ACP (%s) session/fork can only fork the current session head: %w", s.backend, agentsvc.ErrUnsupportedCapability)
		}
		params := map[string]any{
			"sessionId":  strings.TrimSpace(cfg.ForkFromNativeThreadID),
			"cwd":        s.cwd,
			"mcpServers": mcpServers,
		}
		err = client.Call(rpcCtx, "session/fork", params, &res)
		if err != nil && isMethodNotFound(err) {
			err = fmt.Errorf("ACP (%s) session/fork unsupported: %w", s.backend, agentsvc.ErrUnsupportedCapability)
		}

	case strings.TrimSpace(cfg.ResumeNativeThreadID) != "":
		method := "session/resume"
		if client.initRes.AgentCapabilities.SessionCapabilities.Resume == nil && client.initRes.AgentCapabilities.LoadSession {
			method = "session/load"
		}
		params := map[string]any{
			"sessionId":  strings.TrimSpace(cfg.ResumeNativeThreadID),
			"cwd":        s.cwd,
			"mcpServers": mcpServers,
		}
		err = client.Call(rpcCtx, method, params, &res)
		if err == nil && strings.TrimSpace(res.SessionID) == "" {
			res.SessionID = strings.TrimSpace(cfg.ResumeNativeThreadID)
		}

	default:
		params := map[string]any{
			"cwd":        s.cwd,
			"mcpServers": mcpServers,
		}
		err = client.Call(rpcCtx, "session/new", params, &res)
	}
	if err != nil {
		_ = client.Close()
		return sessionResult{}, fmt.Errorf("ACP (%s) open session failed: %w", s.backend, err)
	}
	if strings.TrimSpace(res.SessionID) == "" {
		_ = client.Close()
		return sessionResult{}, fmt.Errorf("ACP (%s) returned empty sessionId", s.backend)
	}
	return res, nil
}

func (d *Driver) configureOpenedACPSession(ctx, rpcCtx context.Context, cfg agentsvc.ProviderSessionConfig, s *Session, client *rpcClient, res sessionResult) error {
	reqModel := strings.TrimSpace(cfg.Profile.Model)
	reqEffort := strings.TrimSpace(cfg.Profile.Effort)

	s.mu.Lock()
	s.nativeThreadID = strings.TrimSpace(res.SessionID)
	s.applyConfigOptionsLocked(res.ConfigOptions)
	serverModel := s.model
	serverEffort := s.effort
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

	// Cache any advertised models from session metadata for subsequent ListModels queries.
	if models := extractModelsFromSessionResult(res); len(models) > 0 {
		d.mu.Lock()
		d.discoveredModel[s.providerInstanceID] = models
		d.discoveredModel["acp:"+s.backend] = models
		d.mu.Unlock()
	}

	// Align backend permission/interaction mode with Kong's RuntimeMode via session/set_mode when advertised.
	if targetMode := pickACPModeForRuntime(availModes, s.runtimeMode); targetMode != "" && !strings.EqualFold(targetMode, s.CurrentMode()) {
		if err := client.Call(rpcCtx, "session/set_mode", map[string]any{
			"sessionId": strings.TrimSpace(res.SessionID),
			"modeId":    targetMode,
		}, nil); err == nil {
			s.mu.Lock()
			s.currentMode = targetMode
			s.mu.Unlock()
		}
	}

	// Apply requested initial model / effort only when explicitly requested and different from server defaults.
	needModel := reqModel != "" && reqModel != serverModel
	needEffort := reqEffort != "" && reqEffort != serverEffort
	if needModel || needEffort {
		applyModel := ""
		if needModel {
			applyModel = reqModel
		}
		applyEffort := ""
		if needEffort {
			applyEffort = reqEffort
		}
		if err := s.SwitchModelInSession(ctx, applyModel, applyEffort, s.serviceTier); err != nil && !isMethodNotFound(err) {
			_ = s.Close()
			return err
		}
	}
	return nil
}

// ListModels returns discovered models for providerInstanceID or agentsvc.ErrUnsupportedCapability
// when the ACP backend does not expose a model catalog (never fabricating an empty list).
func (d *Driver) ListModels(ctx context.Context, providerInstanceID string) ([]agentsvc.ModelOption, error) {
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
		out := make([]agentsvc.ModelOption, len(models))
		copy(out, models)
		return out, nil
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// ListSkills returns skills from an injected catalog provider, or agentsvc.ErrUnsupportedCapability
// when the ACP binary lacks skill catalog listing.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error) {
	if d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	return nil, agentsvc.ErrUnsupportedCapability
}

// Close closes all open ACP sessions managed by d.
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

// Session implements agentsvc.ProviderSession for one ACP stdio session.
type Session struct {
	driver             *Driver
	backend            string
	client             *rpcClient
	sessionID          string
	providerInstanceID string
	serverID           string
	cwd                string
	runtimeMode        string

	onEvent               func(agentsvc.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentsvc.RequestDecision, error)
	delegatedTaskWillWake func() bool

	mu                      sync.Mutex
	nativeThreadID          string
	model                   string
	effort                  string
	serviceTier             string
	currentMode             string
	mcpEndpointURL          string
	mcpBearerToken          string
	defaultDeveloperInstr   string
	deliveredDeveloperInstr string
	configOptions           []configOption
	modelConfigID           string
	effortConfigID          string
	tierConfigID            string
	alive                   bool
	idleTimer               *time.Timer
	activeTurnID            string
	activeTurnCancel        context.CancelFunc
	activeTurnDone          chan struct{}
	itemSeq                 int64
	stream                  agentsvc.TextStreamState
	inFlightTools           map[string]inFlightACPTool
	lastContextWindow       int64
	lastUsedTokens          int64
	cumUsage                agentsvc.TokenUsageSnapshot
	turnHasUsageUpdate      bool
	turnUsageUpdateSnap     agentsvc.TokenUsageSnapshot
	turnSawCompaction       bool
}

type inFlightACPTool struct {
	ItemKind    string
	StepKind    agentsvc.StepKind
	ToolName    string
	Command     string
	Cwd         string
	Started     bool
	StartedAtMs int64
}

func (s *Session) Driver() string { return agentsvc.DriverACP }

func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }

func (s *Session) ServerID() string { return s.serverID }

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
	if !s.alive || s.activeTurnID != "" || s.client == nil || s.driver == nil || s.driver.idleTimeout <= 0 {
		return
	}
	s.idleTimer = time.AfterFunc(s.driver.idleTimeout, s.onIdleTimeout)
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if !s.alive || s.activeTurnID != "" || s.client == nil {
		s.idleTimer = nil
		s.mu.Unlock()
		return
	}
	guard := s.delegatedTaskWillWake
	s.mu.Unlock()

	// Match T3 Code ProviderSessionManager's delegatedTaskWillWake guard.
	if guard != nil && guard() {
		s.armIdleTimer()
		return
	}
	_ = s.Close()
}

// ListSlashCommands returns cached slash commands advertised via `available_commands_update`.
func (d *Driver) ListSlashCommands(providerInstanceID string) []string {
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

func (s *Session) currentMCPServersLocked() []any {
	if s.client != nil && s.client.initRes.AgentCapabilities.MCPCapabilities.HTTP {
		if httpSrv, ok := BuildKongHTTPMCPServer(s.mcpEndpointURL, s.mcpBearerToken); ok {
			return []any{httpSrv}
		}
	}
	srv, ok := BuildKongMCPBridgeServer(s.driver.kongExe, s.mcpEndpointURL, s.mcpBearerToken)
	if !ok {
		return []any{}
	}
	return []any{srv}
}

func pickACPModeForRuntime(available []string, runtimeMode string) string {
	if len(available) == 0 {
		return ""
	}
	var prefs []string
	switch agentsvc.NormalizeRuntimeMode(runtimeMode) {
	case agentsvc.RuntimeModeFullAccess:
		prefs = []string{"yolo", "full-access", "full_access", "always-approve", "always_approve", "bypasspermissions", "bypass", "agent", "code"}
	case agentsvc.RuntimeModeReadOnly:
		prefs = []string{"plan", "ask", "read-only", "read_only", "readonly"}
	default:
		prefs = []string{"workspace-write", "workspace_write", "default", "normal", "edit"}
	}
	for _, want := range prefs {
		for _, avail := range available {
			if strings.EqualFold(strings.TrimSpace(avail), want) {
				return strings.TrimSpace(avail)
			}
		}
	}
	return ""
}

func (s *Session) applyConfigOptionsLocked(opts []configOption) {
	if len(opts) == 0 {
		return
	}
	s.configOptions = append([]configOption(nil), opts...)
	for _, opt := range opts {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		switch {
		case cat == "model" || id == "model" || id == "model_id":
			s.modelConfigID = opt.ID
			if s.model == "" && strings.TrimSpace(opt.CurrentValue) != "" {
				s.model = strings.TrimSpace(opt.CurrentValue)
			}
		case cat == "thought_level" || cat == "reasoning" || cat == "thinking" ||
			id == "reasoning_effort" || id == "effort" || id == "thought_level":
			s.effortConfigID = opt.ID
			if s.effort == "" && strings.TrimSpace(opt.CurrentValue) != "" {
				s.effort = strings.TrimSpace(opt.CurrentValue)
			}
		case cat == "service_tier" || id == "service_tier":
			s.tierConfigID = opt.ID
		}
	}
}

// SwitchModelInSession hot-switches model and/or reasoning effort inside the live ACP session
// using standard `session/set_model` and `session/set_config_option` without restarting the process.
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

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	if trimmedModel := strings.TrimSpace(model); trimmedModel != "" {
		var res setConfigResult
		err := client.Call(rpcCtx, "session/set_model", map[string]any{
			"sessionId": nativeID,
			"modelId":   trimmedModel,
		}, &res)
		if err != nil && isMethodNotFound(err) && modelConfigID != "" {
			err = client.Call(rpcCtx, "session/set_config_option", map[string]any{
				"sessionId": nativeID,
				"configId":  modelConfigID,
				"value":     trimmedModel,
			}, &res)
		}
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
		var res setConfigResult
		if err := client.Call(rpcCtx, "session/set_config_option", map[string]any{
			"sessionId": nativeID,
			"configId":  cfgID,
			"value":     trimmedEffort,
		}, &res); err != nil {
			return err
		}
		s.mu.Lock()
		s.effort = trimmedEffort
		s.applyConfigOptionsLocked(res.ConfigOptions)
		s.mu.Unlock()
	}

	if trimmedTier := strings.TrimSpace(serviceTier); trimmedTier != "" {
		if tierConfigID != "" {
			var res setConfigResult
			_ = client.Call(rpcCtx, "session/set_config_option", map[string]any{
				"sessionId": nativeID,
				"configId":  tierConfigID,
				"value":     trimmedTier,
			}, &res)
		}
		s.mu.Lock()
		s.serviceTier = trimmedTier
		s.mu.Unlock()
	}
	return nil
}

// AttachMCP updates the Kong MCP bridge configuration (`kong __internal mcp-bridge --endpoint <url> --token-env KONG_MCP_TOKEN`)
// and attempts dynamic update on the ACP server when supported.
func (s *Session) AttachMCP(ctx context.Context, endpointURL, bearerToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return errors.New("acp session closed")
	}
	s.mcpEndpointURL = strings.TrimSpace(endpointURL)
	s.mcpBearerToken = strings.TrimSpace(bearerToken)
	servers := s.currentMCPServersLocked()
	nativeID := s.nativeThreadID
	client := s.client
	s.mu.Unlock()

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	err := client.Call(rpcCtx, "session/set_mcp_servers", map[string]any{
		"sessionId":  nativeID,
		"mcpServers": servers,
	}, nil)
	if err != nil && isMethodNotFound(err) {
		if len(servers) > 0 {
			return agentsvc.ErrDynamicMCPNotSupported
		}
		return nil
	}
	return err
}
