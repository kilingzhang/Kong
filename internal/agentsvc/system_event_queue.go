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

// systemEventIDPrefix begins the ID of every waiting notice, which tells it
// from a message the user queued.
const systemEventIDPrefix = "sysev"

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

func newPendingSystemEvent(prompt string, opts agentproto.TurnOptions, priority bool) pendingSystemEventRecord {
	opts.Translation = agentproto.TranslationSkip
	return pendingSystemEventRecord{
		Event:    parsePendingSystemEventSummary(newID(systemEventIDPrefix), time.Now().UnixMilli(), prompt),
		Prompt:   prompt,
		Opts:     opts,
		Priority: priority,
	}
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

	rec := newPendingSystemEvent(prompt, opts, priority)
	eventID := rec.Event.ID
	rec.Event.CanSteer = canSteerSystemEvent(sess, rec)
	rec.Event.CanRemove = canRemoveSystemEvent(rec)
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

	if tid, joined := s.joinBotTurn(ctx, sessionID, newPendingSystemEvent(prompt, opts, priority)); joined {
		return true, "", tid, 0, nil
	}
	evID, count, qErr := s.enqueuePendingSystemEvent(sessionID, prompt, opts, priority, preBind)
	if qErr != nil {
		return false, "", "", 0, qErr
	}
	s.goOnAtRest(sessionID)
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

// canSteerSystemEvent reports whether a waiting notice may join a running
// turn: what another chat said or brought back. Everything else counts on a
// turn of its own. In a bot's chat nobody has to send it: what can join does so
// by itself (joinBotTurn).
func canSteerSystemEvent(sess agentproto.Session, rec pendingSystemEventRecord) bool {
	switch rec.Event.Kind {
	case agentproto.TurnItemSourceSessionMessage, agentproto.TurnItemSourceSessionWake:
		return !sess.IsBotChat() && canBatchPendingSystemEvent(rec)
	}
	return false
}

// canRemoveSystemEvent reports whether the user may delete a waiting notice:
// what another chat said or brought back, which that chat still holds. The
// others drive work of Kong's own, which would stop without them.
func canRemoveSystemEvent(rec pendingSystemEventRecord) bool {
	switch rec.Event.Kind {
	case agentproto.TurnItemSourceSessionMessage, agentproto.TurnItemSourceSessionWake:
		return true
	}
	return false
}

// removeSystemEvent deletes a waiting notice unread, and reports whether it
// still waited. A chat that waits for the answer to it is told.
func (s *Service) removeSystemEvent(sess agentproto.Session, eventID string) (bool, error) {
	s.queue.queueMu.Lock()
	cur := s.queue.pendingSysEvents[sess.ID]
	at := slices.IndexFunc(cur, func(rec pendingSystemEventRecord) bool { return rec.Event.ID == eventID })
	if at < 0 { // its turn came meanwhile
		s.queue.queueMu.Unlock()
		return false, nil
	}
	rec := cur[at]
	if !rec.Event.CanRemove {
		s.queue.queueMu.Unlock()
		return false, errors.New("this notice cannot be deleted; it runs when the current turn ends")
	}
	if len(cur) == 1 {
		delete(s.queue.pendingSysEvents, sess.ID)
	} else {
		s.queue.pendingSysEvents[sess.ID] = slices.Delete(slices.Clone(cur), at, at+1)
	}
	s.queue.queueMu.Unlock()
	s.onQueuedSessionWakeDiscarded(eventID)
	s.emitSystemEventsUpdated(sess.ID, sess.ActiveNativeThreadID())
	for _, ref := range turnRefsForPrompt(rec.Prompt) {
		s.failAsk(ref, "the user deleted the message before it was read")
	}
	return true, nil
}

// steerSystemEvent has a waiting notice join the running turn instead of
// waiting for its end, or starts its turn when none runs. If that fails, the
// notice goes back to its place.
func (s *Service) steerSystemEvent(ctx context.Context, sess agentproto.Session, eventID string) (agentproto.SteerQueuedTurnResult, error) {
	sessionID := sess.ID
	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{}, agentproto.ErrResourcePaused
	}
	cur := s.queue.pendingSysEvents[sessionID]
	at := slices.IndexFunc(cur, func(rec pendingSystemEventRecord) bool { return rec.Event.ID == eventID })
	if at < 0 { // its turn came meanwhile
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{Session: sess, QueuedTurns: s.QueuedTurns(sessionID)}, nil
	}
	rec := cur[at]
	if !rec.Event.CanSteer {
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{}, errors.New("this notice needs a turn of its own; it runs when the current one ends")
	}
	if len(cur) == 1 {
		delete(s.queue.pendingSysEvents, sessionID)
	} else {
		s.queue.pendingSysEvents[sessionID] = slices.Delete(slices.Clone(cur), at, at+1)
	}
	s.queue.queueMu.Unlock()
	threadID := sess.ActiveNativeThreadID()
	s.emitSystemEventsUpdated(sessionID, threadID)

	updated, turnID, steered, err := s.steerTurn(ctx, agentproto.StartTurnOptions{
		SessionID: sessionID, Prompt: rec.Prompt, RuntimeMode: rec.Opts.RuntimeMode, SkipTranslation: true,
	}, true)
	if err != nil {
		s.queue.queueMu.Lock()
		if s.queue.pendingSysEvents == nil {
			s.queue.pendingSysEvents = make(map[string][]pendingSystemEventRecord)
		}
		cur := s.queue.pendingSysEvents[sessionID]
		s.queue.pendingSysEvents[sessionID] = slices.Insert(slices.Clone(cur), min(at, len(cur)), rec)
		s.queue.queueMu.Unlock()
		s.emitSystemEventsUpdated(sessionID, threadID)
		// The turn it would have waited for may be gone by now.
		go s.drainNextQueuedTurn(sessionID)
		return agentproto.SteerQueuedTurnResult{}, err
	}
	// The turn that took an ask in answers it.
	s.noteAskTurnStarted(sessionID, TurnOriginSystem, turnRefsForPrompt(rec.Prompt))
	s.onQueuedSessionWakeDispatched(eventID)
	return agentproto.SteerQueuedTurnResult{
		Session: updated, TurnID: turnID, Steered: steered, QueuedTurns: s.QueuedTurns(sessionID),
	}, nil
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

// sessionSend is a message for another session.
type sessionSend struct {
	prompt   string
	priority bool
	steer    bool   // read it within the running turn, not after it
	askID    string // the ask it carries
}

func (s *Service) deliverSessionSendMessage(ctx context.Context, caller *agentproto.Session, targetID string, in sessionSend) (json.RawMessage, error) {
	sentPrompt := strings.TrimSpace(in.prompt)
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
			Ref:             in.askID,
			Body:            sentPrompt,
		})
	}
	if agentproto.IsSystemEventPrompt(sentPrompt) {
		dispatched, eventID, turnID, pendingCount, err := s.deliverSystemEventTurn(ctx, targetID, sentPrompt, agentproto.TurnOptions{
			Translation: agentproto.TranslationSkip,
		}, in.priority, nil)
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
		if in.askID != "" {
			out["wake_when_done"] = true
		}
		if in.steer && !dispatched {
			s.steerSent(ctx, targetID, eventID, out)
		}
		return json.Marshal(out)
	}
	res, err := s.EnqueueTurn(ctx, agentproto.StartTurnOptions{
		SessionID:       targetID,
		Prompt:          sentPrompt,
		Priority:        in.priority,
		SkipTranslation: false,
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"session_id": targetID,
		"action":     "message",
		"dispatched": res.Dispatched,
		"turn_id":    res.TurnID,
		"queue_len":  len(res.QueuedTurns),
	}
	if in.steer && !res.Dispatched && res.Queued != nil {
		s.steerSent(ctx, targetID, res.Queued.ID, out)
	}
	return json.Marshal(out)
}

// steerSent has a message that was just sent join the running turn, and puts
// into out how that went. One that cannot join waits like any other.
func (s *Service) steerSent(ctx context.Context, targetID, queueID string, out map[string]any) {
	res, err := s.SteerQueuedTurn(ctx, targetID, queueID)
	out["steered"] = err == nil
	if err != nil {
		out["waits_because"] = err.Error()
		return
	}
	out["turn_id"] = res.TurnID
	out["queue_len"] = len(s.PendingSystemEvents(targetID)) + len(res.QueuedTurns)
}
