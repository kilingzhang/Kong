//go:build !windows

package botvoice

import "os/exec"

func hideWindow(*exec.Cmd) {}
