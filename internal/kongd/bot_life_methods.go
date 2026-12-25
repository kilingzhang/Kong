//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchBotLifeMethod serves what a bot does and is on its own: its day, what
// it remembers, how it feels. It says when the method is none of them.
func (s *Server) dispatchBotLifeMethod(method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError, bool) {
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
		out, apiErr := marshalResp(v)
		return out, apiErr, true
	}
	switch method {
	case "agent.bots.check_in":
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.CheckBotIn(in.ID))

	case "agent.bots.pat":
		var in agentproto.BotPatInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.PatBot(in))

	case "agent.bots.react":
		var in agentproto.BotReactInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.ReactToMessage(in))

	case "agent.bots.today":
		var in agentproto.BotTodayInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.BotToday(in))

	case "agent.bots.memories":
		var in agentproto.BotMemoriesInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.BotMemories(in))

	case "agent.bots.forget":
		var in agentproto.BotForgetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.ForgetBotMemory(in))

	case "agent.bots.life":
		var in agentproto.BotIDInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.BotLife(in))

	case "agent.bots.rest":
		var in agentproto.BotRestInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.RestBot(in))

	case "agent.bots.album":
		var in agentproto.BotAlbumInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.SetBotAlbum(in))
	}
	return nil, nil, false
}
