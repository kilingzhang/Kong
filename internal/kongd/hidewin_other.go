//go:build !windows

package kongd

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
