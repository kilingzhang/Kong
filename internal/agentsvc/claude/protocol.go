//go:build !ios && !android

package claude

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultIdleTimeout matches t3code ProviderSessionManager's DEFAULT_IDLE_TIMEOUT_MS (2m, #41174).
	DefaultIdleTimeout = 2 * time.Minute
	// DefaultMaxIdlePinDuration caps how long DelegatedTaskWillWake can pin an idle process (4h).
	DefaultMaxIdlePinDuration = 4 * time.Hour
	// DefaultRetryBudgetTimeout bounds hung api_retry loops before failing the turn (10m, #37728).
	DefaultRetryBudgetTimeout = 10 * time.Minute
	// DefaultMCPToolTimeoutMs matches t3code's CLAUDE_T3_MCP_TOOL_TIMEOUT_MS (65m).
	DefaultMCPToolTimeoutMs = 65 * 60 * 1000
	// DefaultBootTimeout guards the initial `initialize` control handshake (matching T3 Code 5m).
	DefaultBootTimeout = 5 * time.Minute
	// DefaultMCPRegistrationTimeout guards the `set_mcp_servers` control handshake.
	DefaultMCPRegistrationTimeout = 90 * time.Second
	// DefaultControlTimeout guards routine control_request calls (set_model, apply_flag_settings, get_settings).
	DefaultControlTimeout = 30 * time.Second
	// DefaultInterruptGrace waits briefly for graceful interrupt before process-group teardown.
	DefaultInterruptGrace = 2 * time.Second

	// Claude Code CLI control_request subtypes (verified against Claude Code CLI Zod schema & T3 Code SDK).
	// Note: Claude Code CLI uses "mcp_set_servers" for set_mcp_servers (with automatic fallback to "set_mcp_servers").
	ControlSubtypeInitialize          = "initialize"
	ControlSubtypeMCPSetServers       = "mcp_set_servers"
	ControlSubtypeSetMCPServers       = "set_mcp_servers"
	ControlSubtypeSetModel            = "set_model"
	ControlSubtypeApplyFlagSettings   = "apply_flag_settings"
	ControlSubtypeSetPermissionMode   = "set_permission_mode"
	ControlSubtypeGetSettings         = "get_settings"
	ControlSubtypeGetUsage            = "get_usage"
	ControlSubtypeInterrupt           = "interrupt"
	ControlSubtypeCanUseTool          = "can_use_tool"
	ControlSubtypeStopTask            = "stop_task"
	ControlSubtypeBackgroundTasks     = "background_tasks"
	ControlSubtypeRenameSession       = "rename_session"
	ControlSubtypeListPermissionRules = "list_permission_rules"
	ControlSubtypeMCPElicitation      = "elicitation"
	ControlSubtypeUserDialog          = "request_user_dialog"
	ControlSubtypeMCPServerStatus     = "mcp_status"
	ControlSubtypeMCPAuthenticate     = "mcp_authenticate"
	ControlSubtypeMCPOAuthCallbackURL = "mcp_oauth_callback_url"
	ControlSubtypeReconnectMCPServer  = "mcp_reconnect"
	ControlSubtypeMCPReadResource     = "mcp_read_resource"
	ControlSubtypeMCPCall             = "mcp_call"
	ControlSubtypeHookCallback        = "hook_callback"

	// Known stderr signatures from Claude Code CLI (matching T3 Code ClaudeAdapterV2).
	ClaudeRootRefusalMarker        = "--dangerously-skip-permissions cannot be used with root/sudo privileges for security reasons"
	ClaudeConversationMissingError = "No conversation found with session ID:"

	maxStreamJSONLineBytes = 16 * 1024 * 1024
)

var (
	vtControlRE         = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	dangerousRmPrefixRE = regexp.MustCompile(`(?i)^Dangerous rm(?:dir)?\b`)
	dangerousRemovalRE  = regexp.MustCompile(`(?i)\bdangerous removal\b`)
)

// GenerateUUIDv4 generates a random RFC 4122 v4 UUID string for Claude prompt/steer messages.
func GenerateUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("kong-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

// LaunchSpec describes launching one persistent bidirectional Claude CLI process.
type LaunchSpec struct {
	ExecutablePath          string
	Args                    []string
	Dir                     string
	Env                     []string
	RequestedPermissionMode string
}

// ProcessPipes abstracts a spawned Claude CLI process (or an in-memory NDJSON test double).
type ProcessPipes struct {
	PID    int
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser
	Wait   func() error
	Kill   func() error
}

// ProcessFactory overrides subprocess spawning in deterministic NDJSON replay tests.
type ProcessFactory func(ctx context.Context, spec LaunchSpec) (ProcessPipes, error)

// LaunchParams collects the structured launch inputs converted into Claude CLI argv.
type LaunchParams struct {
	ExecutablePath        string
	ConfigDir             string
	Cwd                   string
	Env                   []string
	Model                 string
	Effort                string
	FastMode              bool
	FastModeSet           bool // when true and !FastMode, explicitly emits fastMode:false to override user settings.json
	Ultracode             bool
	ContextWindow         string
	AlwaysThinking        *bool
	AutoCompactWindow     int64
	PromptSuggestions     bool
	LaunchArgs            string
	CustomModels          []string
	RuntimeMode           string
	BypassAvailability    BypassAvailability
	AllowedTools          []string
	DisallowedTools       []string
	AdditionalDirs        []string
	PluginDirs            []string
	SessionID             string
	ResumeNativeSessionID string
	ResumeSessionAt       string
	ForkSession           bool
	DeveloperInstructions string
}

// RuntimeModeToClaudePermissionMode maps Kong's canonical RuntimeMode to Claude CLI
// permissionMode and allowDangerouslySkipPermissions settings.
func RuntimeModeToClaudePermissionMode(mode string) (permissionMode string, allowDangerouslySkip bool) {
	return RuntimeModeToClaudePermissionModeWithPolicy(mode, BypassAvailability{})
}

// RuntimeModeToClaudePermissionModeWithPolicy maps Kong's RuntimeMode while honoring
// Claude Code's enterprise disableBypassPermissionsMode / disableAutoMode settings.
func RuntimeModeToClaudePermissionModeWithPolicy(mode string, avail BypassAvailability) (permissionMode string, allowDangerouslySkip bool) {
	switch agentsvc.NormalizeRuntimeMode(mode) {
	case agentsvc.RuntimeModeReadOnly:
		return "plan", false
	case agentsvc.RuntimeModeWorkspaceWrite:
		return "acceptEdits", false
	case agentsvc.RuntimeModeAuto:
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

// BuildLaunchSpec constructs the exact persistent bidirectional stream-json CLI arguments
// with showThinkingSummaries: true, permission-prompt-tool stdio, and never placing MCP
// bearer tokens on argv or in the environment.
func BuildLaunchSpec(p LaunchParams) LaunchSpec {
	exe, prefixArgs := ResolveLaunchCommand(p.ExecutablePath)
	extraLaunch := parseClaudeLaunchArgs(p.LaunchArgs, p.Cwd)

	// Merge bypass availability from parsed --settings launch args as well as settings hierarchy.
	effBypass := p.BypassAvailability
	if len(extraLaunch.settingsMap) > 0 {
		inspectBypassMap(extraLaunch.settingsMap, &effBypass)
	}
	permMode, allowSkip := RuntimeModeToClaudePermissionModeWithPolicy(p.RuntimeMode, effBypass)
	// Honor explicit --permission-mode / --dangerously-skip-permissions in user launchArgs without
	// emitting duplicate conflicting CLI flags.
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

	// Start from merged launch-arg --settings (if provided) so Kong's settings override cleanly in a single --settings flag.
	settings := map[string]any{}
	settingsEnv := make(map[string]string)
	for k, v := range extraLaunch.settingsMap {
		if k == "env" {
			if em, ok := v.(map[string]any); ok {
				for ek, ev := range em {
					if s, okS := stringifySettingsScalar(ev); okS {
						settingsEnv[ek] = s
					}
				}
			}
			continue
		}
		settings[k] = v
	}
	sanitizeClaudeLaunchSettings(settings)

	requestThinking := (p.AlwaysThinking == nil || *p.AlwaysThinking) && !strings.EqualFold(extraLaunch.thinkingDisplay, "omitted")
	if requestThinking {
		settings["showThinkingSummaries"] = true
	}
	if allowSkip {
		settings["allowDangerouslySkipPermissions"] = true
	}
	cliEffort, _ := agentsvc.NormalizeClaudeEffortForModel(p.Model, p.Effort)
	if cliEffort != "" {
		settings["effortLevel"] = cliEffort
	}
	if p.FastMode {
		settings["fastMode"] = true
	} else if p.FastModeSet {
		settings["fastMode"] = false
	}
	if p.Ultracode {
		settings["ultracode"] = true
	}
	if p.AlwaysThinking != nil {
		settings["alwaysThinkingEnabled"] = *p.AlwaysThinking
	}
	if p.AutoCompactWindow > 0 {
		settings["autoCompactWindow"] = p.AutoCompactWindow
		settingsEnv["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = fmt.Sprintf("%d", p.AutoCompactWindow)
	}
	// Align with T3 Code: pin custom models that collide with built-in family aliases (sonnet/opus/haiku/fable)
	// via ANTHROPIC_DEFAULT_<ALIAS>_MODEL so Claude Code CLI does not rewrite them.
	if alias := PinnedCustomModelAlias(p.Model, p.CustomModels); alias != "" {
		settingsEnv["ANTHROPIC_DEFAULT_"+strings.ToUpper(alias)+"_MODEL"] = alias
	}
	// Align with T3 Code claudeToolSearchOverride: force ENABLE_TOOL_SEARCH=true when auto/auto:N
	// would otherwise eagerly expand all MCP schemas on 1M-context models.
	if shouldOverrideToolSearch(p.Env, settingsEnv, p.ConfigDir, p.Cwd) {
		settingsEnv["ENABLE_TOOL_SEARCH"] = "true"
	}
	if len(settingsEnv) > 0 {
		settings["env"] = settingsEnv
	}
	if rawSettings, err := json.Marshal(settings); err == nil {
		args = append(args, "--settings", string(rawSettings))
	}
	if requestThinking && extraLaunch.thinkingDisplay == "" {
		args = append(args, "--thinking-display", "summarized")
	}

	if model := agentsvc.ApplyClaudeContextWindowSuffix(p.Model, p.ContextWindow); model != "" {
		args = append(args, "--model", model)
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
	if len(p.AllowedTools) > 0 {
		args = append(args, "--allowedTools", strings.Join(p.AllowedTools, ","))
	}
	if len(p.DisallowedTools) > 0 {
		args = append(args, "--disallowedTools", strings.Join(p.DisallowedTools, ","))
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

	return LaunchSpec{
		ExecutablePath:          exe,
		Args:                    args,
		Dir:                     strings.TrimSpace(p.Cwd),
		Env:                     p.Env,
		RequestedPermissionMode: permMode,
	}
}

// PinnedCustomModelAlias reports the built-in Claude family alias name ("sonnet", "opus", "haiku",
// "opusplan", "fable") when model matches one of those aliases and is explicitly configured as a custom model.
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

// sanitizeClaudeLaunchSettings strips boolean `false` values from Claude settings keys that only
// accept `"disable"` (matching T3 Code ClaudeAdapterV2.ts:3773-3804).
func sanitizeClaudeLaunchSettings(settings map[string]any) {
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
			// Match Claude CLI / T3 Code: auto:N with 0 < N < 100 triggers override; <=0 or >=100 does not.
			return f > 0 && f < 100
		}
		// Unparsable auto:<junk> falls back to "auto" in Claude CLI -> override to true.
		return true
	}
	return false
}

type parsedClaudeLaunchArgs struct {
	thinkingDisplay            string
	permissionMode             string
	dangerouslySkipPerms       bool
	addDirs                    []string
	pluginDirs                 []string
	appendSystemPrompt         string
	appendSystemPromptFileText string
	settingsMap                map[string]any
	passthroughArgs            []string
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

// parseClaudeLaunchArgs parses user-supplied launch arguments (matching T3 Code makeClaudeQueryOptions):
// expands ~ and cwd-relative paths for --add-dir, --plugin-dir, --settings, --append-system-prompt-file,
// and forwards flags such as --chrome safely.
func parseClaudeLaunchArgs(raw, cwd string) parsedClaudeLaunchArgs {
	tokens := splitShellArgs(strings.TrimSpace(raw))
	var res parsedClaudeLaunchArgs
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
			// Variadic flag: consume all consecutive non-flag directory values (`--add-dir a b c`).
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
			// Match Claude CLI & T3 Code #39896: do NOT expand `~` on --plugin-dir; resolve relative against cwd.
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
			// Load inline JSON or JSONC file into res.settingsMap so Kong merges it beneath Kong's own settings.
			// Never emit a second duplicate `--settings` flag on parse error (matching T3 Code).
			if v, ok := nextVal(); ok {
				if m := ReadLaunchArgSettings(v, cwd); len(m) > 0 {
					if res.settingsMap == nil {
						res.settingsMap = make(map[string]any, len(m))
					}
					for sk, sv := range m {
						res.settingsMap[sk] = sv
					}
				}
			}
		default:
			res.passthroughArgs = append(res.passthroughArgs, tok)
		}
	}
	return res
}
