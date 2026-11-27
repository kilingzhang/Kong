//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
)

// DriverAntigravity registers the first-class Antigravity ProviderDriver on Service.
const DriverAntigravity = EngineAntigravity

var (
	_ ProviderDriver          = (*AntigravityDriver)(nil)
	_ ProviderSession         = (*antigravityProviderSession)(nil)
	_ CapabilitiesProvider    = (*AntigravityDriver)(nil)
	_ StatusProvider          = (*AntigravityDriver)(nil)
	_ BinaryManagerProvider   = (*AntigravityDriver)(nil)
	_ AuthProvider            = (*AntigravityDriver)(nil)
	_ ExternalSessionProvider = (*AntigravityDriver)(nil)
	_ HistoryProvider         = (*AntigravityDriver)(nil)
	_ HandoffSampler          = (*AntigravityDriver)(nil)
	_ CompactableDriver         = (*AntigravityDriver)(nil)
	_ SessionInterruptDriver    = (*AntigravityDriver)(nil)
	_ RuntimeModeLimitsProvider = (*AntigravityDriver)(nil)
)

// AntigravityDriver encapsulates Service's managed Antigravity ACP runtime behind the
// unified ProviderDriver, ProviderSession, and optional capability interfaces while
// preserving `"acp"` / `"acp:antigravity"` wire persistence compatibility.
type AntigravityDriver struct {
	svc      *Service
	closedMu sync.RWMutex
	closed   bool
}

// NewAntigravityDriver constructs a ProviderDriver backed by svc's Antigravity ACP runtime.
func NewAntigravityDriver(svc *Service) *AntigravityDriver {
	return &AntigravityDriver{svc: svc}
}

func (d *AntigravityDriver) Name() string { return DriverAntigravity }

func (d *AntigravityDriver) Capabilities() ProviderCapabilities {
	steer, compact := false, false
	if d != nil && d.svc != nil {
		steer = d.svc.antigravitySupportsNonDestructiveSteer()
		compact = d.svc.antigravitySupportsManualCompact()
	}
	return ProviderCapabilities{
		SupportsNonDestructiveSteer:  steer,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
		SupportsNativeFork:           false,
		SupportsManualCompact:        compact,
		DriverManagedTurnLifecycle:   true,
	}
}

func (d *AntigravityDriver) Status(ctx context.Context, _ ProviderStatusOptions) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	return BuildAntigravityProviderStatusSnapshot(d.svc.AntigravityStatus(ctx)), nil
}

func (d *AntigravityDriver) RefreshStatus(ctx context.Context, _ ProviderStatusOptions) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.RefreshAntigravityModels(ctx)
	if err != nil {
		return BuildAntigravityProviderStatusSnapshot(st), err
	}
	return BuildAntigravityProviderStatusSnapshot(st), nil
}

func (d *AntigravityDriver) Configure(ctx context.Context, raw json.RawMessage) (ProviderStatusSnapshot, error) {
	return d.ConfigureAuth(ctx, raw)
}

func (d *AntigravityDriver) BinaryStatus(ctx context.Context) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.AntigravityBinaryStatus(ctx), nil
}

func (d *AntigravityDriver) ConfigureBinary(ctx context.Context, cfg CodexBinaryConfig) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.ConfigureAntigravityBinary(ctx, cfg)
}

func (d *AntigravityDriver) CheckBinaryUpdates(ctx context.Context) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.CheckAntigravityBinaryUpdates(ctx)
}

func (d *AntigravityDriver) AutoCheckBinary(ctx context.Context, force bool) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.MaybeAutoCheckAntigravityBinary(ctx, force)
}

func (d *AntigravityDriver) StartBinaryInstall(ctx context.Context, opts CodexInstallOptions) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.StartAntigravityBinaryInstall(ctx, opts)
}

func (d *AntigravityDriver) StartBinaryUpdate(ctx context.Context) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.StartAntigravityBinaryUpdate(ctx)
}

func (d *AntigravityDriver) CancelBinaryOp(ctx context.Context, operationID string) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.CancelAntigravityBinaryInstall(ctx, operationID)
}

func (d *AntigravityDriver) UninstallBinary(ctx context.Context) (CodexBinaryState, error) {
	if d == nil || d.svc == nil {
		return CodexBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.UninstallCLIRuntime(ctx, EngineAntigravity)
}

func (d *AntigravityDriver) ConfigureAuth(ctx context.Context, raw json.RawMessage) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	var cfg AntigravityAuthConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.ConfigureAntigravityAuth(ctx, cfg)
	if err != nil {
		return BuildAntigravityProviderStatusSnapshot(st), err
	}
	return BuildAntigravityProviderStatusSnapshot(st), nil
}

func (d *AntigravityDriver) StartLogin(ctx context.Context, _ string) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.StartAntigravityLogin(ctx)
	if err != nil {
		return BuildAntigravityProviderStatusSnapshot(st), err
	}
	return BuildAntigravityProviderStatusSnapshot(st), nil
}

func (d *AntigravityDriver) SubmitAuthCallback(ctx context.Context, callbackURL string) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.SubmitAntigravityAuthCallback(ctx, callbackURL)
	if err != nil {
		return BuildAntigravityProviderStatusSnapshot(st), err
	}
	return BuildAntigravityProviderStatusSnapshot(st), nil
}

func (d *AntigravityDriver) CancelLogin(ctx context.Context) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.CancelAntigravityLogin(ctx)
	if err != nil {
		return BuildAntigravityProviderStatusSnapshot(st), err
	}
	return BuildAntigravityProviderStatusSnapshot(st), nil
}

func (d *AntigravityDriver) Logout(ctx context.Context, _ string) (ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.LogoutAntigravity(ctx)
	if err != nil {
		return BuildAntigravityProviderStatusSnapshot(st), err
	}
	return BuildAntigravityProviderStatusSnapshot(st), nil
}

func (d *AntigravityDriver) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]ExternalThreadCandidate, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	return d.svc.ListExternalAntigravityThreads(ctx, projectID, includeArchived)
}

func (d *AntigravityDriver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return 0, IndexSnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.SyncExternalAntigravityThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *AntigravityDriver) HydrateSession(ctx context.Context, sess Session, _ Project, _ []KnownTurnFingerprint) (HydrateResult, error) {
	if d == nil || d.svc == nil {
		return HydrateResult{}, errors.New("antigravity service unavailable")
	}
	return d.svc.hydrateAntigravitySession(ctx, sess)
}

func (d *AntigravityDriver) LoadPersistedTurns(_ context.Context, sess Session, _ Project, _ HistoryLoadOptions) (HistorySnapshot, error) {
	if d == nil || d.svc == nil {
		return HistorySnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.loadAntigravityPersistedHistory(sess), nil
}

func (d *AntigravityDriver) ForkSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return Session{}, IndexSnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.forkAntigravitySession(ctx, sess, proj, opts)
}

func (d *AntigravityDriver) SampleHandoff(ctx context.Context, req ProviderHandoffRequest) (string, error) {
	if d == nil || d.svc == nil {
		return "", errors.New("antigravity service unavailable")
	}
	return d.svc.sampleAntigravityThreadHandoff(ctx, req.Session, req.Project, strings.TrimSpace(req.Binding.NativeThreadID), req.Prompt)
}

func (d *AntigravityDriver) CompactSession(ctx context.Context, sess Session, _ Project) error {
	if d == nil || d.svc == nil || !d.svc.antigravitySupportsManualCompact() {
		return errors.New("Antigravity manages conversation context automatically")
	}
	_, _, err := d.svc.StartTurnWithOptions(ctx, sess.ID, "/compact", TurnOptions{SkipTranslation: true})
	return err
}

func (d *AntigravityDriver) InterruptSession(ctx context.Context, sess Session) error {
	if d == nil || d.svc == nil {
		return nil
	}
	return d.svc.interruptAntigravityTurn(ctx, sess)
}

func (d *AntigravityDriver) ListModels(ctx context.Context, _ string) ([]ModelOption, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	st := d.svc.AntigravityStatus(ctx)
	return cloneModelOptions(st.Models), nil
}

func (d *AntigravityDriver) ListSkills(_ context.Context, cwd string) ([]SkillMeta, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	return d.svc.listLocalAndAntigravitySkills(cwd), nil
}

func (d *AntigravityDriver) RuntimeModeLimits(_ context.Context, instanceID, cwd string) (RuntimeModeLimitsResponse, error) {
	if d == nil || d.svc == nil {
		return RuntimeModeLimitsResponse{}, errors.New("antigravity service unavailable")
	}
	return RuntimeModeLimitsResponse{
		Driver:         EngineAntigravity,
		InstanceID:     strings.TrimSpace(instanceID),
		Cwd:            strings.TrimSpace(cwd),
		SupportedModes: d.svc.antigravitySupportedRuntimeModes(),
	}, nil
}

func (d *AntigravityDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	d.closedMu.RLock()
	closed := d.closed
	d.closedMu.RUnlock()
	if closed {
		return nil, errors.New("antigravity driver closed")
	}
	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "acp:antigravity"
	}
	return &antigravityProviderSession{
		svc:          d.svc,
		sessionID:    strings.TrimSpace(cfg.SessionID),
		instanceID:   instID,
		serverID:     strings.TrimSpace(cfg.ServerID),
		nativeThread: strings.TrimSpace(cfg.ResumeNativeThreadID),
		cwd:          strings.TrimSpace(cfg.Cwd),
		runtimeMode:  NormalizeRuntimeMode(cfg.RuntimeMode),
		model:        strings.TrimSpace(cfg.Profile.Model),
		effort:       strings.TrimSpace(cfg.Profile.Effort),
		mcpURL:       strings.TrimSpace(cfg.MCPEndpointURL),
		mcpToken:     strings.TrimSpace(cfg.MCPBearerToken),
		toolsSig:     visibleToolsSignature(cfg.DynamicTools),
		alive:        true,
	}, nil
}

func (d *AntigravityDriver) Close() error {
	if d == nil {
		return nil
	}
	d.closedMu.Lock()
	d.closed = true
	d.closedMu.Unlock()
	return nil
}

type antigravityProviderSession struct {
	svc          *Service
	mu           sync.RWMutex
	sessionID    string
	instanceID   string
	serverID     string
	nativeThread string
	cwd          string
	runtimeMode  string
	model        string
	effort       string
	mcpURL       string
	mcpToken     string
	toolsSig     string
	alive        bool
}

func (s *antigravityProviderSession) Driver() string { return DriverACP }

func (s *antigravityProviderSession) ProviderInstanceID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.instanceID
}

func (s *antigravityProviderSession) ServerID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.serverID
}

func (s *antigravityProviderSession) NativeThreadID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.svc != nil && s.sessionID != "" {
		if sess, _, ok := s.svc.store.FindSession(s.sessionID); ok {
			if tid := sess.ActiveNativeThreadID(); tid != "" {
				return tid
			}
		}
	}
	return s.nativeThread
}

func (s *antigravityProviderSession) Cwd() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cwd
}

func (s *antigravityProviderSession) RuntimeMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtimeMode
}

func (s *antigravityProviderSession) CurrentModel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.model
}

func (s *antigravityProviderSession) CurrentEffort() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effort
}

func (s *antigravityProviderSession) Alive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.alive
}

func (s *antigravityProviderSession) SwitchModelInSession(_ context.Context, model, effort, _ string) error {
	s.mu.Lock()
	if strings.TrimSpace(model) != "" {
		s.model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		s.effort = strings.TrimSpace(effort)
	}
	s.mu.Unlock()
	return nil
}

func (s *antigravityProviderSession) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	s.mcpURL = strings.TrimSpace(endpointURL)
	s.mcpToken = strings.TrimSpace(bearerToken)
	s.mu.Unlock()
	return nil
}

func (s *antigravityProviderSession) StartTurn(ctx context.Context, req ProviderTurnRequest) (string, error) {
	if s.svc == nil {
		return "", errors.New("antigravity service unavailable")
	}
	sess, proj, ok := s.svc.store.FindSession(s.sessionID)
	if !ok {
		return "", ErrSessionNotFound
	}
	s.mu.Lock()
	if strings.TrimSpace(req.Model) != "" {
		s.model = strings.TrimSpace(req.Model)
	}
	if strings.TrimSpace(req.Effort) != "" {
		s.effort = strings.TrimSpace(req.Effort)
	}
	if strings.TrimSpace(req.RuntimeMode) != "" {
		s.runtimeMode = NormalizeRuntimeMode(req.RuntimeMode)
	}
	effModel := s.model
	effEffort := s.effort
	effMode := s.runtimeMode
	mcpURL := firstNonEmptyString(req.MCPEndpointURL, s.mcpURL)
	mcpTok := firstNonEmptyString(req.MCPBearerToken, s.mcpToken)
	toolsSig := firstNonEmptyString(req.ToolsSignature, s.toolsSig)
	s.mu.Unlock()

	var profOverride *ExecutionProfile
	if req.ProfileOverride != nil {
		cp := req.ProfileOverride.Clone()
		profOverride = &cp
	}
	appendCtx := append(slices.Clone(req.AppendContext), req.UserTurnContext...)
	turnOpts := TurnOptions{
		Model:                effModel,
		ReasoningEffort:      effEffort,
		RuntimeMode:          effMode,
		TitleSeed:            req.TitleSeed,
		ProfileOverride:      profOverride,
		runtimeModeOverride:  req.RuntimeModeOverride,
		appendPrompt:         firstNonEmptyString(req.AppendPrompt, req.DeveloperInstr),
		AppendContext:        appendCtx,
		Handoff:              req.Handoff,
		Attachments:          append([]string(nil), req.Attachments...),
		Media:                append([]MediaInput(nil), req.Media...),
		Skills:               append([]SkillInput(nil), req.Skills...),
		Mentions:             append([]MentionInput(nil), req.Mentions...),
		IsSchedulerTurn:      req.IsSchedulerTurn,
		resourceDiagnosticID: req.ResourceDiagnosticID,
	}
	agyPrompt := req.RawPrompt
	if agyPrompt == "" {
		agyPrompt = req.Prompt
	}
	if prefix := strings.TrimSpace(req.PromptPrefix); prefix != "" {
		agyPrompt = prefix + "\n\n" + agyPrompt
	}
	updatedSess, turnID, err := s.svc.startAntigravityTurn(ctx, antigravityTurnStartRequest{
		sess: sess, proj: proj, prompt: agyPrompt, opts: turnOpts, mcpEndpoint: mcpURL, mcpToken: mcpTok, toolsSig: toolsSig,
	})
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.nativeThread = updatedSess.ActiveNativeThreadID()
	s.mu.Unlock()
	return turnID, nil
}

func (s *antigravityProviderSession) SteerTurn(ctx context.Context, req ProviderTurnRequest) (string, bool, error) {
	if s.svc == nil {
		return "", false, errors.New("antigravity service unavailable")
	}
	sess, _, ok := s.svc.store.FindSession(s.sessionID)
	if !ok {
		return "", false, ErrSessionNotFound
	}
	rawPrompt := req.RawPrompt
	if rawPrompt == "" {
		rawPrompt = req.Prompt
	}
	_, turnID, steered, err := s.svc.steerAntigravityTurn(ctx, sess, StartTurnOptions{
		SessionID:    s.sessionID,
		Prompt:       rawPrompt,
		Attachments:  req.Attachments,
		Media:        req.Media,
		Skills:       req.Skills,
		Mentions:     req.Mentions,
		ExtraContext: req.ExtraContext,
	})
	return turnID, steered, err
}

func (s *antigravityProviderSession) InterruptTurn(ctx context.Context, _ string) error {
	if s.svc == nil {
		return nil
	}
	sess, _, ok := s.svc.store.FindSession(s.sessionID)
	if !ok {
		return nil
	}
	return s.svc.interruptAntigravityTurn(ctx, sess)
}

func (s *antigravityProviderSession) ForkSession(_ context.Context, _ ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}

func (s *antigravityProviderSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

// DriverForProfile resolves the effective ProviderDriver for prof.
// Remote profiles always route to DriverRemote; Antigravity profiles route to the dedicated
// DriverAntigravity unless a test explicitly injected a mock DriverACP (or acp.Driver with
// a custom TransportFactory) and no custom AntigravityConnFactory is configured.
func (s *Service) DriverForProfile(prof ExecutionProfile) (ProviderDriver, bool) {
	norm := NormalizeExecutionProfile(prof)
	if srvID := strings.TrimSpace(norm.ServerID); srvID != "" && !strings.EqualFold(srvID, "local") {
		return s.Driver(DriverRemote)
	}
	if EngineForProfile(norm) == EngineAntigravity {
		if s.agy.rt.connFactory == nil {
			if acpDrv, ok := s.Driver(DriverACP); ok {
				if custom, isACP := acpDrv.(CustomTransportACPDriver); !isACP || custom.HasCustomTransportFactory() {
					return acpDrv, true
				}
			}
		}
		if agyDrv, ok := s.Driver(DriverAntigravity); ok {
			return agyDrv, true
		}
	}
	return s.Driver(norm.Driver)
}
