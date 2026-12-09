//go:build !windows && !ios && !android

package kongd

import "os/exec"

func hideConsole(*exec.Cmd) {}
