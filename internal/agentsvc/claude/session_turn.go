//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"sync"
	"time"
)

// SwitchModelInSession performs a zero-restart hot switch inside the live Claude process
// via `set_model`, `apply_flag_settings({effortLevel})`, and `get_settings` readback verification.
func (s *Session) SwitchModelInSession(ctx context.Context, model, effort, serviceTier string) error {
	s.mu.Lock()
	cw := s.contextWindow
	at := s.alwaysThinking
	uc := s.ultracode
	if strings.EqualFold(strings.TrimSpace(serviceTier), "ultracode") {
		uc = true
	}
	s.mu.Unlock()
	return s.SwitchSelectionInSession(ctx, model, effort, serviceTier, cw, at, uc)
}

type claudeSelectionSwitchSpec struct {
	reqModel       string
	routedModel    string
	wireModel      string
	reqEffort      string
	cliEffort      string
	reqTier        string
	reqCW          string
	alwaysThinking *bool
	ultracode      bool
}

// SwitchSelectionInSession applies model, effort, fastMode, ultracode, contextWindow, and alwaysThinking
// changes live when safe (matching T3 Code canApplyClaudeSelectionLive), or cleanly restarts the warm CLI
// when required (binary upgrade, pinned custom alias change, clearing effort to default, or permission mismatch).
func (s *Session) SwitchSelectionInSession(ctx context.Context, model, effort, serviceTier, contextWindow string, alwaysThinking *bool, ultracode bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	proc, err := s.ensureWarmProcess(ctx)
	if err != nil {
		return err
	}

	reqModel := strings.TrimSpace(model)
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, s.cwd)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.cwd, parsedExtra.settingsMap, reqModel)
	reqCW := strings.TrimSpace(contextWindow)
	wireModel := agentsvc.ApplyClaudeContextWindowSuffix(routedModel, reqCW)
	reqEffort := strings.TrimSpace(effort)
	cliEffort, _ := agentsvc.NormalizeClaudeEffortForModel(reqModel, reqEffort)
	reqTier := strings.TrimSpace(serviceTier)
	sel := claudeSelectionSwitchSpec{
		reqModel:       reqModel,
		routedModel:    routedModel,
		wireModel:      wireModel,
		reqEffort:      reqEffort,
		cliEffort:      cliEffort,
		reqTier:        reqTier,
		reqCW:          reqCW,
		alwaysThinking: alwaysThinking,
		ultracode:      ultracode,
	}

	s.mu.Lock()
	prevBinReal := s.procState.startedBinaryRealPath
	prevStartedModel := s.procState.startedWithModel
	prevPinnedAlias := s.procState.startedPinnedAlias
	prevEffort := s.effort
	prevCW := s.procState.startedContextWindow
	prevOpenedPerm := s.mcp.openedPermissionMode
	hasBg := s.runningBackgroundTaskCountLocked() > 0
	activeTurn := s.turn.activeTurnID
	procEnv := s.procState.procEnv
	s.mu.Unlock()

	cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), procEnv)
	bypassAvail := ResolveBypassAvailability(cfgDir, s.cwd, parsedExtra.settingsMap)
	wantPerm, _ := RuntimeModeToClaudePermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	nextPinnedAlias := PinnedCustomModelAlias(routedModel, cfg.CustomModels)
	curBinReal := ResolveBinaryRealPath(s.driver.executablePath())
	binaryUpgraded := routedModel != "" && routedModel != prevStartedModel && prevBinReal != "" && curBinReal != "" && curBinReal != prevBinReal
	pinnedChanged := routedModel != "" && nextPinnedAlias != prevPinnedAlias
	clearingEffort := prevEffort != "" && strings.EqualFold(reqEffort, "default")
	permMismatch := prevOpenedPerm != "" && wantPerm != "" && prevOpenedPerm != wantPerm
	cwChanged := reqCW != "" && reqCW != prevCW && wireModel == ""

	if binaryUpgraded || pinnedChanged || clearingEffort || permMismatch || cwChanged {
		if hasBg {
			return errors.New("cannot restart Claude Code to apply model/settings change while background tasks are running")
		}
		if activeTurn == "" {
			return s.restartClaudeSessionForSelection(ctx, sel)
		}
	}

	ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
	defer cancel()

	if err := s.applyClaudeLiveSelectionControls(ctlCtx, proc, sel); err != nil {
		return err
	}
	if err := s.verifyClaudeSettingsReadback(ctlCtx, proc, sel); err != nil {
		return err
	}

	s.commitClaudeSelectionState(sel, false)
	s.armIdleTimer()
	return nil
}

func (s *Session) invalidateStartedModel() {
	s.mu.Lock()
	s.procState.startedWithModel = ""
	s.mu.Unlock()
}

func (s *Session) commitClaudeSelectionState(sel claudeSelectionSwitchSpec, restarting bool) {
	s.mu.Lock()
	prevModel := s.model
	prevCW := s.procState.startedContextWindow
	if sel.reqModel != "" {
		s.model = sel.reqModel
	}
	if sel.reqEffort != "" {
		if strings.EqualFold(sel.reqEffort, "default") {
			s.effort = ""
		} else {
			s.effort = sel.reqEffort
		}
	}
	if sel.reqTier != "" {
		s.serviceTier = sel.reqTier
	}
	if sel.reqCW != "" {
		s.contextWindow = sel.reqCW
		if !restarting {
			s.procState.startedContextWindow = sel.reqCW
		}
	}
	if !restarting && ((sel.reqCW != "" && !strings.EqualFold(sel.reqCW, prevCW)) || (sel.reqModel != "" && !strings.EqualFold(sel.reqModel, prevModel))) {
		s.usage.contextWindows = nil
	}
	if sel.alwaysThinking != nil {
		v := *sel.alwaysThinking
		s.alwaysThinking = &v
	}
	s.ultracode = sel.ultracode
	s.mu.Unlock()
}

func (s *Session) restartClaudeSessionForSelection(ctx context.Context, sel claudeSelectionSwitchSpec) error {
	s.commitClaudeSelectionState(sel, true)
	s.mu.Lock()
	oldProc := s.proc
	s.proc = nil
	s.procState.idleExited = true
	s.mu.Unlock()
	if oldProc != nil {
		_ = oldProc.Close()
	}
	if _, err := s.ensureWarmProcess(ctx); err != nil {
		return err
	}
	s.armIdleTimer()
	return nil
}

func (s *Session) applyClaudeLiveSelectionControls(ctlCtx context.Context, proc *liveClaudeProcess, sel claudeSelectionSwitchSpec) error {
	if sel.wireModel != "" {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeSetModel,
			"model":   sel.wireModel,
		}); err != nil {
			s.invalidateStartedModel()
			return fmt.Errorf("claude set_model failed: %w", err)
		}
	}

	s.mu.Lock()
	curUltracode := s.ultracode
	s.mu.Unlock()

	flagSettings := map[string]any{}
	if sel.cliEffort != "" {
		flagSettings["effortLevel"] = sel.cliEffort
	}
	if sel.reqTier != "" {
		switch strings.ToLower(sel.reqTier) {
		case "fast":
			flagSettings["fastMode"] = true
		case "standard", "default":
			flagSettings["fastMode"] = false
		}
	}
	// Keep ultracode orthogonal to fastMode (matching T3 Code ClaudeModelCatalog withUltracodeToggle).
	if sel.ultracode {
		flagSettings["ultracode"] = true
	} else if curUltracode {
		flagSettings["ultracode"] = nil
	}
	if sel.alwaysThinking != nil {
		flagSettings["alwaysThinkingEnabled"] = *sel.alwaysThinking
	}
	if len(flagSettings) > 0 {
		if _, err := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype":  ControlSubtypeApplyFlagSettings,
			"settings": flagSettings,
		}); err != nil {
			s.invalidateStartedModel()
			return fmt.Errorf("claude apply_flag_settings failed: %w", err)
		}
	}
	return nil
}

func (s *Session) verifyClaudeSettingsReadback(ctlCtx context.Context, proc *liveClaudeProcess, sel claudeSelectionSwitchSpec) error {
	if sel.reqModel == "" && sel.cliEffort == "" {
		return nil
	}
	rawReadback, err := proc.sendControlRequest(ctlCtx, map[string]any{
		"subtype": ControlSubtypeGetSettings,
	})
	if err != nil {
		if !isUnsupportedControlSubtypeErr(err) {
			s.invalidateStartedModel()
			return fmt.Errorf("claude get_settings readback failed: %w", err)
		}
		return nil
	}
	if len(rawReadback) == 0 {
		return nil
	}
	var rb settingsReadback
	if json.Unmarshal(rawReadback, &rb) != nil {
		return nil
	}
	if sel.reqModel != "" && strings.TrimSpace(rb.Effective.Model) != "" &&
		!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), sel.reqModel) &&
		!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), sel.routedModel) &&
		!strings.EqualFold(strings.TrimSpace(rb.Effective.Model), sel.wireModel) {
		s.invalidateStartedModel()
		return &SettingsReadbackMismatchError{
			Field:    "model",
			Expected: sel.reqModel,
			Actual:   strings.TrimSpace(rb.Effective.Model),
		}
	}
	if sel.cliEffort != "" && strings.TrimSpace(rb.Effective.EffortLevel) != "" &&
		!strings.EqualFold(strings.TrimSpace(rb.Effective.EffortLevel), sel.cliEffort) {
		s.invalidateStartedModel()
		return &SettingsReadbackMismatchError{
			Field:    "effortLevel",
			Expected: sel.cliEffort,
			Actual:   strings.TrimSpace(rb.Effective.EffortLevel),
		}
	}
	return nil
}

// AttachMCP sends a `set_mcp_servers` control frame with `Authorization: Bearer <token>` and
// 65m tool timeout over stdin to the warm Claude process.
func (s *Session) AttachMCP(ctx context.Context, endpointURL, bearerToken string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ep := strings.TrimSpace(endpointURL)
	tok := strings.TrimSpace(bearerToken)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("claude session closed")
	}
	s.mcp.mcpEndpointURL = ep
	s.mcp.mcpBearerToken = tok
	proc := s.proc
	s.mu.Unlock()

	if proc == nil || !proc.Alive() || ep == "" {
		return nil
	}
	return s.sendMCPServersControl(ctx, proc, ep, tok)
}

// StartTurn writes a user prompt frame to the warm persistent Claude CLI process (transparently
// relaunching with `--resume <nativeSessionId>` if previously closed on 30m idle timeout) and
// streams events asynchronously until the `result` frame completes the turn.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.recycleStaleClaudeProcBeforeTurn(req.AllowedTools, req.DisallowedTools)

	proc, err := s.ensureWarmProcess(ctx)
	if err != nil {
		return "", err
	}

	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	proc, effModel, effEffort, err := s.applyClaudeTurnSelectionAndPerm(ctx, proc, req, wantModel, wantEffort)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("claude session closed")
	}
	if s.turn.activeTurnID != "" {
		s.mu.Unlock()
		return "", errors.New("claude session already has an active turn")
	}
	turnID, nativeID, promptUUID, tails, budget := s.resetClaudeTurnStateLocked(req.TurnIDHint)
	s.mu.Unlock()

	drainDetachedTaskTails(tails)

	// Inject prompt-level effort token (e.g. `ultrathink`) using effective session model/effort,
	// never prepending onto slash commands (which would break `/compact`, `/review`, `/goal`, etc.).
	if wantModel != "" {
		effModel = wantModel
	}
	if wantEffort != "" {
		effEffort = wantEffort
	}
	injectClaudePromptEffort(&req.Prompt, effModel, effEffort)

	s.emitEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	s.maybeAnnounceAutoFallback(turnID)

	if proc.pipes.PID > 0 {
		sharedDescendantTracker.MarkWorking(proc.pipes.PID)
	}

	skillTargets := s.resolveSkillTargets(ctx)
	userMsg := map[string]any{
		"type": "user",
		"uuid": promptUUID,
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudeUserContentWithBudget(req, skillTargets, budget, promptUUID),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}

	if err := proc.writeJSONLine(userMsg); err != nil {
		if budget != nil {
			budget.Refund(promptUUID)
		}
		if proc.pipes.PID > 0 {
			sharedDescendantTracker.MarkSettled(proc.pipes.PID)
		}
		s.mu.Lock()
		done := s.turn.activeTurnDone
		s.turn.activeTurnID = ""
		s.turn.activeTurnDone = nil
		s.turn.activePromptUUID = ""
		s.turn.steersClosed = true
		s.mu.Unlock()
		if done != nil {
			close(done)
		}
		s.armIdleTimer()
		return "", err
	}
	if budget != nil {
		budget.Commit(promptUUID)
	}
	return turnID, nil
}

func (s *Session) recycleStaleClaudeProcBeforeTurn(allowedTools, disallowedTools []string) {
	// Match T3 Code #38528: before reusing a warm process, check if an external `claude --resume`
	// terminal session appended unseen messages to the `.jsonl` transcript. Skip if resuming at a
	// specific message anchor or if scheduled wakeups / background work are active.
	s.mu.Lock()
	hasLiveProc := s.proc != nil && s.proc.Alive()
	existingNativeID := s.nativeThreadID
	hasBgWork := s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.scheduledWakeups) > 0
	hasResumeAnchor := s.resumeAtTurnID != ""
	var emittedCopy map[string]struct{}
	if hasLiveProc && existingNativeID != "" && !hasBgWork && !hasResumeAnchor && len(s.stream.emittedMessageUUIDs) > 0 {
		emittedCopy = make(map[string]struct{}, len(s.stream.emittedMessageUUIDs))
		for k := range s.stream.emittedMessageUUIDs {
			emittedCopy[k] = struct{}{}
		}
	}
	procEnvCopy := s.procState.procEnv
	if len(allowedTools) > 0 {
		s.mcp.allowedTools = append([]string(nil), allowedTools...)
	}
	if len(disallowedTools) > 0 {
		s.mcp.disallowedTools = append([]string(nil), disallowedTools...)
	}
	s.mu.Unlock()

	if len(emittedCopy) > 0 {
		cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), procEnvCopy)
		if agentsvc.TranscriptHasUnseenMessages(cfgDir, existingNativeID, emittedCopy) {
			s.mu.Lock()
			if s.proc != nil && s.turn.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 {
				stale := s.proc
				s.proc = nil
				s.procState.idleExited = true
				s.mu.Unlock()
				_ = stale.Close()
			} else {
				s.mu.Unlock()
			}
		}
	}

	if hasLiveProc && !hasBgWork {
		var wantPluginDirs []string
		if s.driver.pluginDirs != nil {
			wantPluginDirs = s.driver.pluginDirs(s.cwd)
		}
		var staleProc *liveClaudeProcess
		s.mu.Lock()
		if s.proc != nil && s.turn.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 &&
			(s.procState.recycleForExtensionChange || !slices.Equal(s.procState.startedPluginDirs, wantPluginDirs)) {
			s.stopIdleTimerLocked()
			staleProc = s.proc
			s.proc = nil
			s.procState.idleExited = true
			s.procState.idlePinStartedAt = time.Time{}
			s.procState.recycleForExtensionChange = false
		}
		s.mu.Unlock()
		if staleProc != nil {
			_ = staleProc.Close()
		}
	}
}

func (s *Session) applyClaudeTurnSelectionAndPerm(ctx context.Context, proc *liveClaudeProcess, req agentsvc.ProviderTurnRequest, wantModel, wantEffort string) (*liveClaudeProcess, string, string, error) {
	// Apply per-turn model/effort/fastMode/ultracode/contextWindow/alwaysThinking hot-switch if requested.
	s.mu.Lock()
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	curCW := s.contextWindow
	curAT := s.alwaysThinking
	curUC := s.ultracode
	s.mu.Unlock()
	wantTier := strings.TrimSpace(req.ServiceTier)
	wantCW := strings.TrimSpace(req.ContextWindow)
	wantUC := req.Ultracode || strings.EqualFold(wantTier, "ultracode")
	atChanged := req.AlwaysThinking != nil && (curAT == nil || *req.AlwaysThinking != *curAT)
	if (wantModel != "" && wantModel != curModel) ||
		(wantEffort != "" && wantEffort != curEffort) ||
		(wantTier != "" && wantTier != curTier) ||
		(wantCW != "" && wantCW != curCW) ||
		atChanged ||
		(wantUC != curUC) {
		if err := s.SwitchSelectionInSession(ctx, wantModel, wantEffort, wantTier, wantCW, req.AlwaysThinking, wantUC); err != nil {
			return nil, "", "", err
		}
		var err error
		proc, err = s.ensureWarmProcess(ctx)
		if err != nil {
			return nil, "", "", err
		}
	}

	// Read active/opened permission modes AFTER SwitchSelectionInSession (which may have restarted the process).
	s.mu.Lock()
	activePerm := s.mcp.activePermissionMode
	openedPerm := s.mcp.openedPermissionMode
	effModel := s.model
	effEffort := s.effort
	s.mu.Unlock()

	// Restore permission mode if a previous denied ExitPlanMode left Claude in plan mode.
	if activePerm == "plan" && openedPerm != "" && openedPerm != "plan" {
		ctlCtx, cancel := context.WithTimeout(ctx, DefaultControlTimeout)
		_, permErr := proc.sendControlRequest(ctlCtx, map[string]any{
			"subtype": ControlSubtypeSetPermissionMode,
			"mode":    openedPerm,
		})
		if permErr != nil && openedPerm == "bypassPermissions" {
			_, permErr = proc.sendControlRequest(ctlCtx, map[string]any{
				"subtype": ControlSubtypeSetPermissionMode,
				"mode":    "default",
			})
			if permErr == nil {
				openedPerm = "default"
			}
		}
		cancel()
		if permErr != nil {
			return nil, "", "", fmt.Errorf("failed to restore Claude permission mode %q after plan mode: %w", openedPerm, permErr)
		}
		s.mu.Lock()
		s.mcp.activePermissionMode = openedPerm
		s.mu.Unlock()
	}
	return proc, effModel, effEffort, nil
}

func (s *Session) resetClaudeTurnStateLocked(reqTurnIDHint string) (turnID, nativeID, promptUUID string, tails []*activeTaskTail, budget *AttachmentBudget) {
	s.stopIdleTimerLocked()
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	tails = s.detachAllTaskTailsLocked()
	turnID = strings.TrimSpace(reqTurnIDHint)
	if turnID == "" {
		turnID = agentsvc.NewProviderTurnID("claude-turn")
	}
	nativeID = s.nativeThreadID
	promptUUID = GenerateUUIDv4()
	s.turn.activeTurnID = turnID
	s.turn.lastTurnID = ""
	s.turn.activeTurnDone = make(chan struct{})
	s.turn.activePromptUUID = promptUUID
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = false
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.usage.steeredSegmentUsage = claudeTurnUsageAccum{}
	s.usage.steeredLedgerUsage = LedgerDeltaUsage{}
	s.usage.steeredLedgerValid = true
	s.usage.steeredFallbackText = ""
	s.stream.emittedAssistantText = false
	s.turn.rejectedRateLimits = nil
	s.turn.retryBudgetErr = ""
	s.stream.textStream.Reset()
	s.stream.curMessageID = ""
	s.stream.lastThinkingMsgID = ""
	s.stream.lastThinkingCount = 0
	s.stream.lastThinkingText = ""
	s.stream.lastThinkingPromoted = false
	s.stream.seenAssistantUUIDs = make(map[string]struct{})
	s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.tasks.inFlightTools = make(map[string]inFlightClaudeTool)
	s.tasks.foregroundTasks = make(map[string]bool)
	s.stream.compactionItemID = ""
	s.tasks.turnHasSubagents = false
	s.tasks.turnRootModels = make(map[string]bool)
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.usage.turnStepCum = agentsvc.TokenUsageSnapshot{}
	s.usage.compactionTokens = 0
	s.usage.hasCompactionTokens = false
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.usage.turnMeasuredSteps = 0
	budget = s.usage.attachmentBudget
	return turnID, nativeID, promptUUID, tails, budget
}

func injectClaudePromptEffort(prompt *string, model, effort string) {
	if prompt == nil {
		return
	}
	_, promptEff := agentsvc.NormalizeClaudeEffortForModel(model, effort)
	if promptEff == "" {
		return
	}
	trimmed := strings.TrimSpace(*prompt)
	// Never prepend prompt-level effort tokens onto slash commands (`/compact`, `/review`, `/goal`, etc.).
	if strings.HasPrefix(trimmed, "/") {
		return
	}
	if strings.HasPrefix(strings.ToLower(trimmed), promptEff) {
		return
	}
	*prompt = promptEff + "\n\n" + *prompt
}

// SteerTurn injects an active steering user message with priority="next" into the warm
// bidirectional stream-json process if a turn is running, moving foreground subagents to
// the background first (matching T3 Code ClaudeAdapterV2.steerTurn), or delegates to StartTurn when idle.
func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	activeTurn := s.turn.activeTurnID
	proc := s.proc
	nativeID := s.nativeThreadID
	curModel := s.model
	curEffort := s.effort
	curTier := s.serviceTier
	curCW := s.contextWindow
	curAT := s.alwaysThinking
	curUC := s.ultracode
	fgSubagents := make([]string, 0, len(s.tasks.inFlightSubagents))
	seenToolUse := make(map[string]bool)
	for taskID, toolUseID := range s.tasks.inFlightSubagents {
		// Only background genuinely foreground subagents (not already in activeBgTasks).
		if toolUseID != "" && !seenToolUse[toolUseID] {
			if _, alreadyBg := s.tasks.activeBgTasks[taskID]; !alreadyBg {
				seenToolUse[toolUseID] = true
				fgSubagents = append(fgSubagents, toolUseID)
			}
		}
	}
	s.mu.Unlock()

	if activeTurn == "" || proc == nil || !proc.Alive() {
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}

	// Move foreground subagents to background (5s cap) so the steer reaches Claude immediately.
	if len(fgSubagents) > 0 {
		bgCtx, bgCancel := context.WithTimeout(ctx, 5*time.Second)
		var wg sync.WaitGroup
		for _, toolUseID := range fgSubagents {
			wg.Add(1)
			go func(tid string) {
				defer wg.Done()
				_, _ = proc.sendControlRequest(bgCtx, map[string]any{
					"subtype":     ControlSubtypeBackgroundTasks,
					"tool_use_id": tid,
				})
			}(toolUseID)
		}
		wg.Wait()
		bgCancel()
	}

	// Apply live model/effort/fastMode/ultracode selection on steer if changed.
	wantModel := strings.TrimSpace(req.Model)
	wantEffort := strings.TrimSpace(req.Effort)
	wantTier := strings.TrimSpace(req.ServiceTier)
	wantCW := strings.TrimSpace(req.ContextWindow)
	wantUC := req.Ultracode || strings.EqualFold(wantTier, "ultracode")
	atChanged := req.AlwaysThinking != nil && (curAT == nil || *req.AlwaysThinking != *curAT)
	if (wantModel != "" && wantModel != curModel) ||
		(wantEffort != "" && wantEffort != curEffort) ||
		(wantTier != "" && wantTier != curTier) ||
		(wantCW != "" && wantCW != curCW) ||
		atChanged ||
		(wantUC != curUC) {
		_ = s.SwitchSelectionInSession(ctx, wantModel, wantEffort, wantTier, wantCW, req.AlwaysThinking, wantUC)
	}

	effModel := curModel
	if wantModel != "" {
		effModel = wantModel
	}
	effEffort := curEffort
	if wantEffort != "" {
		effEffort = wantEffort
	}
	injectClaudePromptEffort(&req.Prompt, effModel, effEffort)

	skillTargets := s.resolveSkillTargets(ctx)
	steerUUID := GenerateUUIDv4()

	// Re-check turn state and register pending steer atomically under s.mu (preventing steersClosed race).
	s.mu.Lock()
	if s.turn.steersClosed || s.turn.activeTurnID != activeTurn || s.proc != proc || !proc.Alive() {
		s.mu.Unlock()
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}
	budget := s.usage.attachmentBudget
	s.turn.wasSteered = true
	s.turn.pendingSteers = append(s.turn.pendingSteers, pendingClaudeSteer{uuid: steerUUID, req: req})
	s.mu.Unlock()

	userMsg := map[string]any{
		"type":     "user",
		"uuid":     steerUUID,
		"priority": "next",
		"message": map[string]any{
			"role":    "user",
			"content": buildClaudeUserContentWithBudget(req, skillTargets, budget, steerUUID),
		},
	}
	if nativeID != "" {
		userMsg["session_id"] = nativeID
	}
	if err := proc.writeJSONLine(userMsg); err != nil {
		if budget != nil {
			budget.Refund(steerUUID)
		}
		// Remove failed steer WITHOUT calling acknowledgeSteerUUIDs (which would re-commit the refunded budget!).
		s.removePendingSteerLockedOrUnlock(steerUUID)
		return "", false, err
	}
	return activeTurn, true, nil
}

func (s *Session) removePendingSteerLockedOrUnlock(steerUUID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.turn.pendingSteers[:0]
	for _, st := range s.turn.pendingSteers {
		if st.uuid != steerUUID {
			kept = append(kept, st)
		}
	}
	s.turn.pendingSteers = kept
}

func (s *Session) resolveSkillTargets(ctx context.Context) map[string]SkillTarget {
	if strings.TrimSpace(s.cwd) == "" {
		return nil
	}
	var (
		skills []agentsvc.SkillMeta
		err    error
	)
	if s.driver.skillCatalogInst != nil {
		skills, err = s.driver.skillCatalogInst(ctx, s.providerInstanceID, s.cwd)
	} else if s.driver.skillCatalog != nil {
		skills, err = s.driver.skillCatalog(ctx, s.cwd)
	} else {
		return nil
	}
	if err != nil || len(skills) == 0 {
		return nil
	}
	out := make(map[string]SkillTarget, len(skills)*2)
	byExt := make(map[string][]agentsvc.SkillMeta)
	var extOrder []string
	for _, sk := range skills {
		if !sk.Enabled {
			continue
		}
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			continue
		}
		scope := strings.TrimSpace(sk.Scope)
		cmdName := ""
		extID := ""
		if strings.HasPrefix(strings.ToLower(scope), "extension:") {
			extID = strings.ToLower(strings.TrimSpace(scope[len("extension:"):]))
			base := name
			if extID != "" && strings.HasPrefix(strings.ToLower(base), extID+":") {
				base = strings.TrimSpace(base[len(extID)+1:])
			}
			if extID != "" && base != "" {
				cmdName = extID + ":" + base
			}
		} else if scope == "repo-agents" || scope == "user-agents" {
			if !strings.Contains(name, ":") {
				cmdName = "agents-skills:" + name
			}
		}
		target := SkillTarget{
			Path:               strings.TrimSpace(sk.Path),
			UserInvocationOnly: sk.UserInvocationOnly,
			CommandName:        cmdName,
		}
		out[name] = target
		if cmdName != "" {
			if _, exists := out[cmdName]; !exists {
				out[cmdName] = target
			}
		}
		if extID != "" {
			if _, seen := byExt[extID]; !seen {
				extOrder = append(extOrder, extID)
			}
			byExt[extID] = append(byExt[extID], sk)
		}
	}
	for _, extID := range extOrder {
		if _, exists := out[extID]; exists {
			continue
		}
		list := byExt[extID]
		chosen := list[0]
		for _, sk := range list {
			if strings.EqualFold(sk.Name, "using-"+extID) || strings.EqualFold(sk.Name, extID) {
				chosen = sk
				break
			}
		}
		if !strings.EqualFold(chosen.Name, "using-"+extID) && !strings.EqualFold(chosen.Name, extID) {
			for _, sk := range list {
				if strings.EqualFold(sk.Name, "artifacts") {
					chosen = sk
					break
				}
			}
		}
		if target, ok := out[strings.TrimSpace(chosen.Name)]; ok {
			out[extID] = target
		}
	}
	return out
}
