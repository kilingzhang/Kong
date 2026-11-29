//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/redact"
	"kong/internal/usagesvc"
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
	inspectedOutcome   *usagesvc.AntigravityTurnErrorOutcome
}

func (s *Service) classifyAntigravityTurnOutcome(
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
	s.agy.rt.mu.Lock()
	runtimeClosing := s.agy.rt.closing
	s.agy.rt.mu.Unlock()
	var rpcErr *agyRPCError
	res.restartInterrupted = runtimeClosing && promptErr != nil && !errors.As(promptErr, &rpcErr) &&
		!res.inactivityTimedOut && !ts.cancelRequested.Load()

	switch {
	case res.restartInterrupted:
		res.turnStatus = "interrupted"
		res.promptErr = context.Canceled
	case res.inactivityTimedOut:
		res.turnStatus = "failed"
		res.sessionStatus = "error"
		if _, customReason, ok := s.stallMonitor.consumeTimeoutReason(ts.sessionID, ts.turnID); ok && customReason != "" {
			res.errMsg = customReason
		} else {
			res.errMsg = fmt.Sprintf("Antigravity turn timed out after %v of inactivity.", agyPromptInactivityTimeout)
		}
	case promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled):
		res.turnStatus = "interrupted"
		res.sessionStatus = "interrupted"
	case promptErr != nil:
		res.turnStatus = "failed"
		res.sessionStatus = "error"
		res.errMsg = promptErr.Error()
		if isAntigravityAuthRequiredError(promptErr) {
			s.agy.rt.mu.Lock()
			cacheToRemove := s.clearAntigravityAccountMetadataLocked()
			s.agy.auth.lastErr = res.errMsg
			s.agy.rt.mu.Unlock()
			if cacheToRemove != "" {
				_ = os.Remove(cacheToRemove)
			}
			s.maybeBroadcastAntigravityStatus(context.Background())
		} else if isAntigravitySessionNotFoundError(promptErr) && ts.threadID != "" {
			s.agy.rt.mu.Lock()
			if meta, ok := s.agy.rt.loadedSessions[ts.threadID]; ok && (meta.client == ts.client || meta.client == nil) {
				delete(s.agy.rt.loadedSessions, ts.threadID)
			}
			s.agy.rt.mu.Unlock()
		}
	default:
		if !superseded {
			var outcome *usagesvc.AntigravityTurnErrorOutcome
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

func (s *Service) recordAntigravityTurnDetachedAndWakeup(args agyDetachedTurnRecordArgs) bool {
	ts := args.ts
	latestStepIdx := int64(-1)
	if ts.dbPath != "" {
		if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(ts.dbPath); idxErr == nil && idx >= 0 {
			latestStepIdx = idx
		}
	}

	var tailRefs []*agyDetachedToolRef
	var subagentWatchRefs []*agyDetachedToolRef
	armedEarlyWakeup := false
	s.agy.rt.mu.Lock()
	if len(args.detachedRefs) > 0 {
		if s.agy.rt.detachedTools == nil {
			s.agy.rt.detachedTools = make(map[string]map[string]*agyDetachedToolRef)
		}
		byTool := s.agy.rt.detachedTools[ts.threadID]
		if byTool == nil {
			byTool = make(map[string]*agyDetachedToolRef, len(args.detachedRefs))
			s.agy.rt.detachedTools[ts.threadID] = byTool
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
		s.recordAntigravitySettledToolsLocked(ts.threadID, args.settledToolIDs)
	}
	if latestStepIdx >= 0 || (!args.superseded && args.turnStatus == "completed" && len(args.detachedRefs) == 0 && args.convBusy && ts.dbPath != "" && agyOutOfTurnWakeupGrace > 0) {
		if s.agy.rt.loadedSessions == nil {
			s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
		}
		meta, hasMeta := s.agy.rt.loadedSessions[ts.threadID]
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
		s.agy.rt.loadedSessions[ts.threadID] = meta
	}
	s.agy.rt.mu.Unlock()
	for _, ptr := range tailRefs {
		s.startAntigravityDetachedLogTailer(ptr)
	}
	for _, ptr := range subagentWatchRefs {
		s.startAntigravityDetachedSubagentWatcher(ptr)
	}
	return armedEarlyWakeup
}

func (s *Service) commitAntigravityTurnMetadata(ts *agyActiveTurnState, out agyClassifiedTurnOutcome) {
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
			_, _, _ = s.store.UpdateSession(ts.sessionID, func(st *agentproto.Session) {
				if st.SideChat != nil && strings.TrimSpace(st.SideChat.ContextDigest) != "" {
					st.SideChat.ContextDelivered = false
				}
			})
		}
	}
	if out.turnStatus == "completed" && !ts.isOutOfTurn {
		s.agy.rt.mu.Lock()
		if meta, ok := s.agy.rt.loadedSessions[ts.threadID]; ok {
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
			s.agy.rt.loadedSessions[ts.threadID] = meta
		}
		s.agy.rt.mu.Unlock()
	}
}

func (s *Service) completeAntigravityTurn(ts *agyActiveTurnState, promptRes agyPromptResult, promptErr error, superseded bool, finishCh chan struct{}) {
	var releaseFinishOnce sync.Once
	releaseFinish := func() {
		releaseFinishOnce.Do(func() {
			s.endAntigravityTurnFinish(ts.threadID, finishCh)
		})
	}
	defer releaseFinish()

	s.reconcileAntigravityTurnTokenUsage(ts, promptRes.Usage)
	resourcePaused := !s.resourceTurnAllowed(ts.sessionID, "")

	out := s.classifyAntigravityTurnOutcome(ts, promptRes, promptErr, superseded)
	turnStatus, sessionStatus, errMsg := out.turnStatus, out.sessionStatus, out.errMsg
	preserveBackground, inspectedOutcome := out.preserveBackground, out.inspectedOutcome

	detachedRefs, settledToolIDs, convBusy := s.finalizeAntigravityTurnItems(ts, promptRes, out.promptErr, preserveBackground)
	armedEarlyWakeup := s.recordAntigravityTurnDetachedAndWakeup(agyDetachedTurnRecordArgs{
		ts: ts, detachedRefs: detachedRefs, settledToolIDs: settledToolIDs,
		superseded: superseded, resourcePaused: resourcePaused, convBusy: convBusy, turnStatus: turnStatus,
	})

	s.batcher.FlushTurn(ts.sessionID, ts.turnID)
	if !out.restartInterrupted {
		s.cancelPendingRequestsForTurn(ts.sessionID, ts.turnID, "cancelled")
	}
	var elapsedMs int64
	if ts.isOutOfTurn && ts.outOfTurnSlotEpoch > 0 {
		elapsedMs = s.completeTurnRuntimeWithEpoch(ts.sessionID, ts.turnID, ts.outOfTurnSlotEpoch)
	} else {
		elapsedMs = s.completeTurnRuntime(ts.sessionID, ts.turnID)
	}

	s.commitAntigravityTurnMetadata(ts, out)

	nowMs := time.Now().UnixMilli()
	if elapsedMs <= 0 && nowMs > ts.startedAtMs {
		elapsedMs = nowMs - ts.startedAtMs
	}

	ts.mu.Lock()
	finalItems := make([]agentproto.TurnItem, len(ts.items))
	for i, it := range ts.items {
		finalItems[i] = cloneTurnItem(it)
	}
	cumDiff := strings.Join(ts.cumulativeDif, "\n")
	ts.mu.Unlock()

	persistTurn := !ts.isOutOfTurn || len(finalItems) > 0 || errMsg != ""
	var completedTurn agentproto.HydrateTurn
	if persistTurn {
		hist := s.loadLocalHistory(localHistoryNamespaceAntigravity, ts.sessionID)
		hist.ThreadID = ts.threadID
		if cumDiff != "" {
			if hist.TurnDiff != "" {
				hist.TurnDiff = truncateHeadTailUTF8Bytes(hist.TurnDiff+"\n"+cumDiff, maxTurnDiffBytes)
			} else {
				hist.TurnDiff = truncateHeadTailUTF8Bytes(cumDiff, maxTurnDiffBytes)
			}
		}
		if u := s.tokenUsageForSession(ts.sessionID); u != nil {
			hist.TokenUsage = u
		}
		completedTurn = agentproto.HydrateTurn{
			TurnID: ts.turnID, Status: turnStatus, StartedAtMs: ts.startedAtMs,
			CompletedAtMs: nowMs, DurationMs: elapsedMs, ErrorMessage: errMsg, Items: finalItems,
		}
		hist.Turns = upsertPersistedTurn(hist.Turns, completedTurn)
		sanitizeAntigravityTurnsControlComments(hist.Turns)
		s.saveLocalHistory(localHistoryNamespaceAntigravity, ts.sessionID, hist)
		if inspectedOutcome != nil && inspectedOutcome.ThreadBroken && !superseded && !resourcePaused {
			s.resetBrokenAntigravityThread(ts.sessionID, ts.threadID, ts.client, hist.Turns)
		}
	} else if inspectedOutcome != nil && inspectedOutcome.ThreadBroken && !superseded && !resourcePaused {
		hist := s.loadLocalHistory(localHistoryNamespaceAntigravity, ts.sessionID)
		s.resetBrokenAntigravityThread(ts.sessionID, ts.threadID, ts.client, hist.Turns)
	}

	sess, _, foundSess := s.store.FindSessionAny(ts.sessionID)
	hasBgWork := s.hasAntigravityBackgroundWorkForSession(ts.sessionID, time.Now())
	willDrainQueue := !out.restartInterrupted && !resourcePaused && !superseded && !hasBgWork && s.hasQueuedTurns(ts.sessionID) &&
		(turnStatus == "completed" || (turnStatus == "interrupted" && s.hasQueuedPriorityTurn(ts.sessionID)))

	var tr *activeTurnTracking
	var agyOutcome TurnOutcome
	schedHandlesPostTurn := false
	if !superseded && !out.restartInterrupted {
		tr = s.takeTurnTracking(ts.sessionID)
		agyOutcome = s.buildTurnOutcome(ts.sessionID, ts.turnID, turnStatus, errMsg, elapsedMs, tr, sess)
		if out.inactivityTimedOut {
			agyOutcome.IsTransientFault = true
		}
		if inspectedOutcome != nil {
			if inspectedOutcome.Class == "usage_limit" {
				agyOutcome.IsRateLimited = true
			}
			if inspectedOutcome.Retryable {
				agyOutcome.IsTransientFault = true
			}
		}
		if agyOutcome.AssistantText == "" {
			for _, item := range finalItems {
				if item.Kind == "assistant" && item.Text != "" {
					agyOutcome.AssistantText = item.Text
				}
			}
		}
		schedHandlesPostTurn = !resourcePaused && foundSess && !(hasBgWork && turnStatus == "completed") &&
			s.HookChain() != nil && (!allSchedulersNil(&sess) || agyOutcome.IsRateLimited || agyOutcome.IsTransientFault)
	}

	holdRunning := false
	if foundSess && !superseded && !out.restartInterrupted {
		if !(hasBgWork && preserveBackground) && !schedHandlesPostTurn {
			s.clearTurnCycleStartedAt(ts.sessionID)
		}
		if persistTurn && hasBgWork && !willDrainQueue && turnStatus != "interrupted" && !sess.IsHiddenChild() {
			s.setDeferredBackgroundUnread(ts.sessionID, ts.turnID)
		} else {
			s.clearDeferredBackgroundUnread(ts.sessionID)
		}
		holdRunning = s.beginPostTurnSettlement(turnCompletionState{
			sessionID: ts.sessionID, turnID: ts.turnID, turnStatus: turnStatus,
			terminalStatus: sessionStatus, errMsg: errMsg,
			suppressUnread: turnStatus == "interrupted" || willDrainQueue || hasBgWork || sess.IsHiddenChild(),
			skipUnread:     !persistTurn, markSideChat: persistTurn && turnStatus == "completed",
		}, willDrainQueue, schedHandlesPostTurn)
		if persistTurn && hasBgWork && !holdRunning && !s.hasBackgroundWorkForSession(ts.sessionID, time.Now()) {
			s.flushDeferredBackgroundUnread(ts.sessionID)
		}
	}
	var verURL string
	if inspectedOutcome != nil && errMsg != "" {
		verURL = kongproto.ValidateAntigravityVerificationURL(inspectedOutcome.VerificationURL)
	}
	if foundSess && !superseded && !out.restartInterrupted && sess.LastErrorActionURL != verURL {
		if _, snap, uErr := s.store.UpdateSession(ts.sessionID, func(st *agentproto.Session) {
			st.LastErrorActionURL = verURL
		}); uErr == nil {
			s.notifyIndexChanged(s.withPendingCounts(snap))
		}
	}

	var eventTurnItems []agentproto.TurnItem
	if foundSess && len(finalItems) > 0 && persistTurn {
		if trimmed, _ := trimHydrateTurnsToBudget(sess, "", []agentproto.HydrateTurn{completedTurn}, 256*1024); len(trimmed) == 1 {
			eventTurnItems = trimmed[0].Items
		}
	}

	bgState := s.backgroundTaskStateForSession(ts.sessionID)
	willContinue := holdRunning || (preserveBackground && (bgState.count > 0 || bgState.wakeupPending))
	s.emitResourceSessionEvent(agentproto.EngineAntigravity, agentproto.SessionEvent{
		Type: "turn_completed", SessionID: ts.sessionID, ThreadID: ts.threadID, TurnID: ts.turnID,
		Status: turnStatus, DurationMs: elapsedMs, CompletedAtMs: nowMs, Error: errMsg,
		VerificationURL: verURL, WillContinue: willContinue,
		BackgroundTaskCount: bgState.count, BackgroundWakeupPending: bgState.wakeupPending,
		TurnItems: eventTurnItems,
	})
	releaseFinish()
	if armedEarlyWakeup {
		s.ensureAntigravityPendingWakeupWatcher(ts.sessionID)
	}

	s.diagEvent("antigravity", "turn.completed", map[string]any{
		"session_id": ts.sessionID, "thread_id": ts.threadID, "turn_id": ts.turnID,
		"status": turnStatus, "duration_ms": elapsedMs, "items": len(finalItems),
		"out_of_turn": ts.isOutOfTurn, "detached_tools": len(detachedRefs), "error": redact.Line(errMsg),
	})

	if superseded || out.restartInterrupted {
		return
	}
	s.dispatchAntigravityPostTurn(antigravityPostTurnArgs{
		ts: ts, promptStopReason: promptRes.StopReason, turnStatus: turnStatus, finalItems: finalItems,
		agyOutcome: agyOutcome, tr: tr, resourcePaused: resourcePaused, inactivityTimedOut: out.inactivityTimedOut,
		hasBgWork: hasBgWork, schedHandlesPostTurn: schedHandlesPostTurn, willDrainQueue: willDrainQueue,
	})
}

type antigravityPostTurnArgs struct {
	ts                   *agyActiveTurnState
	promptStopReason     string
	turnStatus           string
	finalItems           []agentproto.TurnItem
	agyOutcome           TurnOutcome
	tr                   *activeTurnTracking
	resourcePaused       bool
	inactivityTimedOut   bool
	hasBgWork            bool
	schedHandlesPostTurn bool
	willDrainQueue       bool
}

func (s *Service) dispatchAntigravityPostTurn(args antigravityPostTurnArgs) {
	ts := args.ts
	if args.resourcePaused || !s.resourceTurnAllowed(ts.sessionID, "") {
		if ts.resourceDiagnosticID != "" {
			outcome := args.agyOutcome
			if args.promptStopReason != "end_turn" {
				outcome.Status = "failed"
			}
			outcome.AssistantText = resourceDiagnosticAnswer(args.finalItems)
			go s.completeResourceDiagnostic(ts.sessionID, ts.threadID, ts.resourceDiagnosticID, outcome)
		}
		return
	}

	if args.inactivityTimedOut && ts.client != nil {
		// Recycle a wedged agy child process when idle before scheduling post-turn continuations
		// (such as Goal transient-fault recovery or Failover) so the next turn starts cleanly
		// without terminating unrelated sessions sharing the same ACP process.
		s.recycleAntigravityClientIf(ts.client, ts.threadID)
	}
	if s.notifyCrossEngineSteerSettled(ts.sessionID) {
		s.invalidatePromptSuggestion(ts.sessionID)
		return
	}

	if args.hasBgWork && args.turnStatus == "completed" {
		// Finite detached background tasks are still running and will wake this session up.
		// Hold scheduler settlement and turn-cycle reset until the session truly finishes.
		return
	}
	if args.schedHandlesPostTurn {
		retryPrompt := ""
		if args.tr != nil {
			retryPrompt = args.tr.prompt
		}
		s.scheduleTurnSettled(ts.sessionID, args.agyOutcome, retryPrompt, args.willDrainQueue)
		return
	}

	if args.willDrainQueue {
		go s.drainNextQueuedTurn(ts.sessionID)
	}
}

func (s *Service) runAntigravityOutOfTurnMonitor(
	outCtx context.Context,
	outCancel context.CancelFunc,
	client *agyACPClient,
	ts *agyActiveTurnState,
) {
	defer ts.closeDone()
	defer outCancel()

	nextDelay := func() time.Duration {
		if s.pendingCountForSession(ts.sessionID) > 0 {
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
			finishCh := s.beginAntigravityTurnFinish(ts)
			switch reason {
			case "superseded":
				s.completeAntigravityTurn(ts, agyPromptResult{StopReason: "end_turn"}, nil, true, finishCh)
			case "interrupted":
				s.completeAntigravityTurn(ts, agyPromptResult{StopReason: "cancelled"}, context.Canceled, false, finishCh)
			default:
				s.completeAntigravityTurn(ts, agyPromptResult{}, errors.New("antigravity ACP connection closed"), false, finishCh)
			}
			return

		case <-outCtx.Done():
			finishCh := s.beginAntigravityTurnFinish(ts)
			s.completeAntigravityTurn(ts, agyPromptResult{StopReason: "cancelled"}, context.Canceled, false, finishCh)
			return

		case <-ts.outOfTurnSignalCh:
			resetTimer(nextDelay())

		case <-timer.C:
			if s.pendingCountForSession(ts.sessionID) > 0 {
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
					finishCh := s.beginAntigravityTurnFinish(ts)
					s.completeAntigravityTurn(ts, agyPromptResult{}, errors.New("inactivity timeout"), false, finishCh)
					return
				}
				resetTimer(agyOutOfTurnBusyRecheckInterval)
				continue
			}

			if client != nil {
				client.FlushNotifs()
			}
			if ts.hasOpenForegroundTools() || s.pendingCountForSession(ts.sessionID) > 0 {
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
				if resumePrompt, ok := s.prepareAntigravityAutoResume(outCtx, ts, "end_turn"); ok {
					promptRes, promptErr = client.SessionPrompt(outCtx, ts.threadID, []map[string]any{{"type": "text", "text": resumePrompt}})
					client.FlushNotifs()
				}
			}
			finishCh := s.beginAntigravityTurnFinish(ts)
			s.completeAntigravityTurn(ts, promptRes, promptErr, false, finishCh)
			return
		}
	}
}

func (s *Service) ensureAntigravityOutOfTurnState(threadID string) *agyActiveTurnState {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return nil
	}
	if s.closed.Load() {
		return nil
	}

	// Fast path: check existing active turn or loading/suppression fence.
	s.agy.rt.mu.Lock()
	if existing := s.agy.rt.activeTurns[tid]; existing != nil {
		readyCh := existing.readyCh
		s.agy.rt.mu.Unlock()
		if readyCh != nil {
			<-readyCh
		}
		return existing
	}
	if s.agy.rt.loadingSessions[tid] > 0 {
		s.agy.rt.mu.Unlock()
		return nil
	}
	if meta, ok := s.agy.rt.loadedSessions[tid]; ok && time.Now().Before(meta.suppressOutOfTurnUntil) {
		s.agy.rt.mu.Unlock()
		return nil
	}
	client := s.antigravityClientForThreadLocked(tid)
	s.agy.rt.mu.Unlock()
	if client == nil {
		return nil
	}

	sess, proj, ok := s.store.FindSessionByThreadID(tid)
	if !ok || sess.ResourcePaused() {
		return nil
	}
	if s.hasActiveOrStartingTurn(sess.ID) {
		return nil
	}

	dbPath := ""
	preStepIdx := int64(-1)
	s.agy.rt.mu.Lock()
	if meta, ok := s.agy.rt.loadedSessions[tid]; ok && meta.lastKnownStepIdx >= 0 {
		preStepIdx = meta.lastKnownStepIdx
	}
	s.agy.rt.mu.Unlock()
	if client.spec.ACPDir != "" && isSafeAntigravityThreadID(tid) {
		dbPath = filepath.Join(client.spec.ACPDir, "conversations", tid+".db")
		if preStepIdx < 0 {
			if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(dbPath); idxErr == nil {
				preStepIdx = idx
			}
		}
	}

	turnID := newID("turn")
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
		lastUsageStepIdx:  preStepIdx,
		dbPath:            dbPath,
		toolIdxByID:       make(map[string]int),
		editPatchCache:    make(map[string]agyCachedEditDiff),
		doneCh:            make(chan struct{}),
		readyCh:           readyCh,
		isOutOfTurn:       true,
		outOfTurnSignalCh: make(chan struct{}, 1),
		outOfTurnFinishCh: make(chan string, 1),
		cancelPrompt: func() {
			_ = client.SessionCancel(tid)
			outCancel()
		},
	}
	ts.touchActivity()

	s.agy.rt.mu.Lock()
	if existing := s.agy.rt.activeTurns[tid]; existing != nil {
		exReady := existing.readyCh
		s.agy.rt.mu.Unlock()
		outCancel()
		if exReady != nil {
			<-exReady
		}
		return existing
	}
	if s.agy.rt.loadingSessions[tid] > 0 || s.antigravityClientForThreadLocked(tid) != client {
		s.agy.rt.mu.Unlock()
		outCancel()
		return nil
	}
	if meta, ok := s.agy.rt.loadedSessions[tid]; ok && time.Now().Before(meta.suppressOutOfTurnUntil) {
		s.agy.rt.mu.Unlock()
		outCancel()
		return nil
	}
	if s.agy.rt.activeTurns == nil {
		s.agy.rt.activeTurns = make(map[string]*agyActiveTurnState)
	}
	s.agy.rt.activeTurns[tid] = ts
	if meta, ok := s.agy.rt.loadedSessions[tid]; ok && (meta.pendingWakeupSessionID != "" || !meta.pendingWakeupUntil.IsZero()) {
		meta.clearPendingWakeup()
		s.agy.rt.loadedSessions[tid] = meta
	}
	s.agy.rt.mu.Unlock()

	turnStartedAt := s.resolveTurnStartedAt(sess.ID, true, nowMs)
	ts.outOfTurnSlotEpoch = s.markTurnSlotActive(sess.ID)
	s.startOutOfTurnRuntime(sess.ID, turnID)
	s.clearHeldTurnCompletion(sess.ID)

	if _, snap, uErr := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
	}); uErr == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}

	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  tid,
		TurnID:    turnID,
		Status:    "inProgress",
	})
	close(readyCh)

	s.diagEvent("antigravity", "turn.out_of_turn_started", map[string]any{
		"session_id": sess.ID,
		"thread_id":  tid,
		"turn_id":    turnID,
	})

	go s.runAntigravityOutOfTurnMonitor(outCtx, outCancel, client, ts)
	return ts
}

func (s *Service) updatePersistedAntigravityTurnItem(sessionID, turnID string, updated agentproto.TurnItem) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(turnID) == "" || strings.TrimSpace(updated.ID) == "" {
		return
	}
	hist := s.loadLocalHistory(localHistoryNamespaceAntigravity, sessionID)
	changed := false
	for i := range hist.Turns {
		if hist.Turns[i].TurnID != turnID {
			continue
		}
		for j := range hist.Turns[i].Items {
			if hist.Turns[i].Items[j].ID == updated.ID {
				hist.Turns[i].Items[j] = cloneTurnItem(updated)
				changed = true
				break
			}
		}
		break
	}
	if changed {
		s.saveLocalHistory(localHistoryNamespaceAntigravity, sessionID, hist)
	}
}
