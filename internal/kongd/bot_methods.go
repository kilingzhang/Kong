//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func (s *Server) dispatchBotMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
	}
	bad := func(err error) (json.RawMessage, *kongproto.APIError) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if out, apiErr, ok := s.dispatchBotBrowserMethod(ctx, method, payload); ok {
		return out, apiErr
	}
	if out, apiErr, ok := s.dispatchBotInboxMethod(ctx, method, payload); ok {
		return out, apiErr
	}
	if out, apiErr, ok := s.dispatchBotActivityMethod(method, payload); ok {
		return out, apiErr
	}
	if out, apiErr, ok := s.dispatchBotSecretMethod(ctx, method, payload); ok {
		return out, apiErr
	}
	if out, apiErr, ok := s.dispatchBotLifeMethod(method, payload); ok {
		return out, apiErr
	}
	if out, apiErr, ok := s.dispatchBotRuntimeMethod(ctx, method, payload); ok {
		return out, apiErr
	}
	// done answers with v, or with ok when there is nothing to return.
	done := func(v any, err error) (json.RawMessage, *kongproto.APIError) {
		if err != nil {
			return nil, mapBotError(err)
		}
		if v == nil {
			v = map[string]any{"ok": true}
		}
		return marshalResp(v)
	}
	switch method {
	case "agent.bots.list":
		return marshalResp(s.agent.ListBots())

	case "agent.bots.upsert":
		var in agentproto.BotUpsertInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.UpsertBot(ctx, in))

	case "agent.bots.delete":
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.DeleteBot(ctx, in.ID))

	case "agent.bots.new_chat":
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.NewBotChat(ctx, in.ID))

	case "agent.bots.set_primary":
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.SetPrimaryBot(in.ID))

	case "agent.bots.duplicate":
		var in agentproto.BotDuplicateInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.DuplicateBot(ctx, in.ID, in.Name))

	case "agent.bots.arrange":
		var in agentproto.BotArrangeInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.ArrangeBots(in))

	case "agent.bots.presence":
		var in agentproto.BotPresenceInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		s.agent.SetBotPresence(in)
		return done(nil, nil)

	case "agent.bots.device.answer":
		var in agentproto.BotDeviceAnswerInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		s.agent.AnswerDeviceCall(in)
		return done(nil, nil)

	case "agent.bots.phone.report":
		var in agentproto.BotPhoneReport
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.SavePhoneReport(in))

	case "agent.bots.avatar.get":
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.BotAvatarImage(in.ID))

	case "agent.bots.avatar.set":
		var in agentproto.BotAvatarImage
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.SetBotAvatarImage(in.ID, in.Data))

	case "agent.bots.user_picture.get":
		return marshalResp(s.agent.UserPicture(ctx))

	case "agent.bots.settings":
		var in agentproto.BotSettingsInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.SetBotSettings(in))

	case "agent.bots.usage":
		var in agentproto.BotUsageInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return bad(err)
			}
		}
		return marshalResp(s.agent.BotUsage(in))

	case "agent.bots.offers.answer":
		var in agentproto.BotOfferAnswerInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.AnswerBotOffer(ctx, in))

	case "agent.bots.drafts.answer":
		var in agentproto.BotDraftAnswerInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		if err := s.agent.AnswerBotDraft(ctx, in); err != nil {
			return nil, mapAppError(err)
		}
		return done(nil, nil)

	}
	if out, apiErr, ok := s.dispatchBotRoutineMethod(ctx, method, payload); ok {
		return out, apiErr
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown bot method: "+method)
}

// dispatchBotRoutineMethod serves the method of a bot's routines, or says it
// is none of them.
func (s *Server) dispatchBotRoutineMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError, bool) {
	bad := func(err error) (json.RawMessage, *kongproto.APIError, bool) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error()), true
	}
	done := func(v any, err error) (json.RawMessage, *kongproto.APIError, bool) {
		if err != nil {
			return nil, mapBotError(err), true
		}
		if v == nil {
			v = map[string]any{"ok": true}
		}
		raw, err := marshalResp(v)
		return raw, nil, true
	}
	switch method {
	case "agent.bots.routines.get":
		var in agentproto.BotRoutineIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.BotRoutineDetail(in.ID))

	case "agent.bots.routines.save":
		var in agentproto.BotRoutineSaveInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.SaveBotRoutine(ctx, in))

	case "agent.bots.routines.enable":
		var in agentproto.BotRoutineEnableInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.EnableBotRoutine(in.ID, in.Enabled))

	case "agent.bots.routines.test":
		var in agentproto.BotRoutineIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.TestBotRoutine(in.ID))

	case "agent.bots.routines.delete":
		var in agentproto.BotRoutineIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.DeleteBotRoutine(in.ID))
	}
	return nil, nil, false
}

// mapBotError maps bot errors to API codes and falls back to the agent error mapping.
func mapBotError(err error) *kongproto.APIError {
	var invalid *agentproto.BotInvalidError
	switch {
	case errors.Is(err, agentproto.ErrBotNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, agentproto.ErrBotNameTaken), errors.Is(err, agentproto.ErrBotPrimaryExists):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	case errors.As(err, &invalid):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return mapAgentError(err)
	}
}
