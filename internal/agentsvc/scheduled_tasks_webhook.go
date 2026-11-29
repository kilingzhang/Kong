//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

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

type webhookDeliveryRecordInput struct {
	taskID         string
	deliveryID     string
	receivedAtISO  string
	req            WebhookTriggerRequest
	outcome        string
	sigVerified    bool
	missing        []string
	renderedPrompt string
	errMsg         string
}

func (m *scheduledTaskManager) recordWebhookDeliveryLocked(in webhookDeliveryRecordInput) {
	taskID, deliveryID, receivedAtISO, req := in.taskID, in.deliveryID, in.receivedAtISO, in.req
	outcome, sigVerified, missing, renderedPrompt, errMsg := in.outcome, in.sigVerified, in.missing, in.renderedPrompt, in.errMsg
	bodyStr, truncated := truncateWebhookUTF8Bytes(req.BodyText, webhookDeliveryBodyLogLimit)
	promptLogged, _ := truncateWebhookUTF8Bytes(renderedPrompt, webhookDeliveryPromptLogLimit)
	redactedHeaders := RedactWebhookHeaders(req.Headers)
	entry := agentproto.ScheduledTaskWebhookDelivery{
		ScheduledTaskWebhookDeliverySummary: agentproto.ScheduledTaskWebhookDeliverySummary{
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
		list = append([]agentproto.ScheduledTaskWebhookDelivery{entry}, list...)
	}

	// Prune each retention bucket independently so floods never erase real run history.
	mainCount, filtCount, dedupeCount := 0, 0, 0
	pruned := make([]agentproto.ScheduledTaskWebhookDelivery, 0, len(list))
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
	if !ok || rec.Task.Schedule.Type != agentproto.ScheduleTypeWebhook || rec.WebhookToken == "" || !ConstantTimeTokenEquals(req.Token, rec.WebhookToken) {
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "not_found"}, nil
	}
	task := s.decorateTaskLocked(rec)
	secret := rec.WebhookSecret

	receivedAt := now
	if req.ReceivedAt != "" {
		if parsed, ok := agentproto.ParseScheduledISO(req.ReceivedAt); ok && parsed.Before(now) {
			receivedAt = parsed
		}
	}
	receivedAtISO := agentproto.FormatScheduledISO(receivedAt)
	deliveryID := "delivery:" + generateRandomHex(12)

	// Guard against rejected-request floods before HMAC verification.
	rejSlot := m.takeRateSlotLocked(m.webhookRejRates, task.ID, nowMs)
	if rejSlot != "allowed" {
		if rejSlot == "first_rejected" {
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req, outcome: agentproto.WebhookOutcomeRateLimited,
			})
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: agentproto.WebhookOutcomeRateLimited}, nil
	}

	if !task.Enabled {
		m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
			taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req, outcome: agentproto.WebhookOutcomeDisabled,
		})
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "disabled"}, nil
	}

	sigVerified := false
	if task.Schedule.Signature != nil {
		if !VerifyWebhookSignature(*task.Schedule.Signature, secret, req.Headers, req.Body) {
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req, outcome: agentproto.WebhookOutcomeRejectedSignature,
			})
			_ = s.saveScheduledTasksLocked()
			m.mu.Unlock()
			return WebhookTriggerResult{Tag: "rejected_signature"}, nil
		}
		sigVerified = true
	}

	if task.Schedule.MaxDeliveryAgeMinutes != nil {
		maxAge := time.Duration(*task.Schedule.MaxDeliveryAgeMinutes) * time.Minute
		if now.Sub(receivedAt) > maxAge {
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
				outcome: agentproto.WebhookOutcomeExpired, sigVerified: sigVerified,
			})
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
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
				outcome: agentproto.WebhookOutcomeFiltered, sigVerified: sigVerified, errMsg: DescribeFailedWebhookFilter(*failed),
			})
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: agentproto.WebhookOutcomeFiltered}, nil
	}

	// Check ReplayKey & CoalesceKey.
	var replayKey, coalesceKey string
	coalesceWinSec := agentproto.DefaultWebhookCoalesceWindowSeconds
	if task.Schedule.Dedupe != nil {
		replayKey = webhookDedupeKeyHash(task.Schedule.Dedupe.ReplayKey, req.WebhookRequest)
		coalesceKey = webhookDedupeKeyHash(task.Schedule.Dedupe.CoalesceKey, req.WebhookRequest)
		if task.Schedule.Dedupe.CoalesceWindowSeconds > 0 {
			coalesceWinSec = task.Schedule.Dedupe.CoalesceWindowSeconds
		}
	}

	if m.hasReplayKeyLocked(task.ID, replayKey, nowMs) {
		if m.takeLogSlotLocked(m.webhookDedupeLogs, task.ID, nowMs, webhookDedupeLogPerMinute) {
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
				outcome: agentproto.WebhookOutcomeDuplicate, sigVerified: sigVerified,
			})
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: agentproto.WebhookOutcomeDuplicate}, nil
	}

	queueKey := task.ID + "\x00" + task.CreatedAt
	pendingCount := m.webhookQueued[queueKey]
	for _, p := range m.pending {
		if p.TaskID == task.ID {
			pendingCount++
		}
	}

	dispatchArgs := webhookDispatchArgs{
		task: task, req: req, deliveryID: deliveryID, receivedAtISO: receivedAtISO,
		replayKey: replayKey, coalesceKey: coalesceKey, queueKey: queueKey,
		nowMs: nowMs, coalesceWinSec: coalesceWinSec, pendingCount: pendingCount, sigVerified: sigVerified,
	}
	if coalesceKey != "" {
		return s.coalesceWebhookDeliveryLocked(dispatchArgs), nil
	}
	return s.dispatchImmediateWebhookLocked(dispatchArgs), nil
}

type webhookDispatchArgs struct {
	task           agentproto.ScheduledTask
	req            WebhookTriggerRequest
	deliveryID     string
	receivedAtISO  string
	replayKey      string
	coalesceKey    string
	queueKey       string
	nowMs          int64
	coalesceWinSec int
	pendingCount   int
	sigVerified    bool
}

func (s *Service) coalesceWebhookDeliveryLocked(d webhookDispatchArgs) WebhookTriggerResult {
	m := s.schedTasks
	task, req, deliveryID, receivedAtISO := d.task, d.req, d.deliveryID, d.receivedAtISO
	replayKey, coalesceKey, nowMs, coalesceWinSec, pendingCount, sigVerified :=
		d.replayKey, d.coalesceKey, d.nowMs, d.coalesceWinSec, d.pendingCount, d.sigVerified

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
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
				outcome: agentproto.WebhookOutcomeCoalesced, sigVerified: sigVerified,
			})
		}
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: agentproto.WebhookOutcomeCoalesced}
	}

	if pendingCount >= webhookMaxQueuedPerTask {
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: "queue_full"}
	}
	rateSlot := m.takeRateSlotLocked(m.webhookRates, task.ID, nowMs)
	if rateSlot != "allowed" {
		if rateSlot == "first_rejected" {
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
				outcome: agentproto.WebhookOutcomeRateLimited, sigVerified: sigVerified,
			})
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: agentproto.WebhookOutcomeRateLimited}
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
	m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
		taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
		outcome: agentproto.WebhookOutcomeAccepted, sigVerified: sigVerified,
	})
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
	s.rescheduleScheduledTasks()
	return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: agentproto.WebhookOutcomeAccepted}
}

func (s *Service) dispatchImmediateWebhookLocked(d webhookDispatchArgs) WebhookTriggerResult {
	m := s.schedTasks
	task, req, deliveryID, receivedAtISO := d.task, d.req, d.deliveryID, d.receivedAtISO
	replayKey, queueKey, nowMs, pendingCount, sigVerified := d.replayKey, d.queueKey, d.nowMs, d.pendingCount, d.sigVerified

	if pendingCount >= webhookMaxQueuedPerTask {
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: "queue_full"}
	}
	rateSlot := m.takeRateSlotLocked(m.webhookRates, task.ID, nowMs)
	if rateSlot != "allowed" {
		if rateSlot == "first_rejected" {
			m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
				taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
				outcome: agentproto.WebhookOutcomeRateLimited, sigVerified: sigVerified,
			})
			_ = s.saveScheduledTasksLocked()
		}
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "rate_limited", Outcome: agentproto.WebhookOutcomeRateLimited}
	}

	frameID := generateRandomHex(6)
	rendered := RenderWebhookPrompt(task.Prompt, req.WebhookRequest, frameID, false)
	if len(strings.TrimSpace(rendered.Prompt)) > webhookMaxPromptChars {
		m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
			taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
			outcome: agentproto.WebhookOutcomeDispatchFailed, sigVerified: sigVerified,
			missing: rendered.Missing, renderedPrompt: rendered.Prompt, errMsg: webhookPromptTooLongErr,
		})
		_ = s.saveScheduledTasksLocked()
		m.mu.Unlock()
		return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: "prompt_too_long"}
	}

	m.claimReplayKeyLocked(task.ID, replayKey, deliveryID, nowMs)
	m.recordWebhookDeliveryLocked(webhookDeliveryRecordInput{
		taskID: task.ID, deliveryID: deliveryID, receivedAtISO: receivedAtISO, req: req,
		outcome: agentproto.WebhookOutcomeAccepted, sigVerified: sigVerified,
		missing: rendered.Missing, renderedPrompt: rendered.Prompt,
	})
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
		if err != nil || updated.LastRunStatus == agentproto.ScheduledRunStatusFailed {
			msg := "The run failed to start."
			if err != nil {
				msg = err.Error()
			} else if updated.LastRunError != "" {
				msg = updated.LastRunError
			}
			s.markWebhookDeliveryFailed(task.ID, deliveryID, msg)
		}
	}()

	return WebhookTriggerResult{Tag: "accepted", DeliveryID: deliveryID, Outcome: agentproto.WebhookOutcomeAccepted}
}

func (s *Service) dispatchPendingWebhookEntry(ctx context.Context, pending persistedWebhookPending) {
	m := s.schedTasks
	m.mu.Lock()
	rec, exists := m.tasks[pending.TaskID]
	var task agentproto.ScheduledTask
	if exists {
		task = s.decorateTaskLocked(rec)
		// Preserve snapshot identity while picking up the latest saved prompt if same task.
		if task.CreatedAt != pending.TaskSnap.CreatedAt || task.Schedule.Type != agentproto.ScheduleTypeWebhook || !task.Enabled {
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

	if err != nil || updated.LastRunStatus == agentproto.ScheduledRunStatusFailed {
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
			m.deliveries[taskID][i].Outcome = agentproto.WebhookOutcomeDispatchFailed
			m.deliveries[taskID][i].Error = msg
			break
		}
	}
	_ = s.saveScheduledTasksLocked()
	m.mu.Unlock()
}
