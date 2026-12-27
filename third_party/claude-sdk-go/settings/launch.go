package settings

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kilingzhang/claude-sdk-go/transport"
)

// LaunchParams collects structured inputs converted into Claude CLI stream-json arguments.
type LaunchParams struct {
	ExecutablePath    string
	ConfigDir         string
	Cwd               string
	Env               []string
	Model             string
	WireModel         string // Optional pre-formatted CLI --model string (including e.g. [1m]).
	Effort            string
	CLIEffort         string // Optional caller-normalized CLI effortLevel.
	EffortResolved    bool   // When true, uses CLIEffort directly without default Effort normalization.
	FastMode          bool
	FastModeSet       bool
	Ultracode         bool
	ContextWindow     string
	AlwaysThinking    *bool
	AutoCompactWindow int64
	PromptSuggestions bool
	LaunchArgs        string
	// ProjectSettings are settings of the project that the CLI does not find by
	// itself. Those of LaunchArgs win over them, and lists of both count.
	ProjectSettings map[string]any
	// SettingsWithheld tells that Cwd does not show the project's settings
	// files, so nobody has to look for them there.
	SettingsWithheld   bool
	CustomModels       []string
	RuntimeMode        string
	BypassAvailability BypassAvailability
	AllowedTools       []string
	DisallowedTools    []string
	// NoBuiltinTools starts the CLI without its own tools: no shell, files,
	// or web. The tools of its MCP servers stay.
	NoBuiltinTools        bool
	AdditionalDirs        []string
	PluginDirs            []string
	SessionID             string
	ResumeNativeSessionID string
	ResumeSessionAt       string
	ForkSession           bool
	DeveloperInstructions string
	// SystemPrompt takes the place of the CLI's own system prompt.
	SystemPrompt         string
	NoSessionPersistence bool
	SettingSources       string
}

// RuntimeModeToPermissionMode maps a canonical runtime mode to Claude CLI
// permissionMode and allowDangerouslySkipPermissions settings.
func RuntimeModeToPermissionMode(mode string) (permissionMode string, allowDangerouslySkip bool) {
	return RuntimeModeToPermissionModeWithPolicy(mode, BypassAvailability{})
}

// RuntimeModeToPermissionModeWithPolicy maps a runtime mode while honoring enterprise
// disableBypassPermissionsMode / disableAutoMode settings.
func RuntimeModeToPermissionModeWithPolicy(mode string, avail BypassAvailability) (permissionMode string, allowDangerouslySkip bool) {
	switch NormalizeRuntimeMode(mode) {
	case RuntimeModeReadOnly:
		return "plan", false
	case RuntimeModeWorkspaceWrite:
		return "acceptEdits", false
	case RuntimeModeReviewed:
		return "default", false
	case RuntimeModeAuto:
		if avail.AutoDisabled {
			return "default", false
		}
		return "auto", false
	default:
		if avail.BypassDisabled {
			if avail.AutoDisabled {
				return "default", false
			}
			return "auto", false
		}
		return "bypassPermissions", true
	}
}

func defaultNormalizeCLIEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "default", "ultrathink":
		return ""
	case "ultracode":
		return "xhigh"
	default:
		return strings.ToLower(strings.TrimSpace(effort))
	}
}

func defaultApplyContextWindowSuffix(model, contextWindow string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(contextWindow), "1m") && !strings.HasSuffix(strings.ToLower(m), "[1m]") {
		return m + "[1m]"
	}
	return m
}

// BuildLaunchSpec constructs a persistent bidirectional stream-json LaunchSpec.
func BuildLaunchSpec(p LaunchParams) transport.LaunchSpec {
	exe, prefixArgs := ResolveLaunchCommand(p.ExecutablePath)
	extraLaunch := ParseLaunchArgs(p.LaunchArgs, p.Cwd)

	effBypass := p.BypassAvailability
	if len(extraLaunch.SettingsMap) > 0 {
		InspectBypassMap(extraLaunch.SettingsMap, &effBypass)
	}
	permMode, allowSkip := RuntimeModeToPermissionModeWithPolicy(p.RuntimeMode, effBypass)
	if extraLaunch.permissionMode != "" {
		permMode = extraLaunch.permissionMode
		if permMode != "bypassPermissions" {
			allowSkip = false
		}
	}
	if extraLaunch.dangerouslySkipPerms && !effBypass.BypassDisabled {
		allowSkip = true
	}

	args := make([]string, 0, len(prefixArgs)+24)
	args = append(args, prefixArgs...)
	args = append(args,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--include-partial-messages",
		"--permission-mode", permMode,
	)
	if allowSkip {
		args = append(args, "--dangerously-skip-permissions")
	}

	cfgMap := map[string]any{}
	settingsEnv := make(map[string]string)
	for k, v := range extraLaunch.SettingsMap {
		if k == "env" {
			if em, ok := v.(map[string]any); ok {
				for ek, ev := range em {
					if s, okS := StringifySettingsScalar(ev); okS {
						settingsEnv[ek] = s
					}
				}
			}
			continue
		}
		cfgMap[k] = v
	}
	addProjectSettings(cfgMap, p.ProjectSettings)
	SanitizeLaunchSettings(cfgMap)

	requestThinking := (p.AlwaysThinking == nil || *p.AlwaysThinking) && !strings.EqualFold(extraLaunch.thinkingDisplay, "omitted")
	if requestThinking {
		cfgMap["showThinkingSummaries"] = true
	}
	if allowSkip {
		cfgMap["allowDangerouslySkipPermissions"] = true
	}

	cliEffort := p.CLIEffort
	if !p.EffortResolved && cliEffort == "" {
		cliEffort = defaultNormalizeCLIEffort(p.Effort)
	}
	if cliEffort != "" {
		cfgMap["effortLevel"] = cliEffort
	}
	if p.FastMode {
		cfgMap["fastMode"] = true
	} else if p.FastModeSet {
		cfgMap["fastMode"] = false
	}
	if p.Ultracode {
		cfgMap["ultracode"] = true
	}
	if p.AlwaysThinking != nil {
		cfgMap["alwaysThinkingEnabled"] = *p.AlwaysThinking
	}
	if p.AutoCompactWindow > 0 {
		cfgMap["autoCompactWindow"] = p.AutoCompactWindow
		settingsEnv["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = fmt.Sprintf("%d", p.AutoCompactWindow)
	}
	if alias := PinnedCustomModelAlias(p.Model, p.CustomModels); alias != "" {
		settingsEnv["ANTHROPIC_DEFAULT_"+strings.ToUpper(alias)+"_MODEL"] = alias
	}
	settingsDir := p.Cwd
	if p.SettingsWithheld {
		settingsDir = ""
	}
	if shouldOverrideToolSearch(p.Env, settingsEnv, p.ConfigDir, settingsDir) {
		settingsEnv["ENABLE_TOOL_SEARCH"] = "true"
	}
	if len(settingsEnv) > 0 {
		cfgMap["env"] = settingsEnv
	}
	if rawSettings, err := json.Marshal(cfgMap); err == nil {
		args = append(args, "--settings", string(rawSettings))
	}
	if requestThinking && extraLaunch.thinkingDisplay == "" {
		args = append(args, "--thinking-display", "summarized")
	}

	wireModel := strings.TrimSpace(p.WireModel)
	if wireModel == "" {
		wireModel = defaultApplyContextWindowSuffix(p.Model, p.ContextWindow)
	}
	if wireModel != "" {
		args = append(args, "--model", wireModel)
	}
	if resumeID := strings.TrimSpace(p.ResumeNativeSessionID); resumeID != "" {
		args = append(args, "--resume", resumeID)
	} else if sid := strings.TrimSpace(p.SessionID); sid != "" {
		args = append(args, "--session-id", sid)
	}
	if resumeAt := strings.TrimSpace(p.ResumeSessionAt); resumeAt != "" {
		args = append(args, "--resume-session-at", resumeAt)
	}
	if p.ForkSession {
		args = append(args, "--fork-session")
	}
	if p.NoBuiltinTools {
		args = append(args, "--tools", "")
	}
	if len(p.AllowedTools) > 0 {
		args = append(args, "--allowedTools", strings.Join(p.AllowedTools, ","))
	}
	if len(p.DisallowedTools) > 0 {
		args = append(args, "--disallowedTools", strings.Join(p.DisallowedTools, ","))
	}
	if p.NoSessionPersistence {
		args = append(args, "--no-session-persistence")
	}
	if ss := strings.TrimSpace(p.SettingSources); ss != "" {
		args = append(args, "--setting-sources", ss)
	}
	for _, dir := range p.AdditionalDirs {
		if d := strings.TrimSpace(dir); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	for _, dir := range extraLaunch.addDirs {
		if d := strings.TrimSpace(dir); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	for _, pdir := range p.PluginDirs {
		if d := strings.TrimSpace(pdir); d != "" {
			args = append(args, "--plugin-dir", d)
		}
	}
	if system := strings.TrimSpace(p.SystemPrompt); system != "" {
		args = append(args, "--system-prompt", system)
	}
	var appendParts []string
	if devInstr := strings.TrimSpace(p.DeveloperInstructions); devInstr != "" {
		appendParts = append(appendParts, devInstr)
	}
	if extraLaunch.appendSystemPromptFileText != "" {
		appendParts = append(appendParts, extraLaunch.appendSystemPromptFileText)
	}
	if extraLaunch.appendSystemPrompt != "" {
		appendParts = append(appendParts, extraLaunch.appendSystemPrompt)
	}
	if len(appendParts) > 0 {
		args = append(args, "--append-system-prompt", strings.Join(appendParts, "\n\n"))
	}
	if len(extraLaunch.passthroughArgs) > 0 {
		args = append(args, extraLaunch.passthroughArgs...)
	}

	return transport.LaunchSpec{
		ExecutablePath:          exe,
		Args:                    args,
		Dir:                     strings.TrimSpace(p.Cwd),
		Env:                     p.Env,
		RequestedPermissionMode: permMode,
	}
}

// PinnedCustomModelAlias returns the built-in Claude family alias name when model matches a
// built-in alias that is explicitly configured as a custom model.
func PinnedCustomModelAlias(model string, customModels []string) string {
	clean := strings.ToLower(strings.TrimSpace(model))
	switch clean {
	case "sonnet", "opus", "haiku", "opusplan", "fable":
	default:
		return ""
	}
	for _, cm := range customModels {
		if strings.EqualFold(strings.TrimSpace(cm), clean) {
			return clean
		}
	}
	return ""
}

// SanitizeLaunchSettings strips boolean false values from Claude settings keys that only
// accept `"disable"`.
func SanitizeLaunchSettings(settings map[string]any) {
	if settings == nil {
		return
	}
	if b, ok := settings["disableAutoMode"].(bool); ok && !b {
		delete(settings, "disableAutoMode")
	}
	if b, ok := settings["disableBypassPermissionsMode"].(bool); ok && !b {
		delete(settings, "disableBypassPermissionsMode")
	}
	if perms, ok := settings["permissions"].(map[string]any); ok {
		if b, okB := perms["disableBypassPermissionsMode"].(bool); okB && !b {
			delete(perms, "disableBypassPermissionsMode")
		}
		if b, okB := perms["disableAutoMode"].(bool); okB && !b {
			delete(perms, "disableAutoMode")
		}
	}
}

// addProjectSettings puts the project's settings below those cfg has. Hooks and
// permission rules are lists, of which the CLI uses all.
func addProjectSettings(cfg, project map[string]any) {
	for key, value := range project {
		below, isMap := value.(map[string]any)
		above, both := cfg[key].(map[string]any)
		switch {
		case cfg[key] == nil:
			cfg[key] = value
		case isMap && both && (key == "hooks" || key == "permissions"):
			merged := make(map[string]any, len(above)+len(below))
			for name, one := range above {
				merged[name] = one
			}
			for name, one := range below {
				merged[name] = append(anyList(one), anyList(above[name])...)
			}
			cfg[key] = merged
		}
	}
}

func anyList(v any) []any {
	switch v := v.(type) {
	case []any:
		return append([]any(nil), v...)
	case []string:
		out := make([]any, len(v))
		for i, one := range v {
			out[i] = one
		}
		return out
	}
	return nil
}

func shouldOverrideToolSearch(env []string, settingsEnv map[string]string, configDir, cwd string) bool {
	val := strings.ToLower(strings.TrimSpace(settingsEnv["ENABLE_TOOL_SEARCH"]))
	if val == "" && (strings.TrimSpace(configDir) != "" || strings.TrimSpace(cwd) != "") {
		if fileEnv := ReadAllSettingsEnv(configDir, cwd); len(fileEnv) > 0 {
			val = strings.ToLower(strings.TrimSpace(fileEnv["ENABLE_TOOL_SEARCH"]))
		}
	}
	if val == "" {
		for i := len(env) - 1; i >= 0; i-- {
			if k, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(k, "ENABLE_TOOL_SEARCH") {
				val = strings.ToLower(strings.TrimSpace(v))
				break
			}
		}
	}
	if val == "" {
		return false
	}
	if val == "auto" {
		return true
	}
	if strings.HasPrefix(val, "auto:") {
		rawNum := strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(val, "auto:")), "_", "")
		if rawNum == "" {
			return true
		}
		if f, err := strconv.ParseFloat(rawNum, 64); err == nil {
			return f > 0 && f < 100
		}
		return true
	}
	return false
}

// ParsedLaunchArgs holds parsed structured settings and flags extracted from a launch-args string.
type ParsedLaunchArgs struct {
	thinkingDisplay            string
	permissionMode             string
	dangerouslySkipPerms       bool
	addDirs                    []string
	pluginDirs                 []string
	appendSystemPrompt         string
	appendSystemPromptFileText string
	SettingsMap                map[string]any
	// Model is what `--model` names. The flag is passed on as well.
	Model           string
	passthroughArgs []string
}

func splitShellArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasToken := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasToken = true
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			hasToken = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') {
			if hasToken {
				out = append(out, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteByte(ch)
		hasToken = true
	}
	if hasToken {
		out = append(out, cur.String())
	}
	return out
}

func resolveLaunchArgPath(val, cwd string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return ""
	}
	home, _ := os.UserHomeDir()
	expanded := expandLeadingTilde(trimmed, home)
	if !filepath.IsAbs(expanded) && strings.TrimSpace(cwd) != "" {
		return filepath.Join(cwd, expanded)
	}
	return expanded
}

// ParseLaunchArgs parses a user-supplied CLI launch-args string, resolving `--settings`,
// `--add-dir`, `--plugin-dir`, permission flags, and passthrough arguments.
func ParseLaunchArgs(raw, cwd string) ParsedLaunchArgs {
	tokens := splitShellArgs(strings.TrimSpace(raw))
	var res ParsedLaunchArgs
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		flagName := tok
		inlineVal := ""
		hasInline := false
		if strings.HasPrefix(tok, "--") {
			if k, v, ok := strings.Cut(tok, "="); ok {
				flagName = k
				inlineVal = v
				hasInline = true
			}
		}
		nextVal := func() (string, bool) {
			if hasInline {
				return inlineVal, true
			}
			if i+1 < len(tokens) && !strings.HasPrefix(tokens[i+1], "-") {
				i++
				return tokens[i], true
			}
			return "", false
		}
		switch flagName {
		case "--permission-mode":
			if v, ok := nextVal(); ok && strings.TrimSpace(v) != "" {
				res.permissionMode = strings.TrimSpace(v)
			}
		case "--dangerously-skip-permissions":
			res.dangerouslySkipPerms = true
		case "--thinking-display":
			if v, ok := nextVal(); ok {
				res.thinkingDisplay = strings.TrimSpace(v)
				res.passthroughArgs = append(res.passthroughArgs, "--thinking-display", res.thinkingDisplay)
			}
		case "--add-dir":
			if hasInline {
				if p := resolveLaunchArgPath(inlineVal, cwd); p != "" {
					res.addDirs = append(res.addDirs, p)
				}
			} else {
				for i+1 < len(tokens) && !strings.HasPrefix(tokens[i+1], "-") {
					i++
					if p := resolveLaunchArgPath(tokens[i], cwd); p != "" {
						res.addDirs = append(res.addDirs, p)
					}
				}
			}
		case "--plugin-dir":
			// Preserve literal '~' on --plugin-dir; resolve relative paths against cwd.
			if v, ok := nextVal(); ok {
				p := strings.TrimSpace(v)
				if p != "" {
					if !filepath.IsAbs(p) && strings.TrimSpace(cwd) != "" {
						p = filepath.Join(cwd, p)
					}
					res.pluginDirs = append(res.pluginDirs, p)
					res.passthroughArgs = append(res.passthroughArgs, "--plugin-dir", p)
				}
			} else {
				res.passthroughArgs = append(res.passthroughArgs, "--plugin-dir")
			}
		case "--append-system-prompt":
			if v, ok := nextVal(); ok && strings.TrimSpace(v) != "" {
				res.appendSystemPrompt = v
			}
		case "--append-system-prompt-file":
			if v, ok := nextVal(); ok {
				if p := resolveLaunchArgPath(v, cwd); p != "" {
					if data, err := os.ReadFile(p); err == nil {
						res.appendSystemPromptFileText = strings.TrimRight(string(data), "\r\n")
					}
				}
			}
		case "--settings":
			if v, ok := nextVal(); ok {
				if m := ReadLaunchArgSettings(v, cwd); len(m) > 0 {
					if res.SettingsMap == nil {
						res.SettingsMap = make(map[string]any, len(m))
					}
					for sk, sv := range m {
						res.SettingsMap[sk] = sv
					}
				}
			}
		case "--model":
			res.passthroughArgs = append(res.passthroughArgs, tok)
			if v, ok := nextVal(); ok {
				res.Model = strings.TrimSpace(v)
				if !hasInline {
					res.passthroughArgs = append(res.passthroughArgs, v)
				}
			}
		default:
			res.passthroughArgs = append(res.passthroughArgs, tok)
		}
	}
	return res
}
