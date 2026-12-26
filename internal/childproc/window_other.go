//go:build !windows

package childproc

import "os/exec"

// hideWindow keeps a console program from opening a window, which only Windows
// does.
func hideWindow(*exec.Cmd) {}
