//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

func cloneQueuedTurn(qt QueuedTurn) QueuedTurn {
	qt.Attachments = slices.Clone(qt.Attachments)
	qt.Media = slices.Clone(qt.Media)
	qt.Skills = slices.Clone(qt.Skills)
	qt.Mentions = slices.Clone(qt.Mentions)
	return qt
}

func cloneQueuedTurnSlice(list []QueuedTurn) []QueuedTurn {
	if len(list) == 0 {
		return nil
	}
	out := make([]QueuedTurn, len(list))
	for i, qt := range list {
		out[i] = cloneQueuedTurn(qt)
	}
	return out
}

func (qt QueuedTurn) toTurnOptions() TurnOptions {
	opts := TurnOptions{
		Engine:          qt.Engine,
		Model:           qt.Model,
		ReasoningEffort: qt.ReasoningEffort,
		RuntimeMode:     qt.RuntimeMode,
		ServiceTier:     qt.ServiceTier,
		Attachments:     slices.Clone(qt.Attachments),
		Media:           slices.Clone(qt.Media),
		Skills:          slices.Clone(qt.Skills),
		Mentions:        slices.Clone(qt.Mentions),
		ScheduledTaskID: qt.ScheduledTaskID,
		FreshContext:    qt.FreshContext,
	}
	if extra := strings.TrimSpace(qt.ExtraContext); extra != "" {
		opts.AppendContext = append(opts.AppendContext, extra)
	}
	return opts
}

func (qt QueuedTurn) toStartTurnOptions(sessionID string) StartTurnOptions {
	return StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          qt.Prompt,
		Engine:          qt.Engine,
		Model:           qt.Model,
		ReasoningEffort: qt.ReasoningEffort,
		RuntimeMode:     qt.RuntimeMode,
		ServiceTier:     qt.ServiceTier,
		Attachments:     slices.Clone(qt.Attachments),
		Media:           slices.Clone(qt.Media),
		Skills:          slices.Clone(qt.Skills),
		Mentions:        slices.Clone(qt.Mentions),
		Priority:        qt.Priority,
		ScheduledTaskID: qt.ScheduledTaskID,
		FreshContext:    qt.FreshContext,
		ExtraContext:    qt.ExtraContext,
	}
}

// QueuedTurns returns a snapshot of queued turns waiting for sessionID.
func (s *Service) QueuedTurns(sessionID string) []QueuedTurn {
	if s == nil || sessionID == "" {
		return nil
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return cloneQueuedTurnSlice(s.queuedBySession[sessionID])
}

func (s *Service) hasQueuedTurns(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return len(s.queuedBySession[sessionID]) > 0
}

func (s *Service) clearSessionQueue(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.queueMu.Lock()
	for _, qt := range s.queuedBySession[sessionID] {
		delete(s.queuedMetaByID, qt.ID)
	}
	delete(s.queuedBySession, sessionID)
	delete(s.drainingBySession, sessionID)
	s.queueMu.Unlock()
}

func (s *Service) enqueueSchedulerWakeTurn(sessionID, prompt string, opts TurnOptions) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	qt := QueuedTurn{
		ID:          newID("qturn"),
		CreatedAtMs: time.Now().UnixMilli(),
		Prompt:      prompt,
		RuntimeMode: strings.TrimSpace(opts.RuntimeMode),
		Priority:    true,
	}
	s.queueMu.Lock()
	if s.queuedBySession == nil {
		s.queuedBySession = make(map[string][]QueuedTurn)
	}
	if s.queuedMetaByID == nil {
		s.queuedMetaByID = make(map[string]TurnOptions)
	}
	s.queuedMetaByID[qt.ID] = opts
	s.queuedBySession[sessionID] = append([]QueuedTurn{qt}, s.queuedBySession[sessionID]...)
	s.queueMu.Unlock()
	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return nil
}

func (s *Service) isSessionBusyForQueue(sessionID string, sess Session) bool {
	if sess.Status == "running" {
		return true
	}
	return s.isSessionBackendBusyForQueue(sessionID)
}

func (s *Service) isSessionBusyForDrain(sessionID string, sess Session) bool {
	if sess.Status == "running" && !s.hasHeldTurnCompletion(sessionID) {
		return true
	}
	return s.isSessionBackendBusyForQueue(sessionID)
}

func (s *Service) isSessionBackendBusyForQueue(sessionID string) bool {
	s.runtimeMu.Lock()
	busy := s.activeTurnBySession[sessionID] != "" || s.startingTurnBySession[sessionID] != nil
	s.runtimeMu.Unlock()
	if busy {
		return true
	}
	if s.isTurnActive(sessionID) {
		return true
	}
	return s.hasBackgroundWorkForSession(sessionID, time.Now())
}

// EnqueueTurn appends a follow-up turn to sessionID's queue while a turn is running (or when
// paused queued items already exist). If the session already settled to idle with an empty
// queue before this call arrived, it starts the turn immediately so the message never stalls.
func (s *Service) EnqueueTurn(ctx context.Context, opts StartTurnOptions) (EnqueueTurnResult, error) {
	sessionID := strings.TrimSpace(opts.SessionID)
	if sessionID == "" {
		return EnqueueTurnResult{}, ErrSessionNotFound
	}
	trimmedPrompt := strings.TrimSpace(opts.Prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return EnqueueTurnResult{}, errors.New("prompt must not be empty")
	}

	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return EnqueueTurnResult{}, ErrSessionNotFound
	}
	if sess.IsProviderNativeSubagent() {
		return EnqueueTurnResult{}, errors.New("provider-native subagents run on their own")
	}

	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	s.queueMu.Lock()
	if s.queuedBySession == nil {
		s.queuedBySession = make(map[string][]QueuedTurn)
	}
	hasExistingQueue := len(s.queuedBySession[sessionID]) > 0 || s.drainingBySession[sessionID]
	if !hasExistingQueue && !s.isSessionBusyForQueue(sessionID, sess) {
		s.queueMu.Unlock()
		turnOpts := TurnOptions{
			Engine:          opts.Engine,
			Model:           opts.Model,
			ReasoningEffort: opts.ReasoningEffort,
			RuntimeMode:     opts.RuntimeMode,
			ServiceTier:     opts.ServiceTier,
			Attachments:     cleanAttachments,
			Media:           cleanMedia,
			Skills:          cleanSkills,
			Mentions:        cleanMentions,
			ScheduledTaskID: opts.ScheduledTaskID,
			FreshContext:    opts.FreshContext,
		}
		if extra := strings.TrimSpace(opts.ExtraContext); extra != "" {
			turnOpts.AppendContext = append(turnOpts.AppendContext, extra)
		}
		startedSess, turnID, err := s.StartTurnWithOptions(ctx, sessionID, opts.Prompt, turnOpts)
		if err != nil {
			return EnqueueTurnResult{}, err
		}
		return EnqueueTurnResult{
			Session:     startedSess,
			QueuedTurns: s.QueuedTurns(sessionID),
			Dispatched:  true,
			TurnID:      turnID,
		}, nil
	}

	qt := QueuedTurn{
		ID:              newID("qturn"),
		CreatedAtMs:     time.Now().UnixMilli(),
		Prompt:          opts.Prompt,
		Engine:          strings.TrimSpace(opts.Engine),
		Model:           strings.TrimSpace(opts.Model),
		ReasoningEffort: strings.TrimSpace(opts.ReasoningEffort),
		RuntimeMode:     strings.TrimSpace(opts.RuntimeMode),
		ServiceTier:     strings.TrimSpace(opts.ServiceTier),
		Attachments:     cleanAttachments,
		Media:           cleanMedia,
		Skills:          cleanSkills,
		Mentions:        cleanMentions,
		Priority:        opts.Priority,
		ScheduledTaskID: strings.TrimSpace(opts.ScheduledTaskID),
		FreshContext:    opts.FreshContext,
		ExtraContext:    strings.TrimSpace(opts.ExtraContext),
	}
	if qt.Priority {
		s.queuedBySession[sessionID] = append([]QueuedTurn{qt}, s.queuedBySession[sessionID]...)
	} else {
		s.queuedBySession[sessionID] = append(s.queuedBySession[sessionID], qt)
	}
	snap := cloneQueuedTurnSlice(s.queuedBySession[sessionID])
	s.queueMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	s.ensureAntigravityPendingWakeupQueueWatcher(sessionID)
	qtCopy := cloneQueuedTurn(qt)
	return EnqueueTurnResult{
		Session:     sess,
		Queued:      &qtCopy,
		QueuedTurns: snap,
	}, nil
}

// RemoveQueuedTurn removes queueID from sessionID's pending queue.
func (s *Service) RemoveQueuedTurn(sessionID, queueID string) (QueuedTurn, []QueuedTurn, bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	queueID = strings.TrimSpace(queueID)
	if sessionID == "" {
		return QueuedTurn{}, nil, false, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return QueuedTurn{}, nil, false, ErrSessionNotFound
	}
	if queueID == "" {
		return QueuedTurn{}, s.QueuedTurns(sessionID), false, nil
	}

	s.queueMu.Lock()
	cur := s.queuedBySession[sessionID]
	idx := -1
	for i, item := range cur {
		if item.ID == queueID {
			idx = i
			break
		}
	}
	if idx < 0 {
		snap := cloneQueuedTurnSlice(cur)
		s.queueMu.Unlock()
		return QueuedTurn{}, snap, false, nil
	}
	removed := cloneQueuedTurn(cur[idx])
	delete(s.queuedMetaByID, removed.ID)
	next := slices.Delete(slices.Clone(cur), idx, idx+1)
	if len(next) == 0 {
		delete(s.queuedBySession, sessionID)
	} else {
		s.queuedBySession[sessionID] = next
	}
	snap := cloneQueuedTurnSlice(next)
	s.queueMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return removed, snap, true, nil
}

// MoveQueuedTurn places a message immediately before or after another pending
// message. A message that already left the queue cannot be moved.
func (s *Service) MoveQueuedTurn(sessionID, queueID, targetID string, before bool) error {
	sessionID = strings.TrimSpace(sessionID)
	queueID = strings.TrimSpace(queueID)
	targetID = strings.TrimSpace(targetID)
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}

	s.queueMu.Lock()
	queue := s.queuedBySession[sessionID]
	from := slices.IndexFunc(queue, func(item QueuedTurn) bool { return item.ID == queueID })
	to := slices.IndexFunc(queue, func(item QueuedTurn) bool { return item.ID == targetID })
	if from < 0 || to < 0 || from == to {
		s.queueMu.Unlock()
		return nil
	}
	if !before {
		to++
	}
	if from < to {
		to--
	}
	if from == to {
		s.queueMu.Unlock()
		return nil
	}
	item := queue[from]
	s.queuedBySession[sessionID] = slices.Insert(slices.Delete(queue, from, from+1), to, item)
	s.queueMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return nil
}

// SteerQueuedTurn pops queueID from sessionID's queue and immediately injects it into the
// active turn via SteerTurnDetailed (or starts a fresh turn if the active turn already finished).
// On failure, the item is restored to its original queue slot so user input is never lost.
func (s *Service) SteerQueuedTurn(ctx context.Context, sessionID, queueID string) (SteerQueuedTurnResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	queueID = strings.TrimSpace(queueID)
	if sessionID == "" {
		return SteerQueuedTurnResult{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return SteerQueuedTurnResult{}, ErrSessionNotFound
	}
	if queueID == "" {
		return SteerQueuedTurnResult{}, errors.New("queue_id is required")
	}

	s.queueMu.Lock()
	cur := s.queuedBySession[sessionID]
	origIdx := -1
	for i, item := range cur {
		if item.ID == queueID {
			origIdx = i
			break
		}
	}
	if origIdx < 0 {
		snap := cloneQueuedTurnSlice(cur)
		s.queueMu.Unlock()
		return SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("queued message not found")
	}
	qt := cloneQueuedTurn(cur[origIdx])
	if qt.FreshContext && s.isSessionBusyForQueue(sessionID, sess) {
		snap := cloneQueuedTurnSlice(cur)
		s.queueMu.Unlock()
		return SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("fresh-context turns cannot be steered into an active turn")
	}
	if strings.TrimSpace(qt.Engine) != "" && NormalizeEngine(qt.Engine) != sess.EffectiveEngine() && s.isSessionBusyForQueue(sessionID, sess) {
		snap := cloneQueuedTurnSlice(cur)
		s.queueMu.Unlock()
		return SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("cross-engine turns cannot be steered into an active turn")
	}
	next := slices.Delete(slices.Clone(cur), origIdx, origIdx+1)
	if len(next) == 0 {
		delete(s.queuedBySession, sessionID)
	} else {
		s.queuedBySession[sessionID] = next
	}
	s.queueMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})

	updatedSess, turnID, steered, err := s.SteerTurnDetailed(ctx, qt.toStartTurnOptions(sessionID))
	if err != nil {
		s.queueMu.Lock()
		if s.queuedBySession == nil {
			s.queuedBySession = make(map[string][]QueuedTurn)
		}
		curAfter := s.queuedBySession[sessionID]
		insertAt := min(origIdx, len(curAfter))
		restored := slices.Insert(slices.Clone(curAfter), insertAt, qt)
		s.queuedBySession[sessionID] = restored
		s.queueMu.Unlock()

		s.emitEvent(SessionEvent{
			Type:      "queue_updated",
			SessionID: sessionID,
			ThreadID:  sess.ActiveNativeThreadID(),
		})
		return SteerQueuedTurnResult{}, err
	}

	return SteerQueuedTurnResult{
		Session:     updatedSess,
		TurnID:      turnID,
		Steered:     steered,
		QueuedTurns: s.QueuedTurns(sessionID),
	}, nil
}

func (s *Service) drainNextQueuedTurn(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return
	}

	s.queueMu.Lock()
	if s.drainingBySession == nil {
		s.drainingBySession = make(map[string]bool)
	}
	if s.drainingBySession[sessionID] {
		s.queueMu.Unlock()
		return
	}
	if len(s.queuedBySession[sessionID]) == 0 || s.isSessionBusyForDrain(sessionID, sess) {
		busy := s.isSessionBusyForDrain(sessionID, sess)
		s.queueMu.Unlock()
		if !busy {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "", "")
		}
		return
	}
	s.drainingBySession[sessionID] = true
	cur := s.queuedBySession[sessionID]
	qt := cloneQueuedTurn(cur[0])
	metaOpts, hasMeta := s.queuedMetaByID[qt.ID]
	delete(s.queuedMetaByID, qt.ID)
	next := slices.Clone(cur[1:])
	if len(next) == 0 {
		delete(s.queuedBySession, sessionID)
	} else {
		s.queuedBySession[sessionID] = next
	}
	s.queueMu.Unlock()

	drainAgain := false
	var drainErr error
	defer func() {
		s.queueMu.Lock()
		delete(s.drainingBySession, sessionID)
		s.queueMu.Unlock()
		if drainAgain {
			go s.drainNextQueuedTurn(sessionID)
			return
		}
		if drainErr != nil {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "error", drainErr.Error())
		} else {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "", "")
		}
		if s.activeTurnCount() == 0 {
			s.maybeRecycleDeferredDaemonAsync()
		}
	}()

	dispatchedItemID := "queued-" + qt.ID
	userItem := TurnItem{
		ID:          dispatchedItemID,
		Kind:        "user",
		Text:        qt.Prompt,
		Attachments: slices.Clone(qt.Attachments),
		Media:       slices.Clone(qt.Media),
		Skills:      slices.Clone(qt.Skills),
		Mentions:    slices.Clone(qt.Mentions),
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	s.emitEvent(SessionEvent{
		Type:      "queued_turn_dispatched",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
		ItemID:    dispatchedItemID,
		Text:      qt.Prompt,
		Item:      &userItem,
	})

	turnOpts := qt.toTurnOptions()
	if hasMeta {
		turnOpts = metaOpts
	}
	_, turnID, err := s.StartTurnWithOptions(context.Background(), sessionID, qt.Prompt, turnOpts)
	if err != nil {
		command := ParseGoalCommand(
			qt.Prompt,
			len(qt.Attachments) > 0 || len(qt.Media) > 0 ||
				len(qt.Skills) > 0 || len(qt.Mentions) > 0,
		)
		if command != nil && errors.Is(err, ErrNoGoal) {
			s.emitEvent(SessionEvent{
				Type:      "goal_command_completed",
				SessionID: sessionID,
				ThreadID:  sess.ActiveNativeThreadID(),
				Text:      qt.Prompt,
			})
			if s.hasQueuedTurns(sessionID) {
				drainAgain = true
			}
			return
		}
		drainErr = err
		s.queueMu.Lock()
		if s.queuedBySession == nil {
			s.queuedBySession = make(map[string][]QueuedTurn)
		}
		restored := append([]QueuedTurn{qt}, s.queuedBySession[sessionID]...)
		s.queuedBySession[sessionID] = restored
		s.queueMu.Unlock()

		s.emitEvent(SessionEvent{
			Type:      "queued_turn_failed",
			SessionID: sessionID,
			ThreadID:  sess.ActiveNativeThreadID(),
			ItemID:    dispatchedItemID,
			Error:     err.Error(),
		})
		return
	}
	if turnID == "" {
		s.emitEvent(SessionEvent{
			Type:      "goal_command_completed",
			SessionID: sessionID,
			ThreadID:  sess.ActiveNativeThreadID(),
			Text:      qt.Prompt,
		})
		if s.hasQueuedTurns(sessionID) {
			drainAgain = true
		}
	}
}

func (s *Service) hasQueuedPriorityTurn(sessionID string) bool {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	queue := s.queuedBySession[sessionID]
	return len(queue) > 0 && queue[0].Priority
}
