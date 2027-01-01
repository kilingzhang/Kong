//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"
)

type providerDriverTurnInput struct {
	drv                 ProviderDriver
	sess                agentproto.Session
	proj                agentproto.Project
	cwd                 string
	prompt              string
	opts                agentproto.TurnOptions
	plan                TurnPlan
	decision            TransitionDecision
	effProfile          agentproto.ExecutionProfile
	effRuntime          string
	handoff             *agentproto.HandoffBundle
	mcpEndpoint         string
	mcpToken            string
	visibleTools        []agentproto.ToolDescriptor
	isScheduledOverride bool
	providerModel       string
	forceModel          bool
	translation         *promptTranslation
	times               turnStartTimes
}

func (s *Service) startProviderDriverTurn(ctx context.Context, in providerDriverTurnInput) (agentproto.Session, string, error) {
	sessionID := in.sess.ID
	settingsDir := in.cwd
	if in.sess.BorrowsProject() {
		settingsDir = "" // The folder leaves the project's settings files out.
	}
	providerModel, forceModel, resolveErr := s.resolveProviderTurnModel(ctx, in.drv, in.effProfile, settingsDir, in.opts.ForceModel)
	if resolveErr != nil {
		if err := in.translation.apply(&in.prompt, &in.opts); err != nil {
			return in.sess, "", err
		}
		s.releaseTurnSlot(sessionID)
		return s.handleSynchronousStartError(ctx, sessionID, in.effProfile, in.isScheduledOverride, resolveErr)
	}
	in.providerModel = providerModel
	in.forceModel = forceModel
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(in.opts.Attachments, in.opts.Media)
	cleanSkills := normalizeSkillInputs(in.opts.Skills)
	cleanMentions := normalizeMentionInputs(in.opts.Mentions)
	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	s.providers.providerMu.Lock()
	existing := s.providers.providerSessions[sessionID]
	s.providers.providerMu.Unlock()

	caps := CapabilitiesForDriver(in.drv)
	toolsSig := VisibleToolsSignature(in.visibleTools)
	opening := time.Now()
	managed, err := s.acquireManagedProviderSession(ctx, in, caps, toolsSig, existing)
	in.times.open, in.times.reused = time.Since(opening), managed != nil && managed == existing
	if silent := noteFolderSilent(in.sess, err); isFolderSilent(silent) && waitsForFolder(in.sess) {
		// The agent never got the message, so the chat has no error to show:
		// whoever sent the message decides whether it waits.
		return in.sess, "", silent
	}
	if err == nil && managed != existing && folderWaitStopped(ctx) {
		_ = managed.ps.Close()
		return in.sess, "", errFolderWaitStopped
	}
	if err != nil {
		if tErr := in.translation.apply(&in.prompt, &in.opts); tErr != nil {
			return in.sess, "", tErr
		}
		s.releaseTurnSlot(sessionID)
		return s.handleSynchronousStartError(ctx, sessionID, in.effProfile, in.isScheduledOverride, err)
	}

	if prep, ok := in.drv.(SessionTurnPrepHook); ok && existing != nil && managed == existing {
		prep.BeforeTurnPrepare(ctx, in.sess, nil)
	}

	s.providers.providerMu.Lock()
	if s.providers.providerSessions == nil {
		s.providers.providerSessions = make(map[string]*managedProviderSession)
	}
	s.providers.providerSessions[sessionID] = managed
	s.providers.providerMu.Unlock()

	waiting := time.Now()
	if err := in.translation.apply(&in.prompt, &in.opts); err != nil {
		if managed != existing {
			// Nothing was sent, so the chat goes back to how it was.
			s.closeLiveProviderSession(sessionID)
		}
		return in.sess, "", err
	}
	in.times.waited += time.Since(waiting)

	if usesHostManagedTurnLifecycle(managed.ps) {
		lifecycleIn := managedLifecycleTurnInput{
			ps: managed.ps, sess: in.sess, prompt: in.prompt, opts: in.opts, plan: in.plan,
			effProfile: in.effProfile, handoff: in.handoff, cleanAttachments: cleanAttachments,
			cleanMedia: cleanMedia, cleanSkills: cleanSkills, cleanMentions: cleanMentions,
			mcpEndpoint: in.mcpEndpoint, mcpToken: in.mcpToken, toolsSig: toolsSig,
			isScheduledOverride: in.isScheduledOverride,
			providerModel:       in.providerModel, forceModel: in.forceModel,
		}
		return s.startManagedLifecycleProviderTurn(ctx, lifecycleIn)
	}

	if latest, _, ok := s.store.FindSession(sessionID); ok {
		in.sess = latest
	}
	sess, prep := s.prepareDriverTurnPromptAndTitle(ctx, in.sess, in.prompt, in.opts, in.plan, cleanAttachments, cleanMedia)
	in.sess = sess
	return s.persistAndDispatchDriverTurn(ctx, in, managed, prep, providerUserItemInput{
		sessionID:      sessionID,
		prompt:         in.prompt,
		attachments:    cleanAttachments,
		media:          cleanMedia,
		skills:         cleanSkills,
		mentions:       cleanMentions,
		isSubagentWake: in.opts.SubagentWake != nil,
	})
}

func (s *Service) handleSynchronousStartError(
	ctx context.Context,
	sessionID string,
	effProfile agentproto.ExecutionProfile,
	isScheduledOverride bool,
	startErr error,
) (agentproto.Session, string, error) {
	// A Goal pauses on a usage limit, though the turn never began.
	isRL, isTrans := classifyFaultError(startErr.Error())
	if (isRL || isTrans) && s.HookChain() != nil {
		if latest, _, ok := s.store.FindSession(sessionID); ok {
			if !isScheduledOverride {
				effProfile = latest.EffectiveUserSelection()
			}
			diff, cmds, files := s.SessionDiffAndCommands(sessionID)
			outcome := TurnOutcome{
				Status:           "failed",
				UnifiedDiff:      diff,
				RecentCommands:   cmds,
				TouchedFiles:     files,
				ActiveProfile:    effProfile.Clone(),
				ErrorText:        startErr.Error(),
				IsRateLimited:    isRL,
				IsTransientFault: isTrans,
			}
			sessCopy := agentproto.CloneSession(latest)
			_, _ = s.HookChain().RunOnTurnSettled(ctx, &sessCopy, outcome)
		}
	}

	s.clearTurnCycleStartedAt(sessionID)
	errClass := ClassifyErrorClass(startErr.Error())
	errResetAt := ""
	if errClass == "usage_limit" {
		if latest, _, ok := s.store.FindSession(sessionID); ok && !isScheduledOverride {
			effProfile = latest.EffectiveUserSelection()
		}
		resolveCtx, resolveCancel := context.WithTimeout(s.SchedulerContext(), usageLimitResolveTimeout)
		errResetAt = s.ResolveUsageLimitResetAt(resolveCtx, agentproto.EngineForProfile(effProfile), effProfile.ProviderInstanceID, effProfile.Model)
		resolveCancel()
	}
	failed, failSnap, _ := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.Status = "error"
		st.TurnStartPending = false
		st.TurnStartedAt = nil
		st.LastError = startErr.Error()
		st.LastErrorClass = errClass
		st.LastErrorResetAt = errResetAt
		st.LastErrorActionURL = ""
		if agentproto.TellsUser(st) {
			st.HasUnread = true
		}
	})
	s.notifyIndexChanged(s.withPendingCounts(failSnap))
	if errClass == "usage_limit" && errResetAt != "" {
		s.maybeArmUsageLimitRecovery(sessionID, startErr.Error(), errResetAt)
	}
	if !ownerElsewhere(failed) {
		s.noteTurnStartFailed(ctx, failed, effProfile, startErr)
	} // else noteTurnNotStarted does
	return failed, "", startErr
}

// noteTurnStartFailed tells the session's schedulers that its turn could not
// start, so a room shows the member's trouble instead of waiting on it.
func (s *Service) noteTurnStartFailed(ctx context.Context, sess agentproto.Session, profile agentproto.ExecutionProfile, startErr error) {
	hc := s.HookChain()
	if hc == nil || sess.ID == "" {
		return
	}
	sessCopy := agentproto.CloneSession(sess)
	_ = hc.RunOnTurnStartFailed(ctx, &sessCopy, TurnOutcome{Status: "failed", ActiveProfile: profile.Clone(), ErrorText: startErr.Error()})
}

func (s *Service) beginTurnTracking(
	sessionID, prompt string,
	profile agentproto.ExecutionProfile,
	isSchedulerTurn, isScheduledOverride bool,
	diagnosisIDs ...string,
) {
	latest, _, found := s.store.FindSession(sessionID)
	if !isScheduledOverride && found {
		profile = latest.EffectiveUserSelection()
	}
	direction := turnDirection{origin: turnOriginForPrompt(prompt, isSchedulerTurn), refs: turnRefsForPrompt(prompt)}
	var use turnUseCount
	use.begin(s.sessionTokenUsage(sessionID))
	s.sched.schedMu.Lock()
	if s.sched.turnTrackBySess == nil {
		s.sched.turnTrackBySess = make(map[string]*activeTurnTracking)
	}
	tr := &activeTurnTracking{
		prompt:              prompt,
		selection:           turnSelection{latest: profile.Clone()},
		isSchedulerTurn:     isSchedulerTurn,
		isScheduledOverride: isScheduledOverride,
		direction:           direction,
		startedAt:           time.Now(),
		use:                 use,
	}
	if len(diagnosisIDs) > 0 {
		tr.resourceDiagnosticID = diagnosisIDs[0]
	}
	// An engine that prepares the turn itself gives a new session its
	// placeholder title only after this.
	if found && (latest.TitleAuto || latest.WantsPlaceholderTitle()) {
		s.awaitTitle(sessionID, tr)
	}
	s.sched.turnTrackBySess[sessionID] = tr
	s.sched.schedMu.Unlock()
	s.noteBotTurnBegins(sessionID, prompt, direction.origin)
	s.noteAskTurnStarted(sessionID, direction.origin, direction.refs)
}

// setTurnTrackingSelection keeps the active turn's profile aligned with a
// newer user selection, so that what comes after the turn uses the model the user
// actually chose instead of the one the turn started with.
func (s *Service) setTurnTrackingSelection(sessionID string, profile agentproto.ExecutionProfile) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	profile = agentproto.NormalizeExecutionProfile(profile)
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.selection.latest = profile.Clone()
	}
	s.sched.schedMu.Unlock()
}

// keepTurnSelection has the running turn, and every message into it, stay with
// the selection it runs on. It ends with the turn, or when the user switches now.
func (s *Service) keepTurnSelection(sessionID string, keep bool) {
	running := s.activeTurn(sessionID) != ""
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	tr := s.sched.turnTrackBySess[sessionID]
	if tr == nil {
		if !keep || !running {
			return
		}
		tr = &activeTurnTracking{startedAt: time.Now()}
		s.sched.turnTrackBySess[sessionID] = tr
	}
	tr.selection.kept = keep
}

func (s *Service) turnKeepsSelection(sessionID string) bool {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	tr := s.sched.turnTrackBySess[sessionID]
	return tr != nil && tr.selection.kept
}

func (s *Service) setTurnTrackingSubagentWake(sessionID string, isWake bool) {
	if !isWake {
		return
	}
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.isSubagentWake = true
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) setTurnTrackingID(sessionID, turnID string) {
	if strings.TrimSpace(turnID) == "" {
		return
	}
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.turnID = turnID
	}
	s.sched.schedMu.Unlock()
	s.noteBotTurnID(sessionID, turnID)
}

func (s *Service) setTurnTrackingUserInput(
	sessionID string,
	attachments []string,
	media []agentproto.MediaInput,
	skills []agentproto.SkillInput,
	mentions []agentproto.MentionInput,
	startedAtMs int64,
) {
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.attachments = append([]string(nil), attachments...)
		tr.media = append([]agentproto.MediaInput(nil), media...)
		tr.skills = append([]agentproto.SkillInput(nil), skills...)
		tr.mentions = append([]agentproto.MentionInput(nil), mentions...)
		if startedAtMs > 0 {
			tr.startedAtMs = startedAtMs
		}
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) appendTurnTrackingSteer(sessionID string, item agentproto.TurnItem) {
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.steeredUsers = append(tr.steeredUsers, cloneTurnItem(item))
	}
	s.sched.schedMu.Unlock()
}

func (s *Service) takeTurnTracking(sessionID string) *activeTurnTracking {
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sessionID]
	delete(s.sched.turnTrackBySess, sessionID)
	s.sched.schedMu.Unlock()
	return tr
}

func (s *Service) takeTurnTrackingForCompletion(sessionID, turnID string) *activeTurnTracking {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	tr := s.sched.turnTrackBySess[sessionID]
	if tr != nil && tr.resourceDiagnosticID != "" && tr.turnID != turnID {
		return nil
	}
	delete(s.sched.turnTrackBySess, sessionID)
	return tr
}

func (s *Service) setResourceDiagnosticTrackingID(sessionID, diagnosisID, turnID string) {
	if turnID == "" {
		return
	}
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil && tr.resourceDiagnosticID == diagnosisID && tr.turnID == "" {
		tr.turnID = turnID
	}
}

func (s *Service) sessionHasDelegatedWake(sessionID string) bool {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return false
	}
	if hc := s.HookChain(); hc != nil {
		for _, mod := range hc.Modules() {
			if insp, ok := mod.(PendingWorkInspector); ok && insp.HasPendingWork(&sess) {
				return true
			}
		}
	}
	return s.hasPendingWakeChildren(sessionID) || s.hasPendingAsks(sessionID)
}

// evaluateSchedulerApproval runs HookChain.RunOnApprovalRequest synchronously before enqueueing pendingReqs.
// Interactive user-input requests (AskUserQuestion / PendingRequestUserInput / IsUserInput) are NEVER blocked.
func (s *Service) evaluateSchedulerApproval(ctx context.Context, sess agentproto.Session, req ApprovalRequest) (ApprovalDecision, error) {
	if req.IsUserInput || req.Kind == agentproto.PendingRequestUserInput || strings.EqualFold(strings.TrimSpace(req.ToolName), "AskUserQuestion") {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	if allSchedulersNil(&sess) {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	hc := s.HookChain()
	if hc == nil {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	sessCopy := agentproto.CloneSession(sess)
	return hc.RunOnApprovalRequest(ctx, &sessCopy, shown(s, sess.ID, req))
}

func (s *Service) handleDriverApproval(ctx context.Context, sessionID string, req ApprovalRequest) (agentproto.RequestDecision, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.RequestDecision{Action: "decline"}, nil
	}
	cwd, command := req.Cwd, req.Command
	grant := req.SessionGrantKey
	req = shown(s, sessionID, req)
	isUserInput := req.IsUserInput || req.Kind == agentproto.PendingRequestUserInput || strings.EqualFold(strings.TrimSpace(req.ToolName), "AskUserQuestion")
	if !isUserInput {
		dec, err := s.evaluateSchedulerApproval(ctx, sess, req)
		if err != nil {
			return agentproto.RequestDecision{Action: "decline"}, err
		}
		switch dec.Action {
		case ApprovalDeny:
			return agentproto.RequestDecision{
				Action:             "decline",
				HandlerAttribution: dec.HandledBy,
				Answers:            map[string][]string{"reason": {dec.Reason}},
			}, nil
		case ApprovalAllow:
			return agentproto.RequestDecision{
				Action:             "accept",
				HandlerAttribution: dec.HandledBy,
			}, nil
		}
		if _, isCtrl := BuiltInControlToolBaseName(req.ToolName); isCtrl {
			// Kong's own control MCP tools (goal_complete, room_*, session_read)
			// are already gated by ctrlmcp lock-held capability policy and HookChain; never
			// block autonomous runs with a user permission modal in workspace-write/default mode.
			return agentproto.RequestDecision{Action: "accept"}, nil
		}
		// Check the live provider session's effective RuntimeMode (not just sess.RuntimeMode) so a
		// restricted turn (`plan.RuntimeModeOverride = "read-only"`) on a full-access session
		// is never silently auto-approved.
		effRuntimeMode := agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		if livePS := s.activeProviderSession(sess.ID); livePS != nil && strings.TrimSpace(livePS.RuntimeMode()) != "" {
			effRuntimeMode = agentproto.NormalizeRuntimeMode(livePS.RuntimeMode())
		}
		if effRuntimeMode == agentproto.RuntimeModeFullAccess && !req.BypassOverride {
			return agentproto.RequestDecision{Action: "accept"}, nil
		}
		if grant != "" {
			// An answer given in one mode does not carry over to a stricter one.
			grant = effRuntimeMode + "\x00" + grant
			if s.approvalGranted(sessionID, grant) {
				return agentproto.RequestDecision{Action: "accept"}, nil
			}
		}
	}

	kind := req.Kind
	if isUserInput {
		kind = agentproto.PendingRequestUserInput
	} else if kind == "" {
		kind = agentproto.PendingRequestDynamicToolCall
	}
	pushHooks := append([]string(nil), req.PushHooks...)
	if len(pushHooks) == 0 && (kind == agentproto.PendingRequestCommandExecution || kind == agentproto.PendingRequestMcpElicitation) {
		pushHooks = DetectGitPushRepoHooks(cwd, command)
	}
	pendingReq := agentproto.PendingRequest{
		ID:                req.RequestID,
		Kind:              kind,
		SessionID:         sess.ID,
		ThreadID:          sess.ActiveNativeThreadID(),
		TurnID:            firstNonEmptyString(req.TurnID, s.activeTurn(sess.ID)),
		ItemID:            req.ItemID,
		Reason:            req.DecisionReason,
		ToolName:          req.ToolName,
		ToolNamespace:     req.ToolNamespace,
		Command:           req.Command,
		Cwd:               req.Cwd,
		ToolArguments:     string(req.Arguments),
		PushHooks:         pushHooks,
		AllowSessionScope: !isUserInput && !req.SuppressAlwaysAllowRule,
	}
	if isUserInput && len(req.Arguments) > 0 {
		pendingReq.Questions = parseApprovalUserQuestions(req.Arguments)
	}
	if kind == agentproto.PendingRequestMcpElicitation && len(req.Arguments) > 0 {
		var elic struct {
			ServerName      string          `json:"serverName"`
			MCPServerName   string          `json:"mcp_server_name"`
			Message         string          `json:"message"`
			Mode            string          `json:"mode"`
			URL             string          `json:"url"`
			RequestedSchema json.RawMessage `json:"requestedSchema"`
			RequestedSnk    json.RawMessage `json:"requested_schema"`
		}
		if json.Unmarshal(req.Arguments, &elic) == nil {
			pendingReq.ServerName = firstNonEmptyString(strings.TrimSpace(elic.ServerName), strings.TrimSpace(elic.MCPServerName), strings.TrimSpace(req.ToolName))
			pendingReq.Reason = firstNonEmptyString(strings.TrimSpace(elic.Message), strings.TrimSpace(req.Command), strings.TrimSpace(req.DecisionReason))
			pendingReq.ElicitationMode = firstNonEmptyString(strings.TrimSpace(elic.Mode), "form")
			pendingReq.ElicitationURL = strings.TrimSpace(elic.URL)
			schemaRaw := elic.RequestedSchema
			if len(schemaRaw) == 0 {
				schemaRaw = elic.RequestedSnk
			}
			if len(schemaRaw) > 0 {
				pendingReq.ElicitationFields = ParseMCPElicitationFields("", nil, nil, schemaRaw)
			}
		}
	}
	if len(req.Changes) > 0 {
		pendingReq.Changes = append([]agentproto.FileChangeMeta(nil), req.Changes...)
	}
	if kind == agentproto.PendingRequestFileChange && len(req.Arguments) > 0 {
		var fc struct {
			FilePath     string `json:"file_path"`
			Path         string `json:"path"`
			NotebookPath string `json:"notebook_path"`
		}
		if json.Unmarshal(req.Arguments, &fc) == nil {
			target := firstNonEmptyString(strings.TrimSpace(fc.FilePath), strings.TrimSpace(fc.Path), strings.TrimSpace(fc.NotebookPath))
			if target != "" {
				changeKind := "update"
				if strings.EqualFold(req.ToolName, "Write") {
					changeKind = "add"
				}
				pendingReq.Changes = []agentproto.FileChangeMeta{{Path: target, Kind: changeKind}}
			}
		}
	}
	defaultResp := agentproto.RequestDecision{Action: "cancel"}
	rawResp, err := s.waitPendingRequest(ctx, pendingReq, defaultResp, func(decision agentproto.RequestDecision) (any, string, error) {
		outcome := strings.TrimSpace(decision.Action)
		if isUserInput {
			switch strings.ToLower(outcome) {
			case "", "accept", "answer", "answered":
				outcome = "answered"
			}
		} else if outcome == "" {
			outcome = "accepted"
		}
		return decision, outcome, nil
	})
	if err != nil {
		return defaultResp, err
	}
	if dec, ok := rawResp.(agentproto.RequestDecision); ok {
		if !isUserInput && grant != "" && grantsSession(dec) {
			s.rememberApprovalGrant(sessionID, grant)
		}
		return given(s, sessionID, dec), nil
	}
	return defaultResp, nil
}

func parseApprovalUserQuestions(raw json.RawMessage) []agentproto.PendingQuestion {
	var parsed struct {
		Questions []struct {
			ID          string `json:"id"`
			Header      string `json:"header"`
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			// ChoicesOnly marks a protocol that rejects anything but the
			// listed options, so no typed answer may be offered.
			ChoicesOnly bool `json:"choicesOnly"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
				Preview     string `json:"preview"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Questions) == 0 {
		return nil
	}
	out := make([]agentproto.PendingQuestion, 0, len(parsed.Questions))
	for i, q := range parsed.Questions {
		questionText := strings.TrimSpace(q.Question)
		id := strings.TrimSpace(q.ID)
		if id == "" {
			// Match Claude Code AskUserQuestion contract & T3 Code: key answers by exact question text.
			if questionText != "" {
				id = questionText
			} else {
				id = fmt.Sprintf("q-%d", i+1)
			}
		}
		header := strings.TrimSpace(q.Header)
		if header == "" {
			header = fmt.Sprintf("Question %d", i+1)
		}
		opts := make([]agentproto.PendingQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			desc := o.Description
			if strings.TrimSpace(desc) == "" {
				desc = o.Label
			}
			opts = append(opts, agentproto.PendingQuestionOption{
				Label:       o.Label,
				Description: desc,
				Preview:     o.Preview,
			})
		}
		out = append(out, agentproto.PendingQuestion{
			ID:            id,
			Header:        header,
			Question:      questionText,
			IsMultiSelect: q.MultiSelect,
			IsOther:       !q.ChoicesOnly,
			ChoicesOnly:   q.ChoicesOnly,
			Options:       opts,
		})
	}
	return out
}

// observeStep records command/file summaries for HandoffBundle and fans out StepEvents to HookChain.
func (s *Service) observeStep(ctx context.Context, sessionID string, step StepEvent) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	step = shown(s, sid, step)
	if step.Kind == StepKindCommand && step.ExitCode != nil {
		s.RecordSessionCommand(sid, agentproto.CommandSummary{
			Command:    strings.TrimSpace(step.Command),
			Cwd:        strings.TrimSpace(step.Cwd),
			ExitCode:   int(*step.ExitCode),
			DurationMs: step.DurationMs,
			StderrTail: firstNonEmptyString(step.StderrTail, step.Output),
		})
	}
	if len(step.Changes) > 0 {
		files := make([]string, 0, len(step.Changes))
		for _, ch := range step.Changes {
			if p := strings.TrimSpace(ch.Path); p != "" {
				files = append(files, p)
			}
		}
		if len(files) > 0 {
			s.RecordSessionCommand(sid, agentproto.CommandSummary{}, files...)
		}
	}
	if step.TokensDelta > 0 || step.TotalTokens > 0 {
		now, known := s.sessionTokenUsage(sid)
		s.sched.schedMu.Lock()
		if tr := s.sched.turnTrackBySess[sid]; tr != nil {
			tr.use.step(step, now, known)
			if step.TokensDelta > 0 {
				tr.tokensUsed += step.TokensDelta
			} else if step.TotalTokens > tr.tokensUsed {
				tr.tokensUsed = step.TotalTokens
			}
		}
		s.sched.schedMu.Unlock()
	}

	sess, _, ok := s.store.FindSession(sid)
	if !ok {
		return
	}
	if allSchedulersNil(&sess) {
		return
	}
	hc := s.HookChain()
	if hc == nil {
		return
	}
	sessCopy := agentproto.CloneSession(sess)
	_ = hc.RunOnStepObserved(ctx, &sessCopy, step)
}
