//go:build !ios && !android

package codex

import (
	"encoding/json"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/mcpapp"
)

const (
	// maxMcpAppArgumentsBytes bounds the call input carried on a turn item.
	maxMcpAppArgumentsBytes = 64 * 1024
	// maxMcpAppResultBytes bounds the call result carried on a turn item.
	maxMcpAppResultBytes = 256 * 1024
)

// codexMcpAppResourceURI resolves the app document a tool call refers to.
// Codex reports the descriptor metadata, the raw item field, or the connector
// app context depending on the tool source; the first present wins.
func codexMcpAppResourceURI(it *protocol.McpToolCallThreadItem) string {
	if it == nil {
		return ""
	}
	var uri string
	switch {
	case it.McpAppUI != nil && it.McpAppUI.ResourceURI != "":
		uri = it.McpAppUI.ResourceURI
	case it.McpAppResourceURI != nil && *it.McpAppResourceURI != "":
		uri = *it.McpAppResourceURI
	case it.AppContext != nil && it.AppContext.ResourceURI != nil:
		uri = *it.AppContext.ResourceURI
	}
	uri = strings.TrimSpace(uri)
	if !mcpapp.ValidResourceURI(uri) {
		return ""
	}
	return uri
}

// codexMcpAppMeta derives the turn item's MCP App metadata. It returns nil for
// plain MCP tool calls; an empty result URI means the item does not render a
// card.
func codexMcpAppMeta(it *protocol.McpToolCallThreadItem) *agentproto.McpAppMeta {
	uri := codexMcpAppResourceURI(it)
	if uri == "" {
		return nil
	}
	meta := &agentproto.McpAppMeta{
		Server:      it.Server,
		Tool:        it.Tool,
		ResourceURI: uri,
	}
	if it.McpAppUI != nil {
		meta.DisplayMode = string(it.McpAppUI.PreferredModelDisplayMode)
	}
	if it.EnvironmentID != nil {
		meta.EnvironmentID = *it.EnvironmentID
	}
	if it.ReadOnlyHint != nil {
		meta.ReadOnly = *it.ReadOnlyHint
	}
	meta.Arguments = marshalMcpAppValue(it.Arguments, maxMcpAppArgumentsBytes)
	meta.Result = marshalMcpAppResult(it, maxMcpAppResultBytes)
	return meta
}

func marshalMcpAppValue(v interface{}, limit int) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > limit {
		return nil
	}
	return raw
}

// marshalMcpAppResult serializes the MCP result object the card replays to the
// app. Oversized results are dropped rather than truncated so the app never
// receives invalid JSON.
func marshalMcpAppResult(it *protocol.McpToolCallThreadItem, limit int) json.RawMessage {
	if it.Result == nil {
		return nil
	}
	raw, err := json.Marshal(it.Result)
	if err != nil || len(raw) > limit {
		return nil
	}
	return raw
}
