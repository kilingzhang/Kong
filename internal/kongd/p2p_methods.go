//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"time"

	"kong/internal/kongproto"
)

func (s *Server) registerP2PMethods() {
	s.RegisterMethod("p2p.probe", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		isLocal := isPrincipalLocal(p)
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "p2p.probe requires a local or paired peer.")
		}
		var in kongproto.P2PProbeInput
		if len(payload) > 0 && string(payload) != "null" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		// Remote paired peers can run diagnostics on demand, rate-limited by
		// linkProbeCacheTTL so remote UIs cannot flood relay probes.
		force := in.Force
		if !isLocal && force {
			last := s.transports.links.LastProbe()
			if !last.ProbedAt.IsZero() && len(last.RelayProbes) > 0 && time.Since(last.ProbedAt) < linkProbeCacheTTL {
				force = false
			}
		}
		res := s.transports.links.Probe(ctx, force)
		return res, nil
	})
}
