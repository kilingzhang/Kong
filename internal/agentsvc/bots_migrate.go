//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"os"
	"path/filepath"
	"strings"
)

// Bots saved by Kong 0.2.68-beta.3 and earlier move to today's shape once,
// when Kong loads them: their scheduled tasks and watch items become
// routines, their own folders move into the folder all bots share, and their
// hidden projects go.

// oldProjectBotIDKey marked a bot's own hidden project.
const oldProjectBotIDKey = "bot_id"

// oldBot is what an older bot record held that the new one does not.
type oldBot struct {
	ID              string  `json:"id"`
	Role            string  `json:"role"`
	AvatarSeed      *uint64 `json:"avatar_seed"`
	Main            bool    `json:"main"`
	ProjectID       string  `json:"project_id"`
	OwnProject      bool    `json:"own_project"`
	Enabled         bool    `json:"enabled"`
	HeartbeatTaskID string  `json:"heartbeat_task_id"`
}

// oldWatchItem is one entry of an older bot's watch list.
type oldWatchItem struct {
	ID           string `json:"id"`
	Text         string `json:"text"`
	EveryMinutes int    `json:"every_minutes"`
}

// parseOldBot reports whether raw is an older record, and fills b's new fields from it.
func parseOldBot(raw string, b *agentproto.Bot) (oldBot, bool) {
	var o oldBot
	if json.Unmarshal([]byte(raw), &o) != nil || o.AvatarSeed == nil {
		return oldBot{}, false
	}
	b.Label = agentproto.TruncateRunes(strings.Join(strings.Fields(o.Role), " "), agentproto.MaxBotLabelRunes)
	if b.Primary = o.Main; b.Primary {
		b.PrimaryAtMs = b.CreatedAt
	}
	b.Avatar = agentproto.BotAvatarFor(*o.AvatarSeed)
	return o, true
}

// moveOldBots finishes the move of older bots after their records are loaded
// and their chats are in the shared project. Saving the records last marks
// the move as done, so one that was cut short runs again and adds nothing twice.
func (s *Service) moveOldBots(old []oldBot, metaJSON string) {
	if len(old) == 0 {
		return
	}
	var meta struct {
		Heartbeats map[string]struct {
			Watch []oldWatchItem `json:"watch"`
		} `json:"heartbeats"`
	}
	_ = json.Unmarshal([]byte(metaJSON), &meta)
	for _, o := range old {
		b, ok := s.Bot(o.ID)
		if !ok {
			continue
		}
		for _, w := range meta.Heartbeats[o.ID].Watch {
			s.moveOldWatchItem(b, o, w)
		}
		if err := s.moveOldBotProject(b, o); err != nil {
			s.diagEvent("agent", "bots.move_folder_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
	}
	m := s.bots
	m.mu.Lock()
	err := s.saveBotsLocked()
	m.mu.Unlock()
	if err != nil {
		s.diagEvent("agent", "bots.move_failed", map[string]any{"error": err.Error()})
		return
	}
	s.diagEvent("agent", "bots.moved", map[string]any{"bots": len(old)})
}

// moveOldWatchItem turns a watch item into a routine: one with its own pace
// looks on a schedule, and one about the user's sessions waits for them.
func (s *Service) moveOldWatchItem(b agentproto.Bot, o oldBot, w oldWatchItem) {
	text := strings.TrimSpace(w.Text)
	if text == "" {
		return
	}
	nowMs := s.currentTime().UnixMilli()
	trigger := agentproto.BotTrigger{
		ID: "t_" + w.ID, Type: agentproto.BotTriggerKongEvent, Filter: text,
		Events: []string{agentproto.BotEventSessionFinished, agentproto.BotEventSessionFailed, agentproto.BotEventSessionWaiting},
	}
	if w.EveryMinutes > 0 {
		trigger = agentproto.BotTrigger{ID: "t_" + w.ID, Type: agentproto.BotTriggerSchedule, EveryMinutes: max(w.EveryMinutes, agentproto.MinBotScheduleEveryMinutes)}
	}
	r, err := agentproto.ValidateBotRoutine(agentproto.BotRoutine{
		ID: agentproto.BotRoutineIDPrefix + w.ID, BotID: b.ID, Enabled: o.Enabled, CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
		Name:        agentproto.TruncateRunes(text, agentproto.MaxBotRoutineNameRunes),
		Instruction: "Keep an eye on this for the user, and tell them only when there is news: " + text,
		Triggers:    []agentproto.BotTrigger{trigger},
	})
	if err != nil {
		s.diagEvent("agent", "bots.move_watch_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		return
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.routines[r.ID] != nil {
		return
	}
	rec := &botRoutineRecord{Routine: r}
	m.routines[r.ID] = rec
	s.scheduleBotRoutineLocked(rec, false)
	s.saveBotRoutineLocked(rec)
}

// moveOldBotProject moves a bot's own files into the folder all bots share
// and drops its hidden project. A bot that worked in one of the user's
// projects remembers which.
func (s *Service) moveOldBotProject(b agentproto.Bot, o oldBot) error {
	if !o.OwnProject {
		if p, ok := s.store.FindProject(o.ProjectID); ok && !p.IsSystem() {
			return s.addBotLines(b.ID, agentproto.BotFileMemory, "", []string{fmt.Sprintf("The user had me work in the project %q, at %s.", p.Name, p.RootPath)})
		}
		return nil
	}
	dir, err := s.bots.files.dir(b.ID)
	if err != nil {
		return err
	}
	shared, err := s.bots.files.ensureWorkspace()
	if err != nil {
		return err
	}
	own := filepath.Join(dir, agentproto.BotWorkspaceDir)
	if err := moveBotFolder(own, shared, b.Name); err != nil {
		return err
	}
	proj, err := s.ensureBotsProject()
	if err != nil {
		return err
	}
	for _, p := range s.store.Snapshot().Projects {
		if p.ArchivedAt == nil && p.Meta[oldProjectBotIDKey] == b.ID {
			if err := s.moveProjectSessions(p.ID, proj.ID); err != nil {
				return err
			}
			if _, err := s.RemoveProject(p.ID); err != nil && !errors.Is(err, ErrProjectNotFound) {
				return err
			}
		}
	}
	return nil
}

// moveProjectSessions puts the sessions a bot started in its own project into
// the shared one, so they outlive it.
func (s *Service) moveProjectSessions(from, to string) error {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.ProjectID != from {
			continue
		}
		if sess.ArchivedAt == nil {
			// The next turn opens a new engine thread in the new folder.
			if _, err := s.dropProviderThreads(sess.ID, false); err != nil {
				return err
			}
		}
		if _, _, _, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.ProjectID = to
			return true
		}); err != nil {
			return err
		}
	}
	return nil
}

// moveBotFolder moves what is in from into to. When any name is taken there,
// everything goes into a folder of its own, named after the bot, so files
// that belong together stay together.
func moveBotFolder(from, to, name string) error {
	entries, err := os.ReadDir(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, err := os.Lstat(filepath.Join(to, e.Name())); err == nil {
			base := strings.Map(func(r rune) rune {
				if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
					return '-'
				}
				return r
			}, strings.Trim(name, ". "))
			to = filepath.Join(to, firstNonEmptyString(base, "bot"))
			for i := 2; ; i++ {
				if err := os.Mkdir(to, 0o700); err == nil {
					break
				} else if !errors.Is(err, os.ErrExist) || i > 100 {
					return err
				}
				to = fmt.Sprintf("%s %d", strings.TrimSuffix(to, fmt.Sprintf(" %d", i-1)), i)
			}
			break
		}
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return os.Remove(from)
}

// moveOldBotTasks turns the scheduled tasks that were a bot's routines into
// bot_routines rows, and returns the rows that are the user's own tasks. A
// moved task keeps its ID, so its webhook address still works. It runs before
// the task timer, so a routine never runs as a plain task.
func (s *Service) moveOldBotTasks(rows []kongdb.ScheduledTaskRow) (rest []kongdb.ScheduledTaskRow, moved bool) {
	var bots map[string]oldBot
	nowMs := s.currentTime().UnixMilli()
	for _, row := range rows {
		var rec struct {
			Task struct {
				agentproto.ScheduledTask
				BotID string `json:"bot_id"`
			} `json:"task"`
			WebhookToken string `json:"webhook_token"`
		}
		if json.Unmarshal([]byte(row.DataJSON), &rec) != nil || rec.Task.BotID == "" {
			rest = append(rest, row)
			continue
		}
		if bots == nil {
			bots = s.loadOldBots()
		}
		moved = true
		task := rec.Task.ScheduledTask
		b, ok := bots[rec.Task.BotID]
		if !ok || b.HeartbeatTaskID == task.ID {
			continue
		}
		r, err := oldTaskRoutine(task, b, s.projectNameOf(task.ProjectID))
		if err != nil {
			s.diagEvent("agent", "bots.move_task_failed", map[string]any{"bot_id": b.ID, "task_id": task.ID, "error": err.Error()})
			continue
		}
		r.Routine.CreatedAtMs, r.Routine.UpdatedAtMs, r.WebhookKey = nowMs, nowMs, rec.WebhookToken
		raw, _ := json.Marshal(r)
		if err := s.db.PutBotRoutine(kongdb.BotRoutineRow{ID: task.ID, BotID: b.ID, DataJSON: string(raw), UpdatedMs: nowMs}); err != nil {
			s.diagEvent("agent", "bots.move_task_failed", map[string]any{"bot_id": b.ID, "task_id": task.ID, "error": err.Error()})
		}
	}
	return rest, moved
}

func (s *Service) loadOldBots() map[string]oldBot {
	out := map[string]oldBot{}
	rows, _, err := s.db.LoadBotsState()
	if err != nil {
		return out
	}
	for _, row := range rows {
		var o oldBot
		if json.Unmarshal([]byte(row.DataJSON), &o) == nil {
			out[o.ID] = o
		}
	}
	return out
}

func (s *Service) projectNameOf(id string) string {
	if p, ok := s.store.FindProject(id); ok && !p.IsSystem() {
		return p.Name
	}
	return ""
}

// oldTaskRoutine is a bot's scheduled task as a routine. One that opened a
// new session each time tells its helper to.
func oldTaskRoutine(task agentproto.ScheduledTask, b oldBot, project string) (botRoutineRecord, error) {
	t := agentproto.BotTrigger{ID: "t_" + strings.TrimPrefix(task.ID, "task_")}
	switch task.Schedule.Type {
	case agentproto.ScheduleTypeWebhook:
		t.Type = agentproto.BotTriggerWebhook
	case agentproto.ScheduleTypeOnce:
		t.Type, t.RunAt = agentproto.BotTriggerSchedule, task.Schedule.RunAt
	case agentproto.ScheduleTypeFixedTime:
		t.Type, t.TimeOfDay, t.Weekdays = agentproto.BotTriggerSchedule, task.Schedule.TimeOfDay, task.Schedule.Weekdays
	default:
		t.Type = agentproto.BotTriggerSchedule
		t.EveryMinutes = max(int(task.Schedule.EveryMs/60_000), agentproto.MinBotScheduleEveryMinutes)
	}
	instruction := task.Prompt
	if task.ThreadMode == agentproto.ScheduledThreadModeNewThread {
		where := ""
		if project != "" {
			where = fmt.Sprintf(" in the project %q", project)
		}
		instruction = fmt.Sprintf("Start a session%s with session_start, give it this job, and tell the user the result when it is done:\n\n%s", where, task.Prompt)
	}
	r, err := agentproto.ValidateBotRoutine(agentproto.BotRoutine{
		ID: task.ID, BotID: b.ID, Enabled: task.Enabled && b.Enabled,
		Name:        agentproto.TruncateRunes(task.Title, agentproto.MaxBotRoutineNameRunes),
		Instruction: instruction, Triggers: []agentproto.BotTrigger{t},
	})
	rec := botRoutineRecord{Routine: r}
	if at, ok := agentproto.ParseScheduledISO(task.NextRunAt); ok && r.Enabled {
		rec.NextMs = map[string]int64{t.ID: at.UnixMilli()}
	}
	return rec, err
}
