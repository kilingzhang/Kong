//go:build !windows && !ios && !android

package acp

import (
	"os/exec"
	"time"

	"kong/internal/agentsvc"
)

func setProcessGroup(cmd *exec.Cmd) {
	agentsvc.SetProcessGroup(cmd)
}

func killProcessGroup(pid int) error {
	return agentsvc.KillProcessGroup(pid, 100*time.Millisecond)
}
