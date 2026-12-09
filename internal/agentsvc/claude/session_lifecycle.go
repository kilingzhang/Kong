//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentproto"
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
	onEvent               func(agentproto.SessionEvent)
	onStep                func(agentsvc.StepEvent)
	onApproval            func(ctx context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)
	mu                    sync.Mutex
	procSpawnMu           sync.Mutex
	proc                  *claudeSDK.Session
	closed                bool
	procState             claudeProcLifecycle
	nativeThreadID        string
	resumeAtTurnID        string
	forkFallbackPrefix    string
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

type activeTaskTail struct {
	mu       sync.Mutex
	stopping bool
	stop     func()
	cancel   context.CancelFunc
	done     chan struct{}
}

// QueuePendingSelection records a mid-turn model/effort/tier selection change to apply
// before subsequent autonomous wakes (#45824).
func (s *Session) QueuePendingSelection(prof agentproto.ExecutionProfile) {
	if s == nil {
		return
	}
	cp := prof.Clone()
	s.mu.Lock()
	if !s.closed {
		s.procState.pendingSelection = &cp
	}
	s.mu.Unlock()
}

type claudeStreamBlockState struct {
	blockType string // "thinking" | "text" | "tool_use"
	streamed  bool
	deferred  bool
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
	Iterations               []protocol.UsageIteration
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
	Changes     []agentproto.FileChangeMeta
	StartedAtMs int64
	RawInput    json.RawMessage
}

func (s *Session) Driver() string { return agentproto.DriverClaude }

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

func (s *Session) currentTurnID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn.activeTurnID
}

type claudeStartConfig struct {
	model           string
	effort          string
	fastMode        bool
	fastModeSet     bool
	ultracode       bool
	contextWindow   string
	alwaysThinking  *bool
	allowedTools    []string
	disallowedTools []string
	mcpURL          string
	mcpTok          string
}

type claudeLaunchRuntime struct {
	env               []string
	cliMarker         string
	pluginDirs        []string
	cfgDir            string
	cfg               agentproto.ClaudeConfig
	promptSuggestions bool
	bypassAvail       settings.BypassAvailability
	openedPerm        string
	exePath           string
	binRealPath       string
	routedModel       string
	pinnedAlias       string
	autoCompactWin    int64
}

func (s *Session) prepareStartConfigLocked() claudeStartConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	tier := strings.ToLower(strings.TrimSpace(s.serviceTier))
	var alwaysThinking *bool
	if s.alwaysThinking != nil {
		v := *s.alwaysThinking
		alwaysThinking = &v
	}
	if s.usage.attachmentBudget == nil {
		s.usage.attachmentBudget = protocol.NewAttachmentBudget()
	}
	s.mcp.receivedInit = false
	s.mcp.openedPermissionMode = ""
	s.mcp.activePermissionMode = ""
	return claudeStartConfig{
		model:           s.model,
		effort:          s.effort,
		fastMode:        tier == "fast",
		fastModeSet:     tier == "standard" || tier == "default",
		ultracode:       s.ultracode || tier == "ultracode",
		contextWindow:   s.contextWindow,
		alwaysThinking:  alwaysThinking,
		allowedTools:    append([]string(nil), s.mcp.allowedTools...),
		disallowedTools: append([]string(nil), s.mcp.disallowedTools...),
		mcpURL:          s.mcp.mcpEndpointURL,
		mcpTok:          s.mcp.mcpBearerToken,
	}
}

func (s *Session) resolveLaunchRuntime(ctx context.Context, resumeID string, startCfg *claudeStartConfig) claudeLaunchRuntime {
	cliMarker := "KONG_CLAUDE_CLI=" + protocol.GenerateUUIDv4()
	_, markerVal, _ := strings.Cut(cliMarker, "=")
	defaultOverrides := map[string]string{
		"KONG_CLAUDE_CLI": markerVal,
	}
	if strings.TrimSpace(resumeID) != "" {
		defaultOverrides["MCP_CONNECTION_NONBLOCKING"] = "0"
	}
	env := s.driver.envForSession(s.providerInstanceID, s.cwd, defaultOverrides)
	if !envHasKey(env, "KONG_CLAUDE_CLI") {
		env = append(env, cliMarker)
	}
	if s.sessionID != "" {
		env = append(env, "KONG_SESSION_ID="+s.sessionID)
		if !envHasKey(env, "CLAUDE_CODE_TASK_LIST_ID") {
			env = append(env, "CLAUDE_CODE_TASK_LIST_ID="+s.sessionID)
		}
	}
	if s.cwd != "" {
		env = append(env, "KONG_PROJECT_ROOT="+s.cwd)
	}
	var pluginDirs []string
	if s.driver.pluginDirs != nil {
		pluginDirs = s.driver.pluginDirs(s.cwd)
	}
	cfgDir := settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), env)
	if strings.TrimSpace(resumeID) != "" && s.sessionID != "" {
		settings.AdoptSessionTaskList(cfgDir, resumeID, s.sessionID)
	}
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := settings.ParseLaunchArgs(cfg.LaunchArgs, s.cwd)
	bypassAvail := settings.ResolveBypassAvailability(cfgDir, s.cwd, parsedExtra.SettingsMap)
	openedPerm, _ := settings.RuntimeModeToPermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	exePath := s.driver.executablePath()
	binRealPath := settings.ResolveBinaryRealPath(exePath)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.cwd, parsedExtra.SettingsMap, startCfg.model)
	pinnedAlias := settings.PinnedCustomModelAlias(routedModel, cfg.CustomModels)

	if startCfg.mcpURL != "" && openedPerm != "bypassPermissions" {
		startCfg.allowedTools = append(startCfg.allowedTools, "mcp__kong__*")
	}
	autoCompactWin := cfg.AutoCompactWindow
	if autoCompactWin <= 0 {
		if settingsWin := settings.ResolveSettingsAutoCompactWindow(cfgDir, s.cwd, routedModel, env, parsedExtra.SettingsMap); settingsWin > 0 {
			autoCompactWin = settingsWin
		}
	}
	if startCfg.fastModeSet && routedModel != "" {
		if cat, ok := agentproto.ResolveClaudeCatalogModel(agentproto.BuiltInClaudeModels(), routedModel); ok && !cat.SupportsFast() {
			startCfg.fastModeSet = false
		}
	}
	return claudeLaunchRuntime{
		env:               env,
		cliMarker:         cliMarker,
		pluginDirs:        pluginDirs,
		cfgDir:            cfgDir,
		cfg:               cfg,
		promptSuggestions: s.driver.resolvePromptSugg != nil && s.driver.resolvePromptSugg(),
		bypassAvail:       bypassAvail,
		openedPerm:        openedPerm,
		exePath:           exePath,
		binRealPath:       binRealPath,
		routedModel:       routedModel,
		pinnedAlias:       pinnedAlias,
		autoCompactWin:    autoCompactWin,
	}
}

func (s *Session) bootProcessAttempt(
	ctx context.Context,
	startCfg claudeStartConfig,
	rt claudeLaunchRuntime,
	freshSID, resumeID, resumeAt string,
	forkSession bool,
) (*claudeSDK.Session, string, error) {
	spec := buildClaudeLaunchSpec(settings.LaunchParams{
		ExecutablePath:        rt.exePath,
		ConfigDir:             rt.cfgDir,
		Cwd:                   s.cwd,
		Env:                   rt.env,
		Model:                 rt.routedModel,
		Effort:                startCfg.effort,
		FastMode:              startCfg.fastMode,
		FastModeSet:           startCfg.fastModeSet,
		Ultracode:             startCfg.ultracode,
		ContextWindow:         startCfg.contextWindow,
		AlwaysThinking:        startCfg.alwaysThinking,
		AutoCompactWindow:     rt.autoCompactWin,
		PromptSuggestions:     rt.promptSuggestions,
		LaunchArgs:            rt.cfg.LaunchArgs,
		CustomModels:          rt.cfg.CustomModels,
		AllowedTools:          startCfg.allowedTools,
		DisallowedTools:       startCfg.disallowedTools,
		PluginDirs:            rt.pluginDirs,
		RuntimeMode:           s.runtimeMode,
		BypassAvailability:    rt.bypassAvail,
		SessionID:             freshSID,
		ResumeNativeSessionID: resumeID,
		ResumeSessionAt:       resumeAt,
		ForkSession:           forkSession,
		DeveloperInstructions: s.developerInstr,
	})
	proc, err := claudeSDK.StartSessionWithSpec(ctx, claudeSDK.SpecSessionOptions{
		Spec:                 spec,
		SessionID:            freshSID,
		RequestPrefix:        "kong-ctl-",
		PromptSuggestions:    rt.promptSuggestions,
		SupportedDialogKinds: []string{"resume_return"},
		ControlTimeout:       protocol.DefaultControlTimeout,
		StartTimeout:         s.driver.bootTimeout,
		ProcessFactory:       s.spawnProcessPipes,
		Handlers: claudeSDK.Handlers{
			OnEvent: s.handleSDKEvent,
			OnCanUseTool: func(reqCtx context.Context, req protocol.CanUseToolRequest) map[string]any {
				return s.evaluateCanUseTool(reqCtx, s.currentTurnID(), req)
			},
			OnElicitation: func(reqCtx context.Context, reqID string, req protocol.MCPElicitationRequest) map[string]any {
				return s.evaluateMCPElicitation(reqCtx, s.currentTurnID(), reqID, req)
			},
			OnUserDialog: func(reqCtx context.Context, reqID string, req protocol.UserDialogRequest) (map[string]any, error) {
				return s.evaluateUserDialog(reqCtx, s.currentTurnID(), reqID, req)
			},
			OnControlCancel: func(reqID string) {
				if s.driver != nil && s.driver.onControlCancelRequest != nil {
					s.driver.onControlCancelRequest(s.sessionID, reqID)
				}
			},
			OnSessionExit: s.handleProcessExit,
		},
	})
	if err != nil {
		return nil, "", err
	}
	if startCfg.mcpURL != "" {
		if err := s.sendMCPServersControl(ctx, proc, startCfg.mcpURL, startCfg.mcpTok); err != nil {
			_ = proc.Close()
			return nil, "", err
		}
	}
	return proc, spec.RequestedPermissionMode, nil
}

func (s *Session) startProcess(ctx context.Context, resumeID, resumeAt string, forkSession bool) error {
	s.hydrateClaudeCronState()
	startCfg := s.prepareStartConfigLocked()
	rt := s.resolveLaunchRuntime(ctx, resumeID, &startCfg)

	freshSID := ""
	if strings.TrimSpace(resumeID) == "" && !forkSession {
		freshSID = protocol.GenerateUUIDv4()
	}
	proc, reqPerm, err := s.bootProcessAttempt(ctx, startCfg, rt, freshSID, resumeID, resumeAt, forkSession)
	if err != nil && resumeID == "" && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		if freshSID != "" {
			freshSID = protocol.GenerateUUIDv4()
		}
		proc, reqPerm, err = s.bootProcessAttempt(ctx, startCfg, rt, freshSID, resumeID, resumeAt, forkSession)
	}
	fallbackSID := ""
	if err != nil && strings.TrimSpace(resumeID) != "" && protocol.DetectConversationMissing(err.Error()) {
		// Claude cannot find the transcript behind resumeID: a forked session ID it never
		// persisted, or a transcript removed by cleanup. Continue as a fresh conversation that
		// carries the local history as an inline summary instead of failing the turn.
		fallbackSID = protocol.GenerateUUIDv4()
		proc, reqPerm, err = s.bootProcessAttempt(ctx, startCfg, rt, fallbackSID, "", "", false)
		if err != nil {
			fallbackSID = ""
		}
	}
	if err != nil {
		return err
	}
	s.captureInitMetadata(proc, forkSession || fallbackSID != "")
	if fallbackSID != "" {
		s.adoptFallbackConversation()
	}
	resumedExisting := strings.TrimSpace(resumeID) != "" && !forkSession && fallbackSID == ""
	openedExisting := resumedExisting || forkSession || fallbackSID != ""
	s.recordStartedProcess(claudeProcessStartInfo{
		proc:          proc,
		freshSID:      freshSID,
		env:           rt.env,
		cliMarker:     rt.cliMarker,
		resumed:       resumedExisting,
		preOpened:     openedExisting,
		openedPerm:    rt.openedPerm,
		reqPerm:       reqPerm,
		resumeAt:      resumeAt,
		binRealPath:   rt.binRealPath,
		routedModel:   rt.routedModel,
		pinnedAlias:   rt.pinnedAlias,
		contextWindow: startCfg.contextWindow,
		pluginDirs:    rt.pluginDirs,
	})
	go s.checkExternalMCPAuthAsync(proc)
	return nil
}

// adoptFallbackConversation records that the session's native conversation could not be restored
// and it continues as the fresh process just booted. Nothing was inherited natively, so a pending
// deferred fork and its rewind anchor are dropped, and the local history is carried into the next
// user message as an inline summary.
func (s *Session) adoptFallbackConversation() {
	prefix := s.driver.buildClaudeFallbackPrefix(s.sessionID)
	s.mu.Lock()
	s.resumeAtTurnID = ""
	s.forkFallbackPrefix = prefix
	nativeThreadID := s.nativeThreadID
	s.mu.Unlock()
	s.driver.completeClaudeFallback(s.sessionID, nativeThreadID)
	text := "Claude Code could not find this conversation's transcript, so this session continues in a new conversation."
	if prefix != "" {
		text = "Claude Code could not find this conversation's transcript, so this session continues in a new conversation that carries a summary of the earlier history."
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "warning",
		SessionID: s.sessionID,
		ThreadID:  nativeThreadID,
		Text:      text,
	})
}

// takeForkFallbackPrefix returns and clears the inline history summary that the next user message
// must carry because the native conversation could not be restored.
func (s *Session) takeForkFallbackPrefix() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := s.forkFallbackPrefix
	s.forkFallbackPrefix = ""
	return prefix
}

type claudeProcessStartInfo struct {
	proc          *claudeSDK.Session
	freshSID      string
	env           []string
	cliMarker     string
	resumed       bool
	preOpened     bool
	openedPerm    string
	reqPerm       string
	resumeAt      string
	binRealPath   string
	routedModel   string
	pinnedAlias   string
	contextWindow string
	pluginDirs    []string
}

func envHasKey(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

func (s *Session) recordStartedProcess(info claudeProcessStartInfo) {
	spawnedAt := time.Now()
	var prevLedger protocol.ModelLedger
	if info.resumed && s.driver != nil {
		prevLedger = s.driver.cloneModelLedger(s.NativeThreadID())
	}
	if info.proc != nil && info.proc.PID() > 0 && info.cliMarker != "" {
		sharedDescendantTracker.RegisterMarker(info.proc.PID(), info.cliMarker, spawnedAt.Unix())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nativeThreadID == "" && info.freshSID != "" {
		s.nativeThreadID = info.freshSID
	}
	s.proc = info.proc
	s.procState.procEnv = info.env
	s.procState.cliMarker = info.cliMarker
	s.procState.cliSpawnedAt = spawnedAt
	s.procState.resumedProcess = info.resumed
	s.procState.startedClaudeVersion = ""
	s.mcp.openedNativeThread = info.preOpened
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
	if info.resumeAt != "" && s.resumeAtTurnID == info.resumeAt {
		s.resumeAtTurnID = ""
	}
	s.procState.startedBinaryRealPath = info.binRealPath
	s.procState.startedWithModel = info.routedModel
	s.procState.startedPinnedAlias = info.pinnedAlias
	s.procState.startedContextWindow = info.contextWindow
	s.procState.startedPluginDirs = slices.Clone(info.pluginDirs)
	s.procState.recycleForExtensionChange = false
	if prevLedger != nil {
		s.usage.modelLedger = prevLedger
	} else {
		s.usage.modelLedger = make(protocol.ModelLedger)
	}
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
	cfgDir := settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), s.procState.procEnv)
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
	var avail settings.BypassAvailability
	if s.driver != nil {
		cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
		parsedExtra := settings.ParseLaunchArgs(cfg.LaunchArgs, cwd)
		if len(parsedExtra.SettingsMap) > 0 {
			avail = settings.ResolveBypassAvailability(cfgDir, cwd, parsedExtra.SettingsMap)
		} else {
			avail = settings.ResolveBypassAvailability(cfgDir, cwd)
		}
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "warning",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Text:      claudeAutoModeFallbackNotice(avail.AutoSource),
	})
}

func (s *Session) captureInitMetadata(proc *claudeSDK.Session, forceSessionID bool) {
	if proc == nil {
		return
	}
	init := proc.InitInfo()
	if init == nil {
		return
	}
	s.mu.Lock()
	if sid := strings.TrimSpace(init.SessionID); sid != "" {
		if s.nativeThreadID == "" || forceSessionID {
			s.nativeThreadID = sid
		}
	}
	if len(init.Capabilities) > 0 {
		if s.mcp.mcpCapabilities == nil {
			s.mcp.mcpCapabilities = make(map[string]bool, len(init.Capabilities))
		}
		for k, v := range init.Capabilities {
			s.mcp.mcpCapabilities[k] = v
		}
	}
	s.mu.Unlock()
	if len(init.Models) > 0 {
		models := make([]agentproto.ModelOption, 0, len(init.Models))
		for _, m := range init.Models {
			id := firstNonEmptyString(strings.TrimSpace(m.Value), strings.TrimSpace(m.ID))
			if id == "" {
				continue
			}
			name := firstNonEmptyString(strings.TrimSpace(m.DisplayName), strings.TrimSpace(m.Name), id)
			models = append(models, agentproto.ModelOption{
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

func (s *Session) sendMCPServersControl(ctx context.Context, proc *claudeSDK.Session, endpointURL, bearerToken string) error {
	serverCfg := map[string]any{
		"type":    "http",
		"url":     strings.TrimSpace(endpointURL),
		"timeout": s.driver.mcpTimeoutMs,
	}
	if auth := protocol.FormatBearerHeader(bearerToken); auth != "" {
		serverCfg["headers"] = map[string]string{"Authorization": auth}
	}
	mcpCtx, cancel := context.WithTimeout(ctx, s.driver.mcpRegTimeout)
	defer cancel()

	failedNames, err := proc.SetMCPServersWithErrors(mcpCtx, map[string]any{"kong": serverCfg})
	if err != nil {
		return fmt.Errorf("claude set_mcp_servers failed: %w", err)
	}
	if len(failedNames) > 0 {
		s.emitEvent(agentproto.SessionEvent{
			Type:      "warning",
			SessionID: s.sessionID,
			ThreadID:  s.NativeThreadID(),
			Text:      "Claude MCP server registration reported errors for: " + strings.Join(failedNames, ", "),
		})
	}
	return nil
}

func (s *Session) ensureWarmProcess(ctx context.Context) (*claudeSDK.Session, error) {
	s.procSpawnMu.Lock()
	defer s.procSpawnMu.Unlock()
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
	if s.closed || s.turn.activeTurnID != "" || s.turn.starting || s.proc == nil {
		s.mu.Unlock()
		return
	}
	if s.runningBackgroundTaskCountLocked() > 0 {
		s.rearmBgWatchdogLocked(time.Now())
	}
	timeout := s.driver.idleTimeout
	s.procState.idleTimer = time.AfterFunc(timeout, s.onIdleTimeout)
	s.mu.Unlock()
}

func (s *Session) armIdleTimerAfter(delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleTimerLocked()
	if s.closed || s.turn.activeTurnID != "" || s.turn.starting || s.proc == nil {
		return
	}
	if delay <= 0 {
		delay = s.driver.idleTimeout
	}
	s.procState.idleTimer = time.AfterFunc(delay, s.onIdleTimeout)
}

func (s *Session) recycleForExtensionChangeNow() {
	s.restartProcessNow(false)
}

// hasActiveWorkLocked reports whether a turn, background task, scheduled wakeup,
// or live session cron is in flight.
func (s *Session) hasActiveWorkLocked() bool {
	return s.turn.activeTurnID != "" || s.turn.starting || s.procState.servicePinned || s.runningBackgroundTaskCountLocked() > 0 ||
		s.hasPendingWakeupLocked(time.Now()) || s.hasActiveClaudeCronLocked()
}

// restartProcessNow closes this session's warm process so the next turn respawns it with
// fresh settings. Without force a busy process is left alone. A live user listener always
// defers the restart, even with force, so settings changes cannot kill a dev server.
func (s *Session) restartProcessNow(force bool) (restarted, deferred bool) {
	s.mu.Lock()
	if s.closed || s.proc == nil {
		s.mu.Unlock()
		return false, false
	}
	proc := s.proc
	if !force && s.hasActiveWorkLocked() {
		s.mu.Unlock()
		return false, true
	}
	s.mu.Unlock()

	if proc.PID() > 0 {
		switch s.unmanagedServiceState(proc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			return false, true
		}
	}

	s.mu.Lock()
	if s.closed || s.proc != proc {
		s.mu.Unlock()
		return false, false
	}
	s.procState.recycleForExtensionChange = true
	s.stopIdleTimerLocked()
	s.proc = nil
	s.procState.idleExited = true
	s.procState.idlePinStartedAt = time.Time{}
	s.procState.recycleForExtensionChange = false
	s.mu.Unlock()
	_ = proc.Close()
	return true, false
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if s.closed || s.turn.activeTurnID != "" || s.turn.starting || s.proc == nil {
		s.procState.idleTimer = nil
		s.mu.Unlock()
		return
	}
	hasProcessBoundBg := s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.heldWakeNotifications) > 0 ||
		s.hasPendingWakeupLocked(time.Now()) || s.hasActiveClaudeCronLocked()
	guard := s.delegatedTaskWillWake
	pinStart := s.procState.idlePinStartedAt
	proc := s.proc
	s.mu.Unlock()

	if hasProcessBoundBg {
		// Process-bound native Claude background tasks / held wakes stay alive while the CLI lives (#49438, #43854).
		s.armIdleTimer()
		return
	}
	if guard != nil && guard() {
		now := time.Now()
		s.mu.Lock()
		if s.procState.idlePinStartedAt.IsZero() {
			s.procState.idlePinStartedAt = now
			pinStart = now
		}
		s.mu.Unlock()
		if now.Sub(pinStart) < protocol.DefaultMaxIdlePinDuration {
			s.armIdleTimer()
			return
		}
	}

	if proc != nil && proc.PID() > 0 {
		switch s.unmanagedServiceState(proc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			s.armIdleTimerAfter(30 * time.Second)
			return
		default:
			s.setServicePinned(false)
		}
	}

	s.mu.Lock()
	if s.closed || s.turn.activeTurnID != "" || s.turn.starting || s.proc == nil {
		s.mu.Unlock()
		return
	}
	if s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.heldWakeNotifications) > 0 ||
		s.hasPendingWakeupLocked(time.Now()) || s.hasActiveClaudeCronLocked() {
		s.mu.Unlock()
		s.armIdleTimer()
		return
	}
	proc = s.proc
	nativeID := s.nativeThreadID
	hadBgTasks := s.runningBackgroundTaskCountLocked() > 0 || s.clearPendingWakeupLocked()
	tails := s.clearBackgroundTasksLocked()
	s.proc = nil
	s.procState.idleExited = true
	s.procState.idleTimer = nil
	s.procState.idlePinStartedAt = time.Time{}
	s.mu.Unlock()

	s.setServicePinned(false)
	drainDetachedTaskTails(tails)
	s.finalizeRunningSubagentsOnExit(nativeID, true)
	if hadBgTasks {
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
	}
	_ = proc.Close()
}

func (s *Session) unmanagedServiceState(rootPID int) agentsvc.ServiceProbeState {
	if rootPID <= 1 {
		return agentsvc.ServiceProbeNone
	}
	if s != nil && s.driver != nil && s.driver.serviceProbe != nil {
		return s.driver.serviceProbe(rootPID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Claude starts user-configured MCP servers as direct children; a listening
	// MCP server is still a user-visible service, so include direct children.
	return agentsvc.ProbeProviderService(ctx, rootPID)
}

// OwnsProviderService reports whether the live Claude process still owns a
// user listener, so provider switches and context clears cannot kill it.
func (s *Session) OwnsProviderService() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || proc.PID() <= 1 {
		return false
	}
	switch s.unmanagedServiceState(proc.PID()) {
	case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
		s.setServicePinned(true)
		return true
	default:
		s.setServicePinned(false)
		return false
	}
}

// closeProcessUnlessService terminates a provider process only when a completed
// probe proves that it owns no listener. Turn-level recovery timers must not
// destroy a dev server or MCP listener that the user still needs.
func (s *Session) closeProcessUnlessService(proc *claudeSDK.Session) bool {
	if proc == nil {
		return true
	}
	if proc.PID() > 0 {
		switch s.unmanagedServiceState(proc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			return false
		}
	}
	_ = proc.Close()
	return true
}

func (s *Session) setServicePinned(pinned bool) {
	s.mu.Lock()
	if pinned && s.closed {
		s.mu.Unlock()
		return
	}
	if s.procState.servicePinned == pinned {
		s.mu.Unlock()
		return
	}
	s.procState.servicePinned = pinned
	sID := s.sessionID
	s.mu.Unlock()
	if s.driver == nil || s.driver.svc == nil || strings.TrimSpace(sID) == "" {
		return
	}
	_, _, _ = s.driver.svc.UpdateSessionAny(sID, false, func(st *agentproto.Session) bool {
		if st.PinnedByService == pinned {
			return false
		}
		st.PinnedByService = pinned
		return true
	})
}

func (s *Session) spawnProcessPipes(ctx context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
	pipes, err := s.driver.factory(ctx, spec)
	if err == nil {
		pipes.Wait = agentsvc.TrackResourceProcess(s.resourceEvent, agentproto.EngineClaude, s.sessionID, pipes.PID, pipes.Wait)
	}
	return pipes, err
}

func (s *Session) handleProcessExit(proc *claudeSDK.Session, exitErr error) {
	s.setServicePinned(false)
	if proc != nil && proc.PID() > 0 {
		go sharedDescendantTracker.CleanupOnExit(proc.PID())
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
	preInitFailure := !closed && !idleExited && !s.mcp.receivedInit && !s.mcp.openedNativeThread
	if preInitFailure && s.nativeThreadID != "" {
		s.nativeThreadID = ""
	}
	retryErr := s.turn.retryBudgetErr
	unreadSteers := append([]pendingClaudeSteer(nil), s.turn.pendingSteers...)
	hadBgTasks := s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.heldWakeNotifications) > 0 || s.clearPendingWakeupLocked()
	s.turn.activeTurnID = ""
	s.turn.activeTurnDone = nil
	s.turn.activePromptUUID = ""
	s.turn.turnPromptUUIDs = nil
	s.stream.streamThinkingCount = 0
	s.stream.deferredThinkingText = ""
	s.stream.streamPromotedThinking = ""
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = true
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.turn.retryBudgetErr = ""
	leftoverTools := s.snapshotLeftoverInFlightToolsLocked()
	s.tasks.inFlightTools = nil
	s.tasks.pendingSubagentLaunches = nil
	s.tasks.pendingSubagentFrames = nil
	pollers := s.detachAllForkedSkillPollersLocked()
	s.tasks.heldForkedSkillNotifications = nil
	s.tasks.inFlightSubagents = nil
	s.tasks.toolUseToTaskID = nil
	s.tasks.foregroundTasks = nil
	s.tasks.ignoredTaskIds = nil
	s.tasks.activeBgTasks = nil
	s.tasks.heldWakeNotifications = nil
	s.tasks.bgTaskStartedAt = nil
	s.tasks.bgTaskLastActivityAt = nil
	s.tasks.bgTaskExtendedUntil = time.Time{}
	s.tasks.monitorCallIDs = nil
	s.tasks.monitorTasks = nil
	s.tasks.scheduledWakeups = nil
	s.stopBgWatchdogLocked()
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
	s.usage.turnStepCum = agentproto.TokenUsageSnapshot{}
	s.usage.compactionTokens = 0
	s.usage.hasCompactionTokens = false
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.usage.turnMeasuredSteps = 0
	s.mu.Unlock()

	stopForkedSkillPollers(pollers)
	drainDetachedTaskTails(tails)
	if preInitFailure && nativeID != "" && s.driver != nil {
		s.driver.clearUnconfirmedClaudeThread(s.sessionID, nativeID)
		nativeID = ""
	}
	s.finalizeRunningSubagentsOnExit(nativeID, closed || idleExited)

	if hadBgTasks && activeTurn == "" {
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
		if !closed && !idleExited {
			s.emitEvent(agentproto.SessionEvent{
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
		s.emitLeftoverInFlightToolResults(nativeID, activeTurn, status, leftoverTools)
		s.emitEvent(agentproto.SessionEvent{
			Type:          "turn_completed",
			SessionID:     s.sessionID,
			ThreadID:      nativeID,
			TurnID:        activeTurn,
			Status:        status,
			Error:         errMsg,
			PromptDropped: preInitFailure,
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
				s.emitEvent(agentproto.SessionEvent{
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
