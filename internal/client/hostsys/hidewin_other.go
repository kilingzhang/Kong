//go:build !windows

package hostsys

import "os/exec"

// HideCmdWindow configures a child process without creating a console window.
func HideCmdWindow(*exec.Cmd) {}
