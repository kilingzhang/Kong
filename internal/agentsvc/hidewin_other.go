//go:build !windows

package agentsvc

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}

// HideCmdWindow configures platform-specific window hiding on a command before execution.
func HideCmdWindow(cmd *exec.Cmd) { hideCmdWindow(cmd) }
