//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentsvc"
)

// Session is an active Antigravity ProviderSession backed by Service's managed ACP pool.
type Session struct {
	svc          *agentsvc.Service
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

// Driver preserves `"acp"` wire persistence compatibility for Antigravity sessions.
func (s *Session) Driver() string { return agentproto.DriverACP }

func (s *Session) ProviderInstanceID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.instanceID
}

func (s *Session) ServerID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.serverID
}

func (s *Session) NativeThreadID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.svc != nil && s.sessionID != "" {
		if tid := s.svc.ActiveNativeThreadIDForSession(s.sessionID); tid != "" {
			return tid
		}
	}
	return s.nativeThread
}

func (s *Session) Cwd() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cwd
}

func (s *Session) RuntimeMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtimeMode
}

func (s *Session) CurrentModel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.model
}

func (s *Session) CurrentEffort() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effort
}

func (s *Session) Alive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.alive
}

func (s *Session) SwitchModelInSession(_ context.Context, model, effort, _ string) error {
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

func (s *Session) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	s.mcpURL = strings.TrimSpace(endpointURL)
	s.mcpToken = strings.TrimSpace(bearerToken)
	s.mu.Unlock()
	return nil
}

func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if s.svc == nil {
		return "", errors.New("antigravity service unavailable")
	}
	sess, proj, ok := s.svc.FindSessionAndProject(s.sessionID)
	if !ok {
		return "", agentsvc.ErrSessionNotFound
	}
	s.mu.Lock()
	if strings.TrimSpace(req.Model) != "" {
		s.model = strings.TrimSpace(req.Model)
	}
	if strings.TrimSpace(req.Effort) != "" {
		s.effort = strings.TrimSpace(req.Effort)
	}
	if strings.TrimSpace(req.RuntimeMode) != "" {
		s.runtimeMode = agentproto.NormalizeRuntimeMode(req.RuntimeMode)
	}
	effModel := s.model
	effEffort := s.effort
	effMode := s.runtimeMode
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
		Model:           effModel,
		ReasoningEffort: effEffort,
		RuntimeMode:     effMode,
		TitleSeed:       req.TitleSeed,
		ProfileOverride: profOverride,
		AppendContext:   appendCtx,
		Handoff:         req.Handoff,
		Attachments:     append([]string(nil), req.Attachments...),
		Media:           append([]agentproto.MediaInput(nil), req.Media...),
		Skills:          append([]agentproto.SkillInput(nil), req.Skills...),
		Mentions:        append([]agentproto.MentionInput(nil), req.Mentions...),
		IsSchedulerTurn: req.IsSchedulerTurn,
	}
	agyPrompt := req.RawPrompt
	if agyPrompt == "" {
		agyPrompt = req.Prompt
	}
	if prefix := strings.TrimSpace(req.PromptPrefix); prefix != "" {
		agyPrompt = prefix + "\n\n" + agyPrompt
	}
	updatedSess, turnID, err := s.svc.StartAntigravityDriverTurn(ctx, agentsvc.AntigravityTurnStartInput{
		Session:              sess,
		Project:              proj,
		Prompt:               agyPrompt,
		Opts:                 turnOpts,
		RuntimeModeOverride:  req.RuntimeModeOverride,
		AppendPrompt:         agentsvc.FirstNonEmptyString(req.AppendPrompt, req.DeveloperInstr),
		ResourceDiagnosticID: req.ResourceDiagnosticID,
		MCPEndpoint:          mcpURL,
		MCPToken:             mcpTok,
		ToolsSig:             toolsSig,
	})
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.nativeThread = updatedSess.ActiveNativeThreadID()
	s.mu.Unlock()
	return turnID, nil
}

func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if s.svc == nil {
		return "", false, errors.New("antigravity service unavailable")
	}
	sess, _, ok := s.svc.FindSessionAndProject(s.sessionID)
	if !ok {
		return "", false, agentsvc.ErrSessionNotFound
	}
	rawPrompt := req.RawPrompt
	if rawPrompt == "" {
		rawPrompt = req.Prompt
	}
	_, turnID, steered, err := s.svc.SteerAntigravityDriverTurn(ctx, sess, agentproto.StartTurnOptions{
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

func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if s.svc == nil {
		return nil
	}
	sess, _, ok := s.svc.FindSessionAndProject(s.sessionID)
	if !ok {
		return nil
	}
	return s.svc.InterruptAntigravityDriverTurn(ctx, sess)
}

func (s *Session) ForkSession(_ context.Context, _ agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}

func (s *Session) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

// UsesHostManagedTurnLifecycle routes Antigravity's direct ACP turn lifecycle through Service's pooled runtime.
func (s *Session) UsesHostManagedTurnLifecycle() bool {
	return true
}
