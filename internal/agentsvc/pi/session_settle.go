//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

func (s *Session) clearPendingEndLocked(clearTurnErr bool) {
	if clearTurnErr {
		s.activeTurnErr = ""
	}
	s.pendingEndTurnID = ""
	s.pendingEndStatus = ""
	s.pendingEndErr = ""
	s.pendingEndGen++
}

func (s *Session) handlePiAutoRetryEnd(raw json.RawMessage, turnID string, aborted bool) {
	var ev struct {
		Success    bool   `json:"success"`
		FinalError string `json:"finalError"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	if ev.Success {
		s.mu.Lock()
		s.clearPendingEndLocked(true)
		s.mu.Unlock()
		return
	}
	errMsg := strings.TrimSpace(ev.FinalError)
	s.mu.Lock()
	if errMsg == "" {
		errMsg = strings.TrimSpace(s.activeTurnErr)
	}
	if errMsg == "" {
		errMsg = "pi auto-retry failed"
	}
	s.activeTurnErr = errMsg
	status := "failed"
	if aborted {
		status = "interrupted"
		errMsg = ""
	}
	if s.activeTurnID == turnID && turnID != "" {
		s.pendingEndTurnID = turnID
		s.pendingEndStatus = status
		s.pendingEndErr = errMsg
		s.pendingEndGen++
		gen := s.pendingEndGen
		s.mu.Unlock()
		s.scheduleSettleCheck(turnID, gen)
		return
	}
	s.mu.Unlock()
}

func (s *Session) handlePiCompactionEnd(raw json.RawMessage, turnID string, aborted bool) {
	var ev struct {
		WillRetry bool `json:"willRetry"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	if ev.WillRetry {
		s.mu.Lock()
		s.clearPendingEndLocked(false)
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	if s.activeTurnID == turnID && turnID != "" && s.pendingEndTurnID == "" {
		status, errMsg := s.resolvePendingEndOutcomeLocked("", aborted)
		s.pendingEndTurnID = turnID
		s.pendingEndStatus = status
		s.pendingEndErr = errMsg
		s.pendingEndGen++
		gen := s.pendingEndGen
		s.mu.Unlock()
		s.scheduleSettleCheck(turnID, gen)
		return
	}
	s.mu.Unlock()
}

func (s *Session) handlePiAgentEnd(raw json.RawMessage, turnID string, aborted bool) {
	var ev struct {
		Error     string            `json:"error"`
		WillRetry *bool             `json:"willRetry"`
		Messages  []json.RawMessage `json:"messages"`
	}
	_ = json.Unmarshal(raw, &ev)
	if ev.WillRetry != nil && *ev.WillRetry {
		// Pi keeps _isAgentRunActive true and will emit auto_retry_start / agent_start next.
		s.mu.Lock()
		s.clearPendingEndLocked(true)
		s.mu.Unlock()
		return
	}
	fallbackErr := strings.TrimSpace(ev.Error)
	if fallbackErr == "" {
		fallbackErr = extractPiMessagesError(ev.Messages)
	}
	s.mu.Lock()
	status, turnErr := s.resolvePendingEndOutcomeLocked(fallbackErr, aborted)
	if ev.WillRetry == nil {
		s.mu.Unlock()
		s.finishActiveTurn(status, turnErr)
		return
	}
	s.pendingEndTurnID = turnID
	s.pendingEndStatus = status
	s.pendingEndErr = turnErr
	s.pendingEndGen++
	gen := s.pendingEndGen
	s.mu.Unlock()
	s.scheduleSettleCheck(turnID, gen)
}

func (s *Session) handlePiAgentSettled(raw json.RawMessage, aborted bool) {
	var ev struct {
		Aborted bool `json:"aborted"`
	}
	_ = json.Unmarshal(raw, &ev)
	s.mu.Lock()
	if s.activeTurnID == "" {
		s.mu.Unlock()
		return
	}
	effectiveAborted := aborted || ev.Aborted
	status := s.pendingEndStatus
	turnErr := s.pendingEndErr
	if status == "" || effectiveAborted {
		status, turnErr = s.resolvePendingEndOutcomeLocked(turnErr, effectiveAborted)
	}
	s.mu.Unlock()
	s.finishActiveTurn(status, turnErr)
}

func (s *Session) resolvePendingEndOutcomeLocked(fallbackErr string, aborted bool) (string, string) {
	if aborted {
		return "interrupted", ""
	}
	turnErr := strings.TrimSpace(s.activeTurnErr)
	if turnErr == "" {
		turnErr = strings.TrimSpace(fallbackErr)
	}
	if turnErr != "" {
		return "failed", turnErr
	}
	return "completed", ""
}

func (s *Session) scheduleSettleCheck(turnID string, gen uint64) {
	if turnID == "" {
		return
	}
	delay := 50 * time.Millisecond
	if s.driver != nil && s.driver.settleCheckInterval > 0 {
		delay = s.driver.settleCheckInterval
	}
	time.AfterFunc(delay, func() {
		s.runSettleCheck(turnID, gen)
	})
}

func (s *Session) runSettleCheck(turnID string, gen uint64) {
	s.mu.Lock()
	if !s.alive || s.client == nil || s.activeTurnID != turnID || s.pendingEndTurnID != turnID || s.pendingEndGen != gen {
		s.mu.Unlock()
		return
	}
	client := s.client
	status := s.pendingEndStatus
	turnErr := s.pendingEndErr
	aborted := s.activeAborted
	s.mu.Unlock()

	rpcCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	resp, err := client.Call(rpcCtx, "get_state", nil)
	cancel()
	if err == nil && resp.Success && len(resp.Data) > 0 {
		var st piStateData
		if json.Unmarshal(resp.Data, &st) == nil && (st.IsStreaming || st.IsCompacting) {
			recheck := 250 * time.Millisecond
			if s.driver != nil && s.driver.settleCheckInterval > 0 {
				recheck = s.driver.settleCheckInterval
			}
			time.AfterFunc(recheck, func() {
				s.runSettleCheck(turnID, gen)
			})
			return
		}
	}

	s.mu.Lock()
	if !s.alive || s.activeTurnID != turnID || s.pendingEndTurnID != turnID || s.pendingEndGen != gen {
		s.mu.Unlock()
		return
	}
	if aborted {
		status = "interrupted"
		turnErr = ""
	}
	s.mu.Unlock()
	s.finishActiveTurn(status, turnErr)
}

func (s *Session) recordPiMessageErrorState(raw json.RawMessage) {
	var ev struct {
		Message *struct {
			Role         string `json:"role"`
			StopReason   string `json:"stopReason"`
			ErrorMessage string `json:"errorMessage"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Message == nil {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(ev.Message.Role), "assistant") {
		return
	}
	stopReason := strings.ToLower(strings.TrimSpace(ev.Message.StopReason))
	if stopReason == "error" {
		if msg := strings.TrimSpace(ev.Message.ErrorMessage); msg != "" {
			s.mu.Lock()
			s.activeTurnErr = msg
			s.mu.Unlock()
		}
		return
	}
	if stopReason != "" {
		s.mu.Lock()
		s.activeTurnErr = ""
		s.mu.Unlock()
	}
}

func extractPiErrorMessage(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		ErrorMessage string `json:"errorMessage"`
		Error        string `json:"error"`
		Message      string `json:"message"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		for _, candidate := range []string{obj.ErrorMessage, obj.Error, obj.Message} {
			if c := strings.TrimSpace(candidate); c != "" {
				return c
			}
		}
	}
	return ""
}

func extractPiMessagesError(messages []json.RawMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		var msg struct {
			Role         string `json:"role"`
			StopReason   string `json:"stopReason"`
			ErrorMessage string `json:"errorMessage"`
		}
		if json.Unmarshal(messages[i], &msg) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(msg.StopReason), "error") {
			return strings.TrimSpace(msg.ErrorMessage)
		}
		return ""
	}
	return ""
}
