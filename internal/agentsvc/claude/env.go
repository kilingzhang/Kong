//go:build !ios && !android

package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ClaudeEntrypointValue is exported as CLAUDE_CODE_ENTRYPOINT for every Claude process launched by Kong.
const ClaudeEntrypointValue = "kong"

// BypassAvailability reflects whether Claude settings / managed policies allow bypassPermissions or auto mode.
type BypassAvailability struct {
	BypassDisabled bool
	AutoDisabled   bool
}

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

// ResolveConfigDir returns the effective CLAUDE_CONFIG_DIR path for a Claude instance.
func ResolveConfigDir(configDir string, baseEnv []string) string {
	home := ""
	inherited := ""
	env := baseEnv
	if env == nil {
		env = os.Environ()
	}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			switch k {
			case "HOME":
				home = strings.TrimSpace(v)
			case "CLAUDE_CONFIG_DIR":
				inherited = strings.TrimSpace(v)
			}
		}
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if cfg := strings.TrimSpace(configDir); cfg != "" {
		resolved := expandLeadingTilde(cfg, home)
		if abs, err := filepath.Abs(resolved); err == nil {
			return abs
		}
		return resolved
	}
	if inherited != "" {
		if abs, err := filepath.Abs(inherited); err == nil {
			return abs
		}
		return inherited
	}
	if home != "" {
		return filepath.Join(home, ".claude")
	}
	return ""
}

func claudeManagedDirectory() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		return filepath.Join(pf, "ClaudeCode")
	default:
		return "/etc/claude-code"
	}
}

// HasManagedMCPConfig reports whether an enterprise managed-mcp.json exists on this host.
// When present, Claude Code rejects `--strict-mcp-config`, so callers must omit that flag.
func HasManagedMCPConfig() bool {
	p := filepath.Join(claudeManagedDirectory(), "managed-mcp.json")
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func claudeSettingsFiles(configDir, cwd string) []string {
	var paths []string
	if dir := strings.TrimSpace(configDir); dir != "" {
		paths = append(paths, filepath.Join(dir, "settings.json"))
		paths = append(paths, filepath.Join(dir, "remote-settings.json"))
	}
	if c := strings.TrimSpace(cwd); c != "" {
		paths = append(paths,
			filepath.Join(c, ".claude", "settings.json"),
			filepath.Join(c, ".claude", "settings.local.json"),
		)
	}
	managedDir := claudeManagedDirectory()
	paths = append(paths, filepath.Join(managedDir, "managed-settings.json"))
	if dropIns, err := os.ReadDir(filepath.Join(managedDir, "managed-settings.d")); err == nil {
		var names []string
		for _, e := range dropIns {
			n := e.Name()
			if !e.IsDir() && strings.HasSuffix(n, ".json") && !strings.HasPrefix(n, ".") {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		for _, n := range names {
			paths = append(paths, filepath.Join(managedDir, "managed-settings.d", n))
		}
	}
	return paths
}

// ReadSettingsEnv merges the `env` maps from Claude Code's settings hierarchy (lowest precedence first).
func ReadSettingsEnv(configDir, cwd string) map[string]string {
	out := make(map[string]string)
	for _, p := range claudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		for k, v := range doc.Env {
			if strings.TrimSpace(k) != "" {
				out[k] = v
			}
		}
	}
	return out
}

// ResolveBypassAvailability inspects Claude Code settings and enterprise managed policies to
// determine whether bypassPermissions or auto mode has been disabled.
func ResolveBypassAvailability(configDir, cwd string) BypassAvailability {
	var avail BypassAvailability
	for _, p := range claudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Permissions *struct {
				DisableBypassPermissionsMode string `json:"disableBypassPermissionsMode"`
				DisableAutoMode              string `json:"disableAutoMode"`
			} `json:"permissions"`
			DisableBypassPermissionsMode string `json:"disableBypassPermissionsMode"`
			DisableAutoMode              string `json:"disableAutoMode"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(doc.DisableBypassPermissionsMode), "disable") ||
			(doc.Permissions != nil && strings.EqualFold(strings.TrimSpace(doc.Permissions.DisableBypassPermissionsMode), "disable")) {
			avail.BypassDisabled = true
		}
		if strings.EqualFold(strings.TrimSpace(doc.DisableAutoMode), "disable") ||
			(doc.Permissions != nil && strings.EqualFold(strings.TrimSpace(doc.Permissions.DisableAutoMode), "disable")) {
			avail.AutoDisabled = true
		}
	}
	return avail
}
