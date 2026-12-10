//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"time"
)

// InterruptTurn sends Pi's `abort` RPC command to stop the active generation/tool execution.
func (s *Session) InterruptTurn(ctx context.Context, _ string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	client := s.client
	alive := s.alive
	s.activeAborted = true
	s.mu.Unlock()

	if !alive || client == nil {
		return nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := client.Call(rpcCtx, "abort", nil)
	return err
}

// Compact triggers native Pi RPC context compaction (`{"type":"compact"}`)
// and refreshes bare context occupancy from `get_session_stats` when available.
func (s *Session) Compact(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	alive := s.alive
	client := s.client
	s.mu.Unlock()
	if !alive || client == nil {
		return errors.New("pi session is not alive")
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if _, err := client.Call(rpcCtx, "compact", nil); err != nil {
		return err
	}

	statsCtx, statsCancel := context.WithTimeout(ctx, 2*time.Second)
	defer statsCancel()
	resp, statsErr := client.Call(statsCtx, "get_session_stats", nil)
	if statsErr == nil && resp.Success && len(resp.Data) > 0 {
		var stats struct {
			ContextUsage *struct {
				Tokens        *int64 `json:"tokens"`
				ContextWindow int64  `json:"contextWindow"`
			} `json:"contextUsage"`
		}
		if json.Unmarshal(resp.Data, &stats) == nil && stats.ContextUsage != nil && stats.ContextUsage.Tokens != nil && *stats.ContextUsage.Tokens >= 0 {
			s.mu.Lock()
			cum := s.cumUsage
			curModel := s.model
			nativeID := s.nativeThreadID
			turnID := s.activeTurnID
			s.mu.Unlock()
			var driverWin int64
			if s.driver != nil {
				driverWin = s.driver.lookupContextWindow(curModel)
			}
			agentsvc.EmitTokenUsage(s.emitEvent, s.emitStep, agentsvc.TokenUsageEmitInput{
				SessionID: s.sessionID,
				NativeID:  nativeID,
				TurnID:    turnID,
				Status:    agentsvc.TokenUsageStatusStepSync,
				Usage: &agentproto.TokenUsageSnapshot{
					TotalTokens:           cum.TotalTokens,
					InputTokens:           cum.InputTokens,
					CachedInputTokens:     cum.CachedInputTokens,
					OutputTokens:          cum.OutputTokens,
					ReasoningOutputTokens: cum.ReasoningOutputTokens,
					LastTurnTotalTokens:   *stats.ContextUsage.Tokens,
					ModelContextWindow:    agentsvc.ResolveContextWindowPtr(stats.ContextUsage.ContextWindow, driverWin),
				},
			})
		}
	}
	return nil
}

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
		CanArm:                s.canArmIdle,
		HasProcessBoundWork:   func() bool { return s.RunningBackgroundTaskCount() > 0 },
		DelegatedTaskWillWake: s.delegatedTaskWillWake,
		PID:                   s.liveClientPID,
		ServiceProbe:          probeFn,
		OnServicePinned:       s.setServicePinned,
		OnIdleClose:           s.closeIfStillIdle,
	})
}

func (s *Session) idleReaper() *agentsvc.IdleServiceReaper {
	if s.idle == nil {
		s.idle = s.newIdleReaper()
	}
	return s.idle
}

func (s *Session) canArmIdleLocked() bool {
	return s.alive && s.activeTurnID == "" && s.client != nil && s.driver != nil
}

func (s *Session) canArmIdle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canArmIdleLocked()
}

func (s *Session) liveClientPID() int {
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil {
		return 0
	}
	return client.PID()
}

func (s *Session) closeIfStillIdle() {
	s.mu.Lock()
	if !s.canArmIdleLocked() || len(s.outlivingTools) > 0 {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	_ = s.Close()
}

func (s *Session) stopIdleTimerLocked() {
	if s.idle != nil {
		s.idle.Stop()
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	reaper := s.idleReaper()
	canArm := s.canArmIdleLocked()
	s.mu.Unlock()
	if !canArm {
		reaper.Stop()
		return
	}
	reaper.Arm()
}

// OwnsProviderService reports whether the live Pi process still owns a user
// listener, so provider switches and context clears cannot kill it.
func (s *Session) OwnsProviderService() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	reaper := s.idleReaper()
	s.mu.Unlock()
	return reaper.OwnsService()
}

func (s *Session) setServicePinned(pinned bool) {
	s.mu.Lock()
	if pinned && !s.alive {
		s.mu.Unlock()
		return
	}
	if s.servicePinned == pinned {
		s.mu.Unlock()
		return
	}
	s.servicePinned = pinned
	sessionID := s.sessionID
	s.mu.Unlock()
	if s.driver != nil {
		agentsvc.SetSessionServicePinned(s.driver.svc, sessionID, pinned)
	}
}

// ForkSession returns ErrUnsupportedCapability so Kong falls back to portable history handoff.
func (s *Session) ForkSession(_ context.Context, _ agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}

// RunningBackgroundTaskCount reports tools that outlived their turn and are
// still executing in the live Pi process.
func (s *Session) RunningBackgroundTaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.alive {
		return 0
	}
	return len(s.outlivingTools)
}

// Close terminates the underlying `pi --mode rpc` subprocess.
func (s *Session) Close() error {
	s.mu.Lock()
	wasAlive := s.alive
	s.alive = false
	s.stopIdleTimerLocked()
	client := s.client
	s.mu.Unlock()

	s.setServicePinned(false)
	if s.driver != nil {
		s.driver.mu.Lock()
		delete(s.driver.sessions, s)
		s.driver.mu.Unlock()
	}
	if !wasAlive || client == nil {
		return nil
	}
	return client.Close()
}

func (s *Session) handleDisconnected(err error) {
	s.mu.Lock()
	s.alive = false
	s.stopIdleTimerLocked()
	activeID := s.activeTurnID
	aborted := s.activeAborted
	s.mu.Unlock()
	s.setServicePinned(false)
	if activeID != "" {
		status := "failed"
		errText := "pi process exited unexpectedly"
		if aborted {
			status = "interrupted"
			errText = ""
		} else if err != nil {
			errText = err.Error()
		}
		s.finishActiveTurn(status, errText)
		return
	}
	s.failOutlivingTools("failed", "Pi stopped before the tool completed.")
}
