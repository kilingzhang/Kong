//go:build !windows && !ios && !android

package pi

import (
	"os/exec"
	"syscall"

	"kong/internal/agentsvc"
)

func setProcessGroup(cmd *exec.Cmd) {
	agentsvc.SetProcessGroup(cmd)
}

func killProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if pgid, err := syscall.Getpgid(cmd.Process.Pid); err == nil && pgid > 0 {
		_ = agentsvc.KillProcessGroup(pgid, 0)
	}
	return cmd.Process.Kill()
}
