//go:build !ios && !android

package claude

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"slices"
	"strings"
	"time"
)

var (
	claudeDetachedTaskMaxDuration = 45 * time.Minute
	claudeDetachedStallPolicyFn   = agentsvc.DetachedStallPolicy
)

// bgTaskMaxDuration limits the whole run of a background task, 0 for no limit.
func (s *Session) bgTaskMaxDuration() time.Duration {
	if s.neverTimesOut {
		return 0
	}
	return claudeDetachedTaskMaxDuration
}

// bgTaskStallPolicy says when a silent background task is warned about and
// when it is stopped, 0 for never.
func (s *Session) bgTaskStallPolicy(act resourcediag.SessionActivity, actOK bool) (warnAfter, stallTimeout time.Duration, kind string) {
	warnAfter, stallTimeout, kind = claudeDetachedStallPolicyFn(act, actOK)
	if s.neverTimesOut {
		stallTimeout = 0
	}
	return warnAfter, stallTimeout, kind
}

func (s *Session) BackgroundTaskStallState() (int64, *agentproto.SessionStallState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.tasks.activeBgTasks) == 0 {
		return 0, nil
	}
	return s.tasks.bgTaskStalledSinceMs, agentproto.CloneSessionStallState(s.tasks.bgTaskStall)
}

// BackgroundTaskItemID returns the timeline step ID of the background task the
// background banner should reveal: the stalled task while a stall is active,
// otherwise the task that started earliest. It returns an empty string when no
// active task maps to a timeline step.
func (s *Session) BackgroundTaskItemID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.tasks.activeBgTasks) == 0 {
		return ""
	}
	if stall := s.tasks.bgTaskStall; stall != nil && stall.ItemID != "" {
		tid := s.tasks.toolUseToTaskID[stall.ItemID]
		if _, active := s.tasks.activeBgTasks[tid]; tid != "" && active && s.bgTaskItemIDLocked(tid) != "" {
			return stall.ItemID
		}
	}
	var bestID, bestTaskID string
	var bestStart time.Time
	for tid := range s.tasks.activeBgTasks {
		itemID := s.bgTaskItemIDLocked(tid)
		if itemID == "" {
			continue
		}
		startedAt := s.tasks.bgTaskStartedAt[tid]
		if bestID == "" || startedAt.Before(bestStart) || (startedAt.Equal(bestStart) && tid < bestTaskID) {
			bestID, bestTaskID, bestStart = itemID, tid, startedAt
		}
	}
	return bestID
}

// BackgroundTaskItemIDs returns the sorted tool_use IDs of all active non-subagent
// background tasks so non-PTY UIs can mark running background commands explicitly.
func (s *Session) BackgroundTaskItemIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.tasks.activeBgTasks) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool, len(s.tasks.activeBgTasks))
	for tid := range s.tasks.activeBgTasks {
		itemID := s.bgTaskItemIDLocked(tid)
		if itemID == "" || seen[itemID] {
			continue
		}
		seen[itemID] = true
		out = append(out, itemID)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}

// bgTaskItemIDLocked maps a background task to the tool_use ID of the command
// step that launched it. Subagent tasks have no command step, so they map to "".
func (s *Session) bgTaskItemIDLocked(taskID string) string {
	if s.tasks.subagents[taskID] != nil {
		return ""
	}
	best := ""
	for toolUseID, mapped := range s.tasks.toolUseToTaskID {
		if mapped == taskID && (best == "" || toolUseID < best) {
			best = toolUseID
		}
	}
	return best
}

func (s *Session) ExtendBackgroundTasks(now time.Time, dur time.Duration) bool {
	s.mu.Lock()
	if s.closed || len(s.tasks.activeBgTasks) == 0 {
		s.mu.Unlock()
		return false
	}
	s.tasks.bgTaskExtendedUntil = now.Add(dur)
	for tid := range s.tasks.activeBgTasks {
		if s.tasks.bgTaskLastActivityAt == nil {
			s.tasks.bgTaskLastActivityAt = make(map[string]time.Time, len(s.tasks.activeBgTasks))
		}
		s.tasks.bgTaskLastActivityAt[tid] = now
	}
	s.tasks.bgTaskStalledSinceMs = 0
	s.tasks.bgTaskStall = nil
	s.rearmBgWatchdogLocked(now)
	s.mu.Unlock()
	return true
}

func (s *Session) recordBgTaskStartedLocked(taskID string, now time.Time) {
	if taskID == "" {
		return
	}
	if s.tasks.bgTaskStartedAt == nil {
		s.tasks.bgTaskStartedAt = make(map[string]time.Time)
	}
	if s.tasks.bgTaskLastActivityAt == nil {
		s.tasks.bgTaskLastActivityAt = make(map[string]time.Time)
	}
	if _, exists := s.tasks.bgTaskStartedAt[taskID]; !exists {
		s.tasks.bgTaskStartedAt[taskID] = now
	}
	if _, exists := s.tasks.bgTaskLastActivityAt[taskID]; !exists {
		s.tasks.bgTaskLastActivityAt[taskID] = now
	}
}

func (s *Session) pruneBgTaskTimestampsLocked() {
	for tid := range s.tasks.bgTaskStartedAt {
		if _, ok := s.tasks.activeBgTasks[tid]; !ok {
			delete(s.tasks.bgTaskStartedAt, tid)
		}
	}
	for tid := range s.tasks.bgTaskLastActivityAt {
		if _, ok := s.tasks.activeBgTasks[tid]; !ok {
			delete(s.tasks.bgTaskLastActivityAt, tid)
		}
	}
	if len(s.tasks.activeBgTasks) == 0 {
		s.tasks.bgTaskStalledSinceMs = 0
		s.tasks.bgTaskStall = nil
		s.tasks.bgTaskExtendedUntil = time.Time{}
	}
}

func (s *Session) noteBgTaskActivity(taskID string, now time.Time) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return
	}
	s.mu.Lock()
	if _, active := s.tasks.activeBgTasks[tid]; !active {
		s.mu.Unlock()
		return
	}
	if s.tasks.bgTaskLastActivityAt == nil {
		s.tasks.bgTaskLastActivityAt = make(map[string]time.Time)
	}
	s.tasks.bgTaskLastActivityAt[tid] = now
	clearedStall := s.tasks.bgTaskStalledSinceMs != 0 || s.tasks.bgTaskStall != nil
	if clearedStall {
		s.tasks.bgTaskStalledSinceMs = 0
		s.tasks.bgTaskStall = nil
	}
	if s.turn.activeTurnID == "" {
		s.rearmBgWatchdogLocked(now)
	}
	s.mu.Unlock()
	if clearedStall && s.driver != nil && s.driver.svc != nil {
		s.driver.svc.NotifyIndexChanged(s.driver.svc.Store().BumpRuntimeRevisionSnapshot())
	}
}

func (s *Session) stopBgWatchdogLocked() {
	if s.tasks.bgWatchdogTimer != nil {
		s.tasks.bgWatchdogTimer.Stop()
		s.tasks.bgWatchdogTimer = nil
	}
	s.tasks.bgWatchdogGen++
	s.tasks.bgTaskStalledSinceMs = 0
	s.tasks.bgTaskStall = nil
}

func (s *Session) bgTaskDeadlineLocked(tid string, now time.Time, warnAfter, stallTimeout time.Duration, extended bool) (nextWake time.Duration, hasDeadline bool) {
	startedAt := s.tasks.bgTaskStartedAt[tid]
	if startedAt.IsZero() {
		startedAt = now
		s.recordBgTaskStartedLocked(tid, now)
	}
	lastAct := s.tasks.bgTaskLastActivityAt[tid]
	if lastAct.IsZero() {
		lastAct = startedAt
	}
	isLongLived := s.tasks.monitorTasks[tid] || s.tasks.scheduledWakeups[tid]
	if isLongLived {
		// Process-bound monitors and sleep/schedule timers are exempt from the 4h idle timeout (#49438).
		return 0, false
	}
	consider := func(at time.Time) {
		if at.IsZero() {
			return
		}
		rem := at.Sub(now)
		if rem < 10*time.Millisecond {
			rem = 10 * time.Millisecond
		}
		if !hasDeadline || rem < nextWake {
			nextWake = rem
			hasDeadline = true
		}
	}
	if maxDur := s.bgTaskMaxDuration(); maxDur > 0 {
		consider(agentsvc.StallStopAt(startedAt.Add(maxDur), s.tasks.bgTaskExtendedUntil, maxDur))
	}
	if extended {
		consider(s.tasks.bgTaskExtendedUntil)
		return nextWake, hasDeadline
	}
	if stallTimeout > 0 {
		consider(agentsvc.StallStopAt(lastAct.Add(stallTimeout), s.tasks.bgTaskExtendedUntil, stallTimeout))
	}
	if warnAfter > 0 && now.Sub(lastAct) < warnAfter {
		consider(lastAct.Add(warnAfter))
	}
	return nextWake, hasDeadline
}

func (s *Session) rearmBgWatchdogLocked(now time.Time) {
	if s.closed || s.turn.activeTurnID != "" || len(s.tasks.activeBgTasks) == 0 {
		s.stopBgWatchdogLocked()
		return
	}
	if s.tasks.bgWatchdogTimer != nil {
		s.tasks.bgWatchdogTimer.Stop()
		s.tasks.bgWatchdogTimer = nil
	}
	var actOK bool
	warnAfter, stallTimeout, _ := s.bgTaskStallPolicy(agentsvc.SessionResourceActivityZero(), actOK)
	extended := !s.tasks.bgTaskExtendedUntil.IsZero() && now.Before(s.tasks.bgTaskExtendedUntil)
	var minDelay time.Duration
	hasDelay := false
	for tid := range s.tasks.activeBgTasks {
		rem, ok := s.bgTaskDeadlineLocked(tid, now, warnAfter, stallTimeout, extended)
		if ok && (!hasDelay || rem < minDelay) {
			minDelay = rem
			hasDelay = true
		}
	}
	if !hasDelay {
		return
	}
	s.tasks.bgWatchdogGen++
	gen := s.tasks.bgWatchdogGen
	s.tasks.bgWatchdogTimer = time.AfterFunc(minDelay, func() {
		s.onBgWatchdogTick(gen)
	})
}

type claudeTimedOutBgTask struct {
	taskID string
	kind   string
	reason string
}

func (s *Session) onBgWatchdogTick(gen uint64) {
	now := time.Now()
	var actOK bool
	var act = agentsvc.SessionResourceActivityZero()
	if s.driver != nil && s.driver.svc != nil {
		act, actOK = s.driver.svc.SessionResourceActivity(s.sessionID)
	}
	warnAfter, stallTimeout, stallKind := s.bgTaskStallPolicy(act, actOK)

	var expired []claudeTimedOutBgTask
	var nativeID string
	var lastTurnID string
	stallChanged := false

	s.mu.Lock()
	if s.closed || s.tasks.bgWatchdogGen != gen || s.turn.activeTurnID != "" || len(s.tasks.activeBgTasks) == 0 {
		s.mu.Unlock()
		return
	}
	s.tasks.bgWatchdogTimer = nil
	nativeID = s.nativeThreadID
	lastTurnID = s.turn.lastTurnID
	extended := !s.tasks.bgTaskExtendedUntil.IsZero() && now.Before(s.tasks.bgTaskExtendedUntil)

	var nextStalledMs int64
	var nextStall *agentproto.SessionStallState
	for tid, desc := range s.tasks.activeBgTasks {
		startedAt := s.tasks.bgTaskStartedAt[tid]
		if startedAt.IsZero() {
			startedAt = now
			s.recordBgTaskStartedLocked(tid, now)
		}
		lastAct := s.tasks.bgTaskLastActivityAt[tid]
		if lastAct.IsZero() {
			lastAct = startedAt
		}
		isLongLived := s.tasks.monitorTasks[tid] || s.tasks.scheduledWakeups[tid]
		if isLongLived {
			continue
		}
		if maxDur := s.bgTaskMaxDuration(); maxDur > 0 {
			if stopAt := agentsvc.StallStopAt(startedAt.Add(maxDur), s.tasks.bgTaskExtendedUntil, maxDur); !now.Before(stopAt) {
				expired = append(expired, claudeTimedOutBgTask{
					taskID: tid,
					kind:   agentproto.StallKindSilentOutput,
					reason: fmt.Sprintf("Background task timed out after %v.", stopAt.Sub(startedAt).Round(time.Second)),
				})
				continue
			}
		}
		if extended {
			continue
		}
		silentFor := now.Sub(lastAct)
		var timeoutAt time.Time
		if stallTimeout > 0 {
			timeoutAt = agentsvc.StallStopAt(lastAct.Add(stallTimeout), s.tasks.bgTaskExtendedUntil, stallTimeout)
		}
		if !timeoutAt.IsZero() && !now.Before(timeoutAt) {
			st := agentsvc.BuildSessionStallState(stallKind, lastAct, now, timeoutAt, desc, act, actOK)
			expired = append(expired, claudeTimedOutBgTask{
				taskID: tid,
				kind:   stallKind,
				reason: agentsvc.FormatDetachedStallTimeoutReason(st, timeoutAt.Sub(lastAct)),
			})
			continue
		}
		if warnAfter > 0 && silentFor >= warnAfter {
			cand := agentsvc.BuildSessionStallState(stallKind, lastAct, now, timeoutAt, desc, act, actOK)
			cand.ItemID = s.bgTaskItemIDLocked(tid)
			nextStall = agentsvc.PickEarlierSessionStall(nextStall, cand)
			if sinceMs := lastAct.UnixMilli(); sinceMs > 0 && (nextStalledMs == 0 || sinceMs < nextStalledMs) {
				nextStalledMs = sinceMs
			}
		}
	}
	if len(expired) == 0 {
		if nextStalledMs != s.tasks.bgTaskStalledSinceMs || !agentsvc.EqualSessionStallState(nextStall, s.tasks.bgTaskStall) {
			s.tasks.bgTaskStalledSinceMs = nextStalledMs
			s.tasks.bgTaskStall = agentproto.CloneSessionStallState(nextStall)
			stallChanged = true
		}
		s.rearmBgWatchdogLocked(now)
	}
	s.mu.Unlock()

	if len(expired) == 0 {
		if stallChanged && s.driver != nil && s.driver.svc != nil {
			s.driver.svc.NotifyIndexChanged(s.driver.svc.Store().BumpRuntimeRevisionSnapshot())
		}
		return
	}

	for _, ex := range expired {
		if s.driver != nil && s.driver.svc != nil {
			s.driver.svc.EmitSchedulerEventWithID(s.sessionID, agentsvc.NewEntityID("stall"), agentproto.SchedulerEventMeta{
				Module:       "turn_stall",
				EventKind:    "stall_timeout",
				TargetTurnID: lastTurnID,
				ReasonCode:   ex.kind,
				Title:        "Auto-stopped stalled background task",
				Detail:       ex.reason,
				CreatedAtMs:  now.UnixMilli(),
			})
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := s.StopTask(stopCtx, ex.taskID)
		cancel()
		if err != nil {
			s.forceClearStaleBgTask(ex.taskID, nativeID)
		}
	}

	s.mu.Lock()
	s.pruneBgTaskTimestampsLocked()
	s.rearmBgWatchdogLocked(time.Now())
	s.mu.Unlock()
}

func (s *Session) forceClearStaleBgTask(taskID, nativeID string) {
	s.stopTaskTail("task:" + taskID)
	s.mu.Lock()
	prevBgCount := s.runningBackgroundTaskCountLocked()
	delete(s.tasks.activeBgTasks, taskID)
	delete(s.tasks.inFlightSubagents, taskID)
	delete(s.tasks.monitorTasks, taskID)
	delete(s.tasks.scheduledWakeups, taskID)
	delete(s.tasks.bgTaskStartedAt, taskID)
	delete(s.tasks.bgTaskLastActivityAt, taskID)
	for tuID, mapped := range s.tasks.toolUseToTaskID {
		if mapped == taskID {
			delete(s.tasks.toolUseToTaskID, tuID)
		}
	}
	s.pruneBgTaskTimestampsLocked()
	nextBgCount := s.runningBackgroundTaskCountLocked()
	hasActiveSub := s.tasks.subagents[taskID] != nil && agentproto.IsSubagentActiveStatus(s.tasks.subagents[taskID].status)
	s.mu.Unlock()
	if hasActiveSub {
		s.onClaudeTaskNotificationSubagent(claudeTaskNotificationInput{
			TaskID:    taskID,
			RawStatus: "stopped",
			NativeID:  nativeID,
		})
	}
	if nextBgCount != prevBgCount {
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: nextBgCount,
		})
	}
}
