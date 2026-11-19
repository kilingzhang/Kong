//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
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
	ControlSubtypeInitialize        = "initialize"
	ControlSubtypeMCPSetServers     = "mcp_set_servers"
	ControlSubtypeSetMCPServers     = "set_mcp_servers"
	ControlSubtypeSetModel          = "set_model"
	ControlSubtypeApplyFlagSettings = "apply_flag_settings"
	ControlSubtypeGetSettings       = "get_settings"
	ControlSubtypeInterrupt         = "interrupt"
	ControlSubtypeCanUseTool        = "can_use_tool"

	maxStreamJSONLineBytes = 16 * 1024 * 1024
)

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
	RuntimeMode           string
	ResumeNativeSessionID string
	ResumeSessionAt       string
	ForkSession           bool
	DeveloperInstructions string
}

// RuntimeModeToClaudePermissionMode maps Kong's canonical RuntimeMode to Claude CLI
// permissionMode and allowDangerouslySkipPermissions settings.
func RuntimeModeToClaudePermissionMode(mode string) (permissionMode string, allowDangerouslySkip bool) {
	switch agentsvc.NormalizeRuntimeMode(mode) {
	case agentsvc.RuntimeModeReadOnly:
		return "plan", false
	case agentsvc.RuntimeModeWorkspaceWrite:
		return "acceptEdits", false
	default:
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
	permMode, allowSkip := RuntimeModeToClaudePermissionMode(p.RuntimeMode)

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

	settings := map[string]any{
		"showThinkingSummaries": true,
	}
	if allowSkip {
		settings["allowDangerouslySkipPermissions"] = true
	}
	if eff := strings.TrimSpace(p.Effort); eff != "" {
		settings["effortLevel"] = eff
	}
	if rawSettings, err := json.Marshal(settings); err == nil {
		args = append(args, "--settings", string(rawSettings))
	}

	if model := strings.TrimSpace(p.Model); model != "" {
		args = append(args, "--model", model)
	}
	if resumeID := strings.TrimSpace(p.ResumeNativeSessionID); resumeID != "" {
		args = append(args, "--resume", resumeID)
	}
	if resumeAt := strings.TrimSpace(p.ResumeSessionAt); resumeAt != "" {
		args = append(args, "--resume-session-at", resumeAt)
	}
	if p.ForkSession {
		args = append(args, "--fork-session")
	}
	if devInstr := strings.TrimSpace(p.DeveloperInstructions); devInstr != "" {
		args = append(args, "--append-system-prompt", devInstr)
	}

	return LaunchSpec{
		ExecutablePath: exe,
		Args:           args,
		Dir:            strings.TrimSpace(p.Cwd),
		Env:            p.Env,
	}
}

// SpawnProcessGroup starts Claude in its own Unix process group (Setpgid: true) and returns
// a Kill function that tears down the full process tree (SIGTERM -> SIGKILL on -pgid).
func SpawnProcessGroup(_ context.Context, spec LaunchSpec) (ProcessPipes, error) {
	cmd := exec.Command(spec.ExecutablePath, spec.Args...)
	if strings.TrimSpace(spec.Dir) != "" {
		cmd.Dir = spec.Dir
	}
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return ProcessPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return ProcessPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return ProcessPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return ProcessPipes{}, err
	}

	pid := cmd.Process.Pid
	var killOnce sync.Once
	killGroup := func() error {
		killOnce.Do(func() {
			KillProcessGroupTree(pid)
		})
		return nil
	}

	return ProcessPipes{
		PID:    pid,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   cmd.Wait,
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
	Subtype   string          `json:"subtype"`
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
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
