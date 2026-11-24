//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"time"

	"kong/internal/kongd/p2p"
)

func (s *Server) registerP2PMethods() {
	s.RegisterMethod("p2p.probe", "Refresh the local Iroh P2P endpoint reachability and relay status.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		isLocal := sameUserManagement(p) || p.Transport == "internal"
		isTrustedRemote := canManageDevice(p) || p.Admission == AdmissionTailscaleIdentified
		if !isLocal && !isTrustedRemote {
			return nil, NewAPIError(ErrCodeRefused, 403, "p2p.probe requires a local or paired peer.")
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
		// Remote paired peers can run diagnostics on demand, rate-limited by
		// p2pProbeCacheTTL so remote UIs cannot flood relay probes.
		force := in.Force
		if !isLocal && force {
			last := s.p2p.LastProbe()
			if !last.ProbedAt.IsZero() && len(last.RelayProbes) > 0 && time.Since(last.ProbedAt) < p2pProbeCacheTTL {
				force = false
			}
		}
		res := s.p2p.Probe(ctx, force)
		return res, nil
	})
}
