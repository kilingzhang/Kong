//go:build !ios && !android

package agentsvc

import (
	"context"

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
		if eng != agentproto.EngineForProfile(own) && binaries[eng].AuthStatus != agentproto.ExternalCLIAuthUnauthenticated {
			return agentproto.NewUserSelectionProfile(eng, "", "", "")
		}
	}
	return own
}
