//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// observeOwnPlan tells the schedulers of a session's own plan or to-do list as a
// step, whatever engine wrote it.
func (s *Service) observeOwnPlan(ev agentproto.SessionEvent) {
	it := ev.Item
	if it == nil || it.Kind != "plan" || it.Source != "checklist" || ev.Type != "turn_plan_updated" && ev.Type != "item_completed" {
		return
	}
	s.observeStep(context.Background(), ev.SessionID, StepEvent{
		TurnID: firstNonEmptyString(ev.TurnID, s.activeTurn(ev.SessionID)),
		ItemID: it.ID,
		Kind:   StepKindPlan,
		Output: it.Text,
	})
}

func (s *Service) handleDriverSessionEvent(sessionID string, ev agentproto.SessionEvent) {
	ev.SessionID = sessionID
	if ev.ThreadID == "" {
		if sess, _, ok := s.store.FindSession(sessionID); ok {
			ev.ThreadID = sess.ActiveNativeThreadID()
		}
	}
	ev = s.shownEvent(ev)

	s.observeOwnPlan(ev)
	switch ev.Type {
	case "turn_started":
		if ev.TurnID != "" {
			if !s.hasActiveOrStartingTurn(sessionID) {
				s.promoteOutOfTurnDriverTurnStart(sessionID, ev.TurnID)
			} else {
				s.onNotificationTurnStarted(sessionID, ev.TurnID)
				s.setTurnTrackingID(sessionID, ev.TurnID)
			}
		}
		s.emitEvent(ev)
		return

	case "agent_delta":
		if ev.Delta != "" {
			s.sched.schedMu.Lock()
			if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
				tr.appendAssistantDelta(ev.ItemID, ev.Delta)
			}
			s.sched.schedMu.Unlock()
		}
		s.batcher.Add(ev)
		return

	case "reasoning_summary_delta", "reasoning_text_delta", "reasoning_summary_part":
		s.batcher.Add(ev)
		return

	case "plan_delta", "command_output_delta", "file_change_delta":
		s.batcher.Add(ev)
		return

	case "item_started":
		if ev.Item != nil && (itemStartsAtResponseEnd(ev.Item.Kind) || ev.Item.Kind == "subagent") {
			s.onStepToolStarted(sessionID, ev.Item.ID, time.Now())
		}
		s.emitEvent(ev)
		return

	case "turn_diff_updated":
		s.turnRT.runtimeMu.Lock()
		s.turnRT.turnDiffBySession[sessionID] = ev.Text
		s.turnRT.runtimeMu.Unlock()
		s.emitEvent(ev)
		return

	case "token_usage_updated":
		ev = s.applyDriverTokenUsageUpdate(sessionID, ev)
		s.emitEvent(ev)
		return

	case "error":
		if strings.TrimSpace(ev.Error) != "" {
			isRL, isTrans := classifyFaultError(ev.Error)
			s.sched.schedMu.Lock()
			if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
				if ev.WillRetry {
					tr.lastRetryError = ev.Error
				} else {
					tr.lastError = ev.Error
					tr.lastRetryError = ""
				}
				if isRL {
					tr.isRateLimited = true
				}
				if isTrans || ev.WillRetry {
					tr.isTransientFault = true
				}
			}
			s.sched.schedMu.Unlock()
		}
		s.emitEvent(ev)
		return

	case "item_completed":
		if ev.Item != nil {
			if ev.Item.Kind == "user" {
				raw := strings.TrimSpace(ev.Item.Text)
				cleaned := agentproto.StripHandoffContext(ev.Item.Text)
				if sess, _, ok := s.store.FindSession(sessionID); ok {
					cleaned = agentproto.StripConversationContext(ev.Item.Text, sess)
				}
				if strings.HasPrefix(raw, schedulerContextOpenTag) &&
					strings.TrimSpace(cleaned) == "" &&
					len(ev.Item.Media) == 0 &&
					len(ev.Item.Attachments) == 0 &&
					len(ev.Item.Skills) == 0 &&
					len(ev.Item.Mentions) == 0 {
					return
				}
				itemCopy := cloneTurnItem(*ev.Item)
				itemCopy.Text = cleaned
				ev.Item = &itemCopy
				ev.Text = cleaned
			}
			if (ev.Item.Kind == "assistant" || ev.Item.Kind == "commentary") && ev.Item.Text != "" {
				s.sched.schedMu.Lock()
				if tr := s.sched.turnTrackBySess[sessionID]; tr != nil && tr.assistantText.Len() == 0 {
					tr.assistantText.WriteString(ev.Item.Text)
				}
				s.sched.schedMu.Unlock()
			}
			s.dropRestrictedAnswerText(sessionID, *ev.Item)
			if ev.Item.Kind == "compaction" && strings.EqualFold(strings.TrimSpace(ev.Item.Status), "completed") {
				s.observeStep(context.Background(), sessionID, StepEvent{
					TurnID: firstNonEmptyString(ev.TurnID, s.activeTurn(sessionID)),
					ItemID: ev.Item.ID,
					Kind:   StepKindCompaction,
				})
			}
			if itemStartsAtResponseEnd(ev.Item.Kind) || ev.Item.Kind == "subagent" {
				s.onStepToolCompleted(sessionID, ev.Item.ID, time.Now())
			}
		}
		s.emitEvent(ev)
		return

	case "background_tasks_changed":
		bgIdle := ev.BackgroundTaskCount <= 0 && !ev.BackgroundWakeupPending &&
			!s.hasActiveOrStartingTurn(sessionID) && !s.hasHeldTurnCompletion(sessionID) &&
			!s.hasBackgroundWorkForSession(sessionID, time.Now())
		if bgIdle {
			s.clearTurnCycleStartedAt(sessionID)
			if s.hasQueuedTurns(sessionID) {
				s.clearDeferredBackgroundUnread(sessionID)
				s.notifyBackgroundWorkChanged()
				go s.drainNextQueuedTurn(sessionID)
				return
			}
			if s.flushDeferredBackgroundUnread(sessionID) {
				s.triggerSessionWakeOnDone(sessionID, "completed", "")
				return
			}
			s.triggerSessionWakeOnDone(sessionID, "completed", "")
		}
		s.notifyBackgroundWorkChanged()
		return

	case "prompt_suggestion":
		if s.recordDriverPromptSuggestion(sessionID, ev.TurnID, ev.Text) {
			ev.Text = strings.TrimSpace(ev.Text)
			ev.TurnID = strings.TrimSpace(ev.TurnID)
			s.emitEvent(ev)
		}
		return

	case "subagent_updated":
		if ev.Item != nil && ev.Item.ID != "" {
			s.persistUpdatedSubagentTurnItem(sessionID, ev.TurnID, *ev.Item)
		}
		s.emitEvent(ev)
		return

	case "turn_completed":
		s.finishDriverTurn(sessionID, ev)
		return

	default:
		s.emitEvent(ev)
	}
}

// dropRestrictedAnswerText removes the text an answer streamed before the provider's safety
// moderation restricted it, so turn outcomes, digests, hooks and wakes never receive that text.
func (s *Service) dropRestrictedAnswerText(sessionID string, item agentproto.TurnItem) {
	if !agentproto.IsRestrictedAnswer(item) {
		return
	}
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.dropAssistantItemText(item.ID)
	}
}

// promoteOutOfTurnDriverTurnStart promotes an autonomous wakeup turn started directly by a
// persistent ProviderSession (e.g. Claude Code waking up after a background task or scheduled
// wakeup completes) into full running session state so Index, Hydrate, Stop, Steer, and local
// history persistence stay synchronized.
func (s *Service) promoteOutOfTurnDriverTurnStart(sessionID, turnID string) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.ResourcePaused() {
		s.onNotificationTurnStarted(sessionID, turnID)
		s.setTurnTrackingID(sessionID, turnID)
		return
	}
	nowMs := time.Now().UnixMilli()
	turnStartedAt := s.resolveTurnStartedAt(sessionID, true, nowMs)
	s.markTurnSlotActive(sessionID)
	s.startOutOfTurnRuntime(sessionID, turnID)
	s.clearHeldTurnCompletion(sessionID)
	s.beginTurnTracking(sessionID, "", sess.EffectiveUserSelection(), true, false)
	s.setTurnTrackingID(sessionID, turnID)
	s.setTurnTrackingUserInput(sessionID, nil, nil, nil, nil, turnStartedAt)
	if _, snap, uErr := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		st.Status = "running"
		st.InterruptedByRestart = false
		st.AwaitingInput = false
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.ClearErrorState()
	}); uErr == nil {
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) finishDriverTurn(sessionID string, ev agentproto.SessionEvent) {
	s.batcher.FlushTurn(sessionID, ev.TurnID)
	s.cancelPendingRequestsForTurn(sessionID, ev.TurnID, "cancelled")
	// Claim a pending stall timeout before completeTurnRuntime closes the turn-ended
	// channel. Otherwise the stall monitor's fallback can consume the reason first and
	// this interrupted completion then overwrites the auto-stop error with "interrupted".
	stallKind, stallReason, stallTimedOut := s.stallMonitor.consumeTimeoutReason(sessionID, ev.TurnID)
	elapsedMs := s.completeTurnRuntime(sessionID, ev.TurnID)
	durMs := ev.DurationMs
	if durMs <= 0 {
		durMs = elapsedMs
	}

	status := strings.ToLower(strings.TrimSpace(ev.Status))
	if status == "" {
		if strings.TrimSpace(ev.Error) != "" {
			status = "failed"
		} else {
			status = "completed"
		}
	}
	nextStatus := "idle"
	switch status {
	case "failed", "error":
		status = "failed"
		nextStatus = "error"
	case "interrupted", "cancelled":
		status = "interrupted"
		nextStatus = "interrupted"
	default:
		status = "completed"
		nextStatus = "idle"
	}

	errMsg := strings.TrimSpace(ev.Error)
	tr := s.takeTurnTrackingForCompletion(sessionID, ev.TurnID)
	if stallTimedOut {
		status = "failed"
		nextStatus = "error"
		errMsg = stallReason
		if tr == nil {
			tr = &activeTurnTracking{}
		}
		if stallKind == agentproto.StallKindChannelSilent {
			tr.isTransientFault = true
		}
	}
	if errMsg == "" && tr != nil {
		if tr.lastError != "" && status != "completed" {
			errMsg = strings.TrimSpace(tr.lastError)
		} else if status == "failed" {
			errMsg = strings.TrimSpace(tr.lastRetryError)
		}
	}

	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}
	bgState := s.backgroundTaskStateForSession(sessionID)
	hasBgWork := status == "completed" && (bgState.Count > 0 || bgState.WakeupPending)
	resourcePaused := !s.resourceTurnAllowed(sessionID, "")
	willDrainQueue := (!sess.IsSubagent() || !sess.IsProviderNativeSubagent()) &&
		!hasBgWork && !resourcePaused && s.hasQueuedTurns(sessionID) &&
		(status == "completed" || (status == "interrupted" && s.hasQueuedPriorityTurn(sessionID)))

	outcome := s.buildTurnOutcome(sessionID, ev.TurnID, status, errMsg, durMs, tr, sess)
	outcome.AssistantItemText = agentproto.FinalAssistantReply(ev.TurnItems)
	if stallTimedOut {
		outcome.stoppedBy = stallKind
	}
	if outcome.AssistantText == "" {
		for _, item := range ev.TurnItems {
			if item.Kind == "assistant" && item.Text != "" {
				outcome.AssistantText = item.Text
			}
		}
	}
	promptToRetry := ""
	if tr != nil {
		promptToRetry = tr.prompt
	}
	errClass := ClassifyErrorClass(errMsg)
	if errClass == "usage_limit" && strings.TrimSpace(ev.ResetAt) == "" {
		resolveCtx, resolveCancel := context.WithTimeout(s.SchedulerContext(), usageLimitResolveTimeout)
		effective := sess.EffectiveUserSelection()
		ev.ResetAt = s.ResolveUsageLimitResetAt(resolveCtx, agentproto.EngineForProfile(effective), effective.ProviderInstanceID, effective.Model)
		resolveCancel()
	}
	ev.ErrorClass = errClass
	ev.Status = status
	ev.DurationMs = durMs
	ev.Error = errMsg
	ev.BackgroundTaskCount = bgState.Count
	ev.BackgroundWakeupPending = bgState.WakeupPending
	s.pruneLiveStreamTurnItems(sessionID, ev.TurnID, status, ev.PromptDropped, ev.DiscardSteerIDs, ev.DiscardItemIDs)
	// Persist the completed turn before marking the session idle so callers
	// observing Status=="idle" immediately see the turn in HydrateSession.
	s.persistProviderTurnSnapshot(sessionID, sess, ev, tr)
	outcome.TurnItems = s.completedTurnItems(sessionID, ev.TurnID, ev.TurnItems)
	schedHandlesPostTurn := !resourcePaused && !hasBgWork && s.NeedsPostTurnSettlement(&sess, outcome, willDrainQueue)
	if !hasBgWork && !schedHandlesPostTurn {
		s.clearTurnCycleStartedAt(sessionID)
	}
	reportOwnsUnread := BotReportOwnsUnread(sess, outcome.Origin)
	if hasBgWork && !willDrainQueue && status != "interrupted" && !sess.IsHiddenChild() && !reportOwnsUnread {
		s.setDeferredBackgroundUnread(sessionID, ev.TurnID)
	} else {
		s.clearDeferredBackgroundUnread(sessionID)
	}
	holdRunning := s.beginPostTurnSettlement(turnCompletionState{
		sessionID:      sessionID,
		turnID:         ev.TurnID,
		turnStatus:     status,
		terminalStatus: nextStatus,
		errMsg:         errMsg,
		errClass:       errClass,
		errResetAt:     strings.TrimSpace(ev.ResetAt),
		errActionURL:   strings.TrimSpace(ev.VerificationURL),
		suppressUnread: status == "interrupted" || willDrainQueue || hasBgWork || sess.IsHiddenChild(),
		skipUnread:     reportOwnsUnread,
		markSideChat:   status == "completed",
	}, willDrainQueue, schedHandlesPostTurn)
	if hasBgWork && !holdRunning && !s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		s.flushDeferredBackgroundUnread(sessionID)
	}

	var resourceAnswer string
	if (resourcePaused || !s.resourceTurnAllowed(sessionID, "")) && tr != nil && tr.resourceDiagnosticID != "" {
		resourceAnswer = resourceDiagnosticAnswer(ev.TurnItems)
		if resourceAnswer == "" {
			resourceAnswer = s.liveResourceDiagnosticAnswer(sessionID, ev.TurnID)
		}
	}
	ev.WillContinue = holdRunning || hasBgWork
	s.emitEvent(ev)
	s.noteTurnWork(sess, ev.TurnID, outcome.TurnItems)
	if resourcePaused || !s.resourceTurnAllowed(sessionID, "") {
		if tr != nil && tr.resourceDiagnosticID != "" {
			outcome.Status = status
			outcome.AssistantText = resourceAnswer
			go s.completeResourceDiagnostic(sessionID, ev.ThreadID, tr.resourceDiagnosticID, outcome)
		}
		return
	}
	if sess.IsSubagent() {
		s.handleChildTurnCompleted(sess, status, ev.TurnItems, errMsg)
	}
	if s.notifyCrossEngineSteerSettled(sessionID, status) {
		s.invalidatePromptSuggestion(sessionID)
		return
	}
	if strings.EqualFold(strings.TrimSpace(status), "completed") {
		s.NotifyDriverTurnSettled(sess)
	}

	if hasBgWork || status != "completed" || willDrainQueue || sess.IsSubagent() {
		s.invalidatePromptSuggestion(sessionID)
	} else if !schedHandlesPostTurn {
		s.emitPendingDriverPromptSuggestion(sessionID, ev.TurnID, ev.ThreadID)
	}
	if hasBgWork {
		return
	}
	s.scheduleTurnSettled(sessionID, outcome, promptToRetry, willDrainQueue)
}

func (s *Service) buildTurnOutcome(
	sessionID, turnID, status, errMsg string,
	durMs int64,
	tr *activeTurnTracking,
	sess agentproto.Session,
) TurnOutcome {
	diff, cmds, files := s.SessionDiffAndCommands(sessionID)
	outcome := TurnOutcome{
		TurnID:               turnID,
		Status:               status,
		UnifiedDiff:          diff,
		TouchedFiles:         files,
		RecentCommands:       cmds,
		DurationMs:           durMs,
		ActiveProfile:        sess.EffectiveUserSelection(),
		DelegatedWakePending: s.sessionHasDelegatedWake(sessionID),
		ErrorText:            errMsg,
	}
	if tr != nil {
		if tr.isScheduledOverride &&
			(strings.TrimSpace(tr.activeProfile.Driver) != "" || strings.TrimSpace(tr.activeProfile.ID) != "") {
			outcome.ActiveProfile = tr.activeProfile.Clone()
		}
		if strings.HasPrefix(strings.TrimSpace(agentproto.StripConversationContext(tr.prompt, sess)), "/") {
			outcome.SkipMissingReplyContinue = true
		}
		outcome.AssistantText = shown(s, sessionID, tr.assistantText.String())
		outcome.Origin, outcome.Refs = tr.direction.origin, tr.direction.refs
		if tr.direction.userSteered {
			outcome.steeredBy = TurnOriginUser
		}
		outcome.TokensUsed = tr.tokensUsed
		outcome.Use = tr.use.total(s.sessionTokenUsage(sessionID))
		if outcome.TokensUsed > 0 { // a turn that reported nothing leaves an older size behind
			usage, _ := s.sessionTokenUsage(sessionID)
			outcome.ContextTokens = snapshotContextUsedTokens(usage)
		}
		outcome.ControlSignal = tr.controlSignal
		outcome.ControlPayload = tr.controlPayload
		outcome.GoalCompleted = tr.goalCompleted
		outcome.IsRateLimited = tr.isRateLimited
		outcome.IsTransientFault = tr.isTransientFault
		if outcome.DurationMs <= 0 && !tr.startedAt.IsZero() {
			outcome.DurationMs = time.Since(tr.startedAt).Milliseconds()
		}
	}
	if status == "failed" && errMsg != "" {
		isRL, isTrans := classifyFaultError(errMsg)
		if isRL {
			outcome.IsRateLimited = true
		}
		if isTrans {
			outcome.IsTransientFault = true
		}
	}
	return outcome
}

func (s *Service) scheduleTurnSettled(sessionID string, outcome TurnOutcome, retryPrompt string, willDrainQueue bool) {
	if s.closed.Load() {
		return
	}

	settledEpoch := s.sessionTurnEpoch(sessionID)
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		s.runTurnSettled(sessionID, settledEpoch, outcome, retryPrompt, willDrainQueue)
		// The session may have been settled while the turn still ran.
		if sess, _, ok := s.store.FindSession(sessionID); ok {
			s.giveBackSettled([]agentproto.Session{sess})
		}
	}()
}

func (s *Service) runTurnSettled(sessionID string, settledEpoch uint64, outcome TurnOutcome, retryPrompt string, willDrainQueue bool) {
	// Reports and usage are recorded for every settled bot turn, even when a
	// newer turn already started and the continuation hooks below are skipped.
	s.handleBotTurnSettled(sessionID, outcome)
	s.issueTurnSettled(sessionID, outcome, willDrainQueue)
	ctx := s.sched.schedCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
		return
	}
	// If a newer turn has already started on sessionID (e.g., via a room's WakeSession
	// or an explicit user turn), skip stale settlement hooks to avoid duplicate overlapping turns.
	if s.sessionTurnEpoch(sessionID) != settledEpoch || s.isTurnActive(sessionID) {
		return
	}

	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		s.clearHeldTurnCompletion(sessionID)
		return
	}
	if sess.ResourcePaused() {
		s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
		return
	}
	// Zero overhead on default single-model direct chat unless P1 fault recovery applies.
	if hc := s.HookChain(); hc != nil && (!allSchedulersNil(&sess) || outcome.IsRateLimited || outcome.IsTransientFault) {
		handled, updatedDrain := s.runSettledHookContinuation(ctx, hc, sess, settledEpoch, outcome, retryPrompt, willDrainQueue)
		if handled {
			return
		}
		willDrainQueue = updatedDrain
	}
	// A message that came while the turn was settling was queued, because the
	// session still counted as running. It goes next.
	willDrainQueue = willDrainQueue || outcome.completed() && s.hasQueuedTurns(sessionID)
	if !outcome.completed() || turnHasUserVisibleReply(outcome) {
		s.resetMissingReplyContinues(sessionID)
	} else if s.tryRunMissingReplyContinue(ctx, sess, settledEpoch, outcome, willDrainQueue) {
		return
	}

	restoreItems := s.takePendingContextRestoreItems(sessionID)
	if s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
		s.clearTurnCycleStartedAt(sessionID)
		if s.hasPendingDaemonRecycle() {
			_ = s.maybeRecycleDeferredDaemon()
		}
		latestSess, _, found := s.store.FindSession(sessionID)
		if found {
			sess = latestSess
		}
		threadID := sess.ActiveNativeThreadID()
		if !sess.IsSubagent() && (outcome.completed() || outcome.Status == "failed") && outcome.TurnID != "" && !willDrainQueue {
			s.sched.triage.updateTurnTriageOnSettled(sess, settledEpoch, outcome)
		}
		if !sess.IsSubagent() && outcome.completed() && outcome.TurnID != "" {
			nativeTitleSample := s.maybeGenerateSessionTitle(sess, threadID, outcome.TurnID, outcome, willDrainQueue)
			if willDrainQueue && ctx.Err() == nil && s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
				s.invalidatePromptSuggestion(sessionID)
				if len(restoreItems) > 0 {
					s.restoreCompactedDeveloperContext(sessionID, threadID, restoreItems)
				}
				s.drainNextQueuedTurn(sessionID)
				return
			}
			if s.releaseSettledTurn(sessionID, threadID, settledEpoch, outcome, restoreItems) {
				return
			}
			if !willDrainQueue {
				driverSuggested := s.emitPendingDriverPromptSuggestion(sessionID, outcome.TurnID, threadID) ||
					s.driverPromptSuggestionForTurn(sessionID, outcome.TurnID)
				s.maybeSamplePromptSuggestion(sess, threadID, outcome.TurnID, outcome, nativeTitleSample, driverSuggested)
			}
			return
		}
		if willDrainQueue && ctx.Err() == nil && s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
			if len(restoreItems) > 0 {
				s.restoreCompactedDeveloperContext(sessionID, threadID, restoreItems)
			}
			s.drainNextQueuedTurn(sessionID)
			return
		}
		s.invalidatePromptSuggestion(sessionID)
		s.releaseSettledTurn(sessionID, threadID, settledEpoch, outcome, restoreItems)
		return
	}
	if willDrainQueue && ctx.Err() == nil && s.sessionTurnEpoch(sessionID) == settledEpoch && !s.isTurnActive(sessionID) {
		if len(restoreItems) > 0 {
			s.restoreCompactedDeveloperContext(sessionID, sess.ActiveNativeThreadID(), restoreItems)
		}
		s.drainNextQueuedTurn(sessionID)
		return
	}
	if len(restoreItems) > 0 {
		go s.restoreCompactedDeveloperContext(sessionID, sess.ActiveNativeThreadID(), restoreItems)
	}
	s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
	s.triggerSessionWakeOnDone(sessionID, outcome.Status, outcome.lastMessage())
}

// releaseSettledTurn makes the session idle after a turn. A message queued
// just before that found the session still running, so the queue is looked at
// once more; it reports whether such a message now starts the next turn.
func (s *Service) releaseSettledTurn(sessionID, threadID string, epoch uint64, outcome TurnOutcome, restore []json.RawMessage) bool {
	s.releaseHeldTurnCompletion(sessionID, epoch, true, "", "")
	if outcome.completed() && s.hasQueuedTurns(sessionID) {
		if len(restore) > 0 {
			s.restoreCompactedDeveloperContext(sessionID, threadID, restore)
		}
		s.drainNextQueuedTurn(sessionID)
		return true
	}
	s.triggerSessionWakeOnDone(sessionID, outcome.Status, outcome.lastMessage())
	if len(restore) > 0 {
		go s.restoreCompactedDeveloperContext(sessionID, threadID, restore)
	}
	return false
}

func moduleEmitsOwnSettledEvent(module string) bool {
	switch strings.ToLower(strings.TrimSpace(module)) {
	case "goal", "orchestrator":
		return true
	default:
		return false
	}
}

func classifyFaultError(errText string) (isRateLimited bool, isTransient bool) {
	low := strings.ToLower(strings.TrimSpace(errText))
	if low == "" {
		return false, false
	}
	rateTokens := []string{"429", "rate limit", "rate_limit", "ratelimit", "too many requests", "quota exceeded", "usage limit"}
	for _, tok := range rateTokens {
		if strings.Contains(low, tok) {
			return true, false
		}
	}
	transientTokens := []string{"502", "503", "504", "overloaded", "temporarily unavailable", "service unavailable", "transient", "connection reset", "broken pipe", "stream was interrupted", "eof"}
	for _, tok := range transientTokens {
		if strings.Contains(low, tok) {
			return false, true
		}
	}
	return false, false
}

func (s *Service) runSettledHookContinuation(
	ctx context.Context,
	hc HookChain,
	sess agentproto.Session,
	settledEpoch uint64,
	outcome TurnOutcome,
	retryPrompt string,
	willDrainQueue bool,
) (bool, bool) {
	sessionID := sess.ID
	sessCopy := agentproto.CloneSession(sess)
	action, err := hc.RunOnTurnSettled(ctx, &sessCopy, outcome)
	if err != nil {
		s.diagEvent("agent", "scheduler.settled_error", map[string]any{
			"session_id": sessionID,
			"error":      err.Error(),
		})
		return false, willDrainQueue
	}
	if action.TimelineEvent != nil && !moduleEmitsOwnSettledEvent(action.TimelineEvent.Module) {
		s.EmitSchedulerEvent(sessionID, *action.TimelineEvent)
	}
	switch action.Kind {
	case SettledContinueTurn, SettledRetryWithFailover:
		// Never starve user-queued follow-up guidance (or queued /goal commands) behind
		// a generic Goal Guard continuation: draining the user's queued turn next keeps
		// <goal_contract> active via BeforeTurnStart while honoring the user's message.
		if action.Kind == SettledContinueTurn && action.Tier == TierStopGuard && action.GuardKey == "goal" &&
			(willDrainQueue || s.hasQueuedTurns(sessionID)) {
			return false, true
		}
		nextEpoch, reserved := s.tryReserveTurnSlot(sessionID, settledEpoch, true)
		if !reserved {
			return true, willDrainQueue
		}
		nextPrompt := strings.TrimSpace(action.NextPrompt)
		if nextPrompt == "" {
			nextPrompt = strings.TrimSpace(retryPrompt)
		}
		if nextPrompt == "" {
			nextPrompt = "Continue executing the active task."
		}
		nextOpts := agentproto.TurnOptions{
			ProfileOverride: action.ProfileOverride,
			Handoff:         action.Handoff,
			AppendContext:   action.AppendContext,
			UserTurnContext: action.UserTurnContext,
			IsSchedulerTurn: true,
		}
		if _, _, startErr := s.executeScheduledOrDirectTurnWithEpoch(ctx, sessionID, nextPrompt, nextOpts, nextEpoch); startErr != nil {
			s.clearTurnCycleStartedAt(sessionID)
			s.diagEvent("agent", "scheduler.continue_failed", map[string]any{
				"session_id": sessionID,
				"kind":       string(action.Kind),
				"error":      startErr.Error(),
			})
			s.pauseActiveGoalOnKernelStop(sessionID, "Goal paused: continuation failed", startErr.Error())
			s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "error", startErr.Error())
			s.triggerSessionWakeOnDone(sessionID, "failed", startErr.Error())
		}
		return true, willDrainQueue

	case SettledDeferredToPeers:
		// A wake that came while the turn was settling, such as the room's own
		// reminder, goes next: asleep, the session would never start it.
		if willDrainQueue || outcome.completed() && s.hasQueuedTurns(sessionID) {
			return false, true
		}
		// The session sleeps at zero token cost while work it waits on, such as its room's, is in flight.
		s.clearTurnCycleStartedAt(sessionID)
		s.releaseHeldTurnCompletion(sessionID, settledEpoch, true, "", "")
		return true, willDrainQueue
	}
	return false, willDrainQueue
}

func (s *Service) hasLiveProviderSession(sessionID string) bool {
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	s.providers.providerMu.Unlock()
	return managed != nil && managed.ps != nil && managed.ps.Alive()
}

func (s *Service) closeLiveProviderSession(sessionID string) {
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	delete(s.providers.providerSessions, sessionID)
	s.providers.providerMu.Unlock()
	if managed != nil && managed.ps != nil {
		managed.markDetached()
		s.checkpointBackgroundWork(false)
		_ = managed.ps.Close()
	}
}

func (s *Service) interruptLiveProviderSession(ctx context.Context, sessionID string) (handled bool, err error) {
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	s.providers.providerMu.Unlock()
	if managed == nil || managed.ps == nil {
		return false, nil
	}
	if usesHostManagedTurnLifecycle(managed.ps) {
		s.clearDeferredBackgroundUnread(sessionID)
		return true, managed.ps.InterruptTurn(ctx, "")
	}
	s.clearDeferredBackgroundUnread(sessionID)
	turnID, queued := s.activeOrRequestInterrupt(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	if queued {
		return true, nil
	}
	if turnID == "" {
		if bgSt := providerSessionBackgroundState(managed.ps); bgSt.Count == 0 && !bgSt.WakeupPending {
			return true, nil
		}
		return true, managed.ps.InterruptTurn(ctx, "")
	}
	return true, managed.ps.InterruptTurn(ctx, turnID)
}

// steerLiveProviderSession gives a message to the running turn. held is the
// message of a bot's chat that shows already, nil for one that does not.
func (s *Service) steerLiveProviderSession(ctx context.Context, sess agentproto.Session, opts agentproto.StartTurnOptions, held *botHeld) (agentproto.Session, string, bool, bool, error) {
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sess.ID]
	var (
		ps             ProviderSession
		driverName     string
		providerInst   string
		model          string
		effort         string
		serviceTier    string
		contextWindow  string
		alwaysThinking *bool
		ultracode      bool
	)
	if managed != nil {
		ps = managed.ps
		driverName = managed.driverName
		providerInst = managed.providerInstID
		model = managed.model
		effort = managed.effort
		serviceTier = managed.serviceTier
		contextWindow = managed.contextWindow
		alwaysThinking = cloneOptionalBool(managed.alwaysThinking)
		ultracode = managed.ultracode
	}
	s.providers.providerMu.Unlock()
	if ps == nil || !ps.Alive() {
		return agentproto.Session{}, "", false, false, nil
	}
	if strings.TrimSpace(driverName) == "" {
		driverName = sess.UserSelection.Driver
	}
	if strings.TrimSpace(providerInst) == "" {
		providerInst = sess.UserSelection.ProviderInstanceID
	}
	liveProfile := agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
		Driver:             driverName,
		ProviderInstanceID: providerInst,
		Model:              model,
		Effort:             effort,
		ServiceTier:        serviceTier,
		ContextWindow:      contextWindow,
		AlwaysThinking:     cloneOptionalBool(alwaysThinking),
		Ultracode:          ultracode,
	})
	liveEngine := agentproto.EngineForProfile(liveProfile)
	target := steerTargetSelection(sess, opts)
	selectionChanged := selectionSwitchRequired(target, liveProfile, opts.ForceModel)
	expectedTurnID := s.activeTurn(sess.ID)
	hostManaged := usesHostManagedTurnLifecycle(ps)
	if !hostManaged && (sess.Status != "running" || expectedTurnID == "") {
		return agentproto.Session{}, "", false, false, nil
	}
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	cleanMedia = s.prepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	steerClientID, sentAtMs := newID("steer"), time.Now().UnixMilli()
	if held != nil {
		steerClientID, sentAtMs = held.ItemID, held.atMs
	}
	steerModel := firstNonEmptyString(opts.Model, model)
	if opts.ForceModel {
		steerModel = strings.TrimSpace(opts.Model)
	}
	req := ProviderTurnRequest{
		SessionID:       sess.ID,
		TurnIDHint:      expectedTurnID,
		ClientMessageID: steerClientID,
		Prompt:          orchestratorExecuteSteerDirective(sess, opts.Prompt),
		RawPrompt:       opts.Prompt,
		Model:           steerModel,
		ForceModel:      opts.ForceModel,
		Effort:          firstNonEmptyString(opts.ReasoningEffort, effort),
		ServiceTier:     firstNonEmptyString(opts.ServiceTier, serviceTier),
		ContextWindow:   firstNonEmptyString(opts.ContextWindow, contextWindow),
		AlwaysThinking:  firstNonNilBool(opts.AlwaysThinking, alwaysThinking),
		Ultracode:       opts.Ultracode || ultracode,
		RuntimeMode:     agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode)),
		Profile:         target,
		Attachments:     cleanAttachments,
		Media:           cleanMedia,
		Skills:          cleanSkills,
		Mentions:        cleanMentions,
		ExtraContext:    opts.ExtraContext,
		UserTurnContext: s.mcpAppModelContextNotes(sess.ID),
	}
	var notes []string
	if held != nil {
		notes = append(notes, heldNote(held))
	} else if sess.IsBotChat() {
		notes = append(notes, botSteerNote)
	}
	issueNotes := s.issueForSteer(ctx, sess, opts.Prompt, liveEngine)
	notes = append(notes, issueNotes...)
	if drv, ok := s.DriverForProfile(liveProfile); ok && CapabilitiesForDriver(drv).SupportsDeveloperInstructions {
		req.UserTurnContext = append(req.UserTurnContext, notes...)
	} else {
		req.AppendContext = notes // the other engines read no other field
	}
	turnID, steered, err := s.steerProviderTurn(ctx, ps, liveProfile, s.givenTurn(req))
	if len(issueNotes) > 0 {
		s.issueTurnBegan(sess.ID, err == nil && turnID != "")
	}
	if err != nil {
		return agentproto.Session{}, "", false, true, err
	}
	if !hostManaged && !steered && strings.TrimSpace(turnID) == "" {
		s.clearActiveTurnIfMatch(sess.ID, expectedTurnID)
		return agentproto.Session{}, "", false, false, nil
	}
	if turnID == "" {
		turnID = expectedTurnID
	}
	if selectionChanged {
		s.updateManagedSteerSelection(sess.ID, ps, target)
	}
	// A successful steer is the newest explicit execution intent. Commit it
	// even when it matches the live provider exactly, so an older cross-engine
	// PendingSelection cannot survive and hijack the next automatic turn.
	prior := sess.EffectiveUserSelection()
	if sess.IsBotChat() && sess.BotHost == "" {
		// The turn talks with less effort than the bot works with. A message
		// into it leaves the effort for working as it is.
		target.Effort = prior.Effort
	}
	s.persistSteerSelection(sess.ID, prior, target, liveEngine)
	if latest, _, ok := s.store.FindSession(sess.ID); ok {
		s.retargetQueuedTurnSelection(sess.ID, latest.EffectiveUserSelection(), latest.RuntimeMode)
		sess = latest
	}
	s.setTurnTrackingSelection(sess.ID, sess.EffectiveUserSelection())
	if hostManaged {
		if latest, _, ok := s.store.FindSession(sess.ID); ok {
			sess = latest
		}
		sess.PendingCount = s.pendingCountForSession(sess.ID)
		return sess, turnID, steered, true, nil
	}
	if steered {
		if steeredItem, ok := buildTrackedProviderUserItem(providerUserItemInput{
			turnID:      turnID,
			itemID:      steerClientID,
			sess:        sess,
			prompt:      opts.Prompt,
			attachments: cleanAttachments,
			media:       cleanMedia,
			skills:      cleanSkills,
			mentions:    cleanMentions,
			startedAtMs: sentAtMs,
			phase:       "steer",
		}); ok {
			s.appendTurnTrackingSteer(sess.ID, steeredItem)
			s.recordLastTurnUserPrompt(sess.ID, turnID, opts.Prompt, len(cleanAttachments) > 0 || len(cleanMedia) > 0, sess)
			itemCopy := cloneTurnItem(steeredItem)
			s.emitEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: sess.ID,
				ThreadID:  strings.TrimSpace(ps.NativeThreadID()),
				TurnID:    turnID,
				ItemID:    steeredItem.ID,
				Phase:     "steer",
				Text:      steeredItem.Text,
				Status:    "user",
				Item:      &itemCopy,
			})
		}
	}
	return sess, turnID, steered, true, nil
}

// closeSchedulerRuntime shuts down in-flight settled hooks, live ProviderSessions, MCPGateway,
// registered ProviderDrivers, and releases clean worktrees while preserving dirty ones.
func (s *Service) closeSchedulerRuntime() {
	if s.sched.usageLimitRecovery != nil {
		s.sched.usageLimitRecovery.stop()
	}
	if s.sched.schedCancel != nil {
		s.sched.schedCancel()
	}

	// Wait boundedly for any in-flight OnTurnSettled goroutines to exit.
	done := make(chan struct{})
	go func() {
		s.sched.schedWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}

	// Close all live ProviderSessions.
	s.providers.providerMu.Lock()
	liveSessions := make([]*managedProviderSession, 0, len(s.providers.providerSessions))
	for id, managed := range s.providers.providerSessions {
		if managed != nil {
			liveSessions = append(liveSessions, managed)
		}
		delete(s.providers.providerSessions, id)
	}
	s.providers.providerMu.Unlock()
	for _, managed := range liveSessions {
		if managed.ps != nil {
			managed.markDetached()
			_ = managed.ps.Close()
		}
	}

	// Snapshot gateway and drivers before tearing down outside locks. Worktrees
	// stay: the next start removes those nobody uses.
	s.hooks.hookMu.Lock()
	gw := s.hooks.mcpGateway
	drivers := make([]ProviderDriver, 0, len(s.hooks.drivers))
	for _, drv := range s.hooks.drivers {
		if drv != nil {
			drivers = append(drivers, drv)
		}
	}
	s.hooks.hookMu.Unlock()

	// Close MCPGateway (revoking all Bearer tokens and stopping its HTTP listener if started).
	if gw != nil {
		for _, sess := range s.store.Snapshot().Sessions {
			gw.RevokeSession(sess.ID)
		}
		if closer, ok := gw.(io.Closer); ok {
			_ = closer.Close()
		}
	}

	// Close all registered ProviderDrivers cleanly.
	for _, drv := range drivers {
		_ = drv.Close()
	}
}
