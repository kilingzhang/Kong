//go:build !windows && !ios && !android

package acp

import (
	"os/exec"
	"syscall"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {
	// Place ACP subprocesses in their own process group so teardown reaps the entire tree.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(pid int) error {
	if pid <= 1 {
		return nil
	}
	// Kill the entire process group first; escalate to SIGKILL after brief grace.
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	time.Sleep(100 * time.Millisecond)
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	return nil
}
