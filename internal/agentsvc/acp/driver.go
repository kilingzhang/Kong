//go:build !ios && !android

package acp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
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

// Options configures the standard ACP stdio JSON-RPC ProviderDriver covering
// agy/antigravity, kimi, grok, opencode, and pi.
type Options struct {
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

// UsesSharedAntigravityRuntime signals agentsvc.Service that production acp:antigravity
// turns should run through Service's dedicated Antigravity ACP runtime (managed/custom agy
// binary resolution, isolated GEMINI_HOME/settings.json, OAuth/keyring auth, and wire parity).
// Other ACP backends and tests injecting a TransportFactory still run through Driver.
func (d *Driver) UsesSharedAntigravityRuntime() bool {
	return d != nil && d.factory == nil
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
		driver:             d,
		backend:            backend,
		sessionID:          cfg.SessionID,
		providerInstanceID: instID,
		serverID:           strings.TrimSpace(cfg.ServerID),
		cwd:                strings.TrimSpace(cfg.Cwd),
		runtimeMode:        mode,
		model:              strings.TrimSpace(cfg.Profile.Model),
		effort:             strings.TrimSpace(cfg.Profile.Effort),
		serviceTier:        strings.TrimSpace(cfg.Profile.ServiceTier),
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

	var res sessionResult
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	switch {
	case strings.TrimSpace(cfg.ForkFromNativeThreadID) != "":
		if !client.SupportsFork() {
			_ = client.Close()
			return nil, fmt.Errorf("ACP (%s) did not negotiate session/fork: %w", backend, agentsvc.ErrUnsupportedCapability)
		}
		if strings.TrimSpace(cfg.ResumeAtTurnID) != "" {
			_ = client.Close()
			return nil, fmt.Errorf("ACP (%s) session/fork can only fork the current session head: %w", backend, agentsvc.ErrUnsupportedCapability)
		}
		params := map[string]any{
			"sessionId":  strings.TrimSpace(cfg.ForkFromNativeThreadID),
			"cwd":        s.cwd,
			"mcpServers": mcpServers,
		}
		err = client.Call(rpcCtx, "session/fork", params, &res)
		if err != nil && isMethodNotFound(err) {
			err = fmt.Errorf("ACP (%s) session/fork unsupported: %w", backend, agentsvc.ErrUnsupportedCapability)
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
		return nil, fmt.Errorf("ACP (%s) open session failed: %w", backend, err)
	}
	if strings.TrimSpace(res.SessionID) == "" {
		_ = client.Close()
		return nil, fmt.Errorf("ACP (%s) returned empty sessionId", backend)
	}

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
		d.discoveredModel[instID] = models
		d.discoveredModel["acp:"+backend] = models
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
			return nil, err
		}
	}

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()
	s.armIdleTimer()
	return s, nil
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
	turnSeq          atomic.Int64
	activeTurnID     string
	activeTurnCancel context.CancelFunc
	activeTurnDone   chan struct{}
	itemSeq           int64
	curStreamKind     string
	curStreamID       string
	curStreamText     string
	curStreamStartMs  int64
	inFlightTools     map[string]inFlightACPTool
	lastContextWindow int64
	lastUsedTokens    int64
	cumUsage          agentsvc.TokenUsageSnapshot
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

func (s *Session) Driver() string             { return agentsvc.DriverACP }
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

// StartTurn sends an ACP `session/prompt` request and streams updates via OnEvent/OnStep.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("acp session already has an active turn")
	}
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	s.mu.Unlock()

	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	needModel := wantModel != "" && wantModel != curModel
	needEffort := wantEffort != "" && wantEffort != curEffort
	needTier := wantTier != "" && wantTier != curTier
	if needModel || needEffort || needTier {
		applyModel, applyEffort, applyTier := "", "", ""
		if needModel {
			applyModel = wantModel
		}
		if needEffort {
			applyEffort = wantEffort
		}
		if needTier {
			applyTier = wantTier
		}
		if err := s.SwitchModelInSession(ctx, applyModel, applyEffort, applyTier); err != nil {
			return "", err
		}
	}

	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	if s.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("acp session already has an active turn")
	}
	turnID := strings.TrimSpace(req.TurnIDHint)
	if turnID == "" {
		turnID = fmt.Sprintf("acp-turn-%d", s.turnSeq.Add(1))
	}
	nativeID := s.nativeThreadID
	client := s.client
	turnCtx, turnCancel := context.WithCancel(context.Background())
	turnDone := make(chan struct{})
	s.stopIdleTimerLocked()
	s.activeTurnID = turnID
	s.activeTurnCancel = turnCancel
	s.activeTurnDone = turnDone
	s.curStreamKind = ""
	s.curStreamID = ""
	s.curStreamText = ""
	s.inFlightTools = make(map[string]inFlightACPTool)
	devInstr := strings.TrimSpace(req.DeveloperInstr)
	if devInstr == "" {
		devInstr = s.defaultDeveloperInstr
	}
	includeDevInstr := ""
	if devInstr != "" && !strings.HasPrefix(strings.TrimLeft(req.Prompt, " \t\r\n"), "/") && devInstr != s.deliveredDeveloperInstr {
		includeDevInstr = devInstr
		s.deliveredDeveloperInstr = devInstr
	}
	s.mu.Unlock()

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})

	caps := acpPromptCaps{
		Image:           client.initRes.AgentCapabilities.PromptCapabilities.Image,
		Audio:           client.initRes.AgentCapabilities.PromptCapabilities.Audio,
		EmbeddedContext: client.initRes.AgentCapabilities.PromptCapabilities.EmbeddedContext,
	}
	blocks := buildACPPromptBlocks(req, includeDevInstr, caps)
	sentCh := make(chan error, 1)

	go func() {
		defer func() {
			turnCancel()
			s.mu.Lock()
			if s.activeTurnID == turnID {
				s.activeTurnID = ""
				s.activeTurnCancel = nil
				s.activeTurnDone = nil
				s.inFlightTools = nil
			}
			s.mu.Unlock()
			close(turnDone)
			s.armIdleTimer()
		}()

		var res promptResult
		sent := false
		err := client.callWithSentHook(turnCtx, "session/prompt", map[string]any{
			"sessionId": nativeID,
			"prompt":    blocks,
		}, &res, func() {
			sent = true
			sentCh <- nil
		})
		if !sent {
			sentCh <- err
		}

		// Ensure all session/update notifications queued before session/prompt returned
		// have been delivered to OnEvent before closing the open item and completing the turn.
		client.DrainNotifications()

		// Close any open streaming thought/assistant item before emitting turn_completed.
		s.flushOpenStreamItem(nativeID, turnID)

		if res.Usage != nil && (res.Usage.InputTokens > 0 || res.Usage.OutputTokens > 0 || res.Usage.CachedReadTokens > 0 || res.Usage.TotalTokens > 0) {
			s.recordPromptUsage(nativeID, turnID, res.Usage)
		}

		status := "completed"
		errText := ""
		if err != nil {
			if errors.Is(err, context.Canceled) {
				status = "interrupted"
			} else {
				status = "failed"
				errText = err.Error()
			}
		} else if strings.EqualFold(strings.TrimSpace(res.StopReason), "cancelled") {
			status = "interrupted"
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "turn_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			Status:    status,
			Error:     errText,
		})
	}()

	select {
	case sendErr := <-sentCh:
		if sendErr != nil {
			return "", sendErr
		}
		return turnID, nil
	case <-ctx.Done():
		_ = s.InterruptTurn(context.Background(), turnID)
		return "", ctx.Err()
	}
}

// SteerTurn interrupts an in-flight turn (if any) via `session/cancel` and starts the steered prompt.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.mu.Lock()
	hasActive := s.activeTurnID != ""
	activeID := s.activeTurnID
	doneCh := s.activeTurnDone
	s.mu.Unlock()

	if !hasActive {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}
	_ = s.InterruptTurn(ctx, activeID)
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	turnID, err := s.StartTurn(ctx, req)
	return turnID, err == nil, err
}

// InterruptTurn sends an ACP `session/cancel` notification and cancels the active turn context.
func (s *Session) InterruptTurn(_ context.Context, _ string) error {
	s.mu.Lock()
	client := s.client
	nativeID := s.nativeThreadID
	cancel := s.activeTurnCancel
	s.mu.Unlock()

	var notifyErr error
	if client != nil && nativeID != "" {
		notifyErr = client.Notify("session/cancel", map[string]any{"sessionId": nativeID})
	}
	if cancel != nil {
		cancel()
	}
	return notifyErr
}

// ForkSession invokes ACP `session/fork`, returning agentsvc.ErrUnsupportedCapability if unsupported
// or when the backend did not negotiate sessionCapabilities.fork.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive || s.client == nil {
		s.mu.Unlock()
		return "", errors.New("acp session closed")
	}
	client := s.client
	if !client.SupportsFork() {
		s.mu.Unlock()
		return "", agentsvc.ErrUnsupportedCapability
	}
	// Match T3 Code AcpAdapterV2.forkThread: standard ACP session/fork only forks the current session head.
	if strings.TrimSpace(opts.LastTurnID) != "" {
		s.mu.Unlock()
		return "", agentsvc.ErrUnsupportedCapability
	}
	srcID := strings.TrimSpace(opts.SourceNativeThreadID)
	if srcID == "" {
		srcID = s.nativeThreadID
	}
	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = s.cwd
	}
	servers := s.currentMCPServersLocked()
	s.mu.Unlock()

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	var res sessionResult
	err := client.Call(rpcCtx, "session/fork", map[string]any{
		"sessionId":  srcID,
		"cwd":        cwd,
		"mcpServers": servers,
	}, &res)
	if err != nil {
		if isMethodNotFound(err) {
			return "", agentsvc.ErrUnsupportedCapability
		}
		return "", err
	}
	return strings.TrimSpace(res.SessionID), nil
}

// Close closes the ACP session and terminates its subprocess group cleanly.
func (s *Session) Close() error {
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return nil
	}
	s.alive = false
	s.stopIdleTimerLocked()
	client := s.client
	nativeID := s.nativeThreadID
	cancel := s.activeTurnCancel
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if client != nil && nativeID != "" && client.Alive() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.Call(closeCtx, "session/close", map[string]any{"sessionId": nativeID}, nil)
		closeCancel()
	}

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	if client != nil {
		return client.Close()
	}
	return nil
}

func (s *Session) handleDisconnected(_ error) {
	s.mu.Lock()
	s.alive = false
	s.stopIdleTimerLocked()
	cancel := s.activeTurnCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Session) handleElicitationRequest(ctx context.Context, req elicitationRequest) (any, error) {
	if s.onApproval == nil {
		return map[string]any{"action": "decline"}, nil
	}
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()

	qID := strings.TrimSpace(req.ElicitationID)
	if qID == "" {
		qID = "elicitation-1"
	}
	promptMsg := strings.TrimSpace(req.Message)
	if u := strings.TrimSpace(req.URL); u != "" {
		if promptMsg != "" {
			promptMsg = promptMsg + "\n" + u
		} else {
			promptMsg = u
		}
	}
	if promptMsg == "" {
		promptMsg = "Additional input requested"
	}

	questions := buildElicitationQuestions(qID, promptMsg, req.RequestedSchema)
	argsRaw, _ := json.Marshal(map[string]any{"questions": questions})

	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:   qID,
		TurnID:      turnID,
		ItemID:      qID,
		Kind:        agentsvc.PendingRequestUserInput,
		ToolName:    "Elicitation",
		Cwd:         s.cwd,
		Arguments:   argsRaw,
		IsUserInput: true,
	})
	if err != nil {
		return map[string]any{"action": "cancel"}, nil
	}
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	switch action {
	case "decline", "deny", "reject":
		return map[string]any{"action": "decline"}, nil
	case "cancel":
		return map[string]any{"action": "cancel"}, nil
	}
	content := make(map[string]any, len(dec.Answers))
	for k, vals := range dec.Answers {
		if len(vals) == 1 {
			content[k] = vals[0]
		} else if len(vals) > 1 {
			content[k] = vals
		}
	}
	return map[string]any{
		"action":  "accept",
		"content": content,
	}, nil
}

func buildElicitationQuestions(defaultID, message string, schemaRaw json.RawMessage) []map[string]any {
	var schema struct {
		Properties map[string]struct {
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	if len(schemaRaw) > 0 && json.Unmarshal(schemaRaw, &schema) == nil && len(schema.Properties) > 0 {
		keys := make([]string, 0, len(schema.Properties))
		for k := range schema.Properties {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			prop := schema.Properties[k]
			header := strings.TrimSpace(prop.Title)
			if header == "" {
				header = k
			}
			qText := strings.TrimSpace(prop.Description)
			if qText == "" {
				qText = message
			}
			opts := make([]map[string]string, 0, len(prop.Enum))
			for _, v := range prop.Enum {
				opts = append(opts, map[string]string{"label": v})
			}
			out = append(out, map[string]any{
				"id":       k,
				"header":   header,
				"question": qText,
				"options":  opts,
			})
		}
		return out
	}
	return []map[string]any{{
		"id":       defaultID,
		"header":   "Input",
		"question": message,
		"options":  []map[string]string{},
	}}
}

func (s *Session) handlePermissionRequest(ctx context.Context, req permissionRequest) (any, error) {
	toolName := strings.TrimSpace(req.ToolCall.Title)
	if toolName == "" {
		toolName = strings.TrimSpace(req.ToolCall.Kind)
	}
	isUserInput := strings.EqualFold(toolName, "AskUserQuestion") || strings.EqualFold(req.ToolCall.Kind, "user_input")

	kind := agentsvc.PendingRequestCommandExecution
	switch strings.ToLower(strings.TrimSpace(req.ToolCall.Kind)) {
	case "edit", "write", "file_change":
		kind = agentsvc.PendingRequestFileChange
	case "user_input":
		kind = agentsvc.PendingRequestUserInput
	}
	if isUserInput {
		kind = agentsvc.PendingRequestUserInput
	}

	if s.onApproval != nil {
		s.mu.Lock()
		turnID := s.activeTurnID
		s.mu.Unlock()

		dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
			RequestID:   req.ToolCall.ToolCallID,
			TurnID:      turnID,
			ItemID:      req.ToolCall.ToolCallID,
			Kind:        kind,
			ToolName:    toolName,
			Cwd:         s.cwd,
			Arguments:   req.ToolCall.RawInput,
			IsUserInput: isUserInput,
		})
		if err != nil {
			return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
		}
		return mapDecisionToACPPermission(dec, req.Options), nil
	}

	if s.runtimeMode == agentsvc.RuntimeModeFullAccess && !isUserInput {
		if optID := pickACPOptionByKind(req.Options, "allow_always", "allow_once"); optID != "" {
			return map[string]any{
				"outcome": map[string]any{
					"outcome":  "selected",
					"optionId": optID,
				},
			}, nil
		}
	}
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
}

func mapDecisionToACPPermission(dec agentsvc.RequestDecision, options []permissionOption) map[string]any {
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	wrap := func(outcome map[string]any) map[string]any {
		res := map[string]any{"outcome": outcome}
		if len(dec.Answers) > 0 {
			res["_meta"] = map[string]any{"answers": dec.Answers}
		}
		return res
	}
	switch action {
	case "allow", "accept", "approve", "allow_once", "answered":
		if optID := pickACPOptionByKind(options, "allow_once", "allow_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
		if len(dec.Answers) > 0 && len(options) > 0 && strings.TrimSpace(options[0].OptionID) != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": strings.TrimSpace(options[0].OptionID)})
		}
	case "allow_session", "accept_session", "allow_always":
		if optID := pickACPOptionByKind(options, "allow_always", "allow_once"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
	case "deny", "decline", "reject":
		if optID := pickACPOptionByKind(options, "reject_once", "reject_always"); optID != "" {
			return wrap(map[string]any{"outcome": "selected", "optionId": optID})
		}
	}
	return wrap(map[string]any{"outcome": "cancelled"})
}

func pickACPOptionByKind(options []permissionOption, kinds ...string) string {
	for _, want := range kinds {
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), want) && strings.TrimSpace(opt.OptionID) != "" {
				return opt.OptionID
			}
		}
	}
	return ""
}

func (s *Session) handleSessionUpdate(notif sessionNotification) {
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(notif.Update, &head) != nil {
		return
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	nativeID := s.nativeThreadID
	s.mu.Unlock()

	switch head.SessionUpdate {
	case "agent_thought_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		s.streamTextChunk(nativeID, turnID, "thought", "reasoning_text_delta", chunk.Content.Text)

	case "agent_message_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		s.streamTextChunk(nativeID, turnID, "assistant", "agent_delta", chunk.Content.Text)

	case "tool_call", "tool_call_update":
		var tc struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			Status     string          `json:"status"`
			RawInput   json.RawMessage `json:"rawInput"`
			RawOutput  json.RawMessage `json:"rawOutput"`
		}
		if json.Unmarshal(notif.Update, &tc) != nil || strings.TrimSpace(tc.ToolCallID) == "" {
			return
		}
		s.flushOpenStreamItem(nativeID, turnID)
		toolCallID := strings.TrimSpace(tc.ToolCallID)
		status := strings.ToLower(strings.TrimSpace(tc.Status))
		isTerminal := status == "completed" || status == "failed" || status == "error"

		// Merge delta fields into cached per-ToolCallID metadata so sparse tool_call_update
		// frames never lose Kind, ToolName, Command, or Cwd from the initial tool_call frame.
		deltaCmd, deltaCwd := parseACPToolRawInput(tc.RawInput)
		s.mu.Lock()
		if s.inFlightTools == nil {
			s.inFlightTools = make(map[string]inFlightACPTool)
		}
		nowMs := time.Now().UnixMilli()
		meta, hasMeta := s.inFlightTools[toolCallID]
		if !hasMeta {
			meta = inFlightACPTool{
				ItemKind:    "mcp_tool",
				StepKind:    agentsvc.StepKindToolCall,
				Cwd:         s.cwd,
				StartedAtMs: nowMs,
			}
		} else if meta.StartedAtMs <= 0 {
			meta.StartedAtMs = nowMs
		}
		if rawKind := strings.TrimSpace(tc.Kind); rawKind != "" {
			switch strings.ToLower(rawKind) {
			case "execute", "command", "bash", "shell":
				meta.ItemKind = "command"
				meta.StepKind = agentsvc.StepKindCommand
			case "edit", "write", "file_change":
				meta.ItemKind = "file_change"
				meta.StepKind = agentsvc.StepKindFileChange
			}
		}
		if title := strings.TrimSpace(tc.Title); title != "" {
			meta.ToolName = title
		}
		if deltaCmd != "" {
			meta.Command = deltaCmd
		}
		if deltaCwd != "" {
			meta.Cwd = deltaCwd
		}
		if meta.Cwd == "" {
			meta.Cwd = s.cwd
		}
		if meta.StepKind == agentsvc.StepKindCommand && meta.Command == "" && meta.ToolName != "" {
			meta.Command = meta.ToolName
		}

		alreadyStarted := meta.Started
		if isTerminal {
			delete(s.inFlightTools, toolCallID)
		} else {
			meta.Started = true
			s.inFlightTools[toolCallID] = meta
		}
		s.mu.Unlock()

		output, stderrText, explicitExit := parseACPToolRawOutput(tc.RawOutput)
		var exitCode *int32
		var stderrTail string
		evType := "item_started"
		if isTerminal {
			evType = "item_completed"
			exitCode = explicitExit
			if meta.StepKind == agentsvc.StepKindCommand && exitCode == nil {
				code := int32(0)
				if status == "failed" || status == "error" {
					code = 1
				}
				exitCode = &code
			}
			if exitCode != nil && *exitCode != 0 && status == "completed" {
				status = "failed"
			}
			stderrTail = stderrText
			if stderrTail == "" && (status == "failed" || status == "error" || (exitCode != nil && *exitCode != 0)) {
				stderrTail = output
			}
			stderrTail = agentsvc.CapUTF8BytesTail(stderrTail, agentsvc.MaxHandoffCommandTailBytes)
		}

		var completedAtMs, durMs int64
		if isTerminal {
			completedAtMs = nowMs
			if meta.StartedAtMs > 0 && completedAtMs > meta.StartedAtMs {
				durMs = completedAtMs - meta.StartedAtMs
			}
		}
		item := &agentsvc.TurnItem{
			ID:            toolCallID,
			Kind:          meta.ItemKind,
			ToolName:      meta.ToolName,
			Command:       meta.Command,
			Cwd:           meta.Cwd,
			Output:        output,
			ExitCode:      exitCode,
			Status:        status,
			StartedAtMs:   meta.StartedAtMs,
			CompletedAtMs: completedAtMs,
			DurationMs:    durMs,
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:       evType,
			SessionID:  s.sessionID,
			ThreadID:   nativeID,
			TurnID:     turnID,
			ItemID:     toolCallID,
			Status:     status,
			DurationMs: durMs,
			Item:       item,
		})
		if isTerminal {
			s.emitStep(agentsvc.StepEvent{
				TurnID:     turnID,
				ItemID:     toolCallID,
				Kind:       meta.StepKind,
				ToolName:   meta.ToolName,
				Command:    meta.Command,
				Cwd:        meta.Cwd,
				ExitCode:   exitCode,
				StderrTail: stderrTail,
				Output:     output,
			})
		} else if !alreadyStarted {
			s.emitStep(agentsvc.StepEvent{
				TurnID:   turnID,
				ItemID:   toolCallID,
				Kind:     meta.StepKind,
				ToolName: meta.ToolName,
				Command:  meta.Command,
				Cwd:      meta.Cwd,
			})
		}

	case "usage_update":
		var u struct {
			Used              int64 `json:"used"`
			Size              int64 `json:"size"`
			UsedTokens        int64 `json:"usedTokens"`
			TotalTokens       int64 `json:"totalTokens"`
			InputTokens       int64 `json:"inputTokens"`
			OutTokens         int64 `json:"outputTokens"`
			CachedReadTokens  int64 `json:"cachedReadTokens"`
			CachedWriteTokens int64 `json:"cachedWriteTokens"`
			ThoughtTokens     int64 `json:"thoughtTokens"`
		}
		if json.Unmarshal(notif.Update, &u) != nil {
			return
		}
		used := u.Used
		if used <= 0 {
			used = u.UsedTokens
		}
		if used <= 0 {
			used = u.TotalTokens
		}
		hasBreakdown := u.InputTokens > 0 || u.OutTokens > 0 || u.CachedReadTokens > 0 || u.CachedWriteTokens > 0 || u.ThoughtTokens > 0
		var inTok, cachedTok, outTok, reasonTok int64
		if hasBreakdown {
			inTok, cachedTok, outTok, reasonTok, _ = normalizeACPPromptUsage(&promptUsage{
				InputTokens:       u.InputTokens,
				OutputTokens:      u.OutTokens,
				CachedReadTokens:  u.CachedReadTokens,
				CachedWriteTokens: u.CachedWriteTokens,
				ThoughtTokens:     u.ThoughtTokens,
				TotalTokens:       used,
			})
			if used <= 0 {
				used = inTok + outTok
			}
		}
		if used <= 0 && u.Size <= 0 {
			return
		}
		s.mu.Lock()
		if u.Size > 0 {
			s.lastContextWindow = u.Size
		}
		if used > 0 {
			s.lastUsedTokens = used
		}
		var ctxWin *int64
		if s.lastContextWindow > 0 {
			w := s.lastContextWindow
			ctxWin = &w
		}
		cum := s.cumUsage
		if cum.TotalTokens < used {
			cum.TotalTokens = used
		}
		if hasBreakdown {
			if cum.InputTokens < inTok {
				cum.InputTokens = inTok
			}
			if cum.CachedInputTokens < cachedTok {
				cum.CachedInputTokens = cachedTok
			}
			if cum.OutputTokens < outTok {
				cum.OutputTokens = outTok
			}
			if cum.ReasoningOutputTokens < reasonTok {
				cum.ReasoningOutputTokens = reasonTok
			}
		}
		s.mu.Unlock()

		snap := &agentsvc.TokenUsageSnapshot{
			TotalTokens:           cum.TotalTokens,
			InputTokens:           cum.InputTokens,
			CachedInputTokens:     cum.CachedInputTokens,
			OutputTokens:          cum.OutputTokens,
			ReasoningOutputTokens: cum.ReasoningOutputTokens,
			LastTurnTotalTokens:   used,
			ModelContextWindow:    ctxWin,
		}
		if hasBreakdown {
			snap.LastInputTokens = inTok
			snap.LastCachedInputTokens = cachedTok
			snap.LastOutputTokens = outTok
			snap.LastReasoningOutputTokens = reasonTok
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:       "token_usage_updated",
			SessionID:  s.sessionID,
			ThreadID:   nativeID,
			TurnID:     turnID,
			TokenUsage: snap,
		})
		if used > 0 {
			s.emitStep(agentsvc.StepEvent{
				TurnID:      turnID,
				Kind:        agentsvc.StepKindTokenUsage,
				TokensDelta: used,
				TotalTokens: cum.TotalTokens,
			})
		}

	case "config_option_update":
		var upd struct {
			ConfigOptions []configOption `json:"configOptions"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil && len(upd.ConfigOptions) > 0 {
			s.mu.Lock()
			s.applyConfigOptionsLocked(upd.ConfigOptions)
			s.mu.Unlock()
		}

	case "current_mode_update":
		var upd struct {
			CurrentModeID string `json:"currentModeId"`
			ModeID        string `json:"modeId"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil {
			mode := strings.TrimSpace(upd.CurrentModeID)
			if mode == "" {
				mode = strings.TrimSpace(upd.ModeID)
			}
			if mode != "" {
				s.mu.Lock()
				s.currentMode = mode
				s.mu.Unlock()
			}
		}

	case "available_commands_update":
		var upd struct {
			AvailableCommands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil {
			cmds := make([]string, 0, len(upd.AvailableCommands))
			seen := make(map[string]bool, len(upd.AvailableCommands))
			for _, cmd := range upd.AvailableCommands {
				name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
				if name == "" || seen[name] {
					continue
				}
				seen[name] = true
				cmds = append(cmds, "/"+name)
			}
			s.driver.mu.Lock()
			s.driver.discoveredCommands[s.providerInstanceID] = cmds
			s.driver.discoveredCommands["acp:"+s.backend] = cmds
			s.driver.mu.Unlock()
		}

	case "plan":
		var upd struct {
			Entries []struct {
				Content  string `json:"content"`
				Status   string `json:"status"`
				Priority string `json:"priority"`
			} `json:"entries"`
		}
		if json.Unmarshal(notif.Update, &upd) == nil && len(upd.Entries) > 0 {
			s.flushOpenStreamItem(nativeID, turnID)
			var lines []string
			for _, e := range upd.Entries {
				text := strings.TrimSpace(e.Content)
				if text == "" {
					continue
				}
				mark := "[ ]"
				switch strings.ToLower(strings.TrimSpace(e.Status)) {
				case "completed", "done":
					mark = "[x]"
				case "in_progress", "running":
					mark = "[-]"
				}
				lines = append(lines, "- "+mark+" "+text)
			}
			if len(lines) > 0 {
				planID := "acp-plan-" + turnID
				if turnID == "" {
					planID = "acp-plan"
				}
				nowMs := time.Now().UnixMilli()
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "item_completed",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    turnID,
					ItemID:    planID,
					Item: &agentsvc.TurnItem{
						ID:            planID,
						Kind:          "plan",
						Text:          strings.Join(lines, "\n"),
						Status:        "completed",
						StartedAtMs:   nowMs,
						CompletedAtMs: nowMs,
					},
				})
			}
		}
	}
}

func normalizeACPPromptUsage(u *promptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	if u == nil {
		return 0, 0, 0, 0, 0
	}
	rawIn := max(u.InputTokens, 0)
	cachedTok = max(u.CachedReadTokens, 0)
	cacheWrite := max(u.CachedWriteTokens, 0)
	rawOut := max(u.OutputTokens, 0)
	rawThought := max(u.ThoughtTokens, 0)

	if cachedTok > 0 {
		if (u.TotalTokens > 0 && rawIn+cachedTok+rawOut <= u.TotalTokens+64) || rawIn < cachedTok {
			inTok = rawIn + cachedTok + cacheWrite
		} else {
			inTok = rawIn
		}
	} else {
		inTok = rawIn + cacheWrite
	}
	cachedTok = min(cachedTok, inTok)

	outTok = rawOut
	if rawThought > 0 {
		if rawThought > outTok || (u.TotalTokens > 0 && inTok+rawOut+rawThought <= u.TotalTokens+64 && inTok+rawOut < u.TotalTokens) {
			outTok = rawOut + rawThought
		}
	}
	reasonTok = min(rawThought, outTok)
	totalTok = inTok + outTok
	if totalTok <= 0 && u.TotalTokens > 0 {
		totalTok = u.TotalTokens
	}
	return inTok, cachedTok, outTok, reasonTok, totalTok
}

func (s *Session) recordPromptUsage(nativeID, turnID string, u *promptUsage) {
	inTok, cachedTok, outTok, reasonTok, turnTotal := normalizeACPPromptUsage(u)
	if turnTotal <= 0 {
		return
	}
	s.mu.Lock()
	s.cumUsage.InputTokens += inTok
	s.cumUsage.CachedInputTokens += cachedTok
	s.cumUsage.OutputTokens += outTok
	s.cumUsage.ReasoningOutputTokens += reasonTok
	s.cumUsage.TotalTokens += turnTotal
	cum := s.cumUsage
	lastUsed := s.lastUsedTokens
	var ctxWin *int64
	if s.lastContextWindow > 0 {
		w := s.lastContextWindow
		ctxWin = &w
	}
	s.mu.Unlock()

	snap := &agentsvc.TokenUsageSnapshot{
		TotalTokens:           cum.TotalTokens,
		InputTokens:           cum.InputTokens,
		CachedInputTokens:     cum.CachedInputTokens,
		OutputTokens:          cum.OutputTokens,
		ReasoningOutputTokens: cum.ReasoningOutputTokens,
		ModelContextWindow:    ctxWin,
	}
	// Only copy turn-level breakdown into Last* when it reflects a single step (not a multi-step sum exceeding usage_update).
	tol := max(int64(128), lastUsed/20)
	if lastUsed <= 0 || turnTotal <= lastUsed+tol {
		snap.LastTurnTotalTokens = turnTotal
		snap.LastInputTokens = inTok
		snap.LastCachedInputTokens = cachedTok
		snap.LastOutputTokens = outTok
		snap.LastReasoningOutputTokens = reasonTok
	} else {
		snap.LastTurnTotalTokens = lastUsed
	}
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
	nowMs := time.Now().UnixMilli()
	var durMs int64
	if s.curStreamStartMs > 0 && nowMs > s.curStreamStartMs {
		durMs = nowMs - s.curStreamStartMs
	}
	item := &agentsvc.TurnItem{
		ID:            s.curStreamID,
		Kind:          s.curStreamKind,
		Status:        "completed",
		StartedAtMs:   s.curStreamStartMs,
		CompletedAtMs: nowMs,
		DurationMs:    durMs,
	}
	if s.curStreamKind == "thought" {
		item.ThoughtText = s.curStreamText
	} else {
		item.Text = s.curStreamText
	}
	ev := agentsvc.SessionEvent{
		Type:       "item_completed",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     s.curStreamID,
		Status:     "completed",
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

type acpPromptCaps struct {
	Image           bool
	Audio           bool
	EmbeddedContext bool
}

const acpMaxInlineMediaBytes = 10 << 20

func detectACPMediaMimeType(path, explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return strings.ToLower(trimmed)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".opus":
		return "audio/opus"
	case ".pdf":
		return "application/pdf"
	}
	if ext := filepath.Ext(path); ext != "" {
		if detected := mime.TypeByExtension(ext); detected != "" {
			if semi := strings.IndexByte(detected, ';'); semi >= 0 {
				detected = detected[:semi]
			}
			return strings.ToLower(strings.TrimSpace(detected))
		}
	}
	return ""
}

func acpFileURI(path string) string {
	cleaned := filepath.Clean(path)
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(cleaned)}).String()
}

func buildACPPromptBlocks(req agentsvc.ProviderTurnRequest, devInstr string, caps acpPromptCaps) []map[string]any {
	var sections []string
	if trimmed := strings.TrimSpace(devInstr); trimmed != "" {
		sections = append(sections, trimmed)
	}
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" && !slices.Contains(sections, trimmed) {
			sections = append(sections, trimmed)
		}
	}

	var (
		mediaBlocks      []map[string]any
		fallbackTextRefs []string
		seenPaths        = make(map[string]bool)
	)
	appendMediaItem := func(m agentsvc.MediaInput) {
		p := strings.TrimSpace(m.Path)
		if p == "" {
			if u := strings.TrimSpace(m.URL); u != "" {
				fallbackTextRefs = append(fallbackTextRefs, u)
			}
			return
		}
		p = filepath.Clean(p)
		if seenPaths[p] {
			return
		}
		seenPaths[p] = true
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = filepath.Base(p)
		}
		mimeType := detectACPMediaMimeType(p, m.MimeType)
		isImg := m.Kind == agentsvc.MediaKindLocalImage || strings.EqualFold(m.Kind, agentsvc.MediaKindImage) || strings.HasPrefix(mimeType, "image/")
		isAud := m.Kind == agentsvc.MediaKindLocalAudio || strings.EqualFold(m.Kind, agentsvc.MediaKindAudio) || strings.HasPrefix(mimeType, "audio/")

		if isImg && caps.Image {
			if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 && info.Size() <= acpMaxInlineMediaBytes {
				if raw, rErr := os.ReadFile(p); rErr == nil && len(raw) > 0 {
					if mimeType == "" {
						mimeType = "image/png"
					}
					mediaBlocks = append(mediaBlocks, map[string]any{
						"type":     "image",
						"mimeType": mimeType,
						"data":     base64.StdEncoding.EncodeToString(raw),
					})
					return
				}
			}
		}
		if isAud && caps.Audio {
			if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 && info.Size() <= acpMaxInlineMediaBytes {
				if raw, rErr := os.ReadFile(p); rErr == nil && len(raw) > 0 {
					if mimeType == "" {
						mimeType = "audio/wav"
					}
					mediaBlocks = append(mediaBlocks, map[string]any{
						"type":     "audio",
						"mimeType": mimeType,
						"data":     base64.StdEncoding.EncodeToString(raw),
					})
					return
				}
			}
		}

		link := map[string]any{
			"type": "resource_link",
			"name": name,
			"uri":  acpFileURI(p),
		}
		if mimeType != "" {
			link["mimeType"] = mimeType
		}
		mediaBlocks = append(mediaBlocks, link)
		switch {
		case isImg:
			fallbackTextRefs = append(fallbackTextRefs, fmt.Sprintf("[Image: %s]", p))
		case isAud:
			fallbackTextRefs = append(fallbackTextRefs, fmt.Sprintf("[Audio: %s]", p))
		}
	}

	for _, m := range req.Media {
		appendMediaItem(m)
	}
	for _, att := range req.Attachments {
		if p := strings.TrimSpace(att); p != "" {
			appendMediaItem(agentsvc.MediaInput{Path: p, Name: filepath.Base(p)})
		}
	}

	promptText := req.Prompt
	if len(fallbackTextRefs) > 0 {
		refBlock := strings.Join(fallbackTextRefs, "\n")
		if strings.TrimSpace(promptText) != "" {
			promptText = strings.TrimRight(promptText, "\n") + "\n\n" + refBlock
		} else {
			promptText = refBlock
		}
	}

	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	isSlash := strings.HasPrefix(strings.TrimLeft(promptText, " \t\r\n"), "/")
	if len(sections) > 0 && !isSlash {
		buf.WriteString("<kong_instructions>\n")
		buf.WriteString(strings.Join(sections, "\n\n"))
		buf.WriteString("\n</kong_instructions>\n\n<user_request>\n")
		buf.WriteString(promptText)
		buf.WriteString("\n</user_request>")
	} else {
		buf.WriteString(promptText)
	}
	blocks := []map[string]any{
		{
			"type": "text",
			"text": buf.String(),
		},
	}
	blocks = append(blocks, mediaBlocks...)
	for _, m := range req.Mentions {
		if p := strings.TrimSpace(m.Path); p != "" && !seenPaths[filepath.Clean(p)] {
			seenPaths[filepath.Clean(p)] = true
			blocks = append(blocks, map[string]any{
				"type": "resource_link",
				"name": strings.TrimSpace(m.Name),
				"uri":  "file://" + p,
			})
		}
	}
	return blocks
}

func parseACPToolRawInput(raw json.RawMessage) (command, cwd string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", ""
	}
	var obj struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
		Cwd     string `json:"cwd"`
	}
	if json.Unmarshal(trimmed, &obj) != nil {
		return "", ""
	}
	cmd := strings.TrimSpace(obj.Command)
	if cmd == "" {
		cmd = strings.TrimSpace(obj.Cmd)
	}
	return cmd, strings.TrimSpace(obj.Cwd)
}

func parseACPToolRawOutput(raw json.RawMessage) (output, stderr string, exitCode *int32) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s, "", nil
		}
	}
	if trimmed[0] == '{' {
		var obj struct {
			Output   string `json:"output"`
			Text     string `json:"text"`
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
			ExitCode *int32 `json:"exitCode"`
			ExitSnk  *int32 `json:"exit_code"`
		}
		if json.Unmarshal(trimmed, &obj) == nil {
			ec := obj.ExitCode
			if ec == nil {
				ec = obj.ExitSnk
			}
			out := obj.Output
			if out == "" {
				out = obj.Text
			}
			if out == "" {
				switch {
				case obj.Stdout != "" && obj.Stderr != "":
					out = obj.Stdout + "\n" + obj.Stderr
				case obj.Stdout != "":
					out = obj.Stdout
				case obj.Stderr != "":
					out = obj.Stderr
				}
			}
			if out == "" {
				out = string(trimmed)
			}
			return out, obj.Stderr, ec
		}
	}
	return string(trimmed), "", nil
}

func extractModelsFromSessionResult(res sessionResult) []agentsvc.ModelOption {
	var out []agentsvc.ModelOption
	if res.Models != nil && len(res.Models.AvailableModels) > 0 {
		for _, m := range res.Models.AvailableModels {
			if strings.TrimSpace(m.ModelID) == "" {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = m.ModelID
			}
			out = append(out, agentsvc.ModelOption{
				ID:          m.ModelID,
				Model:       m.ModelID,
				DisplayName: name,
				IsDefault:   m.ModelID == res.Models.CurrentModelID,
			})
		}
		return out
	}
	for _, opt := range res.ConfigOptions {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "model" && id != "model" && id != "model_id" {
			continue
		}
		for _, ch := range opt.choices() {
			name := strings.TrimSpace(ch.Name)
			if name == "" {
				name = ch.Value
			}
			out = append(out, agentsvc.ModelOption{
				ID:          ch.Value,
				Model:       ch.Value,
				DisplayName: name,
				IsDefault:   ch.Value == opt.CurrentValue,
			})
		}
	}
	return out
}
