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
	BackendKimi        = agentsvc.EngineKimi        // "kimi"
	BackendGrok        = agentsvc.EngineGrok        // "grok"
	BackendOpenCode    = agentsvc.EngineOpenCode    // "opencode"
	BackendPi          = agentsvc.EnginePi          // "pi"
)

// SupportedBackends lists all 5 supported ACP backend slugs in canonical order.
var SupportedBackends = []string{
	BackendAntigravity,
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

// NormalizeBackend maps raw backend names, aliases (e.g. "agy"), or ProviderInstanceIDs
// (e.g. "acp:kimi", "acp:agy", "acp:opencode:work") to one of the 5 canonical ACP backend slugs.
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
			Args:           []string{"acp"},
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
