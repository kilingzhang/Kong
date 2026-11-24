//go:build !windows

package worktree

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
