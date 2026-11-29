//go:build darwin && !ios

package daemonctl

import (
	"os"
	"os/exec"
	"os/user"
	"strings"
)

// hasGraphicalConsole reports whether the current user owns the macOS console.
// A remote or headless helper must not create an AppKit event loop.
func hasGraphicalConsole() bool {
	out, err := exec.Command("/usr/bin/stat", "-f", "%Su", "/dev/console").Output()
	if err != nil {
		return false
	}
	owner := strings.TrimSpace(string(out))
	if owner == "" || owner == "root" {
		return false
	}
	if u, uerr := user.Current(); uerr == nil && u.Username != "" {
		return u.Username == owner
	}
	return owner == strings.TrimSpace(os.Getenv("USER"))
}
