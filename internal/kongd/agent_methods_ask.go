//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchAgentAskMethod serves the person's side of asking
// (docs/specs/hive.md 5): Have another agent check.
func (s *Server) dispatchAgentAskMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.check":
		var in struct {
			SessionID string `json:"session_id"`
			Agent     string `json:"agent"` // empty: the verifier, on another engine when there is one
			Model     string `json:"model"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		var choice *agentproto.ExecutionProfile
		if strings.TrimSpace(in.Agent) != "" {
			sel := agentproto.NewUserSelectionProfile(in.Agent, in.Model, "", "")
			choice = &sel
		}
		checker, err := s.agent.CheckReply(ctx, in.SessionID, choice)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"session": checker})
	}
	return nil, errAgentMethodUnhandled
}
