package kongproto

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Limits shared by the server, the CLI and the session tool for remote command execution.
const (
	RemoteExecMinTimeoutMs              = 1000
	RemoteExecMaxTimeoutMs              = 600000
	RemoteExecDefaultTimeoutMs          = 120000
	RemoteExecMaxStdinBytes             = 65536
	RemoteExecMinOutputBytes            = 1024
	RemoteExecMaxOutputBytes            = 8 * 1024 * 1024
	RemoteExecCLIDefaultOutputBytes     = 1024 * 1024
	RemoteExecSessionDefaultOutputBytes = 64 * 1024

	// RemoteExecDefaultShell in Shell asks the target device to run the script
	// with its own default shell instead of a named one.
	RemoteExecDefaultShell = "default"
)

var remoteExecEnvKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// RemoteExecInput describes one non-interactive command run on a Kong device.
type RemoteExecInput struct {
	Command        []string          `json:"command"`
	Shell          string            `json:"shell,omitempty"`
	Cwd            string            `json:"cwd,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Stdin          string            `json:"stdin,omitempty"`
	TimeoutMs      int               `json:"timeout_ms,omitempty"`
	MaxOutputBytes int               `json:"max_output_bytes,omitempty"`
}

// RemoteExecOutput reports the captured result of one remote command run.
type RemoteExecOutput struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	Signaled   bool   `json:"signaled"`
	TimedOut   bool   `json:"timed_out"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"duration_ms"`
	HostID     string `json:"host_id"`
	HostLabel  string `json:"host_label,omitempty"`
}

// ResolvedRemoteExec is a validated RemoteExecInput with defaults applied.
type ResolvedRemoteExec struct {
	Command        []string
	Shell          string
	Cwd            string
	Env            map[string]string
	Stdin          string
	Timeout        time.Duration
	MaxOutputBytes int
}

// Resolve validates the input and applies defaults. defaultMaxOutputBytes is
// used when MaxOutputBytes is not set. The absolute path rule for Cwd follows
// the platform that resolves the input, so only the target device decides.
func (in RemoteExecInput) Resolve(defaultMaxOutputBytes int) (ResolvedRemoteExec, error) {
	if len(in.Command) == 0 {
		return ResolvedRemoteExec{}, errors.New("command is required")
	}
	shell := strings.TrimSpace(in.Shell)
	if shell != "" {
		if len(in.Command) != 1 {
			return ResolvedRemoteExec{}, errors.New("shell mode requires exactly one command element holding the script text")
		}
		if strings.TrimSpace(in.Command[0]) == "" {
			return ResolvedRemoteExec{}, errors.New("command script is empty")
		}
	} else if strings.TrimSpace(in.Command[0]) == "" {
		return ResolvedRemoteExec{}, errors.New("command program is empty")
	}
	cwd := strings.TrimSpace(in.Cwd)
	if cwd != "" && !filepath.IsAbs(cwd) {
		return ResolvedRemoteExec{}, errors.New("cwd must be an absolute path")
	}
	for key := range in.Env {
		if !remoteExecEnvKeyPattern.MatchString(key) {
			return ResolvedRemoteExec{}, fmt.Errorf("invalid environment variable name %q", key)
		}
	}
	if len(in.Stdin) > RemoteExecMaxStdinBytes {
		return ResolvedRemoteExec{}, fmt.Errorf("stdin exceeds %d bytes", RemoteExecMaxStdinBytes)
	}
	timeoutMs := in.TimeoutMs
	if timeoutMs == 0 {
		timeoutMs = RemoteExecDefaultTimeoutMs
	}
	if timeoutMs < RemoteExecMinTimeoutMs || timeoutMs > RemoteExecMaxTimeoutMs {
		return ResolvedRemoteExec{}, fmt.Errorf("timeout_ms must be between %d and %d", RemoteExecMinTimeoutMs, RemoteExecMaxTimeoutMs)
	}
	maxOutputBytes := in.MaxOutputBytes
	if maxOutputBytes == 0 {
		maxOutputBytes = defaultMaxOutputBytes
	}
	if maxOutputBytes < RemoteExecMinOutputBytes || maxOutputBytes > RemoteExecMaxOutputBytes {
		return ResolvedRemoteExec{}, fmt.Errorf("max_output_bytes must be between %d and %d", RemoteExecMinOutputBytes, RemoteExecMaxOutputBytes)
	}
	return ResolvedRemoteExec{
		Command:        append([]string(nil), in.Command...),
		Shell:          shell,
		Cwd:            cwd,
		Env:            maps.Clone(in.Env),
		Stdin:          in.Stdin,
		Timeout:        time.Duration(timeoutMs) * time.Millisecond,
		MaxOutputBytes: maxOutputBytes,
	}, nil
}
