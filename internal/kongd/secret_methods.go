//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchBotSecretMethod saves and removes the API keys this computer's bots
// use in commands. No answer ever has a value in it. ok is false for another
// method.
func (s *Server) dispatchBotSecretMethod(ctx context.Context, method string, payload json.RawMessage) (out json.RawMessage, apiErr *kongproto.APIError, ok bool) {
	switch method {
	case "agent.bots.secrets.remove":
		out, apiErr = quietCall(payload, func(in agentproto.BotSecretNameInput) (map[string]bool, error) {
			return map[string]bool{"ok": true}, s.agent.RemoveBotSecret(in.Name)
		})
	case "agent.bots.secrets.save":
		out, apiErr = quietCall(payload, func(in agentproto.BotSecretSaveInput) (agentproto.BotSecret, error) {
			return s.agent.SaveBotSecret(ctx, in)
		})
	default:
		return nil, nil, false
	}
	return out, apiErr, true
}

// quietCall runs a method whose input may hold what the user typed into a
// page or a key, so no error quotes it.
func quietCall[In, Out any](payload json.RawMessage, fn func(In) (Out, error)) (json.RawMessage, *kongproto.APIError) {
	var in In
	if json.Unmarshal(payload, &in) != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid input")
	}
	out, err := fn(in)
	if errors.Is(err, agentproto.ErrBotSecretNotFound) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, sentence(err.Error()))
	}
	if err != nil {
		return nil, mapAppError(err)
	}
	return marshalResp(out)
}
