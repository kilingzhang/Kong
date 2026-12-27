//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"sort"
	"strings"
	"time"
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
		delete(m.endedEarly, snapshot.ID)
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

	active, skip := s.issueForRun(ctx, active)
	if skip != "" {
		if trigger != "scheduled" {
			return active, "", errors.New(skip)
		}
		return s.skipScheduledRunFor(active, startedAt, skip), "", nil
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
	rec.Task.LastRunSessionID, rec.Task.LastRunSessionHost = "", ""
	rec.Task.LastRunFlow, rec.Task.LastRunFlowHost = "", ""
	rec.Task.LastRunStatus = agentproto.ScheduledRunStatusRunning
	rec.Task.LastRunError = ""
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
	s.notifyScheduledTasksChanged()

	prompt := active.Prompt
	if promptOverride != "" {
		prompt = promptOverride
	}
	device, started, dispatchErr := s.dispatchScheduledTaskRun(ctx, agentproto.ScheduledRun{
		ID: newID("srun"), Task: active, Prompt: prompt, Repeats: trigger == "scheduled" && active.Schedule.Type != agentproto.ScheduleTypeOnce,
	})
	if dispatchErr == nil && started.Error != "" {
		dispatchErr = errors.New(started.Error)
	}
	if started.Waiting != "" {
		s.skipScheduledRun(active, startedAt, started.Waiting)
		return active, "", nil
	}
	if dispatchErr == nil && started.Busy {
		s.takeBackScheduledRun(active, startedAt)
		if trigger != "scheduled" {
			s.notifyScheduledTasksChanged()
			return active, "", errors.New(flowBusy)
		}
		active.LastRunFlow, active.LastRunFlowHost = started.FlowID, device
		return s.skipScheduledRunFor(active, startedAt, flowBusy), "", nil
	}
	sessionID, turnID := started.SessionID, started.TurnID
	if sessionID != "" && active.SessionID == "" {
		s.bindScheduledTaskSession(active, device, sessionID)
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
	if dispatchErr == nil && sessionID != "" && turnID != "" {
		tracked := trackedScheduledTurn{
			TaskID: active.ID, SessionID: sessionID, TurnID: turnID, StartedAt: startedAtISO,
			Once: active.Schedule.Type == agentproto.ScheduleTypeOnce, Elsewhere: device != "",
		}
		if tracked.Once {
			tracked.OnceRunAt, _ = agentproto.ParseScheduledISO(active.Schedule.RunAt)
		}
		m.trackLocked(tracked)
	}
	early := m.endedEarly[active.ID]
	rec, exists := m.tasks[active.ID]
	var out agentproto.ScheduledTask
	if exists && rec.Task.LastRunStatus == agentproto.ScheduledRunStatusRunning && rec.Task.LastRunAt == startedAtISO {
		rec.Task.UpdatedAt = completedAtISO
		rec.Task.LastRunStatus = status
		rec.Task.LastRunError = errText
		if sessionID != "" {
			rec.Task.LastRunSessionID, rec.Task.LastRunSessionHost = sessionID, device
		}
		if started.FlowID != "" {
			rec.Task.LastRunFlow, rec.Task.LastRunFlowHost = started.FlowID, device
		}
		if (sessionID != "" || started.FlowID != "") && active.Issue != nil && rec.Task.Issue.Same(active.Issue) {
			rec.Task.Issue.Worked = true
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
		out = s.decorateTaskLocked(rec)
		if at, ok := agentproto.ParseScheduledISO(rec.Task.Schedule.RunAt); ok && started.FlowID != "" && status == agentproto.ScheduledRunStatusSucceeded &&
			rec.Task.Schedule.Type == agentproto.ScheduleTypeOnce && rec.Task.NextRunAt == "" && !startedAt.Before(at) {
			s.forgetScheduledTaskLocked(active.ID) // its only run is on the Workflow side now
		}
		_ = s.saveScheduledTasksLocked()
	} else if exists {
		out = s.decorateTaskLocked(rec)
	} else {
		out = active
	}

	m.mu.Unlock()

	s.notifyScheduledTasksChanged()
	for _, end := range early {
		if end.SessionID == sessionID && end.TurnID == turnID {
			s.handleScheduledTaskTurnCompleted(end)
		}
	}
	return out, sessionID, nil
}

// takeBackScheduledRun has a task stand as it did before a run that did not
// start.
func (s *Service) takeBackScheduledRun(before agentproto.ScheduledTask, startedAt time.Time) {
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec, ok := m.tasks[before.ID]; ok && rec.Task.LastRunAt == agentproto.FormatScheduledISO(startedAt) {
		rec.Task.LastRunAt = before.LastRunAt
		rec.Task.LastRunSessionID, rec.Task.LastRunSessionHost = before.LastRunSessionID, before.LastRunSessionHost
		rec.Task.LastRunFlow, rec.Task.LastRunFlowHost = before.LastRunFlow, before.LastRunFlowHost
		rec.Task.LastRunStatus, rec.Task.LastRunError = before.LastRunStatus, before.LastRunError
		_ = s.saveScheduledTasksLocked()
	}
}

// skipScheduledRun takes back a run that did not start, as the last one still
// waits in the chat.
func (s *Service) skipScheduledRun(before agentproto.ScheduledTask, startedAt time.Time, waiting string) {
	s.takeBackScheduledRun(before, startedAt)
	held := ""
	if waiting == "held" {
		held = agentproto.HeldScheduledOccurrenceError
	}
	s.rescheduleMissedTask(before, startedAt, held)
}

// bindScheduledTaskSession has a task that goes on in one chat keep the chat of
// its first run.
func (s *Service) bindScheduledTaskSession(task agentproto.ScheduledTask, device, sessionID string) {
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[task.ID]
	changed := false
	if ok && rec.Task.CreatedAt == task.CreatedAt && rec.Task.ProjectID == task.ProjectID &&
		rec.Task.SessionID == "" && agentproto.EffectiveScheduledTaskThreadMode(rec.Task.ThreadMode, "") != agentproto.ScheduledThreadModeNewThread {
		rec.Task.SessionID, rec.Task.SessionHost = sessionID, device
		_ = s.saveScheduledTasksLocked()
		changed = true
	}
	m.mu.Unlock()
	if changed {
		// Guard against a session deleted while binding landed.
		if _, _, stillExists := s.store.FindSessionAny(sessionID); !stillExists && device == "" {
			s.DeleteScheduledTasksForSession(sessionID)
			return
		}
		s.notifyScheduledTasksChanged()
	}
}

// handleScheduledTaskTurnCompleted records asynchronous provider turn outcomes for dispatched scheduled runs
// and auto-deletes spent one-time tasks after successful completion (leaving the conversation thread intact).
func (s *Service) handleScheduledTaskTurnCompleted(end agentproto.TurnEnded) {
	if s == nil || s.schedTasks == nil || end.SessionID == "" {
		return
	}
	m := s.schedTasks
	turnStatus := strings.ToLower(strings.TrimSpace(end.Status))
	m.mu.Lock()
	tracked, ok := m.takeTrackedLocked(end.SessionID, end.TurnID)
	if !ok {
		early := m.activeRuns[end.TaskID]
		if early { // it ended before its start was heard of
			m.endedEarly[end.TaskID] = append(m.endedEarly[end.TaskID], end)
		}
		m.mu.Unlock()
		if !early {
			s.writeBackManualScheduledContinuation(end)
		}
		return
	}

	changed, save := false, tracked.Elsewhere
	rec, exists := m.tasks[tracked.TaskID]
	if exists && rec.Task.LastRunAt == tracked.StartedAt {
		switch turnStatus {
		case "completed", "idle", "":
			if tracked.Once && rec.Task.LastRunStatus == agentproto.ScheduledRunStatusSucceeded && rec.Task.NextRunAt == "" {
				if started, ok := agentproto.ParseScheduledISO(rec.Task.LastRunAt); ok && !started.Before(tracked.OnceRunAt) {
					s.forgetScheduledTaskLocked(tracked.TaskID)
					changed = true
				}
			}
		default:
			reason := strings.TrimSpace(end.Error)
			if reason == "" {
				switch turnStatus {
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
				changed = true
			}
		}
	}
	if save || changed {
		_ = s.saveScheduledTasksLocked()
	}
	m.mu.Unlock()
	if changed {
		s.notifyScheduledTasksChanged()
	}
	s.rescheduleScheduledTasks()
}

// writeBackManualScheduledContinuation clears a failed run after the user resumes its
// run session by hand and that turn completes successfully.
func (s *Service) writeBackManualScheduledContinuation(end agentproto.TurnEnded) {
	switch strings.ToLower(strings.TrimSpace(end.Status)) {
	case "completed", "idle", "":
	default:
		return
	}
	sessionID, taskID := end.SessionID, end.TaskID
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
		} else {
			title = m.elsewhere[taskID].Title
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
