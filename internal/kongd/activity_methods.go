//go:build !ios && !android

package kongd

import (
	"encoding/json"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchBotActivityMethod serves what this Mac remembers of its screen, and
// what the primary bot knows of what the user did. ok is false for another
// method.
func (s *Server) dispatchBotActivityMethod(method string, payload json.RawMessage) (out json.RawMessage, apiErr *kongproto.APIError, ok bool) {
	switch method {
	case "agent.bots.activity.get":
		out, apiErr = marshalResp(s.agent.BotActivity())
	case "agent.bots.activity.set":
		out, apiErr = quietCall(payload, s.agent.SetBotActivity)
	case "agent.bots.activity.check":
		out, apiErr = quietCall(payload, func(in agentproto.ActivityCheckInput) (agentproto.BotActivity, error) {
			if in.OpenSettings {
				s.askForScreen()
			}
			return s.agent.CheckBotActivity(), nil
		})
	case "agent.bots.activity.forget":
		out, apiErr = quietCall(payload, func(struct{}) (agentproto.BotActivity, error) { return s.agent.ForgetBotActivity() })
	case "agent.bots.activity.digest":
		out, apiErr = quietCall(payload, s.agent.ActivityDigest)
	case "agent.bots.activity.show":
		out, apiErr = quietCall(payload, s.agent.ActivitySession)
	case "agent.bots.activity.search":
		out, apiErr = quietCall(payload, s.agent.SearchActivity)
	case "agent.bots.activity.report":
		out, apiErr = quietCall(payload, s.agent.ActivityReport)
	default:
		return nil, nil, false
	}
	return out, apiErr, true
}
