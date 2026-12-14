//go:build !ios && !android

package antigravity

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type agyPromptPrepInput struct {
	prompt           string
	threadID         string
	prevThreadID     string
	effModel         string
	effEffort        string
	resolvedModel    string
	resolvedEffort   string
	effRuntime       string
	opts             agentproto.TurnOptions
	cleanAttachments []string
	cleanMedia       []agentproto.MediaInput
	cleanSkills      []agentproto.SkillInput
	cleanMentions    []agentproto.MentionInput
}

type agyPromptPrepResult struct {
	blocks               []map[string]any
	pendingInstState     *agyPromptInstructionState
	pendingRuntimeInfo   string
	mergeBackPrefix      string
	deliveredSideContext string
	observedCompactionSq uint64
	isSlashCmd           bool
	deliverContext       bool
}

type agyTurnSessionCommit struct {
	threadID             string
	turnID               string
	nowMs                int64
	turnStartedAt        int64
	persistedRuntime     string
	effModel             string
	effEffort            string
	resolvedModel        string
	resolvedEffort       string
	autoTitle            string
	mergeBackPrefix      string
	deliveredSideContext string
	opts                 agentproto.TurnOptions
	isSlashCmd           bool
	deliverContext       bool
}

type agyTurnStartMeta struct {
	threadID         string
	turnID           string
	nowMs            int64
	turnStartedAt    int64
	cleanAttachments []string
	cleanMedia       []agentproto.MediaInput
	cleanSkills      []agentproto.SkillInput
	cleanMentions    []agentproto.MentionInput
}

func (d *Driver) recordAntigravityStartError(sessionID string, err error) {
	_, snap, _ := d.svc.Store().UpdateSession(sessionID, func(st *agentproto.Session) {
		st.Status = "error"
		st.LastError = err.Error()
		st.LastErrorActionURL = ""
	})
	d.svc.NotifyIndexChanged(snap)
}

func (d *Driver) ensureAntigravitySideChatSeed(ctx context.Context, sess agentproto.Session) agentproto.Session {
	if sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && strings.TrimSpace(sess.SideChat.ContextFraming) == "" && strings.TrimSpace(sess.SideChat.ContextDigest) == "")) {
		framing, full := d.svc.BuildSideChatContext(ctx, sess)
		if updatedSide, _, sErr := d.svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = full
		}); sErr == nil {
			return updatedSide
		}
	}
	return sess
}

func (d *Driver) supersedeAntigravityOutOfTurn(ctx context.Context, threadID string) {
	d.agy.rt.mu.Lock()
	if meta, ok := d.agy.rt.loadedSessions[threadID]; ok && (!meta.suppressOutOfTurnUntil.IsZero() || meta.pendingWakeupSessionID != "" || !meta.pendingWakeupUntil.IsZero() || meta.heldPromptSessionID != "") {
		meta.suppressOutOfTurnUntil = time.Time{}
		meta.clearPendingWakeup()
		meta.heldPromptSessionID = ""
		d.agy.rt.loadedSessions[threadID] = meta
	}
	activeOutOfTurn := d.agy.rt.activeTurns[threadID]
	if activeOutOfTurn != nil && !activeOutOfTurn.isOutOfTurn {
		activeOutOfTurn = nil
	}
	d.agy.rt.mu.Unlock()
	if activeOutOfTurn != nil {
		activeOutOfTurn.requestOutOfTurnFinish("superseded")
		select {
		case <-activeOutOfTurn.doneCh:
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
	}
}

func deriveAntigravityAutoTitle(
	existing string, opts agentproto.TurnOptions, trimmedPrompt string,
	cleanMedia []agentproto.MediaInput, cleanMentions []agentproto.MentionInput, cleanSkills []agentproto.SkillInput,
) string {
	if strings.TrimSpace(existing) != "" {
		return existing
	}
	titleSeed := agentsvc.FirstNonEmptyString(opts.TitleSeed, opts.FallbackTitleSeed, trimmedPrompt)
	if titleSeed == "" && len(cleanMedia) > 0 {
		basePath := ""
		if cleanMedia[0].Path != "" {
			basePath = filepath.Base(cleanMedia[0].Path)
		}
		titleSeed = agentsvc.FirstNonEmptyString(cleanMedia[0].Name, basePath, cleanMedia[0].URL)
	} else if titleSeed == "" && len(cleanMentions) > 0 {
		titleSeed = cleanMentions[0].Name
	} else if titleSeed == "" && len(cleanSkills) > 0 {
		titleSeed = cleanSkills[0].Name
	}
	return agentsvc.DeriveSessionTitle(titleSeed)
}

func (d *Driver) prepareAntigravityContextualPrompt(
	sess agentproto.Session, proj agentproto.Project, client *agyACPClient, in agyPromptPrepInput,
) (agyPromptPrepResult, error) {
	if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
		return agyPromptPrepResult{}, err
	}
	prompt, threadID, prevThreadID := in.prompt, in.threadID, in.prevThreadID
	effModel, effEffort := in.effModel, in.effEffort
	resolvedModel, resolvedEffort, effRuntime := in.resolvedModel, in.resolvedEffort, in.effRuntime
	opts := in.opts
	cleanAttachments, cleanMedia, cleanSkills, cleanMentions := in.cleanAttachments, in.cleanMedia, in.cleanSkills, in.cleanMentions
	// Prepare contextualized prompt matching T3 Code adapter.ts:8473-8514:
	// - Never wrap native `/` slash commands or append `<runtime_info>` to them.
	// - Wrap `<kong_instructions>` + `<user_request>` on first turn, mode/MCP change, or after compaction.
	// - Append `<runtime_info>` as a separate trailing text block when changed or after compaction.
	isSlashCmd := agentsvc.IsNativeSlashCommandPrompt(prompt)
	providerPrompt := prompt
	mergeBackPrefix := ""
	deliveredSideContext := ""
	deliverContext := false
	contextAlreadyDelivered := sess.SideChat != nil && sess.SideChat.ContextDelivered

	d.agy.rt.mu.Lock()
	sessMeta := d.agy.rt.loadedSessions[threadID]
	d.agy.rt.mu.Unlock()
	observedCompactionSq := sessMeta.compactionSeq
	compacted := observedCompactionSq > sessMeta.deliveredCompactionSeq

	var pendingInstState *agyPromptInstructionState
	var pendingRuntimeInfo string
	if !isSlashCmd {
		allSlashCmds := d.antigravityKnownSlashCommands()
		providerPrompt = neutralizeAntigravitySlashCommands(providerPrompt, kongReservedAntigravitySlashCommands)
		liveBudgetIn := agentsvc.HandoffBudgetInput{
			TokenCap:           agentsvc.ResolveHandoffTokenCap(),
			UserText:           prompt,
			Media:              cleanMedia,
			Attachments:        cleanAttachments,
			ModelContextWindow: d.svc.ResolveSessionModelContextWindow(sess.ID),
		}
		if sess.SideChat != nil && sess.SideChat.MergeBackPending && strings.TrimSpace(sess.SideChat.MergeBackDigest) != "" {
			mergeBackPrefix = agentproto.MakeMergeBackPrefix(sess.SideChat.MergeBackDigest)
			providerPrompt = neutralizeAntigravitySlashCommands(mergeBackPrefix, allSlashCmds) + agentproto.ConversationContextSeparator + providerPrompt
		}
		if !contextAlreadyDelivered {
			if sideContext := agentproto.SideChatInlineContext(sess); sideContext != "" {
				bounded := d.svc.EnforceSessionInlineContextBudget(sess, sideContext, liveBudgetIn)
				if bounded != "" {
					providerPrompt = neutralizeAntigravitySlashCommands(bounded, allSlashCmds) + agentproto.ConversationContextSeparator + providerPrompt
					deliveredSideContext = bounded
					deliverContext = true
				}
			}
		} else if prevThreadID != "" && prevThreadID != threadID {
			// Native thread rotated (e.g. fallback from stale external thread): carry budgeted portable history.
			hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
			if handoffCtx := agentsvc.BuildPortableHistoryHandoff("full_thread_summary", sess.ID, hist.Turns, liveBudgetIn); strings.TrimSpace(handoffCtx) != "" {
				providerPrompt = neutralizeAntigravitySlashCommands(handoffCtx, allSlashCmds) + agentproto.ConversationContextSeparator + providerPrompt
			}
		}

		creationFallbackText := ""
		if !antigravityAppendsSystemPrompt(client.initRes, client.runtimeVersion) {
			creationFallbackText = strings.TrimSpace(d.svc.SessionBaseInstructions(sess, proj))
		}
		// Match T3 Code t3AcpPromptWithInstructions: per-profile AppendPrompt is delivered via the
		// simulated user wrapper (<kong_instructions> + <user_request>), NEVER via ACP systemPrompt.append.
		curInstState := agyPromptInstructionState{
			sandboxMode:      effRuntime,
			hasMcp:           sessMeta.hasMcp,
			creationFallback: creationFallbackText != "",
			appendPrompt:     strings.TrimSpace(opts.AppendPrompt),
		}
		safeAppendContext := opts.AppendContext
		if len(opts.AppendContext) > 0 {
			safeAppendContext = make([]string, len(opts.AppendContext))
			for i, ctxLine := range opts.AppendContext {
				safeAppendContext[i] = neutralizeAntigravitySlashCommands(ctxLine, allSlashCmds)
			}
		}
		wrappedPrompt, baseDelivered := wrapAntigravityPromptWithInstructions(
			providerPrompt,
			curInstState,
			sessMeta.deliveredInstState,
			compacted,
			neutralizeAntigravitySlashCommands(creationFallbackText, allSlashCmds),
			safeAppendContext...,
		)
		// Neutralize any slash commands inside the <kong_instructions> block (e.g. from profile appendPrompt)
		// without mutating curInstState deduplication keys.
		if closeIdx := strings.Index(wrappedPrompt, "</kong_instructions>"); closeIdx > 0 && strings.HasPrefix(wrappedPrompt, "<kong_instructions>") {
			wrappedPrompt = neutralizeAntigravitySlashCommands(wrappedPrompt[:closeIdx], allSlashCmds) + wrappedPrompt[closeIdx:]
		}
		if opts.Handoff != nil {
			handoffBlock := neutralizeAntigravitySlashCommands(agentsvc.FormatHandoffContext(*opts.Handoff), allSlashCmds)
			wrappedPrompt = handoffBlock + "\n\n" + wrappedPrompt
		}
		providerPrompt = wrappedPrompt
		if baseDelivered {
			stCopy := curInstState
			pendingInstState = &stCopy
			if curInstState.creationFallback {
				deliverContext = true
			}
		}

		effModelForInfo := agentsvc.FirstNonEmptyString(resolvedModel, effModel)
		effEffortForInfo := agentsvc.FirstNonEmptyString(resolvedEffort, effEffort)
		rtInfo := buildAntigravityRuntimeInstructions(
			effModelForInfo,
			d.resolveAntigravityModelDisplayName(effModelForInfo),
			effEffortForInfo,
		)
		if compacted || sessMeta.deliveredRuntimeInfo != rtInfo {
			pendingRuntimeInfo = neutralizeAntigravitySlashCommands(rtInfo, allSlashCmds)
		}
	}

	d.agy.rt.mu.Lock()
	loadedCfgOpts := d.agy.rt.loadedSessions[threadID].configOptions
	d.agy.rt.mu.Unlock()
	activeModelID := agentsvc.FirstNonEmptyString(resolvedModel, effModel)
	activeModelName := modelDisplayNameFromConfigOptions(loadedCfgOpts, activeModelID)

	blocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt:           providerPrompt,
		media:            cleanMedia,
		skills:           cleanSkills,
		mentions:         cleanMentions,
		caps:             client.initRes,
		runtimeVer:       client.runtimeVersion,
		modelID:          activeModelID,
		modelDisplayName: activeModelName,
	})
	if err != nil {
		return agyPromptPrepResult{}, err
	}
	if pendingRuntimeInfo != "" {
		blocks = append(blocks, map[string]any{
			"type": "text",
			"text": pendingRuntimeInfo,
		})
	}

	return agyPromptPrepResult{
		blocks:               blocks,
		pendingInstState:     pendingInstState,
		pendingRuntimeInfo:   pendingRuntimeInfo,
		mergeBackPrefix:      mergeBackPrefix,
		deliveredSideContext: deliveredSideContext,
		observedCompactionSq: observedCompactionSq,
		isSlashCmd:           isSlashCmd,
		deliverContext:       deliverContext,
	}, nil
}

func (d *Driver) commitAntigravityTurnSession(
	sessionID string, pending *agentsvc.PendingTurnStart, cmt agyTurnSessionCommit,
) (agentproto.Session, error) {
	sess := agentproto.Session{ID: sessionID}
	threadID, turnID := cmt.threadID, cmt.turnID
	nowMs, turnStartedAt := cmt.nowMs, cmt.turnStartedAt
	persistedRuntime, effModel, effEffort := cmt.persistedRuntime, cmt.effModel, cmt.effEffort
	resolvedModel, resolvedEffort, autoTitle := cmt.resolvedModel, cmt.resolvedEffort, cmt.autoTitle
	mergeBackPrefix, deliveredSideContext := cmt.mergeBackPrefix, cmt.deliveredSideContext
	opts, isSlashCmd, deliverContext := cmt.opts, cmt.isSlashCmd, cmt.deliverContext
	persistUserSelection := opts.ProfileOverride == nil
	keepUnread := d.svc.BotTurnKeepsUnread(sess)
	updated, snap, err := d.svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		engineChanged := st.EffectiveEngine() != agentproto.EngineAntigravity
		if persistUserSelection {
			st.UserSelection.Driver = agentproto.DriverACP
			st.UserSelection.ProviderInstanceID = "acp:antigravity"
		}
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", st.UserSelection.ServerID, threadID, nowMs)
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		if !keepUnread {
			st.ClearUnread()
		}
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
		if strings.TrimSpace(opts.RuntimeModeOverride) == "" {
			st.RuntimeMode = persistedRuntime
		}
		if persistUserSelection {
			if resolvedModel != "" {
				st.UserSelection.Model = resolvedModel
			} else if effModel != "" || engineChanged {
				st.UserSelection.Model = effModel
			}
			if resolvedEffort != "" {
				st.UserSelection.Effort = resolvedEffort
			} else if effEffort != "" || engineChanged {
				st.UserSelection.Effort = effEffort
			}
			if engineChanged {
				st.UserSelection.ServiceTier = ""
			}
		}
		if st.Title == "" && autoTitle != "" {
			st.Title = autoTitle
			st.TitleAuto = true
		}
		if opts.Handoff != nil && !isSlashCmd {
			st.PendingHandoff = nil
		}
		st.MessageCount++
		if mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			sc.MergeBackPending = false
			sc.MergeBackDigest = ""
			sc.MergeBackSourceSessionID = ""
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if !slices.Contains(sc.OwnTurnIDs, turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
			}
			if !isSlashCmd {
				if deliveredSideContext != "" && !sc.ForkedFromParent {
					sc.ContextDigest = deliveredSideContext
				}
				sc.ContextDelivered = true
			}
			sc.ForkPending = false
		} else if deliverContext {
			sc := st.EnsureSideChatState()
			if deliveredSideContext != "" && !sc.ForkedFromParent {
				sc.ContextDigest = deliveredSideContext
			}
			sc.ContextDelivered = true
		}
	})
	if err != nil {
		d.svc.AbortTurnStart(sess.ID, pending)
		return agentproto.Session{}, err
	}
	updated.PendingCount = d.svc.PendingCountForSession(sess.ID)
	d.svc.NotifyIndexChanged(snap)

	return updated, nil
}

func (d *Driver) registerAndEmitAntigravityTurnStart(
	client *agyACPClient, sess agentproto.Session, proj agentproto.Project, prompt string, opts agentproto.TurnOptions,
	prep agyPromptPrepResult, meta agyTurnStartMeta,
) (*agyActiveTurnState, context.Context, context.CancelFunc) {
	threadID, turnID, nowMs, turnStartedAt := meta.threadID, meta.turnID, meta.nowMs, meta.turnStartedAt
	cleanAttachments, cleanMedia := meta.cleanAttachments, meta.cleanMedia
	cleanSkills, cleanMentions := meta.cleanSkills, meta.cleanMentions
	pendingInstState, pendingRuntimeInfo := prep.pendingInstState, prep.pendingRuntimeInfo
	deliverContext, deliveredSideContext := prep.deliverContext, prep.deliveredSideContext
	observedCompactionSq := prep.observedCompactionSq
	dbPath := ""
	preStepIdx := int64(-1)
	if client.spec.ACPDir != "" && isSafeAntigravityThreadID(threadID) {
		dbPath = filepath.Join(client.spec.ACPDir, "conversations", threadID+".db")
		if idx, idxErr := InspectAntigravityMaxStepIndex(dbPath); idxErr == nil {
			preStepIdx = idx
		}
	}

	userItem := agentproto.TurnItem{
		ID:          agentsvc.NewEntityID("user"),
		Kind:        "user",
		Text:        agentsvc.TruncateUTF8Bytes(prompt, agentsvc.MaxHydrateItemTextBytes()),
		Attachments: append([]string(nil), cleanAttachments...),
		Media:       append([]agentproto.MediaInput(nil), cleanMedia...),
		Skills:      append([]agentproto.SkillInput(nil), cleanSkills...),
		Mentions:    append([]agentproto.MentionInput(nil), cleanMentions...),
		StartedAtMs: nowMs,
		Status:      "completed",
	}
	d.svc.DecorateTurnItemAttribution(sess.ID, turnID, &userItem)

	promptCtx, promptCancel := context.WithCancel(context.Background())
	promptQueuedCh := make(chan struct{})
	turnState := &agyActiveTurnState{
		client:                 client,
		sessionID:              sess.ID,
		threadID:               threadID,
		turnID:                 turnID,
		projectRoot:            proj.RootPath,
		startedAtMs:            turnStartedAt,
		preStepIdx:             preStepIdx,
		agyTurnUsageState:      agyTurnUsageState{lastUsageStepIdx: preStepIdx},
		dbPath:                 dbPath,
		items:                  []agentproto.TurnItem{agentsvc.CloneTurnItem(userItem)},
		toolIdxByID:            make(map[string]int),
		editPatchCache:         make(map[string]agyCachedEditDiff),
		pendingInstState:       pendingInstState,
		pendingRuntimeInfo:     pendingRuntimeInfo,
		deliveredInlineContext: deliverContext && deliveredSideContext != "",
		observedCompactionSq:   observedCompactionSq,
		ctrl: agyTurnControlState{
			promptQueuedCh: promptQueuedCh,
		},
		doneCh: make(chan struct{}),
	}
	turnState.resourceDiagnosticID = opts.ResourceDiagnosticID
	turnState.ctrl.steerGen.Store(1)
	turnState.cancelPrompt = newAntigravityPromptCancelFunc(client, turnState, threadID, promptCancel, promptQueuedCh)
	turnState.touchActivity()

	d.agy.rt.mu.Lock()
	if d.agy.rt.activeTurns == nil {
		d.agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	d.agy.rt.activeTurns[threadID] = turnState
	d.agy.rt.mu.Unlock()

	d.svc.EmitResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Status:    "inProgress",
	})
	userCopy := agentsvc.CloneTurnItem(userItem)
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userCopy.ID,
		Status:    userCopy.Kind,
		Text:      userCopy.Text,
		Item:      &userCopy,
	})
	userDoneCopy := agentsvc.CloneTurnItem(userItem)
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userDoneCopy.ID,
		Status:    userDoneCopy.Kind,
		Text:      userDoneCopy.Text,
		Item:      &userDoneCopy,
	})

	return turnState, promptCtx, promptCancel
}
