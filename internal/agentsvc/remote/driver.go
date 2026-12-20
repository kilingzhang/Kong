//go:build !ios && !android

package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

var (
	_ agentsvc.ProviderDriver  = (*Driver)(nil)
	_ agentsvc.ProviderSession = (*Session)(nil)

	_ agentsvc.AttachedSessionChecker = (*Driver)(nil)
)

// ControlClient abstracts a paired remote `kong.control.v1` connection (e.g. an adapter
// around `*kongd.Client` or a deterministic in-memory test double).
type ControlClient interface {
	Call(ctx context.Context, method string, params any, result any) error
	// FollowSession passes on the events of one remote session until stop is
	// called. onBack runs when the link came back after it was lost: turnID is
	// the turn the remote session runs now, empty for none, and caughtUp tells
	// that every event sent in between follows.
	FollowSession(remoteSessionID string, onEvent func(agentproto.SessionEvent), onBack func(turnID string, caughtUp bool)) (stop func())
	Close(ctx context.Context) error
}

// ClientDialer dials or retrieves a `kong.control.v1` ControlClient for a remote serverID.
type ClientDialer func(ctx context.Context, serverID string) (ControlClient, error)

// Options configures the remote multi-host ProviderDriver.
type Options struct {
	Dial ClientDialer
}

// Driver implements agentsvc.ProviderDriver by delegating sessions targeting a remote ServerID
// to the paired remote `kongd` over `kong.control.v1` with structured timeline & diff streaming.
type Driver struct {
	dial ClientDialer

	mu       sync.Mutex
	closed   bool
	clients  map[string]ControlClient
	sessions map[*Session]struct{}
	// detaching holds the remote sessions a closed Session is letting go of.
	detaching map[remoteSessionKey]chan struct{}
}

type remoteSessionKey struct{ serverID, sessionID string }

// NewDriver constructs a remote kong.control.v1 ProviderDriver.
func NewDriver(opts Options) *Driver {
	return &Driver{
		dial:      opts.Dial,
		clients:   make(map[string]ControlClient),
		sessions:  make(map[*Session]struct{}),
		detaching: make(map[remoteSessionKey]chan struct{}),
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

	createFreshRemote := func() (string, error) {
		params := map[string]any{
			"user_selection": runnerSelection(cfg.Profile),
			"runtime_mode":   mode,
			"attach":         true,
		}
		if cfg.AttachedWorkspace != nil {
			params["attached_workspace"] = cfg.AttachedWorkspace
			params["ephemeral"] = true
		} else {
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
			params["project_id"] = projResp.Project.ID
		}
		var createResp struct {
			Session agentproto.Session `json:"session"`
		}
		if err := client.Call(ctx, "agent.session.create", params, &createResp); err != nil {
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
		attached, err := d.attach(ctx, client, remoteSessionKey{serverID: serverID, sessionID: remoteSessionID})
		if err != nil {
			return nil, err
		}
		initialDiff = attached.TurnDiff

	case strings.TrimSpace(cfg.ResumeNativeThreadID) != "":
		remoteSessionID = strings.TrimSpace(cfg.ResumeNativeThreadID)
		attached, err := d.attach(ctx, client, remoteSessionKey{serverID: serverID, sessionID: remoteSessionID})
		if err != nil {
			return nil, err
		}
		initialDiff = attached.TurnDiff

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
		contextWindow:      strings.TrimSpace(cfg.Profile.ContextWindow),
		alwaysThinking:     cfg.Profile.AlwaysThinking,
		ultracode:          cfg.Profile.Ultracode,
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
	s.unsubscribe = client.FollowSession(remoteSessionID, s.handleRemoteEvent, s.handleLinkBack)

	d.mu.Lock()
	d.sessions[s] = struct{}{}
	d.mu.Unlock()
	return s, nil
}

// detachTimeout bounds how long a session may wait for an earlier detach.
const detachTimeout = 5 * time.Second

// detach tells the remote computer that nobody follows the session any more.
// Closing does not wait for the link, but attaching again does: a detach that
// arrives after the attach would cut the new session off from its events.
func (d *Driver) detach(client ControlClient, key remoteSessionKey) {
	done := make(chan struct{})
	d.mu.Lock()
	d.detaching[key] = done
	d.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), detachTimeout)
		defer cancel()
		_ = client.Call(ctx, "agent.session.detach", map[string]any{"session_id": key.sessionID}, nil)
		d.mu.Lock()
		if d.detaching[key] == done {
			delete(d.detaching, key)
		}
		d.mu.Unlock()
		close(done)
	}()
}

// attach subscribes to a session of a remote computer and returns its state.
func (d *Driver) attach(ctx context.Context, client ControlClient, key remoteSessionKey) (agentproto.HydrateResult, error) {
	d.mu.Lock()
	detaching := d.detaching[key]
	d.mu.Unlock()
	if detaching != nil {
		select {
		case <-detaching:
		case <-ctx.Done():
			return agentproto.HydrateResult{}, ctx.Err()
		}
	}
	var res agentproto.HydrateResult
	if err := client.Call(ctx, "agent.session.attach", map[string]any{"session_id": key.sessionID, "hydrate": false}, &res); err != nil {
		return agentproto.HydrateResult{}, fmt.Errorf("remote agent.session.attach (%s): %w", key.serverID, err)
	}
	return res, nil
}

// AttachedSessionReady implements agentsvc.AttachedSessionChecker.
func (d *Driver) AttachedSessionReady(ctx context.Context, serverID, nativeThreadID string, want kongproto.WorkspaceAttachment) (bool, error) {
	client, err := d.clientForServer(ctx, serverID)
	if err != nil {
		return false, err
	}
	res, err := d.attach(ctx, client, remoteSessionKey{serverID: strings.TrimSpace(serverID), sessionID: nativeThreadID})
	if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Code == kongproto.ErrCodeNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	att := res.Session.AttachedWorkspace.ToWire()
	return att != nil && att.AttachmentID == want.AttachmentID && att.Room == want.Room, nil
}

// runnerSelection is profile as the computer that runs the agent stores it:
// the same choice, without the part that named that computer.
func runnerSelection(profile agentproto.ExecutionProfile) agentproto.ExecutionProfile {
	sel := profile.Clone()
	sel.ServerID = ""
	sel.WorkspaceAttachMode = ""
	sel.DeviceRequirements = nil
	return sel
}

// ListModels implements agentsvc.ProviderDriver. Which models another computer
// has is asked from that computer: one remote driver serves them all.
func (d *Driver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, agentsvc.ErrUnsupportedCapability
}

// ListSkills implements agentsvc.ProviderDriver, like ListModels.
func (d *Driver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, agentsvc.ErrUnsupportedCapability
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
	contextWindow     string
	alwaysThinking    *bool
	ultracode         bool
	mcpEndpointURL    string
	mcpBearerToken    string
	attachedWorkspace bool
	latestTurnDiff    string
	touchedFiles      map[string]bool
	alive             bool
	activeTurnID      string
	// endedTurnID is the last turn that ended here. Its late events are
	// dropped when it ended without the remote session.
	endedTurnID    string
	endedLocally   bool
	stopOnReturn   bool
	unsubscribe    func()
	approvalWG     sync.WaitGroup
	approvalCtx    context.Context
	approvalCancel context.CancelFunc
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

// SwitchSelectionInSession makes the following remote turns run with profile.
func (s *Session) SwitchSelectionInSession(_ context.Context, profile agentproto.ExecutionProfile, runtimeMode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alive {
		return errors.New("remote session closed")
	}
	s.model = strings.TrimSpace(profile.Model)
	s.effort = strings.TrimSpace(profile.Effort)
	s.serviceTier = strings.TrimSpace(profile.ServiceTier)
	s.contextWindow = strings.TrimSpace(profile.ContextWindow)
	s.alwaysThinking = profile.Clone().AlwaysThinking
	s.ultracode = profile.Ultracode
	s.runtimeMode = agentproto.NormalizeRuntimeMode(runtimeMode)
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

// turnOptions applies req to the session and returns the request the remote
// computer gets. The settings of a turn, steered ones included, stay for the
// turns that follow.
func (s *Session) turnOptions(req agentsvc.ProviderTurnRequest) (agentproto.StartTurnOptions, error) {
	media, attachments := req.Media, req.Attachments
	skills, mentions := req.Skills, req.Mentions
	if s.attachedWorkspace {
		// The files live on this computer only.
		var err error
		if media, err = attachedMedia(s.cwd, req.Media); err != nil {
			return agentproto.StartTurnOptions{}, err
		}
		attachments, skills, mentions = nil, attachedSkills(req.Skills), attachedMentions(s.cwd, req.Mentions)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alive {
		return agentproto.StartTurnOptions{}, errors.New("remote session closed")
	}
	if s.model = firstNonEmpty(req.Model, s.model); req.ForceModel {
		// An empty model is the default of the computer that runs the agent.
		s.model = strings.TrimSpace(req.Model)
	}
	s.effort = firstNonEmpty(req.Effort, s.effort)
	s.serviceTier = firstNonEmpty(req.ServiceTier, s.serviceTier)
	s.contextWindow = firstNonEmpty(req.ContextWindow, s.contextWindow)
	if req.AlwaysThinking != nil {
		s.alwaysThinking = req.AlwaysThinking
	}
	s.ultracode = s.ultracode || req.Ultracode
	if m := strings.TrimSpace(req.RuntimeMode); m != "" {
		s.runtimeMode = agentproto.NormalizeRuntimeMode(m)
	}
	return agentproto.StartTurnOptions{
		SessionID:       s.remoteSessionID,
		Prompt:          buildRemotePrompt(req),
		ClientMessageID: req.ClientMessageID,
		Model:           s.model,
		ForceModel:      req.ForceModel,
		ReasoningEffort: s.effort,
		RuntimeMode:     s.runtimeMode,
		ServiceTier:     s.serviceTier,
		ContextWindow:   s.contextWindow,
		AlwaysThinking:  s.alwaysThinking,
		Ultracode:       s.ultracode,
		Attachments:     attachments,
		Media:           media,
		Skills:          skills,
		Mentions:        mentions,
		// The prompt was translated here when the user wants that.
		SkipTranslation: true,
	}, nil
}

// StartTurn dispatches `agent.turn.start` to the paired remote `kongd` host.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts, err := s.turnOptions(req)
	if err != nil {
		return "", err
	}
	var resp struct {
		TurnID string `json:"turn_id"`
	}
	if err := s.client.Call(ctx, "agent.turn.start", opts, &resp); err != nil {
		return "", fmt.Errorf("remote agent.turn.start (%s): %w", s.serverID, err)
	}
	turnID := strings.TrimSpace(resp.TurnID)
	s.mu.Lock()
	if s.endedTurnID != turnID {
		s.activeTurnID = turnID
	}
	s.mu.Unlock()
	return turnID, nil
}

// SteerTurn dispatches `agent.turn.steer` to the paired remote `kongd` host.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts, err := s.turnOptions(req)
	if err != nil {
		return "", false, err
	}
	var resp struct {
		TurnID  string `json:"turn_id"`
		Steered bool   `json:"steered"`
	}
	if err := s.client.Call(ctx, "agent.turn.steer", opts, &resp); err != nil {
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

	err := s.client.Call(ctx, "agent.turn.interrupt", map[string]any{
		"session_id": remoteID,
	}, nil)
	if !kongproto.IsLinkLost(err) {
		return err
	}
	// Stop works while the other computer is away: the turn ends here now and
	// there once it is back.
	s.mu.Lock()
	s.stopOnReturn = true
	s.mu.Unlock()
	s.endTurnHere("interrupted", "")
	return nil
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

	s.driver.detach(s.client, remoteSessionKey{serverID: s.serverID, sessionID: remoteID})
	return nil
}

func (s *Session) handleRemoteEvent(ev agentproto.SessionEvent) {
	if !s.admitEvent(ev) {
		return
	}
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
