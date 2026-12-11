//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func (s *Server) handleAgentSessionSearch(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	var in agentproto.SessionSearchInput
	if len(payload) > 0 && string(payload) != "null" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	result, err := s.agent.SearchSessions(ctx, in)
	if err != nil {
		return nil, mapAgentError(err)
	}
	return marshalResp(result)
}
