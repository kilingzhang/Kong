//go:build darwin && !ios

package hostsys

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const darwinRelaunchAfterExitScript = `pid=$1 bundle=$2
trap '' HUP
i=0
while kill -0 "$pid" 2>/dev/null; do
	i=$((i + 1))
	if [ "$i" -ge 600 ]; then exit 0; fi
	sleep 0.05
done
exec /usr/bin/open "$bundle"
`

// RelaunchInstalledBundleAfterExit launches a detached helper that waits for
// the current process to exit and then opens the .app bundle via Launch
// Services without `-n`, so macOS Dock reuses the app's existing tile instead
// of creating a duplicate concurrent instance tile.
func RelaunchInstalledBundleAfterExit() bool {
	return relaunchInstalledBundleWith(os.Executable, startDarwinRelaunchAfterExit)
}

func relaunchInstalledBundleWith(executableFn func() (string, error), spawnFn func(int, string) error) bool {
	exe, err := executableFn()
	if err != nil {
		return false
	}
	bundle := appBundlePathFromExecutable(exe)
	if bundle == "" {
		return false
	}
	return spawnFn(os.Getpid(), bundle) == nil
}

func appBundlePathFromExecutable(exe string) string {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return ""
	}
	exe = filepath.Clean(exe)
	macOSDir := filepath.Dir(exe)
	if filepath.Base(macOSDir) != "MacOS" {
		return ""
	}
	contentsDir := filepath.Dir(macOSDir)
	if filepath.Base(contentsDir) != "Contents" {
		return ""
	}
	bundle := filepath.Dir(contentsDir)
	if !strings.HasSuffix(strings.ToLower(bundle), ".app") {
		return ""
	}
	st, err := os.Stat(bundle)
	if err != nil || !st.IsDir() {
		return ""
	}
	return bundle
}

func startDarwinRelaunchAfterExit(pid int, bundle string) error {
	cmd := exec.Command("/bin/sh", "-c", darwinRelaunchAfterExitScript, "kong-relaunch", strconv.Itoa(pid), bundle)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
