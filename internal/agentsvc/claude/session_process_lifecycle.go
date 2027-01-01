//go:build !ios && !android

package claude

import (
	"context"
	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

func (s *Session) newIdleReaper() *agentsvc.IdleServiceReaper {
	var timeout time.Duration
	if s.driver != nil {
		timeout = s.driver.idleTimeout
	}
	var probeFn func(int) agentsvc.ServiceProbeState
	if s.driver != nil {
		probeFn = s.driver.serviceProbe
	}
	return agentsvc.NewIdleServiceReaper(agentsvc.IdleServiceReaperConfig{
		IdleTimeout:           timeout,
		MaxPinDuration:        protocol.DefaultMaxIdlePinDuration,
		CanArm:                s.canArmIdle,
		HasProcessBoundWork:   s.hasProcessBoundWork,
		DelegatedTaskWillWake: s.delegatedTaskWillWake,
		PID:                   s.liveProcPID,
		ServiceProbe:          probeFn,
		OnServicePinned:       s.setServicePinned,
		OnIdleClose:           s.closeIdleIfUnpinned,
	})
}

func (s *Session) idleReaper() *agentsvc.IdleServiceReaper {
	if s.procState.idle == nil {
		s.procState.idle = s.newIdleReaper()
	}
	return s.procState.idle
}

func (s *Session) canArmIdleLocked() bool {
	return !s.closed && s.turn.activeTurnID == "" && !s.turn.starting && s.proc != nil
}

func (s *Session) canArmIdle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canArmIdleLocked()
}

func (s *Session) hasProcessBoundWorkLocked() bool {
	return s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.heldWakeNotifications) > 0 ||
		s.hasPendingWakeupLocked(time.Now()) || s.hasActiveClaudeCronLocked()
}

func (s *Session) hasProcessBoundWork() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasProcessBoundWorkLocked()
}

func (s *Session) liveProcPID() int {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil {
		return 0
	}
	return proc.PID()
}

func (s *Session) closeIdleIfUnpinned() {
	s.mu.Lock()
	if !s.canArmIdleLocked() {
		s.mu.Unlock()
		return
	}
	if s.hasProcessBoundWorkLocked() {
		reaper := s.idleReaper()
		s.mu.Unlock()
		reaper.Arm()
		return
	}
	proc := s.proc
	nativeID := s.nativeThreadID
	hadBgTasks := s.runningBackgroundTaskCountLocked() > 0 || s.clearPendingWakeupLocked()
	tails := s.clearBackgroundTasksLocked()
	s.proc = nil
	s.procState.idleExited = true
	if s.procState.idle != nil {
		s.procState.idle.Stop()
		s.procState.idle.ResetPinStart()
	}
	s.mu.Unlock()

	s.setServicePinned(false)
	drainDetachedTaskTails(tails)
	s.finalizeRunningSubagentsOnExit(nativeID, true)
	if hadBgTasks {
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
	}
	_ = proc.Close()
}

func (s *Session) stopIdleTimerLocked() {
	if s.procState.idle != nil {
		s.procState.idle.Stop()
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	reaper := s.idleReaper()
	canArm := s.canArmIdleLocked()
	if canArm && s.runningBackgroundTaskCountLocked() > 0 {
		s.rearmBgWatchdogLocked(time.Now())
	}
	s.mu.Unlock()
	if !canArm {
		reaper.Stop()
		return
	}
	reaper.Arm()
}

func (s *Session) recycleForExtensionChangeNow() {
	s.restartProcessNow(false)
}

// hasActiveWorkLocked reports whether a turn, background task, scheduled wakeup,
// or live session cron is in flight.
func (s *Session) hasActiveWorkLocked() bool {
	return s.turn.activeTurnID != "" || s.turn.starting || s.procState.servicePinned || s.runningBackgroundTaskCountLocked() > 0 ||
		s.hasPendingWakeupLocked(time.Now()) || s.hasActiveClaudeCronLocked()
}

// restartProcessNow closes this session's warm process so the next turn respawns it with
// fresh settings. Without force a busy process is left alone. A live user listener always
// defers the restart, even with force, so settings changes cannot kill a dev server.
func (s *Session) restartProcessNow(force bool) (restarted, deferred bool) {
	s.mu.Lock()
	if s.closed || s.proc == nil {
		s.mu.Unlock()
		return false, false
	}
	proc := s.proc
	if !force && s.hasActiveWorkLocked() {
		s.mu.Unlock()
		return false, true
	}
	s.mu.Unlock()

	if proc.PID() > 0 {
		switch s.unmanagedServiceState(proc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			return false, true
		}
	}

	s.mu.Lock()
	if s.closed || s.proc != proc {
		s.mu.Unlock()
		return false, false
	}
	s.procState.recycleForExtensionChange = true
	s.stopIdleTimerLocked()
	s.proc = nil
	s.procState.idleExited = true
	s.idleReaper().ResetPinStart()
	s.procState.recycleForExtensionChange = false
	s.mu.Unlock()
	_ = proc.Close()
	return true, false
}

func (s *Session) unmanagedServiceState(rootPID int) agentsvc.ServiceProbeState {
	var probeFn func(int) agentsvc.ServiceProbeState
	if s != nil && s.driver != nil {
		probeFn = s.driver.serviceProbe
	}
	return agentsvc.ProbeProviderServiceWithTimeout(rootPID, probeFn)
}

// OwnsProviderService reports whether the live Claude process still owns a
// user listener, so provider switches and context clears cannot kill it.
func (s *Session) OwnsProviderService() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	reaper := s.idleReaper()
	s.mu.Unlock()
	return reaper.OwnsService()
}

// closeProcessUnlessService terminates a provider process only when a completed
// probe proves that it owns no listener. Turn-level recovery timers must not
// destroy a dev server or MCP listener that the user still needs.
func (s *Session) closeProcessUnlessService(proc *claudeSDK.Session) bool {
	if proc == nil {
		return true
	}
	if proc.PID() > 0 {
		switch s.unmanagedServiceState(proc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			return false
		}
	}
	_ = proc.Close()
	return true
}

func (s *Session) setServicePinned(pinned bool) {
	s.mu.Lock()
	if pinned && s.closed {
		s.mu.Unlock()
		return
	}
	if s.procState.servicePinned == pinned {
		s.mu.Unlock()
		return
	}
	s.procState.servicePinned = pinned
	sID := s.sessionID
	s.mu.Unlock()
	if s.driver != nil {
		agentsvc.SetSessionServicePinned(s.driver.svc, sID, pinned)
	}
}

func (s *Session) spawnProcessPipes(ctx context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
	if lock := s.stepLock(); lock != nil {
		var err error
		if spec, err = held(lock, s.claudeDir(spec.Env), spec); err != nil {
			return transport.ProcessPipes{}, err
		}
	}
	pipes, err := s.driver.factory(ctx, spec)
	if err == nil {
		pipes.Wait = agentsvc.TrackResourceProcess(s.resourceEvent, agentproto.EngineClaude, s.sessionID, pipes.PID, pipes.Wait)
	}
	return pipes, err
}

func (s *Session) handleProcessExit(proc *claudeSDK.Session, exitErr error) {
	s.setServicePinned(false)
	if proc != nil && proc.PID() > 0 {
		go s.driver.descendantTracker().CleanupOnExit(proc.PID())
	}

	s.mu.Lock()
	if s.proc == proc {
		s.proc = nil
	}
	activeTurn := s.turn.activeTurnID
	activeDone := s.turn.activeTurnDone
	nativeID := s.nativeThreadID
	idleExited := s.procState.idleExited
	closed := s.closed
	preInitFailure := !closed && !idleExited && !s.mcp.receivedInit && !s.mcp.openedNativeThread
	if preInitFailure && s.nativeThreadID != "" {
		s.nativeThreadID = ""
	}
	retryErr := s.turn.retryBudgetErr
	unreadSteers := append([]pendingClaudeSteer(nil), s.turn.pendingSteers...)
	hadBgTasks := s.runningBackgroundTaskCountLocked() > 0 || len(s.tasks.heldWakeNotifications) > 0 || s.clearPendingWakeupLocked()
	s.turn.activeTurnID = ""
	s.turn.activeTurnDone = nil
	s.turn.activePromptUUID = ""
	s.turn.turnPromptUUIDs = nil
	s.stream.streamThinkingCount = 0
	s.stream.deferredThinkingText = ""
	s.stream.streamPromotedThinking = ""
	s.turn.promptStartedSeen = false
	s.turn.steersClosed = true
	s.turn.userInterrupted = false
	s.turn.wasSteered = false
	s.turn.heldResult = nil
	s.turn.retryBudgetErr = ""
	leftoverTools := s.snapshotLeftoverInFlightToolsLocked()
	s.tasks.inFlightTools = nil
	s.tasks.pendingSubagentLaunches = nil
	s.tasks.pendingSubagentFrames = nil
	pollers := s.detachAllForkedSkillPollersLocked()
	s.tasks.heldForkedSkillNotifications = nil
	s.tasks.inFlightSubagents = nil
	s.tasks.toolUseToTaskID = nil
	s.tasks.foregroundTasks = nil
	s.tasks.ignoredTaskIds = nil
	s.tasks.activeBgTasks = nil
	s.tasks.subagentOwnedTasks = nil
	s.tasks.heldWakeNotifications = nil
	s.tasks.bgTaskStartedAt = nil
	s.tasks.bgTaskLastActivityAt = nil
	s.tasks.bgTaskExtendedUntil = time.Time{}
	s.tasks.monitorCallIDs = nil
	s.tasks.monitorTasks = nil
	s.tasks.scheduledWakeups = nil
	s.stopBgWatchdogLocked()
	s.turn.pendingSteers = nil
	s.turn.announcedLimits = nil
	s.turn.rejectedRateLimits = nil
	s.stream.streamBlocks = nil
	s.stopRetryBudgetTimerLocked()
	s.stopUnansweredTimerLocked()
	tails := s.detachAllTaskTailsLocked()
	s.stream.streamedThinking = false
	s.stream.streamedText = false
	s.usage.curMsgID = ""
	s.usage.curMsgStepCounted = false
	s.usage.curMsgUsage = nil
	s.usage.lastStepUsage = nil
	s.usage.turnStepCum = agentproto.TokenUsageSnapshot{}
	s.usage.compactionTokens = 0
	s.usage.hasCompactionTokens = false
	s.usage.stepStartedAt = time.Time{}
	s.usage.stepMeasured = false
	s.usage.turnMeasuredSteps = 0
	s.mu.Unlock()

	stopForkedSkillPollers(pollers)
	drainDetachedTaskTails(tails)
	if preInitFailure && nativeID != "" && s.driver != nil {
		s.driver.clearUnconfirmedClaudeThread(s.sessionID, nativeID)
		nativeID = ""
	}
	s.finalizeRunningSubagentsOnExit(nativeID, closed || idleExited)

	if hadBgTasks && activeTurn == "" {
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
		if !closed && !idleExited {
			s.emitEvent(agentproto.SessionEvent{
				Type:      "warning",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				Text:      "Claude Code exited unexpectedly while background tasks were running; those background tasks were terminated.",
			})
		}
	}

	if activeTurn != "" {
		s.flushOpenStreamItemWithStatus(nativeID, activeTurn, "interrupted")
		status := "failed"
		errMsg := ""
		if retryErr != "" {
			errMsg = retryErr
		} else if exitErr != nil {
			errMsg = exitErr.Error()
		}
		if closed || idleExited {
			status = "interrupted"
			errMsg = ""
		}
		s.emitLeftoverInFlightToolResults(nativeID, activeTurn, status, leftoverTools)
		s.emitEvent(agentproto.SessionEvent{
			Type:          "turn_completed",
			SessionID:     s.sessionID,
			ThreadID:      nativeID,
			TurnID:        activeTurn,
			Status:        status,
			Error:         errMsg,
			PromptDropped: preInitFailure,
		})
		if activeDone != nil {
			close(activeDone)
		}
	}
	if len(unreadSteers) > 0 {
		if closed || idleExited {
			var texts []string
			for _, st := range s.withoutNotices(unreadSteers) {
				if p := strings.TrimSpace(st.req.Prompt); p != "" {
					texts = append(texts, p)
				}
			}
			if len(texts) > 0 {
				s.emitEvent(agentproto.SessionEvent{
					Type:      "warning",
					SessionID: s.sessionID,
					ThreadID:  nativeID,
					TurnID:    activeTurn,
					Text:      "Claude stopped before reading your steered message: " + strings.Join(texts, " / "),
				})
			}
		} else if s.driver.onUnreadSteer != nil {
			for _, st := range unreadSteers {
				s.driver.onUnreadSteer(s.sessionID, st.req)
			}
		}
	}
}
