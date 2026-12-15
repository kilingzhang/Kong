//go:build !ios && !android

package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
)

var (
	_ agentsvc.ProviderDriver  = (*Driver)(nil)
	_ agentsvc.ProviderSession = (*Session)(nil)
)

// ControlClient abstracts a paired remote `kong.control.v1` connection (e.g. an adapter
// around `*kongd.Client` or a deterministic in-memory test double).
type ControlClient interface {
	Call(ctx context.Context, method string, params any, result any) error
	SubscribeSessionEvents(remoteSessionID string, handler func(agentproto.SessionEvent)) (unsubscribe func())
	Close(ctx context.Context) error
}

// ClientDialer dials or retrieves a `kong.control.v1` ControlClient for a remote serverID.
type ClientDialer func(ctx context.Context, serverID string) (ControlClient, error)

// Options configures the remote multi-host ProviderDriver.
type Options struct {
	Dial            ClientDialer
	DefaultServerID string
}

// Driver implements agentsvc.ProviderDriver by delegating sessions targeting a remote ServerID
// to the paired remote `kongd` over `kong.control.v1` with structured timeline & diff streaming.
type Driver struct {
	dial            ClientDialer
	defaultServerID string

	mu       sync.Mutex
	closed   bool
	clients  map[string]ControlClient
	sessions map[*Session]struct{}
}

// NewDriver constructs a remote kong.control.v1 ProviderDriver.
func NewDriver(opts Options) *Driver {
	return &Driver{
		dial:            opts.Dial,
		defaultServerID: strings.TrimSpace(opts.DefaultServerID),
		clients:         make(map[string]ControlClient),
		sessions:        make(map[*Session]struct{}),
	}
}

// Name returns `"remote"`.
func (d *Driver) Name() string {
	return agentproto.DriverRemote
}

func (d *Driver) clientForServer(ctx context.Context, serverID string) (ControlClient, error) {
	srv := strings.TrimSpace(serverID)
	if srv == "" || strings.EqualFold(srv, "local") {
		return nil, errors.New("remote driver requires a non-local server_id")
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, errors.New("remote driver closed")
	}
	if existing, ok := d.clients[srv]; ok && existing != nil {
		d.mu.Unlock()
		return existing, nil
	}
	dialFn := d.dial
	d.mu.Unlock()

	if dialFn == nil {
		return nil, errors.New("remote driver dialer is not configured")
	}
	client, err := dialFn(ctx, srv)
	if err != nil {
		return nil, fmt.Errorf("dial remote kongd %q: %w", srv, err)
	}
	if client == nil {
		return nil, fmt.Errorf("remote kongd dialer returned nil client for %q", srv)
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = client.Close(context.Background())
		return nil, errors.New("remote driver closed")
	}
	if existing, ok := d.clients[srv]; ok && existing != nil {
		d.mu.Unlock()
		_ = client.Close(context.Background())
		return existing, nil
	}
	d.clients[srv] = client
	d.mu.Unlock()
	return client, nil
}

// OpenSession opens, resumes, or forks a remote session on cfg.ServerID over `kong.control.v1`
// and subscribes to its structured `agent_session_event` and diff stream.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	serverID := strings.TrimSpace(cfg.ServerID)
	if serverID == "" {
		serverID = strings.TrimSpace(cfg.Profile.ServerID)
	}
	client, err := d.clientForServer(ctx, serverID)
	if err != nil {
		return nil, err
	}

	mode := agentproto.NormalizeRuntimeMode(cfg.RuntimeMode)
	model := strings.TrimSpace(cfg.Profile.Model)
	effort := strings.TrimSpace(cfg.Profile.Effort)
	serviceTier := strings.TrimSpace(cfg.Profile.ServiceTier)
	cwd := strings.TrimSpace(cfg.Cwd)
	engine := agentproto.EngineForProfile(cfg.Profile)

	createFreshRemote := func() (string, error) {
		var createResp struct {
			Session agentproto.Session `json:"session"`
		}
		if cfg.AttachedWorkspace != nil {
			if err := client.Call(ctx, "agent.session.create", map[string]any{
				"attached_workspace": cfg.AttachedWorkspace,
				"ephemeral":          true,
				"model":              model,
				"reasoning_effort":   effort,
				"runtime_mode":       mode,
				"engine":             engine,
				"attach":             true,
			}, &createResp); err != nil {
				return "", fmt.Errorf("remote attached agent.session.create (%s): %w", serverID, err)
			}
			sid := strings.TrimSpace(createResp.Session.ID)
			if sid == "" {
				return "", fmt.Errorf("remote attached agent.session.create (%s) returned empty session id", serverID)
			}
			return sid, nil
		}
		if cwd == "" {
			return "", errors.New("remote OpenSession requires cwd for new remote session")
		}
		var projResp struct {
			Project agentproto.Project `json:"project"`
		}
		if err := client.Call(ctx, "agent.project.add", map[string]any{
			"name":      filepath.Base(cwd),
			"root_path": cwd,
		}, &projResp); err != nil {
			return "", fmt.Errorf("remote agent.project.add (%s): %w", serverID, err)
		}
		if strings.TrimSpace(projResp.Project.ID) == "" {
			return "", fmt.Errorf("remote agent.project.add (%s) returned empty project id", serverID)
		}

		if err := client.Call(ctx, "agent.session.create", map[string]any{
			"project_id":       projResp.Project.ID,
			"model":            model,
			"reasoning_effort": effort,
			"runtime_mode":     mode,
			"engine":           engine,
			"attach":           true,
		}, &createResp); err != nil {
			return "", fmt.Errorf("remote agent.session.create (%s): %w", serverID, err)
		}
		sid := strings.TrimSpace(createResp.Session.ID)
		if sid == "" {
			return "", fmt.Errorf("remote agent.session.create (%s) returned empty session id", serverID)
		}
		return sid, nil
	}

	var remoteSessionID string
	var initialDiff string

	switch {
	case strings.TrimSpace(cfg.ForkFromNativeThreadID) != "":
		var forkResp struct {
			Session agentproto.Session `json:"session"`
		}
		err = client.Call(ctx, "agent.session.fork", map[string]any{
			"session_id":       strings.TrimSpace(cfg.ForkFromNativeThreadID),
			"last_turn_id":     strings.TrimSpace(cfg.ResumeAtTurnID),
			"model":            model,
			"reasoning_effort": effort,
			"runtime_mode":     mode,
		}, &forkResp)
		if err != nil {
			return nil, fmt.Errorf("remote agent.session.fork (%s): %w", serverID, err)
		}
		remoteSessionID = strings.TrimSpace(forkResp.Session.ID)
		if remoteSessionID == "" {
			return nil, fmt.Errorf("remote agent.session.fork (%s) returned empty session id", serverID)
		}
		var attachResp agentproto.HydrateResult
		if err := client.Call(ctx, "agent.session.attach", map[string]any{
			"session_id": remoteSessionID,
			"hydrate":    false,
		}, &attachResp); err != nil {
			return nil, fmt.Errorf("remote agent.session.attach (%s): %w", serverID, err)
		}
		initialDiff = attachResp.TurnDiff

	case strings.TrimSpace(cfg.ResumeNativeThreadID) != "":
		remoteSessionID = strings.TrimSpace(cfg.ResumeNativeThreadID)
		var attachResp agentproto.HydrateResult
		if err := client.Call(ctx, "agent.session.attach", map[string]any{
			"session_id": remoteSessionID,
			"hydrate":    false,
		}, &attachResp); err != nil {
			if cfg.AttachedWorkspace != nil && strings.Contains(strings.ToLower(err.Error()), "not found") {
				rebuiltID, cErr := createFreshRemote()
				if cErr != nil {
					return nil, cErr
				}
				remoteSessionID = rebuiltID
			} else {
				return nil, fmt.Errorf("remote agent.session.attach (%s): %w", serverID, err)
			}
		} else {
			initialDiff = attachResp.TurnDiff
		}

	default:
		createdID, cErr := createFreshRemote()
		if cErr != nil {
			return nil, cErr
		}
		remoteSessionID = createdID
	}

	if mode == agentproto.RuntimeModeReviewed {
		if err := requireReviewedMode(ctx, client, remoteSessionID); err != nil {
			return nil, err
		}
	}

	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "remote:" + serverID
	}

	approvalCtx, approvalCancel := context.WithCancel(context.Background())
	s := &Session{
		driver:             d,
		client:             client,
		sessionID:          strings.TrimSpace(cfg.SessionID),
		providerInstanceID: instID,
		serverID:           serverID,
		remoteSessionID:    remoteSessionID,
		cwd:                cwd,
		runtimeMode:        mode,
		model:              model,
		effort:             effort,
		serviceTier:        serviceTier,
		mcpEndpointURL:     strings.TrimSpace(cfg.MCPEndpointURL),
		mcpBearerToken:     strings.TrimSpace(cfg.MCPBearerToken),
		attachedWorkspace:  cfg.AttachedWorkspace != nil,
		latestTurnDiff:     initialDiff,
		onEvent:            cfg.OnEvent,
		onStep:             cfg.OnStep,
		onApproval:         cfg.OnApproval,
		alive:              true,
		approvalCtx:        approvalCtx,
		approvalCancel:     approvalCancel,
	}
	s.unsubscribe = client.SubscribeSessionEvents(remoteSessionID, s.handleRemoteEvent)

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()
	return s, nil
}

// ListModels queries the paired remote host's model catalog via `provider.status`.
func (d *Driver) ListModels(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	serverID := extractServerIDFromInstance(providerInstanceID, d.defaultServerID)
	if serverID == "" {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	client, err := d.clientForServer(ctx, serverID)
	if err != nil {
		return nil, err
	}
	var st agentproto.ProviderStatusSnapshot
	if err := client.Call(ctx, "provider.status", map[string]any{
		"driver": agentproto.EngineCodex,
	}, &st); err != nil {
		return nil, err
	}
	if len(st.Models) == 0 {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return append([]agentproto.ModelOption(nil), st.Models...), nil
}

// ListSkills queries the remote host's skills for cwd via `agent.skills.list`.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	serverID := d.defaultServerID
	if serverID == "" {
		d.mu.Lock()
		for srv := range d.clients {
			serverID = srv
			break
		}
		d.mu.Unlock()
	}
	if serverID == "" {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	client, err := d.clientForServer(ctx, serverID)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Skills []agentproto.SkillMeta `json:"skills"`
	}
	if err := client.Call(ctx, "agent.skills.list", map[string]any{
		"cwd": strings.TrimSpace(cwd),
	}, &resp); err != nil {
		return nil, err
	}
	return resp.Skills, nil
}

// Close closes all remote sessions and underlying paired ControlClients.
func (d *Driver) Close() error {
	d.mu.Lock()
	d.closed = true
	sessions := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.sessions = make(map[*Session]struct{})
	clients := make([]ControlClient, 0, len(d.clients))
	for _, c := range d.clients {
		clients = append(clients, c)
	}
	d.clients = make(map[string]ControlClient)
	d.mu.Unlock()

	var firstErr error
	for _, s := range sessions {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range clients {
		if err := c.Close(closeCtx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Session implements agentsvc.ProviderSession by proxying turns, interrupts, forks, approvals,
// and structured timeline/diff events to a paired remote `kongd` session.
type Session struct {
	driver             *Driver
	client             ControlClient
	sessionID          string
	providerInstanceID string
	serverID           string
	remoteSessionID    string
	cwd                string
	runtimeMode        string

	onEvent    func(agentproto.SessionEvent)
	onStep     func(agentsvc.StepEvent)
	onApproval func(ctx context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)

	mu                sync.Mutex
	model             string
	effort            string
	serviceTier       string
	mcpEndpointURL    string
	mcpBearerToken    string
	attachedWorkspace bool
	latestTurnDiff    string
	touchedFiles      map[string]bool
	alive             bool
	unsubscribe       func()
	approvalWG        sync.WaitGroup
	approvalCtx       context.Context
	approvalCancel    context.CancelFunc
}

func (s *Session) Driver() string             { return agentproto.DriverRemote }
func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }
func (s *Session) ServerID() string           { return s.serverID }
func (s *Session) NativeThreadID() string     { return s.remoteSessionID }
func (s *Session) Cwd() string                { return s.cwd }
func (s *Session) RuntimeMode() string        { return s.runtimeMode }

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

func (s *Session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}

// LatestTurnDiff returns the most recent unified diff streamed from the remote host.
func (s *Session) LatestTurnDiff() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latestTurnDiff
}

// SwitchModelInSession updates the target model/effort/serviceTier used on subsequent remote turns.
func (s *Session) SwitchModelInSession(_ context.Context, model, effort, serviceTier string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alive {
		return errors.New("remote session closed")
	}
	if m := strings.TrimSpace(model); m != "" {
		s.model = m
	}
	if e := strings.TrimSpace(effort); e != "" {
		s.effort = e
	}
	if t := strings.TrimSpace(serviceTier); t != "" {
		s.serviceTier = t
	}
	return nil
}

// AttachMCP records the MCP endpoint configuration associated with this remote delegation.
func (s *Session) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alive {
		return errors.New("remote session closed")
	}
	s.mcpEndpointURL = strings.TrimSpace(endpointURL)
	s.mcpBearerToken = strings.TrimSpace(bearerToken)
	return nil
}

// StartTurn dispatches `agent.turn.start` to the paired remote `kongd` host.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.driver, s.providerInstanceID)
		if resolveErr != nil {
			return "", resolveErr
		}
		req.Model = resolved
	}
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return "", errors.New("remote session closed")
	}
	effModel := firstNonEmpty(req.Model, s.model)
	effEffort := firstNonEmpty(req.Effort, s.effort)
	effTier := firstNonEmpty(req.ServiceTier, s.serviceTier)
	effMode := s.runtimeMode
	if m := strings.TrimSpace(req.RuntimeMode); m != "" {
		effMode = agentproto.NormalizeRuntimeMode(m)
		s.runtimeMode = effMode
	}
	if effModel != "" {
		s.model = effModel
	}
	if effEffort != "" {
		s.effort = effEffort
	}
	if effTier != "" {
		s.serviceTier = effTier
	}
	remoteID := s.remoteSessionID
	s.mu.Unlock()

	var resp struct {
		TurnID string `json:"turn_id"`
	}
	media := req.Media
	if s.attachedWorkspace {
		media = prepareAttachedMedia(req.Media)
	}
	err := s.client.Call(ctx, "agent.turn.start", map[string]any{
		"session_id":        remoteID,
		"prompt":            buildRemotePrompt(req),
		"client_message_id": req.ClientMessageID,
		"model":             effModel,
		"force_model":       req.ForceModel,
		"reasoning_effort":  effEffort,
		"runtime_mode":      effMode,
		"service_tier":      effTier,
		"attachments":       req.Attachments,
		"media":             media,
		"skills":            req.Skills,
		"mentions":          req.Mentions,
	}, &resp)
	if err != nil {
		return "", fmt.Errorf("remote agent.turn.start (%s): %w", s.serverID, err)
	}
	return strings.TrimSpace(resp.TurnID), nil
}

// SteerTurn dispatches `agent.turn.steer` to the paired remote `kongd` host.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.driver, s.providerInstanceID)
		if resolveErr != nil {
			return "", false, resolveErr
		}
		req.Model = resolved
	}
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return "", false, errors.New("remote session closed")
	}
	effModel := firstNonEmpty(req.Model, s.model)
	effEffort := firstNonEmpty(req.Effort, s.effort)
	effTier := firstNonEmpty(req.ServiceTier, s.serviceTier)
	effMode := s.runtimeMode
	if m := strings.TrimSpace(req.RuntimeMode); m != "" {
		effMode = agentproto.NormalizeRuntimeMode(m)
		s.runtimeMode = effMode
	}
	// A steer that changes model, effort, tier, or mode keeps those settings for
	// the turns that follow, matching StartTurn.
	if effModel != "" {
		s.model = effModel
	}
	if effEffort != "" {
		s.effort = effEffort
	}
	if effTier != "" {
		s.serviceTier = effTier
	}
	remoteID := s.remoteSessionID
	s.mu.Unlock()

	var resp struct {
		TurnID  string `json:"turn_id"`
		Steered bool   `json:"steered"`
	}
	err := s.client.Call(ctx, "agent.turn.steer", agentproto.StartTurnOptions{
		SessionID:       remoteID,
		Prompt:          buildRemotePrompt(req),
		Model:           effModel,
		ForceModel:      req.ForceModel,
		ReasoningEffort: effEffort,
		RuntimeMode:     effMode,
		ServiceTier:     effTier,
		Attachments:     req.Attachments,
		Media:           req.Media,
		Skills:          req.Skills,
		Mentions:        req.Mentions,
	}, &resp)
	if err != nil {
		return "", false, fmt.Errorf("remote agent.turn.steer (%s): %w", s.serverID, err)
	}
	return strings.TrimSpace(resp.TurnID), resp.Steered, nil
}

// InterruptTurn dispatches `agent.turn.interrupt` to the paired remote `kongd` host.
func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return nil
	}
	remoteID := s.remoteSessionID
	s.mu.Unlock()

	return s.client.Call(ctx, "agent.turn.interrupt", map[string]any{
		"session_id": remoteID,
	}, nil)
}

// ForkSession invokes `agent.session.fork` on the paired remote `kongd` host.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return "", errors.New("remote session closed")
	}
	srcID := strings.TrimSpace(opts.SourceNativeThreadID)
	if srcID == "" {
		srcID = s.remoteSessionID
	}
	mode := opts.RuntimeMode
	if strings.TrimSpace(mode) == "" {
		mode = s.runtimeMode
	}
	s.mu.Unlock()

	var resp struct {
		Session agentproto.Session `json:"session"`
	}
	err := s.client.Call(ctx, "agent.session.fork", map[string]any{
		"session_id":       srcID,
		"last_turn_id":     strings.TrimSpace(opts.LastTurnID),
		"exclude_turns":    opts.ExcludeTurns,
		"model":            strings.TrimSpace(opts.Model),
		"reasoning_effort": strings.TrimSpace(opts.Effort),
		"runtime_mode":     mode,
	}, &resp)
	if err != nil {
		return "", fmt.Errorf("remote agent.session.fork (%s): %w", s.serverID, err)
	}
	return strings.TrimSpace(resp.Session.ID), nil
}

// Close detaches from the remote session event stream cleanly.
func (s *Session) Close() error {
	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return nil
	}
	s.alive = false
	unsub := s.unsubscribe
	s.unsubscribe = nil
	remoteID := s.remoteSessionID
	cancelApprovals := s.approvalCancel
	s.approvalCancel = nil
	s.mu.Unlock()

	if cancelApprovals != nil {
		cancelApprovals()
	}
	if unsub != nil {
		unsub()
	}
	s.approvalWG.Wait()

	s.driver.mu.Lock()
	delete(s.driver.sessions, s)
	s.driver.mu.Unlock()

	// Detaching is a courtesy: the remote drops a gone subscriber anyway, so
	// closing does not wait for the link.
	go func(c ControlClient) {
		_ = c.Call(context.Background(), "agent.session.detach", map[string]any{
			"session_id": remoteID,
		}, nil)
	}(s.client)
	return nil
}

func (s *Session) handleRemoteEvent(ev agentproto.SessionEvent) {
	// Remap remote session ID into the local Kong session timeline while preserving remote ThreadID.
	if s.sessionID != "" {
		ev.SessionID = s.sessionID
	}
	if ev.ThreadID == "" {
		ev.ThreadID = s.remoteSessionID
	}

	switch ev.Type {
	case "turn_diff_updated":
		diff := ev.Text
		if diff == "" {
			diff = ev.Delta
		}
		s.mu.Lock()
		s.latestTurnDiff = diff
		s.mu.Unlock()
		if s.onStep != nil && strings.TrimSpace(diff) != "" {
			s.onStep(agentsvc.StepEvent{
				TurnID: ev.TurnID,
				ItemID: ev.ItemID,
				Kind:   agentsvc.StepKindFileChange,
				Cwd:    s.cwd,
				Output: diff,
			})
		}

	case "file_change_updated":
		if ev.Item != nil && len(ev.Item.Changes) > 0 {
			s.recordTouchedFiles(ev.Item.Changes)
			if s.onStep != nil {
				s.onStep(agentsvc.StepEvent{
					TurnID:  ev.TurnID,
					ItemID:  ev.ItemID,
					Kind:    agentsvc.StepKindFileChange,
					Cwd:     s.cwd,
					Changes: ev.Item.Changes,
				})
			}
		}

	case "item_completed":
		if ev.Item != nil && s.onStep != nil {
			switch ev.Item.Kind {
			case "command":
				s.onStep(agentsvc.StepEvent{
					TurnID:     ev.TurnID,
					ItemID:     ev.Item.ID,
					Kind:       agentsvc.StepKindCommand,
					Command:    ev.Item.Command,
					Cwd:        firstNonEmpty(ev.Item.Cwd, s.cwd),
					ExitCode:   ev.Item.ExitCode,
					Output:     ev.Item.Output,
					DurationMs: ev.Item.DurationMs,
				})
			case "file_change":
				s.recordTouchedFiles(ev.Item.Changes)
				s.onStep(agentsvc.StepEvent{
					TurnID:  ev.TurnID,
					ItemID:  ev.Item.ID,
					Kind:    agentsvc.StepKindFileChange,
					Cwd:     s.cwd,
					Changes: ev.Item.Changes,
				})
			case "mcp_tool":
				s.onStep(agentsvc.StepEvent{
					TurnID:   ev.TurnID,
					ItemID:   ev.Item.ID,
					Kind:     agentsvc.StepKindToolCall,
					ToolName: ev.Item.ToolName,
					Output:   ev.Item.Output,
				})
			case "assistant":
				s.onStep(agentsvc.StepEvent{
					TurnID: ev.TurnID,
					ItemID: ev.Item.ID,
					Kind:   agentsvc.StepKindMessage,
					Output: ev.Item.Text,
				})
			}
		}

	case "token_usage_updated":
		if ev.TokenUsage != nil && s.onStep != nil {
			if step, ok := agentsvc.BuildTokenUsageStepEvent(agentsvc.TokenUsageEmitInput{
				TurnID:    ev.TurnID,
				Status:    ev.Status,
				Usage:     ev.TokenUsage,
				TurnTotal: ev.TokenUsage.LastTurnTotalTokens,
			}); ok {
				s.onStep(step)
			}
		}

	case "request_opened":
		if ev.Request != nil && s.onApproval != nil {
			reqCopy := *ev.Request
			s.approvalWG.Add(1)
			go func() {
				defer s.approvalWG.Done()
				s.forwardRemoteApproval(reqCopy)
			}()
		}
	}

	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

// requireReviewedMode makes sure the other computer asks before it acts. An
// older Kong takes a mode it does not know for full access.
func requireReviewedMode(ctx context.Context, client ControlClient, remoteSessionID string) error {
	var out struct {
		Session agentproto.Session `json:"session"`
	}
	if err := client.Call(ctx, "agent.session.set_selection", map[string]any{
		"session_id":   remoteSessionID,
		"runtime_mode": agentproto.RuntimeModeReviewed,
	}, &out); err != nil {
		return fmt.Errorf("remote agent.session.set_selection: %w", err)
	}
	if out.Session.RuntimeMode != agentproto.RuntimeModeReviewed {
		return errors.New("that computer runs an older Kong, which cannot check a bot's actions: update Kong there first")
	}
	return nil
}

func (s *Session) forwardRemoteApproval(pending agentproto.PendingRequest) {
	parent := s.approvalCtx
	if parent == nil {
		parent = context.Background()
	}
	wait := 5 * time.Minute
	s.mu.Lock()
	if s.runtimeMode == agentproto.RuntimeModeReviewed {
		// Auto Review closes a card nobody answers, and waits for a user who is there.
		wait = 65 * time.Minute
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()

	var rawArgs json.RawMessage
	if strings.TrimSpace(pending.ToolArguments) != "" {
		rawArgs = json.RawMessage(pending.ToolArguments)
	}
	if pending.Kind == agentproto.PendingRequestUserInput && len(pending.Questions) > 0 && len(rawArgs) == 0 {
		rawArgs = buildRemoteUserInputArguments(pending.Questions)
	}
	dec, err := s.onApproval(ctx, agentsvc.ApprovalRequest{
		RequestID:     pending.ID,
		TurnID:        pending.TurnID,
		ItemID:        pending.ItemID,
		Kind:          pending.Kind,
		ToolName:      pending.ToolName,
		ToolNamespace: pending.ToolNamespace,
		Command:       pending.Command,
		Cwd:           firstNonEmpty(pending.Cwd, s.cwd),
		Arguments:     rawArgs,
		Changes:       pending.Changes,
		IsUserInput:   pending.Kind == agentproto.PendingRequestUserInput,
	})
	if err != nil {
		dec = agentproto.RequestDecision{Action: "deny"}
	}
	if parent.Err() != nil {
		return
	}

	rpcCtx, rpcCancel := context.WithTimeout(parent, 10*time.Second)
	defer rpcCancel()
	_ = s.client.Call(rpcCtx, "agent.request.respond", map[string]any{
		"session_id": s.remoteSessionID,
		"request_id": pending.ID,
		"decision":   dec,
	}, nil)
}

func (s *Session) recordTouchedFiles(changes []agentproto.FileChangeMeta) {
	if len(changes) == 0 {
		return
	}
	s.mu.Lock()
	if s.touchedFiles == nil {
		s.touchedFiles = make(map[string]bool)
	}
	for _, ch := range changes {
		if p := strings.TrimSpace(ch.Path); p != "" {
			s.touchedFiles[p] = true
		}
	}
	s.mu.Unlock()
}

func buildRemotePrompt(req agentsvc.ProviderTurnRequest) string {
	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	for _, extra := range req.AppendContext {
		if trimmed := strings.TrimSpace(extra); trimmed != "" {
			if !strings.Contains(trimmed, "<kong_scheduler_context>") {
				buf.WriteString("<kong_scheduler_context>\n")
				buf.WriteString(trimmed)
				buf.WriteString("\n</kong_scheduler_context>\n\n")
			} else {
				buf.WriteString(trimmed)
				buf.WriteString("\n\n")
			}
		}
	}
	buf.WriteString(req.Prompt)
	return buf.String()
}

func prepareAttachedMedia(media []agentproto.MediaInput) []agentproto.MediaInput {
	if len(media) == 0 {
		return nil
	}
	out := make([]agentproto.MediaInput, 0, len(media))
	for _, m := range media {
		if m.URL == "" && strings.TrimSpace(m.Path) != "" {
			if info, err := os.Stat(m.Path); err == nil && info.Mode().IsRegular() && info.Size() <= 4<<20 {
				if raw, rErr := os.ReadFile(m.Path); rErr == nil {
					mt := strings.TrimSpace(m.MimeType)
					if mt == "" {
						mt = mime.TypeByExtension(filepath.Ext(m.Path))
					}
					if mt == "" {
						mt = "application/octet-stream"
					}
					m.URL = "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(raw)
					m.Path = ""
				}
			}
		}
		out = append(out, m)
	}
	return out
}

func extractServerIDFromInstance(providerInstanceID, fallback string) string {
	trimmed := strings.TrimSpace(providerInstanceID)
	if strings.HasPrefix(strings.ToLower(trimmed), "remote:") {
		if rest := strings.TrimSpace(trimmed[len("remote:"):]); rest != "" {
			return rest
		}
	}
	if trimmed != "" && !strings.EqualFold(trimmed, "local") && !strings.Contains(trimmed, ":") {
		return trimmed
	}
	return strings.TrimSpace(fallback)
}

func buildRemoteUserInputArguments(questions []agentproto.PendingQuestion) json.RawMessage {
	type optJSON struct {
		Label       string `json:"label"`
		Description string `json:"description,omitempty"`
		Preview     string `json:"preview,omitempty"`
	}
	type questionJSON struct {
		ID          string    `json:"id"`
		Header      string    `json:"header,omitempty"`
		Question    string    `json:"question"`
		MultiSelect bool      `json:"multiSelect,omitempty"`
		ChoicesOnly bool      `json:"choicesOnly,omitempty"`
		Options     []optJSON `json:"options,omitempty"`
	}
	out := make([]questionJSON, 0, len(questions))
	for _, q := range questions {
		opts := make([]optJSON, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, optJSON{
				Label:       o.Label,
				Description: o.Description,
				Preview:     o.Preview,
			})
		}
		out = append(out, questionJSON{
			ID:          q.ID,
			Header:      q.Header,
			Question:    q.Question,
			MultiSelect: q.IsMultiSelect,
			ChoicesOnly: !q.AllowsTypedAnswer(),
			Options:     opts,
		})
	}
	raw, _ := json.Marshal(map[string]any{"questions": out})
	return raw
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
