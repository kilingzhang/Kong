//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"sync"
	"time"
)

func (d *Driver) endAntigravitySessionLoad(threadID string, client *agyACPClient) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	if client != nil {
		client.FlushNotifs()
	}
	d.agy.rt.mu.Lock()
	if d.agy.rt.loadingSessions != nil {
		if n := d.agy.rt.loadingSessions[threadID]; n <= 1 {
			delete(d.agy.rt.loadingSessions, threadID)
		} else {
			d.agy.rt.loadingSessions[threadID] = n - 1
		}
	}
	d.agy.rt.mu.Unlock()
}

func modelListedInConfigOptions(opts []agyConfigOption, modelID string) bool {
	for _, m := range parseModelsFromConfigOptions(opts) {
		if m.ID == modelID {
			return true
		}
	}
	return false
}

// legacyAntigravityFamily matches T3 Code AntigravityAcpSupport.legacyAntigravityFamily:
// Runtime 1.4 lists `gemini-3.8-flash` where 1.3 listed `gemini-3.8-flash-high`.
func legacyAntigravityFamily(opts []agyConfigOption, modelID string) string {
	best := ""
	for _, m := range parseModelsFromConfigOptions(opts) {
		if m.ID != "" && strings.HasPrefix(modelID, m.ID+"-") && len(m.ID) > len(best) {
			best = m.ID
		}
	}
	return best
}

func modelDisplayNameFromConfigOptions(opts []agyConfigOption, modelID string) string {
	for _, m := range parseModelsFromConfigOptions(opts) {
		if m.ID == modelID {
			return m.DisplayName
		}
	}
	return ""
}

type antigravityTurnStartRequest struct {
	sess        agentproto.Session
	proj        agentproto.Project
	prompt      string
	opts        agentproto.TurnOptions
	mcpEndpoint string
	mcpToken    string
	toolsSig    string
}

func (d *Driver) startAntigravityTurn(ctx context.Context, req antigravityTurnStartRequest) (agentproto.Session, string, error) {
	sess, proj, prompt, opts := req.sess, req.proj, req.prompt, req.opts
	mcpEndpoint, mcpToken, toolsSig := req.mcpEndpoint, req.mcpToken, req.toolsSig
	trimmedPrompt := strings.TrimSpace(prompt)
	cleanAttachments, cleanMedia := agentsvc.NormalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := agentsvc.NormalizeSkillInputs(opts.Skills)
	cleanMentions := agentsvc.NormalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return agentproto.Session{}, "", errors.New("prompt must not be empty")
	}

	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" && sess.EffectiveEngine() == agentproto.EngineAntigravity {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" && sess.EffectiveEngine() == agentproto.EngineAntigravity {
		effEffort = sess.UserSelection.Effort
	}
	persistedRuntime := agentproto.NormalizeRuntimeMode(agentsvc.FirstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
	effRuntime := persistedRuntime
	if strings.TrimSpace(opts.RuntimeModeOverride) != "" {
		effRuntime = agentproto.NormalizeRuntimeMode(opts.RuntimeModeOverride)
	}
	wantSkipPermissions := effRuntime == agentproto.RuntimeModeFullAccess && agentsvc.AllSchedulersNil(&sess)

	client, err := d.ensureAntigravityClientForMode(ctx, proj.RootPath, wantSkipPermissions)
	if err != nil {
		d.recordAntigravityStartError(sess.ID, err)
		return agentproto.Session{}, "", err
	}

	sess = d.ensureAntigravitySideChatSeed(ctx, sess)
	cleanMedia = d.svc.PrepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = agentsvc.SyncAttachmentsFromMedia(cleanMedia)

	rpcCtx, cancel := context.WithTimeout(ctx, agentsvc.TurnRPCWaitTimeout())
	prevThreadID := sess.NativeThreadIDForEngine(agentproto.EngineAntigravity)
	threadID, resolvedModel, resolvedEffort, resolvedClient, err := d.ensureAntigravitySession(rpcCtx, antigravitySessionSetupParams{
		client: client, sess: sess, proj: proj, wantModel: effModel, wantEffort: effEffort, wantRuntimeMode: effRuntime,
		wantSkipPermissions: wantSkipPermissions,
		mcpEndpoint: mcpEndpoint, mcpToken: mcpToken, toolsSig: toolsSig, requireOriginal: opts.ResourceDiagnosticID != "",
	})
	cancel()
	if err != nil {
		d.recordAntigravityStartError(sess.ID, err)
		return agentproto.Session{}, "", err
	}
	if resolvedClient != nil {
		client = resolvedClient
	}
	if mcpEndpoint != "" && mcpToken != "" {
		d.svc.RecordSharedMCPAttachment(sess.ID, threadID, mcpEndpoint, mcpToken, toolsSig)
	} else {
		d.svc.ClearSharedMCPAttachment(sess.ID)
	}
	d.supersedeAntigravityOutOfTurn(ctx, threadID)

	autoTitle := deriveAntigravityAutoTitle(sess.Title, opts, trimmedPrompt, cleanMedia, cleanMentions, cleanSkills)
	prep, err := d.prepareAntigravityContextualPrompt(sess, proj, client, agyPromptPrepInput{
		prompt:           prompt,
		threadID:         threadID,
		prevThreadID:     prevThreadID,
		effModel:         effModel,
		effEffort:        effEffort,
		resolvedModel:    resolvedModel,
		resolvedEffort:   resolvedEffort,
		effRuntime:       effRuntime,
		opts:             opts,
		cleanAttachments: cleanAttachments,
		cleanMedia:       cleanMedia,
		cleanSkills:      cleanSkills,
		cleanMentions:    cleanMentions,
	})
	if err != nil {
		return agentproto.Session{}, "", err
	}

	turnID := agentsvc.NewEntityID("turn")
	nowMs := time.Now().UnixMilli()
	turnStartedAt := d.svc.ResolveTurnStartedAt(sess.ID, opts.IsSchedulerTurn, nowMs)
	pending := d.svc.BeginTurnStart(sess.ID, opts.ResourceDiagnosticID)
	if pending == nil {
		return agentproto.Session{}, "", agentproto.ErrResourcePaused
	}

	updated, err := d.commitAntigravityTurnSession(sess.ID, pending, agyTurnSessionCommit{
		threadID:             threadID,
		turnID:               turnID,
		nowMs:                nowMs,
		turnStartedAt:        turnStartedAt,
		persistedRuntime:     persistedRuntime,
		effModel:             effModel,
		effEffort:            effEffort,
		resolvedModel:        resolvedModel,
		resolvedEffort:       resolvedEffort,
		autoTitle:            autoTitle,
		mergeBackPrefix:      prep.mergeBackPrefix,
		deliveredSideContext: prep.deliveredSideContext,
		opts:                 opts,
		isSlashCmd:           prep.isSlashCmd,
		deliverContext:       prep.deliverContext,
	})
	if err != nil {
		return agentproto.Session{}, "", err
	}

	wantImmediateInterrupt := d.svc.FinishTurnStart(sess.ID, pending, turnID)
	turnState, promptCtx, promptCancel := d.registerAndEmitAntigravityTurnStart(client, sess, proj, prompt, opts, prep, agyTurnStartMeta{
		threadID:         threadID,
		turnID:           turnID,
		nowMs:            nowMs,
		turnStartedAt:    turnStartedAt,
		cleanAttachments: cleanAttachments,
		cleanMedia:       cleanMedia,
		cleanSkills:      cleanSkills,
		cleanMentions:    cleanMentions,
	})
	if wantImmediateInterrupt {
		turnState.cancelPrompt()
	}

	go d.runAntigravityPromptGoroutine(promptCtx, promptCancel, client, turnState, prep.blocks, 1, turnState.ctrl.promptQueuedCh)
	return updated, turnID, nil
}

func newAntigravityPromptCancelFunc(
	client *agyACPClient,
	ts *agyActiveTurnState,
	threadID string,
	promptCancel context.CancelFunc,
	promptQueuedCh chan struct{},
) context.CancelFunc {
	return func() {
		if !ts.cancelRequested.CompareAndSwap(false, true) {
			return
		}
		go func() {
			// Match T3 Code cancelBehavior: "wait-for-prompt": never emit session/cancel
			// before session/prompt has been written to stdin, and give agy a bounded window
			// to return session/prompt cleanly before forcing local cancellation.
			select {
			case <-promptQueuedCh:
			case <-ts.doneCh:
				return
			case <-time.After(2 * time.Second):
			}
			_ = client.SessionCancel(threadID)
			grace := agyPromptCancelGrace
			if grace <= 0 {
				grace = 5 * time.Second
			}
			select {
			case <-ts.doneCh:
				return
			case <-time.After(grace):
				ts.resourceCancelForced.Store(true)
				promptCancel()
			}
		}()
	}
}

func (d *Driver) steerAntigravityTurnNonDestructive(ctx context.Context, sess agentproto.Session, ts *agyActiveTurnState, opts agentproto.StartTurnOptions) (agentproto.Session, string, error) {
	if d.svc.PendingCountForSession(sess.ID) > 0 {
		return agentproto.Session{}, "", errors.New("cannot steer while waiting for a permission or question answer; answer it or stop the turn first")
	}
	cleanAttachments, cleanMedia := agentsvc.NormalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanMedia = d.svc.PrepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = agentsvc.SyncAttachmentsFromMedia(cleanMedia)
	cleanSkills := agentsvc.NormalizeSkillInputs(opts.Skills)
	cleanMentions := agentsvc.NormalizeMentionInputs(opts.Mentions)
	trimmedPrompt := strings.TrimSpace(opts.Prompt)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return agentproto.Session{}, "", errors.New("prompt must not be empty")
	}
	providerPrompt := opts.Prompt
	if !agentsvc.IsNativeSlashCommandPrompt(opts.Prompt) {
		providerPrompt = neutralizeAntigravitySlashCommands(opts.Prompt, kongReservedAntigravitySlashCommands)
	}
	d.agy.rt.mu.Lock()
	loadedCfgOpts := d.agy.rt.loadedSessions[ts.threadID].configOptions
	d.agy.rt.mu.Unlock()
	activeModelID := agentsvc.FirstNonEmptyString(opts.Model, sess.UserSelection.Model)
	activeModelName := modelDisplayNameFromConfigOptions(loadedCfgOpts, activeModelID)

	blocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt:           providerPrompt,
		media:            cleanMedia,
		skills:           cleanSkills,
		mentions:         cleanMentions,
		caps:             ts.client.initRes,
		runtimeVer:       ts.client.runtimeVersion,
		modelID:          activeModelID,
		modelDisplayName: activeModelName,
	})
	if err != nil {
		return agentproto.Session{}, "", err
	}

	nowMs := time.Now().UnixMilli()
	userItem := agentproto.TurnItem{
		ID:          agentsvc.NewEntityID("user"),
		Kind:        "user",
		Text:        agentsvc.TruncateUTF8Bytes(opts.Prompt, agentsvc.MaxHydrateItemTextBytes()),
		Attachments: append([]string(nil), cleanAttachments...),
		Media:       append([]agentproto.MediaInput(nil), cleanMedia...),
		Skills:      append([]agentproto.SkillInput(nil), cleanSkills...),
		Mentions:    append([]agentproto.MentionInput(nil), cleanMentions...),
		StartedAtMs: nowMs,
		Status:      "completed",
	}
	d.svc.DecorateTurnItemAttribution(sess.ID, ts.turnID, &userItem)

	promptCtx, promptCancel := context.WithCancel(context.Background())
	promptQueuedCh := make(chan struct{})
	cancelFn := newAntigravityPromptCancelFunc(ts.client, ts, ts.threadID, promptCancel, promptQueuedCh)

	ts.mu.Lock()
	if ts.curStreamKind != "" {
		if closedEv, ok := d.closeOpenAntigravityStreamItemLocked(ts); ok {
			d.svc.FlushItem(ts.sessionID, ts.turnID, closedEv.ItemID)
			d.svc.EmitSessionEvent(closedEv)
		}
	}
	ts.items = append(ts.items, agentsvc.CloneTurnItem(userItem))
	ts.ctrl.promptQueuedCh = promptQueuedCh
	ts.cancelPrompt = cancelFn
	ts.mu.Unlock()

	ts.cancelRequested.Store(false)
	ts.inactivityTimedOut.Store(false)
	newGen := ts.ctrl.steerGen.Add(1)
	// Preserve the inactivity deadline across steers on silent turns (#45928);
	// only real provider ACP activity extends lastActivityNano.

	userCopy := agentsvc.CloneTurnItem(userItem)
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    userCopy.ID,
		Status:    userCopy.Kind,
		Text:      userCopy.Text,
		Item:      &userCopy,
	})
	userDoneCopy := agentsvc.CloneTurnItem(userItem)
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: ts.sessionID,
		ThreadID:  ts.threadID,
		TurnID:    ts.turnID,
		ItemID:    userDoneCopy.ID,
		Status:    userDoneCopy.Kind,
		Text:      userDoneCopy.Text,
		Item:      &userDoneCopy,
	})

	go d.runAntigravityPromptGoroutine(promptCtx, promptCancel, ts.client, ts, blocks, newGen, promptQueuedCh)
	return sess, ts.turnID, nil
}

func (d *Driver) runAntigravityPromptGoroutine(
	promptCtx context.Context,
	promptCancel context.CancelFunc,
	client *agyACPClient,
	ts *agyActiveTurnState,
	blocks []map[string]any,
	myGen uint64,
	promptQueuedCh chan struct{},
) {
	var closeQueuedOnce sync.Once
	markQueued := func() {
		if promptQueuedCh != nil {
			closeQueuedOnce.Do(func() { close(promptQueuedCh) })
		}
	}
	defer func() {
		if myGen == 0 || ts.ctrl.steerGen.Load() == myGen {
			ts.closeDone()
		}
	}()
	defer markQueued()
	defer promptCancel()

	watchdogDone := make(chan struct{})
	if timeout := agyPromptInactivityTimeout; timeout > 0 {
		interval := agyPromptInactivityCheckInterval
		if interval <= 0 || interval > timeout/4 {
			interval = max(timeout/4, 10*time.Millisecond)
		}
		if ts.lastActivityNano.Load() == 0 {
			ts.touchActivity()
		}
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-watchdogDone:
					return
				case <-promptCtx.Done():
					return
				case <-ticker.C:
					// Match T3 Code promptInactivityPaused: pause watchdog while waiting on
					// approvals/elicitations, any open foreground tool/subagent, or a finite
					// non-daemon background tool still executing inside this open session/prompt.
					if d.svc.PendingCountForSession(ts.sessionID) > 0 || ts.hasOpenForegroundTools() || ts.hasOpenActiveBackgroundTools(time.Now()) {
						ts.touchActivity()
						continue
					}
					last := time.Unix(0, ts.lastActivityNano.Load())
					if time.Since(last) >= timeout {
						ts.inactivityTimedOut.Store(true)
						_ = client.SessionCancel(ts.threadID)
						promptCancel()
						return
					}
				}
			}
		}()
	}

	curBlocks := blocks
	var promptRes agyPromptResult
	var promptErr error
	for {
		promptRes, promptErr = client.SessionPromptWithQueued(promptCtx, ts.threadID, curBlocks, markQueued)
		// Drain every queued session/update emitted before the session/prompt reply arrived.
		client.FlushNotifs()

		if promptErr != nil || ts.inactivityTimedOut.Load() || ts.cancelRequested.Load() ||
			(myGen != 0 && ts.ctrl.steerGen.Load() != myGen) ||
			promptRes.StopReason == "cancelled" || promptRes.StopReason == "error" {
			break
		}
		resumePrompt, ok := d.prepareAntigravityAutoResume(promptCtx, ts, promptRes.StopReason)
		if !ok {
			break
		}
		d.reconcileAntigravityTurnTokenUsage(ts, promptRes.Usage)
		curBlocks = []map[string]any{{"type": "text", "text": resumePrompt}}
	}
	close(watchdogDone)

	if myGen != 0 && ts.ctrl.steerGen.Load() != myGen {
		return
	}
	finishCh := d.beginAntigravityTurnFinish(ts)
	d.completeAntigravityTurn(ts, promptRes, promptErr, false, finishCh)
}

func antigravityAutoResumePrompt(outcome *AntigravityTurnErrorOutcome, isOutOfTurn bool) string {
	if outcome == nil || outcome.ThreadBroken || outcome.Class == "usage_limit" {
		return ""
	}
	if p := strings.TrimSpace(outcome.ResumePrompt); p != "" {
		return p
	}
	// An out-of-turn wakeup only fires inside an already-authenticated live conversation,
	// so a 401 on its very first LLM call after a long background task is also the hourly
	// OAuth token-refresh race (google-antigravity/antigravity-cli#1091).
	if isOutOfTurn && outcome.Code == "UNAUTHENTICATED" {
		return "continue"
	}
	return ""
}

func (ts *agyActiveTurnState) hasOpenActiveBackgroundTools(now time.Time) bool {
	if ts == nil {
		return false
	}
	maxDur := agyDetachedCommandMaxDuration
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for i := len(ts.items) - 1; i >= 0; i-- {
		it := ts.items[i]
		if !isAntigravityDetachableBackgroundItem(it) || ts.toolIsDaemonByID[it.ID] {
			continue
		}
		if maxDur > 0 {
			startedAt := time.UnixMilli(firstNonZeroInt64(it.StartedAtMs, ts.startedAtMs))
			if !startedAt.IsZero() && now.Sub(startedAt) >= maxDur {
				continue
			}
		}
		return true
	}
	return false
}
