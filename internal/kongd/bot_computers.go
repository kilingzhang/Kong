//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"slices"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// findBotComputer names the computer a bot wants to work on, by its ID or its
// name. Empty means this one.
func (s *Server) findBotComputer(host string) (agentproto.CardComputer, error) {
	device, here, err := s.remoteExecPlanner().resolve(host)
	if err != nil {
		return agentproto.CardComputer{}, remoteExecDeviceError(err, host)
	}
	if here {
		s.mu.Lock()
		defer s.mu.Unlock()
		return agentproto.CardComputer{ID: s.hostID, Name: s.currentHostLabelLocked(), Here: true}, nil
	}
	return agentproto.CardComputer{ID: device.ID, Name: kongAPIFirstNonEmpty(device.Label, device.ID)}, nil
}

// primaryBotElsewhere asks another of the user's computers whether their
// primary bot lives there.
func (s *Server) primaryBotElsewhere(ctx context.Context, id string) (bool, error) {
	cli, ok := s.peerClientForAttachedHost(id)
	if !ok {
		return false, agentsvc.ErrPeerOffline
	}
	var out agentproto.BotListResult
	err := cli.Call(ctx, "agent.bots.list", nil, &out)
	return slices.ContainsFunc(out.Bots, func(b agentproto.BotView) bool { return b.Primary }), err
}

// botAccessElsewhere asks another of the user's computers how bots may use
// it, and changes that first when set is not empty. A Kong too old to have
// the setting lets them work, as one that was never asked does.
func (s *Server) botAccessElsewhere(ctx context.Context, id, set string) (string, error) {
	cli, ok := s.peerClientForAttachedHost(id)
	if !ok {
		return "", agentsvc.ErrPeerOffline
	}
	var out agentproto.BotComputerAccess
	err := cli.Call(ctx, "agent.bots.computer.access", agentproto.BotComputerAccessInput{Access: set}, &out)
	var apiErr *kongproto.APIError
	if set == "" && errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeUnsupportedByPeer || apiErr.Code == kongproto.ErrCodeMethodNotFound) {
		return agentproto.BotsFree, nil
	}
	return out.Access, err
}

// sessionDigestElsewhere asks another of the user's computers for the digest
// it keeps of one of its sessions.
func (s *Server) sessionDigestElsewhere(ctx context.Context, id, sessionID string) (agentproto.SessionDigest, bool, error) {
	cli, ok := s.peerClientForAttachedHost(id)
	if !ok {
		return agentproto.SessionDigest{}, false, agentsvc.ErrPeerOffline
	}
	var out struct {
		Digest *agentproto.SessionDigest `json:"digest"`
	}
	if err := cli.Call(ctx, "agent.session.digest.get", agentproto.SessionDigestInput{SessionID: sessionID}, &out); err != nil || out.Digest == nil {
		return agentproto.SessionDigest{}, false, err
	}
	return *out.Digest, true, nil
}

// putSessionDigestElsewhere has another of the user's computers keep the
// digest of one of its sessions.
func (s *Server) putSessionDigestElsewhere(ctx context.Context, id string, d agentproto.SessionDigest) error {
	cli, ok := s.peerClientForAttachedHost(id)
	if !ok {
		return agentsvc.ErrPeerOffline
	}
	return cli.Call(ctx, "agent.session.digest.put", d, nil)
}

// userWordsElsewhere asks another of the user's computers for what they wrote
// on it.
func (s *Server) userWordsElsewhere(ctx context.Context, id string, in agentproto.UserWordsInput) (out agentproto.UserWordsResult, err error) {
	err = s.askAboutUser(ctx, id, "agent.user.words", in, &out)
	return out, err
}

// interestsElsewhere asks it for its list of what they care about.
func (s *Server) interestsElsewhere(ctx context.Context, id string) (out agentproto.InterestsNote, err error) {
	err = s.askAboutUser(ctx, id, "agent.user.interests", nil, &out)
	return out, err
}

// askAboutUser asks another computer something a Kong from before it knew
// interests does not answer. It has nothing to say then, which is no error.
func (s *Server) askAboutUser(ctx context.Context, id, method string, in, out any) error {
	cli, ok := s.peerClientForAttachedHost(id)
	if !ok {
		return agentsvc.ErrPeerOffline
	}
	err := cli.Call(ctx, method, in, out)
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeUnsupportedByPeer || apiErr.Code == kongproto.ErrCodeMethodNotFound) {
		return nil
	}
	return err
}
