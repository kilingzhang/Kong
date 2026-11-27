//go:build !windows

package sshtunnel

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
