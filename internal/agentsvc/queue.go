//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

// QueuedTurns returns a snapshot of queued turns waiting for sessionID.
func (s *Service) QueuedTurns(sessionID string) []agentproto.QueuedTurn {
	if s == nil || sessionID == "" {
		return nil
	}
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	return agentproto.CloneQueuedTurnSlice(s.queue.queuedBySession[sessionID])
}

func (s *Service) hasQueuedTurns(sessionID string) bool {
	if s == nil || sessionID == "" {
		return false
	}
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	return len(s.queue.queuedBySession[sessionID]) > 0 || len(s.queue.pendingSysEvents[sessionID]) > 0
}

func (s *Service) resourceQueueSnapshotLocked(turns []agentproto.QueuedTurn) ([]agentproto.QueuedTurn, map[string]agentproto.TurnOptions) {
	var opts map[string]agentproto.TurnOptions
	for _, turn := range turns {
		if meta, ok := s.queue.queuedMetaByID[turn.ID]; ok {
			if opts == nil {
				opts = make(map[string]agentproto.TurnOptions)
			}
			opts[turn.ID] = meta
		}
	}
	return agentproto.CloneQueuedTurnSlice(turns), opts
}

// replaceQueuedTurnsLocked commits protected queues before changing their in-memory copy.
func (s *Service) replaceQueuedTurnsLocked(sessionID string, turns []agentproto.QueuedTurn) error {
	if sess, _, ok := s.store.FindSession(sessionID); ok && sess.ResourceProtection != nil {
		queue, opts := s.resourceQueueSnapshotLocked(turns)
		if _, _, _, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
			if st.ResourceProtection == nil {
				return false
			}
			st.ResourceProtection.Queue, st.ResourceProtection.QueueOpts = queue, opts
			return true
		}); err != nil {
			return err
		}
	} else if ok && sess.FolderWait != nil && !s.queue.drainingBySession[sessionID] {
		// A message that is being sent stays stored until its turn started.
		queue, opts := s.resourceQueueSnapshotLocked(turns)
		if _, _, _, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
			if st.FolderWait == nil {
				return false
			}
			st.FolderWait.Queue, st.FolderWait.QueueOpts = queue, opts
			return true
		}); err != nil {
			return err
		}
	}
	if len(turns) == 0 {
		delete(s.queue.queuedBySession, sessionID)
	} else {
		if s.queue.queuedBySession == nil {
			s.queue.queuedBySession = make(map[string][]agentproto.QueuedTurn)
		}
		s.queue.queuedBySession[sessionID] = turns
	}
	return nil
}

// retargetQueuedTurnSelection keeps already-queued user turns on the user's
// newest engine, model, effort, service-tier, and runtime-mode choice.
// Scheduled tasks keep their own configured profile because they are not tied
// to the live picker.
func (s *Service) retargetQueuedTurnSelection(sessionID string, prof agentproto.ExecutionProfile, runtimeMode string) {
	if s == nil || sessionID == "" {
		return
	}
	prof = agentproto.NormalizeExecutionProfile(prof)
	engine := agentproto.EngineForProfile(prof)
	runtimeMode = agentproto.NormalizeRuntimeMode(runtimeMode)
	s.queue.queueMu.Lock()
	next := slices.Clone(s.queue.queuedBySession[sessionID])
	sys := slices.Clone(s.queue.pendingSysEvents[sessionID])
	turnsChanged := false
	for i := range next {
		if next[i].ScheduledTaskID != "" {
			continue
		}
		if next[i].Engine != engine || next[i].Model != prof.Model ||
			next[i].ReasoningEffort != prof.Effort || next[i].ServiceTier != prof.ServiceTier ||
			next[i].RuntimeMode != runtimeMode {
			next[i].Engine = engine
			next[i].Model = prof.Model
			next[i].ReasoningEffort = prof.Effort
			next[i].ServiceTier = prof.ServiceTier
			next[i].RuntimeMode = runtimeMode
			turnsChanged = true
		}
		if meta, ok := s.queue.queuedMetaByID[next[i].ID]; ok {
			if meta.Engine != engine || meta.Model != prof.Model ||
				meta.ReasoningEffort != prof.Effort || meta.ServiceTier != prof.ServiceTier ||
				meta.ContextWindow != prof.ContextWindow ||
				!sameSelectionBool(meta.AlwaysThinking, prof.AlwaysThinking) ||
				meta.Ultracode != prof.Ultracode {
				meta.Engine = engine
				meta.Model = prof.Model
				meta.ReasoningEffort = prof.Effort
				meta.ServiceTier = prof.ServiceTier
				meta.ContextWindow = prof.ContextWindow
				meta.AlwaysThinking = cloneOptionalBool(prof.AlwaysThinking)
				meta.Ultracode = prof.Ultracode
				s.queue.queuedMetaByID[next[i].ID] = meta
				turnsChanged = true
			}
		}
	}
	sysChanged := false
	for i := range sys {
		if sys[i].Opts.ProfileOverride != nil || strings.TrimSpace(sys[i].Opts.RuntimeModeOverride) != "" {
			continue
		}
		if sys[i].Opts.RuntimeMode != runtimeMode {
			sys[i].Opts.RuntimeMode = runtimeMode
			sysChanged = true
		}
	}
	if !turnsChanged && !sysChanged {
		s.queue.queueMu.Unlock()
		return
	}
	if sysChanged {
		s.queue.pendingSysEvents[sessionID] = sys
	}
	sess, _, _ := s.store.FindSession(sessionID)
	if turnsChanged {
		if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
			s.queue.queueMu.Unlock()
			return
		}
	}
	s.queue.queueMu.Unlock()
	if turnsChanged {
		s.emitEvent(agentproto.SessionEvent{
			Type:      "queue_updated",
			SessionID: sessionID,
			ThreadID:  sess.ActiveNativeThreadID(),
		})
	}
	if sysChanged {
		s.emitSystemEventsUpdated(sessionID, sess.ActiveNativeThreadID())
	}
}

// ClearQueuedTurns discards any pending queued turns and system events for sessionID.
func (s *Service) ClearQueuedTurns(sessionID string) {
	s.clearSessionQueue(sessionID)
}

func (s *Service) clearSessionQueue(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.queue.queueMu.Lock()
	var removedIDs []string
	for _, qt := range s.queue.queuedBySession[sessionID] {
		removedIDs = append(removedIDs, qt.ID)
		delete(s.queue.queuedMetaByID, qt.ID)
	}
	hadSysEvents := len(s.queue.pendingSysEvents[sessionID]) > 0
	for _, rec := range s.queue.pendingSysEvents[sessionID] {
		removedIDs = append(removedIDs, rec.Event.ID)
	}
	delete(s.queue.queuedBySession, sessionID)
	delete(s.queue.pendingSysEvents, sessionID)
	delete(s.queue.joined, sessionID)
	delete(s.queue.drainingBySession, sessionID)
	delete(s.queue.drainMissed, sessionID)
	s.queue.queueMu.Unlock()
	for _, qid := range removedIDs {
		s.onQueuedSessionWakeDiscarded(qid)
	}
	if hadSysEvents {
		s.emitSystemEventsUpdated(sessionID, "")
	}
}

func (s *Service) enqueueSchedulerWakeTurn(sessionID, prompt string, opts agentproto.TurnOptions) error {
	_, err := s.enqueueSchedulerWakeTurnDetailed(sessionID, prompt, opts)
	return err
}

func (s *Service) enqueueSchedulerWakeTurnDetailed(sessionID, prompt string, opts agentproto.TurnOptions) (string, error) {
	evID, _, err := s.enqueuePendingSystemEvent(sessionID, prompt, opts, true, nil)
	return evID, err
}

func (s *Service) isSessionBusyForQueue(sessionID string, sess agentproto.Session) bool {
	if sess.Status == "running" {
		return true
	}
	return s.isSessionBackendBusyForQueue(sessionID)
}

func (s *Service) isSessionBusyForDrain(sessionID string, sess agentproto.Session) bool {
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
func (s *Service) EnqueueTurn(ctx context.Context, opts agentproto.StartTurnOptions) (agentproto.EnqueueTurnResult, error) {
	if err := s.checkSessionCreationPolicy(strings.TrimSpace(opts.SessionID)); err != nil {
		return agentproto.EnqueueTurnResult{}, err
	}
	sessionID := strings.TrimSpace(opts.SessionID)
	if sessionID == "" {
		return agentproto.EnqueueTurnResult{}, ErrSessionNotFound
	}
	trimmedPrompt := strings.TrimSpace(opts.Prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return agentproto.EnqueueTurnResult{}, errors.New("prompt must not be empty")
	}

	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.EnqueueTurnResult{}, ErrSessionNotFound
	}
	if sess.IsProviderNativeSubagent() {
		return agentproto.EnqueueTurnResult{}, errors.New("provider-native subagents run on their own")
	}

	cleanMedia = s.prepareSessionMediaForSend(sessionID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	s.queue.queueMu.Lock()
	if s.queue.queuedBySession == nil {
		s.queue.queuedBySession = make(map[string][]agentproto.QueuedTurn)
	}
	// Read again under the lock: a turn that ends meanwhile looks at the queue
	// once more after it made the session idle (see releaseSettledTurn).
	if latest, _, found := s.store.FindSession(sessionID); found {
		sess = latest
	}
	hasExistingQueue := sess.FolderWait != nil || len(s.queue.queuedBySession[sessionID]) > 0 || len(s.queue.pendingSysEvents[sessionID]) > 0 || s.queue.drainingBySession[sessionID]
	if !hasExistingQueue && !s.isSessionBusyForQueue(sessionID, sess) && s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		turnOpts := agentproto.TurnOptions{
			ClientMessageID: opts.ClientMessageID,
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
			Translation:     agentproto.UserMessageTranslation(opts.SkipTranslation),
		}
		if extra := strings.TrimSpace(opts.ExtraContext); extra != "" {
			turnOpts.UserTurnContext = append(turnOpts.UserTurnContext, extra)
		}
		startedSess, turnID, err := s.StartTurnWithOptions(ctx, sessionID, opts.Prompt, turnOpts)
		if err != nil && !errors.Is(err, agentproto.ErrResourcePaused) && !IsTurnInProgressError(err) {
			return agentproto.EnqueueTurnResult{}, err
		}
		if err == nil {
			return agentproto.EnqueueTurnResult{
				Session:     startedSess,
				QueuedTurns: s.QueuedTurns(sessionID),
				Dispatched:  true,
				TurnID:      turnID,
			}, nil
		}
		if latest, _, found := s.store.FindSession(sessionID); found {
			sess = latest
		}
		s.queue.queueMu.Lock()
	}

	qt := newQueuedTurn(opts, cleanAttachments, cleanMedia, cleanSkills, cleanMentions)
	next := append(slices.Clone(s.queue.queuedBySession[sessionID]), qt)
	if qt.Priority {
		next = append([]agentproto.QueuedTurn{qt}, next[:len(next)-1]...)
	}
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return agentproto.EnqueueTurnResult{}, err
	}
	snap := agentproto.CloneQueuedTurnSlice(next)
	s.queue.queueMu.Unlock()

	s.emitEvent(agentproto.SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	s.ensureDriverPendingWakeupQueueWatchers(sessionID)
	qtCopy := agentproto.CloneQueuedTurn(qt)
	return agentproto.EnqueueTurnResult{
		Session:     sess,
		Queued:      &qtCopy,
		QueuedTurns: snap,
	}, nil
}

// newQueuedTurn is a message as it waits in a session's queue.
func newQueuedTurn(opts agentproto.StartTurnOptions, attachments []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) agentproto.QueuedTurn {
	return agentproto.QueuedTurn{
		ID:              newID("qturn"),
		CreatedAtMs:     time.Now().UnixMilli(),
		Prompt:          opts.Prompt,
		ClientMessageID: strings.TrimSpace(opts.ClientMessageID),
		Engine:          strings.TrimSpace(opts.Engine),
		Model:           strings.TrimSpace(opts.Model),
		ReasoningEffort: strings.TrimSpace(opts.ReasoningEffort),
		RuntimeMode:     strings.TrimSpace(opts.RuntimeMode),
		ServiceTier:     strings.TrimSpace(opts.ServiceTier),
		Attachments:     attachments,
		Media:           media,
		Skills:          skills,
		Mentions:        mentions,
		Priority:        opts.Priority,
		ScheduledTaskID: strings.TrimSpace(opts.ScheduledTaskID),
		FreshContext:    opts.FreshContext,
		ExtraContext:    strings.TrimSpace(opts.ExtraContext),
		SkipTranslation: opts.SkipTranslation,
	}
}

// keepUnsentMessage puts a message whose turn could not start into the queue
// of its session, where it can be sent again, as the queue does with a
// message of its own that did not start.
func (s *Service) keepUnsentMessage(opts agentproto.StartTurnOptions) error {
	sessionID := strings.TrimSpace(opts.SessionID)
	attachments, media := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	qt := newQueuedTurn(opts, attachments, media, normalizeSkillInputs(opts.Skills), normalizeMentionInputs(opts.Mentions))
	s.queue.queueMu.Lock()
	if s.queue.queuedBySession == nil {
		s.queue.queuedBySession = make(map[string][]agentproto.QueuedTurn)
	}
	err := s.replaceQueuedTurnsLocked(sessionID, append(slices.Clone(s.queue.queuedBySession[sessionID]), qt))
	s.queue.queueMu.Unlock()
	if err == nil {
		s.emitEvent(agentproto.SessionEvent{Type: "queue_updated", SessionID: sessionID})
	}
	return err
}

// RemoveQueuedTurn removes queueID from sessionID's pending queue. A waiting
// notice from another chat goes the same way (removeSystemEvent).
func (s *Service) RemoveQueuedTurn(sessionID, queueID string) (agentproto.QueuedTurn, []agentproto.QueuedTurn, bool, error) {
	sessionID = strings.TrimSpace(sessionID)
	queueID = strings.TrimSpace(queueID)
	if sessionID == "" {
		return agentproto.QueuedTurn{}, nil, false, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.QueuedTurn{}, nil, false, ErrSessionNotFound
	}
	if queueID == "" {
		return agentproto.QueuedTurn{}, s.QueuedTurns(sessionID), false, nil
	}
	if strings.HasPrefix(queueID, systemEventIDPrefix+"-") {
		found, err := s.removeSystemEvent(sess, queueID)
		return agentproto.QueuedTurn{}, s.QueuedTurns(sessionID), found, err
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
		snap := agentproto.CloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return agentproto.QueuedTurn{}, snap, false, nil
	}
	removed := agentproto.CloneQueuedTurn(cur[idx])
	next := slices.Delete(slices.Clone(cur), idx, idx+1)
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return agentproto.QueuedTurn{}, nil, false, err
	}
	delete(s.queue.queuedMetaByID, removed.ID)
	snap := agentproto.CloneQueuedTurnSlice(next)
	s.queue.queueMu.Unlock()
	s.onQueuedSessionWakeDiscarded(removed.ID)

	s.emitEvent(agentproto.SessionEvent{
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
	from := slices.IndexFunc(queue, func(item agentproto.QueuedTurn) bool { return item.ID == queueID })
	to := slices.IndexFunc(queue, func(item agentproto.QueuedTurn) bool { return item.ID == targetID })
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

	s.emitEvent(agentproto.SessionEvent{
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
// A waiting notice from another chat goes the same way (steerSystemEvent).
func (s *Service) SteerQueuedTurn(ctx context.Context, sessionID, queueID string) (agentproto.SteerQueuedTurnResult, error) {
	if err := s.checkSessionCreationPolicy(strings.TrimSpace(sessionID)); err != nil {
		return agentproto.SteerQueuedTurnResult{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	queueID = strings.TrimSpace(queueID)
	if sessionID == "" {
		return agentproto.SteerQueuedTurnResult{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.SteerQueuedTurnResult{}, ErrSessionNotFound
	}
	if queueID == "" {
		return agentproto.SteerQueuedTurnResult{}, errors.New("queue_id is required")
	}
	if strings.HasPrefix(queueID, systemEventIDPrefix+"-") {
		return s.steerSystemEvent(ctx, sess, queueID)
	}

	s.queue.queueMu.Lock()
	if !s.resourceTurnAllowed(sessionID, "") {
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{}, agentproto.ErrResourcePaused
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
		snap := agentproto.CloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("queued message not found")
	}
	qt := agentproto.CloneQueuedTurn(cur[origIdx])
	if qt.FreshContext && s.isSessionBusyForQueue(sessionID, sess) {
		snap := agentproto.CloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("fresh-context turns cannot be steered into an active turn")
	}
	busyForSteer := s.isSessionBusyForQueue(sessionID, sess)
	s.queue.queueMu.Unlock()

	if busyForSteer {
		if res, handled, err := s.tryPromoteNonSteerableQueuedTurn(ctx, sess, sessionID, queueID, qt); handled {
			return res, err
		}
	} else if soon, err := s.FolderPrompt(ctx, sessionID, "", agentproto.TurnOptions{RuntimeMode: qt.RuntimeMode}); err != nil {
		return agentproto.SteerQueuedTurnResult{}, err
	} else if !soon {
		return s.askForFolderNow(sessionID, queueID)
	}

	s.queue.queueMu.Lock()
	cur = s.queue.queuedBySession[sessionID]
	origIdx = -1
	for i, item := range cur {
		if item.ID == queueID {
			origIdx = i
			break
		}
	}
	if origIdx < 0 {
		snap := agentproto.CloneQueuedTurnSlice(cur)
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, errors.New("queued message not found")
	}
	qt = agentproto.CloneQueuedTurn(cur[origIdx])
	next := slices.Delete(slices.Clone(cur), origIdx, origIdx+1)
	if err := s.replaceQueuedTurnsLocked(sessionID, next); err != nil {
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{}, err
	}
	s.queue.queueMu.Unlock()

	s.emitEvent(agentproto.SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})

	steerOpts := qt.ToStartTurnOptions(sessionID)
	sentPrompt, _, err := s.transformTurnPrompt(ctx, sessionID, steerOpts.Engine, steerOpts.Prompt, steerOpts.SkipTranslation)
	var updatedSess agentproto.Session
	var turnID string
	var steered bool
	if err == nil {
		steerOpts.Prompt = sentPrompt
		updatedSess, turnID, steered, err = s.SteerTurnDetailed(ctx, steerOpts)
	}
	if err != nil {
		s.queue.queueMu.Lock()
		if s.queue.queuedBySession == nil {
			s.queue.queuedBySession = make(map[string][]agentproto.QueuedTurn)
		}
		curAfter := s.queue.queuedBySession[sessionID]
		insertAt := min(origIdx, len(curAfter))
		restored := slices.Insert(slices.Clone(curAfter), insertAt, qt)
		err = errors.Join(err, s.replaceQueuedTurnsLocked(sessionID, restored))
		s.queue.queueMu.Unlock()

		s.emitEvent(agentproto.SessionEvent{
			Type:      "queue_updated",
			SessionID: sessionID,
			ThreadID:  sess.ActiveNativeThreadID(),
		})
		if isFolderSilent(err) && waitsForFolder(sess) {
			return s.askForFolderNow(sessionID, queueID)
		}
		return agentproto.SteerQueuedTurnResult{}, err
	}

	s.onQueuedSessionWakeDispatched(qt.ID)
	return agentproto.SteerQueuedTurnResult{
		Session:     updatedSess,
		TurnID:      turnID,
		Steered:     steered,
		QueuedTurns: s.QueuedTurns(sessionID),
	}, nil
}

func (s *Service) tryPromoteNonSteerableQueuedTurn(
	ctx context.Context,
	sess agentproto.Session,
	sessionID string,
	queueID string,
	qt agentproto.QueuedTurn,
) (agentproto.SteerQueuedTurnResult, bool, error) {
	isCmd := isNativeSlashCommandPrompt(qt.Prompt)
	needsOwnTurn := false
	if !isCmd {
		if livePS := s.activeProviderSession(sessionID); livePS != nil && livePS.Alive() {
			if checker, ok := livePS.(steerOwnTurnChecker); ok {
				qtSkills := qt.Skills
				if _, proj, okProj := s.store.FindSession(sessionID); okProj {
					qtSkills = s.ResolveInlinePromptSkills(s.resolveSessionCwd(sess, proj), qt.Prompt, qt.Skills)
				}
				needsOwnTurn = checker.SteerNeedsOwnTurn(ctx, ProviderTurnRequest{
					SessionID: sessionID,
					Prompt:    qt.Prompt,
					RawPrompt: qt.Prompt,
					Skills:    normalizeSkillInputs(qtSkills),
					Mentions:  qt.Mentions,
				})
			}
		}
	}
	if !isCmd && !needsOwnTurn {
		return agentproto.SteerQueuedTurnResult{}, false, nil
	}
	s.queue.queueMu.Lock()
	curNow := s.queue.queuedBySession[sessionID]
	curIdx := -1
	for i, item := range curNow {
		if item.ID == queueID {
			curIdx = i
			break
		}
	}
	if curIdx < 0 {
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{}, false, nil
	}
	if curIdx == 0 {
		snap := agentproto.CloneQueuedTurnSlice(curNow)
		s.queue.queueMu.Unlock()
		if isCmd {
			return agentproto.SteerQueuedTurnResult{
				Session:     sess,
				QueuedTurns: snap,
			}, true, errors.New("Commands can't be sent into a running turn; it will run next.")
		}
		return agentproto.SteerQueuedTurnResult{
			Session:     sess,
			QueuedTurns: snap,
		}, true, ErrSteerNeedsOwnTurn
	}
	movedItem := agentproto.CloneQueuedTurn(curNow[curIdx])
	moved := slices.Insert(slices.Delete(slices.Clone(curNow), curIdx, curIdx+1), 0, movedItem)
	if err := s.replaceQueuedTurnsLocked(sessionID, moved); err != nil {
		s.queue.queueMu.Unlock()
		return agentproto.SteerQueuedTurnResult{}, true, err
	}
	snap := agentproto.CloneQueuedTurnSlice(moved)
	s.queue.queueMu.Unlock()
	s.emitEvent(agentproto.SessionEvent{
		Type:      "queue_updated",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return agentproto.SteerQueuedTurnResult{
		Session:     sess,
		QueuedTurns: snap,
	}, true, nil
}

// leadingArrivalCount reports how many items at the head of ids were added
// after baselineIDs was captured. Priority sends prepend to the queue, so
// those arrivals sit ahead of everything already queued and must stay ahead of
// restored work. With an empty baseline the leading priority run is the set of
// prepended arrivals and everything after it was appended.
func leadingArrivalCount(ids, baselineIDs []string, priority []bool) int {
	if len(ids) == 0 {
		return 0
	}
	if len(baselineIDs) == 0 {
		n := 0
		for n < len(ids) && priority[n] {
			n++
		}
		return n
	}
	seen := make(map[string]struct{}, len(baselineIDs))
	for _, id := range baselineIDs {
		seen[id] = struct{}{}
	}
	for n, id := range ids {
		if _, ok := seen[id]; ok {
			return n
		}
	}
	// Every baseline item was removed while the start was failing; fall back
	// to the priority prefix, which is what prepends produce.
	n := 0
	for n < len(ids) && priority[n] {
		n++
	}
	return n
}

func leadingSystemEventArrivals(cur, baseline []pendingSystemEventRecord) int {
	ids := make([]string, len(cur))
	priority := make([]bool, len(cur))
	for i := range cur {
		ids[i] = cur[i].Event.ID
		priority[i] = cur[i].Priority
	}
	baselineIDs := make([]string, len(baseline))
	for i := range baseline {
		baselineIDs[i] = baseline[i].Event.ID
	}
	return leadingArrivalCount(ids, baselineIDs, priority)
}

func leadingQueuedTurnArrivals(cur, baseline []agentproto.QueuedTurn) int {
	ids := make([]string, len(cur))
	priority := make([]bool, len(cur))
	for i := range cur {
		ids[i] = cur[i].ID
		priority[i] = cur[i].Priority
	}
	baselineIDs := make([]string, len(baseline))
	for i := range baseline {
		baselineIDs[i] = baseline[i].ID
	}
	return leadingArrivalCount(ids, baselineIDs, priority)
}

func (s *Service) drainNextQueuedTurn(sessionID string) {
	s.drainQueue(context.Background(), sessionID, false)
}

// drainQueue is drainNextQueuedTurn with a context that a person can stop while
// the message waits for the project's computer. After lastTry a computer that
// does not answer is an error like any other.
func (s *Service) drainQueue(ctx context.Context, sessionID string, lastTry bool) {
	if s == nil || sessionID == "" {
		return
	}
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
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
		// The turn that is being started may be over already, and ask for the
		// next message. Whoever starts it looks again afterwards.
		if s.queue.drainMissed == nil {
			s.queue.drainMissed = make(map[string]bool)
		}
		s.queue.drainMissed[sessionID] = true
		s.queue.queueMu.Unlock()
		return
	}
	if (len(s.queue.queuedBySession[sessionID]) == 0 && len(s.queue.pendingSysEvents[sessionID]) == 0) || s.isSessionBusyForDrain(sessionID, sess) {
		busy := s.isSessionBusyForDrain(sessionID, sess)
		s.queue.queueMu.Unlock()
		if !busy {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "", "")
			s.triggerSessionWakeOnDone(sessionID, "completed", "")
		}
		return
	}
	s.queue.drainingBySession[sessionID] = true
	sysBatch, userQT, metaOpts, hasMeta, hasCandidate, popErr := s.popNextDrainCandidateLocked(sessionID)
	if popErr != nil || !hasCandidate {
		delete(s.queue.drainingBySession, sessionID)
		s.queue.queueMu.Unlock()
		if popErr != nil {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "error", popErr.Error())
			s.triggerSessionWakeOnDone(sessionID, "failed", popErr.Error())
		} else {
			s.releaseHeldTurnCompletion(sessionID, 0, false, "", "")
			s.triggerSessionWakeOnDone(sessionID, "completed", "")
		}
		return
	}
	// Snapshot what stays queued behind the popped candidate so a failed start
	// can restore the candidate to its original slot without burying priority
	// sends that arrive while the start is failing.
	restSys := slices.Clone(s.queue.pendingSysEvents[sessionID])
	restUser := slices.Clone(s.queue.queuedBySession[sessionID])
	s.queue.queueMu.Unlock()

	drainAgain, started := false, false
	var drainErr error
	defer func() {
		s.queue.queueMu.Lock()
		drainAgain = drainAgain || started && s.queue.drainMissed[sessionID]
		delete(s.queue.drainingBySession, sessionID)
		delete(s.queue.drainMissed, sessionID)
		s.queue.queueMu.Unlock()
		if drainAgain {
			go s.drainNextQueuedTurn(sessionID)
			return
		}
		switch {
		case started:
			// A completion that is held by now belongs to the turn that was just
			// started, which may be over already. Its own end releases it.
		case drainErr != nil:
			s.releaseHeldTurnCompletion(sessionID, 0, false, "error", drainErr.Error())
			s.triggerSessionWakeOnDone(sessionID, "failed", drainErr.Error())
		default:
			s.releaseHeldTurnCompletion(sessionID, 0, false, "", "")
		}
		if s.activeTurnCount() == 0 {
			s.maybeRecycleDeferredDaemonAsync()
		}
	}()

	if len(sysBatch) > 0 {
		started, drainAgain, drainErr = s.drainPendingSystemEvents(sessionID, sess, sysBatch, restSys)
		return
	}
	qt := *userQT

	dispatchedItemID := "queued-" + qt.ID
	userItem := agentproto.TurnItem{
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
	s.emitEvent(agentproto.SessionEvent{
		Type:      "queued_turn_dispatched",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
		ItemID:    dispatchedItemID,
		Text:      qt.Prompt,
		Item:      &userItem,
	})

	turnOpts := qt.ToTurnOptions()
	if hasMeta {
		turnOpts = metaOpts
	}
	if turnOpts.IsSchedulerTurn {
		turnOpts.Translation = agentproto.TranslationSkip
	} else {
		turnOpts.Translation = agentproto.UserMessageTranslation(qt.SkipTranslation)
	}
	_, turnID, err := s.StartTurnWithOptions(ctx, sessionID, qt.Prompt, turnOpts)
	if err != nil {
		command := agentproto.ParseGoalCommand(
			qt.Prompt,
			len(qt.Attachments) > 0 || len(qt.Media) > 0 || len(qt.Skills) > 0,
		)
		if command != nil && errors.Is(err, agentproto.ErrNoGoal) {
			s.emitEvent(agentproto.SessionEvent{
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
		drainErr = s.requeueUnsentTurn(ctx, sess, unsentTurn{turn: qt, opts: metaOpts, hasOpts: hasMeta, behind: restUser, lastTry: lastTry}, err)
		return
	}
	started = turnID != ""
	s.endFolderWait(sessionID)
	s.onQueuedSessionWakeDispatched(qt.ID)
	if turnID == "" {
		s.emitEvent(agentproto.SessionEvent{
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

// unsentTurn is a queued message whose turn did not start.
type unsentTurn struct {
	turn    agentproto.QueuedTurn
	opts    agentproto.TurnOptions
	hasOpts bool
	// behind is what stayed queued when the message was taken out.
	behind  []agentproto.QueuedTurn
	lastTry bool
}

// requeueUnsentTurn puts a message back in its place after its turn did not
// start with err. It returns the error to report, which is none for a message
// that the user stopped or that waits for the project's computer.
func (s *Service) requeueUnsentTurn(ctx context.Context, sess agentproto.Session, unsent unsentTurn, err error) error {
	sessionID, qt := sess.ID, unsent.turn
	stopped := folderWaitStopped(ctx)
	waits := !stopped && !unsent.lastTry && isFolderSilent(err) && waitsForFolder(sess)
	report, shown := err, err.Error()
	if stopped || waits {
		report, shown = nil, ""
	}
	if !errors.Is(err, agentproto.ErrResourceTurnStartUnconfirmed) {
		s.queue.queueMu.Lock()
		if s.queue.queuedBySession == nil {
			s.queue.queuedBySession = make(map[string][]agentproto.QueuedTurn)
		}
		cur := s.queue.queuedBySession[sessionID]
		lead := leadingQueuedTurnArrivals(cur, unsent.behind)
		restored := make([]agentproto.QueuedTurn, 0, len(cur)+1)
		restored = append(restored, cur[:lead]...)
		restored = append(restored, qt)
		restored = append(restored, cur[lead:]...)
		if unsent.hasOpts {
			s.queue.queuedMetaByID[qt.ID] = unsent.opts
		}
		report = errors.Join(report, s.replaceQueuedTurnsLocked(sessionID, restored))
		s.queue.queueMu.Unlock()
	}

	s.emitEvent(agentproto.SessionEvent{
		Type:      "queued_turn_failed",
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
		ItemID:    "queued-" + qt.ID,
		Error:     shown,
	})
	if waits {
		s.markFolderWait(sessionID)
		s.keepFolderQueue(sessionID)
		s.startFolderWait(sessionID, folderAskFirst)
	} else {
		s.endFolderWait(sessionID)
	}
	return report
}

func (s *Service) hasQueuedPriorityTurn(sessionID string) bool {
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	sys := s.queue.pendingSysEvents[sessionID]
	if len(sys) > 0 && sys[0].Priority {
		return true
	}
	queue := s.queue.queuedBySession[sessionID]
	return len(queue) > 0 && queue[0].Priority
}
