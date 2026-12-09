package kongd

import (
	"os/exec"
	"syscall"
)

// hideConsole keeps a console window from flashing up for cmd.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
