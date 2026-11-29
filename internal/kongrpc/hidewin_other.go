//go:build !windows

package kongrpc

import "os/exec"

func HideCmdWindow(*exec.Cmd) {}
