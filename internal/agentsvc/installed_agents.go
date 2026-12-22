//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"

	"kong/internal/agentproto"
)

// InstalledAgents are the agents that run on this computer, in the order
// Kong offers them. The simulated agent every server carries for the
// developer sandbox is not one of them.
func (s *Service) InstalledAgents(ctx context.Context) []string {
	return agentproto.InstalledAgents(s.ProviderBinaryList(ctx))
}

// otherAgent is the agent that checks the work of own when the person names
// none: one of another engine on this computer, with its default model, or
// own again in a new session when there is no other
// (docs/specs/hive.md 5). An agent known to be signed out is passed over.
func (s *Service) otherAgent(ctx context.Context, own agentproto.ExecutionProfile) agentproto.ExecutionProfile {
	binaries := s.ProviderBinaryList(ctx)
	for _, eng := range agentproto.InstalledAgents(binaries) {
		if eng != agentproto.EngineForProfile(own) && !s.signedOut(ctx, eng, binaries[eng]) {
			return agentproto.NewUserSelectionProfile(eng, "", "", "")
		}
	}
	return own
}

// signedOut reports an agent known to have no account on this computer. A
// CLI agent says so with its program; the others keep an account of their own.
func (s *Service) signedOut(ctx context.Context, eng string, binary agentproto.ProviderBinaryState) bool {
	if slices.Contains(agentproto.ExternalCLIDrivers, eng) {
		return binary.AuthStatus == agentproto.ExternalCLIAuthUnauthenticated
	}
	status, err := s.ProviderStatus(ctx, eng, agentproto.ProviderStatusOptions{Cached: true})
	return err == nil && !status.Authenticated
}
