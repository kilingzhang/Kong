//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type codexThreadEnsureParams struct {
	proc                 *appserver.Process
	sess                 agentproto.Session
	proj                 agentproto.Project
	model                string
	effort               string
	runtimeMode          string
	mcpEndpoint          string
	mcpToken             string
	toolsSig             string
	devInstr             string
	keepExistingDevInstr bool
}

// baseInstructions is what a session runs on in place of Codex's own
// instructions, nil for one that keeps them.
func (d *Driver) baseInstructions(sess agentproto.Session) *string {
	if d.svc == nil {
		return nil
	}
	if character := d.svc.BotCharacter(sess); character != "" {
		return protocol.Ptr(character)
	}
	return nil
}

func (d *Driver) recordDevInstr(sessionID, threadID, text string) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" || tid == "" {
		return
	}
	d.mu.Lock()
	if d.procState.devInstrBySession == nil {
		d.procState.devInstrBySession = make(map[string]devInstrAttachment)
	}
	if text == "" {
		delete(d.procState.devInstrBySession, sid)
	} else {
		d.procState.devInstrBySession[sid] = devInstrAttachment{threadID: tid, text: text}
	}
	d.mu.Unlock()
}

func (d *Driver) devInstrFor(sessionID, threadID string) (string, bool) {
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(threadID)
	if sid == "" || tid == "" {
		return "", false
	}
	d.mu.RLock()
	att, ok := d.procState.devInstrBySession[sid]
	d.mu.RUnlock()
	if !ok || att.threadID != tid {
		return "", false
	}
	return att.text, true
}

func (d *Driver) ensureThreadForSession(
	ctx context.Context,
	proc *appserver.Process,
	sess agentproto.Session,
	proj agentproto.Project,
	model string,
	effort string,
	runtimeMode string,
) (string, string, string, error) {
	p := codexThreadEnsureParams{proc: proc, sess: sess, proj: proj, model: model, effort: effort, runtimeMode: runtimeMode}
	if d.svc != nil {
		var err error
		if p.mcpEndpoint, p.mcpToken, p.toolsSig, err = d.svc.SessionTools(sess, sess.NativeThreadIDForEngine(agentproto.EngineCodex)); err != nil {
			return "", "", "", err
		}
		p.devInstr, _ = d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection)
	}
	return d.ensureThreadForSessionWithMCP(ctx, p)
}

func (d *Driver) ensureSessionLoadedProc(ctx context.Context, proc *appserver.Process, sess agentproto.Session, proj agentproto.Project) error {
	tid := sess.ActiveNativeThreadID()
	if tid == "" {
		return errors.New("codex session has no native thread id")
	}
	_, _, _, err := d.ensureThreadForSession(ctx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, sess.RuntimeMode)
	return err
}

// BeforeTurnPrepare executes sidechat thread/fork before prompt preparation so forked sessions use ContextFraming.
func (d *Driver) BeforeTurnPrepare(ctx context.Context, sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig) {
	if d == nil || d.svc == nil || !sess.IsSideChat() || sess.SideChat == nil || !sess.SideChat.ForkPending {
		return
	}
	if sess.NativeThreadIDForEngine(agentproto.EngineCodex) != "" {
		return
	}
	_, proj, found := d.svc.FindSessionByID(sess.ID)
	if !found || d.svc.CheckCreationPolicy(sess, proj) != nil {
		return
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil || proc == nil || proc.Client == nil {
		return
	}
	if err := d.ensureClientReady(ctx, proc); err != nil {
		return
	}
	if cfg != nil && strings.TrimSpace(cfg.Cwd) != "" {
		proj.RootPath = strings.TrimSpace(cfg.Cwd)
	} else {
		proj.RootPath = d.svc.ResolveSessionCwd(sess, proj)
	}
	profile := sess.UserSelection
	runtimeMode := sess.RuntimeMode
	if cfg != nil {
		if strings.TrimSpace(cfg.Profile.Model) != "" || strings.TrimSpace(cfg.Profile.Effort) != "" || strings.TrimSpace(cfg.Profile.AppendPrompt) != "" {
			profile = cfg.Profile
		}
		if strings.TrimSpace(cfg.RuntimeMode) != "" {
			runtimeMode = cfg.RuntimeMode
		}
	}
	devInstr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, profile)
	shellEnv, toolSig := d.svc.SessionToolConfig(sess.ID)
	threadID, _, _, ok, fErr := d.tryForkSideChatThread(ctx, codexThreadEnsureParams{
		proc:        proc,
		sess:        sess,
		proj:        proj,
		model:       profile.Model,
		effort:      profile.Effort,
		runtimeMode: runtimeMode,
		devInstr:    devInstr,
	}, shellEnv, toolSig)
	if fErr == nil && ok && cfg != nil && threadID != "" {
		cfg.ResumeNativeThreadID = threadID
	}
}

func (d *Driver) ensureThreadForSessionWithMCP(ctx context.Context, p codexThreadEnsureParams) (string, string, string, error) {
	if d.svc != nil {
		if err := d.svc.CheckCreationPolicy(p.sess, p.proj); err != nil {
			return "", "", "", err
		}
	}
	shellEnv, toolSig := map[string]string(nil), ""
	if d.svc != nil {
		shellEnv, toolSig = d.svc.SessionToolConfig(p.sess.ID)
	}
	curThreadID := p.sess.NativeThreadIDForEngine(agentproto.EngineCodex)
	if curThreadID == "" {
		if id, m, e, ok, fErr := d.tryForkSideChatThread(ctx, p, shellEnv, toolSig); fErr != nil || ok {
			return id, m, e, fErr
		}
		return d.startFreshThread(ctx, p, shellEnv, toolSig)
	}
	return d.resumeOrReloadThread(ctx, curThreadID, p, shellEnv, toolSig)
}

func (d *Driver) tryForkSideChatThread(
	ctx context.Context,
	p codexThreadEnsureParams,
	shellEnv map[string]string,
	toolSig string,
) (threadID, resolvedModel, resolvedEffort string, ok bool, err error) {
	sess := p.sess
	if d.svc == nil || !sess.IsSideChat() || sess.SideChat == nil || !sess.SideChat.ForkPending || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return "", "", "", false, nil
	}
	parent, _, found := d.svc.FindSessionByID(sess.Lineage.ParentSessionID)
	if !found || parent.EffectiveEngine() != agentproto.EngineCodex || parent.ActiveNativeThreadID() == "" || parent.Status == "running" || d.svc.HasBackgroundWorkOrQueuedTurns(parent.ID) {
		return "", "", "", false, nil
	}

	sandbox, _, approval := protocolSandboxConfig(p.runtimeMode)
	devInstr := strings.TrimSpace(p.devInstr)
	var developerInstructions *string
	if devInstr != "" {
		developerInstructions = protocol.Ptr(devInstr)
	}
	model := p.model
	effort := d.effectiveCodexEffort(model, p.effort)

	forkParams := protocol.ThreadForkParams{
		ThreadID:              parent.ActiveNativeThreadID(),
		Cwd:                   protocol.Ptr(p.proj.RootPath),
		DeveloperInstructions: developerInstructions,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if d.ProtocolProfile().UsePaginatedHydration {
		forkParams.ExcludeTurns = protocol.Ptr(true)
	}
	if model != "" {
		forkParams.Model = protocol.Ptr(model)
	}
	cfg, err := d.threadConfig(ctx, p.proc, sess.ID, effort, "", "", shellEnv)
	if err != nil {
		return "", "", "", true, err
	}
	forkParams.Config = cfg
	resp, forkErr := withAppServerDeadline(d, ctx, p.proc, "thread/fork", func(rpcCtx context.Context) (protocol.ThreadForkResponse, error) {
		return p.proc.Client.Thread.Fork(rpcCtx, forkParams)
	})
	if forkErr != nil {
		d.svc.DiagOperationFailure("sidechat.fork_fallback", "thread/fork", sess, forkErr)
		return "", "", "", false, nil
	}

	d.markThreadLoaded(resp.Thread.ID)
	if resp.Thread.Path != nil {
		agentsvc.RecordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
	}
	d.svc.RecordToolConfig(sess.ID, resp.Thread.ID, toolSig)
	d.recordDevInstr(sess.ID, resp.Thread.ID, devInstr)
	d.svc.RecordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/fork", agentsvc.FirstNonEmptyTrimmed(resp.Model, model), effort, "thread/fork (developerInstructions)", devInstr)
	if _, _, updateErr := d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		st.BindProviderThread(agentproto.DriverCodex, agentsvc.FirstNonEmptyTrimmed(st.UserSelection.ProviderInstanceID, "codex:default"), resp.Thread.ID, 0)
		sc := st.EnsureSideChatState()
		sc.ForkPending = false
		sc.ForkedFromParent = true
		sc.ContextFraming = agentsvc.SideChatFramingConstant()
		return true
	}); updateErr != nil {
		d.svc.DiagOperationFailure("thread.prepare_failed", "persist_fork", sess, updateErr)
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

func (d *Driver) startFreshThread(ctx context.Context, p codexThreadEnsureParams, shellEnv map[string]string, toolSig string) (string, string, string, error) {
	sess := p.sess
	if d.svc != nil && sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && sess.SideChat.ContextDigest == "")) {
		framing, digest := d.svc.BuildSideChatContext(ctx, sess)
		if _, _, err := d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = digest
			return true
		}); err != nil {
			d.svc.DiagOperationFailure("thread.prepare_failed", "persist_sidechat_context", sess, err)
			return "", "", "", err
		}
	}

	sandbox, approval := d.threadPolicies(sess.ID, p.runtimeMode)
	devInstr := strings.TrimSpace(p.devInstr)
	var developerInstructions *string
	if devInstr != "" {
		developerInstructions = protocol.Ptr(devInstr)
	}
	model := p.model
	effort := d.effectiveCodexEffort(model, p.effort)

	threadSource := protocol.ThreadSourceUser
	if sess.IsSubagent() {
		threadSource = protocol.ThreadSourceSubagent
	}
	params := protocol.ThreadStartParams{
		Cwd:                   protocol.Ptr(p.proj.RootPath),
		BaseInstructions:      d.baseInstructions(sess),
		DeveloperInstructions: developerInstructions,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
		ThreadSource:          &threadSource,
	}
	if model != "" {
		params.Model = protocol.Ptr(model)
	}
	cfg, err := d.threadConfig(ctx, p.proc, sess.ID, effort, p.mcpEndpoint, p.mcpToken, shellEnv)
	if err != nil {
		return "", "", "", err
	}
	params.Config = cfg
	resp, err := withAppServerDeadline(d, ctx, p.proc, "thread/start", func(rpcCtx context.Context) (protocol.ThreadStartResponse, error) {
		return p.proc.Client.Thread.Start(rpcCtx, params)
	})
	if err != nil {
		err = formatCodexRPCError(err)
		if d.svc != nil {
			d.svc.DiagOperationFailure("thread.prepare_failed", "thread/start", sess, err)
		}
		return "", "", "", err
	}
	d.markThreadLoaded(resp.Thread.ID)
	if names, ok := d.readStdioMcpServerNames(ctx, p.proc, p.proj.RootPath); ok {
		d.turnTrack.setPinnedStdioMcp(resp.Thread.ID, names)
	}
	if d.svc != nil {
		if resp.Thread.Path != nil {
			agentsvc.RecordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
		}
		d.svc.RecordToolConfig(sess.ID, resp.Thread.ID, toolSig)
		d.recordDevInstr(sess.ID, resp.Thread.ID, devInstr)
		d.svc.RecordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/start", agentsvc.FirstNonEmptyTrimmed(resp.Model, model), effort, "thread/start (developerInstructions)", devInstr)
		if p.mcpEndpoint != "" && p.mcpToken != "" {
			d.svc.RecordSharedMCPAttachment(sess.ID, resp.Thread.ID, p.mcpEndpoint, p.mcpToken, p.toolsSig)
		}
	}
	if resp.ReasoningEffort != nil && effort == "" {
		effort = string(*resp.ReasoningEffort)
	}
	if resp.Model != "" && model == "" {
		model = resp.Model
	}
	return resp.Thread.ID, model, effort, nil
}

func (d *Driver) resumeOrReloadThread(ctx context.Context, curThreadID string, p codexThreadEnsureParams, shellEnv map[string]string, toolSig string) (string, string, string, error) {
	sess := p.sess
	devInstr := strings.TrimSpace(p.devInstr)
	model := p.model
	effort := p.effort

	loaded := d.IsThreadLoaded(curThreadID)
	mcpCurrent := true
	toolCfgCurrent := true
	stdioCurrent := true
	var stdioMcp []string
	var hasStdioCfg bool
	if loaded {
		stdioMcp, hasStdioCfg = d.readStdioMcpServerNames(ctx, p.proc, p.proj.RootPath)
		if hasStdioCfg {
			stdioCurrent = !d.turnTrack.stdioMcpServerRemoved(curThreadID, stdioMcp)
		}
	}
	if d.svc != nil {
		mcpCurrent = d.svc.IsSharedMCPAttached(sess.ID, curThreadID, p.mcpEndpoint, p.mcpToken, p.toolsSig)
		toolCfgCurrent = d.svc.ToolConfigCurrent(sess.ID, curThreadID, toolSig, shellEnv)
	}
	prevDevInstr, hasPrevDevInstr := d.devInstrFor(sess.ID, curThreadID)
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
	if loaded && mcpCurrent && toolCfgCurrent && devInstrCurrent && stdioCurrent {
		return curThreadID, model, effort, nil
	}
	if d.svc != nil {
		d.svc.EmitSessionEvent(agentproto.SessionEvent{
			Type:      "startup_phase",
			SessionID: sess.ID,
			ThreadID:  curThreadID,
			Phase:     "resume",
		})
		defer func() {
			d.svc.EmitSessionEvent(agentproto.SessionEvent{
				Type:      "startup_phase",
				SessionID: sess.ID,
				ThreadID:  curThreadID,
			})
		}()
	}
	if loaded && (!mcpCurrent || !toolCfgCurrent || !devInstrCurrent || !stdioCurrent) {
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
		if !stdioCurrent {
			reasons = append(reasons, "stdio_mcp_removed")
		}
		if d.svc != nil {
			d.svc.RecordCodexWireRPC(sess.ID, curThreadID, "thread/unsubscribe", model, effort, "thread/unsubscribe ("+strings.Join(reasons, ", ")+")", "Reload thread before thread/resume: "+strings.Join(reasons, ", "))
		}
		if _, uErr := d.unsubscribeAndAwaitClosed(ctx, p.proc, curThreadID); uErr != nil && d.svc != nil {
			d.svc.DiagOperationFailure("thread.unsubscribe_before_resume", "thread/unsubscribe", sess, uErr)
		}
		d.unmarkThreadLoaded(curThreadID)
	}

	sandbox, approval := d.threadPolicies(sess.ID, p.runtimeMode)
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
		BaseInstructions:      d.baseInstructions(sess),
		DeveloperInstructions: resumeDevInstr,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if d.ProtocolProfile().UsePaginatedHydration {
		resumeParams.ExcludeTurns = protocol.Ptr(true)
	}
	if model != "" {
		resumeParams.Model = protocol.Ptr(model)
	}
	effEffort := d.effectiveCodexEffort(model, effort)
	cfg, err := d.threadConfig(ctx, p.proc, sess.ID, effEffort, p.mcpEndpoint, p.mcpToken, shellEnv)
	if err != nil {
		return "", "", "", err
	}
	resumeParams.Config = cfg
	resp, err := withAppServerDeadline(d, ctx, p.proc, "thread/resume", func(rpcCtx context.Context) (protocol.ThreadResumeResponse, error) {
		return p.proc.Client.Thread.Resume(rpcCtx, resumeParams)
	})
	if err != nil {
		err = formatCodexRPCError(err)
		if d.svc != nil {
			d.svc.DiagOperationFailure("thread.prepare_failed", "thread/resume", sess, err)
		}
		return "", "", "", err
	}
	if resp.Thread.ID != curThreadID {
		return "", "", "", errors.New("Codex resumed a different native thread")
	}
	d.markThreadLoaded(resp.Thread.ID)
	if !hasStdioCfg {
		stdioMcp, hasStdioCfg = d.readStdioMcpServerNames(ctx, p.proc, p.proj.RootPath)
	}
	if hasStdioCfg {
		d.turnTrack.setPinnedStdioMcp(resp.Thread.ID, stdioMcp)
	}
	if d.svc != nil {
		if resp.Thread.Path != nil {
			agentsvc.RecordCodexRolloutPath(resp.Thread.ID, *resp.Thread.Path)
		}
		d.svc.RecordToolConfig(sess.ID, resp.Thread.ID, toolSig)
		d.recordDevInstr(sess.ID, resp.Thread.ID, effectiveDevInstr)
		resumeRPCBody := effectiveDevInstr
		if resumeRPCBody == "" && resumeDevInstr != nil {
			resumeRPCBody = "(developerInstructions cleared)"
		}
		d.svc.RecordCodexWireRPC(sess.ID, resp.Thread.ID, "thread/resume", agentsvc.FirstNonEmptyTrimmed(resp.Model, model), effort, "thread/resume (developerInstructions)", resumeRPCBody)
		if p.mcpEndpoint != "" && p.mcpToken != "" {
			d.svc.RecordSharedMCPAttachment(sess.ID, resp.Thread.ID, p.mcpEndpoint, p.mcpToken, p.toolsSig)
		} else {
			d.svc.ClearSharedMCPAttachment(sess.ID)
		}
	}
	if resp.ReasoningEffort != nil && effort == "" {
		effort = string(*resp.ReasoningEffort)
	}
	if resp.Model != "" && model == "" {
		model = resp.Model
	}
	return resp.Thread.ID, model, effort, nil
}

type openThreadSpec struct {
	cwd            string
	model          string
	effort         string
	devInstr       *string
	sandboxMode    protocol.SandboxMode
	approvalPolicy protocol.AskForApproval
}

func (d *Driver) openStandaloneNativeThread(
	rpcCtx context.Context,
	proc *appserver.Process,
	cfg agentsvc.ProviderSessionConfig,
	spec openThreadSpec,
) (nativeThreadID, model, effort string, err error) {
	model = spec.model
	effort = spec.effort
	config, err := d.threadConfig(rpcCtx, proc, cfg.SessionID, effort, cfg.MCPEndpointURL, cfg.MCPBearerToken, cfg.ExtraEnv)
	if err != nil {
		return "", "", "", err
	}
	switch {
	case strings.TrimSpace(cfg.ForkFromNativeThreadID) != "":
		forkParams := protocol.ThreadForkParams{
			ThreadID:              strings.TrimSpace(cfg.ForkFromNativeThreadID),
			DeveloperInstructions: spec.devInstr,
			ApprovalPolicy:        &spec.approvalPolicy,
			Sandbox:               &spec.sandboxMode,
		}
		if spec.cwd != "" {
			forkParams.Cwd = protocol.Ptr(spec.cwd)
		}
		if model != "" {
			forkParams.Model = protocol.Ptr(model)
		}
		forkParams.Config = config
		if d.ProtocolProfile().UsePaginatedHydration {
			forkParams.ExcludeTurns = protocol.Ptr(true)
		}
		resp, fErr := withAppServerDeadline(d, rpcCtx, proc, "thread/fork", func(ctx context.Context) (protocol.ThreadForkResponse, error) {
			return proc.Client.Thread.Fork(ctx, forkParams)
		})
		if fErr != nil {
			return "", "", "", fErr
		}
		nativeThreadID = resp.Thread.ID
		if model == "" && resp.Model != "" {
			model = resp.Model
		}
		if effort == "" && resp.ReasoningEffort != nil {
			effort = string(*resp.ReasoningEffort)
		}
		return nativeThreadID, model, effort, nil

	case strings.TrimSpace(cfg.ResumeNativeThreadID) != "":
		resumeParams := protocol.ThreadResumeParams{
			ThreadID:              strings.TrimSpace(cfg.ResumeNativeThreadID),
			DeveloperInstructions: spec.devInstr,
			ApprovalPolicy:        &spec.approvalPolicy,
			Sandbox:               &spec.sandboxMode,
			ExcludeTurns:          protocol.Ptr(true),
		}
		if spec.cwd != "" {
			resumeParams.Cwd = protocol.Ptr(spec.cwd)
		}
		if model != "" {
			resumeParams.Model = protocol.Ptr(model)
		}
		resumeParams.Config = config
		resp, rErr := withAppServerDeadline(d, rpcCtx, proc, "thread/resume", func(ctx context.Context) (protocol.ThreadResumeResponse, error) {
			return proc.Client.Thread.Resume(ctx, resumeParams)
		})
		if rErr != nil {
			return "", "", "", rErr
		}
		nativeThreadID = resp.Thread.ID
		if model == "" && resp.Model != "" {
			model = resp.Model
		}
		if effort == "" && resp.ReasoningEffort != nil {
			effort = string(*resp.ReasoningEffort)
		}
		return nativeThreadID, model, effort, nil

	default:
		startParams := protocol.ThreadStartParams{
			DeveloperInstructions: spec.devInstr,
			ApprovalPolicy:        &spec.approvalPolicy,
			Sandbox:               &spec.sandboxMode,
		}
		if spec.cwd != "" {
			startParams.Cwd = protocol.Ptr(spec.cwd)
		}
		if model != "" {
			startParams.Model = protocol.Ptr(model)
		}
		startParams.Config = config
		resp, sErr := withAppServerDeadline(d, rpcCtx, proc, "thread/start", func(ctx context.Context) (protocol.ThreadStartResponse, error) {
			return proc.Client.Thread.Start(ctx, startParams)
		})
		if sErr != nil {
			return "", "", "", sErr
		}
		nativeThreadID = resp.Thread.ID
		if model == "" && resp.Model != "" {
			model = resp.Model
		}
		if effort == "" && resp.ReasoningEffort != nil {
			effort = string(*resp.ReasoningEffort)
		}
		return nativeThreadID, model, effort, nil
	}
}
