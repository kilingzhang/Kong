//go:build !windows

package agentsvc

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
