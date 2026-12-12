//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type session struct {
	drv      *Driver
	svc      *agentsvc.Service
	cfg      agentsvc.ProviderSessionConfig
	mu       sync.Mutex
	cwd      string
	model    string
	eff      string
	mode     string
	mcpURL   string
	mcpToken string
	toolsSig string
	alive    bool
}

func newAntigravitySession(drv *Driver, cfg agentsvc.ProviderSessionConfig) *session {
	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "acp:antigravity"
	}
	cfg.ProviderInstanceID = instID
	return &session{
		drv:      drv,
		svc:      drv.svc,
		cfg:      cfg,
		cwd:      strings.TrimSpace(cfg.Cwd),
		model:    strings.TrimSpace(cfg.Profile.Model),
		eff:      strings.TrimSpace(cfg.Profile.Effort),
		mode:     agentproto.NormalizeRuntimeMode(cfg.RuntimeMode),
		mcpURL:   strings.TrimSpace(cfg.MCPEndpointURL),
		mcpToken: strings.TrimSpace(cfg.MCPBearerToken),
		alive:    true,
	}
}

// Driver preserves `"acp"` wire persistence compatibility for Antigravity sessions.
func (s *session) Driver() string { return agentproto.DriverACP }

func (s *session) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }

func (s *session) ServerID() string { return s.cfg.ServerID }

func (s *session) NativeThreadID() string {
	if s.svc != nil {
		return s.svc.ActiveNativeThreadIDForSession(s.cfg.SessionID)
	}
	return ""
}

func (s *session) Cwd() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd
}

func (s *session) RuntimeMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

func (s *session) CurrentModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *session) CurrentEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.eff
}

func (s *session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive && s.drv != nil && s.svc != nil && !s.svc.Closed()
}

// UsesHostManagedTurnLifecycle reports that Antigravity manages turn streaming and persistence natively.
func (s *session) UsesHostManagedTurnLifecycle() bool { return true }

func (s *session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if s.drv == nil || s.svc == nil {
		return "", agentsvc.ErrDriverClosed
	}
	sess, proj, ok := s.svc.FindSessionAndProject(s.cfg.SessionID)
	if !ok {
		return "", agentsvc.ErrSessionNotFound
	}
	if err := s.svc.CheckCreationPolicy(sess, proj); err != nil {
		return "", err
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.drv, s.cfg.ProviderInstanceID)
		if resolveErr != nil {
			return "", resolveErr
		}
		req.Model = resolved
	}
	s.mu.Lock()
	if strings.TrimSpace(req.Model) != "" {
		s.model = strings.TrimSpace(req.Model)
	}
	if strings.TrimSpace(req.Effort) != "" {
		s.eff = strings.TrimSpace(req.Effort)
	}
	if strings.TrimSpace(req.RuntimeMode) != "" {
		s.mode = agentproto.NormalizeRuntimeMode(req.RuntimeMode)
	}
	effModel := s.model
	effEffort := s.eff
	effMode := s.mode
	mcpURL := agentsvc.FirstNonEmptyString(req.MCPEndpointURL, s.mcpURL)
	mcpTok := agentsvc.FirstNonEmptyString(req.MCPBearerToken, s.mcpToken)
	toolsSig := agentsvc.FirstNonEmptyString(req.ToolsSignature, s.toolsSig)
	s.mu.Unlock()

	var profOverride *agentproto.ExecutionProfile
	if req.ProfileOverride != nil {
		cp := req.ProfileOverride.Clone()
		profOverride = &cp
	}
	appendCtx := append(slices.Clone(req.AppendContext), req.UserTurnContext...)
	turnOpts := agentproto.TurnOptions{
		ClientMessageID:      req.ClientMessageID,
		Engine:               agentproto.EngineAntigravity,
		Model:                effModel,
		ReasoningEffort:      effEffort,
		RuntimeMode:          effMode,
		RuntimeModeOverride:  req.RuntimeModeOverride,
		AppendPrompt:         agentsvc.FirstNonEmptyString(req.AppendPrompt, req.DeveloperInstr),
		AppendContext:        appendCtx,
		Handoff:              req.Handoff,
		Attachments:          append([]string(nil), req.Attachments...),
		Media:                append([]agentproto.MediaInput(nil), req.Media...),
		Skills:               append([]agentproto.SkillInput(nil), req.Skills...),
		Mentions:             append([]agentproto.MentionInput(nil), req.Mentions...),
		TitleSeed:            req.TitleSeed,
		IsSchedulerTurn:      req.IsSchedulerTurn,
		ResourceDiagnosticID: req.ResourceDiagnosticID,
		ProfileOverride:      profOverride,
	}
	agyPrompt := req.RawPrompt
	if agyPrompt == "" {
		agyPrompt = req.Prompt
	}
	if prefix := strings.TrimSpace(req.PromptPrefix); prefix != "" {
		agyPrompt = prefix + "\n\n" + agyPrompt
	}
	_, turnID, err := s.drv.startAntigravityTurn(ctx, antigravityTurnStartRequest{
		sess:        sess,
		proj:        proj,
		prompt:      agyPrompt,
		opts:        turnOpts,
		mcpEndpoint: mcpURL,
		mcpToken:    mcpTok,
		toolsSig:    toolsSig,
	})
	return turnID, err
}

func (s *session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if s.drv == nil || s.svc == nil {
		return "", false, agentsvc.ErrDriverClosed
	}
	sess, _, ok := s.svc.FindSessionAndProject(s.cfg.SessionID)
	if !ok {
		return "", false, agentsvc.ErrSessionNotFound
	}
	rawPrompt := req.RawPrompt
	if rawPrompt == "" {
		rawPrompt = req.Prompt
	}
	turnOpts := agentproto.StartTurnOptions{
		SessionID:       s.cfg.SessionID,
		Prompt:          rawPrompt,
		Engine:          agentproto.EngineAntigravity,
		Model:           req.Model,
		ReasoningEffort: req.Effort,
		RuntimeMode:     req.RuntimeMode,
		Attachments:     append([]string(nil), req.Attachments...),
		Media:           append([]agentproto.MediaInput(nil), req.Media...),
		Skills:          append([]agentproto.SkillInput(nil), req.Skills...),
		Mentions:        append([]agentproto.MentionInput(nil), req.Mentions...),
		ExtraContext:    req.ExtraContext,
	}
	_, turnID, steered, err := s.drv.steerAntigravityTurn(ctx, sess, turnOpts)
	return turnID, steered, err
}

func (s *session) InterruptTurn(ctx context.Context, _ string) error {
	if s.drv == nil || s.svc == nil {
		return nil
	}
	sess, _, ok := s.svc.FindSessionAndProject(s.cfg.SessionID)
	if !ok {
		return nil
	}
	return s.drv.interruptAntigravityTurn(ctx, sess)
}

func (s *session) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	s.mcpURL = strings.TrimSpace(endpointURL)
	s.mcpToken = strings.TrimSpace(bearerToken)
	s.mu.Unlock()
	return nil
}

func (s *session) SwitchModelInSession(_ context.Context, model, effort, runtimeMode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(model) != "" {
		s.model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		s.eff = strings.TrimSpace(effort)
	}
	if strings.TrimSpace(runtimeMode) != "" {
		s.mode = agentproto.NormalizeRuntimeMode(runtimeMode)
	}
	return nil
}

func (s *session) ForkSession(_ context.Context, _ agentsvc.ProviderForkOptions) (string, error) {
	return "", errors.Join(agentsvc.ErrUnsupportedCapability, errors.New("antigravity forks through SessionForkDriver"))
}

func (s *session) Close() error {
	tid := s.NativeThreadID()
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	if s.cfg.Ephemeral && s.drv != nil && strings.TrimSpace(tid) != "" {
		acpDir := s.drv.antigravityACPDataDir()
		if acpDir != "" {
			_ = os.RemoveAll(filepath.Join(acpDir, "brain", tid))
			_ = os.Remove(filepath.Join(acpDir, "conversations", tid+".pb"))
		}
	}
	return nil
}
