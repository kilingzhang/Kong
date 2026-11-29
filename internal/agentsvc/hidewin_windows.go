//go:build windows

package agentsvc

import (
	"os/exec"
	"syscall"
)

const createNoWindowFlag = 0x08000000

func hideCmdWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindowFlag
}

// HideCmdWindow configures platform-specific window hiding on a command before execution.
func HideCmdWindow(cmd *exec.Cmd) { hideCmdWindow(cmd) }
