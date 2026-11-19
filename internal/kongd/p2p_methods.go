//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/kongd/p2p"
)

type P2PProbeInput struct {
	Force bool `json:"force,omitempty"`
}

type P2PAcceptOfferInput struct {
	Offer      p2p.PunchOffer `json:"offer"`
	PunchToken string         `json:"punch_token"`
}

func (s *Server) registerP2PMethods() {
	s.RegisterMethod("p2p.probe", "Probe local NAT type, UPnP/NAT-PMP mapping, and global IPv6 candidates.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "p2p.probe requires a same-user Unix peer.")
		}
		var in P2PProbeInput
		if len(payload) > 0 && string(payload) != "null" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		if s.p2p == nil {
			return p2p.ProbeResult{NATType: p2p.NATUnknown}, nil
		}
		res := s.p2p.Probe(ctx, in.Force)
		return res, nil
	})

	s.RegisterMethod("p2p.accept_offer", "Accept an authenticated P2P hole-punching offer and start outbound probes.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "p2p.accept_offer requires a same-user Unix peer.")
		}
		var in P2PAcceptOfferInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if s.p2p == nil {
			return nil, NewAPIError(ErrCodeNotSupported, 503, "P2P listener is not active")
		}
		ans, err := s.p2p.AcceptOffer(ctx, in.Offer, in.PunchToken)
		if err != nil {
			return nil, NewAPIError(ErrCodeRefused, 403, err.Error())
		}
		return ans, nil
	})
}
