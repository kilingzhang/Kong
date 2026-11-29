//go:build !windows

package daemonctl

import "os/exec"

func HideCmdWindow(*exec.Cmd) {}
