//go:build !ios && !android

package codex

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

const defaultRPCTimeout = 30 * time.Second

var (
	_ agentsvc.ProviderDriver         = (*Driver)(nil)
	_ agentsvc.ProviderSession        = (*Session)(nil)
	_ agentsvc.CapabilitiesProvider   = (*Driver)(nil)
	_ agentsvc.StatusProvider         = (*Driver)(nil)
	_ agentsvc.BinaryManagerProvider  = (*Driver)(nil)
	_ agentsvc.HistoryProvider        = (*Driver)(nil)
	_ agentsvc.HandoffSampler         = (*Driver)(nil)
	_ agentsvc.CompactableDriver      = (*Driver)(nil)
	_ agentsvc.SessionInterruptDriver = (*Driver)(nil)
)

// ProcessEntry represents one OS process row sampled in a single batched `ps` snapshot.
type ProcessEntry struct {
	PID  int
	PPID int
	Comm string
}

// Options configures the shared-app-server Codex ProviderDriver.
type Options struct {
	Service          *agentsvc.Service
	ProcessProvider  func(ctx context.Context) (*appserver.Process, int, error)
	ProcessTableFunc func(ctx context.Context) ([]ProcessEntry, error)
	KillFunc         func(pid int, sig syscall.Signal) error
}

// Driver implements agentsvc.ProviderDriver over a shared on-demand `codex app-server`.
// It never invokes Codex's native `thread/queue/add` so kongd owns prompt queueing,
// maps `"full-access"` to `danger-full-access` + `never`, passes explicit model & effort
// on `thread/resume`, and reaps lingering background test descendants on `InterruptTurn`.
type Driver struct {
	svc      *agentsvc.Service
	procFn   func(ctx context.Context) (*appserver.Process, int, error)
	psFn     func(ctx context.Context) ([]ProcessEntry, error)
	killFn   func(pid int, sig syscall.Signal) error
	closedMu sync.RWMutex
	closed   bool
}

// NewDriver constructs a Codex ProviderDriver backed by opts.Service or opts.ProcessProvider.
func NewDriver(opts Options) *Driver {
	d := &Driver{
		svc:    opts.Service,
		procFn: opts.ProcessProvider,
		psFn:   opts.ProcessTableFunc,
		killFn: opts.KillFunc,
	}
	if d.procFn == nil && d.svc != nil {
		d.procFn = func(ctx context.Context) (*appserver.Process, int, error) {
			proc, err := d.svc.EnsureCodexProcess(ctx)
			return proc, 0, err
		}
	}
	if d.psFn == nil {
		d.psFn = SampleProcessTable
	}
	if d.killFn == nil {
		d.killFn = defaultKillProcess
	}
	return d
}

// Name returns `"codex"`.
func (d *Driver) Name() string {
	return agentsvc.DriverCodex
}

func (d *Driver) ensureProcess(ctx context.Context) (*appserver.Process, int, error) {
	d.closedMu.RLock()
	closed := d.closed
	d.closedMu.RUnlock()
	if closed {
		return nil, 0, errors.New("codex driver closed")
	}
	if d.procFn == nil {
		return nil, 0, errors.New("codex driver process provider is not configured")
	}
	return d.procFn(ctx)
}

// OpenSession opens, forks, or resumes a Codex native thread on the shared app-server.
func (d *Driver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	if d.svc != nil {
		d.closedMu.RLock()
		closed := d.closed
		d.closedMu.RUnlock()
		if closed {
			return nil, errors.New("codex driver closed")
		}
		instID := strings.TrimSpace(cfg.ProviderInstanceID)
		if instID == "" {
			instID = "codex:default"
		}
		return &Session{
			driver:             d,
			sessionID:          strings.TrimSpace(cfg.SessionID),
			providerInstanceID: instID,
			serverID:           strings.TrimSpace(cfg.ServerID),
			nativeThreadID:     strings.TrimSpace(cfg.ResumeNativeThreadID),
			cwd:                strings.TrimSpace(cfg.Cwd),
			runtimeMode:        agentsvc.NormalizeRuntimeMode(cfg.RuntimeMode),
			model:              strings.TrimSpace(cfg.Profile.Model),
			effort:             strings.TrimSpace(cfg.Profile.Effort),
			serviceTier:        strings.TrimSpace(cfg.Profile.ServiceTier),
			developerInstr:     strings.TrimSpace(cfg.DeveloperInstructions),
			mcpEndpointURL:     strings.TrimSpace(cfg.MCPEndpointURL),
			mcpBearerToken:     strings.TrimSpace(cfg.MCPBearerToken),
			alive:              true,
		}, nil
	}

	proc, rootPID, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	if proc == nil || proc.Client == nil {
		return nil, errors.New("codex app-server client unavailable")
	}

	mode := agentsvc.NormalizeRuntimeMode(cfg.RuntimeMode)
	sandboxMode, _, approvalPolicy := ProtocolPoliciesForRuntimeMode(mode)
	model := strings.TrimSpace(cfg.Profile.Model)
	effort := strings.TrimSpace(cfg.Profile.Effort)
	serviceTier := strings.TrimSpace(cfg.Profile.ServiceTier)
	cwd := strings.TrimSpace(cfg.Cwd)

	var devInstr *string
	if trimmed := strings.TrimSpace(cfg.DeveloperInstructions); trimmed != "" {
		devInstr = protocol.Ptr(trimmed)
	}

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if d.svc != nil {
		d.svc.SyncCodexExtensionSkillRoots(rpcCtx, cwd)
	}

	var nativeThreadID string
	switch {
	case strings.TrimSpace(cfg.ForkFromNativeThreadID) != "":
		forkParams := protocol.ThreadForkParams{
			ThreadID:              strings.TrimSpace(cfg.ForkFromNativeThreadID),
			DeveloperInstructions: devInstr,
			ApprovalPolicy:        &approvalPolicy,
			Sandbox:               &sandboxMode,
		}
		if cwd != "" {
			forkParams.Cwd = protocol.Ptr(cwd)
		}
		if model != "" {
			forkParams.Model = protocol.Ptr(model)
		}
		if cfgJSON := ResumeEffortConfigJSON(effort); len(cfgJSON) > 0 {
			forkParams.Config = cfgJSON
		}
		resp, err := proc.Client.Thread.Fork(rpcCtx, forkParams)
		if err != nil {
			return nil, err
		}
		nativeThreadID = resp.Thread.ID
		if model == "" && resp.Model != "" {
			model = resp.Model
		}
		if effort == "" && resp.ReasoningEffort != nil {
			effort = string(*resp.ReasoningEffort)
		}

	case strings.TrimSpace(cfg.ResumeNativeThreadID) != "":
		resumeParams := protocol.ThreadResumeParams{
			ThreadID:              strings.TrimSpace(cfg.ResumeNativeThreadID),
			DeveloperInstructions: devInstr,
			ApprovalPolicy:        &approvalPolicy,
			Sandbox:               &sandboxMode,
			ExcludeTurns:          protocol.Ptr(true),
		}
		if cwd != "" {
			resumeParams.Cwd = protocol.Ptr(cwd)
		}
		// Explicitly pass both Model and Effort on thread/resume so local config.toml defaults cannot override them.
		if model != "" {
			resumeParams.Model = protocol.Ptr(model)
		}
		if cfgJSON := ResumeEffortConfigJSON(effort); len(cfgJSON) > 0 {
			resumeParams.Config = cfgJSON
		}
		resp, err := proc.Client.Thread.Resume(rpcCtx, resumeParams)
		if err != nil {
			return nil, err
		}
		nativeThreadID = resp.Thread.ID
		if model == "" && resp.Model != "" {
			model = resp.Model
		}
		if effort == "" && resp.ReasoningEffort != nil {
			effort = string(*resp.ReasoningEffort)
		}

	default:
		startParams := protocol.ThreadStartParams{
			DeveloperInstructions: devInstr,
			ApprovalPolicy:        &approvalPolicy,
			Sandbox:               &sandboxMode,
		}
		if cwd != "" {
			startParams.Cwd = protocol.Ptr(cwd)
		}
		if model != "" {
			startParams.Model = protocol.Ptr(model)
		}
		if cfgJSON := ResumeEffortConfigJSON(effort); len(cfgJSON) > 0 {
			startParams.Config = cfgJSON
		}
		resp, err := proc.Client.Thread.Start(rpcCtx, startParams)
		if err != nil {
			return nil, err
		}
		nativeThreadID = resp.Thread.ID
		if model == "" && resp.Model != "" {
			model = resp.Model
		}
		if effort == "" && resp.ReasoningEffort != nil {
			effort = string(*resp.ReasoningEffort)
		}
	}

	instID := strings.TrimSpace(cfg.ProviderInstanceID)
	if instID == "" {
		instID = "codex:default"
	}
	return &Session{
		driver:             d,
		sessionID:          cfg.SessionID,
		providerInstanceID: instID,
		serverID:           cfg.ServerID,
		nativeThreadID:     nativeThreadID,
		cwd:                cwd,
		runtimeMode:        mode,
		model:              model,
		effort:             effort,
		serviceTier:        serviceTier,
		developerInstr:     strings.TrimSpace(cfg.DeveloperInstructions),
		rootPID:            rootPID,
		alive:              true,
	}, nil
}

// ListModels returns available Codex models from the shared app-server.
func (d *Driver) ListModels(ctx context.Context, _ string) ([]agentsvc.ModelOption, error) {
	if d.svc != nil {
		return d.svc.ListCodexModels(ctx)
	}
	proc, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := proc.Client.Model.List(ctx, protocol.ModelListParams{})
	if err != nil {
		return nil, err
	}
	out := make([]agentsvc.ModelOption, 0, len(resp.Data))
	for _, m := range resp.Data {
		if m.Hidden {
			continue
		}
		efforts := make([]string, 0, len(m.SupportedReasoningEfforts))
		for _, opt := range m.SupportedReasoningEfforts {
			efforts = append(efforts, string(opt.ReasoningEffort))
		}
		out = append(out, agentsvc.ModelOption{
			ID:                     m.ID,
			Model:                  m.Model,
			DisplayName:            m.DisplayName,
			DefaultReasoningEffort: string(m.DefaultReasoningEffort),
			SupportedEfforts:       efforts,
			IsDefault:              m.IsDefault,
		})
	}
	return out, nil
}

// ListSkills queries Codex skills available for cwd.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentsvc.SkillMeta, error) {
	if d.svc != nil {
		return d.svc.ListCodexProjectSkills(ctx, cwd, false)
	}
	proc, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	cleanCwd := strings.TrimSpace(cwd)
	if cleanCwd != "" {
		cleanCwd = filepath.Clean(cleanCwd)
	}
	forceReload := false
	params := protocol.SkillsListParams{
		Cwds:        []string{cleanCwd},
		ForceReload: &forceReload,
	}
	if d.svc != nil {
		params.PerCwdExtraUserRoots = d.svc.CodexPerCwdExtraRoots(cleanCwd)
	}
	resp, err := proc.Client.Skills.List(ctx, params)
	if err != nil {
		return nil, err
	}
	var out []agentsvc.SkillMeta
	for _, entry := range resp.Data {
		for _, sk := range entry.Skills {
			if !sk.Enabled {
				continue
			}
			desc := sk.Description
			if sk.ShortDescription != nil && strings.TrimSpace(*sk.ShortDescription) != "" {
				desc = strings.TrimSpace(*sk.ShortDescription)
			}
			out = append(out, agentsvc.SkillMeta{
				Name:        sk.Name,
				Description: desc,
				Path:        sk.Path,
				Scope:       string(sk.Scope),
			})
		}
	}
	return out, nil
}

// Close marks the driver closed without killing a shared Service-owned app-server unless owned externally.
func (d *Driver) Close() error {
	d.closedMu.Lock()
	d.closed = true
	d.closedMu.Unlock()
	return nil
}

// Session implements agentsvc.ProviderSession over a Codex native thread.
type Session struct {
	driver             *Driver
	mu                 sync.Mutex
	sessionID          string
	providerInstanceID string
	serverID           string
	nativeThreadID     string
	cwd                string
	runtimeMode        string
	model              string
	effort             string
	serviceTier        string
	developerInstr     string
	mcpEndpointURL     string
	mcpBearerToken     string
	activeTurnID       string
	rootPID            int
	baselineDescendant map[int]bool
	alive              bool
}

func (s *Session) Driver() string             { return agentsvc.DriverCodex }
func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }
func (s *Session) ServerID() string           { return s.serverID }
func (s *Session) NativeThreadID() string     { return s.nativeThreadID }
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

// SwitchModelInSession performs a zero-restart hot switch; updated Model/Effort/ServiceTier
// are sent directly on subsequent TurnStartParams.
func (s *Session) SwitchModelInSession(_ context.Context, model, effort, serviceTier string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alive {
		return errors.New("codex session closed")
	}
	if trimmed := strings.TrimSpace(model); trimmed != "" {
		s.model = trimmed
	}
	if trimmed := strings.TrimSpace(effort); trimmed != "" {
		s.effort = trimmed
	}
	if trimmed := strings.TrimSpace(serviceTier); trimmed != "" {
		s.serviceTier = trimmed
	}
	return nil
}

// AttachMCP records the dynamic control gateway endpoint for the session (Codex also uses RegisterDynamicTool fast path).
func (s *Session) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcpEndpointURL = strings.TrimSpace(endpointURL)
	s.mcpBearerToken = strings.TrimSpace(bearerToken)
	return nil
}

// StartTurn sends TurnStartParams directly to the shared codex app-server (never calling thread/queue/add).
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if s.driver != nil && s.driver.svc != nil {
		s.mu.Lock()
		if !s.alive {
			s.mu.Unlock()
			return "", errors.New("codex session closed")
		}
		if strings.TrimSpace(req.Model) != "" {
			s.model = strings.TrimSpace(req.Model)
		}
		if strings.TrimSpace(req.Effort) != "" {
			s.effort = strings.TrimSpace(req.Effort)
		}
		if strings.TrimSpace(req.ServiceTier) != "" {
			s.serviceTier = strings.TrimSpace(req.ServiceTier)
		}
		if strings.TrimSpace(req.RuntimeMode) != "" {
			s.runtimeMode = agentsvc.NormalizeRuntimeMode(req.RuntimeMode)
		}
		if strings.TrimSpace(req.SessionID) == "" {
			req.SessionID = s.sessionID
		}
		if strings.TrimSpace(req.MCPEndpointURL) == "" {
			req.MCPEndpointURL = s.mcpEndpointURL
			req.MCPBearerToken = s.mcpBearerToken
		}
		s.mu.Unlock()

		updated, turnID, err := s.driver.svc.StartCodexDriverTurn(ctx, req)
		if err != nil {
			return "", err
		}
		s.mu.Lock()
		if tid := strings.TrimSpace(updated.ActiveNativeThreadID()); tid != "" {
			s.nativeThreadID = tid
		}
		s.activeTurnID = turnID
		s.mu.Unlock()
		return turnID, nil
	}

	proc, rootPID, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	if !s.alive {
		s.mu.Unlock()
		return "", errors.New("codex session closed")
	}
	effRootPID := s.rootPID
	if rootPID > 1 {
		effRootPID = rootPID
		s.rootPID = rootPID
	}
	effMode := s.runtimeMode
	if strings.TrimSpace(req.RuntimeMode) != "" {
		effMode = agentsvc.NormalizeRuntimeMode(req.RuntimeMode)
		s.runtimeMode = effMode
	}
	effModel := firstNonEmpty(req.Model, s.model)
	effEffort := firstNonEmpty(req.Effort, s.effort)
	effTier := firstNonEmpty(req.ServiceTier, s.serviceTier)
	if effModel != "" {
		s.model = effModel
	}
	if effEffort != "" {
		s.effort = effEffort
	}
	if effTier != "" {
		s.serviceTier = effTier
	}
	threadID := s.nativeThreadID
	cwd := s.cwd
	s.mu.Unlock()

	var baseline map[int]bool
	if effRootPID > 1 && s.driver.psFn != nil {
		if table, psErr := s.driver.psFn(ctx); psErr == nil {
			baseline = DescendantPIDSet(table, effRootPID)
		}
	}

	_, sandboxPolicy, approvalPolicy := ProtocolPoliciesForRuntimeMode(effMode)
	summaryMode := protocol.ReasoningSummaryModeAuto
	promptText := buildTurnPrompt(req)
	params := protocol.TurnStartParams{
		ThreadID:       threadID,
		ApprovalPolicy: &approvalPolicy,
		SandboxPolicy:  &sandboxPolicy,
		Summary:        &protocol.ReasoningSummaryWrapper{Value: summaryMode},
		Input:          buildUserInputs(promptText, req.Media, req.Skills, req.Mentions),
	}
	if cwd != "" {
		params.Cwd = protocol.Ptr(cwd)
	}
	if effModel != "" {
		params.Model = protocol.Ptr(effModel)
	}
	if effEffort != "" {
		re := protocol.ReasoningEffort(effEffort)
		params.Effort = &re
	}
	switch strings.ToLower(strings.TrimSpace(effTier)) {
	case string(protocol.ServiceTierFast), "priority":
		st := protocol.ServiceTierFast
		params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true, Value: &st}
	case "default", "standard", "none":
		params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
	}

	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if s.driver != nil && s.driver.svc != nil {
		s.driver.svc.SyncCodexExtensionSkillRoots(rpcCtx, s.cwd)
	}
	resp, err := proc.Client.Turn.Start(rpcCtx, params)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	s.activeTurnID = resp.Turn.ID
	s.baselineDescendant = baseline
	s.mu.Unlock()
	return resp.Turn.ID, nil
}

// SteerTurn steers an in-flight Codex turn via Turn.Steer (never thread/queue/add), or starts a new turn if idle.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if s.driver != nil && s.driver.svc != nil {
		if strings.TrimSpace(req.SessionID) == "" {
			req.SessionID = s.sessionID
		}
		_, turnID, steered, err := s.driver.svc.SteerCodexDriverTurn(ctx, req)
		if err != nil {
			return "", false, err
		}
		s.mu.Lock()
		if turnID != "" {
			s.activeTurnID = turnID
		}
		s.mu.Unlock()
		return turnID, steered, nil
	}

	s.mu.Lock()
	expectedTurnID := strings.TrimSpace(req.TurnIDHint)
	if expectedTurnID == "" {
		expectedTurnID = s.activeTurnID
	}
	threadID := s.nativeThreadID
	s.mu.Unlock()

	if expectedTurnID == "" {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}

	proc, _, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return "", false, err
	}
	clientMsgID := randomClientID()
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	resp, err := proc.Client.Turn.Steer(rpcCtx, protocol.TurnSteerParams{
		ThreadID:            threadID,
		ExpectedTurnID:      expectedTurnID,
		Input:               buildUserInputs(buildTurnPrompt(req), req.Media, req.Skills, req.Mentions),
		ClientUserMessageID: protocol.Ptr(clientMsgID),
	})
	if err != nil {
		return "", false, err
	}
	turnID := resp.TurnID
	if turnID == "" {
		turnID = expectedTurnID
	}
	s.mu.Lock()
	s.activeTurnID = turnID
	s.mu.Unlock()
	return turnID, true, nil
}

// InterruptTurn interrupts the active Codex turn and cleans up any lingering background test descendants
// spawned under the app-server process since turn start via a single batched process-table diff.
func (s *Session) InterruptTurn(ctx context.Context, turnID string) error {
	if s.driver != nil && s.driver.svc != nil {
		s.mu.Lock()
		s.activeTurnID = ""
		s.baselineDescendant = nil
		sid := s.sessionID
		s.mu.Unlock()
		return s.driver.svc.InterruptCodexDriverTurn(ctx, sid)
	}

	s.mu.Lock()
	effTurnID := strings.TrimSpace(turnID)
	if effTurnID == "" {
		effTurnID = s.activeTurnID
	}
	threadID := s.nativeThreadID
	rootPID := s.rootPID
	baseline := s.baselineDescendant
	s.activeTurnID = ""
	s.baselineDescendant = nil
	s.mu.Unlock()

	proc, liveRootPID, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return err
	}
	if liveRootPID > 1 {
		rootPID = liveRootPID
	}

	var interruptErr error
	if threadID != "" && effTurnID != "" {
		rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, interruptErr = proc.Client.Turn.Interrupt(rpcCtx, protocol.TurnInterruptParams{
			ThreadID: threadID,
			TurnID:   effTurnID,
		})
		cancel()
	}

	if rootPID > 1 && s.driver.psFn != nil && s.driver.killFn != nil {
		_, _ = ReapNewDescendants(ctx, rootPID, baseline, s.driver.psFn, s.driver.killFn)
	}
	return interruptErr
}

// ForkSession forks an existing Codex native thread.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	proc, _, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	srcThreadID := strings.TrimSpace(opts.SourceNativeThreadID)
	if srcThreadID == "" {
		srcThreadID = s.nativeThreadID
	}
	mode := opts.RuntimeMode
	if strings.TrimSpace(mode) == "" {
		mode = s.runtimeMode
	}
	sandboxMode, _, approvalPolicy := ProtocolPoliciesForRuntimeMode(mode)
	params := protocol.ThreadForkParams{
		ThreadID:       srcThreadID,
		ApprovalPolicy: &approvalPolicy,
		Sandbox:        &sandboxMode,
	}
	if strings.TrimSpace(opts.Cwd) != "" {
		params.Cwd = protocol.Ptr(strings.TrimSpace(opts.Cwd))
	}
	if strings.TrimSpace(opts.Model) != "" {
		params.Model = protocol.Ptr(strings.TrimSpace(opts.Model))
	}
	if cfgJSON := ResumeEffortConfigJSON(opts.Effort); len(cfgJSON) > 0 {
		params.Config = cfgJSON
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	resp, err := proc.Client.Thread.Fork(rpcCtx, params)
	if err != nil {
		return "", err
	}
	return resp.Thread.ID, nil
}

// Close marks the logical Codex session closed while keeping the shared app-server warm for siblings.
func (s *Session) Close() error {
	s.mu.Lock()
	s.alive = false
	s.activeTurnID = ""
	s.baselineDescendant = nil
	s.mu.Unlock()
	return nil
}

// ProtocolPoliciesForRuntimeMode maps Kong's canonical RuntimeMode ("full-access", "workspace-write", "read-only")
// to Codex protocol SandboxMode, SandboxPolicy, and AskForApproval values.
func ProtocolPoliciesForRuntimeMode(mode string) (protocol.SandboxMode, protocol.SandboxPolicy, protocol.AskForApproval) {
	sandboxStr, approvalStr := agentsvc.RuntimeModeToCodexPolicies(mode)
	var approval protocol.AskForApproval
	if approvalStr == "never" {
		approval = protocol.AskForApproval(protocol.ApprovalPolicyNever)
	} else {
		approval = protocol.AskForApproval(protocol.ApprovalPolicyOnRequest)
	}
	switch sandboxStr {
	case "read-only":
		return protocol.SandboxModeReadOnly, protocol.SandboxPolicyReadOnly{}, approval
	case "workspace-write":
		return protocol.SandboxModeWorkspaceWrite, protocol.SandboxPolicyWorkspaceWrite{}, approval
	default:
		return protocol.SandboxModeDangerFullAccess, protocol.SandboxPolicyDangerFullAccess{}, approval
	}
}

// ResumeEffortConfigJSON builds the Config override passed on ThreadResumeParams / ThreadStartParams
// so local `~/.codex/config.toml` defaults cannot silently override the session's active reasoning effort.
func ResumeEffortConfigJSON(effort string) json.RawMessage {
	clean := strings.TrimSpace(effort)
	if clean == "" {
		return nil
	}
	raw, err := json.Marshal(map[string]any{
		"model_reasoning_effort": clean,
	})
	if err != nil {
		return nil
	}
	return raw
}

// ParseProcessTable parses `ps -axo pid=,ppid=,comm=` output lines into ProcessEntry records.
func ParseProcessTable(raw string) []ProcessEntry {
	lines := strings.Split(raw, "\n")
	entries := make([]ProcessEntry, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		comm := ""
		if len(fields) >= 3 {
			comm = strings.Join(fields[2:], " ")
		}
		entries = append(entries, ProcessEntry{
			PID:  pid,
			PPID: ppid,
			Comm: comm,
		})
	}
	return entries
}

// DescendantPIDSet returns all transitive child PIDs strictly below rootPID (excluding rootPID itself).
func DescendantPIDSet(entries []ProcessEntry, rootPID int) map[int]bool {
	if rootPID <= 1 || len(entries) == 0 {
		return nil
	}
	children := make(map[int][]int, len(entries))
	for _, e := range entries {
		if e.PID > 1 && e.PPID > 0 && e.PID != e.PPID {
			children[e.PPID] = append(children[e.PPID], e.PID)
		}
	}
	desc := make(map[int]bool)
	queue := append([]int(nil), children[rootPID]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if desc[cur] || cur == rootPID {
			continue
		}
		desc[cur] = true
		queue = append(queue, children[cur]...)
	}
	return desc
}

// ReapNewDescendants diffs a single batched process snapshot against baseline and sends SIGTERM
// strictly to newly spawned descendants of rootPID (never touching rootPID or unrelated system processes).
func ReapNewDescendants(
	ctx context.Context,
	rootPID int,
	baseline map[int]bool,
	psFn func(context.Context) ([]ProcessEntry, error),
	killFn func(int, syscall.Signal) error,
) ([]int, error) {
	if rootPID <= 1 || psFn == nil || killFn == nil {
		return nil, nil
	}
	entries, err := psFn(ctx)
	if err != nil {
		return nil, err
	}
	current := DescendantPIDSet(entries, rootPID)
	var reaped []int
	for pid := range current {
		if baseline != nil && baseline[pid] {
			continue
		}
		_ = killFn(pid, syscall.SIGTERM)
		reaped = append(reaped, pid)
	}
	return reaped, nil
}

func buildTurnPrompt(req agentsvc.ProviderTurnRequest) string {
	var buf bytes.Buffer
	if req.Handoff != nil {
		buf.WriteString(agentsvc.FormatHandoffContext(*req.Handoff))
		buf.WriteString("\n\n")
	}
	for _, extra := range req.AppendContext {
		trimmed := strings.TrimSpace(extra)
		if trimmed != "" {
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

func buildUserInputs(prompt string, media []agentsvc.MediaInput, skills []agentsvc.SkillInput, mentions []agentsvc.MentionInput) []protocol.UserInput {
	var inputs []protocol.UserInput
	if strings.TrimSpace(prompt) != "" || (len(media) == 0 && len(skills) == 0 && len(mentions) == 0) {
		inputs = append(inputs, &protocol.TextUserInput{Text: prompt})
	}
	for _, m := range media {
		path := strings.TrimSpace(m.Path)
		if path == "" {
			continue
		}
		inputs = append(inputs, &protocol.LocalImageUserInput{Path: path})
	}
	for _, sk := range skills {
		if strings.TrimSpace(sk.Name) == "" || strings.TrimSpace(sk.Path) == "" {
			continue
		}
		inputs = append(inputs, &protocol.SkillUserInput{
			Name: strings.TrimSpace(sk.Name),
			Path: strings.TrimSpace(sk.Path),
		})
	}
	for _, mn := range mentions {
		if strings.TrimSpace(mn.Name) == "" || strings.TrimSpace(mn.Path) == "" {
			continue
		}
		inputs = append(inputs, &protocol.MentionUserInput{
			Name: strings.TrimSpace(mn.Name),
			Path: strings.TrimSpace(mn.Path),
		})
	}
	return inputs
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func randomClientID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "steer-" + hex.EncodeToString(b[:])
}
