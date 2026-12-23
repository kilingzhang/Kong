//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"time"
)

// providerTurnStartTimeout bounds how long a provider may take to accept a turn.
// It covers a cold provider process start plus the provider's own start RPC.
const providerTurnStartTimeout = 60 * time.Second

// errProviderTurnStartTimeout is recorded on the session when a provider never accepts a turn.
var errProviderTurnStartTimeout = errors.New("The agent did not start working on the message within a minute. Send it again.")

// startProviderTurnBounded runs ps.StartTurn but stops waiting after the start
// timeout, so a provider that never answers cannot leave the session running
// with no turn. A turn the provider starts after the timeout is interrupted,
// because the caller has already told the user to send the message again.
func (s *Service) startProviderTurnBounded(ctx context.Context, sessionID string, ps ProviderSession, req ProviderTurnRequest) (string, error) {
	type startResult struct {
		turnID string
		err    error
	}
	done := make(chan startResult, 1)
	req.SessionID = firstNonEmptyString(req.SessionID, sessionID)
	req = s.givenTurn(req)
	go func() {
		// The provider turn continues after this request returns, so its
		// lifetime must not be tied to the request context. Interrupting the
		// turn is handled explicitly through InterruptTurn.
		turnID, err := ps.StartTurn(context.WithoutCancel(ctx), req)
		done <- startResult{turnID: turnID, err: err}
	}()
	timeout := s.turnRT.startTimeout
	if timeout <= 0 {
		timeout = providerTurnStartTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.turnID, r.err
	case <-timer.C:
	}
	startedWaiting := time.Now().Add(-timeout)
	s.diagEvent("agent", "turn.start_timeout", map[string]any{
		"session_id": sessionID,
		"driver":     req.Profile.Driver,
		"timeout_ms": timeout.Milliseconds(),
	})
	go func() {
		r := <-done
		fields := map[string]any{
			"session_id": sessionID,
			"driver":     req.Profile.Driver,
			"elapsed_ms": time.Since(startedWaiting).Milliseconds(),
			"turn_id":    r.turnID,
		}
		if r.err != nil {
			fields["error"] = r.err.Error()
		}
		s.diagEvent("agent", "turn.start_late_result", fields)
		if r.err != nil || r.turnID == "" {
			return
		}
		intCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = ps.InterruptTurn(intCtx, r.turnID)
	}()
	return "", errProviderTurnStartTimeout
}
