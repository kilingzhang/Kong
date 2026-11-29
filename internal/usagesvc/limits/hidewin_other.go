//go:build !windows

package limits

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
