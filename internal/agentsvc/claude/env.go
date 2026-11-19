//go:build !ios && !android

package claude

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ClaudeEntrypointValue is exported as CLAUDE_CODE_ENTRYPOINT for every Claude process launched by Kong.
const ClaudeEntrypointValue = "kong"

// InheritedHostSessionVars lists the 12 inherited Claude Code host session variables
// that must be stripped so spawned Claude processes never attach to a parent Claude session.
var InheritedHostSessionVars = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_HOST_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION",
	"CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_EXECPATH",
	"CLAUDE_CODE_DESKTOP_APP_VERSION",
	"CLAUDE_EFFORT",
	"CLAUDE_PID",
	"CLAUDE_AGENT_SDK_VERSION",
}

// EnvOptions configures per-instance Claude environment construction.
type EnvOptions struct {
	// ConfigDir isolates account credentials/settings via CLAUDE_CONFIG_DIR without mutating HOME.
	ConfigDir string
	// ConfiguredEnv supplies explicit per-instance environment overrides (e.g. configured ANTHROPIC_* vars).
	// Unconfigured inherited ANTHROPIC_* vars from BaseEnv are always stripped.
	ConfiguredEnv map[string]string
	// BaseEnv defaults to os.Environ() when nil.
	BaseEnv []string
}

// BuildCleanEnvironment constructs a clean subprocess environment for Claude Code:
//   - Preserves HOME untouched (keeping macOS Keychain access intact).
//   - Sets CLAUDE_CONFIG_DIR when opts.ConfigDir is non-empty.
//   - Sets CLAUDE_CODE_ENTRYPOINT=kong.
//   - Strips all 12 inherited CLAUDE* host session variables, CLAUDE_CODE_MODEL_CATALOG,
//     ELECTRON_RUN_AS_NODE, and all unconfigured inherited ANTHROPIC_* variables.
//   - Applies explicit opts.ConfiguredEnv entries afterward (never overwriting HOME).
func BuildCleanEnvironment(opts EnvOptions) []string {
	base := opts.BaseEnv
	if base == nil {
		base = os.Environ()
	}

	stripped := make(map[string]struct{}, len(InheritedHostSessionVars)+2)
	for _, name := range InheritedHostSessionVars {
		stripped[name] = struct{}{}
	}
	stripped["CLAUDE_CODE_MODEL_CATALOG"] = struct{}{}
	stripped["ELECTRON_RUN_AS_NODE"] = struct{}{}

	envMap := make(map[string]string, len(base)+4)
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		if _, drop := stripped[k]; drop {
			continue
		}
		if strings.HasPrefix(k, "ANTHROPIC_") {
			continue
		}
		envMap[k] = v
	}

	envMap["CLAUDE_CODE_ENTRYPOINT"] = ClaudeEntrypointValue

	if cfgDir := strings.TrimSpace(opts.ConfigDir); cfgDir != "" {
		resolved := expandLeadingTilde(cfgDir, envMap["HOME"])
		if abs, err := filepath.Abs(resolved); err == nil {
			resolved = abs
		}
		// Isolate accounts via CLAUDE_CONFIG_DIR; NEVER mutate HOME.
		envMap["CLAUDE_CONFIG_DIR"] = resolved
	}

	for k, v := range opts.ConfiguredEnv {
		key := strings.TrimSpace(k)
		if key == "" || key == "HOME" {
			continue
		}
		envMap[key] = v
	}

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func expandLeadingTilde(p, home string) string {
	if p == "" || p[0] != '~' {
		return p
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}
