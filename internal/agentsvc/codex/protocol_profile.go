//go:build !ios && !android

package codex

import (
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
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
			ExperimentalAPI:           true,
			OptOutNotificationMethods: []string{protocol.NotifyTurnDiffUpdated},
		}
	}
	return params
}
