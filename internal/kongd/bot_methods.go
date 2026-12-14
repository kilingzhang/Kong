//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"strings"
)

func (s *Server) dispatchBotMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
	}
	botID := func() (string, *kongproto.APIError) {
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return "", kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		return strings.TrimSpace(in.ID), nil
	}
	switch method {
	case "agent.bots.list":
		return marshalResp(s.agent.ListBots())

	case "agent.bots.upsert":
		// An update starts from the bot as it is, so fields the caller leaves
		// out keep their values.
		var in agentproto.BotUpsertInput
		var head agentproto.BotIDInput
		if json.Unmarshal(payload, &head) == nil && strings.TrimSpace(head.ID) != "" {
			in, _ = s.agent.BotUpsertBase(head.ID)
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		view, err := s.agent.UpsertBot(ctx, in)
		if err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(view)

	case "agent.bots.delete":
		id, apiErr := botID()
		if apiErr != nil {
			return nil, apiErr
		}
		if err := s.agent.DeleteBot(ctx, id); err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.bots.new_chat":
		id, apiErr := botID()
		if apiErr != nil {
			return nil, apiErr
		}
		if err := s.agent.NewBotChat(ctx, id); err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.bots.instructions.get":
		id, apiErr := botID()
		if apiErr != nil {
			return nil, apiErr
		}
		res, err := s.agent.BotInstructions(id)
		if err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(res)

	case "agent.bots.instructions.save":
		var in agentproto.BotFileSaveInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		res, err := s.agent.SaveBotInstructions(in)
		if err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(res)

	case "agent.bots.watch.add":
		var in agentproto.BotWatchAddInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		if err := s.agent.AddBotWatchItem(strings.TrimSpace(in.ID), in.Text, in.EveryMinutes); err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.bots.watch.remove":
		var in agentproto.BotWatchRemoveInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" || strings.TrimSpace(in.ItemID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id and item_id are required")
		}
		if err := s.agent.RemoveBotWatchItem(strings.TrimSpace(in.ID), in.ItemID); err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(map[string]any{"ok": true})
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "unknown method "+method)
}

// mapBotError maps bot errors to API codes and falls back to the agent error mapping.
func mapBotError(err error) *kongproto.APIError {
	var invalid *agentproto.BotInvalidError
	switch {
	case errors.Is(err, agentproto.ErrBotNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentproto.ErrBotNameTaken), errors.Is(err, agentproto.ErrBotMainExists), errors.Is(err, agentproto.ErrBotRevisionConflict):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case errors.As(err, &invalid):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return mapAgentError(err)
	}
}
