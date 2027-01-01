//go:build windows

package remotehostsvc

import "os/exec"

func outliveServer(*exec.Cmd) {}
