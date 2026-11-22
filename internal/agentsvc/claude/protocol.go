//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/agentsvc"
)

const (
	// DefaultIdleTimeout matches t3code ProviderSessionManager's DEFAULT_IDLE_TIMEOUT_MS (30m).
	DefaultIdleTimeout = 30 * time.Minute
	// DefaultMCPToolTimeoutMs matches t3code's CLAUDE_T3_MCP_TOOL_TIMEOUT_MS (65m).
	DefaultMCPToolTimeoutMs = 65 * 60 * 1000
	// DefaultBootTimeout guards the initial `initialize` control handshake.
	DefaultBootTimeout = 2 * time.Minute
	// DefaultMCPRegistrationTimeout guards the `set_mcp_servers` control handshake.
	DefaultMCPRegistrationTimeout = 90 * time.Second
	// DefaultControlTimeout guards routine control_request calls (set_model, apply_flag_settings, get_settings).
	DefaultControlTimeout = 30 * time.Second
	// DefaultInterruptGrace waits briefly for graceful interrupt before process-group teardown.
	DefaultInterruptGrace = 2 * time.Second

	// Claude Code CLI control_request subtypes.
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
	ControlSubtypeMCPElicitation      = "mcp_elicitation"
	ControlSubtypeUserDialog          = "user_dialog"
	ControlSubtypeMCPServerStatus     = "mcp_server_status"
	ControlSubtypeMCPAuthenticate     = "mcp_authenticate"
	ControlSubtypeMCPOAuthCallbackURL = "mcp_oauth_callback_url"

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
	ExecutablePath string
	Args           []string
	Dir            string
	Env            []string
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
	Cwd                   string
	Env                   []string
	Model                 string
	Effort                string
	FastMode              bool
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
	exe := strings.TrimSpace(p.ExecutablePath)
	if exe == "" {
		exe = "claude"
	}
	permMode, allowSkip := RuntimeModeToClaudePermissionModeWithPolicy(p.RuntimeMode, p.BypassAvailability)

	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--include-partial-messages",
		"--permission-mode", permMode,
	}
	if allowSkip {
		args = append(args, "--dangerously-skip-permissions")
	}

	extraLaunch := parseClaudeLaunchArgs(p.LaunchArgs, p.Cwd)

	settings := map[string]any{}
	requestThinking := (p.AlwaysThinking == nil || *p.AlwaysThinking) && !strings.EqualFold(extraLaunch.thinkingDisplay, "omitted")
	if requestThinking {
		settings["showThinkingSummaries"] = true
	}
	if allowSkip {
		settings["allowDangerouslySkipPermissions"] = true
	}
	if eff := strings.TrimSpace(p.Effort); eff != "" {
		settings["effortLevel"] = eff
	}
	if p.FastMode {
		settings["fastMode"] = true
	}
	if p.AlwaysThinking != nil {
		settings["alwaysThinkingEnabled"] = *p.AlwaysThinking
	}
	settingsEnv := make(map[string]string)
	if p.AutoCompactWindow > 0 {
		settings["autoCompactWindow"] = p.AutoCompactWindow
		settingsEnv["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = fmt.Sprintf("%d", p.AutoCompactWindow)
	}
	// Align with T3 Code: pin custom models that collide with built-in family aliases (sonnet/opus/haiku)
	// via ANTHROPIC_DEFAULT_<ALIAS>_MODEL so Claude Code CLI does not rewrite them.
	if alias := PinnedCustomModelAlias(p.Model, p.CustomModels); alias != "" {
		settingsEnv["ANTHROPIC_DEFAULT_"+strings.ToUpper(alias)+"_MODEL"] = alias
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

	if model := strings.TrimSpace(p.Model); model != "" {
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
		ExecutablePath: exe,
		Args:           args,
		Dir:            strings.TrimSpace(p.Cwd),
		Env:            p.Env,
	}
}

// PinnedCustomModelAlias reports the built-in Claude family alias name ("sonnet", "opus", "haiku",
// "opusplan") when model matches one of those aliases and is explicitly configured as a custom model.
func PinnedCustomModelAlias(model string, customModels []string) string {
	clean := strings.ToLower(strings.TrimSpace(model))
	switch clean {
	case "sonnet", "opus", "haiku", "opusplan":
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

type parsedClaudeLaunchArgs struct {
	thinkingDisplay            string
	addDirs                    []string
	appendSystemPrompt         string
	appendSystemPromptFileText string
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
		case "--thinking-display":
			if v, ok := nextVal(); ok {
				res.thinkingDisplay = strings.TrimSpace(v)
				res.passthroughArgs = append(res.passthroughArgs, "--thinking-display", res.thinkingDisplay)
			}
		case "--add-dir":
			if v, ok := nextVal(); ok {
				if p := resolveLaunchArgPath(v, cwd); p != "" {
					res.addDirs = append(res.addDirs, p)
				}
			}
		case "--plugin-dir":
			if v, ok := nextVal(); ok {
				if p := resolveLaunchArgPath(v, cwd); p != "" {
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
			// Pass through expanded file path if user provided a separate settings file.
			if v, ok := nextVal(); ok {
				if strings.HasPrefix(strings.TrimSpace(v), "{") {
					res.passthroughArgs = append(res.passthroughArgs, "--settings", v)
				} else if p := resolveLaunchArgPath(v, cwd); p != "" {
					res.passthroughArgs = append(res.passthroughArgs, "--settings", p)
				}
			}
		default:
			res.passthroughArgs = append(res.passthroughArgs, tok)
		}
	}
	return res
}

// claudeGroupWatchScript mirrors T3 Code's CLAUDE_GROUP_WATCH_SCRIPT:
// a parent-owned pipe on fd 3 triggers process-group teardown (SIGTERM -> 5s -> SIGKILL) if
// kongd crashes or closes the pipe, preventing orphaned Claude/MCP child trees.
const claudeGroupWatchScript = `{ trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0; } </dev/null >/dev/null 2>&1 &
cd -P -- "$1" || exit 125
shift
exec "$@" 3<&-`

// SpawnProcessGroup starts Claude in its own Unix process group (Setpgid: true) with a
// parent-death watchdog pipe (matching T3 Code's spawnClaudeProcessGroup) and returns a
// Kill function that tears down the full process tree (SIGTERM -> SIGKILL on -pgid).
func SpawnProcessGroup(_ context.Context, spec LaunchSpec) (ProcessPipes, error) {
	useWatchdog := runtime.GOOS != "windows"
	if useWatchdog {
		if _, err := os.Stat("/bin/sh"); err != nil {
			useWatchdog = false
		}
	}

	var (
		cmd         *exec.Cmd
		watchRead   *os.File
		watchWrite  *os.File
	)
	if useWatchdog {
		var err error
		watchRead, watchWrite, err = os.Pipe()
		if err != nil {
			useWatchdog = false
		} else {
			cwd := strings.TrimSpace(spec.Dir)
			if cwd == "" {
				cwd = "."
			} else if !strings.HasPrefix(cwd, "/") && !strings.HasPrefix(cwd, "./") && !strings.HasPrefix(cwd, "../") {
				cwd = "./" + cwd
			}
			shArgs := make([]string, 0, len(spec.Args)+4)
			shArgs = append(shArgs, "-c", claudeGroupWatchScript, "kong-claude", cwd, spec.ExecutablePath)
			shArgs = append(shArgs, spec.Args...)
			cmd = exec.Command("/bin/sh", shArgs...)
			cmd.ExtraFiles = []*os.File{watchRead} // fd 3 in child
		}
	}
	if !useWatchdog {
		cmd = exec.Command(spec.ExecutablePath, spec.Args...)
		if strings.TrimSpace(spec.Dir) != "" {
			cmd.Dir = spec.Dir
		}
	}
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	closeWatchPipes := func() {
		if watchRead != nil {
			_ = watchRead.Close()
			watchRead = nil
		}
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
	}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	// Close child's read end in the parent so only the watchdog subshell holds fd 3 open.
	if watchRead != nil {
		_ = watchRead.Close()
		watchRead = nil
	}

	pid := cmd.Process.Pid
	var killOnce sync.Once
	killGroup := func() error {
		killOnce.Do(func() {
			if watchWrite != nil {
				_ = watchWrite.Close()
				watchWrite = nil
			}
			KillProcessGroupTree(pid)
		})
		return nil
	}
	waitFn := func() error {
		err := cmd.Wait()
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
		return err
	}

	return ProcessPipes{
		PID:    pid,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   waitFn,
		Kill:   killGroup,
	}, nil
}

// KillProcessGroupTree sends SIGTERM followed by SIGKILL to the dedicated process group `-pgid`
// so Claude and every child tool/MCP process spawned under it are completely terminated.
func KillProcessGroupTree(pgid int) {
	if pgid <= 1 {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

type controlRequestEnvelope struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
}

type controlResponsePayload struct {
	Subtype   string          `json:"subtype"` // "success" | "error"
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response,omitempty"`
	Error     string          `json:"error,omitempty"`
}

type controlResponseEnvelope struct {
	Type     string                 `json:"type"`
	Response controlResponsePayload `json:"response"`
}

type canUseToolPayload struct {
	Subtype                 string           `json:"subtype"`
	ToolName                string           `json:"tool_name"`
	Input                   json.RawMessage  `json:"input"`
	ToolUseID               string           `json:"tool_use_id,omitempty"`
	DecisionReason          string           `json:"decision_reason,omitempty"`
	DecisionReasonCamel     string           `json:"decisionReason,omitempty"`
	MatchedAskRule          json.RawMessage  `json:"matched_ask_rule,omitempty"`
	PermissionSuggestions   []map[string]any `json:"permission_suggestions,omitempty"`
	Suggestions             []map[string]any `json:"suggestions,omitempty"`
	Title                   string           `json:"title,omitempty"`
	Description             string           `json:"description,omitempty"`
	SuppressAlwaysAllowRule bool             `json:"suppress_always_allow_rule,omitempty"`
}

func (p canUseToolPayload) effectiveDecisionReason() string {
	raw := strings.TrimSpace(p.DecisionReason)
	if raw == "" {
		raw = strings.TrimSpace(p.DecisionReasonCamel)
	}
	return strings.TrimSpace(vtControlRE.ReplaceAllString(raw, ""))
}

func (p canUseToolPayload) effectiveSuggestions() []map[string]any {
	if len(p.PermissionSuggestions) > 0 {
		return p.PermissionSuggestions
	}
	return p.Suggestions
}

// IsDangerousRemovalDecisionReason matches T3 Code's dangerous-rm safety guard in bypassPermissions mode.
func IsDangerousRemovalDecisionReason(reason string) bool {
	clean := strings.TrimSpace(vtControlRE.ReplaceAllString(reason, ""))
	if clean == "" {
		return false
	}
	return dangerousRmPrefixRE.MatchString(clean) ||
		dangerousRemovalRE.MatchString(clean) ||
		clean == "This shell -c script runs rm and could not be checked" ||
		clean == "A permission rule denies a command in this shell -c script"
}

// ParseExitPlanMode extracts the proposed plan markdown from Claude's ExitPlanMode tool input.
func ParseExitPlanMode(rawInput json.RawMessage) string {
	var parsed struct {
		Plan     string `json:"plan"`
		Markdown string `json:"markdown"`
		Content  string `json:"content"`
	}
	if json.Unmarshal(rawInput, &parsed) != nil {
		return ""
	}
	for _, s := range []string{parsed.Plan, parsed.Markdown, parsed.Content} {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}

// BuildPermissionResponse converts a Kong RequestDecision into Claude Code's PermissionResult wire response,
// supporting acceptForSession updatedPermissions, decisionClassification, feedback, and cancel interrupt.
func BuildPermissionResponse(
	toolName string,
	toolUseID string,
	updatedInput map[string]any,
	suggestions []map[string]any,
	dec agentsvc.RequestDecision,
) map[string]any {
	action := strings.ToLower(strings.TrimSpace(dec.Action))
	scope := strings.ToLower(strings.TrimSpace(dec.GrantScope))
	acceptForSession := action == "acceptforsession" || action == "accept_for_session" || action == "allow_session" ||
		(scope == "session" && (action == "" || action == "accept" || action == "allow" || action == "approve"))

	if action == "deny" || action == "decline" || action == "reject" || action == "cancel" {
		feedback := ""
		if vals := dec.Answers["feedback"]; len(vals) > 0 {
			feedback = strings.TrimSpace(strings.Join(vals, "\n"))
		} else if vals := dec.Answers["reason"]; len(vals) > 0 {
			feedback = strings.TrimSpace(strings.Join(vals, "\n"))
		}
		msg := "User declined tool execution."
		if feedback != "" {
			msg = "The user declined this tool call and said:\n" + feedback
		} else if action == "cancel" {
			msg = "User cancelled tool execution."
		}
		resp := map[string]any{
			"behavior":               "deny",
			"message":                msg,
			"decisionClassification": "user_reject",
		}
		if toolUseID != "" {
			resp["toolUseID"] = toolUseID
		}
		if action == "cancel" {
			resp["interrupt"] = true
		}
		return resp
	}

	classification := "user_temporary"
	if acceptForSession {
		classification = "user_permanent"
	}
	resp := map[string]any{
		"behavior":               "allow",
		"updatedInput":           updatedInput,
		"decisionClassification": classification,
	}
	if toolUseID != "" {
		resp["toolUseID"] = toolUseID
	}
	if acceptForSession {
		resp["updatedPermissions"] = toSessionPermissionUpdates(toolName, suggestions)
	}
	return resp
}

func toSessionPermissionUpdates(toolName string, suggestions []map[string]any) []map[string]any {
	if len(suggestions) > 0 {
		out := make([]map[string]any, 0, len(suggestions))
		for _, sug := range suggestions {
			cp := make(map[string]any, len(sug)+1)
			for k, v := range sug {
				cp[k] = v
			}
			cp["destination"] = "session"
			out = append(out, cp)
		}
		return out
	}
	return []map[string]any{
		{
			"type":        "addRules",
			"rules":       []map[string]any{{"toolName": toolName}},
			"behavior":    "allow",
			"destination": "session",
		},
	}
}

func extractFileChangesFromClaudeTool(toolName string, rawInput json.RawMessage) []agentsvc.FileChangeMeta {
	if len(rawInput) == 0 {
		return nil
	}
	var in struct {
		FilePath     string `json:"file_path"`
		Path         string `json:"path"`
		NotebookPath string `json:"notebook_path"`
		OldString    string `json:"old_string"`
		NewString    string `json:"new_string"`
		Content      string `json:"content"`
	}
	if json.Unmarshal(rawInput, &in) != nil {
		return nil
	}
	target := strings.TrimSpace(in.FilePath)
	if target == "" {
		target = strings.TrimSpace(in.Path)
	}
	if target == "" {
		target = strings.TrimSpace(in.NotebookPath)
	}
	if target == "" {
		return nil
	}
	kind := "update"
	if strings.EqualFold(toolName, "Write") {
		kind = "add"
	}
	additions := 0
	deletions := 0
	if in.NewString != "" {
		additions = strings.Count(in.NewString, "\n") + 1
	} else if in.Content != "" && kind == "add" {
		additions = strings.Count(in.Content, "\n") + 1
	}
	if in.OldString != "" {
		deletions = strings.Count(in.OldString, "\n") + 1
	}
	return []agentsvc.FileChangeMeta{{
		Path:      target,
		Kind:      kind,
		Additions: additions,
		Deletions: deletions,
	}}
}

func extractTodosMarkdown(rawInput json.RawMessage) string {
	var in struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(rawInput, &in) != nil || len(in.Todos) == 0 {
		return ""
	}
	var b strings.Builder
	for _, td := range in.Todos {
		c := strings.TrimSpace(td.Content)
		if c == "" {
			continue
		}
		mark := "[ ]"
		switch strings.ToLower(strings.TrimSpace(td.Status)) {
		case "completed", "done":
			mark = "[x]"
		case "in_progress":
			mark = "[-]"
		}
		b.WriteString("- ")
		b.WriteString(mark)
		b.WriteByte(' ')
		b.WriteString(c)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

type settingsReadback struct {
	Effective struct {
		Model                 string `json:"model,omitempty"`
		EffortLevel           string `json:"effortLevel,omitempty"`
		ShowThinkingSummaries *bool  `json:"showThinkingSummaries,omitempty"`
	} `json:"effective"`
}

// SettingsReadbackMismatchError reports that `get_settings` readback after a hot-switch
// contradicted the requested model or effort level.
type SettingsReadbackMismatchError struct {
	Field    string
	Expected string
	Actual   string
}

func (e *SettingsReadbackMismatchError) Error() string {
	return fmt.Sprintf("claude get_settings readback mismatch for %s: expected %q, got %q", e.Field, e.Expected, e.Actual)
}

func isUnsupportedControlSubtypeErr(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unsupported control request subtype") ||
		strings.Contains(lower, "unknown control request") ||
		strings.Contains(lower, "method not found")
}

func readBoundedNDJSONLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return nil, errors.New("claude stream-json line exceeded 16 MiB limit")
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
}

type ringTailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newRingTailBuffer(maxBytes int) *ringTailBuffer {
	if maxBytes <= 0 {
		maxBytes = 8192
	}
	return &ringTailBuffer{max: maxBytes}
}

func (b *ringTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *ringTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

func formatBearerHeader(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	if len(t) >= 7 && strings.EqualFold(t[:7], "Bearer ") {
		return t
	}
	return "Bearer " + t
}

// ParseAskUserQuestions decodes Claude's AskUserQuestion tool input into Kong PendingQuestions.
func ParseAskUserQuestions(rawInput json.RawMessage) []agentsvc.PendingQuestion {
	var parsed struct {
		Questions []struct {
			ID          string `json:"id"`
			Header      string `json:"header"`
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(rawInput, &parsed) != nil {
		return nil
	}
	out := make([]agentsvc.PendingQuestion, 0, len(parsed.Questions))
	for i, q := range parsed.Questions {
		id := strings.TrimSpace(q.ID)
		if id == "" {
			id = "q-" + strconv.Itoa(i+1)
		}
		opts := make([]agentsvc.PendingQuestionOption, 0, len(q.Options))
		for _, o := range q.Options {
			opts = append(opts, agentsvc.PendingQuestionOption{
				Label:       o.Label,
				Description: o.Description,
			})
		}
		out = append(out, agentsvc.PendingQuestion{
			ID:            id,
			Header:        q.Header,
			Question:      q.Question,
			IsMultiSelect: q.MultiSelect,
			Options:       opts,
		})
	}
	return out
}
