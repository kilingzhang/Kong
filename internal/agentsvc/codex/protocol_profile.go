//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

// BuildInitializeParams builds the handshake parameters matched to versionHint.
func BuildInitializeParams(clientVersion string, versionHint agentproto.Semver) *protocol.InitializeParams {
	ver := strings.TrimSpace(clientVersion)
	if ver == "" {
		ver = "0.2.2"
	}
	params := &protocol.InitializeParams{
		ClientInfo: protocol.ClientInfo{
			Name:    "kong",
			Version: ver,
			Title:   protocol.Ptr("Kong"),
		},
	}
	if !versionHint.Known || versionHint.AtLeast(0, 115, 0) {
		params.Capabilities = &protocol.InitializeCapabilities{
			ExperimentalAPI:    true,
			RequestAttestation: true,
			Extensions: map[string]json.RawMessage{
				"openai/form": json.RawMessage(`{}`),
			},
			OptOutNotificationMethods: []string{
				protocol.NotifyFileChangeOutputDelta,
				protocol.NotifyThreadCompacted,
			},
		}
	}
	return params
}

// ProbeBinaryVersion runs `<binPath> --version` once with a short timeout to seed initialize capabilities.
func ProbeBinaryVersion(ctx context.Context, binPath string, env []string) agentproto.Semver {
	return agentsvc.ProbeCodexCLI(ctx, binPath, env)
}
