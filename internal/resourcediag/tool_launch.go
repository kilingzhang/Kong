package resourcediag

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ToolLimits configures independent hard limits for a compatible executable.
// Zero leaves that resource at its inherited limit.
type ToolLimits struct {
	AddressSpaceBytes uint64
	CPUSeconds        uint64
}

type ToolLimitPair struct {
	Soft uint64 `json:"soft"`
	Hard uint64 `json:"hard"`
}

type InstalledToolLimits struct {
	AddressSpaceBytes *ToolLimitPair `json:"address_space_bytes,omitempty"`
	CPUSeconds        *ToolLimitPair `json:"cpu_seconds,omitempty"`
}

// ToolLimitExit pairs the limits confirmed before exec with the wait status of
// that process. A signal describes how it exited, without inferring a cause.
type ToolLimitExit struct {
	SessionID string              `json:"session_id"`
	PID       int                 `json:"pid"`
	Limits    InstalledToolLimits `json:"limits"`
	ExitCode  *int                `json:"exit_code,omitempty"`
	Signal    int                 `json:"signal,omitempty"`
}

const toolLimitReportFlag = "--report-fd"

// LimitedToolCommand wraps a dedicated tool launch. The helper installs limits
// in its own process and reports them through the first inherited extra file
// before replacing itself with the requested executable.
func LimitedToolCommand(helperPath, executable string, args []string, limits ToolLimits) (string, []string, error) {
	if runtime.GOOS != "darwin" {
		return "", nil, errSamplerUnavailable
	}
	if !filepath.IsAbs(helperPath) || !filepath.IsAbs(executable) {
		return "", nil, errors.New("resource limit helper and target must be absolute executable paths")
	}
	if err := validateToolLimits(limits); err != nil {
		return "", nil, err
	}
	prefix := []string{"__internal", "resource-exec", toolLimitReportFlag, strconv.FormatUint(limits.AddressSpaceBytes, 10), strconv.FormatUint(limits.CPUSeconds, 10), executable}
	return helperPath, append(prefix, args...), nil
}

func validateToolLimits(limits ToolLimits) error {
	if limits.AddressSpaceBytes >= math.MaxInt64 {
		return errors.New("address space limit must be a finite byte count")
	}
	if limits.CPUSeconds >= math.MaxInt64 {
		return errors.New("CPU limit must be a finite number of seconds")
	}
	if limits == (ToolLimits{}) {
		return errors.New("a tool resource limit is required")
	}
	return nil
}

func RunLimitedTool(args []string, stderr io.Writer) int {
	var report *os.File
	if len(args) > 0 && args[0] == toolLimitReportFlag {
		args = args[1:]
		report = os.NewFile(3, "tool resource limits")
		defer report.Close()
	}
	if len(args) < 3 || !filepath.IsAbs(args[2]) {
		fmt.Fprintln(stderr, "Kong could not install tool resource limits: an absolute target path is required")
		return 125
	}
	address, addressErr := strconv.ParseUint(args[0], 10, 64)
	cpu, cpuErr := strconv.ParseUint(args[1], 10, 64)
	limits := ToolLimits{AddressSpaceBytes: address, CPUSeconds: cpu}
	err := errors.Join(addressErr, cpuErr, validateToolLimits(limits))
	if err == nil {
		err = execLimitedTool(args[2:], limits, report)
	}
	fmt.Fprintln(stderr, "Kong could not start the tool with resource limits:", err)
	return 125
}

// ReadInstalledToolLimits reads the helper's acknowledgement after Wait. The
// bounded read also rejects partial writes and an acknowledgement followed by
// a rejected exec.
func ReadInstalledToolLimits(report *os.File) (InstalledToolLimits, bool) {
	const maxReceipt = 256
	var got InstalledToolLimits
	if err := report.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		return got, false
	}
	data, err := io.ReadAll(io.LimitReader(report, maxReceipt+1))
	if err != nil || len(data) > maxReceipt || json.Unmarshal(data, &got) != nil {
		return InstalledToolLimits{}, false
	}
	return got, got.AddressSpaceBytes != nil || got.CPUSeconds != nil
}

// RunAntigravityMarkerHook updates only the command text. The allow decision
// lets subsequent user hooks or Antigravity's own policy decide permission.
func RunAntigravityMarkerHook(aliasDir string, stdin io.Reader, stdout io.Writer) error {
	var input struct {
		ConversationID string `json:"conversationId"`
		ToolCall       struct {
			Name string `json:"name"`
			Args struct {
				CommandLine         string `json:"CommandLine"`
				RequestedTerminalID string `json:"RequestedTerminalID"`
			} `json:"args"`
		} `json:"toolCall"`
	}
	type response struct {
		Decision  string            `json:"decision"`
		Overwrite map[string]string `json:"overwrite,omitempty"`
	}
	result := response{Decision: "allow"}
	// Missing inputs and unreadable bindings leave the original command intact.
	// A requested existing terminal can hold other work and is not marked.
	if json.NewDecoder(io.LimitReader(stdin, 16<<20)).Decode(&input) == nil &&
		input.ConversationID != "" && input.ToolCall.Name == "run_command" &&
		input.ToolCall.Args.CommandLine != "" && input.ToolCall.Args.RequestedTerminalID == "" {
		marker, err := os.Readlink(antigravityAliasPath(aliasDir, input.ConversationID))
		if err == nil && filepath.IsAbs(marker) && filepath.Dir(marker) == filepath.Dir(aliasDir) {
			quoted := quoteToolShell(marker)
			prefix := "if [ -r " + quoted + " ]; then\n" +
				"  if [ -n \"${ZSH_VERSION-}\" ]; then\n" +
				"    { exec {__kong_resource_marker_fd}<" + quoted + "; } 2>/dev/null || :\n" +
				"    unset __kong_resource_marker_fd\n" +
				"  elif [ ! -e /dev/fd/9 ]; then\n" +
				"    { exec 9<" + quoted + "; } 2>/dev/null || :\n" +
				"  fi\nfi\n"
			result.Overwrite = map[string]string{"CommandLine": prefix + input.ToolCall.Args.CommandLine}
		}
	}
	return json.NewEncoder(stdout).Encode(result)
}

func quoteToolShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
