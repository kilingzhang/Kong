//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentproto"
	"time"
)

// claudeOutOfTurnWakeupGrace bridges the brief handoff between a background task
// completing (task_notification / background_tasks_changed dropping active count to 0)
// and Claude Code's persistent stream-json process waking up to report back.
var claudeOutOfTurnWakeupGrace = 15 * time.Second

func (s *Session) hasPendingWakeupLocked(now time.Time) bool {
	return !s.tasks.pendingWakeupUntil.IsZero() && now.Before(s.tasks.pendingWakeupUntil)
}

// HasPendingBackgroundWakeup reports whether this Claude session recently finished a
// background task while idle and is within the grace window awaiting Claude's wakeup turn.
func (s *Session) HasPendingBackgroundWakeup() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.turn.activeTurnID == "" && s.hasPendingWakeupLocked(time.Now())
}

func (s *Session) clearPendingWakeupLocked() bool {
	wasArmed := !s.tasks.pendingWakeupUntil.IsZero() || s.tasks.pendingWakeupTimer != nil
	if s.tasks.pendingWakeupTimer != nil {
		s.tasks.pendingWakeupTimer.Stop()
		s.tasks.pendingWakeupTimer = nil
	}
	s.tasks.pendingWakeupUntil = time.Time{}
	if wasArmed {
		s.tasks.pendingWakeupGen++
	}
	return wasArmed
}

func (s *Session) armPendingWakeupLocked() bool {
	if s.closed || s.turn.activeTurnID != "" || claudeOutOfTurnWakeupGrace <= 0 {
		return false
	}
	if s.tasks.pendingWakeupTimer != nil {
		s.tasks.pendingWakeupTimer.Stop()
		s.tasks.pendingWakeupTimer = nil
	}
	s.tasks.pendingWakeupGen++
	gen := s.tasks.pendingWakeupGen
	grace := claudeOutOfTurnWakeupGrace
	s.tasks.pendingWakeupUntil = time.Now().Add(grace)
	s.tasks.pendingWakeupTimer = time.AfterFunc(grace, func() {
		s.onPendingWakeupExpired(gen)
	})
	return true
}

func (s *Session) onPendingWakeupExpired(gen uint64) {
	s.mu.Lock()
	if s.closed || s.tasks.pendingWakeupGen != gen {
		s.mu.Unlock()
		return
	}
	s.tasks.pendingWakeupTimer = nil
	s.tasks.pendingWakeupUntil = time.Time{}
	activeTurn := s.turn.activeTurnID
	nativeID := s.nativeThreadID
	bgCount := s.runningBackgroundTaskCountLocked()
	s.mu.Unlock()

	if activeTurn == "" {
		s.emitEvent(agentproto.SessionEvent{
			Type:                    "background_tasks_changed",
			SessionID:               s.sessionID,
			ThreadID:                nativeID,
			BackgroundTaskCount:     bgCount,
			BackgroundWakeupPending: false,
		})
		s.armIdleTimer()
	}
}

// ensureAutonomousTurn opens a tracked active turn when the persistent Claude CLI process
// wakes up on its own after a previous turn settled (for example after a background bash
// command, background subagent, monitor, or scheduled wakeup finishes). Emits turn_started
// synchronously before any frames for the wakeup turn are processed.
func (s *Session) ensureAutonomousTurn() (turnID, nativeID string) {
	s.mu.Lock()
	if s.closed {
		nativeID = s.nativeThreadID
		s.mu.Unlock()
		return "", nativeID
	}
	if s.turn.activeTurnID != "" {
		turnID = s.turn.activeTurnID
		nativeID = s.nativeThreadID
		s.mu.Unlock()
		return turnID, nativeID
	}
	var tails []*activeTaskTail
	turnID, nativeID, _, tails, _ = s.resetClaudeTurnStateLocked("")
	s.turn.activePromptUUID = ""
	s.turn.turnPromptUUIDs = nil
	pendingSel := s.procState.pendingSelection
	s.procState.pendingSelection = nil
	proc := s.proc
	s.mu.Unlock()

	if pendingSel != nil {
		go s.applyPendingSelectionBeforeWake(*pendingSel)
	}
	drainDetachedTaskTails(tails)
	if proc != nil && proc.PID() > 0 {
		s.driver.descendantTracker().MarkWorking(proc.PID())
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	return turnID, nativeID
}

func (s *Session) applyPendingSelectionBeforeWake(sel agentproto.ExecutionProfile) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.SwitchSelectionInSession(ctx, sel.Model, sel.Effort, sel.ServiceTier, sel.ContextWindow, sel.AlwaysThinking, sel.Ultracode)
}
