//go:build !windows

package usagesvc

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
