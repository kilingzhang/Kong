//go:build !windows

package filehistory

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
