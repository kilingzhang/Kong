package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const (
	// DefaultEntrypoint sets CLAUDE_CODE_ENTRYPOINT unless overridden by caller or settings.json.
	DefaultEntrypoint = "claude-sdk-go"

	RuntimeModeFullAccess     = "full-access"
	RuntimeModeAuto           = "auto"
	RuntimeModeWorkspaceWrite = "workspace-write"
	RuntimeModeReadOnly       = "read-only"
	// RuntimeModeReviewed asks the host before every action that is not plain reading.
	RuntimeModeReviewed = "reviewed"

	LimitSourceManagedSettings = "managed-settings"
	LimitSourceUserSettings    = "user-settings"
	LimitSourceProjectSettings = "project-settings"
	LimitSourceSettings        = "settings"
)

// NormalizeRuntimeMode maps raw permission mode strings onto canonical runtime mode values.
func NormalizeRuntimeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuntimeModeReadOnly, "plan":
		return RuntimeModeReadOnly
	case RuntimeModeWorkspaceWrite, "acceptedits":
		return RuntimeModeWorkspaceWrite
	case RuntimeModeAuto:
		return RuntimeModeAuto
	case RuntimeModeReviewed:
		return RuntimeModeReviewed
	case RuntimeModeFullAccess, "danger-full-access", "bypasspermissions", "bypass", "":
		return RuntimeModeFullAccess
	default:
		return RuntimeModeFullAccess
	}
}

// BypassAvailability captures whether Claude Code settings disable `bypassPermissions` or `auto` mode.
type BypassAvailability struct {
	BypassDisabled         bool
	AutoDisabled           bool
	BypassExplicitDisabled bool
	BypassSource           string
	AutoSource             string
}

// InheritedHostSessionVars lists host Claude Code session variables stripped from child processes.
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
	// Entrypoint sets CLAUDE_CODE_ENTRYPOINT (defaults to DefaultEntrypoint when empty).
	Entrypoint string
	// ConfigDir isolates account credentials/settings via CLAUDE_CONFIG_DIR without mutating HOME.
	ConfigDir string
	// Cwd is reserved for caller context; ReadSettingsEnv intentionally excludes project Cwd.
	Cwd string
	// ConfiguredEnv supplies explicit per-instance overrides; inherited ANTHROPIC_* vars are stripped first.
	ConfiguredEnv map[string]string
	// DefaultOverrides supplies fallback variables applied only when absent from BaseEnv/ConfiguredEnv.
	DefaultOverrides map[string]string
	// ExtraOverrides supplies caller-level flags applied last (never overwriting HOME).
	ExtraOverrides map[string]string
	// StripKeys lists additional env var names to remove from BaseEnv.
	StripKeys []string
	// BaseEnv defaults to os.Environ() when nil.
	BaseEnv []string
}

// BuildCleanEnvironment constructs an isolated subprocess environment for Claude Code while
// keeping HOME intact for macOS Keychain access, stripping host session vars and unconfigured
// ANTHROPIC_* vars, and honoring settings.json env.CLAUDE_CODE_ENTRYPOINT.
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
			delEnv("CLAUDE_CONFIG_DIR")
		} else {
			setEnv("CLAUDE_CONFIG_DIR", resolved)
		}
	} else {
		if inherited := strings.TrimSpace(getEnv("CLAUDE_CONFIG_DIR")); inherited != "" && home != "" {
			if filepath.Clean(inherited) == filepath.Clean(filepath.Join(home, ".claude")) {
				delEnv("CLAUDE_CONFIG_DIR")
			}
		}
	}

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
		entrypoint = strings.TrimSpace(opts.Entrypoint)
	}
	if entrypoint == "" {
		entrypoint = DefaultEntrypoint
	}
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

// ReadSettingsEnv merges `env` from user + managed settings only, excluding project Cwd.
func ReadSettingsEnv(configDir, _ string) map[string]string {
	return readSettingsEnvFiles(SettingsFiles(configDir, ""))
}

// ReadAllSettingsEnv merges `env` across the full settings hierarchy including cwd/worktree.
func ReadAllSettingsEnv(configDir, cwd string) map[string]string {
	return readSettingsEnvFiles(SettingsFiles(configDir, cwd))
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
			if s, ok := StringifySettingsScalar(rawVal); ok {
				out[ck] = s
			}
		}
	}
	return out
}

// ResolveSettingsAutoCompactWindow resolves the effective auto-compact window:
// -1 when explicitly disabled, >0 when overridden, or 0 for the CLI default.
func ResolveSettingsAutoCompactWindow(configDir, cwd, model string, env []string, launchSettings ...map[string]any) int64 {
	checkDisabled := func(v string) bool {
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
				s, okS := StringifySettingsScalar(rv)
				if !okS {
					continue
				}
				ku := strings.ToUpper(strings.TrimSpace(k))
				if (ku == "DISABLE_COMPACT" || ku == "DISABLE_AUTO_COMPACT") && checkDisabled(s) {
					disabled = true
				}
				if ku == "CLAUDE_CODE_AUTO_COMPACT_WINDOW" {
					if n, ok := parseClaudeEnvTokenCount(s); ok {
						windowVal = n
					}
				}
			}
		}
	}
	for _, p := range SettingsFiles(configDir, cwd) {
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
		if (ku == "DISABLE_COMPACT" || ku == "DISABLE_AUTO_COMPACT") && checkDisabled(v) {
			disabled = true
		}
		if ku == "CLAUDE_CODE_AUTO_COMPACT_WINDOW" {
			if n, ok := parseClaudeEnvTokenCount(v); ok {
				windowVal = n
			}
		}
	}
	if disabled {
		return -1
	}
	return windowVal
}

// parseClaudeEnvTokenCount reads a token-count environment value the way Claude Code does:
// trimmed, with an optional `k` (1,000) or `m` (1,000,000) suffix, as in "400k" or "1M".
// The suffix applies to environment values only, not to the autoCompactWindow settings keys.
func parseClaudeEnvTokenCount(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	multiplier := int64(1)
	switch strings.ToLower(trimmed[len(trimmed)-1:]) {
	case "k":
		multiplier = 1000
		trimmed = trimmed[:len(trimmed)-1]
	case "m":
		multiplier = 1_000_000
		trimmed = trimmed[:len(trimmed)-1]
	}
	n, err := strconv.ParseInt(strings.TrimSpace(trimmed), 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/multiplier {
		return 0, false
	}
	return n * multiplier, true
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

// ReadLaunchArgSettings loads inline JSON or a JSON/JSONC file specified via `--settings`.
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

var limitSourceOrder = []string{
	LimitSourceManagedSettings,
	LimitSourceUserSettings,
	LimitSourceProjectSettings,
	LimitSourceSettings,
}

func pickBroadestLimitSource(existing, next string) string {
	if existing == "" {
		return next
	}
	if next == "" {
		return existing
	}
	idxA := len(limitSourceOrder)
	idxB := len(limitSourceOrder)
	for i, s := range limitSourceOrder {
		if s == existing {
			idxA = i
		}
		if s == next {
			idxB = i
		}
	}
	if idxB < idxA {
		return next
	}
	return existing
}

func classifySettingsSource(path, configDir, cwd string) string {
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if cleanPath == "" {
		return LimitSourceSettings
	}
	for _, mDir := range ManagedDirectories() {
		rel, err := filepath.Rel(filepath.Clean(mDir), cleanPath)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return LimitSourceManagedSettings
		}
	}
	if dir := strings.TrimSpace(configDir); dir != "" && cleanPath == filepath.Clean(filepath.Join(dir, "remote-settings.json")) {
		return LimitSourceManagedSettings
	}
	if c := strings.TrimSpace(cwd); c != "" {
		for _, projFile := range []string{
			filepath.Join(c, ".claude", "settings.json"),
			filepath.Join(c, ".claude", "settings.local.json"),
		} {
			if cleanPath == filepath.Clean(projFile) {
				return LimitSourceProjectSettings
			}
		}
		if mainRoot := MainCheckoutRoot(c); mainRoot != "" && cleanPath == filepath.Clean(filepath.Join(mainRoot, ".claude", "settings.local.json")) {
			return LimitSourceProjectSettings
		}
	}
	if dir := strings.TrimSpace(configDir); dir != "" && cleanPath == filepath.Clean(filepath.Join(dir, "settings.json")) {
		return LimitSourceUserSettings
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && cleanPath == filepath.Clean(filepath.Join(home, ".claude", "settings.json")) {
		return LimitSourceUserSettings
	}
	return LimitSourceSettings
}

func inspectBypassMapWithSource(m map[string]any, source string, avail *BypassAvailability) {
	if m == nil {
		return
	}
	if v, ok := m["disableBypassPermissionsMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
		avail.BypassDisabled = true
		avail.BypassExplicitDisabled = true
		avail.BypassSource = pickBroadestLimitSource(avail.BypassSource, source)
	}
	if v, ok := m["disableAutoMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
		avail.AutoDisabled = true
		avail.AutoSource = pickBroadestLimitSource(avail.AutoSource, source)
	}
	if perms, ok := m["permissions"].(map[string]any); ok {
		if v, ok := perms["disableBypassPermissionsMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
			avail.BypassDisabled = true
			avail.BypassExplicitDisabled = true
			avail.BypassSource = pickBroadestLimitSource(avail.BypassSource, source)
		}
		if v, ok := perms["disableAutoMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "disable") {
			avail.AutoDisabled = true
			avail.AutoSource = pickBroadestLimitSource(avail.AutoSource, source)
		}
	}
}

// InspectBypassMap updates avail from an already-parsed settings map.
func InspectBypassMap(m map[string]any, avail *BypassAvailability) {
	inspectBypassMapWithSource(m, LimitSourceSettings, avail)
}

// ResolveBypassAvailability inspects Claude Code settings, managed policies, and optional
// launch-arg `--settings` maps to check if bypassPermissions or auto mode is disabled.
func ResolveBypassAvailability(configDir, cwd string, launchSettings ...map[string]any) BypassAvailability {
	var avail BypassAvailability
	for _, p := range SettingsFiles(configDir, cwd) {
		src := classifySettingsSource(p, configDir, cwd)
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
		inspectBypassMapWithSource(doc, src, &avail)
	}
	for _, ls := range launchSettings {
		inspectBypassMapWithSource(ls, LimitSourceUserSettings, &avail)
	}
	return avail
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

// ResolveExecutablePath unwraps Windows launcher shims (.cmd/.bat/.ps1) when present.
func ResolveExecutablePath(binPath string) string {
	trimmed := strings.TrimSpace(binPath)
	if trimmed == "" {
		return ""
	}
	if runtime.GOOS != "windows" {
		return trimmed
	}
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

// ResolveLaunchCommand returns the executable and any leading runtime arguments (e.g., node for .js).
func ResolveLaunchCommand(binPath string) (exe string, prefixArgs []string) {
	resolved := ResolveExecutablePath(binPath)
	if resolved == "" {
		return "claude", nil
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == ".js" || ext == ".mjs" || ext == ".cjs" {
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

// ResolveBinaryRealPath resolves symlinks for binPath to detect on-disk CLI replacements.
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

// FormatEnvDebug summarizes env var count without exposing secret values.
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
