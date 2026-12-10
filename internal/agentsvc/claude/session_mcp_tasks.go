//go:build !ios && !android

package claude

import (
	"context"
	"errors"
	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"sync"
	"time"
)

// checkExternalMCPAuthAsync inspects external MCP servers (skipping claude.ai connectors),
// keeping checkMCPSignIns armed while any server stays `pending`, and emitting a one-time
// `mcp_auth_required` event per server reporting `needs-auth`.
func (s *Session) checkExternalMCPAuthAsync(proc *claudeSDK.Session) {
	if proc == nil || !proc.Alive() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	servers, err := proc.MCPServerStatus(ctx)
	if err != nil || len(servers) == 0 {
		return
	}
	s.mu.Lock()
	nativeID := s.nativeThreadID
	instID := s.providerInstanceID
	scopeKey := nativeID
	if scopeKey == "" {
		scopeKey = s.sessionID
	}
	anyPending := false
	var toNotify []string
	var toClear []string
	for _, srv := range servers {
		if !protocol.IsExternalMCPAuthCandidate(srv.Name, srv.Scope) {
			continue
		}
		name := strings.TrimSpace(srv.Name)
		st := strings.ToLower(strings.TrimSpace(srv.Status))
		if st == "pending" {
			anyPending = true
		}
		if st == "connected" && name != "" {
			toClear = append(toClear, name)
		}
		if st == "needs-auth" && name != "" {
			toNotify = append(toNotify, name)
		}
	}
	s.mcp.checkMCPSignIns = anyPending
	s.mu.Unlock()
	if s.driver != nil {
		for _, name := range toClear {
			s.driver.clearMCPAuthAnnounced(instID, scopeKey, name)
		}
	}
	for _, name := range toNotify {
		if s.driver != nil && !s.driver.markMCPAuthAnnounced(instID, scopeKey, name) {
			continue
		}
		s.emitEvent(agentproto.SessionEvent{
			Type:      "mcp_auth_required",
			SessionID: s.sessionID,
			ThreadID:  nativeID,
			Text:      name,
		})
	}
}

func (s *Session) runningBackgroundTaskCountLocked() int {
	return len(s.tasks.activeBgTasks)
}

// noteSubagentOwnedTaskLocked records a background task that a subagent launched, as shown
// by its `task_started` frame or by the parent named on its `background_tasks_changed` entry.
// Claude Code delivers that task's notice to the subagent, so the task never wakes the main
// thread (T3 Code #50390).
func (s *Session) noteSubagentOwnedTaskLocked(taskID, parentTaskID string, owned bool) {
	id := strings.TrimSpace(taskID)
	if id == "" || (!owned && strings.TrimSpace(parentTaskID) == "") {
		return
	}
	if s.tasks.subagentOwnedTasks == nil {
		s.tasks.subagentOwnedTasks = make(map[string]bool)
	}
	s.tasks.subagentOwnedTasks[id] = true
}

// RunningBackgroundTaskCount reports how many genuinely backgrounded commands, subagents,
// monitors, or scheduled wakeups are currently tracked on this Claude process.
func (s *Session) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runningBackgroundTaskCountLocked()
}

// HasRunningBackgroundTasks reports whether this Claude process currently has background
// agents or shell tasks running that would be terminated by a process restart.
func (s *Session) HasRunningBackgroundTasks() bool {
	return s.RunningBackgroundTaskCount() > 0
}

// StopTask sends a `stop_task` control request to cancel a single background task or subagent
// without interrupting the rest of the Claude session, awaiting task_notification confirmation
// up to 2s.
func (s *Session) StopTask(ctx context.Context, taskID string) error {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return errors.New("task_id is required")
	}
	s.mu.Lock()
	proc := s.proc
	nativeID := s.nativeThreadID
	if proc == nil || !proc.Alive() {
		s.mu.Unlock()
		return errors.New("claude session is not running")
	}
	// Resolve tool_use_id -> real task_id when invoked from a UI step/subagent row.
	if mapped := strings.TrimSpace(s.tasks.toolUseToTaskID[tid]); mapped != "" {
		tid = mapped
	} else {
		for knownTaskID, knownToolUseID := range s.tasks.inFlightSubagents {
			if knownToolUseID == tid {
				tid = knownTaskID
				break
			}
		}
	}
	waiter := make(chan struct{})
	if s.tasks.stopTaskWaiters == nil {
		s.tasks.stopTaskWaiters = make(map[string]chan struct{})
	}
	s.tasks.stopTaskWaiters[tid] = waiter
	if sub := s.tasks.subagents[tid]; sub != nil {
		sub.stopRequestedAtMs = time.Now().UnixMilli()
	}
	s.mu.Unlock()

	ctlCtx, cancel := context.WithTimeout(ctx, protocol.DefaultControlTimeout)
	defer cancel()
	if err := proc.StopTask(ctlCtx, tid); err != nil {
		s.mu.Lock()
		if s.tasks.stopTaskWaiters[tid] == waiter {
			delete(s.tasks.stopTaskWaiters, tid)
		}
		if sub := s.tasks.subagents[tid]; sub != nil {
			sub.stopRequestedAtMs = 0
		}
		s.mu.Unlock()
		return err
	}
	select {
	case <-waiter:
		return nil
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	s.stopTaskTail("task:" + tid)
	s.mu.Lock()
	if s.tasks.stopTaskWaiters[tid] == waiter {
		delete(s.tasks.stopTaskWaiters, tid)
	}
	prevBgCount := s.runningBackgroundTaskCountLocked()
	delete(s.tasks.activeBgTasks, tid)
	delete(s.tasks.inFlightSubagents, tid)
	for tuID, mappedTaskID := range s.tasks.toolUseToTaskID {
		if mappedTaskID == tid {
			delete(s.tasks.toolUseToTaskID, tuID)
		}
	}
	delete(s.tasks.monitorTasks, tid)
	delete(s.tasks.scheduledWakeups, tid)
	s.pruneBgTaskTimestampsLocked()
	if s.turn.activeTurnID == "" {
		s.rearmBgWatchdogLocked(time.Now())
	}
	nextBgCount := s.runningBackgroundTaskCountLocked()
	hasActiveSub := s.tasks.subagents[tid] != nil && agentproto.IsSubagentActiveStatus(s.tasks.subagents[tid].status)
	s.mu.Unlock()
	if hasActiveSub {
		s.onClaudeTaskNotificationSubagent(claudeTaskNotificationInput{
			TaskID:    tid,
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
	return nil
}

func (s *Session) stopAllBackgroundTasks(ctx context.Context) error {
	s.mu.Lock()
	proc := s.proc
	nativeID := s.nativeThreadID
	var taskIDs []string
	if len(s.tasks.activeBgTasks) > 0 {
		taskIDs = make([]string, 0, len(s.tasks.activeBgTasks))
		for tid := range s.tasks.activeBgTasks {
			if strings.TrimSpace(tid) != "" {
				taskIDs = append(taskIDs, tid)
			}
		}
	}
	if len(taskIDs) == 0 {
		s.mu.Unlock()
		return nil
	}
	if proc == nil || !proc.Alive() {
		tails := s.clearBackgroundTasksLocked()
		s.mu.Unlock()
		drainDetachedTaskTails(tails)
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
		return nil
	}
	s.mu.Unlock()

	var (
		wg      sync.WaitGroup
		errMu   sync.Mutex
		stopErr error
	)
	for _, tid := range taskIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if err := s.StopTask(ctx, id); err != nil {
				errMu.Lock()
				if stopErr == nil {
					stopErr = err
				}
				errMu.Unlock()
			}
		}(tid)
	}
	wg.Wait()
	if stopErr == nil {
		return nil
	}
	if proc.PID() > 0 {
		switch s.unmanagedServiceState(proc.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			return stopErr
		}
	}

	s.mu.Lock()
	if s.proc == proc && s.turn.activeTurnID == "" {
		s.stopIdleTimerLocked()
		s.proc = nil
		s.procState.idleExited = true
		s.procState.idlePinStartedAt = time.Time{}
		tails := s.clearBackgroundTasksLocked()
		s.mu.Unlock()
		_ = proc.Close()
		drainDetachedTaskTails(tails)
		s.emitEvent(agentproto.SessionEvent{
			Type:                "background_tasks_changed",
			SessionID:           s.sessionID,
			ThreadID:            nativeID,
			BackgroundTaskCount: 0,
		})
		return nil
	}
	s.mu.Unlock()
	return stopErr
}

func (s *Session) clearBackgroundTasksLocked() []*activeTaskTail {
	s.tasks.activeBgTasks = nil
	s.tasks.subagentOwnedTasks = nil
	s.tasks.bgTaskStartedAt = nil
	s.tasks.bgTaskLastActivityAt = nil
	s.tasks.bgTaskExtendedUntil = time.Time{}
	s.tasks.monitorTasks = nil
	s.tasks.scheduledWakeups = nil
	s.tasks.inFlightSubagents = nil
	s.tasks.toolUseToTaskID = nil
	s.stopBgWatchdogLocked()
	s.clearPendingWakeupLocked()
	return s.detachAllTaskTailsLocked()
}

// AuthenticateMCPServer starts OAuth sign-in for an external MCP server configured in Claude Code.
func (s *Session) AuthenticateMCPServer(ctx context.Context, serverName string) (authURL string, err error) {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return "", errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, protocol.DefaultControlTimeout)
	defer cancel()
	return proc.AuthenticateMCPServer(ctlCtx, serverName)
}

// ReconnectMCPServer asks Claude Code to reconnect an external MCP server.
func (s *Session) ReconnectMCPServer(ctx context.Context, serverName string) error {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if proc == nil || !proc.Alive() {
		return errors.New("claude session is not running")
	}
	ctlCtx, cancel := context.WithTimeout(ctx, protocol.DefaultControlTimeout)
	defer cancel()
	return proc.ReconnectMCPServer(ctlCtx, serverName)
}

// SubmitMCPOAuthCallback validates the pasted OAuth callback URL, skips if already connected,
// forwards the callback URL to Claude Code, and explicitly reconnects the MCP server.
func (s *Session) SubmitMCPOAuthCallback(ctx context.Context, serverName, callbackURL string) error {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	ctlCtx, cancel := context.WithTimeout(ctx, protocol.DefaultControlTimeout)
	defer cancel()
	return proc.SubmitMCPOAuthCallback(ctlCtx, serverName, callbackURL)
}
