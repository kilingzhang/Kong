//go:build unix && !ios && !android

package remotehostsvc

import (
	"os/exec"
	"syscall"
)

// outliveServer gives the guard a process group of its own. When the server
// dies, launchd kills everything in the group of the server.
func outliveServer(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}
