//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"

	"kong/internal/agentproto"
)

// RunnableProfile keeps a model slot Kong picks to what this computer can
// run (docs/specs/hive.md 4.1): an engine whose binary works, along the
// slot's failover chain, else the caller's own agent, which is running now.
// A model the engine does not list is dropped for the engine's default.
func (s *Service) RunnableProfile(ctx context.Context, prof agentproto.ExecutionProfile, caller agentproto.Session) agentproto.ExecutionProfile {
	runs := func(p agentproto.ExecutionProfile) bool {
		eng := agentproto.EngineForProfile(p)
		if _, ok := s.DriverForEngine(eng); !ok {
			return false
		}
		st, err := s.ProviderBinaryStatus(ctx, eng)
		return err != nil || st.Compatibility != "unavailable"
	}
	pick, ok := prof, runs(prof)
	for _, next := range prof.FailoverChain {
		if ok {
			break
		}
		if cand, err := s.ResolveProfile(next, caller, nil); err == nil && runs(cand) {
			pick, ok = cand, true
		}
	}
	if !ok {
		if own := caller.EffectiveUserSelection(); strings.TrimSpace(own.Driver) != "" && runs(own) {
			own.ID = prof.ID
			return own
		}
		return prof
	}
	if model := strings.TrimSpace(pick.Model); model != "" {
		if models, err := s.ProviderModels(ctx, pick.Driver, pick.ProviderInstanceID, false); err == nil && len(models) > 0 {
			if _, listed := agentproto.FindModelOption(models, model); !listed {
				pick.Model = ""
			}
		}
	}
	return pick
}
