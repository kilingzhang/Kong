//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"slices"
	"strings"
	"sync"
	"time"
)

// Session implements agentsvc.ProviderSession for one Claude Code conversation.
type Session struct {
	driver                *Driver
	sessionID             string
	providerInstanceID    string
	serverID              string
	cwd                   string
	runtimeMode           string
	developerInstr        string
	delegatedTaskWillWake func() bool
	resourceEvent         func(resourcediag.Event)
	onEvent               func(agentsvc.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentsvc.RequestDecision, error)
	mu                    sync.Mutex
	proc                  *liveClaudeProcess
	closed                bool
	procState             claudeProcLifecycle
	nativeThreadID        string
	resumeAtTurnID        string
	model                 string
	effort                string
	serviceTier           string
	contextWindow         string
	alwaysThinking        *bool
	ultracode             bool
	mcp                   claudeMCPSessionState
	stream                claudeStreamDecodeState
	usage                 claudeUsageLedgerState
	turn                  claudeTurnExecState
	tasks                 claudeTaskTrackerState
}

type claudeTaskItem struct {
	ID      string
	Subject string
	Status  string
}

type activeTaskTail struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type claudeStreamBlockState struct {
	blockType string // "thinking" | "text" | "tool_use"
	streamed  bool
	text      string
}

type claudeTurnUsageAccum struct {
	InputTokens     int64
	CachedTokens    int64
	OutputTokens    int64
	ReasoningTokens int64
}

type claudeStreamMessageUsage struct {
	Model                    string
	InputTokens              int64
	CacheCreationInputTokens int64
	CacheReadInputTokens     int64
	OutputTokens             int64
	ThinkingTokens           int64
	Ephemeral1hInputTokens   int64
	Ephemeral5mInputTokens   int64
	Iterations               []claudeUsageIteration
}

type pendingClaudeSteer struct {
	uuid string
	req  agentsvc.ProviderTurnRequest
}

type inFlightClaudeTool struct {
	ItemKind    string
	StepKind    agentsvc.StepKind
	ToolName    string
	Command     string
	Cwd         string
	Changes     []agentsvc.FileChangeMeta
	StartedAtMs int64
	RawInput    json.RawMessage
}

func (s *Session) Driver() string { return agentsvc.DriverClaude }

func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }

func (s *Session) ServerID() string { return s.serverID }

func (s *Session) Cwd() string { return s.cwd }

func (s *Session) RuntimeMode() string { return s.runtimeMode }

func (s *Session) NativeThreadID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nativeThreadID
}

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

// Alive reports whether the warm underlying Claude CLI child process is currently running.
// After a 30m idle exit, Alive returns false (confirming zero resident idle processes) while
// subsequent StartTurn or SwitchModelInSession calls transparently relaunch with `--resume`.
func (s *Session) Alive() bool {
	s.mu.Lock()
	proc := s.proc
	closed := s.closed
	s.mu.Unlock()
	return !closed && proc != nil && proc.Alive()
}

// SetResumeSessionAt sets the rewind/resume anchor UUID used on the next transparent `--resume`.
func (s *Session) SetResumeSessionAt(messageUUID string) {
	s.mu.Lock()
	s.resumeAtTurnID = strings.TrimSpace(messageUUID)
	s.mu.Unlock()
}

func (s *Session) startProcess(ctx context.Context, resumeID, resumeAt string, forkSession bool) error {
	s.mu.Lock()
	model := s.model
	effort := s.effort
	tier := strings.ToLower(strings.TrimSpace(s.serviceTier))
	fastMode := tier == "fast"
	fastModeSet := tier == "standard" || tier == "default"
	ultracode := s.ultracode || tier == "ultracode"
	contextWindow := s.contextWindow
	var alwaysThinking *bool
	if s.alwaysThinking != nil {
		v := *s.alwaysThinking
		alwaysThinking = &v
	}
	allowedTools := append([]string(nil), s.mcp.allowedTools...)
	disallowedTools := append([]string(nil), s.mcp.disallowedTools...)
	mcpURL := s.mcp.mcpEndpointURL
	mcpTok := s.mcp.mcpBearerToken
	if s.usage.attachmentBudget == nil {
		s.usage.attachmentBudget = NewAttachmentBudget()
	}
	s.mu.Unlock()

	defaultOverrides := map[string]string{}
	if strings.TrimSpace(resumeID) != "" {
		// Match T3 Code claudeQueryEnvironment: wait for MCP servers to connect before first resumed turn
		// (only when user has not explicitly configured MCP_CONNECTION_NONBLOCKING).
		defaultOverrides["MCP_CONNECTION_NONBLOCKING"] = "0"
	}
	env := s.driver.envForSession(s.providerInstanceID, s.cwd, defaultOverrides)
	if s.sessionID != "" {
		env = append(env, "KONG_SESSION_ID="+s.sessionID)
	}
	if s.cwd != "" {
		env = append(env, "KONG_PROJECT_ROOT="+s.cwd)
	}
	var pluginDirs []string
	if s.driver.pluginDirs != nil {
		pluginDirs = s.driver.pluginDirs(s.cwd)
	}
	cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), env)
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	promptSuggestions := s.driver.resolvePromptSugg != nil && s.driver.resolvePromptSugg()
	parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, s.cwd)
	bypassAvail := ResolveBypassAvailability(cfgDir, s.cwd, parsedExtra.settingsMap)
	openedPerm, _ := RuntimeModeToClaudePermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	exePath := s.driver.executablePath()
	binRealPath := ResolveBinaryRealPath(exePath)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.cwd, parsedExtra.settingsMap, model)
	pinnedAlias := PinnedCustomModelAlias(routedModel, cfg.CustomModels)

	// Pre-approve Kong's own built-in control MCP tools (`mcp__kong__*`) in non-bypass modes
	// when MCP is attached (matching T3 Code ClaudeAdapterV2:2756-2814).
	if mcpURL != "" && openedPerm != "bypassPermissions" {
		allowedTools = append(allowedTools, "mcp__kong__*")
	}

	autoCompactWin := cfg.AutoCompactWindow
	if autoCompactWin <= 0 {
		if settingsWin := ResolveSettingsAutoCompactWindow(cfgDir, s.cwd, routedModel, env, parsedExtra.settingsMap); settingsWin > 0 {
			autoCompactWin = settingsWin
		}
	}

	// Only pass explicit fastMode:false when the model supports fastMode so unsupported models don't reject it.
	if fastModeSet && routedModel != "" {
		if cat, ok := agentsvc.ResolveClaudeCatalogModel(agentsvc.BuiltInClaudeModels(), routedModel); ok && !cat.SupportsFast() {
			fastModeSet = false
		}
	}

	bootAttempt := func(freshSessionID string) (*liveClaudeProcess, json.RawMessage, string, error) {
		spec := BuildLaunchSpec(LaunchParams{
			ExecutablePath:        exePath,
			ConfigDir:             cfgDir,
			Cwd:                   s.cwd,
			Env:                   env,
			Model:                 routedModel,
			Effort:                effort,
			FastMode:              fastMode,
			FastModeSet:           fastModeSet,
			Ultracode:             ultracode,
			ContextWindow:         contextWindow,
			AlwaysThinking:        alwaysThinking,
			AutoCompactWindow:     autoCompactWin,
			PromptSuggestions:     promptSuggestions,
			LaunchArgs:            cfg.LaunchArgs,
			CustomModels:          cfg.CustomModels,
			AllowedTools:          allowedTools,
			DisallowedTools:       disallowedTools,
			PluginDirs:            pluginDirs,
			RuntimeMode:           s.runtimeMode,
			BypassAvailability:    bypassAvail,
			SessionID:             freshSessionID,
			ResumeNativeSessionID: resumeID,
			ResumeSessionAt:       resumeAt,
			ForkSession:           forkSession,
			DeveloperInstructions: s.developerInstr,
		})
		proc, err := startLiveProcess(ctx, s.spawnProcessPipes, spec, s.handleStreamLine, s.handleProcessExit)
		if err != nil {
			return nil, nil, "", err
		}
		initReq := map[string]any{
			"subtype":              ControlSubtypeInitialize,
			"supportedDialogKinds": []string{"resume_return"},
		}
		if promptSuggestions {
			initReq["promptSuggestions"] = true
		}
		initCtx, initCancel := context.WithTimeout(ctx, s.driver.bootTimeout)
		initResp, err := proc.sendControlRequest(initCtx, initReq)
		initCancel()
		if err != nil {
			stderrTail := proc.stderrTail.String()
			_ = proc.Close()
			if DetectClaudeRootRefusal(stderrTail) {
				return nil, nil, "", fmt.Errorf("claude initialize refused under root/sudo: %s", ClaudeRootRefusalMarker)
			}
			if DetectClaudeConversationMissing(stderrTail) {
				return nil, nil, "", fmt.Errorf("claude resume failed: %s", stderrTail)
			}
			return nil, nil, "", fmt.Errorf("claude initialize failed: %w", err)
		}
		if mcpURL != "" {
			if err := s.sendMCPServersControl(ctx, proc, mcpURL, mcpTok); err != nil {
				_ = proc.Close()
				return nil, nil, "", err
			}
		}
		return proc, initResp, spec.RequestedPermissionMode, nil
	}

	s.mu.Lock()
	s.mcp.receivedInit = false
	s.mcp.openedPermissionMode = ""
	s.mcp.activePermissionMode = ""
	s.mu.Unlock()

	freshSID := ""
	if strings.TrimSpace(resumeID) == "" && !forkSession {
		freshSID = GenerateUUIDv4()
	}
	proc, initResp, reqPerm, err := bootAttempt(freshSID)
	// One-shot retry on boot/MCP registration timeout when starting a fresh session (#37943),
	// rotating the pre-allocated session UUID so the retry never collides with a partial start.
	if err != nil && resumeID == "" && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		if freshSID != "" {
			freshSID = GenerateUUIDv4()
		}
		proc, initResp, reqPerm, err = bootAttempt(freshSID)
	}
	if err != nil {
		return err
	}
	s.captureInitMetadata(initResp, forkSession)
	s.recordStartedProcess(claudeProcessStartInfo{
		proc:          proc,
		freshSID:      freshSID,
		env:           env,
		openedPerm:    openedPerm,
		reqPerm:       reqPerm,
		resumeAt:      resumeAt,
		binRealPath:   binRealPath,
		routedModel:   routedModel,
		pinnedAlias:   pinnedAlias,
		contextWindow: contextWindow,
		pluginDirs:    pluginDirs,
	})
	go s.checkExternalMCPAuthAsync(proc)
	return nil
}

type claudeProcessStartInfo struct {
	proc          *liveClaudeProcess
	freshSID      string
	env           []string
	openedPerm    string
	reqPerm       string
	resumeAt      string
	binRealPath   string
	routedModel   string
	pinnedAlias   string
	contextWindow string
	pluginDirs    []string
}

func (s *Session) recordStartedProcess(info claudeProcessStartInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nativeThreadID == "" && info.freshSID != "" {
		s.nativeThreadID = info.freshSID
	}
	s.proc = info.proc
	s.procState.procEnv = info.env
	s.procState.idleExited = false
	s.procState.idlePinStartedAt = time.Time{}
	if info.reqPerm != "" {
		s.mcp.requestedPermissionMode = info.reqPerm
	} else {
		s.mcp.requestedPermissionMode = info.openedPerm
	}
	if !s.mcp.receivedInit && s.mcp.openedPermissionMode == "" {
		s.mcp.openedPermissionMode = info.openedPerm
	}
	if s.mcp.activePermissionMode == "" {
		s.mcp.activePermissionMode = s.mcp.openedPermissionMode
	}
	// CRITICAL: clear one-shot `--resume-session-at` once applied so subsequent idle restarts
	// do not silently rewind past newly completed turns!
	if info.resumeAt != "" && s.resumeAtTurnID == info.resumeAt {
		s.resumeAtTurnID = ""
	}
	s.procState.startedBinaryRealPath = info.binRealPath
	s.procState.startedWithModel = info.routedModel
	s.procState.startedPinnedAlias = info.pinnedAlias
	s.procState.startedContextWindow = info.contextWindow
	s.procState.startedPluginDirs = slices.Clone(info.pluginDirs)
	s.procState.recycleForExtensionChange = false
	// Initialize explicit non-nil empty baseline so ComputeLedgerDelta detects backwards resets safely.
	s.usage.modelLedger = make(ModelLedger)
}

func (s *Session) maybeAnnounceAutoFallback(turnID string) {
	if strings.TrimSpace(turnID) == "" {
		return
	}
	s.mu.Lock()
	receivedInit := s.mcp.receivedInit
	reqPerm := s.mcp.requestedPermissionMode
	openedPerm := s.mcp.openedPermissionMode
	nativeID := s.nativeThreadID
	cfgDir := ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), s.procState.procEnv)
	cwd := s.cwd
	s.mu.Unlock()
	if !receivedInit || reqPerm != "auto" || openedPerm == "auto" {
		return
	}
	dedupKey := nativeID
	if dedupKey == "" {
		dedupKey = s.sessionID
	}
	if s.driver != nil && !s.driver.markAutoFallbackAnnounced(dedupKey) {
		return
	}
	var avail BypassAvailability
	if s.driver != nil {
		cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
		parsedExtra := parseClaudeLaunchArgs(cfg.LaunchArgs, cwd)
		if len(parsedExtra.settingsMap) > 0 {
			avail = ResolveBypassAvailability(cfgDir, cwd, parsedExtra.settingsMap)
		} else {
			avail = ResolveBypassAvailability(cfgDir, cwd)
		}
	}
	notice := claudeAutoModeFallbackNotice(avail.AutoSource)
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "warning",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Text:      notice,
	})
}

func (s *Session) captureInitMetadata(raw json.RawMessage, forceSessionID bool) {
	if len(raw) == 0 {
		return
	}
	var parsed struct {
		SessionID    string          `json:"session_id"`
		Capabilities map[string]bool `json:"capabilities"`
		Models       []struct {
			Value       string `json:"value"`
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			Name        string `json:"name"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	s.mu.Lock()
	if sid := strings.TrimSpace(parsed.SessionID); sid != "" {
		if s.nativeThreadID == "" || forceSessionID {
			s.nativeThreadID = sid
		}
	}
	if len(parsed.Capabilities) > 0 {
		if s.mcp.mcpCapabilities == nil {
			s.mcp.mcpCapabilities = make(map[string]bool, len(parsed.Capabilities))
		}
		for k, v := range parsed.Capabilities {
			s.mcp.mcpCapabilities[k] = v
		}
	}
	s.mu.Unlock()
	if len(parsed.Models) > 0 {
		models := make([]agentsvc.ModelOption, 0, len(parsed.Models))
		for _, m := range parsed.Models {
			id := strings.TrimSpace(m.Value)
			if id == "" {
				id = strings.TrimSpace(m.ID)
			}
			if id == "" {
				continue
			}
			name := strings.TrimSpace(m.DisplayName)
			if name == "" {
				name = strings.TrimSpace(m.Name)
			}
			if name == "" {
				name = id
			}
			models = append(models, agentsvc.ModelOption{
				ID:          id,
				Model:       id,
				DisplayName: name,
			})
		}
		if len(models) > 0 {
			s.driver.mu.Lock()
			s.driver.discoveredModel[s.providerInstanceID] = models
			s.driver.mu.Unlock()
		}
	}
}

func (s *Session) sendMCPServersControl(ctx context.Context, proc *liveClaudeProcess, endpointURL, bearerToken string) error {
	serverCfg := map[string]any{
		"type":    "http",
		"url":     strings.TrimSpace(endpointURL),
		"timeout": s.driver.mcpTimeoutMs,
	}
	if auth := formatBearerHeader(bearerToken); auth != "" {
		serverCfg["headers"] = map[string]string{
			"Authorization": auth,
		}
	}
	servers := map[string]any{
		"kong": serverCfg,
	}

	mcpCtx, cancel := context.WithTimeout(ctx, s.driver.mcpRegTimeout)
	defer cancel()

	// Send `mcp_set_servers` (real Claude Code CLI wire subtype); fall back to `set_mcp_servers` if rejected as unsupported.
	rawResp, err := proc.sendControlRequest(mcpCtx, map[string]any{
		"subtype": ControlSubtypeMCPSetServers,
		"servers": servers,
	})
	if err != nil && isUnsupportedControlSubtypeErr(err) {
		rawResp, err = proc.sendControlRequest(mcpCtx, map[string]any{
			"subtype": ControlSubtypeSetMCPServers,
			"servers": servers,
		})
	}
	if err != nil {
		return fmt.Errorf("claude set_mcp_servers failed: %w", err)
	}
	// Inspect partial per-server errors inside a successful mcp_set_servers reply (never logging credentials).
	if len(rawResp) > 0 {
		var reply struct {
			Errors map[string]any `json:"errors"`
		}
		if json.Unmarshal(rawResp, &reply) == nil && len(reply.Errors) > 0 {
			failedNames := make([]string, 0, len(reply.Errors))
			for k := range reply.Errors {
				failedNames = append(failedNames, k)
			}
			slices.Sort(failedNames)
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  s.NativeThreadID(),
				Text:      "Claude MCP server registration reported errors for: " + strings.Join(failedNames, ", "),
			})
		}
	}
	return nil
}

func (s *Session) ensureWarmProcess(ctx context.Context) (*liveClaudeProcess, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("claude session closed")
	}
	if s.proc != nil && s.proc.Alive() {
		proc := s.proc
		s.mu.Unlock()
		return proc, nil
	}
	resumeID := s.nativeThreadID
	resumeAt := s.resumeAtTurnID
	s.mu.Unlock()

	// Transparent `--resume <nativeSessionId>` (plus `--resume-session-at` when set) after 30m idle exit.
	if err := s.startProcess(ctx, resumeID, resumeAt, false); err != nil {
		return nil, err
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	return proc, nil
}

func (s *Session) stopIdleTimerLocked() {
	if s.procState.idleTimer != nil {
		s.procState.idleTimer.Stop()
		s.procState.idleTimer = nil
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	s.stopIdleTimerLocked()
	if s.closed || s.turn.activeTurnID != "" || s.proc == nil {
		s.mu.Unlock()
		return
	}
	if s.procState.recycleForExtensionChange && s.runningBackgroundTaskCountLocked() == 0 {
		proc := s.proc
		s.proc = nil
		s.procState.idleExited = true
		s.procState.idlePinStartedAt = time.Time{}
		s.procState.recycleForExtensionChange = false
		s.mu.Unlock()
		go func() { _ = proc.Close() }()
		return
	}
	timeout := s.driver.idleTimeout
	s.procState.idleTimer = time.AfterFunc(timeout, s.onIdleTimeout)
	s.mu.Unlock()
}

func (s *Session) recycleForExtensionChangeNow() {
	s.mu.Lock()
	if s.closed || s.proc == nil {
		s.mu.Unlock()
		return
	}
	s.procState.recycleForExtensionChange = true
	if s.turn.activeTurnID != "" || s.runningBackgroundTaskCountLocked() > 0 {
		s.mu.Unlock()
		return
	}
	s.stopIdleTimerLocked()
	proc := s.proc
	s.proc = nil
	s.procState.idleExited = true
	s.procState.idlePinStartedAt = time.Time{}
	s.procState.recycleForExtensionChange = false
	s.mu.Unlock()
	_ = proc.Close()
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if s.closed || s.turn.activeTurnID != "" || s.proc == nil {
		s.procState.idleTimer = nil
		s.mu.Unlock()
		return
	}
	hasNativeBg := s.runningBackgroundTaskCountLocked() > 0
	guard := s.delegatedTaskWillWake
	pinStart := s.procState.idlePinStartedAt
	s.mu.Unlock()

	// Guard idle exit when native Claude background tasks/subagents are running (#41174).
	if hasNativeBg {
		s.armIdleTimer()
		return
	}

	// Match t3code ProviderSessionManager's delegatedTaskWillWake guard with 4h max pin cap:
	// while a delegated child task will wake this parent session, keep the process warm and re-arm.
	if guard != nil && guard() {
		now := time.Now()
		s.mu.Lock()
		if s.procState.idlePinStartedAt.IsZero() {
			s.procState.idlePinStartedAt = now
			pinStart = now
		}
		s.mu.Unlock()
		if now.Sub(pinStart) < DefaultMaxIdlePinDuration {
			s.armIdleTimer()
			return
		}
	}

	s.mu.Lock()
	if s.closed || s.turn.activeTurnID != "" || s.proc == nil {
		s.mu.Unlock()
		return
	}
	proc := s.proc
	s.proc = nil
	s.procState.idleExited = true
	s.procState.idleTimer = nil
	s.procState.idlePinStartedAt = time.Time{}
	s.mu.Unlock()

	_ = proc.Close()
}

func (s *Session) spawnProcessPipes(ctx context.Context, spec LaunchSpec) (ProcessPipes, error) {
	pipes, err := s.driver.factory(ctx, spec)
	if err == nil {
		pipes.Wait = agentsvc.TrackResourceProcess(s.resourceEvent, agentsvc.EngineClaude, s.sessionID, pipes.PID, pipes.Wait)
	}
	return pipes, err
}

func (s *Session) handleProcessExit(proc *liveClaudeProcess, exitErr error) {
	if proc != nil && proc.pipes.PID > 0 {
		go sharedDescendantTracker.CleanupOnExit(proc.pipes.PID)
	}

	s.mu.Lock()
	if s.proc == proc {
		s.proc = nil
	}
	activeTurn := s.turn.activeTurnID
	activeDone := s.turn.activeTurnDone
	nativeID := s.nativeThreadID
	idleExited := s.procState.idleExited
	closed := s.closed
	retryErr := s.turn.retryBudgetErr
	unreadSteers := append([]pendingClaudeSteer(nil), s.turn.pendingSteers...)
	hadBgTasks := s.runningBackgroundTaskCountLocked() > 0
	s.turn.activeTurnID = ""
	s.turn.activeTurnDone = nil
	s.turn.activePromptUUID = ""
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = true
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.turn.retryBudgetErr = ""
	s.tasks.inFlightTools = nil
	s.tasks.pendingSubagentLaunches = nil
	s.tasks.inFlightSubagents = nil
	s.tasks.toolUseToTaskID = nil
	s.tasks.foregroundTasks = nil
	s.tasks.activeBgTasks = nil
	s.tasks.monitorTasks = nil
	s.tasks.scheduledWakeups = nil
	s.turn.pendingSteers = nil
	s.turn.announcedLimits = nil
	s.turn.rejectedRateLimits = nil
	s.stream.streamBlocks = nil
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	s.stream.streamedThinking = false
	s.stream.streamedText = false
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
	for reqID, cancelFn := range s.turn.pendingCancelMap {
		cancelFn()
		delete(s.turn.pendingCancelMap, reqID)
	}
	s.mu.Unlock()

	drainDetachedTaskTails(tails)
	s.finalizeRunningSubagentsOnExit(nativeID, closed || idleExited)

	if hadBgTasks && activeTurn == "" {
		s.emitEvent(agentsvc.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
		// Match T3 Code #30214: when Claude exits unexpectedly while background work was active,
		// emit a warning so the user/orchestrator knows the background work terminated with the process.
		if !closed && !idleExited {
			s.emitEvent(agentsvc.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				Text:      "Claude Code exited unexpectedly while background tasks were running; those background tasks were terminated.",
			})
		}
	}

	if activeTurn != "" {
		s.flushOpenStreamItemWithStatus(nativeID, activeTurn, "interrupted")
		status := "failed"
		errMsg := ""
		if retryErr != "" {
			errMsg = retryErr
		} else if exitErr != nil {
			errMsg = exitErr.Error()
		}
		if closed || idleExited {
			status = "interrupted"
			errMsg = ""
		}
		s.emitEvent(agentsvc.SessionEvent{
			Type:      "turn_completed",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			TurnID:    activeTurn,
			Status:    status,
			Error:     errMsg,
		})
		if activeDone != nil {
			close(activeDone)
		}
	}
	if len(unreadSteers) > 0 {
		if closed || idleExited {
			var texts []string
			for _, st := range unreadSteers {
				if p := strings.TrimSpace(st.req.Prompt); p != "" {
					texts = append(texts, p)
				}
			}
			if len(texts) > 0 {
				s.emitEvent(agentsvc.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    activeTurn,
					Text:      "Claude stopped before reading your steered message: " + strings.Join(texts, " / "),
				})
			}
		} else if s.driver.onUnreadSteer != nil {
			for _, st := range unreadSteers {
				s.driver.onUnreadSteer(s.sessionID, st.req)
			}
		}
	}
}
