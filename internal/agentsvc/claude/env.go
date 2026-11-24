//go:build !ios && !android

package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ClaudeEntrypointValue is exported as CLAUDE_CODE_ENTRYPOINT for every Claude process launched by Kong
// unless settings.json / managed-settings.json explicitly configures env.CLAUDE_CODE_ENTRYPOINT.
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
	// Cwd is optional; reserved for caller context (ReadSettingsEnv intentionally ignores project Cwd
	// for security parity with T3 Code ClaudeSkills.ts readClaudeSettingsEnv).
	Cwd string
	// ConfiguredEnv supplies explicit per-instance environment overrides (e.g. configured ANTHROPIC_* vars).
	// Unconfigured inherited ANTHROPIC_* vars from BaseEnv are always stripped.
	ConfiguredEnv map[string]string
	// DefaultOverrides supplies fallback caller-level flags (e.g. MCP_CONNECTION_NONBLOCKING=0)
	// applied ONLY when not already set in BaseEnv or ConfiguredEnv.
	DefaultOverrides map[string]string
	// ExtraOverrides supplies caller-level flags (e.g. MISE_OFFLINE=1, ENABLE_CLAUDEAI_MCP_SERVERS=false)
	// applied after ConfiguredEnv (still never overwriting HOME).
	ExtraOverrides map[string]string
	// StripKeys lists additional variable names to remove from BaseEnv (e.g. FORCE_CODE_TERMINAL for probes).
	StripKeys []string
	// BaseEnv defaults to os.Environ() when nil.
	BaseEnv []string
}

// BuildCleanEnvironment constructs a clean subprocess environment for Claude Code:
//   - Preserves HOME untouched (keeping macOS Keychain access intact).
//   - Sets CLAUDE_CONFIG_DIR when opts.ConfigDir is non-empty and not equal to default ~/.claude.
//   - Sets CLAUDE_CODE_ENTRYPOINT=kong unless settings.json configures env.CLAUDE_CODE_ENTRYPOINT.
//   - Strips all 12 inherited CLAUDE* host session variables, CLAUDE_CODE_MODEL_CATALOG,
//     ELECTRON_RUN_AS_NODE, and all unconfigured inherited ANTHROPIC_* variables.
//   - Applies explicit opts.ConfiguredEnv entries afterward (never overwriting HOME, expanding leading ~
//     on path-like values and case-folding keys on Windows).
func BuildCleanEnvironment(opts EnvOptions) []string {
	base := opts.BaseEnv
	if base == nil {
		base = os.Environ()
	}

	isWin := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if isWin {
			return strings.ToUpper(k)
		}
		return k
	}

	stripped := make(map[string]struct{}, len(InheritedHostSessionVars)+len(opts.StripKeys)+2)
	for _, name := range InheritedHostSessionVars {
		stripped[normKey(name)] = struct{}{}
	}
	stripped[normKey("CLAUDE_CODE_MODEL_CATALOG")] = struct{}{}
	stripped[normKey("ELECTRON_RUN_AS_NODE")] = struct{}{}
	for _, name := range opts.StripKeys {
		if n := strings.TrimSpace(name); n != "" {
			stripped[normKey(n)] = struct{}{}
		}
	}

	// Keep original key casing while deduplicating case-insensitively on Windows.
	type envEntry struct {
		key string
		val string
	}
	envMap := make(map[string]envEntry, len(base)+8)
	setEnv := func(k, v string) {
		nk := normKey(k)
		envMap[nk] = envEntry{key: k, val: v}
	}
	delEnv := func(k string) {
		delete(envMap, normKey(k))
	}
	getEnv := func(k string) string {
		if e, ok := envMap[normKey(k)]; ok {
			return e.val
		}
		return ""
	}

	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		nk := normKey(k)
		if _, drop := stripped[nk]; drop {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(k), "ANTHROPIC_") {
			continue
		}
		setEnv(k, v)
	}

	home := strings.TrimSpace(getEnv("HOME"))
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	if cfgDir := strings.TrimSpace(opts.ConfigDir); cfgDir != "" {
		resolved := expandLeadingTilde(cfgDir, home)
		if abs, err := filepath.Abs(resolved); err == nil {
			resolved = abs
		}
		defaultDir := ""
		if home != "" {
			defaultDir = filepath.Clean(filepath.Join(home, ".claude"))
		}
		if defaultDir != "" && filepath.Clean(resolved) == defaultDir {
			// Leave CLAUDE_CONFIG_DIR unset for the default ~/.claude dir so macOS Claude Code
			// reads the default "Claude Code-credentials" Keychain entry instead of a hashed slot.
			delEnv("CLAUDE_CONFIG_DIR")
		} else {
			// Isolate custom accounts via CLAUDE_CONFIG_DIR; NEVER mutate HOME.
			setEnv("CLAUDE_CONFIG_DIR", resolved)
		}
	} else {
		// Also avoid inheriting CLAUDE_CONFIG_DIR=~/.claude on macOS if it points to default home.
		if inherited := strings.TrimSpace(getEnv("CLAUDE_CONFIG_DIR")); inherited != "" && home != "" {
			if filepath.Clean(inherited) == filepath.Clean(filepath.Join(home, ".claude")) {
				delEnv("CLAUDE_CONFIG_DIR")
			}
		}
	}

	// Merge ConfiguredEnv BEFORE reading settings.json so CLAUDE_CONFIG_DIR in ConfiguredEnv is
	// respected when resolving settings.json and settings.json env.CLAUDE_CODE_ENTRYPOINT wins
	// (matching T3 Code ClaudeHome.ts:69-88).
	for k, v := range opts.ConfiguredEnv {
		key := strings.TrimSpace(k)
		if key == "" || strings.EqualFold(key, "HOME") {
			continue
		}
		if strings.HasPrefix(v, "~/") || strings.HasPrefix(v, `~\`) || v == "~" {
			v = expandLeadingTilde(v, home)
		}
		setEnv(key, v)
	}

	effectiveCfgDir := strings.TrimSpace(getEnv("CLAUDE_CONFIG_DIR"))
	if effectiveCfgDir == "" {
		effectiveCfgDir = ResolveConfigDir(opts.ConfigDir, base)
	}
	entrypoint := strings.TrimSpace(getEnv("CLAUDE_CODE_ENTRYPOINT"))
	if entrypoint == "" {
		entrypoint = ClaudeEntrypointValue
	}
	// Read user + managed settings only (never untrusted project .claude/settings.json).
	if settingsEnv := ReadSettingsEnv(effectiveCfgDir, ""); len(settingsEnv) > 0 {
		if ep := strings.TrimSpace(settingsEnv["CLAUDE_CODE_ENTRYPOINT"]); ep != "" {
			entrypoint = ep
		}
	}
	setEnv("CLAUDE_CODE_ENTRYPOINT", entrypoint)

	for k, v := range opts.DefaultOverrides {
		key := strings.TrimSpace(k)
		if key == "" || strings.EqualFold(key, "HOME") {
			continue
		}
		if _, exists := envMap[normKey(key)]; !exists {
			setEnv(key, v)
		}
	}
	for k, v := range opts.ExtraOverrides {
		key := strings.TrimSpace(k)
		if key == "" || strings.EqualFold(key, "HOME") {
			continue
		}
		setEnv(key, v)
	}

	keys := make([]string, 0, len(envMap))
	for nk := range envMap {
		keys = append(keys, nk)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, nk := range keys {
		e := envMap[nk]
		out = append(out, e.key+"="+e.val)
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

// StripJSONC strips // line comments, /* */ block comments, and trailing commas before } or ]
// while preserving string literals, matching T3 Code's lenient JSON settings reader.
func StripJSONC(raw []byte) []byte {
	// Strip UTF-8 BOM if present.
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	noComments := make([]byte, 0, len(raw))
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			noComments = append(noComments, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < len(raw) {
			if raw[i+1] == '/' {
				i += 2
				for i < len(raw) && raw[i] != '\n' {
					i++
				}
				if i < len(raw) {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if raw[i+1] == '*' {
				i += 2
				for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
					i++
				}
				i++ // skip '/'
				continue
			}
		}
		noComments = append(noComments, c)
	}

	// Second pass: remove trailing commas before '}' or ']'.
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// UnmarshalLenientJSON unmarshals JSON or JSONC (comments + trailing commas) into v.
func UnmarshalLenientJSON(raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err == nil {
		return nil
	}
	return json.Unmarshal(StripJSONC(raw), v)
}

// MainCheckoutRoot walks up from cwd to find the git repository root and, when cwd is a linked
// git worktree (`.git` is a file containing `gitdir: ...`), resolves the main checkout root via
// `commondir` (matching T3 Code ClaudeHome.ts mainCheckoutRoot / claudeLocalSettingsDirectory).
func MainCheckoutRoot(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	home, _ := os.UserHomeDir()
	homeClean := ""
	if home != "" {
		homeClean = filepath.Clean(home)
	}
	cur := filepath.Clean(dir)
	for {
		dotGit := filepath.Join(cur, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				if homeClean != "" && cur == homeClean {
					return ""
				}
				return cur
			}
			// Linked worktree: `.git` is a file containing a `gitdir: <path>` line (may be multiline).
			raw, rErr := os.ReadFile(dotGit)
			if rErr != nil {
				return ""
			}
			gitDir := ""
			for _, ln := range strings.Split(string(raw), "\n") {
				t := strings.TrimSpace(ln)
				if len(t) >= len("gitdir:") && strings.EqualFold(t[:len("gitdir:")], "gitdir:") {
					gitDir = strings.TrimSpace(t[len("gitdir:"):])
					break
				}
			}
			if gitDir == "" {
				return ""
			}
			if !filepath.IsAbs(gitDir) {
				gitDir = filepath.Clean(filepath.Join(cur, gitDir))
			}
			commonDir := gitDir
			if cdRaw, cErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
				cd := strings.TrimSpace(string(cdRaw))
				if cd != "" {
					if !filepath.IsAbs(cd) {
						commonDir = filepath.Clean(filepath.Join(gitDir, cd))
					} else {
						commonDir = filepath.Clean(cd)
					}
				}
			}
			if filepath.Base(commonDir) == ".git" {
				root := filepath.Dir(commonDir)
				if homeClean != "" && filepath.Clean(root) == homeClean {
					return ""
				}
				return root
			}
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func claudeManagedDirectories() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/ClaudeCode"}
	case "windows":
		var dirs []string
		pd := os.Getenv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		dirs = append(dirs, filepath.Join(pd, "ClaudeCode"))
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		pfDir := filepath.Join(pf, "ClaudeCode")
		if !strings.EqualFold(pfDir, dirs[0]) {
			dirs = append(dirs, pfDir)
		}
		return dirs
	default:
		return []string{"/etc/claude-code"}
	}
}

func claudeManagedDirectory() string {
	dirs := claudeManagedDirectories()
	if len(dirs) > 0 {
		return dirs[0]
	}
	return "/etc/claude-code"
}

// ManagedDirectory returns the primary platform-specific Claude Code enterprise managed settings directory.
func ManagedDirectory() string {
	return claudeManagedDirectory()
}

// HasManagedMCPConfig reports whether an enterprise managed-mcp.json exists on this host.
// When present, Claude Code rejects `--strict-mcp-config`, so callers must omit that flag.
func HasManagedMCPConfig() bool {
	for _, dir := range claudeManagedDirectories() {
		p := filepath.Join(dir, "managed-mcp.json")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func claudeSettingsFiles(configDir, cwd string) []string {
	var paths []string
	seen := make(map[string]bool)
	addPath := func(p string) {
		clean := filepath.Clean(p)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		paths = append(paths, clean)
	}
	if dir := strings.TrimSpace(configDir); dir != "" {
		addPath(filepath.Join(dir, "settings.json"))
		addPath(filepath.Join(dir, "remote-settings.json"))
	}
	if c := strings.TrimSpace(cwd); c != "" {
		addPath(filepath.Join(c, ".claude", "settings.json"))
		addPath(filepath.Join(c, ".claude", "settings.local.json"))
		if mainRoot := MainCheckoutRoot(c); mainRoot != "" && filepath.Clean(mainRoot) != filepath.Clean(c) {
			addPath(filepath.Join(mainRoot, ".claude", "settings.local.json"))
		}
	}
	for _, managedDir := range claudeManagedDirectories() {
		addPath(filepath.Join(managedDir, "managed-settings.json"))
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
				addPath(filepath.Join(managedDir, "managed-settings.d", n))
			}
		}
	}
	return paths
}

func stringifySettingsScalar(v any) (string, bool) {
	switch tv := v.(type) {
	case string:
		return tv, true
	case bool:
		return strconv.FormatBool(tv), true
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64), true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	case json.Number:
		return tv.String(), true
	default:
		return "", false
	}
}

// ReadSettingsEnv merges the `env` maps from Claude Code's trusted user + managed settings hierarchy
// (deliberately excluding untrusted project `.claude/settings.json` for security parity with T3 Code).
func ReadSettingsEnv(configDir, _ string) map[string]string {
	return readSettingsEnvFiles(claudeSettingsFiles(configDir, ""))
}

// ReadAllSettingsEnv merges the `env` maps from the full settings hierarchy including cwd/worktree,
// used only for non-privilege checks like ENABLE_TOOL_SEARCH and autoCompactWindow resolution.
func ReadAllSettingsEnv(configDir, cwd string) map[string]string {
	return readSettingsEnvFiles(claudeSettingsFiles(configDir, cwd))
}

func readSettingsEnvFiles(paths []string) map[string]string {
	out := make(map[string]string)
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]any `json:"env"`
		}
		if UnmarshalLenientJSON(raw, &doc) != nil {
			continue
		}
		for k, rawVal := range doc.Env {
			ck := strings.TrimSpace(k)
			if ck == "" {
				continue
			}
			if s, ok := stringifySettingsScalar(rawVal); ok {
				out[ck] = s
			}
		}
	}
	return out
}

// ResolveSettingsAutoCompactWindow resolves the effective auto-compact window from Claude settings
// hierarchy, launch-arg settings, and environment variables (matching T3 Code resolveAutoCompactWindow):
// returns -1 when compaction is explicitly disabled, >0 when overridden, or 0 for CLI default.
func ResolveSettingsAutoCompactWindow(configDir, cwd, model string, env []string, launchSettings ...map[string]any) int64 {
	checkDisabled := func(k, v string) bool {
		lv := strings.ToLower(strings.TrimSpace(v))
		return lv == "1" || lv == "true" || lv == "yes"
	}
	var windowVal int64
	disabled := false
	applyDoc := func(doc map[string]any) {
		if doc == nil {
			return
		}
		if v, ok := doc["autoCompactEnabled"].(bool); ok && !v {
			disabled = true
		}
		if v, ok := doc["autoCompactWindow"]; ok {
			if n, okN := parsePositiveInt64(v); okN {
				windowVal = n
			}
		}
		if ms, ok := doc["modelSettings"].(map[string]any); ok && strings.TrimSpace(model) != "" {
			lowModel := strings.ToLower(strings.TrimSpace(model))
			for mk, mv := range ms {
				if !strings.EqualFold(strings.TrimSpace(mk), lowModel) {
					continue
				}
				if sub, okSub := mv.(map[string]any); okSub {
					if v, okW := sub["autoCompactWindow"]; okW {
						if n, okN := parsePositiveInt64(v); okN {
							windowVal = n
						}
					}
				}
			}
		}
		if envObj, ok := doc["env"].(map[string]any); ok {
			for k, rv := range envObj {
				s, okS := stringifySettingsScalar(rv)
				if !okS {
					continue
				}
				ku := strings.ToUpper(strings.TrimSpace(k))
				if (ku == "DISABLE_COMPACT" || ku == "DISABLE_AUTO_COMPACT") && checkDisabled(ku, s) {
					disabled = true
				}
				if ku == "CLAUDE_CODE_AUTO_COMPACT_WINDOW" {
					if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && n > 0 {
						windowVal = n
					}
				}
			}
		}
	}
	for _, p := range claudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]any
		if UnmarshalLenientJSON(raw, &doc) == nil {
			applyDoc(doc)
		}
	}
	for _, ls := range launchSettings {
		applyDoc(ls)
	}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		ku := strings.ToUpper(strings.TrimSpace(k))
		if (ku == "DISABLE_COMPACT" || ku == "DISABLE_AUTO_COMPACT") && checkDisabled(ku, v) {
			disabled = true
		}
		if ku == "CLAUDE_CODE_AUTO_COMPACT_WINDOW" {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
				windowVal = n
			}
		}
	}
	if disabled {
		return -1
	}
	return windowVal
}

func parsePositiveInt64(v any) (int64, bool) {
	switch tv := v.(type) {
	case float64:
		if tv > 0 {
			return int64(tv), true
		}
	case int:
		if tv > 0 {
			return int64(tv), true
		}
	case int64:
		if tv > 0 {
			return tv, true
		}
	case json.Number:
		if n, err := tv.Int64(); err == nil && n > 0 {
			return n, true
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil && n > 0 {
			return n, true
		}
	}
	return 0, false
}

// ReadLaunchArgSettings loads inline JSON or a JSON/JSONC file specified via `--settings` in launch args.
func ReadLaunchArgSettings(val, cwd string) map[string]any {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return nil
	}
	var raw []byte
	if strings.HasPrefix(trimmed, "{") {
		raw = []byte(trimmed)
	} else {
		p := resolveLaunchArgPath(trimmed, cwd)
		if p == "" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		raw = data
	}
	var m map[string]any
	if UnmarshalLenientJSON(raw, &m) != nil {
		return nil
	}
	return m
}

func inspectBypassMap(m map[string]any, avail *BypassAvailability) {
	if m == nil {
		return
	}
	if v, ok := m["disableBypassPermissionsMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
		avail.BypassDisabled = true
	}
	if v, ok := m["disableAutoMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
		avail.AutoDisabled = true
	}
	if perms, ok := m["permissions"].(map[string]any); ok {
		if v, ok := perms["disableBypassPermissionsMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
			avail.BypassDisabled = true
		}
		if v, ok := perms["disableAutoMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
			avail.AutoDisabled = true
		}
	}
}

// ResolveBypassAvailability inspects Claude Code settings, enterprise managed policies,
// and optional parsed `--settings` launch-arg objects to determine whether bypassPermissions
// or auto mode has been disabled. Fails CLOSED (BypassDisabled=true) if an existing settings
// file cannot be read or parsed, matching T3 Code ClaudeAdapterV2.ts:6263-6269.
func ResolveBypassAvailability(configDir, cwd string, launchSettings ...map[string]any) BypassAvailability {
	var avail BypassAvailability
	for _, p := range claudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			avail.BypassDisabled = true
			continue
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var doc map[string]any
		if UnmarshalLenientJSON(raw, &doc) != nil {
			avail.BypassDisabled = true
			continue
		}
		inspectBypassMap(doc, &avail)
	}
	for _, ls := range launchSettings {
		inspectBypassMap(ls, &avail)
	}
	return avail
}

// ModelSettingsFingerprint computes a deterministic fingerprint of model-routing-sensitive settings
// (`availableModels`, `modelOverrides`, and env vars matching ANTHROPIC_*, CLAUDE_CODE_USE_*, AWS_*,
// CLOUD_ML_*, VERTEX_*) across the Claude settings hierarchy plus optional launch-arg settings.
// Matches T3 Code ClaudeCodeModelRoutes.ts `claudeModelSettingsKey` so global probe routes are only
// applied to a turn when the turn's effective cwd settings match the probe's settings.
func ModelSettingsFingerprint(configDir, cwd string, launchSettings ...map[string]any) string {
	type snapshot struct {
		AvailableModels any               `json:"availableModels,omitempty"`
		ModelOverrides  any               `json:"modelOverrides,omitempty"`
		Env             map[string]string `json:"env,omitempty"`
	}
	snap := snapshot{Env: make(map[string]string)}
	applyDoc := func(doc map[string]any) {
		if doc == nil {
			return
		}
		if v, ok := doc["availableModels"]; ok {
			snap.AvailableModels = v
		}
		if v, ok := doc["modelOverrides"]; ok {
			snap.ModelOverrides = v
		}
		if envObj, ok := doc["env"].(map[string]any); ok {
			for k, rv := range envObj {
				ku := strings.ToUpper(strings.TrimSpace(k))
				if strings.HasPrefix(ku, "ANTHROPIC_") ||
					strings.HasPrefix(ku, "CLAUDE_CODE_USE_") ||
					strings.HasPrefix(ku, "AWS_") ||
					strings.HasPrefix(ku, "CLOUD_ML_") ||
					strings.HasPrefix(ku, "VERTEX_") {
					if s, okS := stringifySettingsScalar(rv); okS {
						snap.Env[ku] = s
					}
				}
			}
		}
	}
	for _, p := range claudeSettingsFiles(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]any
		if UnmarshalLenientJSON(raw, &doc) == nil {
			applyDoc(doc)
		}
	}
	for _, ls := range launchSettings {
		applyDoc(ls)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// HasLaunchSettingsModelOverride reports whether launch-arg settings override model routing fields.
func HasLaunchSettingsModelOverride(launchSettings map[string]any) bool {
	if launchSettings == nil {
		return false
	}
	if _, ok := launchSettings["availableModels"]; ok {
		return true
	}
	if _, ok := launchSettings["modelOverrides"]; ok {
		return true
	}
	if envObj, ok := launchSettings["env"].(map[string]any); ok {
		for k := range envObj {
			ku := strings.ToUpper(strings.TrimSpace(k))
			if strings.HasPrefix(ku, "ANTHROPIC_") ||
				strings.HasPrefix(ku, "CLAUDE_CODE_USE_") ||
				strings.HasPrefix(ku, "AWS_") ||
				strings.HasPrefix(ku, "CLOUD_ML_") ||
				strings.HasPrefix(ku, "VERTEX_") {
				return true
			}
		}
	}
	return false
}

// ResolveExecutablePath unwraps Windows launcher shims (.cmd/.bat/.ps1) to the underlying
// native binary or cli.js entry point (matching T3 Code ClaudeExecutable.ts).
func ResolveExecutablePath(binPath string) string {
	trimmed := strings.TrimSpace(binPath)
	if trimmed == "" {
		return ""
	}
	if runtime.GOOS != "windows" {
		return trimmed
	}
	// Resolve bare command names via PATH/PATHEXT before shim unwrapping.
	if !strings.ContainsAny(trimmed, `/\`) {
		if found, err := lookPathWindows(trimmed); err == nil && found != "" {
			trimmed = found
		}
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	if ext != ".cmd" && ext != ".bat" && ext != ".ps1" {
		return trimmed
	}
	dir := filepath.Dir(trimmed)
	candidates := []string{
		filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"),
		filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js"),
		filepath.Join(dir, "..", "Packages", "Anthropic.ClaudeCode_Microsoft.Winget.Source_8wekyb3d8bbwe", "claude.exe"),
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return trimmed
}

func lookPathWindows(name string) (string, error) {
	pathEnv := os.Getenv("PATH")
	if pathEnv == "" {
		return "", os.ErrNotExist
	}
	exts := []string{".exe", ".cmd", ".bat", ".ps1"}
	if raw := os.Getenv("PATHEXT"); raw != "" {
		var parsed []string
		for _, e := range strings.Split(raw, ";") {
			e = strings.TrimSpace(e)
			if e != "" {
				parsed = append(parsed, strings.ToLower(e))
			}
		}
		if len(parsed) > 0 {
			exts = parsed
		}
	}
	hasExt := filepath.Ext(name) != ""
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		if hasExt {
			cand := filepath.Join(dir, name)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, nil
			}
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, name+ext)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, nil
			}
		}
	}
	return "", os.ErrNotExist
}

// ResolveLaunchCommand returns the executable and any leading wrapper arguments needed to invoke
// exePath safely on the host platform (e.g., running unwrapped `.js`/`.mjs`/`.cjs` entry points via `node`).
func ResolveLaunchCommand(binPath string) (exe string, prefixArgs []string) {
	resolved := ResolveExecutablePath(binPath)
	if resolved == "" {
		return "claude", nil
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == ".js" || ext == ".mjs" || ext == ".cjs" {
		// Look for a sibling node binary first, then fall back to `node` on PATH.
		nodeBin := "node"
		if runtime.GOOS == "windows" {
			sib := filepath.Join(filepath.Dir(resolved), "node.exe")
			if info, err := os.Stat(sib); err == nil && !info.IsDir() {
				nodeBin = sib
			}
		}
		return nodeBin, []string{resolved}
	}
	return resolved, nil
}

// ResolveBinaryRealPath resolves symlinks for binPath so live sessions can detect on-disk
// Claude Code CLI binary upgrades (matching T3 Code #41086 claudeProgramWasReplaced).
func ResolveBinaryRealPath(binPath string) string {
	p := ResolveExecutablePath(binPath)
	if p == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil && strings.TrimSpace(resolved) != "" {
		return resolved
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// FormatEnvDebug returns sorted non-secret keys for diagnostics without exposing secrets.
func FormatEnvDebug(env []string) string {
	keys := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return fmt.Sprintf("[%d vars]", len(keys))
}
