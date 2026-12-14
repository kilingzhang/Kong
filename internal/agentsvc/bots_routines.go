//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
	"time"
)

// prepareBotRoutineUpsert ties a scheduled task to its bot. A routine runs in
// the bot's folder, either in the bot chat (continue) or as bot work
// (new_thread), on the home host, with a runtime mode no higher than the
// bot's. A task's bot never changes: an update keeps the bot it was created
// with, and an ordinary task cannot become a routine.
func (s *Service) prepareBotRoutineUpsert(in agentproto.ScheduledTaskUpsertInput) (agentproto.ScheduledTaskUpsertInput, error) {
	in.BotID = strings.TrimSpace(in.BotID)
	if id := strings.TrimSpace(in.ID); id != "" && s.schedTasks != nil {
		s.schedTasks.mu.Lock()
		rec := s.schedTasks.tasks[id]
		existingBot := ""
		if rec != nil {
			existingBot = rec.Task.BotID
		}
		s.schedTasks.mu.Unlock()
		if rec != nil {
			in.BotID = existingBot
		}
	}
	if in.BotID == "" {
		return in, nil
	}
	b, ok := s.Bot(in.BotID)
	if !ok {
		return in, agentproto.ErrBotNotFound
	}
	in.ProjectID = b.ProjectID
	in.DeviceRequirements = nil
	in.UseDefaultDevice = true
	if b.OwnProject {
		// The bot's own folder is not a repository, so a routine never makes a worktree there.
		in.WorkspaceStrategy = agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}
	}
	ceiling := b.RuntimeMode
	if chat, _, found := s.store.FindSession(b.ChatSessionID); found {
		ceiling = firstNonEmptyString(chat.RuntimeMode, ceiling)
	}
	if strings.TrimSpace(in.RuntimeMode) == "" {
		in.RuntimeMode = ceiling
	}
	in.RuntimeMode = agentproto.ClampRuntimeMode(in.RuntimeMode, ceiling)
	switch strings.TrimSpace(in.ThreadMode) {
	case agentproto.ScheduledThreadModeNewThread:
		in.SessionID = ""
	default:
		// The bot chat has one working context, so a routine never resets it.
		in.ThreadMode = agentproto.ScheduledThreadModeContinue
		in.SessionID = b.ChatSessionID
		in.UnbindSession = false
	}
	return in, nil
}

// botRoutinePrompt wraps a routine's prompt so it renders as a routine row in
// the bot chat instead of a user bubble, and so the turn counts as automated.
func botRoutinePrompt(task agentproto.ScheduledTask, prompt string) string {
	if task.BotID == "" || agentproto.IsSystemEventPrompt(prompt) {
		return prompt
	}
	return agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceBotRoutine,
		Status: agentproto.SubagentStatusCompleted,
		Title:  task.Title,
		Body:   prompt,
	})
}

// botRoutineSessionOptions makes a new_thread routine's session bot work:
// it carries the bot's ID, hangs off the bot chat, and runs on the bot's
// profile when the routine names no engine or model.
func (s *Service) botRoutineSessionOptions(task agentproto.ScheduledTask, opts *agentproto.CreateSessionOptions) {
	if task.BotID == "" {
		return
	}
	b, ok := s.Bot(task.BotID)
	if !ok {
		return
	}
	opts.BotID = b.ID
	opts.Lineage = &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: b.ChatSessionID}
	if strings.TrimSpace(opts.Engine) == "" && strings.TrimSpace(opts.Model) == "" && opts.UserSelection == nil {
		profile := b.Profile
		if chat, _, found := s.store.FindSession(b.ChatSessionID); found {
			profile = chat.EffectiveUserSelection()
		}
		cp := profile.Clone()
		opts.UserSelection = &cp
	}
}

// botRoutineDisabled reports whether a routine's bot is switched off, so the
// timer skips this occurrence and keeps the schedule.
func (s *Service) botRoutineDisabled(task agentproto.ScheduledTask) bool {
	if task.BotID == "" {
		return false
	}
	b, ok := s.Bot(task.BotID)
	return !ok || !b.Enabled
}

// botRoutineQuiet reports whether an interval routine (such as the heartbeat) falls in
// its bot's quiet hours, so the timer skips this occurrence. Other routines
// run on time; quiet hours only delay their alerts.
func (s *Service) botRoutineQuiet(task agentproto.ScheduledTask, now time.Time) bool {
	if task.BotID == "" || task.Schedule.Type != agentproto.ScheduleTypeInterval {
		return false
	}
	b, ok := s.Bot(task.BotID)
	if !ok {
		return false
	}
	local := now.Local()
	return b.QuietHours.Contains(local.Hour()*60 + local.Minute())
}

// DeleteScheduledTasksForBot removes a deleted bot's routines.
func (s *Service) DeleteScheduledTasksForBot(botID string) {
	if s == nil || s.schedTasks == nil || strings.TrimSpace(botID) == "" {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	removed := false
	for id, rec := range m.tasks {
		if rec.Task.BotID == botID {
			m.forgetTaskLocked(id)
			removed = true
		}
	}
	if removed {
		_ = s.saveScheduledTasksLocked()
	}
	m.mu.Unlock()
	if removed {
		s.notifyScheduledTasksChanged()
	}
}

// fillBotRoutineState counts a bot's routines and finds the next one to run.
// The heartbeat is not counted: it is always about to run. A disabled bot has
// no next routine, because the timer skips its routines.
func (s *Service) fillBotRoutineState(v *agentproto.BotView) {
	if s.schedTasks == nil {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	var next string
	var nextAt int64
	for _, rec := range m.tasks {
		t := rec.Task
		if t.BotID != v.ID || t.ID == v.HeartbeatTaskID {
			continue
		}
		v.RoutineCount++
		if !v.Enabled || !t.Enabled || t.NextRunAt == "" {
			continue
		}
		if at, ok := agentproto.ParseScheduledISO(t.NextRunAt); ok && (nextAt == 0 || at.UnixMilli() < nextAt) {
			nextAt, next = at.UnixMilli(), t.NextRunAt
		}
	}
	v.NextRoutineAt = next
}

// recordBotRoutineDispatchFailure reports a routine that could not start, so
// the bot chat shows the failure instead of staying silent.
func (s *Service) recordBotRoutineDispatchFailure(task agentproto.ScheduledTask, err error) {
	if task.BotID == "" || err == nil {
		return
	}
	b, ok := s.Bot(task.BotID)
	if !ok {
		return
	}
	s.recordBotReport(b, botReportInput{
		report: agentproto.BotReport{
			Status:   agentproto.BotReportUpdate,
			Headline: agentproto.TruncateRunes("Routine failed: "+firstLine(err.Error()), agentproto.MaxBotReportHeadlineRunes),
		},
		routineID:    task.ID,
		routineTitle: task.Title,
	})
}

// scheduledTurnRoutine names the routine that started a turn, if any.
func (s *Service) scheduledTurnRoutine(sessionID, turnID string) (id, title string) {
	if s.schedTasks == nil || sessionID == "" || turnID == "" {
		return "", ""
	}
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.turnAttributions[sessionID+"\x00"+turnID]
	if !ok {
		return "", ""
	}
	title = a.TaskTitle
	if rec, found := m.tasks[a.TaskID]; found {
		title = rec.Task.Title
	}
	return a.TaskID, title
}
