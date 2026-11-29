//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

package acp

import (
	"kong/internal/agentproto"
	"os"
	"strings"

	"github.com/kilingzhang/acp-sdk-go/protocol"
	"github.com/kilingzhang/acp-sdk-go/transport"
)

// Canonical ACP backend slugs supported by the standard ACP ProviderDriver.
const (
	BackendAntigravity = agentproto.EngineAntigravity // "antigravity" (alias "agy")
	BackendCursor      = agentproto.EngineCursor      // "cursor" (alias "cursor-agent")
	BackendKimi        = agentproto.EngineKimi        // "kimi"
	BackendGrok        = agentproto.EngineGrok        // "grok"
	BackendOpenCode    = agentproto.EngineOpenCode    // "opencode"
	BackendPi          = agentproto.EnginePi          // "pi" (legacy pi-acp bridge; native Pi runs via internal/agentsvc/pi)
)

// SupportedBackends lists all supported ACP backend slugs in canonical order.
var SupportedBackends = protocol.SupportedBackends

type (
	BackendConfig    = protocol.BackendConfig
	SpawnSpec        = transport.SpawnSpec
	StdioPipes       = transport.StdioPipes
	TransportFactory = transport.Factory
	RPCError         = protocol.RPCError
	MCPServerEnvVar  = protocol.MCPServerEnvVar
	MCPServerStdio   = protocol.MCPServerStdio
)

// NormalizeBackend maps raw backend names, aliases, or ProviderInstanceIDs to a canonical ACP backend slug.
func NormalizeBackend(raw string) (string, bool) {
	return protocol.NormalizeBackend(raw)
}

// DefaultBackendConfig returns the standard stdio ACP launch specification for backend.
func DefaultBackendConfig(backend string) (BackendConfig, error) {
	return protocol.DefaultBackendConfig(backend)
}

// RuntimeArgsForBackend returns runtime-mode-aware CLI launch arguments for an ACP backend.
func RuntimeArgsForBackend(backend, runtimeMode string) []string {
	return protocol.RuntimeArgsForBackend(backend, runtimeMode)
}

// BuildKongHTTPMCPServer builds an ACP native HTTP MCP server descriptor for agents that
// advertise `agentCapabilities.mcpCapabilities.http: true`.
func BuildKongHTTPMCPServer(endpointURL, bearerToken string) (map[string]any, bool) {
	return protocol.BuildHTTPMCPServer("kong", endpointURL, bearerToken)
}

// BuildKongMCPBridgeServer constructs the standard ACP stdio MCP server descriptor invoking
// `kong __internal mcp-bridge --endpoint <url> --token-env KONG_MCP_TOKEN`.
func BuildKongMCPBridgeServer(kongExecutable, endpointURL, bearerToken string) (MCPServerStdio, bool) {
	ep := strings.TrimSpace(endpointURL)
	if ep == "" {
		return MCPServerStdio{}, false
	}
	exe := strings.TrimSpace(kongExecutable)
	if exe == "" {
		if self, err := os.Executable(); err == nil && strings.TrimSpace(self) != "" {
			exe = self
		} else {
			exe = "kong"
		}
	}
	env := []MCPServerEnvVar{}
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		env = append(env, MCPServerEnvVar{
			Name:  "KONG_MCP_TOKEN",
			Value: tok,
		})
	}
	return MCPServerStdio{
		Type:    "stdio",
		Name:    "kong",
		Command: exe,
		Args: []string{
			"__internal",
			"mcp-bridge",
			"--endpoint",
			ep,
			"--token-env",
			"KONG_MCP_TOKEN",
		},
		Env: env,
	}, true
}
