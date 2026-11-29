//go:build !ios && !android

package claude

import (
	"kong/internal/agentproto"
	"strings"

	"github.com/kilingzhang/claude-sdk-go/settings"
	"github.com/kilingzhang/claude-sdk-go/transport"
)

// buildClaudeLaunchSpec normalizes model-specific effort and context window suffixes using
// Kong's Claude model catalog before delegating CLI argv construction to claude-sdk-go/settings.
func buildClaudeLaunchSpec(p settings.LaunchParams) transport.LaunchSpec {
	cliEffort, _ := agentproto.NormalizeClaudeEffortForModel(p.Model, p.Effort)
	p.CLIEffort = cliEffort
	p.EffortResolved = true
	if strings.TrimSpace(p.WireModel) == "" {
		p.WireModel = agentproto.ApplyClaudeContextWindowSuffix(p.Model, p.ContextWindow)
	}
	return settings.BuildLaunchSpec(p)
}
