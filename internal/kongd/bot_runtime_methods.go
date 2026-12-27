//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchBotRuntimeMethod answers the calls about what the bots know of the
// user, what they said and held back, and the helpers that work for them
// (docs/specs/bot-runtime-tech.md, section 12).
func (s *Server) dispatchBotRuntimeMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError, bool) {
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
	// read decodes the parameters, which a call may leave out.
	read := func(in any) error {
		if len(payload) == 0 {
			return nil
		}
		return json.Unmarshal(payload, in)
	}
	switch method {
	case "agent.bots.attention.get":
		return done(s.agent.BotAttention(), nil)

	case "agent.bots.attention.set":
		var in agentproto.BotAttentionSetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.SetBotSenses(in), nil)

	case "agent.bots.attention.clear":
		return done(nil, s.agent.ClearBotAttention())

	case "agent.bots.guidance.get":
		return done(s.agent.BotGuidance(), nil)

	case "agent.bots.guidance.set":
		var in agentproto.BotGuidanceSetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.SetBotGuidance(in.Text))

	case "agent.bots.sayings.list":
		var in agentproto.BotSayingsInput
		if err := read(&in); err != nil {
			return bad(err)
		}
		list, err := s.agent.BotSayings(in)
		return done(map[string]any{"sayings": list}, err)

	case "agent.bots.sayings.react":
		var in agentproto.BotSayingReactInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.ReactToBotSaying(in))

	case "agent.bots.work.list":
		var in agentproto.BotHelpersInput
		if err := read(&in); err != nil {
			return bad(err)
		}
		return done(map[string]any{"helpers": s.agent.BotHelpers(in.BotID)}, nil)

	case "agent.bots.work.tell":
		var in agentproto.BotHelperTellInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.TellBotHelper(ctx, in))

	case "agent.bots.work.stop":
		var in agentproto.BotHelperStopInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.StopBotHelper(ctx, in))
	}
	return nil, nil, false
}

// dispatchUserTraceMethod takes the single acts of the user that an app
// reports, and the digests of sessions that computers hand each other.
func (s *Server) dispatchUserTraceMethod(method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	bad := func(reason string) (json.RawMessage, *kongproto.APIError) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, reason)
	}
	switch method {
	case "agent.user.trace":
		var in agentproto.UserTraceInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err.Error())
		}
		if err := s.agent.NoteUserTraces(in); err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(map[string]any{"ok": true})

	case "agent.session.digest.get":
		var in agentproto.SessionDigestInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return bad("session_id is required")
		}
		d, ok := s.agent.SessionDigest(in.SessionID)
		if !ok {
			return marshalResp(map[string]any{})
		}
		return marshalResp(map[string]any{"digest": d})

	case "agent.session.digest.put":
		var in agentproto.SessionDigest
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return bad("session_id is required")
		}
		if err := s.agent.PutSessionDigest(in); err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(map[string]any{"ok": true})
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "unknown method: "+method)
}
