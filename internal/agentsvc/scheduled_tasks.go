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
	"kong/internal/kongdb"
	"os"
	"path/filepath"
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
	Task          ScheduledTask `json:"task"`
	WebhookToken  string        `json:"webhook_token,omitempty"`
	WebhookSecret string        `json:"webhook_secret,omitempty"`
}

type persistedWebhookReplayKey struct {
	TaskID     string `json:"task_id"`
	ReplayKey  string `json:"replay_key"`
	DeliveryID string `json:"delivery_id"`
	ExpiresAt  int64  `json:"expires_at_ms"`
}

type persistedWebhookPending struct {
	DeliveryID  string         `json:"delivery_id"`
	TaskID      string         `json:"task_id"`
	CoalesceKey string         `json:"coalesce_key"`
	DueAtMs     int64          `json:"due_at_ms"`
	State       string         `json:"state"` // "pending" | "dispatching" | "running"
	TaskSnap    ScheduledTask  `json:"task_snap"`
	Request     WebhookRequest `json:"request"`
	DeliveryIDs []string       `json:"delivery_ids"`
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

type trackedScheduledTurn struct {
	taskID       string
	startedAtISO string
	isOnce       bool
	onceRunAt    time.Time
}

type scheduledTaskManager struct {
	mu                  sync.Mutex
	tasks               map[string]*persistedScheduledTaskRecord
	deliveries          map[string][]ScheduledTaskWebhookDelivery
	replayKeys          []persistedWebhookReplayKey
	pending             map[string]*persistedWebhookPending
	turnAttributions    map[string]persistedScheduledTurnAttribution // key: sessionID + "\x00" + turnID
	activeRuns          map[string]bool
	trackedTurns        map[string]trackedScheduledTurn // key: sessionID + "\x00" + turnID
	trackedSessionIndex map[string]map[string]struct{}  // sessionID -> set of tracked keys
	webhookQueued       map[string]int                  // key: taskID + "\x00" + createdAt
	webhookRates        map[string]*webhookRateWindow
	webhookRejRates     map[string]*webhookRateWindow
	webhookDedupeLogs   map[string][]int64
	webhookFilterLogs   map[string][]int64
	timer               *time.Timer
	dueHintMs           int64
	dueHintVersion      uint64
	lastBroadcastJSON   string
	closed              bool
	wg                  sync.WaitGroup
}

func newScheduledTaskManager() *scheduledTaskManager {
	return &scheduledTaskManager{
		tasks:               make(map[string]*persistedScheduledTaskRecord),
		deliveries:          make(map[string][]ScheduledTaskWebhookDelivery),
		pending:             make(map[string]*persistedWebhookPending),
		turnAttributions:    make(map[string]persistedScheduledTurnAttribution),
		activeRuns:          make(map[string]bool),
		trackedTurns:        make(map[string]trackedScheduledTurn),
		trackedSessionIndex: make(map[string]map[string]struct{}),
		webhookQueued:       make(map[string]int),
		webhookRates:        make(map[string]*webhookRateWindow),
		webhookRejRates:     make(map[string]*webhookRateWindow),
		webhookDedupeLogs:   make(map[string][]int64),
		webhookFilterLogs:   make(map[string][]int64),
	}
}

func (s *Service) webhookBaseURL() string {
	if s == nil {
		return ""
	}
	if s.callbacks.webhookBaseURLFn != nil {
		return strings.TrimRight(strings.TrimSpace(s.callbacks.webhookBaseURLFn()), "/")
	}
	ep := strings.TrimSpace(s.serverEndpoint)
	if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") {
		return strings.TrimRight(ep, "/")
	}
	return ""
}

func (s *Service) decorateTaskLocked(rec *persistedScheduledTaskRecord) ScheduledTask {
	t := rec.Task.Clone()
	t.ThreadMode = EffectiveScheduledTaskThreadMode(t.ThreadMode, t.SessionID)
	t.RuntimeMode = NormalizeRuntimeMode(t.RuntimeMode)
	t.WorkspaceStrategy = NormalizeScheduledTaskWorkspaceStrategy(t.WorkspaceStrategy)
	if t.Schedule.Type == ScheduleTypeWebhook && rec.WebhookToken != "" {
		path := fmt.Sprintf("%s/%s/%s", scheduledTaskWebhookRoutePrefix, t.ID, rec.WebhookToken)
		base := s.webhookBaseURL()
		fullURL := ""
		if base != "" {
			fullURL = base + path
		}
		t.Webhook = &ScheduledTaskWebhookEndpoint{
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
	Deliveries       map[string][]ScheduledTaskWebhookDelivery `json:"deliveries,omitempty"`
	ReplayKeys       []persistedWebhookReplayKey               `json:"replay_keys,omitempty"`
	Pending          []persistedWebhookPending                 `json:"pending,omitempty"`
	TurnAttributions []persistedScheduledTurnAttribution       `json:"turn_attributions,omitempty"`
}

func (s *Service) initScheduledTasks() {
	m := newScheduledTaskManager()
	s.schedTasks = m

	recovered := false
	if s.db != nil {
		rows, metaJSON, err := s.db.LoadScheduledTasksState()
		if err == nil {
			now := s.currentTime()
			nowISO := FormatScheduledISO(now)
			for _, row := range rows {
				var rec persistedScheduledTaskRecord
				if json.Unmarshal([]byte(row.DataJSON), &rec) != nil || strings.TrimSpace(rec.Task.ID) == "" {
					continue
				}
				rec.Task.ThreadMode = EffectiveScheduledTaskThreadMode(rec.Task.ThreadMode, rec.Task.SessionID)
				rec.Task.RuntimeMode = NormalizeRuntimeMode(rec.Task.RuntimeMode)
				rec.Task.WorkspaceStrategy = NormalizeScheduledTaskWorkspaceStrategy(rec.Task.WorkspaceStrategy)
				if rec.Task.LastRunStatus == "" {
					rec.Task.LastRunStatus = ScheduledRunStatusNever
				}
				// Crash recovery: reset stuck 'running' rows so the scheduler does not skip them forever.
				if rec.Task.LastRunStatus == ScheduledRunStatusRunning {
					rec.Task.LastRunStatus = ScheduledRunStatusFailed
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

func nextRunAfterInterrupted(task ScheduledTask, now time.Time) string {
	if !task.Enabled {
		return ""
	}
	from := now
	if task.Schedule.Type == ScheduleTypeOnce && task.LastRunAt != "" {
		if started, ok := ParseScheduledISO(task.LastRunAt); ok {
			from = started
		}
	}
	if next := NextScheduledRunAt(task.Schedule, from); next != nil {
		return FormatScheduledISO(*next)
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
		if ts, ok := ParseScheduledISO(rec.Task.UpdatedAt); ok {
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
	metaJSON := ""
	if len(m.deliveries) > 0 || len(m.replayKeys) > 0 || len(pending) > 0 || len(attrs) > 0 {
		metaRaw, err := json.Marshal(scheduledTasksMetaDoc{
			Deliveries:       m.deliveries,
			ReplayKeys:       m.replayKeys,
			Pending:          pending,
			TurnAttributions: attrs,
		})
		if err != nil {
			return err
		}
		metaJSON = string(metaRaw)
	}
	return s.db.SaveScheduledTasksState(rows, metaJSON, nowMs)
}

func (s *Service) listScheduledTasksLocked() ScheduledTaskListResult {
	m := s.schedTasks
	tasks := make([]ScheduledTask, 0, len(m.tasks))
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
	return ScheduledTaskListResult{
		Tasks:    tasks,
		TimeZone: ServerLocalTimeZoneName(),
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
func (s *Service) ListScheduledTasks() ScheduledTaskListResult {
	if s == nil || s.schedTasks == nil {
		return ScheduledTaskListResult{TimeZone: ServerLocalTimeZoneName()}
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

// UpsertScheduledTask creates or updates a scheduled task and persists it atomically.
func (s *Service) UpsertScheduledTask(ctx context.Context, input ScheduledTaskUpsertInput) (ScheduledTask, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTask{}, errors.New("scheduled task service unavailable")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return ScheduledTask{}, errors.New("task title is required")
	}
	prompt := strings.TrimSpace(input.Prompt)
	if prompt == "" {
		return ScheduledTask{}, errors.New("task prompt is required")
	}
	projectID := strings.TrimSpace(input.ProjectID)
	if projectID == "" {
		return ScheduledTask{}, errors.New("project_id is required")
	}
	if _, ok := s.store.FindProject(projectID); !ok {
		return ScheduledTask{}, ErrProjectNotFound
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

	out, err := s.applyScheduledTaskUpsertLocked(now, scheduledTaskBuildOpts{
		taskID:    taskID,
		title:     title,
		prompt:    prompt,
		projectID: projectID,
		input:     input,
	})
	if err != nil {
		return ScheduledTask{}, err
	}

	s.notifyScheduledTasksChanged()
	return out, nil
}

type scheduledTaskBuildOpts struct {
	taskID     string
	title      string
	prompt     string
	projectID  string
	threadMode string
	sessionID  string
	nowISO     string
	nextRunISO string
	schedule   ScheduledTaskSchedule
	ws         ScheduledTaskWorkspaceStrategy
	input      ScheduledTaskUpsertInput
	existing   *ScheduledTask
}

func (s *Service) applyScheduledTaskUpsertLocked(now time.Time, opts scheduledTaskBuildOpts) (ScheduledTask, error) {
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()

	existingRec := m.tasks[opts.taskID]
	var existing *ScheduledTask
	if existingRec != nil {
		cp := existingRec.Task.Clone()
		existing = &cp
	}
	if opts.input.RequireExisting && existing == nil {
		return ScheduledTask{}, ErrScheduledTaskNotFound
	}

	threadMode, sessionID, err := s.resolveScheduledTaskUpsertBindingLocked(opts.projectID, opts.input, existing)
	if err != nil {
		return ScheduledTask{}, err
	}

	// Validate and normalize schedule.
	schedule, webhookToken, webhookSecret, err := buildScheduleForUpsert(opts.input.Schedule, existingRec)
	if err != nil {
		return ScheduledTask{}, err
	}

	scheduleUnchanged := existing != nil && existing.Enabled == opts.input.Enabled && IsSameSchedule(existing.Schedule, schedule)
	if !scheduleUnchanged && opts.input.Enabled && schedule.Type == ScheduleTypeOnce {
		if NextScheduledRunAt(schedule, now) == nil {
			return ScheduledTask{}, errors.New("the run time has passed; pick a time in the future")
		}
	}

	ws := NormalizeScheduledTaskWorkspaceStrategy(opts.input.WorkspaceStrategy)
	if ws.Type == ScheduledWorkspaceWorktree && s.isNonGitOrSystemProject(opts.projectID) {
		ws = ScheduledTaskWorkspaceStrategy{Type: ScheduledWorkspaceRoot}
	}
	if ws.Type == ScheduledWorkspaceExistingWorktree && strings.TrimSpace(ws.WorktreePath) == "" {
		return ScheduledTask{}, errors.New("checkout path is required for existing_worktree workspace strategy")
	}

	var nextRunISO string
	if scheduleUnchanged {
		nextRunISO = existing.NextRunAt
	} else if opts.input.Enabled {
		if next := NextScheduledRunAt(schedule, now); next != nil {
			nextRunISO = FormatScheduledISO(*next)
		}
	}

	opts.threadMode = threadMode
	opts.sessionID = sessionID
	opts.nowISO = FormatScheduledISO(now)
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
		return ScheduledTask{}, err
	}
	return s.decorateTaskLocked(rec), nil
}

func (s *Service) resolveScheduledTaskUpsertBindingLocked(projectID string, input ScheduledTaskUpsertInput, existing *ScheduledTask) (string, string, error) {
	// Resolve thread mode and bound session.
	threadMode := strings.TrimSpace(input.ThreadMode)
	if threadMode == "" {
		if existing != nil {
			threadMode = EffectiveScheduledTaskThreadMode(existing.ThreadMode, existing.SessionID)
		} else if strings.TrimSpace(input.SessionID) != "" {
			threadMode = ScheduledThreadModeContinue
		} else {
			threadMode = ScheduledThreadModeNewThread
		}
	}
	if threadMode != ScheduledThreadModeNewThread && threadMode != ScheduledThreadModeContinue && threadMode != ScheduledThreadModeFreshSession {
		return "", "", fmt.Errorf("invalid thread_mode %q", threadMode)
	}

	keptSessionID := strings.TrimSpace(input.SessionID)
	if keptSessionID == "" && !input.UnbindSession && existing != nil {
		keptSessionID = existing.SessionID
	}
	movedOffSession := existing != nil && existing.ProjectID != projectID && keptSessionID == existing.SessionID
	sessionID := keptSessionID
	if threadMode == ScheduledThreadModeNewThread || movedOffSession {
		sessionID = ""
	}
	if sessionID != "" && (existing == nil || sessionID != existing.SessionID) {
		sess, _, ok := s.store.FindSession(sessionID)
		if !ok {
			return "", "", errors.New("that thread no longer exists or is archived")
		}
		if sess.ProjectID != projectID {
			return "", "", errors.New("that thread belongs to a different project")
		}
	}
	return threadMode, sessionID, nil
}

func buildScheduledTaskFromUpsert(opts scheduledTaskBuildOpts) ScheduledTask {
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

	task := ScheduledTask{
		ID:                opts.taskID,
		Title:             opts.title,
		Prompt:            opts.prompt,
		Enabled:           opts.input.Enabled,
		Schedule:          opts.schedule,
		ProjectID:         opts.projectID,
		SessionID:         opts.sessionID,
		ThreadMode:        opts.threadMode,
		WorkspaceStrategy: opts.ws,
		Engine:            strings.TrimSpace(opts.input.Engine),
		Model:             strings.TrimSpace(opts.input.Model),
		ReasoningEffort:   strings.TrimSpace(opts.input.ReasoningEffort),
		ServiceTier:       strings.TrimSpace(opts.input.ServiceTier),
		RuntimeMode:       NormalizeRuntimeMode(opts.input.RuntimeMode),
		CreatedBy:         createdBy,
		CreationSource:    creationSource,
		CreatedAt:         opts.nowISO,
		UpdatedAt:         opts.nowISO,
		NextRunAt:         opts.nextRunISO,
		LastRunStatus:     ScheduledRunStatusNever,
	}
	if opts.existing != nil {
		task.CreatedAt = opts.existing.CreatedAt
		task.LastRunAt = opts.existing.LastRunAt
		task.LastRunStatus = opts.existing.LastRunStatus
		task.LastRunError = opts.existing.LastRunError
		task.RunCount = opts.existing.RunCount
		if task.Engine == "" {
			task.Engine = opts.existing.Engine
		}
	}
	return task
}

func buildScheduleForUpsert(in ScheduledTaskUpsertSchedule, existing *persistedScheduledTaskRecord) (ScheduledTaskSchedule, string, string, error) {
	switch strings.TrimSpace(in.Type) {
	case ScheduleTypeInterval:
		if in.EveryMs < MinScheduledTaskIntervalMs {
			return ScheduledTaskSchedule{}, "", "", fmt.Errorf("interval must be at least %d ms (1 minute)", MinScheduledTaskIntervalMs)
		}
		return ScheduledTaskSchedule{
			Type:    ScheduleTypeInterval,
			EveryMs: in.EveryMs,
		}, "", "", nil

	case ScheduleTypeFixedTime:
		h, min, ok := ParseTimeOfDay(in.TimeOfDay)
		if !ok {
			return ScheduledTaskSchedule{}, "", "", errors.New("time_of_day must be HH:MM")
		}
		return ScheduledTaskSchedule{
			Type:      ScheduleTypeFixedTime,
			TimeOfDay: FormatTimeOfDay(h, min),
			Weekdays:  NormalizeWeekdays(in.Weekdays),
		}, "", "", nil

	case ScheduleTypeOnce:
		parsed, ok := ParseScheduledISO(in.RunAt)
		if !ok {
			return ScheduledTaskSchedule{}, "", "", errors.New("run_at must be a valid RFC3339 date-time with timezone offset")
		}
		return ScheduledTaskSchedule{
			Type:  ScheduleTypeOnce,
			RunAt: FormatScheduledISO(parsed),
		}, "", "", nil

	case ScheduleTypeWebhook:
		token := ""
		if existing != nil && existing.WebhookToken != "" {
			token = existing.WebhookToken
		} else {
			var err error
			token, err = generateSecureToken(32)
			if err != nil {
				return ScheduledTaskSchedule{}, "", "", err
			}
		}

		var sigOut *ScheduledTaskWebhookSignature
		secret := ""
		if in.ClearSignature || in.Signature == nil {
			sigOut = nil
			secret = ""
		} else {
			header := strings.ToLower(strings.TrimSpace(in.Signature.Header))
			if header == "" {
				return ScheduledTaskSchedule{}, "", "", errors.New("webhook signature header is required")
			}
			enc := strings.ToLower(strings.TrimSpace(in.Signature.Encoding))
			if enc == "" {
				enc = "hex"
			}
			if enc != "hex" && enc != "base64" {
				return ScheduledTaskSchedule{}, "", "", errors.New("webhook signature encoding must be hex or base64")
			}
			providedSecret := strings.TrimSpace(in.Signature.Secret)
			if providedSecret != "" {
				secret = providedSecret
			} else if existing != nil && existing.WebhookSecret != "" {
				secret = existing.WebhookSecret
			}
			if secret == "" {
				return ScheduledTaskSchedule{}, "", "", errors.New("a webhook signature check needs a signing secret")
			}
			sigOut = &ScheduledTaskWebhookSignature{
				Header:   header,
				Encoding: enc,
				Prefix:   in.Signature.Prefix,
			}
		}

		var maxAge *int
		if in.MaxDeliveryAgeMinutes != nil {
			v := *in.MaxDeliveryAgeMinutes
			if v < 1 || v > MaxWebhookDeliveryAgeMinutes {
				return ScheduledTaskSchedule{}, "", "", fmt.Errorf("max_delivery_age_minutes must be between 1 and %d", MaxWebhookDeliveryAgeMinutes)
			}
			maxAge = &v
		}

		var dedupe *ScheduledTaskWebhookDedupe
		if in.Dedupe != nil {
			rk := strings.TrimSpace(in.Dedupe.ReplayKey)
			ck := strings.TrimSpace(in.Dedupe.CoalesceKey)
			win := in.Dedupe.CoalesceWindowSeconds
			if rk != "" && !IsWebhookDedupeTemplate(rk) {
				return ScheduledTaskSchedule{}, "", "", errors.New("replay_key must contain a valid request placeholder")
			}
			if ck != "" && !IsWebhookDedupeTemplate(ck) {
				return ScheduledTaskSchedule{}, "", "", errors.New("coalesce_key must contain a valid request placeholder")
			}
			if win != 0 && (win < MinWebhookCoalesceWindowSeconds || win > MaxWebhookCoalesceWindowSeconds) {
				return ScheduledTaskSchedule{}, "", "", fmt.Errorf("coalesce_window_seconds must be between %d and %d", MinWebhookCoalesceWindowSeconds, MaxWebhookCoalesceWindowSeconds)
			}
			if rk != "" || ck != "" {
				if ck != "" && win == 0 {
					win = DefaultWebhookCoalesceWindowSeconds
				}
				dedupe = &ScheduledTaskWebhookDedupe{
					ReplayKey:             rk,
					CoalesceKey:           ck,
					CoalesceWindowSeconds: win,
				}
			}
		} else if existing != nil && existing.Task.Schedule.Type == ScheduleTypeWebhook && existing.Task.Schedule.Dedupe != nil {
			d := *existing.Task.Schedule.Dedupe
			dedupe = &d
		}

		var filters []ScheduledTaskWebhookFilter
		rawFilters := in.Filters
		if !in.HasFilters && len(rawFilters) == 0 && existing != nil && existing.Task.Schedule.Type == ScheduleTypeWebhook {
			rawFilters = existing.Task.Schedule.Filters
		}
		if len(rawFilters) > MaxWebhookFilters {
			return ScheduledTaskSchedule{}, "", "", fmt.Errorf("at most %d webhook filters are allowed", MaxWebhookFilters)
		}
		for _, f := range rawFilters {
			f.Path = strings.TrimSpace(f.Path)
			if err := ValidateWebhookFilter(f); err != nil {
				return ScheduledTaskSchedule{}, "", "", err
			}
			filters = append(filters, f)
		}

		return ScheduledTaskSchedule{
			Type:                  ScheduleTypeWebhook,
			Signature:             sigOut,
			MaxDeliveryAgeMinutes: maxAge,
			Dedupe:                dedupe,
			Filters:               filters,
		}, token, secret, nil

	default:
		return ScheduledTaskSchedule{}, "", "", fmt.Errorf("unsupported schedule type %q", in.Type)
	}
}
