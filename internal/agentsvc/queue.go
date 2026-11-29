//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// QueuedTurnPromptTransform transforms a queued prompt right when it leaves the
// queue to be dispatched or steered to a provider.
type QueuedTurnPromptTransform func(ctx context.Context, sessionID, engine, prompt string, skipTranslation bool) (sentPrompt string, transformed bool, err error)

// SetQueuedTurnPromptTransform registers an optional prompt transformer invoked
// only when a queued turn is actually dispatched or steered (not while waiting
// in the queue).
func (s *Service) SetQueuedTurnPromptTransform(fn QueuedTurnPromptTransform) {
	if s == nil {
		return
	}
	s.queue.queueMu.Lock()
	s.queue.beforeSend = fn
	s.queue.queueMu.Unlock()
}

func (s *Service) transformQueuedTurnPrompt(ctx context.Context, sessionID, engine, prompt string, skip bool) (string, bool, error) {
	if s == nil || skip {
		return prompt, false, nil
	}
	s.queue.queueMu.Lock()
	fn := s.queue.beforeSend
	s.queue.queueMu.Unlock()
	if fn == nil {
		return prompt, false, nil
	}
	return fn(ctx, sessionID, engine, prompt, skip)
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
		SkipTranslation: qt.SkipTranslation,
	}
	if extra := strings.TrimSpace(qt.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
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
		SkipTranslation: qt.SkipTranslation,
	}
}

// QueuedTurns returns a snapshot of queued turns waiting for sessionID.
func (s *Service) QueuedTurns(sessionID string) []QueuedTurn {
	if s == nil || sessionID == "" {
		return nil
	}
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	return cloneQueuedTurnSlice(s.queue.queuedBySession[sessionID])
}

func (s *Service) hasQueuedTurns(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	return len(s.queue.queuedBySession[sessionID]) > 0
}

func (s *Service) resourceQueueSnapshotLocked(turns []QueuedTurn) ([]QueuedTurn, map[string]TurnOptions) {
	var opts map[string]TurnOptions
	for _, turn := range turns {
		if meta, ok := s.queue.queuedMetaByID[turn.ID]; ok {
			if opts == nil {
				opts = make(map[string]TurnOptions)
			}
			opts[turn.ID] = meta
		}
	}
	return cloneQueuedTurnSlice(turns), opts
}

// replaceQueuedTurnsLocked commits protected queues before changing their in-memory copy.
func (s *Service) replaceQueuedTurnsLocked(sessionID string, turns []QueuedTurn) error {
	if sess, _, ok := s.store.FindSession(sessionID); ok && sess.ResourceProtection != nil {
		queue, opts := s.resourceQueueSnapshotLocked(turns)
		if _, _, _, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
			if st.ResourceProtection == nil {
				return false
			}
			st.ResourceProtection.Queue, st.ResourceProtection.QueueOpts = queue, opts
			return true
		}); err != nil {
			return err
		}
	}
	if len(turns) == 0 {
		delete(s.queue.queuedBySession, sessionID)
	} else {
		if s.queue.queuedBySession == nil {
			s.queue.queuedBySession = make(map[string][]QueuedTurn)
		}
		s.queue.queuedBySession[sessionID] = turns
	}
	return nil
}

func (s *Service) clearSessionQueue(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.queue.queueMu.Lock()
	for _, qt := range s.queue.queuedBySession[sessionID] {
		delete(s.queue.queuedMetaByID, qt.ID)
	}
	delete(s.queue.queuedBySession, sessionID)
	delete(s.queue.drainingBySession, sessionID)
	s.queue.queueMu.Unlock()
}

func (s *Service) enqueueSchedulerWakeTurn(sessionID, prompt string, opts TurnOptions) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	qt := QueuedTurn{
		ID:              newID("qturn"),
		CreatedAtMs:     time.Now().UnixMilli(),
		Prompt:          prompt,
		RuntimeMode:     strings.TrimSpace(opts.RuntimeMode),
		Priority:        true,
		SkipTranslation: true,
	}
	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		return ErrResourcePaused
	}
	if s.queue.queuedBySession == nil {
		s.queue.queuedBySession = make(map[string][]QueuedTurn)
	}
	if s.queue.queuedMetaByID == nil {
		s.queue.queuedMetaByID = make(map[string]TurnOptions)
	}
	s.queue.queuedMetaByID[qt.ID] = opts
	if err := s.replaceQueuedTurnsLocked(sessionID, append([]QueuedTurn{qt}, s.queue.queuedBySession[sessionID]...)); err != nil {
		delete(s.queue.queuedMetaByID, qt.ID)
		s.queue.queueMu.Unlock()
		return err
	}
	s.queue.queueMu.Unlock()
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

func (s *Service) hasActiveTurnOrWorkForSession(sessionID string) bool {
	s.turnRT.runtimeMu.Lock()
	busy := s.turnRT.activeTurnBySession[sessionID] != "" || s.turnRT.startingTurnBySession[sessionID] != nil
	s.turnRT.runtimeMu.Unlock()
	if busy {
		return true
	}
	if s.isTurnActive(sessionID) {
		return true
	}
	return s.hasBackgroundWorkForSession(sessionID, time.Now())
}

func (s *Service) isSessionBackendBusyForQueue(sessionID string) bool {
	if s.hasActiveTurnOrWorkForSession(sessionID) {
		return true
	}
	return s.hasCrossEngineSteerHandoff(sessionID)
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

	s.queue.queueMu.Lock()
	if s.queue.queuedBySession == nil {
		s.queue.queuedBySession = make(map[string][]QueuedTurn)
	}
	hasExistingQueue := len(s.queue.queuedBySession[sessionID]) > 0 || s.queue.drainingBySession[sessionID]
	if !hasExistingQueue && !s.isSessionBusyForQueue(sessionID, sess) && s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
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
			SkipTranslation: opts.SkipTranslation,
		}
		if extra := strings.TrimSpace(opts.ExtraContext); extra != "" {
			turnOpts.UserTurnContext = append(turnOpts.UserTurnContext, extra)
		}
		sentPrompt, transformed, tErr := s.transformQueuedTurnPrompt(ctx, sessionID, opts.Engine, opts.Prompt, opts.SkipTranslation)
		if tErr != nil {
			return EnqueueTurnResult{}, tErr
		}
		if transformed && strings.TrimSpace(turnOpts.TitleSeed) == "" {
			turnOpts.TitleSeed = opts.Prompt
		}
		startedSess, turnID, err := s.StartTurnWithOptions(ctx, sessionID, sentPrompt, turnOpts)
		if err != nil && !errors.Is(err, ErrResourcePaused) {
			return EnqueueTurnResult{}, err
		}
		if err == nil {
			return EnqueueTurnResult{
				Session:     startedSess,
				QueuedTurns: s.QueuedTurns(sessionID),
				Dispatched:  true,
				TurnID:      turnID,
			}, nil
		}
		s.queue.queueMu.Lock()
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
		SkipTranslation: opts.SkipTranslation,
	}
	next := append(slices.Clone(s.queue.queuedBySession[sessionID]), qt)
	if qt.Priority {
		next = append([]QueuedTurn{qt}, next[:len(next)-1]...)
	}
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return EnqueueTurnResult{}, err
	}
	snap := cloneQueuedTurnSlice(next)
	s.queue.queueMu.Unlock()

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

	s.queue.queueMu.Lock()
	cur := s.queue.queuedBySession[sessionID]
	idx := -1
	for i, item := range cur {
		if item.ID == queueID {
			idx = i
			break
		}
	}
	if idx < 0 {
		snap := cloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return QueuedTurn{}, snap, false, nil
	}
	removed := cloneQueuedTurn(cur[idx])
	next := slices.Delete(slices.Clone(cur), idx, idx+1)
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return QueuedTurn{}, nil, false, err
	}
	delete(s.queue.queuedMetaByID, removed.ID)
	snap := cloneQueuedTurnSlice(next)
	s.queue.queueMu.Unlock()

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

	s.queue.queueMu.Lock()
	queue := s.queue.queuedBySession[sessionID]
	from := slices.IndexFunc(queue, func(item QueuedTurn) bool { return item.ID == queueID })
	to := slices.IndexFunc(queue, func(item QueuedTurn) bool { return item.ID == targetID })
	if from < 0 || to < 0 || from == to {
		s.queue.queueMu.Unlock()
		return nil
	}
	if !before {
		to++
	}
	if from < to {
		to--
	}
	if from == to {
		s.queue.queueMu.Unlock()
		return nil
	}
	item := queue[from]
	next := slices.Insert(slices.Delete(slices.Clone(queue), from, from+1), to, item)
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return err
	}
	s.queue.queueMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return nil
}

// SteerQueuedTurn pops queueID from sessionID's queue and immediately injects it into the
// active turn via SteerTurnDetailed (interrupting and switching engines when targeting a
// different engine, or starting a fresh turn if the active turn already finished).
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

	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		return SteerQueuedTurnResult{}, ErrResourcePaused
	}
	cur := s.queue.queuedBySession[sessionID]
	origIdx := -1
	for i, item := range cur {
		if item.ID == queueID {
			origIdx = i
			break
		}
	}
	if origIdx < 0 {
		snap := cloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("queued message not found")
	}
	qt := cloneQueuedTurn(cur[origIdx])
	if qt.FreshContext && s.isSessionBusyForQueue(sessionID, sess) {
		snap := cloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("fresh-context turns cannot be steered into an active turn")
	}
	next := slices.Delete(slices.Clone(cur), origIdx, origIdx+1)
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return SteerQueuedTurnResult{}, err
	}
	s.queue.queueMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})

	steerOpts := qt.toStartTurnOptions(sessionID)
	sentPrompt, _, err := s.transformQueuedTurnPrompt(ctx, sessionID, steerOpts.Engine, steerOpts.Prompt, steerOpts.SkipTranslation)
	var updatedSess Session
	var turnID string
	var steered bool
	if err == nil {
		steerOpts.Prompt = sentPrompt
		updatedSess, turnID, steered, err = s.SteerTurnDetailed(ctx, steerOpts)
	}
	if err != nil {
		s.queue.queueMu.Lock()
		if s.queue.queuedBySession == nil {
			s.queue.queuedBySession = make(map[string][]QueuedTurn)
		}
		curAfter := s.queue.queuedBySession[sessionID]
		insertAt := min(origIdx, len(curAfter))
		restored := slices.Insert(slices.Clone(curAfter), insertAt, qt)
		err = errors.Join(err, s.replaceQueuedTurnsLocked(sessionID, restored))
		s.queue.queueMu.Unlock()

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

	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		s.clearHeldTurnCompletion(sessionID)
		return
	}
	if s.queue.drainingBySession == nil {
		s.queue.drainingBySession = make(map[string]bool)
	}
	if s.queue.drainingBySession[sessionID] {
		s.queue.queueMu.Unlock()
		return
	}
	if len(s.queue.queuedBySession[sessionID]) == 0 || s.isSessionBusyForDrain(sessionID, sess) {
		busy := s.isSessionBusyForDrain(sessionID, sess)
		s.queue.queueMu.Unlock()
		if !busy {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "", "")
		}
		return
	}
	s.queue.drainingBySession[sessionID] = true
	cur := s.queue.queuedBySession[sessionID]
	qt := cloneQueuedTurn(cur[0])
	metaOpts, hasMeta := s.queue.queuedMetaByID[qt.ID]
	next := slices.Clone(cur[1:])
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		delete(s.queue.drainingBySession, sessionID)
		s.queue.queueMu.Unlock()
		s.releaseHeldTurnCompletion(sessionID, 0, false, "error", err.Error())
		return
	}
	delete(s.queue.queuedMetaByID, qt.ID)
	s.queue.queueMu.Unlock()

	drainAgain := false
	var drainErr error
	defer func() {
		s.queue.queueMu.Lock()
		delete(s.queue.drainingBySession, sessionID)
		s.queue.queueMu.Unlock()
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
	sentPrompt := qt.Prompt
	skipTrans := qt.SkipTranslation || turnOpts.SkipTranslation || turnOpts.IsSchedulerTurn
	var err error
	if !skipTrans {
		var transformed bool
		sentPrompt, transformed, err = s.transformQueuedTurnPrompt(context.Background(), sessionID, turnOpts.Engine, qt.Prompt, false)
		if err == nil && transformed && strings.TrimSpace(turnOpts.TitleSeed) == "" {
			turnOpts.TitleSeed = qt.Prompt
		}
	}
	var turnID string
	if err == nil {
		_, turnID, err = s.StartTurnWithOptions(context.Background(), sessionID, sentPrompt, turnOpts)
	}
	if err != nil {
		command := ParseGoalCommand(
			qt.Prompt,
			len(qt.Attachments) > 0 || len(qt.Media) > 0 || len(qt.Skills) > 0,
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
		if !errors.Is(err, errResourceTurnStartUnconfirmed) {
			s.queue.queueMu.Lock()
			if s.queue.queuedBySession == nil {
				s.queue.queuedBySession = make(map[string][]QueuedTurn)
			}
			restored := append([]QueuedTurn{qt}, s.queue.queuedBySession[sessionID]...)
			if hasMeta {
				s.queue.queuedMetaByID[qt.ID] = metaOpts
			}
			drainErr = errors.Join(drainErr, s.replaceQueuedTurnsLocked(sessionID, restored))
			s.queue.queueMu.Unlock()
		}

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
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	queue := s.queue.queuedBySession[sessionID]
	return len(queue) > 0 && queue[0].Priority
}
