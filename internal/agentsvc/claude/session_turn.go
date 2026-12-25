//go:build !ios && !android

package claude

import (
	"context"
	"errors"
	"fmt"
	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"sync"
	"time"
)

// SwitchModelInSession performs a zero-restart hot switch inside the live Claude process
// via `set_model` and `apply_flag_settings({effortLevel})`.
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
// changes live when safe, or cleanly restarts the warm CLI when required.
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
	parsedExtra := settings.ParseLaunchArgs(cfg.LaunchArgs, s.cwd)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.settingsDir(), parsedExtra.SettingsMap, reqModel)
	reqCW := strings.TrimSpace(contextWindow)
	wireModel := agentproto.ApplyClaudeContextWindowSuffix(routedModel, reqCW)
	reqEffort := strings.TrimSpace(effort)
	cliEffort, _ := agentproto.NormalizeClaudeEffortForModel(reqModel, reqEffort)
	sel := claudeSelectionSwitchSpec{
		reqModel:       reqModel,
		routedModel:    routedModel,
		wireModel:      wireModel,
		reqEffort:      reqEffort,
		cliEffort:      cliEffort,
		reqTier:        strings.TrimSpace(serviceTier),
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
	hasBg := s.runningBackgroundTaskCountLocked() > 0 || s.hasPendingWakeupLocked(time.Now()) ||
		s.hasActiveClaudeCronLocked() || s.procState.servicePinned
	activeTurn := s.turn.activeTurnID
	procEnv := s.procState.procEnv
	s.mu.Unlock()

	cfgDir := settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), procEnv)
	bypassAvail := settings.ResolveBypassAvailability(cfgDir, s.settingsDir(), parsedExtra.SettingsMap)
	wantPerm, _ := settings.RuntimeModeToPermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	nextPinnedAlias := settings.PinnedCustomModelAlias(routedModel, cfg.CustomModels)
	curBinReal := settings.ResolveBinaryRealPath(s.driver.executablePath())
	binaryUpgraded := routedModel != "" && routedModel != prevStartedModel && prevBinReal != "" && curBinReal != "" && curBinReal != prevBinReal
	pinnedChanged := routedModel != "" && nextPinnedAlias != prevPinnedAlias
	clearingEffort := prevEffort != "" && strings.EqualFold(reqEffort, "default")
	permMismatch := prevOpenedPerm != "" && wantPerm != "" && prevOpenedPerm != wantPerm
	cwChanged := reqCW != "" && reqCW != prevCW && wireModel == ""

	if binaryUpgraded || pinnedChanged || clearingEffort || permMismatch || cwChanged {
		if activeTurn == "" {
			if hasBg {
				return errors.New("cannot restart Claude Code to apply model/settings change while background work or session services are running")
			}
			return s.restartClaudeSessionForSelection(ctx, sel)
		}
		return fmt.Errorf("%w: Claude Code cannot apply this model or settings change inside the active turn", agentsvc.ErrSelectionSwitchRequiresRestart)
	}

	ctlCtx, cancel := context.WithTimeout(ctx, protocol.DefaultControlTimeout)
	defer cancel()

	if err := s.applyClaudeLiveSelectionControls(ctlCtx, proc, sel); err != nil {
		return s.fallbackClaudeSelectionControl(ctx, err, activeTurn, hasBg, sel)
	}

	s.commitClaudeSelectionState(sel, false)
	s.armIdleTimer()
	return nil
}

// fallbackClaudeSelectionControl replaces a failed live selection control with a
// clean provider restart when no turn is active. During an active turn the caller
// must decide whether to interrupt: Claude Code cannot hot-switch arbitrary
// gateway models, so the service restarts the turn with the newest selection.
func (s *Session) fallbackClaudeSelectionControl(
	ctx context.Context,
	cause error,
	activeTurn string,
	hasBg bool,
	sel claudeSelectionSwitchSpec,
) error {
	if activeTurn != "" {
		return fmt.Errorf("%w: %v", agentsvc.ErrSelectionSwitchRequiresRestart, cause)
	}
	if hasBg {
		return cause
	}
	return s.restartClaudeSessionForSelection(ctx, sel)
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
	s.mu.Lock()
	oldProc := s.proc
	s.mu.Unlock()
	if oldProc != nil && oldProc.PID() > 0 {
		switch s.unmanagedServiceState(oldProc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			return errors.New("cannot restart Claude Code to apply model/settings change while a session service is running")
		}
	}
	s.commitClaudeSelectionState(sel, true)
	s.mu.Lock()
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

func (s *Session) applyClaudeLiveSelectionControls(ctlCtx context.Context, proc *claudeSDK.Session, sel claudeSelectionSwitchSpec) error {
	if sel.wireModel != "" {
		if err := proc.SetModel(ctlCtx, sel.wireModel); err != nil {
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
	if sel.ultracode {
		flagSettings["ultracode"] = true
	} else if curUltracode {
		flagSettings["ultracode"] = nil
	}
	if sel.alwaysThinking != nil {
		flagSettings["alwaysThinkingEnabled"] = *sel.alwaysThinking
	}
	if len(flagSettings) > 0 {
		if err := proc.ApplyFlagSettings(ctlCtx, flagSettings); err != nil {
			s.invalidateStartedModel()
			return fmt.Errorf("claude apply_flag_settings failed: %w", err)
		}
	}
	return nil
}

// AttachMCP sends a `set_mcp_servers` control frame with `Authorization: Bearer <token>` over stdin.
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

// StartTurn writes a user prompt frame to the warm persistent Claude CLI process and streams events asynchronously.
func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	if s.driver != nil && s.driver.svc != nil && strings.TrimSpace(s.sessionID) != "" {
		if sess, proj, ok := s.driver.svc.FindSessionByID(s.sessionID); ok {
			if err := s.driver.svc.CheckCreationPolicy(sess, proj); err != nil {
				return "", err
			}
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ForceModel && strings.TrimSpace(req.Model) == "" {
		resolved, resolveErr := agentsvc.ResolveDefaultModelForProvider(ctx, s.driver, s.providerInstanceID, s.settingsDir())
		if resolveErr != nil {
			return "", resolveErr
		}
		req.Model = resolved
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", errors.New("claude session closed")
	}
	if s.turn.activeTurnID != "" || s.turn.starting {
		s.mu.Unlock()
		return "", fmt.Errorf("claude session already has an active turn: %w", agentsvc.ErrTurnInProgress)
	}
	s.turn.starting = true
	s.stopIdleTimerLocked()
	s.mu.Unlock()
	started := false
	defer func() {
		if started {
			return
		}
		s.mu.Lock()
		s.turn.starting = false
		s.mu.Unlock()
		s.armIdleTimer()
	}()

	s.recycleStaleClaudeProcBeforeTurn(req)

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
	turnID, nativeID, promptUUID, tails, budget := s.resetClaudeTurnStateLocked(req.TurnIDHint)
	started = true
	s.mu.Unlock()

	drainDetachedTaskTails(tails)

	if wantModel != "" {
		effModel = wantModel
	}
	if wantEffort != "" {
		effEffort = wantEffort
	}
	if !agentsvc.IsNativeSlashCommandPrompt(req.Prompt) {
		if prefix := s.takeForkFallbackPrefix(); prefix != "" {
			req.Prompt = prefix + agentproto.ConversationContextSeparator + req.Prompt
		}
	}
	injectClaudePromptEffort(&req.Prompt, effModel, effEffort)

	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	s.maybeAnnounceAutoFallback(turnID)

	if proc.PID() > 0 {
		s.driver.descendantTracker().MarkWorking(proc.PID())
	}

	content := buildClaudeUserContentWithBudget(req, s.skillTargetsFor(ctx, req), budget, promptUUID)
	if err := proc.SendUserMessage(promptUUID, nativeID, "", content); err != nil {
		if budget != nil {
			budget.Refund(promptUUID)
		}
		if proc.PID() > 0 {
			s.driver.descendantTracker().MarkSettled(proc.PID())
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

func (s *Session) recycleStaleClaudeProcBeforeTurn(req agentsvc.ProviderTurnRequest) {
	allowedTools, disallowedTools := req.AllowedTools, req.DisallowedTools
	s.mu.Lock()
	hasLiveProc := s.proc != nil && s.proc.Alive()
	liveProcPID := 0
	if hasLiveProc {
		liveProcPID = s.proc.PID()
	}
	existingNativeID := s.nativeThreadID
	hasBgWork := s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.scheduledWakeups) > 0 ||
		s.hasPendingWakeupLocked(time.Now()) || s.procState.servicePinned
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
		cfgDir := settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), procEnvCopy)
		if TranscriptHasUnseenMessages(cfgDir, existingNativeID, emittedCopy) {
			if liveProcPID > 0 {
				switch s.unmanagedServiceState(liveProcPID) {
				case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
					return
				}
			}
			s.mu.Lock()
			if s.proc != nil && s.turn.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 &&
				!s.hasActiveClaudeCronLocked() && !s.procState.servicePinned {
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
		wantPluginDirs := s.pluginDirsWanted(namesSkill(req))
		s.mu.Lock()
		pluginDirsDiffer := s.proc != nil && s.turn.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 &&
			!s.hasActiveClaudeCronLocked() && !s.procState.servicePinned &&
			!slices.Equal(s.procState.startedPluginDirs, wantPluginDirs)
		pluginPID := 0
		if pluginDirsDiffer && s.proc != nil {
			pluginPID = s.proc.PID()
		}
		s.mu.Unlock()
		if pluginDirsDiffer && pluginPID > 0 {
			switch s.unmanagedServiceState(pluginPID) {
			case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
				return
			}
		}
		var staleProc *claudeSDK.Session
		s.mu.Lock()
		if pluginDirsDiffer && s.proc != nil && (pluginPID == 0 || s.proc.PID() == pluginPID) &&
			s.turn.activeTurnID == "" && s.runningBackgroundTaskCountLocked() == 0 &&
			!s.hasActiveClaudeCronLocked() && !s.procState.servicePinned &&
			!slices.Equal(s.procState.startedPluginDirs, wantPluginDirs) {
			s.stopIdleTimerLocked()
			staleProc = s.proc
			s.proc = nil
			s.procState.idleExited = true
			s.idleReaper().ResetPinStart()
		}
		s.mu.Unlock()
		if staleProc != nil {
			_ = staleProc.Close()
		}
	}
}

// pluginDirsWanted are the plugin folders the agent should have now. Finding
// them means looking through the project's skills, which takes many trips over
// the line when the project is on another computer. That goes on beside the
// message then and counts for the next one, unless this message names a skill.
func (s *Session) pluginDirsWanted(now bool) []string {
	if s.driver.pluginDirs == nil {
		return nil
	}
	look := func() {
		found, err := s.driver.pluginDirs(s.cwd)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.procState.findingPlugins = false
		if err == nil { // A folder that gives no answer has not lost its skills.
			s.procState.wantedPluginDirs = found
		}
	}
	beside := s.attachedWorkspace && !now
	if !beside {
		look()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if beside && !s.procState.findingPlugins {
		s.procState.findingPlugins = true
		go look()
	}
	return s.procState.wantedPluginDirs
}

func (s *Session) applyClaudeTurnSelectionAndPerm(ctx context.Context, proc *claudeSDK.Session, req agentsvc.ProviderTurnRequest, wantModel, wantEffort string) (*claudeSDK.Session, string, string, error) {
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

	s.mu.Lock()
	activePerm := s.mcp.activePermissionMode
	openedPerm := s.mcp.openedPermissionMode
	effModel := s.model
	effEffort := s.effort
	s.mu.Unlock()

	if activePerm == "plan" && openedPerm != "" && openedPerm != "plan" {
		ctlCtx, cancel := context.WithTimeout(ctx, protocol.DefaultControlTimeout)
		permErr := proc.SetPermissionMode(ctlCtx, openedPerm)
		if permErr != nil && openedPerm == "bypassPermissions" {
			permErr = proc.SetPermissionMode(ctlCtx, "default")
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

func (s *Session) resetClaudeTurnStateLocked(reqTurnIDHint string) (turnID, nativeID, promptUUID string, tails []*activeTaskTail, budget *protocol.AttachmentBudget) {
	s.stopIdleTimerLocked()
	s.stopBgWatchdogLocked()
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	s.clearPendingWakeupLocked()
	tails = s.detachAllTaskTailsLocked()
	turnID = strings.TrimSpace(reqTurnIDHint)
	if turnID == "" {
		turnID = agentsvc.NewProviderTurnID("claude-turn")
	}
	nativeID = s.nativeThreadID
	promptUUID = protocol.GenerateUUIDv4()
	s.turn.activeTurnID = turnID
	s.turn.starting = false
	s.turn.lastTurnID = ""
	s.turn.activeTurnDone = make(chan struct{})
	s.turn.activePromptUUID = promptUUID
	s.turn.turnPromptUUIDs = map[string]struct{}{promptUUID: {}}
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = false
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.usage.steeredSegmentUsage = claudeTurnUsageAccum{}
	s.usage.steeredLedgerUsage = protocol.LedgerDeltaUsage{}
	s.usage.steeredLedgerValid = true
	s.usage.steeredFallbackText = ""
	s.stream.emittedAssistantText = false
	s.stream.anchorTurnID, s.stream.anchorPrompt, s.stream.anchorEnd = turnID, promptUUID, ""
	s.turn.rejectedRateLimits = nil
	s.turn.retryBudgetErr = ""
	s.stream.textStream.Reset()
	s.stream.curMessageID = ""
	s.stream.lastThinkingMsgID = ""
	s.stream.lastThinkingCount = 0
	s.stream.lastThinkingText = ""
	s.stream.lastThinkingPromoted = false
	s.stream.streamThinkingCount = 0
	s.stream.deferredThinkingText = ""
	s.stream.streamPromotedThinking = ""
	s.stream.seenAssistantUUIDs = make(map[string]struct{})
	s.stream.streamBlocks = make(map[int]*claudeStreamBlockState)
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.tasks.inFlightTools = make(map[string]inFlightClaudeTool)
	s.tasks.foregroundTasks = make(map[string]bool)
	s.tasks.ignoredTaskIds = make(map[string]bool)
	s.stream.compactionItemID = ""
	s.tasks.turnHasSubagents = false
	s.tasks.turnRootModels = make(map[string]bool)
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.usage.turnStepCum = agentproto.TokenUsageSnapshot{}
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
	_, promptEff := agentproto.NormalizeClaudeEffortForModel(model, effort)
	if promptEff == "" {
		return
	}
	trimmed := strings.TrimSpace(*prompt)
	if strings.HasPrefix(trimmed, "/") {
		return
	}
	if strings.HasPrefix(strings.ToLower(trimmed), promptEff) {
		return
	}
	*prompt = promptEff + "\n\n" + *prompt
}

// SteerTurn injects an active steering user message with priority="next" into the warm process
// if a turn is running, moving foreground subagents to background first, or delegates to StartTurn.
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

	skillTargets := s.skillTargetsFor(ctx, req)
	if claudePromptNeedsOwnTurn(req, skillTargets) {
		return "", false, agentsvc.ErrSteerNeedsOwnTurn
	}

	if len(fgSubagents) > 0 {
		bgCtx, bgCancel := context.WithTimeout(ctx, 5*time.Second)
		var wg sync.WaitGroup
		for _, toolUseID := range fgSubagents {
			wg.Add(1)
			go func(tid string) {
				defer wg.Done()
				_ = proc.BackgroundTasks(bgCtx, tid)
			}(toolUseID)
		}
		wg.Wait()
		bgCancel()
	}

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
		if err := s.SwitchSelectionInSession(ctx, wantModel, wantEffort, wantTier, wantCW, req.AlwaysThinking, wantUC); err != nil {
			return "", false, err
		}
	}

	effModel := agentsvc.FirstNonEmptyString(wantModel, curModel)
	effEffort := agentsvc.FirstNonEmptyString(wantEffort, curEffort)
	injectClaudePromptEffort(&req.Prompt, effModel, effEffort)

	steerUUID := protocol.GenerateUUIDv4()

	s.mu.Lock()
	if s.turn.steersClosed || s.turn.activeTurnID != activeTurn || s.proc != proc || !proc.Alive() {
		s.mu.Unlock()
		turnID, err := s.StartTurn(ctx, req)
		return turnID, false, err
	}
	budget := s.usage.attachmentBudget
	s.turn.wasSteered = true
	if s.turn.turnPromptUUIDs == nil {
		s.turn.turnPromptUUIDs = make(map[string]struct{})
	}
	s.turn.turnPromptUUIDs[steerUUID] = struct{}{}
	s.turn.pendingSteers = append(s.turn.pendingSteers, pendingClaudeSteer{uuid: steerUUID, req: req})
	s.mu.Unlock()

	content := buildClaudeUserContentWithBudget(req, skillTargets, budget, steerUUID)
	if err := proc.SendUserMessage(steerUUID, nativeID, "next", content); err != nil {
		if budget != nil {
			budget.Refund(steerUUID)
		}
		s.removePendingSteerLockedOrUnlock(steerUUID)
		return "", false, err
	}
	return activeTurn, true, nil
}

func (s *Session) removePendingSteerLockedOrUnlock(steerUUID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.turn.turnPromptUUIDs, steerUUID)
	kept := s.turn.pendingSteers[:0]
	for _, st := range s.turn.pendingSteers {
		if st.uuid != steerUUID {
			kept = append(kept, st)
		}
	}
	s.turn.pendingSteers = kept
}

func claudePromptNeedsOwnTurn(req agentsvc.ProviderTurnRequest, skillTargets map[string]protocol.SkillTarget) bool {
	baseText, mentionsFrom := buildClaudePromptTextWithOffset(req)
	mergedTargets, nextText := mergeClaudeSkillTargetsForTurn(skillTargets, req.Skills, baseText, mentionsFrom)
	return protocol.PlanSkillDispatchFrom(nextText, mentionsFrom, mergedTargets) != nil
}

// SteerNeedsOwnTurn reports whether steering req mid-turn into a live Claude session
// would fail to expand a skill block and must instead run as its own turn (#48547/#48965).
func (s *Session) SteerNeedsOwnTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) bool {
	if s == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return claudePromptNeedsOwnTurn(req, s.skillTargetsFor(ctx, req))
}

// namesSkill reports whether a message names a skill, in its text or beside it.
func namesSkill(req agentsvc.ProviderTurnRequest) bool {
	return len(req.Skills) > 0 || protocol.MentionsSkill(req.Prompt)
}

// skillTargetsFor returns the skills that req can mean. Looking them up reads
// every skill of the project, so a message that names none goes without.
func (s *Session) skillTargetsFor(ctx context.Context, req agentsvc.ProviderTurnRequest) map[string]protocol.SkillTarget {
	if !namesSkill(req) {
		return nil
	}
	return s.resolveSkillTargets(ctx)
}

func (s *Session) resolveSkillTargets(ctx context.Context) map[string]protocol.SkillTarget {
	if strings.TrimSpace(s.cwd) == "" || s.driver == nil {
		return nil
	}
	skills, err := s.driver.ListSkillsForInstance(ctx, s.providerInstanceID, s.cwd)
	if err != nil || len(skills) == 0 {
		return nil
	}
	out := make(map[string]protocol.SkillTarget, len(skills)*2)
	for _, sk := range skills {
		if !sk.Enabled {
			continue
		}
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			continue
		}
		cmdName := ""
		if !strings.Contains(name, ":") {
			cmdName = protocol.InferPluginCommandName(name, sk.Path)
		}
		target := protocol.SkillTarget{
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
		if !strings.Contains(name, ":") {
			legacyName := "agents-skills:" + name
			if _, exists := out[legacyName]; !exists {
				legacy := target
				if legacy.CommandName == "" {
					legacy.CommandName = protocol.InferPluginCommandName(name, legacy.Path)
				}
				if legacy.CommandName == "" {
					legacy.CommandName = name
				}
				out[legacyName] = legacy
			}
		}
	}
	return out
}
