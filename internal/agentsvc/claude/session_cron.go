//go:build !ios && !android

package claude

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// Claude restores unexpired session cron jobs on --resume. Current CLI builds
// keep recurring jobs for 30 days; builds before v2.1.330 used 7 days and the
// CronCreate result text reports the applicable lifetime.
const claudeCronDefaultMaxAge = 30 * 24 * time.Hour

var (
	claudeCronJobIDRE    = regexp.MustCompile(`(?i)\b(?:job|task)\s+([a-z0-9_-]+)\b`)
	claudeCronCreatedRE  = regexp.MustCompile(`(?i)^Scheduled (?:recurring |one-shot |one-time )?(?:job|task) ([a-z0-9_-]+)(?: \(([^)]*)\))?\.`)
	claudeCronNextRunRE  = regexp.MustCompile(`(?i)Next run:\s*([^.\n]+)`)
	claudeCronDeletedRE  = regexp.MustCompile(`(?i)^Cancelled (?:job|task) ([a-z0-9_-]+)`)
	claudeCronListLineRE = regexp.MustCompile(`(?m)^([a-z0-9_-]+)\s+[—-]\s+(.+?)(?:\s+\[[^\]]*\])?,\s+next run\s+(.+?):\s+(.*)$`)
	claudeCronExpiresRE  = regexp.MustCompile(`(?i)auto-expires after\s+(\d+)\s+days?`)
)

type claudeCronCreateInput struct {
	Cron      string `json:"cron"`
	Prompt    string `json:"prompt"`
	Recurring bool   `json:"recurring"`
	Durable   bool   `json:"durable"`
}

type claudeCronCreateResult struct {
	ID            string  `json:"id"`
	HumanSchedule string  `json:"humanSchedule"`
	Recurring     *bool   `json:"recurring"`
	Durable       bool    `json:"durable"`
	NextFireAt    float64 `json:"nextFireAt"`
	ExpiresAt     float64 `json:"expiresAt"`
}

type claudeCronListTask struct {
	ID            string  `json:"id"`
	Cron          string  `json:"cron"`
	Prompt        string  `json:"prompt"`
	HumanSchedule string  `json:"humanSchedule"`
	Recurring     bool    `json:"recurring"`
	Durable       bool    `json:"durable"`
	NextFireAt    float64 `json:"nextFireAt"`
	CreatedAt     int64   `json:"createdAt"`
	ExpiresAt     float64 `json:"expiresAt"`
}

func (s *Session) handleClaudeCronToolResult(toolName string, rawInput, rawResult, rawContent json.RawMessage, isError bool) {
	if s == nil || isError {
		return
	}
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "croncreate":
		s.handleClaudeCronCreate(rawInput, rawResult, rawContent)
	case "crondelete":
		s.handleClaudeCronDelete(rawInput, rawResult)
	case "cronlist":
		s.handleClaudeCronList(rawResult)
	}
}

func (s *Session) handleClaudeCronCreate(rawInput, rawResult, rawContent json.RawMessage) {
	var in claudeCronCreateInput
	_ = json.Unmarshal(rawInput, &in)
	var res claudeCronCreateResult
	_ = json.Unmarshal(rawResult, &res)
	text := agentsvc.FirstNonEmptyString(strings.TrimSpace(protocol.ExtractToolContentText(rawContent)), cronResultText(rawResult))
	if parsed, ok := parseClaudeCronCreateText(text); ok {
		if res.ID == "" {
			res.ID = parsed.ID
		}
		if res.HumanSchedule == "" {
			res.HumanSchedule = parsed.HumanSchedule
		}
		if res.Recurring == nil && parsed.Recurring != nil {
			res.Recurring = parsed.Recurring
		}
		if res.NextFireAt <= 0 {
			res.NextFireAt = float64(parsed.NextFireAt)
		}
		if res.ExpiresAt <= 0 {
			res.ExpiresAt = float64(parsed.ExpiresAt)
		}
	}

	id := strings.TrimSpace(res.ID)
	if id == "" {
		id = firstCronJobIDFromText(text)
	}
	if id == "" {
		return
	}
	now := time.Now().UnixMilli()
	job := agentproto.ClaudeCronJob{
		ID:            id,
		Cron:          strings.TrimSpace(in.Cron),
		HumanSchedule: strings.TrimSpace(res.HumanSchedule),
		Prompt:        in.Prompt,
		Recurring:     in.Recurring,
		Durable:       in.Durable,
		NextFireAt:    unixMillis(res.NextFireAt),
		CreatedAt:     now,
		ExpiresAt:     unixMillis(res.ExpiresAt),
	}
	if job.ExpiresAt == 0 {
		job.ExpiresAt = claudeCronExpiresAt(now)
	}
	if res.Recurring != nil {
		job.Recurring = *res.Recurring
	}
	if res.Durable {
		job.Durable = true
	}
	s.mu.Lock()
	if s.tasks.claudeCrons == nil {
		s.tasks.claudeCrons = make(map[string]agentproto.ClaudeCronJob)
	}
	s.tasks.claudeCrons[id] = job
	s.mu.Unlock()
	s.syncClaudeCronState()
}

func (s *Session) handleClaudeCronDelete(rawInput, rawResult json.RawMessage) {
	var in struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rawInput, &in)
	id := strings.TrimSpace(in.ID)
	if id == "" {
		var res struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rawResult, &res)
		id = strings.TrimSpace(res.ID)
	}
	if id == "" {
		if m := claudeCronDeletedRE.FindStringSubmatch(cronResultText(rawResult)); len(m) == 2 {
			id = strings.TrimSpace(m[1])
		}
	}
	if id == "" {
		return
	}
	s.mu.Lock()
	_, existed := s.tasks.claudeCrons[id]
	delete(s.tasks.claudeCrons, id)
	s.mu.Unlock()
	if existed {
		s.syncClaudeCronState()
	}
}

func (s *Session) handleClaudeCronList(rawResult json.RawMessage) {
	tasks := parseClaudeCronList(rawResult)
	if tasks == nil {
		tasks = parseClaudeCronListText(cronResultText(rawResult))
	}
	if tasks == nil {
		return
	}
	now := time.Now().UnixMilli()
	jobs := make(map[string]agentproto.ClaudeCronJob, len(tasks))
	for _, t := range tasks {
		id := strings.TrimSpace(t.ID)
		if id == "" {
			continue
		}
		created := t.CreatedAt
		if created <= 0 {
			created = now
		}
		jobs[id] = agentproto.ClaudeCronJob{
			ID:            id,
			Cron:          strings.TrimSpace(t.Cron),
			HumanSchedule: strings.TrimSpace(t.HumanSchedule),
			Prompt:        t.Prompt,
			Recurring:     t.Recurring,
			Durable:       t.Durable,
			NextFireAt:    unixMillis(t.NextFireAt),
			CreatedAt:     created,
			ExpiresAt:     unixMillis(t.ExpiresAt),
		}
	}
	s.mu.Lock()
	previous := s.tasks.claudeCrons
	for id, job := range jobs {
		if job.ExpiresAt == 0 {
			if old, ok := previous[id]; ok {
				job.ExpiresAt = old.ExpiresAt
			}
		}
		jobs[id] = withClaudeCronExpiry(job, job.CreatedAt)
	}
	s.tasks.claudeCrons = jobs
	s.mu.Unlock()
	s.syncClaudeCronState()
}

func (s *Session) handleClaudeScheduledTaskFire(ev protocol.ScheduledTaskFireEvent) {
	eventID := strings.TrimSpace(ev.TaskID)
	if eventID == "" {
		return
	}
	now := time.Now().UnixMilli()
	s.mu.Lock()
	if s.tasks.claudeCrons == nil {
		s.tasks.claudeCrons = make(map[string]agentproto.ClaudeCronJob)
	}
	jobID := eventID
	job, existed := s.tasks.claudeCrons[jobID]
	if !existed {
		cronKind := strings.ToLower(strings.TrimSpace(ev.CronKind))
		taskKind := strings.ToLower(strings.TrimSpace(ev.TaskKind))
		if strings.TrimSpace(ev.Cron) == "" || (cronKind != "loop" && taskKind != "loop") {
			s.mu.Unlock()
			return
		}
		// Claude's loop skill may schedule each wake as a fresh one-shot task,
		// so fold those transient ids into the one logical loop job that shares
		// the same prompt instead of letting the automation list grow per fire.
		for existingID, existing := range s.tasks.claudeCrons {
			if existing.Recurring && strings.TrimSpace(existing.Prompt) == strings.TrimSpace(ev.Prompt) && strings.TrimSpace(ev.Prompt) != "" {
				jobID, job, existed = existingID, existing, true
				break
			}
		}
		if !existed {
			job = agentproto.ClaudeCronJob{
				ID:        jobID,
				Cron:      strings.TrimSpace(ev.Cron),
				Prompt:    ev.Prompt,
				Recurring: true,
				CreatedAt: now,
				ExpiresAt: claudeCronExpiresAt(now),
			}
		}
	}
	if ev.Cron != "" {
		job.Cron = strings.TrimSpace(ev.Cron)
	}
	if ev.Prompt != "" {
		job.Prompt = ev.Prompt
	}
	job.LastFiredAt = now
	job.NextFireAt = 0
	if job.Recurring {
		s.tasks.claudeCrons[jobID] = job
	} else {
		delete(s.tasks.claudeCrons, jobID)
	}
	s.mu.Unlock()
	s.syncClaudeCronState()
}

func (s *Session) handleClaudeSessionCronCarry(tasks []protocol.SessionCronCarryTask) {
	now := time.Now().UnixMilli()
	jobs := make(map[string]agentproto.ClaudeCronJob, len(tasks))
	for _, t := range tasks {
		id := strings.TrimSpace(t.ID)
		if id == "" {
			continue
		}
		created := t.CreatedAt
		if created <= 0 {
			created = now
		}
		jobs[id] = agentproto.ClaudeCronJob{
			ID:        id,
			Cron:      strings.TrimSpace(t.Cron),
			Prompt:    t.Prompt,
			Recurring: t.Recurring,
			CreatedAt: created,
			ExpiresAt: claudeCronExpiresAt(created),
		}
	}
	s.mu.Lock()
	s.tasks.claudeCrons = jobs
	s.mu.Unlock()
	s.syncClaudeCronState()
}

func (s *Session) hasActiveClaudeCronLocked() bool {
	now := time.Now()
	for _, job := range s.tasks.claudeCrons {
		if claudeCronActiveAt(job, now) {
			return true
		}
	}
	return false
}

func (s *Session) hydrateClaudeCronState() {
	if s == nil || s.driver == nil || s.driver.svc == nil || strings.TrimSpace(s.sessionID) == "" {
		return
	}
	sess, _, ok := s.driver.svc.FindSession(s.sessionID)
	if !ok || sess.Schedulers.ClaudeCron == nil {
		return
	}
	now := time.Now()
	jobs := make(map[string]agentproto.ClaudeCronJob, len(sess.Schedulers.ClaudeCron.Jobs))
	for _, job := range sess.Schedulers.ClaudeCron.Jobs {
		if strings.TrimSpace(job.ID) == "" || !claudeCronActiveAt(job, now) {
			continue
		}
		jobs[job.ID] = job
	}
	if len(jobs) == 0 {
		return
	}
	s.mu.Lock()
	if len(s.tasks.claudeCrons) == 0 {
		s.tasks.claudeCrons = jobs
	}
	s.mu.Unlock()
}

func (s *Session) syncClaudeCronState() {
	if s == nil || s.driver == nil || s.driver.svc == nil || strings.TrimSpace(s.sessionID) == "" {
		return
	}
	s.mu.Lock()
	jobs := s.claudeCronJobsLocked(time.Now())
	s.mu.Unlock()

	var next *agentproto.ClaudeCronState
	if len(jobs) > 0 {
		next = &agentproto.ClaudeCronState{Jobs: jobs}
	}
	_, _, _ = s.driver.svc.UpdateSessionAny(s.sessionID, false, func(st *agentproto.Session) bool {
		if st.Schedulers.ClaudeCron.Equal(next) {
			return false
		}
		st.Schedulers.ClaudeCron = next.Clone()
		return true
	})
}

func (s *Session) claudeCronJobsLocked(now time.Time) []agentproto.ClaudeCronJob {
	if len(s.tasks.claudeCrons) == 0 {
		return nil
	}
	jobs := make([]agentproto.ClaudeCronJob, 0, len(s.tasks.claudeCrons))
	for id, job := range s.tasks.claudeCrons {
		if !claudeCronActiveAt(job, now) {
			delete(s.tasks.claudeCrons, id)
			continue
		}
		job = withClaudeCronExpiry(job, job.CreatedAt)
		jobs = append(jobs, job)
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].CreatedAt != jobs[j].CreatedAt {
			return jobs[i].CreatedAt < jobs[j].CreatedAt
		}
		return jobs[i].ID < jobs[j].ID
	})
	return jobs
}

func parseClaudeCronList(raw json.RawMessage) []claudeCronListTask {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var tasks []claudeCronListTask
		if json.Unmarshal(raw, &tasks) == nil {
			return tasks
		}
		return nil
	}
	var wrapped struct {
		Tasks []claudeCronListTask `json:"tasks"`
		Jobs  []claudeCronListTask `json:"jobs"`
	}
	if json.Unmarshal(raw, &wrapped) != nil {
		return nil
	}
	if wrapped.Tasks != nil {
		return wrapped.Tasks
	}
	return wrapped.Jobs
}

type claudeCronCreateText struct {
	ID            string
	HumanSchedule string
	Recurring     *bool
	NextFireAt    int64
	ExpiresAt     int64
}

func parseClaudeCronCreateText(text string) (claudeCronCreateText, bool) {
	var out claudeCronCreateText
	m := claudeCronCreatedRE.FindStringSubmatch(strings.TrimSpace(text))
	if len(m) < 2 {
		return out, false
	}
	out.ID = strings.TrimSpace(m[1])
	if len(m) >= 3 {
		out.HumanSchedule = strings.TrimSpace(m[2])
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "scheduled recurring") || strings.Contains(lower, "recurring job") {
		recurring := true
		out.Recurring = &recurring
	} else if strings.Contains(lower, "one-shot") || strings.Contains(lower, "one-time") || strings.Contains(lower, "fire once") {
		recurring := false
		out.Recurring = &recurring
	}
	if nm := claudeCronNextRunRE.FindStringSubmatch(text); len(nm) == 2 {
		out.NextFireAt = parseClaudeCronHumanTime(strings.TrimSpace(nm[1]), time.Now())
	}
	if em := claudeCronExpiresRE.FindStringSubmatch(text); len(em) == 2 {
		if days, err := strconv.Atoi(em[1]); err == nil && days > 0 {
			out.ExpiresAt = time.Now().Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
		}
	}
	return out, out.ID != ""
}

func parseClaudeCronListText(text string) []claudeCronListTask {
	matches := claudeCronListLineRE.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]claudeCronListTask, 0, len(matches))
	for _, m := range matches {
		if len(m) < 5 {
			continue
		}
		schedule := strings.TrimSpace(m[2])
		if i := strings.LastIndex(schedule, " ("); i >= 0 && strings.HasSuffix(schedule, ")") {
			schedule = strings.TrimSpace(schedule[:i])
		}
		recurring := strings.Contains(strings.ToLower(m[2]), "recurring")
		out = append(out, claudeCronListTask{
			ID:            strings.TrimSpace(m[1]),
			HumanSchedule: schedule,
			Prompt:        strings.TrimSpace(m[4]),
			Recurring:     recurring,
			NextFireAt:    float64(parseClaudeCronHumanTime(strings.TrimSpace(m[3]), now)),
		})
	}
	return out
}

func parseClaudeCronHumanTime(text string, now time.Time) int64 {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return 0
	}
	noYearLayouts := []string{"Jan 2 3:04pm", "Jan 2 3:04PM", "Jan 2 15:04", "Jan 2, 3:04pm", "Jan 2, 15:04"}
	for _, layout := range noYearLayouts {
		if t, err := time.ParseInLocation(layout, clean, time.Local); err == nil {
			t = time.Date(now.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
			if t.Before(now.Add(-24 * time.Hour)) {
				t = t.AddDate(1, 0, 0)
			}
			return t.UnixMilli()
		}
	}
	fullLayouts := []string{"Jan 2, 2006 3:04pm", "Jan 2, 2006 15:04", "2006-01-02 15:04", time.RFC3339}
	for _, layout := range fullLayouts {
		if t, err := time.ParseInLocation(layout, clean, time.Local); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func cronResultText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	return agentsvc.FirstNonEmptyString(strings.TrimSpace(protocol.ExtractToolContentText(raw)), trimmed)
}

func firstCronJobIDFromText(text string) string {
	m := claudeCronJobIDRE.FindStringSubmatch(text)
	if len(m) != 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func unixMillis(v float64) int64 {
	if v <= 0 {
		return 0
	}
	return int64(v)
}

func claudeCronExpiresAt(createdAt int64) int64 {
	if createdAt <= 0 {
		return 0
	}
	return createdAt + int64(claudeCronDefaultMaxAge/time.Millisecond)
}

func withClaudeCronExpiry(job agentproto.ClaudeCronJob, createdAt int64) agentproto.ClaudeCronJob {
	if job.ExpiresAt == 0 {
		job.ExpiresAt = claudeCronExpiresAt(createdAt)
	}
	if job.CreatedAt == 0 {
		job.CreatedAt = createdAt
	}
	return job
}

func claudeCronActiveAt(job agentproto.ClaudeCronJob, now time.Time) bool {
	if job.ExpiresAt > 0 {
		return now.UnixMilli() < job.ExpiresAt
	}
	if job.CreatedAt <= 0 {
		return false
	}
	return now.Sub(time.UnixMilli(job.CreatedAt)) < claudeCronDefaultMaxAge
}
