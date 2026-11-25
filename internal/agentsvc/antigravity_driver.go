//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// DriverAntigravity registers the first-class Antigravity ProviderDriver on Service.
const DriverAntigravity = EngineAntigravity

var (
	_ ProviderDriver  = (*AntigravityDriver)(nil)
	_ ProviderSession = (*antigravityProviderSession)(nil)
)

// AntigravityDriver adapts Service's managed Antigravity ACP runtime onto the unified
// ProviderDriver & ProviderSession contract while preserving `"acp"` / `"acp:antigravity"`
// wire persistence compatibility.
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

// UsesSharedAntigravityRuntime marks this driver as backed by Service's native Antigravity ACP manager.
func (d *AntigravityDriver) UsesSharedAntigravityRuntime() bool { return d != nil && d.svc != nil }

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
	mcpURL := s.mcpURL
	mcpTok := s.mcpToken
	toolsSig := s.toolsSig
	s.mu.Unlock()

	turnOpts := TurnOptions{
		Model:               effModel,
		ReasoningEffort:     effEffort,
		RuntimeMode:         effMode,
		runtimeModeOverride: effMode,
		AppendContext:       append([]string(nil), req.AppendContext...),
		Handoff:             req.Handoff,
		Attachments:         append([]string(nil), req.Attachments...),
		Media:               append([]MediaInput(nil), req.Media...),
		Skills:              append([]SkillInput(nil), req.Skills...),
		Mentions:            append([]MentionInput(nil), req.Mentions...),
	}
	updatedSess, turnID, err := s.svc.startAntigravityTurn(ctx, sess, proj, req.Prompt, turnOpts, mcpURL, mcpTok, toolsSig)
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
	_, turnID, steered, err := s.svc.steerAntigravityTurn(ctx, sess, StartTurnOptions{
		SessionID:   s.sessionID,
		Prompt:      req.Prompt,
		Attachments: req.Attachments,
		Media:       req.Media,
		Skills:      req.Skills,
		Mentions:    req.Mentions,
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

// DriverForProfile resolves the effective ProviderDriver for prof, routing `"acp:antigravity"`
// to the dedicated AntigravityDriver unless a custom mock DriverACP was injected in tests.
func (s *Service) DriverForProfile(prof ExecutionProfile) (ProviderDriver, bool) {
	norm := NormalizeExecutionProfile(prof)
	if EngineForProfile(norm) == EngineAntigravity {
		if acpDrv, ok := s.Driver(DriverACP); ok && !isSharedAntigravityDriver(acpDrv) {
			return acpDrv, true
		}
		if agyDrv, ok := s.Driver(DriverAntigravity); ok {
			return agyDrv, true
		}
	}
	return s.Driver(norm.Driver)
}
