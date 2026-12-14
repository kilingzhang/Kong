//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"sort"
	"strings"
	"unicode/utf8"
)

func (s *Service) executeScheduledTask(ctx context.Context, snapshot agentproto.ScheduledTask, trigger string, promptOverride string) (agentproto.ScheduledTask, string, error) {
	m := s.schedTasks
	startedAt := s.currentTime()
	startedAtISO := agentproto.FormatScheduledISO(startedAt)

	m.mu.Lock()
	if m.activeRuns[snapshot.ID] {
		m.mu.Unlock()
		if trigger != "scheduled" {
			return agentproto.ScheduledTask{}, "", ErrScheduledTaskRunning
		}
		return snapshot, "", nil
	}
	m.activeRuns[snapshot.ID] = true
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.activeRuns, snapshot.ID)
		m.mu.Unlock()
	}()

	// Re-read live row so deleted, paused, or postponed tasks cannot fire.
	m.mu.Lock()
	rec, ok := m.tasks[snapshot.ID]
	if !ok {
		m.mu.Unlock()
		if trigger != "scheduled" {
			return agentproto.ScheduledTask{}, "", ErrScheduledTaskNotFound
		}
		return snapshot, "", nil
	}
	active := s.decorateTaskLocked(rec)
	if trigger == "scheduled" {
		dueAt, parsedOK := agentproto.ParseScheduledISO(active.NextRunAt)
		if !active.Enabled || !parsedOK || dueAt.After(startedAt) {
			m.mu.Unlock()
			return active, "", nil
		}
	}
	m.mu.Unlock()

	// Anti-pileup & held occurrence detection for bound recurring tasks.
	if trigger == "scheduled" && active.Schedule.Type != agentproto.ScheduleTypeOnce && active.SessionID != "" {
		occ := s.queuedOccurrenceStatus(active.ID, active.SessionID)
		if occ != "" {
			errMsg := ""
			if occ == "held" {
				errMsg = agentproto.HeldScheduledOccurrenceError
			}
			s.rescheduleMissedTask(active, startedAt, errMsg)
			return active, "", nil
		}
	}

	// A heartbeat wakes its bot only when something changed that matters.
	var heartbeat *botHeartbeatPlan
	if promptOverride == "" && s.isBotHeartbeat(active) {
		plan := s.planBotHeartbeat(ctx, active, trigger == "manual")
		if !plan.wake {
			s.finishBotHeartbeat(plan, false)
			if trigger == "scheduled" {
				s.rescheduleMissedTask(active, startedAt, "")
			}
			return active, "", nil
		}
		promptOverride = plan.prompt
		heartbeat = &plan
	}

	// Mark running.
	m.mu.Lock()
	rec, ok = m.tasks[active.ID]
	if !ok {
		m.mu.Unlock()
		return active, "", ErrScheduledTaskNotFound
	}
	rec.Task.UpdatedAt = startedAtISO
	rec.Task.LastRunAt = startedAtISO
	rec.Task.LastRunSessionID = ""
	rec.Task.LastRunStatus = agentproto.ScheduledRunStatusRunning
	rec.Task.LastRunError = ""
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
	s.notifyScheduledTasksChanged()

	prompt := active.Prompt
	if promptOverride != "" {
		prompt = promptOverride
	}
	threadMode := agentproto.EffectiveScheduledTaskThreadMode(active.ThreadMode, active.SessionID)

	sessionID, turnID, dispatchErr := s.dispatchScheduledTaskRun(ctx, active, threadMode, botRoutinePrompt(active, prompt))
	s.recordBotRoutineDispatchFailure(active, dispatchErr)
	if heartbeat != nil {
		s.finishBotHeartbeat(*heartbeat, dispatchErr == nil)
	}

	completedAt := s.currentTime()
	completedAtISO := agentproto.FormatScheduledISO(completedAt)
	status := agentproto.ScheduledRunStatusSucceeded
	errText := ""
	if dispatchErr != nil {
		status = agentproto.ScheduledRunStatusFailed
		errText = dispatchErr.Error()
	}

	m.mu.Lock()
	rec, exists := m.tasks[active.ID]
	var out agentproto.ScheduledTask
	if exists && rec.Task.LastRunStatus == agentproto.ScheduledRunStatusRunning && rec.Task.LastRunAt == startedAtISO {
		rec.Task.UpdatedAt = completedAtISO
		rec.Task.LastRunStatus = status
		rec.Task.LastRunError = errText
		if sessionID != "" {
			rec.Task.LastRunSessionID = sessionID
		}
		rec.Task.RunCount++
		if rec.Task.Enabled {
			// A manual run before a one-time run's scheduled instant must not consume it.
			nextBase := completedAt
			if rec.Task.Schedule.Type == agentproto.ScheduleTypeOnce {
				nextBase = startedAt
			}
			if next := agentproto.NextScheduledRunAt(rec.Task.Schedule, nextBase); next != nil {
				rec.Task.NextRunAt = agentproto.FormatScheduledISO(*next)
			} else {
				rec.Task.NextRunAt = ""
			}
		} else {
			rec.Task.NextRunAt = ""
		}
		_ = s.saveScheduledTasksLocked()
		out = s.decorateTaskLocked(rec)
	} else if exists {
		out = s.decorateTaskLocked(rec)
	} else {
		out = active
	}

	if dispatchErr == nil && sessionID != "" && turnID != "" {
		tracked := trackedScheduledTurn{
			taskID:       active.ID,
			startedAtISO: startedAtISO,
			isOnce:       active.Schedule.Type == agentproto.ScheduleTypeOnce,
		}
		if tracked.isOnce {
			if runAt, ok := agentproto.ParseScheduledISO(active.Schedule.RunAt); ok {
				tracked.onceRunAt = runAt
			}
		}
		key := sessionID + "\x00" + turnID
		m.trackedTurns[key] = tracked
		if m.trackedSessionIndex[sessionID] == nil {
			m.trackedSessionIndex[sessionID] = make(map[string]struct{})
		}
		m.trackedSessionIndex[sessionID][key] = struct{}{}
	}
	m.mu.Unlock()

	s.notifyScheduledTasksChanged()
	return out, sessionID, nil
}

func (s *Service) dispatchScheduledTaskRun(ctx context.Context, task agentproto.ScheduledTask, threadMode, prompt string) (sessionID, turnID string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	// Bound session dispatch (continue or fresh_session with existing session_id).
	if task.SessionID != "" && threadMode != agentproto.ScheduledThreadModeNewThread {
		if snap, tagged, tagErr := s.store.SetSessionScheduledTaskID(task.SessionID, task.ID); tagErr == nil && tagged {
			s.notifyIndexChanged(snap)
		}
		res, enqErr := s.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID:       task.SessionID,
			Prompt:          prompt,
			ScheduledTaskID: task.ID,
			FreshContext:    threadMode == agentproto.ScheduledThreadModeFreshSession,
			SkipTranslation: true,
		})
		if enqErr != nil {
			return "", "", enqErr
		}
		return task.SessionID, res.TurnID, nil
	}

	// Launch a new session (either new_thread mode, or first run of an unbound continue/fresh_session task).
	proj, ok := s.store.FindProject(task.ProjectID)
	if !ok {
		return "", "", ErrProjectNotFound
	}

	sess, createErr := s.createScheduledTaskSession(ctx, task, proj)
	if createErr != nil {
		return "", "", createErr
	}

	// Auto-bind first-run session for continue / fresh_session modes.
	if threadMode != agentproto.ScheduledThreadModeNewThread {
		s.bindScheduledTaskSession(task, sess.ID)
	}

	_, tid, turnErr := s.StartTurnWithOptions(ctx, sess.ID, prompt, agentproto.TurnOptions{
		Engine:          task.Engine,
		Model:           task.Model,
		ReasoningEffort: task.ReasoningEffort,
		ServiceTier:     task.ServiceTier,
		RuntimeMode:     task.RuntimeMode,
		TitleSeed:       task.Title,
		ScheduledTaskID: task.ID,
		SkipTranslation: true,
	})
	if turnErr != nil {
		return sess.ID, "", turnErr
	}
	return sess.ID, tid, nil
}

func (s *Service) bindScheduledTaskSession(task agentproto.ScheduledTask, sessionID string) {
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[task.ID]
	changed := false
	if ok && rec.Task.CreatedAt == task.CreatedAt && rec.Task.ProjectID == task.ProjectID &&
		rec.Task.SessionID == "" && agentproto.EffectiveScheduledTaskThreadMode(rec.Task.ThreadMode, "") != agentproto.ScheduledThreadModeNewThread {
		rec.Task.SessionID = sessionID
		_ = s.saveScheduledTasksLocked()
		changed = true
	}
	m.mu.Unlock()
	if changed {
		// Guard against a session deleted while binding landed.
		if _, _, stillExists := s.store.FindSessionAny(sessionID); !stillExists {
			s.DeleteScheduledTasksForSession(sessionID)
			return
		}
		s.notifyScheduledTasksChanged()
	}
}

// handleScheduledTaskTurnCompleted records asynchronous provider turn outcomes for dispatched scheduled runs
// and auto-deletes spent one-time tasks after successful completion (leaving the conversation thread intact).
func (s *Service) handleScheduledTaskTurnCompleted(sessionID, turnID, turnStatus, errMsg string) {
	if s == nil || s.schedTasks == nil || sessionID == "" {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	key := sessionID + "\x00" + turnID
	tracked, ok := m.trackedTurns[key]
	if !ok {
		// Fallback: if turnID was empty or mismatched, match any single tracked turn on this session.
		if keys := m.trackedSessionIndex[sessionID]; len(keys) == 1 {
			for k := range keys {
				key = k
				tracked = m.trackedTurns[k]
				ok = true
			}
		}
	}
	if !ok {
		m.mu.Unlock()
		s.writeBackManualScheduledContinuation(sessionID, turnStatus)
		return
	}
	delete(m.trackedTurns, key)
	if set := m.trackedSessionIndex[sessionID]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(m.trackedSessionIndex, sessionID)
		}
	}

	changed := false
	rec, exists := m.tasks[tracked.taskID]
	if exists && rec.Task.LastRunAt == tracked.startedAtISO {
		switch strings.ToLower(strings.TrimSpace(turnStatus)) {
		case "completed", "idle", "":
			if tracked.isOnce && rec.Task.LastRunStatus == agentproto.ScheduledRunStatusSucceeded && rec.Task.NextRunAt == "" {
				if started, ok := agentproto.ParseScheduledISO(rec.Task.LastRunAt); ok && !started.Before(tracked.onceRunAt) {
					m.forgetTaskLocked(tracked.taskID)
					_ = s.saveScheduledTasksLocked()
					changed = true
				}
			}
		default:
			reason := strings.TrimSpace(errMsg)
			if reason == "" {
				switch strings.ToLower(strings.TrimSpace(turnStatus)) {
				case "interrupted":
					reason = "The run was stopped."
				case "cancelled":
					reason = "The run was cancelled."
				default:
					reason = "The run failed."
				}
			}
			if rec.Task.LastRunStatus == agentproto.ScheduledRunStatusSucceeded ||
				(rec.Task.LastRunStatus == agentproto.ScheduledRunStatusFailed && rec.Task.LastRunError == agentproto.HeldScheduledOccurrenceError) {
				rec.Task.LastRunStatus = agentproto.ScheduledRunStatusFailed
				rec.Task.LastRunError = reason
				_ = s.saveScheduledTasksLocked()
				changed = true
			}
		}
	}
	m.mu.Unlock()
	if changed {
		s.notifyScheduledTasksChanged()
	}
	s.rescheduleScheduledTasks()
}

// writeBackManualScheduledContinuation clears a failed run after the user resumes its
// run session by hand and that turn completes successfully.
func (s *Service) writeBackManualScheduledContinuation(sessionID, turnStatus string) {
	if s == nil || s.schedTasks == nil || sessionID == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(turnStatus)) {
	case "completed", "idle", "":
	default:
		return
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return
	}
	taskID := strings.TrimSpace(sess.ScheduledTaskID)
	if taskID == "" {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	rec, exists := m.tasks[taskID]
	changed := false
	if exists && rec.Task.LastRunSessionID == sessionID &&
		rec.Task.LastRunStatus == agentproto.ScheduledRunStatusFailed {
		rec.Task.UpdatedAt = agentproto.FormatScheduledISO(s.currentTime())
		rec.Task.LastRunStatus = agentproto.ScheduledRunStatusSucceeded
		rec.Task.LastRunError = ""
		_ = s.saveScheduledTasksLocked()
		changed = true
	}
	m.mu.Unlock()
	if changed {
		s.notifyScheduledTasksChanged()
	}
}

// RecordScheduledTurnAttribution persists scheduled-task / fresh-context metadata for (sessionID, turnID)
// so both live events and future HydrateSession calls render folded automation prompts and fresh-context dividers.
func (s *Service) RecordScheduledTurnAttribution(sessionID, turnID, taskID string, freshContext bool) {
	if s == nil || s.schedTasks == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	turnID = strings.TrimSpace(turnID)
	taskID = strings.TrimSpace(taskID)
	if sessionID == "" || turnID == "" || (taskID == "" && !freshContext) {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	title := ""
	if taskID != "" {
		if rec, ok := m.tasks[taskID]; ok {
			title = rec.Task.Title
		}
	}
	if m.turnAttributions == nil {
		m.turnAttributions = make(map[string]persistedScheduledTurnAttribution)
	}
	key := sessionID + "\x00" + turnID
	m.turnAttributions[key] = persistedScheduledTurnAttribution{
		SessionID:    sessionID,
		TurnID:       turnID,
		TaskID:       taskID,
		TaskTitle:    title,
		FreshContext: freshContext,
		CreatedAtMs:  s.currentTime().UnixMilli(),
	}
	if len(m.turnAttributions) > maxPersistedTurnAttributions+50 {
		list := make([]persistedScheduledTurnAttribution, 0, len(m.turnAttributions))
		for _, a := range m.turnAttributions {
			list = append(list, a)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].CreatedAtMs > list[j].CreatedAtMs })
		m.turnAttributions = make(map[string]persistedScheduledTurnAttribution, maxPersistedTurnAttributions)
		for i := 0; i < len(list) && i < maxPersistedTurnAttributions; i++ {
			m.turnAttributions[list[i].SessionID+"\x00"+list[i].TurnID] = list[i]
		}
	}
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
}

// DecorateTurnItemAttribution stamps the starting client message id and
// scheduled-task and fresh-context metadata onto a turn's opening user item.
func (s *Service) DecorateTurnItemAttribution(sessionID, turnID string, item *agentproto.TurnItem) {
	if s == nil || item == nil || item.Kind != "user" {
		return
	}
	if normalizeWorktreeHandoffTurnItem(item) || normalizeSystemEventTurnItem(item) {
		return
	}
	if item.Phase == "steer" || s.normalizeSubagentWakeTurnItem(sessionID, turnID, item) {
		return
	}
	if cid := s.ClientMessageIDForTurn(sessionID, turnID); cid != "" {
		item.ClientMessageID = cid
	}
	if s.schedTasks == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	turnID = strings.TrimSpace(turnID)
	if sessionID == "" || turnID == "" {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	attr, ok := m.turnAttributions[sessionID+"\x00"+turnID]
	if ok && attr.TaskID != "" {
		if rec, exists := m.tasks[attr.TaskID]; exists && strings.TrimSpace(rec.Task.Title) != "" {
			attr.TaskTitle = rec.Task.Title
		}
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	if attr.TaskID != "" {
		item.ScheduledTaskID = attr.TaskID
	}
	if attr.TaskTitle != "" {
		item.ScheduledTaskTitle = attr.TaskTitle
	}
	if attr.FreshContext {
		item.FreshContext = true
	}
}

// DecorateHydrateResultAttribution stamps persisted scheduled-task & fresh-context metadata onto hydrated user turns.
func (s *Service) DecorateHydrateResultAttribution(res *agentproto.HydrateResult) {
	if s == nil || res == nil || len(res.Turns) == 0 {
		return
	}
	sessionID := strings.TrimSpace(res.Session.ID)
	if sessionID == "" {
		return
	}
	for ti := range res.Turns {
		turn := &res.Turns[ti]
		decoratedPrimary := false
		for ii := range turn.Items {
			if turn.Items[ii].Kind != "user" {
				continue
			}
			if turn.Items[ii].Phase == "steer" {
				if !normalizeWorktreeHandoffTurnItem(&turn.Items[ii]) {
					normalizeSystemEventTurnItem(&turn.Items[ii])
				}
				continue
			}
			if !decoratedPrimary {
				s.DecorateTurnItemAttribution(sessionID, turn.TurnID, &turn.Items[ii])
				decoratedPrimary = true
			}
		}
	}
}

// --- Webhook Trigger, Deduplication, Coalescing, Rate-Limiting & Delivery Logs ---

func truncateWebhookUTF8Bytes(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

func webhookDeliveryBucket(outcome, errMsg string) string {
	switch outcome {
	case agentproto.WebhookOutcomeFiltered:
		return "filtered"
	case agentproto.WebhookOutcomeDuplicate, agentproto.WebhookOutcomeCoalesced, agentproto.WebhookOutcomeRateLimited:
		return "dedupe"
	default:
		if errMsg == webhookPromptTooLongErr {
			return "dedupe"
		}
		return "main"
	}
}
