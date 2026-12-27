//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxScheduledTaskTimerStep       = time.Minute
	scheduledTaskDispatchTimeout    = 30 * time.Second
	scheduledTaskWebhookRoutePrefix = "/api/hooks"

	webhookMaxPromptChars         = 200_000
	webhookDeliveryBodyLogLimit   = 64 * 1024
	webhookDeliveryPromptLogLimit = 64 * 1024
	webhookMainDeliveryRetention  = 50
	webhookFilteredDeliveryRetain = 20
	webhookDedupeDeliveryRetain   = 20
	webhookRateLimitPerMinute     = 60
	webhookMaxQueuedPerTask       = 20
	webhookDedupeLogPerMinute     = 10
	webhookFilteredLogPerMinute   = 10
	webhookReplayTTL              = 7 * 24 * time.Hour
	webhookPromptTooLongErr       = "The filled-in prompt is too long."
)

var (
	// ErrScheduledTaskNotFound indicates the requested scheduled task does not exist.
	ErrScheduledTaskNotFound = errors.New("scheduled task not found")
	// ErrScheduledTaskRunning indicates the task already has an active dispatch in progress.
	ErrScheduledTaskRunning = errors.New("scheduled task is already running")
	// ErrWebhookDeliveryNotFound indicates the requested webhook delivery record does not exist.
	ErrWebhookDeliveryNotFound = errors.New("webhook delivery not found")
)

type persistedScheduledTaskRecord struct {
	Task          agentproto.ScheduledTask `json:"task"`
	WebhookToken  string                   `json:"webhook_token,omitempty"`
	WebhookSecret string                   `json:"webhook_secret,omitempty"`
}

type persistedWebhookReplayKey struct {
	TaskID     string `json:"task_id"`
	ReplayKey  string `json:"replay_key"`
	DeliveryID string `json:"delivery_id"`
	ExpiresAt  int64  `json:"expires_at_ms"`
}

type persistedWebhookPending struct {
	DeliveryID  string                   `json:"delivery_id"`
	TaskID      string                   `json:"task_id"`
	CoalesceKey string                   `json:"coalesce_key"`
	DueAtMs     int64                    `json:"due_at_ms"`
	State       string                   `json:"state"` // "pending" | "dispatching" | "running"
	TaskSnap    agentproto.ScheduledTask `json:"task_snap"`
	Request     WebhookRequest           `json:"request"`
	DeliveryIDs []string                 `json:"delivery_ids"`
}

type persistedScheduledTurnAttribution struct {
	SessionID    string `json:"session_id"`
	TurnID       string `json:"turn_id"`
	TaskID       string `json:"task_id,omitempty"`
	TaskTitle    string `json:"task_title,omitempty"`
	FreshContext bool   `json:"fresh_context,omitempty"`
	CreatedAtMs  int64  `json:"created_at_ms,omitempty"`
}

const maxPersistedTurnAttributions = 500

type webhookRateWindow struct {
	accepted       []int64
	rejectedLogged bool
}

// trackedScheduledTurn is a run whose end is still to come.
type trackedScheduledTurn struct {
	TaskID    string    `json:"task_id"`
	SessionID string    `json:"session_id"`
	TurnID    string    `json:"turn_id"`
	StartedAt string    `json:"started_at"`
	Once      bool      `json:"once,omitempty"`
	OnceRunAt time.Time `json:"once_run_at,omitzero"`
	// Elsewhere is a run on another computer. It goes on while this server
	// restarts, so it is kept on disk.
	Elsewhere bool `json:"elsewhere,omitempty"`
}

type scheduledTaskManager struct {
	mu                sync.Mutex
	tasks             map[string]*persistedScheduledTaskRecord
	deliveries        map[string][]agentproto.ScheduledTaskWebhookDelivery
	replayKeys        []persistedWebhookReplayKey
	pending           map[string]*persistedWebhookPending
	turnAttributions  map[string]persistedScheduledTurnAttribution // key: sessionID + "\x00" + turnID
	activeRuns        map[string]bool
	endedEarly        map[string][]agentproto.TurnEnded // by task, while its run starts
	tracked           []trackedScheduledTurn
	elsewhere         map[string]taskElsewhere // tasks of other computers that ran here
	webhookQueued     map[string]int           // key: taskID + "\x00" + createdAt
	webhookRates      map[string]*webhookRateWindow
	webhookRejRates   map[string]*webhookRateWindow
	webhookDedupeLogs map[string][]int64
	webhookFilterLogs map[string][]int64
	timer             *time.Timer
	dueHintMs         int64
	dueHintVersion    uint64
	lastBroadcastJSON string
	closed            bool
	wg                workCount
}

func newScheduledTaskManager() *scheduledTaskManager {
	return &scheduledTaskManager{
		tasks:             make(map[string]*persistedScheduledTaskRecord),
		deliveries:        make(map[string][]agentproto.ScheduledTaskWebhookDelivery),
		pending:           make(map[string]*persistedWebhookPending),
		turnAttributions:  make(map[string]persistedScheduledTurnAttribution),
		activeRuns:        make(map[string]bool),
		endedEarly:        make(map[string][]agentproto.TurnEnded),
		elsewhere:         make(map[string]taskElsewhere),
		webhookQueued:     make(map[string]int),
		webhookRates:      make(map[string]*webhookRateWindow),
		webhookRejRates:   make(map[string]*webhookRateWindow),
		webhookDedupeLogs: make(map[string][]int64),
		webhookFilterLogs: make(map[string][]int64),
	}
}

// trackLocked waits for the end of a run. Only the last run of a task counts.
func (m *scheduledTaskManager) trackLocked(run trackedScheduledTurn) {
	m.tracked = slices.DeleteFunc(m.tracked, func(t trackedScheduledTurn) bool { return t.TaskID == run.TaskID && t.Elsewhere })
	m.tracked = append(m.tracked, run)
}

// takeTrackedLocked finds the run that a turn was, and stops waiting for it.
func (m *scheduledTaskManager) takeTrackedLocked(sessionID, turnID string) (trackedScheduledTurn, bool) {
	at, inChat := -1, 0
	for i, t := range m.tracked {
		if t.SessionID != sessionID {
			continue
		}
		if t.TurnID == turnID {
			at, inChat = i, 1
			break
		}
		at = i
		inChat++
	}
	if inChat != 1 { // without its turn, the chat's only run is meant
		return trackedScheduledTurn{}, false
	}
	run := m.tracked[at]
	m.tracked = slices.Delete(m.tracked, at, at+1)
	return run, true
}

func (s *Service) webhookBaseURL() string {
	if s == nil {
		return ""
	}
	if s.callbacks.webhookBaseURLFn != nil {
		return strings.TrimRight(strings.TrimSpace(s.callbacks.webhookBaseURLFn()), "/")
	}
	ep := strings.TrimSpace(s.endpoints.endpoint)
	if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") {
		return strings.TrimRight(ep, "/")
	}
	return ""
}

func (s *Service) decorateTaskLocked(rec *persistedScheduledTaskRecord) agentproto.ScheduledTask {
	t := rec.Task.Clone()
	t.ThreadMode = agentproto.EffectiveScheduledTaskThreadMode(t.ThreadMode, t.SessionID)
	t.RuntimeMode = agentproto.NormalizeRuntimeMode(t.RuntimeMode)
	t.WorkspaceStrategy = agentproto.NormalizeScheduledTaskWorkspaceStrategy(t.WorkspaceStrategy)
	if t.Schedule.Type == agentproto.ScheduleTypeWebhook && rec.WebhookToken != "" {
		path := fmt.Sprintf("%s/%s/%s", scheduledTaskWebhookRoutePrefix, t.ID, rec.WebhookToken)
		base := s.webhookBaseURL()
		fullURL := ""
		if base != "" {
			fullURL = base + path
		}
		t.Webhook = &agentproto.ScheduledTaskWebhookEndpoint{
			Path:      path,
			URL:       fullURL,
			HasSecret: rec.WebhookSecret != "",
		}
	} else {
		t.Webhook = nil
	}
	return t
}

type scheduledTasksMetaDoc struct {
	Deliveries       map[string][]agentproto.ScheduledTaskWebhookDelivery `json:"deliveries,omitempty"`
	ReplayKeys       []persistedWebhookReplayKey                          `json:"replay_keys,omitempty"`
	Pending          []persistedWebhookPending                            `json:"pending,omitempty"`
	TurnAttributions []persistedScheduledTurnAttribution                  `json:"turn_attributions,omitempty"`
	Tracked          []trackedScheduledTurn                               `json:"tracked,omitempty"`
	Elsewhere        map[string]taskElsewhere                             `json:"elsewhere,omitempty"`
}

func (s *Service) initScheduledTasks() {
	m := newScheduledTaskManager()
	s.schedTasks = m

	recovered := false
	if s.db != nil {
		rows, metaJSON, err := s.db.LoadScheduledTasksState()
		if err == nil {
			now := s.currentTime()
			nowISO := agentproto.FormatScheduledISO(now)
			rows, recovered = s.moveOldBotTasks(rows)
			for _, row := range rows {
				var rec persistedScheduledTaskRecord
				if json.Unmarshal([]byte(row.DataJSON), &rec) != nil || strings.TrimSpace(rec.Task.ID) == "" {
					continue
				}
				rec.Task.ThreadMode = agentproto.EffectiveScheduledTaskThreadMode(rec.Task.ThreadMode, rec.Task.SessionID)
				rec.Task.RuntimeMode = agentproto.NormalizeRuntimeMode(rec.Task.RuntimeMode)
				rec.Task.WorkspaceStrategy = agentproto.NormalizeScheduledTaskWorkspaceStrategy(rec.Task.WorkspaceStrategy)
				if rec.Task.LastRunStatus == "" {
					rec.Task.LastRunStatus = agentproto.ScheduledRunStatusNever
				}
				// Crash recovery: reset stuck 'running' rows so the scheduler does not skip them forever.
				if rec.Task.LastRunStatus == agentproto.ScheduledRunStatusRunning {
					rec.Task.LastRunStatus = agentproto.ScheduledRunStatusFailed
					rec.Task.LastRunError = "Run was interrupted by a server restart."
					rec.Task.UpdatedAt = nowISO
					rec.Task.RunCount++
					rec.Task.NextRunAt = nextRunAfterInterrupted(rec.Task, now)
					recovered = true
				}
				cp := rec
				m.tasks[cp.Task.ID] = &cp
			}
			if strings.TrimSpace(metaJSON) != "" {
				var meta scheduledTasksMetaDoc
				if json.Unmarshal([]byte(metaJSON), &meta) == nil {
					if meta.Deliveries != nil {
						m.deliveries = meta.Deliveries
					}
					nowMs := now.UnixMilli()
					for _, rk := range meta.ReplayKeys {
						if rk.ExpiresAt > nowMs {
							m.replayKeys = append(m.replayKeys, rk)
						}
					}
					for i := range meta.Pending {
						p := meta.Pending[i]
						if _, exists := m.tasks[p.TaskID]; !exists {
							continue
						}
						if p.State == "dispatching" || p.State == "running" {
							p.State = "pending"
							p.DueAtMs = nowMs
							recovered = true
						}
						cp := p
						m.pending[cp.DeliveryID] = &cp
					}
					m.tracked = meta.Tracked
					if meta.Elsewhere != nil {
						m.elsewhere = meta.Elsewhere
					}
					for _, attr := range meta.TurnAttributions {
						if strings.TrimSpace(attr.SessionID) == "" || strings.TrimSpace(attr.TurnID) == "" {
							continue
						}
						m.turnAttributions[attr.SessionID+"\x00"+attr.TurnID] = attr
					}
				}
			}
		}
	}
	if recovered {
		m.mu.Lock()
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
	}
	s.SweepExpiredScheduledSessions(context.Background())
	s.rescheduleScheduledTasks()
}

func (s *Service) closeScheduledTasksManager() {
	if s == nil || s.schedTasks == nil {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	m.closed = true
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.mu.Unlock()
	m.wg.Wait()
}

func nextRunAfterInterrupted(task agentproto.ScheduledTask, now time.Time) string {
	if !task.Enabled {
		return ""
	}
	from := now
	if task.Schedule.Type == agentproto.ScheduleTypeOnce && task.LastRunAt != "" {
		if started, ok := agentproto.ParseScheduledISO(task.LastRunAt); ok {
			from = started
		}
	}
	if next := agentproto.NextScheduledRunAt(task.Schedule, from); next != nil {
		return agentproto.FormatScheduledISO(*next)
	}
	return ""
}

func (s *Service) saveScheduledTasksLocked() error {
	if s == nil || s.db == nil {
		return nil
	}
	nowMs := s.currentTime().UnixMilli()
	m := s.schedTasks
	recs := make([]persistedScheduledTaskRecord, 0, len(m.tasks))
	for _, r := range m.tasks {
		cp := *r
		cp.Task = r.Task.Clone()
		recs = append(recs, cp)
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Task.CreatedAt != recs[j].Task.CreatedAt {
			return recs[i].Task.CreatedAt > recs[j].Task.CreatedAt
		}
		return recs[i].Task.ID < recs[j].Task.ID
	})
	rows := make([]kongdb.ScheduledTaskRow, 0, len(recs))
	for _, rec := range recs {
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		updMs := nowMs
		if ts, ok := agentproto.ParseScheduledISO(rec.Task.UpdatedAt); ok {
			updMs = ts.UnixMilli()
		}
		rows = append(rows, kongdb.ScheduledTaskRow{
			ID:          rec.Task.ID,
			ProjectID:   rec.Task.ProjectID,
			Enabled:     rec.Task.Enabled,
			DataJSON:    string(raw),
			UpdatedAtMs: updMs,
		})
	}
	pending := make([]persistedWebhookPending, 0, len(m.pending))
	for _, p := range m.pending {
		pending = append(pending, *p)
	}
	attrs := make([]persistedScheduledTurnAttribution, 0, len(m.turnAttributions))
	for _, attr := range m.turnAttributions {
		attrs = append(attrs, attr)
	}
	sort.Slice(attrs, func(i, j int) bool {
		if attrs[i].CreatedAtMs != attrs[j].CreatedAtMs {
			return attrs[i].CreatedAtMs > attrs[j].CreatedAtMs
		}
		return attrs[i].TurnID < attrs[j].TurnID
	})
	if len(attrs) > maxPersistedTurnAttributions {
		attrs = attrs[:maxPersistedTurnAttributions]
	}
	var tracked []trackedScheduledTurn
	for _, t := range m.tracked {
		if t.Elsewhere {
			tracked = append(tracked, t)
		}
	}
	metaJSON := ""
	if len(m.deliveries) > 0 || len(m.replayKeys) > 0 || len(pending) > 0 || len(attrs) > 0 || len(tracked) > 0 || len(m.elsewhere) > 0 {
		metaRaw, err := json.Marshal(scheduledTasksMetaDoc{
			Deliveries:       m.deliveries,
			ReplayKeys:       m.replayKeys,
			Pending:          pending,
			TurnAttributions: attrs,
			Tracked:          tracked,
			Elsewhere:        m.elsewhere,
		})
		if err != nil {
			return err
		}
		metaJSON = string(metaRaw)
	}
	return s.db.SaveScheduledTasksState(rows, metaJSON, nowMs)
}

func (s *Service) listScheduledTasksLocked() agentproto.ScheduledTaskListResult {
	m := s.schedTasks
	tasks := make([]agentproto.ScheduledTask, 0, len(m.tasks))
	for _, rec := range m.tasks {
		tasks = append(tasks, s.decorateTaskLocked(rec))
	}
	// Stable creation-time descending order so toggling/running never shifts rows under the pointer.
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt != tasks[j].CreatedAt {
			return tasks[i].CreatedAt > tasks[j].CreatedAt
		}
		return tasks[i].ID < tasks[j].ID
	})
	return agentproto.ScheduledTaskListResult{
		Tasks:    tasks,
		TimeZone: agentproto.ServerLocalTimeZoneName(),
	}
}

func (s *Service) notifyScheduledTasksChanged() {
	if s == nil || s.schedTasks == nil {
		return
	}
	m := s.schedTasks
	m.mu.Lock()
	m.dueHintVersion++
	m.dueHintMs = 0
	snap := s.listScheduledTasksLocked()
	raw, _ := json.Marshal(snap)
	sig := string(raw)
	changed := sig != m.lastBroadcastJSON
	if changed {
		m.lastBroadcastJSON = sig
	}
	cb := s.callbacks.onScheduledTasksChanged
	m.mu.Unlock()

	s.rescheduleScheduledTasks()
	if changed && cb != nil {
		cb(snap)
	}
}

// ListScheduledTasks returns all scheduled tasks along with the server's time zone.
func (s *Service) ListScheduledTasks() agentproto.ScheduledTaskListResult {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTaskListResult{TimeZone: agentproto.ServerLocalTimeZoneName()}
	}
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.listScheduledTasksLocked()
}

func generateSecureToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func generateRandomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func (s *Service) isNonGitOrSystemProject(projectID string) bool {
	proj, ok := s.store.FindProject(projectID)
	if !ok {
		return true
	}
	if proj.IsCreation() {
		return true
	}
	if strings.TrimSpace(proj.RootPath) == "" {
		return true
	}
	if _, err := os.Stat(filepath.Join(proj.RootPath, ".git")); err != nil {
		return true
	}
	return false
}

// UpsertScheduledTask creates or updates a scheduled task for the user and persists it atomically.
func (s *Service) UpsertScheduledTask(ctx context.Context, input agentproto.ScheduledTaskUpsertInput) (agentproto.ScheduledTask, error) {
	return s.saveScheduledTask(ctx, input, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson})
}

// saveScheduledTask does so for by, who links the issue it works on.
func (s *Service) saveScheduledTask(ctx context.Context, input agentproto.ScheduledTaskUpsertInput, by agentproto.IssueAuthor) (agentproto.ScheduledTask, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTask{}, errors.New("scheduled task service unavailable")
	}
	if input.DeviceRequirements != nil {
		if input.UseDefaultDevice {
			return agentproto.ScheduledTask{}, errors.New("use_default_device and device_requirements cannot be combined")
		}
		if err := input.DeviceRequirements.Validate(); err != nil {
			return agentproto.ScheduledTask{}, err
		}
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return agentproto.ScheduledTask{}, errors.New("task title is required")
	}
	prompt := strings.TrimSpace(input.Prompt)
	if prompt == "" {
		return agentproto.ScheduledTask{}, errors.New("task prompt is required")
	}
	projectID := strings.TrimSpace(input.ProjectID)
	if projectID == "" {
		return agentproto.ScheduledTask{}, errors.New("project_id is required")
	}
	projectHost := ""
	if _, ok := s.store.FindProject(projectID); !ok {
		if projectHost = firstNonEmptyString(strings.TrimSpace(input.ProjectHost), s.projectHome(nil, projectID)); projectHost == "" {
			return agentproto.ScheduledTask{}, ErrProjectNotFound
		}
	}

	now := s.currentTime()
	taskID := strings.TrimSpace(input.ID)
	if taskID == "" {
		if cmdID := strings.TrimSpace(input.CommandID); cmdID != "" {
			taskID = "scheduled-task:" + cmdID
		} else {
			taskID = newID("stask")
		}
	}

	before, _ := s.findScheduledTask(taskID)
	issue, err := s.pickedScheduleIssue(ctx, input.Issue, before.Issue)
	if err != nil {
		return agentproto.ScheduledTask{}, err
	}
	input.Issue = issue
	if input.Flow, err = s.pickedScheduleFlow(input.Flow, before.Flow, projectID, projectHost); err != nil {
		return agentproto.ScheduledTask{}, err
	}
	if nextScheduleFlow(input.Flow, before.Flow) != nil {
		// Each run is one of its own, on the computer of the project.
		input.SessionID, input.UnbindSession, input.ThreadMode = "", true, agentproto.ScheduledThreadModeNewThread
		input.UseDefaultDevice, input.DeviceRequirements, input.UserSelection = true, nil, nil
	}

	out, err := s.applyScheduledTaskUpsertLocked(now, scheduledTaskBuildOpts{
		taskID:    taskID,
		title:     title,
		prompt:    prompt,
		projectID: projectID, projectHost: projectHost,
		input:  input,
		bindTo: s.chatToBind(ctx, input.SessionID),
	})
	if err != nil {
		return agentproto.ScheduledTask{}, err
	}

	s.notifyScheduledTasksChanged()
	s.scheduleSaved(before, out, by)
	return out, nil
}

type scheduledTaskBuildOpts struct {
	taskID    string
	title     string
	prompt    string
	projectID string
	// projectHost holds the project when this computer does not.
	projectHost string
	bindTo      *boundChat
	threadMode  string
	sessionID   string
	sessionHost string
	nowISO      string
	nextRunISO  string
	schedule    agentproto.ScheduledTaskSchedule
	ws          agentproto.ScheduledTaskWorkspaceStrategy
	input       agentproto.ScheduledTaskUpsertInput
	existing    *agentproto.ScheduledTask
}

func (s *Service) applyScheduledTaskUpsertLocked(now time.Time, opts scheduledTaskBuildOpts) (agentproto.ScheduledTask, error) {
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()

	existingRec := m.tasks[opts.taskID]
	var existing *agentproto.ScheduledTask
	if existingRec != nil {
		cp := existingRec.Task.Clone()
		existing = &cp
	}
	if opts.input.RequireExisting && existing == nil {
		return agentproto.ScheduledTask{}, ErrScheduledTaskNotFound
	}

	threadMode, sessionID, err := resolveScheduledTaskBinding(opts, existing)
	if err != nil {
		return agentproto.ScheduledTask{}, err
	}

	// Validate and normalize schedule.
	schedule, webhookToken, webhookSecret, err := buildScheduleForUpsert(opts.input.Schedule, existingRec)
	if err != nil {
		return agentproto.ScheduledTask{}, err
	}

	scheduleUnchanged := existing != nil && existing.Enabled == opts.input.Enabled && agentproto.IsSameSchedule(existing.Schedule, schedule)
	if !scheduleUnchanged && opts.input.Enabled && schedule.Type == agentproto.ScheduleTypeOnce {
		if agentproto.NextScheduledRunAt(schedule, now) == nil {
			return agentproto.ScheduledTask{}, errors.New("the run time has passed; pick a time in the future")
		}
	}

	ws := agentproto.NormalizeScheduledTaskWorkspaceStrategy(opts.input.WorkspaceStrategy)
	if ws.Type == agentproto.ScheduledWorkspaceWorktree && opts.projectHost == "" && s.isNonGitOrSystemProject(opts.projectID) {
		ws = agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot}
	}
	if ws.Type == agentproto.ScheduledWorkspaceExistingWorktree && strings.TrimSpace(ws.WorktreePath) == "" {
		return agentproto.ScheduledTask{}, errors.New("checkout path is required for existing_worktree workspace strategy")
	}

	var nextRunISO string
	if scheduleUnchanged {
		nextRunISO = existing.NextRunAt
	} else if opts.input.Enabled {
		if next := agentproto.NextScheduledRunAt(schedule, now); next != nil {
			nextRunISO = agentproto.FormatScheduledISO(*next)
		}
	}

	opts.threadMode = threadMode
	opts.sessionID = sessionID
	switch {
	case sessionID == "":
	case opts.bindTo != nil && opts.bindTo.ID == sessionID:
		opts.sessionHost = opts.bindTo.host
	case existing != nil:
		opts.sessionHost = existing.SessionHost
	}
	opts.nowISO = agentproto.FormatScheduledISO(now)
	opts.nextRunISO = nextRunISO
	opts.schedule = schedule
	opts.ws = ws
	opts.existing = existing

	rec := &persistedScheduledTaskRecord{
		Task:          buildScheduledTaskFromUpsert(opts),
		WebhookToken:  webhookToken,
		WebhookSecret: webhookSecret,
	}
	prevRec := m.tasks[opts.taskID]
	m.tasks[opts.taskID] = rec
	if err := s.saveScheduledTasksLocked(); err != nil {
		if prevRec != nil {
			m.tasks[opts.taskID] = prevRec
		} else {
			delete(m.tasks, opts.taskID)
		}
		return agentproto.ScheduledTask{}, err
	}
	return s.decorateTaskLocked(rec), nil
}

// boundChat is a chat that a task is to go on in, and the other computer that
// has it, if so.
type boundChat struct {
	agentproto.Session
	host string
}

func (s *Service) chatToBind(ctx context.Context, sessionID string) *boundChat {
	sessionID = strings.TrimSpace(sessionID)
	if from := callFromElsewhere(ctx); from != nil && from.Session != nil && from.Session.ID == sessionID {
		return &boundChat{Session: *from.Session, host: from.Device}
	}
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		return &boundChat{Session: sess}
	}
	// Looking a chat up asks no other computer, so a call from one may too.
	if at, sess, ok := s.chatElsewhere(context.Background(), sessionID); ok {
		return &boundChat{Session: sess, host: at.HostID}
	}
	return nil
}

func resolveScheduledTaskBinding(opts scheduledTaskBuildOpts, existing *agentproto.ScheduledTask) (string, string, error) {
	projectID, input := opts.projectID, opts.input
	// Resolve thread mode and bound session.
	threadMode := strings.TrimSpace(input.ThreadMode)
	if threadMode == "" {
		if existing != nil {
			threadMode = agentproto.EffectiveScheduledTaskThreadMode(existing.ThreadMode, existing.SessionID)
		} else if strings.TrimSpace(input.SessionID) != "" {
			threadMode = agentproto.ScheduledThreadModeContinue
		} else {
			threadMode = agentproto.ScheduledThreadModeNewThread
		}
	}
	if threadMode != agentproto.ScheduledThreadModeNewThread && threadMode != agentproto.ScheduledThreadModeContinue && threadMode != agentproto.ScheduledThreadModeFreshSession {
		return "", "", fmt.Errorf("invalid thread_mode %q", threadMode)
	}

	keptSessionID := strings.TrimSpace(input.SessionID)
	if keptSessionID == "" && !input.UnbindSession && existing != nil {
		keptSessionID = existing.SessionID
	}
	movedOffSession := existing != nil && existing.ProjectID != projectID && keptSessionID == existing.SessionID
	sessionID := keptSessionID
	if threadMode == agentproto.ScheduledThreadModeNewThread || movedOffSession {
		sessionID = ""
	}
	if sessionID != "" && (existing == nil || sessionID != existing.SessionID) {
		if opts.bindTo == nil {
			return "", "", errors.New("that thread no longer exists or is archived")
		}
		if opts.bindTo.ProjectID != projectID {
			return "", "", errors.New("that thread belongs to a different project")
		}
	}
	return threadMode, sessionID, nil
}

func buildScheduledTaskFromUpsert(opts scheduledTaskBuildOpts) agentproto.ScheduledTask {
	createdBy := strings.TrimSpace(opts.input.CreatedBy)
	if opts.existing != nil && opts.existing.CreatedBy != "" {
		createdBy = opts.existing.CreatedBy
	} else if createdBy == "" {
		createdBy = "user"
	}
	creationSource := strings.TrimSpace(opts.input.CreationSource)
	if creationSource == "" {
		if opts.existing != nil && opts.existing.CreationSource != "" {
			creationSource = opts.existing.CreationSource
		} else {
			creationSource = "desktop"
		}
	}

	task := agentproto.ScheduledTask{
		DeviceRequirements: agentproto.CloneDeviceRequirements(opts.input.DeviceRequirements),
		UserSelection:      opts.input.UserSelection,
		ID:                 opts.taskID,
		Title:              opts.title,
		Prompt:             opts.prompt,
		Enabled:            opts.input.Enabled,
		Schedule:           opts.schedule,
		ProjectID:          opts.projectID,
		ProjectHost:        opts.projectHost,
		SessionID:          opts.sessionID,
		SessionHost:        opts.sessionHost,
		ThreadMode:         opts.threadMode,
		WorkspaceStrategy:  opts.ws,
		Engine:             strings.TrimSpace(opts.input.Engine),
		Model:              strings.TrimSpace(opts.input.Model),
		ReasoningEffort:    strings.TrimSpace(opts.input.ReasoningEffort),
		ServiceTier:        strings.TrimSpace(opts.input.ServiceTier),
		RuntimeMode:        agentproto.NormalizeRuntimeMode(opts.input.RuntimeMode),
		CreatedBy:          createdBy,
		CreationSource:     creationSource,
		CreatedAt:          opts.nowISO,
		UpdatedAt:          opts.nowISO,
		NextRunAt:          opts.nextRunISO,
		LastRunStatus:      agentproto.ScheduledRunStatusNever,
	}
	var before *agentproto.ScheduledIssue
	if opts.existing != nil {
		before = opts.existing.Issue
	}
	task.Issue = nextScheduleIssue(opts.input.Issue, before)
	var flow *agentproto.ScheduledFlow
	if opts.existing != nil {
		flow = opts.existing.Flow
	}
	task.Flow = nextScheduleFlow(opts.input.Flow, flow)
	if opts.existing != nil {
		if task.DeviceRequirements == nil {
			task.DeviceRequirements = agentproto.CloneDeviceRequirements(opts.existing.DeviceRequirements)
		}
		if task.UserSelection == nil {
			task.UserSelection = opts.existing.UserSelection
		}
		task.CreatedAt = opts.existing.CreatedAt
		task.LastRunAt = opts.existing.LastRunAt
		task.LastRunSessionID, task.LastRunSessionHost = opts.existing.LastRunSessionID, opts.existing.LastRunSessionHost
		task.LastRunStatus = opts.existing.LastRunStatus
		task.LastRunError = opts.existing.LastRunError
		task.LastRunFlow, task.LastRunFlowHost = opts.existing.LastRunFlow, opts.existing.LastRunFlowHost
		task.RunCount = opts.existing.RunCount
		if task.Engine == "" {
			task.Engine = opts.existing.Engine
		}
	}
	task = task.Clone()
	// A task runs on the project's computer, on one the user picked, or on one
	// that meets its requirements. The newest choice replaces the earlier one.
	fixed := opts.input.UserSelection != nil && agentproto.NamedComputer(opts.input.UserSelection.ServerID) != ""
	if opts.input.UseDefaultDevice || fixed && opts.input.DeviceRequirements == nil {
		task.DeviceRequirements = nil
		if task.UserSelection != nil {
			task.UserSelection.DeviceRequirements = nil
		}
	}
	if task.UserSelection != nil && (opts.input.UseDefaultDevice || opts.input.DeviceRequirements != nil && !fixed) {
		task.UserSelection.ServerID = ""
	}
	return task
}

func buildScheduleForUpsert(in agentproto.ScheduledTaskUpsertSchedule, existing *persistedScheduledTaskRecord) (agentproto.ScheduledTaskSchedule, string, string, error) {
	switch strings.TrimSpace(in.Type) {
	case agentproto.ScheduleTypeInterval:
		if in.EveryMs < agentproto.MinScheduledTaskIntervalMs {
			return agentproto.ScheduledTaskSchedule{}, "", "", fmt.Errorf("interval must be at least %d ms (1 minute)", agentproto.MinScheduledTaskIntervalMs)
		}
		return agentproto.ScheduledTaskSchedule{
			Type:    agentproto.ScheduleTypeInterval,
			EveryMs: in.EveryMs,
		}, "", "", nil

	case agentproto.ScheduleTypeFixedTime:
		h, min, ok := agentproto.ParseTimeOfDay(in.TimeOfDay)
		if !ok {
			return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("time_of_day must be HH:MM")
		}
		return agentproto.ScheduledTaskSchedule{
			Type:      agentproto.ScheduleTypeFixedTime,
			TimeOfDay: agentproto.FormatTimeOfDay(h, min),
			Weekdays:  agentproto.NormalizeWeekdays(in.Weekdays),
		}, "", "", nil

	case agentproto.ScheduleTypeMonthly, agentproto.ScheduleTypeYearly:
		h, min, ok := agentproto.ParseTimeOfDay(in.TimeOfDay)
		if !ok {
			return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("time_of_day must be HH:MM")
		}
		out := agentproto.ScheduledTaskSchedule{Type: strings.TrimSpace(in.Type), TimeOfDay: agentproto.FormatTimeOfDay(h, min), Day: in.Day}
		if out.Type == agentproto.ScheduleTypeYearly {
			out.Month = in.Month
		}
		if err := agentproto.ValidateScheduleDate(out.Type, out.Month, out.Day); err != nil {
			return agentproto.ScheduledTaskSchedule{}, "", "", err
		}
		return out, "", "", nil

	case agentproto.ScheduleTypeOnce:
		parsed, ok := agentproto.ParseScheduledISO(in.RunAt)
		if !ok {
			return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("run_at must be a valid RFC3339 date-time with timezone offset")
		}
		return agentproto.ScheduledTaskSchedule{
			Type:  agentproto.ScheduleTypeOnce,
			RunAt: agentproto.FormatScheduledISO(parsed),
		}, "", "", nil

	case agentproto.ScheduleTypeWebhook:
		token := ""
		if existing != nil && existing.WebhookToken != "" {
			token = existing.WebhookToken
		} else {
			var err error
			token, err = generateSecureToken(32)
			if err != nil {
				return agentproto.ScheduledTaskSchedule{}, "", "", err
			}
		}

		var sigOut *agentproto.ScheduledTaskWebhookSignature
		secret := ""
		if in.ClearSignature || in.Signature == nil {
			sigOut = nil
			secret = ""
		} else {
			header := strings.ToLower(strings.TrimSpace(in.Signature.Header))
			if header == "" {
				return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("webhook signature header is required")
			}
			enc := strings.ToLower(strings.TrimSpace(in.Signature.Encoding))
			if enc == "" {
				enc = "hex"
			}
			if enc != "hex" && enc != "base64" {
				return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("webhook signature encoding must be hex or base64")
			}
			providedSecret := strings.TrimSpace(in.Signature.Secret)
			if providedSecret != "" {
				secret = providedSecret
			} else if existing != nil && existing.WebhookSecret != "" {
				secret = existing.WebhookSecret
			}
			if secret == "" {
				return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("a webhook signature check needs a signing secret")
			}
			sigOut = &agentproto.ScheduledTaskWebhookSignature{
				Header:   header,
				Encoding: enc,
				Prefix:   in.Signature.Prefix,
			}
		}

		var maxAge *int
		if in.MaxDeliveryAgeMinutes != nil {
			v := *in.MaxDeliveryAgeMinutes
			if v < 1 || v > agentproto.MaxWebhookDeliveryAgeMinutes {
				return agentproto.ScheduledTaskSchedule{}, "", "", fmt.Errorf("max_delivery_age_minutes must be between 1 and %d", agentproto.MaxWebhookDeliveryAgeMinutes)
			}
			maxAge = &v
		}

		var dedupe *agentproto.ScheduledTaskWebhookDedupe
		if in.Dedupe != nil {
			rk := strings.TrimSpace(in.Dedupe.ReplayKey)
			ck := strings.TrimSpace(in.Dedupe.CoalesceKey)
			win := in.Dedupe.CoalesceWindowSeconds
			if rk != "" && !agentproto.IsWebhookDedupeTemplate(rk) {
				return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("replay_key must contain a valid request placeholder")
			}
			if ck != "" && !agentproto.IsWebhookDedupeTemplate(ck) {
				return agentproto.ScheduledTaskSchedule{}, "", "", errors.New("coalesce_key must contain a valid request placeholder")
			}
			if win != 0 && (win < agentproto.MinWebhookCoalesceWindowSeconds || win > agentproto.MaxWebhookCoalesceWindowSeconds) {
				return agentproto.ScheduledTaskSchedule{}, "", "", fmt.Errorf("coalesce_window_seconds must be between %d and %d", agentproto.MinWebhookCoalesceWindowSeconds, agentproto.MaxWebhookCoalesceWindowSeconds)
			}
			if rk != "" || ck != "" {
				if ck != "" && win == 0 {
					win = agentproto.DefaultWebhookCoalesceWindowSeconds
				}
				dedupe = &agentproto.ScheduledTaskWebhookDedupe{
					ReplayKey:             rk,
					CoalesceKey:           ck,
					CoalesceWindowSeconds: win,
				}
			}
		} else if existing != nil && existing.Task.Schedule.Type == agentproto.ScheduleTypeWebhook && existing.Task.Schedule.Dedupe != nil {
			d := *existing.Task.Schedule.Dedupe
			dedupe = &d
		}

		var filters []agentproto.ScheduledTaskWebhookFilter
		rawFilters := in.Filters
		if !in.HasFilters && len(rawFilters) == 0 && existing != nil && existing.Task.Schedule.Type == agentproto.ScheduleTypeWebhook {
			rawFilters = existing.Task.Schedule.Filters
		}
		if len(rawFilters) > agentproto.MaxWebhookFilters {
			return agentproto.ScheduledTaskSchedule{}, "", "", fmt.Errorf("at most %d webhook filters are allowed", agentproto.MaxWebhookFilters)
		}
		for _, f := range rawFilters {
			f.Path = strings.TrimSpace(f.Path)
			if err := agentproto.ValidateWebhookFilter(f); err != nil {
				return agentproto.ScheduledTaskSchedule{}, "", "", err
			}
			filters = append(filters, f)
		}

		return agentproto.ScheduledTaskSchedule{
			Type:                  agentproto.ScheduleTypeWebhook,
			Signature:             sigOut,
			MaxDeliveryAgeMinutes: maxAge,
			Dedupe:                dedupe,
			Filters:               filters,
		}, token, secret, nil

	default:
		return agentproto.ScheduledTaskSchedule{}, "", "", fmt.Errorf("unsupported schedule type %q", in.Type)
	}
}
