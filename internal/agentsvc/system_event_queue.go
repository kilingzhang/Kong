//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

type pendingSystemEventRecord struct {
	Event    agentproto.PendingSystemEvent
	Prompt   string
	Opts     agentproto.TurnOptions
	Priority bool
}

func parsePendingSystemEventSummary(id string, createdAtMs int64, prompt string) agentproto.PendingSystemEvent {
	ev := agentproto.PendingSystemEvent{
		ID:          id,
		CreatedAtMs: createdAtMs,
	}
	if parsed, ok := agentproto.ParseSystemEventPrompt(prompt); ok {
		ev.Kind = parsed.Kind
		ev.Status = firstNonEmptyString(parsed.Status, agentproto.SubagentStatusCompleted)
		ev.Title = firstNonEmptyString(parsed.Title, parsed.Detail)
		ev.SourceSessionID = strings.TrimSpace(parsed.SourceSessionID)
		ev.Detail = strings.TrimSpace(parsed.Detail)
		ev.Body = strings.TrimSpace(parsed.Body)
		return ev
	}
	if branch, wtPath, body, ok := ParseWorktreeHandoffPrompt(prompt); ok {
		ev.Kind = agentproto.TurnItemSourceWorktreeHandoff
		ev.Status = agentproto.SubagentStatusCompleted
		ev.Title = branch
		ev.Detail = wtPath
		ev.Body = body
		return ev
	}
	trimmed := strings.TrimSpace(prompt)
	ev.Kind = agentproto.TurnItemSourceSchedulerRelay
	ev.Status = agentproto.SubagentStatusCompleted
	ev.Title = truncateRunes(trimmed, 160)
	ev.Body = trimmed
	return ev
}

// PendingSystemEvents returns a snapshot of system-initiated notifications waiting to
// run after sessionID's active work finishes, isolated from the human input queue.
func (s *Service) PendingSystemEvents(sessionID string) []agentproto.PendingSystemEvent {
	if s == nil || sessionID == "" {
		return nil
	}
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	recs := s.queue.pendingSysEvents[sessionID]
	if len(recs) == 0 {
		return nil
	}
	out := make([]agentproto.PendingSystemEvent, len(recs))
	for i := range recs {
		out[i] = recs[i].Event
	}
	return out
}

func (s *Service) emitSystemEventsUpdated(sessionID, threadID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "system_events_updated",
		SessionID: sessionID,
		ThreadID:  threadID,
	})
}

func (s *Service) enqueuePendingSystemEvent(
	sessionID, prompt string,
	opts agentproto.TurnOptions,
	priority bool,
	preBind func(eventID string),
) (string, int, error) {
	sessionID = strings.TrimSpace(sessionID)
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		return "", 0, err
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return "", 0, ErrSessionNotFound
	}
	if !s.resourceTurnAllowed(sessionID, "") {
		return "", 0, agentproto.ErrResourcePaused
	}

	opts.Translation = agentproto.TranslationSkip
	eventID := newID("sysev")
	rec := pendingSystemEventRecord{
		Event:    parsePendingSystemEventSummary(eventID, time.Now().UnixMilli(), prompt),
		Prompt:   prompt,
		Opts:     opts,
		Priority: priority,
	}
	if preBind != nil {
		// Pre-bind outside queueMu to preserve lock ordering while guaranteeing any
		// immediate concurrent drain still sees the wake binding.
		preBind(eventID)
	}

	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		s.unbindQueuedSessionWake(eventID)
		return "", 0, agentproto.ErrResourcePaused
	}
	if s.queue.pendingSysEvents == nil {
		s.queue.pendingSysEvents = make(map[string][]pendingSystemEventRecord)
	}
	cur := s.queue.pendingSysEvents[sessionID]
	var next []pendingSystemEventRecord
	if priority {
		next = make([]pendingSystemEventRecord, 0, len(cur)+1)
		next = append(next, rec)
		next = append(next, cur...)
	} else {
		next = append(slices.Clone(cur), rec)
	}
	s.queue.pendingSysEvents[sessionID] = next
	count := len(next)
	s.queue.queueMu.Unlock()

	s.emitSystemEventsUpdated(sessionID, sess.ActiveNativeThreadID())
	s.ensureDriverPendingWakeupQueueWatchers(sessionID)
	return eventID, count, nil
}

func (s *Service) deliverSystemEventTurn(
	ctx context.Context,
	sessionID, prompt string,
	opts agentproto.TurnOptions,
	priority bool,
	preBind func(eventID string),
) (dispatched bool, eventID string, turnID string, pendingCount int, err error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, "", "", 0, ErrSessionNotFound
	}
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		return false, "", "", 0, err
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return false, "", "", 0, ErrSessionNotFound
	}
	if sess.IsProviderNativeSubagent() {
		return false, "", "", 0, errors.New("provider-native subagents run on their own")
	}

	opts.Translation = agentproto.TranslationSkip
	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		return false, "", "", 0, agentproto.ErrResourcePaused
	}
	busy := s.isSessionBusyForQueue(sessionID, sess) ||
		len(s.queue.pendingSysEvents[sessionID]) > 0 ||
		len(s.queue.queuedBySession[sessionID]) > 0 ||
		s.queue.drainingBySession[sessionID]
	s.queue.queueMu.Unlock()

	if !busy {
		_, tid, startErr := s.StartTurnWithOptions(ctx, sessionID, prompt, opts)
		if startErr == nil {
			return true, "", tid, 0, nil
		}
		latest, _, found := s.store.FindSession(sessionID)
		if !found {
			return false, "", "", 0, ErrSessionNotFound
		}
		shouldQueue := errors.Is(startErr, agentproto.ErrResourcePaused) ||
			s.isSessionBusyForQueue(sessionID, latest) ||
			s.hasQueuedTurns(sessionID)
		if !shouldQueue {
			return false, "", "", 0, startErr
		}
	}

	evID, count, qErr := s.enqueuePendingSystemEvent(sessionID, prompt, opts, priority, preBind)
	if qErr != nil {
		return false, "", "", 0, qErr
	}
	return false, evID, "", count, nil
}

const (
	maxSystemEventBatchSize  = 20
	maxSystemEventBatchBytes = 128 * 1024
)

func canBatchPendingSystemEvent(rec pendingSystemEventRecord) bool {
	if rec.Event.Kind == agentproto.TurnItemSourceWorktreeHandoff {
		return false
	}
	if !strings.HasPrefix(strings.TrimSpace(rec.Prompt), "<kong_system_event>") || !agentproto.IsSystemEventPrompt(rec.Prompt) {
		return false
	}
	opts := rec.Opts
	if opts.FreshContext ||
		opts.ProfileOverride != nil ||
		opts.Handoff != nil ||
		strings.TrimSpace(opts.Engine) != "" ||
		strings.TrimSpace(opts.Model) != "" ||
		strings.TrimSpace(opts.ReasoningEffort) != "" ||
		strings.TrimSpace(opts.ServiceTier) != "" ||
		strings.TrimSpace(opts.RuntimeModeOverride) != "" ||
		strings.TrimSpace(opts.ResourceDiagnosticID) != "" ||
		strings.TrimSpace(opts.ScheduledTaskID) != "" ||
		len(opts.Attachments) > 0 ||
		len(opts.Media) > 0 ||
		len(opts.Skills) > 0 ||
		len(opts.Mentions) > 0 ||
		len(opts.UserTurnContext) > 0 {
		return false
	}
	return true
}

func systemEventBatchCompatible(base, next pendingSystemEventRecord) bool {
	if !canBatchPendingSystemEvent(base) || !canBatchPendingSystemEvent(next) {
		return false
	}
	baseMode := strings.TrimSpace(base.Opts.RuntimeMode)
	nextMode := strings.TrimSpace(next.Opts.RuntimeMode)
	return baseMode == "" || nextMode == "" || baseMode == nextMode
}

func (s *Service) popNextDrainCandidateLocked(sessionID string) (
	sysBatch []pendingSystemEventRecord,
	userQT *agentproto.QueuedTurn,
	userMeta agentproto.TurnOptions,
	hasUserMeta bool,
	ok bool,
	err error,
) {
	sys := s.queue.pendingSysEvents[sessionID]
	cur := s.queue.queuedBySession[sessionID]
	if len(sys) == 0 && len(cur) == 0 {
		return nil, nil, agentproto.TurnOptions{}, false, false, nil
	}
	if len(sys) > 0 && (sys[0].Priority || len(cur) == 0 || !cur[0].Priority) {
		batchLen := 1
		totalBytes := len(sys[0].Prompt)
		if canBatchPendingSystemEvent(sys[0]) {
			for batchLen < len(sys) && batchLen < maxSystemEventBatchSize {
				cand := sys[batchLen]
				if !systemEventBatchCompatible(sys[0], cand) {
					break
				}
				if totalBytes+2+len(cand.Prompt) > maxSystemEventBatchBytes {
					break
				}
				totalBytes += 2 + len(cand.Prompt)
				batchLen++
			}
		}
		batch := slices.Clone(sys[:batchLen])
		if batchLen >= len(sys) {
			delete(s.queue.pendingSysEvents, sessionID)
		} else {
			s.queue.pendingSysEvents[sessionID] = slices.Clone(sys[batchLen:])
		}
		return batch, nil, agentproto.TurnOptions{}, false, true, nil
	}
	qt := agentproto.CloneQueuedTurn(cur[0])
	metaOpts, hasMeta := s.queue.queuedMetaByID[qt.ID]
	next := slices.Clone(cur[1:])
	if repErr := s.replaceQueuedTurnsLocked(sessionID, next); repErr != nil {
		return nil, nil, agentproto.TurnOptions{}, false, false, repErr
	}
	delete(s.queue.queuedMetaByID, qt.ID)
	return nil, &qt, metaOpts, hasMeta, true, nil
}

func combinePendingSystemEventBatch(batch []pendingSystemEventRecord) (string, agentproto.TurnOptions) {
	opts := batch[0].Opts
	opts.Translation = agentproto.TranslationSkip
	if len(batch) == 1 {
		return batch[0].Prompt, opts
	}
	parts := make([]string, len(batch))
	allSched := true
	for i, rec := range batch {
		parts[i] = strings.TrimSpace(rec.Prompt)
		if strings.TrimSpace(opts.RuntimeMode) == "" && strings.TrimSpace(rec.Opts.RuntimeMode) != "" {
			opts.RuntimeMode = rec.Opts.RuntimeMode
		}
		if !rec.Opts.IsSchedulerTurn {
			allSched = false
		}
	}
	opts.IsSchedulerTurn = allSched
	return strings.Join(parts, "\n\n"), opts
}

func (s *Service) drainPendingSystemEvents(sessionID string, sess agentproto.Session, batch, rest []pendingSystemEventRecord) (started, drainAgain bool, drainErr error) {
	if len(batch) == 0 {
		return false, false, nil
	}
	threadID := sess.ActiveNativeThreadID()
	s.emitSystemEventsUpdated(sessionID, threadID)

	prompt, opts := combinePendingSystemEventBatch(batch)
	_, turnID, err := s.StartTurnWithOptions(context.Background(), sessionID, prompt, opts)
	if err != nil {
		if !errors.Is(err, agentproto.ErrResourceTurnStartUnconfirmed) {
			s.queue.queueMu.Lock()
			if s.queue.pendingSysEvents == nil {
				s.queue.pendingSysEvents = make(map[string][]pendingSystemEventRecord)
			}
			cur := s.queue.pendingSysEvents[sessionID]
			// Priority events that arrived while the start was failing sit at
			// the head of the queue; keep them ahead of the restored batch.
			lead := leadingSystemEventArrivals(cur, rest)
			restored := make([]pendingSystemEventRecord, 0, len(batch)+len(cur))
			restored = append(restored, cur[:lead]...)
			restored = append(restored, batch...)
			restored = append(restored, cur[lead:]...)
			s.queue.pendingSysEvents[sessionID] = restored
			s.queue.queueMu.Unlock()
			s.emitSystemEventsUpdated(sessionID, threadID)
		}
		s.diagEvent("agent", "system_event.drain_failed", map[string]any{
			"session_id": sessionID,
			"event_id":   batch[0].Event.ID,
			"batch_size": len(batch),
			"kind":       batch[0].Event.Kind,
			"error":      err.Error(),
		})
		return false, false, err
	}
	for _, rec := range batch {
		s.onQueuedSessionWakeDispatched(rec.Event.ID)
	}
	return turnID != "", turnID == "" && s.hasQueuedTurns(sessionID), nil
}

func (s *Service) deliverSessionSendMessage(ctx context.Context, caller *agentproto.Session, targetID, prompt string, priority bool, askID string) (json.RawMessage, error) {
	sentPrompt := strings.TrimSpace(prompt)
	if sentPrompt == "" {
		return nil, errors.New("prompt is required when action is \"message\"")
	}
	if caller != nil && caller.ID != targetID && !agentproto.IsSystemEventPrompt(sentPrompt) {
		sentPrompt = agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
			Kind:            agentproto.TurnItemSourceSessionMessage,
			Status:          agentproto.SubagentStatusCompleted,
			Title:           firstNonEmptyString(strings.TrimSpace(caller.Title), caller.ID),
			SourceSessionID: caller.ID,
			Detail:          strings.TrimSpace(caller.Title),
			Ref:             askID,
			Body:            sentPrompt,
		})
	}
	if agentproto.IsSystemEventPrompt(sentPrompt) {
		dispatched, _, turnID, pendingCount, err := s.deliverSystemEventTurn(ctx, targetID, sentPrompt, agentproto.TurnOptions{
			Translation: agentproto.TranslationSkip,
		}, priority, nil)
		if err != nil {
			return nil, err
		}
		out := map[string]any{
			"session_id": targetID,
			"action":     "message",
			"dispatched": dispatched,
			"turn_id":    turnID,
			"queue_len":  pendingCount,
		}
		if askID != "" {
			out["wake_when_done"] = true
		}
		return json.Marshal(out)
	}
	res, err := s.EnqueueTurn(ctx, agentproto.StartTurnOptions{
		SessionID:       targetID,
		Prompt:          sentPrompt,
		Priority:        priority,
		SkipTranslation: false,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"session_id": targetID,
		"action":     "message",
		"dispatched": res.Dispatched,
		"turn_id":    res.TurnID,
		"queue_len":  len(res.QueuedTurns),
	})
}
