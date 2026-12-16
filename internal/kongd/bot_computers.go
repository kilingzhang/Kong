//go:build !ios && !android

package kongd

import (
	"context"
	"errors"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// findBotComputer names the computer a bot wants to work on, by its ID or its
// name. Empty means this one.
func (s *Server) findBotComputer(host string) (agentproto.ReviewComputer, error) {
	device, here, err := s.remoteExecPlanner().resolve(host)
	if err != nil {
		return agentproto.ReviewComputer{}, remoteExecDeviceError(err, host)
	}
	if here {
		s.mu.Lock()
		defer s.mu.Unlock()
		return agentproto.ReviewComputer{ID: s.hostID, Name: s.currentHostLabelLocked(), Here: true}, nil
	}
	return agentproto.ReviewComputer{ID: device.ID, Name: kongAPIFirstNonEmpty(device.Label, device.ID)}, nil
}

// botAccessElsewhere asks another of the user's computers how bots may use
// it, and changes that first when set is not empty. A Kong too old to have
// the setting lets them work, as one that was never asked does.
func (s *Server) botAccessElsewhere(ctx context.Context, id, set string) (string, error) {
	cli, err := s.dialRemoteAgentHost(ctx, id)
	if err != nil {
		return "", err
	}
	defer func() { _ = cli.Close(ctx) }()
	var out agentproto.BotComputerAccess
	err = cli.Call(ctx, "agent.bots.computer.access", agentproto.BotComputerAccessInput{Access: set}, &out)
	var apiErr *kongproto.APIError
	if set == "" && errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeUnsupportedByPeer || apiErr.Code == kongproto.ErrCodeMethodNotFound) {
		return agentproto.BotsFree, nil
	}
	return out.Access, err
}
