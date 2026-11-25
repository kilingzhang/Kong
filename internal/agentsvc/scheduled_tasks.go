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
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/kongdb"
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

type scheduledTasksDisk struct {
	SchemaVersion    int                                       `json:"schema_version"`
	Tasks            []persistedScheduledTaskRecord            `json:"tasks"`
	Deliveries       map[string][]ScheduledTaskWebhookDelivery `json:"deliveries,omitempty"`
	ReplayKeys       []persistedWebhookReplayKey               `json:"replay_keys,omitempty"`
	Pending          []persistedWebhookPending                 `json:"pending,omitempty"`
	TurnAttributions []persistedScheduledTurnAttribution       `json:"turn_attributions,omitempty"`
}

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
	if s.webhookBaseURLFn != nil {
		return strings.TrimRight(strings.TrimSpace(s.webhookBaseURLFn()), "/")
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
	cb := s.onScheduledTasksChanged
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
	nowISO := FormatScheduledISO(now)

	taskID := strings.TrimSpace(input.ID)
	if taskID == "" {
		if cmdID := strings.TrimSpace(input.CommandID); cmdID != "" {
			taskID = "scheduled-task:" + cmdID
		} else {
			taskID = newID("stask")
		}
	}

	m := s.schedTasks
	m.mu.Lock()
	existingRec := m.tasks[taskID]
	var existing *ScheduledTask
	if existingRec != nil {
		cp := existingRec.Task.Clone()
		existing = &cp
	}
	if input.RequireExisting && existing == nil {
		m.mu.Unlock()
		return ScheduledTask{}, ErrScheduledTaskNotFound
	}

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
		m.mu.Unlock()
		return ScheduledTask{}, fmt.Errorf("invalid thread_mode %q", threadMode)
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
			m.mu.Unlock()
			return ScheduledTask{}, errors.New("that thread no longer exists or is archived")
		}
		if sess.ProjectID != projectID {
			m.mu.Unlock()
			return ScheduledTask{}, errors.New("that thread belongs to a different project")
		}
	}

	// Validate and normalize schedule.
	schedule, webhookToken, webhookSecret, err := buildScheduleForUpsert(input.Schedule, existingRec)
	if err != nil {
		m.mu.Unlock()
		return ScheduledTask{}, err
	}

	scheduleUnchanged := existing != nil && existing.Enabled == input.Enabled && IsSameSchedule(existing.Schedule, schedule)
	if !scheduleUnchanged && input.Enabled && schedule.Type == ScheduleTypeOnce {
		if NextScheduledRunAt(schedule, now) == nil {
			m.mu.Unlock()
			return ScheduledTask{}, errors.New("the run time has passed; pick a time in the future")
		}
	}

	ws := NormalizeScheduledTaskWorkspaceStrategy(input.WorkspaceStrategy)
	if ws.Type == ScheduledWorkspaceWorktree && s.isNonGitOrSystemProject(projectID) {
		ws = ScheduledTaskWorkspaceStrategy{Type: ScheduledWorkspaceRoot}
	}
	if ws.Type == ScheduledWorkspaceExistingWorktree && strings.TrimSpace(ws.WorktreePath) == "" {
		m.mu.Unlock()
		return ScheduledTask{}, errors.New("checkout path is required for existing_worktree workspace strategy")
	}

	var nextRunISO string
	if scheduleUnchanged {
		nextRunISO = existing.NextRunAt
	} else if input.Enabled {
		if next := NextScheduledRunAt(schedule, now); next != nil {
			nextRunISO = FormatScheduledISO(*next)
		}
	}

	createdBy := strings.TrimSpace(input.CreatedBy)
	if existing != nil && existing.CreatedBy != "" {
		createdBy = existing.CreatedBy
	} else if createdBy == "" {
		createdBy = "user"
	}
	creationSource := strings.TrimSpace(input.CreationSource)
	if creationSource == "" {
		if existing != nil && existing.CreationSource != "" {
			creationSource = existing.CreationSource
		} else {
			creationSource = "desktop"
		}
	}

	task := ScheduledTask{
		ID:                taskID,
		Title:             title,
		Prompt:            prompt,
		Enabled:           input.Enabled,
		Schedule:          schedule,
		ProjectID:         projectID,
		SessionID:         sessionID,
		ThreadMode:        threadMode,
		WorkspaceStrategy: ws,
		Engine:            strings.TrimSpace(input.Engine),
		Model:             strings.TrimSpace(input.Model),
		ReasoningEffort:   strings.TrimSpace(input.ReasoningEffort),
		ServiceTier:       strings.TrimSpace(input.ServiceTier),
		RuntimeMode:       NormalizeRuntimeMode(input.RuntimeMode),
		CreatedBy:         createdBy,
		CreationSource:    creationSource,
		CreatedAt:         nowISO,
		UpdatedAt:         nowISO,
		NextRunAt:         nextRunISO,
		LastRunStatus:     ScheduledRunStatusNever,
	}
	if existing != nil {
		task.CreatedAt = existing.CreatedAt
		task.LastRunAt = existing.LastRunAt
		task.LastRunStatus = existing.LastRunStatus
		task.LastRunError = existing.LastRunError
		task.RunCount = existing.RunCount
		if task.Engine == "" {
			task.Engine = existing.Engine
		}
	}

	rec := &persistedScheduledTaskRecord{
		Task:          task,
		WebhookToken:  webhookToken,
		WebhookSecret: webhookSecret,
	}
	prevRec := m.tasks[taskID]
	m.tasks[taskID] = rec
	if err := s.saveScheduledTasksLocked(); err != nil {
		if prevRec != nil {
			m.tasks[taskID] = prevRec
		} else {
			delete(m.tasks, taskID)
		}
		m.mu.Unlock()
		return ScheduledTask{}, err
	}
	out := s.decorateTaskLocked(rec)
	m.mu.Unlock()

	s.notifyScheduledTasksChanged()
	return out, nil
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

// SetScheduledTaskEnabled pauses or enables a scheduled task.
func (s *Service) SetScheduledTaskEnabled(input ScheduledTaskSetEnabledInput) (ScheduledTask, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTask{}, errors.New("scheduled task service unavailable")
	}
	id := strings.TrimSpace(input.ID)
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return ScheduledTask{}, ErrScheduledTaskNotFound
	}
	if rec.Task.Enabled == input.Enabled {
		out := s.decorateTaskLocked(rec)
		m.mu.Unlock()
		return out, nil
	}
	now := s.currentTime()
	if input.Enabled && rec.Task.Schedule.Type == ScheduleTypeOnce {
		if NextScheduledRunAt(rec.Task.Schedule, now) == nil {
			m.mu.Unlock()
			return ScheduledTask{}, errors.New("the run time has passed; pick a time in the future")
		}
	}
	prev := rec.Task.Clone()
	rec.Task.Enabled = input.Enabled
	rec.Task.UpdatedAt = FormatScheduledISO(now)
	if input.Enabled {
		if next := NextScheduledRunAt(rec.Task.Schedule, now); next != nil {
			rec.Task.NextRunAt = FormatScheduledISO(*next)
		} else {
			rec.Task.NextRunAt = ""
		}
	} else {
		rec.Task.NextRunAt = ""
		// Cancel any pending coalesced webhook windows when pausing the task.
		for deliveryID, p := range m.pending {
			if p.TaskID != id || (p.State != "pending" && p.State != "dispatching") {
				continue
			}
			delete(m.pending, deliveryID)
			m.releaseReplayKeyLocked(deliveryID)
			for i := range m.deliveries[id] {
				if m.deliveries[id][i].ID == deliveryID {
					m.deliveries[id][i].Outcome = WebhookOutcomeDispatchFailed
					m.deliveries[id][i].Error = "The task was paused before this delivery ran."
					break
				}
			}
		}
	}
	if err := s.saveScheduledTasksLocked(); err != nil {
		rec.Task = prev
		m.mu.Unlock()
		return ScheduledTask{}, err
	}
	out := s.decorateTaskLocked(rec)
	m.mu.Unlock()

	s.notifyScheduledTasksChanged()
	return out, nil
}

func (m *scheduledTaskManager) forgetTaskLocked(id string) {
	delete(m.tasks, id)
	delete(m.deliveries, id)
	delete(m.webhookRates, id)
	delete(m.webhookRejRates, id)
	delete(m.webhookDedupeLogs, id)
	delete(m.webhookFilterLogs, id)
	for deliveryID, p := range m.pending {
		if p.TaskID == id {
			delete(m.pending, deliveryID)
		}
	}
	filtered := m.replayKeys[:0]
	for _, rk := range m.replayKeys {
		if rk.TaskID != id {
			filtered = append(filtered, rk)
		}
	}
	m.replayKeys = filtered
}

// DeleteScheduledTask deletes a scheduled task and its webhook state.
func (s *Service) DeleteScheduledTask(id string) error {
	if s == nil || s.schedTasks == nil {
		return errors.New("scheduled task service unavailable")
	}
	id = strings.TrimSpace(id)
	m := s.schedTasks
	m.mu.Lock()
	if _, ok := m.tasks[id]; !ok {
		m.mu.Unlock()
		return ErrScheduledTaskNotFound
	}
	m.forgetTaskLocked(id)
	err := s.saveScheduledTasksLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	s.notifyScheduledTasksChanged()
	return nil
}

// DeleteScheduledTasksForSession removes tasks bound to sessionID (called on permanent session deletion).
func (s *Service) DeleteScheduledTasksForSession(sessionID string) {
	if s == nil || s.schedTasks == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sid := strings.TrimSpace(sessionID)
	m := s.schedTasks
	m.mu.Lock()
	removed := false
	for id, rec := range m.tasks {
		if rec.Task.SessionID == sid {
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

// DeleteScheduledTasksForProject removes tasks belonging to projectID (called when a project is removed).
func (s *Service) DeleteScheduledTasksForProject(projectID string) {
	if s == nil || s.schedTasks == nil || strings.TrimSpace(projectID) == "" {
		return
	}
	pid := strings.TrimSpace(projectID)
	m := s.schedTasks
	m.mu.Lock()
	removed := false
	for id, rec := range m.tasks {
		if rec.Task.ProjectID == pid {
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

// RotateScheduledTaskWebhookToken replaces a webhook task's secret URL token.
func (s *Service) RotateScheduledTaskWebhookToken(id string) (ScheduledTask, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTask{}, errors.New("scheduled task service unavailable")
	}
	id = strings.TrimSpace(id)
	tok, err := generateSecureToken(32)
	if err != nil {
		return ScheduledTask{}, err
	}
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return ScheduledTask{}, ErrScheduledTaskNotFound
	}
	if rec.Task.Schedule.Type != ScheduleTypeWebhook {
		m.mu.Unlock()
		return ScheduledTask{}, errors.New("only webhook tasks have a URL token")
	}
	prevTok := rec.WebhookToken
	prevUpd := rec.Task.UpdatedAt
	rec.WebhookToken = tok
	rec.Task.UpdatedAt = FormatScheduledISO(s.currentTime())
	if err := s.saveScheduledTasksLocked(); err != nil {
		rec.WebhookToken = prevTok
		rec.Task.UpdatedAt = prevUpd
		m.mu.Unlock()
		return ScheduledTask{}, err
	}
	out := s.decorateTaskLocked(rec)
	m.mu.Unlock()

	s.notifyScheduledTasksChanged()
	return out, nil
}

// RunScheduledTaskNow immediately dispatches a non-webhook task.
func (s *Service) RunScheduledTaskNow(ctx context.Context, id string) (ScheduledTaskRunNowResult, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTaskRunNowResult{}, errors.New("scheduled task service unavailable")
	}
	id = strings.TrimSpace(id)
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return ScheduledTaskRunNowResult{}, ErrScheduledTaskNotFound
	}
	task := s.decorateTaskLocked(rec)
	m.mu.Unlock()

	if task.Schedule.Type == ScheduleTypeWebhook {
		return ScheduledTaskRunNowResult{}, errors.New("webhook tasks run when their URL receives a request")
	}
	updated, sessionID, err := s.executeScheduledTask(ctx, task, "manual", "")
	if err != nil {
		return ScheduledTaskRunNowResult{}, err
	}
	return ScheduledTaskRunNowResult{
		Task:      updated,
		SessionID: sessionID,
	}, nil
}

// ListScheduledTaskWebhookDeliveries lists recent webhook delivery summaries for taskID.
func (s *Service) ListScheduledTaskWebhookDeliveries(taskID string) (ScheduledTaskListWebhookDeliveriesResult, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTaskListWebhookDeliveriesResult{}, errors.New("scheduled task service unavailable")
	}
	taskID = strings.TrimSpace(taskID)
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[taskID]; !ok {
		return ScheduledTaskListWebhookDeliveriesResult{}, ErrScheduledTaskNotFound
	}
	list := m.deliveries[taskID]
	out := make([]ScheduledTaskWebhookDeliverySummary, 0, len(list))
	for _, d := range list {
		sum := d.ScheduledTaskWebhookDeliverySummary
		if p, ok := m.pending[d.ID]; ok && (p.State == "pending" || p.State == "dispatching") && sum.Outcome == WebhookOutcomeAccepted {
			sum.PendingWindow = true
		} else {
			sum.PendingWindow = false
		}
		sum.MissingFields = slices.Clone(sum.MissingFields)
		out = append(out, sum)
	}
	return ScheduledTaskListWebhookDeliveriesResult{Deliveries: out}, nil
}

// GetScheduledTaskWebhookDelivery returns the full detail record for one webhook delivery.
func (s *Service) GetScheduledTaskWebhookDelivery(taskID, deliveryID string) (ScheduledTaskGetWebhookDeliveryResult, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTaskGetWebhookDeliveryResult{}, errors.New("scheduled task service unavailable")
	}
	taskID = strings.TrimSpace(taskID)
	deliveryID = strings.TrimSpace(deliveryID)
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deliveries[taskID] {
		if d.ID == deliveryID {
			cp := d
			if p, ok := m.pending[d.ID]; ok && (p.State == "pending" || p.State == "dispatching") && cp.Outcome == WebhookOutcomeAccepted {
				cp.PendingWindow = true
			} else {
				cp.PendingWindow = false
			}
			cp.MissingFields = slices.Clone(d.MissingFields)
			if d.Headers != nil {
				cp.Headers = make(map[string]string, len(d.Headers))
				for k, v := range d.Headers {
					cp.Headers[k] = v
				}
			}
			return ScheduledTaskGetWebhookDeliveryResult{Delivery: cp}, nil
		}
	}
	return ScheduledTaskGetWebhookDeliveryResult{}, ErrWebhookDeliveryNotFound
}

// DeleteScheduledTaskWebhookDeliveries deletes matching or all webhook delivery records for taskID.
func (s *Service) DeleteScheduledTaskWebhookDeliveries(input ScheduledTaskDeleteWebhookDeliveriesInput) (ScheduledTaskDeleteWebhookDeliveriesResult, error) {
	if s == nil || s.schedTasks == nil {
		return ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("scheduled task service unavailable")
	}
	taskID := strings.TrimSpace(input.ID)
	if taskID == "" {
		return ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("id is required")
	}
	singleID := strings.TrimSpace(input.DeliveryID)
	targets := make(map[string]bool, len(input.DeliveryIDs)+1)
	if singleID != "" {
		targets[singleID] = true
	}
	for _, raw := range input.DeliveryIDs {
		if id := strings.TrimSpace(raw); id != "" {
			targets[id] = true
		}
	}
	if !input.All && len(targets) == 0 {
		return ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("delivery_id, delivery_ids, or all is required")
	}

	m := s.schedTasks
	m.mu.Lock()
	if _, ok := m.tasks[taskID]; !ok {
		m.mu.Unlock()
		return ScheduledTaskDeleteWebhookDeliveriesResult{}, ErrScheduledTaskNotFound
	}

	list := m.deliveries[taskID]
	var prevDeliveries []ScheduledTaskWebhookDelivery
	var prevPending map[string]*persistedWebhookPending
	var prevReplay []persistedWebhookReplayKey
	snapshotForRollback := func() {
		if prevDeliveries != nil {
			return
		}
		prevDeliveries = slices.Clone(list)
		prevPending = make(map[string]*persistedWebhookPending, len(m.pending))
		for k, v := range m.pending {
			cp := *v
			cp.DeliveryIDs = slices.Clone(v.DeliveryIDs)
			prevPending[k] = &cp
		}
		prevReplay = slices.Clone(m.replayKeys)
	}

	deleted := 0
	cancelledPending := false
	cancelPendingIfMatched := func(deliveryID string) {
		if p, ok := m.pending[deliveryID]; ok && p.TaskID == taskID && p.State == "pending" {
			delete(m.pending, deliveryID)
			m.releaseReplayKeyLocked(deliveryID)
			cancelledPending = true
		}
	}

	if input.All {
		if len(list) > 0 {
			snapshotForRollback()
			deleted = len(list)
			for _, d := range list {
				cancelPendingIfMatched(d.ID)
			}
			delete(m.deliveries, taskID)
		}
		// Clean up any pending windows belonging to taskID even if already pruned from list.
		for deliveryID, p := range m.pending {
			if p.TaskID == taskID && p.State == "pending" {
				snapshotForRollback()
				delete(m.pending, deliveryID)
				m.releaseReplayKeyLocked(deliveryID)
				cancelledPending = true
			}
		}
	} else {
		kept := make([]ScheduledTaskWebhookDelivery, 0, len(list))
		for _, d := range list {
			if targets[d.ID] {
				snapshotForRollback()
				deleted++
				cancelPendingIfMatched(d.ID)
				continue
			}
			kept = append(kept, d)
		}
		if deleted == 0 && len(input.DeliveryIDs) == 0 && singleID != "" {
			m.mu.Unlock()
			return ScheduledTaskDeleteWebhookDeliveriesResult{}, ErrWebhookDeliveryNotFound
		}
		if deleted > 0 {
			if len(kept) == 0 {
				delete(m.deliveries, taskID)
			} else {
				m.deliveries[taskID] = kept
			}
		}
	}

	if deleted > 0 || cancelledPending {
		if err := s.saveScheduledTasksLocked(); err != nil {
			if prevDeliveries != nil {
				m.deliveries[taskID] = prevDeliveries
				m.pending = prevPending
				m.replayKeys = prevReplay
			}
			m.mu.Unlock()
			return ScheduledTaskDeleteWebhookDeliveriesResult{}, err
		}
	}
	remaining := len(m.deliveries[taskID])
	m.mu.Unlock()

	if cancelledPending {
		s.rescheduleScheduledTasks()
	}
	return ScheduledTaskDeleteWebhookDeliveriesResult{
		DeletedCount: deleted,
		Remaining:    remaining,
	}, nil
}

// --- Event-driven zero-idle scheduling engine ---

// ScheduledSessionAutoSettleAfter is the inactivity window after which an
// unsettled scheduled-task session automatically transitions to Settled.
const ScheduledSessionAutoSettleAfter = 24 * time.Hour

func isAutoSettleScheduledCandidate(sess Session) bool {
	if strings.TrimSpace(sess.ScheduledTaskID) == "" {
		return false
	}
	if sess.ArchivedAt != nil || sess.SettledAt != nil {
		return false
	}
	if sess.IsHiddenChild() || sess.IsCreation() {
		return false
	}
	if sess.PinnedAt != nil {
		return false
	}
	if sess.HasActiveWork() || sess.AwaitingInput {
		return false
	}
	if sess.PendingCount > 0 || sess.PendingApprovalCount > 0 {
		return false
	}
	return max(sess.UpdatedAt, sess.CreatedAt) > 0
}

func (s *Service) canAutoSettleScheduledSession(sessionID string, cutoffMs int64) bool {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return false
	}
	sess.PendingCount = s.pendingCountForSession(sessionID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sessionID))
	if !isAutoSettleScheduledCandidate(sess) {
		return false
	}
	if s.hasActiveOrStartingTurn(sessionID) {
		return false
	}
	return max(sess.UpdatedAt, sess.CreatedAt) <= cutoffMs
}

func (s *Service) earliestScheduledSessionAutoSettleMs() int64 {
	if s == nil || s.store == nil || s.isClosed() {
		return 0
	}
	snap := s.withPendingCounts(s.store.Snapshot())
	var earliestMs int64
	for _, sess := range snap.Sessions {
		if !isAutoSettleScheduledCandidate(sess) {
			continue
		}
		dueMs := max(sess.UpdatedAt, sess.CreatedAt) + ScheduledSessionAutoSettleAfter.Milliseconds()
		if earliestMs == 0 || dueMs < earliestMs {
			earliestMs = dueMs
		}
	}
	return earliestMs
}

// SweepExpiredScheduledSessions automatically settles idle scheduled-task sessions
// whose last activity is at least ScheduledSessionAutoSettleAfter (24h) in the past.
func (s *Service) SweepExpiredScheduledSessions(ctx context.Context) int {
	if s == nil || s.store == nil || s.isClosed() {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	nowMs := s.currentTime().UnixMilli()
	cutoffMs := nowMs - ScheduledSessionAutoSettleAfter.Milliseconds()

	snap := s.withPendingCounts(s.store.Snapshot())
	var dueIDs []string
	for _, sess := range snap.Sessions {
		if isAutoSettleScheduledCandidate(sess) && max(sess.UpdatedAt, sess.CreatedAt) <= cutoffMs {
			dueIDs = append(dueIDs, sess.ID)
		}
	}

	settled := 0
	for _, id := range dueIDs {
		if s.isClosed() || ctx.Err() != nil {
			break
		}
		if !s.canAutoSettleScheduledSession(id, cutoffMs) {
			continue
		}
		if _, _, err := s.SetSessionSettled(id, true); err == nil {
			settled++
		}
	}
	return settled
}

func (s *Service) rescheduleScheduledTasks() {
	if s == nil || s.schedTasks == nil {
		return
	}
	// Compute scheduled-session auto-settle wake time before taking m.mu to keep lock order acyclic.
	autoSettleDueMs := s.earliestScheduledSessionAutoSettleMs()

	m := s.schedTasks
	m.mu.Lock()
	if m.closed || s.isClosed() {
		if m.timer != nil {
			m.timer.Stop()
			m.timer = nil
		}
		m.mu.Unlock()
		return
	}

	var earliestMs int64
	if autoSettleDueMs > 0 {
		earliestMs = autoSettleDueMs
	}
	for _, rec := range m.tasks {
		t := rec.Task
		if !t.Enabled || t.NextRunAt == "" || t.LastRunStatus == ScheduledRunStatusRunning {
			continue
		}
		if parsed, ok := ParseScheduledISO(t.NextRunAt); ok {
			ms := parsed.UnixMilli()
			if earliestMs == 0 || ms < earliestMs {
				earliestMs = ms
			}
		}
	}
	for _, p := range m.pending {
		if p.State == "pending" || p.State == "dispatching" {
			if earliestMs == 0 || p.DueAtMs < earliestMs {
				earliestMs = p.DueAtMs
			}
		}
	}

	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if earliestMs == 0 {
		// Zero enabled due tasks & zero pending webhook windows -> zero background timers.
		m.dueHintMs = 0
		m.mu.Unlock()
		return
	}
	m.dueHintMs = earliestMs

	now := s.currentTime()
	delay := time.Until(time.UnixMilli(earliestMs))
	if s.now != nil {
		delay = time.UnixMilli(earliestMs).Sub(now)
	}
	if delay < 0 {
		delay = 0
	}
	// Cap timer wait so macOS system sleep (which pauses Go's monotonic clock)
	// catches wall-clock expirations promptly after wake while remaining near-zero cost.
	if delay > maxScheduledTaskTimerStep {
		delay = maxScheduledTaskTimerStep
	}
	m.timer = time.AfterFunc(delay, func() {
		s.runDueScheduledWork(context.Background())
	})
	m.mu.Unlock()
}

// RunDueScheduledWork executes all currently due scheduled tasks and expired webhook coalescing windows.
// Exported for deterministic unit testing with a fake clock.
func (s *Service) RunDueScheduledWork(ctx context.Context) {
	s.runDueScheduledWork(ctx)
}

func (s *Service) runDueScheduledWork(ctx context.Context) {
	if s == nil || s.schedTasks == nil || s.isClosed() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := s.currentTime()
	nowMs := now.UnixMilli()

	// 1. Collect due timed tasks.
	m := s.schedTasks
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	type dueEntry struct {
		task  ScheduledTask
		dueAt time.Time
	}
	var dueTasks []dueEntry
	for _, rec := range m.tasks {
		t := rec.Task
		if !t.Enabled || t.NextRunAt == "" || t.LastRunStatus == ScheduledRunStatusRunning {
			continue
		}
		if dueAt, ok := ParseScheduledISO(t.NextRunAt); ok && !dueAt.After(now) {
			dueTasks = append(dueTasks, dueEntry{
				task:  s.decorateTaskLocked(rec),
				dueAt: dueAt,
			})
		}
	}
	sort.Slice(dueTasks, func(i, j int) bool {
		if !dueTasks[i].dueAt.Equal(dueTasks[j].dueAt) {
			return dueTasks[i].dueAt.Before(dueTasks[j].dueAt)
		}
		return dueTasks[i].task.ID < dueTasks[j].task.ID
	})

	// 2. Collect due pending webhook coalescing windows.
	var duePending []persistedWebhookPending
	for _, p := range m.pending {
		if p.State == "pending" && p.DueAtMs <= nowMs {
			p.State = "dispatching"
			duePending = append(duePending, *p)
		}
	}
	if len(duePending) > 0 {
		_ = s.saveScheduledTasksLocked()
	}
	m.mu.Unlock()

	// 3. Process due timed tasks sequentially.
	for _, entry := range dueTasks {
		if s.isClosed() {
			break
		}
		if IsMissedFixedTimeRun(entry.task.Schedule, entry.dueAt, now) {
			s.rescheduleMissedTask(entry.task, now, "Missed a scheduled run because the server was not running at that time.")
			continue
		}
		runCtx, cancel := context.WithTimeout(ctx, scheduledTaskDispatchTimeout)
		_, _, _ = s.executeScheduledTask(runCtx, entry.task, "scheduled", "")
		cancel()
	}

	// 4. Process due pending webhook windows.
	for _, pending := range duePending {
		if s.isClosed() {
			break
		}
		s.dispatchPendingWebhookEntry(ctx, pending)
	}

	// 5. Auto-settle idle scheduled-task sessions older than 24h.
	s.SweepExpiredScheduledSessions(ctx)

	s.rescheduleScheduledTasks()
}

func (s *Service) rescheduleMissedTask(task ScheduledTask, now time.Time, runErr string) {
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[task.ID]
	if !ok || rec.Task.NextRunAt != task.NextRunAt || rec.Task.LastRunAt != task.LastRunAt {
		m.mu.Unlock()
		return
	}
	rec.Task.UpdatedAt = FormatScheduledISO(now)
	if rec.Task.Enabled {
		if next := NextScheduledRunAt(rec.Task.Schedule, now); next != nil {
			rec.Task.NextRunAt = FormatScheduledISO(*next)
		} else {
			rec.Task.NextRunAt = ""
		}
	} else {
		rec.Task.NextRunAt = ""
	}
	if runErr != "" && rec.Task.LastRunStatus == task.LastRunStatus && rec.Task.LastRunError == task.LastRunError {
		rec.Task.LastRunStatus = ScheduledRunStatusFailed
		rec.Task.LastRunError = runErr
	}
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
	s.notifyScheduledTasksChanged()
}

func (s *Service) queuedOccurrenceStatus(taskID, sessionID string) string {
	queued := s.QueuedTurns(sessionID)
	hasTask := false
	for _, qt := range queued {
		if qt.ScheduledTaskID == taskID {
			hasTask = true
			break
		}
	}
	if !hasTask {
		return ""
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if ok && !s.isSessionBusyForQueue(sessionID, sess) {
		return "held"
	}
	return "queued"
}

func (s *Service) executeScheduledTask(ctx context.Context, snapshot ScheduledTask, trigger string, promptOverride string) (ScheduledTask, string, error) {
	m := s.schedTasks
	startedAt := s.currentTime()
	startedAtISO := FormatScheduledISO(startedAt)

	m.mu.Lock()
	if m.activeRuns[snapshot.ID] {
		m.mu.Unlock()
		if trigger != "scheduled" {
			return ScheduledTask{}, "", ErrScheduledTaskRunning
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
			return ScheduledTask{}, "", ErrScheduledTaskNotFound
		}
		return snapshot, "", nil
	}
	active := s.decorateTaskLocked(rec)
	if trigger == "scheduled" {
		dueAt, parsedOK := ParseScheduledISO(active.NextRunAt)
		if !active.Enabled || !parsedOK || dueAt.After(startedAt) {
			m.mu.Unlock()
			return active, "", nil
		}
	}
	m.mu.Unlock()

	// Anti-pileup & held occurrence detection for bound recurring tasks.
	if trigger == "scheduled" && active.Schedule.Type != ScheduleTypeOnce && active.SessionID != "" {
		occ := s.queuedOccurrenceStatus(active.ID, active.SessionID)
		if occ != "" {
			errMsg := ""
			if occ == "held" {
				errMsg = HeldScheduledOccurrenceError
			}
			s.rescheduleMissedTask(active, startedAt, errMsg)
			return active, "", nil
		}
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
	rec.Task.LastRunStatus = ScheduledRunStatusRunning
	rec.Task.LastRunError = ""
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
	s.notifyScheduledTasksChanged()

	prompt := active.Prompt
	if promptOverride != "" {
		prompt = promptOverride
	}
	threadMode := EffectiveScheduledTaskThreadMode(active.ThreadMode, active.SessionID)

	sessionID, turnID, dispatchErr := s.dispatchScheduledTaskRun(ctx, active, threadMode, prompt)

	completedAt := s.currentTime()
	completedAtISO := FormatScheduledISO(completedAt)
	status := ScheduledRunStatusSucceeded
	errText := ""
	if dispatchErr != nil {
		status = ScheduledRunStatusFailed
		errText = dispatchErr.Error()
	}

	m.mu.Lock()
	rec, exists := m.tasks[active.ID]
	var out ScheduledTask
	if exists && rec.Task.LastRunStatus == ScheduledRunStatusRunning && rec.Task.LastRunAt == startedAtISO {
		rec.Task.UpdatedAt = completedAtISO
		rec.Task.LastRunStatus = status
		rec.Task.LastRunError = errText
		rec.Task.RunCount++
		if rec.Task.Enabled {
			// A manual run before a one-time run's scheduled instant must not consume it.
			nextBase := completedAt
			if rec.Task.Schedule.Type == ScheduleTypeOnce {
				nextBase = startedAt
			}
			if next := NextScheduledRunAt(rec.Task.Schedule, nextBase); next != nil {
				rec.Task.NextRunAt = FormatScheduledISO(*next)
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
			isOnce:       active.Schedule.Type == ScheduleTypeOnce,
		}
		if tracked.isOnce {
			if runAt, ok := ParseScheduledISO(active.Schedule.RunAt); ok {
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

func (s *Service) dispatchScheduledTaskRun(ctx context.Context, task ScheduledTask, threadMode, prompt string) (sessionID, turnID string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	// Bound session dispatch (continue or fresh_session with existing session_id).
	if task.SessionID != "" && threadMode != ScheduledThreadModeNewThread {
		if snap, tagged, tagErr := s.store.SetSessionScheduledTaskID(task.SessionID, task.ID); tagErr == nil && tagged {
			s.notifyIndexChanged(snap)
		}
		res, enqErr := s.EnqueueTurn(ctx, StartTurnOptions{
			SessionID:       task.SessionID,
			Prompt:          prompt,
			ScheduledTaskID: task.ID,
			FreshContext:    threadMode == ScheduledThreadModeFreshSession,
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

	var leaseID string
	var worktreePath string
	ws := NormalizeScheduledTaskWorkspaceStrategy(task.WorkspaceStrategy)
	switch ws.Type {
	case ScheduledWorkspaceExistingWorktree:
		if strings.TrimSpace(ws.WorktreePath) == "" {
			return "", "", errors.New("checkout path is required")
		}
		if _, statErr := os.Stat(ws.WorktreePath); statErr != nil {
			return "", "", fmt.Errorf("checkout path unavailable: %w", statErr)
		}
		worktreePath = ws.WorktreePath
	case ScheduledWorkspaceWorktree:
		if wt := s.Worktrees(); wt != nil && !s.isNonGitOrSystemProject(task.ProjectID) {
			lease, leaseErr := wt.Acquire(ctx, WorktreeAcquireOptions{
				ProjectID:       proj.ID,
				ProjectRoot:     proj.RootPath,
				BaseRef:         strings.TrimSpace(ws.BaseRef),
				StartFromOrigin: ws.StartFromOrigin,
				MemberName:      "sched",
			})
			if leaseErr == nil {
				leaseID = lease.ID
			}
		}
	}

	sess, _, createErr := s.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID:       proj.ID,
		Title:           task.Title,
		Engine:          task.Engine,
		Model:           task.Model,
		ReasoningEffort: task.ReasoningEffort,
		ServiceTier:     task.ServiceTier,
		RuntimeMode:     task.RuntimeMode,
		WorktreeLeaseID: leaseID,
		WorktreePath:    worktreePath,
		ScheduledTaskID: task.ID,
	})
	if createErr != nil {
		if leaseID != "" {
			_ = s.ReleaseWorktree(ctx, leaseID, true)
		}
		return "", "", createErr
	}

	// Auto-bind first-run session for continue / fresh_session modes.
	if threadMode != ScheduledThreadModeNewThread {
		s.bindScheduledTaskSession(task, sess.ID)
	}

	_, tid, turnErr := s.StartTurnWithOptions(ctx, sess.ID, prompt, TurnOptions{
		Engine:          task.Engine,
		Model:           task.Model,
		ReasoningEffort: task.ReasoningEffort,
		ServiceTier:     task.ServiceTier,
		RuntimeMode:     task.RuntimeMode,
		TitleSeed:       task.Title,
		ScheduledTaskID: task.ID,
	})
	if turnErr != nil {
		return sess.ID, "", turnErr
	}
	return sess.ID, tid, nil
}

func (s *Service) bindScheduledTaskSession(task ScheduledTask, sessionID string) {
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[task.ID]
	changed := false
	if ok && rec.Task.CreatedAt == task.CreatedAt && rec.Task.ProjectID == task.ProjectID &&
		rec.Task.SessionID == "" && EffectiveScheduledTaskThreadMode(rec.Task.ThreadMode, "") != ScheduledThreadModeNewThread {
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
			if tracked.isOnce && rec.Task.LastRunStatus == ScheduledRunStatusSucceeded && rec.Task.NextRunAt == "" {
				if started, ok := ParseScheduledISO(rec.Task.LastRunAt); ok && !started.Before(tracked.onceRunAt) {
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
			if rec.Task.LastRunStatus == ScheduledRunStatusSucceeded ||
				(rec.Task.LastRunStatus == ScheduledRunStatusFailed && rec.Task.LastRunError == HeldScheduledOccurrenceError) {
				rec.Task.LastRunStatus = ScheduledRunStatusFailed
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

// DecorateTurnItemAttribution stamps scheduled-task and fresh-context metadata onto a user TurnItem.
func (s *Service) DecorateTurnItemAttribution(sessionID, turnID string, item *TurnItem) {
	if s == nil || s.schedTasks == nil || item == nil || item.Kind != "user" {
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
func (s *Service) DecorateHydrateResultAttribution(res *HydrateResult) {
	if s == nil || s.schedTasks == nil || res == nil || len(res.Turns) == 0 {
		return
	}
	sessionID := strings.TrimSpace(res.Session.ID)
	if sessionID == "" {
		return
	}
	for ti := range res.Turns {
		turn := &res.Turns[ti]
		if turn.TurnID == "" {
			continue
		}
		for ii := range turn.Items {
			if turn.Items[ii].Kind == "user" && turn.Items[ii].Phase != "steer" {
				s.DecorateTurnItemAttribution(sessionID, turn.TurnID, &turn.Items[ii])
				break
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
	case WebhookOutcomeFiltered:
		return "filtered"
	case WebhookOutcomeDuplicate, WebhookOutcomeCoalesced, WebhookOutcomeRateLimited:
		return "dedupe"
	default:
		if errMsg == webhookPromptTooLongErr {
			return "dedupe"
		}
		return "main"
	}
}

func (m *scheduledTaskManager) takeRateSlotLocked(windows map[string]*webhookRateWindow, taskID string, nowMs int64) string {
	w := windows[taskID]
	if w == nil {
		w = &webhookRateWindow{}
		windows[taskID] = w
	}
	kept := w.accepted[:0]
	for _, ts := range w.accepted {
		if nowMs-ts < 60_000 {
			kept = append(kept, ts)
		}
	}
	w.accepted = kept
	if len(w.accepted) >= webhookRateLimitPerMinute {
		first := !w.rejectedLogged
		w.rejectedLogged = true
		if first {
			return "first_rejected"
		}
		return "rejected"
	}
	w.accepted = append(w.accepted, nowMs)
	w.rejectedLogged = false
	return "allowed"
}

func (m *scheduledTaskManager) refundRateSlotLocked(windows map[string]*webhookRateWindow, taskID string, ts int64) {
	w := windows[taskID]
	if w == nil {
		return
	}
	for i := len(w.accepted) - 1; i >= 0; i-- {
		if w.accepted[i] == ts {
			w.accepted = append(w.accepted[:i], w.accepted[i+1:]...)
			return
		}
	}
}

func (m *scheduledTaskManager) takeLogSlotLocked(windows map[string][]int64, taskID string, nowMs int64, limit int) bool {
	list := windows[taskID]
	kept := list[:0]
	for _, ts := range list {
		if nowMs-ts < 60_000 {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= limit {
		windows[taskID] = kept
		return false
	}
	windows[taskID] = append(kept, nowMs)
	return true
}

func (m *scheduledTaskManager) hasReplayKeyLocked(taskID, replayKey string, nowMs int64) bool {
	if replayKey == "" {
		return false
	}
	for _, rk := range m.replayKeys {
		if rk.TaskID == taskID && rk.ReplayKey == replayKey && rk.ExpiresAt > nowMs {
			return true
		}
	}
	return false
}

func (m *scheduledTaskManager) claimReplayKeyLocked(taskID, replayKey, deliveryID string, nowMs int64) {
	if replayKey == "" {
		return
	}
	kept := m.replayKeys[:0]
	for _, rk := range m.replayKeys {
		if rk.ExpiresAt > nowMs {
			kept = append(kept, rk)
		}
	}
	m.replayKeys = append(kept, persistedWebhookReplayKey{
		TaskID:     taskID,
		ReplayKey:  replayKey,
		DeliveryID: deliveryID,
		ExpiresAt:  nowMs + webhookReplayTTL.Milliseconds(),
	})
}

func (m *scheduledTaskManager) releaseReplayKeyLocked(deliveryID string) {
	kept := m.replayKeys[:0]
	for _, rk := range m.replayKeys {
		if rk.DeliveryID != deliveryID {
			kept = append(kept, rk)
		}
	}
	m.replayKeys = kept
}

func (m *scheduledTaskManager) recordWebhookDeliveryLocked(
	taskID, deliveryID, receivedAtISO string,
	req WebhookTriggerRequest,
	outcome string,
	sigVerified bool,
	missing []string,
	renderedPrompt string,
	errMsg string,
) {
	bodyStr, truncated := truncateWebhookUTF8Bytes(req.BodyText, webhookDeliveryBodyLogLimit)
	promptLogged, _ := truncateWebhookUTF8Bytes(renderedPrompt, webhookDeliveryPromptLogLimit)
	redactedHeaders := RedactWebhookHeaders(req.Headers)
	entry := ScheduledTaskWebhookDelivery{
		ScheduledTaskWebhookDeliverySummary: ScheduledTaskWebhookDeliverySummary{
			ID:                deliveryID,
			TaskID:            taskID,
			ReceivedAt:        receivedAtISO,
			Method:            req.Method,
			ContentType:       req.Headers["content-type"],
			BodyBytes:         len(req.Body),
			Outcome:           outcome,
			SignatureVerified: sigVerified,
			MissingFields:     slices.Clone(missing),
			Error:             errMsg,
		},
		Query:          RedactWebhookQuery(req.Query),
		Headers:        redactedHeaders,
		Body:           bodyStr,
		BodyTruncated:  truncated,
		RenderedPrompt: promptLogged,
	}
	list := m.deliveries[taskID]
	replaced := false
	for i := range list {
		if list[i].ID == deliveryID {
			list[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		list = append([]ScheduledTaskWebhookDelivery{entry}, list...)
	}

	// Prune each retention bucket independently so floods never erase real run history.
	mainCount, filtCount, dedupeCount := 0, 0, 0
	pruned := make([]ScheduledTaskWebhookDelivery, 0, len(list))
	for _, d := range list {
		b := webhookDeliveryBucket(d.Outcome, d.Error)
		switch b {
		case "filtered":
			filtCount++
			if filtCount <= webhookFilteredDeliveryRetain {
				pruned = append(pruned, d)
			}
		case "dedupe":
			dedupeCount++
			if dedupeCount <= webhookDedupeDeliveryRetain {
				pruned = append(pruned, d)
			}
		default:
			mainCount++
			if mainCount <= webhookMainDeliveryRetention {
				pruned = append(pruned, d)
			}
		}
	}
	m.deliveries[taskID] = pruned
}

// TriggerScheduledTaskWebhook verifies, filters, deduplicates/coalesces, logs, and asynchronously dispatches a webhook delivery.
func (s *Service) TriggerScheduledTaskWebhook(ctx context.Context, req WebhookTriggerRequest) (WebhookTriggerResult, error) {
	if s == nil || s.schedTasks == nil {
		return WebhookTriggerResult{Tag: "not_found"}, nil
	}
	m := s.schedTasks
	now := s.currentTime()
	nowMs := now.UnixMilli()

	m.mu.Lock()
	rec, ok := m.tasks[req.HookID]
	if !ok || rec.Task.Schedule.Type != ScheduleTypeWebhook || rec.WebhookToken == "" || !ConstantTimeTokenEquals(req.Token, rec.WebhookToken) {
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "not_found"}, nil
	}
	task := s.decorateTaskLocked(rec)
	secret := rec.WebhookSecret

	receivedAt := now
	if req.ReceivedAt != "" {
		if parsed, ok := ParseScheduledISO(req.ReceivedAt); ok && parsed.Before(now) {
			receivedAt = parsed
		}
	}
	receivedAtISO := FormatScheduledISO(receivedAt)
	deliveryID := "delivery:" + generateRandomHex(12)

	// Guard against rejected-request floods before HMAC verification.
	rejSlot := m.takeRateSlotLocked(m.webhookRejRates, task.ID, nowMs)
	if rejSlot != "allowed" {
		if rejSlot == "first_rejected" {
			m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeRateLimited, false, nil, "", "")
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: WebhookOutcomeRateLimited}, nil
	}

	if !task.Enabled {
		m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeDisabled, false, nil, "", "")
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "disabled"}, nil
	}

	sigVerified := false
	if task.Schedule.Signature != nil {
		if !VerifyWebhookSignature(*task.Schedule.Signature, secret, req.Headers, req.Body) {
			m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeRejectedSignature, false, nil, "", "")
			_ = s.saveScheduledTasksLocked()
			m.mu.Unlock()
			return WebhookTriggerResult{Tag: "rejected_signature"}, nil
		}
		sigVerified = true
	}

	if task.Schedule.MaxDeliveryAgeMinutes != nil {
		maxAge := time.Duration(*task.Schedule.MaxDeliveryAgeMinutes) * time.Minute
		if now.Sub(receivedAt) > maxAge {
			m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeExpired, sigVerified, nil, "", "")
			_ = s.saveScheduledTasksLocked()
			m.mu.Unlock()
			return WebhookTriggerResult{Tag: "expired"}, nil
		}
	}

	// Valid delivery: refund rejection-flood slot.
	m.refundRateSlotLocked(m.webhookRejRates, task.ID, nowMs)

	// Evaluate filters.
	if failed := FindFailedWebhookFilter(task.Schedule.Filters, req.WebhookRequest); failed != nil {
		if m.takeLogSlotLocked(m.webhookFilterLogs, task.ID, nowMs, webhookFilteredLogPerMinute) {
			m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeFiltered, sigVerified, nil, "", DescribeFailedWebhookFilter(*failed))
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: WebhookOutcomeFiltered}, nil
	}

	// Check ReplayKey & CoalesceKey.
	var replayKey, coalesceKey string
	coalesceWinSec := DefaultWebhookCoalesceWindowSeconds
	if task.Schedule.Dedupe != nil {
		replayKey = webhookDedupeKeyHash(task.Schedule.Dedupe.ReplayKey, req.WebhookRequest)
		coalesceKey = webhookDedupeKeyHash(task.Schedule.Dedupe.CoalesceKey, req.WebhookRequest)
		if task.Schedule.Dedupe.CoalesceWindowSeconds > 0 {
			coalesceWinSec = task.Schedule.Dedupe.CoalesceWindowSeconds
		}
	}

	if m.hasReplayKeyLocked(task.ID, replayKey, nowMs) {
		if m.takeLogSlotLocked(m.webhookDedupeLogs, task.ID, nowMs, webhookDedupeLogPerMinute) {
			m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeDuplicate, sigVerified, nil, "", "")
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: WebhookOutcomeDuplicate}, nil
	}

	queueKey := task.ID + "\x00" + task.CreatedAt
	pendingCount := m.webhookQueued[queueKey]
	for _, p := range m.pending {
		if p.TaskID == task.ID {
			pendingCount++
		}
	}

	// Coalesce window path.
	if coalesceKey != "" {
		var existingPending *persistedWebhookPending
		for _, p := range m.pending {
			if p.TaskID == task.ID && p.CoalesceKey == coalesceKey && p.State == "pending" && p.DueAtMs > nowMs {
				existingPending = p
				break
			}
		}
		if existingPending != nil {
			m.claimReplayKeyLocked(task.ID, replayKey, existingPending.DeliveryID, nowMs)
			existingPending.Request = req.WebhookRequest
			existingPending.DeliveryIDs = append(existingPending.DeliveryIDs, deliveryID)
			// Update owner delivery's request preview to latest payload.
			for i := range m.deliveries[task.ID] {
				if m.deliveries[task.ID][i].ID == existingPending.DeliveryID {
					bodyStr, trunc := truncateWebhookUTF8Bytes(req.BodyText, webhookDeliveryBodyLogLimit)
					m.deliveries[task.ID][i].Method = req.Method
					m.deliveries[task.ID][i].Query = RedactWebhookQuery(req.Query)
					m.deliveries[task.ID][i].Headers = RedactWebhookHeaders(req.Headers)
					m.deliveries[task.ID][i].Body = bodyStr
					m.deliveries[task.ID][i].BodyBytes = len(req.Body)
					m.deliveries[task.ID][i].BodyTruncated = trunc
					break
				}
			}
			if m.takeLogSlotLocked(m.webhookDedupeLogs, task.ID, nowMs, webhookDedupeLogPerMinute) {
				m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeCoalesced, sigVerified, nil, "", "")
			}
			_ = s.saveScheduledTasksLocked()
			m.mu.Unlock()
			return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: WebhookOutcomeCoalesced}, nil
		}

		// Opening a new coalesce window consumes capacity and rate slot.
		if pendingCount >= webhookMaxQueuedPerTask {
			m.mu.Unlock()
			return WebhookTriggerResult{Tag: "rate_limited", Outcome: "queue_full"}, nil
		}
		rateSlot := m.takeRateSlotLocked(m.webhookRates, task.ID, nowMs)
		if rateSlot != "allowed" {
			if rateSlot == "first_rejected" {
				m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeRateLimited, sigVerified, nil, "", "")
				_ = s.saveScheduledTasksLocked()
			}
			m.mu.Unlock()
			return WebhookTriggerResult{Tag: "rate_limited", Outcome: WebhookOutcomeRateLimited}, nil
		}

		m.claimReplayKeyLocked(task.ID, replayKey, deliveryID, nowMs)
		m.pending[deliveryID] = &persistedWebhookPending{
			DeliveryID:  deliveryID,
			TaskID:      task.ID,
			CoalesceKey: coalesceKey,
			DueAtMs:     nowMs + int64(coalesceWinSec)*1000,
			State:       "pending",
			TaskSnap:    task.Clone(),
			Request:     req.WebhookRequest,
			DeliveryIDs: []string{deliveryID},
		}
		m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeAccepted, sigVerified, nil, "", "")
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		s.rescheduleScheduledTasks()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: WebhookOutcomeAccepted}, nil
	}

	// Immediate dispatch path.
	if pendingCount >= webhookMaxQueuedPerTask {
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: "queue_full"}, nil
	}
	rateSlot := m.takeRateSlotLocked(m.webhookRates, task.ID, nowMs)
	if rateSlot != "allowed" {
		if rateSlot == "first_rejected" {
			m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeRateLimited, sigVerified, nil, "", "")
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: WebhookOutcomeRateLimited}, nil
	}

	frameID := generateRandomHex(6)
	rendered := RenderWebhookPrompt(task.Prompt, req.WebhookRequest, frameID, false)
	if len(strings.TrimSpace(rendered.Prompt)) > webhookMaxPromptChars {
		m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeDispatchFailed, sigVerified, rendered.Missing, rendered.Prompt, webhookPromptTooLongErr)
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: "prompt_too_long"}, nil
	}

	m.claimReplayKeyLocked(task.ID, replayKey, deliveryID, nowMs)
	m.recordWebhookDeliveryLocked(task.ID, deliveryID, receivedAtISO, req, WebhookOutcomeAccepted, sigVerified, rendered.Missing, rendered.Prompt, "")
	m.webhookQueued[queueKey]++
	_ = s.saveScheduledTasksLocked()
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			if m.webhookQueued[queueKey] <= 1 {
				delete(m.webhookQueued, queueKey)
			} else {
				m.webhookQueued[queueKey]--
			}
			m.mu.Unlock()
		}()
		runCtx, cancel := context.WithTimeout(s.serviceRunCtx(), scheduledTaskDispatchTimeout)
		defer cancel()
		updated, _, err := s.executeScheduledTask(runCtx, task, "webhook", rendered.Prompt)
		if err != nil || updated.LastRunStatus == ScheduledRunStatusFailed {
			msg := "The run failed to start."
			if err != nil {
				msg = err.Error()
			} else if updated.LastRunError != "" {
				msg = updated.LastRunError
			}
			s.markWebhookDeliveryFailed(task.ID, deliveryID, msg)
		}
	}()

	return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: WebhookOutcomeAccepted}, nil
}

func (s *Service) dispatchPendingWebhookEntry(ctx context.Context, pending persistedWebhookPending) {
	m := s.schedTasks
	m.mu.Lock()
	rec, exists := m.tasks[pending.TaskID]
	var task ScheduledTask
	if exists {
		task = s.decorateTaskLocked(rec)
		// Preserve snapshot identity while picking up the latest saved prompt if same task.
		if task.CreatedAt != pending.TaskSnap.CreatedAt || task.Schedule.Type != ScheduleTypeWebhook || !task.Enabled {
			delete(m.pending, pending.DeliveryID)
			m.releaseReplayKeyLocked(pending.DeliveryID)
			_ = s.saveScheduledTasksLocked()
			m.mu.Unlock()
			s.markWebhookDeliveryFailed(pending.TaskID, pending.DeliveryID, "The task was paused or modified before this delivery ran.")
			return
		}
	} else {
		delete(m.pending, pending.DeliveryID)
		m.releaseReplayKeyLocked(pending.DeliveryID)
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		return
	}

	frameID := generateRandomHex(6)
	rendered := RenderWebhookPrompt(task.Prompt, pending.Request, frameID, false)
	if len(strings.TrimSpace(rendered.Prompt)) > webhookMaxPromptChars {
		delete(m.pending, pending.DeliveryID)
		m.releaseReplayKeyLocked(pending.DeliveryID)
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		s.markWebhookDeliveryFailed(task.ID, pending.DeliveryID, webhookPromptTooLongErr)
		return
	}

	// Record rendered prompt on the delivery log row before dispatch.
	for i := range m.deliveries[task.ID] {
		if m.deliveries[task.ID][i].ID == pending.DeliveryID {
			promptLogged, _ := truncateWebhookUTF8Bytes(rendered.Prompt, webhookDeliveryPromptLogLimit)
			m.deliveries[task.ID][i].RenderedPrompt = promptLogged
			m.deliveries[task.ID][i].MissingFields = slices.Clone(rendered.Missing)
			break
		}
	}
	if p, ok := m.pending[pending.DeliveryID]; ok {
		p.State = "running"
	}
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()

	runCtx, cancel := context.WithTimeout(ctx, scheduledTaskDispatchTimeout)
	defer cancel()
	updated, _, err := s.executeScheduledTask(runCtx, task, "webhook", rendered.Prompt)

	m.mu.Lock()
	delete(m.pending, pending.DeliveryID)
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()

	if err != nil || updated.LastRunStatus == ScheduledRunStatusFailed {
		msg := "The run failed to start."
		if err != nil {
			msg = err.Error()
		} else if updated.LastRunError != "" {
			msg = updated.LastRunError
		}
		s.markWebhookDeliveryFailed(task.ID, pending.DeliveryID, msg)
	}
}

func (s *Service) markWebhookDeliveryFailed(taskID, deliveryID, msg string) {
	m := s.schedTasks
	m.mu.Lock()
	m.releaseReplayKeyLocked(deliveryID)
	for i := range m.deliveries[taskID] {
		if m.deliveries[taskID][i].ID == deliveryID {
			m.deliveries[taskID][i].Outcome = WebhookOutcomeDispatchFailed
			m.deliveries[taskID][i].Error = msg
			break
		}
	}
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
}
