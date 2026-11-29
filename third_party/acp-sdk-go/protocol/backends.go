package protocol

import (
	"fmt"
	"strings"
)

// Canonical ACP backend slugs supported over standard stdio JSON-RPC.
const (
	BackendAntigravity = "antigravity" // alias: "agy"
	BackendCursor      = "cursor"      // alias: "cursor-agent"
	BackendKimi        = "kimi"
	BackendGrok        = "grok"
	BackendOpenCode    = "opencode"
	BackendPi          = "pi"
)

// SupportedBackends lists canonical ACP backend slugs in display/lookup order.
var SupportedBackends = []string{
	BackendAntigravity,
	BackendCursor,
	BackendKimi,
	BackendGrok,
	BackendOpenCode,
	BackendPi,
}

// BackendConfig describes how to launch one ACP backend binary.
type BackendConfig struct {
	Backend        string
	ExecutablePath string
	Args           []string
	Env            []string
}

// NormalizeBackend maps raw backend names, aliases (e.g. "agy", "cursor-agent"), or instance IDs
// (e.g. "acp:kimi", "acp:opencode:work") to a canonical ACP backend slug.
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

// DefaultBackendConfig returns the standard stdio ACP launch configuration for backend.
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

// RuntimeArgsForBackend returns runtime-mode-aware CLI launch arguments for backend.
func RuntimeArgsForBackend(backend, runtimeMode string) []string {
	norm, ok := NormalizeBackend(backend)
	if !ok {
		return nil
	}
	mode := NormalizeRuntimeMode(runtimeMode)
	if norm == BackendGrok {
		if mode == RuntimeModeFullAccess {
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
