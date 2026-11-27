//go:build !windows

package sshagent

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
