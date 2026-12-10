//go:build darwin && !ios

package wsfs

import (
	"os"
	"os/exec"
	"strconv"
)

func startPlatformSleepInhibit(_ string) func() {
	// `-w <pid>` ensures macOS automatically exits caffeinate if kongd crashes.
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-s", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return nil
	}
	return func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
}
