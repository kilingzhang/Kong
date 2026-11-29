//go:build windows

package transport

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const (
	winCreateNewProcessGroup       uint32 = 0x00000200
	winCreateNoWindow              uint32 = 0x08000000
	processQueryLimitedInformation uint32 = 0x1000
	windowsStatusStillActive       uint32 = 259
)

func setProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNewProcessGroup | winCreateNoWindow,
	}
}

// KillProcessGroupTree terminates the Windows process tree rooted at pgid.
func KillProcessGroupTree(pgid int) error {
	if pgid <= 1 {
		return nil
	}
	tk := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pgid))
	tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winCreateNoWindow}
	_ = tk.Run()
	if proc, err := os.FindProcess(pgid); err == nil && proc != nil {
		return proc.Kill()
	}
	return nil
}

// IsProcessAlive reports whether a Windows process with the given PID is still active.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == windowsStatusStillActive
}
