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

func (s *Server) registerP2PMethods() {
	s.RegisterMethod("p2p.probe", "Refresh the local Iroh P2P endpoint reachability and relay status.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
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
			return p2p.ProbeResult{}, nil
		}
		res := s.p2p.Probe(ctx, in.Force)
		return res, nil
	})
}
