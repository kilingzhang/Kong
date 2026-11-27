//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/redact"
)

// StartCodexDriverTurn executes a Codex turn through Service's shared codex app-server runtime.
// Called exclusively by the Codex ProviderDriver so core turn orchestration stays single-path.
func (s *Service) StartCodexDriverTurn(ctx context.Context, req ProviderTurnRequest) (Session, string, error) {
	sess, proj, ok := s.store.FindSession(req.SessionID)
	if !ok {
		return Session{}, "", ErrSessionNotFound
	}
	cwd := s.resolveSessionCwd(sess, proj)
	effProfile := req.Profile.Clone()
	if effProfile.Driver == "" {
		effProfile = sess.UserSelection.Clone()
	}
	if strings.TrimSpace(req.Model) != "" {
		effProfile.Model = strings.TrimSpace(req.Model)
	}
	if strings.TrimSpace(req.Effort) != "" {
		effProfile.Effort = strings.TrimSpace(req.Effort)
	}
	if strings.TrimSpace(req.ServiceTier) != "" {
		effProfile.ServiceTier = strings.TrimSpace(req.ServiceTier)
	}
	if strings.TrimSpace(req.AppendPrompt) != "" {
		effProfile.AppendPrompt = strings.TrimSpace(req.AppendPrompt)
	}
	effProfile = NormalizeExecutionProfile(effProfile)

	plan := TurnPlan{
		ProfileOverride:     req.ProfileOverride,
		RuntimeModeOverride: req.RuntimeModeOverride,
		PromptPrefix:        req.PromptPrefix,
		AppendContext:       slices.Clone(req.AppendContext),
		UserTurnContext:     slices.Clone(req.UserTurnContext),
		AllowedTools:        slices.Clone(req.AllowedTools),
		IsSchedulerTurn:     req.IsSchedulerTurn,
	}
	opts := TurnOptions{
		Model:                effProfile.Model,
		ReasoningEffort:      effProfile.Effort,
		ServiceTier:          effProfile.ServiceTier,
		RuntimeMode:          req.RuntimeMode,
		TitleSeed:            req.TitleSeed,
		Attachments:          slices.Clone(req.Attachments),
		Media:                slices.Clone(req.Media),
		Skills:               slices.Clone(req.Skills),
		Mentions:             slices.Clone(req.Mentions),
		ProfileOverride:      req.ProfileOverride,
		AppendContext:        slices.Clone(req.AppendContext),
		UserTurnContext:      slices.Clone(req.UserTurnContext),
		AllowedTools:         slices.Clone(req.AllowedTools),
		Handoff:              req.Handoff,
		IsSchedulerTurn:      req.IsSchedulerTurn,
		resourceDiagnosticID: req.ResourceDiagnosticID,
		runtimeModeOverride:  req.RuntimeModeOverride,
		appendPrompt:         req.AppendPrompt,
	}
	prompt := req.RawPrompt
	if prompt == "" {
		prompt = req.Prompt
	}
	return s.startCodexTurn(ctx, codexTurnStartInput{
		sess:                sess,
		proj:                proj,
		cwd:                 cwd,
		prompt:              prompt,
		opts:                opts,
		plan:                plan,
		effProfile:          effProfile,
		effRuntime:          NormalizeRuntimeMode(firstNonEmptyString(req.RuntimeModeOverride, req.RuntimeMode, sess.RuntimeMode)),
		handoff:             req.Handoff,
		isScheduledOverride: req.IsScheduledOverride,
		mcpEndpoint:         req.MCPEndpointURL,
		mcpToken:            req.MCPBearerToken,
		toolsSig:            req.ToolsSignature,
	})
}

// SteerCodexDriverTurn injects a user or internal steering message into a running Codex turn.
func (s *Service) SteerCodexDriverTurn(ctx context.Context, req ProviderTurnRequest) (Session, string, bool, error) {
	sess, _, ok := s.store.FindSession(req.SessionID)
	if !ok {
		return Session{}, "", false, ErrSessionNotFound
	}
	rawPrompt := req.RawPrompt
	if rawPrompt == "" {
		rawPrompt = req.Prompt
	}
	// Internal scheduler steer (non-user bubble): send directly to Codex Turn.Steer without
	// emitting a user message bubble.
	if strings.HasPrefix(strings.TrimSpace(rawPrompt), schedulerContextOpenTag) &&
		len(req.Media) == 0 && len(req.Attachments) == 0 && len(req.Skills) == 0 && len(req.Mentions) == 0 {
		expectedTurnID := firstNonEmptyString(req.TurnIDHint, s.activeTurn(sess.ID))
		threadID := sess.ActiveNativeThreadID()
		proc, _, hasProc := s.currentProc()
		if expectedTurnID == "" || threadID == "" || !hasProc || proc == nil {
			return sess, "", false, nil
		}
		clientMsgID := newID("internal-steer")
		s.recordSteeredTurnItem(sess.ID, steeredTurnMarker{
			turnID:   expectedTurnID,
			clientID: clientMsgID,
		})
		rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
		defer cancel()
		s.recordCodexWireRPC(sess.ID, threadID, "turn/steer", sess.UserSelection.Model, sess.UserSelection.Effort, "turn/steer (internal)", rawPrompt)
		resp, err := proc.Client.Turn.Steer(rpcCtx, protocol.TurnSteerParams{
			ThreadID:            threadID,
			ExpectedTurnID:      expectedTurnID,
			Input:               buildTurnInputs(rawPrompt, nil, nil, nil),
			ClientUserMessageID: protocol.Ptr(clientMsgID),
		})
		if err != nil {
			s.removeSteeredTurnItem(sess.ID, clientMsgID)
			return sess, "", false, err
		}
		turnID := firstNonEmptyString(resp.TurnID, expectedTurnID)
		if turnID != expectedTurnID {
			s.updateSteeredTurnItemTurnID(sess.ID, clientMsgID, turnID)
		}
		return sess, turnID, true, nil
	}

	opts := StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          rawPrompt,
		Model:           req.Model,
		ReasoningEffort: req.Effort,
		ServiceTier:     req.ServiceTier,
		RuntimeMode:     req.RuntimeMode,
		ContextWindow:   req.ContextWindow,
		AlwaysThinking:  req.AlwaysThinking,
		Ultracode:       req.Ultracode,
		Attachments:     slices.Clone(req.Attachments),
		Media:           slices.Clone(req.Media),
		Skills:          slices.Clone(req.Skills),
		Mentions:        slices.Clone(req.Mentions),
		ExtraContext:    req.ExtraContext,
	}
	return s.steerCodexTurn(ctx, sess, opts)
}

// InterruptCodexDriverTurn interrupts an active Codex turn and its native subagents.
func (s *Service) InterruptCodexDriverTurn(ctx context.Context, sessionID string) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil
	}
	activeTurn := s.activeTurn(sessionID)
	threadID := sess.ActiveNativeThreadID()
	if threadID != "" {
		s.markAncestorTurnInterrupted(threadID, activeTurn)
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	turnID, queued := s.activeOrRequestInterrupt(sessionID)
	for _, descID := range s.store.DescendantSessionIDs(sessionID) {
		if desc, _, found := s.store.FindSession(descID); found && desc.ProviderSubagent != nil && IsSubagentActiveStatus(desc.ProviderSubagent.Status) {
			_ = s.interruptSubagentChild(ctx, desc)
		}
	}
	if queued || threadID == "" || turnID == "" {
		return nil
	}
	proc, _, ok := s.currentProc()
	if !ok {
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := proc.Client.Turn.Interrupt(rpcCtx, protocol.TurnInterruptParams{
		ThreadID: threadID,
		TurnID:   turnID,
	})
	return err
}

// CompactCodexDriverSession triggers native Codex thread compaction.
func (s *Service) CompactCodexDriverSession(ctx context.Context, sess Session, proj Project) error {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()

	threadID, _, _, err := s.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, sess.RuntimeMode)
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.BindProviderThread(st.UserSelection.Driver, st.UserSelection.ProviderInstanceID, st.UserSelection.ServerID, threadID, 0)
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	s.noteCompactionRequested(sess.ID)
	if _, err := proc.Client.Thread.CompactStart(rpcCtx, protocol.ThreadCompactStartParams{
		ThreadID: threadID,
	}); err != nil {
		s.clearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact session: %w", err)
	}
	s.emitEvent(SessionEvent{
		Type:      "compacted",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Status:    "running",
	})
	return nil
}

// SampleCodexDriverHandoff executes a side-effect-free Codex thread/sample call.
func (s *Service) SampleCodexDriverHandoff(ctx context.Context, req ProviderHandoffRequest) (string, error) {
	return s.sampleCodexThreadHandoff(ctx, strings.TrimSpace(req.Binding.NativeThreadID), req.Prompt)
}

type codexHydrateFetchResult struct {
	rawTurns           []protocol.Turn
	paginatedTruncated bool
	paginatedPrevID    string
	incrementalPrefix  int
	rolloutPath        string
	historyMode        protocol.ThreadHistoryMode
	ephemeral          bool
	preview            string
	threadName         string
}

func (s *Service) fetchCodexThreadTurnsForHydrate(
	rpcCtx context.Context,
	sess Session,
	proj Project,
	threadID string,
	known []KnownTurnFingerprint,
) (codexHydrateFetchResult, error) {
	proc, _, err := s.ensureProcess(rpcCtx)
	if err != nil {
		return codexHydrateFetchResult{}, err
	}
	profile := s.ProtocolProfile()
	var out codexHydrateFetchResult
	readParams := protocol.ThreadReadParams{ThreadID: threadID}
	if !profile.UsePaginatedHydration {
		readParams.IncludeTurns = protocol.Ptr(true)
	}
	readResp, err := proc.Client.Thread.Read(rpcCtx, readParams)
	if err != nil && !s.isThreadLoaded(threadID) {
		sandbox, _, approval := protocolSandboxConfig(sess.RuntimeMode)
		resumeParams := protocol.ThreadResumeParams{
			ThreadID:       threadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandbox,
		}
		if profile.UsePaginatedHydration {
			resumeParams.ExcludeTurns = protocol.Ptr(true)
		}
		if sess.UserSelection.Model != "" {
			resumeParams.Model = protocol.Ptr(sess.UserSelection.Model)
		}
		if cfg := codexResumeEffortConfig(sess.UserSelection.Effort); len(cfg) > 0 {
			resumeParams.Config = cfg
		}
		if resumeResp, rErr := proc.Client.Thread.Resume(rpcCtx, resumeParams); rErr == nil {
			s.markThreadLoaded(resumeResp.Thread.ID)
			out.rawTurns = resumeResp.Thread.Turns
			out.historyMode = resumeResp.Thread.HistoryMode
			out.ephemeral = resumeResp.Thread.Ephemeral
			out.preview = resumeResp.Thread.Preview
			out.threadName = derefString(resumeResp.Thread.Name)
			if resumeResp.Thread.Path != nil {
				out.rolloutPath = *resumeResp.Thread.Path
				recordCodexRolloutPath(threadID, out.rolloutPath)
			}
			err = nil
		} else {
			err = fmt.Errorf("%v (resume: %w)", err, rErr)
		}
	} else if err == nil {
		out.rawTurns = readResp.Thread.Turns
		out.historyMode = readResp.Thread.HistoryMode
		out.ephemeral = readResp.Thread.Ephemeral
		out.preview = readResp.Thread.Preview
		out.threadName = derefString(readResp.Thread.Name)
		if readResp.Thread.Path != nil {
			out.rolloutPath = *readResp.Thread.Path
			recordCodexRolloutPath(threadID, out.rolloutPath)
		}
	}
	if err != nil {
		return out, err
	}
	if len(out.rawTurns) == 0 && profile.UsePaginatedHydration {
		switch {
		case !out.ephemeral && out.historyMode == protocol.ThreadHistoryModePaginated:
			if len(known) > 0 && !sess.IsSideChat() {
				out.rawTurns, out.paginatedTruncated, out.paginatedPrevID, out.incrementalPrefix = s.hydratePaginatedTurnsWithKnown(rpcCtx, proc, threadID, known)
			} else {
				out.rawTurns, out.paginatedTruncated, out.paginatedPrevID = s.hydratePaginatedTurnsWithPrev(rpcCtx, proc, threadID)
			}
		case out.ephemeral, out.historyMode == protocol.ThreadHistoryModeLegacy && (strings.TrimSpace(out.preview) != "" || out.rolloutPath != ""):
			if fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
				ThreadID:     threadID,
				IncludeTurns: protocol.Ptr(true),
			}); fErr == nil {
				out.rawTurns = fullResp.Thread.Turns
				if fullResp.Thread.Path != nil {
					out.rolloutPath = *fullResp.Thread.Path
					recordCodexRolloutPath(threadID, out.rolloutPath)
				}
			}
		}
	}
	return out, nil
}

// HydrateCodexDriverSession hydrates a Codex session from app-server / rollout + live stream.
func (s *Service) HydrateCodexDriverSession(ctx context.Context, sess Session, proj Project, known []KnownTurnFingerprint) (HydrateResult, error) {
	started := time.Now()
	sessionID := sess.ID
	sess.PendingCount = s.pendingCountForSession(sessionID)
	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sessionID),
		PendingRequests: s.PendingRequests(sessionID),
		AnsweredInputs:  s.answeredInputsForSession(sessionID),
		QueuedTurns:     s.QueuedTurns(sessionID),
		TokenUsage:      s.tokenUsageForSession(sessionID),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sessionID),
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return s.hydrateWithoutProviderHistory(res), nil
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	fetched, err := s.fetchCodexThreadTurnsForHydrate(rpcCtx, sess, proj, threadID, known)
	if err != nil {
		fields := map[string]any{
			"session_id": sess.ID,
			"thread_id":  threadID,
			"error":      redact.Line(err.Error()),
			"elapsed_ms": time.Since(started).Milliseconds(),
		}
		if isNoRolloutError(err) {
			fields["no_rollout"] = true
			res.LastSeq = s.SessionLastSeq(sessionID)
			s.diagEvent("agent", "thread.hydrate", fields)
			return s.hydrateWithoutProviderHistory(res), nil
		}
		s.diagEvent("agent", "thread.hydrate_error", fields)
		return HydrateResult{}, fmt.Errorf("hydrate thread %s: %w", threadID, err)
	}

	if fetched.preview != "" && strings.TrimSpace(fetched.threadName) == "" && !res.Session.IsSideChat() && !res.Session.IsCreation() && !res.Session.TitleAuto {
		if derived := deriveSessionTitle(fetched.preview); derived != "" && strings.TrimSpace(res.Session.Title) == derived {
			if _, snap, uErr := s.store.UpdateSession(sessionID, func(st *Session) {
				st.TitleAuto = true
			}); uErr == nil {
				res.Session.TitleAuto = true
				s.notifyIndexChanged(snap)
			}
		}
	}

	s.FlushSession(sessionID)
	preSeq := res.LastSeq
	preActive := res.ActiveTurnID
	turns := convertTurns(fetched.rawTurns)
	s.enrichHydratedTurns(sessionID, threadID, fetched.rawTurns, turns)
	s.overlayHydratedTurnMeta(sessionID, fetched.rawTurns, turns)
	s.foldHydratedSubagentItemsWithRollout(sess, fetched.rolloutPath, fetched.rawTurns, turns)
	hydrateCompactionItemsFromRollout(fetched.rolloutPath, turns)
	turns, res.ActiveTurnID, res.LastSeq = s.overlayLiveStreamOnHydrateWithSeq(sessionID, res.ActiveTurnID, turns, preSeq, preActive)
	turns = s.overlayPersistedSchedulerEvents(sessionID, turns)
	if current, _, ok := s.store.FindSession(sessionID); ok && current.ActiveNativeThreadID() == threadID {
		res.Session = current
	}
	turns, res.Session = s.hydrateSubagentInputItemsFromRollout(res.Session, fetched.rolloutPath, res.ActiveTurnID, turns)
	paginatedTruncated := fetched.paginatedTruncated
	paginatedPrevID := fetched.paginatedPrevID
	hasEarlierTurns := paginatedTruncated
	if res.Session.IsSideChat() && res.Session.SideChat != nil && res.Session.SideChat.ForkedFromParent {
		turns = filterSideChatTurns(turns, res.Session)
		ownCount := max(res.Session.MessageCount, len(res.Session.SideChat.OwnTurnIDs))
		paginatedTruncated = paginatedTruncated && len(turns) > 0 && len(turns) < ownCount
		if !paginatedTruncated || !sideChatOwnsTurn(res.Session, paginatedPrevID) {
			paginatedPrevID = ""
		}
		if !sideChatOwnsTurn(res.Session, res.ActiveTurnID) {
			res.ActiveTurnID = ""
		}
	}
	if res.Session.IsSideChat() {
		sc := res.Session.EnsureSideChatState()
		if latest := latestSideChatCompletedTurn(turns); latest >= 0 {
			sc.CompletedTurnID = turns[latest].TurnID
		} else if !hasEarlierTurns {
			sc.CompletedTurnID = ""
		}
	}
	if res.ActiveTurnID == "" && len(turns) > 0 {
		last := turns[len(turns)-1]
		if last.Status == string(protocol.TurnStatusInProgress) {
			res.ActiveTurnID = last.TurnID
		}
	}
	stripConversationContextFromTurns(turns, res.Session)
	res.Turns = turns
	res.Truncated = paginatedTruncated
	hasEarlier := paginatedTruncated
	res.HasEarlierTurns = &hasEarlier
	res.PreviousTurnID = paginatedPrevID
	res.IncrementalPrefixTurns = fetched.incrementalPrefix
	res.Session.PendingCount = s.pendingCountForSession(sessionID)
	res.PendingRequests = s.PendingRequests(sessionID)
	res.AnsweredInputs = s.answeredInputsForSession(sessionID)
	res.QueuedTurns = s.QueuedTurns(sessionID)
	s.hydrateTokenUsageFromRollout(sessionID, fetched.rolloutPath)
	res.TokenUsage = s.tokenUsageForSession(sessionID)
	res.TurnDiff = s.sessionTurnDiff(sessionID)
	res.Goal = cloneGoal(res.Session.Schedulers.Goal)
	res.Warnings = s.sessionWarnings(sessionID)
	res.ModelReroute = s.sessionModelReroute(sessionID)
	res.PromptSuggestion = s.PromptSuggestionForHydrate(sessionID, res)
	turnsBeforeTrim := len(res.Turns)
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	if s.restoreViewedImagesFromRollout(rpcCtx, sessionID, fetched.rolloutPath, res.Turns) {
		trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	}
	if res.IncrementalPrefixTurns > 0 && len(res.Turns) < turnsBeforeTrim {
		res.IncrementalPrefixTurns = 0
	}
	if threadID != "" {
		s.diagEvent("agent", "thread.hydrate", diagHydrateFields(sess, res, fetched.historyMode, fetched.ephemeral, fetched.rolloutPath, time.Since(started).Milliseconds()))
	}
	return res, nil
}

// builtinCodexDriver is registered as the default DriverCodex in agentsvc.New so tests that
// construct Service directly without AttachSchedulingRuntime still execute strictly through
// the unified ProviderDriver contract (overridden in production by codex.NewDriver).
type builtinCodexDriver struct {
	svc      *Service
	closedMu sync.RWMutex
	closed   bool
}

var (
	_ ProviderDriver         = (*builtinCodexDriver)(nil)
	_ CapabilitiesProvider   = (*builtinCodexDriver)(nil)
	_ StatusProvider         = (*builtinCodexDriver)(nil)
	_ BinaryManagerProvider  = (*builtinCodexDriver)(nil)
	_ HistoryProvider        = (*builtinCodexDriver)(nil)
	_ HandoffSampler         = (*builtinCodexDriver)(nil)
	_ CompactableDriver      = (*builtinCodexDriver)(nil)
	_ SessionInterruptDriver = (*builtinCodexDriver)(nil)
)

func newBuiltinCodexDriver(svc *Service) *builtinCodexDriver {
	return &builtinCodexDriver{svc: svc}
}

func (d *builtinCodexDriver) Name() string { return DriverCodex }

func (d *builtinCodexDriver) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		SupportsNonDestructiveSteer:  true,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
		SupportsNativeFork:           true,
		SupportsManualCompact:        true,
		DriverManagedTurnLifecycle:   true,
	}
}

func (d *builtinCodexDriver) Status(ctx context.Context, opts ProviderStatusOptions) (ProviderStatusSnapshot, error) {
	if opts.Cached {
		return BuildCodexProviderStatusSnapshot(d.svc.CachedStatus(ctx)), nil
	}
	return BuildCodexProviderStatusSnapshot(d.svc.Status(ctx)), nil
}

func (d *builtinCodexDriver) RefreshStatus(ctx context.Context, _ ProviderStatusOptions) (ProviderStatusSnapshot, error) {
	return BuildCodexProviderStatusSnapshot(d.svc.Status(ctx)), nil
}

func (d *builtinCodexDriver) Configure(_ context.Context, _ json.RawMessage) (ProviderStatusSnapshot, error) {
	return ProviderStatusSnapshot{}, ErrUnsupportedCapability
}

func (d *builtinCodexDriver) BinaryStatus(ctx context.Context) (CodexBinaryState, error) {
	return d.svc.CodexBinaryStatus(ctx), nil
}

func (d *builtinCodexDriver) ConfigureBinary(ctx context.Context, cfg CodexBinaryConfig) (CodexBinaryState, error) {
	return d.svc.ConfigureCodexBinary(ctx, cfg)
}

func (d *builtinCodexDriver) CheckBinaryUpdates(ctx context.Context) (CodexBinaryState, error) {
	return d.svc.CheckCodexBinaryUpdates(ctx)
}

func (d *builtinCodexDriver) AutoCheckBinary(ctx context.Context, force bool) (CodexBinaryState, error) {
	return d.svc.MaybeAutoCheckCodexBinary(ctx, force)
}

func (d *builtinCodexDriver) StartBinaryInstall(ctx context.Context, opts CodexInstallOptions) (CodexBinaryState, error) {
	return d.svc.StartCodexBinaryInstall(ctx, opts)
}

func (d *builtinCodexDriver) StartBinaryUpdate(ctx context.Context) (CodexBinaryState, error) {
	return d.svc.StartCodexBinaryUpdate(ctx)
}

func (d *builtinCodexDriver) CancelBinaryOp(ctx context.Context, operationID string) (CodexBinaryState, error) {
	return d.svc.CancelCodexBinaryInstall(ctx, operationID)
}

func (d *builtinCodexDriver) UninstallBinary(ctx context.Context) (CodexBinaryState, error) {
	return d.svc.UninstallCLIRuntime(ctx, EngineCodex)
}

func (d *builtinCodexDriver) HydrateSession(ctx context.Context, sess Session, proj Project, known []KnownTurnFingerprint) (HydrateResult, error) {
	return d.svc.HydrateCodexDriverSession(ctx, sess, proj, known)
}

func (d *builtinCodexDriver) LoadPersistedTurns(ctx context.Context, sess Session, proj Project, opts HistoryLoadOptions) (HistorySnapshot, error) {
	return d.svc.LoadCodexDriverTurns(ctx, sess, proj, opts)
}

func (d *builtinCodexDriver) ForkSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	return d.svc.ForkCodexDriverSession(ctx, sess, proj, opts)
}

func (d *builtinCodexDriver) SampleHandoff(ctx context.Context, req ProviderHandoffRequest) (string, error) {
	return d.svc.SampleCodexDriverHandoff(ctx, req)
}

func (d *builtinCodexDriver) CompactSession(ctx context.Context, sess Session, proj Project) error {
	return d.svc.CompactCodexDriverSession(ctx, sess, proj)
}

func (d *builtinCodexDriver) InterruptSession(ctx context.Context, sess Session) error {
	return d.svc.InterruptCodexDriverTurn(ctx, sess.ID)
}

func (d *builtinCodexDriver) ListModels(ctx context.Context, _ string) ([]ModelOption, error) {
	return d.svc.ListCodexModels(ctx)
}

func (d *builtinCodexDriver) ListSkills(ctx context.Context, cwd string) ([]SkillMeta, error) {
	return d.svc.ListCodexProjectSkills(ctx, cwd, false)
}

func (d *builtinCodexDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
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
	return &builtinCodexSession{
		svc:          d.svc,
		sessionID:    strings.TrimSpace(cfg.SessionID),
		instanceID:   instID,
		serverID:     strings.TrimSpace(cfg.ServerID),
		nativeThread: strings.TrimSpace(cfg.ResumeNativeThreadID),
		cwd:          strings.TrimSpace(cfg.Cwd),
		runtimeMode:  NormalizeRuntimeMode(cfg.RuntimeMode),
		model:        strings.TrimSpace(cfg.Profile.Model),
		effort:       strings.TrimSpace(cfg.Profile.Effort),
		serviceTier:  strings.TrimSpace(cfg.Profile.ServiceTier),
		mcpURL:       strings.TrimSpace(cfg.MCPEndpointURL),
		mcpToken:     strings.TrimSpace(cfg.MCPBearerToken),
		toolsSig:     visibleToolsSignature(cfg.DynamicTools),
		alive:        true,
	}, nil
}

func (d *builtinCodexDriver) Close() error {
	d.closedMu.Lock()
	d.closed = true
	d.closedMu.Unlock()
	return nil
}

type builtinCodexSession struct {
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
	serviceTier  string
	mcpURL       string
	mcpToken     string
	toolsSig     string
	alive        bool
}

func (s *builtinCodexSession) Driver() string { return DriverCodex }

func (s *builtinCodexSession) ProviderInstanceID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.instanceID
}

func (s *builtinCodexSession) ServerID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.serverID
}

func (s *builtinCodexSession) NativeThreadID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.svc != nil && s.sessionID != "" {
		if sess, _, ok := s.svc.store.FindSession(s.sessionID); ok {
			if tid := sess.NativeThreadIDForEngine(EngineCodex); tid != "" {
				return tid
			}
		}
	}
	return s.nativeThread
}

func (s *builtinCodexSession) Cwd() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cwd
}

func (s *builtinCodexSession) RuntimeMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtimeMode
}

func (s *builtinCodexSession) CurrentModel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.model
}

func (s *builtinCodexSession) CurrentEffort() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effort
}

func (s *builtinCodexSession) Alive() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.alive
}

func (s *builtinCodexSession) SwitchModelInSession(_ context.Context, model, effort, serviceTier string) error {
	s.mu.Lock()
	if strings.TrimSpace(model) != "" {
		s.model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		s.effort = strings.TrimSpace(effort)
	}
	if strings.TrimSpace(serviceTier) != "" {
		s.serviceTier = strings.TrimSpace(serviceTier)
	}
	s.mu.Unlock()
	return nil
}

func (s *builtinCodexSession) AttachMCP(_ context.Context, endpointURL, bearerToken string) error {
	s.mu.Lock()
	s.mcpURL = strings.TrimSpace(endpointURL)
	s.mcpToken = strings.TrimSpace(bearerToken)
	s.mu.Unlock()
	return nil
}

func (s *builtinCodexSession) StartTurn(ctx context.Context, req ProviderTurnRequest) (string, error) {
	s.mu.Lock()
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
		s.runtimeMode = NormalizeRuntimeMode(req.RuntimeMode)
	}
	if strings.TrimSpace(req.MCPEndpointURL) == "" {
		req.MCPEndpointURL = s.mcpURL
		req.MCPBearerToken = s.mcpToken
	}
	if strings.TrimSpace(req.ToolsSignature) == "" {
		req.ToolsSignature = s.toolsSig
	}
	s.mu.Unlock()

	if strings.TrimSpace(req.SessionID) == "" {
		req.SessionID = s.sessionID
	}
	updated, turnID, err := s.svc.StartCodexDriverTurn(ctx, req)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.nativeThread = updated.ActiveNativeThreadID()
	s.mu.Unlock()
	return turnID, nil
}

func (s *builtinCodexSession) SteerTurn(ctx context.Context, req ProviderTurnRequest) (string, bool, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		req.SessionID = s.sessionID
	}
	_, turnID, steered, err := s.svc.SteerCodexDriverTurn(ctx, req)
	return turnID, steered, err
}

func (s *builtinCodexSession) InterruptTurn(ctx context.Context, _ string) error {
	return s.svc.InterruptCodexDriverTurn(ctx, s.sessionID)
}

func (s *builtinCodexSession) ForkSession(_ context.Context, _ ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}

func (s *builtinCodexSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}
