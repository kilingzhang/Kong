//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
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
			var ctxWin *int64
			if stats.ContextUsage.ContextWindow > 0 {
				w := stats.ContextUsage.ContextWindow
				ctxWin = &w
			} else if s.driver != nil {
				if w := s.driver.lookupContextWindow(curModel); w > 0 {
					w2 := w
					ctxWin = &w2
				}
			}
			s.emitEvent(agentproto.SessionEvent{
				Type:      "token_usage_updated",
				SessionID: s.sessionID,
				ThreadID:  nativeID,
				TurnID:    turnID,
				Status:    agentsvc.TokenUsageStatusStepSync,
				TokenUsage: &agentproto.TokenUsageSnapshot{
					TotalTokens:           cum.TotalTokens,
					InputTokens:           cum.InputTokens,
					CachedInputTokens:     cum.CachedInputTokens,
					OutputTokens:          cum.OutputTokens,
					ReasoningOutputTokens: cum.ReasoningOutputTokens,
					LastTurnTotalTokens:   *stats.ContextUsage.Tokens,
					ModelContextWindow:    ctxWin,
				},
			})
		}
	}
	return nil
}

func (s *Session) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *Session) armIdleTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleTimerLocked()
	if !s.alive || s.activeTurnID != "" || s.client == nil || s.driver == nil || s.driver.idleTimeout <= 0 {
		return
	}
	s.idleTimer = time.AfterFunc(s.driver.idleTimeout, s.onIdleTimeout)
}

func (s *Session) armIdleTimerAfter(delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopIdleTimerLocked()
	if !s.alive || s.activeTurnID != "" || s.client == nil || s.driver == nil {
		return
	}
	if delay <= 0 {
		delay = s.driver.idleTimeout
	}
	s.idleTimer = time.AfterFunc(delay, s.onIdleTimeout)
}

func (s *Session) onIdleTimeout() {
	s.mu.Lock()
	if !s.alive || s.activeTurnID != "" || s.client == nil {
		s.idleTimer = nil
		s.mu.Unlock()
		return
	}
	if len(s.outlivingTools) > 0 || len(s.inFlightTools) > 0 {
		s.mu.Unlock()
		s.armIdleTimer()
		return
	}
	guard := s.delegatedTaskWillWake
	client := s.client
	s.mu.Unlock()

	// Match T3 Code ProviderSessionManager's delegatedTaskWillWake guard.
	if guard != nil && guard() {
		s.armIdleTimer()
		return
	}
	if client != nil && client.PID() > 0 {
		switch s.unmanagedServiceState(client.PID()) {
		case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
			s.setServicePinned(true)
			s.armIdleTimerAfter(30 * time.Second)
			return
		default:
			s.setServicePinned(false)
		}
	}
	_ = s.Close()
}

func (s *Session) unmanagedServiceState(rootPID int) agentsvc.ServiceProbeState {
	if rootPID <= 1 {
		return agentsvc.ServiceProbeNone
	}
	if s != nil && s.driver != nil && s.driver.serviceProbe != nil {
		return s.driver.serviceProbe(rootPID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return agentsvc.ProbeProviderService(ctx, rootPID)
}

// OwnsProviderService reports whether the live Pi process still owns a user
// listener, so provider switches and context clears cannot kill it.
func (s *Session) OwnsProviderService() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil || client.PID() <= 1 {
		return false
	}
	switch s.unmanagedServiceState(client.PID()) {
	case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
		s.setServicePinned(true)
		return true
	default:
		s.setServicePinned(false)
		return false
	}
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
	if s.driver == nil || s.driver.svc == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	_, _, _ = s.driver.svc.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.PinnedByService == pinned {
			return false
		}
		st.PinnedByService = pinned
		return true
	})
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
