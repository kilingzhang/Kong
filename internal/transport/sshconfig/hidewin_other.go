//go:build !windows

package sshconfig

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
