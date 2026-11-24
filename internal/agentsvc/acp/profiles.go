//go:build !ios && !android

package acp

import (
	"fmt"
	"os"
	"strings"

	"kong/internal/agentsvc"
)

// Canonical ACP backend slugs supported by the standard ACP ProviderDriver.
const (
	BackendAntigravity = agentsvc.EngineAntigravity // "antigravity" (alias "agy")
	BackendCursor      = agentsvc.EngineCursor      // "cursor" (alias "cursor-agent")
	BackendKimi        = agentsvc.EngineKimi        // "kimi"
	BackendGrok        = agentsvc.EngineGrok        // "grok"
	BackendOpenCode    = agentsvc.EngineOpenCode    // "opencode"
	BackendPi          = agentsvc.EnginePi          // "pi" (legacy pi-acp bridge; native Pi runs via internal/agentsvc/pi)
)

// SupportedBackends lists all 6 supported ACP backend slugs in canonical order.
var SupportedBackends = []string{
	BackendAntigravity,
	BackendCursor,
	BackendKimi,
	BackendGrok,
	BackendOpenCode,
	BackendPi,
}

// BackendConfig configures launching one ACP backend binary.
type BackendConfig struct {
	Backend        string
	ExecutablePath string
	Args           []string
	Env            []string
}

// NormalizeBackend maps raw backend names, aliases (e.g. "agy", "cursor-agent"), or ProviderInstanceIDs
// (e.g. "acp:kimi", "acp:cursor", "acp:agy", "acp:opencode:work") to one of the canonical ACP backend slugs.
func NormalizeBackend(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(s, "acp:") {
		s = strings.TrimPrefix(s, "acp:")
		if idx := strings.IndexByte(s, ':'); idx >= 0 {
			s = s[:idx]
		}
	}
	switch s {
	case "agy", BackendAntigravity:
		return BackendAntigravity, true
	case "cursor-agent", BackendCursor:
		return BackendCursor, true
	case BackendKimi:
		return BackendKimi, true
	case BackendGrok:
		return BackendGrok, true
	case BackendOpenCode:
		return BackendOpenCode, true
	case BackendPi:
		return BackendPi, true
	default:
		return "", false
	}
}

// DefaultBackendConfig returns the standard stdio ACP launch specification for backend.
func DefaultBackendConfig(backend string) (BackendConfig, error) {
	norm, ok := NormalizeBackend(backend)
	if !ok {
		return BackendConfig{}, fmt.Errorf("unsupported ACP backend %q", backend)
	}
	switch norm {
	case BackendAntigravity:
		return BackendConfig{
			Backend:        BackendAntigravity,
			ExecutablePath: "agy",
			Args:           []string{"acp"},
		}, nil
	case BackendCursor:
		return BackendConfig{
			Backend:        BackendCursor,
			ExecutablePath: "cursor-agent",
			Args:           []string{"acp"},
		}, nil
	case BackendKimi:
		return BackendConfig{
			Backend:        BackendKimi,
			ExecutablePath: "kimi",
			Args:           []string{"acp"},
		}, nil
	case BackendGrok:
		return BackendConfig{
			Backend:        BackendGrok,
			ExecutablePath: "grok",
			Args:           []string{"agent", "--no-leader", "stdio"},
		}, nil
	case BackendOpenCode:
		return BackendConfig{
			Backend:        BackendOpenCode,
			ExecutablePath: "opencode",
			Args:           []string{"acp"},
		}, nil
	case BackendPi:
		return BackendConfig{
			Backend:        BackendPi,
			ExecutablePath: "pi",
			Args:           []string{"acp"},
		}, nil
	default:
		return BackendConfig{}, fmt.Errorf("unsupported ACP backend %q", backend)
	}
}

// RuntimeArgsForBackend returns runtime-mode-aware CLI launch arguments for an ACP backend.
func RuntimeArgsForBackend(backend, runtimeMode string) []string {
	norm, ok := NormalizeBackend(backend)
	if !ok {
		return nil
	}
	mode := agentsvc.NormalizeRuntimeMode(runtimeMode)
	if norm == BackendGrok {
		if mode == agentsvc.RuntimeModeFullAccess {
			return []string{"agent", "--no-leader", "--always-approve", "stdio"}
		}
		return []string{"agent", "--no-leader", "stdio"}
	}
	base, err := DefaultBackendConfig(norm)
	if err != nil {
		return nil
	}
	return base.Args
}

// BuildKongHTTPMCPServer builds an ACP native HTTP MCP server descriptor for agents that
// advertise `agentCapabilities.mcpCapabilities.http: true`, avoiding spawning an extra
// `kong __internal mcp-bridge` stdio subprocess.
func BuildKongHTTPMCPServer(endpointURL, bearerToken string) (map[string]any, bool) {
	ep := strings.TrimSpace(endpointURL)
	if ep == "" {
		return nil, false
	}
	headers := make([]map[string]string, 0, 1)
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		headers = append(headers, map[string]string{
			"name":  "Authorization",
			"value": "Bearer " + tok,
		})
	}
	return map[string]any{
		"type":    "http",
		"name":    "kong",
		"url":     ep,
		"headers": headers,
	}, true
}

// MCPServerEnvVar represents one ACP stdio MCP server environment binding.
type MCPServerEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServerStdio represents an ACP stdio MCP server entry attached on session/new,
// session/resume, or session/fork.
type MCPServerStdio struct {
	Type    string            `json:"type,omitempty"`
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     []MCPServerEnvVar `json:"env"`
}

// BuildKongMCPBridgeServer constructs the standard ACP stdio MCP server descriptor that
// invokes `kong __internal mcp-bridge --endpoint <url> --token-env KONG_MCP_TOKEN` while
// passing the bearer token solely via environment variable (never argv).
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
