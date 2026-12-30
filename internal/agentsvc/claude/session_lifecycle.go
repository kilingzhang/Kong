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
	driver             *Driver
	sessionID          string
	providerInstanceID string
	cwd                string
	runtimeMode        string
	extraEnv           map[string]string
	attachedWorkspace  bool
	// project is what a project on another computer sets up, and kongTools
	// are the names of Kong's tools for this session.
	project               *agentsvc.BorrowedProject
	kongTools             []string
	developerInstr        string
	systemPrompt          string // in place of Claude's own, "" for its own
	talker                bool   // a Bot talks here: without Claude's own tools
	neverTimesOut         bool   // silent background tasks are warned about, never stopped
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

// TurnAnchor returns where turnID stands in Claude's own saved conversation.
func (s *Session) TurnAnchor(turnID string) (agentproto.NativeAnchor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if turnID == "" || s.stream.anchorTurnID != turnID {
		return agentproto.NativeAnchor{}, false
	}
	return agentproto.NativeAnchor{ThreadID: s.nativeThreadID, Start: s.stream.anchorPrompt, End: s.stream.anchorEnd}, true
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
	env := s.driver.envForSession(s.providerInstanceID, s.cwd, defaultOverrides, s.extraEnv)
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
	pluginDirs := s.driver.runtimePluginDirs(s.cwd)
	cfgDir := settings.ResolveConfigDir(s.driver.configDirForInstance(s.providerInstanceID), env)
	if strings.TrimSpace(resumeID) != "" && s.sessionID != "" {
		settings.AdoptSessionTaskList(cfgDir, resumeID, s.sessionID)
	}
	cfg := s.driver.currentConfigForInstance(s.providerInstanceID)
	parsedExtra := settings.ParseLaunchArgs(cfg.LaunchArgs, s.cwd)
	bypassAvail := settings.ResolveBypassAvailability(cfgDir, s.settingsDir(), parsedExtra.SettingsMap)
	openedPerm, _ := settings.RuntimeModeToPermissionModeWithPolicy(s.runtimeMode, bypassAvail)

	exePath := s.driver.executablePath()
	binRealPath := settings.ResolveBinaryRealPath(exePath)
	routedModel := s.driver.routeModelIDForSession(ctx, s.providerInstanceID, s.settingsDir(), parsedExtra.SettingsMap, startCfg.model)
	pinnedAlias := settings.PinnedCustomModelAlias(routedModel, cfg.CustomModels)

	if startCfg.mcpURL != "" && openedPerm != "bypassPermissions" {
		startCfg.allowedTools = append(startCfg.allowedTools, s.kongToolsAllowed()...)
	}
	autoCompactWin := cfg.AutoCompactWindow
	if autoCompactWin <= 0 {
		if settingsWin := settings.ResolveSettingsAutoCompactWindow(cfgDir, s.settingsDir(), routedModel, env, parsedExtra.SettingsMap); settingsWin > 0 {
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
	disallowed := append([]string(nil), startCfg.disallowedTools...)
	settingSources := ""
	if s.attachedWorkspace {
		if s.project == nil {
			settingSources = "user"
		}
		for _, tool := range localOnlyTools {
			if !slices.Contains(disallowed, tool) {
				disallowed = append(disallowed, tool)
			}
		}
	}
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
		DisallowedTools:       disallowed,
		NoBuiltinTools:        s.talker,
		SettingSources:        settingSources,
		ProjectSettings:       s.borrowedSettings(),
		SettingsWithheld:      s.attachedWorkspace,
		PluginDirs:            rt.pluginDirs,
		RuntimeMode:           s.runtimeMode,
		BypassAvailability:    rt.bypassAvail,
		SessionID:             freshSID,
		ResumeNativeSessionID: resumeID,
		ResumeSessionAt:       resumeAt,
		ForkSession:           forkSession,
		DeveloperInstructions: s.developerInstr,
		SystemPrompt:          s.systemPrompt,
	})
	proc, err := claudeSDK.StartSessionWithSpec(ctx, claudeSDK.SpecSessionOptions{
		Spec:                 spec,
		SessionID:            freshSID,
		RequestPrefix:        "kong-ctl-",
		PromptSuggestions:    rt.promptSuggestions,
		SupportedDialogKinds: []string{"resume_return"},
		Hooks:                s.ruleHooks(),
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
			OnControlRequest: s.answerControlRequest,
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
		s.driver.descendantTracker().RegisterMarker(info.proc.PID(), info.cliMarker, spawnedAt.UnixMicro())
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
	s.idleReaper().ResetPinStart()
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
	s.procState.wantedPluginDirs = s.procState.startedPluginDirs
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
	cwd := s.settingsDir()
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
			id := agentsvc.FirstNonEmptyString(strings.TrimSpace(m.Value), strings.TrimSpace(m.ID))
			if id == "" {
				continue
			}
			name := agentsvc.FirstNonEmptyString(strings.TrimSpace(m.DisplayName), strings.TrimSpace(m.Name), id)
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

	own := map[string]any{"kong": serverCfg}
	failedNames, err := proc.SetMCPServersWithErrors(mcpCtx, own)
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
	s.addBorrowedServers(ctx, proc, own)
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
