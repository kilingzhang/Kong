//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/redact"
	"slices"
	"time"
)

func (s *Service) onCodexItemStarted(n protocol.ItemStartedNotification) {
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	if s.handleParentSubagentWireItem(sess, n.ThreadID, n.TurnID, n.Item.Value) {
		return
	}
	clientID := userMessageClientID(n.Item.Value)
	ti, ok := convertThreadItem(n.Item.Value)
	if !ok {
		return
	}
	if ti.Kind == "user" && clientID != "" && s.isSteeredClientID(sess.ID, clientID) {
		return
	}
	s.enrichSessionThreadItem(sess.ID, n.ThreadID, n.Item.Value, &ti)
	if ti.Kind == "user" {
		ti.Text = StripConversationContext(ti.Text, sess)
	}
	if ti.Kind != "user" && ti.ID != "" {
		s.markThoughtStarted(sess.ID, n.TurnID, ti.ID)
	}
	if ti.StartedAtMs <= 0 {
		ti.StartedAtMs = time.Now().UnixMilli()
	}
	if itemStartsAtResponseEnd(ti.Kind) {
		s.onStepToolStarted(sess.ID, ti.ID, time.Now())
	}
	if ti.Kind == "file_change" && ti.ID != "" {
		s.setLiveFileChanges(sess.ID, n.TurnID, ti.ID, ti.Changes)
	}
	s.applyTrackedItemMeta(sess.ID, n.TurnID, clientID, &ti)
	if ti.Kind == "compaction" {
		ti.Status = "running"
		s.noteCompactionItemStarted(sess.ID, &ti)
		s.markCompactionItemRunning(sess.ID, n.TurnID, ti.ID)
	}
	s.diagEvent("agent", "item.started", map[string]any{
		"session_id":  sess.ID,
		"thread_id":   n.ThreadID,
		"turn_id":     n.TurnID,
		"item_id":     ti.ID,
		"kind":        ti.Kind,
		"duration_ms": ti.DurationMs,
	})
	if sess.IsSubagent() {
		s.reportSubagentProgress(sess, ti)
	}
	tiCopy := ti
	s.emitResourceSessionEvent(EngineCodex, SessionEvent{
		Type:               "item_started",
		SessionID:          sess.ID,
		ThreadID:           n.ThreadID,
		TurnID:             n.TurnID,
		ItemID:             ti.ID,
		Status:             ti.Kind,
		Phase:              ti.Phase,
		Text:               ti.Text,
		ThoughtSummary:     ti.ThoughtSummary,
		ThoughtText:        ti.ThoughtText,
		DurationMs:         ti.DurationMs,
		HandlerAttribution: ti.HandlerAttribution,
		Item:               &tiCopy,
	})
}

func (s *Service) onCodexItemCompleted(n protocol.ItemCompletedNotification) {
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	itemID := threadItemID(n.Item.Value)
	if itemID != "" {
		s.batcher.FlushItem(sess.ID, n.TurnID, itemID)
	}
	if s.handleParentSubagentWireItem(sess, n.ThreadID, n.TurnID, n.Item.Value) {
		return
	}
	clientID := userMessageClientID(n.Item.Value)
	ti, ok := convertThreadItem(n.Item.Value)
	if !ok {
		return
	}
	if ti.Kind == "user" && clientID != "" && s.isSteeredClientID(sess.ID, clientID) {
		return
	}
	s.enrichSessionThreadItem(sess.ID, n.ThreadID, n.Item.Value, &ti)
	if ti.Kind == "user" {
		ti.Text = StripConversationContext(ti.Text, sess)
	}
	if ti.Kind != "user" && ti.ID != "" {
		elapsedMs := s.takeThoughtDurationMs(sess.ID, n.TurnID, ti.ID)
		if ti.DurationMs <= 0 {
			ti.DurationMs = elapsedMs
		}
	}
	if ti.CompletedAtMs <= 0 {
		ti.CompletedAtMs = time.Now().UnixMilli()
	}
	if itemStartsAtResponseEnd(ti.Kind) {
		s.onStepToolCompleted(sess.ID, ti.ID, time.Now())
	}
	if ti.Kind == "file_change" && ti.ID != "" {
		s.deleteLiveFileChanges(sess.ID, n.TurnID, ti.ID)
	}
	s.applyTrackedItemMeta(sess.ID, n.TurnID, clientID, &ti)
	if ti.Kind == "compaction" {
		s.unmarkCompactionItemRunning(sess.ID, n.TurnID, ti.ID)
		s.noteCompactionItemCompleted(sess.ID, &ti)
		s.noteCompactionContextRestoreNeeded(sess.ID)
		s.observeStep(context.Background(), sess.ID, StepEvent{
			TurnID: n.TurnID,
			ItemID: ti.ID,
			Kind:   StepKindCompaction,
		})
	}
	s.diagEvent("agent", "item.completed", map[string]any{
		"session_id":  sess.ID,
		"thread_id":   n.ThreadID,
		"turn_id":     n.TurnID,
		"item_id":     ti.ID,
		"kind":        ti.Kind,
		"duration_ms": ti.DurationMs,
	})
	if sess.IsSubagent() {
		s.reportSubagentProgress(sess, ti)
	}
	s.observeCompletedCodexItemStep(sess.ID, n.TurnID, ti)
	tiCopy := ti
	s.emitResourceSessionEvent(EngineCodex, SessionEvent{
		Type:               "item_completed",
		SessionID:          sess.ID,
		ThreadID:           n.ThreadID,
		TurnID:             n.TurnID,
		ItemID:             ti.ID,
		Status:             ti.Kind,
		Phase:              ti.Phase,
		Text:               ti.Text,
		ThoughtSummary:     ti.ThoughtSummary,
		ThoughtText:        ti.ThoughtText,
		DurationMs:         ti.DurationMs,
		HandlerAttribution: ti.HandlerAttribution,
		Item:               &tiCopy,
	})
}

func (s *Service) observeCompletedCodexItemStep(sessionID, turnID string, ti TurnItem) {
	switch ti.Kind {
	case "command":
		s.observeStep(context.Background(), sessionID, StepEvent{
			TurnID:     turnID,
			ItemID:     ti.ID,
			Kind:       StepKindCommand,
			Command:    ti.Command,
			Cwd:        ti.Cwd,
			ExitCode:   ti.ExitCode,
			Output:     ti.Output,
			StderrTail: ti.Output,
			DurationMs: ti.DurationMs,
		})
	case "file_change":
		s.observeStep(context.Background(), sessionID, StepEvent{
			TurnID:  turnID,
			ItemID:  ti.ID,
			Kind:    StepKindFileChange,
			Changes: slices.Clone(ti.Changes),
		})
	case "mcp_tool":
		s.observeStep(context.Background(), sessionID, StepEvent{
			TurnID:   turnID,
			ItemID:   ti.ID,
			Kind:     StepKindToolCall,
			ToolName: ti.ToolName,
			Output:   ti.Output,
		})
	}
}

type codexPostTurnArgs struct {
	sess                 Session
	threadID             string
	turnID               string
	turnStatus           protocol.TurnStatus
	willDrainQueue       bool
	schedHandlesPostTurn bool
	codexOutcome         TurnOutcome
	tr                   *activeTurnTracking
	restoreItems         []json.RawMessage
}

func (s *Service) onCodexTurnCompleted(n protocol.TurnCompletedNotification) {
	sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
	if !ok {
		return
	}
	s.recordResourceSessionEvent(EngineCodex, SessionEvent{
		Type: "turn_completed", SessionID: sess.ID, TurnID: n.Turn.ID,
	})
	s.batcher.FlushTurn(sess.ID, n.Turn.ID)
	s.cancelPendingRequestsForTurn(sess.ID, n.Turn.ID, "cancelled")
	s.settleAbortedCompactionItems(sess.ID, n.ThreadID, n.Turn.ID, compactionTerminalStatusFromTurn(n.Turn.Status))
	elapsedMs := s.completeTurnRuntime(sess.ID, n.Turn.ID)
	durMs := elapsedMs
	if n.Turn.DurationMs != nil && *n.Turn.DurationMs > 0 {
		durMs = *n.Turn.DurationMs
	}

	nextStatus := mapTurnStatusToSessionStatus(n.Turn.Status)
	errMsg := ""
	if n.Turn.Error != nil {
		errMsg = n.Turn.Error.Message
	}
	completedTurnItems := s.collectCompletedCodexTurnItems(sess, n, durMs, errMsg)
	restoreItems := s.takePendingContextRestoreItems(sess.ID)
	willDrainQueue := (!sess.IsSubagent() || !sess.IsProviderNativeSubagent()) &&
		s.hasQueuedTurns(sess.ID) &&
		(n.Turn.Status == protocol.TurnStatusCompleted ||
			(n.Turn.Status == protocol.TurnStatusInterrupted && s.hasQueuedPriorityTurn(sess.ID)))
	tr := s.takeTurnTrackingForCompletion(sess.ID, n.Turn.ID)
	codexOutcomeStatus := "completed"
	switch n.Turn.Status {
	case protocol.TurnStatusFailed:
		codexOutcomeStatus = "failed"
	case protocol.TurnStatusInterrupted:
		codexOutcomeStatus = "interrupted"
	}
	codexOutcome := s.buildTurnOutcome(sess.ID, n.Turn.ID, codexOutcomeStatus, errMsg, durMs, tr, sess)
	if codexOutcome.AssistantText == "" {
		for _, item := range completedTurnItems {
			if item.Kind == "assistant" && item.Text != "" {
				codexOutcome.AssistantText = item.Text
			}
		}
	}
	resourcePaused := !s.resourceTurnAllowed(sess.ID, "")
	willDrainQueue = willDrainQueue && !resourcePaused
	schedHandlesPostTurn := !resourcePaused && s.HookChain() != nil && (!allSchedulersNil(&sess) || codexOutcome.IsRateLimited || codexOutcome.IsTransientFault)
	if !schedHandlesPostTurn {
		s.clearTurnCycleStartedAt(sess.ID)
	}
	holdRunning := s.beginPostTurnSettlement(turnCompletionState{
		sessionID:      sess.ID,
		turnID:         n.Turn.ID,
		turnStatus:     codexOutcomeStatus,
		terminalStatus: nextStatus,
		errMsg:         errMsg,
		suppressUnread: n.Turn.Status == protocol.TurnStatusInterrupted || willDrainQueue || sess.IsHiddenChild(),
		markSideChat:   n.Turn.Status == protocol.TurnStatusCompleted,
	}, willDrainQueue, schedHandlesPostTurn)
	var resourceAnswer string
	if tr != nil && tr.resourceDiagnosticID != "" {
		resourceAnswer = resourceDiagnosticAnswer(completedTurnItems)
		if resourceAnswer == "" {
			resourceAnswer = s.liveResourceDiagnosticAnswer(sess.ID, n.Turn.ID)
		}
	}
	s.emitEvent(SessionEvent{
		Type:         "turn_completed",
		SessionID:    sess.ID,
		ThreadID:     n.ThreadID,
		TurnID:       n.Turn.ID,
		Status:       string(n.Turn.Status),
		DurationMs:   durMs,
		Error:        errMsg,
		WillContinue: holdRunning,
		TurnItems:    completedTurnItems,
	})
	if resourcePaused || !s.resourceTurnAllowed(sess.ID, "") {
		if tr != nil && tr.resourceDiagnosticID != "" {
			codexOutcome.Status = string(n.Turn.Status)
			codexOutcome.AssistantText = resourceAnswer
			go s.completeResourceDiagnostic(sess.ID, n.ThreadID, tr.resourceDiagnosticID, codexOutcome)
		}
		return
	}
	if sess.IsSubagent() {
		s.handleChildTurnCompleted(sess, n.Turn.Status, completedTurnItems, errMsg)
	}
	if s.notifyCrossEngineSteerSettled(sess.ID) {
		s.invalidatePromptSuggestion(sess.ID)
		return
	}
	s.dispatchCodexPostTurn(codexPostTurnArgs{
		sess:                 sess,
		threadID:             n.ThreadID,
		turnID:               n.Turn.ID,
		turnStatus:           n.Turn.Status,
		willDrainQueue:       willDrainQueue,
		schedHandlesPostTurn: schedHandlesPostTurn,
		codexOutcome:         codexOutcome,
		tr:                   tr,
		restoreItems:         restoreItems,
	})
}

func (s *Service) collectCompletedCodexTurnItems(sess Session, n protocol.TurnCompletedNotification, durMs int64, errMsg string) []TurnItem {
	turnTurns := convertTurns([]protocol.Turn{n.Turn})
	if len(turnTurns) != 1 {
		return nil
	}
	s.enrichHydratedTurns(sess.ID, n.ThreadID, []protocol.Turn{n.Turn}, turnTurns)
	s.overlayHydratedTurnMeta(sess.ID, []protocol.Turn{n.Turn}, turnTurns)
	s.foldHydratedSubagentItems(sess, []protocol.Turn{n.Turn}, turnTurns)
	stripConversationContextFromTurns(turnTurns, sess)
	kinds, hasAnswer, answerLen, lastKind := diagTurnItemStats(turnTurns[0].Items)
	fields := map[string]any{
		"session_id":    sess.ID,
		"thread_id":     n.ThreadID,
		"turn_id":       n.Turn.ID,
		"status":        string(n.Turn.Status),
		"duration_ms":   durMs,
		"items":         len(turnTurns[0].Items),
		"item_kinds":    kinds,
		"has_answer":    hasAnswer,
		"last_kind":     lastKind,
		"turns_persist": true,
	}
	if hasAnswer {
		fields["answer_len"] = answerLen
	}
	if errMsg != "" {
		fields["error"] = redact.Line(errMsg)
	}
	s.diagEvent("agent", "turn.completed", fields)
	if n.Turn.Status == protocol.TurnStatusCompleted && !hasAnswer && len(turnTurns[0].Items) > 0 {
		s.diagEvent("agent", "turn.answer_missing", fields)
	}
	if len(turnTurns[0].Items) > 0 {
		if trimmed, _ := trimHydrateTurnsToBudget(sess, "", turnTurns, 256*1024); len(trimmed) == 1 {
			return trimmed[0].Items
		}
	}
	return nil
}

func (s *Service) dispatchCodexPostTurn(args codexPostTurnArgs) {
	sess := args.sess
	restoreItems := args.restoreItems
	if args.schedHandlesPostTurn {
		retryPrompt := ""
		if args.tr != nil {
			retryPrompt = args.tr.prompt
		}
		if len(restoreItems) > 0 {
			go s.restoreCompactedDeveloperContext(sess.ID, args.threadID, restoreItems)
		}
		s.scheduleTurnSettled(sess.ID, args.codexOutcome, retryPrompt, args.willDrainQueue)
		return
	}
	if s.hasPendingDaemonRecycle() {
		if args.willDrainQueue || sess.IsSubagent() || args.turnStatus != protocol.TurnStatusCompleted || args.turnID == "" {
			s.invalidatePromptSuggestion(sess.ID)
		}
		go s.runPostTurnWithDeferredRecycle(sess, args.threadID, args.turnID, args.turnStatus, args.willDrainQueue, restoreItems)
		return
	}
	if !sess.IsSubagent() && args.turnStatus == protocol.TurnStatusCompleted && args.turnID != "" {
		titleStarted := s.maybeGenerateSessionTitle(sess, args.threadID, args.turnID)
		if args.willDrainQueue {
			s.invalidatePromptSuggestion(sess.ID)
			s.drainQueuedTurnAfterRestore(sess.ID, args.threadID, restoreItems)
			return
		}
		if !titleStarted {
			s.maybeSamplePromptSuggestion(sess, args.threadID, args.turnID)
		}
	} else if args.willDrainQueue {
		s.invalidatePromptSuggestion(sess.ID)
		s.drainQueuedTurnAfterRestore(sess.ID, args.threadID, restoreItems)
		return
	} else {
		s.invalidatePromptSuggestion(sess.ID)
	}
	if len(restoreItems) > 0 {
		go s.restoreCompactedDeveloperContext(sess.ID, args.threadID, restoreItems)
	}
}

func (s *Service) drainQueuedTurnAfterRestore(sessionID, threadID string, restoreItems []json.RawMessage) {
	if len(restoreItems) > 0 {
		go func(sessID, tid string, items []json.RawMessage) {
			s.restoreCompactedDeveloperContext(sessID, tid, items)
			s.drainNextQueuedTurn(sessID)
		}(sessionID, threadID, restoreItems)
		return
	}
	go s.drainNextQueuedTurn(sessionID)
}
