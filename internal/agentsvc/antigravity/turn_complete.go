//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/redact"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type agyClassifiedTurnOutcome struct {
	turnStatus         string
	sessionStatus      string
	errMsg             string
	promptErr          error
	inactivityTimedOut bool
	restartInterrupted bool
	preserveBackground bool
	inspectedOutcome   *AntigravityTurnErrorOutcome
}

func (d *Driver) classifyAntigravityTurnOutcome(
	ts *agyActiveTurnState,
	promptRes agyPromptResult,
	promptErr error,
	superseded bool,
) agyClassifiedTurnOutcome {
	res := agyClassifiedTurnOutcome{
		turnStatus:         "completed",
		sessionStatus:      "idle",
		promptErr:          promptErr,
		inactivityTimedOut: ts.inactivityTimedOut.Load(),
	}
	d.agy.rt.mu.Lock()
	runtimeClosing := d.agy.rt.closing
	d.agy.rt.mu.Unlock()
	var rpcErr *agyRPCError
	res.restartInterrupted = runtimeClosing && promptErr != nil && !errors.As(promptErr, &rpcErr) &&
		!res.inactivityTimedOut && !ts.cancelRequested.Load()

	switch {
	case res.restartInterrupted:
		res.turnStatus = "interrupted"
		res.promptErr = context.Canceled
	case res.inactivityTimedOut:
		// Check trajectory DB before failing: if agy already wrote a completed final reply
		// without answering session/prompt, finalize as completed while still recycling the
		// unresponsive process (#44294).
		if inspectAntigravitySilentTurnFinishedFn(ts.dbPath, ts.preStepIdx) {
			res.turnStatus = "completed"
			res.sessionStatus = "idle"
			res.promptErr = nil
		} else {
			res.turnStatus = "failed"
			res.sessionStatus = "error"
			if _, customReason, ok := d.svc.ConsumeTimeoutReason(ts.sessionID, ts.turnID); ok && customReason != "" {
				res.errMsg = customReason
			} else {
				res.errMsg = fmt.Sprintf("Antigravity turn timed out after %v of inactivity.", agyPromptInactivityTimeout)
			}
		}
	case promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled):
		res.turnStatus = "interrupted"
		res.sessionStatus = "interrupted"
	case promptErr != nil:
		res.turnStatus = "failed"
		res.sessionStatus = "error"
		res.errMsg = promptErr.Error()
		if isAntigravityAuthRequiredError(promptErr) {
			d.agy.rt.mu.Lock()
			cacheToRemove := d.clearAntigravityAccountMetadataLocked(promptErr)
			d.agy.auth.lastErr = res.errMsg
			d.agy.rt.mu.Unlock()
			if cacheToRemove != "" {
				_ = os.Remove(cacheToRemove)
			}
			d.maybeBroadcastAntigravityStatus(context.Background())
		} else if isAntigravitySessionNotFoundError(promptErr) && ts.threadID != "" {
			d.agy.rt.mu.Lock()
			if meta, ok := d.agy.rt.loadedSessions[ts.threadID]; ok && (meta.client == ts.client || meta.client == nil) {
				delete(d.agy.rt.loadedSessions, ts.threadID)
			}
			d.agy.rt.mu.Unlock()
		} else if isAntigravityHeldPromptRefusalError(promptErr) && ts.threadID != "" {
			// agy refused this prompt because an earlier prompt is still held waiting on an
			// unanswered permission or question (#42375). Keep Stop available so the user can
			// issue session/cancel without killing the runtime process.
			d.agy.rt.mu.Lock()
			if d.agy.rt.loadedSessions == nil {
				d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
			}
			meta := d.agy.rt.loadedSessions[ts.threadID]
			meta.heldPromptSessionID = ts.sessionID
			d.agy.rt.loadedSessions[ts.threadID] = meta
			d.agy.rt.mu.Unlock()
		}
	default:
		if !superseded {
			var outcome *AntigravityTurnErrorOutcome
			if ts.preInspectedChecked {
				outcome = ts.preInspectedOutcome
			} else {
				outcome = inspectAntigravityTurnOutcomeFn(ts.dbPath, ts.preStepIdx, promptRes.StopReason, time.Now())
			}
			if outcome != nil {
				res.inspectedOutcome = outcome
				res.turnStatus = "failed"
				res.sessionStatus = "error"
				res.errMsg = outcome.Message
			}
		}
	}
	res.preserveBackground = res.turnStatus == "completed" ||
		(res.turnStatus == "failed" && res.promptErr == nil && !res.inactivityTimedOut && (res.inspectedOutcome == nil || !res.inspectedOutcome.ThreadBroken))
	return res
}

type agyDetachedTurnRecordArgs struct {
	ts             *agyActiveTurnState
	detachedRefs   []*agyDetachedToolRef
	settledToolIDs []string
	superseded     bool
	resourcePaused bool
	convBusy       bool
	turnStatus     string
}

func (d *Driver) recordAntigravityTurnDetachedAndWakeup(args agyDetachedTurnRecordArgs) bool {
	ts := args.ts
	latestStepIdx := int64(-1)
	if ts.dbPath != "" {
		if idx, idxErr := InspectAntigravityMaxStepIndex(ts.dbPath); idxErr == nil && idx >= 0 {
			latestStepIdx = idx
		}
	}

	var tailRefs []*agyDetachedToolRef
	var subagentWatchRefs []*agyDetachedToolRef
	armedEarlyWakeup := false
	d.agy.rt.mu.Lock()
	if len(args.detachedRefs) > 0 {
		if d.agy.rt.detachedTools == nil {
			d.agy.rt.detachedTools = make(map[string]map[string]*agyDetachedToolRef)
		}
		byTool := d.agy.rt.detachedTools[ts.threadID]
		if byTool == nil {
			byTool = make(map[string]*agyDetachedToolRef, len(args.detachedRefs))
			d.agy.rt.detachedTools[ts.threadID] = byTool
		}
		for _, ptr := range args.detachedRefs {
			if ptr == nil {
				continue
			}
			if prev := byTool[ptr.toolCallID]; prev != nil && prev.tailCancel != nil {
				prev.tailCancel()
			}
			if ptr.item.Kind == "command" && (ptr.dbPath != "" || !ptr.isDaemon) {
				tailRefs = append(tailRefs, ptr)
			} else if ptr.item.Kind == "subagent" && (ptr.asyncSubagent || hasAntigravityAsyncChildThreads(ptr.item)) {
				subagentWatchRefs = append(subagentWatchRefs, ptr)
			}
			byTool[ptr.toolCallID] = ptr
		}
	}
	if len(args.settledToolIDs) > 0 {
		d.recordAntigravitySettledToolsLocked(ts.threadID, args.settledToolIDs)
	}
	if latestStepIdx >= 0 || (!args.superseded && args.turnStatus == "completed" && len(args.detachedRefs) == 0 && args.convBusy && ts.dbPath != "" && agyOutOfTurnWakeupGrace > 0) {
		if d.agy.rt.loadedSessions == nil {
			d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta, hasMeta := d.agy.rt.loadedSessions[ts.threadID]
		if !hasMeta {
			meta.lastKnownStepIdx = -1
		}
		if latestStepIdx > meta.lastKnownStepIdx {
			meta.lastKnownStepIdx = latestStepIdx
		}
		if !args.resourcePaused && !args.superseded && args.turnStatus == "completed" && len(args.detachedRefs) == 0 && args.convBusy && ts.dbPath != "" && agyOutOfTurnWakeupGrace > 0 {
			now := time.Now()
			if !now.Before(meta.suppressOutOfTurnUntil) {
				meta.pendingWakeupSessionID = ts.sessionID
				meta.pendingWakeupUntil = now.Add(agyOutOfTurnWakeupGrace)
				if agyPromptInactivityTimeout > 0 {
					meta.pendingWakeupMaxUntil = now.Add(agyPromptInactivityTimeout)
				} else {
					meta.pendingWakeupMaxUntil = time.Time{}
				}
				meta.pendingWakeupDBPath = ts.dbPath
				meta.pendingWakeupStepIdx = ts.preStepIdx
				armedEarlyWakeup = true
			}
		}
		d.agy.rt.loadedSessions[ts.threadID] = meta
	}
	d.agy.rt.mu.Unlock()
	for _, ptr := range tailRefs {
		d.startAntigravityDetachedLogTailer(ptr)
	}
	for _, ptr := range subagentWatchRefs {
		d.startAntigravityDetachedSubagentWatcher(ptr)
	}
	return armedEarlyWakeup
}

func (d *Driver) commitAntigravityTurnMetadata(ts *agyActiveTurnState, out agyClassifiedTurnOutcome) {
	if ts.deliveredInlineContext && out.promptErr != nil && out.turnStatus == "failed" && !ts.isOutOfTurn {
		ts.mu.Lock()
		hasModelOutput := false
		for _, it := range ts.items {
			if it.Kind != "user" && it.Kind != "error" {
				hasModelOutput = true
				break
			}
		}
		ts.mu.Unlock()
		if !hasModelOutput {
			_, _, _ = d.svc.Store().UpdateSession(ts.sessionID, func(st *agentproto.Session) {
				if st.SideChat != nil && strings.TrimSpace(st.SideChat.ContextDigest) != "" {
					st.SideChat.ContextDelivered = false
				}
			})
		}
	}
	if out.turnStatus == "completed" && !ts.isOutOfTurn {
		d.agy.rt.mu.Lock()
		if meta, ok := d.agy.rt.loadedSessions[ts.threadID]; ok {
			if ts.pendingInstState != nil {
				stCopy := *ts.pendingInstState
				meta.deliveredInstState = &stCopy
			}
			if ts.pendingRuntimeInfo != "" {
				meta.deliveredRuntimeInfo = ts.pendingRuntimeInfo
			}
			if meta.deliveredCompactionSeq < ts.observedCompactionSq {
				meta.deliveredCompactionSeq = ts.observedCompactionSq
			}
			d.agy.rt.loadedSessions[ts.threadID] = meta
		}
		d.agy.rt.mu.Unlock()
	}
}

func (d *Driver) completeAntigravityTurn(ts *agyActiveTurnState, promptRes agyPromptResult, promptErr error, superseded bool, finishCh chan struct{}) {
	var releaseFinishOnce sync.Once
	releaseFinish := func() {
		releaseFinishOnce.Do(func() {
			d.endAntigravityTurnFinish(ts.threadID, finishCh)
		})
	}
	defer releaseFinish()

	d.reconcileAntigravityTurnTokenUsage(ts, promptRes.Usage)
	resourcePaused := !d.svc.ResourceTurnAllowed(ts.sessionID, "")

	out := d.classifyAntigravityTurnOutcome(ts, promptRes, promptErr, superseded)
	turnStatus, sessionStatus, errMsg := out.turnStatus, out.sessionStatus, out.errMsg
	preserveBackground, inspectedOutcome := out.preserveBackground, out.inspectedOutcome

	detachedRefs, settledToolIDs, convBusy := d.finalizeAntigravityTurnItems(ts, promptRes, out.promptErr, preserveBackground)
	armedEarlyWakeup := d.recordAntigravityTurnDetachedAndWakeup(agyDetachedTurnRecordArgs{
		ts: ts, detachedRefs: detachedRefs, settledToolIDs: settledToolIDs,
		superseded: superseded, resourcePaused: resourcePaused, convBusy: convBusy, turnStatus: turnStatus,
	})

	d.svc.FlushTurn(ts.sessionID, ts.turnID)
	if !out.restartInterrupted {
		d.svc.CancelPendingRequestsForTurn(ts.sessionID, ts.turnID, "cancelled")
	}
	var elapsedMs int64
	if ts.isOutOfTurn && ts.outOfTurnSlotEpoch > 0 {
		elapsedMs = d.svc.CompleteTurnRuntimeWithEpoch(ts.sessionID, ts.turnID, ts.outOfTurnSlotEpoch)
	} else {
		elapsedMs = d.svc.CompleteTurnRuntime(ts.sessionID, ts.turnID)
	}

	d.commitAntigravityTurnMetadata(ts, out)

	nowMs := time.Now().UnixMilli()
	if elapsedMs <= 0 && nowMs > ts.startedAtMs {
		elapsedMs = nowMs - ts.startedAtMs
	}

	ts.mu.Lock()
	finalItems := make([]agentproto.TurnItem, len(ts.items))
	for i, it := range ts.items {
		cp := agentsvc.CloneTurnItem(it)
		if cp.Kind == "user" {
			d.svc.DecorateTurnItemAttribution(ts.sessionID, ts.turnID, &cp)
		}
		finalItems[i] = cp
	}
	cumDiff := ts.cumulativeDiff.Render()
	ts.mu.Unlock()

	persistTurn := !ts.isOutOfTurn || len(finalItems) > 0 || errMsg != ""
	completedTurn := d.persistCompletedAntigravityTurn(ts, agyPersistTurnInput{
		persistTurn: persistTurn, turnStatus: turnStatus, nowMs: nowMs, elapsedMs: elapsedMs,
		errMsg: errMsg, cumDiff: cumDiff, finalItems: finalItems,
		inspectedOutcome: inspectedOutcome, superseded: superseded, resourcePaused: resourcePaused,
	})

	sess, _, foundSess := d.svc.Store().FindSessionAny(ts.sessionID)
	hasBgWork := d.hasAntigravityBackgroundWorkForSession(ts.sessionID, time.Now())
	willDrainQueue := !out.restartInterrupted && !resourcePaused && !superseded && !hasBgWork && d.svc.HasQueuedTurns(ts.sessionID) &&
		(turnStatus == "completed" || (turnStatus == "interrupted" && d.svc.HasQueuedPriorityTurn(ts.sessionID)))

	tr, agyOutcome, schedHandlesPostTurn := d.buildAntigravityPostTurnOutcome(ts, agyOutcomeBuildInput{
		sess: sess, foundSess: foundSess, out: out, elapsedMs: elapsedMs, finalItems: finalItems,
		superseded: superseded, resourcePaused: resourcePaused, hasBgWork: hasBgWork, willDrainQueue: willDrainQueue,
	})

	holdRunning := false
	if foundSess && !superseded && !out.restartInterrupted {
		if !(hasBgWork && preserveBackground) && !schedHandlesPostTurn {
			d.svc.ClearTurnCycleStartedAt(ts.sessionID)
		}
		reportOwnsUnread := agentsvc.BotReportOwnsUnread(sess, agyOutcome.Origin)
		if persistTurn && hasBgWork && !willDrainQueue && turnStatus != "interrupted" && !sess.IsHiddenChild() && !reportOwnsUnread {
			d.svc.SetDeferredBackgroundUnread(ts.sessionID, ts.turnID)
		} else {
			d.svc.ClearDeferredBackgroundUnread(ts.sessionID)
		}
		holdRunning = d.svc.BeginPostTurnSettlement(agentsvc.BeginPostTurnSettlementInput{
			SessionID: ts.sessionID, TurnID: ts.turnID, TurnStatus: turnStatus,
			TerminalStatus: sessionStatus, ErrMsg: errMsg,
			SuppressUnread: turnStatus == "interrupted" || willDrainQueue || hasBgWork || sess.IsHiddenChild(),
			SkipUnread:     !persistTurn || reportOwnsUnread, MarkSideChat: persistTurn && turnStatus == "completed",
		}, willDrainQueue, schedHandlesPostTurn)
		if persistTurn && hasBgWork && !holdRunning && !d.svc.HasBackgroundWorkForSession(ts.sessionID, time.Now()) {
			d.svc.FlushDeferredBackgroundUnread(ts.sessionID)
		}
	}
	var verURL string
	if inspectedOutcome != nil && errMsg != "" {
		verURL = kongproto.ValidateAntigravityVerificationURL(inspectedOutcome.VerificationURL)
	}
	if foundSess && !superseded && !out.restartInterrupted && sess.LastErrorActionURL != verURL {
		if _, snap, uErr := d.svc.Store().UpdateSession(ts.sessionID, func(st *agentproto.Session) {
			st.LastErrorActionURL = verURL
		}); uErr == nil {
			d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(snap))
		}
	}

	var eventTurnItems []agentproto.TurnItem
	if foundSess && len(finalItems) > 0 && persistTurn {
		eventTurnItems = completedTurn.Items
	}

	bgState := d.svc.BackgroundTaskStateForSession(ts.sessionID)
	willContinue := holdRunning || (preserveBackground && (bgState.Count > 0 || bgState.WakeupPending))
	d.svc.EmitResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
		Type: "turn_completed", SessionID: ts.sessionID, ThreadID: ts.threadID, TurnID: ts.turnID,
		Status: turnStatus, DurationMs: elapsedMs, CompletedAtMs: nowMs, Error: errMsg,
		VerificationURL: verURL, WillContinue: willContinue,
		BackgroundTaskCount: bgState.Count, BackgroundWakeupPending: bgState.WakeupPending,
		TurnItems: eventTurnItems,
	})
	releaseFinish()
	if armedEarlyWakeup {
		d.ensureAntigravityPendingWakeupWatcher(ts.sessionID)
	}

	execModel := ReadAntigravityExecutedModel(ts.dbPath)
	d.svc.DiagEvent("antigravity", "turn.completed", map[string]any{
		"session_id": ts.sessionID, "thread_id": ts.threadID, "turn_id": ts.turnID,
		"status": turnStatus, "duration_ms": elapsedMs, "items": len(finalItems),
		"out_of_turn": ts.isOutOfTurn, "detached_tools": len(detachedRefs),
		"executed_model": NormalizeAntigravityCatalogModelSlug(execModel),
		"error":          redact.Line(errMsg),
	})

	if superseded || out.restartInterrupted {
		return
	}
	d.dispatchAntigravityPostTurn(antigravityPostTurnArgs{
		ts: ts, promptStopReason: promptRes.StopReason, turnStatus: turnStatus, finalItems: finalItems,
		agyOutcome: agyOutcome, tr: tr, resourcePaused: resourcePaused, inactivityTimedOut: out.inactivityTimedOut,
		hasBgWork: hasBgWork, willDrainQueue: willDrainQueue,
	})
}

type agyPersistTurnInput struct {
	persistTurn      bool
	turnStatus       string
	nowMs            int64
	elapsedMs        int64
	errMsg           string
	cumDiff          string
	finalItems       []agentproto.TurnItem
	inspectedOutcome *AntigravityTurnErrorOutcome
	superseded       bool
	resourcePaused   bool
}

func (d *Driver) persistCompletedAntigravityTurn(ts *agyActiveTurnState, in agyPersistTurnInput) agentproto.HydrateTurn {
	var completedTurn agentproto.HydrateTurn
	if in.persistTurn {
		hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, ts.sessionID)
		hist.ThreadID = ts.threadID
		if in.cumDiff != "" {
			if hist.TurnDiff != "" {
				hist.TurnDiff = agentsvc.TruncateHeadTailUTF8Bytes(hist.TurnDiff+"\n"+in.cumDiff, agentsvc.MaxTurnDiffBytes())
			} else {
				hist.TurnDiff = agentsvc.TruncateHeadTailUTF8Bytes(in.cumDiff, agentsvc.MaxTurnDiffBytes())
			}
		}
		if u := d.svc.TokenUsageForSession(ts.sessionID); u != nil {
			hist.TokenUsage = u
		}
		completedTurn = agentproto.HydrateTurn{
			TurnID: ts.turnID, Status: in.turnStatus, StartedAtMs: ts.startedAtMs,
			CompletedAtMs: in.nowMs, DurationMs: in.elapsedMs, ErrorMessage: in.errMsg, Items: in.finalItems,
		}
		ts.mu.Lock()
		if ts.lastMessageID != "" {
			completedTurn.Anchor = &agentproto.NativeAnchor{ThreadID: ts.threadID, End: ts.lastMessageID}
		}
		ts.mu.Unlock()
		hist.Turns = agentsvc.UpsertPersistedTurn(hist.Turns, completedTurn)
		normalizeAntigravityHistoryTurns(hist.Turns)
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, ts.sessionID, hist)
		if in.inspectedOutcome != nil && in.inspectedOutcome.ThreadBroken && !in.superseded && !in.resourcePaused {
			d.resetBrokenAntigravityThread(ts.sessionID, ts.threadID, ts.client, hist.Turns)
		}
	} else if in.inspectedOutcome != nil && in.inspectedOutcome.ThreadBroken && !in.superseded && !in.resourcePaused {
		hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, ts.sessionID)
		d.resetBrokenAntigravityThread(ts.sessionID, ts.threadID, ts.client, hist.Turns)
	}
	return completedTurn
}

type agyOutcomeBuildInput struct {
	sess           agentproto.Session
	foundSess      bool
	out            agyClassifiedTurnOutcome
	elapsedMs      int64
	finalItems     []agentproto.TurnItem
	superseded     bool
	resourcePaused bool
	hasBgWork      bool
	willDrainQueue bool
}

func (d *Driver) buildAntigravityPostTurnOutcome(ts *agyActiveTurnState, in agyOutcomeBuildInput) (*agentsvc.ActiveTurnTracking, agentsvc.TurnOutcome, bool) {
	if in.superseded || in.out.restartInterrupted {
		return nil, agentsvc.TurnOutcome{}, false
	}
	tr := d.svc.TakeTurnTracking(ts.sessionID)
	agyOutcome := d.svc.BuildTurnOutcome(ts.sessionID, ts.turnID, in.out.turnStatus, in.out.errMsg, in.elapsedMs, tr, in.sess)
	if in.out.inactivityTimedOut && in.out.turnStatus != "completed" {
		agyOutcome.IsTransientFault = true
	}
	if in.out.inspectedOutcome != nil {
		if in.out.inspectedOutcome.Class == "usage_limit" {
			agyOutcome.IsRateLimited = true
		}
		if in.out.inspectedOutcome.Retryable {
			agyOutcome.IsTransientFault = true
		}
	}
	if agyOutcome.AssistantText == "" {
		for _, item := range in.finalItems {
			if item.Kind == "assistant" && item.Text != "" {
				agyOutcome.AssistantText = item.Text
			}
		}
	}
	agyOutcome.AssistantItemText = agentproto.FinalAssistantReply(in.finalItems)
	agyOutcome.TurnItems = append([]agentproto.TurnItem(nil), in.finalItems...)
	schedHandlesPostTurn := !in.resourcePaused && in.foundSess && !(in.hasBgWork && in.out.turnStatus == "completed") &&
		d.svc.NeedsPostTurnSettlement(&in.sess, agyOutcome, in.willDrainQueue)
	return tr, agyOutcome, schedHandlesPostTurn
}

type antigravityPostTurnArgs struct {
	ts                 *agyActiveTurnState
	promptStopReason   string
	turnStatus         string
	finalItems         []agentproto.TurnItem
	agyOutcome         agentsvc.TurnOutcome
	tr                 *agentsvc.ActiveTurnTracking
	resourcePaused     bool
	inactivityTimedOut bool
	hasBgWork          bool
	willDrainQueue     bool
}

func (d *Driver) dispatchAntigravityPostTurn(args antigravityPostTurnArgs) {
	ts := args.ts
	if args.resourcePaused || !d.svc.ResourceTurnAllowed(ts.sessionID, "") {
		if ts.resourceDiagnosticID != "" {
			outcome := args.agyOutcome
			if args.promptStopReason != "end_turn" {
				outcome.Status = "failed"
			}
			outcome.AssistantText = agentsvc.ResourceDiagnosticAnswer(args.finalItems)
			go d.svc.CompleteResourceDiagnostic(ts.sessionID, ts.threadID, ts.resourceDiagnosticID, outcome)
		}
		return
	}

	if args.inactivityTimedOut && ts.client != nil {
		// Recycle a wedged agy child process when idle before scheduling post-turn continuations
		// (such as Goal transient-fault recovery or Failover) so the next turn starts cleanly
		// without terminating unrelated sessions sharing the same ACP process.
		d.recycleAntigravityClientIf(ts.client, ts.threadID)
	} else if args.turnStatus == "completed" && ts.client != nil && ts.client.SupportsQuota() {
		go func(c *agyACPClient) {
			d.agy.rt.mu.Lock()
			method := d.agy.auth.persisted.Method
			email, planType := d.antigravityQuotaIdentityLocked("")
			d.agy.rt.mu.Unlock()
			if !isAntigravitySubscriptionMethod(method) {
				return
			}
			if lim, ok := d.probeAntigravityQuotaViaClient(context.Background(), c, method, email, planType, false); ok {
				d.recordCachedAntigravityQuota(lim)
			}
		}(ts.client)
	}
	if d.svc.NotifyCrossEngineSteerSettled(ts.sessionID, args.turnStatus) {
		d.svc.InvalidatePromptSuggestion(ts.sessionID)
		return
	}

	if args.hasBgWork && args.turnStatus == "completed" {
		// Finite detached background tasks are still running and will wake this session up.
		// Hold scheduler settlement and turn-cycle reset until the session truly finishes.
		return
	}
	retryPrompt := ""
	if args.tr != nil {
		retryPrompt = agentsvc.TurnTrackingPrompt(args.tr)
	}
	d.svc.ScheduleTurnSettled(ts.sessionID, args.agyOutcome, retryPrompt, args.willDrainQueue)
}

func (d *Driver) runAntigravityOutOfTurnMonitor(
	outCtx context.Context,
	outCancel context.CancelFunc,
	client *agyACPClient,
	ts *agyActiveTurnState,
) {
	defer ts.closeDone()
	defer outCancel()

	nextDelay := func() time.Duration {
		if d.svc.WaitsOnUser(ts.sessionID) {
			return agyOutOfTurnBusyRecheckInterval
		}
		ts.mu.Lock()
		hasOpenFG := ts.hasOpenForegroundToolsLocked()
		sawAnswer := ts.sawAssistantAfterTool
		ts.mu.Unlock()
		if hasOpenFG {
			return agyOutOfTurnBusyRecheckInterval
		}
		if sawAnswer {
			return agyOutOfTurnPostAnswerSettleDelay
		}
		return agyOutOfTurnNoAnswerSettleDelay
	}

	initDelay := nextDelay()
	if initDelay <= 0 {
		initDelay = 10 * time.Millisecond
	}
	timer := time.NewTimer(initDelay)
	defer timer.Stop()

	resetTimer := func(d time.Duration) {
		if d <= 0 {
			d = 10 * time.Millisecond
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}

	for {
		select {
		case reason := <-ts.outOfTurnFinishCh:
			if client != nil && reason != "disconnected" {
				client.FlushNotifs()
			}
			finishCh := d.beginAntigravityTurnFinish(ts)
			switch reason {
			case "superseded":
				d.completeAntigravityTurn(ts, agyPromptResult{StopReason: "end_turn"}, nil, true, finishCh)
			case "interrupted":
				d.completeAntigravityTurn(ts, agyPromptResult{StopReason: "cancelled"}, context.Canceled, false, finishCh)
			default:
				d.completeAntigravityTurn(ts, agyPromptResult{}, errors.New("antigravity ACP connection closed"), false, finishCh)
			}
			return

		case <-outCtx.Done():
			finishCh := d.beginAntigravityTurnFinish(ts)
			d.completeAntigravityTurn(ts, agyPromptResult{StopReason: "cancelled"}, context.Canceled, false, finishCh)
			return

		case <-ts.outOfTurnSignalCh:
			resetTimer(nextDelay())

		case <-timer.C:
			if d.svc.WaitsOnUser(ts.sessionID) {
				ts.touchActivity()
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}
			if ts.hasOpenForegroundTools() {
				// Pause inactivity timeout while foreground tools/subagents are running (matches T3 Code).
				ts.touchActivity()
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}

			ts.mu.Lock()
			sawAnswer := ts.sawAssistantAfterTool
			ts.mu.Unlock()
			wantQuiet := agyOutOfTurnNoAnswerSettleDelay
			if sawAnswer {
				wantQuiet = agyOutOfTurnPostAnswerSettleDelay
			}
			last := time.Unix(0, ts.lastActivityNano.Load())
			if elapsed := time.Since(last); elapsed < wantQuiet {
				resetTimer(wantQuiet - elapsed)
				continue
			}

			if busy, known := inspectAntigravityConversationBusyFn(ts.dbPath, ts.preStepIdx); known && busy {
				if timeout := agyPromptInactivityTimeout; timeout > 0 && time.Since(last) >= timeout {
					ts.inactivityTimedOut.Store(true)
					if client != nil {
						_ = client.SessionCancel(ts.threadID)
					}
					finishCh := d.beginAntigravityTurnFinish(ts)
					d.completeAntigravityTurn(ts, agyPromptResult{}, errors.New("inactivity timeout"), false, finishCh)
					return
				}
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}

			if client != nil {
				client.FlushNotifs()
			}
			if ts.hasOpenForegroundTools() || d.svc.WaitsOnUser(ts.sessionID) {
				resetTimer(nextDelay())
				continue
			}
			if time.Since(time.Unix(0, ts.lastActivityNano.Load())) < wantQuiet {
				resetTimer(nextDelay())
				continue
			}
			promptRes := agyPromptResult{StopReason: "end_turn"}
			var promptErr error
			if client != nil {
				if resumePrompt, ok := d.prepareAntigravityAutoResume(outCtx, ts, "end_turn"); ok {
					promptRes, promptErr = client.SessionPrompt(outCtx, ts.threadID, []map[string]any{{"type": "text", "text": resumePrompt}})
					client.FlushNotifs()
				}
			}
			finishCh := d.beginAntigravityTurnFinish(ts)
			d.completeAntigravityTurn(ts, promptRes, promptErr, false, finishCh)
			return
		}
	}
}

func (d *Driver) ensureAntigravityOutOfTurnState(threadID string) *agyActiveTurnState {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return nil
	}
	if d.svc.Closed() {
		return nil
	}

	// Fast path: check existing active turn or loading/suppression fence.
	d.agy.rt.mu.Lock()
	if existing := d.agy.rt.activeTurns[tid]; existing != nil {
		readyCh := existing.readyCh
		d.agy.rt.mu.Unlock()
		if readyCh != nil {
			<-readyCh
		}
		return existing
	}
	if d.agy.rt.loadingSessions[tid] > 0 {
		d.agy.rt.mu.Unlock()
		return nil
	}
	if meta, ok := d.agy.rt.loadedSessions[tid]; ok && time.Now().Before(meta.suppressOutOfTurnUntil) {
		d.agy.rt.mu.Unlock()
		return nil
	}
	client := d.antigravityClientForThreadLocked(tid)
	d.agy.rt.mu.Unlock()
	if client == nil {
		return nil
	}

	sess, proj, ok := d.svc.Store().FindSessionByThreadID(tid)
	if !ok || sess.ResourcePaused() {
		return nil
	}
	if d.svc.HasActiveOrStartingTurn(sess.ID) {
		return nil
	}

	dbPath := ""
	preStepIdx := int64(-1)
	d.agy.rt.mu.Lock()
	if meta, ok := d.agy.rt.loadedSessions[tid]; ok && meta.lastKnownStepIdx >= 0 {
		preStepIdx = meta.lastKnownStepIdx
	}
	d.agy.rt.mu.Unlock()
	if client.spec.ACPDir != "" && isSafeAntigravityThreadID(tid) {
		dbPath = filepath.Join(client.spec.ACPDir, "conversations", tid+".db")
		if preStepIdx < 0 {
			if idx, idxErr := InspectAntigravityMaxStepIndex(dbPath); idxErr == nil {
				preStepIdx = idx
			}
		}
	}

	turnID := agentsvc.NewEntityID("turn")
	nowMs := time.Now().UnixMilli()
	outCtx, outCancel := context.WithCancel(context.Background())
	readyCh := make(chan struct{})
	ts := &agyActiveTurnState{
		client:            client,
		sessionID:         sess.ID,
		threadID:          tid,
		turnID:            turnID,
		projectRoot:       proj.RootPath,
		startedAtMs:       nowMs,
		preStepIdx:        preStepIdx,
		agyTurnUsageState: agyTurnUsageState{lastUsageStepIdx: preStepIdx},
		dbPath:            dbPath,
		toolIdxByID:       make(map[string]int),
		editPatchCache:    make(map[string]agyCachedEditDiff),
		doneCh:            make(chan struct{}),
		readyCh:           readyCh,
		agyOutOfTurnState: agyOutOfTurnState{
			isOutOfTurn:       true,
			outOfTurnSignalCh: make(chan struct{}, 1),
			outOfTurnFinishCh: make(chan string, 1),
		},
		cancelPrompt: func() {
			_ = client.SessionCancel(tid)
			outCancel()
		},
	}
	ts.touchActivity()

	d.agy.rt.mu.Lock()
	if existing := d.agy.rt.activeTurns[tid]; existing != nil {
		exReady := existing.readyCh
		d.agy.rt.mu.Unlock()
		outCancel()
		if exReady != nil {
			<-exReady
		}
		return existing
	}
	if d.agy.rt.loadingSessions[tid] > 0 || d.antigravityClientForThreadLocked(tid) != client {
		d.agy.rt.mu.Unlock()
		outCancel()
		return nil
	}
	if meta, ok := d.agy.rt.loadedSessions[tid]; ok && time.Now().Before(meta.suppressOutOfTurnUntil) {
		d.agy.rt.mu.Unlock()
		outCancel()
		return nil
	}
	if d.agy.rt.activeTurns == nil {
		d.agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	d.agy.rt.activeTurns[tid] = ts
	if meta, ok := d.agy.rt.loadedSessions[tid]; ok && (meta.pendingWakeupSessionID != "" || !meta.pendingWakeupUntil.IsZero()) {
		meta.clearPendingWakeup()
		d.agy.rt.loadedSessions[tid] = meta
	}
	d.agy.rt.mu.Unlock()

	turnStartedAt := d.svc.ResolveTurnStartedAt(sess.ID, true, nowMs)
	ts.outOfTurnSlotEpoch = d.svc.MarkTurnSlotActive(sess.ID)
	d.svc.StartOutOfTurnRuntime(sess.ID, turnID)
	d.svc.ClearHeldTurnCompletion(sess.ID)

	if _, snap, uErr := d.svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
	}); uErr == nil {
		d.svc.NotifyIndexChanged(d.svc.WithPendingCounts(snap))
	}

	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  tid,
		TurnID:    turnID,
		Status:    "inProgress",
	})
	close(readyCh)

	d.svc.DiagEvent("antigravity", "turn.out_of_turn_started", map[string]any{
		"session_id": sess.ID,
		"thread_id":  tid,
		"turn_id":    turnID,
	})

	go d.runAntigravityOutOfTurnMonitor(outCtx, outCancel, client, ts)
	return ts
}

func (d *Driver) updatePersistedAntigravityTurnItem(sessionID, turnID string, updated agentproto.TurnItem) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(turnID) == "" || strings.TrimSpace(updated.ID) == "" {
		return
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sessionID)
	changed := false
	for i := range hist.Turns {
		if hist.Turns[i].TurnID != turnID {
			continue
		}
		for j := range hist.Turns[i].Items {
			if hist.Turns[i].Items[j].ID == updated.ID {
				hist.Turns[i].Items[j] = agentsvc.CloneTurnItem(updated)
				changed = true
				break
			}
		}
		break
	}
	if changed {
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sessionID, hist)
	}
}
