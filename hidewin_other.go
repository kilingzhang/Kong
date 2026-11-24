//go:build !windows

package main

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
