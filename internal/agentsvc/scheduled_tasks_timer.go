//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strings"
	"time"
)

// SetScheduledTaskEnabled pauses or enables a scheduled task.
func (s *Service) SetScheduledTaskEnabled(input agentproto.ScheduledTaskSetEnabledInput) (agentproto.ScheduledTask, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTask{}, errors.New("scheduled task service unavailable")
	}
	id := strings.TrimSpace(input.ID)
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return agentproto.ScheduledTask{}, ErrScheduledTaskNotFound
	}
	if rec.Task.Enabled == input.Enabled {
		out := s.decorateTaskLocked(rec)
		m.mu.Unlock()
		return out, nil
	}
	now := s.currentTime()
	if input.Enabled && rec.Task.Schedule.Type == agentproto.ScheduleTypeOnce {
		if agentproto.NextScheduledRunAt(rec.Task.Schedule, now) == nil {
			m.mu.Unlock()
			return agentproto.ScheduledTask{}, errors.New("the run time has passed; pick a time in the future")
		}
	}
	prev := rec.Task.Clone()
	rec.Task.Enabled = input.Enabled
	rec.Task.UpdatedAt = agentproto.FormatScheduledISO(now)
	if input.Enabled {
		if next := agentproto.NextScheduledRunAt(rec.Task.Schedule, now); next != nil {
			rec.Task.NextRunAt = agentproto.FormatScheduledISO(*next)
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
					m.deliveries[id][i].Outcome = agentproto.WebhookOutcomeDispatchFailed
					m.deliveries[id][i].Error = "The task was paused before this delivery ran."
					break
				}
			}
		}
	}
	if err := s.saveScheduledTasksLocked(); err != nil {
		rec.Task = prev
		m.mu.Unlock()
		return agentproto.ScheduledTask{}, err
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

// forgetScheduledTaskLocked drops a scheduled task, and lets its issue know.
func (s *Service) forgetScheduledTaskLocked(id string) {
	m := s.schedTasks
	if rec := m.tasks[id]; rec != nil {
		s.scheduleGone(rec.Task)
	}
	m.forgetTaskLocked(id)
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
	s.forgetScheduledTaskLocked(id)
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
			s.forgetScheduledTaskLocked(id)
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
			s.forgetScheduledTaskLocked(id)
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
func (s *Service) RotateScheduledTaskWebhookToken(id string) (agentproto.ScheduledTask, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTask{}, errors.New("scheduled task service unavailable")
	}
	id = strings.TrimSpace(id)
	tok, err := generateSecureToken(32)
	if err != nil {
		return agentproto.ScheduledTask{}, err
	}
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return agentproto.ScheduledTask{}, ErrScheduledTaskNotFound
	}
	if rec.Task.Schedule.Type != agentproto.ScheduleTypeWebhook {
		m.mu.Unlock()
		return agentproto.ScheduledTask{}, errors.New("only webhook tasks have a URL token")
	}
	prevTok := rec.WebhookToken
	prevUpd := rec.Task.UpdatedAt
	rec.WebhookToken = tok
	rec.Task.UpdatedAt = agentproto.FormatScheduledISO(s.currentTime())
	if err := s.saveScheduledTasksLocked(); err != nil {
		rec.WebhookToken = prevTok
		rec.Task.UpdatedAt = prevUpd
		m.mu.Unlock()
		return agentproto.ScheduledTask{}, err
	}
	out := s.decorateTaskLocked(rec)
	m.mu.Unlock()

	s.notifyScheduledTasksChanged()
	return out, nil
}

// RunScheduledTaskNow immediately dispatches a non-webhook task.
func (s *Service) RunScheduledTaskNow(ctx context.Context, id string) (agentproto.ScheduledTaskRunNowResult, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTaskRunNowResult{}, errors.New("scheduled task service unavailable")
	}
	id = strings.TrimSpace(id)
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return agentproto.ScheduledTaskRunNowResult{}, ErrScheduledTaskNotFound
	}
	task := s.decorateTaskLocked(rec)
	m.mu.Unlock()

	if task.Schedule.Type == agentproto.ScheduleTypeWebhook {
		return agentproto.ScheduledTaskRunNowResult{}, errors.New("webhook tasks run when their URL receives a request")
	}
	updated, sessionID, err := s.executeScheduledTask(ctx, task, "manual", "")
	if err != nil {
		return agentproto.ScheduledTaskRunNowResult{}, err
	}
	return agentproto.ScheduledTaskRunNowResult{
		Task:      updated,
		SessionID: sessionID,
	}, nil
}

// ListScheduledTaskWebhookDeliveries lists recent webhook delivery summaries for taskID.
func (s *Service) ListScheduledTaskWebhookDeliveries(taskID string) (agentproto.ScheduledTaskListWebhookDeliveriesResult, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTaskListWebhookDeliveriesResult{}, errors.New("scheduled task service unavailable")
	}
	taskID = strings.TrimSpace(taskID)
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[taskID]; !ok {
		return agentproto.ScheduledTaskListWebhookDeliveriesResult{}, ErrScheduledTaskNotFound
	}
	list := m.deliveries[taskID]
	out := make([]agentproto.ScheduledTaskWebhookDeliverySummary, 0, len(list))
	for _, d := range list {
		sum := d.ScheduledTaskWebhookDeliverySummary
		if p, ok := m.pending[d.ID]; ok && (p.State == "pending" || p.State == "dispatching") && sum.Outcome == agentproto.WebhookOutcomeAccepted {
			sum.PendingWindow = true
		} else {
			sum.PendingWindow = false
		}
		sum.MissingFields = slices.Clone(sum.MissingFields)
		out = append(out, sum)
	}
	return agentproto.ScheduledTaskListWebhookDeliveriesResult{Deliveries: out}, nil
}

// GetScheduledTaskWebhookDelivery returns the full detail record for one webhook delivery.
func (s *Service) GetScheduledTaskWebhookDelivery(taskID, deliveryID string) (agentproto.ScheduledTaskGetWebhookDeliveryResult, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTaskGetWebhookDeliveryResult{}, errors.New("scheduled task service unavailable")
	}
	taskID = strings.TrimSpace(taskID)
	deliveryID = strings.TrimSpace(deliveryID)
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deliveries[taskID] {
		if d.ID == deliveryID {
			cp := d
			if p, ok := m.pending[d.ID]; ok && (p.State == "pending" || p.State == "dispatching") && cp.Outcome == agentproto.WebhookOutcomeAccepted {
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
			return agentproto.ScheduledTaskGetWebhookDeliveryResult{Delivery: cp}, nil
		}
	}
	return agentproto.ScheduledTaskGetWebhookDeliveryResult{}, ErrWebhookDeliveryNotFound
}

// DeleteScheduledTaskWebhookDeliveries deletes matching or all webhook delivery records for taskID.
func (s *Service) DeleteScheduledTaskWebhookDeliveries(input agentproto.ScheduledTaskDeleteWebhookDeliveriesInput) (agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error) {
	if s == nil || s.schedTasks == nil {
		return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("scheduled task service unavailable")
	}
	taskID := strings.TrimSpace(input.ID)
	if taskID == "" {
		return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("id is required")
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
		return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("delivery_id, delivery_ids, or all is required")
	}

	m := s.schedTasks
	m.mu.Lock()
	if _, ok := m.tasks[taskID]; !ok {
		m.mu.Unlock()
		return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, ErrScheduledTaskNotFound
	}

	list := m.deliveries[taskID]
	var prevDeliveries []agentproto.ScheduledTaskWebhookDelivery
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
		kept := make([]agentproto.ScheduledTaskWebhookDelivery, 0, len(list))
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
			return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, ErrWebhookDeliveryNotFound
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
			return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, err
		}
	}
	remaining := len(m.deliveries[taskID])
	m.mu.Unlock()

	if cancelledPending {
		s.rescheduleScheduledTasks()
	}
	return agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{
		DeletedCount: deleted,
		Remaining:    remaining,
	}, nil
}

// --- Event-driven zero-idle scheduling engine ---

// ScheduledSessionAutoSettleAfter is the inactivity window after which an
// unsettled scheduled-task session automatically transitions to Settled.
const ScheduledSessionAutoSettleAfter = 24 * time.Hour

func isAutoSettleScheduledCandidate(sess agentproto.Session) bool {
	if agentproto.OwnerOf(&sess).Kind != agentproto.OwnerSchedule {
		return false
	}
	if sess.ArchivedAt != nil || sess.SettledAt != nil {
		return false
	}
	if sess.IsHiddenChild() || sess.IsCreation() {
		return false
	}
	if agentproto.InUserList(&sess) {
		return false // the user made it a chat of theirs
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
	if s.hasActiveOrStartingTurn(sessionID) || sess.Lineage.Kind == agentproto.LineageKindFlowNode && !s.runIsOver(sess.Schedulers.Flow) {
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
		if !t.Enabled || t.NextRunAt == "" || t.LastRunStatus == agentproto.ScheduledRunStatusRunning {
			continue
		}
		if parsed, ok := agentproto.ParseScheduledISO(t.NextRunAt); ok {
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
		task  agentproto.ScheduledTask
		dueAt time.Time
	}
	var dueTasks []dueEntry
	for _, rec := range m.tasks {
		t := rec.Task
		if !t.Enabled || t.NextRunAt == "" || t.LastRunStatus == agentproto.ScheduledRunStatusRunning {
			continue
		}
		if dueAt, ok := agentproto.ParseScheduledISO(t.NextRunAt); ok && !dueAt.After(now) {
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
		if agentproto.IsMissedFixedTimeRun(entry.task.Schedule, entry.dueAt, now) {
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

func (s *Service) rescheduleMissedTask(task agentproto.ScheduledTask, now time.Time, runErr string) {
	m := s.schedTasks
	m.mu.Lock()
	rec, ok := m.tasks[task.ID]
	if !ok || rec.Task.NextRunAt != task.NextRunAt || rec.Task.LastRunAt != task.LastRunAt {
		m.mu.Unlock()
		return
	}
	rec.Task.UpdatedAt = agentproto.FormatScheduledISO(now)
	if rec.Task.Enabled {
		if next := agentproto.NextScheduledRunAt(rec.Task.Schedule, now); next != nil {
			rec.Task.NextRunAt = agentproto.FormatScheduledISO(*next)
		} else {
			rec.Task.NextRunAt = ""
		}
	} else {
		rec.Task.NextRunAt = ""
	}
	if runErr != "" && rec.Task.LastRunStatus == task.LastRunStatus && rec.Task.LastRunError == task.LastRunError {
		rec.Task.LastRunStatus = agentproto.ScheduledRunStatusFailed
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
