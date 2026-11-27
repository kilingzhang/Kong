//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/redact"
	"kong/internal/resourcediag"
	"os"
	"slices"
	"strings"
	"time"
)

func (s *Service) ensureProcess(ctx context.Context) (*appserver.Process, string, error) {
	s.codex.proc.mu.Lock()
	if s.closed {
		s.codex.proc.mu.Unlock()
		return nil, "", errors.New("codex service closed")
	}
	if s.codex.proc.proc != nil {
		proc, bin := s.codex.proc.proc, s.codex.proc.codexPath
		s.codex.proc.mu.Unlock()
		return proc, bin, nil
	}
	s.codex.proc.mu.Unlock()

	var (
		proc    *appserver.Process
		binPath string
		profile CodexProtocolProfile
		stderr  *stderrTail
		err     error
	)
	if s.codex.proc.processFactory != nil {
		proc, binPath, err = s.codex.proc.processFactory(ctx)
		profile = BuildProtocolProfile(ParseCodexServerVersion("", s.codex.proc.configuredServerVersion))
	} else {
		proc, binPath, profile, stderr, err = s.spawnRealProcess(ctx)
	}
	if err != nil {
		return nil, binPath, err
	}

	s.codex.proc.mu.Lock()
	if s.closed {
		s.codex.proc.mu.Unlock()
		_ = proc.Close()
		return nil, binPath, errors.New("codex service closed")
	}
	if s.codex.proc.proc != nil {
		// Another goroutine raced and initialized the shared process first.
		existing, existingBin := s.codex.proc.proc, s.codex.proc.codexPath
		s.codex.proc.mu.Unlock()
		_ = proc.Close()
		return existing, existingBin, nil
	}

	unsubs := s.registerListeners(proc.Client, profile)
	s.codex.proc.proc = proc
	s.codex.proc.needsRecycle = false
	s.codex.proc.forceRecycle = false
	s.codex.proc.childStderr = stderr
	s.codex.proc.serverProfile = profile
	if binPath != "" {
		s.codex.proc.codexPath = binPath
	}
	s.codex.proc.unsubs = unsubs
	s.codex.proc.loadedThreads = make(map[string]bool)
	s.codex.proc.sharedMCPBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	s.codex.proc.sessionMCPTokenBySess = make(map[string]sharedMCPToken)
	s.codex.proc.devInstrBySession = make(map[string]codexDevInstrAttachment)
	s.codex.proc.extraSkillRoots = nil
	s.codex.proc.extraSkillRootsSet = false
	finalPath := s.codex.proc.codexPath
	s.codex.proc.mu.Unlock()
	if s.codex.proc.processFactory == nil && s.resourceEvent != nil && proc.PID() > 0 {
		s.resourceEvent(resourcediag.Event{Kind: "root_start", Group: EngineCodex, PID: proc.PID()})
	}
	s.clearCachedCodexModels()
	s.resetThreadToolConfigs()
	s.syncCodexExtensionSkillRootsOnProc(ctx, proc, s.CodexExtensionSkillRoots(""))

	if s.codex.proc.processFactory == nil {
		go s.watchProcess(proc)
	}
	return proc, finalPath, nil
}

func (s *Service) spawnRealProcess(ctx context.Context) (*appserver.Process, string, CodexProtocolProfile, *stderrTail, error) {
	binPath, env, err := s.resolveRuntimeEnvironment(ctx)
	if err != nil {
		return nil, "", CodexProtocolProfile{}, nil, err
	}
	probed := s.probeBinaryVersionCached(ctx, binPath, env)
	// Keep the tail of the child's stderr: provider failures and engine panics
	// land there, and the process exits before anything else can capture them.
	stderr := newStderrTail(8192)
	proc, err := appserver.StartProcess(ctx, &appserver.ProcessOptions{
		BinaryPath:       binPath,
		Env:              env,
		InitializeParams: BuildInitializeParams(s.version, probed),
		Stderr:           stderr,
		ClientOptions: []appserver.ClientOption{
			// Typed-notification decode failures are otherwise swallowed: the SDK
			// reports them through this callback, and without it a dropped
			// item.completed looks exactly like the engine never sending one.
			appserver.WithHandlerErrorCallback(func(method string, handlerErr error) {
				s.diagEvent("agent", "sdk.handler_error", map[string]any{
					"method": method,
					"error":  redact.Line(handlerErr.Error()),
				})
			}),
		},
	})
	if err != nil {
		return nil, binPath, CodexProtocolProfile{}, stderr, fmt.Errorf("start codex app-server: %w", err)
	}
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	initResp, err := proc.Initialize(initCtx)
	if err != nil {
		_ = proc.Close()
		return nil, binPath, CodexProtocolProfile{}, stderr, fmt.Errorf("initialize codex app-server: %w", err)
	}
	ver := ParseCodexServerVersion(initResp.UserAgent, probed.Raw)
	profile := BuildProtocolProfile(ver)
	s.diagEvent("agent", "appserver.start", map[string]any{
		"binary":      redact.Line(binPath),
		"cli_version": strings.TrimSpace(probed.Raw),
		"user_agent":  redact.Line(initResp.UserAgent),
		"mode":        profile.Mode,
		"server_ver":  ver.Raw,
		"paginated":   profile.UsePaginatedHydration,
	})
	return proc, binPath, profile, stderr, nil
}

func (s *Service) watchProcess(proc *appserver.Process) {
	waitErr := proc.Wait()
	if s.resourceEvent != nil && proc.PID() > 0 {
		s.resourceEvent(resourcediag.Event{Kind: "root_exit", Group: EngineCodex, PID: proc.PID()})
	}

	s.codex.proc.mu.Lock()
	wasCurrent := s.codex.proc.proc == proc && !s.closed
	var unsubs []func()
	var stderrTail *stderrTail
	if wasCurrent {
		s.codex.proc.proc = nil
		s.codex.proc.needsRecycle = false
		s.codex.proc.forceRecycle = false
		stderrTail = s.codex.proc.childStderr
		s.codex.proc.childStderr = nil
		unsubs = s.codex.proc.unsubs
		s.codex.proc.unsubs = nil
		s.codex.proc.loadedThreads = make(map[string]bool)
		s.codex.proc.sharedMCPBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
		s.codex.proc.sessionMCPTokenBySess = make(map[string]sharedMCPToken)
		s.codex.proc.devInstrBySession = make(map[string]codexDevInstrAttachment)
		s.codex.proc.extraSkillRoots = nil
		s.codex.proc.extraSkillRootsSet = false
	}
	s.codex.proc.mu.Unlock()
	if wasCurrent {
		s.clearCachedCodexModels()
		s.resetThreadToolConfigs()
	}

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	if !wasCurrent {
		return
	}

	s.cancelAllPendingRequests("cancelled")
	s.invalidateSkillsCache()

	errMsg := "codex app-server exited"
	if waitErr != nil {
		errMsg = fmt.Sprintf("codex app-server exited: %v", waitErr)
	}
	exitFields := map[string]any{
		"was_current": wasCurrent,
		"clean":       waitErr == nil,
		"error":       redact.Line(errMsg),
	}
	if tail := strings.TrimSpace(stderrTail.Tail()); tail != "" {
		exitFields["stderr_tail"] = redact.Line(truncateUTF8Bytes(tail, 4096))
	}
	s.diagEvent("agent", "appserver.exit", exitFields)
	snap, failed := s.store.FailRunningSessions(errMsg)
	for _, sess := range failed {
		turnID := s.activeTurn(sess.ID)
		threadID := sess.ActiveNativeThreadID()
		if turnID != "" {
			s.batcher.FlushTurn(sess.ID, turnID)
		}
		s.settleAbortedCompactionItems(sess.ID, threadID, turnID, "failed")
		_ = s.clearActiveTurn(sess.ID)
		s.emitEvent(SessionEvent{
			Type:      "error",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Error:     errMsg,
		})
		s.emitEvent(SessionEvent{
			Type:      "turn_completed",
			SessionID: sess.ID,
			ThreadID:  threadID,
			TurnID:    turnID,
			Status:    string(protocol.TurnStatusFailed),
			Error:     errMsg,
		})
	}
	s.resetAllRuntimeMaps()
	if len(failed) > 0 {
		s.notifyIndexChanged(snap)
	}
	for _, sess := range failed {
		if r := sess.ResourceProtection; r != nil && r.Engine == EngineCodex && r.Phase == ResourceProtectionDiagnosing {
			_ = s.failResourceProtection(r, "diagnosis_connection_closed", nil)
		}
	}
}

type codexDevInstrAttachment struct {
	threadID string
	text     string
}

func hasActiveSchedulerReusingDevInstr(sess Session) bool {
	if sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
		return true
	}
	if sess.Schedulers.Goal != nil && strings.EqualFold(strings.TrimSpace(sess.Schedulers.Goal.Status), "active") {
		return true
	}
	if sess.Schedulers.Swarm != nil && strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) != "" {
		return true
	}
	return false
}

func (s *Service) composeCodexDeveloperInstructions(sess Session, proj Project, plan TurnPlan, effProfile ExecutionProfile) (string, bool) {
	var parts []string
	if sess.IsCreation() {
		if base := strings.TrimSpace(BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))); base != "" {
			parts = append(parts, base)
		}
	}
	hasScheduled := false
	var ctxBlocks []string
	for _, blk := range plan.AppendContext {
		if t := strings.TrimSpace(blk); t != "" && !slices.Contains(ctxBlocks, t) {
			ctxBlocks = append(ctxBlocks, t)
		}
	}
	if ap := strings.TrimSpace(effProfile.AppendPrompt); ap != "" && !slices.Contains(ctxBlocks, ap) {
		ctxBlocks = append(ctxBlocks, ap)
	}
	if len(ctxBlocks) > 0 {
		hasScheduled = true
		parts = append(parts, schedulerContextOpenTag+"\n"+strings.Join(ctxBlocks, "\n\n")+"\n"+schedulerContextCloseTag)
	}
	return strings.Join(parts, "\n\n"), hasScheduled
}

func (s *Service) recordCodexDevInstr(sessionID, threadID, text string) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" || tid == "" {
		return
	}
	s.codex.proc.mu.Lock()
	if s.codex.proc.devInstrBySession == nil {
		s.codex.proc.devInstrBySession = make(map[string]codexDevInstrAttachment)
	}
	if text == "" {
		delete(s.codex.proc.devInstrBySession, sid)
	} else {
		s.codex.proc.devInstrBySession[sid] = codexDevInstrAttachment{threadID: tid, text: text}
	}
	s.codex.proc.mu.Unlock()
}

func (s *Service) codexDevInstrFor(sessionID, threadID string) (string, bool) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" || tid == "" {
		return "", false
	}
	s.codex.proc.mu.Lock()
	att, ok := s.codex.proc.devInstrBySession[sid]
	s.codex.proc.mu.Unlock()
	if !ok || att.threadID != tid {
		return "", false
	}
	return att.text, true
}

type codexThreadEnsureParams struct {
	proc                 *appserver.Process
	sess                 Session
	proj                 Project
	model                string
	effort               string
	runtimeMode          string
	mcpEndpoint          string
	mcpToken             string
	toolsSig             string
	devInstr             string
	keepExistingDevInstr bool
}

// ensureThreadForSession prepares the active Codex thread with default developer instructions.
func (s *Service) ensureThreadForSession(
	ctx context.Context,
	proc *appserver.Process,
	sess Session,
	proj Project,
	model string,
	effort string,
	runtimeMode string,
) (threadID string, resolvedModel string, resolvedEffort string, err error) {
	baseDevInstr := ""
	if sess.IsCreation() {
		baseDevInstr = strings.TrimSpace(BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
	}
	return s.ensureThreadForSessionWithMCP(ctx, codexThreadEnsureParams{
		proc: proc, sess: sess, proj: proj, model: model, effort: effort, runtimeMode: runtimeMode, devInstr: baseDevInstr,
	})
}

func (s *Service) ensureThreadForSessionWithMCP(ctx context.Context, p codexThreadEnsureParams) (threadID string, resolvedModel string, resolvedEffort string, err error) {
	// The session tool environment (Kong session, project, and server endpoint)
	// is applied per thread, because one codex app-server process serves every
	// Agent session.
	shellEnv, toolSig := s.sessionToolConfig(p.sess.ID)
	curThreadID := p.sess.NativeThreadIDForEngine(EngineCodex)
	if curThreadID == "" {
		if id, m, e, ok, fErr := s.tryForkCodexSideChatThread(ctx, p, shellEnv, toolSig); fErr != nil || ok {
			return id, m, e, fErr
		}
		return s.startFreshCodexThread(ctx, p, shellEnv, toolSig)
	}
	return s.resumeOrReloadCodexThread(ctx, curThreadID, p, shellEnv, toolSig)
}

func (s *Service) tryForkCodexSideChatThread(ctx context.Context, p codexThreadEnsureParams, shellEnv map[string]string, toolSig string) (threadID, resolvedModel, resolvedEffort string, ok bool, err error) {
	sess := p.sess
	if !sess.IsSideChat() || sess.SideChat == nil || !sess.SideChat.ForkPending || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return "", "", "", false, nil
	}
	parent, _, found := s.store.FindSession(sess.Lineage.ParentSessionID)
	if !found || parent.ActiveNativeThreadID() == "" || parent.Status == "running" || s.hasBackgroundWorkForSession(parent.ID, time.Now()) || len(s.QueuedTurns(parent.ID)) > 0 {
		return "", "", "", false, nil
	}

	sandbox, _, approval := protocolSandboxConfig(p.runtimeMode)
	devInstr := strings.TrimSpace(p.devInstr)
	var developerInstructions *string
	if devInstr != "" {
		developerInstructions = protocol.Ptr(devInstr)
	}
	model := p.model
	effort := p.effort

	forkParams := protocol.ThreadForkParams{
		ThreadID:              parent.ActiveNativeThreadID(),
		Cwd:                   protocol.Ptr(p.proj.RootPath),
		DeveloperInstructions: developerInstructions,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if s.ProtocolProfile().UsePaginatedHydration {
		forkParams.ExcludeTurns = protocol.Ptr(true)
	}
	if model != "" {
		forkParams.Model = protocol.Ptr(model)
	}
	if cfg := buildCodexThreadConfigWithShellEnv("", "", "", shellEnv); len(cfg) > 0 {
		forkParams.Config = cfg
	}
	resp, forkErr := p.proc.Client.Thread.Fork(ctx, forkParams)
	if forkErr != nil {
		s.diagOperationFailure("sidechat.fork_fallback", "thread/fork", sess, forkErr)
		return "", "", "", false, nil
	}

	s.markThreadLoaded(resp.Thread.ID)
	if resp.Thread.Path != nil {
		recordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
	}
	s.recordToolConfig(sess.ID, resp.Thread.ID, toolSig)
	s.recordCodexDevInstr(sess.ID, resp.Thread.ID, devInstr)
	s.recordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/fork", firstNonEmptyString(resp.Model, model), effort, "thread/fork (developerInstructions)", devInstr)
	if _, _, updateErr := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverCodex, "codex:default", st.UserSelection.ServerID, resp.Thread.ID, 0)
		sc := st.EnsureSideChatState()
		sc.ForkPending = false
		sc.ForkedFromParent = true
		sc.ContextFraming = sideChatFraming
	}); updateErr != nil {
		s.diagOperationFailure("thread.prepare_failed", "persist_fork", sess, updateErr)
		return "", "", "", true, updateErr
	}
	if resp.ReasoningEffort != nil && effort == "" {
		effort = string(*resp.ReasoningEffort)
	}
	if resp.Model != "" && model == "" {
		model = resp.Model
	}
	return resp.Thread.ID, model, effort, true, nil
}

func (s *Service) startFreshCodexThread(ctx context.Context, p codexThreadEnsureParams, shellEnv map[string]string, toolSig string) (string, string, string, error) {
	sess := p.sess
	if sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && sess.SideChat.ContextDigest == "")) {
		framing, digest := s.buildSideChatContext(ctx, sess)
		if _, _, err := s.store.UpdateSession(sess.ID, func(st *Session) {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = digest
		}); err != nil {
			s.diagOperationFailure("thread.prepare_failed", "persist_sidechat_context", sess, err)
			return "", "", "", err
		}
	}

	sandbox, _, approval := protocolSandboxConfig(p.runtimeMode)
	devInstr := strings.TrimSpace(p.devInstr)
	var developerInstructions *string
	if devInstr != "" {
		developerInstructions = protocol.Ptr(devInstr)
	}
	model := p.model
	effort := p.effort

	params := protocol.ThreadStartParams{
		Cwd:                   protocol.Ptr(p.proj.RootPath),
		DeveloperInstructions: developerInstructions,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if model != "" {
		params.Model = protocol.Ptr(model)
	}
	if cfg := buildCodexThreadConfigWithShellEnv("", p.mcpEndpoint, p.mcpToken, shellEnv); len(cfg) > 0 {
		params.Config = cfg
	}
	resp, err := p.proc.Client.Thread.Start(ctx, params)
	if err != nil {
		s.diagOperationFailure("thread.prepare_failed", "thread/start", sess, err)
		return "", "", "", err
	}
	s.markThreadLoaded(resp.Thread.ID)
	if resp.Thread.Path != nil {
		recordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
	}
	s.recordToolConfig(sess.ID, resp.Thread.ID, toolSig)
	s.recordCodexDevInstr(sess.ID, resp.Thread.ID, devInstr)
	s.recordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/start", firstNonEmptyString(resp.Model, model), effort, "thread/start (developerInstructions)", devInstr)
	if p.mcpEndpoint != "" && p.mcpToken != "" {
		s.recordSharedMCPAttachment(sess.ID, resp.Thread.ID, p.mcpEndpoint, p.mcpToken, p.toolsSig)
	}
	if resp.ReasoningEffort != nil && effort == "" {
		effort = string(*resp.ReasoningEffort)
	}
	if resp.Model != "" && model == "" {
		model = resp.Model
	}
	return resp.Thread.ID, model, effort, nil
}

func (s *Service) resumeOrReloadCodexThread(ctx context.Context, curThreadID string, p codexThreadEnsureParams, shellEnv map[string]string, toolSig string) (string, string, string, error) {
	sess := p.sess
	devInstr := strings.TrimSpace(p.devInstr)
	model := p.model
	effort := p.effort

	loaded := s.isThreadLoaded(curThreadID)
	mcpCurrent := s.isSharedMCPAttached(sess.ID, curThreadID, p.mcpEndpoint, p.mcpToken, p.toolsSig)
	toolCfgCurrent := s.toolConfigCurrent(sess.ID, curThreadID, toolSig, shellEnv)
	prevDevInstr, hasPrevDevInstr := s.codexDevInstrFor(sess.ID, curThreadID)
	effectiveDevInstr := devInstr
	devInstrCurrent := true
	if loaded {
		if p.keepExistingDevInstr && hasPrevDevInstr && prevDevInstr != "" {
			effectiveDevInstr = prevDevInstr
			devInstrCurrent = true
		} else {
			devInstrCurrent = (hasPrevDevInstr && prevDevInstr == effectiveDevInstr) || (!hasPrevDevInstr && effectiveDevInstr == "")
		}
	}
	if loaded && mcpCurrent && toolCfgCurrent && devInstrCurrent {
		return curThreadID, model, effort, nil
	}
	// codex app-server caches each loaded thread's MCP tool list and developer
	// instructions in memory and does not re-fetch tools/list when thread/resume
	// targets an already-loaded thread. Unsubscribe first so thread/resume reloads
	// the thread cleanly with the updated tool catalog and developer instructions.
	if loaded && (!mcpCurrent || !toolCfgCurrent || !devInstrCurrent) {
		var reasons []string
		if !mcpCurrent {
			reasons = append(reasons, "mcp_changed")
		}
		if !toolCfgCurrent {
			reasons = append(reasons, "tool_cfg_changed")
		}
		if !devInstrCurrent {
			reasons = append(reasons, "developer_instructions_changed")
		}
		s.recordCodexWireRPC(sess.ID, curThreadID, "thread/unsubscribe", model, effort, "thread/unsubscribe ("+strings.Join(reasons, ", ")+")", "Reload thread before thread/resume: "+strings.Join(reasons, ", "))
		if _, uErr := p.proc.Client.Thread.Unsubscribe(ctx, protocol.ThreadUnsubscribeParams{
			ThreadID: curThreadID,
		}); uErr != nil {
			s.diagOperationFailure("thread.unsubscribe_before_resume", "thread/unsubscribe", sess, uErr)
		}
		s.unmarkThreadLoaded(curThreadID)
	}

	sandbox, _, approval := protocolSandboxConfig(p.runtimeMode)
	var resumeDevInstr *string
	if effectiveDevInstr != "" {
		resumeDevInstr = protocol.Ptr(effectiveDevInstr)
	} else if hasPrevDevInstr && prevDevInstr != "" {
		empty := ""
		resumeDevInstr = &empty
	}
	resumeParams := protocol.ThreadResumeParams{
		ThreadID:              curThreadID,
		Cwd:                   protocol.Ptr(p.proj.RootPath),
		DeveloperInstructions: resumeDevInstr,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if s.ProtocolProfile().UsePaginatedHydration {
		resumeParams.ExcludeTurns = protocol.Ptr(true)
	}
	if model != "" {
		resumeParams.Model = protocol.Ptr(model)
	}
	if cfg := buildCodexThreadConfigWithShellEnv(effort, p.mcpEndpoint, p.mcpToken, shellEnv); len(cfg) > 0 {
		resumeParams.Config = cfg
	}
	resp, err := p.proc.Client.Thread.Resume(ctx, resumeParams)
	if err != nil {
		s.diagOperationFailure("thread.prepare_failed", "thread/resume", sess, err)
		return "", "", "", err
	}
	if resp.Thread.ID != curThreadID {
		return "", "", "", errors.New("Codex resumed a different native thread")
	}
	s.markThreadLoaded(resp.Thread.ID)
	if resp.Thread.Path != nil {
		recordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
	}
	s.recordToolConfig(sess.ID, resp.Thread.ID, toolSig)
	s.recordCodexDevInstr(sess.ID, resp.Thread.ID, effectiveDevInstr)
	resumeRPCBody := effectiveDevInstr
	if resumeRPCBody == "" && resumeDevInstr != nil {
		resumeRPCBody = "(developerInstructions cleared)"
	}
	s.recordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/resume", firstNonEmptyString(resp.Model, model), effort, "thread/resume (developerInstructions)", resumeRPCBody)
	if p.mcpEndpoint != "" && p.mcpToken != "" {
		s.recordSharedMCPAttachment(sess.ID, resp.Thread.ID, p.mcpEndpoint, p.mcpToken, p.toolsSig)
	} else {
		s.clearSharedMCPAttachment(sess.ID)
	}
	if resp.ReasoningEffort != nil && effort == "" {
		effort = string(*resp.ReasoningEffort)
	}
	if resp.Model != "" && model == "" {
		model = resp.Model
	}
	return resp.Thread.ID, model, effort, nil
}

func (s *Service) isThreadLoaded(threadID string) bool {
	s.codex.proc.mu.Lock()
	defer s.codex.proc.mu.Unlock()
	return s.codex.proc.loadedThreads[threadID]
}

func (s *Service) markThreadLoaded(threadID string) {
	s.codex.proc.mu.Lock()
	defer s.codex.proc.mu.Unlock()
	s.codex.proc.loadedThreads[threadID] = true
}
