//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchBotBrowserMethod serves what the user sees and does in the browser
// of this computer's bots. ok is false for another method.
func (s *Server) dispatchBotBrowserMethod(ctx context.Context, method string, payload json.RawMessage) (out json.RawMessage, apiErr *kongproto.APIError, ok bool) {
	done := map[string]bool{"ok": true}
	switch method {
	case "agent.bots.computer.access":
		out, apiErr = quietCall(payload, func(in agentproto.BotComputerAccessInput) (agentproto.BotComputerAccess, error) {
			if in.Access == "" {
				return s.agent.BotComputerAccess(), nil
			}
			return s.agent.SetBotComputerAccess(in.Access)
		})
	case "agent.bots.computer.get":
		out, apiErr = marshalResp(s.agent.BotComputer())
	case "agent.bots.computer.reset":
		out, apiErr = quietCall(payload, func(in agentproto.BotComputerResetInput) (agentproto.BotComputer, error) {
			err := s.agent.ResetBotComputer(in)
			return s.agent.BotComputer(), err
		})
	case "agent.bots.screens.frame":
		out, apiErr = quietCall(payload, func(in agentproto.BotScreenFrameInput) (agentproto.BotScreenFrame, error) {
			return s.agent.BotScreenFrame(ctx, in)
		})
	case "agent.bots.screens.input":
		out, apiErr = quietCall(payload, func(in agentproto.BotScreenInput) (agentproto.BotScreenInputResult, error) {
			return s.agent.UseBotScreen(ctx, in)
		})
	case "agent.bots.screens.list":
		out, apiErr = quietCall(payload, func(in agentproto.BotIDInput) (agentproto.BotScreensResult, error) {
			return s.agent.BotScreens(in.ID), nil
		})
	case "agent.bots.screens.take":
		out, apiErr = quietCall(payload, func(in agentproto.BotScreenTakeInput) (map[string]bool, error) {
			return done, s.agent.TakeBotScreen(ctx, in)
		})
	default:
		return nil, nil, false
	}
	return out, apiErr, true
}
