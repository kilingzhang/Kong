//go:build windows

package pi

import (
	"os/exec"

	"kong/internal/agentsvc"
)

func setProcessGroup(cmd *exec.Cmd) {
	agentsvc.SetProcessGroup(cmd)
}

func killProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	_ = agentsvc.KillProcessGroup(cmd.Process.Pid, 0)
	return cmd.Process.Kill()
}
