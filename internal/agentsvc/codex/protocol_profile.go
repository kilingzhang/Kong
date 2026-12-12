//go:build !ios && !android

package codex

import (
	"encoding/json"
	"kong/internal/agentproto"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc/mcpapp"
)

// mcpAppExtensionSettings declares that Kong renders MCP App documents as
// text/html;profile=mcp-app, matching T3 Code's handshake.
var mcpAppExtensionSettings = json.RawMessage(`{"mimeTypes":["` + mcpapp.MIMEType + `"]}`)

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
			Extensions: map[string]json.RawMessage{
				mcpapp.ExtensionID: mcpAppExtensionSettings,
			},
		}
	}
	return params
}
