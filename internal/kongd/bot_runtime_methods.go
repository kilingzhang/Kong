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

	case "agent.bots.interests.list":
		in, err := maybeParams[agentproto.BotInterestsInput](payload)
		if err != nil {
			return bad(err)
		}
		return done(s.agent.BotInterests(in))

	case "agent.bots.interests.save":
		var in agentproto.BotInterestSaveInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.SaveInterest(in))

	case "agent.bots.interests.remove":
		var in agentproto.BotInterestRemoveInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(nil, s.agent.RemoveInterest(in))

	case "agent.bots.interests.read":
		return done(nil, s.agent.ReadInterests())

	case "agent.bots.own.list":
		in, err := maybeParams[agentproto.BotOwnWorkInput](payload)
		if err != nil {
			return bad(err)
		}
		return done(s.agent.BotOwnWork(in))

	case "agent.bots.guidance.get":
		return done(s.agent.BotGuidance(), nil)

	case "agent.bots.guidance.set":
		var in agentproto.BotGuidanceSetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return bad(err)
		}
		return done(s.agent.SetBotGuidance(in.Text))

	case "agent.bots.sayings.list":
		in, err := maybeParams[agentproto.BotSayingsInput](payload)
		if err != nil {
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
		in, err := maybeParams[agentproto.BotHelpersInput](payload)
		if err != nil {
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
// reports, and answers what computers of the user hand each other: the digests
// of sessions, what the user wrote, and what they care about.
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

	case "agent.user.words":
		var in agentproto.UserWordsInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return bad(err.Error())
			}
		}
		out, err := s.agent.UserWords(in)
		if err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(out)

	case "agent.user.interests":
		out, err := s.agent.AllInterests()
		if err != nil {
			return nil, mapBotError(err)
		}
		return marshalResp(out)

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

// maybeParams decodes the parameters of a call that may leave them out. The
// type stands in the call, where the list of what agents may pass is read from
// (kongapi_params_test.go).
func maybeParams[T any](payload json.RawMessage) (in T, err error) {
	if len(payload) > 0 {
		err = json.Unmarshal(payload, &in)
	}
	return in, err
}
