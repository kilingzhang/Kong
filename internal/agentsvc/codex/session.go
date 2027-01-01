//go:build !ios && !android

package codex

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type liveItemTrack struct {
	phase        string
	kind         string
	changes      []agentproto.FileChangeMeta
	contentIndex int64
	hasReasoning bool
}

// Session implements agentsvc.ProviderSession over a Codex native thread.
type Session struct {
	driver             *Driver
	mu                 sync.Mutex
	sessionID          string
	providerInstanceID string
	nativeThreadID     string
	cwd                string
	runtimeMode        string
	model              string
	effort             string
	serviceTier        string
	developerInstr     string
	mcpEndpointURL     string
	mcpBearerToken     string
	toolsSig           string
	activeTurnID       string
	rootPID            int
	baselineDescendant map[int]bool
	alive              bool
	onEvent            func(agentproto.SessionEvent)
	onStep             func(agentsvc.StepEvent)
	onApproval         func(context.Context, agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)
	liveItems          map[string]*liveItemTrack
	tokenUsage         *agentproto.TokenUsageSnapshot
	turnDiff           string
}

func (s *Session) Driver() string             { return agentproto.DriverCodex }
func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }
func (s *Session) NativeThreadID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nativeThreadID != "" {
		return s.nativeThreadID
	}
	if s.driver != nil && s.driver.svc != nil && s.sessionID != "" {
		if sess, _, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if tid := sess.NativeThreadIDForEngine(agentproto.EngineCodex); tid != "" {
				return tid
			}
		}
	}
	return ""
}
func (s *Session) Cwd() string         { return s.cwd }
func (s *Session) RuntimeMode() string { return s.runtimeMode }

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

func (s *Session) currentActiveTurnID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeTurnID
}

func (s *Session) clearActiveTurn() {
	s.mu.Lock()
	s.activeTurnID = ""
	s.baselineDescendant = nil
	s.mu.Unlock()
}

// SwitchModelInSession performs a zero-restart hot switch; updated fields apply on the next TurnStartParams.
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

// AttachMCP updates the session's control gateway endpoint and bearer token.
func (s *Session) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	s.mcpEndpointURL = strings.TrimSpace(endpointURL)
	s.mcpBearerToken = strings.TrimSpace(bearerToken)
	s.mu.Unlock()
	return nil
}

// StartTurn ensures the backing Codex thread is prepared and dispatches turn/start.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if s.driver.svc != nil {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if err := s.driver.svc.CheckCreationPolicy(sess, proj); err != nil {
				return "", err
			}
		}
	}
	proc, _, rootPID, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.driver, s.providerInstanceID, s.cwd)
		if resolveErr != nil {
			return "", resolveErr
		}
		req.Model = resolved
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
	if strings.TrimSpace(req.RuntimeModeOverride) != "" {
		effMode = agentproto.NormalizeRuntimeMode(req.RuntimeModeOverride)
	} else if strings.TrimSpace(req.RuntimeMode) != "" {
		effMode = agentproto.NormalizeRuntimeMode(req.RuntimeMode)
		s.runtimeMode = effMode
	}
	effModel := agentsvc.FirstNonEmptyTrimmed(req.Model, s.model)
	effEffort := agentsvc.FirstNonEmptyTrimmed(req.Effort, s.effort)
	effTier := agentsvc.FirstNonEmptyTrimmed(req.ServiceTier, s.serviceTier)
	if effModel != "" {
		s.model = effModel
	}
	if effEffort != "" {
		s.effort = effEffort
	}
	if effTier != "" {
		s.serviceTier = effTier
	}
	if strings.TrimSpace(req.MCPEndpointURL) != "" {
		s.mcpEndpointURL = strings.TrimSpace(req.MCPEndpointURL)
		s.mcpBearerToken = strings.TrimSpace(req.MCPBearerToken)
	}
	if strings.TrimSpace(req.ToolsSignature) != "" {
		s.toolsSig = strings.TrimSpace(req.ToolsSignature)
	}
	mcpURL, mcpToken, toolsSig := s.mcpEndpointURL, s.mcpBearerToken, s.toolsSig
	threadID := s.nativeThreadID
	cwd := s.cwd
	sid := s.sessionID
	s.mu.Unlock()

	if s.driver.svc != nil && sid != "" {
		var resolvedModel, resolvedEffort string
		threadID, resolvedModel, resolvedEffort, err = s.prepareHostThread(ctx, prepareHostThreadOptions{
			proc:      proc,
			req:       req,
			effModel:  effModel,
			effEffort: effEffort,
			effMode:   effMode,
			mcpURL:    mcpURL,
			mcpToken:  mcpToken,
			toolsSig:  toolsSig,
		})
		if err != nil {
			return "", formatCodexRPCError(err)
		}
		if effModel == "" && resolvedModel != "" {
			effModel = resolvedModel
		}
		if effEffort == "" && resolvedEffort != "" {
			effEffort = resolvedEffort
		}
		if latest, _, ok := s.driver.svc.FindSessionByID(sid); ok {
			if cwd == "" {
				cwd = latest.WorktreePath
			}
			if latest.NativeThreadIDForEngine(agentproto.EngineCodex) != threadID {
				_, _, _ = s.driver.svc.UpdateSessionAny(sid, false, func(st *agentproto.Session) bool {
					st.BindProviderThread(agentproto.DriverCodex, s.providerInstanceID, threadID, time.Now().UnixMilli())
					return true
				})
			}
		}
		s.mu.Lock()
		s.nativeThreadID = threadID
		s.mu.Unlock()
		s.driver.registerSession(s)
	} else {
		if err := s.driver.ensureClientReady(ctx, proc); err != nil {
			return "", err
		}
	}

	var baseline map[int]bool
	if effRootPID > 1 && s.driver.psFn != nil {
		if table, psErr := s.driver.psFn(ctx); psErr == nil {
			baseline = agentsvc.DescendantPIDSet(table, effRootPID)
		}
	}

	params, promptText, appliedFast := s.buildTurnStartParams(ctx, turnStartParamsInput{
		proc:      proc,
		req:       req,
		threadID:  threadID,
		cwd:       cwd,
		effModel:  effModel,
		effEffort: effEffort,
		effTier:   effTier,
		effMode:   effMode,
	})
	if s.driver.svc != nil && sid != "" {
		s.driver.svc.RecordCodexWireRPC(sid, threadID, "turn/start", effModel, effEffort, "turn/start", promptText)
	}
	if req.OnTurnStartSent != nil && !req.OnTurnStartSent() {
		return "", agentsvc.ErrTurnStartAbortedBeforeSend
	}
	resp, err := withAppServerDeadline(s.driver, ctx, proc, "turn/start", func(rpcCtx context.Context) (protocol.TurnStartResponse, error) {
		return proc.Client.Turn.Start(rpcCtx, params)
	})
	if err != nil {
		err = formatCodexRPCError(err)
		if s.driver.svc != nil && sid != "" {
			if sess, _, ok := s.driver.svc.FindSessionByID(sid); ok {
				s.driver.svc.DiagOperationFailure("turn.start_failed", "turn/start", sess, err)
			}
		}
		return "", err
	}
	s.driver.turnTrack.markPromptPending(threadID, resp.Turn.ID)
	s.mu.Lock()
	s.activeTurnID = resp.Turn.ID
	s.baselineDescendant = baseline
	s.mu.Unlock()

	if s.driver.svc != nil && sid != "" {
		if appliedFast {
			s.driver.svc.RecordTurnSpeedTier(sid, resp.Turn.ID, "fast")
		} else if params.ServiceTier.Present {
			s.driver.svc.RecordTurnSpeedTier(sid, resp.Turn.ID, "standard")
		}
	}
	return resp.Turn.ID, nil
}

type prepareHostThreadOptions struct {
	proc      *appserver.Process
	req       agentsvc.ProviderTurnRequest
	effModel  string
	effEffort string
	effMode   string
	mcpURL    string
	mcpToken  string
	toolsSig  string
}

type turnStartParamsInput struct {
	proc      *appserver.Process
	req       agentsvc.ProviderTurnRequest
	threadID  string
	cwd       string
	effModel  string
	effEffort string
	effTier   string
	effMode   string
}

func (s *Session) prepareHostThread(rpcCtx context.Context, opts prepareHostThreadOptions) (string, string, string, error) {
	sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID)
	if !ok {
		return "", "", "", agentsvc.ErrSessionNotFound
	}
	proj.RootPath = agentsvc.FirstNonEmptyTrimmed(s.cwd, s.driver.svc.ResolveSessionCwd(sess, proj))
	plan := agentsvc.TurnPlan{
		ProfileOverride:     opts.req.ProfileOverride,
		RuntimeModeOverride: opts.req.RuntimeModeOverride,
		PromptPrefix:        opts.req.PromptPrefix,
		AppendContext:       slices.Clone(opts.req.AppendContext),
		UserTurnContext:     slices.Clone(opts.req.UserTurnContext),
		IsSchedulerTurn:     opts.req.IsSchedulerTurn,
	}
	devInstr, hasScheduled := s.driver.svc.ComposeCodexDeveloperInstructions(sess, proj, plan, opts.req.Profile)
	// A bot hears what changed in its block with each message, so a new block
	// is no reason to load its conversation again.
	keepExistingDevInstr := sess.IsBotChat() || !hasScheduled && hasActiveSchedulerReusingDevInstr(sess)
	threadID, resolvedModel, resolvedEffort, err := s.driver.ensureThreadForSessionWithMCP(rpcCtx, codexThreadEnsureParams{
		proc:                 opts.proc,
		sess:                 sess,
		proj:                 proj,
		model:                opts.effModel,
		effort:               opts.effEffort,
		runtimeMode:          opts.effMode,
		mcpEndpoint:          opts.mcpURL,
		mcpToken:             opts.mcpToken,
		toolsSig:             opts.toolsSig,
		devInstr:             devInstr,
		keepExistingDevInstr: keepExistingDevInstr,
	})
	if err != nil {
		return "", "", "", err
	}
	if opts.req.ResourceDiagnosticID != "" && sess.ActiveNativeThreadID() != "" && threadID != sess.ActiveNativeThreadID() {
		return "", "", "", errors.New("Codex resumed a different native thread")
	}
	return threadID, resolvedModel, resolvedEffort, nil
}

func (s *Session) buildTurnStartParams(rpcCtx context.Context, in turnStartParamsInput) (protocol.TurnStartParams, string, bool) {
	_, sandboxPolicy, approvalPolicy := ProtocolPoliciesForRuntimeMode(in.effMode)
	approvalsReviewer := ApprovalsReviewerForRuntimeMode(in.effMode)
	if s.driver != nil && s.driver.svc != nil {
		if _, talks := s.driver.svc.TalkerSetup(s.sessionID); talks {
			// A bot only talks in its chat. Whatever tool of its own Codex
			// still offers there can change nothing, and asks nobody to be
			// let: that is work, and work is a helper's. Kong's tools do not
			// go by this.
			sandboxPolicy, approvalPolicy = protocol.SandboxPolicyReadOnly{}, protocol.AskForApproval(protocol.ApprovalPolicyNever)
			approvalsReviewer = protocol.ApprovalsReviewerUser
		}
		if lock := s.driver.svc.StepLock(s.sessionID); lock != nil {
			// Nobody asked for this work, so nobody is asked to let it do more.
			sandboxPolicy, approvalPolicy = stepPolicy(lock), protocol.AskForApproval(protocol.ApprovalPolicyNever)
			approvalsReviewer = protocol.ApprovalsReviewerUser
		}
	}
	summaryMode := protocol.ReasoningSummaryModeAuto
	promptText := buildTurnPrompt(in.req)
	params := protocol.TurnStartParams{
		ThreadID:          in.threadID,
		ApprovalPolicy:    &approvalPolicy,
		ApprovalsReviewer: &approvalsReviewer,
		SandboxPolicy:     &sandboxPolicy,
		Summary:           &protocol.ReasoningSummaryWrapper{Value: summaryMode},
		Input:             buildTurnInputs(promptText, in.req.Media, in.req.Skills, in.req.Mentions),
	}
	if in.cwd != "" {
		params.Cwd = protocol.Ptr(in.cwd)
	}
	if in.effModel != "" {
		params.Model = protocol.Ptr(in.effModel)
	}
	effortToSend := strings.TrimSpace(in.effEffort)
	if effortToSend == "" && in.effModel != "" && s.driver != nil {
		// Without an explicit effort, Codex falls back to config.toml which may name an
		// effort the chosen model rejects (#45953). Send the catalog default when known.
		effortToSend = s.driver.defaultReasoningEffortForModel(in.effModel)
	}
	if re := normalizeCodexEffort(effortToSend); re != nil {
		params.Effort = re
	}
	appliedFast := false
	switch strings.ToLower(strings.TrimSpace(in.effTier)) {
	case string(protocol.ServiceTierFast), "priority":
		if s.driver.agentModelSupportsFast(rpcCtx, in.proc, in.effModel) {
			st := protocol.ServiceTierFast
			params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true, Value: &st}
			appliedFast = true
		} else {
			params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
		}
	case "default", "standard", "none":
		params.ServiceTier = protocol.OptionalNullable[protocol.ServiceTier]{Present: true}
	}
	return params, promptText, appliedFast
}

// SteerTurn steers an active turn via Turn.Steer (falling back to idle when the turn is no longer active).
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.mu.Lock()
	expectedTurnID := strings.TrimSpace(req.TurnIDHint)
	if expectedTurnID == "" {
		expectedTurnID = s.activeTurnID
	}
	threadID := s.nativeThreadID
	sid := s.sessionID
	s.mu.Unlock()
	if s.driver.svc != nil && sid != "" {
		if expectedTurnID == "" {
			expectedTurnID = s.driver.svc.ActiveTurnForSession(sid)
		}
		if threadID == "" {
			if sess, _, ok := s.driver.svc.FindSessionByID(sid); ok {
				threadID = sess.ActiveNativeThreadID()
			}
		}
	}

	rawPrompt := agentsvc.FirstNonEmptyTrimmed(req.RawPrompt, req.Prompt)
	isInternalSteer := strings.HasPrefix(strings.TrimSpace(rawPrompt), "<kong_scheduler_context>") &&
		len(req.Media) == 0 && len(req.Attachments) == 0 && len(req.Skills) == 0 && len(req.Mentions) == 0

	if expectedTurnID == "" || threadID == "" {
		if s.driver.svc != nil {
			return "", false, nil
		}
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}

	proc, _, _, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return "", false, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if s.driver.svc == nil {
		if err := dEnsureClientReady(s.driver, rpcCtx, proc); err != nil {
			return "", false, err
		}
	}

	wirePrompt := buildTurnPrompt(req)
	clientMsgID := strings.TrimSpace(req.ClientMessageID)
	if clientMsgID == "" {
		clientMsgID = randomClientID()
		if isInternalSteer {
			clientMsgID = agentsvc.NewEntityID("internal-steer")
		}
	}
	if !isInternalSteer {
		s.driver.turnTrack.registerPendingSteer(threadID, expectedTurnID, clientMsgID)
	}
	if s.driver.svc != nil && sid != "" {
		if isInternalSteer {
			s.driver.svc.RecordSteeredTurnMarker(agentsvc.SteeredTurnMarkerInput{
				SessionID: sid,
				TurnID:    expectedTurnID,
				ClientID:  clientMsgID,
			})
		} else {
			s.driver.svc.RecordSteeredTurnMarker(agentsvc.SteeredTurnMarkerInput{
				SessionID:   sid,
				TurnID:      expectedTurnID,
				ClientID:    clientMsgID,
				Prompt:      rawPrompt,
				Attachments: req.Attachments,
				Media:       req.Media,
				Skills:      req.Skills,
				Mentions:    req.Mentions,
			})
		}
		label := "turn/steer"
		if isInternalSteer {
			label = "turn/steer (internal)"
		}
		s.driver.svc.RecordCodexWireRPC(sid, threadID, "turn/steer", agentsvc.FirstNonEmptyTrimmed(req.Model, s.CurrentModel()), agentsvc.FirstNonEmptyTrimmed(req.Effort, s.CurrentEffort()), label, wirePrompt)
	}

	resp, err := proc.Client.Turn.Steer(rpcCtx, protocol.TurnSteerParams{
		ThreadID:            threadID,
		ExpectedTurnID:      expectedTurnID,
		Input:               buildTurnInputs(wirePrompt, req.Media, req.Skills, req.Mentions),
		ClientUserMessageID: protocol.Ptr(clientMsgID),
	})
	if err != nil {
		if !isInternalSteer {
			s.driver.turnTrack.removePendingSteer(threadID, expectedTurnID, clientMsgID)
		}
		if s.driver.svc != nil && sid != "" {
			s.driver.svc.RemoveSteeredTurnMarker(sid, clientMsgID)
			if isInactiveTurnError(err) {
				return "", false, nil
			}
		}
		return "", false, err
	}
	turnID := agentsvc.FirstNonEmptyTrimmed(resp.TurnID, expectedTurnID)
	if !isInternalSteer && turnID != expectedTurnID {
		s.driver.turnTrack.updateSteerTurn(threadID, expectedTurnID, turnID, clientMsgID)
	}
	if s.driver.svc != nil && sid != "" && turnID != expectedTurnID {
		s.driver.svc.UpdateSteeredTurnMarkerTurnID(sid, clientMsgID, turnID)
	}
	if s.driver.svc != nil && sid != "" {
		s.driver.svc.FlushTurn(sid, expectedTurnID)
		if turnID != "" && turnID != expectedTurnID {
			s.driver.svc.FlushTurn(sid, turnID)
		}
	}
	s.mu.Lock()
	s.activeTurnID = turnID
	s.mu.Unlock()
	return turnID, true, nil
}

// InterruptTurn interrupts the active Codex turn, notifies subagents, and reaps new test descendants.
func (s *Session) InterruptTurn(ctx context.Context, turnID string) error {
	s.mu.Lock()
	effTurnID := strings.TrimSpace(turnID)
	if effTurnID == "" {
		effTurnID = s.activeTurnID
	}
	threadID := s.nativeThreadID
	sid := s.sessionID
	rootPID := s.rootPID
	baseline := s.baselineDescendant
	s.activeTurnID = ""
	s.baselineDescendant = nil
	s.mu.Unlock()

	if s.driver.svc != nil && sid != "" {
		if threadID == "" {
			if sess, _, ok := s.driver.svc.FindSessionByID(sid); ok {
				threadID = sess.ActiveNativeThreadID()
			}
		}
		if effTurnID == "" {
			effTurnID = s.driver.svc.ActiveTurnForSession(sid)
		}
		if threadID != "" {
			s.driver.svc.MarkAncestorTurnInterrupted(threadID, effTurnID)
		}
		s.driver.svc.InterruptSubagentDescendants(ctx, sid)
	}

	proc, _, liveRootPID, err := s.driver.ensureProcess(ctx)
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
		_, _ = agentsvc.ReapNewDescendants(ctx, rootPID, baseline, s.driver.psFn, s.driver.killFn)
	}
	return interruptErr
}

// ForkSession forks an existing Codex native thread.
func (s *Session) ForkSession(ctx context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	var developerInstructions *string
	forkSel := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             agentproto.DriverCodex,
		ProviderInstanceID: s.providerInstanceID,
		Model:              strings.TrimSpace(opts.Model),
		Effort:             strings.TrimSpace(opts.Effort),
	})
	if s.driver.svc != nil {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if err := s.driver.svc.CheckCreationPolicy(sess, proj); err != nil {
				return "", err
			}
			forkSel, _ = agentsvc.ForkSelectionProfiles(sess, opts.Model, opts.Effort)
			instructions, _ := s.driver.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, forkSel)
			developerInstructions = protocol.Ptr(instructions)
		}
	}
	proc, _, _, err := s.driver.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	if err := s.driver.ensureClientReady(ctx, proc); err != nil {
		return "", err
	}
	srcThreadID := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(opts.SourceNativeThreadID), s.NativeThreadID())
	mode := agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(opts.RuntimeMode), s.runtimeMode)
	sandboxMode, _, approvalPolicy := ProtocolPoliciesForRuntimeMode(mode)
	params := protocol.ThreadForkParams{
		ThreadID:              srcThreadID,
		DeveloperInstructions: developerInstructions,
		ApprovalPolicy:        &approvalPolicy,
		Sandbox:               &sandboxMode,
	}
	if strings.TrimSpace(opts.Cwd) != "" {
		params.Cwd = protocol.Ptr(strings.TrimSpace(opts.Cwd))
	}
	if strings.TrimSpace(forkSel.Model) != "" {
		params.Model = protocol.Ptr(strings.TrimSpace(forkSel.Model))
	}
	if cfgJSON := agentsvc.CodexResumeEffortConfig(s.driver.effectiveCodexEffort(forkSel.Model, forkSel.Effort)); len(cfgJSON) > 0 {
		params.Config = cfgJSON
	}
	// Only the new thread ID is used, so skip the full-history payload.
	if s.driver.ProtocolProfile().UsePaginatedHydration {
		params.ExcludeTurns = protocol.Ptr(true)
	}
	resp, err := withAppServerDeadline(s.driver, ctx, proc, "thread/fork", func(rpcCtx context.Context) (protocol.ThreadForkResponse, error) {
		return proc.Client.Thread.Fork(rpcCtx, params)
	})
	if err != nil {
		return "", formatCodexRPCError(err)
	}
	s.driver.markThreadLoaded(resp.Thread.ID)
	return resp.Thread.ID, nil
}

func formatCodexRPCError(err error) error {
	if err == nil {
		return nil
	}
	if formatted, ok := FormatManagedRequirementError(err.Error()); ok {
		return errors.New(formatted)
	}
	return err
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

// ProtocolPoliciesForRuntimeMode maps Kong's canonical RuntimeMode to Codex protocol sandbox and approval policies.
func ProtocolPoliciesForRuntimeMode(mode string) (protocol.SandboxMode, protocol.SandboxPolicy, protocol.AskForApproval) {
	sandboxStr, approvalStr := agentproto.RuntimeModeToCodexPolicies(mode)
	var approval protocol.AskForApproval
	switch approvalStr {
	case "never":
		approval = protocol.AskForApproval(protocol.ApprovalPolicyNever)
	case "untrusted":
		approval = protocol.AskForApproval(protocol.ApprovalPolicyUntrusted)
	default:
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

// ApprovalsReviewerForRuntimeMode names who reviews Codex approval requests for a
// runtime mode. It mirrors T3's per-mode turn defaults: only the Auto mode routes
// approvals to Codex's automatic reviewer, and every other mode keeps manual
// review. Every turn sends it because the app-server default depends on the
// account: Codex CLI 0.175.0 routes eligible OpenAI sessions to auto_review.
func ApprovalsReviewerForRuntimeMode(mode string) protocol.ApprovalsReviewer {
	if agentproto.NormalizeRuntimeMode(mode) == agentproto.RuntimeModeAuto {
		return protocol.ApprovalsReviewerAutoReview
	}
	return protocol.ApprovalsReviewerUser
}

func hasActiveSchedulerReusingDevInstr(sess agentproto.Session) bool {
	if sess.Schedulers.Goal != nil && strings.EqualFold(strings.TrimSpace(sess.Schedulers.Goal.Status), "active") {
		return true
	}
	return false
}

func dEnsureClientReady(d *Driver, ctx context.Context, proc *appserver.Process) error {
	return d.ensureClientReady(ctx, proc)
}

func isInactiveTurnError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var rpcErr *protocol.RPCError
	msg := strings.ToLower(err.Error())
	if errors.As(err, &rpcErr) {
		msg = strings.ToLower(rpcErr.Message())
	}
	for _, needle := range []string{
		"inactive",
		"no active turn",
		"not running",
		"not in progress",
		"already completed",
		"already finished",
		"already ended",
		"turn finished",
		"turn completed",
		"expectedturnid",
		"expected turn",
		"turn mismatch",
		"turn not found",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func buildTurnPrompt(req agentsvc.ProviderTurnRequest) string {
	var parts []string
	if req.Handoff != nil {
		if h := strings.TrimSpace(agentsvc.FormatHandoffContext(*req.Handoff)); h != "" {
			parts = append(parts, h)
		}
	}
	for _, extra := range req.UserTurnContext {
		if wrapped := agentsvc.WrapSchedulerContext(extra); wrapped != "" {
			parts = append(parts, wrapped)
		}
	}
	if wrapped := agentsvc.WrapSchedulerContext(req.ExtraContext); wrapped != "" {
		parts = append(parts, wrapped)
	}
	prompt := agentsvc.FirstNonEmptyTrimmed(req.Prompt, req.RawPrompt)
	parts = append(parts, prompt)
	return strings.Join(parts, "\n\n")
}

func randomClientID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "steer-" + hex.EncodeToString(b[:])
}
