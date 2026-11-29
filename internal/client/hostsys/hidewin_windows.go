//go:build windows

package hostsys

import (
	"os/exec"
	"syscall"
)

const createNoWindowFlag = 0x08000000

// HideCmdWindow configures a Windows child process to run without a console window.
func HideCmdWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindowFlag
}
