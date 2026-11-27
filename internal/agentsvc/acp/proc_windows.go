//go:build windows

package acp

import (
	"os/exec"

	"kong/internal/agentsvc"
)

func setProcessGroup(cmd *exec.Cmd) {
	agentsvc.SetProcessGroup(cmd)
}

func killProcessGroup(pid int) error {
	return agentsvc.KillProcessGroup(pid, 0)
}
